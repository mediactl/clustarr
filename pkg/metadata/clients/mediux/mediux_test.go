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

package mediux_test

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/httpjson"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux/recorded"
)

var fixtures = filepath.Join("..", "..", "..", "..", "test", "data", "metadata", "mediux")

// api is a client on MediUX's API as it answered on 2026-12-30
// (test/data/metadata/mediux). The server fails the test for a request the
// public API does not take: a method but GET, a query string, credentials.
func api(t *testing.T) (*mediux.Client, *recorded.Server) {
	t.Helper()
	srv := recorded.New(t, fixtures)
	return mediux.New(mediux.Config{HTTPClient: srv.Client(), BaseURL: srv.URL, UserAgent: "clustarr/test", Limiter: rate.NewLimiter(rate.Inf, 1)}), srv
}

// on is a client on a handler of the test's own.
func on(t *testing.T, h http.HandlerFunc) *mediux.Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return mediux.New(mediux.Config{HTTPClient: srv.Client(), BaseURL: srv.URL, Limiter: rate.NewLimiter(rate.Inf, 1)})
}

func setOf(t *testing.T, show *mediux.Show, id string) mediux.ShowSet {
	t.Helper()
	i := slices.IndexFunc(show.Sets, func(s mediux.ShowSet) bool { return s.ID == id })
	require.GreaterOrEqual(t, i, 0, "set %s", id)
	return show.Sets[i]
}

func TestATheTVDBIdMapsToTheShowsTMDBId(t *testing.T) {
	c, srv := api(t)
	id, err := c.ShowByTVDB(context.Background(), "384541")
	require.NoError(t, err)
	require.Equal(t, "105248", id, "Cyberpunk: Edgerunners")
	require.Equal(t, []string{"/shows/tvdb/384541", "/shows/105248"}, srv.Paths(), "the lookup, and the show it redirects to")
	_, err = c.ShowByTVDB(context.Background(), "1")
	require.ErrorIs(t, err, metadata.ErrNotFound)
}

// A show costs the lookup, its sets, its own images and one request a
// season, whatever the number of its sets, and no URL is asked for twice:
// MediUX limits a URL asked again.
func TestAShowsSetsAreReadWithTheirSeasonsAndEpisodes(t *testing.T) {
	c, srv := api(t)
	show, err := c.ShowSets(context.Background(), "105248")
	require.NoError(t, err)
	require.Equal(t, []string{
		"/shows/tmdb/105248", "/shows/105248", "/shows/105248/sets", "/shows/105248/assets",
		"/seasons/154580/assets", "/seasons/547653/assets",
	}, srv.Paths())
	assert.Equal(t, "105248", show.ID)
	assert.Equal(t, "Cyberpunk: Edgerunners", show.Title)
	assert.Equal(t, "105248", show.TMDBID)
	assert.Equal(t, "384541", show.TVDBID)
	assert.Equal(t, "tt12590266", show.IMDBID)
	require.Len(t, show.Sets, 14)
	assert.Equal(t, "28733", show.Sets[0].ID, "in the order MediUX lists them")

	sharivari := setOf(t, show, "41471")
	assert.Equal(t, "sharivari", sharivari.Creator.Username)
	assert.Equal(t, "Set #41471", sharivari.Title)
	assert.Equal(t, 1640, sharivari.Downloads)
	assert.Equal(t, time.Date(2026, 10, 20, 6, 58, 4, 0, time.UTC), sharivari.Updated.UTC())
	require.NotNil(t, sharivari.Poster)
	assert.Equal(t, "ea39f814-5cc8-4f3b-91dc-891e4c681cf3", sharivari.Poster.ID)
	assert.Equal(t, "webp", sharivari.Poster.Extension)
	assert.Equal(t, "en", sharivari.Poster.Language, "a language is its code now")
	require.NotNil(t, sharivari.Backdrop)
	assert.Nil(t, sharivari.Logo)
	require.Len(t, sharivari.SeasonPosters, 2)
	assert.Equal(t, []int32{1, 2}, []int32{sharivari.SeasonPosters[0].Season, sharivari.SeasonPosters[1].Season})
	require.Len(t, sharivari.Titlecards, 20)
	assert.True(t, slices.ContainsFunc(sharivari.Titlecards, func(c mediux.Titlecard) bool { return c.Season == 2 && c.Episode == 10 }), "S02E10's titlecard")

	cards := setOf(t, show, "61211")
	assert.Nil(t, cards.Poster, "a set of titlecards alone is a set")
	assert.Len(t, cards.Titlecards, 20)
	half := setOf(t, show, "8776")
	assert.Len(t, half.SeasonPosters, 1, "a set made before the second season")
	assert.Len(t, half.Titlecards, 10)
}

