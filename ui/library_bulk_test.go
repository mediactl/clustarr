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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// The library's mass editor (2026-10-06, after Sonarr's): Select on the
// toolbar marks cards, and the bulk bar posts the selection to
// /library/{tab}/bulk, which runs each item page's own action.

func bulkMovie(name string, monitored bool) *catalogv1.Movie {
	return &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
		Spec:       catalogv1.MovieSpec{Monitored: new(monitored), QualityProfileRef: "hd", RootFolderRef: "movies", TmdbID: 1},
	}
}

// bulkServer is a ui over a data service holding objs and the series andor
// (the TV tab's one item), with the actions over the same client.
func bulkServer(t *testing.T, objs ...client.Object) (http.Handler, client.Client) {
	t.Helper()
	return bulkServerOver(t, interceptor.Funcs{}, objs...)
}

// bulkServerOver is bulkServer over a client whose calls funcs intercept.
func bulkServerOver(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) (http.Handler, client.Client) {
	t.Helper()
	andor := libSeries("media", "andor", "andor", 0, nil)
	writer := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithInterceptorFuncs(funcs).WithObjects(append(objs, andor)...).Build()
	srv := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, writer, "media"), Data: dataOf(t, writer, "media"), Namespace: "media",
	})
	return srv.Handler(), writer
}

func bulkPost(t *testing.T, h http.Handler, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	h.ServeHTTP(rec, req)
	return rec
}

func TestBulkUnmonitorPatchesEverySelectedItemAndReturnsToTheTab(t *testing.T) {
	h, writer := bulkServer(t, bulkMovie("arrival", true), bulkMovie("heat", true))
	rec := bulkPost(t, h, "/library/movies/bulk", url.Values{
		"action": {"unmonitor"}, "item": {"media/movie/arrival", "media/movie/heat"}, "return": {"/library/movies"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/library/movies", rec.Header().Get("Location"))
	for _, name := range []string{"arrival", "heat"} {
		var got catalogv1.Movie
		require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: name}, &got))
		require.False(t, *got.Spec.Monitored, name)
	}

	rec = bulkPost(t, h, "/library/movies/bulk", url.Values{"action": {"monitor"}, "item": {"media/movie/heat"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	var heat catalogv1.Movie
	require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "heat"}, &heat))
	require.True(t, *heat.Spec.Monitored)
}

// The form reaches only what the tab shows: an item of another tab, one
// not in the library, a malformed one, no selection and an unknown action
// are refused before anything is written.
func TestBulkRefusesWhatTheTabDoesNotShow(t *testing.T) {
	h, writer := bulkServer(t, bulkMovie("arrival", true))
	for name, form := range map[string]url.Values{
		"another tab":    {"action": {"unmonitor"}, "item": {"media/movie/arrival", "media/series/andor"}},
		"not in library": {"action": {"unmonitor"}, "item": {"media/movie/arrival", "media/movie/brazil"}},
		"malformed":      {"action": {"unmonitor"}, "item": {"media/arrival"}},
		"nothing":        {"action": {"unmonitor"}},
		"unknown action": {"action": {"explode"}, "item": {"media/movie/arrival"}},
	} {
		rec := bulkPost(t, h, "/library/movies/bulk", form)
		require.Equal(t, http.StatusBadRequest, rec.Code, name)
		require.Contains(t, rec.Body.String(), `data-action-error="invalid"`, name)
	}
	var got catalogv1.Movie
	require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "arrival"}, &got))
	require.True(t, *got.Spec.Monitored, "a refused form writes nothing, not even its valid items")
	require.Equal(t, http.StatusNotFound, bulkPost(t, h, "/library/podcasts/bulk", url.Values{"action": {"monitor"}}).Code)
}

