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

package walk_test

import (
	"math"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
)

// Three people: A liked {0,1}, B liked {0,1,2}, C liked {0}. So d = 2, 3, 1
// and n = 3, 2, 1. The co-occurrences are c01 = (1/2)^a + (1/3)^a (A and B),
// c02 = c12 = (1/3)^a (B), and W[i][j] = c_ij / (n_i^a * n_j^b).
func TestRowsByHand(t *testing.T) {
	people := slices.Values([][]int32{{0, 1}, {0, 1, 2}, {0}})
	pw := math.Pow
	for _, tc := range []struct {
		name        string
		alpha, beta float64
		k           int
		minLikes    uint32
		want        [][]linear.Neighbor
	}{
		{
			// c01 = 5/6, c02 = c12 = 1/3.
			name: "alpha 1 beta 1", alpha: 1, beta: 1, k: 2,
			want: [][]linear.Neighbor{
				{{Index: 1, Weight: 5.0 / 36}, {Index: 2, Weight: 1.0 / 9}},
				{{Index: 2, Weight: 1.0 / 6}, {Index: 0, Weight: 5.0 / 36}},
				{{Index: 1, Weight: 1.0 / 6}, {Index: 0, Weight: 1.0 / 9}},
			},
		},
		{
			name: "the measured parameters, one kept", alpha: 0.6, beta: 0.6, k: 1,
			want: [][]linear.Neighbor{
				// W01 = (.5^.6 + (1/3)^.6) / (3^.6 2^.6) = .4004;
				// W02 = (1/3)^.6 / 3^.6 = .2676.
				{{Index: 1, Weight: float32((pw(.5, .6) + pw(1./3, .6)) / (pw(3, .6) * pw(2, .6)))}},
				// W10 = W01; W12 = (1/3)^.6 / 2^.6 = .3412.
				{{Index: 0, Weight: float32((pw(.5, .6) + pw(1./3, .6)) / (pw(3, .6) * pw(2, .6)))}},
				// W21 = (1/3)^.6 / 2^.6 = .3412; W20 = .2676.
				{{Index: 1, Weight: float32(pw(1./3, .6) / pw(2, .6))}},
			},
		},
		{
			name: "a title under the floor", alpha: 1, beta: 1, k: 2, minLikes: 2,
			want: [][]linear.Neighbor{{{Index: 1, Weight: 5.0 / 36}}, {{Index: 0, Weight: 5.0 / 36}}, nil},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, err := gram.Walk(3, tc.alpha, people)
			require.NoError(t, err)
			got := walk.Rows(w, tc.beta, tc.k, tc.minLikes)
			require.Len(t, got, 3)
			for i := range got {
				require.Len(t, got[i], len(tc.want[i]), "row %d", i)
				for q, e := range got[i] {
					assert.Equal(t, tc.want[i][q].Index, e.Index, "row %d entry %d", i, q)
					assert.InDelta(t, tc.want[i][q].Weight, e.Weight, 1e-6, "row %d entry %d", i, q)
				}
			}
		})
	}
}

func TestWeightIsRows(t *testing.T) {
	people := [][]int32{{0, 1, 2}, {0, 1}, {0, 2}, {0}, {1, 2}}
	w, err := gram.Walk(4, walk.Alpha, slices.Values(people))
	require.NoError(t, err)
	rows := walk.Rows(w, walk.Beta, 4, 0)
	for i, row := range rows {
		for _, e := range row {
			assert.InDelta(t, e.Weight, walk.Weight(w, walk.Beta, i, int(e.Index)), 0)
		}
	}
	assert.NotZero(t, walk.Weight(w, walk.Beta, 0, 1))
	assert.Zero(t, walk.Weight(w, walk.Beta, 0, 3), "no like")
}
