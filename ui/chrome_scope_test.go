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
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAKeptTabIsNeverWalkedByTheLensOrTheDashboard (the designer's ruling
// "the kept tab costs nothing", R5-item-video-3, 2026-12-14): a kept library
// tab (#page-keep, 22,000 nodes for Movies) is in the document, and lens.js
// and dashboard.js walked it at every press, swap, settle and scroll with
// document-wide queries. The lens looks for a group under its root by id;
// dashboard.js under #page-body, and its lifecycle handlers return at once
// on a page that is neither the Dashboard nor an Activity page.
func TestAKeptTabIsNeverWalkedByTheLensOrTheDashboard(t *testing.T) {
	lens := readStatic(t, "static/lens.js")
	require.NotContains(t, lens, "document.querySelectorAll(GROUPS", "a group is looked for under its root")
	require.Contains(t, lens, `var ROOTS = { sidebar: "app-sidebar", strip: "page-body", toptabs: "page-body", tabbar: "app-tabbar" };`)
	require.Contains(t, lens, "root.querySelectorAll(SCOPED[key])")

	dash := readStatic(t, "static/dashboard.js")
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
	dash := readStatic(t, "static/dashboard.js")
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
	css := readStatic(t, "static/input.css")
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
	css := readStatic(t, "static/input.css")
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
	css := readStatic(t, "static/input.css")
	require.Contains(t, css, "[data-skip-link]:focus {\n  position: fixed;\n  top: calc(var(--sat) + 0.5rem);\n  left: calc(var(--sal) + 0.5rem);\n  z-index: 75;\n}")
}
