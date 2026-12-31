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

package measure

import (
	"context"
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// likes makes rows for one person: the titles in the order liked.
func likes(person int64, titles ...int32) []Row {
	rows := make([]Row, len(titles))
	for i, title := range titles {
		rows[i] = Row{Person: person, Title: title, Rating: 5, Time: int64(100 + i)}
	}
	return rows
}

func people(rows ...[]Row) []Person {
	return Gather(slices.Values(slices.Concat(rows...)), Thresholds{})
}

func span(from, to int32) []int32 {
	var s []int32
	for i := from; i < to; i++ {
		s = append(s, i)
	}
	return s
}

// byIndex scores item i higher than item i+1.
var byIndex = Model{Name: "by index", Score: func(_ Past, _ []bool, sc []float32) {
	for i := range sc {
		sc[i] = float32(len(sc) - i)
	}
}}

// gain is the discount of a list position counted from one.
func gain(positions ...int) float64 {
	var g float64
	for _, p := range positions {
		g += 1 / math.Log2(float64(p)+1)
	}
	return g
}

func ideal(n int) float64 {
	var g float64
	for p := 1; p <= n; p++ {
		g += gain(p)
	}
	return g
}

func TestGather(t *testing.T) {
	rows := []Row{
		{Person: 2, Title: 9, Rating: 4, Time: 5},
		{Person: 2, Title: 3, Rating: 5, Time: 5},
		{Person: 2, Title: 7, Rating: 4.5, Time: 1},
		{Person: 2, Title: 8, Rating: 3, Time: 2},
		{Person: 2, Title: 6, Rating: 2, Time: 4},
		{Person: 2, Title: 5, Rating: 0.5, Time: 3},
		{Person: 1, Title: 4, Rating: 3.5, Time: 1},
	}
	cases := []struct {
		name       string
		thresholds Thresholds
		want       []Person
	}{
		{name: "defaults", want: []Person{{
			ID:       2,
			Likes:    []Event{{7, 4.5, 1}, {3, 5, 5}, {9, 4, 5}},
			Disliked: []Event{{5, 0.5, 3}, {6, 2, 4}},
		}}},
		{name: "configured", thresholds: Thresholds{Like: 3, Dislike: 0.5}, want: []Person{
			{ID: 1, Likes: []Event{{4, 3.5, 1}}},
			{
				ID:       2,
				Likes:    []Event{{7, 4.5, 1}, {8, 3, 2}, {3, 5, 5}, {9, 4, 5}},
				Disliked: []Event{{5, 0.5, 3}},
			},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Gather(slices.Values(rows), tc.thresholds))
		})
	}
}

func TestIndex(t *testing.T) {
	in := []Person{
		{ID: 1, Likes: []Event{{Item: 30}, {Item: 10}, {Item: 99}}, Disliked: []Event{{Item: 99}, {Item: 20}}},
		{ID: 2, Likes: []Event{{Item: 99}}, Disliked: []Event{{Item: 10}}},
	}
	got := Index(in, func(title int32) (int32, bool) { return title/10 - 1, title != 99 })
	assert.Equal(t, []Person{{ID: 1, Likes: []Event{{Item: 2}, {Item: 0}}, Disliked: []Event{{Item: 1}}}}, got)
	assert.Equal(t, int32(30), in[0].Likes[0].Item, "the input is not changed")
}

func TestSplit(t *testing.T) {
	var all []Person
	for id := range int64(42) {
		all = append(all, Person{ID: id})
	}
	ids := func(p []Person) []int64 {
		var out []int64
		for _, x := range p {
			out = append(out, x.ID)
		}
		return out
	}
	cases := []struct {
		name             string
		mod              int
		test, validation []int64
		train            int
	}{
		{name: "default", mod: 0, test: []int64{0, 20, 40}, validation: []int64{1, 21, 41}, train: 36},
		{name: "ten", mod: 10, test: []int64{0, 10, 20, 30, 40}, validation: []int64{1, 11, 21, 31, 41}, train: 32},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Split(all, tc.mod)
			assert.Equal(t, tc.test, ids(s.Test))
			assert.Equal(t, tc.validation, ids(s.Validation))
			assert.Len(t, s.Train, tc.train)
		})
	}
}

