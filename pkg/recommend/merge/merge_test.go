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

package merge

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

var lastDay = time.Date(2023, 10, 12, 0, 0, 0, 0, time.UTC)

type rows map[int][]linear.Neighbor

func nb(pairs ...float32) []linear.Neighbor {
	var out []linear.Neighbor
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, linear.Neighbor{Index: uint32(pairs[i]), Weight: pairs[i+1]})
	}
	return out
}

func table(tb testing.TB, name string, n int, r rows) *linear.Table {
	tb.Helper()
	all := make([][]linear.Neighbor, n)
	for i, row := range r {
		all[i] = row
	}
	out, err := linear.NewTable(name, 8, all)
	require.NoError(tb, err)
	return out
}

// library has films 1 to len(titles), in model order; a position in cold has
// no crowd row and every other has 100 plus its position likes.
func library(tb testing.TB, titles []recommend.Title, day time.Time, cold []int, tables ...*linear.Table) *source.Library {
	tb.Helper()
	ids, likes := make([]int32, len(titles)), make([]uint32, len(titles))
	for i := range ids {
		ids[i], likes[i] = int32(i+1), uint32(100+i)
	}
	for _, i := range cold {
		likes[i] = 0
	}
	m, err := linear.New(time.Unix(1, 0), ids, likes, tables...)
	require.NoError(tb, err)
	return source.NewLibrary(m, recommend.KindMovie, titles, day)
}

