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
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/filter"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/iptv/tables"
)

// liveTVGuideService is clustarr.v1.LiveTVGuideService: a provider's
// playlist and guide a page at a time, read by SQL from the rows the Live
// TV executor writes (the Live TV rows design, 2026-12-03). The manager
// parses nothing.
type liveTVGuideService struct {
	pb.UnimplementedLiveTVGuideServiceServer
	*Server
}

// The bounds of a page.
const (
	defaultGuidePage = 100
	maxGuidePage     = 1000
	defaultChannels  = 50
)

func pageOf(n int32, def int) (int, error) {
	switch {
	case n < 0 || n > maxGuidePage:
		return 0, status.Errorf(codes.InvalidArgument, "a page of %d is out of range", n)
	case n == 0:
		return def, nil
	}
	return int(n), nil
}

// provider is the request's provider, refused when the service has no
// rows to read or the request names none.
func (s liveTVGuideService) provider(id string) (tables.Provider, error) {
	if s.guides == nil {
		return tables.Provider{}, status.Error(codes.Unavailable, "Live TV's rows are not served here")
	}
	if id == "" {
		return tables.Provider{}, status.Error(codes.InvalidArgument, "a read names its provider")
	}
	return tables.Provider{Namespace: s.namespace, Name: id}, nil
}

// GetSources implements clustarr.v1.LiveTVGuideService.
func (s liveTVGuideService) GetSources(ctx context.Context, req *pb.GetSourcesRequest) (*pb.GetSourcesResponse, error) {
	p, err := s.provider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	src, err := s.guides.Sources(ctx, p)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	resp := &pb.GetSourcesResponse{}
	for _, kind := range []string{tables.KindPlaylist, tables.KindGuideChannels, tables.KindGuide} {
		if v, ok := src[kind]; ok {
			resp.Sources = append(resp.Sources, &pb.GuideSource{
				Kind: kind, Digest: v.Digest, Account: v.Account, FetchedAt: guideStamp(v.FetchedAt), Rows: int32(v.RowCount), //nolint:gosec // a count of rows
			})
		}
	}
	return resp, nil
}

