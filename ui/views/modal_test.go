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

package views_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/ui/views"
)

// Sheet modality (the designer's ruling R3-overlay-B2, 2026-12-08; style
// guide §4.5.4, Presenting, Bar and Closing). What a Go test can see of it:
// the markup views.Sheet renders and the stylesheet and script text the
// behaviour rests on. The behaviour itself is proved in a browser
// (scratchpad rounds/r3/fix-R3-overlay-B2).

func renderSheet(t *testing.T, p views.SheetProps) string {
	t.Helper()
	var b bytes.Buffer
	ctx := templ.WithChildren(context.Background(), templ.Raw(`<form id="f-x" data-modal-form></form>`))
	require.NoError(t, views.Sheet(p).Render(ctx, &b))
	return b.String()
}

func renderFormDialog(t *testing.T, p views.FormDialogProps) string {
	t.Helper()
	var b bytes.Buffer
	ctx := templ.WithChildren(context.Background(), templ.Raw(`<form id="f-x" data-modal-form></form>`))
	require.NoError(t, views.FormDialog(p).Render(ctx, &b))
	return b.String()
}

// content is the dialog's content element's start tag.
func content(t *testing.T, html string) string {
	t.Helper()
	tag := regexp.MustCompile(`<div[^>]*data-slot="dialog-content"[^>]*>`).FindString(html)
	require.NotEmpty(t, tag, "no dialog content")
	return tag
}

// TestTheGuardIsTheSheetsOwn: every edit sheet with a form asks before a
// changed form is thrown away (R3-item-other-1: the item pages' Edit
// sheets never set FormDialog's Guard and closed without asking), and no
// other sheet is guarded. FormDialog's Guard stays and is true in effect.
func TestTheGuardIsTheSheetsOwn(t *testing.T) {
	for _, tc := range []struct {
		name  string
		props views.SheetProps
		want  bool
	}{
		{"edit with a form", views.SheetProps{ID: "movie-edit", Kind: views.SheetEdit, Title: "Edit Movie", FormID: "f-x"}, true},
		{"edit by default", views.SheetProps{ID: "album-edit", Title: "Edit Album", FormID: "f-x"}, true},
		{"edit with no form", views.SheetProps{ID: "e", Kind: views.SheetEdit, Title: "Edit"}, false},
		{"details", views.SheetProps{ID: "d", Kind: views.SheetDetails, Title: "Interactive Search", FormID: "f-x"}, false},
		{"picker", views.SheetProps{ID: "p", Kind: views.SheetPicker, Title: "Category"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tag := content(t, renderSheet(t, tc.props))
			require.Equal(t, tc.want, strings.Contains(tag, "data-modal-guard"), tag)
		})
	}
	tag := content(t, renderFormDialog(t, views.FormDialogProps{Title: "Edit Root Folder", FormID: "f-x"}))
	require.Contains(t, tag, "data-modal-guard", "a FormDialog without Guard is guarded: it is the sheet's own")
}

// TestEveryEditSheetHasItsErrorSlotFirst: a save that fails with no answer
// (403, no connection, a timeout) lands in the sheet, never in a toast over
// the fields (R3-settings-2): feedback.js fills the slot that views.Sheet
// renders first in every edit sheet's body, from the <template> beside it.
func TestEveryEditSheetHasItsErrorSlotFirst(t *testing.T) {
	html := renderSheet(t, views.SheetProps{ID: "add-movie-1", Kind: views.SheetEdit, Title: "Add Movie", FormID: "f-x"})
	body := html[strings.Index(html, "<div data-modal-body>")+len("<div data-modal-body>"):]
	require.True(t, strings.HasPrefix(body, `<div data-sheet-error data-failed-template="sheet-failed-add-movie-1" tabindex="-1"`),
		"the slot is the body's first child: %.200s", body)
	tpl := regexp.MustCompile(`(?s)<template id="sheet-failed-add-movie-1">(.*?)</template>`).FindStringSubmatch(body)
	require.NotNil(t, tpl, "the slot's template follows it")
	require.Contains(t, tpl[1], "data-form-error")
	require.Contains(t, tpl[1], "It was not saved.")
	require.Contains(t, tpl[1], `data-slot="alert-description"`, "feedback.js writes why into the description")
	require.Less(t, strings.Index(body, "</template>"), strings.Index(body, `<form id="f-x"`), "the slot and its template stand before the form")

	details := renderSheet(t, views.SheetProps{ID: "d", Kind: views.SheetDetails, Title: "Interactive Search"})
	require.NotContains(t, details, "data-sheet-error", "a sheet with no verb has nothing to fail")

	css := readStatic(t, "modal.css")
	require.Contains(t, css, "[data-sheet-error]:empty { display: none; }", "the empty slot draws nothing")
}

