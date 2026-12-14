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

package usenet

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/download"
)

// endBlockWithoutNextVolume replaces a volume's end block with the one every
// volume of "Alaska.State.Troopers.S07E11.Cliff.Top.Chaos.720p.HDTV.x264-DHD"
// carries, the first to the last alike (read off the wire, 2026-12-14):
// twenty bytes, flags 0x400e -- a data checksum, reserved space and a volume
// number, and no "another volume follows".
func endBlockWithoutNextVolume(vol []byte) []byte {
	out := append([]byte(nil), vol[:len(vol)-7]...) // storedRarVolumes ends a volume with a bare end block
	b := make([]byte, 20)
	b[2] = 0x7b
	binary.LittleEndian.PutUint16(b[3:], 0x400e)
	binary.LittleEndian.PutUint16(b[5:], 20)
	binary.LittleEndian.PutUint32(b[7:], 0x790fa214)
	binary.LittleEndian.PutUint16(b[11:], 0x000b)
	binary.LittleEndian.PutUint16(b[0:], uint16(crc32.ChecksumIEEE(b[2:])))
	return append(out, b...)
}

// A RAR set whose end blocks never say another volume follows is unpacked:
// the file's own header says it continues, which is what unrar goes by. The
// decoder stopped at the first volume's end block, "rardecode: unexpected
// end of archive", 40 ms into the unpack with every article in hand: the
// DHD set above failed so twice on talos (2026-12-14, 11:23Z and 12:10Z),
// from two indexers' listings and with its first volume rightly named.
// `unrar t` accepts the set; the fix is the decoder's (go.mod's replace).
func TestASetWhoseEndBlocksNeverSayAnotherVolumeFollowsIsUnpacked(t *testing.T) {
	const (
		set    = "alaska.state.troopers.s07e11.720p-dhd"
		packed = "Alaska.State.Troopers.S07E11.Cliff.Top.Chaos.720p.HDTV.x264-DHD.mkv"
	)
	srv := newStubServer(t)
	payload := make([]byte, 200<<10)
	_, _ = rand.New(rand.NewSource(1210)).Read(payload)
	vols := storedRarVolumes(packed, payload, 64<<10, false)
	require.Len(t, vols, 4)
	for i := range vols {
		vols[i] = endBlockWithoutNextVolume(vols[i])
	}

	nzb := buildNZB(t, srv, "Alaska.State.Troopers.S07E11", []fileSpec{
		{name: set + ".nfo", parts: [][]byte{[]byte("notes")}},
		{name: set + ".rar", parts: halves(vols[0])},
		{name: set + ".r00", parts: halves(vols[1])},
		{name: set + ".r01", parts: halves(vols[2])},
		{name: set + ".r02", parts: halves(vols[3])},
	})
	c, _, dataDir := newTestClient(t, Config{
		Providers:   []Provider{srv.provider("solo", 2, 1)},
		PostProcess: PostProcess{Unpack: true, DeleteArchives: true},
	})
	id, err := c.Add(context.Background(), download.AddRequest{Name: "Alaska.State.Troopers.S07E11", Payload: nzb})
	require.NoError(t, err)

	it := waitForTerminal(t, c, id)
	require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)
	got, err := os.ReadFile(filepath.Join(dataDir, "default", "Alaska.State.Troopers.S07E11", packed))
	require.NoError(t, err)
	require.True(t, bytes.Equal(payload, got), "the episode is what the set packed")
}
