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

// Package gram counts, in one pass over public people's likes, what the
// trainers of a library's model need (design §6.2): the co-occurrence matrix
// EASE inverts and the walk's weighted co-occurrence, each with every title's
// count of likes. The two are separate passes so that one matrix is held at a
// time.
//
// A person is the positions, in the model's titles, of those they liked, in
// any order; a title named twice counts once. The slice may be reused once
// the iterator's yield has returned.
package gram

import (
	"fmt"
	"iter"
	"math"
	"runtime"
	"slices"
	"sync"
)

// Matrix is G = X'X, X the people-by-titles matrix of likes.
type Matrix struct {
	N int
	// G is N x N, row-major and symmetric: G[i*N+j] people liked both, and
	// the diagonal is each title's count.
	G []float64
	// Likes is each title's count of likes.
	Likes []uint32
}

// Weighted is RP3beta's co-occurrence.
type Weighted struct {
	N     int
	Alpha float64
	// W is N x N, row-major and symmetric: the sum, over the people who
	// liked both, of (1/d)^Alpha, d the person's count of likes.
	W []float32
	// Likes is each title's count of likes.
	Likes []uint32
}

// Count makes the co-occurrence matrix of n titles.
func Count(n int, people iter.Seq[[]int32]) (*Matrix, error) {
	m := &Matrix{N: n}
	var err error
	m.G, m.Likes, err = accumulate(n, people, func(int) float64 { return 1 })
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Walk makes the weighted co-occurrence of n titles.
func Walk(n int, alpha float64, people iter.Seq[[]int32]) (*Weighted, error) {
	w := &Weighted{N: n, Alpha: alpha}
	var err error
	w.W, w.Likes, err = accumulate(n, people, func(d int) float32 {
		return float32(math.Pow(1/float64(d), alpha))
	})
	if err != nil {
		return nil, err
	}
	return w, nil
}

// batchSize is how many likes are gathered before they are added to the
// matrix.
const batchSize = 1 << 18

type person[T float32 | float64] struct {
	end int // where the person's likes end in the batch
	w   T
}

// accumulate adds weight(d) at every pair of each person's likes. Only the
// upper triangle is added, then mirrored. Each worker owns every workers-th
// row and takes the people in order, so the sums do not depend on the number
// of workers.
func accumulate[T float32 | float64](n int, people iter.Seq[[]int32], weight func(d int) T) ([]T, []uint32, error) {
	if n < 0 {
		return nil, nil, fmt.Errorf("gram: %d titles", n)
	}
	sums, likes := make([]T, n*n), make([]uint32, n)
	workers := runtime.GOMAXPROCS(0)
	var (
		batch []int32
		who   []person[T]
		own   []int32
		err   error
	)
	flush := func() {
		var wg sync.WaitGroup
		for first := range workers {
			wg.Go(func() {
				lo := 0
				for _, p := range who {
					liked := batch[lo:p.end]
					lo = p.end
					for a, i := range liked {
						if int(i)%workers != first {
							continue
						}
						row := sums[int(i)*n : (int(i)+1)*n]
						for _, j := range liked[a:] {
							row[j] += p.w
						}
					}
				}
			})
		}
		wg.Wait()
		batch, who = batch[:0], who[:0]
	}
	for liked := range people {
		own = append(own[:0], liked...)
		slices.Sort(own)
		own = slices.Compact(own)
		if len(own) == 0 {
			continue
		}
		if own[0] < 0 || int(own[len(own)-1]) >= n {
			err = fmt.Errorf("gram: a like outside the %d titles", n)
			break
		}
		for _, i := range own {
			likes[i]++
		}
		batch = append(batch, own...)
		who = append(who, person[T]{end: len(batch), w: weight(len(own))})
		if len(batch) >= batchSize {
			flush()
		}
	}
	if err != nil {
		return nil, nil, err
	}
	flush()
	for i := range n {
		for j := i + 1; j < n; j++ {
			sums[j*n+i] = sums[i*n+j]
		}
	}
	return sums, likes, nil
}
