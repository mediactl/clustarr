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

package tmdb_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb"
)

// recorded serves the fixtures hack/record-metadata-fixtures recorded from
// the live API, keyed by path and the language query parameter, and counts
// the requests it answers.
type recorded struct {
	mu       sync.Mutex
	requests []string
}

func (rec *recorded) client(t *testing.T) *tmdb.Client {
	t.Helper()
	files := map[string]string{
		"/movie/79120|en-US":  "movie-79120.json",
		"/movie/79120|en-GB":  "movie-79120.json",
		"/movie/105|en-US":    "movie-105.json",
		"/movie/372058|en-US": "movie-372058.json",
		"/movie/372058|ja":    "movie-372058-ja.json",
		"/tv/57243|en-US":     "tv-57243.json",
		"/tv/298831|en-US":    "tv-298831.json",
		"/tv/62157|en-US":     "tv-62157.json",
		"/tv/95396|en-US":     "tv-95396.json",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path + "|" + r.URL.Query().Get("language")
		rec.mu.Lock()
		rec.requests = append(rec.requests, key)
		rec.mu.Unlock()
		name, ok := files[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body, err := os.ReadFile("../../../../test/data/metadata/tmdb/" + name)
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	c, err := tmdb.New("test-key", srv.Client(), srv.URL, metadata.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	return c
}

func (rec *recorded) Requests() []string {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return append([]string(nil), rec.requests...)
}

func people(m *metadata.Movie, kind metadata.PersonKind) []metadata.Person {
	var out []metadata.Person
	for _, p := range m.People {
		if p.Kind == kind {
			out = append(out, p)
		}
	}
	return out
}

// TestWeekendGetsItsCertification is the bug the full-metadata spec opened
// with: no Movie ever had a certification. Weekend (2011) is rated 18 in
// the UK and NR in the US; with no region its origin (GB) decides.
func TestWeekendGetsItsCertification(t *testing.T) {
	rec := &recorded{}
	c := rec.client(t)

	m, err := c.Movie(context.Background(), "79120", "")
	require.NoError(t, err)
	assert.Equal(t, "18", m.Certification, "no region: the origin country's rating")
	assert.Equal(t, "GB", m.CertificationCountry, "the chosen rating's own country, which Plex's contentRating prefixes")
	assert.Equal(t, "en", m.Language, "the language the document was fetched in")
	assert.Contains(t, m.Certifications, metadata.Certification{Country: "GB", Rating: "18"})
	assert.Contains(t, m.Certifications, metadata.Certification{Country: "US", Rating: "NR"})

	m, err = c.Movie(context.Background(), "79120", "GB")
	require.NoError(t, err)
	assert.Equal(t, "18", m.Certification)

	m, err = c.WithLocale("en", "US").Movie(context.Background(), "79120", "")
	require.NoError(t, err)
	assert.Equal(t, "NR", m.Certification, "the configured region wins when it has a rating")
	assert.Equal(t, "US", m.CertificationCountry)
}

func TestMovieMapsTheFullMetadataFields(t *testing.T) {
	rec := &recorded{}
	m, err := rec.client(t).Movie(context.Background(), "79120", "")
	require.NoError(t, err)

	assert.Equal(t, "A (sort of) love story between two guys over a cold weekend in October.", m.Tagline)
	assert.Equal(t, []string{"gay club", "one-night stand", "nottingham"}, m.Keywords[:3], "TMDB's keywords, appended to the one request (recorded 2026-10-27)")
	assert.Equal(t, []string{"The Bureau", "Glendale Picture Company", "Synchronicity Films"}, m.Studios[:3])
	assert.Equal(t, []string{"United Kingdom"}, m.Countries)
	assert.False(t, m.Adult)

	cast := people(m, metadata.PersonCast)
	require.Len(t, cast, 16)
	assert.EqualValues(t, 0, cast[0].Order)
	assert.NotEmpty(t, cast[0].Character)
	directors := people(m, metadata.PersonDirector)
	require.NotEmpty(t, directors)
	assert.Equal(t, "Andrew Haigh", directors[0].Name)
	assert.NotEmpty(t, people(m, metadata.PersonWriter))

	require.Len(t, m.Similar, 20)
	for _, s := range m.Similar {
		assert.NotEmpty(t, s.IDs[metadata.KeyTMDB], s.Title)
		assert.True(t, strings.HasPrefix(s.Poster, "https://image.tmdb.org/t/p/w500/"), "a recommendation card shows %s's poster", s.Title)
	}
	assert.Equal(t, []string{"/movie/79120|en-US"}, rec.Requests(),
		"original language en is the configured one: no second call")
}

func TestMovieKeepsLanguageTaggedLogos(t *testing.T) {
	rec := &recorded{}
	m, err := rec.client(t).Movie(context.Background(), "105", "US")
	require.NoError(t, err)
	assert.Equal(t, "PG", m.Certification)
	var logos int
	for _, img := range m.Images {
		if img.Type == metadata.ImageTypeLogo {
			logos++
			assert.NotEmpty(t, img.Language)
		}
	}
	assert.Positive(t, logos)
}

// TestMovieFetchesItsOriginalLanguage: Your Name (2016) is Japanese, so a
// second call in ja brings the original genres and the Japanese images.
func TestMovieFetchesItsOriginalLanguage(t *testing.T) {
	rec := &recorded{}
	m, err := rec.client(t).Movie(context.Background(), "372058", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"/movie/372058|en-US", "/movie/372058|ja"}, rec.Requests())
	assert.Equal(t, []string{"アニメーション", "ロマンス", "ドラマ"}, m.OriginalGenres)
	var ja int
	for _, img := range m.Images {
		if img.Language == "ja" {
			ja++
		}
	}
	assert.Positive(t, ja)
}

// A series comes from TVDB, which has no tagline or keywords; TMDB's tv
// record has both (spec 2026-09-30 §3.4; keywords appended to the one
// request), and the gateway asks for them by the TMDB id the TVDB record
// carries.
func TestSeriesExtrasComeFromTMDBsTVRecord(t *testing.T) {
	rec := &recorded{}
	x, err := rec.client(t).SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "57243"})
	require.NoError(t, err)
	assert.Equal(t, "Space. For all.", x.Tagline)
	assert.Equal(t, []string{"time travel", "time machine", "alien"}, x.Keywords, "recorded 2026-10-27")
	assert.Equal(t, []string{"/tv/57243|en-US"}, rec.Requests())

	x, err = rec.client(t).SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTVDB: "78804"})
	require.NoError(t, err, "no TMDB id: nothing to ask")
	assert.Equal(t, metadata.SeriesExtras{}, x)
}

