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

package artwork

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // registers the JPEG decoder with image.DecodeConfig
	_ "image/png"  // registers the PNG decoder with image.DecodeConfig
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"
	_ "golang.org/x/image/webp" // registers the WebP decoder with image.DecodeConfig
	"golang.org/x/time/rate"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	catalogartwork "github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/artwork/sizes"
	"github.com/mediactl/clustarr/pkg/events"
	pkgmetadata "github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/httpjson"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// MaxImageBytes caps one image body (spec §B.4's ArtworkMaxImageBytes). It is
// read through pkg/metadata.ReadBody, so a larger body is
// pkgmetadata.ErrResponseTooLarge without ever buffering more than one byte
// past the cap.
const MaxImageBytes = events.ArtworkMaxImageBytes

// MaxImageDimension is the largest width or height, in pixels, an original
// may have (spec §B.4). image.DecodeConfig reads only the header, so the
// check costs nothing and a decompression bomb is refused before anyone
// decodes it. A wider or taller image from a host that serves a narrower
// rendition of it is fetched as that instead (DefaultSizedRenditionHosts).
const MaxImageDimension = 8000

// The headers every original carries, and only these (spec §B.2). The
// renderer adds Clustarr-Rendered-From to its own overlay objects; an
// original never has it. HeaderSource and HeaderSourceURL live in
// app/catalog/artwork, which builds every object's whole set
// (catalogartwork.ObjectMeta); these are aliases.
const (
	HeaderContentType = events.HeaderContentType
	HeaderSource      = catalogartwork.HeaderSource
	HeaderSourceURL   = catalogartwork.HeaderSourceURL
)

var (
	// ErrNotAnImage is a response whose Content-Type is not image/jpeg,
	// image/png or image/webp, or whose body does not decode as one --
	// most often a login or error page served with 200 (Review Focus 1).
	ErrNotAnImage = errors.New("not an image")

	// ErrNoTextDetector is a titled poster asked of a fetcher with no text
	// detector: a poster that may carry a title is not given a second one.
	ErrNoTextDetector = errors.New("no text detector to read the poster with")

	// ErrImageTooLarge is an image wider or taller than MaxImageDimension
	// whose host serves no narrower rendition of it.
	ErrImageTooLarge = errors.New("too large")

	// ErrStore is the object store failing a Put, SetMeta or Delete: a
	// fault of the store, not the source, which the handler redelivers
	// rather than records as the source's failure.
	ErrStore = errors.New("artwork store")
)

// acceptedContentTypes is spec §B.4's list. Anything else is ErrNotAnImage
// before the body is read.
var acceptedContentTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
}

// DefaultSVGRenditionHosts are the hosts known to serve a PNG rendition of
// each SVG: TMDB, whose logos are often SVG and whose
// /t/p/original/<file>.png is the same logo rasterized 2000 px wide
// (verified 2026-10-05).
var DefaultSVGRenditionHosts = []string{"image.tmdb.org"}

// DefaultSizedRenditionHosts are the hosts known to serve an image at a
// width named in its path: TMDB, whose /t/p/original/<file> is the same
// image at /t/p/<SizedRendition>/<file> (owner, 2026-12-30: "tmdb images
// have the ability to be resized via url like: replace original with
// "w500""; verified that day on the three logos, 8790, 8029 and 8165 pixels
// wide, whose items had neither a logo nor -- a titled poster needing its
// logo -- a poster).
var DefaultSizedRenditionHosts = []string{"image.tmdb.org"}

// SizedRendition is the path segment of the rendition an image over
// MaxImageDimension is fetched as: 1280 pixels wide, the box Plex for iOS
// asks for an item's logo in (1280x1280, the compact posters design
// §5.4.1; owner, 2026-12-30: "What is the correct logo size for plex?").
// TMDB lists no logo size over w500 and serves w780, w1280 and w1920 of one
// all the same (verified 2026-12-30: 1277x122 and 1280x458; w2000 is a 400).
const SizedRendition = "w1280"

// sizedOriginal is the path segment SizedRendition replaces.
const sizedOriginal = "/original/"

// DefaultCoverArtHosts are the hosts serving the Cover Art Archive's images,
// each original /release/<mbid>/<id>.<ext> beside its JPEG renditions
// <id>-250.jpg, <id>-500.jpg and <id>-1200.jpg.
var DefaultCoverArtHosts = []string{"coverartarchive.org"}

