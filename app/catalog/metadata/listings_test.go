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

package metadata_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/metadata"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
)

// batchingProvider stands for MusicBrainz with its artist browse: it answers
// one release group's Album and an artist's releases, and counts both.
type batchingProvider struct {
	stubArtistOnlyProvider
	albums, batches *atomic.Int32
	mu              chan struct{} // guards releases and err
	releases        pkgmetadata.ArtistReleases
	err             error
}

func newBatchingProvider(releases pkgmetadata.ArtistReleases) *batchingProvider {
	p := &batchingProvider{
		stubArtistOnlyProvider: stubArtistOnlyProvider{album: borderWars()},
		albums:                 new(atomic.Int32), batches: new(atomic.Int32),
		mu: make(chan struct{}, 1), releases: releases,
	}
	return p
}

func (p *batchingProvider) Album(ctx context.Context, id string) (*pkgmetadata.Album, error) {
	p.albums.Add(1)
	return p.stubArtistOnlyProvider.Album(ctx, id)
}

func (p *batchingProvider) ArtistReleases(context.Context, string, int) (pkgmetadata.ArtistReleases, error) {
	p.batches.Add(1)
	p.mu <- struct{}{}
	defer func() { <-p.mu }()
	return p.releases, p.err
}

func (p *batchingProvider) set(releases pkgmetadata.ArtistReleases, err error) {
	p.mu <- struct{}{}
	defer func() { <-p.mu }()
	p.releases, p.err = releases, err
}

const (
	cherMBID   = "bfcc6d75-a6a5-4bc6-8282-47aec8531818"
	otherGroup = "4e3f4a9a-3b1c-4d84-9d0b-6d1f0b6c2e11"
)

// release is a one-track release of id.
func release(id string) pkgmetadata.AlbumRelease {
	return pkgmetadata.AlbumRelease{
		IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRelease: id}, Title: id, Status: "Official", TrackCount: 1,
		Media: []pkgmetadata.Medium{{Position: 1, TrackCount: 1, Tracks: []pkgmetadata.Track{{
			IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBRecording: id + "-track"}, Title: "Track", Position: 1, MediumNumber: 1,
		}}}},
	}
}

// listingHarness is the lookup verb over a Listings of its own, with the
// gateway's batches running.
type listingHarness struct {
	recordHarness
	prov     *batchingProvider
	listings *metadata.Listings
	clock    *clockwork.FakeClock
	group    string
}

func newListingHarness(t *testing.T, prov *batchingProvider, docs pkgmetadata.Cache) listingHarness {
	t.Helper()
	clock := clockwork.NewFakeClock()
	kv, err := pkgmetadata.NewLRUCache(1024, clock)
	require.NoError(t, err)
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{prov}}
	listings := metadata.NewListings(kv, reg, clock)
	t.Cleanup(listings.Start(context.Background()))
	h := newRecordHarness(t)
	stop, err := metadata.ServeRPC(h.bus, reg, docs, listings)
	require.NoError(t, err)
	t.Cleanup(stop)
	return listingHarness{
		recordHarness: h, prov: prov, listings: listings, clock: clock,
		group: borderWars().IDs[pkgmetadata.KeyMBReleaseGroup],
	}
}

// ask is an Album's track-listing request for group, naming artist ("" for
// none, as a rescan's).
func (h listingHarness) ask(t *testing.T, group, artist string) schema.MetadataResponse {
	t.Helper()
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: commonv1.MediaKindAlbum, IDs: map[string]string{pkgmetadata.KeyMBReleaseGroup: group}, ArtistMBID: artist}
	require.NoError(t, h.bus.Request(context.Background(), events.RPCMetadataLookup, req, &resp))
	return resp
}

func releasesOf(t *testing.T, resp schema.MetadataResponse) []pkgmetadata.AlbumRelease {
	t.Helper()
	require.Empty(t, resp.Error)
	var a pkgmetadata.Album
	require.NoError(t, json.Unmarshal(resp.Result, &a))
	return a.Releases
}

