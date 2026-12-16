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
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/objects"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
)

// newArtStore builds an in-memory artwork bucket exactly like the metadata
// gateway's own fixture (app/catalog/metadata/artwork/fetcher_test.go's
// newFixture): a membus, Ensure'd with the default topology so
// events.BucketArtwork exists, then bound.
func newArtStore(t *testing.T) events.ObjectStore {
	t.Helper()
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	return bus.ObjectStore(events.BucketArtwork)
}

// putArt writes body to store under key with contentType and returns the
// resulting ObjectInfo, so a test can assert the digest it later expects
// handleArt to serve and set as the response's ETag.
func putArt(t *testing.T, store events.ObjectStore, key, contentType, body string) events.ObjectInfo {
	t.Helper()
	info, err := store.Put(t.Context(), key, strings.NewReader(body),
		events.ObjectMeta{Headers: map[string]string{events.HeaderContentType: contentType}})
	require.NoError(t, err)
	return info
}

func artPath(uid types.UID) string {
	return "/art/movie/" + string(uid) + "/poster"
}

// TestHandleArtPrefersOverlayOverOriginal: with both variants stored,
// handleArt serves the rendered overlay, not the metadata gateway's
// original -- the renderer's badge is meant to be what a viewer actually
// sees.
func TestHandleArtPrefersOverlayOverOriginal(t *testing.T) {
	store := newArtStore(t)
	uid := types.UID("11111111-1111-1111-1111-111111111111")
	putArt(t, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, string(catalogv1.ImageTypePoster), events.ArtworkVariantOriginal),
		"image/jpeg", "original-bytes")
	overlay := putArt(t, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, string(catalogv1.ImageTypePoster), events.ArtworkVariantOverlay),
		"image/png", "overlay-bytes")

	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, artPath(uid), nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "overlay-bytes", rec.Body.String())
	require.Equal(t, `"`+overlay.Digest+`"`, rec.Header().Get("ETag"))
	require.Equal(t, "image/png", rec.Header().Get("Content-Type"))
	require.Equal(t, strconv.Itoa(len("overlay-bytes")), rec.Header().Get("Content-Length"))
}

// TestHandleArtFallsBackToOriginal: with only the original stored (no
// overlay rendered yet), handleArt serves it.
func TestHandleArtFallsBackToOriginal(t *testing.T) {
	store := newArtStore(t)
	uid := types.UID("22222222-2222-2222-2222-222222222222")
	original := putArt(t, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, string(catalogv1.ImageTypePoster), events.ArtworkVariantOriginal),
		"image/jpeg", "original-bytes")

	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, artPath(uid), nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "original-bytes", rec.Body.String())
	require.Equal(t, `"`+original.Digest+`"`, rec.Header().Get("ETag"))
	require.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	require.Equal(t, strconv.Itoa(len("original-bytes")), rec.Header().Get("Content-Length"))
}

// TestHandleArt404WhenBothVariantsMissing: neither object written -> 404,
// not a broken image and not a 500.
func TestHandleArt404WhenBothVariantsMissing(t *testing.T) {
	store := newArtStore(t)
	uid := types.UID("33333333-3333-3333-3333-333333333333")

	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, artPath(uid), nil))

	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestHandleArtNilOptionsArtworkIs404: a ui process with no NATS endpoint
