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
package dataserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

const (
	// MaxArtworkUpload is the largest image UploadArtwork takes: under
	// MaxMessageBytes, with room for the request around it.
	MaxArtworkUpload = 12 << 20
	// uploadGrace is how old an uploaded image no override names must be
	// before a change of the item's images removes it: an upload comes
	// before the change that names it.
	uploadGrace = time.Hour
)

// Artwork is where uploaded images are kept: the artwork object store, of
// which the data service writes the one variant events.ArtworkVariantUpload.
// The bus is connected after the service is registered, so the caller fills
// it before the manager starts.
type Artwork struct {
	Store events.ObjectStore
}

// itemArtwork is what a movie or a series holds of a person's images.
type itemArtwork struct {
	kind    commonv1.MediaKind
	stored  client.Object
	artwork []catalogv1.ArtworkOverride
	seasons []catalogv1.SeasonArtworkOverride
	// provider is the item's own provider id: TMDB's of a movie, TheTVDB's
	// of a series.
	provider int64
}

// readArtwork reads the images a person chose for the movie or series id.
func (s itemService) readArtwork(ctx context.Context, kind pb.MediaKind, id string) (itemArtwork, error) {
	gvk, err := mapping.Item(kind)
	if err != nil {
		return itemArtwork{}, err
	}
	if kind == pb.MediaKind_MEDIA_KIND_SERIES {
		var m catalogv1.Series
		if err := s.read(ctx, gvk, id, &m); err != nil {
			return itemArtwork{}, err
		}
		return itemArtwork{kind: commonv1.MediaKindSeries, stored: &m, artwork: m.Spec.Artwork, seasons: m.Spec.SeasonArtwork, provider: m.Spec.TvdbID}, nil
	}
	var m catalogv1.Movie
	if err := s.read(ctx, gvk, id, &m); err != nil {
		return itemArtwork{}, err
	}
	return itemArtwork{kind: commonv1.MediaKindMovie, stored: &m, artwork: m.Spec.Artwork, provider: m.Spec.TmdbID}, nil
}

// writeArtwork stores it's images, held to the item as it was read, and
// removes the uploads they no longer name.
func (s itemService) writeArtwork(ctx context.Context, kind pb.MediaKind, id string, it itemArtwork) error {
	gvk, err := mapping.Item(kind)
	if err != nil {
		return err
	}
	seasons := it.seasons
	if it.kind != commonv1.MediaKindSeries {
		seasons = nil
	} else if seasons == nil {
		seasons = []catalogv1.SeasonArtworkOverride{}
	}
	artwork := it.artwork
	if artwork == nil {
		artwork = []catalogv1.ArtworkOverride{}
	}
	patch, err := mapping.ArtworkPatch(artwork, seasons, it.stored.GetResourceVersion())
	if err != nil {
		return err
	}
	if err := s.patch(ctx, gvk, id, patch, it.stored); err != nil {
		return err
	}
	s.pruneUploads(ctx, it)
	return nil
}

// pruneUploads removes the item's uploaded images its overrides no longer
// name, once older than uploadGrace. Its failure is logged and no more: the
// next change tries again, and the item's removal takes them all.
func (s itemService) pruneUploads(ctx context.Context, it itemArtwork) {
	if s.artwork == nil || s.artwork.Store == nil {
		return
	}
	named := map[string]bool{}
	for _, o := range it.artwork {
		if key, ok := events.ParseArtworkUpload(o.URL); ok {
			named[key] = true
		}
	}
	for _, o := range it.seasons {
		if key, ok := events.ParseArtworkUpload(o.URL); ok {
			named[key] = true
		}
	}
	log := logging.FromContext(ctx)
	objects, err := s.artwork.Store.List(ctx, string(it.kind)+"/"+string(it.stored.GetUID())+"/")
	if err != nil {
		log.Warn("list an item's uploaded images", "kind", it.kind, "item", it.stored.GetName(), "err", err)
		return
	}
	for _, o := range objects {
		if !strings.HasSuffix(o.Name, "/"+events.ArtworkVariantUpload) || named[o.Name] || s.now().Sub(o.ModTime) < uploadGrace {
			continue
		}
		if err := s.artwork.Store.Delete(ctx, o.Name); err != nil && !errors.Is(err, events.ErrObjectNotFound) {
			log.Warn("remove an uploaded image no longer used", "object", o.Name, "err", err)
		}
	}
}

