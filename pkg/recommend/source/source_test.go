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

package source

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

type rows map[int][]linear.Neighbor

func table(t *testing.T, name string, n int, r rows) *linear.Table {
	t.Helper()
	all := make([][]linear.Neighbor, n)
	for i, row := range r {
		all[i] = row
	}
	out, err := linear.NewTable(name, 8, all)
	require.NoError(t, err)
	return out
}

// model has TMDB ids 1 to n; a position in cold has no crowd row.
func model(t *testing.T, n int, cold []int, tables ...*linear.Table) *linear.Model {
	t.Helper()
	ids, likes := make([]int32, n), make([]uint32, n)
	for i := range ids {
		ids[i], likes[i] = int32(i+1), 100
	}
	for _, i := range cold {
		likes[i] = 0
	}
	m, err := linear.New(time.Unix(1, 0), ids, likes, tables...)
	require.NoError(t, err)
	return m
}

func film(id int64) recommend.Title {
	return recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id, Title: "Film",
	}
}

func films(n int) []recommend.Title {
	out := make([]recommend.Title, n)
	for i := range out {
		out[i] = film(int64(i + 1))
	}
	return out
}

func mask(n int, at ...int) []bool {
	m := make([]bool, n)
	for _, i := range at {
		m[i] = true
	}
	return m
}

func TestRankFusion(t *testing.T) {
	for _, tc := range []struct {
		name string
		h    int
	}{{"three positives", 3}, {"forty positives", 40}} {
		t.Run(tc.name, func(t *testing.T) {
			// The positives are 0..h-1, then one with no row, then the
			// candidates a, b, c and d (d with no row).
			h := tc.h
			norow, a, b, c, d := h, h+1, h+2, h+3, h+4
			n := h + 5
			ease := table(t, linear.EASE, n, rows{
				0:     {{Index: uint32(a), Weight: 1}, {Index: uint32(d), Weight: 0.7}, {Index: uint32(b), Weight: 0.5}},
				norow: {{Index: uint32(c), Weight: 9}},
			})
			walk := table(t, linear.Walk, n, rows{0: {{Index: uint32(b), Weight: 2}, {Index: uint32(c), Weight: 1}}})
			l := NewLibrary(model(t, n, []int{norow, d}, ease, walk), recommend.KindMovie, films(n), time.Time{})
			positives := []int{norow}
			for i := range h {
				positives = append(positives, i)
			}
			v := l.Gather(DefaultOptions(), Person{Positives: positives, Candidates: mask(n, a, b, c, d)}, l.NewScratch())

			require.True(t, v.HasCrowd)
			assert.Len(t, v.WithRow, h)
			assert.Len(t, v.Positives, h+1)
			share := float64(h) / float64(h+10)
			// EASE ranks a, b (d has no row, and the row of a positive with
			// none is not scored); the walk ranks b, c.
			assert.InDelta(t, share/61, v.Crowd[a], 1e-7)
			assert.InDelta(t, share/62+(1-share)/61, v.Crowd[b], 1e-7)
			assert.InDelta(t, (1-share)/62, v.Crowd[c], 1e-7)
			assert.Zero(t, v.Crowd[d])
			assert.Equal(t, []int32{1, 2, 0, 0}, []int32{v.EaseRank[a], v.EaseRank[b], v.EaseRank[c], v.EaseRank[d]})
			assert.Equal(t, []int32{0, 1, 2, 0}, []int32{v.WalkRank[a], v.WalkRank[b], v.WalkRank[c], v.WalkRank[d]})
		})
	}
}

func TestOnlyTheFirstDepthAreRanked(t *testing.T) {
	ease := table(t, linear.EASE, 4, rows{0: {{Index: 1, Weight: 3}, {Index: 2, Weight: 2}, {Index: 3, Weight: 1}}})
	l := NewLibrary(model(t, 4, nil, ease), recommend.KindMovie, films(4), time.Time{})
	o := DefaultOptions()
	o.Depth = 2
	v := l.Gather(o, Person{Positives: []int{0}, Candidates: mask(4, 1, 2, 3)}, l.NewScratch())
	assert.Equal(t, []int32{0, 1, 2, 0}, v.EaseRank)
	assert.Zero(t, v.Crowd[3])
	assert.False(t, v.HasContent, "the model has no content table")
}

