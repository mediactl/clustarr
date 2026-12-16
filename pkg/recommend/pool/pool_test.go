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

package pool_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/pool"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

// cluster names the cluster of a title id: "a1" is cluster "a".
func cluster(id string) string { return id[:1] }

// likeBy is a likeness of within for two titles of a cluster and across for
// the rest.
func likeBy(within, across float64) pool.Like {
	return func(a, b string) float64 {
		if a == b {
			return 1
		}
		if cluster(a) == cluster(b) {
			return within
		}
		return across
	}
}

func item(id string, role recommend.Role, share, pull float64) pool.Item {
	return pool.Item{ID: id, Section: "Movies", Kind: recommend.KindMovie, Role: role, Share: share, Pull: pull}
}

func seeds(ids ...string) []pool.Item {
	var out []pool.Item
	for i, id := range ids {
		out = append(out, item(id, recommend.RoleSeed, 1, float64(100-i)))
	}
	return out
}

func sets(gs []pool.Group) []string {
	var out []string
	for _, g := range gs {
		m := append([]string(nil), g.Members...)
		sort.Strings(m)
		out = append(out, strings.Join(m, ","))
	}
	sort.Strings(out)
	return out
}

// TestJoinAt: §5.3's forming. A title joins the pool it fits at 0.35 or more.
func TestJoinAt(t *testing.T) {
	items := seeds("a1", "a2", "b1")
	tests := []struct {
		across float64
		want   []string
	}{
		{0.34, []string{"a1,a2", "b1"}},
		{0.36, []string{"a1,a2,b1"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.across), func(t *testing.T) {
			got := pool.Form(items, likeBy(0.9, tt.across), pool.Options{Repair: true})
			assert.Equal(t, tt.want, sets(got))
		})
	}
}

// TestMergeAt: standing pools alike at 0.45 become one; at 0.44 they stay.
func TestMergeAt(t *testing.T) {
	items := seeds("a1", "a2", "b1", "b2")
	standing := []pool.Standing{
		{ID: "p1", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"a1", "a2"}},
		{ID: "p2", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"b1", "b2"}},
	}
	tests := []struct {
		across float64
		want   []string
	}{
		{0.44, []string{"a1,a2", "b1,b2"}},
		{0.46, []string{"a1,a2,b1,b2"}},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.across), func(t *testing.T) {
			got := pool.Form(items, likeBy(0.9, tt.across), pool.Options{Standing: standing})
			assert.Equal(t, tt.want, sets(got))
		})
	}
}

// TestSectionAndKindApart: a pool is of one kind in one section.
func TestSectionAndKindApart(t *testing.T) {
	items := []pool.Item{
		item("a1", recommend.RoleSeed, 1, 3), item("a2", recommend.RoleSeed, 1, 2),
		{ID: "a3", Section: "Anime", Kind: recommend.KindMovie, Role: recommend.RoleSeed, Share: 1, Pull: 1},
		{ID: "a4", Section: "Movies", Kind: recommend.KindSeries, Role: recommend.RoleSeed, Share: 1, Pull: 1},
	}
	got := pool.Form(items, likeBy(0.9, 0.9), pool.Options{Repair: true})
	assert.Len(t, got, 3)
	for _, g := range got {
		if len(g.Members) == 2 {
			assert.Equal(t, "Movies", g.Section)
			assert.Equal(t, recommend.KindMovie, g.Kind)
		}
	}
}

