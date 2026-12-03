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

// The Plex users, invites and sharing (the 2026-12-02 plex users design):
// settings kinds whose settings a person writes and whose state, but for
// an invite's, is cluster-plex's.
var (
	plexUsers    = settingsOf(mapping.PlexUsers)
	plexInvites  = settingsOf(mapping.PlexInvites)
	plexSharings = settingsOf(mapping.PlexSharings)
)

// plexUserService is clustarr.v1.PlexUserService.
type plexUserService struct {
	pb.UnimplementedPlexUserServiceServer
	*Server
}

func (s plexUserService) GetPlexUser(ctx context.Context, req *pb.GetPlexUserRequest) (*pb.PlexUser, error) {
	return plexUsers.get(ctx, s.Server, req.GetId())
}

func (s plexUserService) ListPlexUsers(ctx context.Context, req *pb.ListPlexUsersRequest) (*pb.ListPlexUsersResponse, error) {
	out, next, err := plexUsers.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexUsersResponse{PlexUsers: out, NextPageToken: next}, nil
}

func (s plexUserService) CreatePlexUser(ctx context.Context, req *pb.CreatePlexUserRequest) (*pb.PlexUser, error) {
	return plexUsers.create(ctx, s.Server, req.GetPlexUser())
}

func (s plexUserService) UpdatePlexUser(ctx context.Context, req *pb.UpdatePlexUserRequest) (*pb.PlexUser, error) {
	return plexUsers.update(ctx, s.Server, req.GetPlexUser(), req.GetUpdateMask().GetPaths())
}

func (s plexUserService) DeletePlexUser(ctx context.Context, req *pb.DeletePlexUserRequest) (*pb.DeletePlexUserResponse, error) {
	return &pb.DeletePlexUserResponse{}, plexUsers.remove(ctx, s.Server, req.GetId())
}

// plexInviteService is clustarr.v1.PlexInviteService.
type plexInviteService struct {
	pb.UnimplementedPlexInviteServiceServer
	*Server
}

func (s plexInviteService) GetPlexInvite(ctx context.Context, req *pb.GetPlexInviteRequest) (*pb.PlexInvite, error) {
	return plexInvites.get(ctx, s.Server, req.GetId())
}

func (s plexInviteService) ListPlexInvites(ctx context.Context, req *pb.ListPlexInvitesRequest) (*pb.ListPlexInvitesResponse, error) {
	out, next, err := plexInvites.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexInvitesResponse{PlexInvites: out, NextPageToken: next}, nil
}

func (s plexInviteService) CreatePlexInvite(ctx context.Context, req *pb.CreatePlexInviteRequest) (*pb.PlexInvite, error) {
	return plexInvites.create(ctx, s.Server, req.GetPlexInvite())
}

func (s plexInviteService) UpdatePlexInvite(ctx context.Context, req *pb.UpdatePlexInviteRequest) (*pb.PlexInvite, error) {
	return plexInvites.update(ctx, s.Server, req.GetPlexInvite(), req.GetUpdateMask().GetPaths())
}

func (s plexInviteService) DeletePlexInvite(ctx context.Context, req *pb.DeletePlexInviteRequest) (*pb.DeletePlexInviteResponse, error) {
	return &pb.DeletePlexInviteResponse{}, plexInvites.remove(ctx, s.Server, req.GetId())
}

// plexSharingService is clustarr.v1.PlexSharingService.
type plexSharingService struct {
	pb.UnimplementedPlexSharingServiceServer
	*Server
}

func (s plexSharingService) GetPlexSharing(ctx context.Context, req *pb.GetPlexSharingRequest) (*pb.PlexSharing, error) {
	return plexSharings.get(ctx, s.Server, req.GetId())
}

func (s plexSharingService) ListPlexSharings(ctx context.Context, req *pb.ListPlexSharingsRequest) (*pb.ListPlexSharingsResponse, error) {
	out, next, err := plexSharings.list(ctx, s.Server, req)
	if err != nil {
		return nil, err
	}
	return &pb.ListPlexSharingsResponse{PlexSharings: out, NextPageToken: next}, nil
}

func (s plexSharingService) CreatePlexSharing(ctx context.Context, req *pb.CreatePlexSharingRequest) (*pb.PlexSharing, error) {
	return plexSharings.create(ctx, s.Server, req.GetPlexSharing())
}

func (s plexSharingService) UpdatePlexSharing(ctx context.Context, req *pb.UpdatePlexSharingRequest) (*pb.PlexSharing, error) {
	return plexSharings.update(ctx, s.Server, req.GetPlexSharing(), req.GetUpdateMask().GetPaths())
}

func (s plexSharingService) DeletePlexSharing(ctx context.Context, req *pb.DeletePlexSharingRequest) (*pb.DeletePlexSharingResponse, error) {
	return &pb.DeletePlexSharingResponse{}, plexSharings.remove(ctx, s.Server, req.GetId())
}
