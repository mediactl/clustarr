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

package metadataprovider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"golang.org/x/time/rate"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/audible"
	"github.com/mediactl/clustarr/pkg/metadata/clients/audnexus"
	"github.com/mediactl/clustarr/pkg/metadata/clients/comicvine"
	"github.com/mediactl/clustarr/pkg/metadata/clients/listenbrainz"
	"github.com/mediactl/clustarr/pkg/metadata/clients/musicbrainz"
	"github.com/mediactl/clustarr/pkg/metadata/clients/openlibrary"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tvdb"
	"github.com/mediactl/clustarr/pkg/metadata/clients/wikipedia"
)

// ErrProviderNotImplemented is returned by NewProber and buildSupplementary for a
// MetadataProviderType this package has no client for. Every value the
// CRD's enum admits has one since task X6b (the eight Phase B left without
// -- coverart, fanart, hardcover, metron, mangadex, anilist, kitsu,
// animelists -- are built by registry.go's buildSupplementary), so an
// admitted object no longer reaches it; it stays for a type added to the
// enum ahead of its client, which the Reconciler reports as
// Ready=Unknown/ProviderNotImplemented rather than an error.
var ErrProviderNotImplemented = errors.New("metadataprovider: no client exists for this provider type")

// ErrProviderAwaitingFixtures is returned by buildSupplementary for
// MetadataProviderMDBList and MetadataProviderOMDb: both CRD enum members
// and their secretRef shape (key "apiKey") already exist, but ruling R5
// (spec §C.3) blocks writing either client against no recorded response
// shape -- neither MDBLIST_API_KEY nor OMDB_API_KEY was set in the
// environment at task C1's dispatch, and "no field name from memory is to
// be relied on" until the shapes are recorded. Unlike
// ErrProviderNotImplemented (Ready=Unknown, "no client exists yet", for a
// type this package genuinely does not know), a CR of one of these two
// types is a definite, actionable NotReady: the type is recognised and its
// client construction refused outright, pending the recording step in
// docs/research/ratings-providers.md.
var ErrProviderAwaitingFixtures = errors.New("not implemented: awaiting recorded fixtures (C1 follow-up)")

// ProbeResult carries whatever the probe learned that is worth writing to
// status beyond reachability itself.
type ProbeResult struct {
	QuotaRemaining *int32
}

// Prober checks that a configured provider is reachable and, where the
// provider takes credentials, that they were accepted. It performs exactly
// one cheap, read-only call -- a search or a zero-argument "what changed"
// call where the client offers one, never a call keyed by a guessed real
// entity id.
type Prober interface {
	Probe(ctx context.Context) (ProbeResult, error)
}

func baseURL(spec catalogv1alpha1.MetadataProviderSpec) string {
	if spec.BaseURL != nil {
		return *spec.BaseURL
	}
	return "" // every client in pkg/metadata/clients defaults its own baseURL on ""
}

func limiterFor(spec catalogv1alpha1.MetadataProviderSpec, def rate.Limit, defBurst int) *rate.Limiter {
	if spec.RateLimit == nil {
		return metadata.NewLimiter(def, defBurst)
	}
	rps := def
	if spec.RateLimit.RequestsPerSecond != nil {
		rps = rate.Limit(spec.RateLimit.RequestsPerSecond.AsApproximateFloat64())
	}
	burst := defBurst
	if spec.RateLimit.Burst > 0 {
		burst = int(spec.RateLimit.Burst)
	}
	return metadata.NewLimiter(rps, burst)
}

