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

package agent_test

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// five are two crime films, two of science fiction and a comedy, all loved.
func five() []rt.Watch {
	return []rt.Watch{
		{ID: rt.ID("crime", 0), DaysAgo: 30, Rating: 9},
		{ID: rt.ID("crime", 1), DaysAgo: 20, Rating: 10},
		{ID: rt.ID("scifi", 0), DaysAgo: 12, Rating: 9},
		{ID: rt.ID("scifi", 1), DaysAgo: 8, Rating: 10},
		{ID: rt.ID("comedy", 0), DaysAgo: 3, Rating: 9},
	}
}

// disliked are six films, all rated 2.
func disliked() []rt.Watch {
	var out []rt.Watch
	for _, name := range []string{"crime", "scifi", "comedy"} {
		for i := range 2 {
			out = append(out, rt.Watch{ID: rt.ID(name, i), DaysAgo: float64(3 + i), Rating: 2})
		}
	}
	return out
}

func rowKeys(rs []recommend.Row) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Key)
	}
	return out
}

func (r settleRig) turn(t *testing.T, m harness.Model, task recommend.Settle) {
	t.Helper()
	h := &harness.Harness{
		Model: m, ModelName: "qwen", Profiles: r.settler.Profiles, Memory: r.memory,
		Signals: r.settler.Signals, Picks: r.picks, Lists: r.settler.Lists, Clock: r.settler.Clock.Now,
	}
	require.NoError(t, h.Run(t.Context(), recommend.Turn{Account: rt.Account, Kind: recommend.TurnRebuild, Collections: task.Collections}, false))
}

// TestALibraryWithNoModelIsSettledAsItWasBeforeThereWereLists: a list made with
// no model knows no title to be like another, so the turn orders the shelf and
// the rows are formed by likeness.
func TestALibraryWithNoModelIsSettledAsItWasBeforeThereWereLists(t *testing.T) {
	r := settleOf(t, nil, true, five()...)
	task := settleTask(6, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	rec, ok := r.listOf(t)
	require.True(t, ok, "the list is still written")
	assert.Empty(t, rec.Model)
	_, ok = r.read(t, "uid-top")
	assert.False(t, ok, "the shelf waits on the model's answer")

	top := settleTop(t)
	r.answer(t, "uid-top", top...)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	p, _ := r.read(t, "uid-top")
	want := rows.Make(rows.Input{
		Taste: rt.Profile(true, nil, five()...), Declared: task.Collections[0], Top: p.Picks, Managed: true, Now: rt.Now,
	})
	assert.Len(t, p.Picks, len(top), "the turn's picks stand")
	assert.Equal(t, "top", p.Picks[0].Reason)
	assert.Equal(t, rowKeys(want.Rows), rowKeys(p.Rows))
	require.Greater(t, len(p.Rows), 1, "the rows Because you liked are there")
}

// TestAThinFormingEmptiesNoShelfAndNoRow: a person who now dislikes what they
// watched but one film, with two others like it left to see, has a list with
// too few titles that have a reason in it.
func TestAThinFormingEmptiesNoShelfAndNoRow(t *testing.T) {
	lone := rt.ID("comedy", 9)
	m := clusterModel(t, func(from, to string) float32 {
		switch {
		case from == lone && to != rt.ID("comedy", 10) && to != rt.ID("comedy", 11), from[:2] != to[:2]:
			return 0
		}
		a, _ := strconv.Atoi(from[1:])
		b, _ := strconv.Atoi(to[1:])
		return 1 / float32(max(a-b, b-a))
	})
	r := settleOf(t, m, true, rt.Loved()...)
	task := settleTask(6, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	before, _ := r.read(t, "uid-top")
	require.NotEmpty(t, before.Rows)

	// One of the standing picks is watched as well; it does not stay.
	gone := pickIDs(before.Picks)[0]
	ws := append(disliked(), rt.Watch{ID: gone, DaysAgo: 1, Rating: 2}, rt.Watch{ID: lone, DaysAgo: 2, Rating: 10})
	for _, ti := range rt.Catalog() {
		id := recommend.TitleID(ti.Kind, ti.TmdbID)
		if id[:2] == lone[:2] && !slices.Contains([]string{lone, rt.ID("comedy", 0), rt.ID("comedy", 1), rt.ID("comedy", 10), rt.ID("comedy", 11)}, id) {
			ws = append(ws, rt.Watch{ID: id, DaysAgo: 5, Rating: 2})
		}
	}
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, ws...)}
	require.NoError(t, r.settler.Settle(t.Context(), task))
	after, _ := r.read(t, "uid-top")
	touched := map[string]bool{}
	for _, w := range ws {
		touched[w.ID] = true
	}
	left := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return touched[id] })
	}
	assert.Equal(t, left(pickIDs(before.Picks)), pickIDs(after.Picks))
	for _, row := range before.Rows {
		if len(left(pickIDs(row.Picks))) >= recommend.MinRowPicks {
			assert.Contains(t, rowKeys(after.Rows), row.Key)
		}
	}

	// Nor does the turn that follows.
	r.turn(t, answers{}, task)
	turned, _ := r.read(t, "uid-top")
	assert.Equal(t, rowKeys(after.Rows), rowKeys(turned.Rows))
	assert.Equal(t, pickIDs(after.Picks), pickIDs(turned.Picks))
}