func TestBulkDeleteRequestsEachItemsDelete(t *testing.T) {
	h, writer := bulkServer(t, bulkMovie("arrival", true), bulkMovie("heat", true))
	rec := bulkPost(t, h, "/library/movies/bulk", url.Values{
		"action": {"delete"}, "item": {"media/movie/arrival", "media/movie/heat"}, "files": {"true"}, "exclude": {"true"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	for _, name := range []string{"arrival", "heat"} {
		var got catalogv1.Movie
		require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: name}, &got))
		require.Equal(t, string(catalogv1.DeleteFiles), got.Annotations[catalogv1.AnnotationDelete], name)
		require.Equal(t, "true", got.Annotations[catalogv1.AnnotationDeleteAddExclusion], name)
	}
}

// One item's failure does not stop the others; the failures are reported.
func TestBulkAttemptsEveryItemAndReportsTheFailures(t *testing.T) {
	// arrival is in the library the page showed, but its write is refused as
	// if it had been deleted since.
	gone := func(obj client.Object) error {
		if obj.GetName() == "arrival" {
			return apierrors.NewNotFound(catalogv1.GroupVersion.WithResource("movies").GroupResource(), "arrival")
		}
		return nil
	}
	h, writer := bulkServerOver(t, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if err := gone(obj); err != nil {
				return err
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := gone(obj); err != nil {
				return err
			}
			return c.Update(ctx, obj, opts...)
		},
	}, bulkMovie("arrival", true), bulkMovie("heat", true))
	rec := bulkPost(t, h, "/library/movies/bulk", url.Values{"action": {"unmonitor"}, "item": {"media/movie/arrival", "media/movie/heat"}})
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.Contains(t, rec.Body.String(), "arrival")
	var heat catalogv1.Movie
	require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: "heat"}, &heat))
	require.False(t, *heat.Spec.Monitored, "the item after the failure was still patched")
}

