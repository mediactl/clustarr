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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// arrival is the one movie these tests' library holds, on disk.
func arrival(t *testing.T) *catalogv1.Movie {
	t.Helper()
	return libMovie("default", "arrival", "Arrival", 2016, func(m *catalogv1.Movie) {
		m.Status.Phase, m.Status.HasFile = catalogv1.MoviePhaseImported, true
	})
}

// TestLiveStreamsMorphTheirRows (2026-10-21): every live page's stream
// container morphs its rows into each frame (idiomorph's htmx extension,
// hx-swap="morph:innerHTML") instead of replacing them, so a frame no longer
// tears down every card's poster, hover state and open menu; a library card
// carries an id for idiomorph to pair it by. The extension loads from the
// embedded static files beside htmx and the SSE extension.
func TestLiveStreamsMorphTheirRows(t *testing.T) {
	opts := libraryOpts(t, "default", arrival(t))
	srv := ui.NewServer(t.Context(), opts)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec
	}

	for _, path := range []string{"/static/idiomorph-ext.min.js", "/static/htmx-ext-preload.js"} {
		rec := get(path)
		require.Contains(t, rec.Header().Get("Content-Type"), "javascript", path)
		require.NotEmpty(t, rec.Body.Bytes(), path)
	}
	require.Contains(t, get("/static/idiomorph-ext.min.js").Body.String(), `defineExtension("morph"`)
	require.Contains(t, get("/static/htmx-ext-preload.js").Body.String(), `defineExtension('preload'`)

	// The library's stream sends a manifest, not markup (2026-11-10):
	// ui/static/library.js fetches the new and changed cards and morphs them
	// in itself, so its rows are no swap target.
	rows := tagWith(t, get("/library/movies").Body.String(), `id="library-rows"`)
	require.Contains(t, rows, `hx-ext="sse"`)
	require.Contains(t, rows, `hx-trigger="sse:art, sse:library-manifest"`)
	require.NotContains(t, rows, `sse-swap=`)
	require.Contains(t, get("/static/library.js").Body.String(), "Idiomorph.morph")

	for path, id := range map[string]string{
		"/unmatched":    "unmatched-rows",
		"/import-lists": "import-lists-rows",
	} {
		body := get(path).Body.String()
		head := body[:strings.Index(body, "</head>")]
		htmxAt := strings.Index(head, `src="/static/htmx.min.js?v=`)
		require.GreaterOrEqual(t, htmxAt, 0, path)
		for _, script := range []string{"/static/htmx-ext-sse.js", "/static/idiomorph-ext.min.js", "/static/htmx-ext-preload.js"} {
			require.Greater(t, strings.Index(head, `src="`+script+`?v=`), htmxAt, "%s loads %s after htmx", path, script)
		}
		container := tagWith(t, body, `id="`+id+`"`)
		require.Contains(t, container, `hx-ext="sse, morph"`, "%s: %s", path, container)
		require.Contains(t, container, `hx-swap="morph:innerHTML"`, "%s: %s", path, container)
		require.Contains(t, container, `sse-swap=`, "%s: %s", path, container)
	}

	card := tagWith(t, get("/library/movies").Body.String(), `data-ref="default/arrival"`)
	require.Contains(t, card, `id="card-movie-default-arrival"`, "idiomorph pairs a card by its id: %s", card)
}

// TestLibraryLinksPreload (2026-10-21): the preload extension is on for the
// whole page, a library card's link and the Library sub-menu's entries ask
// for their page on hover, and the pages they open say the browser may
// serve the click from that fetch -- without a Cache-Control the preload is
// a wasted request. A page that is not preloaded stays uncacheable.
func TestLibraryLinksPreload(t *testing.T) {
	opts := libraryOpts(t, "default", arrival(t))
	srv := ui.NewServer(t.Context(), opts)
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec
	}

	rec := get("/library/movies")
	body := rec.Body.String()
	require.Contains(t, tagWith(t, body, `<body `), `hx-ext="preload, morph"`)
	// Every link swaps the page body in place (owner, 2026-12-08): <body>
	// boosts them, and boost.js -- the first deferred script, so it readies
	// the links before htmx first processes <body> -- points each at
	// #page-body. <body> carries no target of its own, which every other
	// htmx element would inherit.
	bodyTag := tagWith(t, body, `<body `)
	require.Contains(t, bodyTag, `hx-boost="true"`)
	require.NotContains(t, bodyTag, `hx-target`)
	require.Less(t, strings.Index(body, `/static/boost.js`), strings.Index(body, `/static/jump.js`), "boost.js loads first")
	// lens.js takes a lens in flight out of the page before library.js
	// keeps the page, both at htmx:beforeSwap: it loads before.
	require.Less(t, strings.Index(body, `/static/lens.js`), strings.Index(body, `/static/library.js`), "lens.js loads before library.js")
	require.Positive(t, strings.Index(body, `/static/lens.js`))
	// Each navigation group is rendered with its lens in flight, hidden:
	// lens.js never adds an element (adding one restyles the whole page).
	for _, g := range []struct{ name, from, to string }{
		{"the sidebar's rows", `data-slot="sidebar-content"`, `data-slot="sidebar-footer"`},
		{"the section strip", `data-section-strip`, `</nav>`},
		{"the tablet's sections capsule", `data-toptabs`, `</nav>`},
		{"the phone's tab bar", `id="app-tabbar"`, `</nav>`},
	} {
		_, group, ok := strings.Cut(body, g.from)
		require.True(t, ok, g.name)
		group, _, ok = strings.Cut(group, g.to)
		require.True(t, ok, g.name)
		require.Equal(t, 1, strings.Count(group, `data-lens-glide`), "%s has one lens span", g.name)
		requireTag(t, group, `data-lens-glide`, `aria-hidden="true"`, ` hidden`)
	}
	settingsRow := requireTag(t, body[strings.Index(body, `id="app-nav"`):], `href="/settings"`, `data-nav-link`)
	require.Contains(t, settingsRow, `data-templ-dialog-close`, "a boosted row closes the phone's sheet too")
	at := strings.Index(body, `data-ref="default/arrival"`)
	require.Contains(t, requireTag(t, body[at:], `data-card-link`), `preload="mouseover"`)
	subnav := body[strings.Index(body, `id="app-nav"`):]
	entry := requireTag(t, subnav, `href="/library/movies"`, `data-nav-link`)
	require.Contains(t, entry, `data-nav-preload`, "the sidebar's library rows are fetched ahead by navcache.js: %s", entry)
	require.NotContains(t, entry, `preload="mouseover"`, "and not by the preload extension, whose click asked again")
	live := requireTag(t, subnav, `href="/livetv/guide"`, `data-nav-link`)
	require.NotContains(t, live, `data-nav-preload`, "the Live TV rows are fetched only when pressed")

	require.Empty(t, rec.Header().Get("Cache-Control"), "a library tab is kept by the page, not the HTTP cache")
	item := get("/library/default/movie/arrival")
	require.Equal(t, "private, max-age=10", item.Header().Get("Cache-Control"), "an item page is cacheable for the preload")
	require.Contains(t, item.Header().Values("Vary"), "HX-Request")
	require.Contains(t, item.Header().Values("Vary"), "HX-Boosted", "a boosted link gets the page where htmx gets a fragment")
	activity := get("/activity/transcodes")
	require.Empty(t, activity.Header().Get("Cache-Control"), "an Activity page is kept by the page, not the HTTP cache")
	require.Empty(t, get("/unmatched").Header().Get("Cache-Control"), "a page nothing preloads is not cached")
}
