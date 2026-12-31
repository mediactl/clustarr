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
	"encoding/binary"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// sample is a model of three titles and two tables of two neighbours.
func sample(t *testing.T) *linear.Model {
	t.Helper()
	ease, err := linear.NewTable(linear.EASE, 2, [][]linear.Neighbor{{{Index: 1, Weight: .5}, {Index: 2, Weight: .25}}, {{Index: 0, Weight: .4}}, nil})
	require.NoError(t, err)
	content, err := linear.NewTable(linear.Content, 2, [][]linear.Neighbor{{{Index: 2, Weight: 1}}, {{Index: 2, Weight: .5}, {Index: 0, Weight: .5}}, {{Index: 0, Weight: .125}}})
	require.NoError(t, err)
	m, err := linear.New(time.UnixMilli(1798675200123), []int32{11, 22, 33}, []uint32{40, 25, 0}, ease, content)
	require.NoError(t, err)
	return m
}

func written(t *testing.T, m *linear.Model) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, m.Write(&b))
	return b.Bytes()
}

func TestRoundTrip(t *testing.T) {
	want := sample(t)
	b := written(t, want)
	require.Len(t, b, 200)
	got, err := linear.Load(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)

	assert.Equal(t, want.Built(), got.Built())
	assert.Equal(t, int64(1798675200123), got.Built().UnixMilli())
	require.Equal(t, want.Len(), got.Len())
	for i := range want.Len() {
		assert.Equal(t, want.ID(i), got.ID(i))
		assert.Equal(t, want.Likes(i), got.Likes(i))
		p, ok := got.Index(want.ID(i))
		assert.True(t, ok)
		assert.Equal(t, i, p)
	}
	_, ok := got.Index(12)
	assert.False(t, ok)
	require.Equal(t, []string{"ease", "content"}, got.Tables())
	for _, name := range want.Tables() {
		a, ok := want.Table(name)
		require.True(t, ok)
		c, ok := got.Table(name)
		require.True(t, ok)
		require.Equal(t, a.K(), c.K())
		for i := range want.Len() {
			ai, aw := a.Row(i)
			ci, cw := c.Row(i)
			assert.Equal(t, ai, ci)
			assert.Equal(t, aw, cw)
		}
	}
	assert.Equal(t, b, written(t, got))
}

// The offsets in sample's file.
const (
	offIDs      = 32
	offTable1   = 56
	offK1       = offTable1 + 16
	offIndices1 = offTable1 + 24
	offWeights1 = offIndices1 + 24
	offTable2   = offWeights1 + 24
)

