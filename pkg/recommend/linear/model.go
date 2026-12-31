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
	"fmt"
	"slices"
	"sync"
	"time"
)

// MaxTables is the most tables a model holds. A file says how many it has, so
// this bounds the work a header can ask for.
const MaxTables = 16

// MinLikes is the fewest public likes that give a title a crowd row: the
// design's floor (§6.2). The trainers take it as minLikes, and New takes the
// counts Floor makes with it.
const MinLikes = 20

// Floor is a copy of likes with every count under minLikes set to 0. New reads
// a count above 0 as "has a crowd row", so counts given to it must be floored
// at the minLikes the rows were trained with.
func Floor(likes []uint32, minLikes uint32) []uint32 {
	out := slices.Clone(likes)
	for i, c := range out {
		if c < minLikes {
			out[i] = 0
		}
	}
	return out
}

// Model is a library's model. It does not change once made and is safe for
// any number of readers. New and Load make one; both check it.
type Model struct {
	built  int64 // Unix milliseconds: the model's version
	ids    []int32
	likes  []uint32
	tables []*Table
	pool   sync.Pool
}

// New makes a model from a trainer's parts: the titles' TMDB ids, ascending,
// each title's count of public likes (0: no crowd row), and the tables, in
// the order they are written, at most MaxTables of them. built is kept to the
// millisecond.
//
// New takes likes as given. Where the rows were trained with a minLikes floor,
// pass Floor(counts, minLikes), never the raw counts: a title under the floor
// has an empty row and must count 0.
func New(built time.Time, ids []int32, likes []uint32, tables ...*Table) (*Model, error) {
	m := &Model{
		built:  built.UnixMilli(),
		ids:    slices.Clone(ids),
		likes:  slices.Clone(likes),
		tables: slices.Clone(tables),
	}
	if err := m.check(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Model) check() error {
	if err := checkTables(len(m.tables)); err != nil {
		return err
	}
	if len(m.likes) != len(m.ids) {
		return fmt.Errorf("%w: %d ids, %d like counts", ErrLength, len(m.ids), len(m.likes))
	}
	for i := 1; i < len(m.ids); i++ {
		if m.ids[i] <= m.ids[i-1] {
			return fmt.Errorf("%w: at position %d", ErrIDOrder, i)
		}
	}
	for i, t := range m.tables {
		if err := t.check(len(m.ids)); err != nil {
			return err
		}
		for _, u := range m.tables[:i] {
			if u.name == t.name {
				return fmt.Errorf("%w: %q", ErrDuplicateTable, t.name)
			}
		}
	}
	return nil
}

func checkTables(n int) error {
	if n > MaxTables {
		return fmt.Errorf("%w: %d, more than %d", ErrTables, n, MaxTables)
	}
	return nil
}

// Len is the number of titles.
func (m *Model) Len() int { return len(m.ids) }

// Built is when the model was trained, which is its version.
func (m *Model) Built() time.Time { return time.UnixMilli(m.built).UTC() }

// ID is the TMDB id of the title at position i.
func (m *Model) ID(i int) int32 { return m.ids[i] }

// Likes is the count of public likes of the title at position i; 0 says it
// has no crowd row.
func (m *Model) Likes(i int) uint32 { return m.likes[i] }

// Index is the position of a TMDB id.
func (m *Model) Index(id int32) (int, bool) { return slices.BinarySearch(m.ids, id) }

// Table is the table of that name.
func (m *Model) Table(name string) (*Table, bool) {
	for _, t := range m.tables {
		if t.name == name {
			return t, true
		}
	}
	return nil, false
}

// Tables are the names of the tables, in the file's order.
func (m *Model) Tables() []string {
	names := make([]string, len(m.tables))
	for i, t := range m.tables {
		names[i] = t.name
	}
	return names
}
