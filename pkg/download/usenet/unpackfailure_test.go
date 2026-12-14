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
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwaples/rardecode/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/download"
	"github.com/mediactl/clustarr/pkg/fsops"
)

// An archive that fails to unpack is the release's fault when articles of
// it are on no server and nothing made it whole, and a local fault as
// before when every article arrived. On talos (2026-12-13) "Picturing
// Elizabeth Her Life in Images" was fetched 23 articles short with no par2
// set, failed "rardecode: bad file checksum" as writeError, and was fetched
// again forty minutes later to fail the same way: a local fault blocks
// nothing and searches for nothing.
func TestAnUnpackThatFailsForMissingArticlesIsTheReleasesFault(t *testing.T) {
	const packed = "Picturing.Elizabeth.Her.Life.in.Images.1080p.mkv"
	for _, tc := range []struct {
		name string
		// refuse is an article of the archive no server holds; damage flips
		// bytes of a volume as it was posted, every article arriving.
		refuse string
		damage bool
		// par2 gives the post a par2 set and a repairer that answers
		// "repaired" for it and touches nothing.
		par2 bool
		// stray lists the first volume under a name the set does not have,
		// on the wire too, so the volume after it is looked for and not
		// found.
		stray bool
		// says is the unpacker's own account, in the message either way.
		says string
		want commonv1alpha1.DownloadFailureReason
		// refused is whether the message opens by saying the archive could
		// not be unpacked (download.ErrUnpackRefused): the decoder's
		// account of an archive that is all there, which is no write that
		// failed, though its reason is writeError.
		refused bool
	}{
		{name: "an article of the archive is on no server", refuse: "f2-p1@clustarr.test", says: "rardecode: bad file checksum", want: commonv1alpha1.DownloadFailureMissingArticles},
		{name: "every article arrived and the archive is bad as posted", damage: true, says: "rardecode: bad file checksum", want: commonv1alpha1.DownloadFailureWriteError, refused: true},
		// par2 has answered for the set: what the decoder refuses after
		// that is not put down to the articles.
		{name: "par2 called the set whole", refuse: "f2-p1@clustarr.test", par2: true, says: "rardecode: bad file checksum", want: commonv1alpha1.DownloadFailureWriteError, refused: true},
		// A volume that is not where its name says is the filesystem's
		// answer, and no account of the archive, whatever is missing.
		{name: "a volume is not found", refuse: "f3-p1@clustarr.test", stray: true, says: "no such file or directory", want: commonv1alpha1.DownloadFailureWriteError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newStubServer(t)
			payload := make([]byte, 200<<10)
			_, _ = rand.New(rand.NewSource(1213)).Read(payload)
			vols := storedRarVolumes(packed, payload, 64<<10, false)
			require.Len(t, vols, 4)
			if tc.damage {
				for i := 30 << 10; i < 31<<10; i++ {
					vols[1][i] ^= 0xFF
				}
			}
			// Three articles a volume: the middle one is packed data alone,
			// so a hole there leaves every header and breaks the checksum.
			thirds := func(b []byte) [][]byte { return [][]byte{b[:len(b)/3], b[len(b)/3 : 2*len(b)/3], b[2*len(b)/3:]} }
			first := "picturing.rar"
			if tc.stray {
				first = "Picturing.Elizabeth.part01.rar"
			}
			files := []fileSpec{
				{name: "picturing.nfo", parts: [][]byte{[]byte("notes")}},
				{name: first, parts: thirds(vols[0])},
				{name: "picturing.r00", parts: thirds(vols[1])},
				{name: "picturing.r01", parts: thirds(vols[2])},
				{name: "picturing.r02", parts: thirds(vols[3])},
			}
			cfg := Config{
				Providers:   []Provider{srv.provider("solo", 2, 1)},
				PostProcess: PostProcess{Unpack: true, DeleteArchives: true},
			}
			if tc.par2 {
				files = append(files,
					fileSpec{name: "picturing.par2", parts: [][]byte{partPayload(9, 100)}},
					fileSpec{name: "picturing.vol000+01.par2", parts: [][]byte{partPayload(8, 100)}})
				cfg.PostProcess.Par2 = true
				cfg.Repairer = fakeRepairer{available: true, repair: func(context.Context, string, string) (Par2Result, error) {
					return Par2Result{Repaired: true}, nil
				}}
			}
			nzb := buildNZB(t, srv, "Picturing.Elizabeth", files)
			if tc.refuse != "" {
				srv.refuse[tc.refuse] = 430
			}
			c, _, dataDir := newTestClient(t, cfg)
			id, err := c.Add(context.Background(), download.AddRequest{Name: "Picturing.Elizabeth", Payload: nzb})
			require.NoError(t, err)

			it := waitForTerminal(t, c, id)
			require.Equal(t, download.StatusFailed, it.Status, "message: %s", it.Message)
			require.Contains(t, it.Message, tc.says)
			require.Equal(t, tc.want, it.FailureReason, "message: %s", it.Message)
			require.Equal(t, tc.refused, download.UnpackRefused(it.Message), "message: %s", it.Message)
			_, err = os.Stat(filepath.Join(dataDir, "default", "Picturing.Elizabeth"))
			require.True(t, os.IsNotExist(err), "nothing is published")
		})
	}
}

// What the filesystem says is never the release's fault, whatever is
// missing: the errors are built the way the unpacker meets them.
func TestLocalUnpackFault(t *testing.T) {
	dir := t.TempDir()
	_, missingVolume := rardecode.OpenReader(filepath.Join(dir, "x.part01.r00"))
	require.Error(t, missingVolume)
	blocked := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(blocked, nil, 0o600))
	create := writeArchiveEntry(context.Background(), blocked, "Show.S01E01.mkv", nil, &unpackProgress{})
	require.Error(t, create)

	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"a volume that is not there":   {missingVolume, true},
		"an entry that cannot be made": {create, true},
		"no room":                      {fsops.ErrInsufficientSpace, true},
		"a password":                   {ErrEncrypted, true},
		"a checksum":                   {rardecode.ErrBadFileChecksum, false},
		"an archive that ends early":   {rardecode.ErrUnexpectedArcEnd, false},
		"a corrupt header":             {rardecode.ErrCorruptBlockHeader, false},
	} {
		assert.Equal(t, tc.want, localUnpackFault(tc.err), name)
	}
}
