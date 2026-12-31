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

// TestATasteIsAnotherConfiguration makes a list of the old numbers stale.
func TestATasteIsAnotherConfiguration(t *testing.T) {
	assert.NotEqual(t, DefaultOptions().Digest(), TasteOptions().Digest())
}
