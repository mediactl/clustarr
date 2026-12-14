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
	"bufio"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// The library toolbar (design 2026-09-24, after Radarr's): the rescan
// buttons on the left, and on the right a Sort menu and a Filter menu,
// each a shadcn-templ dropdown menu of links that swap the page through
// htmx the way the tabs do. The view -- ?sort, ?dir, ?filter and, since
// 2026-11-10, the custom filter's repeated ?f -- rides every link on the
// page (stream, the menus, the filter's chips), defaults are left off the
// URL so two links to one view are identical, and the A-Z bar shows only
// under the title sort, A to Z, where it means something. The page holds
// every card the view keeps (2026-11-10, no pages).

var activeAttr = regexp.MustCompile(`\sdata-active(\s|>)`)

// checkedAttr is a checkbox's checked attribute, not aria-checked.
var checkedAttr = regexp.MustCompile(`\schecked(\s|>|=|/)`)

// requireOneChecked requires the view menu's choices marked attr (data-sort,
// data-filter) to be the vendored radio group's items (views.viewChoices),
// every one a menuitemradio, exactly one aria-checked="true" a group, the
// one carrying want.
func requireOneChecked(t *testing.T, body, attr, want string) {
	t.Helper()
	group := requireTag(t, body, `data-view-choices="`+attr+`"`, `data-slot="menubar-radio-group"`, `role="group"`)
	require.NotEmpty(t, group)
	groups := strings.Count(body, `data-view-choices="`+attr+`"`)
	var items, checked []string
	for _, it := range regexp.MustCompile(`<div[^>]*data-slot="menubar-radio-item"[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(it, " "+attr+`="`) {
			continue
		}
		items = append(items, it)
		require.Contains(t, it, `role="menuitemradio"`)
		if strings.Contains(it, `aria-checked="true"`) {
			checked = append(checked, it)
		}
	}
	require.GreaterOrEqual(t, len(items), 2*groups, "the %s choices", attr)
	require.Len(t, checked, groups, "exactly one %s choice a group is checked", attr)
	for _, c := range checked {
		require.Contains(t, c, want)
	}
	require.NotRegexp(t, regexp.MustCompile(`data-slot="menubar-item"[^>]*\s`+attr+`="`), body, "no %s choice is a plain item", attr)
}

