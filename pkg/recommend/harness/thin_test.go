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
package harness_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/window"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// TestAThinPersonsShelfIsTheWindowWithNoModelRequest: fewer than
// window.ThinTitles titles of evidence leave nothing for a model to read.
func TestAThinPersonsShelfIsTheWindowWithNoModelRequest(t *testing.T) {
	watched := recommendtest.Loved()[:3]
	r := newRig(t, func(int, llm.Chat) (llm.Answer, error) {
		return llm.Answer{}, errors.New("a thin person must not be asked about")
	})
	r.watch(t, recommendtest.Account, false, watched...)
	// A note written from nothing, which a thin turn drops.
	_, err := memory.Store{KV: r.mem}.Update(t.Context(), recommendtest.Account, func(m *memory.Record) error {
		m.AddNote(memory.Note{Text: "Your most-liked film stays the anchor"}, recommendtest.Now)
		return nil
	})
	require.NoError(t, err)

	d := recommendtest.Declared(1, 6)
	before := value(metrics.RecommendTurnsTotal.WithLabelValues(recommend.TurnRebuild, "thin"))
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), false))

	assert.Empty(t, r.m.requests, "neither the near nor the top ask is made")
	assert.InDelta(t, before+1, value(metrics.RecommendTurnsTotal.WithLabelValues(recommend.TurnRebuild, "thin")), 1e-9)
	picks, ok := r.picksFor(t, d.UID)
	require.True(t, ok)
	require.Len(t, picks.Picks, 6, "the row's window, cut to the limit")
	p := recommendtest.Profile(false, nil, watched...)
	win := window.Top(p, d.Section, d.Kind, window.RebuildSize, nil)
	require.True(t, win.Thin)
	var want []string
	for _, id := range win.IDs() {
		if !p.Seen(id) {
			want = append(want, id)
		}
	}
	for i, pk := range picks.Picks {
		assert.Equal(t, want[i], recommend.TitleID(pk.Kind, pk.TmdbID), "the window's order")
		assert.Empty(t, pk.Reason)
		assert.False(t, slices.ContainsFunc(watched, func(w recommendtest.Watch) bool { return w.ID == recommend.TitleID(pk.Kind, pk.TmdbID) }), "nothing they watched")
	}
	mem := r.memory(t, recommendtest.Account)
	assert.Empty(t, mem.Notes, "the notes written from nothing are dropped")
	require.Len(t, mem.Journal, 1)
	assert.Equal(t, d.Name, mem.Journal[0].Collection)
	assert.Zero(t, mem.Journal[0].Tokens)
	for _, pk := range mem.Rows[d.UID]["top"] {
		assert.Empty(t, pk.Basis)
		assert.Empty(t, pk.Reason)
	}
}

// TestAPersonWithEnoughEvidenceIsAsked is the other side of the rule: the
// fixture's loved titles are five or more with confidence.
func TestAPersonWithEnoughEvidenceIsAsked(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) }))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 2)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))
	assert.NotEmpty(t, r.m.requests)
}

// TestABasisAndAReasonClaimNoLikingTheRecordDoesNotShow: a title id stays in
// a basis only for a title the person has evidence for, and a reason that
// names another title of the library they have no signals for is blanked,
// unless it is of the pick's franchise.
func TestABasisAndAReasonClaimNoLikingTheRecordDoesNotShow(t *testing.T) {
	watched := recommendtest.ID("crime", 0)
	unwatched := recommendtest.ID("comedy", 3)
	pick, sameSaga, otherSaga := recommendtest.ID("crime", 10), recommendtest.ID("crime", 11), recommendtest.ID("crime", 20)
	prose := recommendtest.ID("crime", 13)
	reasons := map[string]string{
		pick:      "Echoes crime 20 in its heist.",
		sameSaga:  "The next of the saga after crime 10, and crime 00 as well.",
		otherSaga: "The best of the lot, as crime 20 deserves.",
		prose:     "A Crime 20 years in the making.",
	}
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any {
		allowed := allowedIn(t, req)
		for _, id := range []string{pick, sameSaga, otherSaga, prose} {
			require.Contains(t, allowed, id)
		}
		var top []map[string]any
		for _, id := range []string{pick, sameSaga, otherSaga, prose} {
			top = append(top, map[string]any{"id": id, "reason": reasons[id], "basis": []string{"p1", "n2", watched, unwatched}})
		}
		return map[string]any{"top": top, "notes": []any{}, "passed": []any{}}
	}))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 4)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, d), true))

	got := map[string]memory.Pick{}
	for _, pk := range r.memory(t, recommendtest.Account).Rows[d.UID]["top"] {
		got[pk.ID] = pk
	}
	require.Len(t, got, 4)
	for id, pk := range got {
		assert.Equal(t, []string{"p1", "n2", watched}, pk.Basis, "%s: the title they never watched is dropped from the basis", id)
	}
	assert.Empty(t, got[pick].Reason, "it names crime 20, a title of another saga that they have no signals for")
	assert.Equal(t, reasons[sameSaga], got[sameSaga].Reason, "a title of the pick's own saga and one they watched may be named")
	assert.Equal(t, reasons[otherSaga], got[otherSaga].Reason, "a pick may name itself")
	assert.Equal(t, reasons[prose], got[prose].Reason, "words that are not the title as the catalog writes it name no title")
}