// reachable (Options.Artwork left nil, exactly like a nil Reader) answers
// 404 for every /art request rather than panicking.
func TestHandleArtNilOptionsArtworkIs404(t *testing.T) {
	srv := ui.NewServer(t.Context(), ui.Options{})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, artPath("abc"), nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestHandleArtUnknownKindIs404NotServerError: a {kind} the MediaKind enum
// does not carry must not reach events.ArtworkKey, which panics on an
// unrecognised part -- 404, never a 500.
func TestHandleArtUnknownKindIs404NotServerError(t *testing.T) {
	store := newArtStore(t)
	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/art/spaceship/abc/poster", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestHandleArtUnknownTypeIs404: a {type} the ImageType enum does not carry
// is 404 too, for the same reason.
func TestHandleArtUnknownTypeIs404(t *testing.T) {
	store := newArtStore(t)
	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/art/movie/abc/backdrop", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}

// TestHandleArtIfNoneMatchIs304WithNoBody: a conditional request carrying
// the object's own ETag gets 304 and no body, sparing the transfer entirely.
func TestHandleArtIfNoneMatchIs304WithNoBody(t *testing.T) {
	store := newArtStore(t)
	uid := types.UID("44444444-4444-4444-4444-444444444444")
	info := putArt(t, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, string(catalogv1.ImageTypePoster), events.ArtworkVariantOriginal),
		"image/jpeg", "original-bytes")

	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})
	req := httptest.NewRequest(http.MethodGet, artPath(uid), nil)
	req.Header.Set("If-None-Match", `"`+info.Digest+`"`)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	require.Equal(t, http.StatusNotModified, rec.Code)
	require.Empty(t, rec.Body.String())
	require.Empty(t, rec.Header().Get("Content-Length"), "a 304 carries no body, so no Content-Length either")
}

// TestHandleArtCacheControlIsImmutableOnlyWhenVMatchesServedDigest: the
// route's whole point is a URL that is safe to cache forever once its ?v
// names the digest actually served, and never otherwise -- no ?v, and a
// stale ?v naming a digest this object no longer carries, both revalidate.
func TestHandleArtCacheControlIsImmutableOnlyWhenVMatchesServedDigest(t *testing.T) {
	store := newArtStore(t)
	uid := types.UID("55555555-5555-5555-5555-555555555555")
	info := putArt(t, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, string(catalogv1.ImageTypePoster), events.ArtworkVariantOriginal),
		"image/jpeg", "original-bytes")

	srv := ui.NewServer(t.Context(), ui.Options{Artwork: store})

	matching := httptest.NewRecorder()
	srv.Handler().ServeHTTP(matching, httptest.NewRequest(http.MethodGet, artPath(uid)+"?v="+info.Digest, nil))
	require.Equal(t, "public, max-age=31536000, immutable", matching.Header().Get("Cache-Control"))

	noV := httptest.NewRecorder()
	srv.Handler().ServeHTTP(noV, httptest.NewRequest(http.MethodGet, artPath(uid), nil))
	require.Equal(t, "no-cache", noV.Header().Get("Cache-Control"))

	stale := httptest.NewRecorder()
	srv.Handler().ServeHTTP(stale, httptest.NewRequest(http.MethodGet, artPath(uid)+"?v=stale-digest", nil))
	require.Equal(t, "no-cache", stale.Header().Get("Cache-Control"))
}

// countingStore counts the reads that cost a NATS round trip, and the names
// Info was asked for.
type countingStore struct {
	events.ObjectStore
	gets, infos atomic.Int32

	mu        sync.Mutex
	infoNames []string
}

func (c *countingStore) Get(ctx context.Context, n string) (events.ObjectInfo, io.ReadCloser, error) {
	c.gets.Add(1)
	return c.ObjectStore.Get(ctx, n)
}

func (c *countingStore) Info(ctx context.Context, n string) (events.ObjectInfo, error) {
	c.infos.Add(1)
	c.mu.Lock()
	c.infoNames = append(c.infoNames, n)
	c.mu.Unlock()
	return c.ObjectStore.Info(ctx, n)
}

func (c *countingStore) asked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.infoNames)
}

// newArtServer is NewServer over opts.
func newArtServer(t *testing.T, opts ui.Options) *ui.Server {
	t.Helper()
	return ui.NewServer(t.Context(), opts)
}

func posterKey(kind mediakind.Kind, uid types.UID, variant string) string {
	return events.ArtworkKey(commonv1.MediaKind(kind), uid, string(catalogv1.ImageTypePoster), variant)
}