// TestAShelfGoesBackToTheTurn: a person who now likes nothing the crowd knows
// has a list of the most voted; their picks stand for the turn to change.
func TestAShelfGoesBackToTheTurn(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(6, rt.Account)
	require.NoError(t, r.settler.Settle(t.Context(), task))
	before, _ := r.read(t, "uid-top")
	require.NotEmpty(t, before.Picks)
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, disliked()...)}
	require.NoError(t, r.settler.Settle(t.Context(), task))
	after, _ := r.read(t, "uid-top")
	assert.Equal(t, before.Picks, after.Picks)
	assert.Equal(t, before.BuiltAt, after.BuiltAt)
}

func TestATurnOfAShelfTheListHasNotCutWritesNoEmptyAnswer(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	task := settleTask(1, rt.Account)
	// The list stands and the collection is new.
	require.NoError(t, r.settler.Settle(t.Context(), task))
	task.Collections[0].UID = "uid-new"
	r.turn(t, answers{[]string{rt.ID("scifi", 2)}}, task)
	_, err := r.picks.Get(t.Context(), "uid-new")
	assert.ErrorIs(t, err, events.ErrKeyNotFound)
}

// TestASeedThatLeadsOneTitleKeepsItsPanel: the other seed is the larger term of
// every other title.
func TestASeedThatLeadsOneTitleKeepsItsPanel(t *testing.T) {
	seed, other := rt.ID("scifi", 1), rt.ID("scifi", 0)
	only := rt.ID("scifi", 5)
	r := settleOf(t, clusterModel(t, func(from, to string) float32 {
		switch {
		case from == seed && to == only:
			return 100
		case from == seed && to > rt.ID("scifi", 0) && to <= rt.ID("scifi", 25):
			return 1
		case from == other && to > rt.ID("scifi", 0) && to <= rt.ID("scifi", 25):
			return 10
		case from[:2] == to[:2] && from != seed && from != other:
			return 1
		}
		return 0
	}), true, five()...)
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(6, rt.Account)))
	rec, ok := r.listOf(t)
	require.True(t, ok)
	var led []string
	for _, e := range rec.Entries {
		if len(e.Because) > 0 && e.Because[0].ID == seed {
			led = append(led, e.ID)
		}
	}
	require.Equal(t, []string{only}, led, "the seed leads one title alone")
	p, _ := r.read(t, "uid-top")
	i := slices.IndexFunc(p.Rows, func(row recommend.Row) bool { return row.Key == "seed-"+seed })
	require.GreaterOrEqual(t, i, 0, "rows: %v", rowKeys(p.Rows))
	assert.GreaterOrEqual(t, len(p.Rows[i].Picks), recommend.MinRowPicks)
}

// TestASettleDoesNotWaitOnModelsAsLongAsItsAck: with the leads lookups before
// it, the wait has to fit in the consumer's AckWait.
func TestASettleDoesNotWaitOnModelsAsLongAsItsAck(t *testing.T) {
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	r := settleNew(t, true, rt.Loved()...)
	// Holders nothing runs never say the models are loaded.
	r.settler.Models = &agent.Holders{Store: bus.ObjectStore(events.BucketRecommendModels)}
	began := time.Now()
	require.Error(t, r.settler.Settle(t.Context(), settleTask(1, rt.Account)))
	assert.Less(t, time.Since(began), 15*time.Second)
}
