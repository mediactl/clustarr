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
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
)

// libraryTestScheme registers the one API group ui.FixtureScheme would
// register that these tests need: catalog (Movie and LibraryScan/RootFolder
// live there, and actions.New's writer needs the scheme too, since it
// builds real typed objects to Create and Patch).
func libraryTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := ui.FixtureScheme()
	return scheme
}

// TestLibraryPageRendersWithoutACluster proves GET /library survives a
// library that holds nothing, mirroring ui/downloads_test.go's
// TestDownloadsPageRendersWithoutACluster. A ui with no data service at all
// is the stateless ui design's (2026-12-03) deliberate change: the page is
// a query of the service, so without one it answers 503, not an empty page.
func TestLibraryPageRendersWithoutACluster(t *testing.T) {
	srv := ui.NewServer(t.Context(), emptyLibraryOpts(t))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "Nothing in the library yet.")

	bare := ui.NewServer(t.Context(), ui.Options{})
	rec = httptest.NewRecorder()
	bare.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code, "no data service, no library page")
}

// TestLibraryPageRendersItemsWithDataAttributes proves the handler wiring
// end to end: a fixture LibraryItem shows up in the rendered page with the
// data-ref, data-kind, data-monitored, data-phase and data-hasfile
// attributes ruling R8 requires tests to assert against instead of visible
// copy.
func TestLibraryPageRendersItemsWithDataAttributes(t *testing.T) {
	arrival := libMovie("default", "arrival", "Arrival", 0, func(m *catalogv1.Movie) {
		m.Status.Phase = catalogv1.MoviePhaseWanted
	})
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", arrival))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	require.Contains(t, body, `data-ref="default/arrival"`)
	require.Contains(t, body, `data-kind="movie"`)
	require.Contains(t, body, `data-monitored="true"`)
	require.Contains(t, body, `data-phase="Wanted"`)
	require.Contains(t, body, `data-hasfile="false"`)
	require.Contains(t, body, `href="/library/default/movie/arrival"`)
}

// TestLibraryPageShowsAnUnevaluatedCutoffAsAWarning pins the badge colour
// of the CutoffUnevaluated phase (X1 added it to Movie and Episode): an item
// whose quality profile could not be resolved needs the user's attention,
// like CutoffUnmet, so it takes the amber warning badge rather than the
// neutral in-flight sky blue every phase this switch does not name gets.
func TestLibraryPageShowsAnUnevaluatedCutoffAsAWarning(t *testing.T) {
	for _, phase := range []catalogv1.MoviePhase{catalogv1.MoviePhaseCutoffUnevaluated, catalogv1.MoviePhaseCutoffUnmet} {
		arrival := libMovie("default", "arrival", "Arrival", 0, func(m *catalogv1.Movie) {
			m.Status.Phase, m.Status.HasFile = phase, true
		})
		srv := ui.NewServer(t.Context(), libraryOpts(t, "default", arrival))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		// The card's status is a warning: an item on disk below its cutoff.
		requireTag(t, rec.Body.String(), `data-status="cutoff-unmet"`, `data-tone="warn"`)
	}
}

// TestLibraryPageShowsTranscodedAsDone pins the badge colour of the
// Transcoded phase (gap fix T1): a transcoded file is final, as settled as
// Imported, so it takes the same emerald "done" badge rather than the
// in-flight sky blue every phase the switch does not name gets.
func TestLibraryPageShowsTranscodedAsDone(t *testing.T) {
	for _, phase := range []catalogv1.MoviePhase{catalogv1.MoviePhaseTranscoded, catalogv1.MoviePhaseImported} {
		arrival := libMovie("default", "arrival", "Arrival", 0, func(m *catalogv1.Movie) {
			m.Status.Phase, m.Status.HasFile = phase, true
		})
		srv := ui.NewServer(t.Context(), libraryOpts(t, "default", arrival))
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), `data-phase="`+string(phase)+`"`)
		// The card's status is done: an item on disk at its cutoff.
		requireTag(t, rec.Body.String(), `data-status="downloaded"`, `data-tone="ok"`)
	}
}

