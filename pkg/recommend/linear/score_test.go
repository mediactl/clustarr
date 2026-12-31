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

package linear_test

import (
	"bytes"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// random is a model of n titles with a table of k neighbours, and the same
// table as a dense n x n matrix.
func random(tb testing.TB, rng *rand.Rand, n, k int) (*linear.Model, []float32) {
	tb.Helper()
	ids, likes := make([]int32, n), make([]uint32, n)
	rows := make([][]linear.Neighbor, n)
	dense := make([]float32, n*n)
	for i := range n {
		ids[i] = int32(10*i + 1)
		row := make([]float32, n)
		for _, j := range rng.Perm(n)[:rng.IntN(min(k, n)+1)] {
			row[j] = rng.Float32() + .001
			dense[i*n+j] = row[j]
		}
		rows[i] = linear.Largest(row, k)
	}
	t, err := linear.NewTable(linear.EASE, k, rows)
	require.NoError(tb, err)
	m, err := linear.New(time.UnixMilli(1), ids, likes, t)
	require.NoError(tb, err)
	return m, dense
}

func TestScoreAndSharesAgainstDense(t *testing.T) {
	const n, k = 50, 12
	rng := rand.New(rand.NewPCG(3, 4))
	m, dense := random(t, rng, n, k)
	for _, weighted := range []bool{false, true} {
		positives := rng.Perm(n)[:9]
		var weights []float32
		mult := func(int) float32 { return 1 }
		if weighted {
			for range positives {
				weights = append(weights, rng.Float32())
			}
			mult = func(p int) float32 { return weights[p] }
		}
		buf := m.GetScores()
		require.True(t, m.Score(linear.EASE, positives, weights, *buf))
		var shares []linear.Share
		for j := range n {
			var want float32
			var terms []linear.Share
			for p, i := range positives {
				if term := dense[i*n+j] * mult(p); term > 0 {
					want += term
					terms = append(terms, linear.Share{Position: i, Term: term})
				}
			}
			assert.InDelta(t, want, (*buf)[j], 1e-5, "title %d", j)

			var ok bool
			shares, ok = m.Shares(linear.EASE, j, positives, weights, shares[:0])
			require.True(t, ok)
			require.Len(t, shares, len(terms), "title %d", j)
			slices.SortFunc(terms, func(a, b linear.Share) int {
				switch {
				case a.Term > b.Term:
					return -1
				case a.Term < b.Term:
					return 1
				}
				return a.Position - b.Position
			})
			for q, s := range shares {
				assert.Equal(t, terms[q].Position, s.Position)
				assert.InDelta(t, terms[q].Term, s.Term, 1e-6)
				assert.InDelta(t, terms[q].Term/want, s.Share, 1e-5)
			}
		}
		m.PutScores(buf)
		again := m.GetScores()
		assert.Equal(t, make([]float32, n), *again, "a buffer comes back zeroed")
		m.PutScores(again)
	}
}

func TestNoSuchTable(t *testing.T) {
	m := sample(t)
	out := make([]float32, m.Len())
	assert.False(t, m.Score(linear.Walk, []int{0}, nil, out))
	assert.Equal(t, make([]float32, m.Len()), out)
	_, ok := m.Shares(linear.Walk, 0, []int{0}, nil, nil)
	assert.False(t, ok)
}

// file is a model in which every one of n titles gives v to title 0.
func file(t *testing.T, n int, v float32) []byte {
	t.Helper()
	ids := make([]int32, n)
	rows := make([][]linear.Neighbor, n)
	for i := range n {
		ids[i] = int32(i)
		rows[i] = []linear.Neighbor{{Index: 0, Weight: v}}
	}
	table, err := linear.NewTable(linear.EASE, 1, rows)
	require.NoError(t, err)
	m, err := linear.New(time.UnixMilli(int64(v)), ids, make([]uint32, n), table)
	require.NoError(t, err)
	return written(t, m)
}

func TestSwapUnderLoad(t *testing.T) {
	var h linear.Holder
	assert.Nil(t, h.Model())
	// Two sizes, so a buffer of one model would not fit another.
	files := [][]byte{file(t, 4, 1), file(t, 9, 2)}
	_, err := h.Swap(bytes.NewReader(files[0]), 1<<20)
	require.NoError(t, err)

	done := make(chan struct{})
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			positives := []int{0, 1, 3}
			for {
				select {
				case <-done:
					return
				default:
				}
				m := h.Model()
				buf := m.GetScores()
				m.Score(linear.EASE, positives, nil, *buf)
				version := float32(m.Built().UnixMilli())
				if !assert.InDelta(t, 3*version, (*buf)[0], 0) {
					return
				}
				m.PutScores(buf)
			}
		})
	}
	for i := range 300 {
		m, err := h.Swap(bytes.NewReader(files[i%2]), 1<<20)
		require.NoError(t, err)
		require.Same(t, m, h.Model())
		_, err = h.Swap(bytes.NewReader(files[i%2][:40]), 1<<20)
		require.ErrorIs(t, err, linear.ErrLength)
		require.Same(t, m, h.Model(), "a damaged file is never swapped in")
	}
	close(done)
	readers.Wait()
}

func BenchmarkScore(b *testing.B) {
	const n, k = 2200, 100
	rng := rand.New(rand.NewPCG(5, 6))
	// Full rows, as a trained table's mostly are.
	ids, rows := make([]int32, n), make([][]linear.Neighbor, n)
	for i := range n {
		ids[i] = int32(i)
		for q, j := range rng.Perm(n)[:k] {
			rows[i] = append(rows[i], linear.Neighbor{Index: uint32(j), Weight: float32(k - q)})
		}
	}
	table, err := linear.NewTable(linear.EASE, k, rows)
	require.NoError(b, err)
	m, err := linear.New(time.UnixMilli(1), ids, make([]uint32, n), table)
	require.NoError(b, err)
	positives := rng.Perm(n)[:40]
	b.ReportAllocs()
	for b.Loop() {
		buf := m.GetScores()
		m.Score(linear.EASE, positives, nil, *buf)
		m.PutScores(buf)
	}
}
