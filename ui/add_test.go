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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/extid"
	"github.com/mediactl/clustarr/pkg/names"
	"github.com/mediactl/clustarr/ui"
)

// addServer is a ui over a fake cluster whose library already holds Heat
// (TMDB 949) as media/heat-x.
func addServer(t *testing.T, search ui.MetadataSearch, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	heat := libMovie(addNS, "heat-x", "Heat", 0, func(m *catalogv1.Movie) { m.Spec.TmdbID = 949 })
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(append([]client.Object{heat}, objs...)...).Build()
	return ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, addNS), Data: dataOf(t, c, addNS), Namespace: addNS, MetadataSearch: search,
	}), c
}

// hits is a metadata search answering kind with docs, one JSON hit each.
func hits(kind mediakind.Kind, docs ...string) ui.MetadataSearch {
	return func(_ context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
		if string(req.Kind) != string(kind) {
			return schema.MetadataResponse{Error: "wrong kind " + string(req.Kind)}, nil
		}
		out := schema.MetadataResponse{Kind: commonv1.MediaKind(kind)}
		for _, d := range docs {
			out.Results = append(out.Results, []byte(d))
		}
		return out, nil
	}
}

func answer(resp schema.MetadataResponse) ui.MetadataSearch {
	return func(context.Context, schema.MetadataRequest) (schema.MetadataResponse, error) { return resp, nil }
}

var (
	moviesRoot = &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "movies", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/movies", Kind: catalogv1.RootFolderKindMovie},
	}
	tvRoot = &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "tv", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/tv", Kind: catalogv1.RootFolderKindSeries},
	}
	hdProfile = &catalogv1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "hd"},
		Spec: catalogv1.QualityProfileSpec{
			MediaKind: catalogv1.ProfileMediaKindVideo, Cutoff: "hd",
			Tiers: []catalogv1.Tier{{Name: "hd", Qualities: []string{"WEBDL-1080p"}}},
		},
	}
)

func TestAddSearchRendersHitsAndMarksWhatIsInTheLibrary(t *testing.T) {
	srv, _ := addServer(t, hits(mediakind.Movie,
		`{"ids":{"tmdb":"949"},"title":"Heat","year":1995,"poster":"https://image.tmdb.org/t/p/w342/heat.jpg"}`,
		`{"ids":{"tmdb":"1"},"title":"Heat 2","year":2027,"poster":"https://evil.example/x.jpg"}`,
		`{"ids":{"imdb":"tt1"},"title":"No TMDB id"}`,
	), moviesRoot, hdProfile)
	rec := get(t, srv, "/library/movies/add/search?q=heat")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	require.Contains(t, body, "Heat 2")
	require.NotContains(t, body, "No TMDB id", "a hit that cannot key the kind is dropped")
	require.Contains(t, body, `href="/library/media/movie/heat-x"`, "the film in the library links to it")
	require.Contains(t, body, "In Library")
	require.Contains(t, body, "/art/search?src=", "an allowed poster goes through the proxy")
	require.NotContains(t, body, "image.tmdb.org/t/p", "never a provider URL in the page")
	require.NotContains(t, body, "evil.example")
	requireThemedComponents(t, "/library/movies/add/search", `<div id="page-body">`+body)
}

func TestAddSearchErrors(t *testing.T) {
	slow := func(ctx context.Context, _ schema.MetadataRequest) (schema.MetadataResponse, error) {
		<-ctx.Done()
		return schema.MetadataResponse{}, ctx.Err()
	}
	for name, tc := range map[string]struct {
		search ui.MetadataSearch
		want   string
	}{
		"not responding": {slow, "Metadata search is not responding"},
		"catalog down": {func(context.Context, schema.MetadataRequest) (schema.MetadataResponse, error) {
			return schema.MetadataResponse{}, fmt.Errorf("natsbus: %q: %w", "rpc.catalog.metadata.search", events.ErrNoResponders)
		}, "Metadata search is not responding"},
		"no provider":      {answer(schema.MetadataResponse{Error: "metadata: no movie metadata provider is configured to search"}), `href="/settings"`},
		"provider failure": {answer(schema.MetadataResponse{Error: "metadata: every movie search provider failed: tmdb: rate limited"}), "rate limited"},
		"no hits":          {hits(mediakind.Movie), "No Results for"},
		"unavailable":      {nil, "Metadata search is not available"},
	} {
		srv, _ := addServer(t, tc.search, moviesRoot, hdProfile)
		ui.SetAddSearchTimeoutForTest(srv, 50*time.Millisecond)
		rec := get(t, srv, "/library/movies/add/search?q=heat")
		require.Contains(t, rec.Body.String(), tc.want, name)
		if tc.want == "Metadata search is not responding" {
			requireTag(t, rec.Body.String(), `data-action="retry-search"`, `hx-get="/library/movies/add/search?q=heat"`)
		}
	}
	srv, _ := addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	require.NotContains(t, get(t, srv, "/library/movies/add/search?q=h").Body.String(), "No Results", "one character is not searched")
}

// addNS is the namespace the Add tests' ui serves, and its data service:
// the root folders and the items added are its.
const addNS = "media"

// TestAddCreatesTheItemInTheRootFoldersNamespace: the movie is created
// beside its root folder, in the namespace the ui serves, or its
// rootFolderRef names nothing.
func TestAddCreatesTheItemInTheRootFoldersNamespace(t *testing.T) {
	srv, c := addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	form := url.Values{
		"title": {"Fight Club"}, "id": {"550"}, "rootFolder": {"media/movies"}, "qualityProfile": {"hd"},
		"monitored": {"false", "true"}, "monitor": {"movieOnly"}, "minimumAvailability": {"released"}, "searchOnAdd": {"false", "true"},
	}
	rec := post(t, srv, "/library/movies/add", form)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	name := names.Movie("Fight Club", 550)
	require.Equal(t, "/library/media/movie/"+name, rec.Header().Get("Location"))
	var m catalogv1.Movie
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &m))
	require.Equal(t, "movies", m.Spec.RootFolderRef)
	require.True(t, *m.Spec.Monitored, "the checkbox's true follows its hidden false")
	require.True(t, *m.Spec.AddOptions.SearchForMovie)

	again := post(t, srv, "/library/movies/add", form)
	require.Equal(t, http.StatusSeeOther, again.Code, "adding it again goes to it")
	require.Equal(t, rec.Header().Get("Location"), again.Header().Get("Location"))
}

