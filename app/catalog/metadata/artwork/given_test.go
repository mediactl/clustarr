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

package artwork_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	catalogartwork "github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/metadata/artwork"
	"github.com/mediactl/clustarr/pkg/events"
)

// A poster and a logo a person uploaded are read from the store and drawn
// into one, with no detector at all: a given poster is not read for text.
// An upload that is gone is the source's failure, never the store's.
func TestAGivenPosterIsDrawnFromUploads(t *testing.T) {
	fx := newFixture(t)
	upload := func(body []byte) string {
		digest := digestOf(body)
		key := events.ArtworkKeyOf(string(fx.ref.Kind), string(fx.ref.UID), digest, events.ArtworkVariantUpload)
		_, err := fx.store.Put(fx.ctx, key, bytes.NewReader(body), events.ObjectMeta{Headers: map[string]string{events.HeaderContentType: "image/png"}})
		require.NoError(t, err)
		return events.ArtworkUploadURL(string(fx.ref.Kind), string(fx.ref.UID), digest)
	}
	src := catalogartwork.Source{
		URL: upload(encodePNG(t, flat(1000, 1500, grey))), Logo: upload(encodePNG(t, wordmark(1600, 400, 100, red))),
		Kind: catalogv1alpha1.ArtworkSourceCustom, Given: true,
	}
	require.Nil(t, fx.f.Text)
	require.NoError(t, fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypePoster, src))
	img, info := fx.decoded(t)
	left := (500 - 500*artwork.CompactTitle.MaxWidthPct/100) / 2
	bottom := 750 - 750*artwork.CompactTitle.BottomPct/100
	assert.True(t, isRedAt(img, 250, bottom-15), "the logo is drawn at the foot")
	assert.False(t, isRedAt(img, left+8, bottom-15), "in the regular size")
	assert.Equal(t, string(catalogv1alpha1.ArtworkSourceCustom), info.Headers[artwork.HeaderSource])
	assert.Equal(t, src.TitleMark(), info.Metadata[events.ArtworkMetaKeyTitle])
	_, _, ok := fx.compact(t)
	assert.True(t, ok, "and the compact twin")

	src.Logo = events.ArtworkUploadURL(string(fx.ref.Kind), string(fx.ref.UID), digestOf([]byte("gone")))
	err := fx.f.FetchOne(fx.ctx, fx.ref, catalogv1alpha1.ImageTypePoster, src)
	require.ErrorContains(t, err, "the uploaded image is gone")
	assert.NotErrorIs(t, err, artwork.ErrStore)
}
