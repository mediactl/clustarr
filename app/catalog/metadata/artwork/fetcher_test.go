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

package artwork_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	catalogartwork "github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/metadata/artwork"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/httpjson"
)

// imageServer serves a fixed body and Content-Type per path and counts the
// requests each path received, so a test can say "no fetch happened" by
// number rather than by the absence of a side effect.
type imageServer struct {
	*httptest.Server

	mu     sync.Mutex
	routes map[string]route
	hits   map[string]int
}

type route struct {
	contentType string
	status      int
	body        []byte
}

func newImageServer(t *testing.T) *imageServer {
	t.Helper()
	s := &imageServer{routes: map[string]route{}, hits: map[string]int{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		rt, ok := s.routes[r.URL.Path]
		s.hits[r.URL.Path]++
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", rt.contentType)
		status := rt.status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = w.Write(rt.body)
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *imageServer) serve(path, contentType string, body []byte) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[path] = route{contentType: contentType, body: body}
	return s.URL + path
}

func (s *imageServer) serveStatus(path string, status int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[path] = route{contentType: "text/plain", status: status, body: []byte("nope")}
	return s.URL + path
}

func (s *imageServer) hitsFor(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

func pngBytes(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

var fetchNow = time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)

// fixture is a Fetcher over a fresh membus object store and a fake clock,
// plus the Movie every FetchOne in this file stores an original for. The
// fetcher writes objects only (ADR-0019 A5.2): which URL it fetches is the
// item key's plan (catalogartwork.PlanFetch, whose tests carry the
// selection rules), and a failure is the handler's to record.
type fixture struct {
	f     *artwork.Fetcher
	store events.ObjectStore
	srv   *imageServer
	ref   catalogartwork.ObjectRef
	ctx   context.Context
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	clock := clockwork.NewFakeClockAt(fetchNow)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	store := bus.ObjectStore(events.BucketArtwork)
	srv := newImageServer(t)
	return &fixture{
		f:     &artwork.Fetcher{Store: store, HTTP: srv.Client(), Clock: clock},
		store: store,
		srv:   srv,
		ref: catalogartwork.ObjectRef{
			Kind: commonv1.MediaKindMovie, UID: types.UID("8b2c0000-0000-4000-8000-000000000001"),
			Namespace: "films", Name: "inception",
		},
		ctx: ctx,
	}
}

// fetch stores url as the item's original of type t, from a provider.
func (fx *fixture) fetch(t catalogv1alpha1.ImageType, url string) error {
	return fx.f.FetchOne(fx.ctx, fx.ref, t, catalogartwork.Source{URL: url, Kind: catalogv1alpha1.ArtworkSourceProvider})
}

func (fx *fixture) key(t catalogv1alpha1.ImageType) string {
	return events.ArtworkKey(fx.ref.Kind, fx.ref.UID, string(t), events.ArtworkVariantOriginal)
}

func TestFetchOneStoresTheNamedSourceWithItsMetadata(t *testing.T) {
	fx := newFixture(t)
	body := jpegBytes(t, 8, 12)
	custom := fx.srv.serve("/custom.jpg", "image/jpeg", body)

	require.NoError(t, fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypePoster,
		catalogartwork.Source{URL: custom, Kind: catalogv1alpha1.ArtworkSourceCustom}))

	assert.Equal(t, 1, fx.srv.hitsFor("/custom.jpg"))
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	assert.Equal(t, digestOf(body), info.Digest)
	assert.Equal(t, string(catalogv1alpha1.ArtworkSourceCustom), info.Headers[artwork.HeaderSource])
	assert.Equal(t, custom, info.Headers[artwork.HeaderSourceURL])
	at, ok := catalogartwork.ParseUpdatedAt(info.Metadata)
	require.True(t, ok, "the manager renders status.artwork[].updatedAt from the object's metadata")
	assert.Equal(t, fetchNow, at)
	assert.True(t, catalogartwork.MetaCurrent(info))
}

// assertFailedFetchKeepsPrevious is the shared shape of every rejected
// fetch (R3, Review Focus 1): FetchOne says why, the failure is the
// source's (not artwork.ErrStore, which the handler redelivers rather than
// records), and the previous object stands exactly as it was.
func assertFailedFetchKeepsPrevious(t *testing.T, fx *fixture, badURL, wantInErr string) {
	t.Helper()
	good := pngBytes(t, 4, 6, color.White)
	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, fx.srv.serve("/good.png", "image/png", good)))

	err := fx.fetch(catalogv1alpha1.ImageTypePoster, badURL)
	require.Error(t, err)
	assert.Contains(t, err.Error(), wantInErr)
	assert.False(t, errors.Is(err, artwork.ErrStore), "the source failed, not the store: %v", err)

	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	assert.Equal(t, digestOf(good), info.Digest, "a failed fetch leaves the previous object exactly as it was")
}

