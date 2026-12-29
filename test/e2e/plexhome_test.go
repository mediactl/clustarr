//go:build e2e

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

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

// homeGuest is a member the owner added to the Plex Home from a Plex app:
// a name, no username, and no share of a server, so the Plex apps show it
// no library and plex.tv's list of users has no row of it (owner's talos,
// 2026-12-29).
const homeGuest = "E2E Guest"

// TestAHomeMemberWithNoShareIsListedThenGivenOne is that member from
// nothing to a share, on the real manager against config/e2e's plex-stub
// (the Users page's row and what Give Access opens are ui/users_test.go's,
// over the data service):
//
//   - a PlexSharing lists the member as Unshared;
//   - nothing is sent to plex.tv for it, with adopting on: adopting states
//     shares as plex.tv holds them and gives nobody a library;
//   - a PlexUser with spec.home that names the member has the share made,
//     by the member's id and with the spec's one library, and reads Active;
//   - and the PlexSharing lists the member no longer.
func TestAHomeMemberWithNoShareIsListedThenGivenOne(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()

	sweepHomeLeftovers(ctx, t)
	guestID := int(1_000_000 + time.Now().Unix()%1_000_000)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{{ID: guestID, Title: homeGuest, Home: true}}, nil)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = stubTry(c, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	})
	made := func() []homeShare { return homeSharesMade(ctx, t, plexURL, guestID) }

	// ---- listed, and nothing sent ----
	sharing := &catalogv1alpha1.PlexSharing{
		Name: uniqueName("e2e-home-sharing"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexSharingSpec{Adopt: true},
	}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), sharing) })
	listed := func(s *catalogv1alpha1.PlexSharing) *catalogv1alpha1.PlexUnmanagedUser {
		i := slices.IndexFunc(s.Status.Unmanaged, func(u catalogv1alpha1.PlexUnmanagedUser) bool { return u.ID == int64(guestID) })
		if i < 0 {
			return nil
		}
		return &s.Status.Unmanaged[i]
	}
	describeSharing := func() string {
		var s catalogv1alpha1.PlexSharing
		if err := k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sharing), &s); err != nil {
			return fmt.Sprintf("PlexSharing %s: %v", sharing.Name, err)
		}
		return fmt.Sprintf("PlexSharing %s: unmanaged=%+v conditions=%+v", s.Name, s.Status.Unmanaged, s.Status.Conditions)
	}
	waitFor(t, ctx, 3*time.Minute, "the PlexSharing lists the Home member as Unshared", func(ctx context.Context) (bool, error) {
		var s catalogv1alpha1.PlexSharing
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &s); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		row := listed(&s)
		return row != nil && row.State == catalogv1alpha1.PlexUserUnshared && row.Home && row.Title == homeGuest, nil
	}, describeSharing)
	assert.Empty(t, made(), "nothing is sent to plex.tv for a member nobody declared")
	var declared catalogv1alpha1.PlexUserList
	require.NoError(t, k8sClient.List(ctx, &declared, client.InNamespace(Namespace)))
	assert.False(t, slices.ContainsFunc(declared.Items, func(u catalogv1alpha1.PlexUser) bool { return u.Spec.Account == homeGuest }),
		"adopting declares no member that holds no share")

	// ---- declared: Give Access creates this PlexUser ----
	member := &catalogv1alpha1.PlexUser{
		Name: uniqueName("e2e-home-guest"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexUserSpec{
			Account: homeGuest, Home: true,
			Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, member))
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), member) })
	waitFor(t, ctx, 3*time.Minute, "the member holds a share of Movies and reads Active", func(ctx context.Context) (bool, error) {
		var u catalogv1alpha1.PlexUser
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(member), &u); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return u.Status.State == catalogv1alpha1.PlexUserActive && u.Status.ID == int64(guestID) && u.Status.Home &&
			u.Status.Observed != nil && slices.Equal(u.Status.Observed.Libraries, []string{"Movies"}) && u.Status.Observed.AllowDownloads, nil
	}, describePlexUser(client.ObjectKeyFromObject(member)))

	shares := made()
	require.Len(t, shares, 1, "the share is made once")
	assert.Equal(t, sharingtest.Machine, shares[0].Machine)
	assert.Equal(t, []int{10}, shares[0].IDs, "Movies, by plex.tv's id of the section")
	assert.Equal(t, true, shares[0].Settings["allowSync"])

	waitFor(t, ctx, 3*time.Minute, "the PlexSharing lists the member no longer", func(ctx context.Context) (bool, error) {
		var s catalogv1alpha1.PlexSharing
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &s); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return listed(&s) == nil, nil
	}, describeSharing)
	assert.Len(t, made(), 1, "and no second share is asked for")
}

