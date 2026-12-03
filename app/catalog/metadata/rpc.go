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
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/extid"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// rpcVerb names one of ServeRPC's three subjects, for the outer per-request
// span name (see ServeRPC).
type rpcVerb struct {
	name string
	fn   func(context.Context, schema.MetadataRequest) schema.MetadataResponse
}

// ServeRPC registers the gateway's three request/reply methods --
// rpc.catalog.metadata.{lookup,search,resolve} -- in the catalog
// queue group. Unlike Handler, these never touch a Kubernetes object: the
// caller (an import list, an interactive lookup) supplies ids and gets a
// provider document back.
//
// The bus hands every inbound RPC request a bare context.Background():
// pkg/events' Requester.Serve does not yet extract Clustarr-Trace from the
// request onto the context it passes handlers (a gap tracked and fixed
// separately, by the task that owns pkg/events). Without a span started
// here, every RPC-triggered provider call ran with no parent at all and the
// provider client's own span became an orphaned root -- likely the majority
// of interactive gateway traffic: import-list searches, resolver calls and
// episode listings. The outer span opened in the Serve callback below, and
// the per-verb span each of lookup/lookupEpisodes/search/resolve opens
// immediately, at least make that traffic traced today; once pkg/events
// extracts the trace header, both spans get a real parent for free.
//
// stop drains the three responders (events.Requester.Serve's stop), for the
// gateway's runnable to call at <-ctx.Done() (ADR-0020 §1).
//
// listings is the store of release-group track listings and the artist
// batches that fill it (Listings); nil keeps none.
func ServeRPC(bus events.Requester, reg *pkgmetadata.Registry, cache pkgmetadata.Cache, listings *Listings) (stop func(), err error) {
	verbs := map[string]rpcVerb{
		events.RPCMetadataLookup: {name: "lookup", fn: func(ctx context.Context, req schema.MetadataRequest) schema.MetadataResponse {
			return lookupWith(ctx, reg, cache, listings, req)
		}},
		events.RPCMetadataSearch: {name: "search", fn: func(ctx context.Context, req schema.MetadataRequest) schema.MetadataResponse {
			return search(ctx, reg, req)
		}},
		events.RPCMetadataResolve: {name: "resolve", fn: func(ctx context.Context, req schema.MetadataRequest) schema.MetadataResponse {
			return resolve(ctx, reg, req)
		}},
	}
	var stops []func()
	stopAll := func() { stopConcurrently(stops...) }
	for subject, v := range verbs {
		v := v
		s, err := bus.Serve(subject, events.QueueGroupCatalog, func(ctx context.Context, data []byte) ([]byte, error) {
			ctx, span := tracing.Start(ctx, "metadata.rpc.serve."+v.name)
			defer span.End()

			var req schema.MetadataRequest
			if err := json.Unmarshal(data, &req); err != nil {
				tracing.RecordError(span, err)
				return nil, fmt.Errorf("metadata: decode MetadataRequest: %w", err)
			}
			lookupCtx, cancel := answerable(ctx)
			lookupCtx, fromCache := withCacheMark(lookupCtx)
			resp := v.fn(lookupCtx, req)
			cancel()
			metrics.MetadataLookupsTotal.WithLabelValues(v.name, string(req.Kind), outcomeOf(resp, fromCache.Load())).Inc()
			if resp.Error != "" {
				tracing.RecordError(span, errors.New(resp.Error))
			}
			return json.Marshal(resp)
		})
		if err != nil {
			stopAll()
			return nil, fmt.Errorf("metadata: serve %s: %w", subject, err)
		}
		stops = append(stops, s)
	}
	return stopAll, nil
}

