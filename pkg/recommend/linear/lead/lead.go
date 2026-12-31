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

// Package lead is a library's leads file (ADR-0034; the recommendation engine,
// phase 4, section 1): what public people's likes say of titles the library
// does not hold. Its rows are the leads, and each names the lead's strongest
// neighbours among the library model's titles, by EASE and by the walk: a
// row's weight at position i is what the library title i gives to the lead. It
// is the model file's format with its refusals, under the magic "CRLL", and it
// is of one library model: Load refuses it beside any other.
//
// solve, its child, makes one; Score orders the leads for a person.
package lead

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// ErrModel: the file is not of the library model it was loaded beside (another
// build, or another number of titles), or one of its leads is a title of that
// model.
var ErrModel = errors.New("lead: not of this library model")

// The file, all little-endian:
//
//	header, 32 bytes: "CRLL", version uint32, leads uint32, tables uint32,
//	                  built int64 (Unix ms, the library model's build),
//	                  library titles uint32, 4 bytes zero
//	ids     L x int32, ascending: the leads' TMDB ids
//	likes   L x uint32
//	T tables: name 16 bytes zero-padded, k uint32, 4 bytes zero,
//	          indices L*K x uint32 (positions in the library model),
//	          weights L*K x float32
const (
	magic         = "CRLL"
	formatVersion = 1
	headerLen     = 32
	nameLen       = 16
	tableHeadLen  = nameLen + 8
)

var le = binary.LittleEndian

// Table is a table as New takes it: one row a lead, in descending weight and
// at most K long, its indices positions in the library model.
type Table struct {
	Name string
	K    int
	Rows [][]linear.Neighbor
}

type table struct {
	name    string
	k       int
	indices []uint32
	weights []float32
}

func (t *table) row(i int) ([]uint32, []float32) {
	lo, hi := i*t.k, (i+1)*t.k
	return t.indices[lo:hi:hi], t.weights[lo:hi:hi]
}

// Leads is a leads file in memory, beside its library's model. It does not
// change once made and is safe for any number of readers.
type Leads struct {
	model  *linear.Model
	ids    []int32
	likes  []uint32
	tables []table
}

