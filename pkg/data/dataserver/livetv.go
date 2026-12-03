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

	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	iptvProviders = settingsOf(mapping.IptvProviders)
	iptvChannels  = settingsOf(mapping.IptvChannels)
)

// iptvProviderService is clustarr.v1.IptvProviderService.
type iptvProviderService struct {
	pb.UnimplementedIptvProviderServiceServer
	*Server
}

func (s iptvProviderService) GetIptvProvider(ctx context.Context, req *pb.GetIptvProviderRequest) (*pb.IptvProvider, error) {
	return iptvProviders.get(ctx, s.Server, req.GetId())
}

func (s iptvProviderService) ListIptvProviders(ctx context.Context, req *pb.ListIptvProvidersRequest) (*pb.ListIptvProvidersResponse, error) {
	out, next, err := iptvProviders.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListIptvProvidersResponse{IptvProviders: out, NextPageToken: next}, nil
}

func (s iptvProviderService) CreateIptvProvider(ctx context.Context, req *pb.CreateIptvProviderRequest) (*pb.IptvProvider, error) {
	return iptvProviders.createChecked(ctx, s.Server, req.GetIptvProvider(), req.GetValidateOnly())
}

func (s iptvProviderService) UpdateIptvProvider(ctx context.Context, req *pb.UpdateIptvProviderRequest) (*pb.IptvProvider, error) {
	return iptvProviders.updateChecked(ctx, s.Server, req.GetIptvProvider(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s iptvProviderService) DeleteIptvProvider(ctx context.Context, req *pb.DeleteIptvProviderRequest) (*pb.DeleteIptvProviderResponse, error) {
	return &pb.DeleteIptvProviderResponse{}, iptvProviders.remove(ctx, s.Server, req.GetId())
}

// iptvChannelService is clustarr.v1.IptvChannelService.
type iptvChannelService struct {
	pb.UnimplementedIptvChannelServiceServer
	*Server
}

func (s iptvChannelService) GetIptvChannel(ctx context.Context, req *pb.GetIptvChannelRequest) (*pb.IptvChannel, error) {
	return iptvChannels.get(ctx, s.Server, req.GetId())
}

func (s iptvChannelService) ListIptvChannels(ctx context.Context, req *pb.ListIptvChannelsRequest) (*pb.ListIptvChannelsResponse, error) {
	var where []data.Match
	if v := req.GetProvider(); v != "" {
		where = append(where, data.Match{Path: "spec.providerRef", Values: []string{v}})
	}
	if v := req.GetCategory(); v != "" {
		where = append(where, data.Match{Path: "spec.category", Values: []string{v}})
	}
	out, next, err := iptvChannels.list(ctx, s.Server, req, where...)
	if err != nil {
		return nil, err
	}
	return &pb.ListIptvChannelsResponse{IptvChannels: out, NextPageToken: next}, nil
}

func (s iptvChannelService) UpdateIptvChannel(ctx context.Context, req *pb.UpdateIptvChannelRequest) (*pb.IptvChannel, error) {
	return iptvChannels.updateChecked(ctx, s.Server, req.GetIptvChannel(), req.GetUpdateMask().GetPaths(), req.GetValidateOnly())
}

func (s iptvChannelService) DeleteIptvChannel(ctx context.Context, req *pb.DeleteIptvChannelRequest) (*pb.DeleteIptvChannelResponse, error) {
	return &pb.DeleteIptvChannelResponse{}, iptvChannels.remove(ctx, s.Server, req.GetId())
}
