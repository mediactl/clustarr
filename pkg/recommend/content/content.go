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

// Package content makes a library's content table (ADR-0034; the
// recommendation engine design, sections 5.2 and 6.3): each title's nearest
// titles of the library under an encoder's measure of how alike two titles
// are.
//
// A position is a title's place in the model's ascending TMDB ids.
package content

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// DefaultNeighbours is how many neighbours the table keeps for a title.
const DefaultNeighbours = 100

// Encoder gives a measure between two titles of a library.
type Encoder interface {
	// Name is what goes into the model's metadata.
	Name() string
	// Measure is how alike the titles at positions i and j are: symmetric,
	// 0 or more, 0 where either is unknown. It is called from several
	// goroutines at once, and never with i equal to j.
	Measure(i, j int) float32
}

// Table measures every pair of n titles and keeps each title's k most alike,
// itself left out, as the linear.Content table. It holds n*n float32 while it
// works. A measure that is not above 0, or not finite, is no neighbour.
func Table(ctx context.Context, n int, e Encoder, k int) (*linear.Table, error) {
	all := make([]float32, n*n)
	// Row i measures the pairs (i, j > i) and writes both halves, so every
	// cell has one writer.
	if err := rows(ctx, n, func(i int) {
		for j := i + 1; j < n; j++ {
			v := e.Measure(i, j)
			all[i*n+j], all[j*n+i] = v, v
		}
	}); err != nil {
		return nil, err
	}
	kept := make([][]linear.Neighbor, n)
	if err := rows(ctx, n, func(i int) {
		kept[i] = linear.Largest(all[i*n:(i+1)*n], k)
	}); err != nil {
		return nil, err
	}
	return linear.NewTable(linear.Content, k, kept)
}

// rows calls do for each of n rows on at most GOMAXPROCS goroutines, and
// answers the context's error if it ended before the last row.
func rows(ctx context.Context, n int, do func(i int)) error {
	var next, done atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			for ctx.Err() == nil {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				do(i)
				done.Add(1)
			}
		})
	}
	wg.Wait()
	if int(done.Load()) < n {
		return ctx.Err()
	}
	return nil
}