// TestAddOfAnItemAlreadyInTheLibraryGoesToIt: an item the library already
// holds under another name -- a retitled film, one a rescan named from a
// folder -- is found by its provider id, and nothing is created.
func TestAddOfAnItemAlreadyInTheLibraryGoesToIt(t *testing.T) {
	srv, c := addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	rec := post(t, srv, "/library/movies/add", url.Values{
		"title": {"Heat (Director's Cut)"}, "id": {"949"}, "rootFolder": {"media/movies"}, "qualityProfile": {"hd"}, "monitor": {"movieOnly"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library/media/movie/heat-x", rec.Header().Get("Location"))
	var list catalogv1.MovieList
	require.NoError(t, c.List(t.Context(), &list))
	require.Len(t, list.Items, 1, "nothing is created: Heat is the library's own")
	require.Equal(t, "heat-x", list.Items[0].Name)
}

// TestAddRejectionRerendersTheForm: a rejected add shows the error with the
// owner's search and choices as they were, the form open, so nothing is
// typed or chosen twice (spec: Errors).
func TestAddRejectionRerendersTheForm(t *testing.T) {
	srv, _ := addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	rec := post(t, srv, "/library/movies/add", url.Values{
		"q": {"fight"}, "title": {"Fight Club"}, "id": {"550"}, "rootFolder": {"media/movies"},
		"qualityProfile": {""}, "monitor": {"none"}, "minimumAvailability": {"inCinemas"},
		"monitored": {"false"}, "searchOnAdd": {"false"},
	})
	require.NotEqual(t, http.StatusSeeOther, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `data-action-error=`, `data-slot="alert"`)
	requireTag(t, pageBody(t, body), `name="q"`, `value="fight"`)
	requireTag(t, body, `data-add-hit="550"`)
	requireTag(t, body, `data-add-sheet="550"`, `data-slot="dialog-content"`, `data-templ-default-open`)
	require.Regexp(t, `(?s)id="add-error-550"[^>]*>\s*<div data-form-error`, body, "the reason is the sheet's first row, not behind its scrim")
	requireTag(t, body, `name="monitor"`, `value="none"`)
	requireTag(t, body, `name="minimumAvailability"`, `value="inCinemas"`)
	require.NotRegexp(t, `id="add-monitored-550"[^>]*\bchecked\b`, body, "an unticked box stays unticked")
}

func TestAddPageOffersTheKindsOwnChoices(t *testing.T) {
	srv, _ := addServer(t, hits(mediakind.Series, `{"IDs":{"tvdb":"81189"},"Title":"Breaking Bad","Year":2008}`), moviesRoot, tvRoot, hdProfile)
	body := get(t, srv, "/library/tv/add/search?q=breaking").Body.String()
	for _, want := range []string{`name="seriesType"`, `name="seasonFolder"`, `name="searchCutoffUnmet"`, `data-templ-value="pilot"`, `data-templ-value="media/tv"`, "Breaking Bad"} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "media/movies", "a movie root folder is not offered for a series")
	// A series starts with every season but the specials monitored unless
	// the owner picks otherwise (owner, 2026-10-27).
	requireTag(t, body, `name="monitor"`, `value="unmonitorSpecials"`)
	require.Contains(t, body, `data-templ-value="none"`, "none is still offered")
	require.Equal(t, http.StatusNotFound, get(t, srv, "/library/nope/add").Code)
	page := get(t, srv, "/library/tv/add")
	require.Equal(t, http.StatusOK, page.Code)
	requireThemedComponents(t, "/library/tv/add", page.Body.String())
}

// TestAFreshlyAddedItemDoesNotLandOnA404: the library view is rebuilt
// every few seconds, so the item an add redirects to is in the cluster
// before it is in the view. Its detail page says it is being added and
// reloads, rather than answering 404 (final review, 2026-09-29).
func TestAFreshlyAddedItemDoesNotLandOnA404(t *testing.T) {
	fresh := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "fight-club-x", Namespace: "media"},
		Spec:       catalogv1.MovieSpec{TmdbID: 550, RootFolderRef: "movies", QualityProfileRef: "hd"},
	}
	// The service has not listed it yet: its library answers none.
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(moviesRoot, hdProfile, fresh).Build()
	srv := ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, addNS), Data: laggingData(dataOf(t, c, addNS)), Namespace: addNS, MetadataSearch: hits(mediakind.Movie),
	})
	rec := get(t, srv, "/library/media/movie/fight-club-x")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "being added")
	require.Contains(t, rec.Body.String(), `http-equiv="refresh"`)

	require.Equal(t, http.StatusNotFound, get(t, srv, "/library/media/movie/no-such-movie").Code, "an item that does not exist is still 404")
	require.Equal(t, http.StatusNotFound, get(t, srv, "/library/media/nonsense/fight-club-x").Code)
}

// TestAddOffersOnlyRootFoldersOfTheKind: an Author goes in a book root
// folder, never an audiobook or comic one, which the rescan would read as
// audiobooks or comics (final review, 2026-09-29).
func TestAddOffersOnlyRootFoldersOfTheKind(t *testing.T) {
	books := &catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "books", Namespace: "media"}, Spec: catalogv1.RootFolderSpec{Path: "/data/media/books", Kind: catalogv1.RootFolderKindBook}}
	audio := &catalogv1.RootFolder{ObjectMeta: metav1.ObjectMeta{Name: "audiobooks", Namespace: "media"}, Spec: catalogv1.RootFolderSpec{Path: "/data/media/audiobooks", Kind: catalogv1.RootFolderKindAudiobook}}
	ebook := &catalogv1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Name: "ebook"}, Spec: catalogv1.QualityProfileSpec{MediaKind: catalogv1.ProfileMediaKindBook, Cutoff: "e", Tiers: []catalogv1.Tier{{Name: "e", Qualities: []string{"EPUB"}}}}}
	srv, _ := addServer(t, hits(mediakind.Author, `{"IDs":{"olauthor":"OL21594A"},"Title":"Jane Austen"}`), books, audio, ebook)
	body := get(t, srv, "/library/books/add/search?q=austen").Body.String()
	require.Contains(t, body, `data-templ-value="media/books"`)
	require.NotContains(t, body, "media/audiobooks")
}

// TestAddRefusesARootFolderThePageDidNotOffer: the posted root folder names
// the item's namespace, so a hand-made POST must not be able to pick any
// namespace or a root folder of another kind.
func TestAddRefusesARootFolderThePageDidNotOffer(t *testing.T) {
	srv, c := addServer(t, hits(mediakind.Movie), moviesRoot, tvRoot, hdProfile)
	for _, root := range []string{"kube-system/movies", "media/tv", "media/nope"} {
		rec := post(t, srv, "/library/movies/add", url.Values{
			"title": {"Fight Club"}, "id": {"550"}, "rootFolder": {root}, "qualityProfile": {"hd"}, "monitor": {"movieOnly"},
		})
		require.NotEqual(t, http.StatusSeeOther, rec.Code, root)
	}
	var list catalogv1.MovieList
	require.NoError(t, c.List(t.Context(), &list))
	require.Len(t, list.Items, 1, "nothing is created: Heat is the library's own")
	require.Equal(t, "heat-x", list.Items[0].Name)
}

// The non-video tabs' Add New (2026-11-10 design §9.1): a comic root, an
// audiobook root reading Audible's UK marketplace, a book root, and a
// profile of each kind.
var (
	comicsRoot = &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "comics", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/comics", Kind: catalogv1.RootFolderKindComic},
	}
	audiobooksRoot = &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "audiobooks", Namespace: "media"},
		Spec: catalogv1.RootFolderSpec{
			Path: "/data/media/audiobooks", Kind: catalogv1.RootFolderKindAudiobook,
			Defaults: catalogv1.RootDefaults{Region: catalogv1.AudiobookRegionUK},
		},
	}
	booksRoot = &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "books", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/books", Kind: catalogv1.RootFolderKindBook},
	}
	cbzProfile = &catalogv1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "cbz"},
		Spec: catalogv1.QualityProfileSpec{
			MediaKind: catalogv1.ProfileMediaKindComic, Cutoff: "cbz",
			Tiers: []catalogv1.Tier{{Name: "cbz", Qualities: []string{"CBZ"}}},
		},
	}
	m4bProfile = &catalogv1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "m4b"},
		Spec: catalogv1.QualityProfileSpec{
			MediaKind: catalogv1.ProfileMediaKindAudiobook, Cutoff: "m4b",
			Tiers: []catalogv1.Tier{{Name: "m4b", Qualities: []string{"M4B"}}},
		},
	}
	ebookProfile = &catalogv1.QualityProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "ebook"},
		Spec: catalogv1.QualityProfileSpec{
			MediaKind: catalogv1.ProfileMediaKindBook, Cutoff: "epub",
			Tiers: []catalogv1.Tier{{Name: "epub", Qualities: []string{"EPUB"}}},
		},
	}
)

// addServerWith is addServer over the given library.
func addServerWith(t *testing.T, search ui.MetadataSearch, library []client.Object, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	return addServerOpts(t, search, nil, library, objs...)
}

