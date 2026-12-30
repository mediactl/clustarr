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
	"bytes"
	"context"
	"image"
	"image/png"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

// avatarRig is the data service over objs with plex.tv behind it: the fake
// plex.tv, asked through the client the manager asks it with. set are the
// calls the service made: the namespace and the member of each.
type avatarRig struct {
	dc  *dataclient.Client
	tv  *sharingtest.Fake
	set []avatarCall
}

type avatarCall struct {
	namespace string
	member    int64
}

func newAvatarRig(t *testing.T, objs ...client.Object) *avatarRig {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexUser{}, &catalogv1.PlexSharing{}).Build()
	r := &avatarRig{tv: sharingtest.New(t)}
	tv := r.tv.TV()
	r.dc = datatest.Serve(t, c, datatest.Options{Namespace: ns, PlexAccounts: &dataserver.PlexAccounts{
		SetAvatar: func(ctx context.Context, namespace string, member int64, image []byte) error {
			r.set = append(r.set, avatarCall{namespace, member})
			return tv.SetAvatar(ctx, member, image)
		},
	}})
	return r
}

func avatarPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 4, 4))))
	return b.Bytes()
}

func avatarUser(name string, st catalogv1.PlexUserStatus) *catalogv1.PlexUser {
	return &catalogv1.PlexUser{Namespace: ns, Name: name, Spec: catalogv1.PlexUserSpec{Account: name, Home: st.Home}, Status: st}
}

// The owner's own image and a managed Home member's are the two plex.tv
// lets the owner's token set (owner, 2026-12-30: "Managed users and the
// logged in user should display the profile image and allow updates to
// the profile images"). The member is named to plex.tv by the id the
// manager read for it, never by anything the caller sends.
func TestSetPlexAvatarSetsTheOwnersAndAManagedMembers(t *testing.T) {
	r := newAvatarRig(t,
		avatarUser("kid", catalogv1.PlexUserStatus{State: catalogv1.PlexUserActive, ID: 31, Title: "Kid", Home: true}),
	)
	r.tv.Users = []sharingtest.User{{ID: 31, Title: "Kid", Home: true}}
	img := avatarPNG(t)

	_, err := r.dc.PlexSharings.SetPlexAvatar(t.Context(), &pb.SetPlexAvatarRequest{Image: img})
	require.NoError(t, err)
	_, err = r.dc.PlexSharings.SetPlexAvatar(t.Context(), &pb.SetPlexAvatarRequest{PlexUser: "kid", Image: img})
	require.NoError(t, err)

	assert.Equal(t, []avatarCall{{ns, 0}, {ns, 31}}, r.set)
	require.Len(t, r.tv.Avatars, 2)
	assert.Equal(t, sharingtest.Avatar{ContentType: "image/png", Image: img}, r.tv.Avatars[0])
	assert.Equal(t, sharingtest.Avatar{UserID: 31, ContentType: "image/png", Image: img}, r.tv.Avatars[1])
}

// An account with a sign-in of its own sets its image at plex.tv: the
// service says so before anything is sent. So is one plex.tv has not been
// read for, one that does not exist, and what is no image.
func TestSetPlexAvatarRefusesWhatIsNotTheOwnersToSet(t *testing.T) {
	r := newAvatarRig(t,
		avatarUser("friend", catalogv1.PlexUserStatus{State: catalogv1.PlexUserActive, ID: 41, Title: "A Friend", Username: "friend", Email: "friend@example.com"}),
		avatarUser("adult", catalogv1.PlexUserStatus{State: catalogv1.PlexUserActive, ID: 42, Title: "Adult", Username: "adult", Home: true}),
		avatarUser("unread", catalogv1.PlexUserStatus{}),
	)
	img := avatarPNG(t)
	for _, tc := range []struct {
		name string
		req  *pb.SetPlexAvatarRequest
		code codes.Code
		says string
	}{
		{"a friend", &pb.SetPlexAvatarRequest{PlexUser: "friend", Image: img}, codes.FailedPrecondition, "A Friend has a Plex account of their own"},
		{"a Home member with an account", &pb.SetPlexAvatarRequest{PlexUser: "adult", Image: img}, codes.FailedPrecondition, "Adult has a Plex account of their own"},
		{"not yet read", &pb.SetPlexAvatarRequest{PlexUser: "unread", Image: img}, codes.FailedPrecondition, "has not yet reported"},
		{"nobody", &pb.SetPlexAvatarRequest{PlexUser: "ghost", Image: img}, codes.NotFound, ""},
		{"no image", &pb.SetPlexAvatarRequest{}, codes.InvalidArgument, "no image"},
		{"not an image", &pb.SetPlexAvatarRequest{Image: []byte("<svg/>")}, codes.InvalidArgument, "neither a PNG nor a JPEG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.dc.PlexSharings.SetPlexAvatar(t.Context(), tc.req)
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err), err)
			assert.Contains(t, status.Convert(err).Message(), tc.says)
		})
	}
	assert.Empty(t, r.set, "plex.tv was asked nothing")
	assert.Empty(t, r.tv.Avatars)
}

// plex.tv's refusal is plex.tv's, not the service being away; and a
// manager that reconciles no Plex users has no way there.
func TestSetPlexAvatarSaysWhoDidNotAnswer(t *testing.T) {
	r := newAvatarRig(t)
	r.tv.Fail["PUT /api/v2/user"] = 500
	_, err := r.dc.PlexSharings.SetPlexAvatar(t.Context(), &pb.SetPlexAvatarRequest{Image: avatarPNG(t)})
	require.Error(t, err)
	assert.Equal(t, codes.Unknown, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "plex.tv did not take the image")

	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	none := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns})
	_, err = none.PlexSharings.SetPlexAvatar(t.Context(), &pb.SetPlexAvatarRequest{Image: avatarPNG(t)})
	require.Error(t, err)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "reconciles no Plex users")
}

// The account page shows the signed-in account's name and image: the
// owner's from its PlexSharing, a user's from its PlexUser.
func TestAuthorizeCarriesTheAccountsNameAndImage(t *testing.T) {
	r := newAvatarRig(t,
		&catalogv1.PlexSharing{Namespace: ns, Name: "plex", Status: catalogv1.PlexSharingStatus{
			Owner: "boss", OwnerID: 100, OwnerTitle: "The Boss", OwnerThumb: "https://plex.tv/users/a/avatar?c=1",
		}},
		avatarUser("friend", catalogv1.PlexUserStatus{State: catalogv1.PlexUserActive, ID: 41, Title: "A Friend", Username: "friend", Thumb: "https://plex.tv/users/b/avatar?c=2"}),
	)
	owner, err := r.dc.Access.Authorize(t.Context(), &pb.AuthorizeRequest{PlexAccountId: 100})
	require.NoError(t, err)
	assert.Equal(t, "The Boss", owner.GetTitle())
	assert.Equal(t, "https://plex.tv/users/a/avatar?c=1", owner.GetThumb())
	friend, err := r.dc.Access.Authorize(t.Context(), &pb.AuthorizeRequest{PlexAccountId: 41})
	require.NoError(t, err)
	assert.Equal(t, "A Friend", friend.GetTitle())
	assert.Equal(t, "https://plex.tv/users/b/avatar?c=2", friend.GetThumb())
}
