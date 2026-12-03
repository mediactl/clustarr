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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// CompactPostersPath is the pairing list's path under the ui: outside /art,
// which serves images alone, and beside the provider roots, whose index it
// is built from.
const CompactPostersPath = "/plex/compact-posters"

// compactPair is one poster with a compact twin (the compact-posters
// design, 2026-11-27 §5.3).
type compactPair struct {
	// URL is the poster URL the provider hands Plex for the item, exactly
	// as handed: Plex names the poster it stores by this URL's SHA-1, which
	// is all a row of Plex's keeps of it.
	URL string `json:"url"`
	// Compact is the twin's path under the ui's own address, its digest in
	// ?v so the answer may be kept for good.
	Compact string `json:"compact"`
}

// handleCompactPosters answers the pairing list: for every movie and series
// that has a compact rendition (Options.Compact), the regular poster's URL
// and the twin's path, in the data service's order (by uid). The proxy in the Plex pod reads it about once a
// minute to answer a small poster request with the twin; it sends the ETag
// back, and an unchanged list is a 304.
//
// The URL is built by the code that builds an item's coverPoster
// (artworkFor.url), so the two cannot drift: a poster whose URL is not what
// Plex was handed would simply never pair. The list carries no title and
// no name, and the service's order is fixed, so the same library is the
// same bytes.
func (h *handler) handleCompactPosters(w http.ResponseWriter, r *http.Request) {
	// The body is written as the posters are read, a page at a time, in the
	// service's order (by uid): the list is the response, never a
	// collection held to be sorted. The proxy that reads it keeps a map by
	// URL, so no order is part of what it is told.
	body := []byte(`{"posters":[`)
	if h.opts.Compact != nil && h.opts.ExternalURL != "" {
		idx, ok := h.index(w, r)
		if !ok {
			return
		}
		first := true
		add := func(af artworkFor) {
			// Like with like: the overlay Plex holds pairs with the
			// compact overlay alone. Its compact poster would show a
			// small poster without the rating badge the large one has.
			digest, ok := h.opts.Compact(af.kind, af.uid, af.overlay != nil)
			if !ok {
				return
			}
			u, ok := af.url(h.opts.ExternalURL, cards.ImagePoster)
			if !ok {
				return
			}
			pair, err := json.Marshal(compactPair{
				URL:     u,
				Compact: "/art/" + string(af.kind) + "/" + af.uid + "/" + cards.ImagePoster + "?size=compact&v=" + digest,
			})
			if err != nil {
				fail(err)
			}
			if !first {
				body = append(body, ',')
			}
			first = false
			body = append(body, pair...)
		}
		idx.EachPoster(func(p *pb.ItemPoster) {
			switch p.GetKind() {
			case pb.MediaKind_MEDIA_KIND_MOVIE:
				add(artworkFor{kind: mediakind.Movie, uid: p.GetUid(), artwork: p.GetArtwork(), overlay: p.GetOverlay(), contentType: h.opts.ArtContentType})
			case pb.MediaKind_MEDIA_KIND_SERIES:
				add(artworkFor{kind: mediakind.Series, uid: p.GetUid(), artwork: p.GetArtwork(), overlay: p.GetOverlay(), contentType: h.opts.ArtContentType})
			}
		})
	}
	body = append(body, "]}"...)
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