// lookup answers rpc.catalog.metadata.lookup. MediaKindEpisode and
// MediaKindIssue are both verbs pkg/metadata.Registry.Lookup deliberately
// does not support (its switch covers every kind whose provider call
// returns one entity; Episode and Issue are each a list scoped by their
// parent's id -- SeriesProvider.Episodes(tvdbID, order) and
// ComicProvider.Issues(volumeID) -- and "first entity from the first
// provider that succeeds" is the wrong shape for a list, see
// Registry.Lookup's own default case) -- dispatch them to lookupEpisodes and
// lookupIssues respectively before falling through to Registry.Lookup for
// every other kind, which now also covers album and book (task G2-1;
// Registry.Lookup's switch).
//
// MediaKindAlbum is dispatched a third way: Registry.Lookup(kind=album)
// already covers the single-release-group fetch the gateway's Handler uses
// for status.metadata (keyed by pkgmetadata.KeyMBReleaseGroup), so unlike
// Episode/Issue it is NOT unconditionally redirected. Task G2-2's Artist
// reconciler needs a second, list-shaped call this switch did not have --
// ArtistProvider.Albums(mbArtistID), an artist's whole release-group list,
// the same "list scoped by the parent's id" shape as Episodes/Issues -- so
// it is dispatched to lookupAlbums, but only when the caller's ids carry
// pkgmetadata.KeyMBArtist (a release-group lookup never sets it; an artist's
// album-list lookup never sets KeyMBReleaseGroup), rather than by adding a
// MediaKindAlbums-shaped kind the CRD's MediaKind enum has no member for.
//
// MediaKindBook is dispatched the same third way, for the identical reason:
// Registry.Lookup(kind=book) already covers the single-work fetch Book's own
// reconciler uses for its status.metadata (keyed by
// pkgmetadata.KeyOpenLibraryWork), so it is not unconditionally redirected
// either. Task G2-2's Author reconciler needs the list-shaped call this
// switch did not have -- BookProvider.Books(authorID), an author's whole
// works list -- dispatched to lookupBooks only when the caller's ids carry
// pkgmetadata.KeyOpenLibraryAuthor (a single-work fetch never sets it; an
// author's book-list lookup never sets KeyOpenLibraryWork), the same
// disjoint-key trick lookupAlbums uses to share req.Kind=Album with
// Registry.Lookup's own album case without colliding.
//
// MediaKindAuthor is dispatched the same way (task C4a, 2026-11-10 design
// D11): Registry.Lookup(kind=author) asks the BookProviders by Open
// Library id, and an Audible author -- IDs carrying pkgmetadata.KeyASIN,
// which no Open Library lookup sets -- goes to lookupAudiobookAuthor and
// reg.AudiobookAuthors (Audnexus), for Add New's author link.
func lookup(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	return lookupWith(ctx, reg, nil, nil, req)
}

// lookupWith is lookup with the gateway's cache and listings, which answer a
// release group's lookup before any provider is asked: the refresh's
// document (cachedAlbum), then the group's listing (listedAlbum). With
// neither, a lookup that names its Album's artist waits for the artist's
// batch (Listings.Want, answered Busy); any other asks the provider for the
// group, whose listing it caches.
func lookupWith(ctx context.Context, reg *pkgmetadata.Registry, cache pkgmetadata.Cache, listings *Listings, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookup")
	defer span.End()

	switch req.Kind {
	case commonv1.MediaKindEpisode:
		return lookupEpisodes(ctx, reg, req)
	case commonv1.MediaKindIssue:
		return lookupIssues(ctx, reg, req)
	case commonv1.MediaKindAlbum:
		if _, ok := req.IDs[pkgmetadata.KeyMBArtist]; ok {
			return lookupAlbums(ctx, reg, cache, req)
		}
		if resp, ok := cachedAlbum(ctx, cache, req); ok {
			return resp
		}
		if resp, ok := listedAlbum(ctx, listings, req); ok {
			return resp
		}
		if listings.Want(ctx, req.ArtistMBID) {
			return awaitingBatch(req)
		}
	case commonv1.MediaKindBook:
		if _, ok := req.IDs[pkgmetadata.KeyOpenLibraryAuthor]; ok {
			return lookupBooks(ctx, reg, req)
		}
	case commonv1.MediaKindAuthor:
		if _, ok := req.IDs[pkgmetadata.KeyASIN]; ok {
			return lookupAudiobookAuthor(ctx, reg, req)
		}
	}

	fetchCtx, fetchSpan := tracing.Start(ctx, "metadata.Registry.Lookup")
	v, err := reg.Lookup(fetchCtx, req.Kind, req.IDs)
	if err != nil {
		tracing.RecordError(fetchSpan, err)
		fetchSpan.End()
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	fetchSpan.End()
	if album, ok := v.(*pkgmetadata.Album); ok {
		listings.Put(ctx, req.IDs[pkgmetadata.KeyMBReleaseGroup], album.Releases)
	}

	result, err := json.Marshal(v)
	if err != nil {
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	return schema.MetadataResponse{Kind: req.Kind, IDs: idsOf(v), Result: result}
}

// cachedAlbum answers a release group's lookup -- the track listing every
// Album's reconcile asks for (album.Reconciler.syncTracks) -- from the
// document the metadata worker cached when it refreshed that Album: the
// same Registry.Lookup(kind=album) answer, releases, media and recordings
// included, under the same key (cacheKey over the Album's
// {mb-release-group} ids, target.go's externalIDs). Without it every
// lookup asked MusicBrainz again, at one request a second shared with the
// whole gateway: on talos (2026-11-15) 1,082 of 1,092 Albums retried it
// every 30 s behind a 10 s deadline, nearly every request was abandoned
// mid-call, and only 10 got an answer in four and a half days, while the
// cache held every one of them.
//
// It only reads. A miss falls through to the provider, and that answer is
// not cached: the worker caches a document after enriching it (crosswalk
// ids, artwork), and a refresh that took the lookup's bare document from
// the cache would serve the Album without them. A cache that fails is a
// miss, never the lookup's failure.
func cachedAlbum(ctx context.Context, cache pkgmetadata.Cache, req schema.MetadataRequest) (schema.MetadataResponse, bool) {
	if cache == nil {
		return schema.MetadataResponse{}, false
	}
	var v pkgmetadata.Album
	hit, err := cache.Get(ctx, cacheKey(commonv1.MediaKindAlbum, pkgmetadata.ExternalIDs(req.IDs)), &v)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "metadata: album lookup: cache read failed; asking the provider", "ids", req.IDs, "err", err)
		return schema.MetadataResponse{}, false
	}
	if !hit {
		return schema.MetadataResponse{}, false
	}
	result, err := json.Marshal(&v)
	if err != nil {
		return schema.MetadataResponse{}, false
	}
	answeredFromCache(ctx)
	return schema.MetadataResponse{Kind: req.Kind, IDs: idsOf(&v), Result: result}, true
}