// TestLibraryPageRescanIsEnabledOnlyForATabWithARootFolder proves
// listRootFolders' wiring and the single Rescan button (2026-09-24): with a
// movie RootFolder seeded into a fake, scheme-matched Reader, the Movies
// page's Rescan is live and the TV page's, which has no RootFolder of its
// kinds, is disabled.
func TestLibraryPageRescanIsEnabledOnlyForATabWithARootFolder(t *testing.T) {
	scheme := libraryTestScheme(t)
	rf := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: "default"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies", Kind: catalogv1.RootFolderKindMovie},
	}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rf).Build()
	srv := ui.NewServer(t.Context(), withData(t, ui.Options{Namespace: "default"}, reader, "default"))

	get := func(path string) string {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
		return rec.Body.String()
	}
	movies := tagWith(t, get("/library/movies"), `data-action="rescan"`)
	require.NotRegexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), movies, "a movie RootFolder exists")
	tv := tagWith(t, get("/library/tv"), `data-action="rescan"`)
	require.Regexp(t, regexp.MustCompile(`\sdisabled(\s|>)`), tv, "no RootFolder holds series")
}

// TestLibraryDetailPageRendersActionsAndAttributes proves GET
// /library/{namespace}/{kind}/{name} finds the item in the current library
// listing and renders its own monitor/unmonitor and search-now forms
// (§A3.2's per-item actions -- rescan is RootFolder-scoped, so it does not
// appear here).
func TestLibraryDetailPageRendersActionsAndAttributes(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", libMovie("default", "arrival", "Arrival", 0, func(m *catalogv1.Movie) {
		m.Spec.Monitored = ptr.To(true)
		m.Status.Phase = catalogv1.MoviePhaseWanted
	})))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/default/movie/arrival", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	body := rec.Body.String()
	require.Contains(t, body, `data-ref="default/arrival"`)
	require.Contains(t, body, `data-monitored="true"`)
	require.Contains(t, body, `action="/library/default/movie/arrival/monitor"`)
	require.Contains(t, body, `action="/library/default/movie/arrival/search"`)
	require.Contains(t, body, `data-action="set-monitored"`)
	require.Contains(t, body, `data-action="search-now"`)
	require.Contains(t, body, "Unmonitor", "a monitored item's toggle button offers to unmonitor it")
}