// manifestRefs are the movie names a library-manifest event lists, in
// order (views.CardID is card-<kind>-<namespace>-<name>).
func manifestRefs(frame string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^data: card-movie-default-([a-z0-9-]+) \S+$`).FindAllStringSubmatch(frame, -1) {
		out = append(out, m[1])
	}
	return out
}

func refsInOrder(body string) []string {
	var out []string
	for _, m := range regexp.MustCompile(`data-ref="default/([a-z-]+)"`).FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestLibraryToolbarHasRescanSortAndFilter(t *testing.T) {
	rf := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: "default"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies", Kind: catalogv1.RootFolderKindMovie},
	}
	rf4k := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies-4k", Namespace: "default"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies-4k", Kind: catalogv1.RootFolderKindMovie},
	}
	c := libraryClient(t, append(letteredMovies("default", 120), rf, rf4k)...)
	srv := ui.NewServer(t.Context(), withData(t, ui.Options{Namespace: "default"}, c, "default"))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies?per=25", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireEveryCardOnThePage(t, body, 120, "every card on one page; ?per means nothing any more")

	toolbar := tagWith(t, body, `data-toolbar`)
	for _, attr := range []string{`data-current-sort="title"`, `data-current-dir="asc"`, `data-current-filter="all"`} {
		require.Contains(t, toolbar, attr, "the toolbar states the default view")
	}
	toolbarAt := strings.Index(body, `data-toolbar`)
	require.GreaterOrEqual(t, toolbarAt, 0)
	at := strings.LastIndex(body[:toolbarAt], "<")
	rows := strings.Index(body, `id="library-rows"`)
	require.Less(t, at, rows, "the toolbar sits above the rows")
	bar := body[at:rows]

	// One "Rescan" for the page's library (2026-09-24): a single form
	// carrying the tab, not one per RootFolder -- two movie folders, one
	// button -- and the handler fans out to every RootFolder of the tab's
	// kinds.
	require.Equal(t, 1, strings.Count(bar, `data-action="rescan"`), "one rescan button for the page")
	require.NotContains(t, bar, `data-root-folder=`)
	requireTag(t, bar, `data-tab="movies"`, `action="/library/rescan"`, `method="post"`)
	requireTag(t, bar, `name="tab"`, `value="movies"`)
	requireTag(t, bar, `name="return"`, `value="/library/movies"`)
	rescan := requireTag(t, bar, `data-action="rescan"`, `type="submit"`)
	require.NotRegexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), rescan, "a RootFolder of the tab's kind exists")
	// Its press is the Options menu's Rescan Library (2026-11-28), which
	// submits the form.
	requireTag(t, bar, `data-menu-action="rescan"`, `data-submit-form="library-rescan"`, `data-slot="menubar-item"`)
	require.Contains(t, bar, `Rescan Library`)

	// Add New (2026-09-29): the page's own search-and-add, a link, drawn as
	// a prominent "+" circle since 2026-11-28.
	requireTag(t, bar, `data-action="add-new"`, `href="/library/movies/add"`, `group/button`, `aria-label="Add Movie"`, `title="Add Movie"`, `bg-primary`)

	// The toolbar is shadcn's menubar (2026-10-06), its view menus the
	// menubar's own: Filter, Sort and Options (the "…"), Apple's order.
	require.Contains(t, toolbar, `data-slot="menubar"`)
	require.Contains(t, toolbar, `role="menubar"`)
	require.Equal(t, 3, strings.Count(bar, `data-slot="menubar-trigger"`), "an Options, a Sort and a Filter trigger")
	options, sortAt, filter := strings.Index(bar, `data-toolbar-menu="Options"`), strings.Index(bar, `data-toolbar-menu="Sort"`), strings.Index(bar, `data-toolbar-menu="Filter"`)
	require.True(t, filter >= 0 && filter < sortAt && sortAt < options, "Filter, Sort, Options: %d %d %d", filter, sortAt, options)
	requireTag(t, bar, `data-toolbar-menu="Sort"`, `data-slot="menubar-trigger"`)
	// Options are the reader's own: the poster size, medium by default,
	// and the details under each poster, off (2026-11-28).
	// A phone's size is a column count (2026-12-13, R3-grids-other-2):
	// Small 4, Medium 3, Large 2.
	for _, sz := range views.PosterSizes {
		requireTag(t, bar, `data-poster-size="`+sz.Key+`"`, `data-slot="menubar-radio-item"`, `data-width="`+sz.Width+`"`, fmt.Sprintf(`data-cols="%d"`, sz.Cols))
	}
	require.Equal(t, []int{4, 3, 2}, []int{views.PosterSizes[0].Cols, views.PosterSizes[1].Cols, views.PosterSizes[2].Cols}, "Small, Medium, Large")
	requireTag(t, bar, `data-poster-size="medium"`, `aria-checked="true"`)
	requireTag(t, bar, `data-library-option="details"`, `data-slot="menubar-checkbox-item"`, `aria-checked="false"`)

	// The mass editor (2026-10-06, after Sonarr's): Select turns it on
	// (reading Done while it is), and the floating selection bar has
	// Select All.
	requireTag(t, bar, `data-action="select-toggle"`, `data-slot="toggle"`, `aria-pressed="false"`)
	require.Regexp(t, regexp.MustCompile(`(?s)data-action="select-toggle"[^>]*>.*?>Select</span>.*?>Done</span>`), bar)
	// Its glyph is list-checks, and list-x while selecting (owner,
	// 2026-12-08): a deselect glyph on the same glass, not a tinted fill.
	toggleBody := bar[strings.Index(bar, `data-action="select-toggle"`):]
	toggleBody = toggleBody[:strings.Index(toggleBody, "</button>")]
	require.Contains(t, toggleBody, `class="lucide lucide-list-checks group-data-selecting/library:hidden"`)
	require.Contains(t, toggleBody, `class="lucide lucide-list-x hidden group-data-selecting/library:block"`)
	require.NotContains(t, toolbarOf(t, body), `data-action="select-all"`, "Select All is the selection bar's")
	// (The wide icon row's button; the phone's "…" menu has a row of its own.)
	requireTag(t, bar, `title="Select all"`, `data-action="select-all"`, `data-slot="button"`)

	// The row is one trailing set (2026-11-28, the Liquid Glass redesign):
	// Select, then the view menus in one glass group with a separator
	// between each pair, then Add.
	row := toolbarOf(t, body)
	require.Equal(t, 1, strings.Count(row, `data-slot="button-group"`), "one view group")
	require.Equal(t, 2, strings.Count(row, `data-slot="button-group-separator"`), "a separator between each pair of buttons")
	view := requireTag(t, row, `data-toolbar-group="View"`, `data-slot="button-group"`, `role="group"`, `aria-label="View"`)
	require.Contains(t, view, "glass-pill", "the group is the glass; no panel stands behind the row")
	viewAt := strings.Index(row, `data-toolbar-group="View"`)
	require.Less(t, strings.Index(row, `data-action="select-toggle"`), viewAt, "Select comes first")
	require.Less(t, viewAt, strings.Index(row, `data-action="add-new"`), "Add comes last")
	require.NotContains(t, tagWith(t, body, `data-toolbar`), "glass-bar")
	// The page's large title and its count, under the row.
	require.Regexp(t, regexp.MustCompile(`<h1[^>]*>Movies</h1>`), bar)
	require.Regexp(t, regexp.MustCompile(`data-filter-count[^>]*title="120 movies"[^>]*>120 movies<`), bar)
	require.NotContains(t, bar, `data-filter-actions`)

	// Sort and Filter are exclusive choices (2026-12-13, R3-lens-input-8):
	// the vendored menubar radio items, one checked a group, each carrying
	// its view's swap. They were plain items whose check showed only to the
	// eye.
	for _, s := range cards.LibrarySorts(cards.TabMovies) {
		requireTag(t, bar, `data-sort="`+string(s)+`"`, `data-slot="menubar-radio-item"`, `role="menuitemradio"`, `hx-get="`,
			`hx-target="#library-page"`, `hx-select="#library-page"`, `hx-swap="outerHTML"`, `hx-push-url="true"`)
		require.Contains(t, bar, ">"+s.Label()+"<", "the menu prints the sort's label")
	}
	requireOneChecked(t, bar, "data-sort", `data-sort="title"`)
	title := tagWith(t, bar, `data-sort="title"`)
	require.Regexp(t, activeAttr, title, "the current sort is marked")
	require.Contains(t, title, `data-href="/library/movies?dir=desc"`, "the current sort's choice flips its direction")
	year := tagWith(t, bar, `data-sort="year"`)
	require.NotRegexp(t, activeAttr, year)
	require.Contains(t, year, `aria-checked="false"`)
	require.Contains(t, year, `data-href="/library/movies?sort=year"`)
	require.Contains(t, year, `hx-get="/library/movies?sort=year"`)

	for _, f := range cards.LibraryFilters(cards.TabMovies) {
		requireTag(t, bar, `data-filter="`+string(f)+`"`, `data-slot="menubar-radio-item"`, `role="menuitemradio"`, `hx-get="`,
			`hx-target="#library-page"`, `hx-select="#library-page"`, `hx-swap="outerHTML"`, `hx-push-url="true"`)
		require.Contains(t, bar, ">"+f.Label()+"<", "the menu prints the filter's label")
	}
	requireOneChecked(t, bar, "data-filter", `data-filter="all"`)
	require.Regexp(t, activeAttr, tagWith(t, bar, `data-filter="all"`))
	missing := tagWith(t, bar, `data-filter="missing"`)
	require.NotRegexp(t, activeAttr, missing)
	require.Contains(t, missing, `data-href="/library/movies?filter=missing"`)

	// The custom filters (2026-11-10): the builder, saving the view (off
	// while nothing is filtered) and this browser's saved ones, which
	// ui/static/library.js fills from the template.
	requireTag(t, bar, `data-open-dialog="library-filter"`, `data-slot="menubar-item"`)
	requireTag(t, bar, `data-open-dialog="library-filter-save"`, `data-slot="menubar-item"`, `data-disabled`)
	requireTag(t, bar, `data-saved-filters`, `data-tab="movies"`)
	require.Contains(t, bar, `<template data-saved-filter-template>`)
	requireTag(t, body, `id="library-filter"`)
	requireTag(t, body, `data-filter-form`, `method="get"`, `action="/library/movies/filter"`)
	require.NotContains(t, bar, `data-filter-chips`, "no chips while nothing is filtered")
}

