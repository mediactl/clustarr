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
	"context"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/imageset"
)

// ApplyImageSet implements clustarr.v1.ItemService
// (docs/superpowers/specs/2026-10-21-image-sets-design.md): the set is
// read here, its entry for the item chosen by the item's provider id, and
// merged with the overrides the item keeps, held to the item as read.
func (s itemService) ApplyImageSet(ctx context.Context, req *pb.ApplyImageSetRequest) (*pb.ApplyImageSetResponse, error) {
	kind := req.GetKind()
	if kind != pb.MediaKind_MEDIA_KIND_MOVIE && kind != pb.MediaKind_MEDIA_KIND_SERIES {
		return nil, status.Errorf(codes.InvalidArgument, "a %s takes no image set", mapping.MediaKindName(kind))
	}
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "the request names no id")
	}
	entries, err := imageset.Parse(req.GetYaml())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "%v", err)
	}
	gvk, err := mapping.Item(kind)
	if err != nil {
		return nil, refusal(err)
	}
	resp := &pb.ApplyImageSetResponse{}
	err = retried(func() error {
		var (
			provider int64
			artwork  []catalogv1.ArtworkOverride
			seasons  []catalogv1.SeasonArtworkOverride
			version  string
			stored   client.Object
		)
		if kind == pb.MediaKind_MEDIA_KIND_MOVIE {
			var m catalogv1.Movie
			if err := s.read(ctx, gvk, req.GetId(), &m); err != nil {
				return err
			}
			provider, artwork, version, stored = m.Spec.TmdbID, m.Spec.Artwork, m.ResourceVersion, &m
		} else {
			var m catalogv1.Series
			if err := s.read(ctx, gvk, req.GetId(), &m); err != nil {
				return err
			}
			provider, artwork, seasons, version, stored = m.Spec.TvdbID, m.Spec.Artwork, m.Spec.SeasonArtwork, m.ResourceVersion, &m
		}
		id := strconv.FormatInt(provider, 10)
		entry, ok := imageset.For(entries, id)
		if !ok {
			return status.Errorf(codes.InvalidArgument, "the set names %d items and none is this one (%s)", len(entries), id)
		}
		if len(entry.Artwork) == 0 && (kind == pb.MediaKind_MEDIA_KIND_MOVIE || len(entry.SeasonArtwork) == 0) {
			return status.Error(codes.InvalidArgument, "the set has no images for this item")
		}
		artwork = mapping.MergeArtwork(artwork, entry.Artwork)
		if kind == pb.MediaKind_MEDIA_KIND_SERIES {
			seasons = mapping.MergeSeasonArtwork(seasons, entry.SeasonArtwork)
		}
		patch, err := mapping.ArtworkPatch(artwork, seasons, version)
		if err != nil {
			return err
		}
		resp.Images = int32(len(entry.Artwork)) //nolint:gosec // a set's size
		if kind == pb.MediaKind_MEDIA_KIND_SERIES {
			resp.SeasonImages = int32(len(entry.SeasonArtwork)) //nolint:gosec // a set's size
		}
		return s.patch(ctx, gvk, req.GetId(), patch, stored)
	})
	if err != nil {
		return nil, refusal(err)
	}
	return resp, nil
}
