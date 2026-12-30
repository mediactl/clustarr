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
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The Users page's writes (docs/superpowers/specs/2026-12-02-plex-users-design.md):
// a PlexUser's and a PlexInvite's settings, and PlexSharing's defaults,
// each a call of the data service. Their state is the manager's alone.

// PlexSharingName is the PlexSharing the Users page creates and reads.
const PlexSharingName = "plex"

func plexUserService(d Data) pb.PlexUserServiceClient       { return d.PlexUsers }
func plexInviteService(d Data) pb.PlexInviteServiceClient   { return d.PlexInvites }
func plexSharingService(d Data) pb.PlexSharingServiceClient { return d.PlexSharings }

// ValidPlexAccount refuses an account no plex.tv username or email could
// be: empty, longer than 254, or holding a space or a control character.
func ValidPlexAccount(account string) error {
	switch {
	case account == "":
		return fmt.Errorf("%w: a Plex username or email is required", ErrInvalid)
	case len(account) > 254:
		return fmt.Errorf("%w: a Plex username or email is at most 254 characters", ErrInvalid)
	case strings.IndexFunc(account, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return fmt.Errorf("%w: a Plex username or email holds no spaces", ErrInvalid)
	}
	return nil
}

// ValidPlexHomeName refuses what the owner's Plex Home names no member:
// empty, longer than 254, or holding a control character. A Home's name
// for a member is free text ("Kid Room"), so it may hold spaces.
func ValidPlexHomeName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("%w: the name the Plex Home gives the member is required", ErrInvalid)
	case len(name) > 254:
		return fmt.Errorf("%w: a Plex Home member's name is at most 254 characters", ErrInvalid)
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return fmt.Errorf("%w: a Plex Home member's name holds no control characters", ErrInvalid)
	}
	return nil
}

// ValidPlexUserAccount is ValidPlexAccount, or ValidPlexHomeName for a
// member of the owner's Plex Home (home).
func ValidPlexUserAccount(account string, home bool) error {
	if home {
		return ValidPlexHomeName(account)
	}
	return ValidPlexAccount(account)
}

// PlexUserName is a new PlexUser's resource name, from its account.
func PlexUserName(account string) string {
	return titleName(account, "user-")
}

// JoinUser is the PlexUser an invite makes for account at now: the
// invite's share, its access duration from now as the expiry, and the
// invite named, which is how its uses are counted.
func JoinUser(invite *pb.PlexInvite, account string, now time.Time) *pb.PlexUser {
	u := &pb.PlexUser{Account: account, Invite: invite.GetId()}
	if s := invite.GetShare(); s != nil {
		u.Share = proto.Clone(s).(*pb.PlexShare)
	}
	if d := invite.GetAccessDuration().AsDuration(); d > 0 {
		u.Expires = timestamppb.New(now.Add(d).Truncate(time.Second))
	}
	return u
}