func TestLibraryViewRidesEveryLink(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", letteredMovies("default", 120)...))
	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}

	// letteredLibrary is unmonitored throughout, so this filter keeps all
	// 120 titles.
	body := get("/library/movies?sort=year&dir=desc&filter=unmonitored")
	toolbar := tagWith(t, body, `data-toolbar`)
	for _, attr := range []string{`data-current-sort="year"`, `data-current-dir="desc"`, `data-current-filter="unmonitored"`} {
		require.Contains(t, toolbar, attr)
	}
	requireEveryCardOnThePage(t, body, 120)
	require.NotContains(t, body, `data-load-more`)
	require.NotContains(t, body, `data-load-prev`)
	require.Contains(t, body, `sse-connect="/events/library/movies?dir=desc&amp;filter=unmonitored&amp;sort=year"`, "the stream carries the view")
	requireTag(t, body, `id="library-page"`, `data-query="dir=desc&amp;filter=unmonitored&amp;sort=year"`)
	require.Contains(t, tagWith(t, body, `data-sort="year"`), `href="/library/movies?filter=unmonitored&amp;sort=year"`, "the active sort flips back to ascending")
	require.Contains(t, tagWith(t, body, `data-sort="title"`), `href="/library/movies?filter=unmonitored"`, "the default sort leaves the URL")
	require.Contains(t, tagWith(t, body, `data-filter="all"`), `href="/library/movies?dir=desc&amp;sort=year"`, "the default filter leaves the URL, the sort stays")
	require.Contains(t, tagWith(t, body, `data-filter="missing"`), `href="/library/movies?dir=desc&amp;filter=missing&amp;sort=year"`)
	require.NotContains(t, body, `data-jump-bar`, "the A-Z bar means nothing under a year sort")
	// The preset is a chip, which removes it.
	requireTag(t, body, `data-filter-chip="Unmonitored Only"`)
	require.Contains(t, body, `aria-label="Remove Unmonitored Only"`)
	requireTag(t, body, `data-filter-clear`, `href="/library/movies?dir=desc&amp;sort=year"`)

	body = get("/library/movies?filter=unmonitored")
	require.Contains(t, body, `data-jump-bar`, "the title sort has the A-Z bar")
	// The letter's first title is M012, after A to L's five each.
	requireTag(t, body, `data-jump="M"`, `href="#card-movie-default-m-012"`, `data-index="60"`)
	// Its card is the 61st, past the ones the page renders: the manifest
	// names it, and the page fetches it.
	require.Regexp(t, `(?s)id="library-manifest".*\\ncard-movie-default-m-012 `, body)
	require.NotContains(t, get("/library/movies?dir=desc"), `data-jump-bar`, "nor Z to A")

	body = get("/library/movies?sort=bogus&dir=sideways&filter=bogus&f=nope:eq:1&f=year:near:2000")
	toolbar = tagWith(t, body, `data-toolbar`)
	for _, attr := range []string{`data-current-sort="title"`, `data-current-dir="asc"`, `data-current-filter="all"`} {
		require.Contains(t, toolbar, attr, "unknown values fall back to the default view")
	}
	require.Contains(t, body, `sse-connect="/events/library/movies"`, "an unknown field or predicate is dropped")
}

func TestLibraryCustomFilterRidesTheURL(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", mixedMovies("default")...))
	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}

	// Every row is kept; a row's values are any of them.
	body := get("/library/movies?f=year:gte:1990&f=profile:in:uhd%7Chd")
	require.Equal(t, []string{"arrival", "dune", "heat"}, refsInOrder(body))
	requireTag(t, body, `data-filter-chips`)
	// The count is the page's subtitle ("3 movies", its title "3 of 5");
	// the line under it (owner, 2026-11-17) is the filter's actions as a
	// button group, then the chips.
	require.Regexp(t, regexp.MustCompile(`data-filter-count[^>]*title="3 of 5"[^>]*>3 movies<`), body, "the count shown")
	line := body[strings.Index(body, `data-view-bar`):strings.Index(body, `id="library-rows"`)]
	group := requireTag(t, line, `data-filter-actions`, `data-slot="button-group"`, `aria-label="Current filter"`)
	require.Contains(t, group, "[--radius:9999rem]")
	require.Equal(t, 2, strings.Count(line, `data-slot="button-group-separator"`), "Edit, Save and Clear, a separator between each pair")
	groupAt, chipsAt := strings.Index(line, `data-filter-actions`), strings.Index(line, `data-filter-chips`)
	require.Less(t, groupAt, chipsAt, "the chips follow the group")
	require.Less(t, strings.Index(line, `data-filter-clear`), chipsAt, "Clear is in the group")
	requireTag(t, body, `data-filter-chip="Year greater than or equal 1990"`)
	requireTag(t, body, `data-filter-chip="Quality Profile is uhd, hd"`)
	// A chip's x removes that row and keeps the other.
	require.Contains(t, body, `href="/library/movies?f=profile%3Ain%3Auhd%7Chd"`)
	require.Contains(t, body, `href="/library/movies?f=year%3Agte%3A1990"`)
	requireTag(t, body, `data-filter-clear`, `href="/library/movies"`)
	requireTag(t, body, `data-open-dialog="library-filter-save"`, `data-slot="menubar-item"`)
	requireTag(t, body, `data-filter-save-form`, `data-tab="movies"`, `data-query="f=year%3Agte%3A1990&amp;f=profile%3Ain%3Auhd%7Chd"`)

	// The dialog holds the rows, ready to edit.
	requireTag(t, body, `data-filter-row="0"`, `data-field-type="number"`)
	requireTag(t, body, `data-filter-row="1"`, `data-field-type="enum"`)
	requireTag(t, body, `name="value.0"`, `type="number"`, `value="1990"`)
	// The profiles the tab's items carry, sorted: hd, sd, uhd.
	requireTag(t, body, `id="filter-value-1-0"`, `name="value.1"`, `value="hd"`, ` checked`)
	require.NotRegexp(t, checkedAttr, tagWith(t, body, `id="filter-value-1-1"`), "sd is offered, not chosen")
	requireTag(t, body, `id="filter-value-1-2"`, `value="uhd"`, ` checked`)

	// The preset and the conditions together.
	require.Equal(t, []string{"heat"}, refsInOrder(get("/library/movies?filter=cutoff-unmet&f=year:lt:2000")))
	// Nothing left: the filter's own placeholder, shown.
	body = get("/library/movies?f=title:contains:zzz")
	require.Empty(t, refsInOrder(body))
	hiddenAttr := regexp.MustCompile(`\shidden(\s|>|=)`)
	require.NotRegexp(t, hiddenAttr, tagWith(t, body, `data-empty="library"`))
	require.Contains(t, body, "Nothing matches this filter.")
	require.Regexp(t, hiddenAttr, tagWith(t, get("/library/movies"), `data-empty="library"`), "the placeholder waits hidden while there are cards")
}

