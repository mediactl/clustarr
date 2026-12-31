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

package ui

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The web app's service worker (owner, 2026-12-02; until then the ui had
// none, "live data that a cache would only serve stale"). It keeps what
// does not go stale, and answers live data from a cache while the ui can be
// reached in one case only, a tap on a page it keeps:
//
//   - the static files, by the digest of their bytes, fetched once at
//     install and answered from the cache after;
//   - artwork asked for by its digest (/art/...?v=), which the server
//     already answers immutable;
//   - each document as it was last shown, answered only when the ui cannot
//     be reached (the request fails, or the ingress answers 502 to 504),
//     marked a kept copy (html[data-kept], views.keptBanner), which sends
//     no action; and /offline when no copy of the page is kept;
//   - a boosted link's page body (HX-Boosted: a tap) of a page it keeps,
//     first and at once (2026-12-31), marked Clustarr-Stale; pwa.js then
//     asks for it anew and morphs the answer in. Only the paths sw.js names
//     (KEPT_FIRST), each under its own age, never a path with a query, never
//     one kept before the last write, and no page across a sign-in or a
//     build.
//
// It answers nothing else. Every other htmx request passes untouched: a URL
// answers htmx a fragment and a navigation the whole page, and a cache
// holding both answers one for the other (Turbo's worker skips its frame
// requests for the same reason). So do the event streams, which a worker
// that proxied them would hold open after their page left, and every
// request that is not a GET, which it only notes: an action is never
// queued for later.
//
// The ui has no login of its own (--auth-mode anonymous, behind the
// ingress's): the worker keeps a response only when it carries this
// build's Clustarr-Build header (withBuild), which the ingress's login
// page does not, and never a redirected one. A kept document stays
// readable on the device after the ingress session has ended (owner,
// 2026-12-02: acceptable "as a starting point").
//
// The script is this file's sw.js under two constants, the build and the
// list to fetch at install, so its bytes change whenever a static file
// does and the browser installs it anew. A new worker takes over at once:
// nothing but the URLs couples it to a page, and an older page's digests
// miss its cache and go to the network.

//go:embed sw.js
var workerSource string

// workerOffline is the page the worker answers a navigation with when the
// ui cannot be reached and no copy of the page is kept.
const workerOffline = "/offline"

// workerRetired is /sw.js with the worker off: it replaces the worker a
// browser holds, deletes every cache and unregisters. It answers no fetch.
const workerRetired = `// The service worker is off (--service-worker=false): this one retires it.
self.addEventListener("install", function () {
  self.skipWaiting();
});
self.addEventListener("activate", function (e) {
  e.waitUntil(
    caches
      .keys()
      .then(function (keys) {
        return Promise.all(keys.map(function (k) { return caches.delete(k); }));
      })
      .then(function () {
        return self.registration.unregister();
      }),
  );
});
`

// workerScript is the worker for a build: sw.js under its build and the
// URLs it fetches at install.
func workerScript(build string, digests map[string]string) string {
	list, err := json.Marshal(workerPrecache(digests))
	if err != nil {
		panic("ui: marshal the worker's install list: " + err.Error())
	}
	return "const BUILD = " + jsString(build) + ";\nconst PRECACHE = " + string(list) + ";\n" +
		"const OFFLINE = " + jsString(workerOffline) + ";\n" + workerSource
}

// workerPrecache is what a worker fetches at install: every embedded static
// file by its digest, but the installed app's icons, which only the
// operating system asks for; and the offline page.
func workerPrecache(digests map[string]string) []string {
	urls := make([]string, 0, len(digests)+1)
	for name, digest := range digests {
		if strings.HasPrefix(name, "images/icons/icon-") {
			continue
		}
		urls = append(urls, "/static/"+name+"?v="+digest)
	}
	sort.Strings(urls)
	return append(urls, workerOffline)
}

func jsString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic("ui: quote a worker constant: " + err.Error())
	}
	return string(b)
}

var workerBody = workerScript(staticBuild, staticDigests)

// handleWorker serves /sw.js, at the site's root so its scope is the whole
// site: the worker, or the one that retires it. The browser is told to
// ask each time (it compares the bytes itself); pwa.js registers it with
// updateViaCache none for the browsers that would otherwise use the HTTP
// cache.
func (s *Server) handleWorker(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	body := workerRetired
	if s.opts.ServiceWorker {
		body = workerBody
	}
	_, _ = w.Write([]byte(body))
}

// handleOffline serves /offline, which the worker fetches at install and
// answers a navigation with when the ui cannot be reached and it keeps no
// copy of the page.
func handleOffline(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := views.Offline().Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the offline page", "err", err)
	}
}

// buildHeader names the build that answered (staticBuild): the worker
// keeps only a response of its own build, and a page reloads when an
// answer names another (pwa.js).
const buildHeader = "Clustarr-Build"

// refuseWhenStopping answers 503 to a request that arrives once the ui has
// begun to stop: its context (the server's, ui/run.go) is already
// cancelled, so every read under it fails and the page was answered 200
// with nothing in it -- a blank page for the reader at each roll, which
// the worker, an ingress or a browser can do nothing with (2026-12-02). A
// 503 says what happened: the worker answers its kept copy, and a proxy
// may ask another replica.
func refuseWhenStopping(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Err() != nil {
			w.Header().Set("Retry-After", "1")
			w.Header().Set("Connection", "close")
			http.Error(w, "the ui is stopping", http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withBuild names the build on every response but the Plex provider's and
// carries it to views.Shell with the static files' digests and whether the
// worker is on.
func (s *Server) withBuild(next http.Handler) http.Handler {
	b := views.Build{ID: staticBuild, Static: staticDigests, Worker: s.opts.ServiceWorker}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/plex/") {
			w.Header().Set(buildHeader, staticBuild)
		}
		next.ServeHTTP(w, r.WithContext(views.WithBuild(r.Context(), b)))
	})
}