// The route of one set and the routes of a show's images describe a set
// the same: each is read by its own decoder, and they agree.
func TestOneSetIsWhatItsShowsImagesSayOfIt(t *testing.T) {
	c, srv := api(t)
	show, err := c.ShowSets(context.Background(), "105248")
	require.NoError(t, err)
	srv.Reset()
	one, err := c.ShowSet(context.Background(), "41471")
	require.NoError(t, err)
	require.Equal(t, []string{"/show-set/41471"}, srv.Paths())
	listed := setOf(t, show, "41471")
	byEpisode := func(a, b mediux.Titlecard) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	}
	slices.SortFunc(listed.Titlecards, byEpisode)
	slices.SortFunc(one.Titlecards, byEpisode)
	require.Equal(t, listed, *one)
}

func TestAShowMediUXDoesNotHaveIsNotFound(t *testing.T) {
	c, srv := api(t)
	_, err := c.ShowSets(context.Background(), "999999999")
	require.ErrorIs(t, err, metadata.ErrNotFound)
	require.Equal(t, []string{"/shows/tmdb/999999999"}, srv.Paths(), "the lookup's 404 is the whole question")

	srv.Reset()
	for _, id := range []string{"", "tt12590266", "105248/sets", "1 OR 1"} {
		_, err = c.ShowSets(context.Background(), id)
		require.ErrorIs(t, err, metadata.ErrNotFound, id)
		_, err = c.ShowSet(context.Background(), id)
		require.ErrorIs(t, err, metadata.ErrNotFound, id)
		_, err = c.MovieSet(context.Background(), id)
		require.ErrorIs(t, err, metadata.ErrNotFound, id)
		_, err = c.CollectionSets(context.Background(), id)
		require.ErrorIs(t, err, metadata.ErrNotFound, id)
	}
	require.Empty(t, srv.Paths(), "an id that is not digits is never put in a path")
}

// A show with no sets is NotFound from its list alone: its other routes
// then have only the images of no set.
func TestAShowWithNoSetsIsNotFoundWithoutAskingForItsImages(t *testing.T) {
	c, srv := api(t)
	srv.Change("/shows/105248/sets", func([]byte) []byte { return []byte(`{"data":[]}`) })
	_, err := c.ShowSets(context.Background(), "105248")
	require.ErrorIs(t, err, metadata.ErrNotFound)
	require.Equal(t, []string{"/shows/tmdb/105248", "/shows/105248", "/shows/105248/sets"}, srv.Paths())
}

// MediUX had no set with a logo among the eleven titles asked on
// 2026-12-30 (the fixtures' README): the one logo it answered is Breaking
// Bad's, an image of no set. Here that entry is put into the show's
// recorded images twice, as it came and as set 41471's, so the set's own
// logo is read and the other, which is no set's, is not.
func TestASetsLogoIsReadAndALogoOfNoSetIsNot(t *testing.T) {
	c, srv := api(t)
	raw, err := os.ReadFile(filepath.Join(fixtures, "logo_of_no_set_1396.json"))
	require.NoError(t, err)
	srv.Change("/shows/105248/assets", func(b []byte) []byte {
		var body struct {
			Data map[string][]map[string]any `json:"data"`
		}
		require.NoError(t, json.Unmarshal(b, &body))
		require.Empty(t, body.Data["logos"], "the recorded show has no logo")
		var loose, owned map[string]any
		require.NoError(t, json.Unmarshal(raw, &loose))
		require.NoError(t, json.Unmarshal(raw, &owned))
		require.Nil(t, loose["set"], "as recorded, it is an image of no set")
		owned["set"] = map[string]any{"kind": "showSet", "id": 41471}
		body.Data["logos"] = []map[string]any{loose, owned}
		out, err := json.Marshal(body)
		require.NoError(t, err)
		return out
	})
	show, err := c.ShowSets(context.Background(), "105248")
	require.NoError(t, err)
	require.Len(t, show.Sets, 14, "the logo of no set made no set")
	for _, s := range show.Sets {
		if s.ID == "41471" {
			require.NotNil(t, s.Logo)
			assert.Equal(t, "a779f288-996c-4ef7-ae00-de6b8437c428", s.Logo.ID)
			assert.Equal(t, "png", s.Logo.Extension)
			continue
		}
		assert.Nil(t, s.Logo, "set %s", s.ID)
	}
}

