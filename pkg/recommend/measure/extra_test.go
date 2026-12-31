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
	"math/rand"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mask(items int, in ...int32) []bool {
	m := make([]bool, items)
	for _, i := range in {
		m[i] = true
	}
	return m
}

// Thirty items, ranked by index. A likes 20-22, then 0, 2, 25-29 and 12-14:
// the ranking is 0-19, 23-29. B likes 0-2, then 3-12: the ranking is 3-29.
func extraFixture() (Config, Sets, *Extra) {
	sets := Sets{Test: people(
		likes(20, slices.Concat([]int32{20, 21, 22, 0, 2}, span(25, 30), span(12, 15))...),
		likes(40, slices.Concat([]int32{0, 1, 2}, span(3, 13))...),
	)}
	band := make([]int8, 30)
	for i := range band {
		band[i] = int8(i / 10)
	}
	x := &Extra{
		Tail:  mask(30, 2, 25, 26, 27, 28, 29),
		Band:  band,
		Bands: 3,
		Sets:  [][]bool{mask(30, 0, 1)},
		// Items of one parity are alike.
		Alike: func(i, j int32) float32 {
			if i%2 == j%2 {
				return 1
			}
			return 0
		},
		Pairs: 5, Seed: 1, PairFold: Fold{K: 3},
	}
	return Config{Items: 30, Folds: []Fold{{K: 3}}, Extra: x}, sets, x
}

func TestExtraByHand(t *testing.T) {
	cfg, sets, _ := extraFixture()
	report, err := Evaluate(context.Background(), cfg, sets, byIndex)
	require.NoError(t, err)
	got := report.Rows[1].Test[0].Extra
	require.NotNil(t, got)

	// A alone has later likes in the tail, six of them: 2 is in the first
	// twenty, all six within a hundred. B has none.
	assert.Equal(t, 1, got.TailPeople)
	assert.InDelta(t, 1.0/6, got.Tail20, 1e-12)
	assert.InDelta(t, 1.0, got.Tail100, 1e-12)
	// Band 0 (0-9): A's likes there are 0 and 2, at places 1 and 3; B's are
	// 3-9, at places 1-7, which is the ideal. Band 1 (10-19): A's are 12-14,
	// none in the first ten; B's are 10-12, at places 8, 9 and 10. Band 2: A's
	// 25-29 are never in the first ten; B has none.
	assert.Equal(t, []int{2, 2, 1}, got.BandPeople)
	assert.InDelta(t, (gain(1, 3)/ideal(2)+1)/2, got.BandNDCG[0], 1e-12)
	assert.InDelta(t, gain(8, 9, 10)/ideal(3)/2, got.BandNDCG[1], 1e-12)
	assert.Zero(t, got.BandNDCG[2])
	// First tens 0-9 and 3-12; first twenties 0-19 and 3-22.
	assert.Equal(t, 13, got.Reach10)
	assert.Equal(t, 23, got.Reach20)
	// Items 0 and 1 take 2 of the 40 places.
	assert.InDelta(t, 0.05, got.SetShare[0], 1e-12)
	// The first twenties share 17 of 23.
	assert.Equal(t, 5, got.Pairs)
	assert.InDelta(t, 17.0/23, got.Overlap, 1e-12)
	// Ten titles of five a parity: 25 of the 45 pairs are unlike.
	assert.InDelta(t, 25.0/45, got.Distance, 1e-12)
	assert.Zero(t, got.Grouped, "three past likes are too few to group")
}

func TestExtraLeavesTheCells(t *testing.T) {
	cfg, sets, _ := extraFixture()
	with, err := Evaluate(context.Background(), cfg, sets, byIndex)
	require.NoError(t, err)
	cfg.Extra = nil
	without, err := Evaluate(context.Background(), cfg, sets, byIndex)
	require.NoError(t, err)

	for r := range with.Rows {
		for f := range with.Rows[r].Test {
			assert.Nil(t, without.Rows[r].Test[f].Extra)
			with.Rows[r].Test[f].Extra = nil
		}
	}
	assert.Equal(t, without, with)
}