func TestTheFilterDialogAppliesItsRowsAsTheURL(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies/filter?sort=year&filter=monitored"+
		"&row=a&field.a=year&op.a=gte&value.a=1990"+
		"&row=b&field.b=profile&op.b=in&value.b=uhd&value.b=hd"+
		"&row=c&field.c=bogus&op.c=eq&value.c=1"+
		"&row=d&field.d=title&op.d=contains&value.d=", nil))
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library/movies?f=year%3Agte%3A1990&f=profile%3Ain%3Auhd%7Chd&filter=monitored&sort=year", rec.Header().Get("Location"),
		"rows that say something become ?f, in order; an unknown field and an empty value are dropped; the sort and preset stay")

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies/filter", nil))
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library/movies", rec.Header().Get("Location"), "no rows clears the filter")
}

func TestAFilterRowRedrawsForItsField(t *testing.T) {
	items := mixedMovies("default")
	items[0].(*catalogv1.Movie).Status.Metadata.Genres = []string{"Horror", "Science Fiction"}
	items[1].(*catalogv1.Movie).Status.Metadata.Genres = []string{"Drama", "Science Fiction"}
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", items...))
	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}

	// A new field: its own predicates, its values to tick, nothing kept.
	row := get("/library/movies/filter/row?row=a&field.a=genres&prev.a=year&op.a=gte&value.a=1990")
	requireTag(t, row, `data-filter-row="a"`, `data-field-type="list"`, `hx-get="/library/movies/filter/row"`, `hx-include="this"`, `hx-swap="outerHTML"`)
	require.Contains(t, row, `hx-trigger="change[target.name===&#39;field.a&#39;||target.name===&#39;op.a&#39;]"`)
	requireTag(t, row, `name="prev.a"`, `value="genres"`)
	requireTag(t, row, `name="op.a"`, `value="in"`)
	for i, g := range []string{"Drama", "Horror", "Science Fiction"} {
		requireTag(t, row, fmt.Sprintf(`id="filter-value-a-%d"`, i), `name="value.a"`, `value="`+g+`"`)
	}
	require.NotRegexp(t, checkedAttr, row)

	// The same field: the predicate and the values stay.
	row = get("/library/movies/filter/row?row=a&field.a=genres&prev.a=genres&op.a=notIn&value.a=Horror")
	requireTag(t, row, `name="op.a"`, `value="notIn"`)
	requireTag(t, row, `id="filter-value-a-1"`, `value="Horror"`, ` checked`)

	// A date: a count of days, or a date before or after.
	row = get("/library/movies/filter/row?row=b&field.b=added&prev.b=added&op.b=inLast&value.b=7")
	requireTag(t, row, `name="value.b"`, `type="number"`, `value="7"`)
	row = get("/library/movies/filter/row?row=b&field.b=added&prev.b=added&op.b=before&value.b=2026-01-01")
	requireTag(t, row, `name="value.b"`, `type="date"`, `value="2026-01-01"`)

	// Add condition: a fresh index and the tab's first field.
	row = get("/library/movies/filter/row")
	m := regexp.MustCompile(`data-filter-row="([a-z0-9]+)"`).FindStringSubmatch(row)
	require.Len(t, m, 2)
	requireTag(t, row, `name="field.`+m[1]+`"`, `value="monitored"`)
	// An index that is not letters and digits is never echoed.
	require.NotContains(t, get("/library/movies/filter/row?row=a%27%29%3B"), `a');`)
}

func TestLibraryCardsAnswerTheNamedCards(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", mixedMovies("default")...))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/library/movies/cards",
		strings.NewReader("id=card-movie-default-heat&id=card-movie-default-gone&id=card-movie-default-alien"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{"heat", "alien"}, refsInOrder(rec.Body.String()), "the named cards, in order; one the tab lacks is left out")
	requireTag(t, rec.Body.String(), `id="card-movie-default-heat"`, `data-fp=`)
	require.NotContains(t, rec.Body.String(), `data-library-grid`, "the cards alone")
}

func TestTheLibraryPageIsGzippedForABrowserThatTakesIt(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", letteredMovies("default", 120)...))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/library/movies", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
	require.Contains(t, rec.Header().Values("Vary"), "Accept-Encoding")
	zr, err := gzip.NewReader(rec.Body)
	require.NoError(t, err)
	plain, err := io.ReadAll(zr)
	require.NoError(t, err)
	requireEveryCardOnThePage(t, string(plain), 120)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Empty(t, rec.Header().Get("Content-Encoding"), "plain for a client that does not ask")
}

func TestLibraryPageAndStreamApplyTheView(t *testing.T) {
	c := libraryClient(t, mixedMovies("default")...)
	opts := withData(t, ui.Options{Namespace: "default", LibraryRecheck: 50 * time.Millisecond}, c, "default")
	srv := ui.NewServer(t.Context(), opts)
	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}

	body := get("/library/movies?filter=missing")
	require.Equal(t, []string{"brazil", "dune"}, refsInOrder(body), "Missing keeps the monitored titles with nothing on disk")

	require.Equal(t, []string{"dune", "arrival", "heat", "brazil", "alien"}, refsInOrder(get("/library/movies?sort=year&dir=desc")))
	require.Equal(t, []string{"brazil", "dune", "heat", "arrival", "alien"}, refsInOrder(get("/library/movies?sort=status")))
	require.Equal(t, []string{"alien", "arrival", "brazil", "dune", "heat"}, refsInOrder(get("/library/movies")))

	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+"/events/library/movies?filter=missing&sort=year&dir=desc", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	r := bufio.NewReader(resp.Body)
	frame := readSSEEvent(t, r)
	require.True(t, strings.HasPrefix(frame, "event: library-manifest\n"), frame)
	require.Contains(t, frame, "data: total 5\n", "the tab's count, for the filter's \"n of m\"")
	require.Equal(t, []string{"dune", "brazil"}, manifestRefs(frame), "the stream filters and orders every frame as the page does")
	require.NotContains(t, frame, "data-ref", "a manifest carries no markup")

	// The same cards again send nothing (the stream rechecks every 50ms,
	// and the next frame is the change's, not a repeat); a change sends the
	// manifest anew, the changed card's fingerprint moved.
	before := frame
	time.Sleep(200 * time.Millisecond)
	var brazil catalogv1.Movie
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "brazil"}, &brazil))
	brazil.Spec.QualityProfileRef = "uhd"
	require.NoError(t, c.Update(ctx, &brazil))
	frame = readSSEEvent(t, r)
	require.Equal(t, []string{"dune", "brazil"}, manifestRefs(frame))
	fp := func(frame, name string) string {
		return regexp.MustCompile(`card-movie-default-` + name + ` (\S+)`).FindStringSubmatch(frame)[1]
	}
	require.Equal(t, fp(before, "dune"), fp(frame, "dune"))
	require.NotEqual(t, fp(before, "brazil"), fp(frame, "brazil"))
}

