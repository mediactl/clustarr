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

// Package tmdb wraps the five TMDB requests in internal/rawtmdb as a
// metadata.MovieProvider.
//
// rawtmdb is the slice of github.com/cyruzin/golang-tmdb v1.9.4 this
// package calls, carried in-tree since 2026-11-04 so it decodes with
// encoding/json rather than goccy/go-json (0.77 MiB of text in the manager
// and the agent, docs/superpowers/plans/2026-11-04-binary-size-reduction.md
// #7). It keeps the library's shape, and with it the library's limits:
//
// It has no per-call context.Context (docs/research/metadata.md §2.1):
// this client honours ctx at the rate-limiter wait (limiter.Wait(ctx)
// returns immediately on cancellation) and with an upfront ctx.Err() check,
// but the in-flight HTTP round-trip itself cannot be cancelled through ctx
// -- a known, accepted limit of the adopted library, not a gap in this
// package.
//
// Its returned error (a decoded rawtmdb.Error) carries TMDB's own
// body-level status_code (e.g. 34 "resource not found"), never the HTTP
// status code that produced it (decodeError discards *http.Response after
// reading the body). To map HTTP 404/401/403/429 onto metadata's sentinel
// errors, this client wraps the http.Client's Transport in
// statusCaptureTransport, which records the most recent response's status
// code and Retry-After header for the method that issued the request to
// read immediately after the call returns.
//
// It builds every request against rawtmdb.BaseURL (a constant; the
// library kept a package-level variable that SetCustomBaseURL mutated for
// every Client in the process). A custom base URL is applied per Client by
// baseURLTransport, which rewrites each request onto this Client's. And it
// decodes straight off the socket, so the response-size cap
// (metadata.MaxResponseBytes) is enforced beneath it, by
// metadata.CappedTransport.
package tmdb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb/internal/rawtmdb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/trailers"
)

// Client is a metadata.MovieProvider backed by TMDB.
type Client struct {
	raw     *rawtmdb.Client
	capture *statusCapture
	limiter *rate.Limiter

	// language and region are the MetadataProvider's spec.language and
	// spec.region (WithLocale); empty means English and no region.
	language string
	region   string
}

// WithLocale returns a copy of c that fetches in language (ISO 639-1) and
// uses region (ISO 3166-1) whenever Movie is called with none -- the
// MetadataProvider's spec.language and spec.region, which the registry
// passes through (the metadata gateway calls Movie with region "").
func (c *Client) WithLocale(language, region string) *Client {
	cp := *c
	cp.language = strings.ToLower(language)
	cp.region = strings.ToUpper(region)
	return &cp
}

// baseLanguage is the ISO 639-1 language this client fetches in.
func (c *Client) baseLanguage() string {
	if c.language == "" {
		return "en"
	}
	return c.language
}

// libraryBaseURL is the base every request rawtmdb builds starts with;
// baseURLTransport rewrites from it.
const libraryBaseURL = rawtmdb.BaseURL

// posterBaseURL is TMDB's image CDN at the w500 size
// (docs/research/metadata.md §2.1: images at
// https://image.tmdb.org/t/p/{size}{file_path}); a search hit's poster is a
// thumbnail, so the largest standard poster size short of "original".
const posterBaseURL = "https://image.tmdb.org/t/p/w500"

// backdropBaseURL is the same CDN at its original size, for a backdrop,
// which is a wide image no standard poster size suits.
const backdropBaseURL = "https://image.tmdb.org/t/p/original"

// New builds a Client. httpClient may be nil, in which case
// http.DefaultTransport is used underneath the status-capturing wrapper.
// baseURL overrides TMDB's default API host for this Client only -- tests
// pass an httptest.Server URL, a MetadataProvider may name a mirror or
// stub; production callers against TMDB itself pass "".
func New(apiKey string, httpClient *http.Client, baseURL string, limiter *rate.Limiter) (*Client, error) {
	raw, err := rawtmdb.Init(apiKey)
	if err != nil {
		return nil, fmt.Errorf("tmdb: init client: %w", err)
	}

	capture := &statusCapture{}
	base := http.DefaultTransport
	wrapped := http.Client{}
	if httpClient != nil {
		if httpClient.Transport != nil {
			base = httpClient.Transport
		}
		wrapped.Timeout = httpClient.Timeout
		wrapped.Jar = httpClient.Jar
		wrapped.CheckRedirect = httpClient.CheckRedirect
	}
	rt := metadata.CappedTransport(base, metadata.MaxResponseBytes)
	if baseURL != "" {
		target, err := url.Parse(baseURL)
		if err != nil || target.Scheme == "" || target.Host == "" {
			return nil, fmt.Errorf("tmdb: base URL %q must be an absolute URL", baseURL)
		}
		rt = &baseURLTransport{base: rt, target: target}
	}
	wrapped.Transport = &statusCaptureTransport{base: rt, capture: capture}
	raw.SetClientConfig(wrapped)

	return &Client{raw: raw, capture: capture, limiter: limiter}, nil
}