// The Comics tab's Add New searches the comic providers through the one
// metadata search and reads each hit's source off its id key -- a ComicVine
// volume or a MangaDex manga -- which rides the form and names the Comic's
// immutable source; the form offers the comic roots and profiles, Mylar's
// monitor modes, the kind (comic or manga), new issues and the search; a
// comic the library holds is found under its "<source>:<id>" ProviderID.
func TestAddComicsReadsEachHitsSourceAndCreatesTheComic(t *testing.T) {
	inLibrary := []client.Object{&catalogv1.Comic{
		ObjectMeta: metav1.ObjectMeta{Name: "berserk-x", Namespace: addNS, UID: "berserk-x-uid"},
		Spec:       catalogv1.ComicSpec{Source: "mangadex", SourceID: "801513ba"},
		Status:     catalogv1.ComicStatus{Metadata: &catalogv1.ComicMetadata{Title: "Berserk"}},
	}}
	srv, c := addServerWith(t, hits(mediakind.Comic,
		`{"IDs":{"comicvine":"56907"},"Title":"Saga","Year":2012,"Poster":"https://comicvine.gamespot.com/a/saga.jpg"}`,
		`{"IDs":{"mangadex":"801513ba","anilist":"30002"},"Title":"Berserk","Year":1989}`,
		`{"IDs":{"metron":"7"},"Title":"No source we add"}`,
	), inLibrary, comicsRoot, cbzProfile, moviesRoot, hdProfile)
	rec := get(t, srv, "/library/comics/add/search?q=saga")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	requireTag(t, body, `data-add-hit="56907"`, `data-add-source="comicvine"`)
	require.Regexp(t, `data-hit-source="comicvine"[^>]*>\s*ComicVine`, body, "the hit says which provider it came from")
	requireTag(t, body, `name="source"`, `value="comicvine"`)
	requireTag(t, body, `data-add-hit="801513ba"`, `data-add-source="mangadex"`)
	require.Contains(t, body, `href="/library/media/comic/berserk-x"`, "the manga in the library links to it, by its source-prefixed id")
	require.NotContains(t, body, "No source we add", "a hit with neither id is dropped")
	for _, want := range []string{`name="comicKind"`, `data-templ-value="manga"`, `name="monitor"`, `data-templ-value="missing"`, "Monitor New Issues", `data-templ-value="media/comics"`, `data-templ-value="cbz"`, "Start Search for Missing Issues"} {
		require.Contains(t, body, want)
	}
	require.NotContains(t, body, "media/movies", "a movie root is not offered for a comic")
	require.NotContains(t, body, `data-templ-value="hd"`, "a video profile is not offered for a comic")

	rec = post(t, srv, "/library/comics/add", url.Values{
		"title": {"Saga"}, "id": {"56907"}, "source": {"comicvine"}, "rootFolder": {"media/comics"}, "qualityProfile": {"cbz"},
		"monitor": {"missing"}, "comicKind": {"comic"}, "monitorNewItems": {"none"}, "monitored": {"false", "true"}, "searchOnAdd": {"false", "true"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	name := names.Comic("Saga", "comicvine", "56907")
	require.Equal(t, "/library/media/comic/"+name, rec.Header().Get("Location"), "the comic's own page")
	var co catalogv1.Comic
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &co))
	require.Equal(t, catalogv1.ComicSourceComicVine, co.Spec.Source)
	require.Equal(t, "56907", co.Spec.SourceID)
	require.Equal(t, catalogv1.ComicKindComic, co.Spec.Kind)
	require.Equal(t, catalogv1.ComicMonitorMissing, co.Spec.AddOptions.Monitor)
	require.False(t, *co.Spec.MonitorNewIssues)
	require.True(t, *co.Spec.Monitored)
	require.True(t, *co.Spec.AddOptions.SearchForMissing, "the form's search checkbox is spec.addOptions.searchForMissing, as a Series' is")

	// The manga the library holds is not created twice: its add goes to it.
	rec = post(t, srv, "/library/comics/add", url.Values{"title": {"Berserk"}, "id": {"801513ba"}, "source": {"mangadex"}, "rootFolder": {"media/comics"}, "qualityProfile": {"cbz"}, "monitor": {"all"}})
	require.Equal(t, http.StatusSeeOther, rec.Code)
	require.Equal(t, "/library/media/comic/berserk-x", rec.Header().Get("Location"))

	// A comic posted without its source is refused, and the form comes back.
	rec = post(t, srv, "/library/comics/add", url.Values{"q": {"saga"}, "title": {"Saga"}, "id": {"1"}, "rootFolder": {"media/comics"}, "qualityProfile": {"cbz"}, "monitor": {"all"}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, rec.Body.String(), "comic source")
}

// The Audiobooks tab's Add New asks Audible's catalog in the audiobook
// root's region (defaults.region, else us), which the form's region select
// defaults to and the Audiobook is created in; its hits are keyed by ASIN,
// and one the library holds is found under "asin:<id>".
func TestAddAudiobooksSearchesInTheRootsRegion(t *testing.T) {
	var asked schema.MetadataRequest
	search := func(_ context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
		asked = req
		return schema.MetadataResponse{Kind: req.Kind, Results: [][]byte{
			[]byte(`{"IDs":{"asin":"B002V1OF70"},"Title":"Dune","Poster":"https://m.media-amazon.com/images/I/dune.jpg"}`),
			[]byte(`{"IDs":{"asin":"B0INLIB"},"Title":"In the library"}`),
		}}, nil
	}
	inLibrary := []client.Object{&catalogv1.Audiobook{
		ObjectMeta: metav1.ObjectMeta{Name: "in-library-x", Namespace: addNS, UID: "in-library-x-uid"},
		Spec:       catalogv1.AudiobookSpec{ASIN: "B0INLIB"},
		Status:     catalogv1.AudiobookStatus{Metadata: &catalogv1.AudiobookMetadata{Title: "In the library"}},
	}}
	srv, c := addServerWith(t, search, inLibrary, audiobooksRoot, m4bProfile, booksRoot, ebookProfile)
	body := get(t, srv, "/library/audiobooks/add/search?q=dune").Body.String()
	require.Equal(t, commonv1.MediaKindAudiobook, asked.Kind)
	require.Equal(t, "uk", asked.Region, "the audiobook root's marketplace")
	requireTag(t, body, `data-add-hit="B002V1OF70"`)
	require.Contains(t, body, "/art/search?src=", "Audible's image host goes through the proxy")
	requireTag(t, body, `name="region"`, `value="uk"`)
	require.Contains(t, body, `data-templ-value="jp"`, "every marketplace is offered")
	require.Contains(t, body, `href="/library/media/audiobook/in-library-x"`)
	require.NotContains(t, body, `name="monitor"`, "an audiobook has no monitor modes")
	require.Contains(t, body, `name="monitored"`)
	require.Contains(t, body, `name="searchOnAdd"`)
	require.NotContains(t, body, "media/books", "a book root is not offered for an audiobook")

	rec := post(t, srv, "/library/audiobooks/add", url.Values{
		"title": {"Dune"}, "id": {"B002V1OF70"}, "rootFolder": {"media/audiobooks"}, "qualityProfile": {"m4b"},
		"region": {"uk"}, "monitored": {"false", "true"}, "searchOnAdd": {"false"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	name := names.Audiobook("Dune", "B002V1OF70")
	require.Equal(t, "/library/media/audiobook/"+name, rec.Header().Get("Location"))
	var ab catalogv1.Audiobook
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &ab))
	require.Equal(t, "B002V1OF70", ab.Spec.ASIN)
	require.Equal(t, catalogv1.AudiobookRegionUK, ab.Spec.Region)
	require.False(t, *ab.Spec.AddOptions.SearchForMissing)

	// With no region on any audiobook root, Audible's US catalog.
	plain := audiobooksRoot.DeepCopy()
	plain.Spec.Defaults.Region = ""
	srv, _ = addServerWith(t, search, nil, plain, m4bProfile)
	body = get(t, srv, "/library/audiobooks/add/search?q=dune").Body.String()
	require.Equal(t, "us", asked.Region)
	requireTag(t, body, `name="region"`, `value="us"`)
}

// The Books tab adds an Author, or a standalone Book (design §9.1, §9.3):
// the page switches between the two, the query kept; the book search asks
// Open Library's works and its form offers the book roots and profiles and
// monitored alone (a Book has no add options); the Book is created with no
// author and its own profile and root, and the page sent to is the book's.
func TestAddBooksOffersAnAuthorOrAStandaloneBook(t *testing.T) {
	srv, c := addServerWith(t, hits(mediakind.Book,
		`{"IDs":{"olwork":"OL893415W","olauthor":"OL79034A"},"Title":"Dune","Year":1965,"Poster":"https://covers.openlibrary.org/b/id/1-M.jpg"}`,
	), nil, booksRoot, ebookProfile, audiobooksRoot, m4bProfile)

	page := get(t, srv, "/library/books/add?q=dune")
	require.Equal(t, http.StatusOK, page.Code)
	body := page.Body.String()
	require.Contains(t, body, "Add Author")
	requireTag(t, body, `data-add-kinds="author"`)
	// The switch carries the box's query at the press, not the one drawn
	// (R4-add-flow-2): hx-include, never a q baked into its URL.
	include := `hx-include="[data-add-search] input[name=&#39;q&#39;]:not(:placeholder-shown), [data-add-kinds]"`
	requireTag(t, body, `data-add-kind="author"`, `hx-get="/library/books/add"`, include)
	requireTag(t, body, `data-add-kind="book"`, `hx-get="/library/books/add?kind=book"`, include, `hx-target="#page-body"`)
	require.NotContains(t, body, `hx-get="/library/books/add?kind=book&amp;q=`, "no stale query rides the switch")
	require.NotContains(t, body, `hx-vals`, "the tab's own kind rides no hx-vals")

	// The search field takes the focus on a cold load and from the sidebar;
	// after the switch the toggle for the kind just chosen does (htmx names it
	// in HX-Trigger), so the switch keeps the focus and a touch raises no
	// keyboard (R5-add-flow-2).
	requireTag(t, body, `placeholder="Search for an author by name"`, `autofocus`)
	requireTag(t, body, `data-add-kind="book"`, `id="add-kind-book"`)
	require.NotContains(t, tagWith(t, body, `data-add-kind="author"`), "autofocus")
	switched := func(kind, path string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-Trigger", "add-kind-"+kind)
		srv.Handler().ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Header().Values("Vary"), "HX-Trigger")
		return rec.Body.String()
	}
	for kind, path := range map[string]string{"book": "/library/books/add?kind=book&q=dune", "author": "/library/books/add?q=dune"} {
		sw := switched(kind, path)
		requireTag(t, sw, `data-add-kind="`+kind+`"`, `id="add-kind-`+kind+`"`, `aria-pressed="true"`, `autofocus`)
		require.Equal(t, 1, strings.Count(sw, "autofocus"), "only the toggle, never the field: %s", kind)
		requireTag(t, sw, `placeholder="Search for`, `, load"`) // the switch still searches the box's query once
	}

	page = get(t, srv, "/library/books/add?kind=book&q=dune")
	require.Equal(t, http.StatusOK, page.Code)
	body = page.Body.String()
	require.Contains(t, body, "Add Book")
	requireTag(t, body, `data-add-kinds="book"`)
	requireTag(t, body, `hx-get="/library/books/add/search"`, `name="q"`, `hx-vals="{&#34;kind&#34;:&#34;book&#34;}"`)
	requireThemedComponents(t, "/library/books/add?kind=book", body)
	require.Equal(t, http.StatusNotFound, get(t, srv, "/library/books/add?kind=comic").Code, "a kind the tab does not add")
	require.Equal(t, http.StatusNotFound, get(t, srv, "/library/movies/add?kind=book").Code)

	body = get(t, srv, "/library/books/add/search?q=dune&kind=book").Body.String()
	requireTag(t, body, `data-add-hit="OL893415W"`)
	requireTag(t, body, `name="kind"`, `value="book"`)
	require.Contains(t, body, `action="/library/books/add"`)
	require.Contains(t, body, `data-templ-value="media/books"`)
	require.Contains(t, body, `data-templ-value="ebook"`)
	require.NotContains(t, body, "media/audiobooks", "an audiobook root is not offered for a book")
	require.NotContains(t, body, `name="monitor"`, "a book has no monitor modes")
	require.NotContains(t, body, `name="searchOnAdd"`, "a book has no add options")
	require.NotContains(t, body, `name="monitorNewItems"`)
	require.Contains(t, body, `name="monitored"`)
	require.Contains(t, body, "/art/search?src=", "an Open Library cover goes through the proxy")

	rec := post(t, srv, "/library/books/add", url.Values{
		"kind": {"book"}, "title": {"Dune"}, "id": {"OL893415W"}, "rootFolder": {"media/books"}, "qualityProfile": {"ebook"},
		"monitored": {"false", "true"},
	})
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	name := names.Book("Dune", "OL893415W")
	require.Equal(t, "/library/media/book/"+name, rec.Header().Get("Location"), "the book's own page")
	var bk catalogv1.Book
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &bk))
	require.Equal(t, "OL893415W", bk.Spec.WorkID)
	require.Nil(t, bk.Spec.AuthorRef, "a standalone book")
	require.Equal(t, "ebook", *bk.Spec.QualityProfileRef)
	require.Equal(t, "books", *bk.Spec.RootFolderRef)
	var authors catalogv1.AuthorList
	require.NoError(t, c.List(t.Context(), &authors))
	require.Empty(t, authors.Items, "the Books tab's own kind was not what was posted")

	// A failed search's retry keeps the kind.
	slow := func(ctx context.Context, _ schema.MetadataRequest) (schema.MetadataResponse, error) {
		<-ctx.Done()
		return schema.MetadataResponse{}, ctx.Err()
	}
	srv, _ = addServerWith(t, slow, nil, booksRoot, ebookProfile)
	ui.SetAddSearchTimeoutForTest(srv, 50*time.Millisecond)
	body = get(t, srv, "/library/books/add/search?q=dune&kind=book").Body.String()
	requireTag(t, body, `data-action="retry-search"`, `hx-get="/library/books/add/search?q=dune&amp;kind=book"`)
}

