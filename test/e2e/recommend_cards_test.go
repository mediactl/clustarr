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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/busconn"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/s3blobs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/vectors"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 2b (ADR-0034; the engine design, §6.3 and
// §10): a library's content table made from vectors of its titles' cards, by
// llm-stub's /v1/embeddings. The rig's one library with enough titles is
// films, whose kind has a dataset, so the manager is told cards rather than
// left on auto (auto's choice for a kind with none is a unit test's:
// app/recommend/agent's cards_test.go). The embeddings settings are added to
// the two Deployments for this scenario and taken off again.
const (
	recCardsModel = "e2e-embed"
	// recCardsDown is a film of the second family, added with the server
	// stopped.
	recCardsDown = tmdbstub.FamilyFirst + tmdbstub.FamilySize + recModelGroup
)

// setArgs appends args to the one container of deployment, waits until it has
// rolled, and returns a func that puts the arguments back.
func setArgs(ctx context.Context, t *testing.T, deployment string, args ...string) (restore func()) {
	t.Helper()
	key := client.ObjectKey{Namespace: Namespace, Name: deployment}
	var before []string
	update := func(ctx context.Context, set func([]string) []string) error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			var d appsv1.Deployment
			if err := k8sClient.Get(ctx, key, &d); err != nil {
				return err
			}
			c := &d.Spec.Template.Spec.Containers[0]
			c.Args = set(c.Args)
			return k8sClient.Update(ctx, &d)
		})
	}
	rolled := func(ctx context.Context) {
		out, err := exec.CommandContext(ctx, "kubectl", "--context", KubeContext, "-n", Namespace,
			"rollout", "status", "deployment/"+deployment, "--timeout=4m").CombinedOutput()
		require.NoErrorf(t, err, "kubectl rollout status deployment/%s: %s", deployment, out)
	}
	require.NoError(t, update(ctx, func(have []string) []string {
		before = slices.Clone(have)
		return append(have, args...)
	}))
	restore = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		require.NoError(t, update(ctx, func([]string) []string { return before }))
		rolled(ctx)
	}
	t.Cleanup(restore)
	rolled(ctx)
	return restore
}

// scale sets a Deployment's replicas.
func scale(ctx context.Context, t *testing.T, deployment string, replicas int) {
	t.Helper()
	out, err := exec.CommandContext(ctx, "kubectl", "--context", KubeContext, "-n", Namespace,
		"scale", "deployment/"+deployment, "--replicas="+strconv.Itoa(replicas)).CombinedOutput()
	require.NoErrorf(t, err, "kubectl scale deployment/%s: %s", deployment, out)
	out, err = exec.CommandContext(ctx, "kubectl", "--context", KubeContext, "-n", Namespace,
		"rollout", "status", "deployment/"+deployment, "--timeout=3m").CombinedOutput()
	require.NoErrorf(t, err, "kubectl rollout status deployment/%s: %s", deployment, out)
}

// embedded is how many cards llm-stub was asked for since it was last told to
// forget, and checks each carried the document prefix.
func embedded(ctx context.Context, t *testing.T, stubURL string) int {
	t.Helper()
	var entries []llmstub.Entry
	stubDo(ctx, t, http.MethodGet, stubURL+"/_stub/requests", nil, &entries)
	n := 0
	for _, e := range entries {
		if e.Case != llmstub.CaseEmbeddings {
			continue
		}
		assert.Equal(t, recCardsModel, e.Model)
		assert.LessOrEqual(t, e.Inputs, 16)
		assert.Equal(t, e.Inputs, e.Prefixed, "a card with no prefix")
		n += e.Inputs
	}
	return n
}

