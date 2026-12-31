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

package views

import "context"

// Build is what the Shell knows of the binary that draws it, carried in the
// request's context (ui.withBuild) beside the ShellState.
type Build struct {
	// ID names the build (ui.staticBuild): the document's data-build, which
	// pwa.js holds against each answer's Clustarr-Build header to tell
	// that the ui was rolled under the page.
	ID string
	// Static is each embedded static file's digest by its path under
	// /static/: the ?v= the head names a stylesheet or a script with, which
	// the server answers immutable (ui.staticHandler).
	Static map[string]string
	// Worker says the service worker is on (--service-worker): the document
	// carries data-worker, and pwa.js registers /sw.js. Off, pwa.js
	// unregisters the one a browser holds.
	Worker bool
}

type buildKey struct{}

// WithBuild carries b to the Shell rendered under ctx.
func WithBuild(ctx context.Context, b Build) context.Context {
	return context.WithValue(ctx, buildKey{}, b)
}

// build is the request's Build, the zero value when none was set (a test, a
// page rendered without the middleware): bare static paths, no worker.
func build(ctx context.Context) Build {
	b, _ := ctx.Value(buildKey{}).(Build)
	return b
}

// staticURL is the URL of the static file name ("css/app.css"): its path with
// the digest of its bytes, or the bare path when the build names none.
func staticURL(ctx context.Context, name string) string {
	if d := build(ctx).Static[name]; d != "" {
		return "/static/" + name + "?v=" + d
	}
	return "/static/" + name
}

// appScript is the page's one script under /static/: every script of
// ui/assets, htmx and its extensions first, built into one minified file by
// esbuild from assets/js/input.js, which holds their order and why (ui/ui.go;
// `make assets`). The Shell's head loads it deferred: it runs once the page
// is parsed and before DOMContentLoaded, as the pages' own scripts always
// did. htmx, its extensions and guide.js blocked the parse before
// (2026-12-14, R5-content-B5); deferred, a guide's inline call
// (livetv_guide.templ guideBody) finds no placer on a cold load, and
// guide.js places that guide as it runs, once the page is parsed, the theme
// keeping its hours and programmes hidden until then.
const appScript = "js/app.js"