func TestLibraryPageHasTheMassEditor(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false), bulkMovie("heat", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	requireTag(t, body, `id="library-page"`, `group/library`, `data-tab="movies"`)
	// The selection bar floats at the foot of the window while the page is
	// selecting (2026-11-28, the Liquid Glass redesign, after Photos and
	// Files); the toolbar stays, its Select reading Done.
	bar := requireTag(t, body, `data-bulk-bar`, "fixed", "hidden", "group-data-selecting/library:flex")
	require.NotEmpty(t, bar)
	// Its place and height are the tokens' alone (R5-carried-review-00e-6):
	// no dead literal beside them.
	require.NotContains(t, bar, "bottom-6")
	require.NotContains(t, bar, "h-[3.25rem]")
	// "N Selected" at every width, as Channels' and the lists' bars say it
	// (R5-grids-other-4): no noun that a phone hides.
	require.NotContains(t, body, "data-selected-noun")
	requireTag(t, body, `data-bulk-label`)
	require.Regexp(t, regexp.MustCompile(`<span data-selected-count>0</span> Selected\s*</span>`), body)
	require.NotContains(t, tagWith(t, body, `data-slot="menubar"`), "group-data-selecting/library:hidden")
	require.Less(t, strings.Index(body, `data-bulk-bar`), strings.Index(body, `id="library-rows"`), "the bar is above the grid")
	requireTag(t, body, `id="library-bulk"`, `data-bulk-form`, `action="/library/movies/bulk"`, `method="post"`)
	for _, action := range []string{"monitor", "unmonitor", "search", "refresh"} {
		b := requireTag(t, body, `data-bulk-action="`+action+`"`, `name="action"`, `value="`+action+`"`, `type="submit"`)
		require.Regexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), b, "%s waits for a selection", action)
	}
	del := requireTag(t, body, `data-bulk-action="delete"`, `data-slot="alert-dialog-trigger"`)
	require.Regexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), del)
	// Delete asks first, in its own form: the dialog moves to <body>.
	require.Regexp(t, regexp.MustCompile(`<input type="hidden" name="action" value="delete">`), body)
	require.Equal(t, 6, strings.Count(body, `data-bulk-form`), "the bar's form, the delete dialog's and the phone menu's four")
	requireTag(t, body, `id="bulk-delete-files"`, `name="files"`)
	require.Contains(t, body, `data-selected-count`)
	requireTag(t, body, `data-bulk-label`, `aria-live="polite"`)

	// Under 30rem the bar is "…", "N Selected" and Delete (style guide
	// §4.5.3, Photos on iOS 26): the "…" is always enabled, Select All is in
	// it (2026-12-09, TestThePhoneBulkMenuReachesSelectAllWithNothingSelected),
	// and its menu lists every action but Delete, Select All first, each row
	// posting a hidden form of its own.
	more := requireTag(t, body, `data-bulk-more`, `aria-label="More"`, `data-slot="dropdown-menu-trigger"`)
	require.NotRegexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), more, "More holds Select All: never disabled")
	menu := body[strings.Index(body, `data-bulk-menu`):]
	menu = menu[:strings.Index(menu, `data-bulk-label`)]
	at := -1
	for _, row := range []string{`data-action="select-all"`, `data-submit-form="library-bulk-monitor"`, `data-submit-form="library-bulk-unmonitor"`, `data-submit-form="library-bulk-search"`, `data-submit-form="library-bulk-refresh"`} {
		i := strings.Index(menu, row)
		require.Greater(t, i, at, "%s, in the menu's order", row)
		at = i
	}
	require.NotContains(t, menu, `data-open-dialog="library-bulk-move"`, "a film has one library")
	for _, action := range []string{"monitor", "unmonitor", "search", "refresh"} {
		form := requireTag(t, body, `id="library-bulk-`+action+`"`, `data-bulk-form`, `hx-post="/library/movies/bulk"`, `hx-target="#action-status"`)
		require.NotEmpty(t, form)
		require.Contains(t, body, `<input type="hidden" name="action" value="`+action+`">`)
	}
	require.NotContains(t, tagWith(t, body, `data-bulk-bar`), "overflow-x-auto", "the bar never scrolls")

	// Each card has its selection mark, shown only while selecting.
	card := requireTag(t, body, `data-ref="media/arrival"`, "group/card")
	require.NotEmpty(t, card)
	require.Equal(t, 2, strings.Count(body, `data-select-mark`), "one mark per card")
	require.Contains(t, body, `data-card-details`)
	require.Contains(t, body, `var(--library-poster-width,160px)`, "the grid's column is the Options menu's poster size")

	headEnd := strings.Index(body, "</head>")
	require.GreaterOrEqual(t, headEnd, 0)
	head := body[:headEnd]
	require.Regexp(t, regexp.MustCompile(`<script[^>]*src="/static/library\.js\?v=[0-9a-f]+"`), head)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/library.js", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	for _, hook := range []string{
		"data-selecting", "select-toggle", "select-all", "data-bulk-form", "data-bulk-action",
		"data-selected-count", `name = "item"`, "data-poster-size", "--library-poster-width", "data-library-details",
		"menubar-value-change", "menubar-checked-change", "htmx:sseMessage",
	} {
		require.Contains(t, rec.Body.String(), hook)
	}
}