// A series' age ratings come with its extras, in the same request, with
// the region and origin country they are chosen by (owner, 2026-11-27:
// "Why do many anime series not have a content rating? Can we retrieve
// this from tmdb? e.g. Maria the Virgin Witch"). TheTVDB lists Germany's
// 16+ alone for it; TMDB lists the US's TV-MA and seven more, and not
// Germany's. Recorded 2026-11-27.
func TestSeriesExtrasCarryTheTVRecordsAgeRatings(t *testing.T) {
	rec := &recorded{}
	x, err := rec.client(t).WithLocale("en", "us").SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "62157"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/tv/62157|en-US"}, rec.Requests(), "one request, the one the keywords came in")
	assert.Equal(t, []metadata.Certification{
		{Country: "US", Rating: "TV-MA"},
		{Country: "AT", Rating: "14"},
		{Country: "IE", Rating: "15"},
		{Country: "CH", Rating: "16"},
		{Country: "CA", Rating: "18+"},
		{Country: "TW", Rating: "15+"},
		{Country: "AU", Rating: "MA 15+"},
		{Country: "BR", Rating: "16"},
	}, x.Certifications)
	assert.Equal(t, "US", x.Region)
	assert.Equal(t, "JP", x.OriginCountry)

	// A record recorded before the ratings were asked for has none, and
	// names no region to choose by.
	x, err = rec.client(t).WithLocale("en", "us").SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "57243"})
	require.NoError(t, err)
	assert.Empty(t, x.Certifications)
	assert.Empty(t, x.Region)
	assert.Empty(t, x.OriginCountry)
}