func TestFetchOneRejectsAnHTMLPage(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/login", "text/html; charset=utf-8", []byte("<html>sign in</html>"))
	assertFailedFetchKeepsPrevious(t, fx, bad, "not an image")
}

func TestFetchOneRejectsAnImageTypedBodyThatDoesNotDecode(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/liar.png", "image/png", []byte("<html>definitely a png</html>"))
	assertFailedFetchKeepsPrevious(t, fx, bad, "not an image")
}

func TestFetchOneRejectsABodyOverMaxImageBytes(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/huge.png", "image/png", bytes.Repeat([]byte{0}, artwork.MaxImageBytes+1))
	assertFailedFetchKeepsPrevious(t, fx, bad, pkgmetadata.ErrResponseTooLarge.Error())
}

func TestFetchOneReportsErrResponseTooLarge(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/huge.png", "image/png", bytes.Repeat([]byte{0}, artwork.MaxImageBytes+1))
	err := fx.fetch(catalogv1alpha1.ImageTypePoster, bad)
	require.ErrorIs(t, err, pkgmetadata.ErrResponseTooLarge)
}

func TestFetchOneRejectsAnImageWiderThan8000Pixels(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/wide.png", "image/png", pngBytes(t, 9000, 1, color.Black))
	assertFailedFetchKeepsPrevious(t, fx, bad, "too large")
}

// servesSizedRenditions names the image server as a host that serves an
// original narrower too, as TMDB does.
func (fx *fixture) servesSizedRenditions(t *testing.T) {
	t.Helper()
	u, err := url.Parse(fx.srv.URL)
	require.NoError(t, err)
	fx.f.SizedRenditionHosts = []string{u.Host}
}

// An image over MaxImageDimension from a host that serves it narrower is
// stored as that rendition, under the URL the plan named (owner, 2026-12-30:
// "tmdb images have the ability to be resized via url like: replace original
// with "w500""; 1280 wide, the box Plex asks for a logo in): TMDB's first
// logo for Foundation was 8790 pixels wide, and the series had no logo.
func TestFetchOneStoresTheSizedRenditionOfAnImageWiderThan8000Pixels(t *testing.T) {
	fx := newFixture(t)
	fx.servesSizedRenditions(t)
	wide := fx.srv.serve("/t/p/original/logo.png", "image/png", pngBytes(t, 8790, 1, color.Black))
	small := pngBytes(t, 1280, 122, color.Black)
	fx.srv.serve("/t/p/w1280/logo.png", "image/png", small)

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypeLogo, wide))

	assert.Equal(t, 1, fx.srv.hitsFor("/t/p/w1280/logo.png"))
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypeLogo))
	require.NoError(t, err)
	assert.Equal(t, digestOf(small), info.Digest)
	assert.Equal(t, wide, info.Headers[artwork.HeaderSourceURL],
		"the object names the provider's image, so the plan finds it unchanged")
}

// The rendition is asked for once: one that is too large itself, a path
// that names no original and a rendition its host does not have each fail
// the fetch, and the previous object stands.
func TestFetchOneRefusesAnOversizedImageWithNoRenditionToTake(t *testing.T) {
	wide := pngBytes(t, 9000, 1, color.Black)
	tests := map[string]struct {
		path      string
		rendition []byte
		want      string
		asked     int
	}{
		"the rendition is too large as well": {path: "/t/p/original/wide.png", rendition: wide, want: "too large", asked: 1},
		"the path names no original":         {path: "/t/p/full/wide.png", want: "too large"},
		"the host has no such rendition":     {path: "/t/p/original/wide.png", want: "404", asked: 1},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			fx := newFixture(t)
			fx.servesSizedRenditions(t)
			bad := fx.srv.serve(tc.path, "image/png", wide)
			if tc.rendition != nil {
				fx.srv.serve("/t/p/w1280/wide.png", "image/png", tc.rendition)
			}
			assertFailedFetchKeepsPrevious(t, fx, bad, tc.want)
			assert.Equal(t, tc.asked, fx.srv.hitsFor("/t/p/w1280/wide.png"))
		})
	}
}

func TestFetchOneRejectsAServerError(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serveStatus("/down.png", http.StatusInternalServerError)
	assertFailedFetchKeepsPrevious(t, fx, bad, "500")
}