func films(votes ...int64) []recommend.Title {
	out := make([]recommend.Title, len(votes))
	for i, v := range votes {
		id := int64(i + 1)
		out[i] = recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie,
			TmdbID: id, Title: "Film", Votes: v, Year: 2000,
		}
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

func person(n int, positives []int, candidates ...int) Input {
	return Input{Positives: positives, Candidates: mask(n, candidates...)}
}

func TestScale(t *testing.T) {
	for _, tc := range []struct {
		name     string
		positive int
	}{{"more than 200", 250}, {"exactly 200", 200}, {"fewer than 200", 50}} {
		t.Run(tc.name, func(t *testing.T) {
			const n = 300
			values, cand, out := make([]float32, n), make([]bool, n), make([]float32, n)
			for i := range n {
				cand[i] = true
				if i < tc.positive {
					values[i] = float32(1000 - i)
				}
			}
			// One that is no candidate and would be the best.
			values[n-1], cand[n-1] = 5000, false
			scale(values, cand, DefaultScaleDepth, make([]uint64, 0, n), out)
			last := min(tc.positive, 200) - 1
			assert.InDelta(t, 1, out[0], 0)
			assert.Zero(t, out[last], "the last of the best is 0")
			assert.InDelta(t, 1/float64(last), out[last-1], 1e-6)
			assert.InDelta(t, float64(last-10)/float64(last), out[10], 1e-6)
			for i := last + 1; i < n; i++ {
				require.Zero(t, out[i], "position %d", i)
			}
		})
	}
	t.Run("all equal", func(t *testing.T) {
		out := make([]float32, 4)
		scale([]float32{2, 2, 2, 0}, mask(4, 0, 1, 2, 3), 2, nil, out)
		assert.Equal(t, []float32{1, 1, 0, 0}, out)
	})
}

// The join: positions 0 (a positive with a row), 1 (a positive with none),
// then A, B, C with rows and D without. Priors over votes 0, 0, 0, 9, 99,
// 999 are 0, 0, 0, 1/3, 2/3, 1.
func joinLibrary(t *testing.T) *source.Library {
	t.Helper()
	const A, B, C, D = 2, 3, 4, 5
	row := nb(D, 0.6, B, 0.4, A, 0.2)
	return library(t, films(0, 0, 0, 9, 99, 999), time.Time{}, []int{1, D},
		table(t, linear.EASE, 6, rows{0: nb(A, 3, B, 2, C, 1)}),
		table(t, linear.Content, 6, rows{0: row, 1: row}))
}

func TestJoin(t *testing.T) {
	const A, B, C, D = 2, 3, 4, 5
	l := joinLibrary(t)
	m := New(l, DefaultOptions())
	s := m.NewScratch()
	out := make([]float32, 6)
	// EASE ranks A, B, C: the crowd scales to 1, x and 0.
	x := (1.0/62 - 1.0/63) / (1.0/61 - 1.0/63)

	t.Run("a positive with a row", func(t *testing.T) {
		m.Scores(person(6, []int{0}, A, B, C, D), s, out)
		// Content over A, B, D: 0, 0.5, 1.
		assert.InDeltaSlice(t, []float64{
			0, 0,
			0.9*1 + 0.1*0,
			0.9*x + 0.1*0.5,
			0,
			0.5 * (0.85*1 + 0.15*1),
		}, wide(out), 1e-5)
	})
	t.Run("no positive with a row", func(t *testing.T) {
		m.Scores(person(6, []int{1}, A, B, C, D), s, out)
		assert.InDeltaSlice(t, []float64{
			0, 0,
			0,
			0.85/3 + 0.15*0.5,
			0.85 * 2 / 3,
			0.85 + 0.15,
		}, wide(out), 1e-5)
	})
	t.Run("a declared like", func(t *testing.T) {
		in := person(6, []int{0}, A, B, C, D)
		in.Declared = mask(6, C, D, 0)
		m.Scores(in, s, out)
		assert.InDelta(t, 0.05, out[C], 1e-6)
		assert.InDelta(t, 0.55, out[D], 1e-6)
		assert.Zero(t, out[0], "no candidate, no bonus")
	})
	t.Run("a fallback", func(t *testing.T) {
		in := person(6, nil, A, B, C)
		in.Fallback = []float32{0, 0, 0.2, -1, 0.9, 0}
		assert.Equal(t, []int32{C, A}, m.Order(in, s, nil))
	})
	t.Run("a fallback's entries say nothing of the join", func(t *testing.T) {
		// A positive the crowd and the content table both speak for.
		in := person(6, []int{0}, A, B, C)
		joined := m.List(in, s)
		require.NotEmpty(t, joined[0].Because)
		require.Positive(t, joined[0].Parts.Crowd)
		in.Fallback = []float32{0, 0, 0.2, 0.3, 0.9, 0}
		got := m.List(in, s)
		require.Len(t, got, 3)
		for _, e := range got {
			assert.Equal(t, Parts{Prior: e.Parts.Prior}, e.Parts, e.ID)
			assert.Equal(t, []Because{}, e.Because, e.ID)
			assert.Zero(t, e.Evidence, e.ID)
			assert.Zero(t, e.Confidence, e.ID)
		}
	})
}

func wide(in []float32) []float64 {
	out := make([]float64, len(in))
	for i, v := range in {
		out[i] = float64(v)
	}
	return out
}

func TestTiesBreakByID(t *testing.T) {
	m := New(library(t, films(5, 5, 5, 5, 9), time.Time{}, nil), DefaultOptions())
	in := person(5, nil, 3, 1, 4, 0, 2)
	assert.Equal(t, []int32{4, 0, 1, 2, 3}, m.Order(in, m.NewScratch(), nil))
}

// descending is n films whose prior, and so whose place, falls with position.
func descending(n int) []recommend.Title {
	votes := make([]int64, n)
	for i := range votes {
		votes[i] = int64(1000 - i)
	}
	return films(votes...)
}

func everyone(n int) Input {
	in := person(n, nil)
	for i := range in.Candidates {
		in.Candidates[i] = true
	}
	return in
}

func order(t *testing.T, titles []recommend.Title, day time.Time, o Options) []int32 {
	t.Helper()
	m := New(library(t, titles, day, nil), o)
	return m.Order(everyone(len(titles)), m.NewScratch(), nil)
}

func seq(from, to int) []int32 {
	var out []int32
	for i := from; i <= to; i++ {
		out = append(out, int32(i))
	}
	return out
}

func cat(parts ...[]int32) []int32 { return slices.Concat(parts...) }

func TestFranchiseCap(t *testing.T) {
	franchise := func(n int, at ...int) []recommend.Title {
		titles := descending(n)
		for _, i := range at {
			titles[i].Franchise = "Saga"
		}
		return titles
	}
	t.Run("the third moves to the first place where it fits", func(t *testing.T) {
		// 0 and 1 hold places 0 and 1; a window of ten ending at place 10
		// no longer holds place 0, so 2 takes place 10.
		got := order(t, franchise(14, 0, 1, 2), time.Time{}, DefaultOptions())
		assert.Equal(t, cat(seq(0, 1), seq(3, 10), seq(2, 2), seq(11, 13)), got)
	})
	t.Run("a fourth waits for the second window", func(t *testing.T) {
		got := order(t, franchise(16, 0, 1, 2, 3), time.Time{}, DefaultOptions())
		assert.Equal(t, cat(seq(0, 1), seq(4, 11), seq(2, 3), seq(12, 15)), got)
	})
	t.Run("the cap yields when nothing else is left", func(t *testing.T) {
		got := order(t, franchise(4, 0, 1, 2, 3), time.Time{}, DefaultOptions())
		assert.Equal(t, seq(0, 3), got)
	})
	t.Run("the cut is after the cap", func(t *testing.T) {
		o := DefaultOptions()
		o.Cut = 3
		assert.Equal(t, []int32{0, 1, 3}, order(t, franchise(14, 0, 1, 2), time.Time{}, o))
	})
}

func TestReservedPlaces(t *testing.T) {
	newer := func(n int, at ...int) []recommend.Title {
		titles := descending(n)
		for _, i := range at {
			titles[i].Year = 2025
		}
		return titles
	}
	for _, tc := range []struct {
		name   string
		titles []recommend.Title
		day    time.Time
		want   []int32
	}{
		{
			"each of the first two tens takes the best newer title for its last place",
			newer(30, 25, 27, 29), lastDay,
			cat(seq(0, 8), []int32{25}, seq(9, 17), []int32{27}, seq(18, 24), []int32{26, 28, 29}),
		},
		{
			"a ten that holds one already is left alone",
			newer(30, 3, 25), lastDay,
			cat(seq(0, 18), []int32{25}, seq(19, 24), seq(26, 29)),
		},
		{"no newer title", newer(25), lastDay, seq(0, 24)},
		{"no dataset", newer(25, 20), time.Time{}, seq(0, 24)},
		{"a list shorter than ten", newer(5, 4), lastDay, seq(0, 4)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, order(t, tc.titles, tc.day, DefaultOptions()))
		})
	}
	t.Run("the newer title obeys the cap", func(t *testing.T) {
		titles := newer(14, 11, 12)
		for _, i := range []int{0, 1, 11} {
			titles[i].Franchise = "Saga"
		}
		got := order(t, titles, lastDay, DefaultOptions())
		assert.Equal(t, cat(seq(0, 8), []int32{12}, []int32{9, 10, 11, 13}), got)
	})
}

