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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// TestAKeptTabIsNeverWalkedByTheLensOrTheDashboard (the designer's ruling
// "the kept tab costs nothing", R5-item-video-3, 2026-12-14): a kept library
// tab (#page-keep, 22,000 nodes for Movies) is in the document, and lens.js
// and dashboard.js walked it at every press, swap, settle and scroll with
// document-wide queries. The lens looks for a group under its root by id;
// dashboard.js under #page-body, and its lifecycle handlers return at once
// on a page that is neither the Dashboard nor an Activity page.
func TestAKeptTabIsNeverWalkedByTheLensOrTheDashboard(t *testing.T) {
	lens := readStatic(t, "assets/js/lens.js")
	require.NotContains(t, lens, "document.querySelectorAll(GROUPS", "a group is looked for under its root")
	require.Contains(t, lens, `var ROOTS = { sidebar: "app-sidebar", strip: "page-body", toptabs: "page-body", tabbar: "app-tabbar" };`)
	require.Contains(t, lens, "root.querySelectorAll(SCOPED[key])")

	dash := readStatic(t, "assets/js/dashboard.js")
	for _, walk := range []string{
		`document.querySelectorAll("[data-dashboard-tabs], [data-activity-tabs]")`,
		`document.querySelectorAll('[data-slot="chart"]')`,
		`document.querySelectorAll(".recharts-tooltip-wrapper")`,
		`document.querySelectorAll("[data-fingerprint]")`,
		`document.querySelectorAll("[data-dashboard-page-list]")`,
		`document.querySelector(RANGE)`,
	} {
		require.NotContains(t, dash, walk, "a document-wide walk")
	}
	for _, guard := range []string{"function watchTabs() {\n    if (!onPage()) return;", "function hideReadouts() {\n    if (!onPage()) return;", "!window.MutationObserver || !onPage()) return;"} {
		require.Contains(t, dash, guard)
	}
}

// TestActivityPollAsksForAStalePanelOnce: a panel the poll did not redraw is
// marked stale when its count reports another fingerprint, a hidden list
// names the count's fingerprint so a quiet page polls 204, a panel answered
// for a tab no longer shown is not drawn over the open one, and showing a
// stale panel asks the poller once (R5-activity-dashboard-3).
func TestActivityPollAsksForAStalePanelOnce(t *testing.T) {
	dash := readStatic(t, "assets/js/dashboard.js")
	for _, want := range []string{
		`body.querySelectorAll("[data-count-for][data-list-fp]")`,
		`panel.toggleAttribute("data-stale", stale)`,
		`'[role="tabpanel"]:not([data-hidden])[data-stale]'`,
		`window.htmx.trigger(poller, "dashboard:page");`,
		"e.detail.shouldSwap = false;\n      panel.setAttribute(\"data-stale\", \"\");",
	} {
		require.Contains(t, dash, want)
	}
}

// TestTheChromeIsOpaqueUnderReduceTransparency (R5-item-video-2): every
// material tint is opaque at the root under the setting, in a block after
// the contrast block that sets the -dim tints too, so the top bar's glass
// (the back capsule, prev and next, the search circle, the sections and the
// sidebar toggle) is opaque as the tab bar and the hero are.
func TestTheChromeIsOpaqueUnderReduceTransparency(t *testing.T) {
	css := readStatic(t, "assets/css/input.css")
	block := regexp.MustCompile(`@media \(prefers-reduced-transparency: reduce\) \{\n  :root \{\n    --lg-tint-control: var\(--platter-solid-2\);\n    --lg-tint-control-dim: var\(--platter-solid-2\);\n    --lg-tint-bar: var\(--platter-solid\);\n    --lg-tint-bar-dim: var\(--platter-solid\);\n    --lg-tint-panel: var\(--platter-solid\);\n    --lg-tint-sheet: var\(--platter-solid\);\n  \}\n\}`)
	at := block.FindStringIndex(css)
	require.NotNil(t, at, "the opaque tints")
	for _, earlier := range []string{"--lg-tint-control-dim: rgba(24, 24, 28, 0.55);", "--lg-tint-control-dim: rgba(24, 24, 28, 0.7);"} {
		i := strings.LastIndex(css, earlier)
		require.Positive(t, i, earlier)
		require.Less(t, i, at[0], "the opaque tints follow %s", earlier)
	}
}

// TestTheTopRowHoldsAt320 (R5-lens-chaos-3): under 21.25rem the gap between
// the row's groups is 8 and the glass pill's segments stand at their hit
// with no padding of their own; every group holds its width.
func TestTheTopRowHoldsAt320(t *testing.T) {
	css := readStatic(t, "assets/css/input.css")
	require.Contains(t, css, "#library-page > [data-toolbar] > :not(form) {\n  flex-shrink: 0;\n}")
	require.Contains(t, css, "@media (width < 21.25rem) {\n  :root {\n    --toolbar-gap: 8px;\n  }\n  #library-page > [data-toolbar] .glass-pill[data-slot=\"button-group\"] {\n    padding-inline: 0;\n    gap: 0;\n  }\n}")
}

