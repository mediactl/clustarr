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

// Package vectors is the flat file of a library's card vectors (ADR-0034; the
// recommendation engine design, section 6.3), the object
// "vectors.<library>". All numbers are little-endian.
//
//	header: "CRLV", version uint32, titles N uint32, dimensions D uint32,
//	        the encoder's name as a length uint32 and that many bytes
//	ids      N x int32   each title's TMDB id, ascending
//	digests  N x 32      each title's card digest
//	vectors  N x D x float16
package vectors

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"unicode/utf8"

	"github.com/x448/float16"
)

const (
	magic         = "CRLV"
	formatVersion = 1
	headerLen     = 20
	digestLen     = 32
	// MaxDimensions and MaxName bound what a header may claim.
	MaxDimensions = 8192
	MaxName       = 256
)

var le = binary.LittleEndian

// The ways a file is refused.
var (
	ErrTooLarge  = errors.New("vectors: the file is over the cap")
	ErrMagic     = errors.New("vectors: not a vectors file")
	ErrVersion   = errors.New("vectors: unknown format version")
	ErrLength    = errors.New("vectors: the length is not what the header says")
	ErrDimension = errors.New("vectors: dimensions out of range")
	ErrName      = errors.New("vectors: a bad encoder name")
	ErrIDOrder   = errors.New("vectors: ids do not ascend")
	ErrValue     = errors.New("vectors: a number that is none")
)

// Set is a library's card vectors, titles by ascending id.
type Set struct {
	// Encoder is the embedding model and the card's version.
	Encoder string
	IDs     []int32
	Digests [][digestLen]byte
	// Vectors are of one length. Writing keeps half precision.
	Vectors [][]float32
}

// Missing are the positions of digests that no title of standing carries:
// the cards to embed. Found answers the others' vectors. A nil standing has
// nothing.
func Missing(standing *Set, digests [][digestLen]byte) (missing []int, found map[int][]float32) {
	have := map[[digestLen]byte][]float32{}
	if standing != nil {
		for i, d := range standing.Digests {
			have[d] = standing.Vectors[i]
		}
	}
	found = map[int][]float32{}
	for i, d := range digests {
		if v, ok := have[d]; ok {
			found[i] = v
		} else {
			missing = append(missing, i)
		}
	}
	return missing, found
}

func (s *Set) dimensions() int {
	if len(s.Vectors) == 0 {
		return 0
	}
	return len(s.Vectors[0])
}

// Write writes the set's file. A set of no titles is not written: it has no
// dimension.
func (s *Set) Write(w io.Writer) error {
	n, dim := len(s.IDs), s.dimensions()
	switch {
	case n == 0 || len(s.Digests) != n || len(s.Vectors) != n:
		return fmt.Errorf("%w: %d ids, %d digests, %d vectors", ErrLength, n, len(s.Digests), len(s.Vectors))
	case dim == 0 || dim > MaxDimensions:
		return fmt.Errorf("%w: %d", ErrDimension, dim)
	case s.Encoder == "" || len(s.Encoder) > MaxName || !utf8.ValidString(s.Encoder):
		return ErrName
	}
	b := make([]byte, 0, headerLen+len(s.Encoder)+n*(4+digestLen+2*dim))
	b = append(b, magic...)
	b = le.AppendUint32(b, formatVersion)
	b = le.AppendUint32(b, uint32(n))
	b = le.AppendUint32(b, uint32(dim))
	b = le.AppendUint32(b, uint32(len(s.Encoder)))
	b = append(b, s.Encoder...)
	for i, id := range s.IDs {
		if i > 0 && id <= s.IDs[i-1] {
			return ErrIDOrder
		}
		b = le.AppendUint32(b, uint32(id))
	}
	for _, d := range s.Digests {
		b = append(b, d[:]...)
	}
	for _, v := range s.Vectors {
		if len(v) != dim {
			return fmt.Errorf("%w: %d and %d", ErrDimension, len(v), dim)
		}
		for _, x := range v {
			h := float16.Fromfloat32(x)
			// A number past half precision's range would be written as
			// infinity, which Load refuses.
			if !finite(h) {
				return ErrValue
			}
			b = le.AppendUint16(b, h.Bits())
		}
	}
	if _, err := w.Write(b); err != nil {
		return fmt.Errorf("vectors: write: %w", err)
	}
	return nil
}

func finite(h float16.Float16) bool {
	f := float64(h.Float32())
	return !math.IsNaN(f) && !math.IsInf(f, 0)
}

// Load reads a file of at most limit bytes and checks it whole: it answers a
// set or an error, never a part of one.
func Load(r io.Reader, limit int64) (*Set, error) {
	read := limit
	if read < math.MaxInt64 {
		read++
	}
	b, err := io.ReadAll(io.LimitReader(r, read))
	if err != nil {
		return nil, fmt.Errorf("vectors: read: %w", err)
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%w: over %d bytes", ErrTooLarge, limit)
	}
	if len(b) >= len(magic) && string(b[:len(magic)]) != magic {
		return nil, ErrMagic
	}
	if len(b) < headerLen {
		return nil, fmt.Errorf("%w: %d bytes is no header", ErrLength, len(b))
	}
	if v := le.Uint32(b[4:]); v != formatVersion {
		return nil, fmt.Errorf("%w: %d", ErrVersion, v)
	}
	titles, dim, name := le.Uint32(b[8:]), le.Uint32(b[12:]), le.Uint32(b[16:])
	if dim == 0 || dim > MaxDimensions {
		return nil, fmt.Errorf("%w: %d", ErrDimension, dim)
	}
	if name == 0 || name > MaxName {
		return nil, fmt.Errorf("%w: %d bytes", ErrName, name)
	}
	// The whole length is held against the header before anything is made
	// for it. No product here overflows: N is under 2^32 and a title under
	// 2^15 bytes.
	each := uint64(4 + digestLen + 2*dim)
	if titles == 0 || uint64(len(b)) != headerLen+uint64(name)+uint64(titles)*each {
		return nil, fmt.Errorf("%w: %d bytes for %d titles of %d", ErrLength, len(b), titles, dim)
	}
	s := &Set{Encoder: string(b[headerLen : headerLen+name])}
	if !utf8.ValidString(s.Encoder) {
		return nil, ErrName
	}
	b = b[headerLen+name:]
	n := int(titles)
	s.IDs = make([]int32, n)
	for i := range s.IDs {
		s.IDs[i] = int32(le.Uint32(b[4*i:]))
		if i > 0 && s.IDs[i] <= s.IDs[i-1] {
			return nil, ErrIDOrder
		}
	}
	b = b[4*n:]
	s.Digests = make([][digestLen]byte, n)
	for i := range s.Digests {
		copy(s.Digests[i][:], b[digestLen*i:])
	}
	b = b[digestLen*n:]
	flat := make([]float32, n*int(dim))
	for i := range flat {
		h := float16.Frombits(le.Uint16(b[2*i:]))
		if !finite(h) {
			return nil, ErrValue
		}
		flat[i] = h.Float32()
	}
	s.Vectors = make([][]float32, n)
	for i := range s.Vectors {
		s.Vectors[i] = flat[i*int(dim) : (i+1)*int(dim) : (i+1)*int(dim)]
	}
	return s, nil
}
