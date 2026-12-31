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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The dashboard's rules that live in the stylesheet and the script (R3-content-B5):
// no browser harness runs here, so the text they depend on is guarded.
func TestDashboardRulesStandInTheSources(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		return string(b)
	}
	css := read("assets/css/input.css")
	js := read("assets/js/dashboard.js")
	tmpl := read("views/dashboard.templ")

	// The legend waits for the renderer; the script marks the panel placed.
	require.Contains(t, css, `[data-slot="chart"]:not([data-chart-placed]) .recharts-legend-wrapper {`)
	require.Contains(t, js, `"data-chart-placed"`)

	// Tiles keep whole words: fewer columns, never a word broken.
	require.Contains(t, tmpl, "@max-[calc(19rem+0.75rem)]/page:grid-cols-1")
	i := strings.Index(css, `[data-tile] > span:first-child {`)
	require.GreaterOrEqual(t, i, 0)
	rule := css[i : i+strings.Index(css[i:], "}")]
	require.NotContains(t, rule, "overflow-wrap")
	require.NotContains(t, rule, "hyphens")

	// A reorder drag slides over the table's own row transition.
	require.Contains(t, css, `[data-slot="table-body"][data-reordering] > [data-slot="table-row"]`)

	// A chart is drawn when its frame nears the view; a drawn one is morphed
	// against the answer's chart, a held one takes the answer's whole; a
	// frame's tab is not reported; what landed is kept for the next frame.
	require.Contains(t, js, "{ rootMargin: window.innerHeight + \"px 0px\" }")
	require.Contains(t, js, "to.replaceChildren(held.content);")
	require.Contains(t, js, "from.replaceChildren.apply(from, Array.prototype.slice.call(to.childNodes));")
	require.Contains(t, js, `if (root.hasAttribute("data-pending-tabs")) return;`)
	require.Contains(t, js, `document.cookie = "clustarr_dash="`)
	require.Contains(t, css, "[data-dashboard-skeleton] {\n  animation-delay: var(--art-pulse-wait, 1s);\n  animation-iteration-count: var(--art-pulse-runs, 15);")

	// Every tab names its panel, and the Range group is one tab stop.
	require.Contains(t, js, "nameTabs")
	require.Contains(t, js, `"radiogroup"`)
}

// What the Dashboard's frame leaves to the script and the stylesheet (the
// designer's follow-ups, 2026-12-31).
func TestTheDashboardFramesFollowUps(t *testing.T) {
	js := scriptSource(t, "dashboard.js")
	failed := jsFunction(t, js, "chartsFailed")
	require.Contains(t, failed, `elt.id !== "dashboard-charts-poller"`)
	require.Contains(t, failed, `querySelectorAll("[data-dash-chart-pending]")`, "a chart already landed stays")
	require.Contains(t, js, "document.addEventListener(name, chartsFailed);")

	css := scriptSource(t, "input.css")
	require.Contains(t, css, `[data-tab-unknown] [data-slot="tabs-trigger"][data-active] {`)
	require.Contains(t, css, `[data-dashboard-tabs="transcodes"] [data-tabs-skeleton] ~ * {`)

	// A strip fits its host's content box, not its padding too.
	fit := jsFunction(t, scriptSource(t, "shell.js"), "fitSegments")
	require.Contains(t, fit, "list.scrollWidth > room + 2")
	require.Contains(t, fit, "pad.paddingLeft")
}
