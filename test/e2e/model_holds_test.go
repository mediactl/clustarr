//go:build e2e

/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	modelcontroller "github.com/mediactl/clustarr/app/inference/controller"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/recommend"
	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// A Model in mode Auto (the model host design, section 16): what wakes it,
// what puts it to sleep, and the recommender's turn that waits for it.

// autoModel is a Model in mode Auto on source, which sleeps soon.
func autoModel(name, source string) *clustarrv1.Model {
	return &clustarrv1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName(name), Namespace: Namespace, Labels: map[string]string{PartOfLabel: PartOfValue}},
		Spec: clustarrv1.ModelSpec{
			Source:        "hf://" + source + ":Q4",
			ContextTokens: 512,
			Threads:       2,
			GPULayers:     new(int32(0)),
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("96Mi")},
			},
			Cache:      &clustarrv1.ModelCache{Size: resource.MustParse("64Mi")},
			SleepAfter: &metav1.Duration{Duration: 20 * time.Second},
		},
	}
}

// modelPodGone waits until the Model has no pod.
func modelPodGone(ctx context.Context, t *testing.T, name string) {
	t.Helper()
	key := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.PodName(name)}
	waitFor(t, ctx, 3*time.Minute, "model "+name+" has no pod", func(ctx context.Context) (bool, error) {
		var p corev1.Pod
		return apierrors.IsNotFound(k8sClient.Get(ctx, key, &p)), nil
	})
}

// heldBy is the message of the Model's Held condition, "" while nothing holds
// it.
func heldBy(ctx context.Context, key client.ObjectKey) string {
	var m clustarrv1.Model
	if err := k8sClient.Get(ctx, key, &m); err != nil {
		return ""
	}
	if c := apimeta.FindStatusCondition(m.Status.Conditions, clustarrv1.ConditionModelHeld); c != nil {
		return c.Message
	}
	return ""
}

