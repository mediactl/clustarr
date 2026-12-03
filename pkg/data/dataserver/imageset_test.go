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

package dataserver_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestAnImageSetIsTheItemsEntryMergedIntoWhatItKeeps
// (docs/superpowers/specs/2026-10-21-image-sets-design.md, ADR-0028): the
// set is read in the manager, its entry for the item's own provider id
// taken -- the only entry when it names another -- and merged into the
// overrides the item keeps: an image of a type the set has replaced, one
// of a type it leaves alone kept, a series' seasons' and episodes' alike.
// A kind with no Plex provider, a set naming several items none of which
// is this one, a set with nothing for it and a set that is no set are
// refused, and nothing is written.
func TestAnImageSetIsTheItemsEntryMergedIntoWhatItKeeps(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	items := r.c.Items
	movie, series := pb.MediaKind_MEDIA_KIND_MOVIE, pb.MediaKind_MEDIA_KIND_SERIES
	r.add(library[0]) // heat, TMDB 949
	m := r.stored("heat")
	m.Spec.Artwork = []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://old/p"}, {Type: catalogv1.ImageTypeLogo, URL: "https://old/logo"},
	}
	require.NoError(t, r.api.Update(ctx, m))

	got, err := items.ApplyImageSet(ctx, &pb.ApplyImageSetRequest{Kind: movie, Id: "heat", Yaml: `
1:
  url_poster: https://other/p
949:
  url_poster: https://new/p
  url_background: https://new/b
`})
	require.NoError(t, err)
	assert.Equal(t, int32(2), got.GetImages())
	assert.Equal(t, []catalogv1.ArtworkOverride{
		{Type: catalogv1.ImageTypePoster, URL: "https://new/p"},
		{Type: catalogv1.ImageTypeFanart, URL: "https://new/b"},
		{Type: catalogv1.ImageTypeLogo, URL: "https://old/logo"},
	}, r.stored("heat").Spec.Artwork, "the item's own entry, its logo kept")

	r.addShow(show{name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true})
	sr := r.show("the-wire")
	two := int32(2)
	sr.Spec.SeasonArtwork = []catalogv1.SeasonArtworkOverride{
		{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://old/s1"},
		{Season: 1, Episode: &two, Type: catalogv1.ImageTypeScreenshot, URL: "https://old/e2"},
	}
	require.NoError(t, r.api.Update(ctx, sr))
	got, err = items.ApplyImageSet(ctx, &pb.ApplyImageSetRequest{Kind: series, Id: "the-wire", Yaml: `
5:
  seasons:
    1:
      url_poster: https://new/s1
`})
	require.NoError(t, err)
	assert.Equal(t, int32(1), got.GetSeasonImages())
	assert.Equal(t, []catalogv1.SeasonArtworkOverride{
		{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://new/s1"},
		{Season: 1, Episode: &two, Type: catalogv1.ImageTypeScreenshot, URL: "https://old/e2"},
	}, r.show("the-wire").Spec.SeasonArtwork, "a season set alone is taken, the episode it leaves kept")

	before := r.stored("heat").Spec.Artwork
	for name, req := range map[string]*pb.ApplyImageSetRequest{
		"an album has no Plex provider": {Kind: pb.MediaKind_MEDIA_KIND_ALBUM, Id: "heat", Yaml: "949:\n  url_poster: https://x/p\n"},
		"none of its entries is this":   {Kind: movie, Id: "heat", Yaml: "1:\n  url_poster: https://x/p\n2:\n  url_poster: https://y/p\n"},
		"nothing for a movie":           {Kind: movie, Id: "heat", Yaml: "949:\n  seasons:\n    1:\n      url_poster: https://x/s\n"},
		"no set":                        {Kind: movie, Id: "heat", Yaml: "- nope"},
		"no item named":                 {Kind: movie, Yaml: "949:\n  url_poster: https://x/p\n"},
	} {
		_, err := items.ApplyImageSet(ctx, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	assert.Equal(t, before, r.stored("heat").Spec.Artwork, "refused, so nothing is written")
	_, err = items.ApplyImageSet(ctx, &pb.ApplyImageSetRequest{Kind: movie, Id: "gone", Yaml: "949:\n  url_poster: https://x/p\n"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}