func getArt(s *ui.Server, path string, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// TestArt304ReadsNoBlob: a matching If-None-Match answers 304 from one Info
// (the digest the ETag names) and never reads the blob.
func TestArt304ReadsNoBlob(t *testing.T) {
	store := &countingStore{ObjectStore: newArtStore(t)}
	info := putArt(t, store.ObjectStore, posterKey(mediakind.Movie, "u1", events.ArtworkVariantOriginal), "image/png", "png")
	s := newArtServer(t, ui.Options{Artwork: store, ArtworkPublicURL: "https://s3.example"})

	for _, public := range []bool{true, false} {
		if !public {
			s = newArtServer(t, ui.Options{Artwork: store})
		}
		rec := getArt(s, "/art/movie/u1/poster", "If-None-Match", `"`+info.Digest+`"`)
		require.Equal(t, http.StatusNotModified, rec.Code)
		require.Equal(t, `"`+info.Digest+`"`, rec.Header().Get("ETag"))
		require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
		require.Empty(t, rec.Body.String())
	}
	require.Zero(t, store.gets.Load(), "a 304 reads no blob")
}

// TestArtRedirectsToThePublicHost: with the public URL known and no
// conversion asked, /art answers a 302 to the chosen blob at that host --
// the overlay's when there is one -- under the route's ETag and
// Cache-Control, and reads no blob.
func TestArtRedirectsToThePublicHost(t *testing.T) {
	store := &countingStore{ObjectStore: newArtStore(t)}
	putArt(t, store.ObjectStore, posterKey(mediakind.Movie, "u1", events.ArtworkVariantOriginal), "image/jpeg", "original")
	overlay := putArt(t, store.ObjectStore, posterKey(mediakind.Movie, "u1", events.ArtworkVariantOverlay), "image/jpeg", "overlay")
	original2 := putArt(t, store.ObjectStore, posterKey(mediakind.Series, "u2", events.ArtworkVariantOriginal), "image/webp", "webp-bytes")
	s := newArtServer(t, ui.Options{Artwork: store, ArtworkPublicURL: "https://s3.example/"})

	rec := getArt(s, "/art/movie/u1/poster?v="+overlay.Digest)
	require.Equal(t, http.StatusFound, rec.Code)
	require.NotEmpty(t, overlay.Blob)
	require.Equal(t, events.ArtworkURL("https://s3.example", overlay.Blob), rec.Header().Get("Location"))
	require.Equal(t, `"`+overlay.Digest+`"`, rec.Header().Get("ETag"))
	require.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))

	rec = getArt(s, "/art/movie/u1/poster")
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), "no ?v: the target moves with the poster")

	// An overlay fallback: a series with only its original is sent there.
	rec = getArt(s, "/art/series/u2/poster")
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, events.ArtworkURL("https://s3.example", original2.Blob), rec.Header().Get("Location"))

	require.Equal(t, http.StatusNotFound, getArt(s, "/art/movie/none/poster").Code)
	require.Zero(t, store.gets.Load(), "a redirect reads no blob")
}

// TestArtProxiesWithoutAPublicURL: with none, the blob is read per request,
// kept nowhere -- two requests, two reads -- and sent with the route's ETag.
func TestArtProxiesWithoutAPublicURL(t *testing.T) {
	store := &countingStore{ObjectStore: newArtStore(t)}
	info := putArt(t, store.ObjectStore, posterKey(mediakind.Movie, "u6", events.ArtworkVariantOriginal), "image/png", strings.Repeat("s", 100))
	s := newArtServer(t, ui.Options{Artwork: store})

	for range 2 {
		rec := getArt(s, "/art/movie/u6/poster")
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, strings.Repeat("s", 100), rec.Body.String())
		require.Equal(t, `"`+info.Digest+`"`, rec.Header().Get("ETag"))
		require.Empty(t, rec.Header().Get("Location"))
	}
	require.Equal(t, int32(2), store.gets.Load(), "nothing is kept between requests")
}