// toolbarOf is the library's toolbar row alone: from its tag to the
// selection bar that follows it.
func toolbarOf(t *testing.T, body string) string {
	t.Helper()
	at, end := strings.Index(body, `data-toolbar`), strings.Index(body, `data-bulk-bar`)
	require.GreaterOrEqual(t, at, 0)
	require.Greater(t, end, at)
	return body[at:end]
}

// beforeFacts is an item page's action bar alone: the actions sit in the
// hero above its facts, so the bar ends where the facts' list starts.
func beforeFacts(t *testing.T, bar string) string {
	t.Helper()
	// No <dl>: the facts are the page's Information section (2026-11-28).
	before, _, _ := strings.Cut(bar, `<dl`)
	return before
}

// An empty tab (R1-grids-other-8, the designer, 2026-12-08; style guide
// §4.5.1, "An empty library tab"): a tab that holds nothing at all gives
// Select, Filter and Sort nothing to act on, so they render aria-disabled
// (and data-empty-disabled, for library.js to enable when the stream
// brings a first item), and the Empty state ends in its one way forward, an
// "Add <Noun>" capsule to the tab's Add page. A tab that holds items but
// whose filter matches none keeps all three: the filter is how out. Both
// render through the real handler over the data service.
func TestAnEmptyTabDisablesSelectFilterAndSortAndOffersAdd(t *testing.T) {
	controls := []string{`data-action="select-toggle"`, `data-toolbar-menu="Filter"`, `data-toolbar-menu="Sort"`}
	get := func(srv *ui.Server, path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}

	t.Run("the tab holds nothing", func(t *testing.T) {
		body := get(ui.NewServer(t.Context(), libraryOpts(t, "default")), "/library/comics")
		requireTag(t, body, `id="library-page"`, `data-empty-tab`)
		bar := toolbarOf(t, body)
		for _, c := range controls {
			requireTag(t, bar, c, `aria-disabled="true"`, `data-empty-disabled`)
		}
		require.NotContains(t, tagWith(t, bar, `data-toolbar-menu="Options"`), `aria-disabled="true"`, "Options holds the reader's own settings")

		empty := tagWith(t, body, `data-empty="library"`)
		require.NotRegexp(t, regexp.MustCompile(`\shidden(\s|>|=)`), empty, "the empty state shows")
		_, block, found := strings.Cut(body, `data-empty="library"`)
		require.True(t, found)
		block, _, found = strings.Cut(block, `data-library-grid`)
		require.True(t, found)
		require.Contains(t, block, "Nothing in the library yet.")
		add := requireTag(t, block, `data-action="add-empty"`, `href="/library/comics/add"`, `data-slot="button"`)
		require.NotContains(t, add, "bg-primary", "a gray capsule, not the prominent +")
		capsule := block[strings.Index(block, `data-action="add-empty"`):]
		require.Contains(t, capsule[:strings.Index(capsule, "</a>")], "Add Comics")
		require.NotContains(t, capsule[strings.Index(capsule, "</a>"):], "<a ", "the capsule is the empty state's last control")
	})

	t.Run("a filter matches nothing on a tab that holds items", func(t *testing.T) {
		body := get(ui.NewServer(t.Context(), libraryOpts(t, "default", letteredMovies("default", 5)...)), "/library/movies?filter=missing")
		require.NotContains(t, tagWith(t, body, `id="library-page"`), `data-empty-tab`)
		require.Contains(t, body, "Nothing matches this filter.")
		bar := toolbarOf(t, body)
		for _, c := range controls {
			tag := tagWith(t, bar, c)
			require.NotContains(t, tag, `aria-disabled="true"`, "%s stays live: the filter is the way out", c)
			require.NotContains(t, tag, `data-empty-disabled`, c)
		}
	})
}

// staticScript is one of the ui's scripts as the server serves it.
func staticScript(t *testing.T, h http.Handler, name string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/"+name, nil))
	require.Equal(t, http.StatusOK, rec.Code)
	return rec.Body.String()
}

// jsFunction is the body of a top-level function of library.js's closure
// (two-space indent): from its declaration to the next one's.
func jsFunction(t *testing.T, script, name string) string {
	t.Helper()
	at := strings.Index(script, "\n  function "+name+"(")
	require.GreaterOrEqual(t, at, 0, "library.js has no function %s", name)
	body := script[at+1:]
	if end := strings.Index(body, "\n  }\n"); end >= 0 {
		body = body[:end]
	}
	return body
}

// Select All is a tap away with nothing selected on a phone (the hotfix
// after round 2, 2026-12-09; style guide §4.5.3, Photos on iOS 26). Under
// 30rem Select All is a row of the bulk bar's "…", and the "…" carried
// data-bulk-action="more", so library.js disabled it with every bulk
// action while nothing was selected: no way to Select All without ticking
// a poster first. The "…" is no bulk action now (data-bulk-more, never
// disabled); inside it the rows that act on a selection are, drawn
// disabled as the menu component draws a disabled item, and Select All
// carries no selection-only hook. That a tap on it ticks every card, and
// that the rows come alive then, only the browser proves.
func TestThePhoneBulkMenuReachesSelectAllWithNothingSelected(t *testing.T) {
	for _, tab := range []string{"movies", "tv"} {
		t.Run(tab, func(t *testing.T) {
			h, _ := bulkServer(t, bulkMovie("arrival", false), bulkMovie("heat", false))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/"+tab, nil))
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()

			more := requireTag(t, body, `aria-label="More"`, `data-slot="dropdown-menu-trigger"`, `data-bulk-more`)
			require.NotContains(t, more, `data-bulk-action`, "the \"…\" is not in the set library.js disables")
			require.NotRegexp(t, regexp.MustCompile(`\s(disabled|data-disabled)(\s|>|=)`), more)
			require.NotContains(t, more, `aria-disabled`)

			menu := body[strings.Index(body, `data-bulk-menu`):]
			menu = menu[:strings.Index(menu, `data-bulk-label`)]
			all := requireTag(t, menu, `data-action="select-all"`, `role="menuitem"`)
			require.NotContains(t, all, `data-bulk-action`, "Select All carries no selection-only hook")
			require.NotContains(t, all, `aria-disabled`)
			require.NotRegexp(t, regexp.MustCompile(`\sdata-disabled(\s|>|=)`), all)
			for _, row := range []string{"monitor", "unmonitor", "search", "refresh"} {
				tag := requireTag(t, menu, `data-submit-form="library-bulk-`+row+`"`, `role="menuitem"`, `aria-disabled="true"`, `data-disabled`)
				require.Regexp(t, regexp.MustCompile(`\sdata-bulk-action(\s|>)`), tag, "%s acts on the selection", row)
			}

			js := staticScript(t, h, "library.js")
			render := jsFunction(t, js, "render")
			require.Contains(t, render, `shownAll("[data-bulk-action]")`, "the set library.js disables")
			require.NotContains(t, render, `[data-bulk-more]`, "the \"…\" is never disabled")
			require.Contains(t, render, `el.setAttribute("aria-disabled", "true")`, "a row is disabled as the menu draws one")
			require.Contains(t, render, `el.removeAttribute("aria-disabled")`)
		})
	}
}

