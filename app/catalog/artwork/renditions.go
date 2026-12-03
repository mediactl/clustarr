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
	"strings"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
)

// Every size of an image is an object of its own, its blob named for its
// size (ADR-0029 as amended 2026-12-02, owner: "All media artwork for all
// sizes should be stored in s3 with the image size in the name"): the
// stored image (an original fitted to its type's Box, an overlay, a compact
// twin) and, for an original or an overlay, its responsive widths, each
// scaled down from it. Every blob is "<width>x<height>-<digest>.<ext>"
// under its object's path, so its URL changes exactly when its bytes do.

// renditionWidths are the widths an original or an overlay of each type is
// also stored at, below the width it is stored at (owner, 2026-12-02: "Add
// responsive widths"): a page loads the width it draws. A type absent is
// stored at its one size.
var renditionWidths = map[catalogv1alpha1.ImageType][]int{
	catalogv1alpha1.ImageTypePoster:     {185, 342},
	catalogv1alpha1.ImageTypeFanart:     {780},
	catalogv1alpha1.ImageTypeThumb:      {780},
	catalogv1alpha1.ImageTypeScreenshot: {780},
}

// RenditionWidths are the widths an original or an overlay of type t is
// also stored at, narrowest first; none for a type stored at one size.
func RenditionWidths(t catalogv1alpha1.ImageType) []int { return renditionWidths[t] }

// WidthKeys are the keys of the width renditions of key, an ArtworkKey of
// type t: its variant, its last segment, with each width appended.
func WidthKeys(key string, t catalogv1alpha1.ImageType) []string {
	i := strings.LastIndex(key, "/")
	out := make([]string, 0, len(RenditionWidths(t)))
	for _, w := range RenditionWidths(t) {
		out = append(out, key[:i+1]+events.ArtworkWidthVariant(key[i+1:], w))
	}
	return out
}