// answered waits for group's lookup to be answered rather than Busy, while
// a batch runs.
func (h listingHarness) answered(t *testing.T, group, artist string) schema.MetadataResponse {
	t.Helper()
	var resp schema.MetadataResponse
	require.Eventually(t, func() bool {
		resp = h.ask(t, group, artist)
		return !resp.Busy
	}, 5*time.Second, 5*time.Millisecond)
	return resp
}

// A release group's own fetch is kept as its listing, so the next lookup --
// the next manager start's, whose ReleaseCache is empty -- asks the
// provider nothing (talos, 2026-12-03: 6,897 Albums asked MusicBrainz again
// at every manager restart).
func TestAGroupsOwnFetchIsKeptAsItsListing(t *testing.T) {
	h := newListingHarness(t, newBatchingProvider(pkgmetadata.ArtistReleases{}), nil)

	first := releasesOf(t, h.ask(t, h.group, ""))
	second := releasesOf(t, h.ask(t, h.group, ""))

	assert.Equal(t, borderWars().Releases, first)
	assert.Equal(t, first, second, "the listing is the fetch's releases, tracks included")
	assert.EqualValues(t, 1, h.prov.albums.Load(), "the second lookup is the listing's")
}

// The refresh's document lasts 7 days; the listing it writes beside it
// answers the Album's lookups past them.
func TestAListingOutlivesTheRefreshsDocument(t *testing.T) {
	prov := newBatchingProvider(pkgmetadata.ArtistReleases{})
	clock := clockwork.NewFakeClock()
	docs, err := pkgmetadata.NewLRUCache(16, clock)
	require.NoError(t, err)
	kv, err := pkgmetadata.NewLRUCache(16, clock)
	require.NoError(t, err)
	reg := &pkgmetadata.Registry{Artists: []pkgmetadata.ArtistProvider{prov}}
	listings := metadata.NewListings(kv, reg, clock)
	h := newRecordHarness(t)
	stop, err := metadata.ServeRPC(h.bus, reg, docs, listings)
	require.NoError(t, err)
	t.Cleanup(stop)
	alb := &catalogv1alpha1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "border-wars", Namespace: "nv", UID: "border-wars"},
		Spec:       catalogv1alpha1.AlbumSpec{ArtistRef: "berner", ReleaseGroupID: borderWars().IDs[pkgmetadata.KeyMBReleaseGroup]},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(alb).WithStatusSubresource(alb).Build()
	handler := &metadata.Handler{
		Client: c, Reader: c, Cache: docs, Listings: listings, Records: h.records,
		Extended: h.bus.KV(events.BucketMetadataExtended), Registry: reg,
	}
	lh := listingHarness{recordHarness: h, prov: prov, listings: listings, clock: clock, group: alb.Spec.ReleaseGroupID}

	h.handle(t, handler, commonv1.MediaKindAlbum, "nv", "border-wars")
	require.EqualValues(t, 1, prov.albums.Load(), "the refresh asks the provider")
	clock.Advance(8 * 24 * time.Hour)

	assert.Equal(t, borderWars().Releases, releasesOf(t, lh.ask(t, lh.group, "")))
	assert.EqualValues(t, 1, prov.albums.Load(), "past the document's 7 days the listing answers")
}

