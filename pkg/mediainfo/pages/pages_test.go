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

package pages

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediainfo/pagecount"
)

// entry is one archive member: its name and bytes.
type entry struct{ name, data string }

// The archive's entries as written: out of order, nested, with a folder,
// resource forks, a dot-file and a non-image.
var mixed = []entry{
	{"p10.jpg", "ten"},
	{"p2.JPG", "two"},
	{"ch2/p1.png", "c2p1"},
	{"ch1/p9.png", "c1p9"},
	{"__MACOSX/ch1/._p9.png", "fork"},
	{".hidden.jpg", "dot"},
	{"ComicInfo.xml", "<x/>"},
	{"p1.webp", "one"},
}

var mixedOrder = []string{"ch1/p9.png", "ch2/p1.png", "p1.webp", "p2.JPG", "p10.jpg"}

func writeZip(t *testing.T, path string, es []entry) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	_, err := zw.Create("ch1/") // a folder entry
	require.NoError(t, err)
	for _, e := range es {
		w, err := zw.Create(e.name)
		require.NoError(t, err)
		_, err = w.Write([]byte(e.data))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func writeTar(t *testing.T, path string, es []entry) {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "ch1/", Typeflag: tar.TypeDir, Mode: 0o755}))
	for _, e := range es {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(e.data))}))
		_, err := tw.Write([]byte(e.data))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

// writeRar lays out a RAR 4.x archive by hand (Go has no RAR writer, and no
// rar encoder is installed): a marker, an archive header, one stored file
// per entry, an end block. Same layout as the subtitle providers' tests.
func writeRar(t *testing.T, path string, es []entry) {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("Rar!\x1a\x07\x00")
	block := func(typ byte, flags uint16, rest []byte) {
		var h bytes.Buffer
		h.WriteByte(typ)
		_ = binary.Write(&h, binary.LittleEndian, flags)
		_ = binary.Write(&h, binary.LittleEndian, uint16(7+len(rest)))
		h.Write(rest)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(crc32.ChecksumIEEE(h.Bytes())))
		buf.Write(h.Bytes())
	}
	block(0x73, 0, make([]byte, 6))
	le := binary.LittleEndian
	for _, e := range es {
		data := []byte(e.data)
		var h bytes.Buffer
		_ = binary.Write(&h, le, uint32(len(data)))
		_ = binary.Write(&h, le, uint32(len(data)))
		h.WriteByte(3)
		_ = binary.Write(&h, le, crc32.ChecksumIEEE(data))
		_ = binary.Write(&h, le, uint32(0))
		h.WriteByte(29)
		h.WriteByte(0x30)
		_ = binary.Write(&h, le, uint16(len(e.name)))
		_ = binary.Write(&h, le, uint32(0x20))
		h.WriteString(e.name)
		block(0x74, 0x8000, h.Bytes())
		buf.Write(data)
	}
	block(0x7b, 0, nil)
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o600))
}

func TestNaturalLess(t *testing.T) {
	tests := []struct {
		a, b string
		less bool
	}{
		{"p2.jpg", "p10.jpg", true},
		{"p10.jpg", "p2.jpg", false},
		{"ch1/p9.jpg", "ch2/p1.jpg", true},
		{"B.jpg", "a.jpg", false},
		{"a.jpg", "B.jpg", true},
		{"001.jpg", "2.jpg", true},
		{"a", "a1", true},
		{"p1.jpg", "p1.jpg", false},
		{"A.jpg", "a.jpg", true}, // case-insensitive tie: raw name
		{"a.jpg", "A.jpg", false},
		{"01.jpg", "1.jpg", true}, // equal in value: raw name
		{"x9", "x10", true},
		{"x", "1", false},
	}
	for _, tc := range tests {
		t.Run(tc.a+"<"+tc.b, func(t *testing.T) {
			assert.Equal(t, tc.less, naturalLess(tc.a, tc.b))
		})
	}
}