// CreatePlexUser creates a PlexUser named for its account.
func (a *Actions) CreatePlexUser(ctx context.Context, u *pb.PlexUser) (*pb.PlexUser, error) {
	if err := ValidPlexUserAccount(u.GetAccount(), u.GetHome()); err != nil {
		return nil, err
	}
	name := PlexUserName(u.GetAccount())
	if err := validName(name); err != nil {
		return nil, err
	}
	msg := proto.Clone(u).(*pb.PlexUser)
	msg.Id = name
	got, err := ask(ctx, a, "CreatePlexUser", plexUserService, func(ctx context.Context, s pb.PlexUserServiceClient) (*pb.PlexUser, error) {
		return s.CreatePlexUser(ctx, &pb.CreatePlexUserRequest{PlexUser: msg})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex user created", "name", name)
	}
	return got, err
}

// UpdatePlexUser replaces a PlexUser's settings whole, as long as they are
// still at generation, the one the editor read: one edited since is
// [ErrConflict]. The account and invite are immutable: the CRD refuses a
// change to either.
func (a *Actions) UpdatePlexUser(ctx context.Context, name string, generation int64, u *pb.PlexUser) error {
	if err := heldUpdate(name, generation); err != nil {
		return err
	}
	msg := proto.Clone(u).(*pb.PlexUser)
	msg.Id, msg.Generation = name, generation
	_, err := ask(ctx, a, "UpdatePlexUser", plexUserService, func(ctx context.Context, s pb.PlexUserServiceClient) (*pb.PlexUser, error) {
		return s.UpdatePlexUser(ctx, &pb.UpdatePlexUserRequest{PlexUser: msg, UpdateMask: &fieldmaskpb.FieldMask{Paths: userEditorFields}})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex user updated", "name", name)
	}
	return err
}

// DeletePlexUser deletes a PlexUser; the manager's finalizer removes the
// share first.
func (a *Actions) DeletePlexUser(ctx context.Context, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	_, err := ask(ctx, a, "DeletePlexUser", plexUserService, func(ctx context.Context, s pb.PlexUserServiceClient) (*pb.DeletePlexUserResponse, error) {
		return s.DeletePlexUser(ctx, &pb.DeletePlexUserRequest{Id: name})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex user deleted", "name", name)
	}
	return err
}

// plexInviteCodeAlphabet leaves out the letters and digits read alike.
const plexInviteCodeAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// NewPlexInviteCode is a random 16-character code: about 93 bits.
func NewPlexInviteCode() (string, error) {
	return randomOf(plexInviteCodeAlphabet, 16)
}

// plexInviteSuffixAlphabet is a resource name's: lower case, no vowels,
// as the apiserver's generated names.
const plexInviteSuffixAlphabet = "bcdfghjklmnpqrstvwxz2456789"

// randomOf is n characters of alphabet, each drawn at random.
func randomOf(alphabet string, n int) (string, error) {
	b := make([]byte, n)
	limit := big.NewInt(int64(len(alphabet)))
	for i := range b {
		c, err := rand.Int(rand.Reader, limit)
		if err != nil {
			return "", fmt.Errorf("actions: random: %w", err)
		}
		b[i] = alphabet[c.Int64()]
	}
	return string(b), nil
}

// CreatePlexInvite creates a PlexInvite named "invite-" and five random
// characters, with a new code when inv has none. A name already taken is
// drawn again, a few times.
func (a *Actions) CreatePlexInvite(ctx context.Context, inv *pb.PlexInvite) (*pb.PlexInvite, error) {
	msg := proto.Clone(inv).(*pb.PlexInvite)
	if msg.GetCode() == "" {
		code, err := NewPlexInviteCode()
		if err != nil {
			return nil, err
		}
		msg.Code = code
	}
	for range 3 {
		suffix, err := randomOf(plexInviteSuffixAlphabet, 5)
		if err != nil {
			return nil, err
		}
		msg.Id = "invite-" + suffix
		got, err := ask(ctx, a, "CreatePlexInvite", plexInviteService, func(ctx context.Context, s pb.PlexInviteServiceClient) (*pb.PlexInvite, error) {
			return s.CreatePlexInvite(ctx, &pb.CreatePlexInviteRequest{PlexInvite: msg})
		})
		if errors.Is(err, ErrConflict) {
			continue
		}
		if err == nil {
			logging.FromContext(ctx).Info("ui action: Plex invite created", "name", msg.Id)
		}
		return got, err
	}
	return nil, fmt.Errorf("%w: no free invite name", ErrConflict)
}

// UpdatePlexInvite replaces a PlexInvite's settings whole, held to the
// generation the editor read. The code is immutable.
func (a *Actions) UpdatePlexInvite(ctx context.Context, name string, generation int64, inv *pb.PlexInvite) error {
	if err := heldUpdate(name, generation); err != nil {
		return err
	}
	msg := proto.Clone(inv).(*pb.PlexInvite)
	msg.Id, msg.Generation = name, generation
	_, err := ask(ctx, a, "UpdatePlexInvite", plexInviteService, func(ctx context.Context, s pb.PlexInviteServiceClient) (*pb.PlexInvite, error) {
		return s.UpdatePlexInvite(ctx, &pb.UpdatePlexInviteRequest{PlexInvite: msg})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex invite updated", "name", name)
	}
	return err
}

// DeletePlexInvite deletes a PlexInvite. The users who joined by it stay.
func (a *Actions) DeletePlexInvite(ctx context.Context, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	_, err := ask(ctx, a, "DeletePlexInvite", plexInviteService, func(ctx context.Context, s pb.PlexInviteServiceClient) (*pb.DeletePlexInviteResponse, error) {
		return s.DeletePlexInvite(ctx, &pb.DeletePlexInviteRequest{Id: name})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex invite deleted", "name", name)
	}
	return err
}

// EnsurePlexSharing creates the PlexSharing the Users page reads
// (PlexSharingName) with no defaults; one that exists is left as it is.
func (a *Actions) EnsurePlexSharing(ctx context.Context) error {
	_, err := ask(ctx, a, "EnsurePlexSharing", plexSharingService, func(ctx context.Context, s pb.PlexSharingServiceClient) (*pb.PlexSharing, error) {
		return s.CreatePlexSharing(ctx, &pb.CreatePlexSharingRequest{PlexSharing: &pb.PlexSharing{Id: PlexSharingName}})
	})
	if errors.Is(err, ErrConflict) {
		err = nil
	}
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex sharing set up", "name", PlexSharingName)
	}
	return err
}

// UpdatePlexSharing replaces a PlexSharing's settings (its defaults), held
// to the generation the editor read.
func (a *Actions) UpdatePlexSharing(ctx context.Context, name string, generation int64, defaults *pb.PlexShare) error {
	if err := heldUpdate(name, generation); err != nil {
		return err
	}
	msg := &pb.PlexSharing{Id: name, Generation: generation, Defaults: defaults}
	_, err := ask(ctx, a, "UpdatePlexSharing", plexSharingService, func(ctx context.Context, s pb.PlexSharingServiceClient) (*pb.PlexSharing, error) {
		return s.UpdatePlexSharing(ctx, &pb.UpdatePlexSharingRequest{PlexSharing: msg, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"defaults"}}})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: Plex sharing defaults updated", "name", name)
	}
	return err
}

// userEditorFields are the settings the user editor holds: an update from
// it replaces these and keeps the rest -- the OPDS app password's
// generation above all, which a reset alone raises (2026-12-15 Plex sign-in
// design §2.4). The profile is the editor's whole section: a save that sent
// none clears it.
var userEditorFields = []string{"account", "share", "expires", "invite", "admin", "profile"}

// UpdatePlexOwnerProfile replaces what is declared about the server's owner
// for the recommender (PlexSharing spec.ownerProfile), held to the
// generation the editor read; nil clears it. Nothing else of the sharing is
// written, and the profile is never logged.
func (a *Actions) UpdatePlexOwnerProfile(ctx context.Context, name string, generation int64, profile *pb.PlexPersonProfile) error {
	if err := heldUpdate(name, generation); err != nil {
		return err
	}
	msg := &pb.PlexSharing{Id: name, Generation: generation, OwnerProfile: profile}
	_, err := ask(ctx, a, "UpdatePlexOwnerProfile", plexSharingService, func(ctx context.Context, s pb.PlexSharingServiceClient) (*pb.PlexSharing, error) {
		return s.UpdatePlexSharing(ctx, &pb.UpdatePlexSharingRequest{PlexSharing: msg, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"owner_profile"}}})
	})
	if err == nil {
		logging.FromContext(ctx).InfoContext(ctx, "ui action: Plex owner profile updated", "name", name)
	}
	return err
}

// SetPlexAvatar sets a profile image on plex.tv: the owner's own when
// plexUser is empty, else that of the PlexUser named, which must be a
// managed member of the owner's Plex Home (plex.tv lets the owner set no
// other account's). It is no spec patch and writes no object: the data
// service has the manager send the image to plex.tv on the owner's token,
// and the image's new address is in the PlexSharing's or the PlexUser's
// state once the manager has read plex.tv again. image is a PNG or a JPEG.
func (a *Actions) SetPlexAvatar(ctx context.Context, plexUser string, image []byte) error {
	if len(image) == 0 {
		return fmt.Errorf("%w: choose an image", ErrInvalid)
	}
	if _, name, ok := strings.Cut(plexUser, "/"); ok {
		plexUser = name
	}
	_, err := ask(ctx, a, "SetPlexAvatar", plexSharingService, func(ctx context.Context, c pb.PlexSharingServiceClient) (*pb.SetPlexAvatarResponse, error) {
		return c.SetPlexAvatar(ctx, &pb.SetPlexAvatarRequest{PlexUser: plexUser, Image: image})
	})
	if err != nil {
		return err
	}
	logging.FromContext(ctx).Info("ui action: Plex profile image set", "plexUser", plexUser, "bytes", len(image))
	return nil
}

// CreatePlexHomeMember makes a managed member of the owner's Plex Home on
// plex.tv: a profile with no Plex account of its own, under a restriction
// profile (little_kid, older_kid, teen) or none when profile is empty. It
// writes no object: the data service has the manager ask plex.tv on the
// owner's token, and declaring the member is a PlexUser's (home) to create.
// A name the Home has is [ErrConflict].
func (a *Actions) CreatePlexHomeMember(ctx context.Context, name, profile string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("%w: name the member", ErrInvalid)
	}
	_, err := ask(ctx, a, "CreatePlexHomeMember", plexSharingService, func(ctx context.Context, c pb.PlexSharingServiceClient) (*pb.CreatePlexHomeMemberResponse, error) {
		return c.CreatePlexHomeMember(ctx, &pb.CreatePlexHomeMemberRequest{Name: name, RestrictionProfile: profile})
	})
	if err != nil {
		return err
	}
	logging.FromContext(ctx).InfoContext(ctx, "ui action: Plex Home member created")
	return nil
}