// TestLibraryDetailPageNotFoundForAnUnknownItem proves a namespace/kind/name
// with no match in the current library 404s rather than panics
// or renders an empty page as if it were a real item.
func TestLibraryDetailPageNotFoundForAnUnknownItem(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/default/movie/nope", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestSetMonitoredActionWithNoWriterRendersVisibleError is this task's own
// instruction, verified directly: a ui process with no cluster configured
// has a nil Options.Actions (cmd/clustarr wires it only when a kubeconfig
// resolves, since Task G3-5), and must still answer with a visible,
// machine-checkable error rather than silently doing nothing or panicking.
func TestSetMonitoredActionWithNoWriterRendersVisibleError(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	form := url.Values{"monitored": {"false"}}
	req := httptest.NewRequest(http.MethodPost, "/library/default/movie/arrival/monitor", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-error="no-writer"`)
	require.Contains(t, rec.Body.String(), "Action failed")
}

// TestSearchNowActionWithNoWriterRendersVisibleError is
// TestSetMonitoredActionWithNoWriterRendersVisibleError's "search now"
// counterpart.
func TestSearchNowActionWithNoWriterRendersVisibleError(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/library/default/movie/arrival/search", nil)
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-error="no-writer"`)
}

// TestRescanActionWithNoWriterRendersVisibleError is
// TestSetMonitoredActionWithNoWriterRendersVisibleError's "rescan"
// counterpart.
func TestRescanActionWithNoWriterRendersVisibleError(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	form := url.Values{"namespace": {"default"}, "rootFolder": {"movies"}}
	req := httptest.NewRequest(http.MethodPost, "/library/rescan", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-error="no-writer"`)
}

// TestSetMonitoredActionSucceedsAndRedirects proves the success path end to
// end against a real (fake) writer: the Movie's spec.monitored is patched,
// and the handler redirects (303) to the form's "return" field.
func TestSetMonitoredActionSucceedsAndRedirects(t *testing.T) {
	scheme := libraryTestScheme(t)
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "arrival", Namespace: "default"},
		Spec:       catalogv1.MovieSpec{Monitored: boolPtr(true), QualityProfileRef: "hd", RootFolderRef: "movies", TmdbID: 1},
	}
	writer := fake.NewClientBuilder().WithScheme(scheme).WithObjects(movie).Build()

	srv := ui.NewServer(t.Context(), ui.Options{Actions: acts(t, writer, "default"), Data: dataOf(t, writer, "default")})
	rec := httptest.NewRecorder()
	form := url.Values{"monitored": {"false"}, "return": {"/library/default/movie/arrival"}}
	req := httptest.NewRequest(http.MethodPost, "/library/default/movie/arrival/monitor", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library/default/movie/arrival", rec.Header().Get("Location"))

	var got catalogv1.Movie
	require.NoError(t, writer.Get(t.Context(), types.NamespacedName{Namespace: "default", Name: "arrival"}, &got))
	require.NotNil(t, got.Spec.Monitored)
	require.False(t, *got.Spec.Monitored)
}

// TestRescanActionSucceedsAndRedirects proves the "rescan" action creates a
// LibraryScan of the named RootFolder and redirects to /library by default
// when the form supplies no "return" field; a root folder that is not
// there is not found, and no scan is made of it.
func TestRescanActionSucceedsAndRedirects(t *testing.T) {
	scheme := libraryTestScheme(t)
	writer := fake.NewClientBuilder().WithScheme(scheme).WithObjects(&catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: "default"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies", Kind: catalogv1.RootFolderKindMovie},
	}).Build()

	srv := ui.NewServer(t.Context(), ui.Options{Actions: acts(t, writer, "default"), Data: dataOf(t, writer, "default")})
	rec := httptest.NewRecorder()
	form := url.Values{"namespace": {"default"}, "rootFolder": {"movies"}}
	req := httptest.NewRequest(http.MethodPost, "/library/rescan", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library", rec.Header().Get("Location"))

	var scans catalogv1.LibraryScanList
	require.NoError(t, writer.List(t.Context(), &scans))
	require.Len(t, scans.Items, 1)
	require.Equal(t, "movies", scans.Items[0].Spec.RootFolderRef)

	rec = httptest.NewRecorder()
	form = url.Values{"namespace": {"default"}, "rootFolder": {"nothing"}}
	req = httptest.NewRequest(http.MethodPost, "/library/rescan", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.NoError(t, writer.List(t.Context(), &scans))
	require.Len(t, scans.Items, 1)
}

// TestRescanActionScansEveryRootFolderOfTheTab: the page's single Rescan
// posts the tab, and the handler creates one LibraryScan per RootFolder of
// that tab's kinds -- rescan stays RootFolder-scoped (§A3.2) -- and none
// for another tab's folders; a tab with no RootFolder is refused with a
// visible error and creates nothing.
func TestRescanActionScansEveryRootFolderOfTheTab(t *testing.T) {
	scheme := libraryTestScheme(t)
	folder := func(name string, kind catalogv1.RootFolderKind) *catalogv1.RootFolder {
		return &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       catalogv1.RootFolderSpec{Path: "/data/media/" + name, Kind: kind},
		}
	}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		folder("movies", catalogv1.RootFolderKindMovie), folder("movies-4k", catalogv1.RootFolderKindMovie), folder("tv", catalogv1.RootFolderKindSeries)).Build()
	// The data service scans the root folders it holds itself: the ones
	// the page listed.
	writer := reader
	srv := ui.NewServer(t.Context(), ui.Options{Actions: acts(t, writer, "default"), Data: dataOf(t, writer, "default")})

	post := func(form url.Values) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/library/rescan", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	rec := post(url.Values{"tab": {"movies"}, "return": {"/library/movies"}})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	require.Equal(t, "/library/movies", rec.Header().Get("Location"))
	var scans catalogv1.LibraryScanList
	require.NoError(t, writer.List(t.Context(), &scans))
	refs := make([]string, 0, len(scans.Items))
	for _, s := range scans.Items {
		refs = append(refs, s.Spec.RootFolderRef)
	}
	require.ElementsMatch(t, []string{"movies", "movies-4k"}, refs, "every movie RootFolder, no series one")

	rec = post(url.Values{"tab": {"music"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-error`)
	require.NoError(t, writer.List(t.Context(), &scans))
	require.Len(t, scans.Items, 2, "a tab with no RootFolder creates nothing")
}

// TestLibraryNavLinksOnEveryPage covers the same nav-consistency bullet
// ui/downloads_test.go's TestDownloadsNavLinkIsOnEveryPage does, extended to
// the two pages this task adds.
func TestLibraryNavLinksOnEveryPage(t *testing.T) {
	srv := ui.NewServer(t.Context(), emptyLibraryOpts(t))

	for _, path := range []string{"/activity/downloads", "/activity/transcodes", "/library/movies", "/unmatched"} {
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Contains(t, rec.Body.String(), `href="/library"`, "page %s is missing the Library nav link", path)
		require.Contains(t, rec.Body.String(), `href="/unmatched"`, "page %s is missing the Unmatched nav link", path)
	}
}

// TestLibraryEventsStreamReflectsAStatusChangeBetweenTicks: the stream asks
// the data service for the tab's manifest and sends a frame whenever it
// changed, at Options.LibraryRecheck when no watch said so. Changing the
// movie in the store between two frames moves its fingerprint in the next
// one, which is what the service answers for it, not a hash the test
// makes.
func TestLibraryEventsStreamReflectsAStatusChangeBetweenTicks(t *testing.T) {
	arrival := libMovie("default", "arrival", "Arrival", 0, func(m *catalogv1.Movie) {
		m.Status.Phase = catalogv1.MoviePhaseWanted
	})
	c := libraryClient(t, arrival)
	opts := withData(t, ui.Options{Namespace: "default", LibraryRecheck: 50 * time.Millisecond}, c, "default")
	wanted := libraryManifestOf(t, opts, "movies")["arrival"]
	require.NotEmpty(t, wanted)
	srv := ui.NewServer(t.Context(), opts)

	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+"/events/library/movies", nil)
	require.NoError(t, err)
	resp, err := httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// Each frame is a manifest (2026-11-10): the card's fingerprint moves
	// with its status, and ui/static/library.js fetches it anew.
	reader := bufio.NewReader(resp.Body)
	fp := regexp.MustCompile(`(?m)^data: card-movie-default-arrival (\S+)$`)
	first := fp.FindStringSubmatch(readSSEEvent(t, reader))
	require.Len(t, first, 2)
	require.Equal(t, wanted, first[1])

	var stored catalogv1.Movie
	require.NoError(t, c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "arrival"}, &stored))
	stored.Status.Phase, stored.Status.HasFile = catalogv1.MoviePhaseImported, true
	require.NoError(t, c.Update(ctx, &stored))
	imported := libraryManifestOf(t, opts, "movies")["arrival"]
	require.NotEqual(t, wanted, imported, "the service moves the card's fingerprint with its status")

	second := fp.FindStringSubmatch(readSSEEvent(t, reader))
	require.Len(t, second, 2)
	require.Equal(t, imported, second[1])
	require.NotEqual(t, first[1], second[1], "the second frame must reflect the status change, not repeat the first frame's card")
}

