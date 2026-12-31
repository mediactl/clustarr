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
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/actions"
)

// episodeFixture is a series with season 1's episodes in every state the
// status cell distinguishes -- on disk below the cutoff, downloading,
// missing, unmonitored, not aired, no air date -- one episode's file, and
// two Searches: one answered with ranked results and a grab already
// reported, one still running. The fake client is the reader and the
// writer.
func episodeFixture(t *testing.T) (*ui.Server, client.Client) {
	t.Helper()
	aired := metav1.NewTime(time.Date(2022, time.September, 21, 0, 0, 0, 0, time.UTC))
	future := metav1.NewTime(time.Now().AddDate(1, 0, 0))
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 393189, QualityProfileRef: "web-1080p", RootFolderRef: "tv"},
		Status: catalogv1.SeriesStatus{
			Path:    "/data/tv/Andor (2022)",
			Seasons: []catalogv1.SeasonStatus{{Number: 1, Monitored: true, EpisodeCount: 6, EpisodeFileCount: 1, SizeBytes: 3 << 30}},
			Metadata: &catalogv1.SeriesMetadata{
				Title: "Andor", Year: 2022, Network: "Disney+", Certification: "TV-14", OriginalLanguage: "en", Genres: []string{"Drama", "Science Fiction"},
				Overview: "The series' overview.", RuntimeMinutes: 45,
			},
		},
	}
	episode := func(number int32, title string, status catalogv1.EpisodeStatus) *catalogv1.Episode {
		status.Title = title
		return &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("andor-s01e%02d", number), Namespace: "default"},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "andor", SeasonNumber: 1, EpisodeNumber: number, Monitored: new(true)},
			Status:     status,
		}
	}
	unmonitored := episode(4, "Aldhani", catalogv1.EpisodeStatus{AirDate: &aired, Phase: catalogv1.EpisodePhaseUnmonitored})
	unmonitored.Spec.Monitored = new(false)
	file := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "andor-s01e01-file", Namespace: "default"},
		Spec: catalogv1.MediaFileSpec{
			Path: "/data/tv/Andor (2022)/Season 01/Andor - S01E01 - Kassa.mkv", SizeBytes: 2 << 30,
			Quality: commonv1.Quality{Name: "WEBDL-1080p"}, FormatScore: 25, MatchedFormats: []string{"AMZN"},
		},
	}
	answered := &catalogv1.Search{
		ObjectMeta: metav1.ObjectMeta{Name: "andor-s01e02-abc12", Namespace: "default"},
		Spec: catalogv1.SearchSpec{
			MediaRef: &commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "andor-s01e02"},
			Grab:     []string{"guid-grabbed"},
		},
		Status: catalogv1.SearchStatus{
			Phase: catalogv1.SearchPhaseCompleted,
			IndexerOutcomes: []catalogv1.IndexerOutcome{
				{Name: "nzbgeek", State: catalogv1.IndexerOutcomeOK, Count: 3},
				{Name: "tracker", State: catalogv1.IndexerOutcomeTimeout},
			},
			Results: []commonv1.ReleaseDecision{
				release("guid-rejected", 3, "Andor.S01E02.720p.HDTV-LOL", commonv1.Rejection{Reason: "Quality: HDTV-720p is not wanted in profile", Type: commonv1.RejectionPermanent}),
				release("guid-best", 1, "Andor.S01E02.1080p.AMZN.WEB-DL-NTb"),
				release("guid-grabbed", 2, "Andor.S01E02.1080p.WEB.h264-GRP"),
				release("guid-queued", 4, "Andor.S01E02.2160p.WEB-DL-FLUX", commonv1.Rejection{Reason: "Queue: an equal release is already queued", Type: commonv1.RejectionTemporary}),
			},
			Grabbed: []catalogv1.GrabResult{{GUID: "guid-grabbed", DownloadRef: "andor-s01e02-dl"}},
		},
	}
	running := &catalogv1.Search{
		ObjectMeta: metav1.ObjectMeta{Name: "andor-s01e03-def34", Namespace: "default"},
		Spec:       catalogv1.SearchSpec{MediaRef: &commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "andor-s01e03"}},
		Status:     catalogv1.SearchStatus{Phase: catalogv1.SearchPhaseRunning},
	}
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(series, file, answered, running,
		episode(1, "Kassa", catalogv1.EpisodeStatus{
			AirDate: &aired, HasFile: true, FileRef: new("andor-s01e01-file"),
			FileQuality: &commonv1.Quality{Name: "WEBDL-1080p"}, Phase: catalogv1.EpisodePhaseCutoffUnmet, CutoffReason: "MissingAudio",
			Overview: "Cassian Andor searches for his sister.", RuntimeMinutes: 39,
			TvdbID: 8911531, AbsoluteNumber: new(int32(1)),
			Images: []catalogv1.Image{{Type: catalogv1.ImageTypeScreenshot, URL: "https://artworks.thetvdb.com/banners/episodes/393189/8911531.jpg"}},
		}),
		episode(2, "That Would Be Me", catalogv1.EpisodeStatus{AirDate: &aired, Phase: catalogv1.EpisodePhaseDownloading, ActiveDownloadRef: new("dl"), FinaleType: "midseason"}),
		episode(3, "Reckoning", catalogv1.EpisodeStatus{AirDate: &aired, Phase: catalogv1.EpisodePhaseWanted}),
		unmonitored,
		episode(5, "The Axe Forgets", catalogv1.EpisodeStatus{AirDate: &future, Phase: catalogv1.EpisodePhaseUnaired}),
		episode(6, "", catalogv1.EpisodeStatus{}),
	).WithIndex(&catalogv1.Episode{}, ui.EpisodeSeriesRefField, ui.IndexEpisodeBySeriesRef).Build()
	srv := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, "default"), Data: dataOf(t, c, "default"),
	})
	return srv, c
}

