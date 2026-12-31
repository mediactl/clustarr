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

package ratings

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

var (
	// ErrBadMagic is a file that is not a compact ratings object.
	ErrBadMagic = errors.New("ratings: not a compact ratings object")
	// ErrBadVersion is a compact object of a version this code cannot read.
	ErrBadVersion = errors.New("ratings: unknown compact version")
	// ErrTruncated is a compact object shorter than its header says.
	ErrTruncated = errors.New("ratings: compact object is truncated")
	// ErrCountMismatch is a body that does not add up to the header's
	// people, ratings, length or last day.
	ErrCountMismatch = errors.New("ratings: compact object's counts do not add up")
	// ErrCorrupt is a value no writer produces.
	ErrCorrupt = errors.New("ratings: compact object is corrupt")
	// ErrTooLarge is a compact object over the reader's cap.
	ErrTooLarge = errors.New("ratings: compact object exceeds size limit")
	// ErrConsumed is a second pass over one Reader.
	ErrConsumed = errors.New("ratings: reader already consumed; open the object again")
)

// DefaultMaxBytes is the size cap of a Reader given none.
const DefaultMaxBytes = 512 << 20

// Header is what a compact object says of itself.
type Header struct {
	Dataset   string
	People    int
	Ratings   int64
	LastDay   int32
	BodyBytes int64
}

// Reader streams a compact object once.
type Reader struct {
	header Header
	src    io.Reader
	left   int64 // body bytes not yet read from src
	buf    []byte
	pos    int
	end    int
	used   bool
}

// NewReader reads and checks the header of the compact object in r, which
// may be at most maxBytes long (0 or less: DefaultMaxBytes).
func NewReader(r io.Reader, maxBytes int64) (*Reader, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	h := make([]byte, headerSize)
	n, err := io.ReadFull(r, h)
	if got := h[:min(n, len(magic))]; !bytes.HasPrefix([]byte(magic), got) {
		return nil, ErrBadMagic
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, fmt.Errorf("%w: %d bytes of header", ErrTruncated, n)
	}
	if err != nil {
		return nil, fmt.Errorf("ratings: read header: %w", err)
	}
	le := binary.LittleEndian
	if v := le.Uint32(h[4:]); v != version {
		return nil, fmt.Errorf("%w: %d", ErrBadVersion, v)
	}
	people, ratings, body := le.Uint32(h[40:]), le.Uint64(h[48:]), le.Uint64(h[56:])
	if body > uint64(max(maxBytes-headerSize, 0)) {
		return nil, fmt.Errorf("%w: %d body bytes, cap %d", ErrTooLarge, body, maxBytes)
	}
	// A rating takes at least two bytes, a person at least four.
	if ratings > body/2 || uint64(people) > body/4 {
		return nil, fmt.Errorf("%w: %d people and %d ratings in %d bytes", ErrCountMismatch, people, ratings, body)
	}
	return &Reader{
		header: Header{
			Dataset:   string(bytes.TrimRight(h[8:8+nameSize], "\x00")),
			People:    int(people),
			Ratings:   int64(ratings),
			LastDay:   int32(le.Uint32(h[44:])),
			BodyBytes: int64(body),
		},
		src:  r,
		left: int64(body),
	}, nil
}

// Header returns the object's header.
func (r *Reader) Header() Header { return r.header }

// The most bytes one person's start and one rating take.
const (
	maxPersonStart = 2 * binary.MaxVarintLen64
	maxRatingBytes = 2*binary.MaxVarintLen64 + 1
)

// fill leaves at least n unread bytes in the buffer, or all that the body
// still has.
func (r *Reader) fill(n int) error {
	if r.end-r.pos >= n || r.left == 0 {
		return nil
	}
	r.end = copy(r.buf, r.buf[r.pos:r.end])
	r.pos = 0
	for r.end < n && r.left > 0 {
		room := r.buf[r.end:]
		if int64(len(room)) > r.left {
			room = room[:r.left]
		}
		got, err := r.src.Read(room)
		r.end += got
		r.left -= int64(got)
		switch {
		case errors.Is(err, io.EOF):
			if r.left > 0 && r.end < n {
				return fmt.Errorf("%w: %d body bytes missing", ErrTruncated, r.left)
			}
			if r.left > 0 {
				return nil // the next fill reports it
			}
		case err != nil:
			return fmt.Errorf("ratings: read body: %w", err)
		}
	}
	return nil
}