func boolPtr(b bool) *bool { return &b }

// The library is one tab per media type (spec 2026-09-23-library-page-design):
// /library is the Library root (2026-11-28, the Liquid Glass redesign), a
// grouped list of every library with its count, and a tab that is not one
// of them is not found rather than an empty grid.
func TestLibraryRedirectsToTheMoviesTabAndRefusesOtherTabs(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", letteredMovies("default", 3)...))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	body = body[strings.Index(body, `data-shell-page`):]
	for _, tab := range cards.Tabs() {
		requireTag(t, body, `href="/library/`+string(tab)+`"`, `data-root-row=`)
	}
	movies := body[strings.Index(body, `data-root-row="Movies"`):]
	require.Regexp(t, regexp.MustCompile(`^[^§]*?>3</span>`), movies[:strings.Index(movies, "</a>")], "Movies counts its three")
	for _, href := range []string{"/library/collections", "/library/hubs", "/unmatched", "/import-lists", "/settings"} {
		requireTag(t, body, `href="`+href+`"`, `data-root-row=`)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/series", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// tabFixtures are a movie and a series as their controllers leave them:
// the movie on disk with its poster, the series unmonitored with none.
func tabFixtures() (movie *catalogv1.Movie, series *catalogv1.Series, poster string) {
	movie = libMovie("default", "arrival", "Arrival", 2016, func(m *catalogv1.Movie) {
		m.Spec.QualityProfileRef = "hd-bluray-web"
		m.Status.Phase, m.Status.HasFile = catalogv1.MoviePhaseImported, true
		withPoster(m, "arrival-digest")
	})
	series = libSeries("default", "andor", "Andor", 2022, func(s *catalogv1.Series) {
		s.Spec.QualityProfileRef, s.Spec.Monitored = "web-1080p", ptr.To(false)
	})
	return movie, series, cards.ArtPath(string(mediakind.Movie), "arrival-uid", cards.ImagePoster, "arrival-digest")
}

// A tab renders only its own kind's cards, each with the poster at its
// cards.ArtPath (this ui's own /art route, same-origin, lazily,
// ADR-0011), the year, the monitored badge and the quality profile; a card
// with no poster yet renders a placeholder, never a broken image. The tab
// strip links every tab and marks the current one.
func TestLibraryTabRendersItsOwnCardsWithArtYearAndProfile(t *testing.T) {
	movie, series, poster := tabFixtures()
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", movie, series))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/tv", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, `data-ref="default/andor"`)
	require.NotContains(t, body, `data-ref="default/arrival"`, "a movie is not on the TV tab")
	require.Contains(t, body, `data-tab="tv"`)
	require.Contains(t, body, `data-profile="web-1080p"`)
	require.Contains(t, body, `data-year="2022"`)
	require.Contains(t, body, `data-monitored="false"`)
	require.Contains(t, body, `data-poster="none"`, "no poster yet renders a placeholder")
	inset := strings.Index(body, `data-slot="sidebar-inset"`)
	require.Greater(t, inset, 0)
	require.NotContains(t, body[inset:], `<img`, "no poster means no image tag in the page body (the sidebar's brand mark is outside it)")
	require.Contains(t, body, `sse-connect="/events/library/tv"`, "the stream carries the page's view, here the default")
	_, strip, ok := strings.Cut(body, `data-section-strip`)
	require.True(t, ok, "the library tab carries the section strip")
	for _, tab := range cards.Tabs() {
		requireTag(t, strip, fmt.Sprintf(`href="/library/%s"`, tab), `data-slot="tabs-trigger"`)
	}

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body = rec.Body.String()
	require.Contains(t, body, `data-ref="default/arrival"`)
	require.NotContains(t, body, `data-ref="default/andor"`)
	require.Contains(t, body, `src="`+poster+`"`)
	require.Contains(t, body, `loading="lazy"`)
	require.NotContains(t, body, `referrerpolicy`, "same-origin art has no provider referrer to withhold (ADR-0011)")
	require.Contains(t, body, `data-profile="hd-bluray-web"`)
}

// A tab's stream carries only that tab's rows, so a movie landing does not
// redraw the TV grid; a stream for a tab that does not exist is not found.
func TestLibraryTabStreamCarriesOnlyItsRows(t *testing.T) {
	movie, series, _ := tabFixtures()
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", movie, series))
	httpSrv := httptest.NewServer(srv.Handler())
	defer httpSrv.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, httpSrv.URL+"/events/library/tv", nil)
	require.NoError(t, err)
	resp, err := httpSrv.Client().Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	first := readSSEEvent(t, bufio.NewReader(resp.Body))
	require.Contains(t, first, "data: card-series-default-andor ")
	require.NotContains(t, first, "card-movie-default-arrival")

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/events/library/nope", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestMonitoringAnUnmonitoredSeriesMonitorsItsSeasons: the monitor toggle on
// an unmonitored series monitors every season but the specials (owner,
// 2026-10-27); on a series already monitored it changes no season, so the
// owner's own season flags stand.
func TestMonitoringAnUnmonitoredSeriesMonitorsItsSeasons(t *testing.T) {
	scheme := libraryTestScheme(t)
	off := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "bb", Namespace: "default"},
		Spec:       catalogv1.SeriesSpec{Monitored: boolPtr(false), QualityProfileRef: "hd", RootFolderRef: "tv", TvdbID: 81189},
		Status:     catalogv1.SeriesStatus{Seasons: []catalogv1.SeasonStatus{{Number: 0}, {Number: 1}, {Number: 2}}},
	}
	on := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "gt", Namespace: "default"},
		Spec: catalogv1.SeriesSpec{
			Monitored: boolPtr(true), QualityProfileRef: "hd", RootFolderRef: "tv", TvdbID: 1,
			Seasons: []catalogv1.SeasonSpec{{Number: 1, Monitored: boolPtr(false)}},
		},
		Status: catalogv1.SeriesStatus{Seasons: []catalogv1.SeasonStatus{{Number: 1}, {Number: 2}}},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(off, on).Build()
	srv := ui.NewServer(t.Context(), ui.Options{Actions: acts(t, c, "default"), Data: dataOf(t, c, "default")})
	monitor := func(name string) {
		rec := httptest.NewRecorder()
		form := url.Values{"monitored": {"true"}, "return": {"/library/default/series/" + name}}
		req := httptest.NewRequest(http.MethodPost, "/library/default/series/"+name+"/monitor", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	}

	monitor("bb")
	var got catalogv1.Series
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "default", Name: "bb"}, &got))
	require.True(t, *got.Spec.Monitored)
	require.Equal(t, []catalogv1.SeasonSpec{{Number: 1, Monitored: boolPtr(true)}, {Number: 2, Monitored: boolPtr(true)}}, got.Spec.Seasons)

	monitor("gt")
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "default", Name: "gt"}, &got))
	require.Equal(t, []catalogv1.SeasonSpec{{Number: 1, Monitored: boolPtr(false)}}, got.Spec.Seasons, "an already monitored series keeps its seasons")
}

