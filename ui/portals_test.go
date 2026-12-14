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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui"
)

// A dialog htmx swaps in -- the episode, book and season-search modals --
// is moved to <body> by shadcn-templ's portal before htmx settles the swap,
// so htmx never processed anything inside it and an interactive search's
// panel never polled (2026-10-19). Every page links portals.js, which
// processes such a dialog once the swap that declared it has loaded.
func TestEveryPageProcessesTheDialogsHTMXSwapsIn(t *testing.T) {
	srv := ui.NewServer(t.Context(), emptyLibraryOpts(t))
	h := srv.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/tv", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	headEnd := strings.Index(body, "</head>")
	require.GreaterOrEqual(t, headEnd, 0)
	require.Regexp(t, regexp.MustCompile(`<script[^>]*src="/static/portals\.js\?v=[0-9a-f]+"`), body[:headEnd])

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/portals.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	for _, hook := range []string{"htmx:load", "data-base-ui-portal", "treeParent", "htmx.process"} {
		require.Contains(t, rec.Body.String(), hook)
	}
}

// TestAnOpenPopupNeverLetsATouchScrollThePage (the designer's ruling
// R5-lens-bottom-1, 2026-12-14; style guide §5.9): the vendored
// useAnchoredPopupScrollLock skips the lock for a touch open unless the popup
// is nearly the screen's width, so a swipe beside an open menu or select
// scrolled the page 335 to 1,159 px. portals.js wraps it to ask for a mouse
// open's lock, locks a popover on a coarse pointer while it is open, and lets
// go of a lock only after the finger has lifted; it never stops a touch, so
// the long-press menu still consumes its own lift.
func TestAnOpenPopupNeverLetsATouchScrollThePage(t *testing.T) {
	vendored := readStatic(t, "components/baseui/scroll_lock.js")
	require.Contains(t, vendored, "touchOpenShouldLockScroll", "the vendored rule the wrap answers")
	require.Contains(t, vendored, "anchoredPopup: anchoredPopupScrollLock")

	js := readStatic(t, "static/portals.js")
	require.Contains(t, js, "inner(enabled, false, positioner, reference)", "a touch open locks as a mouse open does")
	require.Contains(t, js, "sl.anchoredPopup = locks")
	require.Contains(t, js, `matchMedia("(pointer: coarse)")`, "the popover locks on a coarse pointer only")
	require.Contains(t, js, `'[data-slot="popover-content"]'`)
	require.Contains(t, js, "sl.acquire(trigger || popup)")
	require.Contains(t, js, "untilLift(", "a lock let go mid-swipe waits for the lift")
	require.Contains(t, js, "const LIFT_HOLD = 150;", "and for the swipe's fling after it")
	require.NotContains(t, js, "preventDefault", "the lock never changes how a touch ends")
	require.Contains(t, js, `at.addEventListener("touchend", end, { passive: true });`, "a lift is heard on the node it began on")
	require.Contains(t, js, `["touchend", "touchcancel"].forEach((t) => document.addEventListener(t, lifted, { capture: true, passive: true }));`)
}

// TestAToastNeverLeavesTheSafeArea (R5-lens-bottom-4, style guide §4.6): from
// 48rem a toast clears the home indicator and the side insets and stands 12
// above a foot bar; under 40rem the vendored viewport is anchored on both
// sides and the left one clears --sal.
func TestAToastNeverLeavesTheSafeArea(t *testing.T) {
	css := readStatic(t, "static/input.css")
	block := func(marker string) string {
		t.Helper()
		i := strings.Index(css, marker)
		require.GreaterOrEqual(t, i, 0, marker)
		j := strings.Index(css[i:], "}\n}")
		require.Greater(t, j, 0, marker)
		return css[i : i+j]
	}
	narrow := block("@media (width < 40rem) {\n  [data-slot=\"toast-viewport\"]")
	require.Contains(t, narrow, "left: max(1rem, calc(var(--sal) + 0.5rem));")
	require.Contains(t, narrow, "right: max(1rem, calc(var(--sar) + 0.5rem));")
	require.Contains(t, block("@media (width >= 40rem) {\n  [data-slot=\"toast-viewport\"]"), "right: max(1rem, calc(var(--sar) + 0.5rem));")
	require.Contains(t, block("@media (width < 48rem) {\n  [data-slot=\"toast-viewport\"]"), "bottom: calc(var(--foot-clear) + 12px);")
	require.Contains(t, block("@media (width >= 48rem) {\n  [data-slot=\"toast-viewport\"]"),
		"bottom: max(1rem, calc(var(--sab) + 0.5rem), calc(var(--foot-clear) + 12px));")
}