// TestAHoldWakesAModelAndItSleepsAfter is a caller's hold on the engine
// production runs, over the rig's own NATS: a Model that names no mode is in
// Auto and stays asleep, with no pod, until a caller takes a hold as the
// agents do. The caller is told the address once the model is Ready, and it
// answers there. It stays up while it is held, though sleepAfter has passed,
// says who holds it, and is asleep with no pod after the hold is let go. A
// second hold wakes it again.
func TestAHoldWakesAModelAndItSleepsAfter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, modelsService)
	requireFixtureService(ctx, t, hubStub)
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	defer stopNATS()
	bus, nc, err := busconn.Connect(strings.Replace(natsBase, "http://", "nats://", 1), "e2e-model-holds")
	require.NoError(t, err)
	defer nc.Close()
	defer func() { _ = bus.Close() }()

	m := autoModel("e2e-auto", hubChatRepo)
	require.NoError(t, k8sClient.Create(ctx, m))
	key := client.ObjectKeyFromObject(m)
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), m) })
	asleep := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
	assert.Equal(t, clustarrv1.ModelModeAuto, asleep.Spec.Mode)
	var sts appsv1.StatefulSet
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKey{Namespace: Namespace, Name: modelcontroller.WorkloadName(m.Name)}, &sts))
	require.NotNil(t, sts.Spec.Replicas)
	require.Zero(t, *sts.Spec.Replicas, "nothing needs it, so it has no pod")

	holds := &hold.Client{
		Holds: bus.KV(events.BucketProgress), States: bus.KV(events.BucketModels), Namespace: Namespace, Who: "e2e caller",
	}
	wake := func() *hold.Hold {
		wctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
		defer cancel()
		began := time.Now()
		// The hold outlives the wait: it is taken for the scenario.
		h, err := holds.Take(ctx, m.Name, "an end to end test")
		require.NoError(t, err)
		t.Cleanup(h.Release)
		st, err := h.Wait(wctx)
		require.NoError(t, err)
		host := fmt.Sprintf("%s.%s.%s.svc:%d", modelcontroller.PodName(m.Name), modelsService, Namespace, modelcontroller.Port)
		assert.Equal(t, "http://"+host, st.URL)
		t.Logf("a hold had the model answering in %s", time.Since(began).Round(time.Second))
		return h
	}
	first := wake()
	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)
	assert.Contains(t, heldBy(ctx, key), "e2e caller")
	base, stop := portForwardService(ctx, t, modelsService, modelcontroller.Port)
	var answer struct {
		Usage struct {
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	stubDo(ctx, t, http.MethodPost, base+"/v1/chat/completions", map[string]any{
		"model": m.Name, "max_tokens": 8, "temperature": 0,
		"messages": []map[string]string{{"role": "user", "content": "Once upon a time"}},
	}, &answer)
	assert.Equal(t, 8, answer.Usage.CompletionTokens)
	stop()

	// Held, it does not sleep. The hold is written again every 30 s and
	// would lapse after 90.
	for until := time.Now().Add(100 * time.Second); time.Now().Before(until); time.Sleep(5 * time.Second) {
		var live clustarrv1.Model
		require.NoError(t, k8sClient.Get(ctx, key, &live))
		require.Equal(t, clustarrv1.ModelPhaseReady, live.Status.Phase, "a model that is held went to sleep")
	}

	first.Release()
	slept := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
	require.NotNil(t, slept.Status.LastHeld)
	assert.GreaterOrEqual(t, slept.Status.Since.Sub(slept.Status.LastHeld.Time), 15*time.Second, "it slept before sleepAfter was over")
	assert.Empty(t, heldBy(ctx, key))
	modelPodGone(ctx, t, m.Name)

	wake().Release()
}

// heardTurn is one turn of the scenario's person as it was published.
type heardTurn struct {
	kind  string
	at    time.Time
	phase clustarrv1.ModelPhase
}

// TestARecommendationTurnWakesItsModel is the recommender on a Model clustarr
// serves (the model host design, sections 5.5 and 5.6): no address is given
// it, only the Model's name. The Model sleeps until a person's turn is due;
// the manager then holds it and publishes the turn once it answers, while
// their settle, which needs no model, went out at once. That
// Model answers the turn, and sleeps after it. A film they play later is a
// turn ten minutes on, and the Model is woken before that.
//
// The Model's pod is llm-stub's answers behind the engine's command line
// (test/fixtures/engine_cmd.go): the weights the rig has room for write no
// recommendation.
func TestARecommendationTurnWakesItsModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, modelsService)
	viewer := enginePerson{Account: 7301, Name: "e2e-engine-waker"}
	s := newEngineScenario(ctx, t, "e2e-model-turn", viewer)
	llmURL, stopLLM := portForwardService(ctx, t, "llm-stub", 80)
	t.Cleanup(stopLLM)

	// The Model stands before anything is told its name.
	m := autoModel("e2e-turn", hubChatRepo)
	m.Spec.ContextTokens = 16384
	s.declare(ctx, t, m)
	key := client.ObjectKeyFromObject(m)
	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
	setArgs(ctx, t, "agent-recommend", "--llm-url=", "--llm-model="+m.Name)
	setArgs(ctx, t, "manager", "--model-image="+fixturesImage(ctx, t), "--recommend-model="+m.Name)
	stubDo(ctx, t, http.MethodDelete, llmURL+"/_stub/requests", nil, nil)

	var films []int64
	for i := range int64(recOrbit) {
		films = append(films, tmdbstub.FamilyFirst+i)
	}
	s.library(ctx, t, "e2e-model-turn", films)

	// What is published for the person, and what the Model was then.
	var mu sync.Mutex
	var turns []heardTurn
	var settled time.Time
	account := strconv.FormatInt(viewer.Account, 10)
	hear := func(subject string, f func(*nats.Msg)) {
		sub, err := s.nc.Subscribe(subject, f)
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
	}
	hear(events.WorkRecommendSettleSubject(account), func(*nats.Msg) {
		mu.Lock()
		defer mu.Unlock()
		if settled.IsZero() {
			settled = time.Now()
		}
	})
	hear(events.WorkRecommendTurnSubject(account), func(msg *nats.Msg) {
		at := time.Now()
		var task schema.RecommendTurnTask
		if err := json.Unmarshal(msg.Data, &task); err != nil {
			t.Errorf("a turn that does not decode: %v", err)
			return
		}
		if task.Packet {
			return // the agent alone knows whether it asks anything
		}
		var live clustarrv1.Model
		if err := k8sClient.Get(ctx, key, &live); err != nil {
			t.Errorf("the Model at a turn: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		turns = append(turns, heardTurn{kind: task.Kind, at: at, phase: live.Status.Phase})
	})
	require.NoError(t, s.nc.Flush())
	heard := func() ([]heardTurn, time.Time) {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(turns), settled
	}

	// ---- the first turn ----
	s.invite(ctx, t)
	likes := films[:recSeeds]
	s.liked(ctx, t, viewer.Account, likes...)
	s.waitSignals(ctx, t, viewer.Account, likes...)
	pc := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-model-turn"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: engineLibrary, ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for " + viewer.Name,
			Recommended: &catalogv1alpha1.PlexRecommended{Limit: recLimit, Rows: 1, Users: []string{viewer.Name}},
		},
	}
	s.declare(ctx, t, pc)
	var picks recommend.Picks
	waitFor(t, ctx, 8*time.Minute, "the person has picks this Model chose", func(ctx context.Context) (bool, error) {
		e, err := s.bus.KV(events.BucketRecommend).Get(ctx, string(pc.UID))
		if errors.Is(err, events.ErrKeyNotFound) {
			return false, nil
		}
		if err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		picks = recommend.Picks{}
		require.NoError(t, json.Unmarshal(e.Value, &picks))
		return picks.Model == m.Name && len(picks.Picks) > 0, nil
	}, describeRecommended(ctx, s.bus, client.ObjectKeyFromObject(pc), llmURL), describeModel(key),
		func() string { h, at := heard(); return fmt.Sprintf("turns %+v, settled %s", h, at) })
	published, settledAt := heard()
	require.Len(t, published, 1, "one turn for the first ask")
	assert.Equal(t, clustarrv1.ModelPhaseReady, published[0].phase, "the turn was published before its model answered")
	require.False(t, settledAt.IsZero(), "no settle was published")
	assert.Less(t, settledAt, published[0].at, "the settle waited for the model")

	// It was this Model's pod that was asked, and the address the agent had
	// before was not.
	base, stop := portForwardService(ctx, t, modelsService, modelcontroller.Port)
	var asked, elsewhere []llmstub.Entry
	stubDo(ctx, t, http.MethodGet, base+"/_stub/requests", nil, &asked)
	stop()
	assert.True(t, slices.ContainsFunc(asked, func(e llmstub.Entry) bool { return e.Case == llmstub.CaseCommit && e.Model == m.Name }),
		"the Model was not asked to choose: %+v", asked)
	stubDo(ctx, t, http.MethodGet, llmURL+"/_stub/requests", nil, &elsewhere)
	assert.Empty(t, elsewhere, "another server was asked")
	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
	modelPodGone(ctx, t, m.Name)

	// ---- a turn that is foreseen ----
	var live clustarrv1.Model
	require.NoError(t, k8sClient.Get(ctx, key, &live))
	before := live.DeepCopy()
	live.Spec.WakeAhead = &metav1.Duration{Duration: 7 * time.Minute}
	require.NoError(t, k8sClient.Patch(ctx, &live, client.MergeFrom(before)))
	next := films[recSeeds+recLimit+2]
	s.liked(ctx, t, viewer.Account, next)
	s.waitSignals(ctx, t, viewer.Account, next)
	played := time.Now()
	waitFor(t, ctx, 6*time.Minute, "the manager holds the Model for the turn to come", func(ctx context.Context) (bool, error) {
		return strings.Contains(heldBy(ctx, key), "a recommendation turn is due"), nil
	}, describeModel(key))
	woken := time.Now()
	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)
	published, _ = heard()
	require.Len(t, published, 1, "the turn was published at once: nothing was foreseen")
	waitFor(t, ctx, 12*time.Minute, "the second turn is published", func(context.Context) (bool, error) {
		published, _ = heard()
		return len(published) == 2, nil
	}, describeModel(key))
	assert.Equal(t, recommend.TurnUpdate, published[1].kind)
	assert.Equal(t, clustarrv1.ModelPhaseReady, published[1].phase)
	assert.GreaterOrEqual(t, published[1].at.Sub(woken), 5*time.Minute, "the model was woken for the turn, not ahead of it")
	t.Logf("the play's turn came %s after it, with the model held for the last %s of that",
		published[1].at.Sub(played).Round(time.Second), published[1].at.Sub(woken).Round(time.Second))
	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
}

