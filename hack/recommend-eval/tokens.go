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
	"math"
	"slices"
	"strconv"

	"github.com/mediactl/clustarr/pkg/recommend/content"
)

// tokens is the reference's content measure, which stood in for the tree's
// likeness when the design was measured: the cosine of two titles' tf-idf
// token sets, a token counting once a title.
type tokens struct {
	ids  [][]int32 // by position, ascending token ids
	sq   []float32 // by token id: idf squared
	norm []float32 // by position
}

var _ content.Encoder = (*tokens)(nil)

// newTokens reads "tmdb token ..." lines for the titles of a model
// whose ids are given. A token's idf is log(titles / titles holding it).
func newTokens(lines [][]string, ids []int32) *tokens {
	at := make(map[int32]int, len(ids))
	for p, id := range ids {
		at[id] = p
	}
	t := &tokens{ids: make([][]int32, len(ids)), norm: make([]float32, len(ids))}
	names := map[string]int32{}
	var df []int
	for _, l := range lines {
		if len(l) < 2 {
			continue
		}
		id, err := strconv.ParseInt(l[0], 10, 32)
		if err != nil {
			continue
		}
		p, ok := at[int32(id)]
		if !ok {
			continue
		}
		seen := map[int32]bool{}
		for _, w := range l[1:] {
			k, ok := names[w]
			if !ok {
				k = int32(len(names))
				names[w] = k
				df = append(df, 0)
			}
			if !seen[k] {
				seen[k] = true
				t.ids[p] = append(t.ids[p], k)
				df[k]++
			}
		}
	}
	// float32 throughout, as the reference adds it.
	idf := make([]float32, len(df))
	t.sq = make([]float32, len(df))
	for k, d := range df {
		idf[k] = float32(math.Log(float64(len(ids)) / float64(d)))
		t.sq[k] = idf[k] * idf[k]
	}
	for p := range t.ids {
		slices.Sort(t.ids[p])
		var q float64
		for _, k := range t.ids[p] {
			q += float64(t.sq[k])
		}
		t.norm[p] = float32(math.Sqrt(q))
	}
	return t
}

func (t *tokens) Name() string { return "tokens" }

func (t *tokens) Measure(i, j int) float32 {
	a, b := t.ids[i], t.ids[j]
	var dot float32
	for x, y := 0, 0; x < len(a) && y < len(b); {
		switch {
		case a[x] == b[y]:
			dot += t.sq[a[x]]
			x++
			y++
		case a[x] < b[y]:
			x++
		default:
			y++
		}
	}
	if dot == 0 {
		return 0
	}
	return dot / (t.norm[i] * t.norm[j])
}