// TestAToastClosedByALayerNeverSlidesOverIt (R5-carried-overlay-B2-regression-1,
// style guide §4.6): presenting a sheet, an alert or a pending frame marks each
// open toast and holds the transform it has and the viewport's foot before the
// vendored close; the stylesheet fades it in place over --dur-1, reduced motion
// too. Its timeout, swipe and own close keep the component's exit.
func TestAToastClosedByALayerNeverSlidesOverIt(t *testing.T) {
	js := readStatic(t, "static/feedback.js")
	fn := upTo(t, from(t, js, "function closeToasts()"), "\n  }\n")
	mark, held, closed := strings.Index(fn, `"data-layer-dismissed"`), strings.Index(fn, "--toast-held-transform"), strings.Index(fn, "window.templ.toast.close()")
	require.True(t, mark > 0 && held > 0 && closed > mark && closed > held, "marked and held before the vendored close")
	require.Contains(t, fn, "holdStand(viewport())", "the viewport's foot is held while it fades")
	require.Contains(t, js, `v.setAttribute("data-foot-held", "")`)

	css := readStatic(t, "static/input.css")
	rule := upTo(t, from(t, css, "[data-slot=\"toast\"][data-layer-dismissed][data-ending-style] {"), "}")
	require.Contains(t, rule, "transform: var(--toast-held-transform, none);")
	require.Contains(t, rule, "opacity: 0;")
	require.Contains(t, rule, "transition: opacity var(--dur-1) var(--ease-out);")
	reduced := from(t, css, "[data-slot=\"toast\"][data-layer-dismissed][data-ending-style] {")
	require.Contains(t, reduced, "@media (prefers-reduced-motion: reduce) {\n  [data-slot=\"toast\"][data-layer-dismissed][data-ending-style] {\n    transition-property: opacity !important;\n    transition-duration: var(--dur-1) !important;")
}

// TestASheetFrameHoldsWhenItsErrorSlotFills (R5-add-flow-1, style guide
// §4.5.4 "A failure lands in the sheet"): before an error slot in an open sheet
// fills -- the server's FormError retargeted into it, or feedback.js's own
// no-answer fill -- the sheet takes its present height, so the bar, Cancel and
// the verb stay where the finger pressed; its close and next open let it go.
func TestASheetFrameHoldsWhenItsErrorSlotFills(t *testing.T) {
	js := readStatic(t, "static/feedback.js")
	require.Contains(t, js, `var SLOT = "[data-sheet-error], [data-add-error]";`)
	require.Contains(t, js, `sheet.setAttribute("data-frame-held", "")`)
	require.Contains(t, js, "if (e.detail && e.detail.shouldSwap) holdFrame(e.detail.target);", "a swap into a slot holds first")
	for _, fn := range []string{"function ownFailure(e)", "function sheetFailure(e)"} {
		body := upTo(t, from(t, js, fn), "\n  }\n")
		hold, fill := strings.Index(body, "holdFrame("), strings.Index(body, ".replaceChildren(")
		require.True(t, hold > 0 && fill > hold, "%s holds the frame before it fills the slot", fn)
	}
	require.Contains(t, js, `document.addEventListener("dialog-close", function (e) { releaseFrame(e.target); });`)
	require.Contains(t, js, "if (e.detail && e.detail.open) releaseFrame(e.target);")
}