func TestEntries(t *testing.T) {
	// Positives 0 to 3; targets 4 (EASE), 5 (walk only) and 6 (no row).
	const eased, walked, cold = 4, 5, 6
	titles := films(1, 1, 1, 1, 9, 99, 999)
	l := library(t, titles, time.Time{}, []int{cold},
		table(t, linear.EASE, 7, rows{
			0: nb(eased, 6), 1: nb(eased, 3), 2: nb(eased, 0.5), 3: nb(eased, 0.5),
		}),
		table(t, linear.Walk, 7, rows{0: nb(walked, 1), 1: nb(walked, 3)}),
		table(t, linear.Content, 7, rows{2: nb(cold, 0.4), 3: nb(cold, 0.1)}))
	m := New(l, DefaultOptions())
	got := m.List(person(7, []int{3, 2, 1, 0}, eased, walked, cold), m.NewScratch())
	require.Len(t, got, 3)
	byID := map[string]Entry{}
	for i, e := range got {
		assert.Equal(t, i+1, e.Rank)
		byID[e.ID] = e
	}

	e := byID["m5"]
	assert.Equal(t, []Because{{ID: "m1", Share: 0.6}, {ID: "m2", Share: 0.3}}, e.Because, "two are over 10%")
	assert.Equal(t, 4, e.Evidence)
	assert.InDelta(t, 0.571, e.Confidence, 1e-9)
	assert.Equal(t, uint32(104), e.Support)
	assert.Equal(t, 1, e.Parts.Ease)
	assert.Zero(t, e.Parts.Walk)
	assert.Zero(t, e.Parts.Crowd, "the lower of two crowd values scales to 0 and keeps its terms")

	e = byID["m6"]
	assert.Equal(t, []Because{{ID: "m2", Share: 0.75}, {ID: "m1", Share: 0.25}}, e.Because, "EASE has none")
	assert.Equal(t, 2, e.Evidence)
	assert.InDelta(t, 1, e.Parts.Crowd, 0)
	assert.Equal(t, 1, e.Parts.Walk)

	e = byID["m7"]
	assert.Equal(t, []Because{{ID: "m3", Share: 0.8}, {ID: "m4", Share: 0.2}}, e.Because, "content")
	assert.Zero(t, e.Support)
	assert.InDelta(t, 0.4, e.Confidence, 1e-9)
	assert.InDelta(t, 0.5, e.Score, 1e-9)
	assert.Equal(t, Parts{Content: 1, Prior: 1}, e.Parts)

	b, err := json.Marshal(e)
	require.NoError(t, err)
	assert.JSONEq(t, `{"id":"m7","rank":`+string(rune('0'+e.Rank))+`,"score":0.5,"confidence":0.4,
		"parts":{"crowd":0,"ease":0,"walk":0,"content":1,"prior":1},
		"because":[{"id":"m3","share":0.8},{"id":"m4","share":0.2}],"evidence":2,"support":0}`, string(b))
}