// Ten past likes in three decades, five, three and two of them; items of one
// decade are alike and nothing else is.
func TestExtraTastes(t *testing.T) {
	past := []int32{30, 31, 32, 33, 34, 40, 41, 42, 50, 51}
	sets := Sets{Test: people(likes(20, slices.Concat(past, span(60, 70))...))}
	two := Model{Name: "two tastes", Score: func(_ Past, _ []bool, sc []float32) { sc[35], sc[43] = 2, 1 }}
	cfg := Config{Items: 70, Folds: []Fold{{K: 10}}, Extra: &Extra{Alike: func(i, j int32) float32 {
		if i/10 == j/10 {
			return 1
		}
		return 0
	}}}
	report, err := Evaluate(context.Background(), cfg, sets, two, byIndex)
	require.NoError(t, err)

	got := report.Rows[1].Test[0].Extra
	assert.Equal(t, 1, got.Grouped)
	// 35 is nearest the thirties and 43 the forties; 0-7 are like nothing.
	assert.InDelta(t, 2.0, got.Touched, 1e-12)
	assert.InDelta(t, 1.0, got.Two, 1e-12)
	assert.InDelta(t, 0.5, got.Largest, 1e-12)
	// By index the first ten are 0-9, which touch nothing.
	got = report.Rows[2].Test[0].Extra
	assert.Zero(t, got.Touched)
	assert.Zero(t, got.Two)
}

func TestGroupByAverageLinkage(t *testing.T) {
	// Likeness in tenths. 0-1 (9) join, then 2-3 (8). Item 4 is 5 alike to 2
	// and 1 to 3, an average of 3 to their group, and 4 alike to 5: it joins
	// 5, where single linkage would have joined it to the group of 2.
	alike := map[[2]int32]float32{{0, 1}: 9, {2, 3}: 8, {2, 4}: 5, {3, 4}: 1, {4, 5}: 4, {0, 4}: 2, {1, 4}: 2}
	var g grouper
	label := g.group([]int32{0, 1, 2, 3, 4, 5}, func(i, j int32) float32 {
		if i > j {
			i, j = j, i
		}
		return alike[[2]int32{i, j}] / 10
	})

	assert.Equal(t, []int{0, 0, 2, 2, 4, 4}, label)
}

// The group's cache of nearest groups gives what joining the best pair of all
// gives.
func TestGroupAgainstEveryPair(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	var g grouper
	for round := range 200 {
		n := 1 + rng.Intn(25)
		sim := make([]float32, n*n)
		for i := range n {
			for j := range i {
				v := rng.Float32()
				sim[i*n+j], sim[j*n+i] = v, v
			}
		}
		items := make([]int32, n)
		groups := make([][]int, n)
		for i := range n {
			items[i], groups[i] = int32(i), []int{i}
		}
		for len(groups) > tastes {
			a, b, most := -1, -1, -1.0
			for x := range groups {
				for y := x + 1; y < len(groups); y++ {
					var sum float64
					for _, i := range groups[x] {
						for _, j := range groups[y] {
							sum += float64(sim[i*n+j])
						}
					}
					if v := sum / float64(len(groups[x])*len(groups[y])); v > most+1e-9 {
						a, b, most = x, y, v
					}
				}
			}
			groups[a] = append(groups[a], groups[b]...)
			groups = slices.Delete(groups, b, b+1)
		}
		want := make([]int, n)
		for _, members := range groups {
			for _, i := range members {
				want[i] = slices.Min(members)
			}
		}
		got := g.group(items, func(i, j int32) float32 { return sim[int(i)*n+int(j)] })
		require.Equal(t, want, got, "round %d of %d items", round, n)
	}
}
