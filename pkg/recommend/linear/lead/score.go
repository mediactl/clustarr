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

package lead

import (
	"cmp"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// Lead is a title the library lacks, as the crowd sees it for one person.
type Lead struct {
	// ID is its TMDB id.
	ID int32
	// Value is the two tables' sums fused by rank (design section 5.3).
	Value float32
	// Crowd is Value scaled as merge scales a source: the best lead 1, the
	// merge.DefaultScaleDepth-th (or the last) 0 and every lead after it 0
	// (all 1 when they are alike).
	Crowd float32
	// Evidence is how many of the person's positives speak for it in either
	// table.
	Evidence int
	// Because are the positives that carry it, the largest first: at most
	// merge.DefaultBecauseMax of at least merge.DefaultBecauseFloor of the
	// EASE row's terms, or the walk's where EASE has none (section 5.6).
	Because []Because
}

// Because is one positive's part of a lead.
type Because struct {
	// Position is the title's position in the library model.
	Position int
	Share    float32
}

// Score orders the leads for a person: their Positives and Weights are of the
// library model (source.Library.PersonFrom), and nothing else of the Person is
// read. A table's value of a lead is the sum, over the positives in its row,
// of the positive's weight times the row's; o fuses the two orders as
// source.Gather does, EASE's share growing with the positives that have a row.
// Of o's taste (source.TasteOptions) it reads Discount and Familiar; a lead is
// no title of the library, so there is no content likeness to hold it to.
// A lead no positive speaks for, or past o.Depth in both orders, is left out.
// The best first, ties by TMDB id. A position out of range, or Weights that
// are not one for each positive, panic.
func (l *Leads) Score(o source.Options, p source.Person) []Lead {
	if p.Weights != nil && len(p.Weights) != len(p.Positives) {
		panic("lead: one weight for each positive")
	}
	liked := make([]bool, l.model.Len())
	weight := make([]float32, l.model.Len())
	rowed := 0
	for k, i := range p.Positives {
		if !liked[i] && l.model.Likes(i) > 0 {
			rowed++
		}
		liked[i] = true
		weight[i] = 1
		if p.Weights != nil {
			weight[i] = p.Weights[k]
		}
	}
	if rowed == 0 {
		return nil
	}
	if o.Familiar != 0 {
		middle := source.MiddleLikes(l.model)
		for i, yes := range liked {
			if yes {
				weight[i] *= o.Familiarity(l.model.Likes(i), middle)
			}
		}
	}
	n := len(l.ids)
	share := float32(float64(rowed) / (float64(rowed) + o.Kappa))
	all := make([]bool, n)
	for i := range all {
		all[i] = true
	}
	fused, sums := make([]float32, n), make([]float32, n)
	keys := make([]uint64, 0, n)
	// The walk first, then EASE, as source.Gather adds them.
	for _, part := range []struct {
		name  string
		share float32
	}{{linear.Walk, 1 - share}, {linear.EASE, share}} {
		t := l.table(part.name)
		if t == nil {
			continue
		}
		for j := range n {
			sums[j] = 0
			idx, val := t.row(j)
			for q, i := range idx {
				if liked[i] {
					sums[j] += weight[i] * val[q]
				}
			}
			if o.Discount != 0 {
				sums[j] *= o.Discounted(l.likes[j])
			}
		}
		keys = source.Top(sums, all, o.Depth, keys, true)
		for r, k := range keys {
			turned := 1 / float32(o.RankOffset+r+1)
			fused[source.Position(k)] += float32(part.share * turned)
		}
	}
	keys = source.Top(fused, all, n, keys, true)
	if len(keys) == 0 {
		return nil
	}
	hi, lo := fused[source.Position(keys[0])], fused[source.Position(keys[min(len(keys), merge.DefaultScaleDepth)-1])]
	out := make([]Lead, len(keys))
	said := make([]int, len(liked)) // the last lead a positive was counted for
	for r, k := range keys {
		j := source.Position(k)
		x := Lead{ID: l.ids[j], Value: fused[j], Crowd: 1}
		if hi > lo {
			x.Crowd = max(0, (fused[j]-lo)/(hi-lo))
		}
		var terms []Because
		for _, name := range []string{linear.EASE, linear.Walk} {
			t := l.table(name)
			if t == nil {
				continue
			}
			var mine []Because
			var sum float32
			idx, val := t.row(j)
			for q, i := range idx {
				// A zero ends a row.
				if val[q] == 0 {
					break
				}
				if !liked[i] {
					continue
				}
				if said[i] != r+1 {
					said[i] = r + 1
					x.Evidence++
				}
				term := weight[i] * val[q]
				mine = append(mine, Because{Position: int(i), Share: term})
				sum += term
			}
			if terms == nil && sum > 0 {
				for i := range mine {
					mine[i].Share /= sum
				}
				terms = mine
			}
		}
		slices.SortFunc(terms, func(a, b Because) int {
			return cmp.Or(cmp.Compare(b.Share, a.Share), cmp.Compare(a.Position, b.Position))
		})
		for _, t := range terms[:min(len(terms), merge.DefaultBecauseMax)] {
			if t.Share >= merge.DefaultBecauseFloor {
				x.Because = append(x.Because, t)
			}
		}
		out[r] = x
	}
	return out
}

func (l *Leads) table(name string) *table {
	for i := range l.tables {
		if l.tables[i].name == name {
			return &l.tables[i]
		}
	}
	return nil
}