func TestFetchOneStoresExactlyTheThreeHeaders(t *testing.T) {
	fx := newFixture(t)
	url := fx.srv.serve("/poster.png", "image/png; charset=binary", pngBytes(t, 4, 6, color.White))

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, url))

	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"Content-Type":        "image/png",
		"Clustarr-Source":     "provider",
		"Clustarr-Source-URL": url,
	}, info.Headers)
}

func TestFetchOneDecodesAWebP(t *testing.T) {
	fx := newFixture(t)
	body, err := os.ReadFile("../../../../test/data/artwork/poster-4x6.webp")
	require.NoError(t, err)
	url := fx.srv.serve("/poster.webp", "image/webp", body)

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, url),
		"a webp served as image/webp decodes (golang.org/x/image/webp is registered)")
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	// Stored converted (ADR-0029 as amended 2026-12-02): Plex decodes no
	// WebP, and the stored image's URL is what it is handed.
	assert.NotEqual(t, digestOf(body), info.Digest)
	assert.Contains(t, []string{"image/jpeg", "image/png"}, info.Headers["Content-Type"])
	assert.Equal(t, "4", info.Metadata[events.ArtworkMetaKeyWidth])
	assert.Equal(t, "6", info.Metadata[events.ArtworkMetaKeyHeight])
	assert.Regexp(t, `/poster/original/4x6-[0-9a-f]{16}\.(jpg|png)$`, info.Blob, "the blob is named for its size")
}

// A custom URL that fails stores nothing, and the fetcher never substitutes
// the provider's image (R3: the user asked for that image; a silent
// substitute is a guess). It fetches exactly the URL it was named.
func TestFetchOneOfAFailingCustomURLStoresNothing(t *testing.T) {
	fx := newFixture(t)
	fx.srv.serve("/provider.png", "image/png", pngBytes(t, 4, 6, color.White))
	custom := fx.srv.serveStatus("/custom.png", http.StatusNotFound)

	err := fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypePoster,
		catalogartwork.Source{URL: custom, Kind: catalogv1alpha1.ArtworkSourceCustom})
	require.Error(t, err)
	assert.Zero(t, fx.srv.hitsFor("/provider.png"))
	_, err = fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.ErrorIs(t, err, events.ErrObjectNotFound)
}

// Drop deletes the original of a type whose override was removed with no
// provider image to replace it (the plan names it, PlanFetch's Drop), and
// an absent object is success.
func TestDropDeletesTheOriginal(t *testing.T) {
	fx := newFixture(t)
	custom := fx.srv.serve("/logo.png", "image/png", pngBytes(t, 4, 6, color.White))
	require.NoError(t, fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypeLogo,
		catalogartwork.Source{URL: custom, Kind: catalogv1alpha1.ArtworkSourceCustom}))

	require.NoError(t, fx.f.Drop(fx.ctx, fx.ref, catalogv1alpha1.ImageTypeLogo))
	_, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypeLogo))
	require.ErrorIs(t, err, events.ErrObjectNotFound, "the original goes with its override")
	require.NoError(t, fx.f.Drop(fx.ctx, fx.ref, catalogv1alpha1.ImageTypeLogo), "dropping an absent original is success")
}

// An image host is told who is asking and how to reach them: Wikimedia's
// User-Agent policy limits or blocks a client that names no contact, and on
// 2026-11-16 upload.wikimedia.org answered 429 to all 24 artist portraits
// the fetcher asked for as "clustarr/<version>".
func TestFetchOneNamesItsContactInTheUserAgent(t *testing.T) {
	fx := newFixture(t)
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes(t, 4, 6, color.White))
	}))
	t.Cleanup(srv.Close)
	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, srv.URL+"/poster.png"))
	assert.Equal(t, httpjson.DefaultUserAgent, ua, "the metadata clients' descriptive User-Agent, contact URL included")
	assert.Contains(t, ua, "(+https://github.com/mediactl/clustarr)")
}

func TestFetchOneUsesTheLimiterForTheImageHost(t *testing.T) {
	fx := newFixture(t)
	url := fx.srv.serve("/poster.png", "image/png", pngBytes(t, 4, 6, color.White))
	var hosts []string
	fx.f.Limiter = func(host string) *rate.Limiter {
		hosts = append(hosts, host)
		return rate.NewLimiter(rate.Inf, 1)
	}
	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, url))
	assert.Equal(t, []string{strings.TrimPrefix(fx.srv.URL, "http://")}, hosts,
		"one limiter lookup per fetch, keyed by the image URL's host")
}

