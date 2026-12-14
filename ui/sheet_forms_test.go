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
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every item sheet posts through htmx as Add's does (the designer's ruling R3-overlay-B3,
// 2026-12-13): a native post replaced the whole app with the bare answer of a failed save.
func TestItemSheetsPostThroughHTMX(t *testing.T) {
	srv, _ := movieFixture(t, true)
	page := detailPage(t, srv, "/library/default/movie/nerve")
	for _, tc := range []struct{ dialog, form, action string }{
		{"data-edit-dialog=\"nerve\"", `id="edit-form-nerve"`, "/library/default/movie/nerve/edit"},
		{"data-imageset-dialog=\"nerve\"", `id="imageset-form-nerve"`, "/library/default/movie/nerve/imageset"},
	} {
		dlg := section(t, page, tc.dialog)
		form := requireTag(t, dlg, tc.form, `method="post"`, `action="`+tc.action+`"`, `hx-post="`+tc.action+`"`,
			`hx-swap="none"`, `hx-sync="this:drop"`, `hx-disabled-elt="[type=&#39;submit&#39;][form=&#39;`+strings.Trim(strings.TrimPrefix(tc.form, `id=`), `"`)+`&#39;]"`)
		require.NotContains(t, form, `hx-boost`)
		require.NotContains(t, form, `data-boost-form`)
		require.Contains(t, dlg, `<span data-verb-busy>Saving…</span>`, "the verb reads its busy word")
	}
}

// An htmx save answers HX-Redirect to where the plain form's 303 went; a refusal with a reason
// is views.FormError into the sheet's slot, one without keeps its status for feedback.js.
func TestEditSheetAnswersHTMXAsAddDoes(t *testing.T) {
	srv, _ := movieFixture(t, true)
	ok := postForm(t, srv, "/library/default/movie/nerve/edit", url.Values{
		"return": {"/library/default/movie/nerve"}, "monitored": {"false", "true"}, "qualityProfile": {"any"},
	}, true)
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	require.Equal(t, "/library/default/movie/nerve", ok.Header().Get("HX-Redirect"))
	require.Empty(t, ok.Header().Get("Location"))

	bad := postForm(t, srv, "/library/default/movie/nerve/edit", url.Values{"qualityProfile": {""}}, true)
	require.Equal(t, http.StatusOK, bad.Code, "htmx swaps no error status")
	require.Equal(t, "previous [data-sheet-error]", bad.Header().Get("HX-Retarget"))
	require.Equal(t, "innerHTML", bad.Header().Get("HX-Reswap"))
	require.Contains(t, bad.Body.String(), `data-form-error`)
	require.Empty(t, bad.Header().Get("HX-Redirect"))

	missing := postForm(t, srv, "/library/default/episode/nerve/edit", url.Values{"qualityProfile": {"any"}}, true)
	require.Equal(t, http.StatusOK, missing.Code, "a kind the action refuses is a reason for the slot too")
	require.Contains(t, missing.Body.String(), "has no quality profile of its own")

	// Without script the plain form still redirects.
	plain := postForm(t, srv, "/library/default/movie/nerve/edit", url.Values{
		"return": {"/library/default/movie/nerve"}, "monitored": {"false"}, "qualityProfile": {"any"},
	}, false)
	require.Equal(t, http.StatusSeeOther, plain.Code)
}

// The Delete alert posts through htmx into #action-status and closes at the tap; a failure is
// the toast "Not Deleted" (R3-item-video-2).
func TestDeleteAlertPostsThroughHTMX(t *testing.T) {
	srv := deleteServer(t, libMovie("default", "x", "X", 0, nil))
	body := detailPage(t, srv, "/library/default/movie/x")
	form := requireTag(t, body, `action="/library/default/movie/x/delete"`, `hx-post="/library/default/movie/x/delete"`,
		`hx-target="#action-status"`, `hx-sync="#action-status:drop"`)
	require.NotEmpty(t, form)
	requireTag(t, body, `data-action="delete-confirm"`, `type="submit"`, `data-templ-dialog-close="delete-x"`)

	// Refused: a failure the way finishDelete says it.
	rec := postHTMX(t, srv, "/library/default/movie/missing/delete", url.Values{"return": {"/library/movies"}})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "Not Deleted")
	require.Contains(t, rec.Body.String(), `data-action-error=`)

	ok := postHTMX(t, srv, "/library/default/movie/x/delete", url.Values{"return": {"/library/movies"}})
	require.Equal(t, http.StatusOK, ok.Code, ok.Body.String())
	require.Equal(t, "/library/movies", ok.Header().Get("HX-Redirect"))
}

// A menu row that opens a sheet ends in "…" (style guide §5.9): the item page's Interactive Search,
// and the Links "More" menu's marks stand in one 16 wide leading column.
func TestMenuRowsOpeningASheetEndInAnEllipsis(t *testing.T) {
	srv, _ := movieFixture(t, true)
	page := detailPage(t, srv, "/library/default/movie/nerve")
	bar := section(t, page, `data-toolbar`)
	require.Contains(t, bar, "Interactive Search…")
	require.NotContains(t, bar, ">Interactive Search<")
}

// An artist's three lists are each a group of checkmark rows under a header, every row one
// <label> spanning it with the box trailing (R3-item-other-3).
func TestArtistListsArePlatters(t *testing.T) {
	srv, _ := editFixture(t)
	artist := getPath(t, srv, "/library/default/artist/radiohead/edit/fields", true).Body.String()
	require.Equal(t, 3, strings.Count(artist, `data-sheet-group-header`), "one header per list")
	for _, group := range []string{"primaryTypes", "secondaryTypes", "releaseStatuses"} {
		i := strings.Index(artist, `data-edit-group="`+group+`"`)
		require.GreaterOrEqual(t, i, 0)
		j := strings.Index(artist[i:], `</div>`)
		grp := artist[i : i+j]
		require.Contains(t, grp, `<label for="edit-`+group+`-`)
		require.NotContains(t, grp, `data-slot="field"`, "no other row kind")
		require.Contains(t, grp, `min-h-11`, "44 tall on touch")
	}
}