// lookupEpisodes is the Task C6 contract: Kind=MediaKindEpisode,
// IDs={"tvdb": tvdbID, "order": order}, order a plain string matching
// SeriesProvider.Episodes' own parameter (not pkg/metadata's typed
// SeasonOrder, which that method does not take). Answers with Results, one
// JSON-encoded pkg/metadata.Episode per entry, first SeriesProvider-that-
// succeeds over reg.Series.
func lookupEpisodes(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookupEpisodes")
	defer span.End()

	tvdbID, ok := req.IDs[pkgmetadata.KeyTVDB]
	if !ok {
		err := fmt.Errorf("metadata: episode lookup requires %q in ids", pkgmetadata.KeyTVDB)
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	order := req.IDs["order"]
	var lastErr error
	refused := false // a provider this gateway's limiter turned away
	for _, p := range reg.Series {
		epCtx, epSpan := tracing.Start(ctx, "metadata.SeriesProvider.Episodes")
		episodes, err := p.Episodes(epCtx, tvdbID, order)
		if err != nil {
			tracing.RecordError(epSpan, err)
			epSpan.End()
			lastErr = err
			refused = refused || unanswered(err)
			continue
		}
		epSpan.End()
		withPlexIDs(ctx, reg, pkgmetadata.ExternalIDs{pkgmetadata.KeyTVDB: tvdbID}, episodes)
		return schema.MetadataResponse{Kind: req.Kind, Provider: p.Name(), Results: marshalAll(episodes)}
	}
	if lastErr == nil {
		lastErr = pkgmetadata.ErrNotFound
	}
	tracing.RecordError(span, lastErr)
	return failure(req.Kind, lastErr, refused)
}

// lookupIssues is lookupEpisodes' counterpart for Comic->Issue: Kind=
// MediaKindIssue, IDs carrying the comic's source id under its source's own
// key -- {"comicvine": volumeID} (ComicVine's "4050-NNNNN" or bare
// number) or {"mangadex": mangaUUID}, the two sources ComicSpec.Source
// admits. There is no single-issue-by-id call: ComicProvider.Issues takes
// the volume's id and returns every issue in it. Answers with Results, one
// JSON-encoded pkg/metadata.ComicIssue per entry, from the first
// ComicProvider that succeeds among those whose Capabilities().LookupBy
// names that key. This is the RPC path G2-2's Comic reconciler calls to
// fan issues out onto Issue objects -- ComicVolume itself (what
// Registry.Lookup(kind=comic) and this gateway's Handler fetch) never
// carries its issue list; Volume() and Issues() are separate calls,
// exactly as Series() and Episodes() are separate TVDB calls.
//
// ComicProvider.Issues' volumeID carries no key, so only the providers
// that declare the key may see the value: before this filter every
// provider was handed a ComicVine id, and the gateway filed a MangaDex
// Comic's UUID under "comicvine" too (target.go) -- a provider cannot tell
// whose id it was given, and one that could not use it had to recognise
// that from the value's shape alone.
//
// req.Numbering (a pkgmetadata.IssueNumbering; "chapters" for a manga
// Comic whose specialVersion is not volumeAsIssue, 2026-11-10 design D10)
// reaches a provider that is a pkgmetadata.IssueNumberer through
// IssuesNumbered; every other provider, and every request naming no
// numbering, goes through Issues as before.
func lookupIssues(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookupIssues")
	defer span.End()

	key, volumeID := comicSourceID(req.IDs)
	if key == "" {
		err := fmt.Errorf("metadata: issue lookup requires %q or %q in ids", pkgmetadata.KeyComicVine, extid.KeyMangaDex)
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	numbering := pkgmetadata.IssueNumbering(req.Numbering)
	var errs []error
	for _, p := range reg.Comics {
		if !slices.Contains(p.Capabilities().LookupBy, key) {
			continue
		}
		isCtx, isSpan := tracing.Start(ctx, "metadata.ComicProvider.Issues")
		var issues []pkgmetadata.ComicIssue
		var err error
		if n, ok := p.(pkgmetadata.IssueNumberer); ok && numbering != pkgmetadata.IssueNumberingDefault {
			issues, err = n.IssuesNumbered(isCtx, volumeID, numbering)
		} else {
			issues, err = p.Issues(isCtx, volumeID)
		}
		if err != nil {
			tracing.RecordError(isSpan, err)
			isSpan.End()
			errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
			continue
		}
		isSpan.End()
		return schema.MetadataResponse{Kind: req.Kind, Provider: p.Name(), Results: marshalAll(issues)}
	}
	err := errors.Join(errs...)
	if err == nil {
		err = fmt.Errorf("metadata: no comic provider looks issues up by %q: %w", key, pkgmetadata.ErrNotFound)
	}
	tracing.RecordError(span, err)
	return failure(req.Kind, err, false)
}

// comicSourceID returns the key and value of the comic source id in ids:
// ComicVine's when present, else MangaDex's, else nothing.
func comicSourceID(ids map[string]string) (key, value string) {
	for _, k := range []string{pkgmetadata.KeyComicVine, extid.KeyMangaDex} {
		if v := ids[k]; v != "" {
			return k, v
		}
	}
	return "", ""
}

// lookupAlbums is Artist->Album's counterpart to lookupEpisodes/lookupIssues:
// Kind=MediaKindAlbum, IDs={"mb-artist": mbArtistID} (pkgmetadata.KeyMBArtist
// -- the same key Registry.Lookup(kind=artist) already keys by) rather than
// pkgmetadata.KeyMBReleaseGroup, which is what a single-album fetch
// (Registry.Lookup(kind=album), used by the gateway's Handler for
// status.metadata) keys by -- see lookup()'s own doc comment for why the two
// share req.Kind but dispatch on which id key is present. Answers with
// Results, one JSON-encoded pkg/metadata.Album per release group, first
// ArtistProvider-that-succeeds over reg.Artists. This is the RPC path task
// G2-2's Artist reconciler calls to fan albums out onto Album objects --
// ArtistProvider.Artist(mbArtistID) (what this gateway's Handler fetches for
// status.metadata) never carries its album list; Artist() and Albums() are
// separate MusicBrainz calls, exactly as Series() and Episodes() are
// separate TVDB calls.
func lookupAlbums(ctx context.Context, reg *pkgmetadata.Registry, cache pkgmetadata.Cache, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookupAlbums")
	defer span.End()

	mbArtistID := req.IDs[pkgmetadata.KeyMBArtist]
	key := cacheKey(albumListKind, pkgmetadata.ExternalIDs{pkgmetadata.KeyMBArtist: mbArtistID})
	if cache != nil {
		var cached albumList
		hit, err := cache.Get(ctx, key, &cached)
		if err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "metadata: artist album list: cache read failed; asking the provider", "mbid", mbArtistID, "err", err)
		} else if hit {
			answeredFromCache(ctx)
			return schema.MetadataResponse{Kind: req.Kind, Provider: cached.Provider, Results: marshalAll(cached.Albums)}
		}
	}
	var lastErr error
	refused := false // a provider this gateway's limiter turned away
	for _, p := range reg.Artists {
		aCtx, aSpan := tracing.Start(ctx, "metadata.ArtistProvider.Albums")
		albums, err := p.Albums(aCtx, mbArtistID)
		if err != nil {
			tracing.RecordError(aSpan, err)
			aSpan.End()
			lastErr = err
			refused = refused || unanswered(err)
			continue
		}
		aSpan.End()
		if cache != nil {
			if err := cache.Set(ctx, key, albumList{Provider: p.Name(), Albums: albums}, albumListTTL); err != nil {
				logging.FromContext(ctx).WarnContext(ctx, "metadata: artist album list: cache write failed", "mbid", mbArtistID, "err", err)
			}
		}
		return schema.MetadataResponse{Kind: req.Kind, Provider: p.Name(), Results: marshalAll(albums)}
	}
	if lastErr == nil {
		lastErr = pkgmetadata.ErrNotFound
	}
	tracing.RecordError(span, lastErr)
	return failure(req.Kind, lastErr, refused)
}

