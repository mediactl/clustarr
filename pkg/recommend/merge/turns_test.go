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
	"cmp"
	"encoding/json"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// The taste fixture: positions 0 to 5 are one taste, 6 and 7 another. The
// first's six likes value positions 8 to 27 (the large group's titles) and
// the second's two value 28 to 35 (the small group's), so one sum over all
// eight puts every one of the large group's above every one of the small's.
const (
	tasteTitles = 40
	largeFrom   = 8
	smallFrom   = 28
	smallTo     = 36
)

func tastePositives() []int { return []int{0, 1, 2, 3, 4, 5, 6, 7} }

// tasteContent is the content table. shared says which row holds a pair of
// likes: the likeness is read from either.
func tasteContent(t *testing.T) *linear.Table {
	t.Helper()
	return tasteTable(t, nil, nil)
}

// tasteTable is tasteContent with more titles valued by the large taste's
// likes and by the small's: position to weight.
func tasteTable(t *testing.T, moreLarge, moreSmall map[int]float32) *linear.Table {
	t.Helper()
	r := rows{}
	group := func(likes []int, alike float32, from, to int, more map[int]float32) {
		for _, i := range likes {
			var row []linear.Neighbor
			// Only the earlier like's row holds a pair of likes.
			for _, j := range likes {
				if j > i {
					row = append(row, linear.Neighbor{Index: uint32(j), Weight: alike})
				}
			}
			for j := from; j < to; j++ {
				row = append(row, linear.Neighbor{Index: uint32(j), Weight: float32(100-j) / 100})
			}
			for _, j := range slices.Sorted(maps.Keys(more)) {
				row = append(row, linear.Neighbor{Index: uint32(j), Weight: more[j]})
			}
			slices.SortStableFunc(row, func(a, b linear.Neighbor) int { return cmp.Compare(b.Weight, a.Weight) })
			r[i] = row
		}
	}
	// The pair is the most alike, so it is joined first and stays one of the
	// three groups; the six end as five and one, whose titles the five win.
	group([]int{0, 1, 2, 3, 4, 5}, .5, largeFrom, smallFrom, moreLarge)
	group([]int{6, 7}, 1, smallFrom, smallTo, moreSmall)
	all := make([][]linear.Neighbor, tasteTitles)
	for i, row := range r {
		all[i] = row
	}
	out, err := linear.NewTable(linear.Content, 32, all)
	require.NoError(t, err)
	return out
}

func tasteFilms(change func([]recommend.Title)) []recommend.Title {
	titles := films(make([]int64, tasteTitles)...)
	if change != nil {
		change(titles)
	}
	return titles
}

func tasteInput(positives []int) Input {
	in := everyone(tasteTitles)
	in.Positives = positives
	for _, i := range positives {
		in.Candidates[i] = false
	}
	return in
}

func summed() Options {
	o := DefaultOptions()
	o.Turns = 0
	return o
}

// fromSmall counts the small taste's titles among list.
func fromSmall(list []Entry) int {
	n := 0
	for _, e := range list {
		if _, tmdb, _ := recommend.ParseTitleID(e.ID); tmdb > smallFrom && tmdb <= smallTo {
			n++
		}
	}
	return n
}

func entries(t *testing.T, titles []recommend.Title, o Options, in Input, tables ...*linear.Table) []Entry {
	t.Helper()
	m := New(library(t, titles, lastDay, nil, tables...), o)
	return m.List(in, m.NewScratch())
}

func TestTurnsGiveBothTastesAPlace(t *testing.T) {
	content, titles := tasteContent(t), tasteFilms(nil)
	before := entries(t, titles, summed(), tasteInput(tastePositives()), content)
	after := entries(t, titles, DefaultOptions(), tasteInput(tastePositives()), content)

	assert.Zero(t, fromSmall(before[:10]), "one sum: the large taste alone")
	// Keys (taken+.5)/size: the groups of five likes and of two take the first
	// ten places to the groups large, small, large three times, small, large
	// twice, small, large. The group of one values nothing the group of five
	// does not value as much, and has no title.
	assert.Equal(t, 3, fromSmall(after[:10]))
	assert.Equal(t, "m9", after[0].ID)
	assert.Equal(t, "m29", after[1].ID)

	// No score changes, and the ranks are the places.
	require.Len(t, after, len(before))
	scores := map[string]float64{}
	for _, e := range before {
		scores[e.ID] = e.Score
	}
	for i, e := range after {
		assert.Equal(t, i+1, e.Rank)
		assert.InDelta(t, scores[e.ID], e.Score, 0, e.ID)
	}
}

// Position 36 is valued by both tastes: its plain sum is above position 28's,
// and its value by its best group, the small one, is below. The order dealt
// from is the best group's, so the small group gives position 28 first.
// Positions 37 and 38 hold each group's scale down.
func TestTurnsDealFromTheBestGroupsValue(t *testing.T) {
	content := tasteTable(t,
		map[int]float32{36: .1, 38: .001},
		map[int]float32{36: .5, 37: .01})

	list := entries(t, tasteFilms(nil), DefaultOptions(), tasteInput(tastePositives()), content)

	at := func(id string) Entry {
		i := slices.IndexFunc(list, func(e Entry) bool { return e.ID == id })
		require.GreaterOrEqual(t, i, 0, id)
		return list[i]
	}
	lifted, summed := at("m29"), at("m37")
	require.Greater(t, summed.Score, lifted.Score, "the stored score is the plain join's")
	require.Greater(t, summed.Parts.Content, lifted.Parts.Content)
	assert.Equal(t, 2, lifted.Rank, "the small group's first turn")
	assert.Greater(t, summed.Rank, lifted.Rank)
}

