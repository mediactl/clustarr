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
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"time"
)

var (
	// ErrArchive is an archive that is not the dataset's shape: not a zip,
	// a member missing, or a header or row that does not parse.
	ErrArchive = errors.New("ratings: bad archive")
	// ErrUnsortedRatings is a ratings file whose rows are not in ascending
	// userId order.
	ErrUnsortedRatings = errors.New("ratings: ratings are not sorted by userId")
)

// CompactOptions configure Compact.
type CompactOptions struct {
	// ScratchDir holds the body until its counts are known, about half the
	// size of the archive; "" means os.TempDir().
	ScratchDir string
}

// Summary is what Compact did.
type Summary struct {
	Header
	// NoTMDB counts ratings dropped because their film has no TMDB id.
	NoTMDB int64
	// Duplicates counts ratings dropped because the same person rated the
	// same TMDB id later under another movieId.
	Duplicates int64
}

// Size is the compact object's length in bytes.
func (s Summary) Size() int64 { return headerSize + s.BodyBytes }

// Last is LastDay as a time.
func (h Header) Last() time.Time { return time.Unix(int64(h.LastDay)*secondsPerDay, 0).UTC() }

// Compact reads ds's archive at path and writes its compact object to w.
// It holds one person's ratings at a time. It does not check the archive's
// SHA-256: Fetch and Verify do. Nothing is written to w unless the whole
// archive read cleanly.
func Compact(ctx context.Context, ds Dataset, path string, w io.Writer, o CompactOptions) (Summary, error) {
	var none Summary
	if ds.Name == "" || len(ds.Name) > nameSize {
		return none, fmt.Errorf("ratings: dataset name %q: want 1 to %d bytes", ds.Name, nameSize)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return none, fmt.Errorf("%w: %w", ErrArchive, err)
	}
	defer func() { _ = zr.Close() }()
	links, err := readLinks(ctx, &zr.Reader, ds.LinksFile)
	if err != nil {
		return none, err
	}

	scratch, err := os.CreateTemp(o.ScratchDir, "ratings-*.body")
	if err != nil {
		return none, fmt.Errorf("ratings: scratch file: %w", err)
	}
	defer func() {
		_ = scratch.Close()
		_ = os.Remove(scratch.Name())
	}()
	c := &compactor{links: links, out: bufio.NewWriterSize(scratch, 1<<20)}
	c.sum.Dataset = ds.Name
	if err := c.run(ctx, &zr.Reader, ds.RatingsFile); err != nil {
		return none, err
	}
	if err := c.out.Flush(); err != nil {
		return none, fmt.Errorf("ratings: write scratch: %w", err)
	}

	if _, err := scratch.Seek(0, io.SeekStart); err != nil {
		return none, fmt.Errorf("ratings: rewind scratch: %w", err)
	}
	if _, err := w.Write(c.sum.encode()); err != nil {
		return none, fmt.Errorf("ratings: write header: %w", err)
	}
	if _, err := io.Copy(w, &contextReader{ctx: ctx, r: scratch}); err != nil {
		return none, fmt.Errorf("ratings: write body: %w", err)
	}
	return c.sum, nil
}

func (h Header) encode() []byte {
	b := make([]byte, headerSize)
	copy(b, magic)
	le := binary.LittleEndian
	le.PutUint32(b[4:], version)
	copy(b[8:8+nameSize], h.Dataset)
	le.PutUint32(b[40:], uint32(h.People))
	le.PutUint32(b[44:], uint32(h.LastDay))
	le.PutUint64(b[48:], uint64(h.Ratings))
	le.PutUint64(b[56:], uint64(h.BodyBytes))
	return b
}

// row is one rating of the person being read.
type row struct {
	time  int64
	movie int32
	tmdb  int32
	stars uint8
}

type compactor struct {
	links map[int32]int32
	out   *bufio.Writer
	sum   Summary
	rows  []row
	buf   []byte
	prev  int64 // the last person written
}

func (c *compactor) run(ctx context.Context, zr *zip.Reader, name string) error {
	var person int64
	err := eachRow(ctx, zr, name, "userId,movieId,rating,timestamp", func(f [][]byte) error {
		user, ok1 := parseInt(f[0])
		movie, ok2 := parseInt(f[1])
		stars, ok3 := parseStars(f[2])
		ts, ok4 := parseInt(f[3])
		if !ok1 || !ok2 || !ok3 || !ok4 || user < 1 || movie > math.MaxInt32 || ts/secondsPerDay > math.MaxInt32 {
			return fmt.Errorf("%w: bad rating row", ErrArchive)
		}
		if user != person {
			if user < person {
				return fmt.Errorf("%w: userId %d after %d", ErrUnsortedRatings, user, person)
			}
			if err := c.flush(person); err != nil {
				return err
			}
			person = user
		}
		tmdb, ok := c.links[int32(movie)]
		if !ok {
			c.sum.NoTMDB++
			return nil
		}
		if len(c.rows) == maxPersonRatings {
			return fmt.Errorf("%w: userId %d has over %d ratings", ErrArchive, user, maxPersonRatings)
		}
		c.rows = append(c.rows, row{time: ts, movie: int32(movie), tmdb: tmdb, stars: stars})
		return nil
	})
	if err != nil {
		return err
	}
	return c.flush(person)
}

