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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// withServiceWorker serves the worker too.
func withServiceWorker(o ui.Options) ui.Options {
	o.ServiceWorker = true
	return o
}

func pwaGet(t *testing.T, h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var (
	headStaticURL = regexp.MustCompile(`(?:src|href)="(/static/[^"]+\.(?:js|css)[^"]*)"`)
	dataBuild     = regexp.MustCompile(`<html[^>]* data-build="([0-9a-f]+)"`)
)

// TestTheHeadNamesItsStaticFilesByTheirDigest holds the stylesheet and every
// script of a page's head to a URL that names its bytes (?v=), which the
// server answers immutable: until 2026-12-02 they were bare paths kept an
// hour, and a deploy's page ran the old scripts until the hour was up. A
// digest that is not this binary's -- a page another build's replica drew
// -- is answered with the file and never kept, and a bare path keeps its
// hour.
func TestTheHeadNamesItsStaticFilesByTheirDigest(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()
	page := pwaGet(t, h, "/library/tv").Body.String()
	head := page[:strings.Index(page, "</head>")]

	urls := headStaticURL.FindAllStringSubmatch(head, -1)
	require.Len(t, urls, 3, "the head's stylesheet, the page's script and the component bundle")
	seen := map[string]bool{}
	for _, m := range urls {
		u := strings.ReplaceAll(m[1], "&amp;", "&")
		if strings.HasPrefix(u, "/static/js/shadcn-templ-") {
			continue // the component bundle, whose file name is its digest
		}
		path, digest, ok := strings.Cut(u, "?v=")
		require.True(t, ok, "%s names no digest", u)
		require.Regexp(t, `^[0-9a-f]{16}$`, digest, u)
		seen[path] = true

		rec := pwaGet(t, h, u)
		require.Equal(t, http.StatusOK, rec.Code, u)
		assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"), u)
		assert.Equal(t, "no-cache", pwaGet(t, h, path+"?v=0000000000000000").Header().Get("Cache-Control"), "%s by another build's digest", path)
		assert.Equal(t, "public, max-age=3600", pwaGet(t, h, path).Header().Get("Cache-Control"), "%s by its bare path", path)
	}
	for _, path := range []string{"/static/css/app.css", "/static/js/app.js"} {
		assert.True(t, seen[path], "%s is in the head", path)
	}
}

// TestEveryAnswerNamesItsBuild holds a page, the fragment htmx is answered
// and a static file to the Clustarr-Build header, the build the document
// carries (data-build): the worker keeps only its own build's responses,
// which is also what tells the ui's answer from the ingress's login page,
// and pwa.js reloads a document whose next page body names another build.
func TestEveryAnswerNamesItsBuild(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()
	page := pwaGet(t, h, "/library/tv")
	m := dataBuild.FindStringSubmatch(page.Body.String())
	require.NotNil(t, m, "the document carries data-build")
	build := m[1]
	assert.Equal(t, build, page.Header().Get("Clustarr-Build"), "a page")
	assert.Equal(t, build, pwaGet(t, h, "/library/tv", "HX-Request", "true").Header().Get("Clustarr-Build"), "a fragment")
	assert.Equal(t, build, pwaGet(t, h, "/static/css/app.css").Header().Get("Clustarr-Build"), "a static file")
	assert.Equal(t, build, pwaGet(t, h, "/offline").Header().Get("Clustarr-Build"), "the offline page")
}

// TestTheServiceWorkerIsServedAtTheRoot holds /sw.js to the worker of this
// build: never kept by the browser, naming the build every response does,
// and listing for its install every static file of the head by the URL the
// head names it with, the fonts the stylesheet asks for and the offline
// page -- each answered by this build, which the worker requires of every
// one before it starts. The installed app's icons are the operating
// system's to fetch. And every page registers it.
func TestTheServiceWorkerIsServedAtTheRoot(t *testing.T) {
	h := ui.NewServer(t.Context(), withServiceWorker(emptyLibraryOpts(t))).Handler()
	page := pwaGet(t, h, "/library/tv").Body.String()
	head := page[:strings.Index(page, "</head>")]
	build := dataBuild.FindStringSubmatch(page)[1]
	require.Regexp(t, `<html[^>]* data-worker[ >]`, page, "the document asks pwa.js to register the worker")

	rec := pwaGet(t, h, "/sw.js")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/javascript")
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	js := rec.Body.String()
	require.Contains(t, js, `const BUILD = "`+build+`";`)
	require.Contains(t, js, `addEventListener("fetch"`)

	m := regexp.MustCompile(`(?m)^const PRECACHE = (\[.*\]);$`).FindStringSubmatch(js)
	require.NotNil(t, m, "the install list")
	var list []string
	require.NoError(t, json.Unmarshal([]byte(m[1]), &list))
	listed := map[string]bool{}
	for _, u := range list {
		listed[u] = true
		assert.NotContains(t, u, "/static/images/icons/icon-", "an app icon is not fetched at install")
		res := pwaGet(t, h, u)
		require.Equal(t, http.StatusOK, res.Code, u)
		assert.Equal(t, build, res.Header().Get("Clustarr-Build"), u)
		if strings.HasPrefix(u, "/static/") {
			assert.Contains(t, res.Header().Get("Cache-Control"), "immutable", "%s names this build's bytes", u)
		}
	}
	for _, u := range headStaticURL.FindAllStringSubmatch(head, -1) {
		assert.True(t, listed[strings.ReplaceAll(u[1], "&amp;", "&")] || strings.HasPrefix(u[1], "/static/js/"), "the head's %s is fetched at install", u[1])
	}
	assert.True(t, listed["/offline"], "the offline page is fetched at install")
	var fonts, bundle int
	for u := range listed {
		if strings.HasPrefix(u, "/static/fonts/") {
			fonts++
		}
		if strings.HasPrefix(u, "/static/js/") {
			bundle++
		}
	}
	assert.Equal(t, 2, fonts, "the stylesheet's two fonts")
	assert.Equal(t, 2, bundle, "the page's script and the component bundle")
}

// TestTheServiceWorkerCanBeRetired holds the way back from a worker that
// misbehaves (--service-worker=false): a browser keeps the worker it has
// until the script at its URL changes, so /sw.js becomes one that deletes
// every cache and unregisters, answering no request, and no page asks for
// a worker to be registered (pwa.js then unregisters what it finds).
func TestTheServiceWorkerCanBeRetired(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()
	rec := pwaGet(t, h, "/sw.js")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/javascript")
	assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
	js := rec.Body.String()
	assert.Contains(t, js, "self.registration.unregister()")
	assert.Contains(t, js, "caches.delete(")
	assert.NotContains(t, js, `"fetch"`, "the retiring worker answers nothing")

	page := pwaGet(t, h, "/library/tv").Body.String()
	assert.NotRegexp(t, `<html[^>]* data-worker[ >]`, page)
	requireLoaded(t, page, "pwa.js")
	assert.Contains(t, scriptSource(t, "pwa.js"), "getRegistrations", "pwa.js unregisters a worker the document does not ask for")
}

// TestAPageCanSayItIsAKeptCopy holds every page to the banner the worker's
// data-kept shows (hidden until then, by the stylesheet) with its Retry,
// and /offline to a page of the shell, never kept, that says the ui cannot
// be reached and offers the same Retry.
func TestAPageCanSayItIsAKeptCopy(t *testing.T) {
	h := ui.NewServer(t.Context(), withServiceWorker(emptyLibraryOpts(t))).Handler()
	for _, path := range []string{"/library/tv", "/activity/downloads", "/offline"} {
		page := pwaGet(t, h, path).Body.String()
		banner := tagWith(t, page, `id="kept-banner"`)
		assert.Contains(t, banner, `role="status"`, path)
		assert.Contains(t, page, "data-kept-time", path)
		assert.Contains(t, page, "data-kept-retry", path)
	}
	css := pwaGet(t, h, "/static/css/app.css").Body.String()
	assert.Contains(t, css, "#kept-banner{display:none}")
	assert.Regexp(t, `html\[data-kept\] #kept-banner\{[^}]*display:flex`, css)

	rec := pwaGet(t, h, "/offline")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	offline := rec.Body.String()
	assert.Contains(t, offline, "data-offline")
	assert.Contains(t, offline, "Clustarr cannot be reached")
	assert.Contains(t, offline, `data-nav-link`, "the sidebar opens the pages that are kept")
}

// TestTheInstalledAppOffersItsPages holds the manifest's shortcuts to pages
// the ui serves and its launch handler to the window the app already has.
func TestTheInstalledAppOffersItsPages(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()
	var m struct {
		Shortcuts []struct {
			Name string `json:"name"`
			URL  string `json:"url"`
		} `json:"shortcuts"`
		LaunchHandler struct {
			ClientMode []string `json:"client_mode"`
		} `json:"launch_handler"`
	}
	require.NoError(t, json.Unmarshal(pwaGet(t, h, "/manifest.webmanifest").Body.Bytes(), &m))
	require.Len(t, m.Shortcuts, 4)
	for _, s := range m.Shortcuts {
		assert.NotEmpty(t, s.Name)
		assert.Equal(t, http.StatusOK, pwaGet(t, h, s.URL).Code, s.URL)
	}
	assert.Equal(t, []string{"navigate-existing", "auto"}, m.LaunchHandler.ClientMode)
}

// TestARequestAfterTheUIBeganToStopIsRefused holds a request that arrives
// under an already cancelled context -- the server's, once it is told to
// stop -- to a 503: every read under it fails, and the page was answered
// 200 with nothing in it, which the worker then kept over its good copy
// (seen in a browser, 2026-12-02). A live request is served as ever.
func TestARequestAfterTheUIBeganToStopIsRefused(t *testing.T) {
	h := ui.NewServer(t.Context(), emptyLibraryOpts(t)).Handler()

	ctx, stop := context.WithCancel(t.Context())
	stop()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/tv", nil).WithContext(ctx))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))

	require.Equal(t, http.StatusOK, pwaGet(t, h, "/library/tv").Code)
}
