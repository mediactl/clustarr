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

package vectors_test

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/card"
	"github.com/mediactl/clustarr/pkg/recommend/content/vectors"
)

const encoder = "m/card1"

func digest(title string) [32]byte {
	return card.Digest(encoder, card.Text(recommend.Title{Kind: recommend.KindMovie, Title: title}, nil))
}

// sample is three titles of two dimensions, numbers half precision holds.
func sample() *vectors.Set {
	return &vectors.Set{
		Encoder: encoder, IDs: []int32{11, 22, 33},
		Digests: [][32]byte{digest("a"), digest("b"), digest("c")},
		Vectors: [][]float32{{1, -0.5}, {0.25, 0}, {-2, 1024}},
	}
}

func written(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, sample().Write(&b))
	return b.Bytes()
}

const (
	offIDs     = 20 + len(encoder)
	offVectors = offIDs + 3*4 + 3*32
)

func TestRoundTrip(t *testing.T) {
	b := written(t)
	require.Len(t, b, offVectors+3*2*2)
	got, err := vectors.Load(bytes.NewReader(b), int64(len(b)))
	require.NoError(t, err)
	assert.Equal(t, sample(), got)
}

func TestLoadRefuses(t *testing.T) {
	u32 := func(off int, v uint32) func([]byte) []byte {
		return func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[off:], v)
			return b
		}
	}
	u16 := func(off int, v uint16) func([]byte) []byte {
		return func(b []byte) []byte {
			binary.LittleEndian.PutUint16(b[off:], v)
			return b
		}
	}
	for _, tc := range []struct {
		name   string
		damage func([]byte) []byte
		want   error
	}{
		{"magic", func(b []byte) []byte { b[3] = 'X'; return b }, vectors.ErrMagic},
		{"format version", u32(4, 2), vectors.ErrVersion},
		{"empty", func([]byte) []byte { return nil }, vectors.ErrLength},
		{"cut inside the header", func(b []byte) []byte { return b[:18] }, vectors.ErrLength},
		{"cut inside the name", func(b []byte) []byte { return b[:22] }, vectors.ErrLength},
		{"cut at the end", func(b []byte) []byte { return b[:len(b)-1] }, vectors.ErrLength},
		{"trailing byte", func(b []byte) []byte { return append(b, 0) }, vectors.ErrLength},
		{"no titles", u32(8, 0), vectors.ErrLength},
		{"more titles than bytes", u32(8, math.MaxUint32), vectors.ErrLength},
		{"no dimensions", u32(12, 0), vectors.ErrDimension},
		{"absurd dimensions", u32(12, math.MaxUint32), vectors.ErrDimension},
		{"other dimensions", u32(12, 3), vectors.ErrLength},
		{"no name", u32(16, 0), vectors.ErrName},
		{"an absurd name", u32(16, math.MaxUint32), vectors.ErrName},
		{"a name not text", func(b []byte) []byte { b[20] = 0xff; return b }, vectors.ErrName},
		{"ids equal", u32(offIDs+4, 11), vectors.ErrIDOrder},
		{"ids descend", u32(offIDs+8, 1), vectors.ErrIDOrder},
		{"NaN", u16(offVectors, 0x7e00), vectors.ErrValue},
		{"infinity", u16(offVectors+2, 0xfc00), vectors.ErrValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := vectors.Load(bytes.NewReader(tc.damage(written(t))), 1<<20)
			require.ErrorIs(t, err, tc.want)
			assert.Nil(t, s)
		})
	}
}

func TestLoadCap(t *testing.T) {
	b := written(t)
	_, err := vectors.Load(bytes.NewReader(b), int64(len(b))-1)
	require.ErrorIs(t, err, vectors.ErrTooLarge)
	_, err = vectors.Load(bytes.NewReader(b), math.MaxInt64)
	require.NoError(t, err)
}

func TestWriteRefuses(t *testing.T) {
	for _, tc := range []struct {
		name   string
		damage func(*vectors.Set)
		want   error
	}{
		{"no titles", func(s *vectors.Set) { *s = vectors.Set{Encoder: encoder} }, vectors.ErrLength},
		{"a digest short", func(s *vectors.Set) { s.Digests = s.Digests[:2] }, vectors.ErrLength},
		{"a shorter vector", func(s *vectors.Set) { s.Vectors[1] = []float32{1} }, vectors.ErrDimension},
		{"no name", func(s *vectors.Set) { s.Encoder = "" }, vectors.ErrName},
		{"ids not ascending", func(s *vectors.Set) { s.IDs[2] = 1 }, vectors.ErrIDOrder},
		{"past half precision", func(s *vectors.Set) { s.Vectors[0][0] = 1e6 }, vectors.ErrValue},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sample()
			tc.damage(s)
			require.ErrorIs(t, s.Write(&bytes.Buffer{}), tc.want)
		})
	}
}

func TestMissingIsWhatNoStandingDigestMatches(t *testing.T) {
	want := []([32]byte){digest("c"), digest("new"), digest("a")}
	missing, found := vectors.Missing(sample(), want)
	assert.Equal(t, []int{1}, missing)
	assert.Equal(t, map[int][]float32{0: {-2, 1024}, 2: {1, -0.5}}, found)
	missing, found = vectors.Missing(nil, want)
	assert.Equal(t, []int{0, 1, 2}, missing)
	assert.Empty(t, found)
}
