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

// Package ease makes the rows of EASE (Steck, 2019; design §5.2): with
// P = (G + lambda I)^-1, B[i][j] = -P[i][j] / P[j][j], the diagonal zero.
//
// It alone imports gonum: only the recommend agent and the hack tools link it.
package ease

import (
	"errors"
	"fmt"

	"gonum.org/v1/gonum/blas"
	"gonum.org/v1/gonum/blas/blas64"
	"gonum.org/v1/gonum/lapack/lapack64"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
)

// The measured parameter (design §5.2) and the neighbours kept (§6.2).
const (
	Lambda = 1500
	K      = 100
)

// ErrNotPositiveDefinite: G + lambda I could not be factorised or inverted.
var ErrNotPositiveDefinite = errors.New("ease: matrix not positive definite")

// Solve turns m.G into B, N x N and row-major, in the same memory: it takes
// the matrix, and m.G is nil after it, whatever it answers.
func Solve(m *gram.Matrix, lambda float64) ([]float64, error) {
	n, a := m.N, m.G
	m.G = nil
	if len(a) != n*n {
		return nil, fmt.Errorf("ease: %d values for %d titles", len(a), n)
	}
	if n == 0 {
		return a, nil
	}
	for i := range n {
		a[i*n+i] += lambda
	}
	tri, ok := lapack64.Potrf(blas64.Symmetric{N: n, Stride: n, Data: a, Uplo: blas.Upper})
	if !ok {
		return nil, ErrNotPositiveDefinite
	}
	if _, ok := lapack64.Potri(tri); !ok {
		return nil, ErrNotPositiveDefinite
	}
	// P is in the upper triangle. The diagonal is kept aside, since each
	// pair's two places are written from the one value.
	diag := make([]float64, n)
	for i := range n {
		diag[i] = a[i*n+i]
	}
	for i := range n {
		a[i*n+i] = 0
		for j := i + 1; j < n; j++ {
			p := a[i*n+j]
			a[i*n+j] = -p / diag[j]
			a[j*n+i] = -p / diag[i]
		}
	}
	return a, nil
}

// Rows are each title's k largest positive weights of B, descending. It takes
// m.G as Solve does. A title liked by fewer than minLikes people has an empty
// row and is nobody's neighbour. The caller passes linear.Floor(m.Likes,
// minLikes), not m.Likes, to linear.New, so the model says so too.
func Rows(m *gram.Matrix, lambda float64, k int, minLikes uint32) ([][]linear.Neighbor, error) {
	b, err := Solve(m, lambda)
	if err != nil {
		return nil, err
	}
	n := m.N
	keep := func(i int) bool { return m.Likes[i] > 0 && m.Likes[i] >= minLikes }
	rows := make([][]linear.Neighbor, n)
	row := make([]float32, n)
	for i := range n {
		if !keep(i) {
			continue
		}
		for j, v := range b[i*n : (i+1)*n] {
			row[j] = 0
			if keep(j) {
				row[j] = float32(v)
			}
		}
		rows[i] = linear.Largest(row, k)
	}
	return rows, nil
}
