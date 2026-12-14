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

// TestAPhoneSheetDragsToDismiss guards the owner's decision of 2026-12-14
// (the designer's ruling R6-overlay-B3; style guide §4.5.4, Dragging): a
// phone sheet's grabber drags to dismiss, as on iOS. sheetdrag.js loads
// right after modal.js, closes a sheet only by the word modal.js's scrim
// presses (so the guard, the history entry and the focus home are every
// dismissal's), reads its four thresholds from input.css's tokens at each
// gesture, and holds the page's scrolling only for a gesture that may drag.
// The behaviour itself is proved in the browser (scratchpad
// rounds/r6/fix-R6-overlay-B3, acc.js and dismiss.js).
func TestAPhoneSheetDragsToDismiss(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var scripts []string
	for _, m := range regexp.MustCompile(`<script src="/static/([a-z.-]+\.js)(?:\?v=[^"]*)?" defer>`).FindAllStringSubmatch(rec.Body.String(), -1) {
		scripts = append(scripts, m[1])
	}
	at := -1
	for i, s := range scripts {
		if s == "modal.js" {
			at = i
		}
	}
	require.GreaterOrEqual(t, at, 0, "the head loads modal.js: %v", scripts)
	require.Less(t, at+1, len(scripts), "a script follows modal.js: %v", scripts)
	require.Equal(t, "sheetdrag.js", scripts[at+1], "sheetdrag.js loads right after modal.js: %v", scripts)

	b, err := os.ReadFile("static/sheetdrag.js")
	require.NoError(t, err)
	js := string(b)
	require.True(t, strings.HasPrefix(js, "// Copyright 2026 The Clustarr Authors. GPL-3.0-or-later."), "the GPL header")
	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	root := regexp.MustCompile(`(?s):root \{[^}]*--sheet-top:[^}]*\}`).FindString(string(css))
	require.NotEmpty(t, root, "input.css's :root with --sheet-top")
	for _, tok := range []string{"--sheet-drag-distance", "--sheet-drag-fraction", "--sheet-drag-velocity", "--sheet-drag-slop"} {
		require.Contains(t, js, `"`+tok+`"`, "sheetdrag.js reads %s at each gesture", tok)
		require.Contains(t, root, tok+":", "input.css's :root declares %s", tok)
	}
	require.Contains(t, js, "getComputedStyle(el)", "the tokens are read from the sheet, inherited from :root, so they can be tuned")

	// The one word every dismissal presses: modal.js's scrim's, letter for letter.
	m, err := os.ReadFile("static/modal.js")
	require.NoError(t, err)
	word := regexp.MustCompile(`var WORD = "([^"]+)";`).FindStringSubmatch(js)
	require.Len(t, word, 2, "sheetdrag.js names the sheet's word")
	require.Contains(t, string(m), `el.querySelector("`+word[1]+`")`, "the drag presses the word modal.js's scrim presses")
	require.Contains(t, js, "word.click()", "it closes by the word, never by closing the dialog itself")
	require.Contains(t, js, "[data-sheet-pending-cancel]", "the pending frame closes by its Cancel")
	require.NotContains(t, js, "templ.dialog.close(", "no close of its own beside modal.js's")
	require.NotContains(t, js, "history.", "no history of its own")

	// Only a phone, only a finger, only for a gesture that may drag.
	require.Contains(t, js, `"(width < 40rem) and (pointer: coarse)"`)
	require.Contains(t, js, `addEventListener("touchstart", start, { capture: true, passive: true })`)
	require.Contains(t, js, `addEventListener("touchmove", move, { capture: true, passive: false })`, "non-passive from a gesture's start")
	require.Contains(t, js, `removeEventListener("touchmove", move, { capture: true, passive: false })`, "and only until it ends")
	require.NotContains(t, js, `"mousedown"`, "a mouse never drags a sheet")

	// The browser pans nothing on the grabber strip and the bar; the body keeps its scrolling.
	require.Contains(t, string(css), `:is([data-slot="dialog-content"], [data-sheet-pending-frame]) > [data-slot="dialog-header"],
  [data-sheet-bar] {
    touch-action: none;
  }`)
	require.NotRegexp(t, regexp.MustCompile(`\[data-modal-body\][^{]*\{[^}]*touch-action: none`), string(css), "the body is never held")
}