// TestTheScrimIsModalJSs: every sheet keeps the vendored pointer dismissal
// off, whatever its caller asked, so a press on the scrim is modal.js's
// one mechanism (R3-add-flow-2): it holds the focus and closes the sheet
// by its own Cancel or Done, asking first when the form changed.
func TestTheScrimIsModalJSs(t *testing.T) {
	for _, p := range []views.SheetProps{
		{ID: "a", Kind: views.SheetEdit, Title: "Edit", FormID: "f-x"},
		{ID: "b", Kind: views.SheetDetails, Title: "Recently Added TV"},
		{ID: "c", Kind: views.SheetPicker, Title: "Category", DisablePointerDismissal: false},
	} {
		require.Contains(t, content(t, renderSheet(t, p)), `data-templ-disable-pointer-dismissal="true"`, p.ID)
	}
	js := readStatic(t, "modal.js")
	for _, want := range []string{
		`document.addEventListener("pointerdown", holdFocus, true)`,
		`document.addEventListener("mousedown", holdFocus, true)`,
		`[data-sheet-pending-scrim]`,
	} {
		require.Contains(t, js, want)
	}
}

// TestPresentingCoversEverySheetRegion: every opener into every sheet
// region presents (R3-item-video-3, R3-carried-review-209-1), with one busy
// look: [data-opening] at .45 in modal.css, and no second mechanism (the
// Definition row's .htmx-request rule at .6 is gone).
func TestPresentingCoversEverySheetRegion(t *testing.T) {
	js := readStatic(t, "modal.js")
	m := regexp.MustCompile(`var REGIONS = \[([^\]]*)\]`).FindStringSubmatch(js)
	require.NotNil(t, m, "modal.js names its sheet regions")
	for _, id := range []string{"modal", "epg-picker", "settings-picker", "episode-modal", "issue-modal", "audiobook-modal", "guide-dialog"} {
		require.Contains(t, m[1], `"`+id+`"`)
	}
	require.Contains(t, js, `/-modal$/.test(el.id)`, "an item page's #<kind>-modal (views.ModalRegion) is a sheet region")
	require.Equal(t, "#movie-modal", strings.TrimSpace(views.ModalRegion("movie")), "ModalRegion still answers #<kind>-modal")

	css := readStatic(t, "modal.css")
	require.Contains(t, css, "[data-opening] { opacity: 0.45 !important; transition: none !important; }")
	require.NotContains(t, css, "htmx-request", "one busy look for a sheet's opener: [data-opening]")
	// A busy opener swallows a press, never passes it through (R5-livetv-5): pointer-events: none
	// let a double-click's second click reach the row link beneath and open Edit Channel.
	require.NotRegexp(t, `\[data-opening\][^{]*\{[^}]*pointer-events:\s*none`, css)
	require.Contains(t, js, `["pointerdown", "mousedown", "click"].forEach(function (t) { window.addEventListener(t, swallow, true); });`)
	require.Contains(t, js, `if (!t || !t.closest || !t.closest("[data-opening]")) return;`)
}

