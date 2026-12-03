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
	"fmt"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/klauspost/compress/zstd"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// A release group's track listing -- its releases with their media and
// tracks, what every Album's reconcile asks the lookup verb for -- is kept
// in the metadata cache's KV tier under a key of its own (owner,
// 2026-12-03, after talos's 6,897 Albums asked MusicBrainz for theirs again
// at every manager restart: the manager's ReleaseCache lives in memory, and
// the refresh's document under the Album's key lasts 7 days). It is written
// three ways:
//
//   - a lookup that asks the provider for the group caches what it got;
//   - the worker's refresh of an Album caches the document's releases;
//   - an artist's batch (ArtistReleaser) lists every release the artist is
//     credited on in a few pages and caches each group it holds that has no
//     listing yet: a lookup that names its Album's artist and finds no
//     listing queues the batch and is answered Busy, so a cold library costs
//     a few pages an artist rather than two or more requests an Album.
//
// A batch's listing can lack a release of the group credited to another
// artist (MusicBrainz lists an artist's releases by credit): it never
// replaces a listing the group's own fetch wrote, and the Album's next
// refresh writes a whole one over it. The refresh's document, read first
// while it is fresh, is whole too.

// listingTTL is how long a release group's listing answers its lookups.
const listingTTL = 30 * 24 * time.Hour

// artistBatchTTL is how long an artist's batch stands: a group it did not
// list (new since, or credited to another artist) is fetched on its own
// until then, and the artist is not batched again.
const artistBatchTTL = 7 * 24 * time.Hour

// artistBatchPages bounds one batch: at most 2,500 releases or 12,500
// tracks, every artist on talos but the most reissued, whose Albums are
// fetched one group at a time instead.
const artistBatchPages = 25

// artistBatchTimeout bounds one batch, its waits for the provider's turns
// included.
const artistBatchTimeout = 10 * time.Minute

// artistBatchRetry is how long an artist whose batch failed is not batched
// again; its lookups ask for their groups alone meanwhile.
const artistBatchRetry = 15 * time.Minute

// artistQueueMax bounds the artists waiting for a batch; past it a lookup
// asks for its group alone.
const artistQueueMax = 1024

// listingEntry is a listing as the cache holds it: the releases' JSON in one
// zstd frame, as the manager's ReleaseCache holds them -- a group's releases
// repeat one another's tracks, and a much-reissued album's JSON would near
// the KV value limit.
type listingEntry struct {
	Z []byte `json:"z"`
	// FromArtist is the artist whose batch listed the group; empty for the
	// group's own fetch, which is whole.
	FromArtist string `json:"fromArtist,omitempty"`
}

// artistBatch is the record of an artist's batch, which keeps the next one
// back for artistBatchTTL.
type artistBatch struct {
	Complete bool `json:"complete"`
	Groups   int  `json:"groups"`
	Total    int  `json:"total"`
}

var listingFrames = sync.OnceValues(func() (*zstd.Encoder, *zstd.Decoder) {
	enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(1<<20), zstd.WithLowerEncoderMem(true), zstd.WithEncoderCRC(false))
	if err != nil { // only for an invalid option
		panic(err)
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(2), zstd.WithDecoderLowmem(true))
	if err != nil {
		panic(err)
	}
	return enc, dec
})

// listingKey and artistBatchKey are the cache keys of a group's listing and
// an artist's batch record.
func listingKey(group string) string { return "release-listing.v1." + events.KVKeyToken(group) }

func artistBatchKey(artist string) string {
	return "release-listing-artist.v1." + events.KVKeyToken(artist)
}

// Listings is the gateway's store of release-group listings and the queue
// of artist batches that fills it, one artist at a time. Its methods are
// safe on a nil *Listings, which keeps nothing and batches nothing.
type Listings struct {
	kv    pkgmetadata.Cache // the KV tier alone: a batch must not flush the in-process tier
	reg   *pkgmetadata.Registry
	clock clockwork.Clock

	mu      sync.Mutex
	queue   []string
	pending map[string]bool      // queued or being batched
	failed  map[string]time.Time // when a batch last failed
	wake    chan struct{}
}

