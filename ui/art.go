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

package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// validArtKinds is every mediakind.Kind [handleArt] accepts in its
// {kind} path segment -- the CRD's declared MediaKind enum
// (api/common/v1alpha1/media_types.go). A segment the enum does not carry
// (a typo, a probe) answers 404 rather than reaching events.ArtworkKey,
// which panics on a part it is never handed by a real caller: this map is
// what keeps that guarantee true of a value read straight off the URL.
var validArtKinds = map[mediakind.Kind]bool{
	mediakind.Movie:     true,
	mediakind.Series:    true,
	mediakind.Episode:   true,
	mediakind.Artist:    true,
	mediakind.Album:     true,
	mediakind.Author:    true,
	mediakind.Book:      true,
	mediakind.Audiobook: true,
	mediakind.Comic:     true,
	mediakind.Issue:     true,
}

// validArtTypes is every string [handleArt] accepts in its
// {type} path segment -- the CRD's declared ImageType enum
// (api/catalog/v1alpha1/shared_types.go).
var validArtTypes = map[string]bool{
	cards.ImagePoster:     true,
	cards.ImageFanart:     true,
	cards.ImageBanner:     true,
	cards.ImageLogo:       true,
	cards.ImageClearart:   true,
	cards.ImageThumb:      true,
	cards.ImageScreenshot: true,
	cards.ImageDisc:       true,
	cards.ImageHeadshot:   true,
	cards.ImageSquareArt:  true,
}

// handleArt answers GET /art/{kind}/{uid}/{type}: the rating-badge overlay
// when the renderer has written one, falling back to the metadata gateway's
// original otherwise, both missing answering 404 rather than a broken image
// (ADR-0011, spec §B.8-§B.9). cards.ArtPath and ui/detail.go's imageOf build
// every link to here, and Plex stores the ones it was handed, so the route
// keeps its contract; but it holds nothing (the stateless ui design, phase
// 5): no index, no cache.
//
//   - The variant is chosen per request with Info (chooseArt), the ETag and
//     caching from the chosen object's digest before any byte is read, so a
//     matching If-None-Match answers 304 with no read of the blob.
//   - With Options.ArtworkPublicURL set, no WebP conversion asked and no
//     ?inline (cards.ArtInline, which OPDS covers carry), the answer is a
//     302 to the blob at the public host (events.ArtworkURL). 302,
//     not 301: the URL without ?v names whatever image is current, so its
//     target moves when the poster is refreshed, and a permanent redirect
//     would be kept past that. The Cache-Control the route sets still
//     applies to the redirect, so a link whose ?v names the digest is
//     kept as immutable, redirect and all.
//   - Otherwise the blob is read here, whole, bounded and checked against its
//     digest (artBytes), and sent; a WebP is converted for ?nowebp per
//     request (decodableArt). A 200 never begins before the bytes are in hand.
//
// Options.Artwork == nil answers 404 for every request, the same way a nil
// Options.Reader answers 404 for a library-scan detail page.
func (s *Server) handleArt(w http.ResponseWriter, r *http.Request) {
	if s.opts.Artwork == nil {
		notFound(w, r)
		return
	}

	kind := mediakind.Kind(r.PathValue("kind"))
	uid := r.PathValue("uid")
	imgType := r.PathValue("type")
	if !validArtKinds[kind] || uid == "" || !validArtTypes[imgType] {
		notFound(w, r)
		return
	}

	ctx := r.Context()
	// size is "" for the image as it is, or artSizeCompact; chooseArt
	// answers not found for any other.
	size := r.URL.Query().Get("size")
	name, info, err := s.chooseArt(ctx, kind, uid, imgType, size)
	if err != nil {
		s.artError(w, r, kind, imgType, err)
		return
	}

	// ETag and Cache-Control are set before the If-None-Match check (and so
	// carried on a 304 too, as both are meant to be): a conditional request
	// still needs to learn the digest it already matched and how long its
	// own cached copy is now good for.
	etag := artETag(r, info)
	if inm := r.Header.Get("If-None-Match"); inm != "" && inm == etag {
		setArtCaching(w, r, info.Digest, etag)
		w.WriteHeader(http.StatusNotModified)
		return
	}

	if !convertsWebP(r, info) && r.URL.Query().Get(cards.ArtInline) == "" {
		if u := events.ArtworkURL(s.opts.ArtworkPublicURL, info.Blob); u != "" {
			setArtCaching(w, r, info.Digest, etag)
			w.Header().Set("Location", u)
			w.WriteHeader(http.StatusFound)
			return
		}
	}

	chosen := info
	body, info, err := s.artBytes(ctx, kind, uid, imgType, size, name, info)
	if err != nil && (errors.Is(err, errArtMoved) || errors.Is(err, events.ErrObjectNotFound)) && s.isOverlay(kind, uid, imgType, size, name) {
		// The overlay could not be read, twice -- its record names a blob
		// the store does not hold, or its bytes changed under every read:
		// serve what it was drawn on.
		s.artUnreadable.mark(chosen.Digest, s.now())
		logging.FromContext(ctx).Warn("art: the overlay could not be read; serving the original",
			"kind", string(kind), "type", imgType, "err", err)
		if name, info, err = s.chooseArt(ctx, kind, uid, imgType, size); err == nil {
			body, info, err = s.artBytes(ctx, kind, uid, imgType, size, name, info)
		}
	}
	if err != nil {
		s.artError(w, r, kind, imgType, err)
		return
	}
	contentType := artContentTypeOf(info)
	if convertsWebP(r, info) {
		if body, contentType, err = decodableArt(info.Digest, body); err != nil {
			s.artError(w, r, kind, imgType, err)
			return
		}
	}
	// The object artBytes served, so the ETag names the bytes actually sent.
	setArtCaching(w, r, info.Digest, artETag(r, info))
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(body); err != nil {
		logging.FromContext(ctx).Error("write artwork response", "err", err)
	}
}

