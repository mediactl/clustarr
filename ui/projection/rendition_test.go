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

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

var renditions = []catalogv1.ArtworkRendition{
	{Variant: "original-w185", Width: 185, Height: 278, URL: "s3/o185"},
	{Variant: "original-w342", Width: 342, Height: 513, URL: "s3/o342"},
	{Variant: "original", Width: 500, Height: 750, URL: "s3/o500"},
	{Variant: "compact", Width: 500, Height: 750, URL: "s3/compact"},
}

// movieArt is a movie's artwork and overlay as the data service sends them
// (pkg/data/mapping).
func movieArt(art []catalogv1.ArtworkEntry, overlay *catalogv1.OverlayEntry) ([]*pb.Artwork, *pb.OverlayEntry) {
	m := &catalogv1.Movie{}
	m.Status.Artwork, m.Status.Overlay = art, overlay
	st := mapping.Movies.Message(m).GetState()
	return st.GetArtwork(), st.GetOverlay()
}

// TestARenditionIsTheNarrowestAtLeastAsWide: a page gets the stored size it
// draws, never a twin of another variant; the widest when none is wide
// enough; the stored image for the full size.
func TestARenditionIsTheNarrowestAtLeastAsWide(t *testing.T) {
	art, _ := movieArt([]catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypePoster, Digest: "d1", Renditions: renditions}}, nil)
	rs := art[0].GetRenditions()
	assert.Equal(t, "s3/o185", projection.Rendition(rs, "original", projection.ArtWidthRow))
	assert.Equal(t, "s3/o342", projection.Rendition(rs, "original", projection.ArtWidthCard))
	assert.Equal(t, "s3/o342", projection.Rendition(rs, "original", 200))
	assert.Equal(t, "s3/o500", projection.Rendition(rs, "original", 900), "the widest when none is as wide")
	assert.Equal(t, "s3/o500", projection.Rendition(rs, "original", projection.ArtWidthFull))
	assert.Equal(t, "s3/compact", projection.Rendition(rs, "compact", projection.ArtWidthFull))
	assert.Empty(t, projection.Rendition(rs, "overlay", projection.ArtWidthCard))
	assert.Empty(t, projection.Rendition(nil, "original", projection.ArtWidthCard))
}

// TestAPosterWithNoRenditionsIsServedByArt: status without URLs -- no
// public route, or written before them -- keeps the ui's /art.
func TestAPosterWithNoRenditionsIsServedByArt(t *testing.T) {
	const uid = "u1"
	entry := catalogv1.ArtworkEntry{Type: catalogv1.ImageTypePoster, Digest: "d1"}
	art, _ := movieArt([]catalogv1.ArtworkEntry{entry}, nil)
	assert.Equal(t, "/art/movie/u1/poster?v=d1", projection.PosterSrc(mediakind.Movie, uid, art, nil, projection.ArtWidthCard))
	entry.Renditions = renditions
	art, _ = movieArt([]catalogv1.ArtworkEntry{entry}, nil)
	assert.Equal(t, "s3/o342", projection.PosterSrc(mediakind.Movie, uid, art, nil, projection.ArtWidthCard))
	overlayEntry := &catalogv1.OverlayEntry{Digest: "d2", Renditions: []catalogv1.ArtworkRendition{
		{Variant: "overlay-w342", Width: 342, URL: "s3/v342"}, {Variant: "overlay", Width: 500, URL: "s3/v500"},
	}}
	_, overlay := movieArt(nil, overlayEntry)
	assert.Equal(t, "s3/v342", projection.PosterSrc(mediakind.Movie, uid, art, overlay, projection.ArtWidthCard), "the overlay first")
	overlayEntry.Renditions = nil
	_, overlay = movieArt(nil, overlayEntry)
	assert.Equal(t, "/art/movie/u1/poster?v=d2", projection.PosterSrc(mediakind.Movie, uid, art, overlay, projection.ArtWidthCard))
}