func TestLockSerialisesOneItemAndHonoursTheContext(t *testing.T) {
	f := &artwork.Fetcher{}
	ctx := context.Background()
	unlock, err := f.Lock(ctx, "a")
	require.NoError(t, err)

	other, err := f.Lock(ctx, "b")
	require.NoError(t, err, "another item is not blocked")
	other()

	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, err = f.Lock(short, "a")
	require.ErrorIs(t, err, context.DeadlineExceeded, "the same item waits for the holder")

	unlock()
	unlock() // idempotent
	again, err := f.Lock(ctx, "a")
	require.NoError(t, err)
	again()
}

func TestFetchOneStoresTheDecodedFormatNotTheServersLabel(t *testing.T) {
	fx := newFixture(t)
	url := fx.srv.serve("/mislabelled.jpg", "image/jpeg", pngBytes(t, 4, 6, color.White))

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, url))
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	assert.Equal(t, "image/png", info.Headers["Content-Type"], "a PNG labelled image/jpeg is stored as what it is")
}

// TMDB serves some logos as SVG (kind-cluster-plex, 2026-10-05: Heat, Her,
// La La Land...), which the store refuses, and every one of them failed
// "not an image: content type image/svg+xml". TMDB also renders each as a
// PNG at the same path with a .png extension (2000 px wide), so an SVG from
// a host with a PNG rendition is converted by fetching that, and the object
// keeps the provider's SVG URL as its source -- so the item key's plan
// (PlanFetch: same URL, same kind) finds it unchanged and asks for no
// refetch.
func TestFetchOneStoresThePNGRenditionOfAnSVGLogo(t *testing.T) {
	fx := newFixture(t)
	u, err := url.Parse(fx.srv.URL)
	require.NoError(t, err)
	fx.f.SVGRenditionHosts = []string{u.Host}
	svg := fx.srv.serve("/t/p/original/logo.svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	png := pngBytes(t, 20, 4, color.Black)
	fx.srv.serve("/t/p/original/logo.png", "image/png", png)

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypeLogo, svg))

	assert.Equal(t, 1, fx.srv.hitsFor("/t/p/original/logo.png"))
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypeLogo))
	require.NoError(t, err)
	assert.Equal(t, digestOf(png), info.Digest)
	assert.Equal(t, "image/png", info.Headers[artwork.HeaderContentType])
	assert.Equal(t, svg, info.Headers[artwork.HeaderSourceURL],
		"the object names the provider's image, so the plan finds it unchanged")
}

// A Cover Art Archive original is stored as the archive's 1200-pixel JPEG
// rendition, never as uploaded: originals of up to 18 MB filled the 5 GiB
// artwork store on talos (2026-11-16). The object still names the original,
// so an album whose document lists it is not fetched again; one whose
// rendition is not generated yet takes its original.
func TestFetchOneStoresACoverArtArchiveOriginalsRendition(t *testing.T) {
	fx := newFixture(t)
	u, err := url.Parse(fx.srv.URL)
	require.NoError(t, err)
	fx.f.CoverArtHosts = []string{u.Host}
	const rel = "/release/76df3287-6cda-33eb-8e9a-044b5e15ffdd/"
	original := fx.srv.serve(rel+"829521842.png", "image/png", pngBytes(t, 3000, 3000, color.Black))
	rendition := jpegBytes(t, 1200, 1200)
	fx.srv.serve(rel+"829521842-1200.jpg", "image/jpeg", rendition)

	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypePoster, original))

	assert.Zero(t, fx.srv.hitsFor(rel+"829521842.png"), "the original is never downloaded")
	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	// A cover is a poster, so the rendition is fitted into the poster's box
	// like any other (owner, 2026-11-16): 500 pixels square.
	assert.Equal(t, "500", info.Metadata[events.ArtworkMetaKeyWidth])
	assert.Equal(t, "500", info.Metadata[events.ArtworkMetaKeyHeight])
	assert.Equal(t, "image/jpeg", info.Headers[artwork.HeaderContentType])
	assert.Equal(t, original, info.Headers[artwork.HeaderSourceURL])

	missing := fx.srv.serve(rel+"5769316809.jpg", "image/jpeg", jpegBytes(t, 600, 600))
	require.NoError(t, fx.fetch(catalogv1alpha1.ImageTypeDisc, missing))
	assert.Equal(t, 1, fx.srv.hitsFor(rel+"5769316809-1200.jpg"), "the rendition was asked for first")
	assert.Equal(t, 1, fx.srv.hitsFor(rel+"5769316809.jpg"), "a rendition not generated yet falls back to the original")
}