// TestFolds records what a model is told and what it is scored against.
func TestFolds(t *testing.T) {
	// Likes 0..n-1 in order, so the past is a prefix of them.
	cases := []struct {
		name string
		fold Fold
		n    int32
		// scored is false when the history is too short.
		scored bool
		past   []int32
		ndcg   float64
		recall float64
	}{
		{name: "k one short", fold: Fold{K: 3}, n: 12},
		// The ranking is 3, 4, 5, ...: the next ten are 3..12.
		{name: "k just enough", fold: Fold{K: 3}, n: 13, scored: true, past: span(0, 3), ndcg: 1, recall: 1},
		{name: "80% one short", fold: Fold{}, n: 9},
		// Cut after 8 of 10; the last fifth is 8 and 9, ranked first.
		{name: "80% just enough", fold: Fold{}, n: 10, scored: true, past: span(0, 8), ndcg: 1, recall: 1},
		// 13*8/10 rounds down to 10.
		{name: "80% rounds down", fold: Fold{}, n: 13, scored: true, past: span(0, 10), ndcg: 1, recall: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []int32
			m := Model{Name: "spy", Score: func(p Past, ok []bool, sc []float32) {
				seen = slices.Clone(p.Items)
				for _, i := range p.Items {
					assert.False(t, ok[i])
				}
				byIndex.Score(p, ok, sc)
			}}
			r, err := Evaluate(context.Background(), Config{Items: 40, Folds: []Fold{tc.fold}, Workers: 1},
				Sets{Test: people(likes(20, span(0, tc.n)...))}, m)
			require.NoError(t, err)
			got := r.Rows[1].Test[0]
			if !tc.scored {
				assert.Equal(t, Cell{}, got)
				assert.Nil(t, seen)
				return
			}
			assert.Equal(t, 1, got.People)
			assert.Equal(t, tc.past, seen)
			assert.InDelta(t, tc.ndcg, got.NDCG, 1e-12)
			assert.InDelta(t, tc.recall, got.Recall, 1e-12)
		})
	}
}

func TestMetrics(t *testing.T) {
	// k=3 over a universe of 200 ranked by index. The person likes 0, 1, 2,
	// then ten titles of which 4 and 12 are near the top and the rest beyond
	// depth 100, then 3 and 199.
	history := []int32{0, 1, 2, 4, 12, 150, 151, 152, 153, 154, 155, 156, 157, 3, 199}
	cases := []struct {
		name         string
		fold         Fold
		ndcg, recall float64
	}{
		// The list is 3, 4, 5, ...: title 4 is second and 12 tenth. Title 3
		// is liked later but is not one of the next ten. Recall finds 4, 12
		// and 3 of the 12 targets.
		{name: "k=3", fold: Fold{K: 3}, ndcg: gain(2, 10) / ideal(10), recall: 3.0 / 12},
		// Cut after 12 of 15: the targets are 157, 3 and 199. The list is
		// 3, 5, 6, ...: one hit, first.
		{name: "80%", fold: Fold{}, ndcg: gain(1) / ideal(3), recall: 1.0 / 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Evaluate(context.Background(), Config{Items: 200, Folds: []Fold{tc.fold}},
				Sets{Test: people(likes(20, history...))}, byIndex)
			require.NoError(t, err)
			assert.InDelta(t, tc.ndcg, r.Rows[1].Test[0].NDCG, 1e-12)
			assert.InDelta(t, tc.recall, r.Rows[1].Test[0].Recall, 1e-12)
		})
	}
}

func TestRecallCountsAtMostAHundredTargets(t *testing.T) {
	// 3 before the cut and 120 after it, all ranked first: 100 of them fit.
	r, err := Evaluate(context.Background(), Config{Items: 200, Folds: []Fold{{K: 3}}},
		Sets{Test: people(likes(20, span(0, 123)...))}, byIndex)
	require.NoError(t, err)
	assert.InDelta(t, 1, r.Rows[1].Test[0].Recall, 1e-12)
}

func TestLibrary(t *testing.T) {
	// The library is the even items. The odd likes leave the history before
	// it is cut, so the past is 0, 2, 4.
	library := make([]bool, 60)
	for i := 0; i < 60; i += 2 {
		library[i] = true
	}
	history := []int32{1, 0, 3, 2, 5, 4}
	history = append(history, 30, 32, 34, 36, 38, 40, 42, 44, 46, 48, 7)
	var seen []int32
	m := Model{Name: "spy", Score: func(p Past, ok []bool, sc []float32) {
		seen = slices.Clone(p.Items)
		for i := range ok {
			assert.Equal(t, i%2 == 0 && i > 4, ok[i], "item %d", i)
		}
		byIndex.Score(p, ok, sc)
	}}
	r, err := Evaluate(context.Background(),
		Config{Items: 60, Library: library, Folds: []Fold{{K: 3, Library: true}}, Workers: 1},
		Sets{Test: people(likes(20, history...))}, m)
	require.NoError(t, err)
	assert.Equal(t, []int32{0, 2, 4}, seen)
	got := r.Rows[1].Test[0]
	// The list is 6, 8, ..., 28, 30: none of the first ten is liked. All ten
	// targets are within 100.
	assert.Zero(t, got.NDCG)
	assert.InDelta(t, 1, got.Recall, 1e-12)
	assert.Equal(t, 10, got.Cover)
	assert.InDelta(t, 15, got.MeanRank, 1e-12, "6..24 by twos")
}