// A fill belongs to the page it started on (the hotfix after round 2,
// 2026-12-09). Round 2 paused a kept tab's fill but left the fill's
// waiting manifest in library.js's closure: with Movies kept and TV
// mid-fill, TV's stream frame waited on TV's answer, Back put Movies back,
// TV's answer was dropped and TV's frame was then applied to Movies --
// orderCards removed every Movies card, the count read "249 movies", and
// Movies' grid asked /library/movies/cards for series ids in a loop. The
// rule here is what library.js keeps: every waiting manifest names its
// page, a page that is not the one shown never gives the page shown its
// manifest, and leaving a tab takes its manifest with it. That Back then
// shows Movies' own cards and count, and that its fill ends at its own
// total, only the browser proves (the hotfix's evidence, twice4.js and its
// variants).
func TestALibraryFillBelongsToItsPage(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "library.js")

	apply := jsFunction(t, js, "applyManifest")
	require.Contains(t, apply, "if (pendingPage !== p) pendingManifest = null;", "another page's manifest is never this page's")
	require.Contains(t, apply, "if (fillingPage !== p) {", "nor another page's fill")
	require.Less(t, strings.Index(apply, "pendingPage !== p"), strings.Index(apply, "var data ="), "checked before the manifest is read")

	keep := jsFunction(t, js, "keepPage")
	require.Contains(t, keep, "pendingPage === p ? pendingManifest", "a kept tab takes its waiting manifest with it")
	for _, cleared := range []string{"filling = null;", "fillingPage = null;", "pendingManifest = null;", "pendingPage = null;"} {
		require.Contains(t, keep, cleared, "nothing of the kept tab's fill stays for the next page")
	}

	set := jsFunction(t, js, "setFilling")
	require.Contains(t, set, "fillingPage = data === null ? null : p;")

	take := jsFunction(t, js, "takePageManifest")
	require.Contains(t, take, `document.querySelector("#page-body #library-manifest")`, "the page shown's own manifest, never a kept tab's")
	require.Contains(t, take, "pendingPage = p;")

	restore := jsFunction(t, js, "restoreKept")
	require.Contains(t, restore, "pendingPage = shown;")

	stream := js[strings.Index(js, `e.detail.type !== "library-manifest"`):]
	stream = stream[:strings.Index(stream, "\n  });\n")]
	require.Contains(t, stream, `if (!owner || owner !== page()) return;`, "a frame is its own page's")
	require.Contains(t, stream, "pendingPage = owner;")

	require.Contains(t, apply, "if (failed && grid() === g) setFilling(null);", "a failure stops its own page's fill, not the page shown")
}

// A fill looks its cards up in the grid shown, never in the document (round
// 3's probe, 2026-12-09). The kept tab's box (#page-keep) stays in the
// document, and it holds the same card ids when it is another view of the
// tab shown: Sort > Year then Back keeps the Year view in turn, and Sort >
// Year, another page, then the tab's link keeps it too. applyManifest asked
// document.getElementById for every card it lacked, found the kept copy and
// asked /cards for nothing, so the grid stayed at the server's first 60 of
// 1,295 under a count of 1,295, with no stand-in rows; placeSlice would
// have morphed the kept copy in place of appending the card. cardIn answers
// only a child of the grid it is given. That Back and the link then fill
// the grid to its count only the browser proves (rounds/r3/p0/flows.js).
func TestALibraryFillLooksItsCardsUpInItsOwnGrid(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "library.js")

	in := jsFunction(t, js, "cardIn")
	require.Contains(t, in, "if (!el || el.parentNode === g) return el;", "the document's first with the id, when it is the grid's own")
	require.Contains(t, in, `g.querySelector("#" + CSS.escape(id))`, "else the grid's own, past another page's copy")
	require.Contains(t, in, "return el && el.parentNode === g ? el : null;", "never a card of another page")

	for _, name := range []string{"applyManifest", "placeSlice", "orderCards"} {
		fn := jsFunction(t, js, name)
		require.NotContains(t, fn, "document.getElementById(", "%s looks a card up in the document, where the kept tab's copy answers", name)
		require.Contains(t, fn, "cardIn(g, ", "%s looks its cards up in its own grid", name)
	}
}