// baseURLTransport points one Client at a custom base URL. rawtmdb builds
// every request as libraryBaseURL + "/<resource>..."; this rewrites the
// scheme and host to target's and replaces libraryBaseURL's path prefix
// ("/3") with target's path -- so a stub serving "/movie/603" behind
// "http://tmdb-stub:8080" keeps working unchanged. A request that is not
// under libraryBaseURL (a redirect the base URL itself issued, say) passes
// through untouched.
type baseURLTransport struct {
	base   http.RoundTripper
	target *url.URL
}

func (t *baseURLTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	lib, _ := url.Parse(libraryBaseURL) // a constant
	if req.URL.Scheme != lib.Scheme || req.URL.Host != lib.Host || !strings.HasPrefix(req.URL.Path, lib.Path+"/") {
		return t.base.RoundTrip(req)
	}
	u := *t.target
	u.Path = strings.TrimSuffix(t.target.Path, "/") + strings.TrimPrefix(req.URL.Path, lib.Path)
	u.RawPath = ""
	u.RawQuery = req.URL.RawQuery
	u.Fragment = ""

	rewritten := req.Clone(req.Context())
	rewritten.URL = &u
	rewritten.Host = "" // let the Host header follow the rewritten URL
	return t.base.RoundTrip(rewritten)
}

// Name identifies this provider for logging and metrics.
func (c *Client) Name() string { return "tmdb" }

// Capabilities describes what this provider supports.
func (c *Client) Capabilities() metadata.Capabilities {
	return metadata.Capabilities{
		LookupBy: []string{metadata.KeyTMDB},
		Search:   true,
	}
}

// Movie fetches a single movie's details, release dates, external ids and
// alternative titles from TMDB, and derives InCinemas/DigitalRelease/PhysicalRelease/Status
// for region via metadata.DeriveRegionalReleases and
// metadata.DeriveMovieStatus.
func (c *Client) Movie(ctx context.Context, tmdbID string, region string) (*metadata.Movie, error) {
	ctx, span := tracing.Start(ctx, "metadata.tmdb.Movie")
	defer span.End()
	logger := logging.FromContext(ctx)

	if err := ctx.Err(); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}

	id, err := strconv.Atoi(tmdbID)
	if err != nil {
		err = fmt.Errorf("tmdb: invalid movie id %q: %w", tmdbID, err)
		tracing.RecordError(span, err)
		return nil, err
	}

	if region == "" {
		region = c.region
	}
	base := c.baseLanguage()
	d, err := c.raw.GetMovieDetails(id, map[string]string{
		"language":               c.languageFor(region),
		"append_to_response":     "release_dates,external_ids,alternative_titles,credits,recommendations,images,keywords",
		"include_image_language": base + ",null",
	})
	if err != nil {
		mapped := c.mapError(err)
		tracing.RecordError(span, mapped)
		logger.ErrorContext(ctx, "tmdb: movie fetch failed", "tmdb_id", tmdbID, "err", mapped)
		return nil, mapped
	}

	m := mapMovie(d, region)
	m.Language = c.baseLanguage()
	if d.OriginalLanguage != "" && d.OriginalLanguage != base {
		c.addOriginalLanguage(ctx, id, d.OriginalLanguage, m)
	}
	logger.DebugContext(ctx, "tmdb: movie fetched", "tmdb_id", tmdbID, "title", m.Title)
	return m, nil
}

// FindMovie looks a movie up by external id. A TMDB id delegates to Movie
// directly; an IMDb or TVDB id goes through TMDB's /find/{external_id}
// endpoint (findMovieID), delegating to Movie for the full record. An
// ExternalIDs carrying none of tmdb/imdb/tvdb is metadata.ErrUnsupported --
// this client has no other crosswalk to try.
func (c *Client) FindMovie(ctx context.Context, ids metadata.ExternalIDs) (*metadata.Movie, error) {
	if tmdbID, ok := ids[metadata.KeyTMDB]; ok {
		return c.Movie(ctx, tmdbID, "")
	}
	tmdbID, err := c.findMovieID(ctx, ids)
	if err != nil {
		return nil, err
	}
	return c.Movie(ctx, tmdbID, "")
}

