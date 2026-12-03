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

package actions

import (
	"context"

	"github.com/mediactl/clustarr/pkg/data/pb"
)

// This file is the Live TV pages' writes (the direct-tuners and ui design
// 2026-10-27 §5.2, §5.4): a channel edited in place or in bulk, a playlist
// entry added as a channel, and a provider's "Refresh now", each asked of
// the data service (clustarr.v1.IptvChannelService and IptvProviderService,
// ADR-0028). Providers and channels are also settings kinds (config.go),
// whose forms create, edit and delete them whole; these are the Channels
// page's quick writes.

// ChannelEdit is one channel's edit from the Channels page; a nil field is
// left alone.
type ChannelEdit struct {
	// Name is the channel's id; Generation the generation the page read,
	// so an edit made over another writer's change of its settings is
	// refused ([ErrConflict]), never written over it. A change of the
	// channel's status moves no generation: the controller writes status
	// after every edit, which made a version the page read stale within a
	// second.
	Name       string
	Generation int64
	Active     *bool
	// Number is the channel's number in the lineup ("1001", "5.1").
	Number *string
	// DisplayName is the channel's name; "" removes the override, as do
	// Group's and Logo's.
	DisplayName, Group, Logo *string
	// EPG is the guide mapping: "" automatic (mapped by tvg-id), "dummy" a
	// placeholder guide, else a guide channel id.
	EPG *string
	// Plex is the pairing with the provider's Plex lineup: "" automatic,
	// "off" kept off Plex, else a station's 24-hex id.
	Plex *string
	// Category is the person's override of the lineup's category rule
	// (the custom-guides design §5.1): [CategoryAutomatic] removes it,
	// [CategoryOff] puts the channel on no DVR, else a category's name.
	Category *string
}

// The two category choices that are not a category's name, as the data
// service reads them (pkg/data/mapping, which
// TestTheChannelWordsAreTheServices holds these to).
const (
	// CategoryAutomatic is the channels page's "Automatic": the lineup's
	// category rule decides.
	CategoryAutomatic = "Automatic"
	// CategoryOff is its "Off": the channel is on no DVR.
	CategoryOff = "Off"
)

// ChannelRef names a channel as the page read it.
type ChannelRef struct {
	Name       string
	Generation int64
}

func channelService(d Data) pb.IptvChannelServiceClient   { return d.IptvChannels }
func providerService(d Data) pb.IptvProviderServiceClient { return d.IptvProviders }

// EditChannels changes the settings of several channels at once and
// answers them as the edits left them, in the edits' order. The service
// reads every channel first: one whose settings changed since the page
// read it refuses the whole edit ([ErrConflict]) before anything is
// written.
func (a *Actions) EditChannels(ctx context.Context, edits []ChannelEdit) ([]*pb.IptvChannel, error) {
	req := &pb.EditIptvChannelsRequest{}
	for _, e := range edits {
		req.Edits = append(req.Edits, &pb.IptvChannelEdit{
			Id: e.Name, Generation: e.Generation, Active: e.Active, Number: e.Number,
			Name: e.DisplayName, Group: e.Group, Logo: e.Logo, Guide: e.EPG, Plex: e.Plex, Category: e.Category,
		})
	}
	resp, err := ask(ctx, a, "EditChannels", channelService, func(ctx context.Context, c pb.IptvChannelServiceClient) (*pb.EditIptvChannelsResponse, error) {
		return c.EditIptvChannels(ctx, req)
	})
	return resp.GetChannels(), err
}

// DeleteChannels removes channels, held to the generations the page read
// as an edit is, and answers how many it removed. A channel its provider's
// playlist still carries is made again, off, by the next sync.
func (a *Actions) DeleteChannels(ctx context.Context, refs []ChannelRef) (int, error) {
	req := &pb.RemoveIptvChannelsRequest{}
	for _, ref := range refs {
		req.Channels = append(req.Channels, &pb.IptvChannelRef{Id: ref.Name, Generation: ref.Generation})
	}
	resp, err := ask(ctx, a, "DeleteChannels", channelService, func(ctx context.Context, c pb.IptvChannelServiceClient) (*pb.RemoveIptvChannelsResponse, error) {
		return c.RemoveIptvChannels(ctx, req)
	})
	return int(resp.GetRemoved()), err
}

// DeleteChannel removes one channel, as Edit Channel's Delete asks. A
// channel its provider's playlist still carries is made again, off, by
// the next sync.
func (a *Actions) DeleteChannel(ctx context.Context, name string) error {
	_, err := ask(ctx, a, "DeleteChannel", channelService, func(ctx context.Context, c pb.IptvChannelServiceClient) (*pb.DeleteIptvChannelResponse, error) {
		return c.DeleteIptvChannel(ctx, &pb.DeleteIptvChannelRequest{Id: name})
	})
	return err
}

// AddChannel adds the playlist entry key of provider as an active channel
// at number, under the one id a key's channel has: a second add of the
// same key is [ErrConflict].
func (a *Actions) AddChannel(ctx context.Context, provider, key, number, name string) (*pb.IptvChannel, error) {
	return ask(ctx, a, "AddChannel", channelService, func(ctx context.Context, c pb.IptvChannelServiceClient) (*pb.IptvChannel, error) {
		return c.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{
			Provider: provider, Key: key, Number: number, Name: name, Active: true,
		}})
	})
}

// RefreshLiveTV is a provider's "Refresh now": its playlist and guides are
// fetched again.
func (a *Actions) RefreshLiveTV(ctx context.Context, name string) error {
	_, err := ask(ctx, a, "RefreshLiveTV", providerService, func(ctx context.Context, c pb.IptvProviderServiceClient) (*pb.IptvProvider, error) {
		return c.RefreshIptvProvider(ctx, &pb.RefreshIptvProviderRequest{Id: name})
	})
	return err
}