// NewProber builds the Prober for spec.Type. The six Phase B types have
// their own probers below; the eight task X6b added probe through their
// client's Ping (newSupplementaryProber, registry.go); any other type is
// ErrProviderNotImplemented.
func NewProber(spec catalogv1alpha1.MetadataProviderSpec, secret map[string][]byte, httpClient *http.Client) (Prober, error) {
	limits := metadata.DefaultLimits()

	switch spec.Type {
	case catalogv1alpha1.MetadataProviderTMDB:
		apiKey := string(secret["apiKey"])
		if apiKey == "" {
			return nil, fmt.Errorf("metadataprovider: tmdb requires secretRef key apiKey")
		}
		c, err := tmdb.New(apiKey, httpClient, baseURL(spec), limiterFor(spec, limits.TMDB, limits.TMDBBurst))
		if err != nil {
			return nil, fmt.Errorf("metadataprovider: build tmdb client: %w", err)
		}
		return tmdbProber{c}, nil

	case catalogv1alpha1.MetadataProviderTVDB:
		apiKey, pin := string(secret["apiKey"]), string(secret["pin"])
		if apiKey == "" {
			return nil, fmt.Errorf("metadataprovider: tvdb requires secretRef key apiKey")
		}
		c := tvdb.New(apiKey, pin, httpClient, baseURL(spec), limiterFor(spec, limits.TVDB, limits.TVDBBurst))
		return tvdbProber{c}, nil

	case catalogv1alpha1.MetadataProviderMusicBrainz:
		c, err := musicbrainz.New(spec.ContactUserAgent, httpClient, baseURL(spec), limiterFor(spec, limits.MusicBrainz, limits.MusicBrainzBurst))
		if err != nil {
			return nil, fmt.Errorf("metadataprovider: build musicbrainz client: %w", err)
		}
		return musicbrainzProber{c}, nil

	case catalogv1alpha1.MetadataProviderOpenLibrary:
		if spec.ContactUserAgent == "" {
			return nil, fmt.Errorf("metadataprovider: openlibrary requires contactUserAgent")
		}
		c := openlibrary.New(spec.ContactUserAgent, httpClient, baseURL(spec), limiterFor(spec, limits.OpenLibrary, limits.OpenLibraryBurst))
		return openlibraryProber{c}, nil

	case catalogv1alpha1.MetadataProviderComicVine:
		apiKey := string(secret["apiKey"])
		if apiKey == "" {
			return nil, fmt.Errorf("metadataprovider: comicvine requires secretRef key apiKey")
		}
		c := comicvine.New(apiKey, httpClient, baseURL(spec), limiterFor(spec, limits.ComicVine, limits.ComicVineBurst))
		return comicvineProber{c}, nil

	case catalogv1alpha1.MetadataProviderAudnexus:
		c := audnexus.New(httpClient, baseURL(spec), limiterFor(spec, limits.Audnexus, limits.AudnexusBurst))
		return audnexusProber{c}, nil
	case catalogv1alpha1.MetadataProviderWikipedia:
		// Wikimedia's public allowance is 200 rps with a contact User-Agent;
		// 5/5 is plenty for a biography per artist refresh.
		c := wikipedia.New(wikipedia.Config{HTTPClient: httpClient, WikidataBaseURL: baseURL(spec), WikipediaBaseURL: "", Limiter: limiterFor(spec, 5, 5), UserAgent: spec.ContactUserAgent, Language: spec.Language})
		return wikipediaProber{c}, nil
	case catalogv1alpha1.MetadataProviderListenBrainz:
		c := listenbrainz.New(listenbrainz.Config{HTTPClient: httpClient, BaseURL: baseURL(spec), Limiter: limiterFor(spec, listenbrainz.DefaultRate, listenbrainz.DefaultBurst), UserAgent: spec.ContactUserAgent})
		return listenbrainzProber{c}, nil
	case catalogv1alpha1.MetadataProviderAudible:
		// Audible publishes no limit for its catalog API; 2/4 is what Add
		// New's typing needs.
		c := audible.New(audible.Config{HTTPClient: httpClient, BaseURL: baseURL(spec), Limiter: limiterFor(spec, 2, 4), UserAgent: spec.ContactUserAgent})
		return audibleProber{c, spec.Region}, nil

	default:
		return newSupplementaryProber(spec, secret, httpClient)
	}
}

type tmdbProber struct{ c *tmdb.Client }

// probeTMDBMovieID is The Matrix (1999), TMDB id 603 -- one of the platform's
// oldest and most stable catalog entries, chosen only for being a permanent,
// well-formed id. The probe looks it up with Movie() rather than searching:
// SearchMovies was a stub that made no call until gap-fix task X6a, and it
// is still the weaker probe -- a search that answers zero hits proves the
// credential no better than an error does, while a lookup of a fixed id has
// exactly one right answer. It is the same "fixed, stable input" pattern
// audnexusProber below uses.
const probeTMDBMovieID = "603"

func (p tmdbProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.Movie(ctx, probeTMDBMovieID, "")
	return ProbeResult{}, err
}

type openlibraryProber struct{ c *openlibrary.Client }

func (p openlibraryProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.SearchBooks(ctx, "the lord of the rings")
	return ProbeResult{}, err
}

type tvdbProber struct{ c *tvdb.Client }

func (p tvdbProber) Probe(ctx context.Context) (ProbeResult, error) {
	// Updates(since) takes no id at all -- the cleanest possible reachability
	// probe, since there is nothing to get wrong about what it asks for.
	_, err := p.c.Updates(ctx, time.Now().Add(-1*time.Hour))
	return ProbeResult{}, err
}

type musicbrainzProber struct{ c *musicbrainz.Client }

// probeMBArtistID is Radiohead's real, permanent MusicBrainz artist MBID.
// The probe looks it up with Artist() rather than searching, for the reason
// probeTMDBMovieID gives (SearchArtists, likewise a stub until gap-fix task
// X6a, can answer zero hits): a fixed, stable id has one right answer.
const probeMBArtistID = "a74b1b7f-71a5-4011-9441-d0b5e4122711"

func (p musicbrainzProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.Artist(ctx, probeMBArtistID)
	return ProbeResult{}, err
}

type comicvineProber struct{ c *comicvine.Client }

func (p comicvineProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.SearchVolumes(ctx, "batman")
	return ProbeResult{}, err
}

type audnexusProber struct{ c *audnexus.Client }

func (p audnexusProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.Chapters(ctx, "B08G9PRS1K", "us")
	return ProbeResult{}, err
}

type wikipediaProber struct{ c *wikipedia.Client }

// probeWikidataID is Muse's Wikidata entity (MusicBrainz's url-rel for the
// band): a fixed, stable id with one right answer, the pattern the other
// probers use.
const probeWikidataID = "https://www.wikidata.org/wiki/Q22151"

func (p wikipediaProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, _, err := p.c.Biography(ctx, []metadata.Link{{Type: wikipedia.LinkWikidata, URL: probeWikidataID}})
	return ProbeResult{}, err
}

type listenbrainzProber struct{ c *listenbrainz.Client }

// Probe asks for Radiohead's similar artists (probeMBArtistID): a fixed,
// stable id with one right answer.
func (p listenbrainzProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.SimilarArtists(ctx, probeMBArtistID)
	return ProbeResult{}, err
}

type audibleProber struct {
	c      *audible.Client
	region string
}

// probeAudibleTitle is a title every marketplace carries.
const probeAudibleTitle = "The Left Hand of Darkness"

func (p audibleProber) Probe(ctx context.Context) (ProbeResult, error) {
	_, err := p.c.Products(ctx, probeAudibleTitle, "", p.region)
	return ProbeResult{}, err
}