// coverArtOriginal is an original's path on a Cover Art Archive host.
var coverArtOriginal = regexp.MustCompile(`^/release/([0-9a-fA-F-]{36})/([0-9]+)\.[A-Za-z]+$`)

// svgContentType is what an SVG is served as.
const svgContentType = "image/svg+xml"

// Fetcher fetches artwork originals into the object store. It is the
// metadata gateway's only path to events.BucketArtwork's "original"
// variant, and it writes nothing else: no status, no Event (ADR-0019 A5.2).
type Fetcher struct {
	// Store is Bus.ObjectStore(events.BucketArtwork).
	Store events.ObjectStore

	// HTTP fetches images. Nil is http.DefaultClient; production passes a
	// client with its own timeout, since an image host is not a metadata
	// API and should not share one's deadline.
	HTTP *http.Client

	// Limiter returns the token bucket for an image host ("host[:port]",
	// lower case). The caller owns rate limiting (CLAUDE.md): nil, or a nil
	// limiter for a host, is no limit -- tests only; the gateway's wiring
	// passes NewHostLimiters.
	Limiter func(host string) *rate.Limiter

	// Slots returns the semaphore that bounds how many fetches from an
	// image host run at once (a buffered channel whose capacity is the
	// bound), or nil for no bound. A rate alone does not hold a burst to
	// a host's concurrency: Wikimedia's robot policy allows two media
	// fetches at a time. Nil is no bound -- tests only; the gateway's
	// wiring passes NewHostSlots.
	Slots func(host string) chan struct{}

	// Clock stamps an original's clustarr.io/updated-at, from which the
	// manager renders status.artwork[].updatedAt. Nil is the real clock.
	Clock clockwork.Clock

	// SVGRenditionHosts are the image hosts that render each SVG they serve
	// as a PNG at the same path with a .png extension, which is what an SVG
	// from them is stored as: the store keeps only JPEG, PNG and WebP. Nil
	// is DefaultSVGRenditionHosts.
	SVGRenditionHosts []string

	// SizedRenditionHosts are the image hosts that serve a narrower
	// rendition of each original (sizedRendition), which is what an image
	// over MaxImageDimension from them is stored as. Nil is
	// DefaultSizedRenditionHosts.
	SizedRenditionHosts []string

	// CoverArtHosts are the hosts whose original covers are fetched as their
	// 1200-pixel rendition (coverRendition); nil is DefaultCoverArtHosts.
	CoverArtHosts []string

	// Text measures how much of an image is text, in thousandths of its
	// pixels (rgb is w*h*3 bytes, rows top to bottom): the metadata agent
	// passes PaddleOCR's text-detection model on ONNX Runtime
	// (pkg/segments/textdet), which markers finds credits with. A titled
	// poster is fetched only with it; nil fails one with ErrNoTextDetector.
	Text func(ctx context.Context, rgb []byte, w, h int) (permille int32, err error)

	mu    sync.Mutex
	locks map[string]*itemLock

	// fitMu holds the fits to one at a time: each decodes a whole image,
	// up to MaxFitPixels of it, and the fetch durable runs many fetches at
	// once.
	fitMu sync.Mutex
}

// LockKey names one item for [Fetcher.Lock]: "<kind>/<namespace>/<name>".
func LockKey(kind commonv1.MediaKind, key client.ObjectKey) string {
	return string(kind) + "/" + key.Namespace + "/" + key.Name
}

type itemLock struct {
	ch   chan struct{}
	refs int
}

// Lock serialises two fetch tasks of one item (each plan is its own
// Msg-Id), so no two Puts of one original race and leak a chunk set. It
// blocks until the item is free or ctx is done, and the returned func
// releases it.
//
// key names the item ([LockKey]). It is in-process: the gateway runs as
// exactly one replica (§3); the reaper purges what a rolling update's
// overlap could leak.
func (f *Fetcher) Lock(ctx context.Context, key string) (unlock func(), err error) {
	f.mu.Lock()
	if f.locks == nil {
		f.locks = map[string]*itemLock{}
	}
	l := f.locks[key]
	if l == nil {
		l = &itemLock{ch: make(chan struct{}, 1)}
		f.locks[key] = l
	}
	l.refs++
	f.mu.Unlock()

	release := func() {
		f.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(f.locks, key)
		}
		f.mu.Unlock()
	}
	select {
	case l.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-l.ch
				release()
			})
		}, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