func release(guid string, rank int32, title string, rejections ...commonv1.Rejection) commonv1.ReleaseDecision {
	published := metav1.NewTime(time.Now().Add(-50 * time.Hour))
	return commonv1.ReleaseDecision{
		ReleaseInfo: commonv1.ReleaseInfo{
			GUID: guid, Title: title, IndexerName: "nzbgeek", Protocol: commonv1.ProtocolUsenet,
			SizeBytes: 1 << 30, PublishedAt: &published, Quality: commonv1.Quality{Name: "WEBDL-1080p"},
			Languages: []string{"en"}, FormatScore: 25,
		},
		Approved: len(rejections) == 0, Rejections: rejections, Rank: rank,
	}
}

func getPath(t *testing.T, srv *ui.Server, path string, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if htmx {
		req.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// TestABoostedLinkGetsThePage (owner, 2026-12-08: hx-boost for the whole
// ui): a URL that answers htmx a fragment and a navigation the page answers
// a boosted link the page, whose #page-body ui/assets/js/boost.js swaps in --
// the fragment alone would leave the page body empty.
func TestABoostedLinkGetsThePage(t *testing.T) {
	srv, _ := episodeFixture(t)
	const path = "/library/default/series/andor/seasons/1"

	fragment := getPath(t, srv, path, true)
	require.Equal(t, http.StatusOK, fragment.Code)
	require.NotContains(t, fragment.Body.String(), `id="page-body"`, "htmx's own request gets the rows")

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Boosted", "true")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `id="page-body"`, "a boosted link gets the page")
	require.Contains(t, rec.Body.String(), `data-episode="1"`)
}

// Each row is Sonarr's: the status cell says, in Sonarr's order, what the
// episode is waiting on, and every row has the automatic and interactive
// searches and a title that opens the episode's page.
func TestEpisodeRowsAreSonarrs(t *testing.T) {
	srv, _ := episodeFixture(t)
	rec := getPath(t, srv, "/library/default/series/andor/seasons/1", true)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	for number, status := range map[string]string{
		"1": "file", "2": "downloading", "3": "missing", "4": "unmonitored", "5": "unaired", "6": "tba",
	} {
		requireTag(t, body, `data-episode="`+number+`"`, `data-status="`+status+`"`)
	}
	require.Regexp(t, `class="[^"]*bg-amber-500/20[^"]*"[^>]*title="Quality cutoff has not been met"[^>]*>WEBDL-1080p<`, body,
		"a file below the cutoff is an amber quality badge")
	require.Contains(t, body, `data-finale="midseason"`)
	require.Contains(t, body, ">Midseason Finale<")
	require.Contains(t, body, `<time datetime="2022-09-21" title="2022-09-21">Sep 21, 2022</time>`)
	require.Contains(t, body, `hx-post="/library/default/episode/andor-s01e03/search" hx-target="#action-status"`)
	require.Contains(t, body, `hx-post="/library/default/episode/andor-s01e03/search/interactive" hx-target="#episode-modal"`)
	require.Regexp(t, `href="/library/default/episode/andor-s01e03"\s+preload="mouseover"[^>]*data-episode-title`, body,
		"the title is the episode's page, preloaded as a library card is")
	require.NotContains(t, body, `hx-get="/library/default/episode/andor-s01e03/details"`, "no longer the modal")
	require.Contains(t, body, `name="return" value="/library/default/series/andor/seasons/1"`)
	require.Regexp(t, `data-episode-title[^>]*>\s*TBA`, body, "an untitled episode reads TBA")

	page := getPath(t, srv, "/library/default/series/andor", false).Body.String()
	require.Contains(t, page, `id="episode-modal"`)
	require.Contains(t, page, `id="action-status"`)
	// The season's count is of the episodes it tracks (owner, 2026-11-28:
	// only monitored releases; Sonarr's season episodeCount): on disk, in
	// flight, or monitored, aired and missing -- not the unmonitored, the
	// unaired or the undated.
	requireTag(t, page, `data-season-count="1 / 3"`, `data-tone="missing"`)
	require.Contains(t, page, "3.00 GiB")
}

// An episode's automatic search answers the page's #action-status in
// place, as a card's does.
func TestEpisodeAutomaticSearchAnswersInPlace(t *testing.T) {
	srv, c := episodeFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/library/default/episode/andor-s01e03/search", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "action-status")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-status="ok"`)

	var list catalogv1.SearchList
	require.NoError(t, c.List(t.Context(), &list, client.InNamespace("default")))
	var got []catalogv1.Search
	for _, s := range list.Items {
		if s.Spec.MediaRef.Name == "andor-s01e03" && s.Spec.GrabBest {
			got = append(got, s)
		}
	}
	require.Len(t, got, 1, "one automatic search, grabbing its best")
}

// The details route answers htmx with Sonarr's details modal -- the
// heading, the overview and the file, Details open -- and anyone else with
// the episode's page.
func TestEpisodeDetailsServesTheModalToHTMXAndAPageOtherwise(t *testing.T) {
	srv, _ := episodeFixture(t)
	rec := getPath(t, srv, "/library/default/episode/andor-s01e01/details", true)
	require.Equal(t, http.StatusOK, rec.Code)
	modal := rec.Body.String()
	require.NotContains(t, modal, "<html")
	require.Contains(t, modal, `data-episode-modal="andor-s01e01"`)
	require.Contains(t, modal, ">Kassa<", "the sheet's title is the episode")
	require.Contains(t, modal, "Andor · 1x01", "the series and number under it")
	require.Contains(t, modal, "Cassian Andor searches for his sister.")
	require.Contains(t, modal, "39m")
	requireTag(t, modal, `data-episode-file="andor-s01e01-file"`)
	require.Contains(t, modal, "Season 01/Andor - S01E01 - Kassa.mkv", "the path relative to the series' folder")
	require.Contains(t, modal, "2.00 GiB")
	require.Contains(t, modal, ">+25<")
	requireTag(t, modal, `data-tab="details"`, `aria-selected="true"`)
	require.Contains(t, modal, "Automatic Search")
	require.Contains(t, modal, "Interactive Search")

	searchTab := getPath(t, srv, "/library/default/episode/andor-s01e03/details?tab=search", true).Body.String()
	requireTag(t, searchTab, `data-tab="search"`, `aria-selected="true"`)
	require.Contains(t, searchTab, `data-episode-file=""`, "no file on disk")

	page := getPath(t, srv, "/library/default/episode/andor-s01e01/details", false)
	require.Equal(t, http.StatusOK, page.Code)
	require.Contains(t, page.Body.String(), "<html")
	require.Contains(t, page.Body.String(), `data-episode-page="andor-s01e01"`)
	require.Empty(t, page.Header().Get("Cache-Control"), "nothing preloads the details route")

	require.Equal(t, http.StatusNotFound, getPath(t, srv, "/library/default/episode/nope/details", true).Code)
}

// An episode's page is the movie page for one episode (owner, 2026-11-03):
// the toolbar's searches and its series' refresh, a hero on the series'
// fanart with the episode's still, bookmark, title, series, season and
// number, air date, runtime, provider links and the movie page's facts
// and overview, then the movie page's Files, extra files and subtitles,
// and the neighbouring episodes.
func TestEpisodePageShowsWhatTheMoviePageShows(t *testing.T) {
	srv, _ := episodeFixture(t)
	rec := getPath(t, srv, "/library/default/episode/andor-s01e01", false)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, max-age=10", rec.Header().Get("Cache-Control"), "the title preloads the page")
	page := rec.Body.String()
	require.Contains(t, page, "<html")
	requireTag(t, page, `data-episode-page="andor-s01e01"`, `data-kind="episode"`, `data-monitored="true"`,
		`data-hasfile="true"`, `data-status="file"`, `data-profile="web-1080p"`)

	// The hero.
	require.Contains(t, page, "<title>Andor - S01E01 - Kassa")
	require.Regexp(t, `<h1[^>]*>Kassa</h1>`, page)
	require.Regexp(t, `href="/library/default/series/andor"[^>]*data-series-link[^>]*>Andor<`, page)
	require.Regexp(t, `href="/library/default/series/andor/seasons/1"[^>]*data-season-link[^>]*>Season 1<`, page)
	require.Regexp(t, `data-episode-code="S01E01"[^>]*>Episode 1<`, page, "the meta line reads Season 1, Episode 1 (2026-11-28)")
	require.Regexp(t, `data-absolute[^>]*>\(1\)<`, page)
	require.Contains(t, page, `<time datetime="2022-09-21" title="2022-09-21" data-airdate>Aired Sep 21, 2022</time>`)
	require.Contains(t, page, "39m", "the episode's runtime over the series' 45")
	require.Contains(t, page, ">TV-14<")
	require.Regexp(t, `data-still src="/art/search\?[^"]+"`, page, "the still, through the art proxy")
	require.Contains(t, page, `href="https://thetvdb.com/dereferrer/episode/8911531"`)
	require.Contains(t, page, `title="TVDB (series)"`)
	// The episode's own TVDB page and its series' both show TVDB's logo,
	// so the series' come after a "Series" caption, and their titles say
	// whose page each opens.
	require.Contains(t, page, `<img src="/static/images/shared/tvdb.svg" alt="TVDB"`)
	series := section(t, page, `data-series-links`)
	require.Contains(t, series, ">Series<")
	require.Contains(t, series, `<img src="/static/images/shared/tvdb.svg" alt="TVDB (series)"`)
	require.Less(t, strings.Index(page, `alt="TVDB"`), strings.Index(page, `data-series-links`), "the episode's own link comes first")
	require.Contains(t, page, "Cassian Andor searches for his sister.")
	require.NotContains(t, page, "The series' overview.", "the series' overview is its own page's")
	for fact, want := range map[string]string{
		"path":     "/data/tv/Andor (2022)/Season 01",
		"status":   "Cutoff Unmet: MissingAudio",
		"profile":  "web-1080p",
		"size":     "2.00 GiB",
		"language": "English",
		"network":  "Disney+",
		"genres":   "Drama, Science Fiction",
	} {
		require.Regexp(t, `data-fact="`+fact+`"[\s\S]*?`+regexp.QuoteMeta(want), page, fact)
	}
	requireTag(t, page, `data-status="cutoff-unmet"`, `bg-amber-500`)

	// The bookmark and the toolbar, each returning here; the interactive
	// search opens the modal in the page's own #episode-modal.
	episodeURL := "/library/default/episode/andor-s01e01"
	require.Contains(t, page, `action="`+episodeURL+`/monitor"`)
	require.Contains(t, page, `name="monitored" value="false"`)
	require.Contains(t, page, `action="`+episodeURL+`/search"`)
	require.Regexp(t, `hx-post="`+episodeURL+`/search/interactive"[^>]*hx-target="#episode-modal"`, page)
	require.Contains(t, page, `action="/library/default/series/andor/refresh"`)
	require.Contains(t, page, `name="return" value="`+episodeURL+`"`)
	require.Contains(t, page, `id="episode-modal"`)
	require.Contains(t, page, `id="action-status"`)
	require.NotContains(t, page, `data-action="delete"`, "deleting is the series' page's")

	// The movie page's sections.
	require.Contains(t, page, `data-section="files"`)
	requireTag(t, page, `data-file="andor-s01e01-file"`)
	require.Contains(t, page, "Season 01/Andor - S01E01 - Kassa.mkv", "the path relative to the series' folder")
	require.Contains(t, page, `data-section="extras"`)

	// The neighbours: the first episode has no previous one.
	require.NotContains(t, page, `data-nav="prev"`)
	require.Regexp(t, `href="/library/default/episode/andor-s01e02"[^>]*data-nav="next"`, page)

	// An episode without a file: missing, its series' folder, no still,
	// the series' poster in its place, both neighbours.
	missing := getPath(t, srv, "/library/default/episode/andor-s01e03", false).Body.String()
	requireTag(t, missing, `data-episode-page="andor-s01e03"`, `data-status="missing"`, `data-hasfile="false"`)
	require.Contains(t, missing, "No file on disk.")
	require.Regexp(t, `data-fact="path"[\s\S]*?/data/tv/Andor \(2022\)<`, missing)
	require.NotContains(t, missing, "data-still")
	require.Contains(t, missing, "45m", "no runtime of its own: the series'")
	require.Regexp(t, `href="/library/default/episode/andor-s01e02"[^>]*data-nav="prev"`, missing)
	require.Regexp(t, `href="/library/default/episode/andor-s01e04"[^>]*data-nav="next"`, missing)

	untitled := getPath(t, srv, "/library/default/episode/andor-s01e06", false).Body.String()
	require.Regexp(t, `<h1[^>]*>TBA</h1>`, untitled)

	require.Equal(t, http.StatusNotFound, getPath(t, srv, "/library/default/episode/nope", false).Code)
}

// The row's interactive search creates a Search that grabs nothing and
// answers the modal on its Search tab, the results panel polling. A form
// post lands on the panel's page; an unknown episode creates nothing.
func TestInteractiveSearchOpensTheModalOnAPollingPanel(t *testing.T) {
	srv, c := episodeFixture(t)
	rec := postForm(t, srv, "/library/default/episode/andor-s01e03/search/interactive", url.Values{}, true)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()

	var list catalogv1.SearchList
	require.NoError(t, c.List(t.Context(), &list, client.InNamespace("default")))
	var created *catalogv1.Search
	for i, s := range list.Items {
		if s.Labels[actions.LabelOrigin] == actions.OriginUI {
			require.Nil(t, created, "one Search")
			created = &list.Items[i]
		}
	}
	require.NotNil(t, created)
	require.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "andor-s01e03"}, created.Spec.MediaRef)
	require.False(t, created.Spec.GrabBest, "an interactive search grabs only what a person picks")

	require.Contains(t, body, `data-episode-modal="andor-s01e03"`)
	requireTag(t, body, `data-tab="search"`, `aria-selected="true"`)
	requireTag(t, body, `data-search-panel="`+created.Name+`"`,
		`hx-get="/searches/default/`+created.Name+`"`, `hx-trigger="load delay:2s"`)
	require.Contains(t, body, "Searching indexers")

	rec = postForm(t, srv, "/library/default/episode/andor-s01e03/search/interactive", url.Values{}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.True(t, strings.HasPrefix(rec.Header().Get("Location"), "/searches/default/andor-s01e03-"), rec.Header().Get("Location"))

	before := len(list.Items)
	rec = postForm(t, srv, "/library/default/episode/nope/search/interactive", url.Values{}, true)
	require.Equal(t, http.StatusNotFound, rec.Code)
	require.NoError(t, c.List(t.Context(), &list, client.InNamespace("default")))
	require.Len(t, list.Items, before+1, "only the form post's Search; none for an unknown episode")
}

// An answered search's panel lists the releases in rank order with their
// verdicts, says how the indexers fared, shows the reported grab, asks
// before a permanently rejected one, and stops polling. A rejection is a
// line under its release that a press opens, never a tooltip: a phone has
// no pointer to rest on one. A running search polls; an expired one says
// so and stops.
func TestSearchPanelListsTheRankedResultsAndStopsPollingOnceSettled(t *testing.T) {
	srv, _ := episodeFixture(t)
	rec := getPath(t, srv, "/searches/default/andor-s01e02-abc12", true)
	require.Equal(t, http.StatusOK, rec.Code)
	panel := rec.Body.String()
	require.NotContains(t, panel, "<html")
	require.NotContains(t, panel, "hx-trigger", "a settled search stops polling")
	require.Contains(t, panel, "4 results from 2 indexers, 1 failed")

	at := func(guid string) int { return strings.Index(panel, `data-release="`+guid+`"`) }
	require.Less(t, at("guid-best"), at("guid-grabbed"))
	require.Less(t, at("guid-grabbed"), at("guid-rejected"))
	require.Less(t, at("guid-rejected"), at("guid-queued"))

	requireTag(t, panel, `data-release="guid-best"`, `data-approved="true"`, `data-grab=""`)
	requireTag(t, panel, `data-release="guid-grabbed"`, `data-grab="grabbed"`)
	requireTag(t, panel, `data-release="guid-rejected"`, `data-approved="false"`)
	require.NotContains(t, panel[:at("guid-rejected")], `data-row-line`, "an approved release carries no line, nor the frame of one")
	rejected := panel[at("guid-rejected"):at("guid-queued")]
	line := requireTag(t, rejected, `data-rejection-kind="permanent"`, `data-row-line`, `data-rejections="1"`, `data-closed`)
	require.NotContains(t, line, `title=`, "the reasons are in the row, not in a tooltip")
	require.Contains(t, rejected, `<span data-reason>Quality: HDTV-720p is not wanted in profile</span>`)
	queued := panel[at("guid-queued"):]
	requireTag(t, queued, `data-rejection-kind="temporary"`, `data-row-line`, `data-rejections="1"`)
	require.Contains(t, queued, `<span data-reason>Queue: an equal release is already queued (temporary)</span>`)
	// The alert names the release and gives each reason a line of its own.
	requireTag(t, rejected, `hx-confirm="Andor.S01E02.720p.HDTV-LOL`+"\n\n"+`Quality: HDTV-720p is not wanted in profile"`,
		`data-confirm-title="Download rejected release?"`, `data-confirm-action="Download Anyway"`)
	require.Equal(t, 1, strings.Count(panel, "hx-confirm="), "only the permanent rejection asks first")
	// What a release's download control says, by the state of its grab.
	requireTag(t, panel[at("guid-best"):at("guid-grabbed")], `data-action="grab-release"`, `aria-label="Download"`)
	requireTag(t, panel[at("guid-grabbed"):at("guid-rejected")], `data-grab-state="grabbed"`, `aria-label="Download requested"`)
	require.Contains(t, panel, "2 days")
	require.Contains(t, panel, "1.00 GiB")

	running := getPath(t, srv, "/searches/default/andor-s01e03-def34", true).Body.String()
	requireTag(t, running, `data-search-panel="andor-s01e03-def34"`, `hx-trigger="load delay:2s"`)

	gone := getPath(t, srv, "/searches/default/expired", true).Body.String()
	require.Contains(t, gone, "This search has expired")
	require.NotContains(t, gone, "hx-trigger")

	page := getPath(t, srv, "/searches/default/andor-s01e02-abc12", false)
	require.Contains(t, page.Body.String(), "<html")
	require.Contains(t, page.Body.String(), "Interactive search: andor-s01e02")
}

// The download button adds the release to spec.grab -- with
// spec.override for a permanently rejected one -- and the panel comes
// back with the grab requested, polling for its outcome. A guid the
// results do not hold is refused in the panel and writes nothing.
func TestGrabReleaseRequestsTheGrabAndPollsForItsOutcome(t *testing.T) {
	srv, c := episodeFixture(t)
	key := types.NamespacedName{Namespace: "default", Name: "andor-s01e02-abc12"}

	rec := postForm(t, srv, "/searches/default/andor-s01e02-abc12/grab", url.Values{"guid": {"guid-best"}}, true)
	require.Equal(t, http.StatusOK, rec.Code)
	panel := rec.Body.String()
	requireTag(t, panel, `data-release="guid-best"`, `data-grab="requested"`)
	requireTag(t, panel, `data-search-panel="andor-s01e02-abc12"`, `hx-trigger="load delay:2s"`)
	var got catalogv1.Search
	require.NoError(t, c.Get(t.Context(), key, &got))
	require.Equal(t, []string{"guid-grabbed", "guid-best"}, got.Spec.Grab)
	require.False(t, got.Spec.Override, "an approved release needs no override")

	rec = postForm(t, srv, "/searches/default/andor-s01e02-abc12/grab", url.Values{"guid": {"guid-rejected"}}, true)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, c.Get(t.Context(), key, &got))
	require.Equal(t, []string{"guid-grabbed", "guid-best", "guid-rejected"}, got.Spec.Grab)
	require.True(t, got.Spec.Override, "a permanently rejected release is grabbed with the override")

	rec = postForm(t, srv, "/searches/default/andor-s01e02-abc12/grab", url.Values{"guid": {"guid-unknown"}}, true)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `data-action-error="invalid"`)
	require.NoError(t, c.Get(t.Context(), key, &got))
	require.Len(t, got.Spec.Grab, 3)

	rec = postForm(t, srv, "/searches/default/andor-s01e02-abc12/grab", url.Values{"guid": {"guid-queued"}}, false)
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/searches/default/andor-s01e02-abc12", rec.Header().Get("Location"))
}

