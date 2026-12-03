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
	"bytes"
	"fmt"
	"image/jpeg"
	"image/png"
	"net/http"

	"golang.org/x/image/webp"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/events"
)

// webPContentType is what the artwork store records for a WebP object.
const webPContentType = "image/webp"

// artJPEGQuality is a converted WebP's JPEG quality: a lossy WebP is
// already an encode, so this one keeps what it has.
const artJPEGQuality = 92

// convertsWebP reports whether r asks for object e in a format other than
// the one it is stored in ([cards.ArtNoWebP] on a WebP).
func convertsWebP(r *http.Request, e events.ObjectInfo) bool {
	return artContentTypeOf(e) == webPContentType && r.URL.Query().Get(cards.ArtNoWebP) != ""
}

// artETag is the ETag of the bytes /art answers r with for e: the digest, or
// for a converted WebP the digest marked, since those bytes are not e's.
func artETag(r *http.Request, e events.ObjectInfo) string {
	if convertsWebP(r, e) {
		return `"` + e.Digest + `-` + cards.ArtNoWebP + `"`
	}
	return `"` + e.Digest + `"`
}

// decodableArt is the WebP b, whose digest is digest, as JPEG, or PNG when
// it has transparency (a logo). Converted per request and kept nowhere.
func decodableArt(digest string, b []byte) ([]byte, string, error) {
	img, err := webp.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, "", fmt.Errorf("ui: decode the WebP %s: %w", digest, err)
	}
	var out bytes.Buffer
	contentType := "image/jpeg"
	if o, ok := img.(interface{ Opaque() bool }); ok && !o.Opaque() {
		contentType = "image/png"
		err = png.Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: artJPEGQuality})
	}
	if err != nil {
		return nil, "", fmt.Errorf("ui: encode the WebP %s as %s: %w", digest, contentType, err)
	}
	return out.Bytes(), contentType, nil
}
