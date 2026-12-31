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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

const day = secondsPerDay

// links: movies 1 and 2 are one TMDB id, movie 3 has none.
const testLinks = "movieId,imdbId,tmdbId\r\n1,0000001,100\r\n2,0000002,100\r\n3,0000003,\r\n4,0000004,40\r\n5,0000005,2000000\r\n"

func archive(tb testing.TB, links string, rows ...string) string {
	tb.Helper()
	path := filepath.Join(tb.TempDir(), "a.zip")
	f, err := os.Create(path)
	require.NoError(tb, err)
	zw := zip.NewWriter(f)
	for name, body := range map[string]string{
		"ml-32m/links.csv":   links,
		"ml-32m/ratings.csv": "userId,movieId,rating,timestamp\n" + strings.Join(rows, "\n") + "\n",
	} {
		w, err := zw.Create(name)
		require.NoError(tb, err)
		_, err = w.Write([]byte(body))
		require.NoError(tb, err)
	}
	require.NoError(tb, zw.Close())
	require.NoError(tb, f.Close())
	return path
}

func r(user, movie int, stars string, ts int) string {
	return fmt.Sprintf("%d,%d,%s,%d", user, movie, stars, ts)
}

func compactRows(tb testing.TB, rows ...string) ([]byte, Summary) {
	tb.Helper()
	var out bytes.Buffer
	sum, err := Compact(context.Background(), MovieLens32M(), archive(tb, testLinks, rows...), &out,
		CompactOptions{ScratchDir: tb.TempDir()})
	require.NoError(tb, err)
	return out.Bytes(), sum
}

type read struct {
	id   int64
	list []Rating
}

func readAll(object []byte) ([]read, error) {
	rd, err := NewReader(bytes.NewReader(object), 0)
	if err != nil {
		return nil, err
	}
	var got []read
	err = rd.Each(func(id int64, list []Rating) error {
		got = append(got, read{id, slices.Clone(list)})
		return nil
	})
	return got, err
}

func sample() []string {
	return []string{
		// Person 3: out of time order in the file; two ratings in one second
		// (TMDB order decides); two on one day (time decides).
		r(3, 1, "4.0", 100*day+5),
		r(3, 5, "0.5", 100*day+5),
		r(3, 4, "5.0", 2*day),
		// Person 4: only a film with no TMDB id, so no record.
		r(4, 3, "5.0", day),
		// Person 7: movies 1 and 2 are one title, the later wins; a long gap.
		r(7, 1, "1.0", 50*day),
		r(7, 2, "4.5", 40*day),
		r(7, 3, "4.0", 41*day),
		r(7, 4, "3.5", 50*day-1),
		r(7, 5, "4.0", 20000*day+9),
		// Person 900: the same day, the larger TMDB id rated first.
		r(900, 5, "5", 14*day+1),
		r(900, 4, "4.0", 14*day+2),
		r(900, 1, "4.0", 29*day),
	}
}

func TestCompactRoundTrip(t *testing.T) {
	object, sum := compactRows(t, sample()...)
	got, err := readAll(object)
	require.NoError(t, err)

	rating := func(tmdb, d int32, stars uint8) Rating { return Rating{TMDB: tmdb, Day: d, Stars: stars} }
	assert.Equal(t, []read{
		{3, []Rating{rating(40, 2, 10), rating(100, 100, 8), rating(2000000, 100, 1)}},
		{7, []Rating{rating(40, 49, 7), rating(100, 50, 2), rating(2000000, 20000, 8)}},
		{900, []Rating{rating(2000000, 14, 10), rating(40, 14, 8), rating(100, 29, 8)}},
	}, got)
	assert.Equal(t, Summary{
		Dataset: MovieLens32MName, People: 3, Ratings: 9, LastDay: 20000,
		BodyBytes: int64(len(object) - headerSize),
		NoTMDB:    2, Duplicates: 1,
	}, sum)
	rd, err := NewReader(bytes.NewReader(object), 0)
	require.NoError(t, err)
	assert.Equal(t, sum.Header, rd.Header())
	require.NoError(t, rd.Each(func(int64, []Rating) error { return nil }))
	assert.ErrorIs(t, rd.Each(nil), ErrConsumed)
}

