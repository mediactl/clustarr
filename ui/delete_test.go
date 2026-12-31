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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// deleteServer is a ui whose data service holds item.
func deleteServer(t *testing.T, item client.Object) *ui.Server {
	t.Helper()
	return ui.NewServer(t.Context(), libraryOpts(t, "default", item))
}

// Every container's page offers Delete, and the exclusion box wherever
// catalogv1.ExclusionKindFor names a kind: an Artist and an Author too since
// the root scan creates both from their folders (the 2026-11-10 non-video
// design's D16). The Album, whose box is withheld, is album_test.go's.
func TestEveryItemPageOffersDelete(t *testing.T) {
	for _, tc := range []struct {
		kind    mediakind.Kind
		item    client.Object
		exclude bool
	}{
		{mediakind.Movie, libMovie("default", "x", "X", 0, nil), true},
		{mediakind.Series, libSeries("default", "x", "X", 0, nil), true},
		{mediakind.Artist, libArtist("default", "x", "X", nil), true},
		{mediakind.Author, libAuthor("default", "x", "X", nil), true},
	} {
		item := tc.item
		body := detailPage(t, deleteServer(t, item), "/library/default/"+string(tc.kind)+"/x")
		requireTag(t, body, `data-action="delete"`)
		requireTag(t, body, `action="/library/default/`+string(tc.kind)+`/x/delete"`)
		requireTag(t, body, `name="files"`, `value="true"`)
		if tc.exclude {
			requireTag(t, body, `name="exclude"`, `value="true"`)
		} else {
			require.NotContains(t, body, `name="exclude"`, tc.kind)
		}
	}
}

func TestAPendingDeleteReadsDeletingAndAFailedOneOffersRetry(t *testing.T) {
	item := libMovie("default", "heat", "Heat", 0, nil)
	withDeleteRequest(item, catalogv1.DeleteFiles, "", false)
	body := detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	require.Contains(t, section(t, body, `data-fact="status"`), "Deleting")

	withDeleteRequest(item, catalogv1.DeleteFiles, "folder also holds media file ronin-file", true)
	body = detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	status := section(t, body, `data-fact="status"`)
	require.Contains(t, status, "Delete Failed")
	require.Contains(t, status, "The files could not be deleted.")
	require.NotContains(t, status, "ronin-file", "the error is never rendered (R5-item-other-3)")
	requireTag(t, body, `data-action="delete-retry"`)

	// import's refusal of a shared folder, in plain words (2026-12-14).
	withDeleteRequest(item, catalogv1.DeleteFiles, `librarydelete: refused: folder "/data/media/movies/Heat" also holds media file ronin-file of movie ronin`, true)
	body = detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	status = section(t, body, `data-fact="status"`)
	require.Contains(t, status, "Its folder also holds another item&#39;s files, so nothing was deleted.")
	for _, leak := range []string{"librarydelete", "refused", "ronin-file", "MediaFile"} {
		require.NotContains(t, status, leak)
	}
	requireTag(t, status, `data-delete-note`)
	requireTag(t, status, `data-action="delete-retry"`)
	requireTag(t, status, `data-action="delete-cancel"`)
}

// A scanned movie's files can sit in another folder than its resolved
// path; the dialog names that folder too, since import removes it.
func TestDeleteDialogNamesTheFilesFolderWhenItDiffers(t *testing.T) {
	d := views.Detail{Path: "/data/media/movies/Heat (1995)", Files: []views.FileRow{
		{Path: "/data/media/movies/Heat.1995.1080p/Heat.mkv"},
	}}
	require.Equal(t, "/data/media/movies/Heat.1995.1080p", views.FilesFolder(d))
	d.Files[0].Path = "/data/media/movies/Heat (1995)/Heat.mkv"
	require.Empty(t, views.FilesFolder(d), "the same folder is named once")
	d.Files = append(d.Files, views.FileRow{Path: "/data/media/movies/Other/x.mkv"})
	require.Empty(t, views.FilesFolder(d), "files in several folders name none")
}