func TestBecauseHoldsAtMostThree(t *testing.T) {
	l := library(t, films(1, 1, 1, 1, 1), time.Time{}, nil,
		table(t, linear.EASE, 5, rows{0: nb(4, 4), 1: nb(4, 3), 2: nb(4, 2), 3: nb(4, 2)}))
	m := New(l, DefaultOptions())
	got := m.List(person(5, []int{0, 1, 2, 3}, 4), m.NewScratch())
	require.Len(t, got, 1)
	assert.Equal(t, []Because{{ID: "m1", Share: 0.364}, {ID: "m2", Share: 0.273}, {ID: "m3", Share: 0.182}}, got[0].Because)
}

func TestSameInputsSameBytes(t *testing.T) {
	const n = 60
	rng := rand.New(rand.NewPCG(5, 6))
	random := func(name string) *linear.Table {
		r := rows{}
		for i := range n {
			row := make([]float32, n)
			for range 8 {
				// Few levels, so that scores tie.
				row[rng.IntN(n)] = float32(1+rng.IntN(3)) / 4
			}
			row[i] = 0
			r[i] = linear.Largest(row, 8)
		}
		return table(t, name, n, r)
	}
	titles := descending(n)
	for i := range titles {
		if i%5 == 0 {
			titles[i].Franchise = "Saga"
		}
	}
	m := New(library(t, titles, lastDay, []int{7, 11}, random(linear.EASE), random(linear.Walk), random(linear.Content)), DefaultOptions())
	watched := []recommend.Weighted{
		{ID: "m3", Class: recommend.ClassLoved},
		{ID: "m9", Class: recommend.ClassLiked},
		{ID: "m20", Class: recommend.ClassWatched},
		{ID: "m8", Class: recommend.ClassWanted},
	}
	var candidates []string
	for i := 21; i <= n; i++ {
		candidates = append(candidates, recommend.TitleID(recommend.KindMovie, int64(i)))
	}
	list := func(s *Scratch) string {
		p, _ := m.lib.PersonFrom(watched, candidates, nil)
		b, err := json.Marshal(m.List(Input{Person: p}, s))
		require.NoError(t, err)
		return string(b)
	}
	s := m.NewScratch()
	want := list(s)
	assert.Equal(t, want, list(s), "a used scratch")
	for range 10 {
		rng.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
		rng.Shuffle(len(watched), func(i, j int) { watched[i], watched[j] = watched[j], watched[i] })
		assert.Equal(t, want, list(m.NewScratch()))
	}
}