// Resolve implements metadata.IDResolver: a movie's TMDB id from its IMDb
// (or TVDB) id, through TMDB's /find. A movie is keyed by its TMDB id, and
// no other resolver answers it, so a list naming films by IMDb id alone
// (an imdbCSV list) resolved none of them (talos, 2026-12-16: the Paul
// Thomas Anderson list, 10 fetched and 0 added). Anything else asks
// nothing: another kind, a movie that has its TMDB id, or one with neither
// an IMDb nor a TVDB id. A find with no movie result answers no id.
//
// And a series' TheTVDB id from its TMDB id (resolveSeries).
func (c *Client) Resolve(ctx context.Context, kind commonv1.MediaKind, ids metadata.ExternalIDs) (metadata.ExternalIDs, error) {
	if kind == commonv1.MediaKindSeries {
		return c.resolveSeries(ctx, ids)
	}
	if kind != commonv1.MediaKindMovie || ids[metadata.KeyTMDB] != "" {
		return nil, nil
	}
	tmdbID, err := c.findMovieID(ctx, ids)
	switch {
	case errors.Is(err, metadata.ErrUnsupported), errors.Is(err, metadata.ErrNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	}
	return metadata.ExternalIDs{metadata.KeyTMDB: tmdbID}, nil
}

// resolveSeries answers a series' TheTVDB id, and its IMDb id, from its
// TMDB id, through TMDB's /tv/{id}/external_ids. A series is keyed by its
// TheTVDB id, and no other resolver answers it from a TMDB id: TheTVDB's
// resolves from an IMDb id only. So a series named by its TMDB id alone
// could not be looked up at all, and that is how a provider's list of the
// shows beside one names them: the recommender found no series outside the
// library to want, only films (talos, 2026-12-30: 70 series wanted between
// two people, every one a library row already waiting for its files). The
// IMDb id is answered too, for TheTVDB's resolver where TMDB lists no
// TheTVDB id. Anything else asks nothing: a series that has its TheTVDB id,
// or one with no TMDB id. A show TMDB does not hold answers no id.
func (c *Client) resolveSeries(ctx context.Context, ids metadata.ExternalIDs) (metadata.ExternalIDs, error) {
	if ids[metadata.KeyTVDB] != "" {
		return nil, nil
	}
	id, err := strconv.Atoi(ids[metadata.KeyTMDB])
	if err != nil || id <= 0 {
		return nil, nil
	}
	ctx, span := tracing.Start(ctx, "metadata.tmdb.SeriesExternalIDs")
	defer span.End()
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	got, err := c.raw.GetTVExternalIDs(id, nil)
	if err != nil {
		mapped := c.mapError(err)
		if errors.Is(mapped, metadata.ErrNotFound) {
			return nil, nil
		}
		tracing.RecordError(span, mapped)
		return nil, mapped
	}
	out := metadata.ExternalIDs{}
	if got.TVDBID > 0 {
		out[metadata.KeyTVDB] = strconv.FormatInt(got.TVDBID, 10)
	}
	if got.IMDbID != "" {
		out[metadata.KeyIMDb] = got.IMDbID
	}
	return out, nil
}

// findMovieID is the TMDB id of the movie an IMDb or TVDB id names, by
// TMDB's /find/{external_id} (external_source=imdb_id or tvdb_id), the
// first movie_results entry: metadata.ErrUnsupported for neither id,
// metadata.ErrNotFound for no movie.
func (c *Client) findMovieID(ctx context.Context, ids metadata.ExternalIDs) (string, error) {
	var externalID, source string
	switch {
	case ids[metadata.KeyIMDb] != "":
		externalID, source = ids[metadata.KeyIMDb], "imdb_id"
	case ids[metadata.KeyTVDB] != "":
		externalID, source = ids[metadata.KeyTVDB], "tvdb_id"
	default:
		return "", metadata.ErrUnsupported
	}

	ctx, span := tracing.Start(ctx, "metadata.tmdb.FindMovie")
	defer span.End()
	logger := logging.FromContext(ctx)

	if err := ctx.Err(); err != nil {
		tracing.RecordError(span, err)
		return "", err
	}
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return "", err
	}

	found, err := c.raw.GetFindByID(externalID, map[string]string{"external_source": source})
	if err != nil {
		mapped := c.mapError(err)
		tracing.RecordError(span, mapped)
		logger.ErrorContext(ctx, "tmdb: find failed", "external_id", externalID, "source", source, "err", mapped)
		return "", mapped
	}
	if len(found.MovieResults) == 0 {
		tracing.RecordError(span, metadata.ErrNotFound)
		return "", metadata.ErrNotFound
	}
	return strconv.FormatInt(found.MovieResults[0].ID, 10), nil
}

var _ metadata.IDResolver = (*Client)(nil)

// RatingSources declares which Rating.Source values this client can ever
// fill (metadata.RatingsProvider), per spec §C.2's table: tmdb, for movies
// only. TMDB has no SeriesProvider in this client (this package has never
// fetched or fixture-tested TMDB's TV endpoints; TVDB is the registry's
// primary series source), so this deliberately declares no source for any
// other MediaKind rather than reaching for an endpoint with no recorded
// fixture behind it.
func (c *Client) RatingSources(kind commonv1.MediaKind) []string {
	if kind == commonv1.MediaKindMovie {
		return []string{metadata.RatingSourceTMDB}
	}
	return nil
}

// Ratings implements metadata.RatingsProvider for kind == MediaKindMovie by
// reusing Movie -- "the fetch it already performs" (spec §C.2's table) --
// rather than a second, ratings-only endpoint: mapMovie already builds
// Ratings{"tmdb": ...} from vote_average/vote_count on every call. ids must
// carry a TMDB id; this client has no other crosswalk for a ratings-only
// lookup (FindMovie's imdb_id/tvdb_id fallback exists for the primary fetch
// path, not this one, so a caller wanting mdblist- or omdb-style
// imdb-keyed rating lookups uses those providers instead).
//
// When this table calls it: app/catalog/metadata's enrichRatings seeds
// itself from the document's own Ratings map before asking any
// RatingsProvider anything (fix round 1) -- and that document, for a
// Movie, was itself just produced by this same client's Movie method
// (Registry.Lookup calls the registered MovieProvider first), which
// already set Ratings["tmdb"]. So in the registry shape this codebase
// actually builds today -- this *tmdb.Client registered as both the
// Movie's MovieProvider and a RatingsProvider -- this method is never
// reached in production: its declared source is always pre-filled by the
// primary fetch, cache hit or not, and enrichRatings skips a provider with
// nothing left to ask for. It still has a real caller: a Registry where
// this client is registered as a RatingsProvider without also being the
// document's primary provider (a different MovieProvider fetched it, so
// Ratings["tmdb"] was never set) would find "tmdb" unfilled and call this,
// exactly once, for exactly that gap.
func (c *Client) Ratings(ctx context.Context, kind commonv1.MediaKind, ids metadata.ExternalIDs) (metadata.Ratings, error) {
	if kind != commonv1.MediaKindMovie {
		return nil, metadata.ErrUnsupported
	}
	tmdbID, ok := ids[metadata.KeyTMDB]
	if !ok {
		return nil, metadata.ErrUnsupported
	}
	m, err := c.Movie(ctx, tmdbID, "")
	if err != nil {
		return nil, err
	}
	return m.Ratings, nil
}