func TestNamesAndOpen(t *testing.T) {
	writers := map[string]func(*testing.T, string, []entry){".cbz": writeZip, ".cbt": writeTar, ".cbr": writeRar}
	for ext, write := range writers {
		t.Run(ext, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c"+ext)
			write(t, path, mixed)

			names, err := Names(path)
			require.NoError(t, err)
			assert.Equal(t, mixedOrder, names)

			// The count is the same set.
			n, err := pagecount.Of(path)
			require.NoError(t, err)
			assert.Len(t, names, int(n))

			want := map[string]string{"ch1/p9.png": "c1p9", "ch2/p1.png": "c2p1", "p1.webp": "one", "p2.JPG": "two", "p10.jpg": "ten"}
			types := []string{"image/png", "image/png", "image/webp", "image/jpeg", "image/jpeg"}
			for i, name := range mixedOrder {
				p, err := Open(path, i)
				require.NoError(t, err)
				b, err := io.ReadAll(p.Body)
				require.NoError(t, err)
				require.NoError(t, p.Body.Close())
				assert.Equal(t, name, p.Name)
				assert.Equal(t, want[name], string(b))
				assert.Equal(t, types[i], p.ContentType)
				assert.Equal(t, int64(len(want[name])), p.Size)
			}

			for _, bad := range []int{-1, len(names)} {
				_, err = Open(path, bad)
				assert.ErrorIs(t, err, ErrNoPage)
			}
		})
	}
}

func TestUnsupported(t *testing.T) {
	for _, name := range []string{"a.pdf", "a.txt", "a"} {
		_, err := Names(name)
		require.ErrorIs(t, err, ErrUnsupported)
		_, err = Open(name, 0)
		require.ErrorIs(t, err, ErrUnsupported)
	}
}

// The fixture comic's count and names agree.
func TestFixtureMatchesPageCount(t *testing.T) {
	dir := t.TempDir()
	zipped := filepath.Join(dir, "mixed.cbz")
	writeZip(t, zipped, mixed)
	tarred := filepath.Join(dir, "mixed.cbt")
	writeTar(t, tarred, mixed)
	rarred := filepath.Join(dir, "mixed.cbr")
	writeRar(t, rarred, mixed)
	// A 7z, copied from the usenet engine's fixture, for the 7z reader.
	seven := filepath.Join(dir, "show.cb7")
	b, err := os.ReadFile("../../../test/data/usenet/show.7z")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(seven, b, 0o600))

	for _, path := range []string{"../../../test/data/mediainfo/comic_two_pages.cbz", zipped, tarred, rarred, seven} {
		names, err := Names(path)
		require.NoError(t, err, path)
		n, err := pagecount.Of(path)
		require.NoError(t, err, path)
		assert.Len(t, names, int(n), path)
		for i := range names {
			p, err := Open(path, i)
			require.NoError(t, err, path)
			_, err = io.Copy(io.Discard, p.Body)
			require.NoError(t, err, path)
			require.NoError(t, p.Body.Close())
		}
	}
	names, err := Names("../../../test/data/mediainfo/comic_two_pages.cbz")
	require.NoError(t, err)
	assert.Len(t, names, 2)
}

func TestPageTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.cbz")
	f, err := os.Create(path)
	require.NoError(t, err)
	zw := zip.NewWriter(f)
	w, err := zw.Create("big.jpg")
	require.NoError(t, err)
	chunk := make([]byte, 1<<20)
	for range MaxPageSize>>20 + 1 {
		_, err = w.Write(chunk)
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	require.NoError(t, f.Close())
	_, err = Open(path, 0)
	assert.ErrorIs(t, err, ErrPageTooLarge)
}

func TestCappedBody(t *testing.T) {
	body := &capped{
		r:    io.LimitedReader{R: io.LimitReader(zeroReader{}, MaxPageSize+10), N: MaxPageSize + 1},
		c:    io.NopCloser(nil),
		name: "x.jpg",
	}
	_, err := io.Copy(io.Discard, body)
	require.ErrorIs(t, err, ErrPageTooLarge)

	body = &capped{
		r:    io.LimitedReader{R: io.LimitReader(zeroReader{}, MaxPageSize), N: MaxPageSize + 1},
		c:    io.NopCloser(nil),
		name: "x.jpg",
	}
	n, err := io.Copy(io.Discard, body)
	require.NoError(t, err)
	assert.Equal(t, int64(MaxPageSize), n)
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