// The Delete alert speaks of one folder for a card (or a selection of one)
// and of their folders for more (R4-grids-other-5): its sentence and the
// files box's note carry both forms, which library.js writes at every open.
func TestTheDeleteAlertSpeaksOfOneForACard(t *testing.T) {
	srv := ui.NewServer(t.Context(), emptyLibraryOpts(t))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library/movies", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `data-singular="Its folder stays on disk unless you delete it too."`, `data-delete-copy`, `data-plural="Their folders stay on disk unless you delete them too."`)
	requireTag(t, body, `data-singular="This permanently deletes its folder and cannot be undone."`, `data-delete-copy`, `data-plural="This permanently deletes every selected folder and cannot be undone."`)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/static/library.js", nil))
	js := rec.Body.String()
	require.Contains(t, js, `var oneCopy = !!text || selected.size === 1;`)
	require.Contains(t, js, `shownAll("[data-delete-copy]")`)
	require.Contains(t, js, `el.getAttribute(oneCopy ? "data-singular" : "data-plural")`)
}

// cssSelectors are input.css's style rules' selectors, comments dropped,
// each list split at its top-level commas (an at-rule's prelude is none).
func cssSelectors(t *testing.T, css string) []string {
	t.Helper()
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	var out []string
	start := 0
	for i := range len(css) {
		switch css[i] {
		case '}', ';':
			start = i + 1
		case '{':
			pre := strings.TrimSpace(css[start:i])
			start = i + 1
			if pre == "" || strings.HasPrefix(pre, "@") {
				continue
			}
			depth := 0
			last := 0
			for j := range len(pre) {
				switch pre[j] {
				case '(', '[':
					depth++
				case ')', ']':
					depth--
				case ',':
					if depth == 0 {
						out = append(out, strings.TrimSpace(pre[last:j]))
						last = j + 1
					}
				}
			}
			out = append(out, strings.TrimSpace(pre[last:]))
		}
	}
	return out
}

