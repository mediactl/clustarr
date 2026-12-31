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

package content

import (
	"errors"
	"fmt"
	"math"
)

// ErrDimension says two vectors of one collection differ in length.
var ErrDimension = errors.New("content: vectors differ in dimension")

// Dense is an encoder over one vector a title: the cosine of two vectors with
// the collection's mean taken out.
type Dense struct {
	name string
	unit [][]float32 // nil for a title with no vector
}

var _ Encoder = (*Dense)(nil)

// NewDense makes an encoder of the given name from vectors in model order. A
// nil or empty vector is a missing one, and so is one with a component that is
// NaN or infinite: it is no part of the mean and measures 0 to everything. A
// vector of the wrong length is an error whatever it holds. The mean of the vectors present is
// taken out of each and each is scaled to length one; vectors is not changed.
func NewDense(name string, vectors [][]float32) (*Dense, error) {
	var mean []float64
	have := 0
	dim := 0
	usable := make([]bool, len(vectors))
	for i, v := range vectors {
		if len(v) == 0 {
			continue
		}
		if dim == 0 {
			dim = len(v)
			mean = make([]float64, dim)
		}
		if len(v) != dim {
			return nil, fmt.Errorf("%w: position %d has %d, not %d", ErrDimension, i, len(v), dim)
		}
		if usable[i] = finite(v); !usable[i] {
			continue
		}
		for d, x := range v {
			mean[d] += float64(x)
		}
		have++
	}
	for d := range mean {
		mean[d] /= float64(have)
	}
	e := &Dense{name: name, unit: make([][]float32, len(vectors))}
	for i, v := range vectors {
		if !usable[i] {
			continue
		}
		u := make([]float32, len(v))
		var sq float64
		for d, x := range v {
			c := float64(x) - mean[d]
			u[d] = float32(c)
			sq += c * c
		}
		// A vector at the mean has no direction: it measures 0, as a missing
		// one does.
		if !(sq > 0) {
			continue
		}
		scale := float32(1 / math.Sqrt(sq))
		for d := range u {
			u[d] *= scale
		}
		e.unit[i] = u
	}
	return e, nil
}

// finite says no component of v is NaN or infinite.
func finite(v []float32) bool {
	for _, x := range v {
		if x != x || math.IsInf(float64(x), 0) {
			return false
		}
	}
	return true
}

// Name is the name NewDense was given.
func (e *Dense) Name() string { return e.name }

// Measure is the cosine of the two centred vectors, and 0 where it is not
// above 0 or either vector is missing.
func (e *Dense) Measure(i, j int) float32 {
	a, b := e.unit[i], e.unit[j]
	if a == nil || b == nil {
		return 0
	}
	var dot float32
	for d, x := range a {
		dot += x * b[d]
	}
	return max(dot, 0)
}
