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

// The Plex server's settings and libraries (ADR-0032), read only: they are
// declared in the cluster (Terraform, kubectl), and the ui shows them and
// what cluster-plex answered.
var (
	plexServers   = settingsOf(mapping.PlexServers)
	plexLibraries = settingsOf(mapping.PlexLibraries)
)

// plexServerService is clustarr.v1.PlexServerService.
type plexServerService struct {
	pb.UnimplementedPlexServerServiceServer
	*Server
}

func (s plexServerService) GetPlexServer(ctx context.Context, req *pb.GetPlexServerRequest) (*pb.PlexServer, error) {
	return plexServers.get(ctx, s.Server, req.GetId())
}

func (s plexServerService) ListPlexServers(ctx context.Context, req *pb.ListPlexServersRequest) (*pb.ListPlexServersResponse, error) {
	out, next, err := plexServers.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexServersResponse{PlexServers: out, NextPageToken: next}, nil
}

// plexLibraryService is clustarr.v1.PlexLibraryService.
type plexLibraryService struct {
	pb.UnimplementedPlexLibraryServiceServer
	*Server
}

func (s plexLibraryService) GetPlexLibrary(ctx context.Context, req *pb.GetPlexLibraryRequest) (*pb.PlexLibrary, error) {
	return plexLibraries.get(ctx, s.Server, req.GetId())
}

func (s plexLibraryService) ListPlexLibraries(ctx context.Context, req *pb.ListPlexLibrariesRequest) (*pb.ListPlexLibrariesResponse, error) {
	out, next, err := plexLibraries.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexLibrariesResponse{PlexLibraries: out, NextPageToken: next}, nil
}
