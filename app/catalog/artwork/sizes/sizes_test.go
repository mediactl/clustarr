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

package sizes_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/image/webp"
	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/catalog/artwork/sizes"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/objindex"
)

func jpegOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 0x80
	}
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

func artStore(t *testing.T) events.ObjectStore {
	t.Helper()
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	return bus.ObjectStore(events.BucketArtwork)
}

func syncedIndex(t *testing.T, store events.ObjectStore) *objindex.Index {
	t.Helper()
	idx := objindex.New(store)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = idx.Run(ctx) }()
	require.Eventually(t, idx.Synced, 5*time.Second, 10*time.Millisecond)
	return idx
}

const uid = types.UID("0b5e-1f")

func meta() events.ObjectMeta {
	return artwork.ObjectMeta(artwork.ObjectRef{Kind: commonv1.MediaKindMovie, UID: uid, Namespace: "ns", Name: "m"},
		catalogv1alpha1.ImageTypePoster, events.ArtworkVariantOriginal, artwork.Facts{
			ContentType: "image/jpeg", Source: string(catalogv1alpha1.ArtworkSourceProvider),
			SourceURL: "https://img.example/p.jpg", UpdatedAt: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		})
}

// TestAnOriginalIsStoredAtEverySizeEachNamedForIt: a 500x750 poster is
// stored as itself and at 185 and 342 wide, each blob
// "<w>x<h>-<digest>.jpg" under its object's path and each width recording
// the digest it was scaled from; status lists all three with their URLs,
// narrowest first.
func TestAnOriginalIsStoredAtEverySizeEachNamedForIt(t *testing.T) {
	store := artStore(t)
	img, err := sizes.Storable(jpegOf(t, 500, 750), "image/jpeg")
	require.NoError(t, err)
	info, err := sizes.Write(t.Context(), store, commonv1.MediaKindMovie, uid, catalogv1alpha1.ImageTypePoster,
		events.ArtworkVariantOriginal, img, meta())
	require.NoError(t, err)
	assert.Equal(t, "movie/0b5e-1f/poster/original/500x750-"+img.Digest[:16]+".jpg", info.Blob)

	for _, c := range []struct {
		variant string
		w, h    string
	}{{"original-w185", "185", "278"}, {"original-w342", "342", "513"}} {
		wi, err := store.Info(t.Context(), events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", c.variant))
		require.NoError(t, err, c.variant)
		assert.Equal(t, c.w, wi.Metadata[events.ArtworkMetaKeyWidth])
		assert.Equal(t, c.h, wi.Metadata[events.ArtworkMetaKeyHeight])
		assert.Equal(t, img.Digest, wi.Metadata[events.ArtworkMetaKeyRenditionOf])
		assert.Equal(t, c.variant, wi.Metadata[events.ArtworkMetaKeyVariant])
		assert.True(t, strings.HasPrefix(wi.Blob, "movie/0b5e-1f/poster/"+c.variant+"/"+c.w+"x"+c.h+"-"), wi.Blob)
	}

	idx := syncedIndex(t, store)
	entries := artwork.EntriesFromIndex(idx, commonv1.MediaKindMovie, uid, "https://art.example/")
	require.Len(t, entries, 1)
	var got []string
	for _, r := range entries[0].Renditions {
		got = append(got, r.Variant+" "+r.URL)
	}
	assert.Equal(t, []string{
		"original-w185 https://art.example/clustarr-artwork/movie/0b5e-1f/poster/original-w185/185x278-" + blobDigest(t, store, "original-w185") + ".jpg",
		"original-w342 https://art.example/clustarr-artwork/movie/0b5e-1f/poster/original-w342/342x513-" + blobDigest(t, store, "original-w342") + ".jpg",
		"original https://art.example/clustarr-artwork/movie/0b5e-1f/poster/original/500x750-" + img.Digest[:16] + ".jpg",
	}, got)
	assert.Empty(t, artwork.EntriesFromIndex(idx, commonv1.MediaKindMovie, uid, "")[0].Renditions,
		"no public route, no URLs: readers ask /art")
}

func blobDigest(t *testing.T, store events.ObjectStore, variant string) string {
	t.Helper()
	info, err := store.Info(t.Context(), events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", variant))
	require.NoError(t, err)
	return info.Digest[:16]
}

// TestASmallerImageLeavesNoWidthOfTheOldOne: a width the new image is not
// wider than is deleted, and a width left by an earlier image is not
// listed.
func TestASmallerImageLeavesNoWidthOfTheOldOne(t *testing.T) {
	store := artStore(t)
	ctx := t.Context()
	big, err := sizes.Storable(jpegOf(t, 500, 750), "image/jpeg")
	require.NoError(t, err)
	_, err = sizes.Write(ctx, store, commonv1.MediaKindMovie, uid, catalogv1alpha1.ImageTypePoster, events.ArtworkVariantOriginal, big, meta())
	require.NoError(t, err)
	small, err := sizes.Storable(jpegOf(t, 300, 450), "image/jpeg")
	require.NoError(t, err)
	_, err = sizes.Write(ctx, store, commonv1.MediaKindMovie, uid, catalogv1alpha1.ImageTypePoster, events.ArtworkVariantOriginal, small, meta())
	require.NoError(t, err)
	_, err = store.Info(ctx, events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", "original-w342"))
	require.ErrorIs(t, err, events.ErrObjectNotFound, "no 342 of a 300-wide image")
	w185, err := store.Info(ctx, events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", "original-w185"))
	require.NoError(t, err)
	assert.Equal(t, small.Digest, w185.Metadata[events.ArtworkMetaKeyRenditionOf])

	// A width an earlier image left (its write failed) is passed over.
	stale := meta()
	stale.Metadata[events.ArtworkMetaKeyRenditionOf] = big.Digest
	_, err = store.Put(ctx, events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", "original-w342"), bytes.NewReader(jpegOf(t, 342, 513)), stale)
	require.NoError(t, err)
	idx := syncedIndex(t, store)
	var variants []string
	for _, r := range artwork.EntriesFromIndex(idx, commonv1.MediaKindMovie, uid, "https://art.example")[0].Renditions {
		variants = append(variants, r.Variant)
	}
	assert.Equal(t, []string{"original-w185", "original"}, variants)

	require.NoError(t, sizes.DropWidths(ctx, store, events.ArtworkKey(commonv1.MediaKindMovie, uid, "poster", "original"), catalogv1alpha1.ImageTypePoster))
	list, err := store.List(ctx, "movie/0b5e-1f/")
	require.NoError(t, err)
	require.Len(t, list, 1, "only the original is left")
}

// TestAWebPIsStoredAsJPEGOrPNG: Plex decodes no WebP.
func TestAWebPIsStoredAsJPEGOrPNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 8, 4))
	for i := range src.Pix {
		src.Pix[i] = 0xff
	}
	src.Set(0, 0, color.NRGBA{A: 0x10})
	var pngBuf bytes.Buffer
	require.NoError(t, png.Encode(&pngBuf, src))
	// No WebP encoder in Go: a lossless fixture from the tree.
	body := mustRead(t, "../../../../test/data/artwork/poster-4x6.webp")
	_, err := webp.DecodeConfig(bytes.NewReader(body))
	require.NoError(t, err)
	img, err := sizes.Storable(body, "image/webp")
	require.NoError(t, err)
	assert.Contains(t, []string{"image/jpeg", "image/png"}, img.ContentType)
	assert.Equal(t, 4, img.Width)
	assert.Equal(t, 6, img.Height)
	assert.Regexp(t, `^4x6-[0-9a-f]{16}\.(jpg|png)$`, sizes.BlobName(img))

	same, err := sizes.Storable(pngBuf.Bytes(), "image/png")
	require.NoError(t, err)
	assert.Equal(t, pngBuf.Bytes(), same.Body, "anything else is stored as it is")
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return b
}
