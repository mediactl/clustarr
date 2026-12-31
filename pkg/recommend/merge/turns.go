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

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/merge/group"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// turnScratch is the room turns take, made at the first list that takes them:
// most lists take none.
type turnScratch struct {
	grouper         group.Grouper
	items           []int32
	members         []int
	weights, sums   []float32
	values          [group.Max][]float32 // each group's sum, scaled
	owners          []int
	list, reordered []int32
}

// takesTurns says the third line of the join made the list, for a person with
// enough positives to group and a content table to group them by.
func (m *Merger) takesTurns(v source.Values) bool {
	return m.opts.Turns > 0 && !v.HasCrowd && v.HasContent && len(v.Positives) >= m.opts.TurnsMin
}

// turn is section 5.4 step 6, the list of a person the third line of the join
// serves, dealt in turns between their taste groups. The order it deals from is
// not the plain join's: it is that line with the content value of the title's
// best group, PriorContentWeight times the greatest of the groups' scaled
// values plus PriorWeight times the prior (and the declared bonus). The first
// places of that order take turns, each group giving its best title left in
// it, and the whole is placed again so that the franchise cap and the reserved
// places hold. This is what section 9's experiment 8 measured.
//
// No score changes: an entry's Score and Parts stay the plain join's, so Rank
// is the place after the turns and need not follow Score.
//
// The groups are of the person's positives by the content table's likeness. A
// title's group is the one whose titles give it the largest content value, each
// group's scaled over the candidates as the sources' are, so that a large group
// does not win every title by its size.
//
// s.keys is the candidates, as Order made it.
func (m *Merger) turn(in Input, s *Scratch, dst []int32) []int32 {
	t := &s.turns
	n := m.lib.Len()
	if t.sums == nil {
		t.sums = make([]float32, n)
		for g := range t.values {
			t.values[g] = make([]float32, n)
		}
	}
	v := s.values
	model := m.lib.Model()
	content, _ := model.Table(linear.Content)

	t.items = t.items[:0]
	for _, i := range v.Positives {
		t.items = append(t.items, int32(i))
	}
	label := t.grouper.Of(t.items, func(i, j int32) float32 {
		// The table holds a title's nearest alone, so the likeness of a pair
		// is read from whichever of the two rows holds it.
		return max(rowWeight(content, i, j), rowWeight(content, j, i))
	})

	var values [group.Max][]float32
	var sizes [group.Max]int
	groups := 0
	for first := range label {
		t.members, t.weights = t.members[:0], t.weights[:0]
		for k, l := range label {
			if l == first {
				t.members, t.weights = append(t.members, v.Positives[k]), append(t.weights, v.Weights[k])
			}
		}
		if len(t.members) == 0 {
			continue
		}
		clear(t.sums)
		model.Score(linear.Content, t.members, t.weights, t.sums)
		s.scaleKeys = scale(t.sums, in.Candidates, m.opts.ScaleDepth, s.scaleKeys, t.values[groups])
		values[groups], sizes[groups] = t.values[groups], len(t.members)
		groups++
	}

	o := &m.opts
	for k, key := range s.keys {
		i := source.Position(key)
		var best float32
		for _, g := range values[:groups] {
			best = max(best, g[i])
		}
		by := float32(o.PriorContentWeight*best) + float32(o.PriorWeight*m.lib.PriorValue(i))
		if in.Declared != nil && in.Declared[i] {
			by += o.DeclaredBonus
		}
		s.keys[k] = source.Key(by, i)
	}
	slices.Sort(s.keys)
	dst = m.place(s, dst[:0])

	head := dst[:min(o.Turns, len(dst))]
	t.owners = group.Owners(t.owners, head, values[:groups], sizes[:groups])
	t.reordered = group.Turns(t.reordered, head, t.owners, sizes[:groups])
	t.list = append(append(t.list[:0], t.reordered...), dst[len(head):]...)

	// place reads the order of the keys: give it the turned one.
	s.keys = s.keys[:0]
	for _, i := range t.list {
		s.keys = append(s.keys, source.Key(s.scores[i], int(i)))
	}
	return m.place(s, dst[:0])
}

// rowWeight is row i's weight at j, 0 where the row does not hold j.
func rowWeight(t *linear.Table, i, j int32) float32 {
	idx, val := t.Row(int(i))
	for q, w := range val {
		if w == 0 {
			break
		}
		if idx[q] == uint32(j) {
			return w
		}
	}
	return 0
}