// TestRepairKeepsIDs: the weekly repair groups again from nothing and matches
// the standing pools by shared members.
func TestRepairKeepsIDs(t *testing.T) {
	standing := []pool.Standing{
		{ID: "p3", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"a1", "a2", "gone"}},
		{ID: "p7", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"b1", "b2"}},
		{ID: "p9", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"zz"}},
	}
	// a3 is new, c1 is a new taste; b2 has left p7 for nothing (it is no longer watched).
	items := seeds("a1", "a2", "a3", "b1", "c1")
	got := pool.Form(items, likeBy(0.9, 0.1), pool.Options{Repair: true, Standing: standing})
	byID := map[string]string{}
	for _, g := range got {
		m := append([]string(nil), g.Members...)
		sort.Strings(m)
		byID[g.ID] = strings.Join(m, ",")
	}
	assert.Equal(t, "a1,a2,a3", byID["p3"])
	assert.Equal(t, "b1", byID["p7"])
	assert.Equal(t, "c1", byID[""], "a new pool has no id yet")
	assert.NotContains(t, byID, "p9", "a dissolved pool's id is not given to another")
}

// TestIncrementalKeepsTheGrouping: between repairs the standing pools take
// new titles by fit and nothing is regrouped.
func TestIncrementalKeepsTheGrouping(t *testing.T) {
	// a2 sits in p2 though it is cluster a: a regrouping from nothing would put it with a1.
	standing := []pool.Standing{
		{ID: "p1", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"a1"}},
		{ID: "p2", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"b1", "a2"}},
	}
	like := func(a, b string) float64 {
		if a == b {
			return 1
		}
		return 0.2
	}
	items := seeds("a1", "a2", "b1", "a3")
	got := pool.Form(items, like, pool.Options{Standing: standing})
	// a3 fits nothing at 0.35: a pool of its own; the standing ones are as they were.
	assert.ElementsMatch(t, []string{"a1", "a3", "a2,b1"}, sets(got))
	for _, g := range got {
		if len(g.Members) == 2 {
			assert.Equal(t, "p2", g.ID)
		}
	}
}

// TestPins: the model's regroupings stand through a repair.
func TestPins(t *testing.T) {
	items := seeds("a1", "a2", "a3", "b1", "b2")
	like := likeBy(0.9, 0.1)
	opt := func(p ...memory.Pin) pool.Options {
		return pool.Options{Repair: true, Pins: p}
	}
	t.Run("none", func(t *testing.T) {
		assert.Equal(t, []string{"a1,a2,a3", "b1,b2"}, sets(pool.Form(items, like, opt())))
	})
	t.Run("move by a title in the target pool", func(t *testing.T) {
		got := pool.Form(items, like, opt(memory.Pin{Op: memory.PinMove, Title: "a3", To: "b1", At: now}))
		assert.Equal(t, []string{"a1,a2", "a3,b1,b2"}, sets(got))
	})
	t.Run("move by a pool id", func(t *testing.T) {
		standing := []pool.Standing{
			{ID: "p1", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"a1", "a2", "a3"}},
			{ID: "p2", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"b1", "b2"}},
		}
		// Not a repair: the standing ids are carried by the groups.
		got := pool.Form(items, like, pool.Options{Standing: standing, Pins: []memory.Pin{{Op: memory.PinMove, Title: "a3", To: "p2", At: now}}})
		assert.Equal(t, []string{"a1,a2", "a3,b1,b2"}, sets(got))
	})
	t.Run("merge", func(t *testing.T) {
		got := pool.Form(items, like, opt(memory.Pin{Op: memory.PinMerge, Title: "a1", To: "b2", At: now}))
		assert.Equal(t, []string{"a1,a2,a3,b1,b2"}, sets(got))
	})
	t.Run("split takes the titles alike to it at 0.45", func(t *testing.T) {
		// c1 sits with a1..a3 by fit (0.4 to each) but is alike to a3 at 0.9.
		like := func(a, b string) float64 {
			if a == b {
				return 1
			}
			x, y := a, b
			if x > y {
				x, y = y, x
			}
			if x+y == "a3c1" {
				return 0.9
			}
			if cluster(a) == "a" && cluster(b) == "a" || cluster(a) == "c" && cluster(b) == "a" || cluster(b) == "c" && cluster(a) == "a" {
				return 0.4
			}
			return 0.1
		}
		items := seeds("a1", "a2", "a3", "c1")
		assert.Equal(t, []string{"a1,a2,a3,c1"}, sets(pool.Form(items, like, opt())))
		got := pool.Form(items, like, opt(memory.Pin{Op: memory.PinSplit, Title: "a3", Why: "a different taste", At: now}))
		assert.Equal(t, []string{"a1,a2", "a3,c1"}, sets(got))
	})
	t.Run("a pin made before the standing registry was written is not applied again", func(t *testing.T) {
		standing := []pool.Standing{
			{ID: "p1", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"a1", "a2", "a3"}},
			{ID: "p2", Section: "Movies", Kind: recommend.KindMovie, Members: []string{"b1", "b2"}},
		}
		p := memory.Pin{Op: memory.PinMove, Title: "a3", To: "b1", At: now}
		got := pool.Form(items, like, pool.Options{Standing: standing, Pins: []memory.Pin{p}, PinsAfter: now})
		assert.Equal(t, []string{"a1,a2,a3", "b1,b2"}, sets(got))
		got = pool.Form(items, like, pool.Options{Standing: standing, Pins: []memory.Pin{p}, PinsAfter: now.Add(-time.Hour)})
		assert.Equal(t, []string{"a1,a2", "a3,b1,b2"}, sets(got))
	})
}

