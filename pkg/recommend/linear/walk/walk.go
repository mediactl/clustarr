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

// Package walk makes the rows of RP3beta (Paudel et al., 2016): a three-step
// walk from a title to the people who liked it and on to what else they
// liked, damped by popularity (design §5.2).
//
//	W[i][j] = cooc[i][j] / (n_i^alpha * n_j^beta)
//
// cooc is gram.Walk's sum of (1/d_u)^alpha and n a title's count of likes.
package walk

import (
	"math"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
)

// The measured parameters (design §5.2) and the neighbours kept (§6.2).
// Alpha goes to gram.Walk.
const (
	Alpha = 0.6
	Beta  = 0.6
	K     = 200
)

// Rows are each title's k largest weights, descending, the diagonal left out.
// A title liked by fewer than minLikes people has an empty row and is nobody's
// neighbour. The caller passes linear.Floor(w.Likes, minLikes), not w.Likes,
// to linear.New, so the model says so too.
func Rows(w *gram.Weighted, beta float64, k int, minLikes uint32) [][]linear.Neighbor {
	n := w.N
	keep := func(i int) bool { return w.Likes[i] > 0 && w.Likes[i] >= minLikes }
	from, to := make([]float64, n), make([]float64, n)
	for i := range n {
		if keep(i) {
			from[i] = math.Pow(float64(w.Likes[i]), -w.Alpha)
			to[i] = math.Pow(float64(w.Likes[i]), -beta)
		}
	}
	rows := make([][]linear.Neighbor, n)
	row := make([]float32, n)
	for i := range n {
		if !keep(i) {
			continue
		}
		for j, c := range w.W[i*n : (i+1)*n] {
			row[j] = float32(from[i] * float64(c) * to[j])
		}
		row[i] = 0
		rows[i] = linear.Largest(row, k)
	}
	return rows
}

// Weight is what title i gives to title j, as Rows computes it: 0 when either
// has no like. No minLikes floor and no diagonal rule is applied.
func Weight(w *gram.Weighted, beta float64, i, j int) float32 {
	if w.Likes[i] == 0 || w.Likes[j] == 0 {
		return 0
	}
	from := math.Pow(float64(w.Likes[i]), -w.Alpha)
	to := math.Pow(float64(w.Likes[j]), -beta)
	return float32(from * float64(w.W[i*w.N+j]) * to)
}