// TestArtConvertsWebPPerRequestEvenWithAPublicURL: nowebp asked of a WebP is
// answered by a read and a conversion, not a redirect to the WebP; the same
// WebP without nowebp is a redirect; a JPEG under nowebp is a redirect too.
func TestArtConvertsWebPPerRequestEvenWithAPublicURL(t *testing.T) {
	store := &countingStore{ObjectStore: newArtStore(t)}
	webp := putFixture(t, store.ObjectStore, "w1", catalogv1.ImageTypeFanart, "fanart-8x4.webp", "image/webp")
	jpg := putArt(t, store.ObjectStore, events.ArtworkKey(commonv1.MediaKindMovie, "j1", string(catalogv1.ImageTypeFanart), events.ArtworkVariantOriginal),
		"image/jpeg", "jpeg-bytes")
	s := newArtServer(t, ui.Options{Artwork: store, ArtworkPublicURL: "https://s3.example"})

	rec := getArt(s, "/art/movie/w1/fanart?nowebp=1")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	require.Equal(t, `"`+webp.Digest+`-nowebp"`, rec.Header().Get("ETag"))
	require.Equal(t, int32(1), store.gets.Load())
	getArt(s, "/art/movie/w1/fanart?nowebp=1")
	require.Equal(t, int32(2), store.gets.Load(), "converted again, per request")

	rec = getArt(s, "/art/movie/w1/fanart")
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, events.ArtworkURL("https://s3.example", webp.Blob), rec.Header().Get("Location"))

	rec = getArt(s, "/art/movie/j1/fanart?nowebp=1")
	require.Equal(t, http.StatusFound, rec.Code)
	require.Equal(t, events.ArtworkURL("https://s3.example", jpg.Blob), rec.Header().Get("Location"))
	require.Equal(t, int32(2), store.gets.Load())

	// ?inline, which OPDS covers carry, is answered from here: a reader's
	// Basic credential would be refused at the public host.
	rec = getArt(s, "/art/movie/j1/fanart?nowebp=1&inline=1")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, rec.Header().Get("Location"))
	require.Equal(t, "jpeg-bytes", rec.Body.String())
	require.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	require.Equal(t, int32(3), store.gets.Load())
}

// TestArtSkipsOverlayForKindsWithoutOverlays: only movie and series posters
// can have an overlay (artwork design §B.3); an artist poster asks the store
// for its original alone, while a movie poster asks for the overlay first.
func TestArtSkipsOverlayForKindsWithoutOverlays(t *testing.T) {
	inner := &countingStore{ObjectStore: newArtStore(t)}
	putArt(t, inner.ObjectStore, posterKey(mediakind.Artist, "u2", events.ArtworkVariantOriginal), "image/jpeg", "artist")
	putArt(t, inner.ObjectStore, posterKey(mediakind.Movie, "u3", events.ArtworkVariantOriginal), "image/jpeg", "movie")
	s := newArtServer(t, ui.Options{Artwork: inner})

	rec := getArt(s, "/art/artist/u2/poster")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "artist", rec.Body.String())
	require.Equal(t, []string{posterKey(mediakind.Artist, "u2", events.ArtworkVariantOriginal)}, inner.asked(),
		"an artist poster has no overlay to look for")

	rec = getArt(s, "/art/movie/u3/poster")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, []string{
		posterKey(mediakind.Artist, "u2", events.ArtworkVariantOriginal),
		posterKey(mediakind.Movie, "u3", events.ArtworkVariantOverlay),
		posterKey(mediakind.Movie, "u3", events.ArtworkVariantOriginal),
	}, inner.asked(), "a movie poster looks for its overlay first")
}

// overwritingStore's first Get returns a reader that, after 128 KiB, Puts
// replacement under the same name before it reads on.
type overwritingStore struct {
	events.ObjectStore
	t           *testing.T
	replacement []byte
	once        sync.Once
}

func (o *overwritingStore) Get(ctx context.Context, name string) (events.ObjectInfo, io.ReadCloser, error) {
	info, rc, err := o.ObjectStore.Get(ctx, name)
	if err != nil {
		return info, rc, err
	}
	first := false
	o.once.Do(func() { first = true })
	if !first {
		return info, rc, nil
	}
	return info, &overwriteAfter{ReadCloser: rc, after: 128 << 10, overwrite: func() {
		_, err := o.Put(context.Background(), name, bytes.NewReader(o.replacement),
			events.ObjectMeta{Headers: map[string]string{events.HeaderContentType: "image/png"}})
		assert.NoError(o.t, err, "overwrite the object mid-read")
	}}, nil
}

type overwriteAfter struct {
	io.ReadCloser
	after     int
	read      int
	done      bool
	overwrite func()
}