// Move stores the selected series under a root folder of the other library
// (anime library design, 2026-11-25, §5): the root folder decides whether a
// series is TV or Anime, so the move is one spec patch of the root folder,
// the series type the folder makes it, and the folder's default profile --
// nothing on disk, which the file loop does after it. Under an anime root a
// series is anime; back under a TV root an anime becomes the folder's
// default type, and a daily series keeps its own.
func TestBulkMoveStoresASeriesUnderTheOtherLibrarysRootFolder(t *testing.T) {
	root := func(name string, typ catalogv1.SeriesType, profile string) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: catalogv1.RootFolderKindSeries},
		}
		rf.Spec.Defaults.SeriesType, rf.Spec.Defaults.QualityProfileRef = typ, profile
		return rf
	}
	series := func(name, rootFolder string, typ catalogv1.SeriesType) *catalogv1.Series {
		return &catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "hd", RootFolderRef: rootFolder, SeriesType: typ},
		}
	}
	movies := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies", Kind: catalogv1.RootFolderKindMovie},
	}
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(
		root("tv", catalogv1.SeriesTypeStandard, "hd"), root("anime", catalogv1.SeriesTypeAnime, "anime-hd"), root("tv-archive", "", ""), movies,
		series("frieren", "tv", catalogv1.SeriesTypeAnime), series("andor", "tv", catalogv1.SeriesTypeStandard),
		series("the-daily", "tv", catalogv1.SeriesTypeDaily), series("bleach", "anime", catalogv1.SeriesTypeAnime),
		bulkMovie("heat", true),
	).Build()
	h := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, "media"), Data: dataOf(t, c, "media"), Namespace: "media",
	}).Handler()
	spec := func(name string) catalogv1.SeriesSpec {
		var s catalogv1.Series
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: name}, &s))
		return s.Spec
	}
	move := func(tab, target string, items ...string) *httptest.ResponseRecorder {
		return bulkPost(t, h, "/library/"+tab+"/bulk", url.Values{"action": {"move"}, "rootFolder": {target}, "item": items, "return": {"/library/" + tab}})
	}

	// TV to Anime: an anime not moved yet, and a series the classifier
	// called standard that is one.
	rec := move("tv", "media/anime", "media/series/frieren", "media/series/andor")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	for _, name := range []string{"frieren", "andor"} {
		got := spec(name)
		require.Equal(t, "anime", got.RootFolderRef, name)
		require.Equal(t, catalogv1.SeriesTypeAnime, got.SeriesType, "%s: under an anime root a series is anime", name)
		require.Equal(t, "anime-hd", got.QualityProfileRef, "%s: the folder's default profile", name)
	}

	// Anime to TV: the folder's default type; a folder naming no profile
	// leaves the series' own.
	rec = move("anime", "media/tv", "media/series/bleach")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	got := spec("bleach")
	require.Equal(t, "tv", got.RootFolderRef)
	require.Equal(t, catalogv1.SeriesTypeStandard, got.SeriesType)
	require.Equal(t, "hd", got.QualityProfileRef)

	// Between two TV roots a daily series stays daily, and keeps its
	// profile where the folder has none.
	rec = move("tv", "media/tv-archive", "media/series/the-daily")
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	got = spec("the-daily")
	require.Equal(t, "tv-archive", got.RootFolderRef)
	require.Equal(t, catalogv1.SeriesTypeDaily, got.SeriesType)
	require.Equal(t, "hd", got.QualityProfileRef)

	// Refused, nothing written: a root folder that is no series folder, one
	// that does not exist, and a film.
	for _, target := range []string{"media/movies", "media/nowhere", "elsewhere/anime", "anime", ""} {
		rec = move("tv", target, "media/series/the-daily")
		require.Equal(t, http.StatusBadRequest, rec.Code, "target %q", target)
	}
	require.Equal(t, "tv-archive", spec("the-daily").RootFolderRef)
	rec = move("movies", "media/anime", "media/movie/heat")
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

