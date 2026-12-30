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
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

type madeMember struct{ name, profile string }

func newManagedRig(t *testing.T, answer func(name, profile string) (sharing.HomeMember, error)) (pb.PlexSharingServiceClient, *[]madeMember) {
	t.Helper()
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	var made []madeMember
	dc := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns, PlexAccounts: &dataserver.PlexAccounts{
		CreateManaged: func(_ context.Context, namespace, name, profile string) (sharing.HomeMember, error) {
			assert.Equal(t, ns, namespace)
			made = append(made, madeMember{name, profile})
			return answer(name, profile)
		},
	}})
	return dc.PlexSharings, &made
}

func TestCreatePlexHomeMemberMakesOneWithTheNameAndProfileTrimmed(t *testing.T) {
	c, made := newManagedRig(t, func(name, _ string) (sharing.HomeMember, error) {
		return sharing.HomeMember{ID: 800000200, Title: name}, nil
	})
	out, err := c.CreatePlexHomeMember(t.Context(), &pb.CreatePlexHomeMemberRequest{Name: "  Ava ", RestrictionProfile: "teen"})
	require.NoError(t, err)
	assert.EqualValues(t, 800000200, out.GetId())
	assert.Equal(t, "Ava", out.GetTitle())
	assert.Equal(t, []madeMember{{"Ava", "teen"}}, *made)
}

func TestCreatePlexHomeMemberRefuses(t *testing.T) {
	c, made := newManagedRig(t, func(string, string) (sharing.HomeMember, error) { return sharing.HomeMember{}, nil })
	for _, tc := range []struct {
		name string
		req  *pb.CreatePlexHomeMemberRequest
	}{
		{"no name", &pb.CreatePlexHomeMemberRequest{}},
		{"a blank name", &pb.CreatePlexHomeMemberRequest{Name: " \t "}},
		{"a long name", &pb.CreatePlexHomeMemberRequest{Name: strings.Repeat("a", 255)}},
		{"a control character", &pb.CreatePlexHomeMemberRequest{Name: "A\nva"}},
		{"an unknown profile", &pb.CreatePlexHomeMemberRequest{Name: "Ava", RestrictionProfile: "toddler"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.CreatePlexHomeMember(t.Context(), tc.req)
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err), err)
			assert.NotContains(t, status.Convert(err).Message(), "toddler")
		})
	}
	assert.Empty(t, *made)
}

func TestCreatePlexHomeMemberSaysWhoRefused(t *testing.T) {
	c, _ := newManagedRig(t, func(name, _ string) (sharing.HomeMember, error) {
		if name == "Dup" {
			return sharing.HomeMember{}, sharing.ErrMemberExists
		}
		return sharing.HomeMember{}, assert.AnError
	})
	_, err := c.CreatePlexHomeMember(t.Context(), &pb.CreatePlexHomeMemberRequest{Name: "Dup"})
	assert.Equal(t, codes.AlreadyExists, status.Code(err))
	assert.Equal(t, "the Plex Home already has a member named Dup", status.Convert(err).Message())

	_, err = c.CreatePlexHomeMember(t.Context(), &pb.CreatePlexHomeMemberRequest{Name: "Ava"})
	assert.Equal(t, codes.Unknown, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "plex.tv did not make the member")

	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	none := datatest.Serve(t, fake.NewClientBuilder().WithScheme(scheme).Build(), datatest.Options{Namespace: ns})
	_, err = none.PlexSharings.CreatePlexHomeMember(t.Context(), &pb.CreatePlexHomeMemberRequest{Name: "Ava"})
	assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	assert.Contains(t, status.Convert(err).Message(), "reconciles no Plex users")
}
