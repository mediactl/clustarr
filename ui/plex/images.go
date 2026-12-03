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

package plex

import (
	"net/http"
	"net/url"
	"strings"

	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/ui/projection"
)

// Image is one Image[] entry, on a Metadata object or the /images container
// (research §7). Alt is never set here -- "typically movie title", and
// every caller already carries the title in the same Metadata object or, for
// the /images route, could look it up; the research note names no
// requirement to duplicate it here, and nothing in spec §D.5 asks for it.
type Image struct {
	Type string `json:"type"`
	URL  string `json:"url"`
	Alt  string `json:"alt,omitempty"`
}

// Plex image types this provider ever populates (research §7's five values;
// backgroundSquare is recommended too, but nothing in the catalog's own
// ArtworkEntry types distinguishes a square crop from [catalogv1.ImageTypeFanart],
// so it is left out rather than duplicating background under a second name).
const (
	plexImageBackground  = "background"
	plexImageClearLogo   = "clearLogo"
	plexImageCoverPoster = "coverPoster"
	plexImageSnapshot    = "snapshot"
)

// artworkFor is what [buildImages] and thumb/art both read from: the
// catalog kind, its own UID (for [projection.ArtURL]) and its ArtworkEntry
// list, plus the poster overlay when the kind has one (Movie and Series
// only, spec §B.3) -- the same three inputs
// ui/projection/library.go's posterArt already reads, generalised to every
// image type this route needs, not only the poster. sourced is a match
// result's ([urls.sourced]).
type artworkFor struct {
	kind    commonv1.MediaKind
	uid     types.UID
	artwork []catalogv1.ArtworkEntry
	overlay *catalogv1.OverlayEntry
	sourced bool
	// contentType is Options.ArtContentType.
	contentType func(kind commonv1.MediaKind, uid types.UID, t catalogv1.ImageType) string
	// thumbAsPoster serves the thumb artwork as the poster when no poster
	// was fetched: an artist's (design §7.4), since fanart.tv's artistthumb
	// is stored as [catalogv1.ImageTypeThumb] and nothing fetches an artist
	// a poster of its own.
	thumbAsPoster bool
}

// entry finds t in af.artwork, reporting false when it was never fetched.
func (af artworkFor) entry(t catalogv1.ImageType) (catalogv1.ArtworkEntry, bool) {
	for _, a := range af.artwork {
		if a.Type == t {
			return a, true
		}
	}
	return catalogv1.ArtworkEntry{}, false
}

// url returns the URL PMS is given for image type t, false when nothing has
// been fetched for t yet. It is the [projection.ArtURL], preferring the
// rating-badge overlay for a poster (the same precedence
// ui/projection/library.go's posterArt already applies to the Library page's
// own poster): PMS downloads a refreshed item's images through its agent,
// which reaches the ui's cluster address.
//
// A match result's (af.sourced) is the artwork's own source URL instead,
// without the overlay, which exists only in the ui's store. PMS 1.43 (11029)
// makes a match result's thumb the item's, wrapped in images.plex.tv, which
// cannot reach the cluster, and the refresh that follows selects its own
// download only when that is a new file, never one the item already holds
// (2026-10-26: every season of 86 and A Model Family, whose poster is the
// show's, and 14 movies). An entry with no absolute http(s)
// source keeps its /art URL.
//
// An /art URL whose object is a WebP asks for it as JPEG or PNG
// ([projection.ArtNoWebP]), which also makes it a new URL, so PMS downloads
// it as a new file at the item's next refresh rather than keep the WebP it
// holds.
func (af artworkFor) url(externalURL string, t catalogv1.ImageType) (string, bool) {
	a, ok := af.entry(t)
	if !ok && t == catalogv1.ImageTypePoster && af.thumbAsPoster {
		if a, ok = af.entry(catalogv1.ImageTypeThumb); ok {
			t = catalogv1.ImageTypeThumb
		}
	}
	if af.sourced && ok && publicURL(a.SourceURL) {
		return a.SourceURL, true
	}
	// The stored image in the object store, at its full size, when status
	// names its URL (ADR-0029 as amended 2026-12-02); else /art. A stored
	// image is never a WebP, so it needs no ArtNoWebP.
	switch {
	case t == catalogv1.ImageTypePoster && af.overlay != nil && !af.sourced:
		if u := projection.Rendition(af.overlay.Renditions, events.ArtworkVariantOverlay, projection.ArtWidthFull); u != "" {
			return u, true
		}
	case ok:
		if u := projection.Rendition(a.Renditions, events.ArtworkVariantOriginal, projection.ArtWidthFull); u != "" {
			return u, true
		}
	}
	base := trimBase(externalURL)
	var u string
	switch {
	case t == catalogv1.ImageTypePoster && af.overlay != nil && !af.sourced:
		u = base + projection.ArtURL(af.kind, af.uid, t, af.overlay.Digest)
	case ok:
		u = base + projection.ArtURL(af.kind, af.uid, t, a.Digest)
	default:
		return "", false
	}
	if af.contentType != nil && af.contentType(af.kind, af.uid, t) == "image/webp" {
		u += "&" + projection.ArtNoWebP + "=1"
	}
	return u, true
}