// SearchMovies searches TMDB's movie index by title (GET /search/movie,
// docs/research/metadata.md §2.1), returning the first page of hits in
// TMDB's own relevance order. year, when positive, is sent as TMDB's "year"
// filter rather than "primary_release_year": "year" matches any of the
// film's release dates, so a title an import list dates by its festival
// premiere still finds the film TMDB dates by its general release (the same
// tolerance MovieMetadata.SecondaryYear gives release identity). Adult
// titles are excluded, as TMDB's own default does.
func (c *Client) SearchMovies(ctx context.Context, q string, year int) ([]metadata.MovieHit, error) {
	ctx, span := tracing.Start(ctx, "metadata.tmdb.SearchMovies")
	defer span.End()
	logger := logging.FromContext(ctx)

	if err := ctx.Err(); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}

	opts := map[string]string{"language": defaultLanguage, "include_adult": "false"}
	if year > 0 {
		opts["year"] = strconv.Itoa(year)
	}
	res, err := c.raw.GetSearchMovies(q, opts)
	if err != nil {
		mapped := c.mapError(err)
		tracing.RecordError(span, mapped)
		logger.ErrorContext(ctx, "tmdb: movie search failed", "query", q, "year", year, "err", mapped)
		return nil, mapped
	}

	var hits []metadata.MovieHit
	if res.SearchMoviesResults != nil {
		hits = make([]metadata.MovieHit, 0, len(res.Results))
		for _, r := range res.Results {
			hit := metadata.MovieHit{
				IDs:   metadata.ExternalIDs{metadata.KeyTMDB: strconv.FormatInt(r.ID, 10)},
				Title: r.Title,
			}
			if y, ok := parseYear(r.ReleaseDate); ok {
				hit.Year = y
			}
			if r.PosterPath != "" {
				hit.Poster = posterBaseURL + r.PosterPath
			}
			hits = append(hits, hit)
		}
	}
	logger.DebugContext(ctx, "tmdb: movie search", "query", q, "year", year, "hits", len(hits))
	return hits, nil
}

var _ metadata.MovieProvider = (*Client)(nil)

