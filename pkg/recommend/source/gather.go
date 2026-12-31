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

package source

import (
	"cmp"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// The defaults of section 5.3.
const (
	// DefaultKappa is the history at which EASE and the walk have an equal
	// say.
	DefaultKappa = 10
	// DefaultRankOffset is added to a rank before it is turned over.
	DefaultRankOffset = 60
	// DefaultDepth is how much of each table's order is fused.
	DefaultDepth = 200
)

// Options are the sources' numbers.
type Options struct {
	// Kappa sets EASE's share of the fusion, h/(h+Kappa), h the count of the
	// person's positives that have a row.
	Kappa float64 `json:"kappa"`
	// RankOffset is the 60 of 1/(60+rank).
	RankOffset int `json:"rankOffset"`
	// Depth is how many of each table's best candidates are ranked.
	Depth int `json:"depth"`

	// The rest are a taste's (TasteOptions) and are nothing at 0, which is
	// what "more like this" and the measure of a model are scored with.

	// Discount is the power of a suggestion's public likes its sum is
	// divided by.
	Discount float64 `json:"discount,omitempty"`
	// Familiar is the power by which a positive counts for less the more the
	// public likes it, over the library's middle title.
	Familiar float64 `json:"familiar,omitempty"`
	// Alike is the content likeness at which a positive speaks for a
	// suggestion in full, and Unalike what it has for one nothing like it.
	Alike   float32 `json:"alike,omitempty"`
	Unalike float32 `json:"unalike,omitempty"`
	// Audience keeps a family film from speaking for an adults' one, and the
	// other way round.
	Audience bool `json:"audience,omitempty"`
}

// DefaultOptions are the design's.
func DefaultOptions() Options {
	return Options{Kappa: DefaultKappa, RankOffset: DefaultRankOffset, Depth: DefaultDepth}
}

// Person is one person's request of one library.
type Person struct {
	// Positives are the positions of the titles they loved, liked, watched or
	// wanted, each once, in any order.
	Positives []int
	// Weights multiplies each positive's row in every table (section 5.1),
	// one for each of Positives; nil weights each 1. PersonFrom fills it.
	Weights []float32
	// Candidates says which titles may be recommended to them.
	Candidates []bool
	// Declared says which titles match one of their declared likes; nil for
	// none.
	Declared []bool
}

// Scratch is what Gather works in and answers into. One goroutine uses one.
type Scratch struct {
	all, rowed           []int
	allW, rowedW         []float32
	pairs                []weighted
	ease, walk, fused    []float32
	content              []float32
	easeRanks, walkRanks []int32
	keys                 []uint64
}

// NewScratch is a Scratch for the library.
func (l *Library) NewScratch() *Scratch {
	n := l.Len()
	return &Scratch{
		all: make([]int, 0, n), rowed: make([]int, 0, n),
		allW: make([]float32, 0, n), rowedW: make([]float32, 0, n), pairs: make([]weighted, 0, n),
		ease: make([]float32, n), walk: make([]float32, n), fused: make([]float32, n),
		content:   make([]float32, n),
		easeRanks: make([]int32, n), walkRanks: make([]int32, n),
		keys: make([]uint64, 0, n),
	}
}

// weighted is one positive and its weight.
type weighted struct {
	position int
	weight   float32
}

// Values is what the sources gave. Every slice is the Scratch's and stands
// until the next Gather.
type Values struct {
	// Positives are the person's, ascending; WithRow those with a crowd row.
	Positives, WithRow []int
	// Weights and RowWeights are the multipliers of Positives and of
	// WithRow, one each.
	Weights, RowWeights []float32
	// HasCrowd says the crowd has something for the person: a positive with a
	// row and a table to read. Crowd is then each candidate's fused value, 0
	// for one with no row or in neither table's best.
	HasCrowd bool
	Crowd    []float32
	// EaseRank and WalkRank are a candidate's place, from 1, among the best of
	// each table; 0 when it is not among them.
	EaseRank, WalkRank []int32
	// HasContent says the model has a content table and the person a
	// positive. Content is then each candidate's sum of weights from the
	// person's positives.
	HasContent bool
	Content    []float32
}

// Gather asks the crowd and content sources about one person. A position out
// of range, a mask that is not Len long (Declared may be nil) or Weights that
// are not one for each positive panic. With a Scratch of the library's it
// allocates nothing.
func (l *Library) Gather(o Options, p Person, s *Scratch) Values {
	n := l.Len()
	if len(p.Candidates) != n {
		panic("source: the candidate mask is not Len long")
	}
	// Gather does not read Declared; the join does, by position.
	if p.Declared != nil && len(p.Declared) != n {
		panic("source: the declared mask is not Len long")
	}
	if p.Weights != nil && len(p.Weights) != len(p.Positives) {
		panic("source: one weight for each positive")
	}
	s.pairs = s.pairs[:0]
	for k, i := range p.Positives {
		w := float32(1)
		if p.Weights != nil {
			w = p.Weights[k]
		}
		s.pairs = append(s.pairs, weighted{i, w * o.familiar(l.model.Likes(i), l.middle)})
	}
	slices.SortFunc(s.pairs, func(a, b weighted) int { return cmp.Compare(a.position, b.position) })
	s.all, s.allW, s.rowed, s.rowedW = s.all[:0], s.allW[:0], s.rowed[:0], s.rowedW[:0]
	for _, q := range s.pairs {
		s.all, s.allW = append(s.all, q.position), append(s.allW, q.weight)
		if l.HasRow(q.position) {
			s.rowed, s.rowedW = append(s.rowed, q.position), append(s.rowedW, q.weight)
		}
	}
	clear(s.fused)
	clear(s.content)
	clear(s.easeRanks)
	clear(s.walkRanks)
	v := Values{
		Positives: s.all, WithRow: s.rowed, Weights: s.allW, RowWeights: s.rowedW,
		Crowd: s.fused, EaseRank: s.easeRanks, WalkRank: s.walkRanks, Content: s.content,
	}
	if h := len(s.rowed); h > 0 {
		share := float32(float64(h) / (float64(h) + o.Kappa))
		// The walk first, then EASE: the order of the float32 sum.
		walk := l.rank(o, linear.Walk, p.Candidates, s.walk, s.walkRanks, 1-share, s)
		ease := l.rank(o, linear.EASE, p.Candidates, s.ease, s.easeRanks, share, s)
		v.HasCrowd = walk || ease
	}
	if len(s.all) > 0 && l.model.Score(linear.Content, s.all, s.allW, s.content) {
		v.HasContent = true
		for i, ok := range p.Candidates {
			if !ok {
				s.content[i] = 0
			}
		}
	}
	return v
}

// rank orders one table's sums over the candidates that have a row and adds
// share/(RankOffset+rank) of the best Depth to the fused values.
func (l *Library) rank(o Options, table string, cand []bool, sums []float32, ranks []int32, share float32, s *Scratch) bool {
	clear(sums)
	var has bool
	if o.pairs() {
		has = l.tasteSums(o, table, s.rowed, s.rowedW, sums)
	} else {
		has = l.model.Score(table, s.rowed, s.rowedW, sums)
	}
	if !has {
		return false
	}
	for i := range sums {
		switch {
		case !l.HasRow(i):
			sums[i] = 0
		case o.Discount != 0 && sums[i] != 0:
			sums[i] *= o.discount(l.model.Likes(i))
		}
	}
	s.keys = Top(sums, cand, o.Depth, s.keys, true)
	for r, k := range s.keys {
		i := Position(k)
		ranks[i] = int32(r + 1)
		// Written so that it is the reference's float32 arithmetic: the
		// reciprocal first, then its share.
		part := 1 / float32(o.RankOffset+r+1)
		s.fused[i] += float32(share * part)
	}
	return true
}
