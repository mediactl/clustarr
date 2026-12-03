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

// Package sizes stores an artwork image at every size (ADR-0029 as amended
// 2026-12-02): converted when Plex cannot decode it, named for its size and
// digest, and scaled to its type's responsive widths
// (artwork.RenditionWidths). Its writers -- the metadata gateway, the
// renderer, the cut-over's copy -- link it; the manager, which links no
// image code, does not.
package sizes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/gif" // a provider's GIF decodes
	"image/jpeg"
	"image/png"
	"maps"
	"strconv"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // a provider's WebP decodes, and is stored converted

	"k8s.io/apimachinery/pkg/types"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/pkg/events"
)

// RenditionJPEGQuality is the quality a width rendition, and a converted
// opaque WebP, is encoded at.
const RenditionJPEGQuality = 82

// Image is one image as an artwork writer stores it.
type Image struct {
	Body          []byte
	ContentType   string
	Width, Height int
	// Digest is the hex SHA-256 of Body.
	Digest string
}

// Storable is body, of contentType, as it is stored: a WebP decoded and
// encoded again as a JPEG, or a PNG when it has transparency (Plex decodes
// no WebP: its UltraBlur failed on 704 of talos's backgrounds, 2026-11-03,
// and the ui converted each on every request); any other image as it is.
// Its size is read from it.
func Storable(body []byte, contentType string) (Image, error) {
	if contentType == "image/webp" {
		img, _, err := image.Decode(bytes.NewReader(body))
		if err != nil {
			return Image{}, fmt.Errorf("artwork: decode a WebP to store it: %w", err)
		}
		return encode(img)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return Image{}, fmt.Errorf("artwork: read an image's size: %w", err)
	}
	return Image{Body: body, ContentType: contentType, Width: cfg.Width, Height: cfg.Height, Digest: digestOf(body)}, nil
}

// encode is img as a JPEG at RenditionJPEGQuality, or a PNG when it has
// transparency.
func encode(img image.Image) (Image, error) {
	var buf bytes.Buffer
	contentType := "image/jpeg"
	if o, ok := img.(interface{ Opaque() bool }); ok && !o.Opaque() {
		contentType = "image/png"
		if err := png.Encode(&buf, img); err != nil {
			return Image{}, fmt.Errorf("artwork: encode a PNG: %w", err)
		}
	} else if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: RenditionJPEGQuality}); err != nil {
		return Image{}, fmt.Errorf("artwork: encode a JPEG: %w", err)
	}
	b := img.Bounds()
	return Image{Body: buf.Bytes(), ContentType: contentType, Width: b.Dx(), Height: b.Dy(), Digest: digestOf(buf.Bytes())}, nil
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Scaled is img scaled down to width pixels wide, its aspect ratio kept
// (Catmull-Rom, as the renderer scales), encoded as encode does. false when
// img is not wider than width: no width is stored larger than its image.
func Scaled(img Image, width int) (Image, bool, error) {
	if img.Width <= width {
		return Image{}, false, nil
	}
	src, _, err := image.Decode(bytes.NewReader(img.Body))
	if err != nil {
		return Image{}, false, fmt.Errorf("artwork: decode an image to scale it: %w", err)
	}
	b := src.Bounds()
	h := max((b.Dy()*width+b.Dx()/2)/b.Dx(), 1)
	dst := image.NewNRGBA(image.Rect(0, 0, width, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	out, err := encode(dst)
	return out, err == nil, err
}

// BlobName is img's blob name under its object's path:
// "<width>x<height>-<first 16 of its digest>.<ext>".
func BlobName(img Image) string {
	return strconv.Itoa(img.Width) + "x" + strconv.Itoa(img.Height) + "-" + img.Digest[:16] + "." + extension(img.ContentType)
}

func extension(contentType string) string {
	switch contentType {
	case "image/jpeg":
		return "jpg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	}
	return "img"
}

// sized is meta as it describes img: its Content-Type and its size, the
// rest as given.
func sized(meta events.ObjectMeta, img Image) events.ObjectMeta {
	out := events.ObjectMeta{Headers: maps.Clone(meta.Headers), Metadata: maps.Clone(meta.Metadata), BlobName: BlobName(img)}
	if out.Headers == nil {
		out.Headers = map[string]string{}
	}
	if out.Metadata == nil {
		out.Metadata = map[string]string{}
	}
	out.Headers[events.HeaderContentType] = img.ContentType
	out.Metadata[events.ArtworkMetaKeyWidth] = strconv.Itoa(img.Width)
	out.Metadata[events.ArtworkMetaKeyHeight] = strconv.Itoa(img.Height)
	return out
}

// Write stores img as the item's variant of type t under meta -- its
// complete metadata, which Write gives img's Content-Type and size -- and,
// for an original or an overlay, each of its RenditionWidths narrower than
// it, scaled from it and recording its digest; a width it is not wider
// than is deleted, so no width is left from an earlier image. It returns
// the stored image's info. A width that cannot be written fails the write
// (the image itself stands), so its writer's task runs again.
func Write(ctx context.Context, store events.ObjectStore, kind commonv1.MediaKind, uid types.UID,
	t catalogv1alpha1.ImageType, variant string, img Image, meta events.ObjectMeta,
) (events.ObjectInfo, error) {
	key := events.ArtworkKey(kind, uid, string(t), variant)
	info, err := store.Put(ctx, key, bytes.NewReader(img.Body), sized(meta, img))
	if err != nil {
		return events.ObjectInfo{}, fmt.Errorf("artwork: put %s: %w", key, err)
	}
	if variant != events.ArtworkVariantOriginal && variant != events.ArtworkVariantOverlay {
		return info, nil
	}
	var errs []error
	for _, w := range artwork.RenditionWidths(t) {
		wv := events.ArtworkWidthVariant(variant, w)
		wkey := events.ArtworkKey(kind, uid, string(t), wv)
		scaled, ok, err := Scaled(img, w)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			if err := store.Delete(ctx, wkey); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
				errs = append(errs, fmt.Errorf("artwork: delete %s: %w", wkey, err))
			}
			continue
		}
		wmeta := sized(meta, scaled)
		wmeta.Metadata[events.ArtworkMetaKeyVariant] = wv
		wmeta.Metadata[events.ArtworkMetaKeyRenditionOf] = info.Digest
		if _, err := store.Put(ctx, wkey, bytes.NewReader(scaled.Body), wmeta); err != nil {
			errs = append(errs, fmt.Errorf("artwork: put %s: %w", wkey, err))
		}
	}
	return info, errors.Join(errs...)
}

// DropWidths deletes every width rendition of key, an ArtworkKey of type
// t: the image they were scaled from is gone.
func DropWidths(ctx context.Context, store events.ObjectStore, key string, t catalogv1alpha1.ImageType) error {
	var errs []error
	for _, wkey := range artwork.WidthKeys(key, t) {
		if err := store.Delete(ctx, wkey); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			errs = append(errs, fmt.Errorf("artwork: delete %s: %w", wkey, err))
		}
	}
	return errors.Join(errs...)
}
