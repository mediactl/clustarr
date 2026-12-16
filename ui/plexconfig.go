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
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// plexServerName is the one PlexServer's name (ADR-0032), as the kind's
// rule holds it.
const plexServerName = "plex"

// handlePlexConfig renders the Plex page (ADR-0032): the PlexServer and the
// PlexLibraries as declared, and what cluster-plex answered of each. It
// writes nothing: they are declared in the cluster.
func (s *Server) handlePlexConfig(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page, err := s.plexConfig(ctx)
	if err != nil {
		serverError(w, r, "read the Plex configuration", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SettingsPlex(page).Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render the Plex page", "err", err)
	}
}

// plexConfig reads the PlexServer named plex, nil when there is none, and
// every PlexLibrary by title.
func (s *Server) plexConfig(ctx context.Context) (views.PlexConfig, error) {
	var page views.PlexConfig
	if s.opts.Data == nil || s.opts.Data.PlexServers == nil || s.opts.Data.PlexLibraries == nil {
		return page, nil
	}
	servers, err := s.opts.Data.PlexServers.ListPlexServers(ctx, &pb.ListPlexServersRequest{PageSize: listPage})
	if err != nil {
		return page, fmt.Errorf("list PlexServers: %w", err)
	}
	for _, srv := range servers.GetPlexServers() {
		if srv.GetId() == plexServerName {
			page.Server = srv
		}
	}
	req := &pb.ListPlexLibrariesRequest{PageSize: listPage}
	for {
		libs, err := s.opts.Data.PlexLibraries.ListPlexLibraries(ctx, req)
		if err != nil {
			return page, fmt.Errorf("list PlexLibraries: %w", err)
		}
		page.Libraries = append(page.Libraries, libs.GetPlexLibraries()...)
		if libs.GetNextPageToken() == "" {
			break
		}
		req.PageToken = libs.GetNextPageToken()
	}
	slices.SortFunc(page.Libraries, func(a, b *pb.PlexLibrary) int { return strings.Compare(a.GetTitle(), b.GetTitle()) })
	return page, nil
}
