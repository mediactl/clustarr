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

package views

import (
	"strings"

	"github.com/mediactl/clustarr/pkg/mediakind"
)

// squareArt reports whether kind's main image is square: an artist's
// fanart.tv thumb, an album's cover and an audiobook's cover are 1:1, which
// a 2:3 poster frame crops at the sides (owner, 2026-11-16: "use square
// image containers" for the music library and albums). Every other kind's
// is a 2:3 poster, a book's cover and an author's photo included.
func squareArt(kind mediakind.Kind) bool {
	switch kind {
	case mediakind.Artist, mediakind.Album, mediakind.Audiobook:
		return true
	}
	return false
}

// artRatio is the CSS ratio kind's library card frames its image at.
func artRatio(kind mediakind.Kind) string {
	if squareArt(kind) {
		return "1/1"
	}
	return "2/3"
}

// artThumbClass sizes the header search's thumbnail of an item of kind:
// as tall as a poster's, as wide as it is tall for a square image.
func artThumbClass(kind mediakind.Kind) string {
	if squareArt(kind) {
		return "h-12 w-12 rounded-sm bg-muted"
	}
	return "h-12 w-8 rounded-sm bg-muted"
}

// artSlotKind is the kind an image key names ("movie/<uid>/poster" is a
// movie's: cards.ArtKeyOf), the data-art-slot of the slot its image lands
// in, which picks the glyph the slot's stand-in draws (style guide §7.5;
// input.css, "Artwork placeholders"). A key naming no kind gives "", the
// tile alone.
func artSlotKind(artKey string) string {
	kind, _, ok := strings.Cut(artKey, "/")
	if !ok {
		return ""
	}
	return kind
}