// albumListKind keys an artist's album list in the gateway's cache
// (lookupAlbums): its own namespace beside the documents the worker caches
// by kind, since a list is no item's document.
const albumListKind commonv1.MediaKind = "albumlist"

// albumListTTL is how long an artist's fetched album list answers its
// listing from the cache: a day, so a release group MusicBrainz gains shows
// within one, while the listing every Artist's fan-out asks for after a
// manager restart or a spec edit costs MusicBrainz nothing (talos,
// 2026-11-16: 28 of 145 Artists' listings, a popular artist's several
// pages, failed for days on MusicBrainz's one request a second). A failed
// fetch is not cached.
const albumListTTL = 24 * time.Hour

// albumList is an artist's album list as the gateway caches it.
type albumList struct {
	Provider string              `json:"provider"`
	Albums   []pkgmetadata.Album `json:"albums"`
}

// lookupBooks is Author->Book's counterpart to lookupAlbums: Kind=
// MediaKindBook, IDs={"olauthor": authorID} (pkgmetadata.KeyOpenLibraryAuthor
// -- the same key Registry.Lookup(kind=author) already keys by) rather than
// pkgmetadata.KeyOpenLibraryWork, which is what a single-book fetch
// (Registry.Lookup(kind=book), used by Book's own reconciler for its
// status.metadata) keys by -- see lookup()'s own doc comment for why the two
// share req.Kind but dispatch on which id key is present. Answers with
// Results, one JSON-encoded pkg/metadata.Book per work, first
// BookProvider-that-succeeds over reg.Books. This is the RPC path task
// G2-2's Author reconciler calls to fan books out onto Book objects --
// BookProvider.Author(ids) (what this gateway's Handler fetches for
// status.metadata) never carries its work list; Author() and Books() are
// separate Open Library calls, exactly as Series()/Episodes() and
// Artist()/Albums() are each two separate provider calls.
func lookupBooks(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookupBooks")
	defer span.End()

	var lastErr error
	refused := false // a provider this gateway's limiter turned away
	asked := 0
	for _, p := range reg.Books {
		authorID := bookListAuthorID(p, req.IDs)
		if authorID == "" {
			continue
		}
		asked++
		bCtx, bSpan := tracing.Start(ctx, "metadata.BookProvider.Books")
		books, err := p.Books(bCtx, authorID)
		if err != nil {
			tracing.RecordError(bSpan, err)
			bSpan.End()
			lastErr = err
			refused = refused || unanswered(err)
			continue
		}
		bSpan.End()
		return schema.MetadataResponse{Kind: req.Kind, Provider: p.Name(), Results: marshalAll(books)}
	}
	if lastErr == nil {
		lastErr = pkgmetadata.ErrNotFound
		if asked == 0 {
			lastErr = fmt.Errorf("metadata: no book provider lists an author by %v: %w", slices.Sorted(maps.Keys(req.IDs)), pkgmetadata.ErrUnsupported)
		}
	}
	tracing.RecordError(span, lastErr)
	return failure(req.Kind, lastErr, refused)
}