// The bulk bar offers Move on TV and on Anime, to the other library's root
// folders, and nowhere else: a film, an album or a book has one library.
func TestTheBulkBarOffersMoveBetweenTVAndAnime(t *testing.T) {
	root := func(name string, kind catalogv1.RootFolderKind, typ catalogv1.SeriesType) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: kind},
		}
		rf.Spec.Defaults.SeriesType = typ
		return rf
	}
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(
		root("tv", catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeStandard),
		root("anime", catalogv1.RootFolderKindSeries, catalogv1.SeriesTypeAnime),
		root("movies", catalogv1.RootFolderKindMovie, ""),
	).Build()
	h := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, "media"), Data: dataOf(t, c, "media"), Namespace: "media",
	}).Handler()
	page := func(tab string) string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/"+tab, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	tv := page("tv")
	trigger := requireTag(t, tv, `data-bulk-action="move"`, `data-slot="dialog-trigger"`)
	require.Regexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), trigger, "Move waits for a selection")
	require.Contains(t, tv, `name="action" value="move"`)
	require.Contains(t, tv, `data-templ-value="media/anime"`)
	require.Contains(t, tv, "Anime · anime (/data/media/anime)")
	// The phone's "…" ends with Move…, which opens the same sheet.
	menu := tv[strings.Index(tv, `data-bulk-menu`):]
	menu = menu[:strings.Index(menu, `data-bulk-label`)]
	require.Contains(t, menu, `data-open-dialog="library-bulk-move"`)
	require.Greater(t, strings.Index(menu, `data-open-dialog="library-bulk-move"`), strings.Index(menu, `data-submit-form="library-bulk-refresh"`), "Move… is last")
	require.NotContains(t, tv, `data-templ-value="media/tv"`, "TV's own root folder is no move")
	// Move answers once (2026-12-13, the designer's round 3,
	// R3-carried-overlay-B3-copies): its verb reads Moving… and stands
	// disabled while the request is on its way, and a second submit is
	// dropped, so a double tap posts one move. Edit's sheet does the same.
	move := requireTag(t, tv, `id="library-bulk-move-form"`, `hx-post="/library/tv/bulk"`, `hx-sync="this:drop"`, `hx-disabled-elt="`)
	require.Contains(t, move, `hx-disabled-elt="[type='submit'][form='library-bulk-move-form']"`, "the verb the form disables is the sheet's own")
	require.Regexp(t, regexp.MustCompile(`form="library-bulk-move-form"[^>]*>(?s:.*?)<span data-verb-busy>Moving…</span>`), tv, "the verb says it is moving")

	anime := page("anime")
	require.Contains(t, anime, `data-bulk-action="move"`)
	require.Contains(t, anime, `data-templ-value="media/tv"`)
	require.Contains(t, anime, "TV · tv (/data/media/tv)")

	require.NotContains(t, page("movies"), `data-bulk-action="move"`)
}

