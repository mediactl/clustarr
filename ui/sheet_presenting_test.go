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
var sheetFacts = regexp.MustCompile(`html\[data-(?:with-dialog|with-pending-sheet|filter-open|inspector-open)\]([^{},]*)`)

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
	css, err := os.ReadFile("static/app.css")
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
