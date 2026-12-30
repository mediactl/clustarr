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

package metadata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"golang.org/x/time/rate"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/musicbrainz"
	"github.com/mediactl/clustarr/pkg/metadata/clients/tmdb"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

func newTestBus(t *testing.T) events.Bus {
	t.Helper()
	bus := membus.New(clockwork.NewRealClock())
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(context.Background(), events.Default().ForSingleNode()))
	return bus
}

func TestServeRPCLookupReturnsTheProviderDocument(t *testing.T) {
	body, err := os.ReadFile("../../../test/data/metadata/tmdb/movie_27205.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	cl, err := tmdb.New("test-key", srv.Client(), srv.URL, pkgmetadata.NewLimiter(1000, 1))
	require.NoError(t, err)

	reg := &pkgmetadata.Registry{Movies: []pkgmetadata.MovieProvider{cl}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindMovie, IDs: map[string]string{"tmdb": "27205"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))

	require.Empty(t, resp.Error)
	var got pkgmetadata.Movie
	require.NoError(t, json.Unmarshal(resp.Result, &got))
	require.Equal(t, "Inception", got.Title)
}

func TestServeRPCLookupReturnsAnErrorStringOnFailure(t *testing.T) {
	reg := &pkgmetadata.Registry{} // no providers configured
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindMovie, IDs: map[string]string{"tmdb": "1"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

type stubArtistProvider struct{ hit pkgmetadata.SearchHit }

func (p stubArtistProvider) Name() string { return "musicbrainz" }
func (p stubArtistProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{}
}

func (p stubArtistProvider) SearchArtists(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return []pkgmetadata.SearchHit{p.hit}, nil
}

func (p stubArtistProvider) Artist(context.Context, string) (*pkgmetadata.Artist, error) {
	return nil, pkgmetadata.ErrNotFound
}

func (p stubArtistProvider) Albums(context.Context, string) ([]pkgmetadata.Album, error) {
	return nil, nil
}

func (p stubArtistProvider) Album(context.Context, string) (*pkgmetadata.Album, error) {
	return nil, pkgmetadata.ErrNotFound
}

func TestServeRPCSearchDispatchesByKind(t *testing.T) {
	reg := &pkgmetadata.Registry{
		Artists: []pkgmetadata.ArtistProvider{stubArtistProvider{hit: pkgmetadata.SearchHit{Title: "Radiohead"}}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindArtist, Text: "Radiohead"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.Len(t, resp.Results, 1)
	var hit pkgmetadata.SearchHit
	require.NoError(t, json.Unmarshal(resp.Results[0], &hit))
	require.Equal(t, "Radiohead", hit.Title)
}

func TestServeRPCSearchReportsUnsupportedKinds(t *testing.T) {
	reg := &pkgmetadata.Registry{}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindEpisode, Text: "anything"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.NotEmpty(t, resp.Error, "an episode is not searched by title; its series is")
	require.Contains(t, resp.Error, "does not support kind")
}

// TestServeRPCSearchSaysWhenNoProviderIsConfigured: a searchable kind with
// no provider of it is a configuration gap, not an unsupported kind.
func TestServeRPCSearchSaysWhenNoProviderIsConfigured(t *testing.T) {
	bus := newTestBus(t)
	mustServeRPC(t, bus, &pkgmetadata.Registry{})

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindMovie, Text: "Inception"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))

	require.Contains(t, resp.Error, "no movie metadata provider is configured")
	require.NotContains(t, resp.Error, "does not support kind")
}

type failingSearchArtistProvider struct {
	stubArtistProvider
	name string
	err  error
}

func (p failingSearchArtistProvider) Name() string { return p.name }
func (p failingSearchArtistProvider) SearchArtists(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return nil, p.err
}

// TestServeRPCSearchSurfacesEveryProviderFailure is the regression for a
// provider outage reading as "search does not support kind": when every
// configured provider fails, the response says so and carries each
// provider's own error, by name.
func TestServeRPCSearchSurfacesEveryProviderFailure(t *testing.T) {
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{
		failingSearchArtistProvider{name: "musicbrainz", err: &pkgmetadata.RateLimitedError{Provider: "musicbrainz"}},
		failingSearchArtistProvider{name: "mirror", err: fmt.Errorf("dial tcp: connection refused")},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindArtist, Text: "Radiohead"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))

	require.NotContains(t, resp.Error, "does not support kind")
	require.Contains(t, resp.Error, "every artist search provider failed")
	require.Contains(t, resp.Error, "musicbrainz: metadata: musicbrainz: rate limited")
	require.Contains(t, resp.Error, "mirror: dial tcp: connection refused")
	require.NotContains(t, resp.Error, "\n", "one line: it travels into logs and conditions")
	require.Empty(t, resp.Results)
}

func TestServeRPCSearchFallsThroughAFailingProviderToTheNext(t *testing.T) {
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{
		failingSearchArtistProvider{name: "down", err: pkgmetadata.ErrAuth},
		stubArtistProvider{hit: pkgmetadata.SearchHit{Title: "Radiohead"}},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindArtist, Text: "Radiohead"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))

	require.Empty(t, resp.Error)
	require.Equal(t, "musicbrainz", resp.Provider)
	require.Len(t, resp.Results, 1)
}

// TestServeRPCSearchReportsAlbumAsUnsupported: unlike the brief's original
// draft, ArtistProvider (go doc ./pkg/metadata) has no SearchAlbums method --
// only SearchArtists (by text) and Albums(mbArtistID) (list, not search, of
// a known artist's albums). There is no provider surface a MediaKindAlbum
// search could call, so it is unsupported exactly like series, not routed
// to a nonexistent method.
func TestServeRPCSearchReportsAlbumAsUnsupported(t *testing.T) {
	reg := &pkgmetadata.Registry{
		Artists: []pkgmetadata.ArtistProvider{stubArtistProvider{hit: pkgmetadata.SearchHit{Title: "Radiohead"}}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, Text: "OK Computer"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.NotEmpty(t, resp.Error)
}

type stubResolver struct{ add pkgmetadata.ExternalIDs }

func (p stubResolver) Name() string                           { return "wikidata" }
func (p stubResolver) Capabilities() pkgmetadata.Capabilities { return pkgmetadata.Capabilities{} }
func (p stubResolver) Resolve(context.Context, commonv1.MediaKind, pkgmetadata.ExternalIDs) (pkgmetadata.ExternalIDs, error) {
	return p.add, nil
}

func TestServeRPCResolveMergesEveryResolver(t *testing.T) {
	reg := &pkgmetadata.Registry{Resolvers: []pkgmetadata.IDResolver{
		stubResolver{add: pkgmetadata.ExternalIDs{"imdb": "tt1375666"}},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindMovie, IDs: map[string]string{"tmdb": "27205"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataResolve, req, &resp))
	require.Equal(t, "27205", resp.IDs["tmdb"])
	require.Equal(t, "tt1375666", resp.IDs["imdb"])
}

type stubSeriesProvider struct {
	episodes  []pkgmetadata.Episode
	err       error
	wantOrder string
}

func (p stubSeriesProvider) Name() string { return "tvdb" }
func (p stubSeriesProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{}
}

func (p stubSeriesProvider) Series(context.Context, string) (*pkgmetadata.Series, error) {
	return nil, pkgmetadata.ErrNotFound
}

func (p stubSeriesProvider) Episodes(_ context.Context, tvdbID, order string) ([]pkgmetadata.Episode, error) {
	if p.wantOrder != "" && order != p.wantOrder {
		return nil, fmt.Errorf("unexpected order %q", order)
	}
	return p.episodes, p.err
}

func (p stubSeriesProvider) Updates(context.Context, time.Time) ([]string, error) { return nil, nil }

func TestServeRPCLookupListsEpisodesForTaskC6(t *testing.T) {
	reg := &pkgmetadata.Registry{Series: []pkgmetadata.SeriesProvider{stubSeriesProvider{
		wantOrder: "absolute",
		episodes: []pkgmetadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Pilot"},
			{SeasonNumber: 1, EpisodeNumber: 2, Title: "Two"},
		},
	}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{
		Kind: commonv1.MediaKindEpisode,
		IDs:  map[string]string{"tvdb": "121361", "order": "absolute"},
	}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))

	require.Empty(t, resp.Error)
	require.Equal(t, "tvdb", resp.Provider)
	require.Len(t, resp.Results, 2)
	var ep pkgmetadata.Episode
	require.NoError(t, json.Unmarshal(resp.Results[0], &ep))
	require.Equal(t, "Pilot", ep.Title)
}

func TestServeRPCLookupEpisodesRequiresATVDBID(t *testing.T) {
	reg := &pkgmetadata.Registry{}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindEpisode, IDs: map[string]string{"order": "official"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

type stubComicProvider struct {
	issues    []pkgmetadata.ComicIssue
	err       error
	wantVolID string
	// name and lookupBy default to a ComicVine provider.
	name     string
	lookupBy []string
	calls    *[]string
	// hits answer SearchVolumes, recorded in calls as "search:<name>".
	hits []pkgmetadata.SearchHit
}

func (p stubComicProvider) Name() string {
	if p.name == "" {
		return "comicvine"
	}
	return p.name
}

func (p stubComicProvider) Capabilities() pkgmetadata.Capabilities {
	if p.lookupBy == nil {
		return pkgmetadata.Capabilities{LookupBy: []string{pkgmetadata.KeyComicVine}}
	}
	return pkgmetadata.Capabilities{LookupBy: p.lookupBy}
}

func (p stubComicProvider) SearchVolumes(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	if p.calls != nil {
		*p.calls = append(*p.calls, "search:"+p.Name())
	}
	return p.hits, p.err
}

func (p stubComicProvider) Volume(context.Context, pkgmetadata.ExternalIDs) (*pkgmetadata.ComicVolume, error) {
	return nil, pkgmetadata.ErrNotFound
}

func (p stubComicProvider) Issues(_ context.Context, volumeID string) ([]pkgmetadata.ComicIssue, error) {
	if p.calls != nil {
		*p.calls = append(*p.calls, p.Name()+":"+volumeID)
	}
	if p.wantVolID != "" && volumeID != p.wantVolID {
		return nil, fmt.Errorf("unexpected volume id %q", volumeID)
	}
	return p.issues, p.err
}

// TestServeRPCLookupListsIssuesForComicFanout is lookupEpisodes' test
// (TestServeRPCLookupListsEpisodesForTaskC6) mirrored for Comic->Issue:
// Registry.Lookup deliberately has no MediaKindIssue case (Issues(volumeID)
// returns a list, the wrong shape for "first entity from the first provider
// that succeeds"), so rpc.go's lookupIssues serves it directly, the way
// lookupEpisodes serves Episode.
func TestServeRPCLookupListsIssuesForComicFanout(t *testing.T) {
	reg := &pkgmetadata.Registry{Comics: []pkgmetadata.ComicProvider{stubComicProvider{
		wantVolID: "4050-12345",
		issues: []pkgmetadata.ComicIssue{
			{Number: "1", Title: "The Black Sword"},
			{Number: "2", Title: "The Golden Age"},
		},
	}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindIssue, IDs: map[string]string{"comicvine": "4050-12345"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))

	require.Empty(t, resp.Error)
	require.Equal(t, "comicvine", resp.Provider)
	require.Len(t, resp.Results, 2)
	var issue pkgmetadata.ComicIssue
	require.NoError(t, json.Unmarshal(resp.Results[0], &issue))
	require.Equal(t, "The Black Sword", issue.Title)
}

// TestServeRPCLookupIssuesHandsEachIDOnlyToProvidersOfItsKey is the X6b
// fix: a MangaDex Comic's UUID travels under "mangadex" and reaches only a
// provider that looks issues up by that key, and a ComicVine id never
// reaches a MangaDex-only provider.
func TestServeRPCLookupIssuesHandsEachIDOnlyToProvidersOfItsKey(t *testing.T) {
	var calls []string
	reg := &pkgmetadata.Registry{Comics: []pkgmetadata.ComicProvider{
		stubComicProvider{calls: &calls, issues: []pkgmetadata.ComicIssue{{Number: "1"}}},
		stubComicProvider{calls: &calls, name: "mangadex", lookupBy: []string{"mangadex"}, issues: []pkgmetadata.ComicIssue{{Number: "41"}, {Number: "42"}}},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindIssue, IDs: map[string]string{"mangadex": "801513ba-a712-498c-8f57-cae55b38cc92"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, "mangadex", resp.Provider)
	require.Len(t, resp.Results, 2)

	resp = schema.MetadataResponse{}
	req = schema.MetadataRequest{Kind: commonv1.MediaKindIssue, IDs: map[string]string{"comicvine": "4050-12345"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Equal(t, "comicvine", resp.Provider)

	require.Equal(t, []string{"mangadex:801513ba-a712-498c-8f57-cae55b38cc92", "comicvine:4050-12345"}, calls,
		"the ComicVine provider never saw the UUID and the MangaDex one never saw the ComicVine id")
}

func TestServeRPCLookupIssuesNamesEveryProvidersFailure(t *testing.T) {
	reg := &pkgmetadata.Registry{Comics: []pkgmetadata.ComicProvider{
		stubComicProvider{err: fmt.Errorf("upstream 502")},
		stubComicProvider{name: "metron", lookupBy: []string{"metron", "comicvine"}, err: pkgmetadata.ErrNotFound},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindIssue, IDs: map[string]string{"comicvine": "4050-12345"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Contains(t, resp.Error, "comicvine: upstream 502")
	require.Contains(t, resp.Error, "metron: metadata: not found")
}

func TestServeRPCLookupIssuesRequiresAComicVineVolumeID(t *testing.T) {
	reg := &pkgmetadata.Registry{}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindIssue, IDs: map[string]string{}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

type stubAlbumListProvider struct {
	albums       []pkgmetadata.Album
	err          error
	artistErr    error // Artist's answer; ErrNotFound when nil
	wantArtistID string
}

func (p stubAlbumListProvider) Name() string { return "musicbrainz" }
func (p stubAlbumListProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{}
}

func (p stubAlbumListProvider) SearchArtists(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return nil, nil
}

func (p stubAlbumListProvider) Artist(context.Context, string) (*pkgmetadata.Artist, error) {
	if p.artistErr != nil {
		return nil, p.artistErr
	}
	return nil, pkgmetadata.ErrNotFound
}

func (p stubAlbumListProvider) Albums(_ context.Context, mbArtistID string) ([]pkgmetadata.Album, error) {
	if p.wantArtistID != "" && mbArtistID != p.wantArtistID {
		return nil, fmt.Errorf("unexpected artist id %q", mbArtistID)
	}
	return p.albums, p.err
}

func (p stubAlbumListProvider) Album(context.Context, string) (*pkgmetadata.Album, error) {
	return nil, pkgmetadata.ErrNotFound
}

// TestServeRPCLookupListsAlbumsForArtistFanout is lookupEpisodes' own test
// (TestServeRPCLookupListsEpisodesForTaskC6) mirrored for Artist->Album (task
// G2-2): Registry.Lookup(kind=album) only covers the single-release-group
// fetch (keyed by KeyMBReleaseGroup, the gateway's own status.metadata
// path), so rpc.go's lookupAlbums serves the artist's whole release-group
// list instead, when the caller's ids carry KeyMBArtist.
func TestServeRPCLookupListsAlbumsForArtistFanout(t *testing.T) {
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{stubAlbumListProvider{
		wantArtistID: "5b11f4ce-a62d-471e-81fc-a69a8278c7da",
		albums: []pkgmetadata.Album{
			{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: "rg-1"}, Title: "OK Computer", PrimaryType: "Album"},
			{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: "rg-2"}, Title: "Kid A", PrimaryType: "Album"},
		},
	}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{
		Kind: commonv1.MediaKindAlbum,
		IDs:  map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"},
	}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))

	require.Empty(t, resp.Error)
	require.Equal(t, "musicbrainz", resp.Provider)
	require.Len(t, resp.Results, 2)
	var alb pkgmetadata.Album
	require.NoError(t, json.Unmarshal(resp.Results[0], &alb))
	require.Equal(t, "OK Computer", alb.Title)
}

// TestServeRPCLookupAlbumStillUsesRegistryLookupForAReleaseGroupID proves the
// new dispatch in lookup() does not swallow the pre-existing single-album
// fetch: a request keyed by KeyMBReleaseGroup (no KeyMBArtist) still reaches
// Registry.Lookup(kind=album) -> ArtistProvider.Album, never lookupAlbums.
// stubArtistProvider.Album always returns ErrNotFound (unlike .Albums, which
// returns an empty, non-error slice) -- a distinguishable failure mode that
// pins which path actually ran.
func TestServeRPCLookupAlbumStillUsesRegistryLookupForAReleaseGroupID(t *testing.T) {
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{stubArtistProvider{}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBReleaseGroup: "rg-1"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

// TestServeRPCLookupAlbumWithNoIDsFallsThroughToRegistryLookup: neither key
// present falls through to Registry.Lookup, which reports its own "requires
// mb-release-group" error rather than lookupAlbums silently accepting an
// empty artist id.
func TestServeRPCLookupAlbumWithNoIDsFallsThroughToRegistryLookup(t *testing.T) {
	reg := &pkgmetadata.Registry{}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

type stubBookListProvider struct {
	books        []pkgmetadata.Book
	err          error
	wantAuthorID string
}

func (p stubBookListProvider) Name() string { return "openlibrary" }
func (p stubBookListProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{}
}

func (p stubBookListProvider) SearchBooks(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return nil, nil
}

func (p stubBookListProvider) Author(context.Context, pkgmetadata.ExternalIDs) (*pkgmetadata.Author, error) {
	return nil, pkgmetadata.ErrNotFound
}

func (p stubBookListProvider) Books(_ context.Context, authorID string) ([]pkgmetadata.Book, error) {
	if p.wantAuthorID != "" && authorID != p.wantAuthorID {
		return nil, fmt.Errorf("unexpected author id %q", authorID)
	}
	return p.books, p.err
}

func (p stubBookListProvider) Book(context.Context, pkgmetadata.ExternalIDs) (*pkgmetadata.Book, error) {
	return nil, pkgmetadata.ErrNotFound
}

func (p stubBookListProvider) Edition(context.Context, pkgmetadata.ExternalIDs) (*pkgmetadata.Edition, error) {
	return nil, pkgmetadata.ErrNotFound
}

// TestServeRPCLookupListsBooksForAuthorFanout is
// TestServeRPCLookupListsAlbumsForArtistFanout mirrored for Author->Book
// (task G2-2): Registry.Lookup(kind=book) only covers the single-work fetch
// (keyed by KeyOpenLibraryWork, Book's own status.metadata path), so
// rpc.go's lookupBooks serves the author's whole works list instead, when
// the caller's ids carry KeyOpenLibraryAuthor.
func TestServeRPCLookupListsBooksForAuthorFanout(t *testing.T) {
	reg := &pkgmetadata.Registry{Books: []pkgmetadata.BookProvider{stubBookListProvider{
		wantAuthorID: "OL23919A",
		books: []pkgmetadata.Book{
			{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyOpenLibraryWork: "OL45883W"}, Title: "The Hobbit"},
			{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyOpenLibraryWork: "OL27482W"}, Title: "The Fellowship of the Ring"},
		},
	}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{
		Kind: commonv1.MediaKindBook,
		IDs:  map[string]string{pkgmetadata.KeyOpenLibraryAuthor: "OL23919A"},
	}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))

	require.Empty(t, resp.Error)
	require.Equal(t, "openlibrary", resp.Provider)
	require.Len(t, resp.Results, 2)
	var bk pkgmetadata.Book
	require.NoError(t, json.Unmarshal(resp.Results[0], &bk))
	require.Equal(t, "The Hobbit", bk.Title)
}

// TestServeRPCLookupBookStillUsesRegistryLookupForAWorkID proves the new
// dispatch in lookup() does not swallow the pre-existing single-book fetch:
// a request keyed by KeyOpenLibraryWork (no KeyOpenLibraryAuthor) still
// reaches Registry.Lookup(kind=book) -> BookProvider.Book, never
// lookupBooks. stubBookListProvider.Book always returns ErrNotFound (unlike
// .Books, which returns an empty, non-error slice) -- a distinguishable
// failure mode that pins which path actually ran.
func TestServeRPCLookupBookStillUsesRegistryLookupForAWorkID(t *testing.T) {
	reg := &pkgmetadata.Registry{Books: []pkgmetadata.BookProvider{stubBookListProvider{}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindBook, IDs: map[string]string{pkgmetadata.KeyOpenLibraryWork: "OL45883W"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

// TestServeRPCLookupBookWithNoIDsFallsThroughToRegistryLookup: neither key
// present falls through to Registry.Lookup, which -- unlike album/episode/
// issue -- has no "requires X" guard for kind=book (Registry.Lookup's own
// case commonv1.MediaKindBook calls BookProvider.Book(ctx, ids) directly
// with whatever ids it was given), so this pins that the empty-id request
// still resolves through the ordinary single-book path (ErrNotFound from
// the stub) rather than silently being swallowed by lookupBooks.
func TestServeRPCLookupBookWithNoIDsFallsThroughToRegistryLookup(t *testing.T) {
	reg := &pkgmetadata.Registry{Books: []pkgmetadata.BookProvider{stubBookListProvider{}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindBook, IDs: map[string]string{}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
}

// TestIdsOfCoversAlbumAndBook pins the two idsOf cases task G2-1 added
// alongside Registry.Lookup's new album/book support -- without them,
// schema.MetadataResponse.IDs would come back nil for these two kinds even
// though Lookup succeeded, exactly the gap movie/series/artist/author/
// audiobook/comic already avoid.
func TestIdsOfCoversAlbumAndBook(t *testing.T) {
	album := &pkgmetadata.Album{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: "rg-1"}}
	require.Equal(t, map[string]string{pkgmetadata.KeyMBReleaseGroup: "rg-1"}, idsOf(album))

	book := &pkgmetadata.Book{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyOpenLibraryWork: "OL45883W"}}
	require.Equal(t, map[string]string{pkgmetadata.KeyOpenLibraryWork: "OL45883W"}, idsOf(book))
}

// TestServeRPCHandlersCreateASpanPerVerb is review round 1's Important fix:
// the RPC surface previously never called tracing.Start, unlike worker.go
// (which spans both the handler and the nested registry call). Concretely,
// the bus's Serve callback hands each inbound RPC request a bare
// context.Background() -- pkg/events' Requester.Serve does not yet extract
// Clustarr-Trace from the request, a gap tracked and fixed separately by
// the task that owns pkg/events -- so every RPC-triggered provider call ran
// with no parent context at all, and the provider client's own span became
// an orphaned root. This is likely the majority of interactive gateway
// traffic: import-list searches, resolver calls and episode listings.
//
// This test only proves a span is created per RPC verb (name and count),
// per the reviewer's own scoping: proving the eventual parent link is the
// other task's job once it lands, not this test's.
func TestServeRPCHandlersCreateASpanPerVerb(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prevTP) })

	body, err := os.ReadFile("../../../test/data/metadata/tmdb/movie_27205.json")
	require.NoError(t, err)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	movieClient, err := tmdb.New("test-key", srv.Client(), srv.URL, pkgmetadata.NewLimiter(1000, 1))
	require.NoError(t, err)

	reg := &pkgmetadata.Registry{
		Movies:    []pkgmetadata.MovieProvider{movieClient},
		Series:    []pkgmetadata.SeriesProvider{stubSeriesProvider{episodes: []pkgmetadata.Episode{{Title: "Pilot"}}}},
		Resolvers: []pkgmetadata.IDResolver{stubResolver{add: pkgmetadata.ExternalIDs{"imdb": "tt1375666"}}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup,
		schema.MetadataRequest{Kind: commonv1.MediaKindMovie, IDs: map[string]string{"tmdb": "27205"}}, &resp))
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup,
		schema.MetadataRequest{Kind: commonv1.MediaKindEpisode, IDs: map[string]string{"tvdb": "1", "order": "official"}}, &resp))
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch,
		schema.MetadataRequest{Kind: commonv1.MediaKindMovie, Text: "Inception"}, &resp))
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataResolve,
		schema.MetadataRequest{Kind: commonv1.MediaKindMovie, IDs: map[string]string{"tmdb": "27205"}}, &resp))

	seen := map[string]int{}
	for _, s := range recorder.Ended() {
		seen[s.Name()]++
	}
	for _, name := range []string{
		"metadata.rpc.serve.lookup", "metadata.rpc.serve.search", "metadata.rpc.serve.resolve",
		"metadata.rpc.lookup", "metadata.rpc.lookupEpisodes", "metadata.rpc.search", "metadata.rpc.resolve",
	} {
		require.Positive(t, seen[name], "expected at least one ended span named %q, saw spans: %v", name, seen)
	}
}

type stubSeriesSearcher struct {
	pkgmetadata.SeriesProvider // nil: only Name and SearchSeries are called
	hit                        pkgmetadata.SearchHit
}

func (s stubSeriesSearcher) Name() string { return "tvdb" }
func (s stubSeriesSearcher) SearchSeries(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return []pkgmetadata.SearchHit{s.hit}, nil
}

type stubAuthorSearcher struct {
	pkgmetadata.BookProvider // nil: only Name and SearchAuthors are called
	hit                      pkgmetadata.SearchHit
}

func (s stubAuthorSearcher) Name() string { return "openlibrary" }
func (s stubAuthorSearcher) SearchAuthors(context.Context, string) ([]pkgmetadata.SearchHit, error) {
	return []pkgmetadata.SearchHit{s.hit}, nil
}

// TestServeRPCSearchesSeriesAndAuthors: Add New's two new kinds, each
// answered by the configured provider that can search them.
func TestServeRPCSearchesSeriesAndAuthors(t *testing.T) {
	reg := &pkgmetadata.Registry{
		Series: []pkgmetadata.SeriesProvider{stubSeriesSearcher{hit: pkgmetadata.SearchHit{Title: "Breaking Bad", IDs: pkgmetadata.ExternalIDs{"tvdb": "81189"}}}},
		Books:  []pkgmetadata.BookProvider{stubAuthorSearcher{hit: pkgmetadata.SearchHit{Title: "Jane Austen", IDs: pkgmetadata.ExternalIDs{"olauthor": "OL21594A"}}}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	for kind, want := range map[commonv1.MediaKind]string{commonv1.MediaKindSeries: "Breaking Bad", commonv1.MediaKindAuthor: "Jane Austen"} {
		var resp schema.MetadataResponse
		require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, schema.MetadataRequest{Kind: kind, Text: "q"}, &resp))
		require.Empty(t, resp.Error, kind)
		require.Len(t, resp.Results, 1, kind)
		var hit pkgmetadata.SearchHit
		require.NoError(t, json.Unmarshal(resp.Results[0], &hit))
		require.Equal(t, want, hit.Title)
	}
}

type nonSearchingSeries struct{ pkgmetadata.SeriesProvider }

func (nonSearchingSeries) Name() string { return "no-search" }

// TestServeRPCSeriesSearchSkipsProvidersThatCannotSearch: a series
// provider with no search is not a provider to search, so a registry of
// only those says no provider is configured, as for any other kind.
func TestServeRPCSeriesSearchSkipsProvidersThatCannotSearch(t *testing.T) {
	reg := &pkgmetadata.Registry{Series: []pkgmetadata.SeriesProvider{nonSearchingSeries{}}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, schema.MetadataRequest{Kind: commonv1.MediaKindSeries, Text: "q"}, &resp))
	require.Contains(t, resp.Error, "no series metadata provider is configured")
}

type stubPlexProvider struct {
	children *pkgmetadata.PlexChildren
	err      error
	gotIDs   *pkgmetadata.ExternalIDs
}

func (stubPlexProvider) Name() string                           { return "plex" }
func (stubPlexProvider) Capabilities() pkgmetadata.Capabilities { return pkgmetadata.Capabilities{} }

func (p stubPlexProvider) ShowChildren(_ context.Context, ids pkgmetadata.ExternalIDs) (*pkgmetadata.PlexChildren, error) {
	*p.gotIDs = ids
	return p.children, p.err
}

func TestServeRPCLookupEpisodesCarriesPlexIDs(t *testing.T) {
	var gotIDs pkgmetadata.ExternalIDs
	reg := &pkgmetadata.Registry{
		Series: []pkgmetadata.SeriesProvider{stubSeriesProvider{episodes: []pkgmetadata.Episode{
			{SeasonNumber: 1, EpisodeNumber: 1, Title: "Serenity", IDs: pkgmetadata.ExternalIDs{"tvdb": "297989"}},
		}}},
		Plex: []pkgmetadata.PlexProvider{stubPlexProvider{gotIDs: &gotIDs, children: &pkgmetadata.PlexChildren{
			Episodes: []pkgmetadata.PlexEpisode{{Season: 1, Episode: 1, TVDB: "297989", ID: "5d9c127e4eefaa001f6449c2"}},
		}}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindEpisode, IDs: map[string]string{"tvdb": "78874", "order": "official"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	var e pkgmetadata.Episode
	require.NoError(t, json.Unmarshal(resp.Results[0], &e))
	require.Equal(t, "5d9c127e4eefaa001f6449c2", e.PlexID)
	require.Equal(t, pkgmetadata.ExternalIDs{"tvdb": "78874"}, gotIDs, "the show is asked of Plex by its tvdb id")
}

// Plex failing leaves the episode list as TVDB answered it.
func TestServeRPCLookupEpisodesSurvivesPlexFailing(t *testing.T) {
	var gotIDs pkgmetadata.ExternalIDs
	reg := &pkgmetadata.Registry{
		Series: []pkgmetadata.SeriesProvider{stubSeriesProvider{episodes: []pkgmetadata.Episode{{SeasonNumber: 1, EpisodeNumber: 1, Title: "Serenity"}}}},
		Plex:   []pkgmetadata.PlexProvider{stubPlexProvider{gotIDs: &gotIDs, err: pkgmetadata.ErrRateLimited}},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindEpisode, IDs: map[string]string{"tvdb": "78874"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	require.Len(t, resp.Results, 1)
}

// mustServeRPC serves the gateway's RPC verbs on bus for the test and drains
// them when it ends (ServeRPC returns its stop since ADR-0020 §1).
func mustServeRPC(t *testing.T, bus events.Requester, reg *pkgmetadata.Registry) {
	t.Helper()
	stop, err := ServeRPC(bus, reg, nil, nil)
	require.NoError(t, err)
	t.Cleanup(stop)
}

// hardcoverListProvider stands for the Hardcover client in lookupBooks: a
// BookProvider whose Capabilities look up by Hardcover ids, so it is handed
// the Author's spec.hardcoverID and never the Open Library key.
type hardcoverListProvider struct{ stubBookListProvider }

func (hardcoverListProvider) Name() string { return "hardcover" }
func (hardcoverListProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{LookupBy: []string{"hardcover", pkgmetadata.KeyISBN13}}
}

// lookupBooks hands each BookProvider the author id in its own keyspace
// (2026-11-10 design §5.4): Open Library its key, Hardcover the Author's
// spec.hardcoverID -- so Hardcover lists the works when Open Library fails,
// and is not asked at all for an Author without a Hardcover id.
func TestServeRPCLookupBooksHandsHardcoverTheHardcoverID(t *testing.T) {
	reg := &pkgmetadata.Registry{Books: []pkgmetadata.BookProvider{
		stubBookListProvider{wantAuthorID: "OL23919A", err: errors.New("open library is down")},
		hardcoverListProvider{stubBookListProvider{wantAuthorID: "51942", books: []pkgmetadata.Book{
			{IDs: pkgmetadata.ExternalIDs{"hardcover": "141397"}, Title: "Out of My Mind"},
		}}},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{
		Kind: commonv1.MediaKindBook,
		IDs:  map[string]string{pkgmetadata.KeyOpenLibraryAuthor: "OL23919A", "hardcover": "51942"},
	}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, "hardcover", resp.Provider, "Open Library failed; Hardcover listed the works by the Hardcover id")
	require.Len(t, resp.Results, 1)

	// Without a Hardcover id the Author's works come from Open Library
	// alone, and Hardcover is not asked (its stub would refuse the key).
	resp = schema.MetadataResponse{}
	req.IDs = map[string]string{pkgmetadata.KeyOpenLibraryAuthor: "OL23919A"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Contains(t, resp.Error, "open library is down", "nothing else could be asked")

	// Nothing to hand anyone is said as such.
	resp = schema.MetadataResponse{}
	req.IDs = map[string]string{pkgmetadata.KeyOpenLibraryAuthor: ""}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Contains(t, resp.Error, "no book provider lists an author")
}

// A comic search naming a source asks the one provider of that
// MetadataProvider type, one naming none asks the configured providers in
// order as before, and a source no configured provider is of names the
// missing provider rather than an unsupported kind (task C4a; 2026-11-10
// design §5.6, §9.4: Add New's Comics tab offers ComicVine's and MangaDex's
// hits, whose ids are not the same comic's).
func TestServeRPCSearchComicHonoursTheSource(t *testing.T) {
	var calls []string
	reg := &pkgmetadata.Registry{Comics: []pkgmetadata.ComicProvider{
		stubComicProvider{calls: &calls, hits: []pkgmetadata.SearchHit{{IDs: pkgmetadata.ExternalIDs{"comicvine": "18257"}, Title: "Batman", Publisher: "DC Comics", IssueCount: 716}}},
		stubComicProvider{calls: &calls, name: "mangadex", lookupBy: []string{"mangadex"}, hits: []pkgmetadata.SearchHit{{IDs: pkgmetadata.ExternalIDs{"mangadex": "801513ba-a712-498c-8f57-cae55b38cc92"}, Title: "Berserk", Authors: []pkgmetadata.NamedRef{{Name: "Miura Kentarou"}}}}},
	}}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindComic, Text: "berserk", Source: "mangadex"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, "mangadex", resp.Provider)
	require.Len(t, resp.Results, 1)
	var hit pkgmetadata.SearchHit
	require.NoError(t, json.Unmarshal(resp.Results[0], &hit))
	require.Equal(t, "Berserk", hit.Title)
	require.Equal(t, []pkgmetadata.NamedRef{{Name: "Miura Kentarou"}}, hit.Authors, "the hit's new fields cross the bus")
	require.Equal(t, []string{"search:mangadex"}, calls, "ComicVine, first in priority, was not asked")

	calls = nil
	resp = schema.MetadataResponse{}
	req = schema.MetadataRequest{Kind: commonv1.MediaKindComic, Text: "batman"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, "comicvine", resp.Provider, "no source: the first configured provider answers, as before")
	require.NoError(t, json.Unmarshal(resp.Results[0], &hit))
	require.Equal(t, "DC Comics", hit.Publisher)
	require.EqualValues(t, 716, hit.IssueCount)
	require.Equal(t, []string{"search:comicvine"}, calls)

	resp = schema.MetadataResponse{}
	req = schema.MetadataRequest{Kind: commonv1.MediaKindComic, Text: "batman", Source: "metron"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataSearch, req, &resp))
	require.Contains(t, resp.Error, `of type "metron" is configured`, "a source nobody is of names the missing provider")
	require.NotContains(t, resp.Error, "does not support kind")
}

type stubAudiobookAuthorProvider struct {
	name   string
	author *pkgmetadata.Author
	err    error
	calls  *[]string
}

func (p stubAudiobookAuthorProvider) Name() string { return p.name }
func (p stubAudiobookAuthorProvider) Capabilities() pkgmetadata.Capabilities {
	return pkgmetadata.Capabilities{LookupBy: []string{pkgmetadata.KeyASIN}}
}

func (p stubAudiobookAuthorProvider) AudiobookAuthor(_ context.Context, asin string, region string) (*pkgmetadata.Author, error) {
	if p.calls != nil {
		*p.calls = append(*p.calls, p.name+":"+asin+"@"+region)
	}
	return p.author, p.err
}

// An author lookup by Audible ASIN (IDs {"asin", "region"}, the region
// carried as an audiobook's is) goes to the AudiobookAuthors (Audnexus) and
// answers the Author, where one by Open Library id still goes through
// Registry.Lookup to the BookProviders; a not-found answer is ErrNotFound's
// own text on the wire however the provider wrapped it, and no provider
// configured is said as such (task C4a; 2026-11-10 design D11, Add New's
// author link).
func TestServeRPCLookupAuthorByASINAsksTheAudiobookAuthors(t *testing.T) {
	var calls []string
	reg := &pkgmetadata.Registry{
		Books: []pkgmetadata.BookProvider{stubBookListProvider{wantAuthorID: "OL23919A"}},
		AudiobookAuthors: []pkgmetadata.AudiobookAuthorProvider{
			stubAudiobookAuthorProvider{name: "down", calls: &calls, err: errors.New("audnexus: 503")},
			stubAudiobookAuthorProvider{name: "audnexus", calls: &calls, author: &pkgmetadata.Author{
				IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyASIN: "B000AP9A6K"}, Name: "Ursula K. Le Guin", Genres: []string{"Science Fiction & Fantasy"},
			}},
		},
	}
	bus := newTestBus(t)
	mustServeRPC(t, bus, reg)

	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAuthor, IDs: map[string]string{pkgmetadata.KeyASIN: "B000AP9A6K", "region": "uk"}}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, "audnexus", resp.Provider, "the first provider that answers")
	require.Equal(t, map[string]string{pkgmetadata.KeyASIN: "B000AP9A6K"}, resp.IDs)
	var author pkgmetadata.Author
	require.NoError(t, json.Unmarshal(resp.Result, &author))
	require.Equal(t, "Ursula K. Le Guin", author.Name)
	require.Equal(t, []string{"Science Fiction & Fantasy"}, author.Genres)
	require.Equal(t, []string{"down:B000AP9A6K@uk", "audnexus:B000AP9A6K@uk"}, calls, "the region travels in the ids map")

	// No region defaults to Audible's US marketplace, as Registry.Lookup
	// does for an audiobook.
	calls = nil
	req.IDs = map[string]string{pkgmetadata.KeyASIN: "B000AP9A6K"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.Empty(t, resp.Error)
	require.Equal(t, []string{"down:B000AP9A6K@us", "audnexus:B000AP9A6K@us"}, calls)

	// An Open Library author is Registry.Lookup's, untouched: the stub
	// BookProvider answers ErrNotFound and no AudiobookAuthor is asked.
	calls = nil
	resp = schema.MetadataResponse{}
	req.IDs = map[string]string{pkgmetadata.KeyOpenLibraryAuthor: "OL23919A"}
	require.NoError(t, bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	require.NotEmpty(t, resp.Error)
	require.Empty(t, calls)

	// Audnexus answers 404 UPSTREAM_GONE for Tolkien's B000AQ1S22 today;
	// wrapped by the provider or not, the wire carries ErrNotFound itself.
	gone := &pkgmetadata.Registry{AudiobookAuthors: []pkgmetadata.AudiobookAuthorProvider{
		stubAudiobookAuthorProvider{name: "audnexus", err: fmt.Errorf("audnexus: /authors/B000AQ1S22: %w", pkgmetadata.ErrNotFound)},
	}}
	resp = lookup(context.Background(), gone, schema.MetadataRequest{Kind: commonv1.MediaKindAuthor, IDs: map[string]string{pkgmetadata.KeyASIN: "B000AQ1S22", "region": "us"}})
	require.Equal(t, pkgmetadata.ErrNotFound.Error(), resp.Error)

	// Nothing configured is a missing MetadataProvider, not a missing
	// author.
	resp = lookup(context.Background(), &pkgmetadata.Registry{}, schema.MetadataRequest{Kind: commonv1.MediaKindAuthor, IDs: map[string]string{pkgmetadata.KeyASIN: "B000AQ1S22"}})
	require.Contains(t, resp.Error, "no audiobook author metadata provider is configured")
	require.NotEqual(t, pkgmetadata.ErrNotFound.Error(), resp.Error)
}

// A lookup a provider throttled is Busy: the provider said "not now", which
// is no answer about the item, so the caller keeps what it stores and asks
// again (the architect, 2026-12-02, on rev 345's audit: its forced fan-out
// of 387 Artists had MusicBrainz answer 503 to 32 album listings, and each
// stored a failure over albums it had synced). A provider that failed some
// other way after one throttled still leaves the lookup unanswered.
func TestServeRPCLookupAProvidersThrottleIsBusy(t *testing.T) {
	ask := func(t *testing.T, providers ...pkgmetadata.ArtistProvider) schema.MetadataResponse {
		t.Helper()
		bus := newTestBus(t)
		mustServeRPC(t, bus, &pkgmetadata.Registry{Artists: providers})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var resp schema.MetadataResponse
		req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}
		require.NoError(t, bus.Request(ctx, events.RPCMetadataLookup, req, &resp))
		return resp
	}
	throttled := stubAlbumListProvider{err: &pkgmetadata.RateLimitedError{Provider: "musicbrainz"}}
	failed := stubAlbumListProvider{err: errors.New("HTTP 500")}

	resp := ask(t, throttled)
	assert.NotEmpty(t, resp.Error)
	assert.True(t, resp.Busy, "the provider throttled the lookup: %s", resp.Error)

	resp = ask(t, throttled, failed)
	assert.True(t, resp.Busy, "one provider throttled, so the lookup is unanswered: %s", resp.Error)

	resp = ask(t, failed)
	assert.NotEmpty(t, resp.Error)
	assert.False(t, resp.Busy, "the provider answered, with a failure: %s", resp.Error)

	// The same of a lookup of one entity, which the registry answers.
	bus := newTestBus(t)
	mustServeRPC(t, bus, &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{
		stubAlbumListProvider{artistErr: &pkgmetadata.RateLimitedError{Provider: "musicbrainz"}},
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp = schema.MetadataResponse{}
	one := schema.MetadataRequest{Kind: commonv1.MediaKindArtist, IDs: map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}
	require.NoError(t, bus.Request(ctx, events.RPCMetadataLookup, one, &resp))
	assert.NotEmpty(t, resp.Error)
	assert.True(t, resp.Busy, "the provider throttled the artist's lookup: %s", resp.Error)
}

// Every lookup is counted by how it ended: a provider answered, the
// gateway's cache answered, nobody answered (Busy), or it failed. A lookup
// nobody answers changes nothing its caller stores and is not counted
// toward an item's failures, so a provider that throttles for days would
// leave listings quietly stale: the count is what says so
// (ClustarrMetadataLookupsUnanswered; the architect, 2026-12-02).
func TestServeRPCCountsEachLookupByHowItEnded(t *testing.T) {
	count := func(outcome string) float64 {
		return counterValue(t, metrics.MetadataLookupsTotal.WithLabelValues("lookup", string(commonv1.MediaKindAlbum), outcome))
	}
	ask := func(t *testing.T, cache pkgmetadata.Cache, p pkgmetadata.ArtistProvider) schema.MetadataResponse {
		t.Helper()
		bus := newTestBus(t)
		stop, err := ServeRPC(bus, &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{p}}, cache, nil)
		require.NoError(t, err)
		t.Cleanup(stop)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var resp schema.MetadataResponse
		req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}
		require.NoError(t, bus.Request(ctx, events.RPCMetadataLookup, req, &resp))
		return resp
	}
	answered, cached, unanswered, failed := count("answered"), count("cached"), count("unanswered"), count("failed")

	ask(t, nil, stubAlbumListProvider{err: &pkgmetadata.RateLimitedError{Provider: "musicbrainz"}})
	assert.Equal(t, unanswered+1, count("unanswered"), "a throttle")
	ask(t, nil, stubAlbumListProvider{err: errors.New("HTTP 500")})
	assert.Equal(t, failed+1, count("failed"))

	cache, err := pkgmetadata.NewLRUCache(16, clockwork.NewRealClock())
	require.NoError(t, err)
	listing := stubAlbumListProvider{albums: []pkgmetadata.Album{{Title: "Believe"}}}
	ask(t, cache, listing)
	assert.Equal(t, answered+1, count("answered"), "the provider's answer")
	ask(t, cache, stubAlbumListProvider{err: &pkgmetadata.RateLimitedError{Provider: "musicbrainz"}})
	assert.Equal(t, cached+1, count("cached"), "the cache's answer is not the provider's")
	assert.Equal(t, answered+1, count("answered"))
	assert.Equal(t, unanswered+1, count("unanswered"))
}

// The gateway answers before its caller stops waiting. musicbrainzws2
// retries a 429 or 503 itself, five times a second or more apart, and those
// retries ran on until the caller's deadline: the manager read RPCTimeout
// with the gateway's answer not yet written (30 of rev 345's 32). Each
// lookup is cut short of the request's deadline, and one cut there while
// the provider was throttling answers Busy. The real MusicBrainz client
// against a server that only ever answers 503.
func TestServeRPCLookupAnswersBeforeItsCallerStopsWaiting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":"Your requests are exceeding the allowable rate limit."}`, http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	mb, err := musicbrainz.New("clustarr-test/1.0 (test@example.invalid)", srv.Client(), srv.URL, rate.NewLimiter(rate.Inf, 1))
	require.NoError(t, err)
	bus := newTestBus(t)
	mustServeRPC(t, bus, &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{mb}})

	const callerWaits = 2 * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), callerWaits)
	defer cancel()
	began := time.Now()
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}
	require.NoError(t, bus.Request(ctx, events.RPCMetadataLookup, req, &resp), "the answer came while the caller still waited")
	assert.Less(t, time.Since(began), callerWaits)
	assert.NotEmpty(t, resp.Error)
	assert.True(t, resp.Busy, "cut short while the provider throttled: %s", resp.Error)
}

// A lookup the gateway's own rate limiter turns away is Busy, and asks no
// provider; one a provider fails is not (the architect's A3 on set 17's
// kill start, 2026-12-01: the start asked every Artist's album listing at
// once, MusicBrainz's one request a second turned most away, and each was
// stored as an RPCError over synced albums). The real MusicBrainz client,
// its limiter's token spent with the next an hour away, against a server
// that counts what reaches it.
func TestServeRPCLookupALimiterRefusalIsBusy(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, `{"error":"Not Found"}`, http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	ask := func(t *testing.T, lim *rate.Limiter) schema.MetadataResponse {
		t.Helper()
		mb, err := musicbrainz.New("clustarr-test/1.0 (test@example.invalid)", srv.Client(), srv.URL, lim)
		require.NoError(t, err)
		bus := newTestBus(t)
		mustServeRPC(t, bus, &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{mb}})
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var resp schema.MetadataResponse
		req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}
		require.NoError(t, bus.Request(ctx, events.RPCMetadataLookup, req, &resp))
		return resp
	}

	spent := rate.NewLimiter(rate.Every(time.Hour), 1)
	require.True(t, spent.Allow())
	refused := ask(t, spent)
	assert.NotEmpty(t, refused.Error)
	assert.True(t, refused.Busy, "the limiter turned the lookup away: %s", refused.Error)
	assert.Zero(t, hits.Load(), "no provider was asked")

	failed := ask(t, rate.NewLimiter(rate.Inf, 1))
	assert.NotEmpty(t, failed.Error)
	assert.False(t, failed.Busy, "the provider answered, with a failure: %s", failed.Error)
	assert.NotZero(t, hits.Load())
}
