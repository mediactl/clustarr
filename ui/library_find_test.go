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
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/projection"
)

// The library typeahead (2026-10-01, after Sonarr's and Radarr's header
// search): a box on every tab whose dropdown lists the tab's monitored
// items matching what was typed, each a link to the item's page.

func findLibrary() []projection.LibraryItem {
	mk := func(name, title string, kind mediakind.Kind, tab projection.Tab, monitored bool, year int32) projection.LibraryItem {
		return projection.LibraryItem{
			Ref: projection.Ref{Namespace: "media", Name: name}, Kind: kind, Tab: tab,
			Title: title, Monitored: monitored, Year: year, Poster: "/art/media/" + name + "/poster",
		}
	}
	return []projection.LibraryItem{
		mk("blade-runner", "Blade Runner", mediakind.Movie, projection.TabMovies, true, 1982),
		mk("blade", "Blade", mediakind.Movie, projection.TabMovies, true, 1998),
		mk("blade-ii", "Blade II", mediakind.Movie, projection.TabMovies, false, 2002),
		mk("blade-of-the-immortal", "Blade of the Immortal", mediakind.Series, projection.TabTV, true, 2019),
	}
}

func findServer(t *testing.T) http.Handler {
	t.Helper()
	// The find box's items are Options.Library's; the tabs the box sits on
	// are pages of the data service, which holds nothing here.
	opts := libraryOpts(t, "media")
	opts.Library = func(context.Context) []projection.LibraryItem { return findLibrary() }
	return ui.NewServer(t.Context(), opts).Handler()
}

func findGet(t *testing.T, h http.Handler, path string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code, rec.Body.String()
}

func TestLibraryFindListsTheTabsMonitoredMatchesBestFirst(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/movies/find?q=blade")
	require.Equal(t, http.StatusOK, code)

	var refs []string
	for _, m := range regexp.MustCompile(`data-find-ref="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		refs = append(refs, m[1])
	}
	require.Equal(t, []string{"media/blade", "media/blade-runner"}, refs,
		"the exact title first; Blade II is unmonitored and Blade of the Immortal is TV")

	first := requireTag(t, body, `data-find-ref="media/blade"`)
	require.Contains(t, first, `href="/library/media/movie/blade"`, "a result links to the item's page")
	require.Contains(t, body, `src="/art/media/blade/poster"`, "a result shows the poster")
	require.Contains(t, body, "1998", "a result shows the year")
}

func TestLibraryFindSaysWhenNothingMatchesAndOffersAddNew(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/movies/find?q=zardoz")
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, "data-find-ref=")
	require.Contains(t, body, "data-find-empty")
	require.Contains(t, body, "No monitored movies match")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/movies/add?q=zardoz"`)
}

// The top bar's search (2026-10-06) counts what it lists in its input
// group's end addon, swapped in out of band beside the dropdown.
func TestLibraryFindSetsTheResultCountOutOfBand(t *testing.T) {
	_, body := findGet(t, findServer(t), "/library/movies/find?q=blade")
	count := requireTag(t, body, `id="library-find-count"`, `hx-swap-oob="true"`)
	require.Regexp(t, regexp.MustCompile(`id="library-find-count"[^>]*>\s*2 results`), body)
	require.NotEmpty(t, count)
	_, body = findGet(t, findServer(t), "/library/movies/find?q=blade+runner")
	require.Regexp(t, regexp.MustCompile(`id="library-find-count"[^>]*>\s*1 result\s*<`), body)
	_, body = findGet(t, findServer(t), "/library/movies/find?q=zardoz")
	require.Regexp(t, regexp.MustCompile(`id="library-find-count"[^>]*>\s*0 results`), body)
}

