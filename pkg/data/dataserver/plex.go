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

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	plexCollections = settingsOf(mapping.PlexCollections)
	plexHubLayouts  = settingsOf(mapping.PlexHubLayouts)
)

// ofLibrary picks the objects of one Plex library, every one for none.
func ofLibrary(library string) []data.Match {
	if library == "" {
		return nil
	}
	return []data.Match{{Path: "spec.library", Values: []string{library}}}
}

// plexCollectionService is clustarr.v1.PlexCollectionService. A removal
// deletes the object; cluster-plex, which holds its finalizer, removes the
// collection from Plex.
type plexCollectionService struct {
	pb.UnimplementedPlexCollectionServiceServer
	*Server
}

func (s plexCollectionService) GetPlexCollection(ctx context.Context, req *pb.GetPlexCollectionRequest) (*pb.PlexCollection, error) {
	return plexCollections.get(ctx, s.Server, req.GetId())
}

func (s plexCollectionService) ListPlexCollections(ctx context.Context, req *pb.ListPlexCollectionsRequest) (*pb.ListPlexCollectionsResponse, error) {
	out, next, err := plexCollections.list(ctx, s.Server, req, ofLibrary(req.GetLibrary())...)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexCollectionsResponse{PlexCollections: out, NextPageToken: next}, nil
}

func (s plexCollectionService) CreatePlexCollection(ctx context.Context, req *pb.CreatePlexCollectionRequest) (*pb.PlexCollection, error) {
	return plexCollections.create(ctx, s.Server, req.GetPlexCollection())
}

func (s plexCollectionService) UpdatePlexCollection(ctx context.Context, req *pb.UpdatePlexCollectionRequest) (*pb.PlexCollection, error) {
	return plexCollections.update(ctx, s.Server, req.GetPlexCollection(), req.GetUpdateMask().GetPaths())
}

func (s plexCollectionService) DeletePlexCollection(ctx context.Context, req *pb.DeletePlexCollectionRequest) (*pb.DeletePlexCollectionResponse, error) {
	return &pb.DeletePlexCollectionResponse{}, plexCollections.remove(ctx, s.Server, req.GetId())
}

// plexHubLayoutService is clustarr.v1.PlexHubLayoutService.
type plexHubLayoutService struct {
	pb.UnimplementedPlexHubLayoutServiceServer
	*Server
}

func (s plexHubLayoutService) GetPlexHubLayout(ctx context.Context, req *pb.GetPlexHubLayoutRequest) (*pb.PlexHubLayout, error) {
	return plexHubLayouts.get(ctx, s.Server, req.GetId())
}

func (s plexHubLayoutService) ListPlexHubLayouts(ctx context.Context, req *pb.ListPlexHubLayoutsRequest) (*pb.ListPlexHubLayoutsResponse, error) {
	out, next, err := plexHubLayouts.list(ctx, s.Server, req, ofLibrary(req.GetLibrary())...)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexHubLayoutsResponse{PlexHubLayouts: out, NextPageToken: next}, nil
}

func (s plexHubLayoutService) CreatePlexHubLayout(ctx context.Context, req *pb.CreatePlexHubLayoutRequest) (*pb.PlexHubLayout, error) {
	return plexHubLayouts.create(ctx, s.Server, req.GetPlexHubLayout())
}

func (s plexHubLayoutService) UpdatePlexHubLayout(ctx context.Context, req *pb.UpdatePlexHubLayoutRequest) (*pb.PlexHubLayout, error) {
	return plexHubLayouts.update(ctx, s.Server, req.GetPlexHubLayout(), req.GetUpdateMask().GetPaths())
}

func (s plexHubLayoutService) DeletePlexHubLayout(ctx context.Context, req *pb.DeletePlexHubLayoutRequest) (*pb.DeletePlexHubLayoutResponse, error) {
	return &pb.DeletePlexHubLayoutResponse{}, plexHubLayouts.remove(ctx, s.Server, req.GetId())
}

// ResetPlexHubLayout implements clustarr.v1.PlexHubLayoutService. A
// library with no layout yet has one made, listing nothing, with the
// request on it: cluster-plex acts on the request, not on the list.
func (s plexHubLayoutService) ResetPlexHubLayout(ctx context.Context, req *pb.ResetPlexHubLayoutRequest) (*pb.PlexHubLayout, error) {
	patch, err := mapping.HubsResetPatch(s.now())
	got, err := plexHubLayouts.patched(ctx, s.Server, req.GetId(), patch, err)
	if status.Code(err) != codes.NotFound || req.GetLibrary() == "" {
		return got, err
	}
	obj, err := plexHubLayouts.Named(&pb.PlexHubLayout{Library: req.GetLibrary()}, s.namespace, req.GetId())
	if err != nil {
		return nil, refusal(err)
	}
	obj.SetAnnotations(map[string]string{catalogv1.AnnotationPlexHubsReset: mapping.HubsResetAt(s.now())})
	if err := s.create(ctx, plexHubLayouts.GVK, obj); err != nil {
		return nil, refusal(err)
	}
	return plexHubLayouts.Message(obj), nil
}