func TestASourceWithNothingSaysSo(t *testing.T) {
	ease := table(t, linear.EASE, 3, rows{0: {{Index: 2, Weight: 1}}})
	content := table(t, linear.Content, 3, rows{0: {{Index: 2, Weight: 0.5}}, 1: {{Index: 2, Weight: 0.25}}})
	l := NewLibrary(model(t, 3, []int{0, 1}, ease, content), recommend.KindMovie, films(3), time.Time{})
	s := l.NewScratch()
	v := l.Gather(DefaultOptions(), Person{Positives: []int{1, 0}, Candidates: mask(3, 2)}, s)
	assert.False(t, v.HasCrowd, "no positive has a row")
	require.True(t, v.HasContent)
	assert.InDelta(t, 0.75, v.Content[2], 1e-7, "content sums over every positive")
	v = l.Gather(DefaultOptions(), Person{Candidates: mask(3, 2)}, s)
	assert.False(t, v.HasCrowd)
	assert.False(t, v.HasContent)
	assert.Zero(t, v.Content[2], "the scratch is cleared")
}

func TestTopAgainstASort(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		n := 1 + rng.IntN(80)
		values, allowed := make([]float32, n), make([]bool, n)
		for i := range values {
			values[i], allowed[i] = float32(rng.IntN(6)), rng.IntN(5) > 0
		}
		depth := rng.IntN(90)
		var want []int
		for i, v := range values {
			if allowed[i] && v > 0 {
				want = append(want, i)
			}
		}
		slices.SortStableFunc(want, func(a, b int) int { return int(values[b] - values[a]) })
		want = want[:min(depth, len(want))]
		var got []int
		for _, k := range Top(values, allowed, depth, nil, true) {
			got = append(got, Position(k))
		}
		require.True(t, slices.Equal(want, got), "values %v depth %d: want %v, got %v", values, depth, want, got)
		unsorted := Top(values, allowed, depth, nil, false)
		slices.Sort(unsorted)
		for q, k := range unsorted {
			require.Equal(t, want[q], Position(k))
		}
	}
}

func TestLibrary(t *testing.T) {
	m := model(t, 5, []int{4})
	titles := films(3)
	titles[0].Votes, titles[0].Franchise, titles[0].Year = 0, "Saga", 2023
	titles[1].Votes, titles[1].Franchise, titles[1].Year = 9, "Saga", 2024
	titles[2].Votes, titles[2].Year = 99, 1999
	titles = append(titles, recommend.Title{Kind: recommend.KindSeries, TmdbID: 4, Votes: 1e6})
	l := NewLibrary(m, recommend.KindMovie, titles, time.Date(2023, 10, 12, 0, 0, 0, 0, time.UTC))

	assert.InDeltaSlice(t, []float32{0, 0.5, 1, 0, 0},
		[]float32{l.PriorValue(0), l.PriorValue(1), l.PriorValue(2), l.PriorValue(3), l.PriorValue(4)}, 1e-6)
	assert.Equal(t, l.Franchise(0), l.Franchise(1))
	assert.Equal(t, int32(-1), l.Franchise(2))
	assert.False(t, l.Newer(0))
	assert.True(t, l.Newer(1))
	_, ok := l.Title(3)
	assert.False(t, ok, "a title of another kind")
	assert.True(t, l.HasRow(3))
	assert.False(t, l.HasRow(4))
	assert.Equal(t, "m2", l.TitleID(1))
	_, ok = l.Position("s2")
	assert.False(t, ok)
	assert.False(t, NewLibrary(m, recommend.KindMovie, titles, time.Time{}).Newer(1), "no dataset")
}