// A library card's select mark is always laid out (2026-12-09, the
// designer's round 3, R3-grids-video-5): the mark was display:none until the
// page selected (Tailwind's hidden and a group variant), so each toggle built
// and laid out a box in every card of a filled Movies. The mark is
// display:flex from the server and invisible at rest; the page's selecting
// state fades it in by opacity and visibility, which change paint alone.
// QA's "about 1,240 layouts a toggle" was its own sampler (a no-op reads
// 1,239); most of the toggle's style was the still-art rule on every card.
// That a toggle moves no card, and how long its style takes, only the
// browser proves (rounds/r3/fix-R3-content-B1: selcount.js, selexp.js).
func TestALibrarySelectMarkIsNeverDisplayToggled(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	mark := requireTag(t, rec.Body.String(), `data-select-mark aria-hidden="true" class=`)
	class := regexp.MustCompile(`class="([^"]*)"`).FindStringSubmatch(mark)
	require.NotNil(t, class, mark)
	classes := strings.Fields(class[1])
	require.NotContains(t, classes, "hidden", "the mark is laid out at rest: Select changes paint, not geometry")
	require.Contains(t, classes, "flex")
	for _, c := range classes {
		require.False(t, strings.HasPrefix(c, "group-data-selecting/"), "no variant displays the mark by the page's state: %s", c)
	}

	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	rest := cssRule(t, string(css), "[data-library-grid] [data-select-mark] {")
	require.Contains(t, rest, "opacity: 0;")
	require.Contains(t, rest, "visibility: hidden;")
	require.NotContains(t, rest, "display: none")
	on := cssRule(t, string(css), "#library-page[data-selecting] [data-library-grid] [data-select-mark] {")
	require.Contains(t, on, "opacity: 1;")
	require.Contains(t, on, "visibility: visible;")
	require.NotContains(t, on, "display", "the toggle never changes the mark's display")

	// Select holds the art still with no rule of its own (2026-12-14,
	// R5-grids-video-2): on the card the rule restyled all 1,295 cards of a
	// filled Movies at each toggle, on the art each drawn art's subtree. The
	// tilt is parallax.js's data-tilting (never set while the grid selects),
	// and the focus's scale skips a checkbox's card.
	require.NotContains(t, string(css), "\n[data-selecting] [data-parallax] {", "select mode's still art is never set on every card")
	require.NotContains(t, string(css), "\n[data-selecting] [data-parallax] [data-card-art] {", "nor on every drawn art")
	require.Contains(t, string(css), "[data-card-link]:not([role=\"checkbox\"]):focus-visible ~ [data-card-art],")
	parallax, err := os.ReadFile("static/parallax.js")
	require.NoError(t, err)
	require.Contains(t, string(parallax), `if (t && t.closest("[data-selecting]")) t = null;`, "no tilt while the grid selects")
	// A selecting card's link rests by the role library.js writes, never by
	// a #library-page[data-selecting] rule on every link.
	require.NotContains(t, string(css), "#library-page[data-selecting] [data-card-link]")
	require.Contains(t, cssRule(t, string(css), `[data-library-grid] [data-card-link][role="checkbox"] {`), "pointer-events: none;")
}

// No :has() argument names role or aria-checked (2026-12-14,
// R5-grids-video-2): every change of an attribute a :has() argument names
// re-checks each :has() subject above it, and a library card is one, so
// Select's role="checkbox" and aria-checked on 1,296 card links restyled
// every card (2,712 elements a write; 4,387 a toggle with the rest).
// Falsified: the vendored table cells' [&:has([role=checkbox])]:pr-0 and the
// filter chip's [aria-checked="true"] each fail it.
func TestNoHasArgumentNamesRoleOrAriaChecked(t *testing.T) {
	for _, name := range []string{"app.css", "modal.css", "primitives.css"} {
		css, err := os.ReadFile("static/" + name)
		require.NoError(t, err)
		for _, arg := range hasArguments(string(css)) {
			require.NotContains(t, arg, "role", "%s: a :has() names role: %s", name, arg)
			require.NotContains(t, arg, "aria-checked", "%s: a :has() names aria-checked: %s", name, arg)
		}
	}
}

// hasArguments are the arguments of every :has() in css, nesting counted.
func hasArguments(css string) []string {
	var out []string
	for i := strings.Index(css, ":has("); i >= 0; {
		depth, j := 0, i+len(":has")
		for ; j < len(css); j++ {
			if css[j] == '(' {
				depth++
			} else if css[j] == ')' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		if j >= len(css) {
			break
		}
		out = append(out, css[i+len(":has("):j])
		next := strings.Index(css[j:], ":has(")
		if next < 0 {
			break
		}
		i = j + next
	}
	return out
}

// cssRule is the body of the first rule of css whose selector line is sel.
func cssRule(t *testing.T, css, sel string) string {
	t.Helper()
	at := strings.Index(css, "\n"+sel)
	require.GreaterOrEqual(t, at, 0, "input.css has no rule %q", sel)
	body := css[at+len(sel)+1:]
	return body[:strings.Index(body, "}")]
}

// Back never shows an empty page, and a selection belongs to its page
// (2026-12-09, the designer's round 3). A pop that leaves a library tab for
// a page htmx must ask the server for emptied the page body at the pop and
// htmx's answer filled it 65 to 650 ms later (R3-grids-video-2): the tab is
// kept only once the answer is in (htmx:historyCacheMissLoad, in the
// answer's own task), and only a pop htmx answers from its cache, in the
// pop's own task, keeps it at once. A kept tab takes its selection with it,
// and the page that comes next starts with none (R3-carried-hotfix-H1). That
// no frame shows an empty body, and that Back to a kept Movies left in
// Select with 3 ticked shows them, only the browser proves
// (rounds/r3/fix-R3-content-B1: blank.js, kept.js, sel3.js).
func TestABackKeepsThePageLeftUntilItsAnswerAndEachTabItsSelection(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "library.js")

	pop := jsFunction(t, js, "onPop")
	miss := strings.Index(pop, "if (!htmxCached(to)) {")
	require.GreaterOrEqual(t, miss, 0, "a pop asks whether htmx has the page")
	require.Less(t, miss, strings.Index(pop, "keepPage(body)"), "a cache miss returns before the page body is emptied")
	require.Contains(t, pop[miss:strings.Index(pop, "keepPage(body)")], "return false;", "and htmx asks the server with the page left still shown")

	load := js[strings.Index(js, `document.addEventListener("htmx:historyCacheMissLoad"`):]
	load = load[:strings.Index(load, "\n  });\n")]
	require.Contains(t, load, "keepPage(body, w.from)", "the tab is kept when the answer is in, under its own URL")
	require.Contains(t, load, "holdBox()", "and the kept box held out of the body htmx redraws")

	keep := jsFunction(t, js, "keepPage")
	require.Contains(t, keep, "selected: selected,", "a kept tab takes its selection")
	require.Contains(t, keep, "selected = new Set();", "the page that comes next starts with none")
	restore := jsFunction(t, js, "restoreKept")
	require.Contains(t, restore, "selected = back.selected || new Set();", "and gets its own back")
	require.Contains(t, restore, "dropMiss()", "a tab put back ends a pop still waiting on htmx")
}

