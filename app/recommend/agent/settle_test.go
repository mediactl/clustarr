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
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/rows"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// settleProfiles answers with a taste worked out by the real signals and
// profile builders.
type settleProfiles struct{ p *profile.Profile }

func (s settleProfiles) Load(context.Context, int64, time.Time) (*profile.Profile, error) {
	return s.p, nil
}

// settleTitles is the catalog as the loader hands it out: one slice.
type settleTitles []recommend.Title

func (s settleTitles) Titles(context.Context, time.Time) ([]recommend.Title, error) { return s, nil }

// running are the model holders following the bus's models' store, as
// Register runs them.
func running(t *testing.T, bus events.Bus) *agent.Holders {
	t.Helper()
	h := &agent.Holders{Store: bus.ObjectStore(events.BucketRecommendModels)}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); _ = h.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return h
}

type settleRig struct {
	settler *agent.Settler
	picks   events.KV
	memory  memory.Store
}

// clusterModel is a model of rt.Catalog's films in which each is like the
// others of its cluster, the nearer in number the more. weigh, when not nil,
// says the weight instead.
func clusterModel(t *testing.T, weigh func(from, to string) float32) *linear.Model {
	t.Helper()
	var ids []int32
	for _, ti := range rt.Catalog() {
		if ti.Kind == recommend.KindMovie {
			ids = append(ids, int32(ti.TmdbID))
		}
	}
	slices.Sort(ids)
	name := func(id int32) string { return recommend.TitleID(recommend.KindMovie, int64(id)) }
	nb := make([][]linear.Neighbor, len(ids))
	k := 1
	for i, from := range ids {
		for j, to := range ids {
			if i == j {
				continue
			}
			var w float32
			switch {
			case weigh != nil:
				w = weigh(name(from), name(to))
			case from/100 == to/100:
				w = 1 / float32(max(to-from, from-to))
			}
			if w > 0 {
				nb[i] = append(nb[i], linear.Neighbor{Index: uint32(j), Weight: w})
			}
		}
		slices.SortStableFunc(nb[i], func(a, c linear.Neighbor) int { return cmp.Compare(c.Weight, a.Weight) })
		k = max(k, len(nb[i]))
	}
	likes := make([]uint32, len(ids))
	for i := range likes {
		likes[i] = 100
	}
	var tables []*linear.Table
	for _, n := range []string{linear.EASE, linear.Walk, linear.Content} {
		table, err := linear.NewTable(n, k, nb)
		require.NoError(t, err)
		tables = append(tables, table)
	}
	m, err := linear.New(fixture.Built, ids, likes, tables...)
	require.NoError(t, err)
	return m
}

func settleNew(t *testing.T, managed bool, ws ...rt.Watch) settleRig {
	t.Helper()
	return settleOf(t, clusterModel(t, nil), managed, ws...)
}