func TestPersonFromAndTheFallbacks(t *testing.T) {
	titles := films(6)
	titles[2].Genres, titles[2].Rating = []string{"Western"}, 6
	titles[3].Keywords, titles[3].Rating = []string{"western"}, 8
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	titles[2].AddedAt, titles[3].AddedAt = day.Add(time.Hour), day
	titles[4].Votes = 50
	l := NewLibrary(model(t, 6, []int{1}), recommend.KindMovie, titles, time.Time{})

	w := func(id string, c recommend.Class) recommend.Weighted { return recommend.Weighted{ID: id, Class: c} }
	p, h := l.PersonFrom([]recommend.Weighted{
		w("m2", recommend.ClassWanted), w("m1", recommend.ClassLoved), w("m1", recommend.ClassWatched),
		w("m5", recommend.ClassSeen), w("m6", recommend.ClassDisliked), w("m99", recommend.ClassDropped),
		w("s3", recommend.ClassLiked), w("m77", recommend.ClassLiked),
	}, []string{"m3", "m4", "m5", "s1", "m42"}, []string{"Westerns"})
	assert.Equal(t, []int{0, 1}, p.Positives)
	assert.Equal(t, History{Positive: 2, WithRow: 1, Negative: 2}, h)
	assert.Equal(t, mask(6, 2, 3, 4), p.Candidates)
	assert.Equal(t, mask(6, 2, 3), p.Declared)

	out := make([]float32, 6)
	l.DeclaredOrder(p.Declared, p.Candidates, out)
	assert.InDeltaSlice(t, []float32{-1, -1, 7.0 / 11, 9.0 / 11, -1, -1}, out, 1e-6)
	l.ArrivalsOrder(p.Candidates, out)
	assert.InDeltaSlice(t, []float32{-1, -1, 1, 0.5, 0, -1}, out, 1e-6)
	l.PopularOrder(p.Candidates, out)
	assert.InDeltaSlice(t, []float32{-1, -1, 0, 0, 1, -1}, out, 1e-6)

	p, _ = l.PersonFrom(nil, nil, []string{"nothing here"})
	assert.Nil(t, p.Declared)
}

// A finished play or a mark is a positive once the ledger's weight has faded
// to seen; a rating speaks alone, and a title not finished is read.
func TestPersonFromAFadedPlayIsAPositive(t *testing.T) {
	l := NewLibrary(model(t, 4, nil), recommend.KindMovie, films(4), time.Time{})
	p, h := l.PersonFrom([]recommend.Weighted{
		{ID: "m1", Class: recommend.ClassSeen, Finished: true},
		{ID: "m2", Class: recommend.ClassSeen, Finished: true, Rated: true},
		{ID: "m3", Class: recommend.ClassSeen},
		{ID: "m4", Class: recommend.ClassDropped, Finished: true},
	}, nil, nil)
	assert.Equal(t, []int{0}, p.Positives)
	assert.Equal(t, History{Positive: 1, WithRow: 1, Negative: 1}, h)
}

func TestDeclaredMasks(t *testing.T) {
	titles := films(3)
	titles[0].Rating, titles[1].Rating = 6, 8
	l := NewLibrary(model(t, 3, nil), recommend.KindMovie, titles, time.Time{})
	p, _ := l.PersonFrom(nil, []string{"m1", "m2"}, []string{"nothing here"})
	require.Nil(t, p.Declared)

	for _, tc := range []struct {
		name     string
		declared []bool
		want     []float32 // nil: it panics
	}{
		{"none matched", p.Declared, []float32{-1, -1, -1}},
		{"a match", mask(3, 1), []float32{-1, 9.0 / 11, -1}},
		{"too short", mask(2, 1), nil},
		{"too long", mask(4, 1), nil},
		{"empty, not nil", []bool{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := make([]float32, 3)
			order := func() { l.DeclaredOrder(tc.declared, p.Candidates, out) }
			person := Person{Candidates: p.Candidates, Declared: tc.declared}
			gather := func() { l.Gather(DefaultOptions(), person, l.NewScratch()) }
			if tc.want == nil {
				assert.PanicsWithValue(t, "source: a slice is not Len long", order)
				assert.PanicsWithValue(t, "source: the declared mask is not Len long", gather)
				return
			}
			require.NotPanics(t, order)
			assert.InDeltaSlice(t, tc.want, out, 1e-6)
			assert.NotPanics(t, gather)
		})
	}
}