// Off a library tab the top bar searches the whole library: every tab's
// monitored matches, and with none an Add New per tab.
func TestFindSearchesTheWholeLibraryOffATab(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/find?q=blade")
	require.Equal(t, http.StatusOK, code)
	var refs []string
	for _, m := range regexp.MustCompile(`data-find-ref="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		refs = append(refs, m[1])
	}
	require.ElementsMatch(t, []string{"media/blade", "media/blade-runner", "media/blade-of-the-immortal"}, refs,
		"the movies and the series; Blade II is unmonitored")
	require.Equal(t, "media/blade", refs[0], "the exact title first")

	_, body = findGet(t, findServer(t), "/library/find?q=zardoz")
	require.Contains(t, body, "No monitored titles match")
	for _, tab := range projection.Tabs() {
		require.Regexp(t, regexp.MustCompile(`<a[^>]*href="/library/`+string(tab)+`/add\?q=zardoz"[^>]*data-action="find-add-new"`), body, tab)
	}
	_, body = findGet(t, findServer(t), "/library/find?q=")
	require.Empty(t, strings.TrimSpace(body))

	_, body = findGet(t, findServer(t), "/activity/downloads")
	requireTag(t, body, `data-find-input`, `hx-get="/library/find"`)
}

func TestLibraryFindRendersNothingForABlankQuery(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/movies/find?q=+")
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, strings.TrimSpace(body), "the dropdown closes on an empty box")
}

func TestLibraryFindRefusesAnUnknownTab(t *testing.T) {
	code, _ := findGet(t, findServer(t), "/library/podcasts/find?q=blade")
	require.Equal(t, http.StatusNotFound, code)
}

func TestEveryLibraryTabHasTheFindBox(t *testing.T) {
	h := findServer(t)
	for _, tab := range projection.Tabs() {
		code, body := findGet(t, h, "/library/"+string(tab))
		require.Equal(t, http.StatusOK, code, tab)
		box := requireTag(t, body, `data-find-input`)
		require.Contains(t, box, `hx-get="/library/`+string(tab)+`/find"`, tab)
		require.Contains(t, box, `name="q"`, tab)
		require.Contains(t, body, `id="library-find-results"`, tab)
	}
}

func TestAddNewTakesAQueryFromTheURL(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/movies/add?q=zardoz")
	require.Equal(t, http.StatusOK, code)
	// the page's own box, not the top bar's search
	box := requireTag(t, pageBody(t, body), `name="q"`, `type="search"`)
	require.Contains(t, box, `value="zardoz"`, "the search box is filled in")
	require.Contains(t, box, "load", "and searches as the page loads")
}

func TestTheFindKeysScriptIsServedAndLoaded(t *testing.T) {
	h := findServer(t)
	code, js := findGet(t, h, "/static/find.js")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, js, "data-find-input", "the script drives the typeahead box")
	_, page := findGet(t, h, "/library/movies")
	require.Regexp(t, regexp.MustCompile(`<script[^>]*src="/static/find\.js\?v=[0-9a-f]+"`), page)
}

// On the Books tab the empty state offers both of the tab's kinds -- an
// author, and a standalone book (2026-11-10 design §9.1) -- and the
// whole-library search offers every tab's.
func TestLibraryFindOffersAStandaloneBookOnTheBooksTab(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/books/find?q=zardoz")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "No monitored authors match")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/books/add?q=zardoz"`)
	requireTag(t, body, `data-add-kind="book"`, `href="/library/books/add?kind=book&amp;q=zardoz"`)
	require.Equal(t, 2, strings.Count(body, `data-action="find-add-new"`))

	_, body = findGet(t, findServer(t), "/library/comics/find?q=zardoz")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/comics/add?q=zardoz"`)
	require.Equal(t, 1, strings.Count(body, `data-action="find-add-new"`), "a comic is the Comics tab's one kind")

	_, body = findGet(t, findServer(t), "/library/find?q=zardoz")
	require.Equal(t, len(projection.Tabs())+1, strings.Count(body, `data-action="find-add-new"`), "every tab's kind, and the standalone book")
}
