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
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The foot of the screen has one clearance (style guide §4.6; 2026-12-13,
// R4-content-B5, R4-lens-input-1, R4-carried-review-726-6): a toast and a
// focused control clear the highest foot bar showing through --foot-clear,
// and a table's selection bar is an html fact as the library's bulk bar is.
// The behaviour is proved in a browser (rounds/r4/fix-R4-content-B5:
// focus.js, sel.js, toast.js); this holds the rules it rests on.
func TestFocusIsNeverUnderAFootBar(t *testing.T) {
	raw, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	css := string(raw)

	// The two paddings are tokens, named once (R6-closeout-review-4): html's
	// scroll-padding and every negative scroll margin read them.
	require.Contains(t, css, ":root {\n  --scroll-pad-top: calc(var(--chrome-top) + 8px);\n  --scroll-pad-bottom: calc(max(var(--foot-clear), calc(var(--bulk-bar-bottom) + var(--bulk-bar-h))) + 8px);\n}", "a focused control is revealed clear of the chrome and the highest foot bar a page can show, a constant across Select")
	require.Contains(t, css, "html {\n  scroll-padding-top: var(--scroll-pad-top);\n  scroll-padding-bottom: var(--scroll-pad-bottom);\n}")
	require.Contains(t, css, "html[data-with-empty-nav-row] {\n  --scroll-pad-top: calc(var(--edge-h) + 8px);\n}")
	require.Contains(t, css, "[data-slot=\"select-content\"][data-align-trigger=\"false\"] [data-slot=\"select-item\"] {\n  scroll-margin-block: calc(-1 * var(--scroll-pad-top)) calc(-1 * var(--scroll-pad-bottom));\n}")
	require.Contains(t, css, "[data-slot=\"select-content\"][data-align-trigger=\"false\"] > [role=\"listbox\"] {\n  scroll-padding-block: var(--scroll-pad-top) var(--scroll-pad-bottom);\n}", "the list gives the margin back, so keyboard navigation keeps the active item in view")
	require.Contains(t, css, "#library-page > [data-toolbar] * {\n  scroll-margin-top: calc(-1 * var(--scroll-pad-top));\n}")
	require.Equal(t, 1, strings.Count(css, "var(--chrome-top) + 8px"), "the top padding's arithmetic is written once, in its token")
	views, err := os.ReadFile("views/collections.templ")
	require.NoError(t, err)
	require.NotContains(t, string(views), "scroll-margin", "a view's own scroll-margin class: the theme's tokens hold it")
	require.Contains(t, css, ":root {\n  --foot-clear: calc(var(--tabbar-bottom) + var(--tabbar-h));\n}")
	// The selection bars lift their readers, never the root (R6-carried-review-f4f-3).
	require.Contains(t, css, "html:is([data-with-bulk-bar], [data-with-selection-bar]):not([data-with-dialog], [data-with-pending-sheet]) [data-templ-limit][data-slot=\"toast-viewport\"] {\n    --foot-clear: calc(var(--bulk-bar-bottom) + var(--bulk-bar-h));\n  }")
	require.Contains(t, css, "html:is([data-with-bulk-bar], [data-with-selection-bar]) [data-templ-limit][data-slot=\"toast-viewport\"] {\n    --foot-clear: calc(var(--bulk-bar-bottom) + var(--bulk-bar-h));\n  }")
	require.Contains(t, css, "[data-selection-bar] {\n  bottom: var(--bulk-bar-bottom);\n}", "rowselect's bar stands on the bulk bar's tokens")
	require.Contains(t, css, "[data-selection-bar] > div {\n  height: var(--bulk-bar-h);\n}")
	// One lift per tier, never one per bar: under 48rem over --foot-clear, and from 48rem the
	// same lift inside the home indicator's safe area (R5-lens-bottom-4).
	require.Equal(t, 2, strings.Count(css, `[data-slot="toast-viewport"] {`+"\n    bottom:"), "one toast lift a tier, never one per bar")
	require.Equal(t, 1, strings.Count(css, "bottom: calc(var(--foot-clear) + 12px);\n  }\n}\n/* The selection bars lift the toasts"), "under 48rem")
	require.Equal(t, 1, strings.Count(css, "bottom: max(1rem, calc(var(--sab) + 0.5rem), calc(var(--foot-clear) + 12px));"), "from 48rem")
	require.NotContains(t, css, "3.625rem + 1.5rem", "no copy of a bar's arithmetic")

	srv, _ := episodeFixture(t)
	rs := staticScript(t, srv.Handler(), "rowselect.js")
	fact := jsFunction(t, rs, "barFact")
	require.Contains(t, fact, `"data-with-selection-bar"`)
	require.Contains(t, fact, `getElementById("page-body")`, "the page shown's bar, never a kept tab's")
	require.Contains(t, rs, `if (t && t.id === "page-body") document.documentElement.removeAttribute("data-with-selection-bar");`, "a page going out drops the fact")
	require.Contains(t, rs, `document.addEventListener("htmx:historyRestore", function () {`)
}

// A selecting table shows Select All (style guide §4.5.3; R4-content-B5,
// R4-carried-item-video-8): a visible capsule in its toolbar group, never a
// mark in a head that is sr-only on a season page; it sets the circles in
// frames, never an event per circle.
func TestSelectAllIsNeverInAHiddenHead(t *testing.T) {
	srv, _ := episodeFixture(t)
	rec := getPath(t, srv, "/library/default/series/andor/seasons/1", false)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	bar := from(t, body, "data-select-bar")
	bar = bar[:strings.Index(bar, "data-select-toggle")]
	requireTag(t, bar, "data-select-all", `data-glass="capsule"`, "hidden")
	require.Contains(t, bar, ">Select All<")
	require.Contains(t, bar, ">Deselect All<")
	head := from(t, body, `data-slot="table-header"`)
	head = head[:strings.Index(head, "</thead>")]
	require.NotContains(t, head, "data-select-all", "the head holds no Select All")

	rs := staticScript(t, srv.Handler(), "rowselect.js")
	all := jsFunction(t, rs, "selectAll")
	require.Contains(t, all, "later.splice(0, 60)", "the rows off screen 60 a frame")
	require.Contains(t, all, "requestAnimationFrame(next)")
}

// A list's row never navigates while it selects (R4-collections-users-3):
// Collections' title link has the hook --select-pass reaches, and a list's
// mark answers on the tier's minimum.
func TestAListRowNeverNavigatesWhileSelecting(t *testing.T) {
	srv, _ := collectionsServer(t, nil, plexCollection("up", refUP()))
	rec := get(t, srv, "/library/collections")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Regexp(t, `<a href="/library/collections/clustarr-system/up/edit"[^>]* data-row-open`, rec.Body.String(), "the title link is the row's link")
	// Never data-row-link, the empty link stretched by its own box
	// (position: absolute; inset: 0), which lifted the title out of the row
	// over the icon (R5-collections-users-1).
	require.NotRegexp(t, `<a href="/library/collections/clustarr-system/up/edit"[^>]* data-row-link`, rec.Body.String())

	raw, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	css := string(raw)
	require.Contains(t, css, "[data-select-scope] :is([data-row-open], [data-card-link], [data-row-link]) {\n  pointer-events: var(--select-pass);\n}")
	require.Contains(t, css, "[data-select-scope] [data-select-mark]::before {\n  content: \"\";")
	// The lifted hub row is opaque (R4-collections-users-1).
	lifted := from(t, css, "tr[data-dragging],\n[data-slot=\"table-body\"][data-reordering] > [data-slot=\"table-row\"][data-dragging] {")
	require.Contains(t, lifted[:300], "background: var(--platter-solid);")
}