// TestFit is §5.4's fit, by hand.
func TestFit(t *testing.T) {
	members := []recommend.Member{
		{ID: "s1", Role: recommend.RoleSeed, Share: 1.0},
		{ID: "s2", Role: recommend.RoleSeed, Share: 0.5},
		{ID: "e1", Role: recommend.RoleEdge, Share: 0.2},
	}
	like := func(m map[string]float64) pool.Like {
		return func(a, b string) float64 { return m[b] }
	}
	// (1.0 x 0.8 + 0.5 x 0.2 + 0.2 x 0.5) / 1.7 = 1.0 / 1.7
	l := map[string]float64{"s1": 0.8, "s2": 0.2, "e1": 0.5}
	assert.InDelta(t, 1.0/1.7, pool.FitPlain("c", members, like(l)), 1e-9)
	// Two seeds alike at 0.4 or more: one further, +0.1.
	l2 := map[string]float64{"s1": 0.8, "s2": 0.4, "e1": 0.5}
	assert.InDelta(t, (0.8+0.2+0.1)/1.7+0.1, pool.FitPlain("c", members, like(l2)), 1e-9)
	// A dislike alike at 0.6 and strength 0.5 takes 0.5 x 0.3 = 0.15 off.
	l3 := map[string]float64{"s1": 0.8, "s2": 0.2, "e1": 0.5, "d": 0.6}
	got := pool.Fit("c", members, like(l3), []pool.Dislike{{ID: "d", Strength: 0.5}})
	assert.InDelta(t, 1.0/1.7-0.15, got, 1e-9)
	// A member that is the candidate itself is left out.
	assert.InDelta(t, 0.2, pool.FitPlain("s1", members, func(a, b string) float64 { return 0.2 }), 1e-9)
	assert.InDelta(t, 0.0, pool.FitPlain("c", nil, like(l)), 1e-9)
}

// weighted builds a title's Weighted through the real producers.
func weighted(t *testing.T, tmdb int64, plays int, rating int32, at time.Time) recommend.Weighted {
	t.Helper()
	it := signals.Item{Kind: recommend.KindMovie, TmdbID: tmdb, Title: fmt.Sprint("t", tmdb)}
	id := it.ID()
	in := signals.Input{Items: map[string]signals.Item{id: it}}
	for range plays {
		in.Plays = append(in.Plays, signals.Play{ID: id, At: at})
	}
	if rating > 0 {
		in.Standings = []signals.Standing{{ID: id, Rated: true, Rating: rating, RatedAt: at, Count: int32(plays), LastAt: at}}
	}
	rec := signals.Build(signals.Record{Account: 1}, in, now)
	require.Len(t, rec.Entries, 1)
	sc := taste.NewScale(nil)
	return taste.Settle(rec.Entries[0], taste.Weigh(rec.Entries[0], sc, now), 0, sc, now)
}

