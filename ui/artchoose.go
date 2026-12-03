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
	"errors"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// overlaid reports whether kind/t can have an overlay: movie and series
// posters only (artwork design §B.3). Every other image goes straight to its
// original, with no overlay probe.
func overlaid(kind mediakind.Kind, t string) bool {
	return t == cards.ImagePoster && (kind == mediakind.Movie || kind == mediakind.Series)
}

// artSizeCompact is /art's one size: the compact rendition of a movie's or
// a series' poster (the compact-posters design, 2026-11-27), its title
// image and badges drawn larger for a client that shows the poster small.
// /art scales nothing: the rendition is a stored object of its own.
const artSizeCompact = "compact"

// artVariants are the two variants one size of an image is served from:
// the renderer's when there is one, else the metadata agent's. ok false is
// a size the image has none of.
func artVariants(kind mediakind.Kind, t string, size string) (rendered, plain string, ok bool) {
	switch size {
	case "":
		if overlaid(kind, t) {
			return events.ArtworkVariantOverlay, events.ArtworkVariantOriginal, true
		}
		return "", events.ArtworkVariantOriginal, true
	case artSizeCompact:
		if overlaid(kind, t) {
			return events.ArtworkVariantOverlayCompact, events.ArtworkVariantCompact, true
		}
	}
	return "", "", false
}

// chooseArt picks the variant /art serves (artwork design §B.8, as
// amended by the stateless ui design's phase 5): by Info per request, the
// overlay first where one can exist and /art has not lately failed to read
// it, else the original. It keeps nothing: the choice is made again on every
// request, so it is never stale.
//
// size "" is that choice. artSizeCompact is the same choice between the
// compact overlay and the compact poster, and not found when the image has
// neither: never the regular poster, which its caller takes a 404 to mean.
// Any other size is not found.
func (s *Server) chooseArt(ctx context.Context, kind mediakind.Kind, uid, t, size string,
) (name string, info events.ObjectInfo, err error) {
	rendered, plain, ok := artVariants(kind, t, size)
	if !ok {
		return "", events.ObjectInfo{}, events.ErrObjectNotFound
	}
	if rendered != "" {
		renderedKey := events.ArtworkKeyOf(string(kind), uid, t, rendered)
		info, err := s.opts.Artwork.Info(ctx, renderedKey)
		if err == nil && !s.artUnreadable.has(info.Digest, s.now()) {
			return renderedKey, info, nil
		}
		if err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			return "", events.ObjectInfo{}, err
		}
	}
	plainKey := events.ArtworkKeyOf(string(kind), uid, t, plain)
	info, err = s.opts.Artwork.Info(ctx, plainKey)
	if err != nil {
		return "", events.ObjectInfo{}, err
	}
	return plainKey, info, nil
}

// compactArt is the pairing list's view of one poster (ui/plex/compact.go):
// the version of the compact twin of the poster p, read from p's own
// renditions -- the compact overlay when the poster Plex holds is the
// overlay, else the compact poster -- as the name of the stored image, the
// "<W>x<H>-<digest>.<ext>" its URL ends in. ok false when p has no such
// rendition. One message at a time and no index: with no public URL
// (Options.ArtworkPublicURL; the manager then puts no renditions in status)
// there are no renditions, and the list pairs nothing. It is narrower than
// what /art?size=compact answers, which falls back from a compact overlay to
// the compact poster: the list never pairs a poster that carries a badge
// with a twin that carries none.
func (s *Server) compactArt(p *pb.ItemPoster) (version string, ok bool) {
	var u string
	if p.GetOverlay() != nil {
		u = cards.Rendition(p.GetOverlay().GetRenditions(), events.ArtworkVariantOverlayCompact, cards.ArtWidthFull)
	} else {
		for _, a := range p.GetArtwork() {
			if a.GetType() == cards.ImagePoster {
				u = cards.Rendition(a.GetRenditions(), events.ArtworkVariantCompact, cards.ArtWidthFull)
				break
			}
		}
	}
	if u == "" {
		return "", false
	}
	version = u[strings.LastIndex(u, "/")+1:]
	return version, version != ""
}

// artContentTypeOf is the content type the store records for info.
func artContentTypeOf(info events.ObjectInfo) string {
	return info.Headers[events.HeaderContentType]
}

// artInfoTimeout bounds the Info reads of artContentType, which has no
// request context to inherit.
const artInfoTimeout = 2 * time.Second

// artContentType is the content type of the object /art serves for (kind,
// uid, t), the overlay first as [Server.chooseArt] takes it, by Info per
// call; "" when it cannot be read or neither exists. The Plex provider asks
// it only for an image whose status names no rendition (it hands the
// rendition's URL otherwise), to add nowebp to the /art URL of a WebP
// (plex.Options.ArtContentType).
func (s *Server) artContentType(kind mediakind.Kind, uid string, t string) string {
	if s.opts.Artwork == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), artInfoTimeout)
	defer cancel()
	_, info, err := s.chooseArt(ctx, kind, uid, t, "")
	if err != nil {
		return ""
	}
	return artContentTypeOf(info)
}