// settleOf is settleNew with the library's model m, nil for none.
func settleOf(t *testing.T, m *linear.Model, managed bool, ws ...rt.Watch) settleRig {
	t.Helper()
	clock := clockwork.NewFakeClockAt(rt.Now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	if m != nil {
		putModel(t, bus, m)
	}
	picks := bus.KV(events.BucketRecommend)
	mem := memory.Store{KV: bus.KV(events.BucketRecommendMemory)}
	return settleRig{
		settler: &agent.Settler{
			Picks: picks, Memory: mem, Profiles: settleProfiles{rt.Profile(managed, nil, ws...)}, Clock: clock,
			Lists: bus.KV(events.BucketRecommendLists), Signals: bus.KV(events.BucketRecommendSignals),
			Models: running(t, bus), Catalog: settleTitles(rt.Catalog()),
		},
		picks: picks, memory: mem,
	}
}

// answer writes Top picks as the model's turn does.
func (r settleRig) answer(t *testing.T, uid string, titles ...recommend.Title) {
	t.Helper()
	_, err := recommend.UpdatePicks(t.Context(), r.picks, uid, func(p *recommend.Picks) error {
		p.BuiltAt = rt.Now
		p.Model = "m"
		for i, ti := range titles {
			p.Picks = append(p.Picks, recommend.Pick{Kind: ti.Kind, Title: ti.Title, TmdbID: ti.TmdbID, Rank: i + 1, Reason: "top"})
		}
		return nil
	})
	require.NoError(t, err)
}

func (r settleRig) read(t *testing.T, uid string) (recommend.Picks, bool) {
	t.Helper()
	e, err := r.picks.Get(t.Context(), uid)
	if err != nil {
		return recommend.Picks{}, false
	}
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	return p, true
}

func settleTask(rowsN int, accounts ...int64) recommend.Settle {
	d := rt.Declared(rowsN, 12)
	d.Accounts = accounts
	return recommend.Settle{Account: rt.Account, Collections: []recommend.Declared{d}}
}

// settleTop are two titles the rows would otherwise have held, so that
// Top picks' claim on them shows.
func settleTop(t *testing.T) []recommend.Title {
	t.Helper()
	prof := rt.Profile(true, nil, rt.Loved()...)
	res := rows.Make(rows.Input{Taste: prof, Declared: rt.Declared(6, 12), Managed: true, Now: rt.Now})
	require.NotEmpty(t, res.Rows)
	var out []recommend.Title
	for _, p := range res.Rows[0].Picks[:2] {
		ti, ok := prof.Title(recommend.TitleID(p.Kind, p.TmdbID))
		require.True(t, ok)
		out = append(out, ti)
	}
	return out
}

// listOf is the person's list of the Movies library.
func (r settleRig) listOf(t *testing.T) (list.Record, bool) {
	t.Helper()
	rec, ok, err := list.Read(t.Context(), r.settler.Lists, rt.Account, rt.Section)
	require.NoError(t, err)
	return rec, ok
}

func pickIDs(ps []recommend.Pick) []string {
	var out []string
	for _, p := range ps {
		out = append(out, recommend.TitleID(p.Kind, p.TmdbID))
	}
	return out
}

// assertInListOrder: ids are of the list, in its order.
func assertInListOrder(t *testing.T, rec list.Record, ids []string) {
	t.Helper()
	at := -1
	for _, id := range ids {
		i := slices.IndexFunc(rec.Entries, func(e merge.Entry) bool { return e.ID == id })
		require.Greater(t, i, at, "%s is in the list after the one before", id)
		at = i
	}
}

func TestASettleWritesTopPicksAndRowsFromTheList(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	// What a turn had written before is ordered again by the list, and keeps
	// its reason where the title stays.
	top := settleTop(t)
	r.answer(t, "uid-top", top...)

	require.NoError(t, r.settler.Settle(t.Context(), settleTask(6, rt.Account)))
	rec, ok := r.listOf(t)
	require.True(t, ok)
	after, ok := r.read(t, "uid-top")
	require.True(t, ok)
	require.NotEmpty(t, after.Picks)
	assertInListOrder(t, rec, pickIDs(after.Picks))
	for i, p := range after.Picks {
		assert.Equal(t, i+1, p.Rank)
		require.NotNil(t, p.Parts)
	}
	assert.Equal(t, rt.Now, after.BuiltAt)
	assert.Equal(t, rt.Account, after.Account)
	require.NotEmpty(t, after.Rows)
	assert.Equal(t, "next", after.Rows[0].Key)
	for _, row := range after.Rows {
		assert.GreaterOrEqual(t, len(row.Picks), recommend.MinRowPicks)
		for _, id := range pickIDs(row.Picks) {
			assert.NotContains(t, pickIDs(after.Picks), id, "Top picks' titles are on no other row")
		}
	}

	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	for _, row := range after.Rows {
		kept := mem.Rows["uid-top"][row.Key]
		require.Len(t, kept, len(row.Picks), row.Key)
		assert.Equal(t, rt.Now, kept[0].AddedAt)
		assert.Equal(t, rec.Source, kept[0].Source)
	}
	require.Len(t, mem.Rows["uid-top"]["top"], len(after.Picks))
	assert.Equal(t, rec.Source, mem.Rows["uid-top"]["top"][0].Source)
}

func TestASettleNeedsNoAnswerOfTheModel(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(6, rt.Account)))
	p, ok := r.read(t, "uid-top")
	require.True(t, ok)
	assert.NotEmpty(t, p.Picks)
	assert.NotEmpty(t, p.Rows)
	assert.Empty(t, p.Model, "no model answered")
}