// New makes the leads of m from a builder's parts: the leads' TMDB ids,
// ascending, none of them a title of m, each one's count of public likes (0:
// no row) and the tables.
func New(m *linear.Model, ids []int32, likes []uint32, tables ...Table) (*Leads, error) {
	l := &Leads{model: m, ids: slices.Clone(ids), likes: slices.Clone(likes)}
	for _, t := range tables {
		if t.K <= 0 || t.K > linear.MaxK {
			return nil, fmt.Errorf("%w: table %q: K %d", linear.ErrNeighbours, t.Name, t.K)
		}
		if len(t.Rows) != len(ids) {
			return nil, fmt.Errorf("%w: table %q holds %d rows for %d leads", linear.ErrLength, t.Name, len(t.Rows), len(ids))
		}
		p := table{name: t.Name, k: t.K, indices: make([]uint32, len(ids)*t.K), weights: make([]float32, len(ids)*t.K)}
		for i, row := range t.Rows {
			if len(row) > t.K {
				return nil, fmt.Errorf("%w: table %q: row %d holds %d, K %d", linear.ErrNeighbours, t.Name, i, len(row), t.K)
			}
			for q, e := range row {
				p.indices[i*t.K+q], p.weights[i*t.K+q] = e.Index, e.Weight
			}
		}
		l.tables = append(l.tables, p)
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Leads) check() error {
	if len(l.tables) > linear.MaxTables {
		return fmt.Errorf("%w: %d", linear.ErrTables, len(l.tables))
	}
	if len(l.likes) != len(l.ids) {
		return fmt.Errorf("%w: %d ids, %d like counts", linear.ErrLength, len(l.ids), len(l.likes))
	}
	for i, id := range l.ids {
		if i > 0 && id <= l.ids[i-1] {
			return fmt.Errorf("%w: at position %d", linear.ErrIDOrder, i)
		}
		if _, ok := l.model.Index(id); ok {
			return fmt.Errorf("%w: the lead at position %d is in the model", ErrModel, i)
		}
	}
	n := l.model.Len()
	for i := range l.tables {
		t := &l.tables[i]
		if !validName(t.name) {
			return fmt.Errorf("%w: %q", linear.ErrTableName, t.name)
		}
		for _, u := range l.tables[:i] {
			if u.name == t.name {
				return fmt.Errorf("%w: %q", linear.ErrDuplicateTable, t.name)
			}
		}
		for e, j := range t.indices {
			if uint64(j) >= uint64(n) {
				return fmt.Errorf("%w: table %q: row %d holds %d of %d titles", linear.ErrIndex, t.name, e/t.k, j, n)
			}
			w := float64(t.weights[e])
			if math.IsNaN(w) || math.IsInf(w, 0) || w < 0 {
				return fmt.Errorf("%w: table %q: row %d holds %v", linear.ErrWeight, t.name, e/t.k, w)
			}
			if e%t.k != 0 && t.weights[e] > t.weights[e-1] {
				return fmt.Errorf("%w: table %q: row %d", linear.ErrRowOrder, t.name, e/t.k)
			}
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

// Model is the library model the leads stand beside.
func (l *Leads) Model() *linear.Model { return l.model }

// Built is the library model's build, which is the leads' too.
func (l *Leads) Built() time.Time { return l.model.Built() }

// Len is the number of leads.
func (l *Leads) Len() int { return len(l.ids) }

// ID is the TMDB id of the lead at position i.
func (l *Leads) ID(i int) int32 { return l.ids[i] }

// Likes is the count of public likes of the lead at position i; 0 says no
// title of the library speaks for it.
func (l *Leads) Likes(i int) uint32 { return l.likes[i] }

// Write writes the leads' file.
func (l *Leads) Write(w io.Writer) error {
	n := len(l.ids)
	b := make([]byte, 0, headerLen+8*n)
	b = append(b, magic...)
	b = le.AppendUint32(b, formatVersion)
	b = le.AppendUint32(b, uint32(n))
	b = le.AppendUint32(b, uint32(len(l.tables)))
	b = le.AppendUint64(b, uint64(l.model.Built().UnixMilli()))
	b = le.AppendUint32(b, uint32(l.model.Len()))
	b = le.AppendUint32(b, 0)
	for _, id := range l.ids {
		b = le.AppendUint32(b, uint32(id))
	}
	for _, c := range l.likes {
		b = le.AppendUint32(b, c)
	}
	for _, t := range l.tables {
		var name [nameLen]byte
		copy(name[:], t.name)
		b = append(b, name[:]...)
		b = le.AppendUint32(b, uint32(t.k))
		b = le.AppendUint32(b, 0)
		for _, j := range t.indices {
			b = le.AppendUint32(b, j)
		}
		for _, v := range t.weights {
			b = le.AppendUint32(b, math.Float32bits(v))
		}
	}
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("lead: write: %w", err)
	}
	return nil
}

// Load reads a leads file of at most limit bytes beside the library model m
// and checks it whole: it answers the leads or an error, never a part. The
// errors are linear's, and ErrModel.
func Load(r io.Reader, limit int64, m *linear.Model) (*Leads, error) {
	read := limit
	if read < math.MaxInt64 {
		read++
	}
	b, err := io.ReadAll(io.LimitReader(r, read))
	if err != nil {
		return nil, fmt.Errorf("lead: read: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", linear.ErrTooLarge, limit)
	}
	if len(b) >= len(magic) && string(b[:len(magic)]) != magic {
		return nil, linear.ErrMagic
	}
	if len(b) < headerLen {
		return nil, fmt.Errorf("%w: %d bytes is no header", linear.ErrLength, len(b))
	}
	if v := le.Uint32(b[4:]); v != formatVersion {
		return nil, fmt.Errorf("%w: %d", linear.ErrVersion, v)
	}
	if le.Uint32(b[28:]) != 0 {
		return nil, fmt.Errorf("%w: header", linear.ErrReserved)
	}
	leads, tables := le.Uint32(b[8:]), le.Uint32(b[12:])
	if tables > linear.MaxTables {
		return nil, fmt.Errorf("%w: %d", linear.ErrTables, tables)
	}
	built, titles := int64(le.Uint64(b[16:])), le.Uint32(b[24:])
	if built != m.Built().UnixMilli() || uint64(titles) != uint64(m.Len()) {
		return nil, fmt.Errorf("%w: it is of the build %d of %d titles", ErrModel, built, titles)
	}
	b = b[headerLen:]
	// Every size is held against what is left before anything is made for it.
	if uint64(leads)*8 > uint64(len(b)) {
		return nil, fmt.Errorf("%w: %d leads", linear.ErrLength, leads)
	}
	n := int(leads)
	l := &Leads{model: m, ids: make([]int32, n)}
	for i := range l.ids {
		l.ids[i] = int32(le.Uint32(b[4*i:]))
	}
	b = b[4*n:]
	l.likes, b = words(b, n)
	for range tables {
		if len(b) < tableHeadLen {
			return nil, fmt.Errorf("%w: a table is missing", linear.ErrLength)
		}
		name, pad, _ := bytes.Cut(b[:nameLen], []byte{0})
		if len(bytes.Trim(pad, "\x00")) != 0 || !validName(string(name)) {
			return nil, fmt.Errorf("%w: %q", linear.ErrTableName, b[:nameLen])
		}
		t := table{name: string(name)}
		k := le.Uint32(b[nameLen:])
		if k == 0 || k > linear.MaxK {
			return nil, fmt.Errorf("%w: table %q: K %d", linear.ErrNeighbours, t.name, k)
		}
		if le.Uint32(b[nameLen+4:]) != 0 {
			return nil, fmt.Errorf("%w: table %q", linear.ErrReserved, t.name)
		}
		t.k = int(k)
		b = b[tableHeadLen:]
		if uint64(n)*uint64(k)*8 > uint64(len(b)) {
			return nil, fmt.Errorf("%w: table %q is cut short", linear.ErrLength, t.name)
		}
		t.indices, b = words(b, n*t.k)
		var bits []uint32
		bits, b = words(b, n*t.k)
		t.weights = make([]float32, len(bits))
		for i, v := range bits {
			t.weights[i] = math.Float32frombits(v)
		}
		l.tables = append(l.tables, t)
	}
	if len(b) != 0 {
		return nil, fmt.Errorf("%w: %d bytes past the last table", linear.ErrLength, len(b))
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	return l, nil
}

func words(b []byte, n int) ([]uint32, []byte) {
	out := make([]uint32, n)
	for i := range out {
		out[i] = le.Uint32(b[4*i:])
	}
	return out, b[4*n:]
}