// The non-video tabs' add pages render whole, with the kind's choices,
// so a tab with nothing added yet still offers its Add New.
func TestEveryTabHasAnAddPage(t *testing.T) {
	srv, _ := addServerWith(t, nil, nil, comicsRoot, cbzProfile, audiobooksRoot, m4bProfile, booksRoot, ebookProfile)
	for _, tab := range cards.Tabs() {
		rec := get(t, srv, "/library/"+string(tab)+"/add")
		require.Equal(t, http.StatusOK, rec.Code, tab)
		require.Contains(t, rec.Body.String(), "Metadata search is not available", tab)
	}
}

// The Comics tab reads a MangaDex hit by the key the MangaDex client keys
// it with (extid.KeyMangaDex), which it spells as the comic source rather
// than import -- the ui binary links no metadata client
// (test/guards' TestUILinksNoAppOrManagerCode).
func TestMangaDexHitsAreKeyedAsTheClientKeysThem(t *testing.T) {
	require.Equal(t, string(catalogv1.ComicSourceMangaDex), extid.KeyMangaDex)
	require.Equal(t, string(catalogv1.ComicSourceComicVine), metadata.KeyComicVine)
}

// The ui decodes a hit under the JSON tags metadata.SearchHit and
// metadata.NamedRef write (publisher, issueCount, startYear, authors{name,
// asin}, narrators, releaseDate), which the ui binary cannot name (it links
// no metadata client): a real SearchHit marshalled through the search
// renders every field on its card and the first author's ASIN on its form,
// so a tag renamed on either side blanks nothing silently.
func TestAHitsFieldsRoundTripFromTheGatewaysSearchHit(t *testing.T) {
	released := time.Date(2008, time.August, 12, 0, 0, 0, 0, time.UTC)
	start, later := int32(1965), int32(1969)
	full, err := json.Marshal(metadata.SearchHit{
		IDs: metadata.ExternalIDs{metadata.KeyASIN: "B002V1OF70"}, Title: "Dune",
		Publisher: "Macmillan Audio", IssueCount: 66, StartYear: &start,
		Authors:   []metadata.NamedRef{{Name: "Frank Herbert", ASIN: "B000AP9A6K"}, {Name: "Somebody Else"}},
		Narrators: []string{"Scott Brick", "Orlagh Cassidy"}, ReleaseDate: &released,
	})
	require.NoError(t, err)
	// A hit with neither a year nor a release date shows its start year.
	started, err := json.Marshal(metadata.SearchHit{IDs: metadata.ExternalIDs{metadata.KeyASIN: "B0START"}, Title: "Dune Messiah", StartYear: &later})
	require.NoError(t, err)
	srv, _ := addServerOpts(t, hits(mediakind.Audiobook, string(full), string(started)), nil, nil, audiobooksRoot, m4bProfile)
	body := get(t, srv, "/library/audiobooks/add/search?q=dune").Body.String()
	require.Regexp(t, `data-hit-publisher[^>]*>\s*Macmillan Audio`, body)
	require.Regexp(t, `data-hit-issues[^>]*>\s*66 issues`, body)
	require.Regexp(t, `data-hit-authors[^>]*>\s*by Frank Herbert, Somebody Else`, body)
	require.Regexp(t, `data-hit-narrators[^>]*>\s*narrated by Scott Brick, Orlagh Cassidy`, body)
	require.Regexp(t, `data-hit-release[^>]*>\s*12 Aug 2008`, body)
	requireTag(t, body, `name="authorASIN"`, `value="B000AP9A6K"`)
	require.Contains(t, body, ">1969<", "a start year stands in for a missing year")
}

