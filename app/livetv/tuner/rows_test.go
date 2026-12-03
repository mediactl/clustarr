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

package tuner_test

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/livetv/tuner"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/test/librarytest"
)

// The executor writes what it fetches as rows as well (the Live TV rows
// design, 2026-12-03): the playlist's live entries, as the stored object
// holds them -- a stream URL templated, never a credential -- and the
// guide's channels, which the data service pages for the ui.
func TestTheTunerWritesItsPlaylistAndGuideAsRows(t *testing.T) {
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, tables.Migrate(t.Context(), db, ""))

	p := newProvider(t)
	h := startWith(t, newStore(t), config(p.srv.URL), now, func(o *tuner.Options) { o.Tables = tables.NewWriter(db) })
	h.fetched(t)

	r := tables.NewReader(db)
	prov := tables.Provider{Namespace: key.Namespace, Name: key.Name}
	var entries int
	require.Eventually(t, func() bool {
		_, entries, err = r.PlaylistPage(t.Context(), prov, tables.PlaylistQuery{Limit: 100})
		return err == nil && entries > 0
	}, 5*time.Second, 20*time.Millisecond, "the playlist's rows are written")
	assert.Equal(t, 6, entries, "every live entry")
	page, _, err := r.PlaylistPage(t.Context(), prov, tables.PlaylistQuery{Limit: 100})
	require.NoError(t, err)
	for _, e := range page {
		assert.NotContains(t, e.URL, "/user/", e.Key)
		assert.NotContains(t, e.URL, "/pass/", e.Key)
		assert.True(t, strings.Contains(e.URL, "{username}") || !strings.Contains(e.URL, "/live/"), "a stream URL is stored templated: %s", e.URL)
	}
	src, err := r.Sources(t.Context(), prov)
	require.NoError(t, err)
	assert.NotEmpty(t, src[tables.KindPlaylist].Digest, "the batch names what it was made from")
	require.Eventually(t, func() bool {
		chs, err := r.GuideChannels(t.Context(), prov, "", 100)
		return err == nil && len(chs) > 0
	}, 5*time.Second, 20*time.Millisecond, "the guide's channels' rows are written")
	require.Eventually(t, func() bool {
		w, err := r.GuideWindow(t.Context(), prov, now.Add(-24*time.Hour), now.Add(7*24*time.Hour), 100, 0)
		return err == nil && w.Total > 0
	}, 5*time.Second, 20*time.Millisecond, "the guide index's rows are written after a render")
}