// An image's address is built from its id on MediUX's image host: the
// JPEG copy by default, the original with its extension when the provider
// asks for originals, and always for a logo, which has no copy.
func TestAnImagesURLIsItsCopyOrItsOriginal(t *testing.T) {
	c, _ := api(t)
	set, err := c.ShowSet(context.Background(), "41471")
	require.NoError(t, err)
	poster := *set.Poster
	assert.Equal(t, "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg", c.ImageURL(poster, mediux.SlotPoster))
	assert.Equal(t, "https://img.mediux.io/assets/original/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.webp", mediux.ImageURL(poster, mediux.SlotPoster, mediux.QualityOriginal))
	assert.Equal(t, "https://img.mediux.io/assets/original/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.webp", c.ImageURL(poster, mediux.SlotLogo), "a logo has no JPEG copy")
	assert.Equal(t, "https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg",
		mediux.ImageURL(mediux.File{ID: "EA39F814-5CC8-4F3B-91DC-891E4C681CF3"}, mediux.SlotPoster, mediux.QualityOriginal),
		"an original's address needs its extension; a file that names none is its copy's")
	for _, u := range []string{c.ImageURL(poster, mediux.SlotPoster), c.ImageURL(poster, mediux.SlotLogo)} {
		at, rewritten := metadata.MediUXAssetURL(u)
		assert.False(t, rewritten, "%s is where the image is, and the fetcher's rewrite of retired links leaves it", u)
		assert.Equal(t, u, at)
	}
	assert.Equal(t, "https://mediux.io/sets/41471", mediux.SetURL("41471"), "the page is mediux.io/sets, the same path for every kind")
}

func TestAFilmsSetsAreRead(t *testing.T) {
	c, srv := api(t)
	m, err := c.MovieSets(context.Background(), "328387")
	require.NoError(t, err)
	require.Equal(t, []string{"/movies/tmdb/328387", "/movies/328387", "/movies/328387/sets", "/movies/328387/assets"}, srv.Paths())
	assert.Equal(t, "Nerve", m.Title)
	assert.Equal(t, "328387", m.TMDBID)
	assert.Equal(t, "tt3531824", m.IMDBID)
	assert.Empty(t, m.CollectionID, "a film in no collection")
	assert.Empty(t, m.CollectionSets)
	require.Len(t, m.Sets, 5)
	assert.Equal(t, "63539", m.Sets[0].ID)
	last := m.Sets[4]
	assert.Equal(t, "17344", last.ID)
	assert.Equal(t, "CmdrRiker", last.Creator.Username)
	require.NotNil(t, last.Poster)
	assert.Equal(t, "e5d104de-4f53-49df-b984-07fc5d70eabb", last.Poster.ID)
	assert.Equal(t, "png", last.Poster.Extension)
	assert.Nil(t, last.Backdrop)
	assert.NotNil(t, m.Sets[1].Backdrop, "sexten's set has a backdrop")
}

