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

package dataserver_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestAuthorizeAnswersEachAccountsRole (2026-12-15 Plex sign-in design
// §2.2): the owner by the id its PlexSharing carries, an Active user marked
// admin, an Active user whose share allows downloads, and nobody else.
func TestAuthorizeAnswersEachAccountsRole(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	require.NoError(t, r.api.Create(ctx, &catalogv1.PlexSharing{
		Namespace: ns, Name: "plex",
		Spec:   catalogv1.PlexSharingSpec{OPDSGeneration: 3},
		Status: catalogv1.PlexSharingStatus{Owner: "Boss", OwnerID: 100},
	}))
	user := func(name string, id int64, state catalogv1.PlexUserState, admin, downloads bool) {
		require.NoError(t, r.api.Create(ctx, &catalogv1.PlexUser{
			Namespace: ns, Name: name,
			Spec: catalogv1.PlexUserSpec{
				Account: name + "@example.com", Admin: admin, OPDSGeneration: id % 7,
				Share: catalogv1.PlexShare{AllowDownloads: downloads},
			},
			Status: catalogv1.PlexUserStatus{State: state, ID: id, Username: name, Email: name + "@mail.example"},
		}))
	}
	user("ada", 201, catalogv1.PlexUserActive, true, false)
	user("bea", 202, catalogv1.PlexUserActive, false, true)
	user("cyd", 203, catalogv1.PlexUserActive, false, false)
	user("dee", 204, catalogv1.PlexUserInvited, true, true)
	user("eve", 0, catalogv1.PlexUserState(""), false, true)

	for _, tc := range []struct {
		name  string
		req   *pb.AuthorizeRequest
		role  pb.Role
		id    int64
		gen   int64
		user  string
		cause string
	}{
		{"the owner by id", &pb.AuthorizeRequest{PlexAccountId: 100}, pb.Role_ROLE_ADMIN, 100, 3, "", "owner"},
		{"the owner by username, without case", &pb.AuthorizeRequest{Login: "boss"}, pb.Role_ROLE_ADMIN, 100, 3, "", "owner"},
		{"an admin user", &pb.AuthorizeRequest{PlexAccountId: 201}, pb.Role_ROLE_ADMIN, 201, 5, ns + "/ada", "admin"},
		{"a reader by id", &pb.AuthorizeRequest{PlexAccountId: 202}, pb.Role_ROLE_READER, 202, 6, ns + "/bea", "downloads"},
		{"a reader by email", &pb.AuthorizeRequest{Login: "BEA@mail.example"}, pb.Role_ROLE_READER, 202, 6, ns + "/bea", "downloads"},
		{"a reader by the spec's account", &pb.AuthorizeRequest{Login: "bea@example.com"}, pb.Role_ROLE_READER, 202, 6, ns + "/bea", "downloads"},
		{"no downloads", &pb.AuthorizeRequest{PlexAccountId: 203}, pb.Role_ROLE_UNSPECIFIED, 203, 0, ns + "/cyd", "does not allow downloads"},
		{"not Active, though admin", &pb.AuthorizeRequest{PlexAccountId: 204}, pb.Role_ROLE_UNSPECIFIED, 204, 1, ns + "/dee", "Invited"},
		{"no account id yet", &pb.AuthorizeRequest{Login: "eve"}, pb.Role_ROLE_UNSPECIFIED, 0, 0, ns + "/eve", "not yet reported"},
		{"a stranger", &pb.AuthorizeRequest{PlexAccountId: 999}, pb.Role_ROLE_UNSPECIFIED, 999, 0, "", "neither"},
		{"an id never matches a user without one", &pb.AuthorizeRequest{PlexAccountId: 0, Login: "nobody"}, pb.Role_ROLE_UNSPECIFIED, 0, 0, "", "neither"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := r.c.Access.Authorize(ctx, tc.req)
			require.NoError(t, err)
			assert.Equal(t, tc.role, p.GetRole())
			assert.Equal(t, tc.id, p.GetPlexAccountId())
			assert.Equal(t, tc.gen, p.GetOpdsGeneration())
			assert.Equal(t, tc.user, p.GetPlexUser())
			assert.Contains(t, p.GetReason(), tc.cause)
		})
	}

	_, err := r.c.Access.Authorize(ctx, &pb.AuthorizeRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a request naming no account is refused")
}

// TestAuthorizeWaitsForTheOwnersID: before the manager has read the owner's
// account id, the owner's username grants nothing, since an app password is
// derived from the id.
func TestAuthorizeWaitsForTheOwnersID(t *testing.T) {
	r := newRig(t, false, "", "")
	require.NoError(t, r.api.Create(t.Context(), &catalogv1.PlexSharing{
		Namespace: ns, Name: "plex",
		Status: catalogv1.PlexSharingStatus{Owner: "Boss"},
	}))
	p, err := r.c.Access.Authorize(t.Context(), &pb.AuthorizeRequest{Login: "Boss"})
	require.NoError(t, err)
	assert.Equal(t, pb.Role_ROLE_UNSPECIFIED, p.GetRole())
}
