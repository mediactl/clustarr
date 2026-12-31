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
)

// sheetFacts are the facts on <html> that opening or closing a sheet, or
// its pending frame, sets or clears.
var sheetFacts = regexp.MustCompile(`html(?:\[data-(?:with-dialog|with-pending-sheet|with-leaving-sheet|filter-open|inspector-open)\]|:is\(\[data-with-[a-z-]+\](?:,\s*\[data-with-[a-z-]+\])*\))([^{},]*)`)

// slotSubjects lists the rules keyed on a sheet's fact whose styled element
// is known by a [data-slot] alone. Chrome keys the invalidation of a
// descendant rule by the attribute's name, not its value, so such a rule
// restyles every [data-slot] element of the page when the fact changes.
func slotSubjects(css string) []string {
	var out []string
	for _, m := range sheetFacts.FindAllStringSubmatch(css, -1) {
		rest := strings.TrimSpace(m[1])
		if rest == "" {
			continue
		}
		parts := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '>' || r == '~' || r == '+' })
		subject := parts[len(parts)-1]
		if strings.HasPrefix(subject, "[data-slot") && strings.Count(subject, "[") == 1 && !strings.ContainsAny(subject, "#.") {
			out = append(out, m[0])
		}
	}
	return out
}

// TestASheetsFactRestylesOnlyRareElements: opening the category picker on
// Live TV's Channels (39k elements) restyled 20,470 of them in one pass,
// 0.7 to 0.9 s, and closing it again (2026-12-08, R2-overlay-B1): the rule
// `html[data-with-dialog] [data-slot=alert-dialog-overlay]` (an alert's
// lighter scrim over a sheet) was invalidated for every [data-slot] element
// at each change of the fact. The alert's scrim is marked by modal.js now
// ([data-over-sheet]); no rule keyed on a sheet's fact is styled by a
// [data-slot] alone.
func TestASheetsFactRestylesOnlyRareElements(t *testing.T) {
	require.Equal(t, []string{"html[data-with-dialog] [data-slot=alert-dialog-overlay]"},
		slotSubjects(`html[data-with-dialog] [data-slot=alert-dialog-overlay]{opacity:1}html[data-with-dialog] :is([data-tabbar],[data-bottom-bar]){visibility:hidden}`),
		"the scan finds the rule of the kind, so it reads the stylesheet")
	css, err := os.ReadFile("assets/css/app.css")
	require.NoError(t, err)
	require.Empty(t, slotSubjects(string(css)),
		"a rule keyed on a sheet's fact on <html> is styled by a [data-slot] alone: every [data-slot] "+
			"element is restyled at each open and close; mark the element itself (docs/claude/ui.md, "+
			"\"A sheet presents in the frame of the tap\")")
}

// TestTheLayoutHoldsThePendingSheetFrame: modal.js presents the frame a
// fetched sheet stands in while its answer is on the way from the layout's
// <template id="sheet-pending"> (views.SheetPending, style guide §4.5.4,
// Presenting): a dialog marked busy, its bar with Cancel, the vendored
// spinner, right after the modal region.
func TestTheLayoutHoldsThePendingSheetFrame(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	page := rec.Body.String()
	at := strings.Index(page, `<div id="modal"></div><template id="sheet-pending">`)
	require.GreaterOrEqual(t, at, 0, "the template follows the modal region")
	end := strings.Index(page[at:], "</template>")
	require.Greater(t, end, 0)
	frame := page[at : at+end]
	for _, want := range []string{
		`data-sheet-pending role="dialog" aria-modal="true" aria-busy="true" aria-label="Loading"`,
		`data-sheet-pending-frame`, `data-sheet-bar`, `data-sheet-pending-cancel`,
		`data-sheet-pending-title`, `data-slot="spinner"`, `data-sheet-pending-body`,
	} {
		require.Contains(t, frame, want)
	}
	require.NotContains(t, frame, `data-slot="dialog-content"`,
		"the frame is no dialog of the runtime's: modal.js and pageFacts would take it for an open sheet")
}