// An SVG from a host with no PNG rendition is still refused, saying why.
func TestFetchOneRejectsAnSVGFromAHostWithNoPNGRendition(t *testing.T) {
	fx := newFixture(t)
	bad := fx.srv.serve("/logo.svg", "image/svg+xml", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	assertFailedFetchKeepsPrevious(t, fx, bad, "SVG")
}

// Wikimedia's robot policy allows a client two media fetches at a time
// across its media hosts (talos, 2026-11-16: upload.wikimedia.org answered
// 429 to a burst of 24 artist portraits at once): the hosts NewHostSlots
// names share one bound, and a host it does not name has none.
func TestFetchOneHoldsAHostToItsSlots(t *testing.T) {
	fx := newFixture(t)
	body := pngBytes(t, 4, 6, color.White)
	var mu sync.Mutex
	inFlight, most := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		inFlight++
		most = max(most, inFlight)
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
		mu.Lock()
		inFlight--
		mu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	fx.f.Slots = artwork.NewHostSlots(2, "upload.wikimedia.org", host)

	var wg sync.WaitGroup
	errs := make([]error, 6)
	for i := range errs {
		ref := fx.ref
		ref.UID = types.UID(fmt.Sprintf("8b2c0000-0000-4000-8000-00000000010%d", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = fx.f.FetchOne(fx.ctx, ref, catalogv1alpha1.ImageTypePoster,
				catalogartwork.Source{URL: srv.URL + "/poster.png", Kind: catalogv1alpha1.ArtworkSourceProvider})
		}()
	}
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	assert.Equal(t, 2, most, "two fetches from the host at a time, never more, and not one at a time")

	slots := artwork.NewHostSlots(2, "upload.wikimedia.org", "thumb.wikimedia.org")
	assert.Nil(t, slots("image.tmdb.org"), "a host not named is not bounded")
	require.NotNil(t, slots("upload.wikimedia.org"))
	assert.Equal(t, slots("upload.wikimedia.org"), slots("thumb.wikimedia.org"), "the named hosts share one bound")
	assert.Equal(t, 2, cap(slots("thumb.wikimedia.org")))
}

// A fetch waiting for a slot gives up with its context.
func TestFetchOneWaitingForASlotHonoursTheContext(t *testing.T) {
	fx := newFixture(t)
	url := fx.srv.serve("/poster.png", "image/png", pngBytes(t, 4, 6, color.White))
	fx.f.Slots = artwork.NewHostSlots(1, strings.TrimPrefix(fx.srv.URL, "http://"))
	fx.f.Slots(strings.TrimPrefix(fx.srv.URL, "http://")) <- struct{}{} // the one slot, taken
	ctx, cancel := context.WithTimeout(fx.ctx, 20*time.Millisecond)
	defer cancel()
	err := fx.f.FetchOne(ctx, fx.ref, catalogv1alpha1.ImageTypePoster,
		catalogartwork.Source{URL: url, Kind: catalogv1alpha1.ArtworkSourceProvider})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Zero(t, fx.srv.hitsFor("/poster.png"), "no request while every slot is held")
}

// roundTrip answers every request itself, so a test can see which address
// a fetch asked without that host existing.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// MediUX moved to mediux.io on new addresses and kept its assets' ids
// (2026-12-30): an item whose source is a link to a host it retired has the
// image fetched from the one that serves it now, and keeps the source it
// had, so nothing that is stored is fetched again for the change.
func TestFetchOneAsksMediUXsImageHostForALinkToARetiredOne(t *testing.T) {
	fx := newFixture(t)
	body := jpegBytes(t, 4, 6)
	var asked []string
	fx.f.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		asked = append(asked, r.URL.String())
		if r.URL.Host != "img.mediux.io" {
			return nil, errors.New("no such host")
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/jpeg"}},
			Body: io.NopCloser(bytes.NewReader(body)), Request: r,
		}, nil
	})}
	const stored = "https://images.mediux.io/assets/ea39f814-5cc8-4f3b-91dc-891e4c681cf3?v=20261016195509&key=jpg"
	require.NoError(t, fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypePoster,
		catalogartwork.Source{URL: stored, Kind: catalogv1alpha1.ArtworkSourceCustom}))
	assert.Equal(t, []string{"https://img.mediux.io/assets/jpg/ea39f814-5cc8-4f3b-91dc-891e4c681cf3.jpg"}, asked)

	info, err := fx.store.Info(fx.ctx, fx.key(catalogv1alpha1.ImageTypePoster))
	require.NoError(t, err)
	assert.Equal(t, digestOf(body), info.Digest)
	assert.Equal(t, stored, info.Headers[artwork.HeaderSourceURL], "the source the item names, which the plan compares")
}
