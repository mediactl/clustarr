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
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	llmstub "github.com/mediactl/clustarr/test/fixtures/llm/stub"
	"github.com/mediactl/clustarr/test/fixtures/taste"
	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The recommendation engine's phase 3 (ADR-0034; the engine design, section
// 8) against llm-stub's fixed reply to a packet (one title up two steps, one
// dropped, one the packet lacks): no reply moves a title past the limit, and a
// broken reply leaves the engine's order.
const (
	recPacketGroup   = 16
	recPacketWatched = 6
	// recPacketCrowd is how many of each family the public likes together.
	recPacketCrowd = 11
)

func TestRecommendPacketMovesNoTitlePastTheLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()
	// A person of the scenario's own: a packet is asked for once in thirty
	// minutes a person, and the owner may have had one.
	asker := enginePerson{Account: 7301, Name: "e2e-engine-asker"}
	s := newEngineScenario(ctx, t, "e2e-recommend-packet", asker)
	llmURL, stopLLM := portForwardService(ctx, t, "llm-stub", 80)
	t.Cleanup(stopLLM)
	stubDo(ctx, t, http.MethodDelete, llmURL+"/_stub/requests", nil, nil)
	bus, lists := s.bus, s.lists

	// ---- the library, and a public that likes the first films of either family together ----
	var ids []int64
	for i := range int64(recPacketGroup) {
		ids = append(ids, tmdbstub.FamilyFirst+i, tmdbstub.FamilyFirst+tmdbstub.FamilySize+i)
	}
	s.library(ctx, t, "e2e-rec-packet-rf", ids)
	crowd, others := ids[:2*recPacketCrowd], ids[2*recPacketCrowd:]
	s.crowdModel(ctx, t, ids,
		taste.Group{People: 900, Films: taste.Liked(0.9, crowd...)},
		taste.Group{People: 600, Films: taste.Liked(0.9, others...)})

	// ---- the person, who played and rated six the public ties to the rest:
	// only a list the crowd speaks in orders a collection, and only such a
	// list is made a packet of ----
	s.invite(ctx, t)
	s.liked(ctx, t, asker.Account, crowd[:recPacketWatched]...)
	s.waitSignals(ctx, t, asker.Account, crowd[:recPacketWatched]...)

	pc := &catalogv1alpha1.PlexCollection{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("e2e-rec-packet"), Namespace: Namespace},
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: engineLibrary, ItemType: catalogv1alpha1.PlexItemMovie, Title: "Recommended for " + asker.Name,
			Recommended: &catalogv1alpha1.PlexRecommended{Limit: 20, Rows: 3, Users: []string{asker.Name}},
		},
	}
	s.declare(ctx, t, pc)

	listOf := func(ctx context.Context) (list.Record, bool) {
		rec, ok, err := list.Read(ctx, lists, asker.Account, engineLibrary)
		return rec, err == nil && ok && rec.Model != ""
	}
	picksOf := func(ctx context.Context) (recommend.Picks, bool) {
		var live catalogv1alpha1.PlexCollection
		if k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live) != nil {
			return recommend.Picks{}, false
		}
		if _, err := bus.KV(events.BucketRecommend).Get(ctx, string(live.UID)); err != nil {
			return recommend.Picks{}, false
		}
		return readPicks(ctx, t, bus, string(live.UID)), true
	}
	// inOrder says the picks stand in the order of entries.
	inOrder := func(picks []recommend.Pick, ids []string) bool {
		last := -1
		for _, p := range picks {
			i := slices.Index(ids, recommend.TitleID(p.Kind, p.TmdbID))
			if i <= last {
				return false
			}
			last = i
		}
		return true
	}

	// ---- the fixed reply ----
	var picks recommend.Picks
	var rec list.Record
	var answer packet.Answer
	waitFor(t, ctx, 8*time.Minute, "the picks stand as the answer orders them", func(ctx context.Context) (bool, error) {
		a, ok, err := packet.Read(ctx, lists, asker.Account, engineLibrary)
		if err != nil || !ok || a.Digest == "" {
			return false, nil //nolint:nilerr // keep polling
		}
		l, lok := listOf(ctx)
		p, pok := picksOf(ctx)
		answer, rec, picks = a, l, p
		return lok && pok && slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Source == "turn" }), nil
	}, describeRecommended(ctx, bus, client.ObjectKeyFromObject(pc), llmURL))
	ordered, _ := packet.Apply(rec.Entries, answer.Titles, func(id string) string {
		kind, tmdb, ok := recommend.ParseTitleID(id)
		if !ok {
			return ""
		}
		e, err := bus.KV(events.BucketRecommendCatalog).Get(ctx, recommend.CatalogKey(kind, tmdb))
		if err != nil {
			return ""
		}
		var title recommend.Title
		require.NoError(t, json.Unmarshal(e.Value, &title))
		return title.Franchise
	})
	var want, engine []string
	for _, e := range ordered {
		want = append(want, e.ID)
	}
	for _, e := range rec.Entries {
		engine = append(engine, e.ID)
	}
	assert.True(t, inOrder(picks.Picks, want), "the picks are not in the answer's order")
	for _, p := range picks.Picks {
		assert.LessOrEqual(t, max(p.Moved, -p.Moved), packet.MaxMove, "%s moved past the limit", p.Title)
		assert.NotEqual(t, engine[1], recommend.TitleID(p.Kind, p.TmdbID), "the dropped title is on the shelf")
	}
	var asked []llmstub.Entry
	stubDo(ctx, t, http.MethodGet, llmURL+"/_stub/requests", nil, &asked)
	assert.True(t, slices.ContainsFunc(asked, func(e llmstub.Entry) bool { return e.SchemaName == packet.SchemaName && len(e.Tools) == 0 }))

	// ---- a broken reply ----
	// The collection now names a model the stub answers badly; the standing
	// answer goes, so that the thirty minutes do not hold the next ask.
	require.NoError(t, lists.Delete(ctx, packet.Key(asker.Account, engineLibrary)))
	var live catalogv1alpha1.PlexCollection
	require.NoError(t, k8sClient.Get(ctx, client.ObjectKeyFromObject(pc), &live))
	patch := client.MergeFrom(live.DeepCopy())
	live.Spec.Recommended.Model = llmstub.BrokenModel
	require.NoError(t, k8sClient.Patch(ctx, &live, patch))
	waitFor(t, ctx, 8*time.Minute, "the broken model was asked and the engine's order stands", func(ctx context.Context) (bool, error) {
		a, ok, err := packet.Read(ctx, lists, asker.Account, engineLibrary)
		if err != nil || !ok || a.Asked.IsZero() {
			return false, nil //nolint:nilerr // keep polling
		}
		require.Empty(t, a.Digest, "a broken reply is no answer")
		l, lok := listOf(ctx)
		p, pok := picksOf(ctx)
		if !lok || !pok || len(p.Picks) == 0 {
			return false, nil
		}
		var ids []string
		for _, e := range l.Entries {
			ids = append(ids, e.ID)
		}
		return !slices.ContainsFunc(p.Picks, func(pk recommend.Pick) bool { return pk.Source == "turn" }) && inOrder(p.Picks, ids), nil
	})
}
