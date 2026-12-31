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

package group

import (
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwners(t *testing.T) {
	// Title 0 is the first group's, 1 ties and goes to the larger, 2 is
	// nobody's.
	values := [][]float32{{1, .5, 0}, {.4, .5, 0}}

	assert.Equal(t, []int{0, 1, -1}, Owners(nil, []int{0, 1, 2}, values, []int{2, 3}))
}

// Groups of six, three and one likes. Their keys (taken+.5)/size are, for the
// first .083, .25, .417, .583, .75, for the second .167, .5, .833 and for the
// third .5: the order of the groups is 0 1 0 0 1 2 0 0 1, the tie at .5 going
// to the larger. Title 17 has no group and stays eighth.
func TestTurns(t *testing.T) {
	list := []int{10, 11, 12, 13, 14, 15, 16, 17, 18, 19}
	owner := []int{0, 0, 0, 0, 1, 1, 2, -1, 0, 1}

	assert.Equal(t, []int{10, 14, 11, 12, 15, 16, 13, 17, 18, 19}, Turns(nil, list, owner, []int{6, 3, 1}))
	dst := make([]int, 0, len(list))
	assert.Zero(t, testing.AllocsPerRun(10, func() { dst = Turns(dst, list, owner, []int{6, 3, 1}) }))
}

func TestGroupByAverageLinkage(t *testing.T) {
	// Likeness in tenths. 0-1 (9) join, then 2-3 (8). Item 4 is 5 alike to 2
	// and 1 to 3, an average of 3 to their group, and 4 alike to 5: it joins
	// 5, where single linkage would have joined it to the group of 2.
	alike := map[[2]int32]float32{{0, 1}: 9, {2, 3}: 8, {2, 4}: 5, {3, 4}: 1, {4, 5}: 4, {0, 4}: 2, {1, 4}: 2}
	var g Grouper
	label := g.Of([]int32{0, 1, 2, 3, 4, 5}, func(i, j int32) float32 {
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
	rng := rand.New(rand.NewPCG(3, 4))
	var g Grouper
	for round := range 200 {
		n := 1 + rng.IntN(25)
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
		for len(groups) > Max {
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
		got := g.Of(items, func(i, j int32) float32 { return sim[int(i)*n+int(j)] })
		require.Equal(t, want, got, "round %d of %d items", round, n)
	}
}