func TestDislikesStopAtTheCut(t *testing.T) {
	rows := likes(20, span(0, 13)...) // times 100..112; the cut of k=3 is at 102
	rows = append(rows,
		Row{Person: 20, Title: 20, Rating: 1, Time: 50},
		Row{Person: 20, Title: 21, Rating: 1, Time: 102},
		Row{Person: 20, Title: 22, Rating: 1, Time: 103})
	var seen []int32
	m := Model{Name: "spy", Score: func(p Past, _ []bool, _ []float32) {
		for _, e := range p.Disliked {
			seen = append(seen, e.Item)
		}
	}}
	_, err := Evaluate(context.Background(), Config{Items: 30, Folds: []Fold{{K: 3}}},
		Sets{Test: people(rows)}, m)
	require.NoError(t, err)
	assert.Equal(t, []int32{20, 21}, seen)
}

func TestPopularityAndReport(t *testing.T) {
	// Training likes: item 5 three times, item 7 twice, item 9 once. Ties
	// among the rest break by the lower index.
	all := people(
		likes(2, 5, 7, 9), likes(3, 5, 7), likes(4, 5),
		likes(20, 0, 1, 2, 5, 7, 9, 3, 4, 6, 8, 10, 11, 12),
		likes(21, 0, 1, 2, 5, 7, 9, 3, 4, 6, 8, 10, 11, 12),
	)
	sets := Split(all, 0)
	require.Len(t, sets.Train, 3)
	r, err := Evaluate(context.Background(), Config{Items: 30, Folds: []Fold{{K: 3}, {K: 5}, {}}}, sets)
	require.NoError(t, err)
	require.Len(t, r.Rows, 1)
	// k=3: the list is 5, 7, 9, 3, 4, 6, 8, 10, 11, 12, exactly the next ten.
	assert.InDelta(t, 1, r.Rows[0].Test[0].NDCG, 1e-12)
	assert.Equal(t, r.Rows[0].Test, r.Rows[0].Validation)
	want := "model                                  k=3         k=5         80%  cover meanrank val(k=5,80%)\n" +
		"popularity                     1.000/1.000 0.000/0.000 1.000/1.000      0       0  0.000,1.000\n" +
		"  test users in the scenario             1           0           1\n"
	assert.Equal(t, want, r.String())
}

func TestWorkersDoNotChangeTheResult(t *testing.T) {
	var rows []Row
	for p := range int64(300) {
		var titles []int32
		for i := range int32(10 + p%23) {
			titles = append(titles, (int32(p)*7+i*13)%97)
		}
		slices.Sort(titles)
		rows = append(rows, likes(p, slices.Compact(titles)...)...)
	}
	sets := Split(people(rows), 0)
	one, err := Evaluate(context.Background(), Config{Items: 97, Workers: 1}, sets, byIndex)
	require.NoError(t, err)
	many, err := Evaluate(context.Background(), Config{Items: 97, Workers: 8}, sets, byIndex)
	require.NoError(t, err)
	assert.Equal(t, one, many)
}

func TestEvaluateRefuses(t *testing.T) {
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	held := Sets{Test: []Person{{ID: 1, Likes: []Event{{Item: 5}}}}}
	cases := []struct {
		name string
		ctx  context.Context
		cfg  Config
		want string
	}{
		{name: "no universe", cfg: Config{}, want: "universe is empty"},
		{name: "short mask", cfg: Config{Items: 10, Library: make([]bool, 3)}, want: "library mask"},
		{name: "no library", cfg: Config{Items: 10, Folds: []Fold{{Library: true}}}, want: "needs a library"},
		{name: "negative k", cfg: Config{Items: 10, Folds: []Fold{{K: -1}}}, want: "negative K"},
		{name: "item outside", cfg: Config{Items: 5}, want: "outside the universe"},
		{name: "cancelled", ctx: cancelled, cfg: Config{Items: 10}, want: context.Canceled.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			_, err := Evaluate(ctx, tc.cfg, held)
			assert.ErrorContains(t, err, tc.want)
		})
	}
}
