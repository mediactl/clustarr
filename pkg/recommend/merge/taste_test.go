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
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// TestATasteNamesOnlyWhatSpeaksForATitle holds because to the taste: a film
// that lends a title its public and nothing else is not why it is there.
func TestATasteNamesOnlyWhatSpeaksForATitle(t *testing.T) {
	titles := films(10, 10, 10)
	titles[0].Certification, titles[1].Certification, titles[2].Certification = "R", "G", "R"
	crowd := rows{0: nb(2, .4), 1: nb(2, .6)}
	lib := library(t, titles, lastDay, nil, table(t, linear.EASE, 3, crowd), table(t, linear.Content, 3, rows{0: nb(2, .5)}))
	because := func(o Options) (ids []string) {
		m := New(lib, o)
		list := m.List(person(3, []int{0, 1}, 2), m.NewScratch())
		require.Len(t, list, 1)
		for _, b := range list[0].Because {
			ids = append(ids, b.ID)
		}
		return ids
	}
	assert.Equal(t, []string{titles[1].ID, titles[0].ID}, because(DefaultOptions()))
	assert.Equal(t, []string{titles[0].ID}, because(TasteOptions()))
}

// TestATastePlacesANewFilmByWhatItIs holds the join of a film the crowd never
// saw: today's options put the most voted first, a taste the most alike.
func TestATastePlacesANewFilmByWhatItIs(t *testing.T) {
	const loved, seen, famous, alike, other = 0, 1, 2, 3, 4
	lib := library(t, films(100, 100, 100_000, 50, 10), lastDay, []int{famous, alike, other},
		table(t, linear.EASE, 5, rows{loved: nb(seen, .5)}),
		table(t, linear.Content, 5, rows{loved: nb(alike, .6, other, .1)}))
	scores := func(o Options) []float32 {
		m, out := New(lib, o), make([]float32, 5)
		m.Scores(person(5, []int{loved}, seen, famous, alike, other), m.NewScratch(), out)
		return out
	}
	d := scores(DefaultOptions())
	assert.Greater(t, d[famous], d[alike])
	v := scores(TasteOptions())
	assert.Greater(t, v[alike], v[famous])
}

// TestATasteMarksAPoorFilmDown is the owner's yes of 2026-12-31 to a mild
// penalty: the poorly rated film that fits best falls behind the good ones that
// fit about as well, and stays ahead of those that fit far less.
func TestATasteMarksAPoorFilmDown(t *testing.T) {
	const loved, poor, n = 0, 1, 22
	votes := make([]int64, n)
	fits, likes := make([]float32, 0, 2*n), make([]int, 0, n)
	for i := range votes {
		votes[i] = 5_000
		if i != loved {
			fits, likes = append(fits, float32(i), 1-float32(i)/100), append(likes, i)
		}
	}
	titles := films(votes...)
	for i := range titles {
		titles[i].Rating = 7.6
	}
	titles[poor].Rating = 5.5
	wide := func(name string) *linear.Table {
		all := make([][]linear.Neighbor, n)
		all[loved] = nb(fits...)
		tb, err := linear.NewTable(name, n, all)
		require.NoError(t, err)
		return tb
	}
	lib := library(t, titles, lastDay, nil, wide(linear.EASE), wide(linear.Content))
	place := func(o Options) int {
		m := New(lib, o)
		return slices.Index(m.Order(person(n, []int{loved}, likes...), m.NewScratch(), nil), int32(poor))
	}
	assert.Equal(t, 0, place(DefaultOptions()), "the judging of a model reads no rating")
	got := place(TasteOptions())
	assert.Greater(t, got, 2)
	assert.Less(t, got, 12)
}

// TestAPoorRatingCostsNoMoreThanItsMost holds the numbers.
func TestAPoorRatingCostsNoMoreThanItsMost(t *testing.T) {
	kept := func(rating float64, votes int64) float32 {
		titles := films(5_000, 5_000)
		titles[1].Rating, titles[1].Votes = rating, votes
		lib := library(t, titles, lastDay, nil, table(t, linear.EASE, 2, rows{0: nb(1, .5)}))
		score := func(o Options) float32 {
			m, out := New(lib, o), make([]float32, 2)
			m.Scores(person(2, []int{0}, 1), m.NewScratch(), out)
			return out[1]
		}
		without := TasteOptions()
		without.PoorSlope = 0
		return score(TasteOptions()) / score(without)
	}
	assert.InDelta(t, 1, kept(8.5, 50_000), 1e-6, "a good film gains nothing")
	assert.InDelta(t, .8, kept(6, 1_000_000), .001)
	assert.InDelta(t, .7, kept(2, 1_000_000), 1e-6, "never more than the most")
	assert.InDelta(t, 1, kept(0, 0), 1e-6, "no rating is not a poor one")
	assert.Greater(t, kept(4, 5), float32(.98), "five votes are not believed")
}

// TestATasteIsAnotherConfiguration makes a list of the old numbers stale.
func TestATasteIsAnotherConfiguration(t *testing.T) {
	assert.NotEqual(t, DefaultOptions().Digest(), TasteOptions().Digest())
}