// A page of a library tab is looked up in the page shown, never in the kept
// tab's copy (#page-keep, the body's last child), which holds the same ids
// and hooks (the round 3 hotfix's class, 2026-12-09). Every lookup the
// library's and the A-Z bar's scripts make by a hook a library page carries
// goes through #page-body, the grid (cardIn) or library.js's inShown filter.
func TestLibraryScriptsReadThePageShownNeverTheKeptCopy(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "library.js")
	bare := regexp.MustCompile(`document\.(querySelector|querySelectorAll)\("\[data-|document\.getElementById\((id|item\.)`)
	for _, name := range []string{"render", "deleteSubject", "actionBar", "parkBar", "attachTooltip", "dropTooltip", "renderSaved", "sizeItem", "applySize", "applyDetails"} {
		require.NotRegexp(t, bare, jsFunction(t, js, name), "%s reads the document, where the kept tab's copy answers", name)
	}
	require.Contains(t, js, `var form = byId(item.getAttribute("data-submit-form"));`)

	jump := staticScript(t, h, "jump.js")
	require.NotContains(t, jump, "document.querySelector('[data-jump-thumb]')", "the thumb is the page shown's")
	require.Contains(t, jump, "document.querySelector('#page-body [data-jump-thumb]')")
	// The A-Z thumb moves by a transform: a top that moved at every scroll
	// was a layout shift each time (R3-carried-content-B2).
	require.NotContains(t, jump, "thumb.style.top", "the thumb never moves by its top")
	require.Contains(t, jump, "thumb.style.transform = 'translateY('")
}

// A pop is a navigation (2026-12-09, the designer's round 3, R3-shell-nav-1):
// Back pressed while a pressed page was still on the wire took the page back
// from htmx's history, and the pressed page's answer, still the latest
// navigation's, then gave the document its title. boost.js numbers a pop
// that moves to another page as it numbers a press, which aborts the one on
// the wire; an answer whose #page-body has left the document is never
// swapped; and a superseded navigation's element loses its request class
// (R3-lens-chaos-3). That the origin's title, URL, tab and lens hold after
// such a Back only the browser proves (rounds/r3/shell-nav/bds.js).
func TestAPopIsANumberedNavigation(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "boost.js")

	pop := js[strings.Index(js, `window.addEventListener("popstate"`):]
	pop = pop[:strings.Index(pop, "\n  });\n")]
	require.Contains(t, pop, "if (st && st.modal) return;", "a sheet's entry is not a navigation")
	require.Contains(t, pop, "if (to === shown) return;", "nor a pop that stays on the page shown")
	require.Contains(t, pop, "number();")

	number := js[strings.Index(js, "\n  function number() {"):]
	number = number[:strings.Index(number, "\n  }\n")]
	for _, step := range []string{"latest++;", "pending = null;", "abortWire();", "clearSuperseded();"} {
		require.Contains(t, number, step)
	}
	require.Contains(t, js, "if (!superseded(e.detail) && !detached(e.detail)) return;", "no swap into a #page-body that left the document")
	require.Contains(t, js, `d.target.id === "page-body" && d.target.isConnected === false`)
}

// A Back htmx must ask the server for gets the whole page (2026-12-09, the
// designer's round 3, chaos phone-app seed 7 on TV): a season's page sent
// its episode list alone to htmx's history restore, which htmx put in place
// of the body (no page body, no tab bar, the last page's title). The server
// reads HX-History-Restore-Request as a navigation (isHTMX), so boost.js no
// longer drops HX-Request from htmx's request (R4-carried-review-726-10;
// isHTMX's own test is TestAHistoryRestoreIsANavigation).
func TestABackAsksTheServerForTheWholePage(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "boost.js")
	require.NotContains(t, js, "setRequestHeader", "no wrapper drops a header from htmx's restore")
	require.NotContains(t, js, `"htmx:historyCacheMiss"`)
}

// A library tab dropped for good closes its stream (2026-12-09, the
// designer's round 3, chaos desktop seed 2; base too): a kept tab that the
// next one replaced, or the page a kept tab was put back over, left the
// document with its EventSource open (htmx's SSE extension closes one at
// htmx's cleanup, else at its next message), and from the seventh library
// tab every request waited on the browser's six connections for ever. That
// the seventh tab lands only the browser proves
// (rounds/r3/fix-R3-content-B1/sseleak.js).
func TestADroppedLibraryTabClosesItsStream(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "library.js")

	discard := jsFunction(t, js, "discard")
	require.Contains(t, discard, `"[sse-connect], [data-sse-connect]"`)
	require.Contains(t, discard, `window.htmx.trigger(el, "htmx:beforeCleanupElement");`, "closed as htmx's own cleanup closes it")

	keep := jsFunction(t, js, "keepPage")
	at := strings.Index(keep, "discard(box.childNodes);")
	require.GreaterOrEqual(t, at, 0, "the tab the box held is closed")
	require.Less(t, at, strings.Index(keep, "box.replaceChildren();"), "before it is dropped")

	restore := jsFunction(t, js, "restoreKept")
	out := strings.Index(restore, "box.replaceChildren();")
	require.GreaterOrEqual(t, out, 0)
	require.Less(t, out, strings.Index(restore, "keepPage(body);"), "the tab coming back leaves the box before keepPage closes what it holds")
	require.Contains(t, restore, "discard(body.childNodes);", "the page a kept tab is put back over is closed")
	require.Contains(t, jsFunction(t, js, "rehome"), "discard([stale]);")
}

// A page's arrival does the same work however it comes (2026-12-09, the
// designer's round 3, R3-add-flow-1): Back onto Add, restored at 0, showed
// its name in the toolbar over its large title, as the observer left on the
// last page's title reported it scrolled away. shell.js reads the title's
// state from the page as it stands, on a navigation's settle and on every
// history restore (a cache hit, and a cache miss's swap), with the compact
// title's transition off meanwhile.
func TestEveryArrivalReadsTheTitleAtOnce(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	js := staticScript(t, h, "shell.js")
	require.Contains(t, js, `document.addEventListener("htmx:historyRestore", arrive);`)
	require.Contains(t, js, `if (e.detail && e.detail.target && e.detail.target.id === "page-body") arrive();`)
	require.Contains(t, js, `root.toggleAttribute("data-title-collapsed", h.getBoundingClientRect().bottom < top);`, "the state is read in the arrival's task")
	require.Contains(t, js, `root.setAttribute("data-title-instant", "");`)

	css, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	require.Contains(t, cssRule(t, string(css), "html[data-title-instant] [data-inline-title] {"), "transition: none;")
}

// A library page's first frame is its final position (2026-12-09, the
// designer's round 3): the page's facts that move it (the section strip's
// pull-up, the library's title rule) were written on <html> by a script
// after the page body, and a phone's cold load moved #library-page from y 62
// to 14 in its first frames. The server renders them on <html>.
func TestALibraryPageCarriesItsFactsFromTheServer(t *testing.T) {
	h, _ := bulkServer(t, bulkMovie("arrival", false))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	html := body[strings.Index(body, "<html"):]
	html = html[:strings.Index(html, ">")]
	require.Contains(t, html, "data-with-library")
	require.Contains(t, html, "data-with-strip")
}
