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
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The Live TV section's shared reads (the direct-tuners and ui design
// 2026-10-27 §5): the providers and channels of the data service
// (ADR-0028), in the namespace this ui serves, and the tuner's playlists
// and guides through its LiveTVGuideService, its small plans through the
// Live TV store.

// listIPTVProviders lists every IPTVProvider, by name.
func (s *Server) listIPTVProviders(ctx context.Context) []*pb.IptvProvider {
	if s.opts.Data == nil {
		return nil
	}
	var out []*pb.IptvProvider
	req := &pb.ListIptvProvidersRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.IptvProviders.ListIptvProviders(ctx, req)
		if err != nil {
			logging.FromContext(ctx).Error("list IPTV providers", "err", err)
			return nil
		}
		out = append(out, page.GetIptvProviders()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			slices.SortFunc(out, func(a, b *pb.IptvProvider) int { return strings.Compare(a.GetId(), b.GetId()) })
			return out
		}
	}
}

// listIPTVChannels lists every IPTVChannel.
func (s *Server) listIPTVChannels(ctx context.Context) []*pb.IptvChannel {
	if s.opts.Data == nil {
		return nil
	}
	var out []*pb.IptvChannel
	req := &pb.ListIptvChannelsRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.IptvChannels.ListIptvChannels(ctx, req)
		if err != nil {
			logging.FromContext(ctx).Error("list IPTV channels", "err", err)
			return nil
		}
		out = append(out, page.GetIptvChannels()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out
		}
	}
}

// getIPTVChannel reads one IPTVChannel; false when there is none.
func (s *Server) getIPTVChannel(ctx context.Context, name string) (*pb.IptvChannel, bool) {
	if s.opts.Data == nil || name == "" {
		return nil, false
	}
	ch, err := s.opts.Data.IptvChannels.GetIptvChannel(ctx, &pb.GetIptvChannelRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an IPTV channel", "channel", name, "err", err)
		}
		return nil, false
	}
	return ch, true
}

// liveTVKey is a provider of the namespace this ui serves, as the Live TV
// store keys its objects.
func (s *Server) liveTVKey(provider string) views.ProviderKey {
	return views.ProviderKey{Namespace: s.opts.Namespace, Name: provider}
}

// liveTVInputs is the rows' inputs: every provider and channel, and a
// provider's playlist entries and guide logos as lookups of the data
// service, each asked once per request when first needed, for the channels
// the request holds, and kept by none.
func (s *Server) liveTVInputs(ctx context.Context) views.LiveTVInputs {
	in := views.LiveTVInputs{Namespace: s.opts.Namespace, Providers: s.listIPTVProviders(ctx), Channels: s.listIPTVChannels(ctx)}
	keys := map[string][]string{}
	for _, ch := range in.Channels {
		keys[ch.GetProvider()] = append(keys[ch.GetProvider()], ch.GetKey())
	}
	playlists := map[string]map[string]*pb.PlaylistEntry{}
	logos := map[string]map[string]string{}
	in.Playlist = func(provider views.ProviderKey, key string) (livetvstore.PlaylistEntry, bool) {
		entries, ok := playlists[provider.Name]
		if !ok {
			entries = s.playlistEntries(ctx, provider.Name, keys[provider.Name])
			playlists[provider.Name] = entries
		}
		e, ok := entries[key]
		if !ok {
			return livetvstore.PlaylistEntry{}, false
		}
		return livetvstore.PlaylistEntry{Key: e.GetKey(), Name: e.GetName(), Group: e.GetGroup(), TvgID: e.GetTvgId(), GuideID: e.GetGuideId(), TvgName: e.GetTvgName(), Logo: e.GetLogo()}, true
	}
	in.GuideLogo = func(provider views.ProviderKey, number string) string {
		byNumber, ok := logos[provider.Name]
		if !ok {
			byNumber = map[string]string{}
			for _, c := range s.guideNumbers(ctx, provider.Name) {
				if c.GetLogo() != "" {
					byNumber[c.GetNumber()] = c.GetLogo()
				}
			}
			logos[provider.Name] = byNumber
		}
		return byNumber[number]
	}
	return in
}

// logoHash is a stored logo's name segment (livetvstore.LogoObject).
var logoHash = regexp.MustCompile(`^[0-9a-f]{32}$`)

// maxLiveTVLogoBytes bounds a stored logo the ui serves, as the tuner
// bounds what it stores.
const maxLiveTVLogoBytes = 4 << 20

// handleLiveTVLogo serves a channel logo the tuner stored, processed, so
// the browser never asks the logo's own host for it (ADR-0011): 404 for a
// logo not stored, ETag its digest.
func (s *Server) handleLiveTVLogo(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if s.opts.LiveTV == nil || !logoHash.MatchString(hash) {
		notFound(w, r)
		return
	}
	name := "logo/" + r.PathValue("namespace") + "/" + r.PathValue("name") + "/" + hash
	ctx, cancel := context.WithTimeout(r.Context(), liveTVReadTimeout)
	defer cancel()
	info, err := s.opts.LiveTV.Info(ctx, name)
	if err != nil {
		notFound(w, r)
		return
	}
	etag := `"` + info.Digest + `"`
	w.Header().Set("Cache-Control", "private, max-age=86400")
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, rc, err := s.opts.LiveTV.Get(ctx, name)
	if err != nil {
		notFound(w, r)
		return
	}
	defer func() { _ = rc.Close() }()
	b, err := io.ReadAll(io.LimitReader(rc, maxLiveTVLogoBytes+1))
	if err != nil || len(b) > maxLiveTVLogoBytes {
		notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	_, _ = w.Write(b)
}