// The library's touch, selection and layout hooks (2026-12-13, the
// designer's round 3, R3-overlay-B1). That a held poster's menu stays open
// after the lift, that a phone's sizes are 4, 3 and 2 columns, that a toast
// stands over the selection bar and that a rotation sends no find, only a
// browser proves (rounds/r3/fix-R3-overlay-B1); this holds the hooks those
// proofs rest on.
func TestTheLibraryKeepsItsTouchSelectionAndLayoutHooks(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))

	// The touch that opens a menu is consumed (R3-grids-video-3): at the
	// lift Chromium sent its compatibility mousedown onto the menu's own
	// backdrop, which closed it 0 ms after the lift.
	rm := staticScript(t, h, "rowmenu.js")
	lift := from(t, rm, `window.addEventListener("touchend", function (e) {`)
	lift = lift[:strings.Index(lift, "});")+3]
	require.Contains(t, lift, "e.preventDefault();", "the held touch's lift is cancelled")
	require.Contains(t, rm, `}, { capture: true, passive: false });`, "a touchend listener that cancels is not passive")
	require.Contains(t, rm, "x0: e.clientX, y0: e.clientY", "movement is measured from the finger, not the shifted menu point")
	// A poster's row is proxied through the grid's own bar, placed in the
	// card (R3-grids-other-1); a synthetic focus drew the hover bar and its
	// tooltip under the finger, and on touch left the menu Select alone.
	require.NotContains(t, rm, "FocusEvent", "no synthetic focus")
	require.Contains(t, rm, "bar.place(row)", "a poster's menu places the grid's bar in the card")
	require.Contains(t, rm, "bar.park()", "and a touch's menu parks it again")
	// A kept tab's copy of the menu announces its close on the same row as
	// the menu opens: that close is not this menu's (after Back and Forward
	// the held menu closed at the lift).
	require.Contains(t, rm, "if (e.detail && e.detail.open === false && current && !opening) {", "a close announced inside an open is not this menu's")

	lib := staticScript(t, h, "library.js")
	require.Contains(t, lib, "window.clustarr.cardBar = {", "the grid lends its bar to the row menu")
	// A selecting grid is a set of checkboxes (R3-lens-input-4), and Space
	// toggles one without scrolling.
	check := jsFunction(t, lib, "checkLink")
	require.Contains(t, check, `link.setAttribute("role", "checkbox")`)
	require.Contains(t, check, `link.removeAttribute("role")`, "and plain links again when it stops")
	require.Contains(t, lib, `if (e.key !== " " ||`, "Space toggles a selecting card")
	// A phone's poster size is a column count, and jump.js recounts.
	require.Contains(t, jsFunction(t, lib, "applySize"), `"--library-cols"`)
	require.Contains(t, lib, `"clustarr:grid-layout"`, "a size or details change tells jump.js")
	require.Contains(t, staticScript(t, h, "jump.js"), `document.addEventListener('clustarr:grid-layout', refresh);`, "jump.js recounts its columns")
	// Sort and Filter close at a choice (R3-lens-input-8).
	require.Contains(t, lib, `closest("[data-view-choices]")`, "a Sort or Filter choice closes its menu")
	// The selection bar is an html fact the toasts read (no :has()).
	require.Contains(t, jsFunction(t, lib, "bulkFact"), `"data-with-bulk-bar"`)

	// The scope is one tab stop, the arrows move it (R3-lens-input-5); a
	// rotation's carried query finds nothing until the reader types, and
	// Escape closes the results wherever the focus is
	// (R3-carried-overlay-B5-regression-1).
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	requireTag(t, rec.Body.String(), `data-scope="library"`, `role="radio"`, `aria-checked="true"`, `tabindex="0"`)
	requireTag(t, rec.Body.String(), `data-scope="add"`, `role="radio"`, `aria-checked="false"`, `tabindex="-1"`)
	find := staticScript(t, h, "find.js")
	require.Contains(t, find, `x.setAttribute("tabindex", on ? "0" : "-1");`, "the scope's tab stop roves with its choice")
	require.Contains(t, find, "ArrowRight: 1", "the arrows move the scope")
	require.Contains(t, find, "if (carried) {", "a carried query sends no find")
	require.Contains(t, find, `if (e.key !== "Escape" || (e.target.matches && e.target.matches("[data-find-input]"))) return;`, "Escape closes the results wherever the focus is")

	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	theme := string(css)
	require.Contains(t, from(t, theme, "@media (width < 40rem) {\n  [data-library-grid] {")[:200], "grid-template-columns: repeat(var(--library-cols, 3), minmax(0, 1fr));", "a phone's columns are the size's count")
	require.Contains(t, theme, "\n[data-filter-chip] {\n  overflow: visible;\n}", "a chip's x keeps its 44 (the badge clipped it)")
	require.Contains(t, theme, "html:is([data-with-bulk-bar], [data-with-selection-bar]) [data-templ-limit][data-slot=\"toast-viewport\"] {\n    --foot-clear: calc(var(--bulk-bar-bottom) + var(--bulk-bar-h));\n  }", "the foot a toast clears is the selection bar's top, by the bar's tokens, on the viewport, never the root")
	require.Contains(t, from(t, theme, "@media (width < 48rem) {\n  [data-slot=\"toast-viewport\"] {")[:200], "bottom: calc(var(--foot-clear) + 12px);", "a toast stands 12 over the foot bar")
	require.Contains(t, theme, "\n[data-bulk-bar] {\n  height: var(--bulk-bar-h);\n  bottom: var(--bulk-bar-bottom);\n}", "the bar the toast stands over is where the toast thinks: the same tokens")
	// The bottom bar's foot is one token, --bottom-bar-bottom, that the bar
	// itself stands on (R5-carried-review-00e-5).
	require.Contains(t, theme, "html[data-with-bottom-bar] {\n  --foot-clear: calc(var(--bottom-bar-bottom) + var(--bottom-bar-h));\n}", "a toast stands over the bottom bar")
	require.Contains(t, from(t, theme, "\n[data-bottom-bar] {\n  position: fixed;")[:400], "  bottom: var(--bottom-bar-bottom);", "the bar stands where the toast thinks: the same token")
}

