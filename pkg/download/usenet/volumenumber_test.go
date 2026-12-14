/*
Copyright 2026 The clustarr Authors.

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

package usenet

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/download"
)

// "The Incal 001 [2001] 1" was picked by hand on talos on 2026-12-14 and
// failed eleven seconds later, "The files could not be written": "open rar
// The.Incal.001.[2001].1.part01.rar: rardecode: bad volume number", with
// every article in hand. The post is an eleven-volume RAR 5 set under a
// scrambled name; the indexer's NZB lists it under the release's name and
// numbers the files its own way -- the set's second volume first, as
// part01, the first as part02, the tenth and eleventh as part010 and
// part011 -- while the articles name them ".part01.rar" to ".part11.rar",
// as each volume's header numbers itself. A listing that reads as one set
// was followed as listed.
//
// The download here is the whole path: the NZB as that indexer listed it,
// the names on the wire, a real RAR 5 multi-volume archive and the
// unpacker.
func TestASetWhoseListingNumbersItsVolumesWronglyIsUnpacked(t *testing.T) {
	const packed = "The Incal 001 (2001).cbz"
	srv := newStubServer(t)
	payload := make([]byte, 330<<10)
	_, _ = rand.New(rand.NewSource(2001)).Read(payload)
	vols := storedRar5Volumes(packed, payload, 30<<10)
	require.Len(t, vols, 11)

	// The listing's order and names, each beside the volume it holds.
	listed := []struct {
		name string
		vol  int
	}{
		{"part01", 1},
		{"part02", 0},
		{"part03", 2},
		{"part04", 3},
		{"part05", 4},
		{"part06", 5},
		{"part07", 6},
		{"part08", 7},
		{"part09", 8},
		{"part010", 9},
		{"part011", 10},
	}
	files := make([]fileSpec, 0, len(listed))
	for _, l := range listed {
		files = append(files, fileSpec{
			name:  "The.Incal.001.[2001].1." + l.name + ".rar",
			wire:  fmt.Sprintf("fEOxSlQfIGwi3Kj7gjro5D.part%02d.rar", l.vol+1),
			parts: halves(vols[l.vol]),
		})
	}
	nzb := buildNZB(t, srv, "The.Incal.001.[2001].1", files)

	c, _, dataDir := newTestClient(t, Config{
		Providers:   []Provider{srv.provider("solo", 2, 1)},
		PostProcess: PostProcess{Unpack: true, DeleteArchives: true},
	})
	id, err := c.Add(context.Background(), download.AddRequest{Name: "The.Incal.001", Payload: nzb})
	require.NoError(t, err)

	it := waitForTerminal(t, c, id)
	require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)
	got, err := os.ReadFile(filepath.Join(dataDir, "default", "The.Incal.001", packed))
	require.NoError(t, err)
	require.True(t, bytes.Equal(payload, got), "the issue is what the set packed")
}

// What the pass renames, and what it leaves: a set is renumbered only when
// every volume says which it is, they are one whole set, and the listing
// counts otherwise.
func TestVolumeNumberPlan(t *testing.T) {
	type number struct {
		n  int
		ok bool
	}
	at := func(ns ...int) []number {
		out := make([]number, len(ns))
		for i, n := range ns {
			out[i] = number{n, n >= 0}
		}
		return out
	}
	for _, tc := range []struct {
		name    string
		names   []string
		numbers []number
		// want is the name each file ends with.
		want []string
	}{
		{
			name:    "two volumes listed as each other change places",
			names:   []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
			numbers: at(1, 0, 2),
			want:    []string{"Rel.part02.rar", "Rel.part01.rar", "Rel.part03.rar"},
		},
		{
			name:    "a number listed in digits of another width is written like the rest",
			names:   []string{"Rel.part09.rar", "Rel.part010.rar", "Rel.part011.rar", "Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar", "Rel.part04.rar", "Rel.part05.rar", "Rel.part06.rar", "Rel.part07.rar", "Rel.part08.rar"},
			numbers: at(8, 9, 10, 0, 1, 2, 3, 4, 5, 6, 7),
			want:    []string{"Rel.part09.rar", "Rel.part10.rar", "Rel.part11.rar", "Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar", "Rel.part04.rar", "Rel.part05.rar", "Rel.part06.rar", "Rel.part07.rar", "Rel.part08.rar"},
		},
		{
			name:    "a listing that counts as the volumes do is left as listed",
			names:   []string{"Rel.part001.rar", "Rel.part002.rar", "Rel.part003.rar"},
			numbers: at(0, 1, 2),
			want:    []string{"Rel.part001.rar", "Rel.part002.rar", "Rel.part003.rar"},
		},
		{
			name:    "a set with a volume that does not number itself stays as listed",
			names:   []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
			numbers: at(1, 0, -1),
			want:    []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
		},
		{
			name:    "a set short of a volume is left",
			names:   []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
			numbers: at(1, 0, 3),
			want:    []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
		},
		{
			name:    "a listing that holds one volume twice is left",
			names:   []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
			numbers: at(1, 1, 0),
			want:    []string{"Rel.part01.rar", "Rel.part02.rar", "Rel.part03.rar"},
		},
		{
			name:    "one set of two in a download is renumbered, the other and the rest left",
			names:   []string{"A.part01.rar", "B.part02.rar", "A.part02.rar", "B.part01.rar", "A.nfo", "old.rar", "old.r00"},
			numbers: at(0, 0, 1, 1, -1, -1, -1),
			want:    []string{"A.part01.rar", "B.part01.rar", "A.part02.rar", "B.part02.rar", "A.nfo", "old.rar", "old.r00"},
		},
		{
			name:    "a volume alone is no set",
			names:   []string{"Rel.part02.rar", "Rel.nfo"},
			numbers: at(0, -1),
			want:    []string{"Rel.part02.rar", "Rel.nfo"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := append([]string(nil), tc.names...)
			for _, p := range volumeNumberPlan(tc.names, func(i int) (int, bool) { return tc.numbers[i].n, tc.numbers[i].ok }) {
				got[p.i] = p.to
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// A volume's number is read from a RAR 5 main header and from nothing else.
func TestRar5VolumeNumber(t *testing.T) {
	five := storedRar5Volumes("a.bin", bytes.Repeat([]byte("stored "), 4096), 8<<10)
	require.GreaterOrEqual(t, len(five), 3)
	for i, v := range five {
		n, ok := parseRar5VolumeNumber(v[:min(len(v), rar5HeadBytes)])
		assert.True(t, ok, "volume %d", i)
		assert.Equal(t, i, n)
	}

	// A main header by its fields, after the signature and a checksum
	// nothing here reads: size, type, flags, then the type's own.
	header := func(fields ...byte) []byte {
		return append([]byte("Rar!\x1a\x07\x01\x00\x00\x00\x00\x00"), fields...)
	}
	n, ok := parseRar5VolumeNumber(header(0x06, 0x01, 0x01, 0x05, 0x03, 0x07))
	assert.True(t, ok, "a header with an extra area")
	assert.Equal(t, 7, n)
	n, ok = parseRar5VolumeNumber(header(0x05, 0x01, 0x00, 0x03, 0xac, 0x02))
	assert.True(t, ok, "a number of two bytes")
	assert.Equal(t, 300, n)

	four := storedRarVolumes("a.bin", bytes.Repeat([]byte("stored "), 4096), 8<<10, true)
	for name, head := range map[string][]byte{
		"a RAR 4 volume":                     four[1],
		"an archive that is no volume":       header(0x03, 0x01, 0x00, 0x00),
		"headers that are encrypted":         header(0x04, 0x04, 0x00, 0x00, 0x00),
		"a number of 0, which none is given": header(0x04, 0x01, 0x00, 0x03, 0x00),
		"a header cut short":                 five[1][:13],
		"bytes that are no archive":          bytes.Repeat([]byte{0}, 64),
		"nothing":                            nil,
	} {
		_, ok := parseRar5VolumeNumber(head[:min(len(head), rar5HeadBytes)])
		assert.False(t, ok, name)
	}
}