// One panel serves every kind (2026-11-10 design §9.2-§9.5; C1): the
// shared /searches route draws a Search's results in the columns of its
// kind -- the video ones for a movie, an episode or a series (no
// data-release-columns), music for an album, the audiobook's for an
// audiobook, and the format columns for a book or an issue -- and its grab
// route answers in the same columns, so a poll or a grab never swaps a
// kind's columns for the video ones. A Search for a kind the panel does not
// know draws the video columns. The title leads in every kind and takes the
// width the others leave (2026-12-30): the indexer and the protocol share
// the Source column.
func TestTheSharedSearchPanelDrawsEachKindsColumns(t *testing.T) {
	srv, c := episodeFixture(t)
	for _, kind := range []mediakind.Kind{
		mediakind.Movie, mediakind.Series, mediakind.Album,
		mediakind.Audiobook, mediakind.Book, mediakind.Issue, mediakind.Kind("mixtape"),
	} {
		search := &catalogv1.Search{
			ObjectMeta: metav1.ObjectMeta{Name: "kind-" + string(kind), Namespace: "default"},
			Spec:       catalogv1.SearchSpec{MediaRef: &commonv1.MediaRef{Kind: commonv1.MediaKind(kind), Name: "item-" + string(kind)}},
			Status: catalogv1.SearchStatus{
				Phase:   catalogv1.SearchPhaseCompleted,
				Results: []commonv1.ReleaseDecision{release("guid-"+string(kind), 1, "Release."+string(kind))},
			},
		}
		require.NoError(t, c.Create(t.Context(), search))
	}

	columns := map[mediakind.Kind]string{
		mediakind.Movie: "", mediakind.Series: "", mediakind.Kind("mixtape"): "",
		mediakind.Album: "music", mediakind.Audiobook: "audiobook",
		mediakind.Book: "format", mediakind.Issue: "format",
	}
	heads := map[string][]string{
		"":          {"Title", "Quality", "Languages", "Size", "Age", "Source", "Peers", "Score"},
		"music":     {"Title", "Quality", "Size", "Age", "Source", "Peers", "Score"},
		"audiobook": {"Title", "Format", "Bitrate", "Size", "Age", "Source", "Peers", "Score"},
		"format":    {"Title", "Format", "Size", "Age", "Source", "Peers", "Score"},
	}
	// headAt is where a column head sits in the header row.
	headAt := func(headRow, head string) int {
		return regexp.MustCompile(`>` + head + `\s*</th>`).FindStringIndex(headRow)[0]
	}
	hasHead := func(headRow, head string) bool {
		return regexp.MustCompile(`>` + head + `\s*</th>`).MatchString(headRow)
	}
	for kind, want := range columns {
		panelURL := "/searches/default/kind-" + string(kind)
		polled := getPath(t, srv, panelURL, true).Body.String()
		require.Contains(t, polled, `hx-post="`+panelURL+`/grab"`, "%s: every kind grabs through the shared route", kind)
		grabbed := postForm(t, srv, panelURL+"/grab", url.Values{"guid": {"guid-" + string(kind)}}, true).Body.String()
		requireTag(t, grabbed, `data-release="guid-`+string(kind)+`"`, `data-grab="requested"`)
		for _, body := range []string{polled, grabbed} {
			table := requireTag(t, body, `data-release-table`)
			if want == "" {
				require.NotContains(t, table, "data-release-columns", "%s: the video table carries no columns attribute", kind)
			} else {
				require.Contains(t, table, `data-release-columns="`+want+`"`, kind)
			}
			headRow := body[indexOf(body, `data-release-table`):indexOf(body, `data-release="guid-`+string(kind)+`"`)]
			for i, head := range heads[want] {
				require.True(t, hasHead(headRow, head), "%s: %s", kind, head)
				if i > 0 {
					require.Less(t, headAt(headRow, heads[want][i-1]), headAt(headRow, head), "%s: column order", kind)
				}
			}
			for _, other := range []string{"Languages", "Quality", "Format", "Bitrate", "Indexer"} {
				if !slices.Contains(heads[want], other) {
					require.False(t, hasHead(headRow, other), "%s: not a %q column", kind, want)
				}
			}
		}
	}
	// An audiobook the cache does not hold has no runtime, so its bitrate
	// cell is empty rather than a guess.
	require.Regexp(t, `data-cell="bitrate"[^>]*></td>`, getPath(t, srv, "/searches/default/kind-audiobook", true).Body.String())
}