// TestTheSkipLinkIsInsideTheSafeArea (R5-carried-review-00e-3): the first
// Tab stop stands 8 inside the status bar's and the sensor's insets, above
// the chrome, by a data hook rule rather than utilities.
func TestTheSkipLinkIsInsideTheSafeArea(t *testing.T) {
	layout, err := os.ReadFile("views/layout.templ")
	require.NoError(t, err)
	require.Regexp(t, `<a href="#page-body" data-skip-link class="sr-only focus:not-sr-only [^"]*">Skip to content</a>`, string(layout))
	require.NotRegexp(t, `focus:top-2|focus:left-2`, string(layout))
	css := readStatic(t, "assets/css/input.css")
	require.Contains(t, css, "[data-skip-link]:focus {\n  position: fixed;\n  top: calc(var(--sat) + 0.5rem);\n  left: calc(var(--sal) + 0.5rem);\n  z-index: 75;\n}")
}

// TestTheChromeReadiesALinkAtItsPress (R6-shell-nav-1, the designer,
// 2026-12-14): a link a swap brings in is processed by htmx only at settle,
// 90 to 150 ms later, and a press in between was followed by the browser as
// a document load. boost.js's window click listener readies an unreadied
// boostable link (prepareLink, then htmx.process) and goes on as for a
// readied one; a press another script prevented, a modified or middle click
// and a link that is not boostable still return before anything is done.
func TestTheChromeReadiesALinkAtItsPress(t *testing.T) {
	boost := readStatic(t, "assets/js/boost.js")
	start := strings.Index(boost, `window.addEventListener("click", function (e) {`)
	require.Positive(t, start, "the window click listener")
	end := strings.Index(boost[start:], "\n  });\n")
	require.Positive(t, end)
	click := boost[start : start+end]
	steps := []string{
		"if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;",
		`if (a.getAttribute("hx-trigger") !== EVENT) {`,
		"if (!boostable(a)) return;",
		"prepareLink(a);",
		"window.htmx.process(a);",
		`if (a.hasAttribute("download") || samePage(a)) return;`,
		"e.preventDefault();",
		"aim(a);",
		"window.htmx.trigger(a, EVENT);",
	}
	at := 0
	for _, step := range steps {
		i := strings.Index(click[at:], step)
		require.GreaterOrEqual(t, i, 0, "in order: %s", step)
		at += i + len(step)
	}
}

// TestTheChromeLogsNoStreamDrop (R6-guide-console-event, the designer,
// 2026-12-14): a page's EventSource dropping as a document load leaves it
// made htmx log the bare Event (htmx-ext-sse's onerror, htmx:sseError).
// boost.js's console.error drops exactly that shape: one argument, an Event
// whose target is an EventSource.
func TestTheChromeLogsNoStreamDrop(t *testing.T) {
	boost := readStatic(t, "assets/js/boost.js")
	require.Contains(t, boost, "if (streamDrop(arguments)) return;\n    return consoleError.apply(this, arguments);")
	require.Contains(t, boost, "var ev = args.length === 1 ? args[0] : null;")
	require.Contains(t, boost, "ev instanceof Event && ev.target instanceof EventSource;")
}

// TestTheChromeCapsuleLightsLibraryForALibraryChild (R6-collections-users-2,
// the designer, 2026-12-14): the tablet's section capsule and the phone's
// tab bar read one Chrome.litSection, so a Library child (Import Lists,
// Unmatched, Users, Collections, Hubs) lights Library in both, and a page
// that names its section still lights it.
func TestTheChromeCapsuleLightsLibraryForALibraryChild(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	for path, want := range map[string]string{
		"/import-lists": "/library",
		"/unmatched":    "/library",
		"/dashboard":    "/dashboard",
		"/settings":     "/settings",
	} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		body := rec.Body.String()
		for _, bar := range []string{`<nav data-toptabs`, `<div id="app-tabbar"`} {
			i := strings.Index(body, bar)
			require.Positive(t, i, "%s: %s", path, bar)
			j := strings.Index(body[i:], "</nav>")
			require.Positive(t, j)
			lit := regexp.MustCompile(`<a href="([^"]+)"[^>]*aria-current="page"`).FindAllStringSubmatch(body[i:i+j], -1)
			if bar == `<div id="app-tabbar"` && want == "/settings" {
				require.Empty(t, lit, "%s: the tab bar has no Settings", path)
				continue
			}
			require.Len(t, lit, 1, "%s: %s lights one section", path, bar)
			require.Equal(t, want, lit[0][1], "%s: %s", path, bar)
		}
	}
	layout, err := os.ReadFile("views/layout.templ")
	require.NoError(t, err)
	require.Equal(t, 2, strings.Count(string(layout), "if e.Href == c.litSection() {"), "the capsule and the tab bar read litSection")
}
