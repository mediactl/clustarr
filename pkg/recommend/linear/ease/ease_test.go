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

package ease_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
)

// Two people, one who liked {0,1} and one who liked {1,2}, give this G:
//
//	G = | 1 1 0 |            G + 1 I = | 2 1 0 |
//	    | 1 2 1 |                      | 1 3 1 |
//	    | 0 1 1 |                      | 0 1 2 |
//
// det = 2(3*2-1) - 1(1*2-0) = 8. The cofactors, the matrix being symmetric:
// C00 = 5, C01 = -2, C02 = 1, C11 = 4, C12 = -2, C22 = 5, so P = C/8.
// B[i][j] = -P[i][j]/P[j][j]:
//
//	B01 =  2/4 = .5    B02 = -1/5 = -.2
//	B10 =  2/5 = .4    B12 =  2/5 = .4
//	B20 = -1/5 = -.2   B21 =  2/4 = .5
func people() func(func([]int32) bool) {
	return slices.Values([][]int32{{0, 1}, {1, 2}})
}

func TestSolveByHand(t *testing.T) {
	m, err := gram.Count(3, people())
	require.NoError(t, err)
	require.Equal(t, []float64{1, 1, 0, 1, 2, 1, 0, 1, 1}, m.G)

	b, err := ease.Solve(m, 1)
	require.NoError(t, err)
	assert.Nil(t, m.G, "Solve takes the matrix")
	assert.InDeltaSlice(t, []float64{
		0, .5, -.2,
		.4, 0, .4,
		-.2, .5, 0,
	}, b, 1e-9)
}

func TestRows(t *testing.T) {
	for _, tc := range []struct {
		name     string
		k        int
		minLikes uint32
		want     [][]linear.Neighbor
	}{
		{
			name: "positive weights only", k: 2,
			want: [][]linear.Neighbor{{{Index: 1, Weight: .5}}, {{Index: 0, Weight: .4}, {Index: 2, Weight: .4}}, {{Index: 1, Weight: .5}}},
		},
		{
			name: "truncated, a tie by position", k: 1,
			want: [][]linear.Neighbor{{{Index: 1, Weight: .5}}, {{Index: 0, Weight: .4}}, {{Index: 1, Weight: .5}}},
		},
		{
			name: "under the floor", k: 2, minLikes: 2,
			want: [][]linear.Neighbor{nil, nil, nil},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := gram.Count(3, people())
			require.NoError(t, err)
			got, err := ease.Rows(m, 1, tc.k, tc.minLikes)
			require.NoError(t, err)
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

func TestNotPositiveDefinite(t *testing.T) {
	m := &gram.Matrix{N: 2, G: []float64{0, 1, 1, 0}, Likes: []uint32{1, 1}}
	_, err := ease.Solve(m, 0)
	require.ErrorIs(t, err, ease.ErrNotPositiveDefinite)
}