func TestRecommendCardsMakeTheContentTableAndFactsStandInWithTheServerStopped(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	requireFixtureService(ctx, t, "llm-stub")

	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()
	natsBase, stopNATS := portForwardService(ctx, t, "nats", 4222)
	defer stopNATS()
	s3URL, stopS3 := portForwardService(ctx, t, "seaweedfs-s3", 8333)
	defer stopS3()
	natsURL := strings.Replace(natsBase, "http://", "nats://", 1)
	t.Setenv(s3blobs.EnvEndpoint, s3URL)
	bus, nc, err := busconn.Connect(natsURL, "e2e-recommend-cards")
	require.NoError(t, err)
	defer nc.Close()
	defer func() { _ = bus.Close() }()

	store := bus.ObjectStore(events.BucketRecommendModels)
	sig := bus.KV(events.BucketRecommendSignals)
	lists := bus.KV(events.BucketRecommendLists)
	sum := sha256.Sum256([]byte(recModelLibrary))
	askedKey := "due.model." + hex.EncodeToString(sum[:8])
	js, err := jetstream.New(nc)
	require.NoError(t, err)
	stream, err := js.Stream(ctx, events.StreamWorkCatalog)
	require.NoError(t, err)
	forget := func() {
		for _, subject := range []string{events.FilterCatalogRecommendTrain, events.FilterCatalogRecommendRatings} {
			require.NoError(t, stream.Purge(ctx, jetstream.WithPurgeSubject(subject)))
		}
		for _, name := range []string{
			train.ModelObject(recModelLibrary), train.VectorsObject(recModelLibrary),
			train.RatingsObject("movielens-32m"),
		} {
			if err := store.Delete(ctx, name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
				t.Errorf("delete %s: %v", name, err)
			}
		}
		if err := sig.Delete(ctx, askedKey); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
			require.NoError(t, err)
		}
	}
	sweepRecommendLeftovers(ctx, t)
	sweepPersonalLeftovers(ctx, t)
	forget()
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)

	// ---- the settings, then the library ----
	setArgs(ctx, t, "agent-recommend",
		"--content-embed-url=http://llm-stub.clustarr-system.svc", "--content-embed-model="+recCardsModel)
	setArgs(ctx, t, "manager",
		"--recommend-content-encoder=cards", "--recommend-content-embed-model="+recCardsModel)
	stubURL, stopStub := portForwardService(ctx, t, "llm-stub", 80)
	defer func() { stopStub() }()
	stubDo(ctx, t, http.MethodDelete, stubURL+"/_stub/requests", nil, nil)

	rf := newRootFolder(ctx, t, "e2e-rec-cards-rf", catalogv1alpha1.RootFolderKindMovie, "movies")
	root := rf.Spec.Path
	plant := func(id int64) {
		title, year := tmdbstub.FamilyTitle(id), tmdbstub.FamilyYear(id)
		folder := fmt.Sprintf("%s (%d) {tmdb-%d}", title, year, id)
		file := fmt.Sprintf("%s.%d.1080p.BluRay.x264-GROUP.mkv", strings.ReplaceAll(title, " ", "."), year)
		plantMedia(t, hostPath(path.Join(root, folder, file)))
	}
	cat := bus.KV(events.BucketRecommendCatalog)
	scanned := func(ids []int64) {
		scan := runScan(ctx, t, rf, catalogv1alpha1.ScanModeFull)
		require.Empty(t, scan.Status.Unmatched)
		waitForMediaFileCount(ctx, t, root, len(ids))
		waitFor(t, ctx, 6*time.Minute, fmt.Sprintf("%d films are titles of the library in the catalog", len(ids)), func(ctx context.Context) (bool, error) {
			for _, id := range ids {
				e, err := cat.Get(ctx, recommend.CatalogKey(recommend.KindMovie, id))
				if err != nil {
					return false, nil //nolint:nilerr // keep polling
				}
				var title recommend.Title
				if err := json.Unmarshal(e.Value, &title); err != nil {
					return false, err
				}
				if !title.OnServer || title.Section != recModelLibrary {
					return false, nil
				}
			}
			return true, nil
		})
	}
	// removed takes the films away when the scenario ends.
	cleaned := map[string]bool{}
	removed := func(n int) {
		for _, mf := range waitForMediaFileCount(ctx, t, root, n) {
			name := mf.Spec.MediaRef.Name
			if cleaned[name] {
				continue
			}
			cleaned[name] = true
			m := requireMovie(ctx, t, name)
			cleanupUnlessFailed(t, func() { deleteMovieAndWait(t, &m) })
		}
	}
	films := recModelFilms()
	for _, id := range films {
		plant(id)
	}
	scanned(films)
	removed(len(films))

	// trained waits for a model made by encoder that holds every film of ids.
	trained := func(encoder string, after time.Time, ids []int64) (model *linear.Model, meta train.Meta) {
		waitFor(t, ctx, 6*time.Minute, "a "+encoder+" model holds every film", func(ctx context.Context) (bool, error) {
			m, got, err := readModel(ctx, store)
			if err != nil || got.Encoder != encoder || !got.Built.After(after) {
				return false, nil //nolint:nilerr // keep polling
			}
			for _, id := range ids {
				if _, ok := m.Index(int32(id)); !ok {
					return false, nil
				}
			}
			model, meta = m, got
			return true, nil
		}, func() string { return fmt.Sprintf("the model: %+v", meta) })
		return model, meta
	}
	cardVectors := func() *vectors.Set {
		_, body, err := store.Get(ctx, train.VectorsObject(recModelLibrary))
		require.NoError(t, err)
		defer func() { _ = body.Close() }()
		set, err := vectors.Load(body, 1<<24)
		require.NoError(t, err)
		return set
	}

	// ---- 1. trained by cards ----
	model, first := trained("cards", time.Time{}, films)
	assert.Contains(t, model.Tables(), linear.Content)
	set := cardVectors()
	assert.Equal(t, train.CardsName(recCardsModel), set.Encoder)
	for _, id := range films {
		assert.Contains(t, set.IDs, int32(id))
	}
	assert.GreaterOrEqual(t, embedded(ctx, t, stubURL), len(films))

	// ---- 2. a second training embeds only the card that is new ----
	stubDo(ctx, t, http.MethodDelete, stubURL+"/_stub/requests", nil, nil)
	plant(recModelAdded)
	added := append(slices.Clone(films), recModelAdded)
	scanned(added)
	removed(len(added))
	_, second := trained("cards", first.Built, added)
	assert.Equal(t, 1, embedded(ctx, t, stubURL), "only the new film's card")
	assert.Contains(t, cardVectors().IDs, int32(recModelAdded))

	// ---- 3. with the server stopped the table is made by facts ----
	stopStub()
	stopStub = func() {}
	scale(ctx, t, "llm-stub", 0)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		scale(ctx, t, "llm-stub", 1)
	})
	plant(recCardsDown)
	down := append(slices.Clone(added), recCardsDown)
	scanned(down)
	removed(len(down))
	started := time.Now().Add(-time.Minute)
	model, third := trained("facts", second.Built, down)
	assert.Contains(t, model.Tables(), linear.Content)

	// ---- 4. and a person's list is still made ----
	waitFor(t, ctx, 2*time.Minute, "the agent's holder loaded the facts model", func(ctx context.Context) (bool, error) {
		_, ok := findAgentLine(recommendAgentLines(ctx, t, started), func(l agentLine) bool {
			return l.Msg == "recommend: a model was loaded" && l.Library == recModelLibrary && l.Built.Equal(third.Built)
		})
		return ok, nil
	})
	sharing := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-cards-sharing"), Namespace: Namespace}}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), sharing) })
	var page plexpush.ActivityPage
	now := time.Now()
	for i, id := range films[:recSeeds] {
		at := now.Add(-time.Duration(24*(recSeeds-i)) * time.Hour).Unix()
		ten := 10.0
		page.Views = append(page.Views, plexpush.ActivityView{
			ID: int64(i + 1), Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie,
			Season: -1, Episode: -1, ViewedAt: at,
		})
		page.Settings = append(page.Settings, plexpush.ActivitySetting{
			Account: recOwnerAccount, GUID: plexstub.MovieGUID(id), Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &ten, RatedAt: at, Duration: 6_000_000, ViewCount: 1, LastViewedAt: at, ChangedAt: at,
		})
	}
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", page, nil)
	waitFor(t, ctx, 4*time.Minute, "the owner's signals hold the films they played", func(ctx context.Context) (bool, error) {
		rec, ok, err := signals.Read(ctx, sig, recOwnerAccount)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		return rec.Managed && len(rec.Entries) >= recSeeds, nil
	})
	if err := lists.Delete(ctx, list.Key(recOwnerAccount, recModelLibrary)); err != nil && !errors.Is(err, events.ErrKeyNotFound) {
		require.NoError(t, err)
	}
	// A list is made of each library the person's collections are of, so the
	// task names one; nothing is declared, and its picks are never asked for.
	name, data, err := schema.Encode(schema.RecommendSettleTask{Settle: recommend.Settle{
		Account: recOwnerAccount,
		Collections: []recommend.Declared{{
			UID: uniqueName("e2e-rec-cards-uid"), Namespace: Namespace, Name: "e2e-rec-cards", Section: recModelLibrary,
			Kind: recommend.KindMovie, Limit: 5, Accounts: []int64{recOwnerAccount},
		}},
	}})
	require.NoError(t, err)
	id := uniqueName("e2e-recommend-settle")
	subject := events.WorkRecommendSettleSubject(strconv.Itoa(recOwnerAccount))
	_, err = bus.Publish(ctx, subject, &events.Envelope{
		ID: id, Type: "catalog.RecommendSettleTask", Schema: name, Source: "e2e", Key: subject, Time: time.Now(), Data: data,
	}, events.WithMsgID(id))
	require.NoError(t, err)
	waitFor(t, ctx, 3*time.Minute, "the owner's list is made", func(ctx context.Context) (bool, error) {
		rec, ok, err := list.Read(ctx, lists, recOwnerAccount, recModelLibrary)
		if err != nil || !ok {
			return false, nil //nolint:nilerr // keep polling
		}
		return len(rec.Entries) > 0 && rec.Encoder == "facts", nil
	})

	// Nothing of this is another scenario's.
	forget()
	require.NoError(t, client.IgnoreNotFound(k8sClient.Delete(ctx, sharing)))
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/activity", plexpush.ActivityPage{}, nil)
}
