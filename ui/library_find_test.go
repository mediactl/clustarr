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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/events"
	eventschema "github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/ui"
)

// The library typeahead (2026-10-01, after Sonarr's and Radarr's header
// search): a box on every tab whose dropdown lists the tab's monitored
// items matching what was typed, each a link to the item's page.

func findLibrary() []client.Object {
	movie := func(name, title string, monitored bool, year int32) client.Object {
		return libMovie("media", name, title, year, func(m *catalogv1.Movie) { m.Spec.Monitored = ptr.To(monitored); withPoster(m, name+"-poster") })
	}
	return []client.Object{
		movie("blade-runner", "Blade Runner", true, 1982),
		movie("blade", "Blade", true, 1998),
		movie("blade-ii", "Blade II", false, 2002),
		libSeries("media", "blade-of-the-immortal", "Blade of the Immortal", 2019, nil),
	}
}

func findServer(t *testing.T) http.Handler {
	t.Helper()
	return ui.NewServer(t.Context(), libraryOpts(t, "media", findLibrary()...)).Handler()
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
	require.Equal(t, []string{"media/blade", "media/blade-ii", "media/blade-runner"}, refs,
		"the exact title first; the find lists what the grid shows, Blade II unmonitored too; Blade of the Immortal is TV")
	require.Contains(t, requireTag(t, body, `data-find-ref="media/blade-ii"`), "data-unmonitored", "an unmonitored result is marked, the theme greys it")
	require.NotContains(t, requireTag(t, body, `data-find-ref="media/blade"`), "data-unmonitored")

	first := requireTag(t, body, `data-find-ref="media/blade"`)
	require.Contains(t, first, `href="/library/media/movie/blade"`, "a result links to the item's page")
	require.Contains(t, body, `src="/art/movie/blade-uid/poster?v=blade-poster"`, "a result shows the poster")
	require.Contains(t, body, "1998", "a result shows the year")
}

func TestLibraryFindSaysWhenNothingMatchesAndOffersAddNew(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/movies/find?q=zardoz")
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, "data-find-ref=")
	require.Contains(t, body, "data-find-empty")
	require.Contains(t, body, "No movies match")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/movies/add?q=zardoz"`)
}

// The top bar's search (2026-10-06) counts what it lists in its input
// group's end addon, swapped in out of band beside the dropdown.
// A misspelled title is listed under a line saying nothing matches, and the
// Add New links stay: the title meant may be one the library lacks.
func TestLibraryFindListsACloseTitleAndStillOffersAddNew(t *testing.T) {
	h := findServer(t)
	for _, path := range []string{"/library/movies/find?q=blaed+runer", "/library/find?q=blaed+runer"} {
		code, body := findGet(t, h, path)
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, body, "Blade Runner", path)
		require.Contains(t, body, "data-find-close", path)
		require.Contains(t, body, `data-action="find-add-new"`, path)
	}
	_, body := findGet(t, h, "/library/movies/find?q=blade+runner")
	require.NotContains(t, body, "data-find-close")
	require.NotContains(t, body, `data-action="find-add-new"`)
}