func (f *Fetcher) now() time.Time {
	if f.Clock != nil {
		return f.Clock.Now()
	}
	return time.Now()
}

func (f *Fetcher) httpClient() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return http.DefaultClient
}

// FetchOne stores src as ref's original of type t (ADR-0019 A5.2: the item
// key named it): an object already fetched from that URL whose metadata
// predates events.ArtworkMetaVersion is backfilled with SetMeta, no refetch
// (ADR-0021 §3); anything else is fetched, validated and Put with its
// complete metadata. A failure of the store wraps ErrStore; any other is
// the source's.
func (f *Fetcher) FetchOne(ctx context.Context, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType, src catalogartwork.Source) error {
	ctx, span := tracing.Start(ctx, "artwork.Fetcher.fetch")
	defer span.End()
	key := events.ArtworkKey(ref.Kind, ref.UID, string(t), events.ArtworkVariantOriginal)
	info, err := f.Store.Info(ctx, key)
	switch {
	case err == nil && !catalogartwork.MetaCurrent(info) && info.Headers[HeaderSourceURL] == src.URL:
		return f.backfill(ctx, key, ref, t, src, info)
	case err != nil && !errors.Is(err, events.ErrObjectNotFound):
		tracing.RecordError(span, err)
		return fmt.Errorf("%w: info %s: %w", ErrStore, key, err)
	}
	if err := f.fetchAndPut(ctx, key, ref, t, src); err != nil {
		tracing.RecordError(span, err)
		return err
	}
	return nil
}

// Drop deletes ref's original of type t: its override was removed and no
// provider image replaces it. An absent object is success.
func (f *Fetcher) Drop(ctx context.Context, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType) error {
	key := events.ArtworkKey(ref.Kind, ref.UID, string(t), events.ArtworkVariantOriginal)
	if err := f.Store.Delete(ctx, key); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
		return fmt.Errorf("%w: delete %s: %w", ErrStore, key, err)
	}
	if err := sizes.DropWidths(ctx, f.Store, key, t); err != nil {
		return fmt.Errorf("%w: %w", ErrStore, err)
	}
	return f.dropCompact(ctx, ref, t)
}

// dropCompact deletes ref's compact poster, the twin of a titled original
// (events.ArtworkVariantCompact): the poster is no longer titled, or is
// gone. Only a poster has one; an absent object is success.
func (f *Fetcher) dropCompact(ctx context.Context, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType) error {
	if t != catalogv1alpha1.ImageTypePoster {
		return nil
	}
	key := events.ArtworkKey(ref.Kind, ref.UID, string(t), events.ArtworkVariantCompact)
	if err := f.Store.Delete(ctx, key); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
		return fmt.Errorf("%w: delete %s: %w", ErrStore, key, err)
	}
	return nil
}

// backfill gives an original stored under an older metadata version its
// full set with SetMeta (artwork design §B.4 as amended; ADR-0021 §3): no
// refetch, no chunk rewrite. It reads the object's first 64 KiB for
// image.DecodeConfig and closes the reader. Callers hold Fetcher.Lock for
// the item, which SetMeta, having no compare-and-swap, relies on.
func (f *Fetcher) backfill(ctx context.Context, key string, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType,
	src catalogartwork.Source, info events.ObjectInfo,
) error {
	var w, h int
	if _, rc, err := f.Store.Get(ctx, key); err == nil {
		if cfg, _, err := image.DecodeConfig(io.LimitReader(rc, 64<<10)); err == nil {
			w, h = cfg.Width, cfg.Height
		}
		_ = rc.Close()
	}
	// The bytes were stored at the object's last write, which a SetMeta
	// never preceded on an object below the current version.
	meta := catalogartwork.ObjectMeta(ref, t, events.ArtworkVariantOriginal, catalogartwork.Facts{
		ContentType: info.Headers[events.HeaderContentType], Source: string(src.Kind), SourceURL: src.URL,
		Language: src.Language, Width: w, Height: h, UpdatedAt: info.ModTime,
	})
	if err := f.Store.SetMeta(ctx, key, meta); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
		return fmt.Errorf("%w: backfill %s: %w", ErrStore, key, err)
	}
	return nil
}