// A series' images come with its extras, in the same request: the logo in
// the titles' language, and posters and backdrops that each say whether
// they carry text (owner, 2026-11-17). A Livid Lady's Guide to Getting Even
// has no English logo on TheTVDB and one here; its two posters without
// text are the ones TMDB lists under "No Language". Recorded 2026-11-17.
func TestSeriesExtrasCarryTheTVRecordsImages(t *testing.T) {
	rec := &recorded{}
	x, err := rec.client(t).SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "298831"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/tv/298831|en-US"}, rec.Requests(), "one request, the one the keywords came in")
	assert.Equal(t, []string{"anime", "based on light novel"}, x.Keywords)

	type image struct {
		t         metadata.ImageType
		lang, url string
	}
	var got []image
	for _, img := range x.Images {
		got = append(got, image{img.Type, img.Language, img.URL})
	}
	const poster, logo, backdrop = "https://image.tmdb.org/t/p/w500", "https://image.tmdb.org/t/p/original", "https://image.tmdb.org/t/p/original"
	assert.Equal(t, []image{
		{metadata.ImageTypeLogo, "en", logo + "/6QtzCX46kZ6TbvxiSA3Qeok53Fz.png"},
		{metadata.ImageTypePoster, "en", poster + "/qKICBVfmdC1M9A4NdzQrUabUBtW.jpg"},
		{metadata.ImageTypePoster, "", poster + "/iSunmtMOna6Mj2DNX6mtAt01aRP.jpg"},
		{metadata.ImageTypePoster, "en", poster + "/dzQ6QOjy390GYxZKjLAhHzDZ18f.jpg"},
		{metadata.ImageTypePoster, "", poster + "/pB5hzvvNQlZKmOmdQzFFwn3tNBU.jpg"},
		{metadata.ImageTypeFanart, "en", backdrop + "/iDTvoq80SDBZ4BtzG0NybZ7OLWV.jpg"},
		{metadata.ImageTypeFanart, "", backdrop + "/pEv1seclJF9zSDbz0uVBkra1m1f.jpg"},
	}, got)
}

// A film's own poster and backdrop carry the language TMDB's images list
// tags them with: listed without one, the titled poster read as a poster
// without text and was the first a logo was tried on. Your Name's poster is
// English, its backdrop has no text. Recorded with the film.
func TestAMoviesOwnPosterCarriesItsListedLanguage(t *testing.T) {
	m, err := (&recorded{}).client(t).Movie(context.Background(), "372058", "")
	require.NoError(t, err)
	first := map[metadata.ImageType]metadata.Image{}
	for _, img := range m.Images {
		if _, ok := first[img.Type]; !ok {
			first[img.Type] = img
		}
	}
	assert.Equal(t, metadata.Image{Type: metadata.ImageTypePoster, URL: "https://image.tmdb.org/t/p/w500/vfJFJPepRKapMd5G2ro7klIRysq.jpg", Language: "en"},
		first[metadata.ImageTypePoster])
	assert.Equal(t, metadata.Image{Type: metadata.ImageTypeFanart, URL: "https://image.tmdb.org/t/p/original/mMtUybQ6hL24FXo0F3Z4j2KG7kZ.jpg"},
		first[metadata.ImageTypeFanart])
}

// A series' recommendations come with its extras, in the same request:
// the shows TMDB recommends beside it, which the recommendations design
// (2026-12-16) draws a person's TV candidates from; TheTVDB lists none.
// Severance, recorded 2026-12-16.
func TestSeriesExtrasCarryTheTVRecordsRecommendations(t *testing.T) {
	rec := &recorded{}
	x, err := rec.client(t).SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "95396"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/tv/95396|en-US"}, rec.Requests(), "one request, the one the keywords came in")
	require.Len(t, x.Similar, 20)
	assert.Equal(t, metadata.SimilarRef{Title: "Emergence", Year: 2019, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "91962"}, Poster: "https://image.tmdb.org/t/p/w500/xqquBr7LURe9CWTbCkMnvXtsilu.jpg"}, x.Similar[0])
	assert.Equal(t, metadata.SimilarRef{Title: "Mr. Mercedes", Year: 2017, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "70485"}, Poster: "https://image.tmdb.org/t/p/w500/zZm3LidCf6Edv6yX3WMKo6KwICg.jpg"}, x.Similar[1])

	x, err = rec.client(t).SeriesExtras(context.Background(), metadata.ExternalIDs{metadata.KeyTMDB: "57243"})
	require.NoError(t, err)
	assert.Empty(t, x.Similar, "a record recorded before recommendations were asked for has none")
}