// A page on another site cannot post the ui's actions -- a delete with
// files is permanent (final review, finding 3). Same-origin browser posts
// and non-browser clients still reach the handler.
func TestTheUIRefusesCrossSitePosts(t *testing.T) {
	srv := deleteServer(t, libMovie("default", "heat", "Heat", 0, nil))
	send := func(site string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/library/default/movie/heat/delete", strings.NewReader("files=true"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusForbidden, send("cross-site"))
	require.NotEqual(t, http.StatusForbidden, send("same-origin"))
	require.NotEqual(t, http.StatusForbidden, send(""))
}

// A pending or failed delete can be cancelled from the page.
func TestAPendingOrFailedDeleteCanBeCancelled(t *testing.T) {
	item := libMovie("default", "heat", "Heat", 0, nil)
	withDeleteRequest(item, catalogv1.DeleteFiles, "", false)
	body := detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	requireTag(t, body, `data-action="delete-cancel"`)
	requireTag(t, body, `action="/library/default/movie/heat/delete/cancel"`)
	withDeleteRequest(item, catalogv1.DeleteFiles, "refused", false)
	body = detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	requireTag(t, body, `data-action="delete-cancel"`)
}

// The Delete alert's busy look and failure are feedback.js's, on the form's own data hooks
// (R4-carried-review-726-9, R4-carried-item-video-2): no inline script in the view, the page's
// "…" dimmed by modal.css's one busy look ([data-opening]) and no rule of its own, and a failure
// with no answer to swap titled by the form ("Not Deleted") over why.
func TestDeleteAlertIsBusyAndFailsThroughFeedback(t *testing.T) {
	srv := deleteServer(t, libMovie("default", "x", "X", 0, nil))
	body := detailPage(t, srv, "/library/default/movie/x")
	form := requireTag(t, body, `hx-post="/library/default/movie/x/delete"`,
		`data-busy-for="[data-act-more], [data-act-overflow]"`, `data-fail-title="Not Deleted"`)
	require.NotContains(t, form, "hx-on", "no inline handler on the Delete alert's form")

	src, err := os.ReadFile("views/delete.templ")
	require.NoError(t, err)
	require.NotContains(t, string(src), "hx-on", "delete.templ carries no inline handler")
	require.NotContains(t, string(src), "JSUnsafeFuncCall", "delete.templ carries no inline script")

	css, err := os.ReadFile("assets/css/input.css")
	require.NoError(t, err)
	require.NotContains(t, string(css), `[data-act-overflow])[aria-busy="true"]`, "the busy dim is modal.css's [data-opening] alone")

	js, err := os.ReadFile("assets/js/feedback.js")
	require.NoError(t, err)
	fb := string(js)
	require.Contains(t, fb, `elt.closest("[data-busy-for]")`, "feedback.js reads the form's busy target")
	require.Contains(t, fb, `el.setAttribute("data-opening", "");`, "the busy face is the one busy look")
	require.Contains(t, fb, `if (refused && els.length) els[0].focus({ preventScroll: true });`, "a failure gives the focus back to the visible \u2026")
	require.Contains(t, fb, `if (own) { fail(own, why(e)); return; }`, "a refusal takes the form's own title over why")
}

// Every overlay moves by transition, so an interruption reverses from where it stands
// (R4-lens-motion-1, R4-lens-bottom-5; style guide §12): no keyframes on a sheet, an alert, a
// menu or a pending frame, the vendored tw-animate resets gone, the off state on base-ui's
// starting and ending styles, the touch tier's sheet rising from below the screen, an alert
// from 1.06; a context menu takes the menu family's radius (R4-lens-bottom-6); a toast stands
// under every popup and over every sheet (R4-lens-bottom-3).
func TestSheetAndMenuMotionAreTransitions(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		require.NoError(t, err)
		return string(b)
	}
	css, modal := read("assets/css/input.css"), read("assets/css/modal.css")
	for _, gone := range []string{"@keyframes sheet-up", "@keyframes sheet-down", "@keyframes menu-in", "@keyframes menu-out", "animation: sheet-up", "animation: menu-in", "--tw-enter-opacity", "sheet-fade-in"} {
		require.NotContains(t, css, gone, "input.css: %s", gone)
		require.NotContains(t, modal, gone, "modal.css: %s", gone)
	}
	require.Contains(t, css, "[data-slot=\"dialog-content\"]:is([data-starting-style], [data-ending-style], [data-closed]) {\n  opacity: 0;\n  transform: scale(0.96);", "the pointer tier's card fades and scales")
	require.Contains(t, from(t, css, "@media (width >= 40rem) and (pointer: coarse) {\n  :is([data-slot=\"dialog-content\"]")[:600], "transform: translateY(calc(50dvh + 50%));", "the touch tier's sheet rises from below the screen")
	require.Contains(t, css, "    opacity: 1;\n    transform: translateY(100%);", "the phone's sheet slides from below the screen, whose foot it meets")
	require.Contains(t, css, "[data-slot=\"alert-dialog-content\"][data-starting-style] {\n  opacity: 0;\n  transform: scale(1.06);", "an alert opens from 1.06")
	require.Contains(t, css, "  )[data-ending-style] {\n  transition-duration: var(--dur-1);", "a menu leaves over --dur-1")
	require.Contains(t, css, "transition-duration: var(--dur-2) !important;", "reduced motion fades over --dur-2")
	require.Contains(t, modal, "[data-slot=\"dialog-content\"][data-instant][data-starting-style]:not([data-closed]),", "an answer in its frame has no entering transition")
	require.Contains(t, css, "[data-slot=\"toast-viewport\"] {\n  z-index: 85;\n}", "a toast is under every popup, over every sheet")
	require.Contains(t, css, ":is([data-slot=\"context-menu-content\"], [data-slot=\"context-menu-sub-content\"], [data-slot=\"menubar-sub-content\"]) {\n  border-radius: var(--menu-r);", "a context menu is the menu family")
	fb := read("assets/js/feedback.js")
	require.Contains(t, fb, `var LAYER_FACTS = ["data-with-dialog", "data-with-pending-sheet"];`, "a sheet or a pending frame presenting closes the toasts")
	require.Contains(t, fb, "window.templ.toast.close();", "through the toast's own close")
}