// publicURL reports an absolute http or https URL.
func publicURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// buildImages builds a Metadata object's own Image[] (research §5.2):
// coverPoster from the poster artwork (overlay-first), background from
// fanart, clearLogo from logo. A type with nothing fetched yet is left out
// entirely (spec §D.5: "omitted, never blanked").
func buildImages(externalURL string, af artworkFor) []Image {
	var out []Image
	if u, ok := af.url(externalURL, catalogv1.ImageTypePoster); ok {
		out = append(out, Image{Type: plexImageCoverPoster, URL: u})
	}
	if u, ok := af.url(externalURL, catalogv1.ImageTypeFanart); ok {
		out = append(out, Image{Type: plexImageBackground, URL: u})
	}
	if u, ok := af.url(externalURL, catalogv1.ImageTypeLogo); ok {
		out = append(out, Image{Type: plexImageClearLogo, URL: u})
	}
	return out
}

// buildEpisodeImages is [buildImages]' episode counterpart: the episode's
// still (status.images, type screenshot) as Plex's snapshot, through the
// photo proxy since a still is a provider URL with no artwork object (spec
// 2026-09-30 §5.1).
func buildEpisodeImages(u urls, e *catalogv1.Episode) []Image {
	for _, img := range e.Status.Images {
		if img.Type != catalogv1.ImageTypeScreenshot {
			continue
		}
		if url := u.proxied(img.URL); url != "" {
			return []Image{{Type: plexImageSnapshot, URL: url, Alt: e.Status.Title}}
		}
	}
	return nil
}

// thumbAndArt is a Metadata object's own scalar thumb/art fields (research
// §5.1): the same URLs [buildImages]' coverPoster/background carry, spelled
// out separately because thumb/art and Image[] are two different fields on
// the wire (research §7's open question: which one PMS actually downloads is
// unverified, so this provider populates both).
func thumbAndArt(externalURL string, af artworkFor) (thumb, art string) {
	thumb, _ = af.url(externalURL, catalogv1.ImageTypePoster)
	art, _ = af.url(externalURL, catalogv1.ImageTypeFanart)
	return thumb, art
}

// handleImages answers GET {metadata key}/{ratingKey}/images: the artwork
// gallery (research §7). Unlike Metadata.Image[], which carries one of each
// type, "highly recommended", this route "lists all available assets" --
// but this provider fetches at most one of each type per item (catalog's
// metadata gateway keeps a single ArtworkEntry per type), so the gallery and
// Metadata.Image[] are the same list here.
func (h *handler) handleImages(root rootDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		idx, ok := h.index(w, r)
		if !ok {
			return
		}

		af, ok := resolveArtwork(root, idx, r.PathValue("ratingKey"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		af.contentType = h.opts.ArtContentType

		images := nonNilImages(buildImages(h.opts.ExternalURL, af))
		writeJSON(w, http.StatusOK, imageContainerResponse{MediaContainer: ImageContainer{
			Offset:     0,
			TotalSize:  len(images),
			Identifier: root.identifier,
			Size:       len(images),
			Image:      images,
		}})
	}
}

// resolveArtwork looks ratingKey up in idx and returns the [artworkFor] it
// resolves to: a season's own resolves to its show's artwork (spec §D.5,
// "show's"); an episode resolves to an empty artworkFor, since
// EpisodeStatus has no artwork field ([buildEpisodeImages]'s own doc
// comment); on a music root a track's is its album's and a part's its
// audiobook's (design §7.4). false means ratingKey names nothing this index
// knows, or something root does not serve ([rootDef.serves]).
func resolveArtwork(root rootDef, idx *projection.Index, ratingKey string) (artworkFor, bool) {
	k, ok := resolveKey(idx, ratingKey)
	if !ok {
		return artworkFor{}, false
	}
	if root.music {
		item, ok := resolveMusicItem(root, idx, k)
		if !ok {
			return artworkFor{}, false
		}
		return item.artwork(), true
	}
	if k.Track != "" || k.IsPart || k.Synthetic != "" {
		return artworkFor{}, false
	}
	if k.IsSeason {
		if !root.declares(typeSeason) {
			return artworkFor{}, false
		}
		s, ok := idx.SeriesByUID(k.UID)
		if !ok {
			return artworkFor{}, false
		}
		return artworkFor{kind: commonv1.MediaKindSeries, uid: s.UID, artwork: s.Status.Artwork, overlay: s.Status.Overlay}, true
	}

	obj, ok := idx.ByUID(k.UID)
	if !ok || !root.serves(obj) {
		return artworkFor{}, false
	}
	switch v := obj.(type) {
	case *catalogv1.Movie:
		return artworkFor{kind: commonv1.MediaKindMovie, uid: v.UID, artwork: v.Status.Artwork, overlay: v.Status.Overlay}, true
	case *catalogv1.Series:
		return artworkFor{kind: commonv1.MediaKindSeries, uid: v.UID, artwork: v.Status.Artwork, overlay: v.Status.Overlay}, true
	case *catalogv1.Episode:
		return artworkFor{kind: commonv1.MediaKindEpisode, uid: v.UID}, true
	default:
		return artworkFor{}, false
	}
}

// trimBase drops a trailing slash from externalURL, so
// "https://host/" + "/art/..." does not double up.
func trimBase(externalURL string) string {
	return strings.TrimSuffix(externalURL, "/")
}
