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
	resp := &pb.ApplyImageSetResponse{}
	err = retried(func() error {
		it, err := s.readArtwork(ctx, kind, req.GetId())
		if err != nil {
			return err
		}
		id := strconv.FormatInt(it.provider, 10)
		entry, ok := imageset.For(entries, id)
		if !ok {
			return status.Errorf(codes.InvalidArgument, "the set names %d items and none is this one (%s)", len(entries), id)
		}
		if len(entry.Artwork) == 0 && (kind == pb.MediaKind_MEDIA_KIND_MOVIE || len(entry.SeasonArtwork) == 0) {
			return status.Error(codes.InvalidArgument, "the set has no images for this item")
		}
		it.artwork = mapping.MergeArtwork(it.artwork, entry.Artwork)
		resp.Images = int32(len(entry.Artwork)) //nolint:gosec // a set's size
		if kind == pb.MediaKind_MEDIA_KIND_SERIES {
			it.seasons = mapping.MergeSeasonArtwork(it.seasons, entry.SeasonArtwork)
			resp.SeasonImages = int32(len(entry.SeasonArtwork)) //nolint:gosec // a set's size
		}
		return s.writeArtwork(ctx, kind, req.GetId(), it)
	})
	if err != nil {
		return nil, refusal(err)
	}
	return resp, nil
}