// TestAJournalEntryIsItsOwnCollections: each entry carries what its
// collection cost, not what the turn had cost so far.
func TestAJournalEntryIsItsOwnCollections(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) }))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	a, b := recommendtest.Declared(1, 2), recommendtest.Declared(1, 2)
	b.UID, b.Name = "uid-two", "second"
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, a, b), true))
	j := r.memory(t, recommendtest.Account).Journal
	require.Len(t, j, 2)
	assert.Equal(t, []string{a.Name, b.Name}, []string{j[0].Collection, j[1].Collection})
	assert.Positive(t, j[0].Tokens)
	assert.Equal(t, j[0].Tokens, j[1].Tokens, "the second is not the first's tokens and its own")
	assert.Equal(t, j[0].Tools, j[1].Tools)
}

// TestWhatBecameOfPicksIsCounted: a title of Top picks they watched and one
// left on it for six weeks while they finished other things are counted.
func TestWhatBecameOfPicksIsCounted(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) }))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	d := recommendtest.Declared(1, 4)
	watched, ignored := recommendtest.ID("crime", 0), recommendtest.ID("comedy", 5)
	_, err := memory.Store{KV: r.mem}.Update(t.Context(), recommendtest.Account, func(m *memory.Record) error {
		m.SetRow(d.UID, "top", []memory.Pick{
			{ID: watched, AddedAt: recommendtest.Now.Add(-65 * recommendtest.Day)},
			{ID: ignored, AddedAt: recommendtest.Now.Add(-65 * recommendtest.Day)},
		})
		return nil
	})
	require.NoError(t, err)
	w := value(metrics.RecommendPicksWatchedTotal.WithLabelValues("top", "none"))
	i := value(metrics.RecommendPicksIgnoredTotal.WithLabelValues("top", "none"))
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnUpdate, d), true))
	assert.InDelta(t, w+1, value(metrics.RecommendPicksWatchedTotal.WithLabelValues("top", "none")), 1e-9)
	assert.InDelta(t, i+1, value(metrics.RecommendPicksIgnoredTotal.WithLabelValues("top", "none")), 1e-9)
	mem := r.memory(t, recommendtest.Account)
	assert.True(t, mem.IsPassed(ignored))
}

// TestNearDuplicateNotesAreMergedWhenAMemoryIsLoadedForATurn.
func TestNearDuplicateNotesAreMergedWhenAMemoryIsLoadedForATurn(t *testing.T) {
	r := newRig(t, commitWith(func(req llm.Chat) map[string]any { return picksOf(allowedIn(t, req)[:2], noReason) }))
	r.watch(t, recommendtest.Account, false, recommendtest.Loved()...)
	_, err := memory.Store{KV: r.mem}.Update(t.Context(), recommendtest.Account, func(m *memory.Record) error {
		m.Notes = []memory.Note{
			{N: 1, Text: "Loves slow burn crime dramas", Strength: memory.Tentative, Since: recommendtest.Now},
			{N: 2, Text: "Slow burn crime dramas are loved", Strength: memory.Tentative, Since: recommendtest.Now},
		}
		return nil
	})
	require.NoError(t, err)
	require.NoError(t, r.h.Run(t.Context(), turn(recommend.TurnRebuild, recommendtest.Declared(1, 2)), true))
	assert.Len(t, r.memory(t, recommendtest.Account).Notes, 1)
}
