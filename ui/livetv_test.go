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
	"os"
	"regexp"
	"strings"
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

// tvRowsKey is acme-tv's rows' key, as the data service reads it.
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
	key := types.NamespacedName{Namespace: "media", Name: "acme-tv"}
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
		"/livetv/logo/media/acme-tv/zz",
		"/livetv/logo/media/acme-tv/" + "0123456789abcdef0123456789abcdef",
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

// Live TV's bottom surfaces are sheets by construction (the designer's
// ruling R3-overlay-B5, 2026-12-08; style guide §4.5.4, "Other bottom
// surfaces"): under their sheet widths the filter and the inspector are
// views.Sheet dialogs, which livetv.js fills with the page's one set of
// filter fields or its one playlist pane; no hand-made frame is left in
// input.css. Edit Channel is built as its bulk sibling, and every Live TV
// opener names the sheet its pending frame stands for.
func TestLiveTVBottomSurfacesAreSheets(t *testing.T) {
	srv, _ := channelsFixture(t)
	body := get(t, srv, "/livetv/channels").Body.String()

	requireTag(t, body, `id="channels-filter-sheet"`, `data-filter-sheet`, `data-form-dialog="sm"`, `data-sheet="details"`)
	requireTag(t, body, `id="channels-inspector-sheet"`, `data-inspector-sheet`, `data-form-dialog="md"`, `data-sheet="details"`)
	filter := upTo(t, from(t, body, `id="channels-filter-sheet"`), `data-modal-body`)
	assert.Contains(t, filter, ">Filter<")
	assert.Contains(t, filter, "data-sheet-done")
	inspector := upTo(t, from(t, body, `id="channels-inspector-sheet"`), `data-modal-body`)
	assert.Contains(t, inspector, ">Add Channels<")
	// One set of fields, one pane: livetv.js moves them, never copies.
	assert.Equal(t, 1, strings.Count(body, "data-filter-fields"))
	assert.Equal(t, 1, strings.Count(body, `id="playlist-pane"`))
	assert.NotContains(t, body, "data-filter-done", "the popover has no Done; the sheet's bar has it")
	for _, m := range regexp.MustCompile(`<input type="(?:radio|checkbox)" name="(?:state|noguide|nologo|offplex)"[^>]*>`).FindAllString(body, -1) {
		assert.Contains(t, m, `form="channels-filter"`, "a field outside the form still posts with it: %s", m)
	}
	requireTag(t, body, `id="channels-filter"`, `hx-select-oob="#channels-summary,#channels-filter-count,#channels-filter-reset"`)
	assert.Contains(t, body, `id="channels-filter-reset"`)

	// The openers' pending frames read their sheets' titles.
	requireTag(t, body, `id="open-iptvchannels-media-acme-tv-espn"`, `data-sheet-title="Edit Channel"`)
	requireTag(t, body, `hx-get="/livetv/channels/media/acme-tv-espn/epg"`, `data-sheet-title="Guide Channel"`)

	// Edit Channel: every group is a sheet group header over one sheet
	// group, the Active switch before its label (row-reverse draws the
	// label leading), and the form novalidate.
	req := httptest.NewRequest(http.MethodGet, "/livetv/channels/media/acme-tv-espn/edit", nil)
	req.Header.Set("Hx-Request", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	sheet := rec.Body.String()
	requireTag(t, sheet, `id="channel-sheet"`, "novalidate")
	assert.NotContains(t, sheet, "data-filter-rows")
	assert.NotContains(t, sheet, "data-group-header")
	heads := regexp.MustCompile(`<h3 data-sheet-group-header>([^<]*)</h3>\s*<div data-sheet-group[ >]`).FindAllStringSubmatch(sheet, -1)
	var names []string
	for _, h := range heads {
		names = append(names, h[1])
	}
	assert.Equal(t, []string{"General", "Guide", "Stream", "Advanced"}, names, "every group a header over one sheet group")
	assert.Equal(t, len(heads), strings.Count(sheet, "data-sheet-group>")+strings.Count(sheet, "data-sheet-group "), "no group without its header")
	assert.Less(t, strings.Index(sheet, `id="channel-active"`), strings.Index(sheet, `for="channel-active"`), "the switch precedes its label")
	requireTag(t, sheet, `hx-get="/livetv/channels/media/acme-tv-espn/epg"`, `data-sheet-title="Guide Channel"`)
	requireTag(t, sheet, `data-channel-all-settings`, `data-sheet-title="Edit Channel"`)
	for _, route := range []string{"category", "plex"} {
		if i := strings.Index(sheet, `/acme-tv-espn/`+route+`"`); i >= 0 {
			want := map[string]string{"category": "Category", "plex": "Plex Lineup"}[route]
			requireTag(t, sheet, `/acme-tv-espn/`+route+`"`, `data-sheet-title="`+want+`"`)
		}
	}

	requireLoaded(t, body, "livetv.js")
	js := scriptSource(t, "livetv.js")
	// Reset clears the fields in place. The sheet's history is modal.js's,
	// as every sheet's (R4-overlay-B1): its changes take the sheet's own
	// entry over and the address follows at the close, so livetv.js keeps
	// no history code of its own.
	for _, hook := range []string{`"channels-filter-sheet"`, `"channels-inspector-sheet"`, "window.templ.dialog.open(el, opener)", "htmx.trigger(f, \"change\")", "clearInspector();", `closest("[data-filter-reset]")`} {
		assert.Contains(t, js, hook)
	}
	for _, gone := range []string{"holdHistory", "settleURL", "filterClosed", "onSheetEntry", "setTimeout(after, 2000)", "data-picker-filter", `setAttribute("hx-history"`, `setAttribute("hx-push-url"`} {
		assert.NotContains(t, js, gone, "the Filter sheet keeps no history code of its own")
	}
	css, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	for _, gone := range []string{"[data-filter-panel][data-closing]", "html[data-inspector-closing] [data-channels-inspector]", "[data-filter-panel-bar] [data-filter-done]", "[data-channel-sheet] [data-group-header]"} {
		assert.NotContains(t, string(css), gone, "the Sheet supplies this frame now")
	}
}
