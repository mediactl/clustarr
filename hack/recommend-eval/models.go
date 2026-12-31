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
	"cmp"
	"slices"
	"sync"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// scorer scores a history in position space: hist the liked positions, ok
// the candidates, out zeroed and one a position. It is called from several
// goroutines at once.
type scorer func(hist []int, ok []bool, out []float32)

type buffers struct {
	hist []int
	ok   []bool
	out  []float32
}

// model puts a scorer under measure: items to positions and back.
func (w *world) model(name string, score scorer) measure.Model {
	pool := &sync.Pool{New: func() any {
		return &buffers{ok: make([]bool, len(w.ids)), out: make([]float32, len(w.ids))}
	}}
	return measure.Model{Name: name, Score: func(past measure.Past, ok []bool, sc []float32) {
		b := pool.Get().(*buffers)
		defer pool.Put(b)
		b.hist = b.hist[:0]
		for _, i := range past.Items {
			if p := w.pos[i]; p >= 0 {
				b.hist = append(b.hist, int(p))
			}
		}
		for p, i := range w.item {
			b.ok[p] = ok[i]
		}
		clear(b.out)
		score(b.hist, b.ok, b.out)
		for p, i := range w.item {
			sc[i] = b.out[p]
		}
	}}
}

// The scorers below that read the model through the tree's own code.

// sums is one table of a loaded model, by linear.Model.Score.
func sums(m *linear.Model, table string) scorer {
	return func(hist []int, _ []bool, out []float32) { m.Score(table, hist, nil, out) }
}

// gathered is the tree's crowd source.
func gathered(lib *source.Library) scorer {
	pool := &sync.Pool{New: func() any { return lib.NewScratch() }}
	return func(hist []int, ok []bool, out []float32) {
		s := pool.Get().(*source.Scratch)
		defer pool.Put(s)
		copy(out, lib.Gather(source.DefaultOptions(), source.Person{Positives: hist, Candidates: ok}, s).Crowd)
	}
}

// joined is the tree's join, merge.Scores.
func joined(lib *source.Library, o merge.Options) scorer {
	m := merge.New(lib, o)
	pool := &sync.Pool{New: func() any { return m.NewScratch() }}
	return func(hist []int, ok []bool, out []float32) {
		s := pool.Get().(*merge.Scratch)
		defer pool.Put(s)
		m.Scores(merge.Input{Positives: hist, Candidates: ok}, s, out)
	}
}

// The scorers below are the harness's own, copied from the reference
// program's arithmetic: what the tree's file cannot hold (every weight of
// EASE, negative ones too) and what it does not do (rank fusion with equal
// shares). They say what a difference from the design's figures comes from.

// dense sums rows of an n x n matrix.
func dense(n int, b []float32) scorer {
	return func(hist []int, _ []bool, out []float32) {
		for _, i := range hist {
			for j, v := range b[i*n : (i+1)*n] {
				out[j] += v
			}
		}
	}
}

// largest keeps each row's k weights of the greatest magnitude, the
// diagonal left out.
func largest(n int, b []float32, k int) []float32 {
	out := make([]float32, len(b))
	abs := func(v float32) float32 { return max(v, -v) }
	idx := make([]int, 0, n)
	for i := range n {
		row := b[i*n : (i+1)*n]
		idx = idx[:0]
		for j, v := range row {
			if v != 0 && j != i {
				idx = append(idx, j)
			}
		}
		slices.SortFunc(idx, func(x, y int) int { return cmp.Or(cmp.Compare(abs(row[y]), abs(row[x])), x-y) })
		for _, j := range idx[:min(k, len(idx))] {
			out[i*n+j] = row[j]
		}
	}
	return out
}

// best appends to dst the positions keep allows, by value, ties by the lower
// item (the reference numbered by popularity), at most depth of them.
func (w *world) best(dst []int, v []float32, depth int, keep func(int) bool) []int {
	for p := range v {
		if keep(p) {
			dst = append(dst, p)
		}
	}
	slices.SortFunc(dst, func(a, b int) int {
		return cmp.Or(cmp.Compare(v[b], v[a]), cmp.Compare(w.item[a], w.item[b]))
	})
	return dst[:min(depth, len(dst))]
}

// ranked says whether a title of value v takes a place in a fusion.
type ranked func(ok []bool, p int, v float32) bool

// candidates ranks every candidate, a zero sum too: the reference.
func candidates(ok []bool, p int, _ float32) bool { return ok[p] }

// fused is reciprocal rank fusion of each scorer's best 200, the share of
// the second given by the history's length.
func (w *world) fused(first, second scorer, share func(h int) float32, keep ranked) scorer {
	return func(hist []int, ok []bool, out []float32) {
		s := share(len(hist))
		v := make([]float32, len(out))
		var idx []int
		for n, part := range []scorer{first, second} {
			weight := 1 - s
			if n == 1 {
				weight = s
			}
			clear(v)
			part(hist, ok, v)
			idx = w.best(idx[:0], v, 200, func(p int) bool { return keep(ok, p, v[p]) })
			for r, p := range idx {
				out[p] += weight * (1 / float32(61+r))
			}
		}
	}
}

func byLength(kappa float64) func(int) float32 {
	return func(h int) float32 { return float32(float64(h) / (float64(h) + kappa)) }
}

func equalShares(int) float32 { return 0.5 }

// scaled is the reference's min-max over the best 200 values above 0.
func (w *world) scaled(v []float32, ok []bool) []float32 {
	idx := w.best(nil, v, 200, func(p int) bool { return ok[p] && v[p] > 0 })
	out := make([]float32, len(v))
	if len(idx) == 0 {
		return out
	}
	hi, lo := v[idx[0]], v[idx[len(idx)-1]]
	for _, p := range idx {
		out[p] = 1
		if hi > lo {
			out[p] = (v[p] - lo) / (hi - lo)
		}
	}
	return out
}

// weighted is the join of section 5.4 by the reference's arithmetic. A title
// cold marks (nil for none) scores beta*(wc*content + (1-wc)*prior).
func (w *world) weighted(alpha, beta, wc float32, cold []bool, prior []float32, crowd, contents scorer) scorer {
	return func(hist []int, ok []bool, out []float32) {
		a, b := make([]float32, len(out)), make([]float32, len(out))
		crowd(hist, ok, a)
		contents(hist, ok, b)
		na, nb := w.scaled(a, ok), w.scaled(b, ok)
		for p := range out {
			switch {
			case cold == nil || !cold[p]:
				out[p] = alpha*na[p] + (1-alpha)*nb[p]
			case ok[p]:
				out[p] = beta * (wc*nb[p] + (1-wc)*prior[p])
			}
		}
	}
}

// without hides the cold titles from a crowd as the reference did: left out
// of the history, ranked with the rest, scored 0 afterwards.
func without(cold []bool, crowd scorer) scorer {
	return func(hist []int, ok []bool, out []float32) {
		var warm []int
		for _, p := range hist {
			if !cold[p] {
				warm = append(warm, p)
			}
		}
		crowd(warm, ok, out)
		for p := range out {
			if cold[p] {
				out[p] = 0
			}
		}
	}
}