// homeKid is a second such member, for the sharing that shares with the
// Home: the PlexUser the manager declares for it takes its name from this
// one, which sweepHomeLeftovers knows by its first letters.
const homeKid = "E2E Home Kid"

// TestSharingWithTheHomeGivesAMemberWithNoShareOne is a member the owner
// added to the Plex Home, under a PlexSharing with spec.shareHome: nobody
// declares it and nobody is asked, and it comes to hold a share.
//
//   - the manager declares a PlexUser for the member (origin home) on the
//     sharing's defaults, one library;
//   - its share is made, once, by the member's id and with that library,
//     and the PlexUser reads Active;
//   - and the PlexSharing lists the member as holding no share no longer.
func TestSharingWithTheHomeGivesAMemberWithNoShareOne(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), scenarioTimeout)
	defer cancel()
	requireFixtureService(ctx, t, "plex-stub")
	plexURL, stopPlex := portForwardService(ctx, t, "plex-stub", 80)
	defer stopPlex()

	sweepHomeLeftovers(ctx, t)
	guestID := int(2_000_000 + time.Now().Unix()%1_000_000)
	stubDo(ctx, t, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{{ID: guestID, Title: homeKid, Home: true}}, nil)
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = stubTry(c, http.MethodPut, plexURL+"/_stub/users", []sharingtest.User{}, nil)
	})

	sharing := &catalogv1alpha1.PlexSharing{
		Name: uniqueName("e2e-home-sharing"), Namespace: Namespace,
		Spec: catalogv1alpha1.PlexSharingSpec{
			ShareHome: true,
			Defaults:  catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, sharing))
	// The sharing first: while it stands, a member whose PlexUser went and
	// whose share the stub forgot would be declared again.
	cleanupUnlessFailed(t, func() {
		c, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = k8sClient.Delete(c, sharing)
		var users catalogv1alpha1.PlexUserList
		if err := k8sClient.List(c, &users, client.InNamespace(Namespace)); err == nil {
			for i := range users.Items {
				if users.Items[i].Spec.Account == homeKid {
					_ = k8sClient.Delete(c, &users.Items[i])
				}
			}
		}
	})

	declared := func(ctx context.Context) *catalogv1alpha1.PlexUser {
		var users catalogv1alpha1.PlexUserList
		if err := k8sClient.List(ctx, &users, client.InNamespace(Namespace)); err != nil {
			return nil
		}
		i := slices.IndexFunc(users.Items, func(u catalogv1alpha1.PlexUser) bool { return u.Spec.Account == homeKid })
		if i < 0 {
			return nil
		}
		return &users.Items[i]
	}
	waitFor(t, ctx, 3*time.Minute, "the manager declared the member and it holds a share of Movies", func(ctx context.Context) (bool, error) {
		u := declared(ctx)
		return u != nil && u.Status.State == catalogv1alpha1.PlexUserActive && u.Status.ID == int64(guestID) &&
			u.Status.Observed != nil && slices.Equal(u.Status.Observed.Libraries, []string{"Movies"}) && u.Status.Observed.AllowDownloads, nil
	}, func() string {
		u := declared(context.Background())
		if u == nil {
			var s catalogv1alpha1.PlexSharing
			_ = k8sClient.Get(context.Background(), client.ObjectKeyFromObject(sharing), &s)
			return fmt.Sprintf("no PlexUser names %q; PlexSharing %s: unmanaged=%+v conditions=%+v", homeKid, s.Name, s.Status.Unmanaged, s.Status.Conditions)
		}
		return fmt.Sprintf("PlexUser %s: spec=%+v status=%+v", u.Name, u.Spec, u.Status)
	})
	u := declared(ctx)
	require.NotNil(t, u)
	assert.True(t, u.Spec.Home)
	assert.Equal(t, catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true}, u.Spec.Share, "the sharing's defaults")
	assert.Equal(t, "home", u.Labels["clustarr.io/origin"])

	shares := homeSharesMade(ctx, t, plexURL, guestID)
	require.Len(t, shares, 1, "the share is made once")
	assert.Equal(t, sharingtest.Machine, shares[0].Machine)
	assert.Equal(t, []int{10}, shares[0].IDs)
	assert.Equal(t, true, shares[0].Settings["allowSync"])

	waitFor(t, ctx, 3*time.Minute, "the PlexSharing lists nobody of the Home as holding no share", func(ctx context.Context) (bool, error) {
		var s catalogv1alpha1.PlexSharing
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(sharing), &s); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return s.Status.ObservedGeneration > 0 && !slices.ContainsFunc(s.Status.Unmanaged, func(u catalogv1alpha1.PlexUnmanagedUser) bool { return u.ID == int64(guestID) }), nil
	})
	assert.Len(t, homeSharesMade(ctx, t, plexURL, guestID), 1, "and no second share is asked for")
}