// addServerOpts is addServerWith with the lookup an audiobook's add asks
// for its author (ui.Options.MetadataLookup).
func addServerOpts(t *testing.T, search ui.MetadataSearch, lookup ui.MetadataLookup, library []client.Object, objs ...client.Object) (*ui.Server, client.Client) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(append(slices.Clone(library), objs...)...).Build()
	return ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, addNS), Data: dataOf(t, c, addNS), Namespace: addNS, MetadataSearch: search, MetadataLookup: lookup,
	}), c
}

// recordingSearch answers each MetadataRequest.Source from answers, or
// fails it from errs (a context.DeadlineExceeded waits the request out),
// and records every request it was asked.
func recordingSearch(answers map[string]schema.MetadataResponse, errs map[string]error) (ui.MetadataSearch, func() []schema.MetadataRequest) {
	var (
		mu    sync.Mutex
		asked []schema.MetadataRequest
	)
	search := func(ctx context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
		mu.Lock()
		asked = append(asked, req)
		mu.Unlock()
		if err, ok := errs[req.Source]; ok {
			if errors.Is(err, context.DeadlineExceeded) {
				<-ctx.Done()
				return schema.MetadataResponse{}, ctx.Err()
			}
			return schema.MetadataResponse{}, err
		}
		return answers[req.Source], nil
	}
	return search, func() []schema.MetadataRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]schema.MetadataRequest(nil), asked...)
	}
}

// The Comics tab's search asks the gateway once per source -- ComicVine and
// MangaDex, MetadataRequest.Source naming each (task C4a) -- at once, and
// merges the answers in the keys' order with each hit's source badge, so a
// manga appears beside ComicVine's volumes where the unnamed search answered
// from the first provider alone; a hit's id is read under the key of the
// source that answered it. Each card shows the volume's publisher, issue
// count and start year, and a manga's creators (design §9.4). A source no
// provider is configured for, or one that is down or slow, is skipped while
// another answers; every source unconfigured is the "no provider" prompt,
// and every source failed the one search's error.
func TestAddComicsAsksEachSourceAndShowsTheVolumesFields(t *testing.T) {
	saga := `{"ids":{"comicvine":"56907"},"title":"Saga","year":2012,"publisher":"Image Comics","issueCount":66,"startYear":2012}`
	berserk := `{"ids":{"mangadex":"801513ba","comicvine":"999"},"title":"Berserk","startYear":1989,"issueCount":41,"authors":[{"name":"Kentaro Miura"}]}`
	comicVine := schema.MetadataResponse{Kind: commonv1.MediaKindComic, Results: [][]byte{[]byte(saga)}}
	mangaDex := schema.MetadataResponse{Kind: commonv1.MediaKindComic, Results: [][]byte{[]byte(berserk)}}
	noMangaDex := schema.MetadataResponse{Error: `metadata: no comic metadata provider of type "mangadex" is configured to search`}
	noComicVine := schema.MetadataResponse{Error: `metadata: no comic metadata provider of type "comicvine" is configured to search`}

	t.Run("both sources answer", func(t *testing.T) {
		search, asked := recordingSearch(map[string]schema.MetadataResponse{"comicvine": comicVine, "mangadex": mangaDex}, nil)
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		rec := get(t, srv, "/library/comics/add/search?q=saga")
		require.Equal(t, http.StatusOK, rec.Code)
		body := rec.Body.String()

		reqs := asked()
		require.Len(t, reqs, 2, "one request per source")
		var sources []string
		for _, r := range reqs {
			require.Equal(t, commonv1.MediaKindComic, r.Kind)
			require.Equal(t, "saga", r.Text)
			sources = append(sources, r.Source)
		}
		require.ElementsMatch(t, []string{"comicvine", "mangadex"}, sources)

		require.Less(t, strings.Index(body, `data-add-hit="56907"`), strings.Index(body, `data-add-hit="801513ba"`),
			"ComicVine's volumes first, then MangaDex's manga, whichever answered first")
		requireTag(t, body, `data-add-hit="56907"`, `data-add-source="comicvine"`)
		requireTag(t, body, `data-add-hit="801513ba"`, `data-add-source="mangadex"`)
		require.Regexp(t, `data-hit-source="mangadex"[^>]*>\s*MangaDex`, body)
		require.NotContains(t, body, `data-add-hit="999"`, "a hit MangaDex answered is a MangaDex comic, whatever other ids it names")
		require.Regexp(t, `data-hit-publisher[^>]*>\s*Image Comics`, body)
		require.Regexp(t, `data-hit-issues[^>]*>\s*66 issues`, body)
		require.Contains(t, body, ">2012<", "the volume's start year")
		require.Contains(t, body, ">1989<", "a start year with no year is the year shown")
		require.Regexp(t, `data-hit-issues[^>]*>\s*41 issues`, body)
		require.Regexp(t, `data-hit-authors[^>]*>\s*by Kentaro Miura`, body, "a manga's creators")
		require.NotContains(t, body, `name="authorName"`, "only an audiobook's form carries its author")
		requireThemedComponents(t, "/library/comics/add/search", `<div id="page-body">`+body)
	})

	t.Run("a source no provider is configured for is skipped", func(t *testing.T) {
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"comicvine": comicVine, "mangadex": noMangaDex}, nil)
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=saga").Body.String()
		requireTag(t, body, `data-add-hit="56907"`)
		require.NotContains(t, body, `href="/settings"`)
		// Each hit's sheet carries its failure <template> (an alert); the search's own failure is data-add-failed.
		require.NotContains(t, body, `data-add-failed`)
	})

	t.Run("a source that is down is skipped", func(t *testing.T) {
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"comicvine": noComicVine, "mangadex": mangaDex},
			map[string]error{"comicvine": errors.New("comicvine: 503")})
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=berserk").Body.String()
		requireTag(t, body, `data-add-hit="801513ba"`)
		require.NotContains(t, body, "Metadata search failed")
	})

	t.Run("every source unconfigured is the no-provider prompt", func(t *testing.T) {
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"comicvine": noComicVine, "mangadex": noMangaDex}, nil)
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=saga").Body.String()
		require.Contains(t, body, `href="/settings"`)
		require.NotContains(t, body, "No Results")
	})

	t.Run("every source failed is the error", func(t *testing.T) {
		search, _ := recordingSearch(nil, map[string]error{"comicvine": context.DeadlineExceeded, "mangadex": errors.New("mangadex: 503")})
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		ui.SetAddSearchTimeoutForTest(srv, 50*time.Millisecond)
		body := get(t, srv, "/library/comics/add/search?q=saga").Body.String()
		require.Contains(t, body, "Metadata search is not responding", "the first source's failure, in the keys' order")
		requireTag(t, body, `data-action="retry-search"`, `hx-get="/library/comics/add/search?q=saga"`)

		search, _ = recordingSearch(nil, map[string]error{"comicvine": errors.New("comicvine: 503"), "mangadex": errors.New("mangadex: 502")})
		srv, _ = addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body = get(t, srv, "/library/comics/add/search?q=saga").Body.String()
		require.Contains(t, body, "Metadata search failed: comicvine: 503")
	})

	// talos, 2026-12-13, a search for "hellblazer": first with no ComicVine
	// provider, then with ComicVine's limiter turning the search away, the
	// one source that answered was MangaDex, with nothing, and the page said
	// "No matches". An empty answer never hides a source that was not heard.
	none := schema.MetadataResponse{Kind: commonv1.MediaKindComic, Provider: "mangadex"}

	t.Run("an empty answer names the source that was not searched", func(t *testing.T) {
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"comicvine": noComicVine, "mangadex": none}, nil)
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=hellblazer").Body.String()
		require.Contains(t, body, "No Results for “hellblazer”")
		requireTag(t, body, `data-unsearched="ComicVine"`)
		require.Regexp(t, `ComicVine was not searched[^<]*<a href="/settings"`, body)
		require.NotContains(t, body, `role="alert"`)
		requireThemedComponents(t, "/library/comics/add/search", `<div id="page-body">`+body)
	})

	t.Run("an empty answer shows the source that was turned away", func(t *testing.T) {
		// The gateway's answer as talos's ui logged it.
		refused := schema.MetadataResponse{Kind: commonv1.MediaKindComic, Error: "metadata: every comic search provider failed: comicvine: " +
			"metadata: the rate limiter cannot admit the call before the deadline: rate: Wait(n=1) would exceed context deadline"}
		require.Contains(t, refused.Error, metadata.ErrLimiterRefused.Error(), "the sentinel's text is what the page reads")
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"comicvine": refused, "mangadex": none}, nil)
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=hellblazer").Body.String()
		require.Contains(t, body, "ComicVine is at its request limit")
		requireTag(t, body, `data-action="retry-search"`, `hx-get="/library/comics/add/search?q=hellblazer"`)
		require.NotContains(t, body, "No matches")

		// With hits from the other source the refused one is still skipped.
		search, _ = recordingSearch(map[string]schema.MetadataResponse{"comicvine": refused, "mangadex": mangaDex}, nil)
		srv, _ = addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body = get(t, srv, "/library/comics/add/search?q=berserk").Body.String()
		requireTag(t, body, `data-add-hit="801513ba"`)
		require.NotContains(t, body, "request limit")
	})

	t.Run("an empty answer shows the source that failed", func(t *testing.T) {
		search, _ := recordingSearch(map[string]schema.MetadataResponse{"mangadex": none}, map[string]error{"comicvine": errors.New("comicvine: 503")})
		srv, _ := addServerWith(t, search, nil, comicsRoot, cbzProfile)
		body := get(t, srv, "/library/comics/add/search?q=hellblazer").Body.String()
		require.Contains(t, body, "Metadata search failed: comicvine: 503")
		require.NotContains(t, body, "No matches")
	})
}