// cssSubject is a selector's last compound: what its rule styles.
func cssSubject(sel string) string {
	depth := 0
	last := 0
	for j := range len(sel) {
		switch sel[j] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ' ', '>', '+', '~':
			if depth == 0 {
				last = j + 1
			}
		}
	}
	return strings.TrimSpace(sel[last:])
}

// Select restyles only the bars (2026-12-14, R6-carried-review-f4f-3; style
// guide §4.6): html[data-with-bulk-bar] and html[data-with-selection-bar]
// come and go at every Select, and any change to <html>'s own computed
// style -- a custom property no rule reads, a non-inherited property --
// restyles the whole document and re-attaches every content-visibility
// card (4,386 elements on desktop Movies, 548 with the root rules gone).
// So no rule whose subject is html or :root is keyed on either fact; the
// bars lift their readers (the toast viewport, the A-Z scrub) instead, and
// html's scroll-padding is a constant that clears the highest foot bar.
// The toast lift's compound names the viewport's own attribute first:
// Chrome invalidates by a compound's first attribute, and [data-slot]
// first restyled all 4,182 elements that carry one at each toggle.
func TestSelectNeverRestylesTheRoot(t *testing.T) {
	raw, err := os.ReadFile("static/input.css")
	require.NoError(t, err)
	css := string(raw)
	sels := cssSelectors(t, css)
	require.Greater(t, len(sels), 1000, "the parser reads the sheet")
	for _, sel := range sels {
		if !strings.Contains(sel, "data-with-bulk-bar") && !strings.Contains(sel, "data-with-selection-bar") {
			continue
		}
		subj := cssSubject(sel)
		require.False(t, strings.HasPrefix(subj, "html") || strings.HasPrefix(subj, ":root") || strings.HasPrefix(subj, ":is(html"),
			"%q sets something on the root at a Select: lift the bar's readers instead", sel)
		if strings.Contains(subj, "toast-viewport") {
			require.True(t, strings.HasPrefix(subj, "[data-templ-limit]"), "%q: the viewport's own attribute first, or a Select restyles every [data-slot]", sel)
		}
	}
	require.Contains(t, css, "scroll-padding-bottom: calc(max(var(--foot-clear), calc(var(--bulk-bar-bottom) + var(--bulk-bar-h))) + 8px);")
	require.Contains(t, css, "--bulk-bar-bottom: var(--bottom-bar-bottom);", "one token: the bulk bar stands where the bottom bar does on a phone")
	require.Contains(t, css, "@media (width >= 64rem) {\n  html[data-with-bottom-bar] {\n    --foot-clear: 0px;\n  }\n}")
}