// flush writes the person held, if they have any rating left.
func (c *compactor) flush(person int64) error {
	if len(c.rows) == 0 {
		return nil
	}
	// Keep each TMDB id's latest rating.
	slices.SortFunc(c.rows, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.tmdb, b.tmdb), cmp.Compare(a.time, b.time), cmp.Compare(a.movie, b.movie))
	})
	kept := c.rows[:0]
	for i, r := range c.rows {
		if i+1 < len(c.rows) && c.rows[i+1].tmdb == r.tmdb {
			c.sum.Duplicates++
			continue
		}
		kept = append(kept, r)
	}
	slices.SortFunc(kept, func(a, b row) int {
		return cmp.Or(cmp.Compare(a.time, b.time), cmp.Compare(a.tmdb, b.tmdb))
	})

	b := binary.AppendUvarint(c.buf[:0], uint64(person-c.prev))
	b = binary.AppendUvarint(b, uint64(len(kept)))
	var day int64
	for _, r := range kept {
		d := r.time / secondsPerDay
		delta := d - day
		day = d
		b = binary.AppendUvarint(b, uint64(r.tmdb))
		b = append(b, r.stars<<4|byte(min(delta, deltaEscape)))
		if delta >= deltaEscape {
			b = binary.AppendUvarint(b, uint64(delta-deltaEscape))
		}
	}
	c.buf = b
	if _, err := c.out.Write(b); err != nil {
		return fmt.Errorf("ratings: write scratch: %w", err)
	}
	c.prev = person
	c.sum.People++
	c.sum.Ratings += int64(len(kept))
	c.sum.BodyBytes += int64(len(b))
	c.sum.LastDay = max(c.sum.LastDay, int32(day))
	c.rows = c.rows[:0]
	return nil
}

// readLinks maps movieId to TMDB id, for the films that have one.
func readLinks(ctx context.Context, zr *zip.Reader, name string) (map[int32]int32, error) {
	links := map[int32]int32{}
	err := eachRow(ctx, zr, name, "movieId,imdbId,tmdbId", func(f [][]byte) error {
		movie, ok := parseInt(f[0])
		if !ok || movie > math.MaxInt32 {
			return fmt.Errorf("%w: bad link row", ErrArchive)
		}
		if len(f[2]) == 0 {
			return nil
		}
		tmdb, ok := parseInt(f[2])
		if !ok || tmdb > math.MaxInt32 {
			return fmt.Errorf("%w: bad tmdbId for movieId %d", ErrArchive, movie)
		}
		if tmdb > 0 {
			links[int32(movie)] = int32(tmdb)
		}
		return nil
	})
	return links, err
}

// eachRow calls fn with the fields of every row of a member of the archive.
// The dataset's numeric files quote nothing, so a row is split at its
// commas. The fields are valid until fn returns.
func eachRow(ctx context.Context, zr *zip.Reader, name, header string, fn func(fields [][]byte) error) error {
	f, err := zr.Open(name)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrArchive, err)
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReaderSize(f, 1<<20)
	columns := strings.Count(header, ",") + 1
	fields := make([][]byte, columns)
	for line := 1; ; line++ {
		if line%(1<<16) == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		b, err := br.ReadSlice('\n')
		end := errors.Is(err, io.EOF)
		if err != nil && !end {
			// A line over the buffer, or a damaged member (zip checks its CRC).
			return fmt.Errorf("%w: %s line %d: %w", ErrArchive, name, line, err)
		}
		if end && len(b) == 0 {
			if line == 1 {
				return fmt.Errorf("%w: %s is empty", ErrArchive, name)
			}
			return nil
		}
		b = bytes.TrimRight(b, "\r\n")
		if line == 1 {
			if string(b) != header {
				return fmt.Errorf("%w: %s: header is not %q", ErrArchive, name, header)
			}
			continue
		}
		for i := range columns {
			field, rest, found := bytes.Cut(b, []byte(","))
			if found == (i == columns-1) {
				return fmt.Errorf("%w: %s line %d: want %d fields", ErrArchive, name, line, columns)
			}
			fields[i], b = field, rest
		}
		if err := fn(fields); err != nil {
			return fmt.Errorf("%s line %d: %w", name, line, err)
		}
	}
}

// parseInt reads a non-negative decimal of at most 18 digits.
func parseInt(b []byte) (int64, bool) {
	if len(b) == 0 || len(b) > 18 {
		return 0, false
	}
	var n int64
	for _, c := range b {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// parseStars reads "0.5" to "5.0" in half-star steps as half stars.
func parseStars(b []byte) (uint8, bool) {
	whole, frac, dotted := bytes.Cut(b, []byte("."))
	n, ok := parseInt(whole)
	if !ok || n > maxStars/2 {
		return 0, false
	}
	s := n * 2
	if dotted {
		switch string(frac) {
		case "0":
		case "5":
			s++
		default:
			return 0, false
		}
	}
	if s < 1 || s > maxStars {
		return 0, false
	}
	return uint8(s), true
}