// anAuthor is an Author of ns the gateway has named.
func anAuthor(ns, name, metadataName string) *catalogv1.Author {
	return &catalogv1.Author{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1.AuthorSpec{OpenLibraryID: "OL79034A", RootFolderRef: "books", QualityProfileRef: "ebook"},
		Status:     catalogv1.AuthorStatus{Metadata: &catalogv1.AuthorMetadata{Name: metadataName}},
	}
}

// An audiobook hit shows its authors, narrators and release date (design
// §9.5), and its form carries the first author's name and ASIN, which the
// add resolves to the Author it links (D11, §5.6): the Author of the root's
// namespace whose name is the hit's author's -- through release.TitleNorm,
// so case and punctuation do not part them -- is spec.authorRef, beside the
// form's search as spec.addOptions.searchForMissing. The author is also
// looked up by ASIN through the bound MetadataLookup, in the form's region,
// and the name it answers matches as a second rendering of the same person;
// an author the lookup has no page for, a lookup that fails, answers an
// error or no name, a lookup's name no Author carries and a ui with no
// lookup bound leave the hit's own name to decide (the design links by name
// alone), and an author with no ASIN asks no lookup. The candidates are the
// Authors of the audiobook's own root folder (2026-12-13), and the one
// known by the hit's Audible id is linked by it, no name read. No Author or
// two of the name, the two names naming different Authors, another
// namespace's Author, another root folder's and a hit naming no author link
// none; none of it fails the add, and a form AddItem refuses spends no
// lookup.
func TestAddAudiobooksShowThePeopleAndLinkTheAuthor(t *testing.T) {
	dune := `{"ids":{"asin":"B002V1OF70"},"title":"Dune","year":2008,"releaseDate":"2008-08-12T00:00:00Z","publisher":"Macmillan Audio",` +
		`"authors":[{"name":"Frank Herbert","asin":"B000AP9A6K"},{"name":"Somebody Else","asin":"B0ELSE"}],"narrators":["Scott Brick","Orlagh Cassidy"]}`
	search := hits(mediakind.Audiobook, dune)
	// The Authors of the audiobooks root, which are the candidates; one of
	// the books root is none, though it is the same person.
	audio := func(a *catalogv1.Author) *catalogv1.Author {
		a.Spec.RootFolderRef = audiobooksRoot.Name
		return a
	}
	herbert := audio(anAuthor("media", "frank-herbert-x", "Frank Herbert"))
	ofBooks := anAuthor("media", "frank-herbert-of-books", "Frank Herbert")
	elsewhere := audio(anAuthor("other", "frank-herbert-other", "Frank Herbert"))
	unnamed := audio(anAuthor("media", "unnamed-x", ""))
	namesake := audio(anAuthor("media", "frank-herbert-ii", "Frank  Herbert."))
	brian := audio(anAuthor("media", "brian-herbert-x", "Brian Herbert"))
	// The Author the Audiobook controller files an Audible author's
	// audiobooks under: known by the ASIN, whatever its name reads.
	byASIN := audio(anAuthor("media", "f-herbert-audible", "F. Herbert"))
	byASIN.Spec.OpenLibraryID, byASIN.Spec.ASIN = "", "B000AP9A6K"

	type lookupCall struct {
		mu    sync.Mutex
		asked []schema.MetadataRequest
	}
	lookupAnswering := func(calls *lookupCall, resp schema.MetadataResponse, err error) ui.MetadataLookup {
		return func(_ context.Context, req schema.MetadataRequest) (schema.MetadataResponse, error) {
			calls.mu.Lock()
			defer calls.mu.Unlock()
			calls.asked = append(calls.asked, req)
			return resp, err
		}
	}
	// answering is the gateway's author answer naming the ASIN's author name.
	answering := func(name string) schema.MetadataResponse {
		return schema.MetadataResponse{
			Kind: commonv1.MediaKindAuthor, Provider: "audnexus", IDs: map[string]string{"asin": "B000AP9A6K"},
			Result: []byte(`{"ids":{"asin":"B000AP9A6K"},"name":"` + name + `","genres":["Science Fiction & Fantasy"]}`),
		}
	}
	found := answering("frank herbert")
	form := url.Values{
		"title": {"Dune"}, "id": {"B002V1OF70"}, "rootFolder": {"media/audiobooks"}, "qualityProfile": {"m4b"},
		"region": {"uk"}, "monitored": {"false", "true"}, "searchOnAdd": {"false", "true"},
		"authorName": {"Frank Herbert"}, "authorASIN": {"B000AP9A6K"},
	}
	name := names.Audiobook("Dune", "B002V1OF70")
	added := func(t *testing.T, c client.Client) catalogv1.Audiobook {
		t.Helper()
		var ab catalogv1.Audiobook
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &ab))
		return ab
	}

	t.Run("the hit's people and the linked author", func(t *testing.T) {
		calls := &lookupCall{}
		srv, c := addServerOpts(t, search, lookupAnswering(calls, found, nil), nil, audiobooksRoot, m4bProfile, herbert, ofBooks, elsewhere, unnamed)
		body := get(t, srv, "/library/audiobooks/add/search?q=dune").Body.String()
		require.Regexp(t, `data-hit-authors[^>]*>\s*by Frank Herbert, Somebody Else`, body)
		require.Regexp(t, `data-hit-narrators[^>]*>\s*narrated by Scott Brick, Orlagh Cassidy`, body)
		require.Regexp(t, `data-hit-release[^>]*>\s*12 Aug 2008`, body)
		require.NotContains(t, body, ">2008<", "the release date stands in for the bare year")
		require.Regexp(t, `data-hit-publisher[^>]*>\s*Macmillan Audio`, body)
		requireTag(t, body, `name="authorName"`, `value="Frank Herbert"`)
		requireTag(t, body, `name="authorASIN"`, `value="B000AP9A6K"`)
		require.NotContains(t, body, "B0ELSE", "only the first author rides the form")
		requireThemedComponents(t, "/library/audiobooks/add/search", `<div id="page-body">`+body)

		rec := post(t, srv, "/library/audiobooks/add", form)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		require.Equal(t, "/library/media/audiobook/"+name, rec.Header().Get("Location"))
		ab := added(t, c)
		require.NotNil(t, ab.Spec.AuthorRef, "the Author of the root folder whose name the lookup answered; the one of the books root is no second match")
		require.Equal(t, "frank-herbert-x", *ab.Spec.AuthorRef)
		require.True(t, *ab.Spec.AddOptions.SearchForMissing, "the form's search checkbox is spec.addOptions.searchForMissing")
		require.Equal(t, catalogv1.AudiobookRegionUK, ab.Spec.Region)
		require.Equal(t, []schema.MetadataRequest{{Kind: commonv1.MediaKindAuthor, IDs: map[string]string{"asin": "B000AP9A6K", "region": "uk"}}}, calls.asked,
			"one lookup, Kind author by ASIN in the form's region")
	})

	for tc, want := range map[string]struct {
		lookup ui.MetadataLookup
		objs   []client.Object
		ref    string // the Author linked; "" for none
	}{
		// The hit's own name decides where the lookup gives none (§5.6).
		"an author the provider has no page for": {lookup: lookupAnswering(&lookupCall{}, schema.MetadataResponse{Error: metadata.ErrNotFound.Error()}, nil), objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		"a lookup that fails":                    {lookup: lookupAnswering(&lookupCall{}, schema.MetadataResponse{}, errors.New("natsbus: timeout")), objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		"a lookup answering an error":            {lookup: lookupAnswering(&lookupCall{}, schema.MetadataResponse{Error: "metadata: no audiobook author metadata provider is configured"}, nil), objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		"a lookup answering no name":             {lookup: lookupAnswering(&lookupCall{}, schema.MetadataResponse{Result: []byte(`{"ids":{"asin":"B000AP9A6K"}}`)}, nil), objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		"a lookup's name no Author carries":      {lookup: lookupAnswering(&lookupCall{}, answering("Frank Patrick Herbert"), nil), objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		"no lookup bound":                        {lookup: nil, objs: []client.Object{herbert}, ref: "frank-herbert-x"},
		// Never a guess.
		"no Author of the name":                  {lookup: lookupAnswering(&lookupCall{}, found, nil), objs: []client.Object{unnamed}},
		"two Authors of the name":                {lookup: lookupAnswering(&lookupCall{}, found, nil), objs: []client.Object{herbert, namesake}},
		"the two names naming different Authors": {lookup: lookupAnswering(&lookupCall{}, answering("Brian Herbert"), nil), objs: []client.Object{herbert, brian}},
		"another namespace's Author":             {lookup: lookupAnswering(&lookupCall{}, found, nil), objs: []client.Object{elsewhere}},
		"an Author of another root folder":       {lookup: lookupAnswering(&lookupCall{}, found, nil), objs: []client.Object{ofBooks}},
	} {
		t.Run(tc, func(t *testing.T) {
			objs := append([]client.Object{audiobooksRoot, m4bProfile}, want.objs...)
			srv, c := addServerOpts(t, search, want.lookup, nil, objs...)
			rec := post(t, srv, "/library/audiobooks/add", form)
			require.Equal(t, http.StatusSeeOther, rec.Code, "the add never fails for its author link: %s", rec.Body.String())
			ab := added(t, c)
			if want.ref == "" {
				require.Nil(t, ab.Spec.AuthorRef, "no authorRef at all, not an empty one")
			} else {
				require.NotNil(t, ab.Spec.AuthorRef, "the Author of the hit's author's name")
				require.Equal(t, want.ref, *ab.Spec.AuthorRef)
			}
			require.True(t, *ab.Spec.AddOptions.SearchForMissing)
		})
	}

	t.Run("the Author of the hit's Audible id links by it and asks no lookup", func(t *testing.T) {
		calls := &lookupCall{}
		srv, c := addServerOpts(t, search, lookupAnswering(calls, found, nil), nil, audiobooksRoot, m4bProfile, herbert, byASIN)
		rec := post(t, srv, "/library/audiobooks/add", form)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		ab := added(t, c)
		require.NotNil(t, ab.Spec.AuthorRef)
		require.Equal(t, "f-herbert-audible", *ab.Spec.AuthorRef, "the id names the person; the Author of the name is another")
		require.Empty(t, calls.asked, "an Author known by the ASIN needs no name")
	})

	t.Run("an author without an Audible page links by name and asks no lookup", func(t *testing.T) {
		calls := &lookupCall{}
		srv, c := addServerOpts(t, search, lookupAnswering(calls, found, nil), nil, audiobooksRoot, m4bProfile, herbert)
		named := url.Values{}
		for k, v := range form {
			named[k] = v
		}
		named["authorASIN"] = []string{""}
		rec := post(t, srv, "/library/audiobooks/add", named)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		ab := added(t, c)
		require.NotNil(t, ab.Spec.AuthorRef)
		require.Equal(t, "frank-herbert-x", *ab.Spec.AuthorRef)
		require.Empty(t, calls.asked, "no ASIN, no lookup")
	})

	t.Run("a hit naming no author asks no lookup", func(t *testing.T) {
		calls := &lookupCall{}
		srv, c := addServerOpts(t, search, lookupAnswering(calls, found, nil), nil, audiobooksRoot, m4bProfile, herbert)
		plain := url.Values{}
		for k, v := range form {
			if k != "authorName" && k != "authorASIN" {
				plain[k] = v
			}
		}
		rec := post(t, srv, "/library/audiobooks/add", plain)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		require.Nil(t, added(t, c).Spec.AuthorRef)
		require.Empty(t, calls.asked)
	})

	t.Run("a rejected add keeps the author on the form and spends no lookup", func(t *testing.T) {
		calls := &lookupCall{}
		srv, _ := addServerOpts(t, search, lookupAnswering(calls, found, nil), nil, audiobooksRoot, m4bProfile, herbert)
		bad := url.Values{}
		for k, v := range form {
			bad[k] = v
		}
		bad["qualityProfile"] = []string{""}
		bad["q"] = []string{"dune"}
		rec := post(t, srv, "/library/audiobooks/add", bad)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		body := rec.Body.String()
		requireTag(t, body, `name="authorName"`, `value="Frank Herbert"`)
		requireTag(t, body, `name="authorASIN"`, `value="B000AP9A6K"`)
		require.Empty(t, calls.asked, "a form AddItem refuses is refused before the author lookup")
	})
}

// TV and Anime each add a Series to the folders that are theirs (anime
// library design, 2026-11-25, §5). Anime's page offers the anime roots and
// no series type, and what it adds is anime; TV's offers the other series
// folders and the two types a TV series has, and refuses a hand-made post
// of the third: an anime is added on Anime, or on TV as a standard series,
// which its metadata then moves.
func TestTVAndAnimeAddASeriesToTheirOwnFolders(t *testing.T) {
	animeRoot := &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "anime", Namespace: "media"},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/anime", Kind: catalogv1.RootFolderKindSeries},
	}
	animeRoot.Spec.Defaults.SeriesType = catalogv1.SeriesTypeAnime
	hit := `{"IDs":{"tvdb":"424536"},"Title":"Frieren","Year":2023}`
	srv, c := addServer(t, hits(mediakind.Series, hit), tvRoot, animeRoot, hdProfile)

	anime := get(t, srv, "/library/anime/add/search?q=frieren").Body.String()
	require.Contains(t, anime, "Frieren", "the same search as TV's: a series by its TVDB id")
	require.Contains(t, anime, `data-templ-value="media/anime"`)
	require.NotContains(t, anime, `data-templ-value="media/tv"`, "the TV root is not Anime's to add to")
	require.NotContains(t, anime, "Series Type", "under an anime root a series is anime: nothing to choose")
	tv := get(t, srv, "/library/tv/add/search?q=frieren").Body.String()
	require.Contains(t, tv, `data-templ-value="media/tv"`)
	require.NotContains(t, tv, `data-templ-value="media/anime"`)
	require.Contains(t, tv, "Series Type")
	require.Contains(t, tv, `data-templ-value="daily"`)
	require.NotContains(t, tv, `data-templ-value="anime"`, "TV offers standard and daily")

	form := func(root, seriesType string) url.Values {
		v := url.Values{
			"title": {"Frieren"}, "id": {"424536"}, "rootFolder": {root}, "qualityProfile": {"hd"},
			"monitored": {"false", "true"}, "monitor": {"unmonitorSpecials"}, "monitorNewItems": {"all"},
			"seasonFolder": {"false", "true"}, "searchOnAdd": {"false", "true"},
		}
		if seriesType != "" {
			v.Set("seriesType", seriesType)
		}
		return v
	}
	name := names.Series("Frieren", 424536)
	get := func() catalogv1.Series {
		var s catalogv1.Series
		require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &s))
		return s
	}

	// The wrong tab's folder is not one the page offered.
	require.Equal(t, http.StatusBadRequest, post(t, srv, "/library/anime/add", form("media/tv", "")).Code)
	require.Equal(t, http.StatusBadRequest, post(t, srv, "/library/tv/add", form("media/anime", "standard")).Code)
	// Nor is anime a TV series' type.
	refused := post(t, srv, "/library/tv/add", form("media/tv", "anime"))
	require.Equal(t, http.StatusBadRequest, refused.Code)
	require.Contains(t, refused.Body.String(), "Anime tab")

	// Anime adds an anime, whatever type a hand-made post names.
	rec := post(t, srv, "/library/anime/add", form("media/anime", "daily"))
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	s := get()
	require.Equal(t, "anime", s.Spec.RootFolderRef)
	require.Equal(t, catalogv1.SeriesTypeAnime, s.Spec.SeriesType)
	require.NoError(t, c.Delete(t.Context(), &s))

	// TV adds it standard, as a watchlist does.
	rec = post(t, srv, "/library/tv/add", form("media/tv", "standard"))
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	s = get()
	require.Equal(t, "tv", s.Spec.RootFolderRef)
	require.Equal(t, catalogv1.SeriesTypeStandard, s.Spec.SeriesType)
}