// fetchAndPut fetches src, validates it (spec §B.4 steps 1-2) and stores it
// at key with its complete metadata (step 3). A poster whose source names a
// title logo (Source.Logo) goes through fetchTitled.
func (f *Fetcher) fetchAndPut(ctx context.Context, key string, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType,
	src catalogartwork.Source,
) error {
	box, sized := catalogartwork.FitBox(t)
	if src.Logo != "" && sized {
		return f.fetchTitled(ctx, key, ref, t, src, box)
	}
	return f.fetchPlain(ctx, key, ref, t, src, "")
}

// fetchPlain stores src as its source has it, fitted when its type is
// sized, under title, the mark of the titled source it stands in for ("" for
// none).
func (f *Fetcher) fetchPlain(ctx context.Context, key string, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType,
	src catalogartwork.Source, title string,
) error {
	body, cfg, stored, err := f.fetchImage(ctx, src.URL)
	if err != nil {
		return err
	}
	facts := catalogartwork.Facts{
		ContentType: stored, Source: string(src.Kind), SourceURL: src.URL, Language: src.Language,
		Width: cfg.Width, Height: cfg.Height, UpdatedAt: f.now(), Title: title,
	}
	if box, sized := catalogartwork.FitBox(t); sized {
		// Marked whether or not the bytes changed: the plan fetches an
		// unmarked original of a sized type again.
		facts.Fit = catalogartwork.FitVersion
		if out, ok := f.fit(body, box, cfg); ok {
			body, facts.ContentType, facts.Width, facts.Height = out.body, out.contentType, out.width, out.height
		}
	}
	if err := f.put(ctx, key, ref, t, events.ArtworkVariantOriginal, body, facts); err != nil {
		return err
	}
	// A poster stored as its source has it carries no logo of ours, so it
	// has no compact twin: one left from when it was titled goes.
	return f.dropCompact(ctx, ref, t)
}

// put stores body at key, ref's variant of type t, with its complete set
// (artwork design §B.2 as amended): a Put that omits a key releases it.
func (f *Fetcher) put(ctx context.Context, key string, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType,
	variant string, body []byte, facts catalogartwork.Facts,
) error {
	// Every size, each named for it (ADR-0029 as amended 2026-12-02): the
	// image as stored -- a WebP converted, which Plex cannot decode -- and
	// an original's responsive widths. key is the variant's ArtworkKey.
	img, err := sizes.Storable(body, facts.ContentType)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrNotAnImage, key, err)
	}
	facts.ContentType, facts.Width, facts.Height = img.ContentType, img.Width, img.Height
	if _, err := sizes.Write(ctx, f.Store, ref.Kind, ref.UID, t, variant, img,
		catalogartwork.ObjectMeta(ref, t, variant, facts)); err != nil {
		return fmt.Errorf("%w: %w", ErrStore, err)
	}
	return nil
}

