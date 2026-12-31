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

package fetch

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediainfo"
)

// A search for a language with no subtitle never writes over one that
// appeared while it ran; an upgrade names the one it replaces.
func TestASearchNeverWritesOverASubtitleItWasNotToldOf(t *testing.T) {
	root := t.TempDir()
	const logical = "/data/media/movies/Film (2020)/Film (2020).mkv"
	video := filepath.Join(root, "media/movies/Film (2020)/Film (2020).mkv")
	require.NoError(t, os.MkdirAll(filepath.Dir(video), 0o755))
	require.NoError(t, os.WriteFile(video, []byte("video"), 0o644))
	st, err := os.Stat(video)
	require.NoError(t, err)
	mine := filepath.Join(filepath.Dir(video), "Film (2020).es.srt")
	w := &Worker{DataDir: root}
	p := searchPlan{want: want{key: "es", lang: "es"}, toSRT: true, mediaPath: logical, probeHash: mediainfo.ProbeHash(logical, st.Size(), st.ModTime())}

	_, _, err = w.writeSidecar(t.Context(), p, []byte("fetched"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(mine, []byte("a person's"), 0o644))

	_, _, err = w.writeSidecar(t.Context(), p, []byte("fetched"))
	var taken *takenError
	require.ErrorAs(t, err, &taken)
	got, err := os.ReadFile(mine)
	require.NoError(t, err)
	assert.Equal(t, "a person's", string(got))

	p.replaces = true
	_, _, err = w.writeSidecar(t.Context(), p, []byte("better"))
	require.NoError(t, err)
	got, err = os.ReadFile(mine)
	require.NoError(t, err)
	assert.Equal(t, "better", string(got))
}
