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

func TestChosen(t *testing.T) {
	row := func(short, long float64) []measure.Cell { return []measure.Cell{{NDCG: short}, {NDCG: long}} }

	// The second row's mean is best but it loses .004 at 3 titles; the third
	// loses .002.
	assert.Equal(t, 2, chosen([][]measure.Cell{row(.270, .200), row(.266, .300), row(.268, .230), row(.280, .210)}))
	assert.Zero(t, chosen([][]measure.Cell{row(.270, .200), row(.200, .300)}))
}