// NewListings is a Listings over kv, the metadata cache's KV tier, batching
// through reg's ArtistReleaser.
func NewListings(kv pkgmetadata.Cache, reg *pkgmetadata.Registry, clock clockwork.Clock) *Listings {
	if clock == nil {
		clock = clockwork.NewRealClock()
	}
	return &Listings{
		kv: kv, reg: reg, clock: clock,
		pending: map[string]bool{}, failed: map[string]time.Time{}, wake: make(chan struct{}, 1),
	}
}

// Get is group's listing, when the cache holds one. A cache that fails is a
// miss.
func (l *Listings) Get(ctx context.Context, group string) ([]pkgmetadata.AlbumRelease, bool) {
	if l == nil || group == "" {
		return nil, false
	}
	e, ok := l.entry(ctx, group)
	if !ok {
		return nil, false
	}
	_, dec := listingFrames()
	raw, err := dec.DecodeAll(e.Z, nil)
	var releases []pkgmetadata.AlbumRelease
	if err == nil {
		err = json.Unmarshal(raw, &releases)
	}
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "metadata: a cached release listing does not decode; asking again", "releaseGroup", group, "err", err)
		return nil, false
	}
	return releases, true
}

func (l *Listings) entry(ctx context.Context, group string) (listingEntry, bool) {
	var e listingEntry
	hit, err := l.kv.Get(ctx, listingKey(group), &e)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "metadata: release listing cache read failed", "releaseGroup", group, "err", err)
		return listingEntry{}, false
	}
	return e, hit
}

// Put caches group's whole listing, from the group's own fetch. An empty one
// is not kept: the next lookup asks again.
func (l *Listings) Put(ctx context.Context, group string, releases []pkgmetadata.AlbumRelease) {
	if l == nil || group == "" || len(releases) == 0 {
		return
	}
	l.put(ctx, group, releases, "")
}

func (l *Listings) put(ctx context.Context, group string, releases []pkgmetadata.AlbumRelease, fromArtist string) bool {
	raw, err := json.Marshal(releases)
	if err == nil {
		enc, _ := listingFrames()
		err = l.kv.Set(ctx, listingKey(group), listingEntry{Z: enc.EncodeAll(raw, nil), FromArtist: fromArtist}, listingTTL)
	}
	if err != nil {
		// A listing not kept is asked for again; it fails nothing.
		logging.FromContext(ctx).WarnContext(ctx, "metadata: release listing not cached", "releaseGroup", group, "err", err)
		return false
	}
	return true
}

// Want reports whether a lookup of a group of artist's that found no listing
// is to wait for artist's batch, which it queues: true while the batch is
// queued or running. False -- ask for the group alone -- when artist is
// empty, no provider batches, the artist was batched within artistBatchTTL
// (the batch did not list the group), its last batch failed within
// artistBatchRetry, or the queue is full.
func (l *Listings) Want(ctx context.Context, artist string) bool {
	if l == nil || artist == "" || l.reg.ArtistReleaser() == nil {
		return false
	}
	l.mu.Lock()
	if l.pending[artist] {
		l.mu.Unlock()
		return true
	}
	if at, ok := l.failed[artist]; ok && l.clock.Since(at) < artistBatchRetry {
		l.mu.Unlock()
		return false
	}
	l.mu.Unlock()

	var done artistBatch
	if hit, err := l.kv.Get(ctx, artistBatchKey(artist), &done); err != nil || hit {
		return false
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending[artist] {
		return true
	}
	if len(l.queue) >= artistQueueMax {
		return false
	}
	l.queue = append(l.queue, artist)
	l.pending[artist] = true
	select {
	case l.wake <- struct{}{}:
	default:
	}
	return true
}

// Start runs the batches, one artist at a time in the order they were
// queued, until stop.
func (l *Listings) Start(ctx context.Context) (stop func()) {
	if l == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			artist, ok := l.next(ctx)
			if !ok {
				return
			}
			l.batch(ctx, artist)
			l.mu.Lock()
			delete(l.pending, artist)
			l.mu.Unlock()
		}
	}()
	return func() { cancel(); <-done }
}

