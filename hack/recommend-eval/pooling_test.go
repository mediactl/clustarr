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

package main

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

func TestPooledValues(t *testing.T) {
	groups := [][]float32{{1, .2, 0}, {.5, .8, 0}, {0, .4, .6}}

	assert.Equal(t, []float32{1, .8, .6}, pooledValues(groups, false))
	// The two greatest: 1 and .5, .8 and .4, .6 and 0.
	assert.InDeltaSlice(t, []float32{.75, .6, .3}, pooledValues(groups, true), 1e-6)
}

func TestOwners(t *testing.T) {
	// Title 0 is the first group's, 1 ties and goes to the larger, 2 is
	// nobody's.
	groups := [][]float32{{1, .5, 0}, {.4, .5, 0}}

	assert.Equal(t, []int{0, 1, -1}, owners([]int{0, 1, 2}, groups, []int{2, 3}))
}

// Groups of six, three and one likes. Their keys (taken+.5)/size are, for the
// first .083, .25, .417, .583, .75, for the second .167, .5, .833 and for the
// third .5: the order of the groups is 0 1 0 0 1 2 0 0 1, the tie at .5 going
// to the larger. Title 17 has no group and stays eighth.
func TestTurns(t *testing.T) {
	list := []int{10, 11, 12, 13, 14, 15, 16, 17, 18, 19}
	owner := []int{0, 0, 0, 0, 1, 1, 2, -1, 0, 1}

	assert.Equal(t, []int{10, 14, 11, 12, 15, 16, 13, 17, 18, 19}, turns(list, owner, []int{6, 3, 1}))
}

func TestChosen(t *testing.T) {
	row := func(short, long float64) []measure.Cell { return []measure.Cell{{NDCG: short}, {NDCG: long}} }

	// The second row's mean is best but it loses .004 at 3 titles; the third
	// loses .002.
	assert.Equal(t, 2, chosen([][]measure.Cell{row(.270, .200), row(.266, .300), row(.268, .230), row(.280, .210)}))
	assert.Zero(t, chosen([][]measure.Cell{row(.270, .200), row(.200, .300)}))
}