// lookupAudiobookAuthor answers an Audible author by ASIN: Kind=
// MediaKindAuthor, IDs={"asin": <author ASIN>, "region": <marketplace>},
// the region carried in the ids map as Registry.Lookup(kind=audiobook)
// carries it (target.go's externalIDs) and defaulting to "us" as there,
// from the first pkgmetadata.AudiobookAuthorProvider (reg.AudiobookAuthors,
// Audnexus's /authors/{asin}) that answers. The answer is the
// pkgmetadata.Author, JSON-encoded, with its ids (the ASIN). It serves Add
// New's author link (2026-11-10 design D11): an Audiobook whose bookRef
// resolves no Book takes its authorRef from the Author the library holds
// under this author's name.
//
// An author Audnexus has no page for -- it answers 404 UPSTREAM_GONE for
// Tolkien's B000AQ1S22 today -- is pkgmetadata.ErrNotFound, and the
// response carries exactly that error's text, however a provider wrapped
// it, so the caller reads not-found off the wire as it does from
// Registry.Lookup. No provider configured is a different failure (a
// missing MetadataProvider), said as such.
func lookupAudiobookAuthor(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.lookupAudiobookAuthor")
	defer span.End()

	asin := req.IDs[pkgmetadata.KeyASIN]
	if asin == "" {
		err := fmt.Errorf("metadata: audiobook author lookup requires %q in ids", pkgmetadata.KeyASIN)
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	region := req.IDs["region"]
	if region == "" {
		region = "us"
	}
	if len(reg.AudiobookAuthors) == 0 {
		err := errors.New("metadata: no audiobook author metadata provider is configured")
		tracing.RecordError(span, err)
		return failure(req.Kind, err, false)
	}
	var errs []error
	for _, p := range reg.AudiobookAuthors {
		aCtx, aSpan := tracing.Start(ctx, "metadata.AudiobookAuthorProvider.AudiobookAuthor")
		author, err := p.AudiobookAuthor(aCtx, asin, region)
		if err != nil {
			tracing.RecordError(aSpan, err)
			aSpan.End()
			errs = append(errs, fmt.Errorf("%s: %w", p.Name(), err))
			continue
		}
		aSpan.End()
		result, err := json.Marshal(author)
		if err != nil {
			tracing.RecordError(span, err)
			return failure(req.Kind, err, false)
		}
		return schema.MetadataResponse{Kind: req.Kind, Provider: p.Name(), IDs: idsOf(author), Result: result}
	}
	err := errors.Join(errs...)
	if errors.Is(err, pkgmetadata.ErrNotFound) {
		// The sentinel's own text, not a provider's wrapping of it: the
		// caller matches the wire string against ErrNotFound.
		err = pkgmetadata.ErrNotFound
	}
	tracing.RecordError(span, err)
	return failure(req.Kind, err, false)
}

// bookListAuthorID is the author id p lists works by, from the request's
// ids: a provider that looks up by Hardcover ids (its Capabilities name
// extid.KeyHardcover) takes the Author's spec.hardcoverID, every other the
// Open Library key, and a provider the request carries no id for is not
// asked (2026-11-10 design §5.4: "spec.hardcoverID resolves the Hardcover
// author for the book list when set"). Handing Hardcover the Open Library
// key, as this once did, was refused before any request; handing Open
// Library a Hardcover id would be a request for nobody's works.
func bookListAuthorID(p pkgmetadata.BookProvider, ids map[string]string) string {
	if slices.Contains(p.Capabilities().LookupBy, extid.KeyHardcover) {
		return ids[extid.KeyHardcover]
	}
	return ids[pkgmetadata.KeyOpenLibraryAuthor]
}

// search dispatches by kind. Only the kinds whose Provider interface (go doc
// ./pkg/metadata) has a search method are supported: movie, artist, book,
// comic -- plus series and author, which Add New (2026-09-29) searches
// through the optional SeriesSearcher and AuthorSearcher a configured
// provider may also implement (TVDB, Open Library), since SeriesProvider is
// spec-pinned without one and SearchBooks finds works, not authors. album
// has none: ArtistProvider exposes SearchArtists (by text) and
// Albums(mbArtistID) (list, not search, of a known artist's albums) but no
// SearchAlbums; there is no provider surface to route an album search to,
// so it is reported as an unsupported kind. audiobook is searched through
// the AudiobookSearchers (Audible's catalog, 2026-11-10 design §5.6), by
// title in the request's region (the audiobook root's).
//
// Three failures are told apart, because they send an operator to three
// different places: a kind no provider interface can search (a caller
// bug), a searchable kind with no provider of it configured (a missing
// MetadataProvider), and a searchable kind whose every configured provider
// failed (an outage) -- the last carrying each provider's own error, by
// name. The second and third used to fall through to the first, so a
// provider outage read as "search does not support kind".
//
// req.Source (task C4a) narrows any kind's search to the one provider of
// that MetadataProvider type -- a comic search naming "mangadex" asks
// MangaDex alone, where the unnamed search asks the first configured comic
// provider; a source no configured provider is of is the second failure,
// naming the source.
func search(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.search")
	defer span.End()

	var resp schema.MetadataResponse
	switch req.Kind {
	case commonv1.MediaKindMovie:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.MovieProvider.SearchMovies", reg.Movies,
			func(ctx context.Context, p pkgmetadata.MovieProvider) ([]pkgmetadata.MovieHit, error) {
				return p.SearchMovies(ctx, req.Text, int(req.Year))
			})
	case commonv1.MediaKindArtist:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.ArtistProvider.SearchArtists", reg.Artists,
			func(ctx context.Context, p pkgmetadata.ArtistProvider) ([]pkgmetadata.SearchHit, error) {
				return p.SearchArtists(ctx, req.Text)
			})
	case commonv1.MediaKindBook:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.BookProvider.SearchBooks", reg.Books,
			func(ctx context.Context, p pkgmetadata.BookProvider) ([]pkgmetadata.SearchHit, error) {
				return p.SearchBooks(ctx, req.Text)
			})
	case commonv1.MediaKindComic:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.ComicProvider.SearchVolumes", reg.Comics,
			func(ctx context.Context, p pkgmetadata.ComicProvider) ([]pkgmetadata.SearchHit, error) {
				return p.SearchVolumes(ctx, req.Text)
			})
	case commonv1.MediaKindSeries:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.SeriesSearcher.SearchSeries", searchers[pkgmetadata.SeriesSearcher](reg.Series),
			func(ctx context.Context, p namedSearcher[pkgmetadata.SeriesSearcher]) ([]pkgmetadata.SearchHit, error) {
				return p.s.SearchSeries(ctx, req.Text)
			})
	case commonv1.MediaKindAuthor:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.AuthorSearcher.SearchAuthors", searchers[pkgmetadata.AuthorSearcher](reg.Books),
			func(ctx context.Context, p namedSearcher[pkgmetadata.AuthorSearcher]) ([]pkgmetadata.SearchHit, error) {
				return p.s.SearchAuthors(ctx, req.Text)
			})
	case commonv1.MediaKindAudiobook:
		resp = searchFirst(ctx, req.Kind, req.Source, "metadata.AudiobookSearcher.SearchAudiobooks", reg.AudiobookSearchers,
			func(ctx context.Context, p pkgmetadata.AudiobookSearcher) ([]pkgmetadata.SearchHit, error) {
				return p.SearchAudiobooks(ctx, req.Text, req.Region)
			})
	default:
		resp = schema.MetadataResponse{Kind: req.Kind, Error: fmt.Sprintf("metadata: search does not support kind %q", req.Kind)}
	}
	if resp.Error != "" {
		tracing.RecordError(span, errors.New(resp.Error))
	}
	return resp
}