// The Edit dialog cannot make a series anime, nor an anime something else
// (anime library design, 2026-11-25, §5): a series is anime by the root
// folder it is stored under, and Move changes both together. On the Anime
// tab a posted type is dropped; on TV "anime" is refused -- unless the
// series is an anime not moved yet, whose other fields must stay editable.
func TestTheEditDialogLeavesBeingAnimeToTheRootFolder(t *testing.T) {
	animeRoot := func(name string, typ catalogv1.SeriesType) *catalogv1.RootFolder {
		rf := &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: catalogv1.RootFolderKindSeries},
		}
		rf.Spec.Defaults.SeriesType = typ
		return rf
	}
	series := func(name, rootFolder string, typ catalogv1.SeriesType) *catalogv1.Series {
		return &catalogv1.Series{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "hd", RootFolderRef: rootFolder, SeriesType: typ},
		}
	}
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(
		series("bleach", "anime", catalogv1.SeriesTypeAnime), series("andor", "tv", catalogv1.SeriesTypeStandard),
		series("frieren", "tv", catalogv1.SeriesTypeAnime),
		// The Anime tab is the series under an anime root folder.
		animeRoot("anime", catalogv1.SeriesTypeAnime), animeRoot("tv", catalogv1.SeriesTypeStandard),
	).Build()
	h := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, "media"), Data: dataOf(t, c, "media"), Namespace: "media",
	}).Handler()
	edit := func(name, typ string) *httptest.ResponseRecorder {
		return bulkPost(t, h, "/library/media/series/"+name+"/edit", url.Values{
			"qualityProfile": {"uhd"}, "monitored": {"false", "true"}, "seriesType": {typ}, "return": {"/library/tv"},
		})
	}
	spec := func(name string) catalogv1.SeriesSpec {
		var s catalogv1.Series
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: name}, &s))
		return s.Spec
	}

	require.Equal(t, http.StatusSeeOther, edit("bleach", "daily").Code)
	require.Equal(t, catalogv1.SeriesTypeAnime, spec("bleach").SeriesType, "under an anime root a series stays anime")
	require.Equal(t, "uhd", spec("bleach").QualityProfileRef, "its other fields are saved")

	require.Equal(t, http.StatusBadRequest, edit("andor", "anime").Code)
	require.Equal(t, catalogv1.SeriesTypeStandard, spec("andor").SeriesType)
	require.Equal(t, "hd", spec("andor").QualityProfileRef, "a refused edit writes nothing")
	require.Equal(t, http.StatusSeeOther, edit("andor", "daily").Code)
	require.Equal(t, catalogv1.SeriesTypeDaily, spec("andor").SeriesType)

	require.Equal(t, http.StatusSeeOther, edit("frieren", "anime").Code, "an anime not moved yet keeps its type through an edit")
	require.Equal(t, catalogv1.SeriesTypeAnime, spec("frieren").SeriesType)
	require.Equal(t, "uhd", spec("frieren").QualityProfileRef)
}

