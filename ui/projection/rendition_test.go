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

package projection_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/ui/projection"
)

var renditions = []catalogv1.ArtworkRendition{
	{Variant: "original-w185", Width: 185, Height: 278, URL: "s3/o185"},
	{Variant: "original-w342", Width: 342, Height: 513, URL: "s3/o342"},
	{Variant: "original", Width: 500, Height: 750, URL: "s3/o500"},
	{Variant: "compact", Width: 500, Height: 750, URL: "s3/compact"},
}

// TestARenditionIsTheNarrowestAtLeastAsWide: a page gets the stored size it
// draws, never a twin of another variant; the widest when none is wide
// enough; the stored image for the full size.
func TestARenditionIsTheNarrowestAtLeastAsWide(t *testing.T) {
	assert.Equal(t, "s3/o185", projection.Rendition(renditions, "original", projection.ArtWidthRow))
	assert.Equal(t, "s3/o342", projection.Rendition(renditions, "original", projection.ArtWidthCard))
	assert.Equal(t, "s3/o342", projection.Rendition(renditions, "original", 200))
	assert.Equal(t, "s3/o500", projection.Rendition(renditions, "original", 900), "the widest when none is as wide")
	assert.Equal(t, "s3/o500", projection.Rendition(renditions, "original", projection.ArtWidthFull))
	assert.Equal(t, "s3/compact", projection.Rendition(renditions, "compact", projection.ArtWidthFull))
	assert.Empty(t, projection.Rendition(renditions, "overlay", projection.ArtWidthCard))
	assert.Empty(t, projection.Rendition(nil, "original", projection.ArtWidthCard))
}

// TestAPosterWithNoRenditionsIsServedByArt: status without URLs -- no
// public route, or written before them -- keeps the ui's /art.
func TestAPosterWithNoRenditionsIsServedByArt(t *testing.T) {
	uid := types.UID("u1")
	art := []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypePoster, Digest: "d1"}}
	assert.Equal(t, "/art/movie/u1/poster?v=d1", projection.PosterSrc(commonv1.MediaKindMovie, uid, art, nil, projection.ArtWidthCard))
	art[0].Renditions = renditions
	assert.Equal(t, "s3/o342", projection.PosterSrc(commonv1.MediaKindMovie, uid, art, nil, projection.ArtWidthCard))
	overlay := &catalogv1.OverlayEntry{Digest: "d2", Renditions: []catalogv1.ArtworkRendition{
		{Variant: "overlay-w342", Width: 342, URL: "s3/v342"}, {Variant: "overlay", Width: 500, URL: "s3/v500"},
	}}
	assert.Equal(t, "s3/v342", projection.PosterSrc(commonv1.MediaKindMovie, uid, art, overlay, projection.ArtWidthCard), "the overlay first")
	overlay.Renditions = nil
	assert.Equal(t, "/art/movie/u1/poster?v=d2", projection.PosterSrc(commonv1.MediaKindMovie, uid, art, overlay, projection.ArtWidthCard))
}