func (r *Reader) uvarint() (uint64, error) {
	v, n := binary.Uvarint(r.buf[r.pos:r.end])
	switch {
	case n > 0:
		r.pos += n
		return v, nil
	case n == 0:
		return 0, fmt.Errorf("%w: the body ends inside a record", ErrCountMismatch)
	}
	return 0, fmt.Errorf("%w: a number overflows", ErrCorrupt)
}

// Each calls fn with every person in ascending id order, their ratings in
// time order. The slice is reused: fn must copy what it keeps. An error of
// fn's stops the pass and is returned as it is. A damaged object is found
// where the damage is read, which may be after fn has seen people; only a
// nil return says the whole object was good. A Reader allows one pass.
func (r *Reader) Each(fn func(person int64, ratings []Rating) error) error {
	if r.used {
		return ErrConsumed
	}
	r.used = true
	r.buf = make([]byte, 256<<10)
	var (
		person int64
		total  int64
		last   int32
		list   []Rating
	)
	for range r.header.People {
		if err := r.fill(maxPersonStart); err != nil {
			return err
		}
		delta, err := r.uvarint()
		if err != nil {
			return err
		}
		if delta == 0 || delta > uint64(math.MaxInt64-person) {
			return fmt.Errorf("%w: person ids do not ascend", ErrCorrupt)
		}
		person += int64(delta)
		count, err := r.uvarint()
		if err != nil {
			return err
		}
		if count == 0 || count > maxPersonRatings {
			return fmt.Errorf("%w: person %d has %d ratings", ErrCorrupt, person, count)
		}
		if int64(count) > r.header.Ratings-total {
			return fmt.Errorf("%w: more ratings than %d", ErrCountMismatch, r.header.Ratings)
		}
		total += int64(count)
		list = list[:0]
		var day uint64
		for range count {
			if err := r.fill(maxRatingBytes); err != nil {
				return err
			}
			tmdb, err := r.uvarint()
			if err != nil {
				return err
			}
			if r.pos == r.end {
				return fmt.Errorf("%w: the body ends inside a record", ErrCountMismatch)
			}
			b := r.buf[r.pos]
			r.pos++
			step := uint64(b & 0x0f)
			if step == deltaEscape {
				rest, err := r.uvarint()
				if err != nil {
					return err
				}
				step += min(rest, math.MaxInt32)
			}
			day += step
			stars := b >> 4
			if tmdb == 0 || tmdb > math.MaxInt32 || day > math.MaxInt32 || stars < 1 || stars > maxStars {
				return fmt.Errorf("%w: a rating of person %d", ErrCorrupt, person)
			}
			list = append(list, Rating{TMDB: int32(tmdb), Day: int32(day), Stars: stars})
		}
		last = max(last, int32(day))
		if err := fn(person, list); err != nil {
			return err
		}
	}
	return r.finish(total, last)
}

// finish checks that the body ended where the people did.
func (r *Reader) finish(total int64, last int32) error {
	if r.pos != r.end || r.left != 0 {
		return fmt.Errorf("%w: bytes left after %d people", ErrCountMismatch, r.header.People)
	}
	var one [1]byte
	switch n, err := io.ReadFull(r.src, one[:]); {
	case n > 0:
		return fmt.Errorf("%w: bytes after the body", ErrCountMismatch)
	case !errors.Is(err, io.EOF):
		return fmt.Errorf("ratings: read past the body: %w", err)
	}
	if total != r.header.Ratings {
		return fmt.Errorf("%w: %d ratings, header says %d", ErrCountMismatch, total, r.header.Ratings)
	}
	if last != r.header.LastDay {
		return fmt.Errorf("%w: last day %d, header says %d", ErrCountMismatch, last, r.header.LastDay)
	}
	return nil
}
