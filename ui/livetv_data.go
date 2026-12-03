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

package ui

import (
	"context"
	"errors"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/plexguide"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The Live TV pages read a provider's playlist and guide from the data
// service's LiveTVGuideService, a page or a lookup per request, and keep
// nothing (the stateless ui design, phase 5). The Plex lineup and the
// lineup plan are small objects in the clustarr-livetv store, written whole:
// each is read and decoded per request (Info and Get only,
// TestUINeverWrites).

// liveTVReadTimeout bounds one read of the store or the service.
const liveTVReadTimeout = 30 * time.Second

// guideKind and playlistKind are GetSources' kinds (pkg/iptv/tables).
const (
	guideKind    = "guide"
	playlistKind = "playlist"
)

// maxGuideCall is the most rows one call of the service answers.
const maxGuideCall = 1000

// readLiveTVObject decodes the store's object name into v; false when
// there is none or it does not decode.
func (s *Server) readLiveTVObject(ctx context.Context, name string, v any) bool {
	if s.opts.LiveTV == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, liveTVReadTimeout)
	defer cancel()
	if _, err := s.opts.LiveTV.Info(ctx, name); err != nil {
		if !errors.Is(err, events.ErrObjectNotFound) {
			logging.FromContext(ctx).Warn("live tv: read a store object", "object", name, "err", err)
		}
		return false
	}
	_, rc, err := s.opts.LiveTV.Get(ctx, name)
	if err != nil {
		logging.FromContext(ctx).Warn("live tv: read a store object", "object", name, "err", err)
		return false
	}
	defer func() { _ = rc.Close() }()
	if err := livetvstore.Decode(rc, v); err != nil {
		logging.FromContext(ctx).Warn("live tv: decode a store object", "object", name, "err", err)
		return false
	}
	return true
}

// plexLineup is key's Plex lineup (spec.plexGuide), for the Plex station
// picker; false before the tuner stored one.
func (s *Server) plexLineup(ctx context.Context, key views.ProviderKey) (*plexguide.Lineup, bool) {
	var lu plexguide.Lineup
	if !s.readLiveTVObject(ctx, livetvstore.PlexLineupObjectOf(key.Namespace, key.Name), &lu) {
		return nil, false
	}
	return &lu, true
}

// lineupPlan is key's lineup plan (spec.lineup), as the lineup controller
// stored it last; false before it stored one.
func (s *Server) lineupPlan(ctx context.Context, key views.ProviderKey) (*livetvstore.LineupPlan, bool) {
	var lp livetvstore.LineupPlan
	if !s.readLiveTVObject(ctx, livetvstore.LineupPlanObjectOf(key.Namespace, key.Name), &lp) {
		return nil, false
	}
	return &lp, true
}

// guideService is the data service's Live TV rows; nil without a data
// service.
func (s *Server) guideService() pb.LiveTVGuideServiceClient {
	if s.opts.Data == nil {
		return nil
	}
	return s.opts.Data.LiveTVGuide
}

// guideSources is what provider's rows were made from, by kind; nil when
// the service cannot say.
func (s *Server) guideSources(ctx context.Context, provider string) map[string]*pb.GuideSource {
	svc := s.guideService()
	if svc == nil {
		return nil
	}
	resp, err := svc.GetSources(ctx, &pb.GetSourcesRequest{Provider: provider})
	if err != nil {
		logging.FromContext(ctx).Error("live tv: read a provider's sources", "provider", provider, "err", err)
		return nil
	}
	out := make(map[string]*pb.GuideSource, len(resp.GetSources()))
	for _, src := range resp.GetSources() {
		out[src.GetKind()] = src
	}
	return out
}

// playlistEntries are provider's playlist entries the keys name, by key,
// asked a page at a time. A stream URL is the provider's: no page shows it,
// so it is dropped here.
func (s *Server) playlistEntries(ctx context.Context, provider string, keys []string) map[string]*pb.PlaylistEntry {
	svc := s.guideService()
	if svc == nil || len(keys) == 0 {
		return nil
	}
	out := make(map[string]*pb.PlaylistEntry, len(keys))
	for from := 0; from < len(keys); from += maxGuideCall {
		resp, err := svc.GetPlaylistEntries(ctx, &pb.GetPlaylistEntriesRequest{Provider: provider, Keys: keys[from:min(from+maxGuideCall, len(keys))]})
		if err != nil {
			logging.FromContext(ctx).Error("live tv: read playlist entries", "provider", provider, "err", err)
			return out
		}
		for _, e := range resp.GetEntries() {
			e.Url, e.UserAgent = "", ""
			out[e.GetKey()] = e
		}
	}
	return out
}

// guideWindow is one page of provider's guide channels in the guide's
// order and their programmes overlapping [from, to); nil when the service
// cannot answer.
func (s *Server) guideWindow(ctx context.Context, provider string, from, to time.Time, offset, size int) *pb.GetGuideWindowResponse {
	svc := s.guideService()
	if svc == nil {
		return nil
	}
	resp, err := svc.GetGuideWindow(ctx, &pb.GetGuideWindowRequest{
		Provider: provider, From: timestamppb.New(from), To: timestamppb.New(to), PageSize: int32(size), Offset: int32(offset), //nolint:gosec // a page of at most 1000
	})
	if err != nil {
		logging.FromContext(ctx).Error("live tv: read a guide window", "provider", provider, "err", err)
		return nil
	}
	return resp
}

// guideNumbers is every channel of provider's guide, in the guide's order,
// read a page at a time through a window no programme overlaps: the
// channels alone. It is read per request and kept by none.
func (s *Server) guideNumbers(ctx context.Context, provider string) []*pb.GuideNumber {
	var out []*pb.GuideNumber
	at := time.Unix(0, 0)
	for {
		resp := s.guideWindow(ctx, provider, at, at.Add(time.Nanosecond), len(out), maxGuideCall)
		if resp == nil || len(resp.GetChannels()) == 0 {
			return out
		}
		out = append(out, resp.GetChannels()...)
		if len(out) >= int(resp.GetTotal()) {
			return out
		}
	}
}