// The library grid's round-4 guards (2026-12-13, the designer's ruling
// R4-content-B1). The scripts' behaviour is proved in a browser; what a test
// can see is held here.
func TestLibraryGridPressLayersLineAndIndex(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false), bulkMovie("heat", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	// The A-Z bar comes before the grid in the markup, so the keyboard
	// reaches it before every poster (R4-lens-input-4), and it is one Tab
	// stop: a roving tabindex, one letter 0 and every other -1.
	barAt := strings.Index(body, `data-jump-bar`)
	require.GreaterOrEqual(t, barAt, 0)
	require.Less(t, barAt, strings.Index(body, `id="library-rows"`), "the A-Z bar is ahead of the grid")
	bar := body[barAt : barAt+strings.Index(body[barAt:], "</nav>")]
	require.Equal(t, 1, strings.Count(bar, `tabindex="0"`), "one letter is the bar's Tab stop")
	require.Equal(t, strings.Count(bar, `data-index=`)-1, strings.Count(bar, `tabindex="-1"`), "every other letter with titles is out of the Tab order")
	jump := staticScript(t, h, "jump.js")
	for _, key := range []string{"'ArrowDown'", "'ArrowUp'", "'Home'", "'End'", "e.key === ' '"} {
		require.Contains(t, jump, key, "the letters answer %s", key)
	}
	require.Contains(t, jump, "link.focus({ preventScroll: true })", "a keyboard jump puts focus on the card it landed on")

	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	// The art stands above the card's link and takes no pointer, so the
	// hover bar's buttons take their press (R4-grids-video-1).
	art := cssRule(t, string(css), "[data-library-grid] [data-card-art] {")
	require.Contains(t, art, "z-index: 2;")
	require.Contains(t, art, "pointer-events: none;")
	require.Contains(t, cssRule(t, string(css), `[data-card-actions] :is([data-slot="button"], .group\/button) {`), "pointer-events: var(--_card-actions-pointer, none);")
	// Flat at rest (R4-grids-video-2): no perspective on a card and no
	// will-change on its art, so a card at rest is no layer of its own; the
	// hovered art's transform carries its own perspective.
	require.NotContains(t, string(css), "\n[data-parallax] {\n  perspective", "no 3D context on every card")
	rest := cssRule(t, string(css), "[data-parallax] [data-card-art] {")
	require.Contains(t, rest, "transform: none;")
	require.NotContains(t, rest, "will-change")
	require.Contains(t, string(css), "transform: perspective(var(--parallax-perspective)) rotateX(")
	// The tilt is a moving pointer's (R5-carried-review-00e-9): keyed on
	// parallax.js's data-tilting, never :hover, so a still pointer under a
	// wheel scroll promotes no card.
	require.Contains(t, string(css), "  [data-parallax][data-tilting] [data-card-art] {\n    transform: perspective(")
	require.NotContains(t, string(css), "[data-parallax]:hover [data-card-art] {\n    transform")
	// The bulk bar keys on its own hooks, never a vendored size class.
	for _, line := range strings.Split(string(css), "\n") {
		if strings.Contains(line, "[data-bulk-bar]") {
			require.NotContains(t, line, ".h-8", "the bulk bar keys on [data-bulk-action]: %s", line)
		}
	}

	// One writer of the progress line (R4-shell-nav-1): feedback.js.
	for _, name := range []string{"library.js", "jump.js", "parallax.js"} {
		js := staticScript(t, h, name)
		for _, attr := range []string{`"data-navigating"`, `"data-progress"`, `"data-nav-done"`, `"aria-busy"`} {
			require.NotContains(t, js, attr, "%s writes no %s: feedback.js draws the line", name, attr)
		}
	}
	lib := staticScript(t, h, "library.js")
	require.Contains(t, lib, "window.clustarrProgress.release()", "a kept tab's fill gives its line up")
	fb := staticScript(t, h, "feedback.js")
	require.Contains(t, fb, `document.addEventListener("htmx:historyRestore"`, "a restore ends a line no navigation holds")
	for _, fn := range []string{"start: function", "end: function", "set: function", "fillDone:", "release:"} {
		require.Contains(t, fb, fn)
	}
}
