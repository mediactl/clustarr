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

package linear

import (
	"cmp"
	"fmt"
	"math"
	"slices"
)

// The names of the tables the design writes. A file may hold any printable
// name.
const (
	EASE    = "ease"
	Walk    = "walk"
	Content = "content"
)

// MaxK is the most neighbours a table may keep for a title.
const MaxK = 4096

const nameLen = 16

// Neighbor is one entry of a row: a title's position and the weight to it.
type Neighbor struct {
	Index  uint32
	Weight float32
}

// Table is one named set of rows, K neighbours a title, held as two flat
// slices. It does not change once made.
type Table struct {
	name    string
	k       int
	indices []uint32
	weights []float32
}

// NewTable packs a trainer's rows, one a title in the model's order, into a
// table. A row is in descending weight and at most k long; a short row ends in
// zeros. Indices are checked against len(rows).
func NewTable(name string, k int, rows [][]Neighbor) (*Table, error) {
	if k <= 0 || k > MaxK {
		return nil, fmt.Errorf("%w: table %q: K %d", ErrNeighbours, name, k)
	}
	t := &Table{name: name, k: k, indices: make([]uint32, len(rows)*k), weights: make([]float32, len(rows)*k)}
	for i, row := range rows {
		if len(row) > k {
			return nil, fmt.Errorf("%w: table %q: row %d holds %d, K %d", ErrNeighbours, name, i, len(row), k)
		}
		for q, e := range row {
			t.indices[i*k+q], t.weights[i*k+q] = e.Index, e.Weight
		}
	}
	if err := t.check(len(rows)); err != nil {
		return nil, err
	}
	return t, nil
}

// Name is the table's name.
func (t *Table) Name() string { return t.name }

// K is the number of neighbours kept for a title.
func (t *Table) K() int { return t.k }

// Row is title i's neighbours and weights, K long. Both are views into the
// table: do not write to them.
func (t *Table) Row(i int) ([]uint32, []float32) {
	lo, hi := i*t.k, (i+1)*t.k
	return t.indices[lo:hi:hi], t.weights[lo:hi:hi]
}

// weightAt is row i's weight at j, 0 when the row does not hold j. Weights
// descend, so the first zero ends the row.
func (t *Table) weightAt(i, j int) float32 {
	idx, val := t.Row(i)
	for q, w := range val {
		if w == 0 {
			break
		}
		if int(idx[q]) == j {
			return w
		}
	}
	return 0
}

// check holds a table of n titles to the file's rules.
func (t *Table) check(n int) error {
	if !validName(t.name) {
		return fmt.Errorf("%w: %q", ErrTableName, t.name)
	}
	if t.k <= 0 || t.k > MaxK {
		return fmt.Errorf("%w: table %q: K %d", ErrNeighbours, t.name, t.k)
	}
	if len(t.indices) != n*t.k || len(t.weights) != n*t.k {
		return fmt.Errorf("%w: table %q is not for %d titles", ErrLength, t.name, n)
	}
	for e, j := range t.indices {
		if uint64(j) >= uint64(n) {
			return fmt.Errorf("%w: table %q: row %d holds %d of %d titles", ErrIndex, t.name, e/t.k, j, n)
		}
		w := float64(t.weights[e])
		if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 {
			return fmt.Errorf("%w: table %q: row %d holds %v", ErrWeight, t.name, e/t.k, w)
		}
		if e%t.k != 0 && t.weights[e] > t.weights[e-1] {
			return fmt.Errorf("%w: table %q: row %d", ErrRowOrder, t.name, e/t.k)
		}
	}
	return nil
}

func validName(name string) bool {
	if name == "" || len(name) > nameLen {
		return false
	}
	for i := range len(name) {
		if name[i] < 0x20 || name[i] > 0x7e {
			return false
		}
	}
	return true
}

// Largest is the row a trainer keeps: the k largest positive weights of a
// dense row, descending, ties by position. The caller zeroes what may not be a
// neighbour, the title itself first.
func Largest(row []float32, k int) []Neighbor {
	var out []Neighbor
	for j, w := range row {
		if w > 0 && !math.IsInf(float64(w), 0) {
			out = append(out, Neighbor{Index: uint32(j), Weight: w})
		}
	}
	slices.SortFunc(out, func(a, b Neighbor) int {
		if c := cmp.Compare(b.Weight, a.Weight); c != 0 {
			return c
		}
		return cmp.Compare(a.Index, b.Index)
	})
	if len(out) > k {
		out = slices.Clone(out[:max(k, 0)])
	}
	return out
}
