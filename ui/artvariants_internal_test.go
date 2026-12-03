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
	"testing"

	"github.com/stretchr/testify/assert"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// Which stored variants each size of an image is served from, and which of
// them is the renderer's: /art falls back from a renderer's object it
// cannot read to the one beside it (the overlay to the original, the
// compact overlay to the compact poster), never across sizes.
func TestArtVariantsBySize(t *testing.T) {
	poster, fanart := cards.ImagePoster, cards.ImageFanart
	for _, tc := range []struct {
		kind            mediakind.Kind
		t               string
		size            string
		rendered, plain string
		ok              bool
	}{
		{mediakind.Movie, poster, "", events.ArtworkVariantOverlay, events.ArtworkVariantOriginal, true},
		{mediakind.Series, poster, "", events.ArtworkVariantOverlay, events.ArtworkVariantOriginal, true},
		{mediakind.Movie, fanart, "", "", events.ArtworkVariantOriginal, true},
		{mediakind.Episode, poster, "", "", events.ArtworkVariantOriginal, true},
		{mediakind.Movie, poster, artSizeCompact, events.ArtworkVariantOverlayCompact, events.ArtworkVariantCompact, true},
		{mediakind.Series, poster, artSizeCompact, events.ArtworkVariantOverlayCompact, events.ArtworkVariantCompact, true},
		{mediakind.Movie, fanart, artSizeCompact, "", "", false},
		{mediakind.Episode, poster, artSizeCompact, "", "", false},
		{mediakind.Movie, poster, "large", "", "", false},
	} {
		rendered, plain, ok := artVariants(tc.kind, tc.t, tc.size)
		assert.Equal(t, tc.ok, ok, "%s %s %q", tc.kind, tc.t, tc.size)
		assert.Equal(t, tc.rendered, rendered, "%s %s %q", tc.kind, tc.t, tc.size)
		assert.Equal(t, tc.plain, plain, "%s %s %q", tc.kind, tc.t, tc.size)
	}

	s := &Server{}
	key := func(variant string) string { return events.ArtworkKey(commonv1.MediaKindMovie, "u", "poster", variant) }
	assert.True(t, s.isOverlay(mediakind.Movie, "u", poster, "", key(events.ArtworkVariantOverlay)))
	assert.False(t, s.isOverlay(mediakind.Movie, "u", poster, "", key(events.ArtworkVariantOriginal)))
	assert.True(t, s.isOverlay(mediakind.Movie, "u", poster, artSizeCompact, key(events.ArtworkVariantOverlayCompact)))
	assert.False(t, s.isOverlay(mediakind.Movie, "u", poster, artSizeCompact, key(events.ArtworkVariantCompact)))
	assert.False(t, s.isOverlay(mediakind.Movie, "u", poster, artSizeCompact, key(events.ArtworkVariantOverlay)), "never across sizes")
	assert.False(t, s.isOverlay(mediakind.Movie, "u", poster, "large", key(events.ArtworkVariantOverlay)))
}

// The compact twin of a poster is read from the poster's own renditions, one
// message at a time: the compact overlay of an overlaid poster, the compact
// poster of one without, never the other, named by the stored image its URL
// ends in; no rendition (no public URL) pairs nothing.
func TestCompactArtReadsTheRenditionsOfOnePoster(t *testing.T) {
	r := func(variant, name string) *pb.ArtworkRendition {
		return &pb.ArtworkRendition{Variant: variant, Url: "https://s3.example/clustarr-artwork/movie/u/poster/" + variant + "/" + name}
	}
	poster := func(overlay *pb.OverlayEntry, rs ...*pb.ArtworkRendition) *pb.ItemPoster {
		return &pb.ItemPoster{Uid: "u", Artwork: []*pb.Artwork{
			{Type: cards.ImageFanart, Renditions: []*pb.ArtworkRendition{r(events.ArtworkVariantCompact, "fanart.jpg")}},
			{Type: cards.ImagePoster, Renditions: rs},
		}, Overlay: overlay}
	}
	s := &Server{}

	v, ok := s.compactArt(poster(nil, r(events.ArtworkVariantOriginal, "1x1-o.jpg"), r(events.ArtworkVariantCompact, "300x450-c.jpg")))
	assert.True(t, ok)
	assert.Equal(t, "300x450-c.jpg", v)

	overlay := &pb.OverlayEntry{Renditions: []*pb.ArtworkRendition{r(events.ArtworkVariantOverlay, "1x1-ov.jpg"), r(events.ArtworkVariantOverlayCompact, "300x450-oc.jpg")}}
	v, ok = s.compactArt(poster(overlay, r(events.ArtworkVariantCompact, "300x450-c.jpg")))
	assert.True(t, ok)
	assert.Equal(t, "300x450-oc.jpg", v, "an overlaid poster pairs with the compact overlay")

	_, ok = s.compactArt(poster(&pb.OverlayEntry{Renditions: overlay.Renditions[:1]}, r(events.ArtworkVariantCompact, "300x450-c.jpg")))
	assert.False(t, ok, "never a badged poster with a badgeless twin")
	_, ok = s.compactArt(poster(nil))
	assert.False(t, ok, "no public URL, no renditions, no pair")
}
