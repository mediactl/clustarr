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
	"fmt"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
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
	if err := mapping.ChannelNumber(msg.GetNumber()); err != nil {
		return nil, refusal(err)
	}
	obj, err := iptvChannels.Named(msg, s.namespace, name)
	if err != nil {
		return nil, refusal(err)
	}
	// A channel a person adds says who made it; the lineup's own are the
	// lineup's to remove, and this is never one of those.
	obj.SetLabels(map[string]string{clustarrv1.LabelOrigin: origin(ctx)})
	if err := s.createChecked(ctx, iptvChannels.GVK, obj, req.GetValidateOnly()); err != nil {
		return nil, refusal(err)
	}
	return iptvChannels.Message(obj), nil
}

// unchanged reads the channels refs name, each as it stands, and refuses
// them all when any one's settings changed since the page that names it
// read it: its generation, which a change of its status does not move.
func (s iptvChannelService) unchanged(ctx context.Context, refs []*pb.IptvChannelRef) ([]*clustarrv1.IPTVChannel, error) {
	out := make([]*clustarrv1.IPTVChannel, 0, len(refs))
	for _, ref := range refs {
		ch := &clustarrv1.IPTVChannel{}
		if err := s.read(ctx, iptvChannels.GVK, ref.GetId(), ch); err != nil {
			return nil, err
		}
		if ch.Generation != ref.GetGeneration() {
			return nil, apierrors.NewConflict(
				schema.GroupResource{Group: clustarrv1.GroupVersion.Group, Resource: "iptvchannels"}, ch.Name,
				fmt.Errorf("its settings changed since the page was loaded (generation %d, now %d); reload and try again",
					ref.GetGeneration(), ch.Generation))
		}
		out = append(out, ch)
	}
	return out, nil
}

// EditIptvChannels implements clustarr.v1.IptvChannelService: every edit
// is checked and every channel read before one is written, and each is
// written at the version it was read at.
func (s iptvChannelService) EditIptvChannels(ctx context.Context, req *pb.EditIptvChannelsRequest) (*pb.EditIptvChannelsResponse, error) {
	edits := req.GetEdits()
	refs := make([]*pb.IptvChannelRef, 0, len(edits))
	for _, e := range edits {
		if _, err := mapping.ChannelEditPatch(e, ""); err != nil {
			return nil, refusal(err)
		}
		refs = append(refs, &pb.IptvChannelRef{Id: e.GetId(), Generation: e.GetGeneration()})
	}
	current, err := s.unchanged(ctx, refs)
	if err != nil {
		return nil, refusal(err)
	}
	resp := &pb.EditIptvChannelsResponse{}
	for i, e := range edits {
		patch, err := mapping.ChannelEditPatch(e, current[i].ResourceVersion)
		if err != nil {
			return nil, refusal(err)
		}
		ch := &clustarrv1.IPTVChannel{}
		if err := s.patch(ctx, iptvChannels.GVK, e.GetId(), patch, ch); err != nil {
			return nil, refusal(err)
		}
		resp.Channels = append(resp.Channels, iptvChannels.Message(ch))
	}
	return resp, nil
}

// RemoveIptvChannels implements clustarr.v1.IptvChannelService: each
// channel is deleted as it was read, so one that changed meanwhile, or was
// made again under its name, is kept.
func (s iptvChannelService) RemoveIptvChannels(ctx context.Context, req *pb.RemoveIptvChannelsRequest) (*pb.RemoveIptvChannelsResponse, error) {
	for _, ref := range req.GetChannels() {
		if err := mapping.ChannelRef(ref.GetId(), ref.GetGeneration()); err != nil {
			return nil, refusal(err)
		}
	}
	current, err := s.unchanged(ctx, req.GetChannels())
	if err != nil {
		return nil, refusal(err)
	}
	resp := &pb.RemoveIptvChannelsResponse{}
	for _, ch := range current {
		err := s.layer.Delete(ctx, iptvChannels.GVK, client.ObjectKey{Namespace: s.namespace, Name: ch.Name},
			data.Preconditions{UID: ch.UID, ResourceVersion: ch.ResourceVersion})
		if err != nil {
			return resp, refusal(err)
		}
		resp.Removed++
	}
	return resp, nil
}