func TestCompactRefuses(t *testing.T) {
	tests := []struct {
		name  string
		links string
		rows  []string
		want  error
	}{
		{"users out of order", testLinks, []string{r(2, 1, "4.0", 1), r(1, 1, "4.0", 1)}, ErrUnsortedRatings},
		{"a user split", testLinks, []string{r(1, 1, "4.0", 1), r(2, 1, "4.0", 1), r(1, 4, "4.0", 1)}, ErrUnsortedRatings},
		{"rating of a quarter star", testLinks, []string{r(1, 1, "4.25", 1)}, ErrArchive},
		{"six stars", testLinks, []string{r(1, 1, "6.0", 1)}, ErrArchive},
		{"a short row", testLinks, []string{"1,1,4.0"}, ErrArchive},
		{"a long row", testLinks, []string{"1,1,4.0,5,6"}, ErrArchive},
		{"another header", "movieId,tmdbId\n1,2\n", []string{r(1, 1, "4.0", 1)}, ErrArchive},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			_, err := Compact(context.Background(), MovieLens32M(), archive(t, tc.links, tc.rows...), &out, CompactOptions{})
			require.ErrorIs(t, err, tc.want)
			assert.Zero(t, out.Len(), "nothing is written on a failure")
		})
	}
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var out bytes.Buffer
		_, err := Compact(ctx, MovieLens32M(), archive(t, testLinks, sample()...), &out, CompactOptions{})
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestReadRefusesDamage(t *testing.T) {
	good, _ := compactRows(t, sample()...)
	le := binary.LittleEndian
	edit := func(f func(b []byte)) []byte {
		b := slices.Clone(good)
		f(b)
		return b
	}
	cut := func(n int) []byte { return good[:n] }
	add32 := func(at int, d int32) []byte {
		return edit(func(b []byte) { le.PutUint32(b[at:], le.Uint32(b[at:])+uint32(d)) })
	}
	add64 := func(at int, d int64) []byte {
		return edit(func(b []byte) { le.PutUint64(b[at:], le.Uint64(b[at:])+uint64(d)) })
	}
	tests := []struct {
		name   string
		object []byte
		want   error
	}{
		{"magic", edit(func(b []byte) { b[0] ^= 1 }), ErrBadMagic},
		{"version", edit(func(b []byte) { b[4]++ }), ErrBadVersion},
		{"empty", cut(0), ErrTruncated},
		{"cut in the magic", cut(2), ErrTruncated},
		{"cut in the header", cut(20), ErrTruncated},
		{"cut a byte short of the body", cut(headerSize - 1), ErrTruncated},
		{"cut at the body", cut(headerSize), ErrTruncated},
		{"cut in a record", cut(headerSize + 3), ErrTruncated},
		{"cut by one byte", cut(len(good) - 1), ErrTruncated},
		{"a person more", add32(40, 1), ErrCountMismatch},
		{"a person fewer", add32(40, -1), ErrCountMismatch},
		{"a rating more", add64(48, 1), ErrCountMismatch},
		{"a rating fewer", add64(48, -1), ErrCountMismatch},
		{"a later last day", add32(44, 1), ErrCountMismatch},
		{"a shorter body", add64(56, -1), ErrCountMismatch},
		{"a byte after the body", append(slices.Clone(good), 0), ErrCountMismatch},
		{"a person id that does not ascend", edit(func(b []byte) { b[headerSize] = 0 }), ErrCorrupt},
		{"no stars", edit(func(b []byte) { b[headerSize+3] &= 0x0f }), ErrCorrupt},
		{"a body over the cap", add64(56, DefaultMaxBytes), ErrTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readAll(tc.object)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestLikes(t *testing.T) {
	object, _ := compactRows(t, sample()...)
	rd, err := NewReader(bytes.NewReader(object), 0)
	require.NoError(t, err)
	universe := map[int32]int32{100: 0, 40: 1}
	got := map[int64][]int32{}
	require.NoError(t, rd.Likes(0, func(id int32) (int32, bool) {
		i, ok := universe[id]
		return i, ok
	}, func(person int64, liked []int32) error {
		got[person] = slices.Clone(liked)
		return nil
	}))
	// Person 7 liked nothing in the universe: 40 at 3.5 and 100 at 1.
	assert.Equal(t, map[int64][]int32{3: {1, 0}, 900: {1, 0}}, got)
}

func TestRowsFeedGather(t *testing.T) {
	object, _ := compactRows(t, sample()...)
	rd, err := NewReader(bytes.NewReader(object), 0)
	require.NoError(t, err)
	rows, rowsErr := rd.Rows()
	people := measure.Gather(rows, measure.Thresholds{})
	require.NoError(t, rowsErr())
	require.Len(t, people, 3)
	var titles []int32
	for _, e := range people[2].Likes {
		titles = append(titles, e.Item)
	}
	assert.Equal(t, []int32{2000000, 40, 100}, titles, "the order rated in survives a shared day")

	rd, err = NewReader(bytes.NewReader(object[:len(object)-1]), 0)
	require.NoError(t, err)
	rows, rowsErr = rd.Rows()
	measure.Gather(rows, measure.Thresholds{})
	require.ErrorIs(t, rowsErr(), ErrTruncated)

	rd, err = NewReader(bytes.NewReader(object), 0)
	require.NoError(t, err)
	rows, rowsErr = rd.Rows()
	for range rows {
		break
	}
	require.NoError(t, rowsErr())
}

func TestFetch(t *testing.T) {
	body := []byte("an invented archive")
	digest := sha256.Sum256(body)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	tests := []struct {
		name    string
		ctx     context.Context
		status  int
		size    int64
		serve   []byte
		chunked bool
		want    error
	}{
		{name: "good", serve: body},
		{name: "wrong hash", serve: []byte("something else"), want: ErrChecksum},
		{name: "declared over the cap", serve: make([]byte, sizeMargin+100), want: ErrResponseTooLarge},
		{name: "streamed over the cap", serve: make([]byte, sizeMargin+100), chunked: true, want: ErrResponseTooLarge},
		{name: "not found", status: http.StatusNotFound, want: ErrStatus},
		{name: "cancelled", ctx: cancelled, serve: body, want: context.Canceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
					return
				}
				if tc.chunked {
					w.(http.Flusher).Flush()
				} else {
					w.Header().Set("Content-Length", fmt.Sprint(len(tc.serve)))
				}
				_, _ = w.Write(tc.serve)
			}))
			defer srv.Close()
			ds := MovieLens32M()
			ds.URL, ds.SHA256, ds.Size = srv.URL, hex.EncodeToString(digest[:]), int64(len(body))
			ctx := tc.ctx
			if ctx == nil {
				ctx = context.Background()
			}
			dir := t.TempDir()
			path, err := Fetcher{HTTP: srv.Client()}.Fetch(ctx, ds, dir)
			left, readErr := os.ReadDir(dir)
			require.NoError(t, readErr)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
				assert.Empty(t, left, "no file is left")
				return
			}
			require.NoError(t, err)
			assert.Len(t, left, 1)
			got, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, body, got)
			require.NoError(t, Verify(ctx, ds, path))
			ds.SHA256 = strings.Repeat("0", 64)
			require.ErrorIs(t, Verify(ctx, ds, path), ErrChecksum)
		})
	}
}

func TestLookup(t *testing.T) {
	ds, ok := Lookup("movielens-32m")
	require.True(t, ok)
	assert.Len(t, ds.SHA256, 64)
	_, ok = Lookup("netflix")
	assert.False(t, ok)
}