func TestLibraryFindSetsTheResultCountOutOfBand(t *testing.T) {
	_, body := findGet(t, findServer(t), "/library/movies/find?q=blade")
	count := requireTag(t, body, `id="library-find-count"`, `hx-swap-oob="true"`)
	require.Regexp(t, regexp.MustCompile(`id="library-find-count"[^>]*>\s*3 results`), body)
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
	require.ElementsMatch(t, []string{"media/blade", "media/blade-ii", "media/blade-runner", "media/blade-of-the-immortal"}, refs,
		"the movies and the series; Blade II is unmonitored and listed all the same")
	require.Equal(t, "media/blade", refs[0], "the exact title first")

	_, body = findGet(t, findServer(t), "/library/find?q=zardoz")
	require.Contains(t, body, "No titles match")
	for _, tab := range cards.Tabs() {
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
	for _, tab := range cards.Tabs() {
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
	require.Contains(t, scriptSource(t, "find.js"), "data-find-input", "the script drives the typeahead box")
	_, page := findGet(t, h, "/library/movies")
	requireLoaded(t, page, "find.js")
}

// On the Books tab the empty state offers both of the tab's kinds -- an
// author, and a standalone book (2026-11-10 design §9.1) -- and the
// whole-library search offers every tab's.
func TestLibraryFindOffersAStandaloneBookOnTheBooksTab(t *testing.T) {
	code, body := findGet(t, findServer(t), "/library/books/find?q=zardoz")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, "No authors or books match")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/books/add?q=zardoz"`)
	requireTag(t, body, `data-add-kind="book"`, `href="/library/books/add?kind=book&amp;q=zardoz"`)
	require.Equal(t, 2, strings.Count(body, `data-action="find-add-new"`))

	_, body = findGet(t, findServer(t), "/library/comics/find?q=zardoz")
	requireTag(t, body, `data-action="find-add-new"`, `href="/library/comics/add?q=zardoz"`)
	require.Equal(t, 1, strings.Count(body, `data-action="find-add-new"`), "a comic is the Comics tab's one kind")

	_, body = findGet(t, findServer(t), "/library/find?q=zardoz")
	require.Equal(t, len(cards.Tabs())+1, strings.Count(body, `data-action="find-add-new"`), "every tab's kind, and the standalone book")
}

// describedServer is findServer with an agent that answers a description, or
// none where found is nil. asked is what it was sent.
func describedServer(t *testing.T, asked *eventschema.RecommendSearchRequest, found ...eventschema.RecommendSearchTitle) http.Handler {
	t.Helper()
	buckets := datatest.RecommendBuckets(t)
	if found != nil {
		stop, err := buckets.Search.Serve(events.RPCRecommendSearch, events.QueueGroupRecommend, func(_ context.Context, data []byte) ([]byte, error) {
			if err := json.Unmarshal(data, asked); err != nil {
				return nil, err
			}
			return json.Marshal(eventschema.RecommendSearchResponse{Titles: found})
		})
		require.NoError(t, err)
		t.Cleanup(stop)
	}
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(findLibrary()...).Build()
	return ui.NewServer(t.Context(), ui.Options{
		Namespace: "media", Data: datatest.Serve(t, c, datatest.Options{Namespace: "media", Origin: "ui", Recommend: buckets}),
	}).Handler()
}

// What no title holds may tell of a film: the dropdown asks again, with the
// text as a description, and only then.
func TestLibraryFindAsksForADescriptionOnlyWhenNoTitleHoldsTheText(t *testing.T) {
	h := findServer(t)
	for path, want := range map[string]string{
		"/library/movies/find?q=a+man+hunts+robots": `hx-get="/library/described?q=a+man+hunts+robots&amp;tab=movies"`,
		"/library/find?q=blaed+runer":               `hx-get="/library/described?q=blaed+runer&amp;tab="`,
		"/library/movies/find?q=blade":              "",
		"/library/music/find?q=a+man+hunts+robots":  "",
	} {
		_, body := findGet(t, h, path)
		if want == "" {
			require.NotContains(t, body, "/library/described", path)
			continue
		}
		require.Contains(t, body, want, path)
	}
}

func TestADescriptionListsWhatTheAgentFinds(t *testing.T) {
	var asked eventschema.RecommendSearchRequest
	h := describedServer(t, &asked,
		eventschema.RecommendSearchTitle{Kind: recommend.KindSeries, Name: "blade-of-the-immortal"},
		eventschema.RecommendSearchTitle{Kind: recommend.KindMovie, Name: "blade-runner"},
		eventschema.RecommendSearchTitle{Kind: recommend.KindMovie, Name: "left-the-library"})
	code, body := findGet(t, h, "/library/described?tab=&q=a+man+hunts+robots")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "a man hunts robots", asked.Query)
	require.Contains(t, body, "Matches your description:")
	require.Less(t, strings.Index(body, "Blade of the Immortal"), strings.Index(body, "Blade Runner"), "in the agent's order")
	require.NotContains(t, body, "left-the-library")
	require.Contains(t, body, "2 results")

	_, body = findGet(t, h, "/library/described?tab=&q=blaed+runer")
	require.NotRegexp(t, `Blade Runner\s*<`, body, "the dropdown lists it above, as a close title")
	require.Contains(t, body, "Blade of the Immortal")
	require.Contains(t, body, "2 results", "with the one above")

	_, body = findGet(t, h, "/library/described?tab=movies&q=a+man+hunts+robots")
	require.Equal(t, recommend.KindMovie, asked.Kind)
	require.Contains(t, body, "Blade Runner")
	require.NotContains(t, body, "Blade of the Immortal", "it is on another tab")
}

func TestADescriptionNobodyAnswersIsLeftOut(t *testing.T) {
	code, body := findGet(t, describedServer(t, nil), "/library/described?tab=&q=a+man+hunts+robots")
	require.Equal(t, http.StatusOK, code)
	require.Empty(t, body)
}