// mapMovie converts a raw TMDB MovieDetails (with the release_dates and
// external_ids appends requested by Movie) into the normalized model.
func mapMovie(d *rawtmdb.MovieDetails, region string) *metadata.Movie {
	ids := metadata.ExternalIDs{metadata.KeyTMDB: strconv.FormatInt(d.ID, 10)}
	// The nil check on MovieExternalIDsAppend itself must stay: d.MovieExternalIDs
	// below is a promoted field reached through that embedded pointer, and
	// evaluating a promoted field through a nil embedded pointer panics.
	if d.MovieExternalIDsAppend != nil && d.MovieExternalIDs != nil && d.MovieExternalIDs.IMDbID != "" {
		ids[metadata.KeyIMDb] = d.MovieExternalIDs.IMDbID
	} else if d.IMDbID != "" {
		ids[metadata.KeyIMDb] = d.IMDbID
	}

	genres := make([]string, 0, len(d.Genres))
	for _, g := range d.Genres {
		genres = append(genres, g.Name)
	}

	releaseDates := mapReleaseDates(d)
	inCinemas, digital, physical := metadata.DeriveRegionalReleases(releaseDates, region)
	if inCinemas == nil && digital == nil && physical == nil {
		// No country lists a theatrical, digital or physical release: the
		// film's own release date is when it came out, so it is not read
		// as never released.
		if t, err := time.Parse("2006-01-02", d.ReleaseDate); err == nil {
			inCinemas = &t
		}
	}

	m := &metadata.Movie{
		IDs:              ids,
		Title:            d.Title,
		OriginalTitle:    d.OriginalTitle,
		OriginalLanguage: d.OriginalLanguage,
		Overview:         d.Overview,
		Runtime:          int32(d.Runtime),
		Genres:           genres,
		Ratings: metadata.Ratings{
			"tmdb": {
				Source:      "tmdb",
				ValueCentis: int32(math.Round(float64(d.VoteAverage) * 100)),
				Votes:       int32(d.VoteCount),
				Kind:        "user",
			},
		},
		ReleaseDates:    releaseDates,
		InCinemas:       inCinemas,
		DigitalRelease:  digital,
		PhysicalRelease: physical,
	}
	m.Status = metadata.DeriveMovieStatus(inCinemas, digital, physical, time.Now())

	if year, ok := parseYear(d.ReleaseDate); ok {
		m.Year = year
	}
	m.SecondaryYear = metadata.DeriveSecondaryYear(releaseDates, m.Year)
	m.AlternateTitles = mapAlternativeTitles(d)
	if d.BelongsToCollection.ID != 0 {
		m.Collection = &metadata.Collection{
			IDs:    metadata.ExternalIDs{metadata.KeyTMDB: strconv.FormatInt(d.BelongsToCollection.ID, 10)},
			Title:  d.BelongsToCollection.Name,
			Images: collectionImages(d.BelongsToCollection.PosterPath, d.BelongsToCollection.BackdropPath),
		}
	}
	// TMDB publishes image paths, not URLs (research note §2.1); the
	// poster is what the library page shows, the backdrop its fanart. A
	// null path is no image, never a URL with nothing after the size.
	// Each carries the language its entry in the images list names: listed
	// without one, the film's titled poster read as a poster without text
	// and was the first tried for a logo (catalogartwork.Titled; owner,
	// 2026-11-17). One the list lacks -- another language's, which
	// include_image_language left out -- stays as it was.
	if d.PosterPath != "" {
		img := metadata.Image{Type: metadata.ImageTypePoster, URL: posterBaseURL + d.PosterPath}
		if d.MovieImagesAppend != nil && d.Images != nil {
			img.Language = listedLanguage(d.Images.Posters, d.PosterPath)
		}
		m.Images = append(m.Images, img)
	}
	if d.BackdropPath != "" {
		img := metadata.Image{Type: metadata.ImageTypeFanart, URL: backdropBaseURL + d.BackdropPath}
		if d.MovieImagesAppend != nil && d.Images != nil {
			img.Language = listedLanguage(d.Images.Backdrops, d.BackdropPath)
		}
		m.Images = append(m.Images, img)
	}

	m.Tagline = d.Tagline
	m.Adult = d.Adult
	for _, pc := range d.ProductionCompanies {
		m.Studios = append(m.Studios, pc.Name)
	}
	for _, pc := range d.ProductionCountries {
		m.Countries = append(m.Countries, pc.Name)
	}
	m.Certifications = metadata.CertificationsFromReleases(releaseDates)
	cert := metadata.PickCertification(m.Certifications, region, originCountry(d))
	m.Certification, m.CertificationCountry = cert.Rating, cert.Country
	m.People = mapCredits(d)
	m.Similar = mapRecommendations(d)
	if d.MovieKeywordsAppend != nil && d.Keywords.MovieKeywords != nil {
		for _, k := range d.Keywords.Keywords {
			m.Keywords = appendKeyword(m.Keywords, k.Name)
		}
	}
	m.Images = append(m.Images, mapImages(d.MovieImagesAppend, "")...)

	return m
}

// profileBaseURL is TMDB's image CDN at a portrait size for a person's
// photo (research note §2.1).
const profileBaseURL = "https://image.tmdb.org/t/p/w185"

// originCountry is the film's country of origin: TMDB's origin_country,
// else its first production country.
func originCountry(d *rawtmdb.MovieDetails) string {
	if len(d.OriginCountry) > 0 {
		return d.OriginCountry[0]
	}
	if len(d.ProductionCountries) > 0 {
		return d.ProductionCountries[0].Iso3166_1
	}
	return ""
}

// mapCredits files TMDB's append_to_response credits under the Plex people
// arrays: the cast in billing order, then directors, writers (the whole
// Writing department) and producers.
func mapCredits(d *rawtmdb.MovieDetails) []metadata.Person {
	// d.Credits is a promoted field reached through the embedded pointer.
	if d.MovieCreditsAppend == nil || d.Credits.MovieCredits == nil {
		return nil
	}
	photo := func(path string) string {
		if path == "" {
			return ""
		}
		return profileBaseURL + path
	}
	var out []metadata.Person
	for _, c := range d.Credits.Cast {
		out = append(out, metadata.Person{
			Kind: metadata.PersonCast, Name: c.Name, Character: c.Character,
			Order: int32(c.Order), ImageURL: photo(c.ProfilePath),
		})
	}
	order := map[metadata.PersonKind]int32{}
	for _, c := range d.Credits.Crew {
		var kind metadata.PersonKind
		switch {
		case c.Job == "Director":
			kind = metadata.PersonDirector
		case c.Department == "Writing":
			kind = metadata.PersonWriter
		case c.Job == "Producer" || c.Job == "Executive Producer":
			kind = metadata.PersonProducer
		default:
			continue
		}
		out = append(out, metadata.Person{
			Kind: kind, Name: c.Name, Job: c.Job, Order: order[kind], ImageURL: photo(c.ProfilePath),
		})
		order[kind]++
	}
	return out
}

