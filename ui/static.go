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
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"sort"
	"strings"

	"github.com/mediactl/clustarr/pkg/version"
)

// staticFiles embeds what the pages are served out of ui/assets, all of it
// committed: the stylesheet and the script the Shell's head links, each
// built and minified ahead of time by ui.go's go:generate lines (`make
// assets`; no Node, no CDN, no client fetch to a server this binary is not
// running) -- assets/css/app.css from assets/css/input.css by Tailwind, and
// assets/js/app.js from assets/js/input.js by esbuild: htmx, its extensions and
// every script of the pages in one file -- beside shadcn-templ's component
// bundle (assets/js/shadcn-templ-<digest>.js, components.Scripts); the Open
// Sans face the Plex theme names (ui/theme/plex.json): the latin and
// latin-ext variable woff2 subsets under assets/fonts, self-hosted so a page
// never fetches its text face from a third party, with the OFL beside them;
// the Clustarr mark (assets/images/shared/logo.svg, the sidebar brand) with its favicon
// and touch-icon rasters (favicon.svg, favicon-32.png,
// apple-touch-icon.png), which ui/views/layout.templ links from every
// page's head, and the installed app's icons (assets/images/icons/*.png, rendered
// from assets/images/icons/*.svg by `make icons`; manifest.go names them); and the
// provider logos an item page's IMDb, TMDB and TVDB links show
// (assets/images/shared/<provider>.svg, views.providerLinks). input.css,
// input.js and the scripts under assets/js that input.js imports are
// deliberately not embedded or served (2026-12-31): they are build-time
// inputs, and a page that named one would run it beside the bundle's copy.
// The service worker fetches every embedded file at install (sw.go), so a
// file no page asks for is not embedded -- but the bundle's source map
// (assets/js/app.js.map, esbuild --sourcemap; owner, 2026-12-31: "Should
// include Tree shaking, minification, and source maps"), which only a
// browser's developer tools ask for, by the bundle's last line: it has no
// digest, so no worker fetches it and it names no build (sourceMap).
//
//go:embed assets/css/app.css assets/js/app.js assets/js/app.js.map assets/js/shadcn-templ-*.js assets/fonts/*.woff2 assets/images/icons/*.png assets/images/icons/favicon.svg assets/images/shared/*.svg
var staticFiles embed.FS

// The distroless image has no /etc/mime.types, so Go's table would serve a
// woff2 as application/octet-stream and a strict browser would refuse it,
// and a source map as text/plain.
func init() {
	if err := mime.AddExtensionType(".woff2", "font/woff2"); err != nil {
		panic("ui: register woff2 media type: " + err.Error())
	}
	if err := mime.AddExtensionType(".map", "application/json"); err != nil {
		panic("ui: register the source map media type: " + err.Error())
	}
}

// staticCacheControl is set on a static file asked for by its bare path
// (a font from the stylesheet, an icon from the manifest, the provider
// logos). These assets change only when a new clustarr binary is deployed
// (they are embedded via go:embed, not read from disk); an hour is long
// enough to spare a browser from refetching them on every page, short
// enough that a reader is never more than an hour behind a fix.
const staticCacheControl = "public, max-age=3600"

// staticImmutable is set on a static file asked for by the digest of the
// bytes this binary holds (?v=, views.Build.Static): the URL names exactly
// these bytes, so a browser never asks again. Every stylesheet and script
// the shell's head links is asked for that way (2026-12-02), so a deploy's
// new page names new URLs at once, where a bare path left the old script
// in the browser's cache for up to the hour beside the new page.
const staticImmutable = "public, max-age=31536000, immutable"

// staticMismatch is set when ?v= names other bytes than this binary's: a
// page drawn by another build's replica during a roll. It is answered with
// this binary's file, as a bare path would be, and never kept, so the
// digest's URL never holds bytes it does not name.
const staticMismatch = "no-cache"

// staticDigests is each embedded static file's digest by its path under
// /static/ ("css/app.css", "fonts/inter-latin.woff2"): the ?v= a page names it
// with. staticBuild names this build to the browser: the digests and the
// binary's version in one, so it changes when a script, the stylesheet or
// the templates do. It is every response's Clustarr-Build header and the
// document's data-build (withBuild), the name of the service worker's
// caches and how a page tells that the ui was rolled under it (pwa.js).
var staticDigests, staticBuild = digestStatic()

func digestStatic() (map[string]string, string) {
	sub, err := fs.Sub(staticFiles, "assets")
	if err != nil {
		panic("ui: assets/ not found in embedded FS: " + err.Error())
	}
	digests := map[string]string{}
	err = fs.WalkDir(sub, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || sourceMap(path) {
			return err
		}
		b, err := fs.ReadFile(sub, path)
		if err != nil {
			return err
		}
		digests[path] = digestOf(b)
		return nil
	})
	if err != nil {
		panic("ui: digest the embedded static files: " + err.Error())
	}
	// The worker's own source names the build too: its caches are named
	// for the build, and a worker that keeps things differently must not
	// find another's.
	named := map[string]string{"/sw.js": digestOf([]byte(workerSource))}
	for name, digest := range digests {
		named[name] = digest
	}
	return digests, buildID(named, version.String())
}

// sourceMap is whether a static path is a script's source map: served, and
// neither digested, precached nor part of the build's name. A map is the
// bundle's sources whole, comments and all, about four times the bundle:
// nothing fetches one but developer tools, and it is always asked for by its
// bare path, so it is answered [staticMismatch] (no-cache) and a roll's new
// bundle never meets the last one's map.
func sourceMap(path string) bool {
	return strings.HasSuffix(path, ".map")
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// buildID is the build a set of static digests and a binary version name.
func buildID(digests map[string]string, binary string) string {
	names := make([]string, 0, len(digests))
	for name := range digests {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	h.Write([]byte(binary))
	for _, name := range names {
		h.Write([]byte{0})
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(digests[name]))
	}
	return hex.EncodeToString(h.Sum(nil)[:6])
}

// staticHandler serves ui/assets's embedded contents at the paths
// ui/routes.go mounts it under (today, "/static/"): [staticImmutable] when
// ?v= is this binary's digest of the file, [staticMismatch] when it is
// another's, [staticCacheControl] on a bare path. It panics if staticFiles
// does not contain an "assets" directory, which can only happen if the
// go:embed directive above and this function's fs.Sub call disagree about
// that path -- a compile-time-checkable mistake, not a runtime condition a
// caller could hit by making a request.
func staticHandler() http.Handler {
	sub, err := fs.Sub(staticFiles, "assets")
	if err != nil {
		panic("ui: assets/ not found in embedded FS: " + err.Error())
	}
	fileServer := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cc := staticCacheControl
		if v := r.URL.Query().Get("v"); v != "" {
			cc = staticMismatch
			if v == staticDigests[r.URL.Path] {
				cc = staticImmutable
			}
		}
		if sourceMap(r.URL.Path) {
			cc = staticMismatch
		}
		w.Header().Set("Cache-Control", cc)
		fileServer.ServeHTTP(w, r)
	})
}