// A film's images in its collection's sets come with its own: The Matrix
// has one set of its own and a poster in fifteen sets of its collection,
// one of them a backdrop too. The film's routes say whose each image is;
// the collection's list, one request for all its films, says how often
// each set was taken.
func TestAFilmsImagesInCollectionSetsAreReadAndRankedByTheCollectionsList(t *testing.T) {
	c, srv := api(t)
	m, err := c.MovieSets(context.Background(), "603")
	require.NoError(t, err)
	require.Equal(t, []string{"/movies/tmdb/603", "/movies/603", "/movies/603/sets", "/movies/603/assets"}, srv.Paths())
	assert.Equal(t, "2344", m.CollectionID)
	require.Len(t, m.Sets, 1)
	assert.Equal(t, "28860", m.Sets[0].ID)
	assert.Equal(t, 32, m.Sets[0].Downloads)
	require.Len(t, m.CollectionSets, 15)
	first := m.CollectionSets[0]
	assert.Equal(t, "53527", first.ID)
	assert.Equal(t, "willtong93", first.Creator.Username, "the image names its creator")
	assert.NotNil(t, first.Poster)
	assert.Zero(t, first.Downloads, "the film's routes do not count a collection set's downloads")
	assert.Empty(t, first.Title)

	srv.Reset()
	col, err := c.CollectionSets(context.Background(), m.CollectionID)
	require.NoError(t, err)
	require.Equal(t, []string{"/collections/2344/sets"}, srv.Paths())
	require.Len(t, col.Sets, 16)
	ranked := m.WithCollection(col)
	assert.Zero(t, m.CollectionSets[0].Downloads, "the film as read is not changed")
	require.Len(t, ranked.CollectionSets, 15)
	assert.Equal(t, 205, ranked.CollectionSets[0].Downloads)
	assert.Equal(t, "Clean Version Set", ranked.CollectionSets[0].Title, "and what it is called")
	i := slices.IndexFunc(ranked.CollectionSets, func(s mediux.MovieSet) bool { return s.ID == "14690" })
	require.GreaterOrEqual(t, i, 0)
	assert.Equal(t, 802, ranked.CollectionSets[i].Downloads, "tallinex's is the most taken")
	assert.Equal(t, m.CollectionSets[i].Poster, ranked.CollectionSets[i].Poster, "the images stay the film's")

	b, err := json.Marshal(ranked)
	require.NoError(t, err)
	var back mediux.Movie
	require.NoError(t, json.Unmarshal(b, &back))
	require.Equal(t, *ranked, back, "the cache keeps a film whole")
}

func TestOneFilmSetIsRead(t *testing.T) {
	c, _ := api(t)
	set, err := c.MovieSet(context.Background(), "28860")
	require.NoError(t, err)
	assert.Equal(t, "28860", set.ID)
	assert.Equal(t, "r3draid3r04", set.Creator.Username)
	assert.Equal(t, 32, set.Downloads)
	require.NotNil(t, set.Poster)
	assert.Equal(t, "52ba1706-9d5d-48b8-bdd7-4e9e467d5f98", set.Poster.ID)
	assert.Equal(t, "png", set.Poster.Extension)
	require.NotNil(t, set.Backdrop)
	assert.Nil(t, set.Logo)
	_, err = c.MovieSet(context.Background(), "41471")
	require.ErrorIs(t, err, metadata.ErrNotFound, "a show set's id is no film set")
}

// A lookup answers 302. net/http follows it; an HTTP client told not to
// follow redirects is followed by this client, within the API's host.
func TestALookupIsFollowedByAClientThatFollowsNoRedirects(t *testing.T) {
	srv := recorded.New(t, fixtures)
	hc := srv.Client()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c := mediux.New(mediux.Config{HTTPClient: hc, BaseURL: srv.URL, Limiter: rate.NewLimiter(rate.Inf, 1)})
	id, err := c.ShowByTVDB(context.Background(), "384541")
	require.NoError(t, err)
	require.Equal(t, "105248", id)
	require.Equal(t, []string{"/shows/tvdb/384541", "/shows/105248"}, srv.Paths())

	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a redirect off the API's host was followed")
	}))
	defer elsewhere.Close()
	off := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", elsewhere.URL+"/shows/105248")
		w.WriteHeader(http.StatusFound)
	}))
	defer off.Close()
	hc = off.Client()
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c = mediux.New(mediux.Config{HTTPClient: hc, BaseURL: off.URL, Limiter: rate.NewLimiter(rate.Inf, 1)})
	_, err = c.ShowByTVDB(context.Background(), "384541")
	var status *httpjson.StatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, http.StatusFound, status.Code)
}