// A slice costs a slice (2026-12-14, R6-grids-video-2): the fill appends
// its cards and puts the pending rows' spacer back after them, never an
// insertion before it -- with any `~` rule in the sheets an insertion that
// has a node after it restyled the whole grid (3,780 elements at 1,296
// cards, 12 for an append) -- and jump.js places its bar when the grid is
// whole or the page scrolls, never at every slice. The counts are proved in
// a browser (rounds/r6/fix-R6-content-B2: fill.js, probe.js).
func TestLibraryFillAppendsEachSlice(t *testing.T) {
	srv := ui.NewServer(t.Context(), emptyLibraryOpts(t))
	lib := staticScript(t, srv.Handler(), "library.js")
	slice := jsFunction(t, lib, "placeSlice")
	require.NotContains(t, slice, "insertBefore", "a slice is appended")
	require.Contains(t, slice, "g.appendChild(frag);\n      if (sp) g.appendChild(sp);", "the spacer stays the grid's last child")
	jump := staticScript(t, srv.Handler(), "jump.js")
	placed := from(t, jump, "document.addEventListener('clustarr:cards-placed'")
	placed = placed[:strings.Index(placed, "\n  });")]
	require.Contains(t, placed, "if (done) schedule();", "the bar is placed once the grid is whole")
	require.NotContains(t, strings.ReplaceAll(placed, "if (done) schedule();", ""), "schedule()", "never at every slice")

	// A Sort or a Filter shows the new order from its first card, and a
	// poster size closes Options (R6-carried-content-B3-copies); the place
	// a size change holds outlasts the menu and its scroll lock
	// (R6-carried-grids-video-1).
	require.Contains(t, lib, "window.scrollTo({ top: 0, left: 0, behavior: \"instant\" });")
	size := from(t, lib, `var group = e.target.closest && e.target.closest("[data-poster-sizes]");`)
	require.Contains(t, size[:900], `new KeyboardEvent("keydown", { key: "Escape"`, "a poster size closes its menu")
	watch := jsFunction(t, lib, "watchPlace")
	require.Contains(t, watch, "placeStill >= PLACE_STILL && placeLaidOut && !menuHolds()")
	require.Contains(t, watch, "performance.now() - placeSince >= PLACE_CAP")
	require.Contains(t, lib, "var PLACE_CAP = 2000;")
	require.Contains(t, lib, `if (e.target && e.target.closest && e.target.closest('[role="menu"]')) return;`, "a menu's arrows are not a scroll")
}