func TestWhoTakesNoTurns(t *testing.T) {
	content := tasteContent(t)
	crowd := func(name string) *linear.Table {
		return table(t, name, tasteTitles, rows{0: nb(8, 1, 9, .5)})
	}
	fallback := tasteInput(tastePositives())
	fallback.Fallback = make([]float32, tasteTitles)
	for i := range fallback.Fallback {
		fallback.Fallback[i] = float32(tasteTitles-i) / tasteTitles
	}
	for name, tc := range map[string]struct {
		in     Input
		tables []*linear.Table
	}{
		"five positives":      {tasteInput([]int{0, 1, 2, 6, 7}), []*linear.Table{content}},
		"a list of the crowd": {tasteInput(tastePositives()), []*linear.Table{crowd(linear.EASE), crowd(linear.Walk), content}},
		"a fallback":          {fallback, []*linear.Table{content}},
		"no content table":    {tasteInput(tastePositives()), nil},
	} {
		t.Run(name, func(t *testing.T) {
			titles := tasteFilms(nil)
			assert.Equal(t,
				entries(t, titles, summed(), tc.in, tc.tables...),
				entries(t, titles, DefaultOptions(), tc.in, tc.tables...))
		})
	}
}

// In a library with a crowd model, a person none of whose positives has a row
// is served by the third line of the join, and takes turns.
func TestTurnsForAPersonTheCrowdCannotSee(t *testing.T) {
	m := New(library(t, tasteFilms(nil), lastDay, tastePositives(),
		table(t, linear.EASE, tasteTitles, nil), tasteContent(t)), DefaultOptions())
	assert.Equal(t, 3, fromSmall(m.List(tasteInput(tastePositives()), m.NewScratch())[:10]))
}

// The turns bring a franchise's titles together; the cap holds after them.
func TestTheFranchiseCapHoldsAfterTurns(t *testing.T) {
	titles := tasteFilms(func(t []recommend.Title) {
		for i := smallFrom; i < smallTo; i++ {
			t[i].Franchise = "Saga"
		}
	})
	list := entries(t, titles, DefaultOptions(), tasteInput(tastePositives()), tasteContent(t))
	for at := range list[:20] {
		assert.LessOrEqual(t, fromSmall(list[at:at+10]), DefaultFranchiseMax, "places from %d", at+1)
	}
}

// A newer title of the small taste takes the tenth place as the list is
// placed. Its group has only three of the first ten places after the turns, and
// gives them to titles it values more, so the turns move it past them; the
// reserved place brings it back.
func TestTheReservedPlaceHoldsAfterTurns(t *testing.T) {
	titles := tasteFilms(func(t []recommend.Title) { t[32].Year = 2025 })
	list := entries(t, titles, DefaultOptions(), tasteInput(tastePositives()), tasteContent(t))
	at := slices.IndexFunc(list, func(e Entry) bool { return e.ID == "m33" })
	assert.Equal(t, 9, at)
}

// No like is like another and each values titles of its own, so which likes
// are grouped together is settled by their order alone: the positives must be
// read in one order, however they arrive.
func TestTurnsSameInputsSameBytes(t *testing.T) {
	r := rows{}
	for i := range 8 {
		for k := range 4 {
			r[i] = append(r[i], linear.Neighbor{Index: uint32(8 + 4*i + k), Weight: float32(9-k-i%3) / 10})
		}
	}
	m := New(library(t, tasteFilms(nil), lastDay, nil, table(t, linear.Content, tasteTitles, r)), DefaultOptions())
	s := m.NewScratch()
	positives := tastePositives()
	weights := []float32{.5, .6, .7, .8, .9, 1, 1.5, 2}
	list := func() string {
		in := tasteInput(positives)
		in.Weights = weights
		b, err := json.Marshal(m.List(in, s))
		require.NoError(t, err)
		return string(b)
	}
	want := list()
	assert.Equal(t, want, list(), "a used scratch")
	rng := rand.New(rand.NewPCG(1, 2))
	for range 10 {
		rng.Shuffle(len(positives), func(i, j int) {
			positives[i], positives[j] = positives[j], positives[i]
			weights[i], weights[j] = weights[j], weights[i]
		})
		assert.Equal(t, want, list())
	}
}

// With its room made, a list with turns allocates nothing.
func TestTurnsAllocateNothing(t *testing.T) {
	m := New(library(t, tasteFilms(nil), lastDay, nil, tasteContent(t)), DefaultOptions())
	s, in := m.NewScratch(), tasteInput(tastePositives())
	order := m.Order(in, s, make([]int32, 0, tasteTitles))
	assert.Zero(t, testing.AllocsPerRun(10, func() { order = m.Order(in, s, order) }))
}

// A share of because is the title's weighted term over the weighted sum, and
// the evidence still counts titles.
func TestBecauseReadsTheWeights(t *testing.T) {
	n := 5
	r := rows{0: nb(4, .5), 1: nb(4, .5)}
	m := New(library(t, films(1, 1, 1, 1, 1), lastDay, nil, table(t, linear.Content, n, r)), DefaultOptions())
	in := person(n, []int{0, 1}, 4)
	in.Weights = []float32{2, .5}

	got := m.List(in, m.NewScratch())

	require.Len(t, got, 1)
	assert.Equal(t, []Because{{ID: "m1", Share: .8}, {ID: "m2", Share: .2}}, got[0].Because)
	assert.Equal(t, 2, got[0].Evidence)
	assert.InDelta(t, .4, got[0].Confidence, 1e-9)
}