// isOverlay reports whether name is the renderer's object of kind/uid/t at
// size: its overlay, or its compact overlay.
func (s *Server) isOverlay(kind mediakind.Kind, uid string, t string, size, name string) bool {
	rendered, _, ok := artVariants(kind, t, size)
	return ok && rendered != "" && name == events.ArtworkKeyOf(string(kind), uid, t, rendered)
}

// artUnreadableFor is how long /art passes over an overlay it could not
// read and serves the original in its place, before it tries the overlay
// again.
const artUnreadableFor = 5 * time.Minute

// artUnreadableMax bounds the set; past it the set starts over.
const artUnreadableMax = 4096

// unreadableArt is the overlays /art could not read, by digest, each until
// its time: chooseArt passes over one and picks the original.
//
// An overlay's record can outlive its blob: one deleted under it, or lost
// with a volume server (ADR-0029; the orphan purge removes such a record,
// and the renderer draws the overlay again when its task comes back).
// Until then a read of it waits out the store's blob wait and answers not
// found, and under the JetStream object store the same fault stalled every
// read and /art answered 500 -- a poster with no image for days (owner,
// 2026-11-27, of Beef). The original is the same poster without its badge,
// so it is what a viewer gets, under no-cache (the URL's ?v names the
// overlay), and the wait is paid once in artUnreadableFor rather than by
// every request.
//
// By digest, so an overlay drawn again from other inputs is served at once;
// one drawn again to the same bytes waits out the mark.
type unreadableArt struct {
	mu    sync.Mutex
	until map[string]time.Time
}

func (u *unreadableArt) mark(digest string, now time.Time) {
	if digest == "" {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.until == nil || len(u.until) >= artUnreadableMax {
		u.until = map[string]time.Time{}
	}
	u.until[digest] = now.Add(artUnreadableFor)
}

func (u *unreadableArt) has(digest string, now time.Time) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	until, ok := u.until[digest]
	if ok && !now.Before(until) {
		delete(u.until, digest)
		return false
	}
	return ok
}

