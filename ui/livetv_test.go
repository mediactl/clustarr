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

package ui_test

import (
	"bytes"
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// tvStore is what the Live TV pages read: the membus clustarr-livetv bucket
// holding the plans and the logos, and the rows of the embedded Postgres
// holding the playlists and guides, written by the executor's writer
// (pkg/iptv/tables) and served through the data service.
type tvStore struct {
	objects events.ObjectStore
	writer  *tables.Writer
	reader  *tables.Reader
}

// liveTVObjects is a membus clustarr-livetv bucket; a tvStore of it alone
// serves no rows.
func liveTVObjects(t *testing.T) tvStore {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(context.Background(), events.Default().ForSingleNode()))
	return tvStore{objects: bus.ObjectStore(events.BucketLiveTV)}
}

// liveTVStore is a tvStore with its rows on an embedded Postgres.
func liveTVStore(t *testing.T) tvStore {
	t.Helper()
	s := liveTVObjects(t)
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	require.NoError(t, tables.Migrate(t.Context(), db, ""))
	s.writer, s.reader = tables.NewWriter(db), tables.NewReader(db)
	return s
}

// tvRowsKey is argon-tv's rows' key, as the data service reads it.
var tvRowsKey = tables.Provider{Namespace: tvKey.Namespace, Name: tvKey.Name}

func (s tvStore) playlist(t *testing.T, pl livetvstore.Playlist) {
	t.Helper()
	_, err := s.writer.ReplacePlaylist(t.Context(), tvRowsKey, "p", pl)
	require.NoError(t, err)
}

func (s tvStore) guideChannels(t *testing.T, gc []livetvstore.GuideChannel) {
	t.Helper()
	_, err := s.writer.ReplaceGuideChannels(t.Context(), tvRowsKey, "c", gc)
	require.NoError(t, err)
}

func (s tvStore) guide(t *testing.T, ix livetvstore.GuideIndex) {
	t.Helper()
	_, err := s.writer.ReplaceGuide(t.Context(), tvRowsKey, "g", ix)
	require.NoError(t, err)
}

func TestLogoRouteServesTheStoredCopyAndRefusesABadHash(t *testing.T) {
	store := liveTVObjects(t).objects
	key := types.NamespacedName{Namespace: "media", Name: "argon-tv"}
	src := "https://pl.example/espn.png"
	png := []byte("\x89PNG\r\n\x1a\nlogo")
	_, err := store.Put(context.Background(), livetvstore.LogoObject(key, src), bytes.NewReader(png), events.ObjectMeta{Headers: map[string]string{"Content-Type": "image/png"}})
	require.NoError(t, err)
	srv := ui.NewServer(t.Context(), ui.Options{LiveTV: store})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, views.LogoPath(views.ProviderKey(key), src), nil))
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "image/png", rec.Header().Get("Content-Type"))
	assert.Equal(t, png, rec.Body.Bytes())
	etag := rec.Header().Get("ETag")
	require.NotEmpty(t, etag)

	req := httptest.NewRequest(http.MethodGet, views.LogoPath(views.ProviderKey(key), src), nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	assert.Equal(t, http.StatusNotModified, rec.Code)

	for _, path := range []string{
		"/livetv/logo/media/argon-tv/zz",
		"/livetv/logo/media/argon-tv/" + "0123456789abcdef0123456789abcdef",
		views.LogoPath(views.ProviderKey{Namespace: "media", Name: "other"}, src),
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		assert.Equal(t, http.StatusNotFound, rec.Code, path)
	}
	rec = httptest.NewRecorder()
	ui.NewServer(t.Context(), ui.Options{}).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, views.LogoPath(views.ProviderKey(key), src), nil))
	assert.Equal(t, http.StatusNotFound, rec.Code, "no store, no logo")
}