// ListPlaylistEntries implements clustarr.v1.LiveTVGuideService.
func (s liveTVGuideService) ListPlaylistEntries(ctx context.Context, req *pb.ListPlaylistEntriesRequest) (*pb.ListPlaylistEntriesResponse, error) {
	p, err := s.provider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	size, err := pageOf(req.GetPageSize(), defaultGuidePage)
	if err != nil {
		return nil, err
	}
	if req.GetOffset() < 0 {
		return nil, status.Error(codes.InvalidArgument, "the offset is out of range")
	}
	q := tables.PlaylistQuery{Group: req.GetGroup(), Query: req.GetQuery(), Candidates: req.GetCandidates(), Limit: size, Offset: int(req.GetOffset())}
	for _, r := range req.GetRules() {
		q.Rules = append(q.Rules, filter.Rule{
			Type: r.GetType(), Match: r.GetMatch(), Include: r.GetInclude(), Exclude: r.GetExclude(),
			CaseSensitive: r.GetCaseSensitive(), Enabled: r.GetEnabled(),
		})
	}
	entries, total, err := s.guides.PlaylistPage(ctx, p, q)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	resp := &pb.ListPlaylistEntriesResponse{Total: int32(total)} //nolint:gosec // a count of rows
	for _, e := range entries {
		resp.Entries = append(resp.Entries, entryMessage(e))
	}
	if req.GetIncludeGroups() {
		groups, err := s.guides.PlaylistGroups(ctx, p)
		if err != nil {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		for _, g := range groups {
			resp.Groups = append(resp.Groups, &pb.PlaylistGroup{Name: g.Name, Entries: int32(g.Entries)}) //nolint:gosec // a count of rows
		}
	}
	return resp, nil
}

// GetPlaylistEntries implements clustarr.v1.LiveTVGuideService.
func (s liveTVGuideService) GetPlaylistEntries(ctx context.Context, req *pb.GetPlaylistEntriesRequest) (*pb.GetPlaylistEntriesResponse, error) {
	p, err := s.provider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	if len(req.GetKeys()) > maxGuidePage {
		return nil, status.Errorf(codes.InvalidArgument, "%d keys are more than a page", len(req.GetKeys()))
	}
	byKey, err := s.guides.PlaylistEntries(ctx, p, req.GetKeys())
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	resp := &pb.GetPlaylistEntriesResponse{}
	for _, k := range req.GetKeys() {
		if e, ok := byKey[k]; ok {
			resp.Entries = append(resp.Entries, entryMessage(e))
		}
	}
	return resp, nil
}

// FindGuideChannels implements clustarr.v1.LiveTVGuideService.
func (s liveTVGuideService) FindGuideChannels(ctx context.Context, req *pb.FindGuideChannelsRequest) (*pb.FindGuideChannelsResponse, error) {
	p, err := s.provider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	limit, err := pageOf(req.GetLimit(), defaultChannels)
	if err != nil {
		return nil, err
	}
	chs, err := s.guides.GuideChannels(ctx, p, req.GetQuery(), limit)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	resp := &pb.FindGuideChannelsResponse{}
	for _, c := range chs {
		resp.Channels = append(resp.Channels, &pb.GuideChannel{Id: c.ID, DisplayName: c.DisplayName, Icon: c.Icon})
	}
	return resp, nil
}

// GetGuideWindow implements clustarr.v1.LiveTVGuideService.
func (s liveTVGuideService) GetGuideWindow(ctx context.Context, req *pb.GetGuideWindowRequest) (*pb.GetGuideWindowResponse, error) {
	p, err := s.provider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	size, err := pageOf(req.GetPageSize(), defaultGuidePage)
	if err != nil {
		return nil, err
	}
	from, to := req.GetFrom().AsTime(), req.GetTo().AsTime()
	if req.GetFrom() == nil || req.GetTo() == nil || !to.After(from) || req.GetOffset() < 0 {
		return nil, status.Error(codes.InvalidArgument, "a window names its start and a later end, and a page")
	}
	w, err := s.guides.GuideWindow(ctx, p, from, to, size, int(req.GetOffset()))
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	resp := &pb.GetGuideWindowResponse{Total: int32(w.Total)} //nolint:gosec // a count of rows
	for _, c := range w.Channels {
		resp.Channels = append(resp.Channels, &pb.GuideNumber{Number: c.Number, Name: c.Name, Logo: c.Logo})
	}
	for _, pr := range w.Programmes {
		resp.Programmes = append(resp.Programmes, &pb.Programme{
			Channel: pr.Channel, Start: timestamppb.New(pr.Start), Stop: timestamppb.New(pr.Stop), Title: pr.Title, SubTitle: pr.SubTitle,
			Desc: pr.Desc, Episode: pr.Episode, Image: pr.Image, Poster: pr.Poster, Backdrop: pr.Backdrop, Still: pr.Still,
			PlexGuid: pr.PlexGUID, Categories: pr.Categories, Live: pr.Live, New: pr.New,
		})
	}
	if src, err := s.guides.Sources(ctx, p); err == nil {
		if g, ok := src[tables.KindGuide]; ok && !g.FetchedAt.IsZero() {
			resp.GuideFrom = timestamppb.New(g.FetchedAt)
		}
	}
	return resp, nil
}

func entryMessage(e livetvstore.PlaylistEntry) *pb.PlaylistEntry {
	return &pb.PlaylistEntry{
		Key: e.Key, Name: e.Name, Group: e.Group, TvgId: e.TvgID, GuideId: e.GuideID, TvgName: e.TvgName,
		Logo: e.Logo, Url: e.URL, UserAgent: e.UserAgent,
	}
}

// guideStamp is t as a message's time, nil for none.
func guideStamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