// mapRecommendations maps TMDB's recommendations into the titles Plex
// shows as Similar.
func mapRecommendations(d *rawtmdb.MovieDetails) []metadata.SimilarRef {
	if d.MovieRecommendationsAppend == nil || d.Recommendations == nil || d.Recommendations.MovieRecommendationsResults == nil {
		return nil
	}
	var out []metadata.SimilarRef
	for _, r := range d.Recommendations.Results {
		ref := metadata.SimilarRef{Title: r.Title, IDs: metadata.ExternalIDs{metadata.KeyTMDB: strconv.FormatInt(r.ID, 10)}}
		if y, ok := parseYear(r.ReleaseDate); ok {
			ref.Year = y
		}
		if r.PosterPath != "" {
			ref.Poster = posterBaseURL + r.PosterPath
		}
		out = append(out, ref)
	}
	return out
}

// listedLanguage is the language imgs tags path with, "" for none or for a
// path it does not list.
func listedLanguage(imgs []rawtmdb.MovieImage, path string) string {
	for _, img := range imgs {
		if img.FilePath == path {
			return img.Iso639_1
		}
	}
	return ""
}

// mapImages maps TMDB's append_to_response images -- posters, backdrops and
// logos -- each with the language TMDB tags it with. lang overrides an
// untagged image's language, for the original-language call. The single
// poster and backdrop mapMovie adds first stay the default choice.
func mapImages(a *rawtmdb.MovieImagesAppend, lang string) []metadata.Image {
	if a == nil || a.Images == nil {
		return nil
	}
	var out []metadata.Image
	add := func(t metadata.ImageType, base string, imgs []rawtmdb.MovieImage) {
		for _, img := range imgs {
			if img.FilePath == "" {
				continue
			}
			l := img.Iso639_1
			if l == "" {
				l = lang
			}
			out = append(out, metadata.Image{Type: t, URL: base + img.FilePath, Language: l, Width: img.Width, Height: img.Height})
		}
	}
	add(metadata.ImageTypeLogo, backdropBaseURL, a.Images.Logos)
	add(metadata.ImageTypePoster, posterBaseURL, a.Images.Posters)
	add(metadata.ImageTypeFanart, backdropBaseURL, a.Images.Backdrops)
	return out
}

// SeriesExtras is a series' tagline, keywords and images from its TMDB tv
// record, in the configured language, or nothing when ids carry no TMDB id.
// TheTVDB, the series provider, has no tagline or keywords (spec 2026-09-30
// §3.4; the keywords are the show's Plex Labels through cluster-plex,
// 2026-10-27), and its images are fewer and worse tagged: the logos,
// posters and backdrops come in the configured language or in none, as a
// movie's do, in the same request (owner, 2026-11-17: A Livid Lady's Guide
// to Getting Even had TheTVDB's Japanese logo alone, so no logo and no
// titled poster, where TMDB lists an English logo and two posters without
// text; 160 of the 171 series without a logo had an English one here).
// Its age ratings come in that request too (content_ratings), with the
// region and origin country they are chosen by: TheTVDB lacks a US rating
// for many series TMDB has one for (owner, 2026-11-27: 158 of the 210
// unrated series on talos, 125 of them anime).
func (c *Client) SeriesExtras(ctx context.Context, ids metadata.ExternalIDs) (metadata.SeriesExtras, error) {
	ctx, span := tracing.Start(ctx, "metadata.tmdb.SeriesExtras")
	defer span.End()
	raw := ids[metadata.KeyTMDB]
	if raw == "" {
		return metadata.SeriesExtras{}, nil
	}
	id, err := strconv.Atoi(raw)
	if err != nil {
		return metadata.SeriesExtras{}, fmt.Errorf("tmdb: invalid tv id %q: %w", raw, err)
	}
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return metadata.SeriesExtras{}, err
	}
	d, err := c.raw.GetTVDetails(id, map[string]string{
		"language":               c.languageFor(c.region),
		"append_to_response":     "keywords,images,content_ratings,recommendations",
		"include_image_language": c.baseLanguage() + ",null",
	})
	if err != nil {
		mapped := c.mapError(err)
		tracing.RecordError(span, mapped)
		return metadata.SeriesExtras{}, mapped
	}
	out := metadata.SeriesExtras{Tagline: strings.TrimSpace(d.Tagline), Images: mapImages(d.MovieImagesAppend, "")}
	if d.TVKeywordsAppend != nil && d.Keywords.TVKeywords != nil && d.Keywords.TVKeywordsResults != nil {
		for _, k := range d.Keywords.Results {
			out.Keywords = appendKeyword(out.Keywords, k.Name)
		}
	}
	if d.TVContentRatingsAppend != nil {
		for _, cr := range d.ContentRatings.Results {
			country, rating := strings.ToUpper(strings.TrimSpace(cr.Iso3166_1)), strings.TrimSpace(cr.Rating)
			// "NR" is TMDB's "not rated", in any country: no rating.
			if len(country) != 2 || rating == "" || strings.EqualFold(rating, "NR") {
				continue
			}
			out.Certifications = metadata.MergeCertifications(out.Certifications, []metadata.Certification{{Country: country, Rating: rating}})
		}
	}
	if d.TVRecommendationsAppend != nil && d.Recommendations != nil {
		for _, r := range d.Recommendations.Results {
			ref := metadata.SimilarRef{Title: r.Name, IDs: metadata.ExternalIDs{metadata.KeyTMDB: strconv.FormatInt(r.ID, 10)}}
			if y, ok := parseYear(r.FirstAirDate); ok {
				ref.Year = y
			}
			if r.PosterPath != "" {
				ref.Poster = posterBaseURL + r.PosterPath
			}
			out.Similar = append(out.Similar, ref)
		}
	}
	if len(out.Certifications) > 0 {
		out.Region = c.region
		if len(d.OriginCountry) > 0 {
			out.OriginCountry = strings.ToUpper(d.OriginCountry[0])
		}
	}
	return out, nil
}