// TestTheLibrarySearchFindsAFilmByItsDescription is the library search's
// second layer (the library search design, 2026-12-31, section 4) with the
// recommend agent told to answer it by vectors, made by a real embedding model
// that clustarr serves: a description that shares no word with the films it is
// of finds them, and the other family is not among the first. With the model
// asleep the words a film's facts share still find it, and that description
// finds nothing. With the agent stopped nothing is described, the search by
// title answers as before, and no page fails.
func TestTheLibrarySearchFindsAFilmByItsDescription(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, modelsService)
	requireFixtureService(ctx, t, hubStub)
	s := newEngineScenario(ctx, t, "e2e-describe", enginePerson{Account: 7401, Name: "e2e-engine-finder"})

	m := autoModel("e2e-describe", hubEmbedRepo)
	m.Spec.Mode = clustarrv1.ModelModeAwake
	m.Spec.Slots = 2
	s.declare(ctx, t, m)
	key := client.ObjectKeyFromObject(m)
	ready := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)

	var orbit, valley []int64
	for i := range int64(8) {
		orbit = append(orbit, tmdbstub.FamilyFirst+i)
		valley = append(valley, tmdbstub.FamilyFirst+tmdbstub.FamilySize+i)
	}
	s.library(ctx, t, "e2e-describe", slices.Concat(orbit, valley))
	// The agent reads the catalog as it starts, and then every five minutes.
	setArgs(ctx, t, "agent-recommend",
		"--content-embed-url="+ready.Status.URL, "--content-embed-model="+m.Name, "--content-search=vectors")

	base, _ := portForwardService(ctx, t, "ui", uiServicePort)
	get := func(ctx context.Context, path, q string) string {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path+"?q="+url.QueryEscape(q), nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode, "%s: %s", path, b)
		return string(b)
	}
	// first is the family of the first film a page lists, "" for none, and
	// how many it lists.
	first := func(page string) (family string, listed int) {
		at := len(page)
		for _, id := range slices.Concat(orbit, valley) {
			title := tmdbstub.FamilyTitle(id)
			if i := strings.Index(page, title); i >= 0 {
				listed++
				if i < at {
					at, family = i, strings.Fields(title)[0]
				}
			}
		}
		return family, listed
	}
	const (
		described = "/library/described"
		// No word of either is a word of any film's facts.
		aliens  = "astronauts meeting aliens"
		cowboys = "cowboys herding cows"
		words   = "an orbital mechanics puzzle"
	)
	var page string
	waitFor(t, ctx, 4*time.Minute, "a description finds its films by their meaning", func(ctx context.Context) (bool, error) {
		page = get(ctx, described, aliens)
		_, n := first(page)
		return n > 0, nil
	}, func() string { return page })
	family, listed := first(page)
	assert.Equal(t, "Orbit", family, "%q", aliens)
	t.Logf("%q lists %d films, an %s one first", aliens, listed, family)
	family, _ = first(get(ctx, described, cowboys))
	assert.Equal(t, "Valley", family, "%q", cowboys)
	family, _ = first(get(ctx, described, words))
	assert.Equal(t, "Orbit", family, "%q", words)

	// ---- the model asleep: words alone ----
	setModelMode(ctx, t, key, clustarrv1.ModelModeAsleep)
	modelPodGone(ctx, t, m.Name)
	family, _ = first(get(ctx, described, words))
	assert.Equal(t, "Orbit", family, "by words, with the model down")
	_, listed = first(get(ctx, described, aliens))
	assert.Zero(t, listed, "a description that shares no word was answered with no model")

	// ---- the agent stopped: titles alone ----
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		scale(c, t, "agent-recommend", 1)
	})
	scale(ctx, t, "agent-recommend", 0)
	_, listed = first(get(ctx, described, words))
	assert.Zero(t, listed)
	family, _ = first(get(ctx, "/library/find", "Orbit Fixture 03"))
	assert.Equal(t, "Orbit", family, "the search by title needs no agent")
}