// A lookup that names its Album's artist and finds no listing waits for the
// artist's batch, which lists every Album of the artist in one browse: none
// of them is fetched alone.
func TestALookupNamingItsArtistWaitsForTheArtistsBatch(t *testing.T) {
	prov := newBatchingProvider(pkgmetadata.ArtistReleases{Complete: true, Total: 3, Groups: map[string][]pkgmetadata.AlbumRelease{
		borderWars().IDs[pkgmetadata.KeyMBReleaseGroup]: {release("bw-1"), release("bw-2")},
		otherGroup: {release("other-1")},
	}})
	h := newListingHarness(t, prov, nil)

	first := h.ask(t, h.group, cherMBID)
	require.True(t, first.Busy, "unanswered while the batch runs, so its caller keeps what it has")
	require.NotEmpty(t, first.Error)

	assert.Equal(t, []pkgmetadata.AlbumRelease{release("bw-1"), release("bw-2")}, releasesOf(t, h.answered(t, h.group, cherMBID)))
	assert.Equal(t, []pkgmetadata.AlbumRelease{release("other-1")}, releasesOf(t, h.ask(t, otherGroup, cherMBID)))
	assert.EqualValues(t, 0, prov.albums.Load(), "no Album was fetched alone")
	assert.EqualValues(t, 1, prov.batches.Load())
}

// A batch cut short at its page bound lists nothing -- any group in it may
// lack releases -- and the artist's Albums are fetched one group at a time.
func TestABatchCutShortListsNothing(t *testing.T) {
	prov := newBatchingProvider(pkgmetadata.ArtistReleases{Complete: false, Total: 100000, Groups: map[string][]pkgmetadata.AlbumRelease{
		borderWars().IDs[pkgmetadata.KeyMBReleaseGroup]: {release("bw-1")},
	}})
	h := newListingHarness(t, prov, nil)

	require.True(t, h.ask(t, h.group, cherMBID).Busy)

	assert.Equal(t, borderWars().Releases, releasesOf(t, h.answered(t, h.group, cherMBID)), "the group's own fetch")
	assert.EqualValues(t, 1, prov.albums.Load())
	assert.EqualValues(t, 1, prov.batches.Load(), "the batch is recorded: the artist is not batched again")
}

// A batch's listing can lack a release credited to another artist, so it
// never replaces one the group's own fetch wrote.
func TestABatchNeverReplacesAGroupsOwnListing(t *testing.T) {
	prov := newBatchingProvider(pkgmetadata.ArtistReleases{Complete: true, Total: 2, Groups: map[string][]pkgmetadata.AlbumRelease{
		borderWars().IDs[pkgmetadata.KeyMBReleaseGroup]: {release("bw-partial")},
		otherGroup: {release("other-1")},
	}})
	h := newListingHarness(t, prov, nil)
	own := releasesOf(t, h.ask(t, h.group, ""))

	require.True(t, h.ask(t, otherGroup, cherMBID).Busy)
	h.answered(t, otherGroup, cherMBID)

	assert.Equal(t, own, releasesOf(t, h.ask(t, h.group, cherMBID)), "the group's own listing stands")
	assert.EqualValues(t, 1, prov.albums.Load())
}

// A failed batch sends the artist's Albums to their own fetches, and the
// artist is batched again only after a while.
func TestAFailedBatchIsTriedAgainOnlyAfterAWhile(t *testing.T) {
	prov := newBatchingProvider(pkgmetadata.ArtistReleases{})
	prov.set(pkgmetadata.ArtistReleases{}, errors.New("musicbrainz: rate limited"))
	h := newListingHarness(t, prov, nil)

	require.True(t, h.ask(t, h.group, cherMBID).Busy)
	assert.Equal(t, borderWars().Releases, releasesOf(t, h.answered(t, h.group, cherMBID)), "fetched alone after the failure")
	require.EqualValues(t, 1, prov.batches.Load())

	h.clock.Advance(16 * time.Minute)
	prov.set(pkgmetadata.ArtistReleases{Complete: true, Total: 1, Groups: map[string][]pkgmetadata.AlbumRelease{otherGroup: {release("other-1")}}}, nil)
	require.True(t, h.ask(t, otherGroup, cherMBID).Busy, "batched again")
	assert.Equal(t, []pkgmetadata.AlbumRelease{release("other-1")}, releasesOf(t, h.answered(t, otherGroup, cherMBID)))
	assert.EqualValues(t, 2, prov.batches.Load())
}