// fetchTitled stores a titled poster (owner, 2026-11-17): the first of
// src.URL and src.Candidates in which the text detector finds no text, with
// src.Logo drawn at its bottom centre; else src.Plain as it is, since a
// provider lists some posters under no language that carry a title all the
// same (TMDB's first for Your Name), and the logo under a title would name
// the item twice. Either is stored under src.TitleMark, so the plan asks
// again only when the source's posters or logo change.
//
// What cannot be judged is not guessed: a logo that cannot be fetched or
// decoded, and a detector that cannot run (ErrNoTextDetector, or its own
// error), fail the fetch, which keeps the poster already stored. A
// candidate that cannot be fetched or decoded is passed over.
//
// A given source (Source.Given) is a person's poster: it is not read for
// text, and has no other candidate.
func (f *Fetcher) fetchTitled(ctx context.Context, key string, ref catalogartwork.ObjectRef, t catalogv1alpha1.ImageType,
	src catalogartwork.Source, box catalogartwork.Box,
) error {
	if f.Text == nil && !src.Given {
		return ErrNoTextDetector
	}
	logo, _, _, err := f.fetchImage(ctx, src.Logo)
	if err != nil {
		return fmt.Errorf("the title logo: %w", err)
	}
	mark, err := decodeTitle(logo)
	if err != nil {
		return fmt.Errorf("the title logo: %w", err)
	}
	var passed error
	for _, candidate := range append([]string{src.URL}, src.Candidates...) {
		body, cfg, _, err := f.fetchImage(ctx, candidate)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			passed = err
			continue
		}
		canvas, err := f.canvas(body, box, cfg)
		if err != nil {
			passed = err
			continue
		}
		if !src.Given {
			text, err := f.hasText(ctx, canvas)
			if err != nil {
				return fmt.Errorf("reading %s for text: %w", catalogartwork.RedactURL(candidate), err)
			}
			if text {
				continue
			}
		}
		// The compact twin first, on a copy of the art: the regular
		// poster is then drawn on the canvas it has always been drawn on
		// and comes out byte for byte as before, and an original that is
		// stored has its twin stored already.
		twin := image.NewRGBA(canvas.Bounds())
		copy(twin.Pix, canvas.Pix)
		small, err := f.titled(twin, mark, CompactTitle)
		if err != nil {
			return fmt.Errorf("the title logo: %w", err)
		}
		out, err := f.titled(canvas, mark, RegularTitle)
		if err != nil {
			return fmt.Errorf("the title logo: %w", err)
		}
		facts := catalogartwork.Facts{
			ContentType: small.contentType, Source: string(src.Kind), SourceURL: candidate,
			Width: small.width, Height: small.height, UpdatedAt: f.now(),
			Fit: catalogartwork.FitVersion, Title: src.TitleMark(), Titled: true, Compact: src.CompactMark(),
		}
		compactKey := events.ArtworkKey(ref.Kind, ref.UID, string(t), events.ArtworkVariantCompact)
		if err := f.put(ctx, compactKey, ref, t, events.ArtworkVariantCompact, small.body, facts); err != nil {
			return err
		}
		facts.ContentType, facts.Width, facts.Height, facts.Compact = out.contentType, out.width, out.height, ""
		return f.put(ctx, key, ref, t, events.ArtworkVariantOriginal, out.body, facts)
	}
	if src.Plain != nil {
		return f.fetchPlain(ctx, key, ref, t, *src.Plain, src.TitleMark())
	}
	if passed != nil {
		return passed
	}
	return errors.New("every poster listed without a language carries text, and the item has no other")
}

// fetchImage fetches the image at raw and validates it (spec §B.4 steps
// 1-2): its body, its decoded size and the Content-Type it is stored
// under. An image wider or taller than MaxImageDimension is the narrower
// rendition its host serves of it (sizedRendition), when it serves one:
// what the caller stores or draws is then that rendition, never the image
// at raw.
func (f *Fetcher) fetchImage(ctx context.Context, raw string) ([]byte, image.Config, string, error) {
	if key, ok := events.ParseArtworkUpload(raw); ok {
		return f.uploaded(ctx, key)
	}
	if !catalogartwork.Fetchable(raw) {
		return nil, image.Config{}, "", errors.New("not an absolute http(s) URL")
	}
	// A MediUX image at an address MediUX retired (2026-12-30:
	// images.mediux.io no longer resolves, api.mediux.pro answers 502) is
	// fetched from the host that serves it now. The source an item keeps is
	// not rewritten, so nothing that is stored is fetched again for it.
	raw, _ = pkgmetadata.MediUXAssetURL(raw)
	u, err := url.Parse(raw)
	if err != nil {
		return nil, image.Config{}, "", errors.New("not an absolute http(s) URL")
	}
	// at is where the body came from: u, or its PNG rendition.
	at := u
	body, contentType, err := f.getCover(ctx, u)
	if contentType == svgContentType {
		// Converted by its host: the same image as a PNG, at .png.
		png, ok := f.pngRendition(u)
		if !ok {
			return nil, image.Config{}, "", fmt.Errorf("%w: an SVG, and %s serves no PNG rendition of it", ErrNotAnImage, u.Host)
		}
		if body, contentType, err = f.get(ctx, png); contentType == svgContentType {
			return nil, image.Config{}, "", fmt.Errorf("%w: an SVG whose PNG rendition is an SVG too", ErrNotAnImage)
		}
		at = png
	}
	if err != nil {
		return nil, image.Config{}, "", err
	}
	cfg, stored, err := described(body, contentType)
	if err != nil {
		return nil, image.Config{}, "", err
	}
	if cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension {
		// The rendition's own path names a width, so it has none itself:
		// one that is too large as well is refused below, not asked again.
		if small, ok := f.sizedRendition(at); ok {
			return f.fetchImage(ctx, small.String())
		}
		return nil, image.Config{}, "", fmt.Errorf("%w: %s is %dx%d, more than %d pixels on a side",
			ErrImageTooLarge, stored, cfg.Width, cfg.Height, MaxImageDimension)
	}
	return body, cfg, stored, nil
}

