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

// Package group cuts a person's past into taste groups and deals a ranked list
// between them in turns (ADR-0034; the recommendation engine design, sections
// 5.4 step 6 and 9, experiment 8). The list builder, the measuring package and
// the experiment all call it, so what is measured is what ships. It reads no
// model and imports nothing of the engine.
package group

import "slices"

// Max is the most groups a past is cut into.
const Max = 3

// Grouper is one goroutine's room to group a past in. The zero value is ready.
type Grouper struct {
	sim         []float64
	best        []int
	size, label []int
}

// Of cuts items into at most Max groups by average linkage over alike, which
// is how alike two items are, 0 to 1, and symmetric: each item starts alone,
// and the two groups whose items are on average most alike are joined, ties
// going to the earliest, until Max are left. The answer is each item's group,
// named by the position of its earliest item; it is the Grouper's and stands
// until the next call.
func (g *Grouper) Of(items []int32, alike func(i, j int32) float32) []int {
	n := len(items)
	// Grown by hand: append(sim[:0], make(...)...) allocates under -race.
	g.sim = slices.Grow(g.sim[:0], n*n)[:n*n]
	clear(g.sim)
	g.best, g.size, g.label = g.best[:0], g.size[:0], g.label[:0]
	for i := range n {
		g.best, g.size, g.label = append(g.best, -1), append(g.size, 1), append(g.label, i)
		for j := range i {
			v := float64(alike(items[i], items[j]))
			g.sim[i*n+j], g.sim[j*n+i] = v, v
		}
	}
	for i := range n {
		g.nearest(i, n)
	}
	for left := n; left > Max; left-- {
		a := -1
		for i := range n {
			if g.size[i] > 0 && g.best[i] >= 0 && (a < 0 || g.sim[i*n+g.best[i]] > g.sim[a*n+g.best[a]]) {
				a = i
			}
		}
		b := g.best[a]
		na, nb := float64(g.size[a]), float64(g.size[b])
		for k := range n {
			if k != a && k != b && g.size[k] > 0 {
				v := (na*g.sim[a*n+k] + nb*g.sim[b*n+k]) / (na + nb)
				g.sim[a*n+k], g.sim[k*n+a] = v, v
			}
		}
		g.size[a] += g.size[b]
		g.size[b] = 0
		for i := range n {
			if g.label[i] == b {
				g.label[i] = a
			}
		}
		for i := range n {
			switch {
			case g.size[i] == 0:
			case i == a || g.best[i] == a || g.best[i] == b:
				g.nearest(i, n)
			case i < a && (g.sim[i*n+a] > g.sim[i*n+g.best[i]] ||
				(g.sim[i*n+a] == g.sim[i*n+g.best[i]] && a < g.best[i])):
				g.best[i] = a
			}
		}
	}
	return g.label
}

// nearest sets the live group most alike to i among those after it.
func (g *Grouper) nearest(i, n int) {
	g.best[i] = -1
	for j := i + 1; j < n; j++ {
		if g.size[j] > 0 && (g.best[i] < 0 || g.sim[i*n+j] > g.sim[i*n+g.best[i]]) {
			g.best[i] = j
		}
	}
}

// Owners appends to dst[:0], for each title of list, the group whose value for
// it is greatest, ties going to the larger group and then to the earlier; -1
// where no group values it. values has one slice a group, indexed by title,
// and sizes one size a group.
func Owners[T Title](dst []int, list []T, values [][]float32, sizes []int) []int {
	dst = dst[:0]
	for _, i := range list {
		own := -1
		for g := range values {
			v := values[g][i]
			if v <= 0 {
				continue
			}
			if own < 0 || v > values[own][i] || (v == values[own][i] && sizes[g] > sizes[own]) {
				own = g
			}
		}
		dst = append(dst, own)
	}
	return dst
}

// Title is a title as a list names it: its index in each group's values.
type Title interface{ ~int | ~int32 }

// Turns appends to dst[:0] the list, best first, reordered so that its groups
// take turns in proportion to their sizes. A title of no group (owner -1)
// keeps its place. Each other place goes to the group, of those with a title
// left, whose (taken+0.5)/size is least, ties to the larger and then the
// earlier, and takes its best title left. There are at most Max sizes, one
// owner a title of list, and dst must not share list's array. With room in dst
// it allocates nothing.
func Turns[T Title](dst, list []T, owner, sizes []int) []T {
	// next is where each group's best title left is looked for.
	var taken, next [Max]int
	dst = append(dst[:0], list...)
	for k := range dst {
		if owner[k] < 0 {
			continue
		}
		to, least := -1, 0.0
		for g := range sizes {
			for next[g] < len(list) && owner[next[g]] != g {
				next[g]++
			}
			if next[g] == len(list) {
				continue
			}
			key := (float64(taken[g]) + 0.5) / float64(sizes[g])
			if to < 0 || key < least || (key == least && sizes[g] > sizes[to]) {
				to, least = g, key
			}
		}
		dst[k] = list[next[to]]
		taken[to]++
		next[to]++
	}
	return dst
}