func TestLoadRefuses(t *testing.T) {
	u32 := func(off int, v uint32) func([]byte) []byte {
		return func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[off:], v)
			return b
		}
	}
	f32 := func(off int, v float32) func([]byte) []byte { return u32(off, math.Float32bits(v)) }
	text := func(off int, s string) func([]byte) []byte {
		return func(b []byte) []byte {
			copy(b[off:], s)
			return b
		}
	}
	for _, tc := range []struct {
		name   string
		damage func([]byte) []byte
		want   error
	}{
		{"magic", text(0, "CRLX"), linear.ErrMagic},
		{"format version", u32(4, 2), linear.ErrVersion},
		{"empty", func([]byte) []byte { return nil }, linear.ErrLength},
		{"cut inside the header", func(b []byte) []byte { return b[:20] }, linear.ErrLength},
		{"cut inside the ids", func(b []byte) []byte { return b[:offIDs+4] }, linear.ErrLength},
		{"cut inside a table", func(b []byte) []byte { return b[:len(b)-1] }, linear.ErrLength},
		{"trailing byte", func(b []byte) []byte { return append(b, 0) }, linear.ErrLength},
		{"more titles than bytes", u32(8, math.MaxUint32), linear.ErrLength},
		{"a table too many", u32(12, 3), linear.ErrLength},
		{"a table too few", u32(12, 1), linear.ErrLength},
		{"reserved header", u32(24, 1), linear.ErrReserved},
		{"reserved table", u32(offK1+4, 1), linear.ErrReserved},
		{"ids equal", u32(offIDs+4, 11), linear.ErrIDOrder},
		{"ids descend", u32(offIDs+8, 1), linear.ErrIDOrder},
		{"index at N", u32(offIndices1, 3), linear.ErrIndex},
		{"index in padding", u32(offIndices1+5*4, 9), linear.ErrIndex},
		{"name empty", text(offTable1, "\x00\x00\x00\x00"), linear.ErrTableName},
		{"name unprintable", text(offTable1, "ea\x01e"), linear.ErrTableName},
		{"name not zero-padded", text(offTable1+10, "x"), linear.ErrTableName},
		{"duplicate name", text(offTable2, "ease\x00\x00\x00"), linear.ErrDuplicateTable},
		{"K zero", u32(offK1, 0), linear.ErrNeighbours},
		{"K absurd", u32(offK1, math.MaxUint32), linear.ErrNeighbours},
		{"K past the file", u32(offK1, linear.MaxK), linear.ErrLength},
		{"weight NaN", f32(offWeights1, float32(math.NaN())), linear.ErrWeight},
		{"weight +Inf", f32(offWeights1, float32(math.Inf(1))), linear.ErrWeight},
		{"weight -Inf", f32(offWeights1+4, float32(math.Inf(-1))), linear.ErrWeight},
		{"weight negative", f32(offWeights1+4, -1), linear.ErrWeight},
		{"row ascends", f32(offWeights1+4, .75), linear.ErrRowOrder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := tc.damage(written(t, sample(t)))
			m, err := linear.Load(bytes.NewReader(b), 1<<20)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, m)
		})
	}
}

func TestLoadCap(t *testing.T) {
	b := written(t, sample(t))
	_, err := linear.Load(bytes.NewReader(b), int64(len(b))-1)
	require.ErrorIs(t, err, linear.ErrTooLarge)
	_, err = linear.Load(bytes.NewReader(b), math.MaxInt64)
	require.NoError(t, err)
}

func TestNewRefuses(t *testing.T) {
	table := func(name string, k int, rows ...[]linear.Neighbor) error {
		_, err := linear.NewTable(name, k, rows)
		return err
	}
	require.ErrorIs(t, table("", 1, nil), linear.ErrTableName)
	require.ErrorIs(t, table("seventeen bytes..", 1, nil), linear.ErrTableName)
	require.ErrorIs(t, table("ease", 0, nil), linear.ErrNeighbours)
	require.ErrorIs(t, table("ease", 1, []linear.Neighbor{{Index: 0, Weight: 2}, {Index: 0, Weight: 1}}), linear.ErrNeighbours)
	require.ErrorIs(t, table("ease", 1, []linear.Neighbor{{Index: 1, Weight: 1}}), linear.ErrIndex)
	require.ErrorIs(t, table("ease", 2, []linear.Neighbor{{Index: 0, Weight: 1}, {Index: 0, Weight: 2}}), linear.ErrRowOrder)

	one, err := linear.NewTable("ease", 1, [][]linear.Neighbor{nil})
	require.NoError(t, err)
	_, err = linear.New(time.Time{}, []int32{1, 2}, []uint32{0, 0}, one)
	require.ErrorIs(t, err, linear.ErrLength)
	_, err = linear.New(time.Time{}, []int32{1}, nil)
	require.ErrorIs(t, err, linear.ErrLength)
	_, err = linear.New(time.Time{}, []int32{1}, []uint32{0}, one, one)
	require.ErrorIs(t, err, linear.ErrDuplicateTable)
}

func TestLargest(t *testing.T) {
	row := []float32{0, 2, -1, 3, 2, float32(math.NaN()), float32(math.Inf(1))}
	assert.Equal(t, []linear.Neighbor{{Index: 3, Weight: 3}, {Index: 1, Weight: 2}, {Index: 4, Weight: 2}}, linear.Largest(row, 10))
	assert.Equal(t, []linear.Neighbor{{Index: 3, Weight: 3}, {Index: 1, Weight: 2}}, linear.Largest(row, 2))
	assert.Empty(t, linear.Largest(row, 0))
}
