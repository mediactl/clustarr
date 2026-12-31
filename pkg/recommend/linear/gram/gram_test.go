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

package gram_test

import (
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
)

func TestAgainstBruteForce(t *testing.T) {
	const alpha = 0.6
	for _, tc := range []struct {
		name           string
		titles, people int
		most           int
	}{
		{name: "one batch", titles: 17, people: 200, most: 12},
		// More likes than one batch holds.
		{name: "several batches", titles: 60, people: 30000, most: 40},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(1, 2))
			people := make([][]int32, tc.people)
			for u := range people {
				for range rng.IntN(tc.most) {
					// Repeats and any order: a title counts once.
					people[u] = append(people[u], int32(rng.IntN(tc.titles)))
				}
			}
			n := tc.titles
			g := make([]float64, n*n)
			w := make([]float32, n*n)
			likes := make([]uint32, n)
			for _, p := range people {
				set := slices.Clone(p)
				slices.Sort(set)
				set = slices.Compact(set)
				for _, i := range set {
					likes[i]++
					for _, j := range set {
						g[int(i)*n+int(j)]++
						w[int(i)*n+int(j)] += float32(math.Pow(1/float64(len(set)), alpha))
					}
				}
			}
			before := slices.Clone(people[0])

			got, err := gram.Count(n, slices.Values(people))
			require.NoError(t, err)
			assert.Equal(t, g, got.G)
			assert.Equal(t, likes, got.Likes)

			walked, err := gram.Walk(n, alpha, slices.Values(people))
			require.NoError(t, err)
			assert.Equal(t, w, walked.W)
			assert.Equal(t, likes, walked.Likes)
			assert.InDelta(t, alpha, walked.Alpha, 0)
			assert.Equal(t, before, people[0], "the caller's slice is not reordered")
		})
	}
}

func TestLikeOutsideTheTitles(t *testing.T) {
	for _, bad := range []int32{-1, 3} {
		people := slices.Values([][]int32{{0, 1}, {bad, 2}})
		_, err := gram.Count(3, people)
		require.Error(t, err)
		_, err = gram.Walk(3, 0.6, people)
		require.Error(t, err)
	}
}