// described is the size of the image body holds and the Content-Type it is
// stored under, body having been served as contentType.
func described(body []byte, contentType string) (image.Config, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return image.Config{}, "", fmt.Errorf("%w: a %s body that does not decode", ErrNotAnImage, contentType)
	}
	// The stored Content-Type is what the bytes ARE, not what the server
	// said: a PNG labelled image/jpeg is stored, and served, as image/png.
	// The header only had to be one of the three to get this far; the
	// decoded format must be one of them too (another decoder registered
	// in this binary, say GIF, is not an accepted original).
	stored := "image/" + format
	if !acceptedContentTypes[stored] {
		return image.Config{}, "", fmt.Errorf("%w: a %s body served as %s", ErrNotAnImage, format, contentType)
	}
	return cfg, stored, nil
}

// uploaded is fetchImage of an image a person uploaded, the object key
// (events.ArtworkVariantUpload) of the fetcher's own store. One that is gone
// is the source's failure, not the store's: asking again finds nothing.
func (f *Fetcher) uploaded(ctx context.Context, key string) ([]byte, image.Config, string, error) {
	info, rc, err := f.Store.Get(ctx, key)
	if errors.Is(err, events.ErrObjectNotFound) {
		return nil, image.Config{}, "", errors.New("the uploaded image is gone")
	}
	if err != nil {
		return nil, image.Config{}, "", fmt.Errorf("%w: get %s: %w", ErrStore, key, err)
	}
	defer func() { _ = rc.Close() }()
	body, err := pkgmetadata.ReadBody(rc, MaxImageBytes)
	if err != nil {
		return nil, image.Config{}, "", fmt.Errorf("%w: read %s: %w", ErrStore, key, err)
	}
	cfg, stored, err := described(body, info.Headers[HeaderContentType])
	if err != nil {
		return nil, image.Config{}, "", err
	}
	if cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension {
		return nil, image.Config{}, "", fmt.Errorf("%w: the upload is %dx%d, more than %d pixels on a side",
			ErrImageTooLarge, cfg.Width, cfg.Height, MaxImageDimension)
	}
	return body, cfg, stored, nil
}