// ResetAppPassword raises the OPDS app password generation of the account a
// sign-in answered for: the PlexUser named "namespace/name", or, with none,
// the owner's PlexSharing. Every password issued before stops working.
func (a *Actions) ResetAppPassword(ctx context.Context, plexUser string) error {
	if plexUser == "" {
		_, err := ask(ctx, a, "ResetAppPassword", plexSharingService, func(ctx context.Context, s pb.PlexSharingServiceClient) (*pb.PlexSharing, error) {
			ps, err := s.GetPlexSharing(ctx, &pb.GetPlexSharingRequest{Id: PlexSharingName})
			if err != nil {
				return nil, err
			}
			msg := &pb.PlexSharing{Id: PlexSharingName, Generation: ps.GetGeneration(), OpdsGeneration: ps.GetOpdsGeneration() + 1}
			return s.UpdatePlexSharing(ctx, &pb.UpdatePlexSharingRequest{PlexSharing: msg, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"opds_generation"}}})
		})
		if err == nil {
			logging.FromContext(ctx).InfoContext(ctx, "ui action: the owner's app password reset")
		}
		return err
	}
	_, name, ok := strings.Cut(plexUser, "/")
	if !ok {
		return fmt.Errorf("%w: %q is not namespace/name", ErrInvalid, plexUser)
	}
	if err := validName(name); err != nil {
		return err
	}
	_, err := ask(ctx, a, "ResetAppPassword", plexUserService, func(ctx context.Context, s pb.PlexUserServiceClient) (*pb.PlexUser, error) {
		u, err := s.GetPlexUser(ctx, &pb.GetPlexUserRequest{Id: name})
		if err != nil {
			return nil, err
		}
		msg := &pb.PlexUser{Id: name, Generation: u.GetGeneration(), OpdsGeneration: u.GetOpdsGeneration() + 1}
		return s.UpdatePlexUser(ctx, &pb.UpdatePlexUserRequest{PlexUser: msg, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"opds_generation"}}})
	})
	if err == nil {
		logging.FromContext(ctx).InfoContext(ctx, "ui action: a user's app password reset", "name", name)
	}
	return err
}

// heldUpdate refuses an update of a name no object could have, or one
// that says no generation was read.
func heldUpdate(name string, generation int64) error {
	if err := validName(name); err != nil {
		return err
	}
	if generation < 1 {
		return fmt.Errorf("%w: no generation read", ErrInvalid)
	}
	return nil
}
