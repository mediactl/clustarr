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

package linear

import (
	"cmp"
	"slices"
)

// GetScores is a zeroed buffer of Len values from the model's pool. Give it
// back with PutScores.
func (m *Model) GetScores() *[]float32 {
	if p, ok := m.pool.Get().(*[]float32); ok {
		clear(*p)
		return p
	}
	s := make([]float32, len(m.ids))
	return &s
}

// PutScores returns a buffer of GetScores. The caller keeps no reference.
func (m *Model) PutScores(p *[]float32) {
	if p != nil && len(*p) == len(m.ids) {
		m.pool.Put(p)
	}
}

// Score adds each positive's row of the named table into out, which is Len
// long. positives are positions (Index). weights is a multiplier for each
// positive, or nil for 1 each. It answers false, leaving out as it was, when
// the model has no such table. A position out of range, or weights or out of
// the wrong length, panics.
func (m *Model) Score(table string, positives []int, weights, out []float32) bool {
	m.mustFit(positives, weights)
	if len(out) != len(m.ids) {
		panic("linear: out is not Len long")
	}
	t, ok := m.Table(table)
	if !ok {
		return false
	}
	for p, i := range positives {
		w := float32(1)
		if weights != nil {
			w = weights[p]
		}
		idx, val := t.Row(i)
		val = val[:len(idx)]
		for q, j := range idx {
			out[j] += w * val[q]
		}
	}
	return true
}

func (m *Model) mustFit(positives []int, weights []float32) {
	if weights != nil && len(weights) != len(positives) {
		panic("linear: one weight for each positive")
	}
}

// Share is one positive's part of a title's score.
type Share struct {
	// Position is the positive's position in the model.
	Position int
	// Term is what it adds: its row's weight at the title, times its
	// multiplier.
	Term float32
	// Share is Term over the sum of the terms.
	Share float32
}

// Shares appends to dst the terms that make title j's score in the named
// table, each with its share of their sum, largest first, ties by position.
// A positive that adds nothing has no term. positives and weights are as for
// Score. It answers false when the model has no such table. With room in dst
// it allocates nothing.
func (m *Model) Shares(table string, j int, positives []int, weights []float32, dst []Share) ([]Share, bool) {
	m.mustFit(positives, weights)
	t, ok := m.Table(table)
	if !ok {
		return dst, false
	}
	first := len(dst)
	var sum float32
	for p, i := range positives {
		term := t.weightAt(i, j)
		if weights != nil {
			term *= weights[p]
		}
		if term > 0 {
			dst = append(dst, Share{Position: i, Term: term})
			sum += term
		}
	}
	terms := dst[first:]
	for i := range terms {
		terms[i].Share = terms[i].Term / sum
	}
	slices.SortFunc(terms, func(a, b Share) int {
		if c := cmp.Compare(b.Term, a.Term); c != 0 {
			return c
		}
		return cmp.Compare(a.Position, b.Position)
	})
	return dst, true
}