// takesArtwork refuses a kind whose images a person does not choose here:
// all but a movie and a series.
func takesArtwork(kind pb.MediaKind, id string) error {
	if kind != pb.MediaKind_MEDIA_KIND_MOVIE && kind != pb.MediaKind_MEDIA_KIND_SERIES {
		return status.Errorf(codes.InvalidArgument, "a %s takes no custom images", mapping.MediaKindName(kind))
	}
	if id == "" {
		return status.Error(codes.InvalidArgument, "the request names no id")
	}
	return nil
}

// UploadArtwork implements clustarr.v1.ItemService: the image is stored as
// it came under its own digest, so an upload is never replaced and the URL
// an override names it by changes when the image does. The ui has read it as
// an image; here its first bytes say JPEG or PNG, the two Plex decodes.
func (s itemService) UploadArtwork(ctx context.Context, req *pb.UploadArtworkRequest) (*pb.UploadArtworkResponse, error) {
	if err := takesArtwork(req.GetKind(), req.GetId()); err != nil {
		return nil, err
	}
	image := req.GetImage()
	if len(image) > MaxArtworkUpload {
		return nil, status.Errorf(codes.InvalidArgument, "the image is larger than the %d MB an upload may be", MaxArtworkUpload>>20)
	}
	contentType := http.DetectContentType(image)
	var extension string
	switch contentType {
	case "image/jpeg":
		extension = "jpg"
	case "image/png":
		extension = "png"
	default:
		return nil, status.Error(codes.InvalidArgument, "the image is neither a JPEG nor a PNG")
	}
	if s.artwork == nil || s.artwork.Store == nil {
		return nil, status.Error(codes.Unavailable, "the artwork store is not connected")
	}
	it, err := s.readArtwork(ctx, req.GetKind(), req.GetId())
	if err != nil {
		return nil, refusal(err)
	}
	sum := sha256.Sum256(image)
	digest, uid := hex.EncodeToString(sum[:]), string(it.stored.GetUID())
	key := events.ArtworkKeyOf(string(it.kind), uid, digest, events.ArtworkVariantUpload)
	if _, err := s.artwork.Store.Put(ctx, key, bytes.NewReader(image), events.ObjectMeta{
		Headers: map[string]string{events.HeaderContentType: contentType},
		Metadata: map[string]string{
			events.ArtworkMetaKeyVersion:   events.ArtworkMetaVersion,
			events.ArtworkMetaKeyKind:      string(it.kind),
			events.ArtworkMetaKeyUID:       uid,
			events.ArtworkMetaKeyNamespace: it.stored.GetNamespace(),
			events.ArtworkMetaKeyName:      it.stored.GetName(),
			events.ArtworkMetaKeyVariant:   events.ArtworkVariantUpload,
			events.ArtworkMetaKeySource:    string(catalogv1.ArtworkSourceCustom),
		},
		BlobName: digest[:16] + "." + extension,
	}); err != nil {
		logging.FromContext(ctx).Error("store an uploaded image", "object", key, "err", err)
		return nil, status.Error(codes.Unavailable, "the image could not be stored")
	}
	return &pb.UploadArtworkResponse{Url: events.ArtworkUploadURL(string(it.kind), uid, digest)}, nil
}