// artError answers a failed choice or read: 404 for a missing object, 500
// otherwise.
func (s *Server) artError(w http.ResponseWriter, r *http.Request, kind mediakind.Kind, t string, err error) {
	if errors.Is(err, events.ErrObjectNotFound) {
		notFound(w, r)
		return
	}
	logging.FromContext(r.Context()).Error("get artwork", "kind", string(kind), "type", t, "err", err)
	http.Error(w, "failed to load artwork", http.StatusInternalServerError)
}

// setArtCaching sets the ETag (artETag) and Cache-Control for digest:
// immutable when the URL's ?v= names it -- this exact byte stream never
// changes at this URL again, so the browser and any CDN may keep it forever
// -- and no-cache otherwise (no ?v, or one naming a digest this image no
// longer serves: a poster refreshed since the link was rendered), so a stale
// image is never kept as if it were permanent.
func setArtCaching(w http.ResponseWriter, r *http.Request, digest, etag string) {
	w.Header().Set("ETag", etag)
	if r.URL.Query().Get("v") == digest {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
}

// artReadTimeout bounds one whole-object read: a blob store that stops
// answering mid-read turns into the read context's DeadlineExceeded, which
// is a retry, never a hung request. A var so tests can shorten it.
var artReadTimeout = 10 * time.Second

// errArtMoved is a read that did not return the chosen object's bytes: it
// was overwritten or deleted mid-read.
var errArtMoved = errors.New("ui: the artwork object changed while it was read")

// artBytes returns the bytes of name, which chooseArt picked with info, and
// the info they are: a whole read under artReadTimeout, bounded by
// events.ArtworkMaxImageBytes and checked against the digest, and kept
// nowhere. A read that stalls, finds another digest or a missing object
// re-chooses once (chooseArt) and retries, accepting on the retry whatever
// digest the store then reports, so long as the bytes are its.
func (s *Server) artBytes(ctx context.Context, kind mediakind.Kind, uid string, t string,
	size, name string, info events.ObjectInfo,
) ([]byte, events.ObjectInfo, error) {
	want := info.Digest
	for attempt := 0; ; attempt++ {
		b, got, err := s.readArt(ctx, name, want)
		if err == nil {
			return b, got, nil
		}
		if attempt > 0 || (!errors.Is(err, errArtMoved) && !errors.Is(err, events.ErrObjectNotFound)) {
			return nil, events.ObjectInfo{}, err
		}
		if name, _, err = s.chooseArt(ctx, kind, uid, t, size); err != nil {
			return nil, events.ObjectInfo{}, err
		}
		want = ""
	}
}

// readArt reads name whole. With want set, an object whose digest is not
// want is errArtMoved; either way the bytes must hash to the digest the
// store reported.
func (s *Server) readArt(ctx context.Context, name, want string) ([]byte, events.ObjectInfo, error) {
	rctx, cancel := context.WithTimeout(ctx, artReadTimeout)
	defer cancel()
	info, rc, err := s.opts.Artwork.Get(rctx, name)
	if err != nil {
		return nil, events.ObjectInfo{}, err
	}
	defer func() { _ = rc.Close() }()
	if want != "" && info.Digest != want {
		return nil, events.ObjectInfo{}, fmt.Errorf("%w: %s is %s, not %s", errArtMoved, name, info.Digest, want)
	}
	b, err := io.ReadAll(io.LimitReader(rc, events.ArtworkMaxImageBytes+1))
	if err != nil {
		if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			if ctx.Err() != nil {
				return nil, events.ObjectInfo{}, ctx.Err() // the request's own end, not a stall
			}
			return nil, events.ObjectInfo{}, fmt.Errorf("%w: reading %s stalled: %w", errArtMoved, name, err)
		}
		return nil, events.ObjectInfo{}, fmt.Errorf("ui: read %s: %w", name, err)
	}
	if len(b) > events.ArtworkMaxImageBytes {
		return nil, events.ObjectInfo{}, fmt.Errorf("ui: %s is over %d bytes", name, events.ArtworkMaxImageBytes)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) != info.Digest {
		return nil, events.ObjectInfo{}, fmt.Errorf("%w: %s's bytes do not hash to %s", errArtMoved, name, info.Digest)
	}
	return b, info, nil
}