// appendKeyword adds a TMDB keyword, trimmed, once; TMDB's lists carry an
// occasional blank or repeat.
func appendKeyword(keywords []string, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" || slices.Contains(keywords, name) {
		return keywords
	}
	return append(keywords, name)
}

// addOriginalLanguage fetches the film once more in its original language
// for the genre names and images Plex shows as originalTag and
// OriginalImage. It is an enrichment: a failure keeps the first result.
func (c *Client) addOriginalLanguage(ctx context.Context, id int, lang string, m *metadata.Movie) {
	logger := logging.FromContext(ctx)
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		return
	}
	d, err := c.raw.GetMovieDetails(id, map[string]string{
		"language":               lang,
		"append_to_response":     "images",
		"include_image_language": lang,
	})
	if err != nil {
		logger.DebugContext(ctx, "tmdb: original-language fetch failed; keeping the first", "tmdb_id", id, "err", c.mapError(err))
		return
	}
	for _, g := range d.Genres {
		m.OriginalGenres = append(m.OriginalGenres, g.Name)
	}
	m.Images = append(m.Images, mapImages(d.MovieImagesAppend, lang)...)
}

// mapAlternativeTitles maps TMDB's append_to_response alternative_titles
// (/movie/{id}/alternative_titles: each title with its ISO 3166-1 country
// and a free-text type such as "working title") into AlternateTitles,
// filed by metadata.DistinctAltTitles: the movie's own title and repeats
// dropped, as Radarr files the titles TMDB gives it. A response without the
// append (an older cached body, a test fixture) maps to none.
func mapAlternativeTitles(d *rawtmdb.MovieDetails) []metadata.AltTitle {
	// d.AlternativeTitles is a promoted field reached through the embedded
	// pointer, so the pointer itself is checked first, as in mapMovie.
	if d.MovieAlternativeTitlesAppend == nil || d.AlternativeTitles == nil {
		return nil
	}
	titles := make([]metadata.AltTitle, 0, len(d.AlternativeTitles.Titles))
	for _, t := range d.AlternativeTitles.Titles {
		titles = append(titles, metadata.AltTitle{Title: t.Title, Country: t.Iso3166_1, Type: t.Type})
	}
	return metadata.DistinctAltTitles(d.Title, titles)
}

// mapReleaseDates flattens TMDB's append_to_response release_dates
// (grouped per-country) into the normalized model's flat []ReleaseDate.
func mapReleaseDates(d *rawtmdb.MovieDetails) []metadata.ReleaseDate {
	// The nil check on MovieReleaseDatesAppend itself must stay: d.ReleaseDates
	// below is a promoted field reached through that embedded pointer, and
	// evaluating a promoted field through a nil embedded pointer panics.
	if d.MovieReleaseDatesAppend == nil || d.ReleaseDates == nil {
		return nil
	}
	results := d.ReleaseDates.MovieReleaseDatesResults
	if results == nil {
		return nil
	}
	var out []metadata.ReleaseDate
	for _, country := range results.Results {
		for _, rd := range country.ReleaseDates {
			t, err := time.Parse(time.RFC3339, rd.ReleaseDate)
			if err != nil {
				continue
			}
			out = append(out, metadata.ReleaseDate{
				Country:       country.Iso3166_1,
				Type:          metadata.ReleaseType(rd.Type),
				Date:          t,
				Certification: rd.Certification,
				Note:          rd.Note,
			})
		}
	}
	return out
}

// defaultLanguage is TMDB's own default locale, used whenever no region is
// given and the configured language is English.
const defaultLanguage = "en-US"

// languageFor derives a TMDB "language" query value (the
// ISO-639-1-ISO-3166-1 form TMDB expects, e.g. "en-GB") from the configured
// language (WithLocale, English by default) and a region code: region ""
// with English is defaultLanguage, and any region becomes
// "<language>-<REGION>".
func (c *Client) languageFor(region string) string {
	lang := c.baseLanguage()
	if region == "" {
		if lang == "en" {
			return defaultLanguage
		}
		return lang
	}
	return lang + "-" + region
}

// parseYear extracts the year from a TMDB "YYYY-MM-DD" release_date.
func parseYear(s string) (int32, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return 0, false
	}
	return int32(t.Year()), true
}

// statusCapture holds the most recently observed HTTP response's status
// code and Retry-After header, written by statusCaptureTransport and read
// by mapError immediately after a rawtmdb call returns an error. It is
// scoped to a single Client and its own http.Client, so a genuinely
// concurrent pair of requests on the same Client can race on which
// response's status mapError sees -- acceptable here because rawtmdb's
// own error carries no HTTP status at all, and every call site consults
// the capture immediately after its own synchronous request returns.
type statusCapture struct {
	mu         sync.Mutex
	statusCode int
	retryAfter string
}