// homeShare is a request that made a share, as the stub was sent it.
type homeShare struct {
	Machine  string         `json:"machineIdentifier"`
	Invited  int            `json:"invitedId"`
	IDs      []int          `json:"librarySectionIds"`
	Settings map[string]any `json:"settings"`
}

// homeSharesMade are the shares the stub was asked to make for a member.
// The stub keeps every request it saw, earlier runs' among them: a
// scenario's member has an id of that run's own.
func homeSharesMade(ctx context.Context, t *testing.T, plexURL string, member int) []homeShare {
	t.Helper()
	var state struct {
		Writes []struct {
			Method string `json:"method"`
			Path   string `json:"path"`
			Body   string `json:"body"`
		} `json:"writes"`
	}
	stubDo(ctx, t, http.MethodGet, plexURL+"/_stub/state", nil, &state)
	var out []homeShare
	for _, w := range state.Writes {
		if w.Method != http.MethodPost || w.Path != "/api/v2/shared_servers" {
			continue
		}
		var sh homeShare
		require.NoError(t, json.Unmarshal([]byte(w.Body), &sh))
		if sh.Invited == member {
			out = append(out, sh)
		}
	}
	return out
}

// sweepHomeLeftovers removes what an earlier run of the scenario left: a
// failed run tears nothing down. The PlexSharing first: one that adopts
// would declare a share again as its PlexUser went.
func sweepHomeLeftovers(ctx context.Context, t *testing.T) {
	t.Helper()
	left := func(name string) bool { return strings.HasPrefix(name, "e2e-home-") }
	var sharings catalogv1alpha1.PlexSharingList
	require.NoError(t, k8sClient.List(ctx, &sharings, client.InNamespace(Namespace)))
	for i := range sharings.Items {
		if left(sharings.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &sharings.Items[i])
		}
	}
	var users catalogv1alpha1.PlexUserList
	require.NoError(t, k8sClient.List(ctx, &users, client.InNamespace(Namespace)))
	for i := range users.Items {
		if left(users.Items[i].Name) {
			_ = k8sClient.Delete(ctx, &users.Items[i])
		}
	}
	waitFor(t, ctx, 2*time.Minute, "the earlier run's PlexUsers are gone", func(ctx context.Context) (bool, error) {
		var users catalogv1alpha1.PlexUserList
		if err := k8sClient.List(ctx, &users, client.InNamespace(Namespace)); err != nil {
			return false, nil //nolint:nilerr // keep polling
		}
		return !slices.ContainsFunc(users.Items, func(u catalogv1alpha1.PlexUser) bool { return left(u.Name) }), nil
	})
}