// namedSearcher is a configured provider that can also search, keeping the
// provider itself for searchFirst's messages and spans (its Name).
type namedSearcher[S any] struct {
	pkgmetadata.Provider
	s S
}

// searchers keeps the providers, in priority order, that implement the
// optional search S (pkgmetadata.SeriesSearcher, AuthorSearcher). None is
// "no provider is configured to search", the answer a kind with no
// provider at all gets.
func searchers[S any, P pkgmetadata.Provider](providers []P) []namedSearcher[S] {
	out := make([]namedSearcher[S], 0, len(providers))
	for _, p := range providers {
		if s, ok := any(p).(S); ok {
			out = append(out, namedSearcher[S]{Provider: p, s: s})
		}
	}
	return out
}

// searchFirst answers with the first provider, in priority order, whose
// search succeeds -- or, with source named, with the one provider of that
// MetadataProvider type (its Name(); the type's value and the provider's
// name are one word, "comicvine", "mangadex"). With none configured it says
// so, naming the source when one was asked for; when every one fails it
// joins their errors, each prefixed with the provider's Name(), so the
// response names what failed and why rather than only that something did.
func searchFirst[P pkgmetadata.Provider, H any](
	ctx context.Context, kind commonv1.MediaKind, source string, spanName string, providers []P,
	call func(context.Context, P) ([]H, error),
) schema.MetadataResponse {
	if source != "" {
		providers = slices.DeleteFunc(slices.Clone(providers), func(p P) bool { return p.Name() != source })
		if len(providers) == 0 {
			return schema.MetadataResponse{Kind: kind, Error: fmt.Sprintf("metadata: no %s metadata provider of type %q is configured to search", kind, source)}
		}
	}
	if len(providers) == 0 {
		return schema.MetadataResponse{Kind: kind, Error: fmt.Sprintf("metadata: no %s metadata provider is configured to search", kind)}
	}
	failures := make([]string, 0, len(providers))
	for _, p := range providers {
		pCtx, pSpan := tracing.Start(ctx, spanName)
		hits, err := call(pCtx, p)
		if err != nil {
			tracing.RecordError(pSpan, err)
			pSpan.End()
			failures = append(failures, p.Name()+": "+err.Error())
			continue
		}
		pSpan.End()
		return schema.MetadataResponse{Kind: kind, Provider: p.Name(), Results: marshalAll(hits)}
	}
	// One line, "; "-separated: the string travels in a MetadataResponse and
	// on into logs and conditions, where errors.Join's newlines do not read.
	return schema.MetadataResponse{Kind: kind, Error: fmt.Sprintf("metadata: every %s search provider failed: %s", kind, strings.Join(failures, "; "))}
}

