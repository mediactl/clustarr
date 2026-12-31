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

// staticURL is the URL of the static file name ("app.css"): its path with
// the digest of its bytes, or the bare path when the build names none.
func staticURL(ctx context.Context, name string) string {
	if d := build(ctx).Static[name]; d != "" {
		return "/static/" + name + "?v=" + d
	}
	return "/static/" + name
}

// headScripts are the pages' own scripts the Shell's head loads, deferred,
// in this order, after htmx and its extensions. boost.js is first: it readies
// the links at htmx's first processing of <body>, at DOMContentLoaded.
// lens.js is before library.js: it takes a lens in flight out of the page
// before library.js keeps the page (both at htmx:beforeSwap).
// sheetdrag.js is right after modal.js (R6-overlay-B3): a phone sheet's drag
// closes it by the word modal.js answers for every dismissal.
// pullrefresh.js (2026-12-30) is after both: a pull never starts under a
// sheet, and it asks for the page through feedback.js's #page-refresh.
var headScripts = []string{
	"boost.js", "lens.js", "jump.js", "find.js", "settings.js", "library.js", "navcache.js", "art.js", "portals.js",
	"livetv.js", "listselect.js", "dashboard.js", "confirm.js", "shell.js",
	"feedback.js", "rowselect.js", "rowmenu.js", "actionbar.js", "hubs.js", "parallax.js", "glass.js",
	"modal.js", "sheetdrag.js", "pullrefresh.js", "pwa.js",
}

// headLibraries are htmx and its extensions, loaded before the page is
// parsed: the body's hx-ext names them. guide.js is one too (R5-content-B5,
// 2026-12-14): the TV Guide's inline call right after its grid places it
// before the first paint (livetv_guide.templ guideBody), which needs its
// placer defined while the page is parsed; it touches nothing until a guide
// is there.
var headLibraries = []string{"htmx.min.js", "htmx-ext-sse.js", "idiomorph-ext.min.js", "htmx-ext-preload.js", "guide.js"}
