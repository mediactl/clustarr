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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	plexstub "github.com/mediactl/clustarr/test/fixtures/plex/stub"
	"github.com/mediactl/clustarr/test/fixtures/taste"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 2 (ADR-0034; the engine design, sections
// 5, 7 and 10): a person's list, made with no model, orders a collection with
// no prompt. The public's likes are of two tastes that cut across tmdbstub's
// two families, so that only the crowd puts a western beside the space films
// the first person liked: likeness alone would put the other space films
// first.

const (
	engineListLimit = 10
	// engineSettleWithin is from the signals saying a film was played to the
	// picks having let it go. The settle asks no model.
	engineSettleWithin = 30 * time.Second
)

// llmStubPods are llm-stub's pods, the one going away included.
func llmStubPods(ctx context.Context, t *testing.T) int {
	t.Helper()
	var pods corev1.PodList
	require.NoError(t, k8sClient.List(ctx, &pods, client.InNamespace(Namespace),
		client.MatchingLabels{"app.kubernetes.io/component": "llm-stub"}))
	return len(pods.Items)
}

// listsWritten are the lists the agent says it wrote for account since since.
func listsWritten(ctx context.Context, t *testing.T, account int64, since time.Time) int {
	t.Helper()
	n := 0
	for _, l := range recommendAgentLines(ctx, t, since) {
		if l.Msg == "recommend: a list was written" && l.Account == account && !l.Time.Before(since) {
			n++
		}
	}
	return n
}

func TestRecommendListOrdersACollectionWithNoModel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	liker := enginePerson{Account: 7101, Name: "e2e-engine-liker"}
	outsider := enginePerson{Account: 7102, Name: "e2e-engine-outsider"}
	s := newEngineScenario(ctx, t, "e2e-recommend-list", liker, outsider)
	llmURL, stopLLM := portForwardService(ctx, t, "llm-stub", 80)
	t.Cleanup(stopLLM)

	// ---- the library ----
	// Two tastes of the public's, each of eight and six films of either
	// family; five films no rating names; and one newer than the ratings.
	orbit, valley := int64(tmdbstub.FamilyFirst), int64(tmdbstub.FamilyFirst+tmdbstub.FamilySize)
	var crowd, others, quiet []int64
	for i := range int64(8) {
		crowd = append(crowd, orbit+i, valley+i)
	}
	for i := int64(8); i < 14; i++ {
		others = append(others, orbit+i, valley+i)
	}
	for i := range int64(tmdbstub.CrowdQuiet) {
		quiet = append(quiet, tmdbstub.CrowdQuietFirst+i)
	}
	newer := int64(tmdbstub.CrowdNewer)
	all := slices.Concat(crowd, others, quiet, []int64{newer})
	s.library(ctx, t, "e2e-rec-engine-list", all)
	model, _ := s.crowdModel(ctx, t, all,
		taste.Group{People: 900, Films: taste.Liked(0.9, crowd...)},
		taste.Group{People: 600, Films: taste.Liked(0.9, others...)})
	i, ok := model.Index(int32(newer))
	require.True(t, ok)
	require.Zero(t, model.Likes(i), "the newer film has no row")

	// ---- the people ----
	s.invite(ctx, t)
	likes := []int64{orbit, orbit + 1, orbit + 2}
	s.liked(ctx, t, liker.Account, likes...)
	// Three of the five: the other two are what their record has a reason
	// for, and a pick needs one (harness, verifyTop).
	theirLikes := quiet[:3]
	s.liked(ctx, t, outsider.Account, theirLikes...)
	s.waitSignals(ctx, t, liker.Account, likes...)
	s.waitSignals(ctx, t, outsider.Account, theirLikes...)

	collection := func(p enginePerson) *catalogv1alpha1.PlexCollection {
		pc := &catalogv1alpha1.PlexCollection{
			ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-engine-col"), Namespace: Namespace},
			Spec: catalogv1alpha1.PlexCollectionSpec{
				Library: engineLibrary, ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for " + p.Name,
				Recommended: &catalogv1alpha1.PlexRecommended{Limit: engineListLimit, Rows: 1, Users: []string{p.Name}},
			},
		}
		s.declare(ctx, t, pc)
		return pc
	}
	picksOf := func(ctx context.Context, pc *catalogv1alpha1.PlexCollection) (recommend.Picks, bool) {
		var p recommend.Picks
		e, err := s.bus.KV(events.BucketRecommend).Get(ctx, string(pc.UID))
		if errors.Is(err, events.ErrKeyNotFound) {
			return p, false
		}
		if err != nil {
			t.Logf("the picks of %s were not read: %v", pc.Name, err)
			return p, false // a caller polls, or requires them
		}
		require.NoError(t, json.Unmarshal(e.Value, &p))
		return p, true
	}
	listOf := func(ctx context.Context, account int64) (list.Record, bool) {
		rec, ok, err := list.Read(ctx, s.lists, account, engineLibrary)
		return rec, err == nil && ok
	}
	ids := func(picks []recommend.Pick) []int64 {
		var out []int64
		for _, p := range picks {
			out = append(out, p.TmdbID)
		}
		return out
	}

	// ---- a person the crowd says nothing for: their own turn picks ----
	theirs := collection(outsider)
	var theirPicks recommend.Picks
	var theirList list.Record
	waitFor(t, ctx, 8*time.Minute, "the outsider has a list and picks of their own turn", func(ctx context.Context) (bool, error) {
		l, lok := listOf(ctx, outsider.Account)
		p, pok := picksOf(ctx, theirs)
		theirList, theirPicks = l, p
		return lok && pok && p.Model == "e2e" && len(p.Picks) > 0, nil
	}, describeRecommended(ctx, s.bus, client.ObjectKeyFromObject(theirs), llmURL))
	require.NotEmpty(t, theirList.Model, "the library's model made the list")
	require.Equal(t, len(theirLikes), theirList.History.Positive)
	require.Zero(t, theirList.History.WithRow, "none of their films is in the ratings")
	assert.False(t, theirList.Crowd, "no crowd speaks for them")
	// Three films are too little history to ask a model about: the turn picks
	// for them itself (harness.runThin), and a list's pick would have Parts.
	for _, p := range theirPicks.Picks {
		assert.Nil(t, p.Parts, "%s came from the list, which does not order this collection", p.Title)
	}
	// A settle leaves what the turn picked: the list does not order it.
	settled := theirList.BuiltAt
	s.settle(ctx, t, recommend.Settle{Account: outsider.Account, Collections: []recommend.Declared{{
		UID: string(theirs.UID), Namespace: theirs.Namespace, Name: theirs.Name, Section: engineLibrary,
		Kind: recommend.KindMovie, Limit: engineListLimit, Rows: 1, Accounts: []int64{outsider.Account},
	}}})
	waitFor(t, ctx, 2*time.Minute, "the settle wrote the outsider's list again", func(ctx context.Context) (bool, error) {
		l, ok := listOf(ctx, outsider.Account)
		return ok && l.BuiltAt.After(settled), nil
	})
	// The list is written before the picks: give the settle time to end.
	time.Sleep(10 * time.Second)
	after, ok := picksOf(ctx, theirs)
	require.True(t, ok)
	assert.Equal(t, ids(theirPicks.Picks), ids(after.Picks), "a settle changed picks that are the turn's")
	for _, p := range after.Picks {
		assert.Nil(t, p.Parts, "%s came from the list, which does not order this collection", p.Title)
	}

	// ---- the model's server is gone from here on ----
	// The cleanup is registered first, so that a scale that fails half way
	// is undone too.
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		scale(c, t, "llm-stub", 1)
	})
	scale(ctx, t, "llm-stub", 0)
	waitFor(t, ctx, 2*time.Minute, "no pod of llm-stub is left", func(ctx context.Context) (bool, error) {
		return llmStubPods(ctx, t) == 0, nil
	})

	// ---- the list orders the collection ----
	mine := collection(liker)
	var picks recommend.Picks
	var rec list.Record
	var live catalogv1alpha1.PlexCollection
	waitFor(t, ctx, 8*time.Minute, "the liker's collection holds the head of their list", func(ctx context.Context) (bool, error) {
		l, lok := listOf(ctx, liker.Account)
		p, pok := picksOf(ctx, mine)
		rec, picks = l, p
		// The person's turn may have cut a shelf of its own before the
		// list stood: the list's takes its place.
		if slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Parts == nil }) {
			return false, nil
		}
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(mine), &live); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return lok && pok && len(p.Picks) == engineListLimit &&
			live.Spec.Members != nil && len(live.Spec.Members.Items) == engineListLimit, nil
	}, describeRecommended(ctx, s.bus, client.ObjectKeyFromObject(mine), llmURL))
	require.Equal(t, list.SourceJoin, rec.Source)
	require.Equal(t, len(likes), rec.History.Positive)
	require.True(t, rec.Crowd, "the crowd speaks for them")
	require.GreaterOrEqual(t, len(rec.Entries), engineListLimit)
	var head []int64
	for _, e := range rec.Entries[:engineListLimit] {
		_, id, ok := recommend.ParseTitleID(e.ID)
		require.True(t, ok)
		head = append(head, id)
	}
	assert.Equal(t, head, ids(picks.Picks), "the picks are not the head of the list, in its order")
	// The newer film has no public like, so the crowd cannot place it: what
	// it is places it, and a list of taste keeps it among the first ten.
	newerID := recommend.TitleID(recommend.KindMovie, newer)
	at := slices.IndexFunc(rec.Entries[:engineListLimit], func(e merge.Entry) bool { return e.ID == newerID })
	require.GreaterOrEqual(t, at, 0, "the newer film is not in the first ten: %+v", rec.Entries[:engineListLimit])
	assert.True(t, rec.Entries[at].Newer)
	assert.Zero(t, rec.Entries[at].Support, "it has no public like")
	westerns := 0
	for n, p := range picks.Picks[:engineListLimit] {
		assert.NotContains(t, likes, p.TmdbID, "%s was played", p.Title)
		if n == at {
			continue
		}
		assert.Contains(t, crowd, p.TmdbID, "place %d (%s) is not of the crowd's taste", n+1, p.Title)
		if assert.NotNil(t, p.Parts, "%s came from no list", p.Title) {
			assert.Positive(t, p.Parts.Crowd, "%s is not placed by the crowd", p.Title)
		}
		if p.TmdbID >= valley && p.TmdbID < valley+tmdbstub.FamilySize {
			westerns++
		}
	}
	assert.GreaterOrEqual(t, westerns, 3, "films unlike what they liked, which only the crowd puts there: %v", ids(picks.Picks))
	// A packet's turn may have asked and had no answer: its record says when
	// it asked and holds no answer.
	answer, _, err := packet.Read(ctx, s.lists, liker.Account, engineLibrary)
	require.NoError(t, err)
	assert.Empty(t, answer.Digest, "an answer of the model stands for this list")

	// ---- a play takes a pick off, with no model ----
	before := s.waitSignals(ctx, t, liker.Account, likes...)
	played := picks.Picks[0]
	require.NotContains(t, likes, played.TmdbID)
	s.liked(ctx, t, liker.Account, played.TmdbID)
	playedSignals := s.waitSignals(ctx, t, liker.Account, played.TmdbID)
	require.True(t, playedSignals.ChangedAt.After(before.ChangedAt))
	var next recommend.Picks
	waitFor(t, ctx, engineSettleWithin, "the picks let go of "+played.Title, func(ctx context.Context) (bool, error) {
		p, ok := picksOf(ctx, mine)
		next = p
		return ok && !slices.Contains(ids(p.Picks), played.TmdbID), nil
	}, func() string { return fmt.Sprintf("picks %v", ids(next.Picks)) })
	assert.Len(t, next.Picks, engineListLimit, "the next of the list takes the place")
	l, ok := listOf(ctx, liker.Account)
	require.True(t, ok)
	assert.True(t, l.BuiltAt.After(rec.BuiltAt), "the list was not built again")
	assert.Greater(t, l.Signals, rec.Signals)
	assert.Zero(t, llmStubPods(ctx, t), "the model's server was back during the change")
	waitFor(t, ctx, 3*time.Minute, "the keeper takes the played film off the collection", func(ctx context.Context) (bool, error) {
		var c catalogv1alpha1.PlexCollection
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(mine), &c); err != nil || c.Spec.Members == nil {
			return false, nil //nolint:nilerr // keep polling
		}
		var held []int64
		for _, m := range c.Spec.Members.Items {
			held = append(held, requireMovie(ctx, t, m.Name).Spec.TmdbID)
		}
		return !slices.Contains(held, played.TmdbID) && len(held) == engineListLimit, nil
	})

	// ---- while a film plays ----
	// Its place moves at every look (30 s). The person's lists are settled
	// when it begins, not at each look (signals.Diff).
	playing := others[len(others)-1]
	setting := len(s.page.Settings)
	s.page.Settings = append(s.page.Settings, plexpush.ActivitySetting{
		Account: liker.Account, GUID: plexstub.MovieGUID(playing), Type: plexpush.ActivityTypeMovie,
		Season: -1, Episode: -1, Duration: 6_000_000,
	})
	// What the play before has set off is over first.
	time.Sleep(20 * time.Second)
	began := time.Now()
	const looks = 6
	for n := range looks {
		at := time.Now().Unix()
		s.page.Settings[setting].ViewOffset = int64(600_000 + 300_000*n)
		s.page.Settings[setting].LastViewedAt, s.page.Settings[setting].ChangedAt = at, at
		s.putPage(ctx, t)
		// In thousandths of its length.
		progress := int32(100 + 50*n)
		var got signals.Entry
		waitFor(t, ctx, 90*time.Second, fmt.Sprintf("look %d: the signals hold the film at %d thousandths", n+1, progress), func(ctx context.Context) (bool, error) {
			r, ok, err := signals.Read(ctx, s.signals, liker.Account)
			if err != nil || !ok {
				return false, nil //nolint:nilerr // keep polling
			}
			got, _ = r.Entry(recommend.TitleID(recommend.KindMovie, playing))
			return got.Progress == progress, nil
		}, func() string { return fmt.Sprintf("the entry: %+v", got) })
	}
	time.Sleep(20 * time.Second)
	wrote := listsWritten(ctx, t, liker.Account, began)
	assert.Positive(t, wrote, "beginning a film settled nothing: the count below would show nothing")
	// One for its beginning; one more is allowed for a cause of the
	// manager's own. Before the fix there was one for each of the looks.
	assert.LessOrEqual(t, wrote, 2, "the lists were settled again while the film played (%d looks)", looks)
}