func (r *overwriteAfter) Read(p []byte) (int, error) {
	if !r.done && r.read >= r.after {
		r.done = true
		r.overwrite()
	}
	n, err := r.ReadCloser.Read(p)
	r.read += n
	return n, err
}

// TestArtServesWholeBytesOfAnObjectOverwrittenMidRead: an object
// overwritten while /art reads it is answered with one version's bytes
// whole and an ETag naming exactly those bytes -- never a truncated 200 or
// a mix. A blob is never rewritten in place (ADR-0029): the read holds the
// blob its record named, and the Put writes another.
func TestArtServesWholeBytesOfAnObjectOverwrittenMidRead(t *testing.T) {
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	store := bus.ObjectStore(events.BucketArtwork)

	key := posterKey(mediakind.Movie, "u8", events.ArtworkVariantOriginal)
	big := bytes.Repeat([]byte{0xAB}, 8<<20)
	_, err := store.Put(t.Context(), key, bytes.NewReader(big),
		events.ObjectMeta{Headers: map[string]string{events.HeaderContentType: "image/png"}})
	require.NoError(t, err)
	replacement := bytes.Repeat([]byte{0xCD}, 1<<10)

	s := newArtServer(t, ui.Options{Artwork: &overwritingStore{ObjectStore: store, t: t, replacement: replacement}})

	rec := getArt(s, "/art/movie/u8/poster")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.Bytes()
	require.True(t, bytes.Equal(body, big) || bytes.Equal(body, replacement), "one version's bytes, whole")
	sum := sha256.Sum256(body)
	require.Equal(t, `"`+hex.EncodeToString(sum[:])+`"`, rec.Header().Get("ETag"), "the ETag names the bytes sent")
}

// TestArtServesTheOriginalForAnOverlayItCannotRead: an overlay whose record
// stands and whose blob is gone (talos, 2026-11-27, under the JetStream
// object store: 31 posters, Beef's among them, answered 500 for up to ten
// days) is served as its original instead, uncached, and not tried again
// for a while. The blob is deleted from the bus's blob store under the
// record.
func TestArtServesTheOriginalForAnOverlayItCannotRead(t *testing.T) {
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	store := &countingStore{ObjectStore: bus.ObjectStore(events.BucketArtwork)}

	originalKey := posterKey(mediakind.Series, "u9", events.ArtworkVariantOriginal)
	overlayKey := posterKey(mediakind.Series, "u9", events.ArtworkVariantOverlay)
	original := putArt(t, store.ObjectStore, originalKey, "image/jpeg", "the poster")
	overlay := putArt(t, store.ObjectStore, overlayKey, "image/jpeg", "the poster with its badge")

	var blob string
	for _, k := range bus.Blobs().Keys(events.BucketArtwork) {
		if strings.HasPrefix(k, objects.BlobPrefix(overlayKey)) {
			blob = k
		}
	}
	require.NotEmpty(t, blob, "the overlay's blob")
	require.NoError(t, bus.Blobs().DeleteBlob(t.Context(), events.BucketArtwork, blob))
	_, err := store.ObjectStore.Info(t.Context(), overlayKey)
	require.NoError(t, err, "the record stands: the overlay still looks present")

	s := newArtServer(t, ui.Options{Artwork: store})

	rec1 := getArt(s, "/art/series/u9/poster?v="+overlay.Digest)
	require.Equal(t, http.StatusOK, rec1.Code)
	require.Equal(t, "the poster", rec1.Body.String())
	require.Equal(t, `"`+original.Digest+`"`, rec1.Header().Get("ETag"), "the ETag names the bytes sent")
	require.Equal(t, "no-cache", rec1.Header().Get("Cache-Control"), "the URL names the overlay: nothing keeps the original as it")
	tried := store.gets.Load()

	// The next request does not try the overlay again.
	rec2 := getArt(s, "/art/series/u9/poster?v="+overlay.Digest)
	require.Equal(t, http.StatusOK, rec2.Code)
	require.Equal(t, "the poster", rec2.Body.String())
	require.Equal(t, tried+1, store.gets.Load(), "the overlay is passed over: one read, of the original")
}