func (l *Listings) next(ctx context.Context) (string, bool) {
	for {
		l.mu.Lock()
		if len(l.queue) > 0 {
			artist := l.queue[0]
			l.queue = l.queue[1:]
			l.mu.Unlock()
			return artist, true
		}
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", false
		case <-l.wake:
		}
	}
}

// batch lists artist's releases and caches each group's that has no listing
// yet. A browse cut short caches none (any group in it may lack releases),
// and either way the batch is recorded, so the artist's lookups ask for
// their groups alone until artistBatchTTL. A failed browse records nothing:
// the artist is batched again after artistBatchRetry.
func (l *Listings) batch(ctx context.Context, artist string) {
	ctx, span := tracing.Start(ctx, "metadata.listings.batch")
	defer span.End()
	logger := logging.FromContext(ctx)

	bctx, cancel := context.WithTimeout(ctx, artistBatchTimeout)
	defer cancel()
	got, err := l.reg.ArtistReleaser().ArtistReleases(bctx, artist, artistBatchPages)
	if err != nil {
		tracing.RecordError(span, err)
		l.mu.Lock()
		l.failed[artist] = l.clock.Now()
		l.mu.Unlock()
		metrics.MetadataArtistBatchesTotal.WithLabelValues("failed").Inc()
		logger.WarnContext(ctx, "metadata: an artist's release batch failed; its Albums ask for their groups alone a while", "artist", artist, "err", err)
		return
	}
	written := 0
	if got.Complete {
		for group, releases := range got.Groups {
			if _, had := l.entry(ctx, group); had {
				continue
			}
			if l.put(ctx, group, releases, artist) {
				written++
			}
		}
	}
	outcome := "complete"
	if !got.Complete {
		outcome = "partial"
	}
	if err := l.kv.Set(ctx, artistBatchKey(artist), artistBatch{Complete: got.Complete, Groups: len(got.Groups), Total: got.Total}, artistBatchTTL); err != nil {
		logger.WarnContext(ctx, "metadata: an artist's batch was not recorded", "artist", artist, "err", err)
	}
	metrics.MetadataArtistBatchesTotal.WithLabelValues(outcome).Inc()
	logger.InfoContext(ctx, "metadata: an artist's releases were listed", "artist", artist, "complete", got.Complete,
		"releases", got.Total, "groups", len(got.Groups), "listed", written)
}

// listedAlbum answers a release group's lookup from its listing: an Album of
// the group's id and releases, which is all an Album's reconcile and a
// rescan read of the lookup (Releases).
func listedAlbum(ctx context.Context, l *Listings, req schema.MetadataRequest) (schema.MetadataResponse, bool) {
	group := req.IDs[pkgmetadata.KeyMBReleaseGroup]
	releases, ok := l.Get(ctx, group)
	if !ok {
		return schema.MetadataResponse{}, false
	}
	doc := pkgmetadata.Album{IDs: pkgmetadata.ExternalIDs{pkgmetadata.KeyMBReleaseGroup: group}, Releases: releases}
	result, err := json.Marshal(&doc)
	if err != nil {
		return schema.MetadataResponse{}, false
	}
	answeredFromCache(ctx)
	return schema.MetadataResponse{Kind: req.Kind, IDs: idsOf(&doc), Result: result}, true
}

// awaitingBatch is a release group's lookup answered while its artist's
// batch is queued or running: Busy, so its caller keeps what it has and asks
// again at its retry, when the listing is there.
func awaitingBatch(req schema.MetadataRequest) schema.MetadataResponse {
	return schema.MetadataResponse{
		Kind: req.Kind,
		Error: fmt.Sprintf("metadata: release group %s: the releases of artist %s are being listed; ask again",
			req.IDs[pkgmetadata.KeyMBReleaseGroup], req.ArtistMBID),
		Busy: true,
	}
}