// resolve merges the ids every registered IDResolver adds for req.Kind on
// top of the caller-supplied ids. ExternalIDs.Merge keeps the first value
// for a key present in both, so a resolver can only add ids, never override
// one the caller already trusted.
func resolve(ctx context.Context, reg *pkgmetadata.Registry, req schema.MetadataRequest) schema.MetadataResponse {
	ctx, span := tracing.Start(ctx, "metadata.rpc.resolve")
	defer span.End()

	return schema.MetadataResponse{Kind: req.Kind, IDs: resolveIDs(ctx, reg, req.Kind, pkgmetadata.ExternalIDs(req.IDs))}
}

func marshalAll[T any](items []T) [][]byte {
	out := make([][]byte, 0, len(items))
	for _, it := range items {
		if b, err := json.Marshal(it); err == nil {
			out = append(out, b)
		}
	}
	return out
}

func idsOf(v any) map[string]string {
	switch e := v.(type) {
	case *pkgmetadata.Movie:
		return e.IDs
	case *pkgmetadata.Series:
		return e.IDs
	case *pkgmetadata.Artist:
		return e.IDs
	case *pkgmetadata.Author:
		return e.IDs
	case *pkgmetadata.Audiobook:
		return e.IDs
	case *pkgmetadata.ComicVolume:
		return e.IDs
	case *pkgmetadata.Album:
		return e.IDs
	case *pkgmetadata.Book:
		return e.IDs
	default:
		return nil
	}
}