// get fetches u under its host's slots and rate limit and returns its body and media
// type. A response that is not an accepted image is ErrNotAnImage, its body
// unread; an SVG returns its media type too, so the caller can fetch the
// host's PNG rendition instead.
func (f *Fetcher) get(ctx context.Context, u *url.URL) ([]byte, string, error) {
	host := strings.ToLower(u.Host)
	if f.Slots != nil {
		if slots := f.Slots(host); slots != nil {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return nil, "", fmt.Errorf("waiting for a slot: %w", ctx.Err())
			}
		}
	}
	if f.Limiter != nil {
		if l := f.Limiter(host); l != nil {
			if err := l.Wait(ctx); err != nil {
				return nil, "", fmt.Errorf("rate limit: %w", err)
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", errors.New("not a valid request URL")
	}
	req.Header.Set("Accept", "image/jpeg, image/png, image/webp")
	// Wikimedia's User-Agent policy limits a client that names no contact:
	// upload.wikimedia.org answered 429 to every artist portrait asked for
	// as "clustarr/<version>" (2026-11-16).
	req.Header.Set("User-Agent", httpjson.DefaultUserAgent)
	resp, err := f.httpClient().Do(req)
	if err != nil {
		// *url.Error repeats the whole URL, query string included; the
		// caller names the (redacted) URL itself, so keep only the cause.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, "", fmt.Errorf("GET: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw := resp.Header.Get("Content-Type")
	contentType, _, err := mime.ParseMediaType(raw)
	if err != nil || !acceptedContentTypes[contentType] {
		return nil, contentType, fmt.Errorf("%w: content type %q", ErrNotAnImage, raw)
	}
	body, err := pkgmetadata.ReadBody(resp.Body, MaxImageBytes)
	if err != nil {
		return nil, contentType, err
	}
	return body, contentType, nil
}

// getCover is get of u, except that a Cover Art Archive original is fetched
// as its 1200-pixel JPEG rendition, a square cover as large as any reader
// shows it, falling back to the original only when the archive has not
// generated the rendition yet: an original is a scan of any size and format
// (talos, 2026-11-16: up to 18 MB, 4.3 MB at the 90th percentile, and 655
// of them, 2.5 GB, filled the 5 GiB artwork store). The object still names
// the original as its source, so the item's plan finds it unchanged.
func (f *Fetcher) getCover(ctx context.Context, u *url.URL) ([]byte, string, error) {
	if r, ok := f.coverRendition(u); ok {
		if body, contentType, err := f.get(ctx, r); err == nil {
			return body, contentType, nil
		}
	}
	return f.get(ctx, u)
}

// coverRendition is the 1200-pixel JPEG of the Cover Art Archive original
// at u, for a host in CoverArtHosts.
func (f *Fetcher) coverRendition(u *url.URL) (*url.URL, bool) {
	hosts := f.CoverArtHosts
	if hosts == nil {
		hosts = DefaultCoverArtHosts
	}
	if !slices.Contains(hosts, strings.ToLower(u.Host)) {
		return nil, false
	}
	m := coverArtOriginal.FindStringSubmatch(u.Path)
	if m == nil {
		return nil, false
	}
	r := *u
	r.Path = "/release/" + m[1] + "/" + m[2] + "-1200.jpg"
	r.RawPath, r.RawQuery = "", ""
	return &r, true
}

// pngRendition is the PNG its host renders of the SVG at u -- the same path
// with a .png extension -- for a host in SVGRenditionHosts.
func (f *Fetcher) pngRendition(u *url.URL) (*url.URL, bool) {
	hosts := f.SVGRenditionHosts
	if hosts == nil {
		hosts = DefaultSVGRenditionHosts
	}
	if !slices.Contains(hosts, strings.ToLower(u.Host)) || !strings.HasSuffix(strings.ToLower(u.Path), ".svg") {
		return nil, false
	}
	png := *u
	png.Path = u.Path[:len(u.Path)-len(".svg")] + ".png"
	png.RawPath = ""
	return &png, true
}

// sizedRendition is the narrower rendition its host serves of the original
// at u -- the same path with SizedRendition where it says "original" -- for
// a host in SizedRenditionHosts. false for another host, and for a path
// that names no original: a rendition has none of its own.
func (f *Fetcher) sizedRendition(u *url.URL) (*url.URL, bool) {
	hosts := f.SizedRenditionHosts
	if hosts == nil {
		hosts = DefaultSizedRenditionHosts
	}
	if !slices.Contains(hosts, strings.ToLower(u.Host)) || strings.Count(u.Path, sizedOriginal) != 1 {
		return nil, false
	}
	small := *u
	small.Path = strings.Replace(u.Path, sizedOriginal, "/"+SizedRendition+"/", 1)
	small.RawPath = ""
	return &small, true
}

// NewHostSlots returns a Fetcher.Slots under which the named hosts share
// one bound of n fetches at a time, held until the body is read, and every
// other host has none.
func NewHostSlots(n int, hosts ...string) func(host string) chan struct{} {
	slots := make(chan struct{}, n)
	named := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		named[strings.ToLower(h)] = true
	}
	return func(host string) chan struct{} {
		if named[host] {
			return slots
		}
		return nil
	}
}

// NewHostLimiters returns a Fetcher.Limiter that gives every image host its
// own token bucket of r per second with the given burst, created on first
// use. Image CDNs are not the metadata APIs whose MetadataProvider limits
// the registry applies, and a custom URL may name any host at all, so the
// gateway keys by host rather than by provider.
func NewHostLimiters(r rate.Limit, burst int) func(host string) *rate.Limiter {
	var mu sync.Mutex
	limiters := map[string]*rate.Limiter{}
	return func(host string) *rate.Limiter {
		mu.Lock()
		defer mu.Unlock()
		l, ok := limiters[host]
		if !ok {
			l = pkgmetadata.NewLimiter(r, burst)
			limiters[host] = l
		}
		return l
	}
}