func (s *statusCapture) record(resp *http.Response) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusCode = resp.StatusCode
	s.retryAfter = resp.Header.Get("Retry-After")
}

func (s *statusCapture) recordNone() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.statusCode = 0
	s.retryAfter = ""
}

func (s *statusCapture) snapshot() (int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusCode, s.retryAfter
}

// statusCaptureTransport wraps an http.RoundTripper to record each
// response's status before returning it unmodified, working around
// rawtmdb discarding the *http.Response once it has decoded the body
// (see the package doc).
type statusCaptureTransport struct {
	base    http.RoundTripper
	capture *statusCapture
}

func (t *statusCaptureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		// Record "no status" rather than leaving the previous request's
		// status in place: mapError would otherwise read a stale 200 and
		// report a transport failure as a decode failure.
		t.capture.recordNone()
		return resp, err
	}
	t.capture.record(resp)
	return resp, nil
}

// mapError maps the HTTP status statusCapture observed on the most recent
// request to metadata's sentinel errors. A captured 200 with a non-nil err
// means the HTTP round trip succeeded but rawtmdb's own JSON decode of
// the body failed (verified by reading rawtmdb's Client.get: it only
// calls decodeError on a non-200 status, and returns a bare
// fmt.Errorf("could not decode the data: %s", err) straight from
// json.Decode otherwise) -- that is wrapped as metadata.ErrDecode rather
// than leaking rawtmdb's raw error text as this package's only signal.
// No status at all (0) means a transport-level failure that never reached
// either path; it falls back to wrapping err.
//
// A body over metadata.MaxResponseBytes fails the round trip inside
// metadata.CappedTransport, and rawtmdb returns http.Client.Do's error
// unchanged, so it arrives here as a *url.Error still wrapping
// metadata.ErrResponseTooLarge. Every *url.Error is unwrapped to its Op and
// cause first because its message carries the full request URL, and
// rawtmdb puts the API key in the query string -- an error string ends
// up in logs, span events and a MetadataResponse, none of which may carry a
// credential.
func (c *Client) mapError(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = fmt.Errorf("%s: %w", urlErr.Op, urlErr.Err)
	}
	if errors.Is(err, metadata.ErrResponseTooLarge) {
		return fmt.Errorf("tmdb: %w", err)
	}
	status, retryAfter := c.capture.snapshot()
	switch status {
	case http.StatusNotFound:
		return metadata.ErrNotFound
	case http.StatusUnauthorized, http.StatusForbidden:
		return metadata.ErrAuth
	case http.StatusTooManyRequests:
		return &metadata.RateLimitedError{Provider: "tmdb", RetryAfter: parseRetryAfter(retryAfter)}
	case http.StatusOK:
		return fmt.Errorf("tmdb: %w: %w", metadata.ErrDecode, err)
	default:
		return fmt.Errorf("tmdb: %w", err)
	}
}

// parseRetryAfter parses a Retry-After header value (seconds, per TMDB) into
// a duration, defaulting to zero when absent or malformed.
func parseRetryAfter(v string) time.Duration {
	seconds, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

// Trailers lists the videos TMDB holds for a movie or a tv show, found by
// the TMDB id ids carries: those in the configured language, in English
// and in none. TMDB names each by its site and its id there -- YouTube's,
// nearly always.
func (c *Client) Trailers(ctx context.Context, kind commonv1.MediaKind, ids metadata.ExternalIDs) ([]trailers.Video, error) {
	ctx, span := tracing.Start(ctx, "metadata.tmdb.Trailers")
	defer span.End()
	raw := ids[metadata.KeyTMDB]
	if raw == "" || (kind != commonv1.MediaKindMovie && kind != commonv1.MediaKindSeries) {
		return nil, nil
	}
	id, err := strconv.Atoi(raw)
	if err != nil {
		return nil, fmt.Errorf("tmdb: invalid id %q: %w", raw, err)
	}
	if err := metadata.Wait(ctx, c.limiter); err != nil {
		tracing.RecordError(span, err)
		return nil, err
	}
	langs := c.baseLanguage()
	if langs != "en" {
		langs += ",en"
	}
	opts := map[string]string{"language": c.languageFor(c.region), "include_video_language": langs + ",null"}
	var v *rawtmdb.Videos
	if kind == commonv1.MediaKindMovie {
		v, err = c.raw.GetMovieVideos(id, opts)
	} else {
		v, err = c.raw.GetTVVideos(id, opts)
	}
	if err != nil {
		mapped := c.mapError(err)
		if errors.Is(mapped, metadata.ErrNotFound) {
			return nil, nil
		}
		tracing.RecordError(span, mapped)
		return nil, mapped
	}
	out := make([]trailers.Video, 0, len(v.Results))
	for _, r := range v.Results {
		published, _ := time.Parse(time.RFC3339, r.PublishedAt)
		out = append(out, trailers.Video{
			Site: r.Site, Key: r.Key, Name: strings.TrimSpace(r.Name), Type: r.Type, Official: r.Official,
			Language: r.Iso639_1, Height: r.Size, PublishedAt: published, Provider: c.Name(),
		})
	}
	return out, nil
}

var _ metadata.TrailerProvider = (*Client)(nil)
