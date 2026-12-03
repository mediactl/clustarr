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

	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	metadataProviders = settingsOf(mapping.MetadataProviders)
	subtitleProviders = settingsOf(mapping.SubtitleProviders)
)

// metadataProviderService is clustarr.v1.MetadataProviderService.
type metadataProviderService struct {
	pb.UnimplementedMetadataProviderServiceServer
	*Server
}

func (s metadataProviderService) GetMetadataProvider(ctx context.Context, req *pb.GetMetadataProviderRequest) (*pb.MetadataProvider, error) {
	return metadataProviders.get(ctx, s.Server, req.GetId())
}

func (s metadataProviderService) ListMetadataProviders(ctx context.Context, req *pb.ListMetadataProvidersRequest) (*pb.ListMetadataProvidersResponse, error) {
	out, next, err := metadataProviders.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListMetadataProvidersResponse{MetadataProviders: out, NextPageToken: next}, nil
}

func (s metadataProviderService) CreateMetadataProvider(ctx context.Context, req *pb.CreateMetadataProviderRequest) (*pb.MetadataProvider, error) {
	return metadataProviders.createChecked(ctx, s.Server, req.GetMetadataProvider(), req.GetValidateOnly())
}

func (s metadataProviderService) UpdateMetadataProvider(ctx context.Context, req *pb.UpdateMetadataProviderRequest) (*pb.MetadataProvider, error) {
	return metadataProviders.updateChecked(ctx, s.Server, req.GetMetadataProvider(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s metadataProviderService) DeleteMetadataProvider(ctx context.Context, req *pb.DeleteMetadataProviderRequest) (*pb.DeleteMetadataProviderResponse, error) {
	return &pb.DeleteMetadataProviderResponse{}, metadataProviders.remove(ctx, s.Server, req.GetId())
}

// subtitleProviderService is clustarr.v1.SubtitleProviderService.
type subtitleProviderService struct {
	pb.UnimplementedSubtitleProviderServiceServer
	*Server
}

func (s subtitleProviderService) GetSubtitleProvider(ctx context.Context, req *pb.GetSubtitleProviderRequest) (*pb.SubtitleProvider, error) {
	return subtitleProviders.get(ctx, s.Server, req.GetId())
}

func (s subtitleProviderService) ListSubtitleProviders(ctx context.Context, req *pb.ListSubtitleProvidersRequest) (*pb.ListSubtitleProvidersResponse, error) {
	out, next, err := subtitleProviders.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListSubtitleProvidersResponse{SubtitleProviders: out, NextPageToken: next}, nil
}

func (s subtitleProviderService) CreateSubtitleProvider(ctx context.Context, req *pb.CreateSubtitleProviderRequest) (*pb.SubtitleProvider, error) {
	return subtitleProviders.createChecked(ctx, s.Server, req.GetSubtitleProvider(), req.GetValidateOnly())
}

func (s subtitleProviderService) UpdateSubtitleProvider(ctx context.Context, req *pb.UpdateSubtitleProviderRequest) (*pb.SubtitleProvider, error) {
	return subtitleProviders.updateChecked(ctx, s.Server, req.GetSubtitleProvider(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s subtitleProviderService) DeleteSubtitleProvider(ctx context.Context, req *pb.DeleteSubtitleProviderRequest) (*pb.DeleteSubtitleProviderResponse, error) {
	return &pb.DeleteSubtitleProviderResponse{}, subtitleProviders.remove(ctx, s.Server, req.GetId())
}