// TestFinish: weight, floor and trend of a pool.
func TestFinish(t *testing.T) {
	w := map[string]recommend.Weighted{
		"m1": weighted(t, 1, 1, 10, now), // seed, pull 4
		"m2": weighted(t, 2, 1, 8, now),  // seed, pull 2
		"m3": weighted(t, 3, 1, 6, now),  // edge, pull 0
		"m4": weighted(t, 4, 1, 7, now),  // edge, pull 1
	}
	in := pool.Inputs{
		Weight: func(id string) (recommend.Weighted, bool) { x, ok := w[id]; return x, ok },
		Like:   func(a, b string) float64 { return 0.6 },
	}
	t.Run("a pool of one counts its title at half", func(t *testing.T) {
		p := pool.Finish(pool.Group{Section: "Movies", Kind: recommend.KindMovie, Members: []string{"m1"}}, "p1", in)
		assert.InDelta(t, 2.0, p.Weight, 1e-9) // 4 x (0.5 + 0.5 x 0)
		assert.InDelta(t, 0.30, p.Floor, 1e-9)
	})
	t.Run("members that resemble each other weigh more", func(t *testing.T) {
		p := pool.Finish(pool.Group{Section: "Movies", Kind: recommend.KindMovie, Members: []string{"m1", "m2"}}, "p1", in)
		// each mean likeness 0.6: factor 0.8; (4 + 2) x 0.8 = 4.8
		assert.InDelta(t, 4.8, p.Weight, 1e-9)
		assert.InDelta(t, 4.8, p.MoodWeight, 1e-9, "everything happened today")
		require.Len(t, p.Members, 2)
		assert.Equal(t, "m1", p.Members[0].ID, "the heaviest first")
		assert.InDelta(t, 1.0, p.Members[0].Share, 1e-9)
		assert.InDelta(t, 0.5, p.Members[1].Share, 1e-9)
		assert.InDelta(t, 0.6, p.Members[0].Likeness, 1e-9)
	})
	t.Run("the floor is the mean fit of the edges, at least 0.30", func(t *testing.T) {
		high := in
		high.Like = func(a, b string) float64 { return 0.8 }
		p := pool.Finish(pool.Group{Section: "Movies", Kind: recommend.KindMovie, Members: []string{"m1", "m2", "m3", "m4"}}, "p1", high)
		// an edge's fit: (1.0 x 0.8 + 0.5 x 0.8 + 0.2 x 0.8) / 1.7 = 0.8, plus the
		// further seed at 0.4 or more: one further seed, +0.1.
		assert.InDelta(t, 0.9, p.Floor, 1e-9)
		low := in
		low.Like = func(a, b string) float64 { return 0.1 }
		p = pool.Finish(pool.Group{Section: "Movies", Kind: recommend.KindMovie, Members: []string{"m1", "m2", "m3", "m4"}}, "p1", low)
		assert.InDelta(t, 0.30, p.Floor, 1e-9)
	})
	t.Run("a pool whose mood grew by a third is a trend", func(t *testing.T) {
		g := pool.Group{Section: "Movies", Kind: recommend.KindMovie, Members: []string{"m1", "m2"}}
		for _, tt := range []struct {
			name string
			then float64 // each member's mood pull 30 days ago
			want bool
		}{
			{"nothing before: a new interest", 0, true},
			{"grown by more than a third", 1.5, true}, // then (1.5 + 1.5) x 0.8 = 2.4 against 4.8
			{"steady", 3.0, false},                    // 4.8 against 4.8
			{"bigger before", 5, false},
		} {
			t.Run(tt.name, func(t *testing.T) {
				i := in
				i.ThenMoodPull = func(string) float64 { return tt.then }
				assert.Equal(t, tt.want, pool.Finish(g, "p1", i).Trend)
			})
		}
	})
}