// TestOneOfSheetThreshold: "from 30rem of sheet" is one value, the body's
// content box of a 30rem sheet less its 1.5rem padding each side
// (R3-carried-review-05e-4: pop-ups moved at 27rem, their help, refusal
// and the row-list head at 30rem).
func TestOneOfSheetThreshold(t *testing.T) {
	css := readStatic(t, "modal.css")
	qs := regexp.MustCompile(`@container\s+modal\s*\(([^)]*)\)`).FindAllStringSubmatch(css, -1)
	require.GreaterOrEqual(t, len(qs), 3)
	for _, q := range qs {
		require.Equal(t, "width >= 27rem", strings.TrimSpace(q[1]), q[0])
	}
}

// TestASheetsTitleNeverEllipsises: at large text the bar's title wraps to
// as many balanced lines as its words need and the bar grows (R3-lens-input-2: "Edit M..." at
// 150%); it is never truncated.
func TestASheetsTitleNeverEllipsises(t *testing.T) {
	html := renderSheet(t, views.SheetProps{ID: "s", Kind: views.SheetEdit, Title: "Edit Subtitle Profile", FormID: "f-x"})
	title := regexp.MustCompile(`<h2[^>]*data-slot="dialog-title"[^>]*>`).FindString(html)
	require.NotEmpty(t, title)
	require.NotContains(t, title, "truncate", title)
	css := readStatic(t, "modal.css")
	rule := regexp.MustCompile(`(?s)\[data-sheet-bar\] > \[data-slot="dialog-title"\] \{([^}]*)\}`).FindStringSubmatch(css)
	require.NotNil(t, rule, "modal.css styles the bar's title")
	for _, want := range []string{"text-wrap: balance", "overflow-wrap: normal"} {
		require.Contains(t, rule[1], want)
	}
	// R4-settings-3: as many lines as its words need, no clamp, no cut.
	require.NotContains(t, rule[1], "line-clamp: 2")
	require.NotContains(t, rule[1], "text-overflow: ellipsis")
}

func readStatic(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "assets", strings.TrimPrefix(filepath.Ext(name), "."), name))
	require.NoError(t, err)
	return string(b)
}

// TestModalJSIsTheOneHistoryAndModality: modal.js is the one history and
// modality mechanism for every layer (R4-overlay-B1). A pop onto an entry
// no open layer holds reopens nothing (R4-settings-1: the "Forward onto it"
// open is gone; it steps off at once); a replace on a layer's entry keeps
// its mark (R4-carried-review-726-4: htmx's snapshot lost it); a push from a
// layer's content takes its entry over and the address follows at the close;
// the page behind the topmost layer is inert and Tab wraps inside it
// (R4-lens-input-3), the same mechanism other surfaces hold; a stretched
// anchor drawn at opacity 0 is never the busy face (R4-lens-bottom-2).
func TestModalJSIsTheOneHistoryAndModality(t *testing.T) {
	js := readStatic(t, "modal.js")
	require.NotContains(t, js, "open(h, null)", "a pop onto a #modal= entry opens nothing")
	require.Contains(t, js, "if (hashURL()) open(hashURL(), null);", "a #modal= address opens at a document load")
	for _, want := range []string{
		"if (cur.modal && !heldAt(d)) {",                       // an orphan is stepped off
		"replace0.call(history, marked(state), title, to);",    // the mark survives htmx
		`document.addEventListener("htmx:beforeHistoryUpdate"`, // a region's own push takes the entry over
		"function follow(addr)",                                // the address follows at the close
		`el.setAttribute("inert", "");`,                        // the page behind is inert
		"hold: hold, release: release",                         // one inert mechanism for other surfaces
		`if (e.key !== "Tab"`,                                  // Tab wraps inside the topmost layer
		`!c.matches("[data-base-ui-focus-guard]")`,             // a focus guard is never a stop
		`getComputedStyle(el).opacity === "0"`,                 // an invisible anchor is no face
	} {
		require.Contains(t, js, want)
	}
	require.NotContains(t, js, "left.href === location.href", "decide by mark and depth, never by href equality")
}