func TestDigest(t *testing.T) {
	a := DefaultOptions()
	assert.Equal(t, a.Digest(), DefaultOptions().Digest())
	assert.Len(t, a.Digest(), 64)
	for name, change := range map[string]func(*Options){
		"weight": func(o *Options) { o.CrowdWeight = 0.8 },
		"cap":    func(o *Options) { o.FranchiseMax = 3 },
		"source": func(o *Options) { o.Source.Kappa = 20 },
		"cut":    func(o *Options) { o.Cut = 100 },
		"turns":  func(o *Options) { o.Turns = 0 },
		"taste":  func(o *Options) { o.TurnsMin = 10 },
	} {
		b := DefaultOptions()
		change(&b)
		assert.NotEqual(t, a.Digest(), b.Digest(), name)
	}
}

// big is the benchmark's library: 2,200 titles, the walk at 200 neighbours,
// EASE and content at 100, and a person with 40 positives.
func big(tb testing.TB) (*Merger, Input) {
	tb.Helper()
	const n = 2200
	rng := rand.New(rand.NewPCG(7, 8))
	random := func(name string, k int) *linear.Table {
		all := make([][]linear.Neighbor, n)
		for i := range all {
			row := make([]float32, n)
			for _, j := range rng.Perm(n)[:k] {
				row[j] = rng.Float32()
			}
			row[i] = 0
			all[i] = linear.Largest(row, k)
		}
		out, err := linear.NewTable(name, k, all)
		require.NoError(tb, err)
		return out
	}
	titles := descending(n)
	for i := range titles {
		if i%17 == 0 {
			titles[i].Franchise = "Saga"
		}
		if i%23 == 0 {
			titles[i].Year = 2025
		}
	}
	l := library(tb, titles, lastDay, []int{5, 50, 500},
		random(linear.EASE, 100), random(linear.Walk, 200), random(linear.Content, 100))
	in := everyone(n)
	for i := range 40 {
		in.Positives = append(in.Positives, i*31)
		in.Candidates[i*31] = false
	}
	return New(l, DefaultOptions()), in
}

func TestNoAllocations(t *testing.T) {
	m, in := big(t)
	s := m.NewScratch()
	out := make([]float32, len(in.Candidates))
	order := make([]int32, 0, len(in.Candidates))
	assert.Zero(t, testing.AllocsPerRun(10, func() { m.Scores(in, s, out) }))
	assert.Zero(t, testing.AllocsPerRun(10, func() { order = m.Order(in, s, order) }))
	assert.Len(t, order, DefaultCut)
}

func BenchmarkScores(b *testing.B) {
	m, in := big(b)
	s := m.NewScratch()
	out := make([]float32, len(in.Candidates))
	b.ReportAllocs()
	for b.Loop() {
		m.Scores(in, s, out)
	}
}

func BenchmarkOrder(b *testing.B) {
	m, in := big(b)
	s := m.NewScratch()
	order := make([]int32, 0, len(in.Candidates))
	b.ReportAllocs()
	for b.Loop() {
		order = m.Order(in, s, order)
	}
}

func BenchmarkList(b *testing.B) {
	m, in := big(b)
	s := m.NewScratch()
	b.ReportAllocs()
	for b.Loop() {
		m.List(in, s)
	}
}

func TestTheNilAndShortSlicesOfAnInput(t *testing.T) {
	m := New(library(t, films(5, 5, 5), time.Time{}, nil), DefaultOptions())
	s, out := m.NewScratch(), make([]float32, 3)
	for _, tc := range []struct {
		name     string
		declared []bool
		fallback []float32
		panics   string
	}{
		{"neither", nil, nil, ""},
		{"both Len long", make([]bool, 3), make([]float32, 3), ""},
		{"Declared short", make([]bool, 2), nil, "source: the declared mask is not Len long"},
		{"Declared long", make([]bool, 4), nil, "source: the declared mask is not Len long"},
		{"Fallback short", nil, make([]float32, 2), "merge: Fallback is not Len long"},
		{"Fallback long", nil, make([]float32, 4), "merge: Fallback is not Len long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := person(3, nil, 0, 1, 2)
			in.Declared, in.Fallback = tc.declared, tc.fallback
			score := func() { m.Scores(in, s, out) }
			if tc.panics == "" {
				assert.NotPanics(t, score)
				return
			}
			assert.PanicsWithValue(t, tc.panics, score)
		})
	}
}