// SetArtwork implements clustarr.v1.ItemService: the changes are merged with
// the images the item keeps, held to the item as read.
func (s itemService) SetArtwork(ctx context.Context, req *pb.SetArtworkRequest) (*pb.SetArtworkResponse, error) {
	if err := takesArtwork(req.GetKind(), req.GetId()); err != nil {
		return nil, err
	}
	if len(req.GetChanges()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "the request changes no image")
	}
	for _, c := range req.GetChanges() {
		if err := checkChange(req.GetKind(), c); err != nil {
			return nil, err
		}
	}
	err := retried(func() error {
		it, err := s.readArtwork(ctx, req.GetKind(), req.GetId())
		if err != nil {
			return err
		}
		for _, c := range req.GetChanges() {
			if err := s.ownUpload(ctx, it, c.GetUrl()); err != nil {
				return err
			}
			if c.Season == nil {
				it.artwork = mapping.SetArtwork(it.artwork, catalogv1.ArtworkOverride{
					Type: catalogv1.ImageType(c.GetType()), URL: c.GetUrl(), DrawLogo: c.GetDrawLogo(),
				})
				continue
			}
			it.seasons = mapping.SetSeasonArtwork(it.seasons, catalogv1.SeasonArtworkOverride{
				Season: c.GetSeason(), Episode: c.Episode, Type: catalogv1.ImageType(c.GetType()), URL: c.GetUrl(),
			})
		}
		return s.writeArtwork(ctx, req.GetKind(), req.GetId(), it)
	})
	if err != nil {
		return nil, refusal(err)
	}
	return &pb.SetArtworkResponse{}, nil
}

// ownUpload refuses the URL of an uploaded image that is not the item's, or
// is not there.
func (s itemService) ownUpload(ctx context.Context, it itemArtwork, raw string) error {
	if !strings.HasPrefix(raw, events.ArtworkUploadScheme) {
		return nil
	}
	key, ok := events.ParseArtworkUpload(raw)
	if !ok || !strings.HasPrefix(key, string(it.kind)+"/"+string(it.stored.GetUID())+"/") {
		return status.Error(codes.InvalidArgument, "the uploaded image is not this item's")
	}
	if s.artwork == nil || s.artwork.Store == nil {
		return status.Error(codes.Unavailable, "the artwork store is not connected")
	}
	if _, err := s.artwork.Store.Info(ctx, key); errors.Is(err, events.ErrObjectNotFound) {
		return status.Error(codes.InvalidArgument, "the uploaded image is gone: upload it again")
	} else if err != nil {
		logging.FromContext(ctx).Error("read an uploaded image's record", "object", key, "err", err)
		return status.Error(codes.Unavailable, "the artwork store could not be read")
	}
	return nil
}

// The images a person chooses, by what they are of: Plex's own (its
// coverPoster, background, backgroundSquare, clearLogo and snapshot).
var (
	itemImages    = map[string]bool{"poster": true, "fanart": true, "squareart": true, "logo": true}
	seasonImages  = map[string]bool{"poster": true, "fanart": true, "squareart": true}
	episodeImages = map[string]bool{"screenshot": true}
)

func checkChange(kind pb.MediaKind, c *pb.ArtworkChange) error {
	of, takes := "the item", itemImages
	switch {
	case c.Episode != nil && (c.Season == nil || c.GetEpisode() < 1):
		return status.Error(codes.InvalidArgument, "an episode's image names its season and a number from 1")
	case c.Season != nil && (kind != pb.MediaKind_MEDIA_KIND_SERIES || c.GetSeason() < 0):
		return status.Error(codes.InvalidArgument, "only a series has seasons, numbered from 0")
	case c.Episode != nil:
		of, takes = "an episode", episodeImages
	case c.Season != nil:
		of, takes = "a season", seasonImages
	}
	if !takes[c.GetType()] {
		return status.Errorf(codes.InvalidArgument, "%s has no %q image", of, c.GetType())
	}
	if raw := c.GetUrl(); raw != "" && !strings.HasPrefix(raw, events.ArtworkUploadScheme) {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(raw) > 2048 {
			return status.Error(codes.InvalidArgument, "an image's address starts with http:// or https://, at most 2048 characters")
		}
	}
	return nil
}
