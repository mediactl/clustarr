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

package users

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

const createManaged = "/api/v2/home/users/restricted"

func TestAManagedMemberIsMadeOnPlexTV(t *testing.T) {
	g := newRig(t)
	m, err := g.r.CreateManaged(t.Context(), "ns", "  Ava ", sharing.ProfileTeen)
	require.NoError(t, err)
	assert.Equal(t, "Ava", m.Title)
	assert.NotZero(t, m.ID)
	assert.True(t, m.Managed)
	require.Len(t, g.f.Users, 1)
	u := g.f.Users[0]
	assert.Equal(t, "Ava", u.Title)
	assert.True(t, u.Home)
	assert.Empty(t, u.Username, "a managed member has no account")
	assert.Equal(t, sharing.ProfileTeen, u.RestrictionProfile)
	assert.EqualValues(t, m.ID, u.ID)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, createManaged))
}

func TestAManagedMemberTheHomeHasIsNotMadeAgain(t *testing.T) {
	for _, name := range []string{"Kid", "kid", " KID ", "owner"} {
		g := newRig(t)
		g.f.Users = append(g.f.Users, sharingtest.User{ID: 31, Title: "Kid", Home: true})
		_, err := g.r.CreateManaged(t.Context(), "ns", name, "")
		require.ErrorIs(t, err, sharing.ErrMemberExists, name)
		assert.Zero(t, g.f.Count(http.MethodPost, createManaged), name)
	}
}

func TestAManagedMemberIsNotMadeWhenTheHomeCannotBeRead(t *testing.T) {
	g := newRig(t)
	g.f.Fail["GET /api/v2/home/users"] = http.StatusBadGateway
	_, err := g.r.CreateManaged(t.Context(), "ns", "Ava", "")
	require.Error(t, err)
	assert.False(t, errors.Is(err, sharing.ErrMemberExists)) //nolint:testifylint // a negative, which NotErrorIs reads the same
	assert.Zero(t, g.f.Count(http.MethodPost, createManaged))
	assert.Empty(t, g.f.Users)
}

func TestAManagedMemberPlexTVRefusesIsAnError(t *testing.T) {
	g := newRig(t)
	g.f.Fail["POST "+createManaged] = http.StatusUnprocessableEntity
	_, err := g.r.CreateManaged(t.Context(), "ns", "Ava", "")
	require.Error(t, err)
	assert.Empty(t, g.f.Users)
}

func TestAManagedMemberMadeIsGivenAShareByItsPlexUser(t *testing.T) {
	g := newRig(t)
	_, err := g.r.CreateManaged(t.Context(), "ns", "Ava", sharing.ProfileYoungerKid)
	require.NoError(t, err)
	u := homeUser("Ava", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, "gave Ava a share of "+sharingtest.ServerName, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	assert.True(t, u.Status.Home)
	assert.EqualValues(t, g.f.Users[0].ID, u.Status.ID)
	made := madeShares(t, g.f)
	require.Len(t, made, 1)
	assert.EqualValues(t, g.f.Users[0].ID, made[0].Invited)
}