func TestAPersonWhoIsNotManagedIsGivenAListAndNoRows(t *testing.T) {
	r := settleNew(t, false, rt.Loved()...)
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(6, rt.Account)))
	rec, ok := r.listOf(t)
	require.True(t, ok)
	assert.NotEmpty(t, rec.Entries)
	_, ok = r.read(t, "uid-top")
	assert.False(t, ok, "no picks and no rows")
	mem, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.Empty(t, mem.Rows)
}

func TestACollectionThatAsksForNoRowsHasNoneAndOneForSeveralPeopleIsLeftAlone(t *testing.T) {
	for name, task := range map[string]recommend.Settle{
		"one row":      settleTask(1, rt.Account),
		"two people":   settleTask(6, rt.Account, 99),
		"someone else": settleTask(6, 99),
	} {
		t.Run(name, func(t *testing.T) {
			r := settleNew(t, true, rt.Loved()...)
			r.answer(t, "uid-top", settleTop(t)...)
			require.NoError(t, r.settler.Settle(t.Context(), task))
			p, _ := r.read(t, "uid-top")
			assert.Empty(t, p.Rows)
		})
	}
}

func TestASettleAfterAWatchDropsTheTitleWithNoModelAndKeepsTheModelsOrder(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	r.answer(t, "uid-top", settleTop(t)...)
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))
	first, _ := r.read(t, "uid-top")
	require.Equal(t, "next", first.Rows[0].Key)
	var ids []string
	for _, p := range first.Rows[0].Picks {
		ids = append(ids, recommend.TitleID(p.Kind, p.TmdbID))
	}
	require.GreaterOrEqual(t, len(ids), 6)

	// The model ordered the row: the first four reversed, with its reasons.
	chosen := []string{ids[3], ids[2], ids[1], ids[0]}
	mod := rows.Modelled{}
	row := first.Rows[0]
	var picks []recommend.Pick
	for _, id := range chosen {
		for _, p := range first.Rows[0].Picks {
			if recommend.TitleID(p.Kind, p.TmdbID) == id {
				p.Reason = "model " + id
				picks = append(picks, p)
			}
		}
		mod.Mark("next", id)
	}
	row.Picks = picks
	_, err := r.memory.Update(t.Context(), rt.Account, func(m *memory.Record) error {
		rows.Remember(m, "uid-top", rows.Result{Rows: []recommend.Row{row}}, mod, rt.Now)
		return nil
	})
	require.NoError(t, err)

	// One of the model's titles is watched; the next settle drops it and
	// asks no model.
	ws := append(rt.Loved(), rt.Watch{ID: chosen[1], DaysAgo: 0.5, Rating: 8})
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, ws...)}
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))
	second, _ := r.read(t, "uid-top")
	require.Equal(t, "next", second.Rows[0].Key)
	var got []string
	for _, p := range second.Rows[0].Picks {
		got = append(got, recommend.TitleID(p.Kind, p.TmdbID))
	}
	// What of the model's titles the planner still forms stays in the
	// model's order at the front, with its reason; the rest is the planner's.
	var kept []string
	for _, id := range got {
		if slices.Contains(chosen, id) {
			kept = append(kept, id)
		}
	}
	var wantKept []string
	for _, id := range chosen {
		if slices.Contains(kept, id) {
			wantKept = append(wantKept, id)
		}
	}
	require.NotEmpty(t, kept)
	assert.Equal(t, wantKept, kept)
	assert.Equal(t, kept, got[:len(kept)], "the model's titles come first")
	assert.NotContains(t, got, chosen[1])
	assert.Equal(t, "model "+kept[0], second.Rows[0].Picks[0].Reason)
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var out dto.Metric
	require.NoError(t, c.Write(&out))
	return out.GetCounter().GetValue()
}

