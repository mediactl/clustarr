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
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func backScript(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("static", name))
	require.NoError(t, err)
	return string(b)
}

// backFrom returns s from the first occurrence of marker on, at most n bytes.
func backFrom(t *testing.T, s, marker string, n int) string {
	t.Helper()
	i := strings.Index(s, marker)
	require.GreaterOrEqual(t, i, 0, "missing %q", marker)
	return s[i:min(len(s), i+n)]
}

// backHas fails, naming the hook, when src lacks it (never dumping src).
func backHas(t *testing.T, src, hook string) {
	t.Helper()
	if !strings.Contains(src, hook) {
		t.Errorf("missing hook %q", hook)
	}
}

// Back returns to the place, and nothing transient rides into history
// (the designer, R5-content-B1, 2026-12-14). The behaviour is proved in the
// browser (rounds/r5/fix-R5-content-B1: back.js, find.js, prog.js,
// drawer.js, chaos.js); this holds the hooks it rests on.
func TestBackOwnsItsScrollAndCarriesNothingTransient(t *testing.T) {
	shell := backScript(t, "shell.js")
	// One owner of Back's scroll: the entry's own (history.state.pageScroll),
	// written at the press, kept through htmx's {htmx: true}, and applied by
	// a hold at the restore, never at htmx:beforeHistorySave.
	backHas(t, shell, `document.addEventListener("pointerdown", pressLeaves, true);`)
	backHas(t, shell, `state = Object.assign({}, state, { pageScroll: st.pageScroll });`)
	restore := backFrom(t, shell, "function holdScroll(y)", 4000)
	backHas(t, restore, `holdScroll(st.pageScroll);`)
	backHas(t, restore, `performance.now() - h.at > 1500`)
	save := backFrom(t, shell, `"htmx:beforeHistorySave"`, 200)
	require.NotContains(t, save, "pageScroll", "the scroll is never read at the snapshot")

	// The drawer closes at a #page-body swap that leaves the page, before
	// library.js keeps it (capture), and a restore lets go of a hold whose
	// page took no snapshot.
	swap := backFrom(t, shell, `"htmx:beforeSwap",`, 300)
	backHas(t, swap, "hideOverlay(true);\n      syncSidebar();")
	backHas(t, swap, "true,\n  );")
	backHas(t, shell, "dropStaleHold();\n    shedHold();")
	backHas(t, shell, `["app-tabbar", "app-nav", "header-find"]`)

	// The Search circle opens the drawer with the caret in its field.
	find := backScript(t, "find.js")
	backHas(t, find, "shell.openDrawer(i, from)")
	backHas(t, shell, "if (want && panel.contains(want)) want.focus({ preventScroll: true });")

	// The search's results close at the snapshot and at a leaving swap.
	backHas(t, backFrom(t, find, `"htmx:beforeHistorySave"`, 80), "shutAll(true);")
	backHas(t, backFrom(t, find, `"htmx:beforeSwap",`, 500), "shutAll(true);")

	// The progress line ends with its request's loadend, however it ends;
	// navcache.js's answered request raises one too.
	fb := backScript(t, "feedback.js")
	backHas(t, fb, `xhr.addEventListener("loadend", onNavLoadend);`)
	backHas(t, fb, `window.addEventListener("popstate", function (e) {`)
	nc := backScript(t, "navcache.js")
	backHas(t, nc, `x.dispatchEvent(new ProgressEvent("loadend"));`)
}

// The tablet's drawer sits inside the safe area and moves as a sheet does
// (R5-lens-bottom-3, R5-lens-motion-2; style guide §4.3 and §12).
func TestTabletDrawerKeepsTheSafeAreaAndTheSheetsMotion(t *testing.T) {
	css := backScript(t, "input.css")
	block := backFrom(t, css, "@media (width >= 48rem) and (width < 64rem) {\n  [data-slot=\"sidebar-gap\"] {", 3000)
	backHas(t, block, "padding: calc(var(--sat) + 0.5rem) 0.5rem 0.5rem calc(var(--sal) + 0.5rem);")
	backHas(t, block, "left: calc((var(--sidebar-width) + var(--sal)) * -1);")
	backHas(t, block, "left var(--dur-4) var(--ease-sheet),")
	backHas(t, block, "padding-bottom: max(0.5rem, var(--sab));")
}