// TestModalJSLayerStateIsOneMachine guards the round-5 overlay ruling
// (R5-overlay-B1; style guide §4.5.4, Presenting, Closing, Focus on open):
// a layer never opens inert (the sheet's Delete alert took no focus on its
// second open, R5-lens-input-2; the Definition picker lost it to <body>,
// R5-settings-1) and a guard gives a focus fallen to <body> back to the
// topmost layer; Escape is the topmost layer's alone wherever the focus
// is; Back with a pop-up open over a layer peels the pop-up and puts the
// layer's entry back (R5-lens-chaos-1); a repeated press is one open with
// one entry, its baseline retaken until the person's input
// (R5-lens-chaos-2); a busy opener swallows presses (R5-livetv-5); the
// home is the opener whose request landed (R5-livetv-6); an opener drawn
// transparent at opacity 1 names its row as its face (R5-carried-review-00e-8);
// the pending frame enters by its @starting-style transition alone.
//
// Round 6 (R6-overlay-B2): an outside press with a pop-up open peels that
// pop-up only, and no alert stands beside one (R6-add-flow-1); a double
// press keeps its opener (R6-item-video-3); the pending frame locks the
// page's scroll from its first frame (R6-livetv-1); the foot's bars stay
// hidden until a leaving sheet's dialog-close (R6-lens-bottom-1); a refused
// save scrolls smoothly (R6-carried-review-f4f-2); a reference survives a
// redraw by its request (R6-lens-input-2); menubar arrows land on a row
// (R6-lens-input-4).
func TestModalJSLayerStateIsOneMachine(t *testing.T) {
	b, err := os.ReadFile("assets/js/modal.js")
	require.NoError(t, err)
	js := string(b)
	for _, want := range []string{
		"function unblock(top) {",
		"if (top0) unblock(top0);",
		"function guardFocus() {",
		`document.addEventListener("focusout", function (e) { if (!e.relatedTarget && layers.length) guardSoon(); }, true);`,
		`if (e.key !== "Escape" || !e.isTrusted || e.defaultPrevented || e.isComposing) return;`,
		"pops = popupsAtPop();",
		`if (!el.hasAttribute("data-open") && el.matches(POPUP_SLOT)) noteShut(el);`,
		"function peel(x, popups) {",
		"if (url === st.pending && (st.opening",
		"if (st.base === null || !st.touched) st.base = ser(f);",
		"var o = pend && el.matches('[data-slot=\"dialog-content\"]') && pend.opener",
		`el.getAttribute("data-opening-face") === "row"`,
		"if (e.detail > 1 && !again) { e.preventDefault(); return; }",
		// R6: the outside press peels, the alert never stands beside a pop-up.
		"escapeOut(pops[pops.length - 1]);",
		"if (peeling) { peeling = false; e.preventDefault(); return; }",
		"openPopups().reverse().forEach(escapeOut);",
		// R6: the previous press, and a press on nothing replacing nothing.
		"var prevAct = null, DOUBLE_MS = 500;",
		"if (act && now - act.at < DOUBLE_MS) return;",
		"[act, prevAct].some(function (c) {",
		`["pointerdown", "mousedown", "click"].forEach(function (t) { window.addEventListener(t, secondPress, true); });`,
		// R6: the pending frame's own scroll lock, released with it.
		"if (sl) f.__unlock = sl.acquire(f);",
		`if (typeof unlock === "function") unlock();`,
		// R6: the leaving fact, cleared at dialog-close or by its fallback.
		`document.documentElement.setAttribute("data-with-leaving-sheet", "");`,
		"left(el);   // a sheet replaced by a new load too",
		"var LEAVING_MS = 600;",
		// R6: smooth to the error; the key reference.
		`b.scrollTo({ top: 0, behavior: reduced() ? "auto" : "smooth" })`,
		"r.key = keyOf(el);",
		`return shownOf(document.querySelectorAll('[hx-get="' + k + '"], [hx-post="' + k + '"], a[href="' + k + '"]')) || hit;`,
	} {
		require.Contains(t, js, want)
	}
	require.NotContains(t, js, "b.scrollTop = 0", "a refused save scrolls to its error smoothly, never at once (R6-carried-review-f4f-2)")

	css, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	for _, want := range []string{
		"html:is([data-with-dialog], [data-with-leaving-sheet]) :is([data-tabbar], [data-bottom-bar], [data-bulk-bar], [data-selection-bar]) {",
		"html:is([data-with-dialog], [data-with-leaving-sheet]) [data-bottom-bar] {",
	} {
		require.Contains(t, string(css), want, "the foot comes back after the sheet has gone (R6-lens-bottom-1)")
	}
	// The leaving fact hides the bars and nothing else: it is no layer fact.
	for _, f := range []string{"assets/js/feedback.js", "assets/js/guide.js"} {
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NotContains(t, string(src), "data-with-leaving-sheet", f)
	}

	portals, err := os.ReadFile("assets/js/portals.js")
	require.NoError(t, err)
	require.Contains(t, string(portals), `menu.querySelector(MENUBAR_ROW)?.focus({ focusVisible: true });`,
		"a menubar arrow lands on the next menu's first row (R6-lens-input-4)")

	tpl, err := os.ReadFile("views/modal.templ")
	require.NoError(t, err)
	at := strings.Index(string(tpl), "templ SheetPending()")
	require.GreaterOrEqual(t, at, 0)
	pending := string(tpl[at:])
	pending = pending[:strings.Index(pending, "\n}\n")]
	for _, gone := range []string{"animate-in", "zoom-in-95", "duration-100", "fade-in-0"} {
		require.NotContains(t, pending, gone, "the pending frame enters by its @starting-style transition (§12), never tw-animate keyframes")
	}

	ch, err := os.ReadFile("views/livetv_channels.templ")
	require.NoError(t, err)
	link := regexp.MustCompile(`<a data-row-link [^>]*data-modal-open[^>]*>`).FindString(string(ch))
	require.Contains(t, link, `data-sheet-title="Edit Channel"`)
	require.Contains(t, link, `data-opening-face="row"`, "the row, not the transparent link, takes the busy look")
	require.NotContains(t, link, "opacity-0", "the link keeps opacity 1: its focus ring shows")
}