// stopConcurrently runs every stop function at once and waits for them: each
// drains for up to its own budget, so one after another would add them up.
func stopConcurrently(stops ...func()) {
	var wg sync.WaitGroup
	for _, s := range stops {
		wg.Go(s)
	}
	wg.Wait()
}

// failure is the reply to a lookup the gateway could not answer. It is
// Busy when the lookup went unanswered rather than failed (unanswered), by
// this error or by one of the providers a lookup tries in turn (refused):
// the caller keeps what it stores and asks again
// (schema.MetadataResponse.Busy). 2026-12-01's kill start asked every
// Artist's album listing at once; MusicBrainz's one request a second turned
// most away, and each was stored as an RPCError on an Artist whose albums
// were synced.
func failure(kind commonv1.MediaKind, err error, refused bool) schema.MetadataResponse {
	return schema.MetadataResponse{Kind: kind, Error: err.Error(), Busy: refused || unanswered(err)}
}

// unanswered reports a provider call that got no answer about the item:
// this gateway's own rate limiter would not admit it before the deadline
// (pkgmetadata.ErrLimiterRefused), or the provider throttled it
// (pkgmetadata.ErrRateLimited; MusicBrainz's 503, a 429). Neither says
// anything of the item asked about (the architect, 2026-12-02: rev 345's
// audit forced 387 Artists' listings, MusicBrainz throttled 32, and each
// stored the failure over a listing it had synced).
func unanswered(err error) bool {
	return errors.Is(err, pkgmetadata.ErrLimiterRefused) || errors.Is(err, pkgmetadata.ErrRateLimited)
}

// cacheMarkKey carries a request's cache mark (withCacheMark).
type cacheMarkKey struct{}

// withCacheMark gives one request a mark its handler sets when the
// gateway's cache answered it (answeredFromCache), so the count of lookups
// keeps the cache's answers apart from a provider's.
func withCacheMark(ctx context.Context) (context.Context, *atomic.Bool) {
	mark := &atomic.Bool{}
	return context.WithValue(ctx, cacheMarkKey{}, mark), mark
}

// answeredFromCache marks ctx's request as answered by the gateway's cache.
func answeredFromCache(ctx context.Context) {
	if mark, ok := ctx.Value(cacheMarkKey{}).(*atomic.Bool); ok {
		mark.Store(true)
	}
}

// outcomeOf is a request's outcome label (metrics.MetadataLookupsTotal).
func outcomeOf(resp schema.MetadataResponse, fromCache bool) string {
	switch {
	case resp.Busy:
		return "unanswered"
	case resp.Error != "":
		return "failed"
	case fromCache:
		return "cached"
	}
	return "answered"
}

// answerMarginMax is the most a lookup is cut short of its request's
// deadline (answerable).
const answerMarginMax = 2 * time.Second

// answerable bounds a lookup short of its request's deadline -- the
// caller's remaining time, which pkg/events carries to the responder
// (events.HeaderTimeout) -- by a tenth of what is left, at most
// answerMarginMax, so that the gateway's answer is written while the caller
// still waits for one. Without it a provider call ran until that deadline
// itself (musicbrainzws2 retries a throttle five times, a second or more
// apart), the caller read a timeout, and what the provider had said -- a
// throttle, which changes nothing the caller stores -- never reached it. A
// request with no deadline is left as it is.
func answerable(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return ctx, func() {}
	}
	margin := min(time.Until(deadline)/10, answerMarginMax)
	return context.WithDeadline(ctx, deadline.Add(-margin))
}
