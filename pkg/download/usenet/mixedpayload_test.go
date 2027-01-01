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
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/download"
)

// A download that posts its episodes as plain files beside an archive of
// extras publishes both: the archive's files and the plain ones. Only the
// unpack folder was published, and the scratch copy holding the plain files
// was removed with the archive (talos, 2026-12-01: "[PrinceOtaku] Lupin III
// - Part IV [Dual Audio] [1080p]", 26 episodes posted as .mkv and an
// Extras .7z; 14.1 GB downloaded whole, 4 extras published, the import
// found nothing to import).
func TestAPlainFileBesideAnArchiveIsPublished(t *testing.T) {
	srv := newStubServer(t)
	extra := []byte("a textless opening")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("Extras/Textless Opening.mkv")
	require.NoError(t, err)
	_, err = w.Write(extra)
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	episode := append(partPayload(1, 400), partPayload(2, 400)...)
	nzb := buildNZB(t, srv, "Mixed", []fileSpec{
		{name: "Show - Episode 01 [1080p].mkv", parts: [][]byte{partPayload(1, 400), partPayload(2, 400)}},
		{name: "Show [1080p] extras.zip", parts: [][]byte{buf.Bytes()}},
	})

	c, scratch, dataDir := newTestClient(t, Config{
		Providers:   []Provider{srv.provider("solo", 2, 1)},
		PostProcess: PostProcess{Unpack: true, DeleteArchives: true},
	})
	id, err := c.Add(context.Background(), download.AddRequest{Name: "Mixed", Payload: nzb})
	require.NoError(t, err)
	it := waitForTerminal(t, c, id)
	require.Equal(t, download.StatusCompleted, it.Status, "message: %s", it.Message)

	out := filepath.Join(dataDir, "default", "Mixed")
	got, err := os.ReadFile(filepath.Join(out, "Show - Episode 01 [1080p].mkv"))
	require.NoError(t, err, "the plain episode is published beside the archive's files")
	require.Equal(t, episode, got)
	got, err = os.ReadFile(filepath.Join(out, "Extras", "Textless Opening.mkv"))
	require.NoError(t, err)
	require.Equal(t, extra, got)
	require.NoFileExists(t, filepath.Join(out, "Show [1080p] extras.zip"), "the archive itself is not published")
	scratchReleased(t, filepath.Join(scratch, "default", id, "content"))
}

// scratchReleased waits for a completed download's scratch copy to go: the
// job says it is completed before it removes it.
func scratchReleased(t *testing.T, dir string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, err := os.Stat(dir)
		return os.IsNotExist(err)
	}, 10*time.Second, 5*time.Millisecond, "the scratch copy of an extracted archive must be released")
}
