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

package actions_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/yaml"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestNewPlexInviteCodeMatchesTheCRDsPattern reads the pattern from the
// generated CRD, so a code the ui makes is one the apiserver admits.
func TestNewPlexInviteCodeMatchesTheCRDsPattern(t *testing.T) {
	raw, err := os.ReadFile("../../config/crd/bases/catalog.clustarr.io_plexinvites.yaml")
	require.NoError(t, err)
	var crd struct {
		Spec struct {
			Versions []struct {
				Schema struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Spec struct {
								Properties struct {
									Code struct {
										Pattern string `json:"pattern"`
									} `json:"code"`
								} `json:"properties"`
							} `json:"spec"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"schema"`
			} `json:"versions"`
		} `json:"spec"`
	}
	require.NoError(t, yaml.Unmarshal(raw, &crd))
	pattern := crd.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec.Properties.Code.Pattern
	require.NotEmpty(t, pattern)
	re := regexp.MustCompile(pattern)
	seen := map[string]bool{}
	for range 200 {
		code, err := actions.NewPlexInviteCode()
		require.NoError(t, err)
		require.Regexp(t, re, code)
		require.False(t, seen[code], "codes repeat")
		seen[code] = true
	}
}

func TestPlexUserNameIsAResourceName(t *testing.T) {
	for _, account := range []string{"alice@example.com", "Bob_Smith", "ÉLodie.Ünder+plex@mail.example.org", "@@@"} {
		name := actions.PlexUserName(account)
		assert.Empty(t, validation.IsDNS1123Subdomain(name), "%q -> %q", account, name)
	}
	assert.Equal(t, "alice-example-com", actions.PlexUserName("alice@example.com"))
}

func TestAHomeMembersNameMayHoldSpaces(t *testing.T) {
	for name, ok := range map[string]bool{"Nick": true, "Kid Room": true, "": false, "   ": false, "a\tb": false, strings.Repeat("n", 255): false} {
		assert.Equal(t, ok, actions.ValidPlexHomeName(name) == nil, "%q", name)
	}
	assert.Error(t, actions.ValidPlexUserAccount("Kid Room", false), "an account that is no Home member is a username or email")
	assert.NoError(t, actions.ValidPlexUserAccount("Kid Room", true))
}

func TestValidPlexAccount(t *testing.T) {
	for account, ok := range map[string]bool{
		"alice": true, "alice@example.com": true, "": false, "a b": false, "tab\there": false,
		string(make([]byte, 255)): false,
	} {
		assert.Equal(t, ok, actions.ValidPlexAccount(account) == nil, "%q", account)
	}
}

func TestJoinUserTakesTheInvitesShareAndAccess(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	cr := &catalogv1alpha1.PlexInvite{
		ObjectMeta: metav1.ObjectMeta{Name: "invite-abc"},
		Spec: catalogv1alpha1.PlexInviteSpec{
			Code: "x", Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowLiveTV: true},
			AccessDuration: &metav1.Duration{Duration: 7 * 24 * time.Hour},
		},
	}
	inv := mapping.PlexInvites.Message(cr)
	u := actions.JoinUser(inv, "friend", now)
	assert.Equal(t, "friend", u.GetAccount())
	assert.Equal(t, "invite-abc", u.GetInvite(), "a user names the invite it joined by: that is how its uses are counted")
	assert.True(t, proto.Equal(inv.GetShare(), u.GetShare()))
	require.NotNil(t, u.GetExpires())
	assert.Equal(t, now.Add(7*24*time.Hour), u.GetExpires().AsTime())

	u.Share.Libraries[0] = "changed"
	assert.Equal(t, "Movies", inv.GetShare().GetLibraries()[0], "the user's share is a copy")

	cr.Spec.AccessDuration = nil
	assert.Nil(t, actions.JoinUser(mapping.PlexInvites.Message(cr), "friend", now).GetExpires())
}
