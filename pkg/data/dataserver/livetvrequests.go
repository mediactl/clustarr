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

	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

// RefreshIptvProvider implements clustarr.v1.IptvProviderService.
func (s iptvProviderService) RefreshIptvProvider(ctx context.Context, req *pb.RefreshIptvProviderRequest) (*pb.IptvProvider, error) {
	patch, err := mapping.LiveTVRefreshPatch(s.now())
	return iptvProviders.patched(ctx, s.Server, req.GetId(), patch, err)
}

// AllowLineupCollapse implements clustarr.v1.IptvProviderService.
func (s iptvProviderService) AllowLineupCollapse(ctx context.Context, req *pb.AllowLineupCollapseRequest) (*pb.IptvProvider, error) {
	patch, err := mapping.LineupCollapsePatch(req.GetAllow())
	return iptvProviders.patched(ctx, s.Server, req.GetId(), patch, err)
}

// CreateIptvChannel implements clustarr.v1.IptvChannelService: the channel
// of a provider's key, under the one name a key's channel has whoever
// makes it, so a second add of a key is refused.
func (s iptvChannelService) CreateIptvChannel(ctx context.Context, req *pb.CreateIptvChannelRequest) (*pb.IptvChannel, error) {
	msg := req.GetIptvChannel()
	if msg.GetProvider() == "" || msg.GetKey() == "" {
		return nil, status.Error(codes.InvalidArgument, "a channel names its provider and its key")
	}
	name := msg.GetId()
	if name == "" {
		name = names.ChannelObjectName(msg.GetProvider(), msg.GetKey())
	}
	obj, err := iptvChannels.Named(msg, s.namespace, name)
	if err != nil {
		return nil, refusal(err)
	}
	if err := s.create(ctx, iptvChannels.GVK, obj); err != nil {
		return nil, refusal(err)
	}
	return iptvChannels.Message(obj), nil
}