// htmxGet and htmxPost are what the page's htmx sends: a search typed in
// the box, an Add pressed in a hit's sheet.
func htmxGet(t *testing.T, srv *ui.Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Hx-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func htmxPost(t *testing.T, srv *ui.Server, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Hx-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// TestAddHitsAddOpensASheet: a hit's Add opens an edit sheet of its own,
// never a collapsible that reflows the grid (the designer's ruling
// R2-overlay-B3, 2026-12-08): "Cancel | Add Movie | Add" over the hit's
// title and year, its form posting with htmx into its own error slot, the
// pop-ups in one group and the booleans as switch rows in another.
func TestAddHitsAddOpensASheet(t *testing.T) {
	srv, _ := addServer(t, hits(mediakind.Movie,
		`{"ids":{"tmdb":"1"},"title":"Alien Autopsy","year":2006}`,
		`{"ids":{"tmdb":"2"},"title":"Alien","year":1979}`,
	), moviesRoot, hdProfile)
	body := get(t, srv, "/library/movies/add/search?q=alien").Body.String()
	require.NotContains(t, body, `data-slot="collapsible"`, "an opened hit is a sheet, not a collapsible")
	require.NotContains(t, body, `data-add-bar`)
	for _, id := range []string{"1", "2"} {
		form := requireTag(t, body, `id="add-form-`+id+`"`, `method="post"`, `hx-post="/library/movies/add"`,
			`hx-target="#add-error-`+id+`"`, `hx-swap="innerHTML"`, `hx-disabled-elt="[form=&#39;add-form-`+id+`&#39;]"`, `novalidate`, `data-settings-form`)
		require.NotEmpty(t, form)
		requireTag(t, body, `id="add-`+id+`"`, `data-slot="dialog-content"`, `data-sheet="edit"`, `data-form-dialog="sm"`, `data-templ-disable-pointer-dismissal="true"`)
		requireTag(t, body, `data-templ-controls="add-`+id+`"`, `data-add-open`, `data-slot="dialog-trigger"`)
		requireTag(t, body, `form="add-form-`+id+`"`, `type="submit"`, `data-action="add"`)
		// The error slot is the body's first row, empty until a refusal.
		require.Regexp(t, `<form[^>]*id="add-form-`+id+`"[^>]*>\s*<div id="add-error-`+id+`"[^>]*data-failed-template="add-failed"[^>]*>\s*</div>`, body)
	}
	require.Contains(t, body, "Add Movie")
	require.Contains(t, body, "Alien Autopsy · 2006", "the subtitle is the hit and its year")
	require.Contains(t, body, `<span data-verb-busy>Adding…</span>`)
	require.NotContains(t, body, `data-slot="checkbox"`, "a boolean is a switch row (§5.5)")
	at := strings.Index(body, `id="add-monitored-1"`)
	require.Positive(t, at)
	require.Contains(t, body[max(0, at-2000):at], `data-slot="switch"`, "Monitored is a switch")
	for _, label := range []string{"Root Folder", "Quality Profile", "Minimum Availability", "Start Search for Missing"} {
		require.Contains(t, body, label, "labels are title case, as the other sheets'")
	}
	require.Equal(t, 2*2, strings.Count(body, "data-sheet-group>"), "two groups in each sheet: the pop-ups, then the switches")
}

// TestAddSearchAsksNoProviderForAnEmptyOrShortQuery: an emptied field is
// the page's own start again (R1-add-flow-7), and so is one character
// (R5-add-flow-3: no "Type at least two characters." line); neither asks a
// provider, and the field sends neither (its trigger's filter). The query
// rides the page's URL (R1-add-flow-6).
func TestAddSearchAsksNoProviderForAnEmptyOrShortQuery(t *testing.T) {
	never := func(context.Context, schema.MetadataRequest) (schema.MetadataResponse, error) {
		t.Error("a provider was asked for a query under two characters")
		return schema.MetadataResponse{}, nil
	}
	srv, _ := addServer(t, never, moviesRoot, hdProfile)
	for _, q := range []string{"", "%20%20"} {
		rec := htmxGet(t, srv, "/library/movies/add/search?q="+q)
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "data-add-start", "an empty query is the page's empty state")
		require.Contains(t, rec.Body.String(), "Find a Movie")
		require.NotContains(t, rec.Body.String(), "Type at least two characters.")
		require.Equal(t, "/library/movies/add", rec.Header().Get("Hx-Replace-Url"))
	}
	rec := htmxGet(t, srv, "/library/movies/add/search?q=c")
	require.Contains(t, rec.Body.String(), "data-add-start", "one character is the start again")
	require.NotContains(t, rec.Body.String(), "Type at least two characters.")
	require.NotContains(t, rec.Body.String(), "data-add-prompt")
	require.Equal(t, "/library/movies/add?q=c", rec.Header().Get("Hx-Replace-Url"))

	// The field asks only from two characters, and the page's results hold
	// the invitation before any answer, so one character changes nothing.
	page := get(t, srv, "/library/movies/add?q=c").Body.String()
	field := requireTag(t, page, `placeholder="Search for a movie by title"`, `name="q"`)
	require.Contains(t, field, `hx-trigger="input[target.value.trim().length&gt;1] changed delay:400ms, search[target.value.trim().length&gt;1]"`, "no load search for one character")
	results := page[strings.Index(page, `id="add-results"`):strings.Index(page, `data-add-invite`)]
	require.Contains(t, results, "data-add-start")
	require.Contains(t, results, "Search by title, then")

	srv, _ = addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	require.Equal(t, "/library/music/add?q=nirvana&folder=Nirvana&root=media%2Fmusic",
		htmxGet(t, srv, "/library/music/add/search?q=nirvana&folder=Nirvana&root=media%2Fmusic").Header().Get("Hx-Replace-Url"),
		"an Unmatched folder's search keeps its folder in the URL")
	require.Empty(t, get(t, srv, "/library/movies/add/search?q=heat").Header().Get("Hx-Replace-Url"), "only htmx's search moves the URL")
}

// TestAddFromTheSheetAnswersHtmx: the sheet's post is told where to go
// (HX-Redirect, the page the plain form's 303 names), or why it was
// refused: the FormError alone, 200, which lands in the sheet's slot with
// the sheet and its choices kept. Without script the 303 and the
// re-rendered page stand as they were.
func TestAddFromTheSheetAnswersHtmx(t *testing.T) {
	srv, _ := addServer(t, hits(mediakind.Movie), moviesRoot, hdProfile)
	form := url.Values{
		"title": {"Fight Club"}, "id": {"550"}, "rootFolder": {"media/movies"}, "qualityProfile": {"hd"},
		"monitored": {"false", "true"}, "monitor": {"movieOnly"}, "minimumAvailability": {"released"}, "searchOnAdd": {"false"},
	}
	rec := htmxPost(t, srv, "/library/movies/add", form)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "/library/media/movie/"+names.Movie("Fight Club", 550), rec.Header().Get("Hx-Redirect"))

	again := htmxPost(t, srv, "/library/movies/add", form)
	require.Equal(t, rec.Header().Get("Hx-Redirect"), again.Header().Get("Hx-Redirect"), "adding it again goes to it")

	form.Set("id", "551")
	form.Set("title", "Fight Club 2")
	form.Set("qualityProfile", "")
	refused := htmxPost(t, srv, "/library/movies/add", form)
	require.Equal(t, http.StatusOK, refused.Code, "htmx swaps no error status")
	require.Empty(t, refused.Header().Get("Hx-Redirect"))
	body := strings.TrimSpace(refused.Body.String())
	require.True(t, strings.HasPrefix(body, `<div data-form-error`), "the reason alone: %.120s", body)
	require.NotContains(t, body, "<html")
	requireTag(t, body, `data-action-error=`, `data-slot="alert"`)

	plain := post(t, srv, "/library/movies/add", form)
	require.NotEqual(t, http.StatusSeeOther, plain.Code, "the plain form's refusal is the page again")
	require.Contains(t, plain.Body.String(), "<html")
}