func TestAStatusIsReadAsMediUXMeansIt(t *testing.T) {
	answer := func(status int, header map[string]string) *mediux.Client {
		return on(t, func(w http.ResponseWriter, _ *http.Request) {
			for k, v := range header {
				w.Header().Set(k, v)
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"data":null,"error":{"code":"x","message":"x"}}`))
		})
	}
	ctx := context.Background()

	_, err := answer(http.StatusGone, nil).ShowSet(ctx, "1")
	require.ErrorIs(t, err, metadata.ErrNotFound, "a set that was removed")
	_, err = answer(http.StatusUnprocessableEntity, nil).ShowSets(ctx, "1")
	require.ErrorIs(t, err, metadata.ErrNotFound, "a title that is not on MediUX")

	var limited *metadata.RateLimitedError
	_, err = answer(http.StatusTooManyRequests, map[string]string{"Retry-After": "10"}).ShowSets(ctx, "1")
	require.ErrorAs(t, err, &limited)
	assert.Equal(t, "mediux", limited.Provider)
	assert.Equal(t, 10*time.Second, limited.RetryAfter, "a URL asked again: MediUX's own limit names its wait")
	_, err = answer(http.StatusTooManyRequests, nil).MovieSets(ctx, "1")
	require.ErrorAs(t, err, &limited)
	assert.Equal(t, mediux.RateLimitWait, limited.RetryAfter, "the network edge's limit names none: ten minutes")

	var status *httpjson.StatusError
	_, err = answer(http.StatusServiceUnavailable, nil).ShowSets(ctx, "1")
	require.ErrorAs(t, err, &status)
	assert.Equal(t, http.StatusServiceUnavailable, status.Code)

	_, err = on(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":null}`)) }).ShowSet(ctx, "1")
	require.ErrorIs(t, err, metadata.ErrDecode, "a 200 with no data is not an answer")
}

// A limit met after the lookup fails the whole answer, so nothing half
// read is kept in the cache as the show's sets.
func TestALimitPartWayFailsTheWholeAnswer(t *testing.T) {
	srv := recorded.New(t, fixtures)
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/seasons/547653/assets" {
			w.Header().Set("Retry-After", "10")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		srv.Config.Handler.ServeHTTP(w, r)
	}))
	defer limited.Close()
	c := mediux.New(mediux.Config{HTTPClient: limited.Client(), BaseURL: limited.URL, Limiter: rate.NewLimiter(rate.Inf, 1)})
	show, err := c.ShowSets(context.Background(), "105248")
	var rl *metadata.RateLimitedError
	require.ErrorAs(t, err, &rl)
	require.Nil(t, show)
}

func TestPingAsksForTheConfiguration(t *testing.T) {
	c, srv := api(t)
	require.NoError(t, c.Ping(context.Background()))
	require.Equal(t, []string{"/config"}, srv.Paths())
	require.Error(t, on(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }).Ping(context.Background()))
}

// A show cached as JSON (mediuxcache) comes back whole: the language, the
// season posters and the titlecards with their season and episode.
func TestAShowRoundTripsThroughJSON(t *testing.T) {
	c, _ := api(t)
	show, err := c.ShowSets(context.Background(), "105248")
	require.NoError(t, err)
	b, err := json.Marshal(show)
	require.NoError(t, err)
	var back mediux.Show
	require.NoError(t, json.Unmarshal(b, &back))
	require.Equal(t, *show, back)
	set := setOf(t, &back, "41471")
	require.Equal(t, "en", set.Poster.Language)
	require.Len(t, set.SeasonPosters, 2)
	require.Len(t, set.Titlecards, 20)
}

// The client sends who it is and no credentials: the public API takes
// none, and MediUX asks an app to name itself.
func TestARequestNamesTheAppAndCarriesNoCredentials(t *testing.T) {
	var agent, auth, accept string
	c := on(t, func(w http.ResponseWriter, r *http.Request) {
		agent, auth, accept = r.Header.Get("User-Agent"), r.Header.Get("Authorization"), r.Header.Get("Accept")
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	require.NoError(t, c.Ping(context.Background()))
	assert.Equal(t, httpjson.DefaultUserAgent, agent)
	assert.Empty(t, auth)
	assert.Equal(t, "application/json", accept)
}
