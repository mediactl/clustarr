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
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

// The file, all little-endian (design §6.2):
//
//	header, 32 bytes: "CRLM", version uint32, titles uint32, tables uint32,
//	                  built int64 (Unix ms), 8 bytes zero
//	ids     N x int32, ascending
//	likes   N x uint32
//	T tables: name 16 bytes zero-padded, k uint32, 4 bytes zero,
//	          indices N*K x uint32, weights N*K x float32
const (
	magic         = "CRLM"
	formatVersion = 1
	headerLen     = 32
	tableHeadLen  = nameLen + 8
)

var le = binary.LittleEndian

// Write writes the model's file.
func (m *Model) Write(w io.Writer) error {
	n := len(m.ids)
	size := headerLen + 8*n
	for _, t := range m.tables {
		size += tableHeadLen + 8*n*t.k
	}
	b := make([]byte, 0, size)
	b = append(b, magic...)
	b = le.AppendUint32(b, formatVersion)
	b = le.AppendUint32(b, uint32(n))
	b = le.AppendUint32(b, uint32(len(m.tables)))
	b = le.AppendUint64(b, uint64(m.built))
	b = le.AppendUint64(b, 0)
	for _, id := range m.ids {
		b = le.AppendUint32(b, uint32(id))
	}
	for _, c := range m.likes {
		b = le.AppendUint32(b, c)
	}
	for _, t := range m.tables {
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
		return fmt.Errorf("linear: write model: %w", err)
	}
	return nil
}

// Load reads a model's file of at most limit bytes and checks it whole: it
// answers a model or an error, never a part of one.
func Load(r io.Reader, limit int64) (*Model, error) {
	read := limit
	if read < math.MaxInt64 {
		read++
	}
	b, err := io.ReadAll(io.LimitReader(r, read))
	if err != nil {
		return nil, fmt.Errorf("linear: read model: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, limit)
	}
	return parse(b)
}

func parse(b []byte) (*Model, error) {
	if len(b) >= len(magic) && string(b[:len(magic)]) != magic {
		return nil, ErrMagic
	}
	if len(b) < headerLen {
		return nil, fmt.Errorf("%w: %d bytes is no header", ErrLength, len(b))
	}
	if v := le.Uint32(b[4:]); v != formatVersion {
		return nil, fmt.Errorf("%w: %d", ErrVersion, v)
	}
	if le.Uint64(b[24:]) != 0 {
		return nil, fmt.Errorf("%w: header", ErrReserved)
	}
	titles, tables := le.Uint32(b[8:]), le.Uint32(b[12:])
	// Before any table is read: the header's count bounds the work.
	if err := checkTables(int(tables)); err != nil {
		return nil, err
	}
	m := &Model{built: int64(le.Uint64(b[16:]))}
	b = b[headerLen:]
	// Every size is held against what is left before anything is made for it.
	if uint64(titles)*8 > uint64(len(b)) {
		return nil, fmt.Errorf("%w: %d titles", ErrLength, titles)
	}
	n := int(titles)
	m.ids = make([]int32, n)
	for i := range m.ids {
		m.ids[i] = int32(le.Uint32(b[4*i:]))
	}
	b = b[4*n:]
	m.likes, b = words(b, n)
	for range tables {
		t, rest, err := parseTable(b, n)
		if err != nil {
			return nil, err
		}
		m.tables, b = append(m.tables, t), rest
	}
	if len(b) != 0 {
		return nil, fmt.Errorf("%w: %d bytes past the last table", ErrLength, len(b))
	}
	if err := m.check(); err != nil {
		return nil, err
	}
	return m, nil
}

func parseTable(b []byte, n int) (*Table, []byte, error) {
	if len(b) < tableHeadLen {
		return nil, nil, fmt.Errorf("%w: a table is missing", ErrLength)
	}
	name, pad, _ := bytes.Cut(b[:nameLen], []byte{0})
	if len(bytes.Trim(pad, "\x00")) != 0 || !validName(string(name)) {
		return nil, nil, fmt.Errorf("%w: %q", ErrTableName, b[:nameLen])
	}
	t := &Table{name: string(name)}
	k := le.Uint32(b[nameLen:])
	if k == 0 || k > MaxK {
		return nil, nil, fmt.Errorf("%w: table %q: K %d", ErrNeighbours, t.name, k)
	}
	if le.Uint32(b[nameLen+4:]) != 0 {
		return nil, nil, fmt.Errorf("%w: table %q", ErrReserved, t.name)
	}
	t.k = int(k)
	b = b[tableHeadLen:]
	if uint64(n)*uint64(k)*8 > uint64(len(b)) {
		return nil, nil, fmt.Errorf("%w: table %q is cut short", ErrLength, t.name)
	}
	t.indices, b = words(b, n*t.k)
	t.weights = make([]float32, n*t.k)
	for i := range t.weights {
		t.weights[i] = math.Float32frombits(le.Uint32(b[4*i:]))
	}
	return t, b[4*len(t.weights):], nil
}

func words(b []byte, n int) ([]uint32, []byte) {
	out := make([]uint32, n)
	for i := range out {
		out[i] = le.Uint32(b[4*i:])
	}
	return out, b[4*n:]
}