// TestASettleHoldsSomethingDifferentToItsOwn: the settler forms the rows
// beside it and was not told of it, so it takes off it what one of those
// rows now holds and what they watched, counts the watch once, and keeps
// the memory's row in step.
func TestASettleHoldsSomethingDifferentToItsOwn(t *testing.T) {
	r := settleNew(t, true, rt.Loved()...)
	r.answer(t, "uid-top", settleTop(t)...)
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))
	first, _ := r.read(t, "uid-top")
	require.NotEmpty(t, first.Rows)

	held := map[string]bool{}
	for _, p := range first.Picks {
		held[recommend.TitleID(p.Kind, p.TmdbID)] = true
	}
	for _, row := range first.Rows {
		for _, p := range row.Picks {
			held[recommend.TitleID(p.Kind, p.TmdbID)] = true
		}
	}
	prof := rt.Profile(true, nil, rt.Loved()...)
	// Comedies: nothing this person watches forms a row of them.
	var free []recommend.Title
	for i := 5; len(free) < 5; i++ {
		ti, ok := prof.Title(rt.ID("comedy", i))
		require.True(t, ok)
		if !held[ti.ID] && !prof.Seen(ti.ID) {
			free = append(free, ti)
		}
	}
	onRow := first.Rows[0].Picks[0]
	far := recommend.Row{Kind: recommend.RowFar, Key: recommend.FarKey, Title: "Something different", Picks: []recommend.Pick{onRow}}
	mem := []memory.Pick{{ID: recommend.TitleID(onRow.Kind, onRow.TmdbID), AddedAt: rt.Now}}
	for _, ti := range free {
		far.Picks = append(far.Picks, recommend.Pick{Kind: ti.Kind, Title: ti.Title, TmdbID: ti.TmdbID, Reason: "far"})
		mem = append(mem, memory.Pick{ID: ti.ID, Reason: "far", AddedAt: rt.Now})
	}
	_, err := recommend.UpdatePicks(t.Context(), r.picks, "uid-top", func(p *recommend.Picks) error {
		p.Far = &far
		return nil
	})
	require.NoError(t, err)
	_, err = r.memory.Update(t.Context(), rt.Account, func(m *memory.Record) error {
		m.SetRow("uid-top", recommend.FarKey, mem)
		return nil
	})
	require.NoError(t, err)

	// They watch one of its titles, and think little of it: a comedy they
	// liked would put the others on Up next, which takes them from here.
	ws := append(rt.Loved(), rt.Watch{ID: free[0].ID, DaysAgo: 0.5, Rating: 2})
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, ws...)}
	counted := counterValue(t, metrics.RecommendPicksWatchedTotal.WithLabelValues("far", "none"))
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))

	want := []string{free[1].ID, free[2].ID, free[3].ID, free[4].ID}
	got, _ := r.read(t, "uid-top")
	require.NotNil(t, got.Far, "four titles of its own are still a row")
	var ids []string
	for i, p := range got.Far.Picks {
		ids = append(ids, recommend.TitleID(p.Kind, p.TmdbID))
		assert.Equal(t, i+1, p.Rank)
	}
	assert.Equal(t, want, ids, "less the title Up next holds and the one they watched")
	rec, _, err := r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	var kept []string
	for _, p := range rec.Rows["uid-top"][recommend.FarKey] {
		kept = append(kept, p.ID)
	}
	assert.Equal(t, want, kept, "and the memory's row is the picks record's")
	assert.InDelta(t, counted+1, counterValue(t, metrics.RecommendPicksWatchedTotal.WithLabelValues("far", "none")), 1e-9)

	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))
	assert.InDelta(t, counted+1, counterValue(t, metrics.RecommendPicksWatchedTotal.WithLabelValues("far", "none")), 1e-9,
		"the watch is counted by one settle")

	// A second watch leaves three: no row.
	ws = append(ws, rt.Watch{ID: free[1].ID, DaysAgo: 0.2, Rating: 2})
	r.settler.Profiles = settleProfiles{rt.Profile(true, nil, ws...)}
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(3, rt.Account)))
	got, _ = r.read(t, "uid-top")
	assert.Nil(t, got.Far)
	rec, _, err = r.memory.Read(t.Context(), rt.Account)
	require.NoError(t, err)
	assert.NotContains(t, rec.Rows["uid-top"], recommend.FarKey)
}
