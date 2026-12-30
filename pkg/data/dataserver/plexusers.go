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
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// The Plex users, invites and sharing (the 2026-12-02 plex users design):
// settings kinds whose settings a person writes and whose state, but for
// an invite's, is the manager's.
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

// PlexAccounts is plex.tv as the owner's token reaches it, for what the
// service asks of it. It is the manager's Plex users reconciler, which
// makes every other call of plex.tv: the caller fills it before the service
// runs.
type PlexAccounts struct {
	// SetAvatar sets a profile image: the owner's own when member is 0,
	// else that of the managed member of the owner's Plex Home with that
	// plex.tv id, and asks for namespace's statuses to be read again. nil
	// where the manager reconciles no Plex users.
	SetAvatar func(ctx context.Context, namespace string, member int64, image []byte) error
	// CreateManaged makes a managed member of the owner's Plex Home with a
	// restriction profile (empty for none) and asks for namespace's statuses
	// to be read again. It answers sharing.ErrMemberExists for a name the
	// Home has. nil where the manager reconciles no Plex users.
	CreateManaged func(ctx context.Context, namespace, name, profile string) (sharing.HomeMember, error)
}

// SetPlexAvatar sets a profile image on plex.tv. The owner's own needs
// only that a PlexSharing has read who the owner is; a PlexUser's needs the
// account to be a managed member of the owner's Plex Home, since plex.tv
// lets the owner set no other account's image: one with a sign-in of its
// own sets it at plex.tv.
func (s plexSharingService) SetPlexAvatar(ctx context.Context, req *pb.SetPlexAvatarRequest) (*pb.SetPlexAvatarResponse, error) {
	if s.plexAccounts == nil || s.plexAccounts.SetAvatar == nil {
		return nil, status.Error(codes.FailedPrecondition, "the manager reconciles no Plex users, so it has no way to plex.tv")
	}
	image := req.GetImage()
	switch kind := http.DetectContentType(image); {
	case len(image) == 0:
		return nil, status.Error(codes.InvalidArgument, "the request carries no image")
	case len(image) > sharing.MaxAvatarBytes:
		return nil, status.Errorf(codes.InvalidArgument, "the image is %d bytes, more than the %d a profile image may be", len(image), sharing.MaxAvatarBytes)
	case kind != "image/png" && kind != "image/jpeg":
		return nil, status.Errorf(codes.InvalidArgument, "the image is %s, neither a PNG nor a JPEG", kind)
	}
	var member int64
	if id := req.GetPlexUser(); id != "" {
		var u catalogv1alpha1.PlexUser
		if err := s.read(ctx, plexUsers.GVK, id, &u); err != nil {
			return nil, refusal(err)
		}
		switch st := u.Status; {
		case st.ID == 0:
			return nil, status.Errorf(codes.FailedPrecondition, "plex.tv has not yet reported %s's account", u.Spec.Account)
		case !ManagedMember(&u):
			return nil, status.Errorf(codes.FailedPrecondition, "%s has a Plex account of their own, whose image only they can set, at plex.tv", cmp.Or(st.Title, st.Username, u.Spec.Account))
		}
		member = u.Status.ID
	}
	if err := s.plexAccounts.SetAvatar(ctx, s.namespace, member, image); err != nil {
		if errors.Is(err, sharing.ErrAvatar) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		// Not Unavailable: the service answered, plex.tv did not.
		return nil, status.Errorf(codes.Unknown, "plex.tv did not take the image: %v", err)
	}
	return &pb.SetPlexAvatarResponse{}, nil
}

// CreatePlexHomeMember makes a managed member of the owner's Plex Home on
// plex.tv. It writes no object: a PlexUser that declares the member is the
// caller's to create.
func (s plexSharingService) CreatePlexHomeMember(ctx context.Context, req *pb.CreatePlexHomeMemberRequest) (*pb.CreatePlexHomeMemberResponse, error) {
	if s.plexAccounts == nil || s.plexAccounts.CreateManaged == nil {
		return nil, status.Error(codes.FailedPrecondition, "the manager reconciles no Plex users, so it has no way to plex.tv")
	}
	name, profile := strings.TrimSpace(req.GetName()), req.GetRestrictionProfile()
	switch {
	case name == "":
		return nil, status.Error(codes.InvalidArgument, "the member has no name")
	case utf8.RuneCountInString(name) > 254:
		return nil, status.Error(codes.InvalidArgument, "the name is longer than 254 characters")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return nil, status.Error(codes.InvalidArgument, "the name holds a control character")
	case !sharing.ValidRestrictionProfile(profile):
		return nil, status.Errorf(codes.InvalidArgument, "the restriction profile is none of %s, %s and %s", sharing.ProfileYoungerKid, sharing.ProfileOlderKid, sharing.ProfileTeen)
	}
	m, err := s.plexAccounts.CreateManaged(ctx, s.namespace, name, profile)
	if err != nil {
		if errors.Is(err, sharing.ErrMemberExists) {
			return nil, status.Errorf(codes.AlreadyExists, "the Plex Home already has a member named %s", name)
		}
		return nil, status.Errorf(codes.Unknown, "plex.tv did not make the member: %v", err)
	}
	return &pb.CreatePlexHomeMemberResponse{Id: m.ID, Title: m.Title}, nil
}

// ManagedMember reports whether a PlexUser is a managed member of the
// owner's Plex Home as plex.tv last reported it: a member with no
// username and no email, one the owner made, which has no sign-in of its
// own.
func ManagedMember(u *catalogv1alpha1.PlexUser) bool {
	st := u.Status
	return st.ID != 0 && st.Home && st.Username == "" && st.Email == ""
}
