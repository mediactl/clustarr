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
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

// homeNick is a managed member of the owner's Plex Home as plex.tv lists
// one: a name, no username and no email, every library, downloads, and
// Live TV with the DVR (allowTuners 2).
const homeNick = 9

func nick(f *sharingtest.Fake) {
	f.Users = append(f.Users, sharingtest.User{
		ID: homeNick, Title: "Nick", Home: true, Sync: true, Tuners: true, TunerLevel: 2,
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true, LastSeen: 1764600000}},
	})
}

func homeUser(name string, share catalogv1alpha1.PlexShare) *catalogv1alpha1.PlexUser {
	u := plexUser(name, share)
	u.Spec.Home = true
	return u
}

func TestAHomeMemberIsFoundByTheNameTheHomeGivesItAndItsShareBroughtToTheSpec(t *testing.T) {
	g := newRig(t)
	nick(g.f)
	u := homeUser(" nick ", catalogv1alpha1.PlexShare{
		AllowDownloads: true, AllowLiveTV: true,
		Restrictions: &catalogv1alpha1.PlexRestrictions{Movies: &catalogv1alpha1.PlexContentFilter{ExcludeLabels: []string{"grown-ups"}}},
	})

	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	assert.EqualValues(t, homeNick, u.Status.ID)
	assert.Equal(t, "Nick", u.Status.Title)
	assert.True(t, u.Status.Home)
	assert.Empty(t, u.Status.Username)

	w := g.f.Writes()
	require.Len(t, w, 1, "one update of the member's share, and no invite")
	assert.Equal(t, http.MethodPost+" "+shareV2, w[0].Method+" "+w[0].Path)
	var sent struct {
		IDs      []int64        `json:"librarySectionIds"`
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal([]byte(w[0].Body), &sent))
	assert.Empty(t, sent.IDs, "no library named is every library: no section is named to plex.tv")
	assert.Equal(t, "label!=grown-ups", sent.Settings["filterMovies"])
	assert.Equal(t, true, sent.Settings["allowSync"])
	assert.EqualValues(t, 2, sent.Settings["allowTuners"],
		"Live TV on keeps the level the share has: a Home member's 2 is Live TV and the DVR, and 1 would take the DVR away")

	// plex.tv holds it now, and the member is found by the id recorded
	// even when the Home renames it.
	g.f.Reset()
	g.f.Users[0].Title = "Nicholas"
	c = g.pass(t, u)
	assert.Equal(t, "plex.tv holds the share the spec states", c.Message)
	assert.Equal(t, "Nicholas", u.Status.Title)
	assert.Empty(t, g.f.Writes())
}

func TestAHomeMemberNobodyAnswersToIsNeverInvited(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	u := homeUser("Nick", catalogv1alpha1.PlexShare{AllowDownloads: true})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "never invited")
	assert.Equal(t, catalogv1alpha1.PlexUserFailed, u.Status.State)
	assert.Empty(t, g.f.Writes(), "an invite to \"Nick\" is an invite to whoever holds that username at plex.tv")

	// A friend of that username is not a member of the Home either.
	g.f.Users = append(g.f.Users, sharingtest.User{
		ID: 12, Username: "nick", Email: "nick@example.com", Title: "Nick",
		Shares: []sharingtest.Share{{ID: 80, Machine: sharingtest.Machine}},
	})
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Zero(t, u.Status.ID)
	assert.Empty(t, g.f.Writes())
}

func TestTwoHomeMembersOfANameAreNobody(t *testing.T) {
	g := newRig(t)
	nick(g.f)
	g.f.Users = append(g.f.Users, sharingtest.User{
		ID: 10, Title: "nick", Home: true,
		Shares: []sharingtest.Share{{ID: 78, Machine: sharingtest.Machine, All: true}},
	})
	u := homeUser("Nick", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "more than one member")
	assert.Zero(t, u.Status.ID)
	assert.Empty(t, g.f.Writes())
}

func TestAnAccountNamedAsAHomeMemberIsNotInvitedWithoutSpecHome(t *testing.T) {
	g := newRig(t)
	nick(g.f)
	u := plexUser("Nick", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "spec.home")
	assert.Equal(t, catalogv1alpha1.PlexUserFailed, u.Status.State)
	assert.Empty(t, g.f.Writes(), "nobody is invited by a Home member's name")

	// With no member of the name the account is a plex.tv username, as ever.
	g.f.Users = nil
	u = plexUser("Nick", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonInvited, c.Reason)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))
}

func TestAHomeMembersShareIsNeverRemoved(t *testing.T) {
	g := newRig(t)
	nick(g.f)
	u := homeUser("Nick", catalogv1alpha1.PlexShare{AllowDownloads: true, AllowLiveTV: true})
	past := metav1.NewTime(testNow.Add(-24 * time.Hour))
	u.Spec.Expires = &past
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "spec.expires")
	assert.Empty(t, g.f.Writes(), "an expiry removes a friend's share; a Home member's is never removed")

	u.Spec.Expires = nil
	g.pass(t, u)
	g.f.Reset()
	require.NoError(t, g.r.removeUser(t.Context(), mustLoad(t, g), u))
	assert.Empty(t, g.f.Writes(), "nor is it removed with its PlexUser")
}

func TestAHomeMemberWithNoShareOfThisServerIsLeftWithoutOne(t *testing.T) {
	g := newRig(t)
	g.f.Users = []sharingtest.User{{ID: homeNick, Title: "Nick", Home: true}}
	u := homeUser("Nick", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "no share")
	assert.EqualValues(t, homeNick, u.Status.ID)
	assert.Empty(t, g.f.Writes())
}

func TestAManagedHomeMemberIsNotListedAsUnmanaged(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].Shares[0].ID = 81
	g.f.Held[81] = []int{10}
	nick(g.f)
	w := mustLoad(t, g)
	ps := &catalogv1alpha1.PlexSharing{Name: "plex", Namespace: "ns", Generation: 1}

	st, _ := g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), adoption{})
	require.Len(t, st.Unmanaged, 2)

	st, _ = g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, []catalogv1alpha1.PlexUser{*homeUser("Nick", catalogv1alpha1.PlexShare{})}), adoption{})
	require.Len(t, st.Unmanaged, 1, "the member a PlexUser with spec.home names is that PlexUser's")
	assert.Equal(t, "alice", st.Unmanaged[0].Username)

	st, _ = g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, []catalogv1alpha1.PlexUser{*plexUser("Nick", catalogv1alpha1.PlexShare{})}), adoption{})
	require.Len(t, st.Unmanaged, 2, "a PlexUser without spec.home manages no Home member")
}

// A person's rows are theirs alone when the person is a member of the
// owner's Plex Home too: the member's collection names them as the Home
// does, their label is excluded on everyone else's share, and the owner's
// and everyone else's on theirs.
func TestAHomeMembersRowsAreLabelledAndEveryoneElsesHiddenFromThem(t *testing.T) {
	member := homeUser("Nick", catalogv1alpha1.PlexShare{AllowDownloads: true, AllowLiveTV: true})
	member.Name = "nick"
	g := newRigWith(t, rowsSharing(), member,
		rowsPerson("alice", rowsAlice, catalogv1alpha1.PlexUserActive, false),
		rowsCollection("owner-recs"),
		rowsCollection("alice-recs", "alice"),
		rowsCollection("nick-recs", "nick"),
	)
	alice(g.f, false)
	g.f.Users[0].Shares[0].ID = 81
	g.f.Held[81] = []int{10}
	nick(g.f)

	// Until the member's PlexUser is Active the member has no label.
	a := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.pass(t, a)
	assert.Equal(t, []string{rowLabel(rowsOwner)}, a.Status.ExcludedLabels)

	c := g.pass(t, member)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.ElementsMatch(t, []string{rowLabel(rowsAlice), rowLabel(rowsOwner)}, member.Status.ExcludedLabels, "not the member's own")
	// The apply a reconcile makes of that status.
	var live catalogv1alpha1.PlexUser
	require.NoError(t, g.r.Client.Get(t.Context(), client.ObjectKeyFromObject(member), &live))
	live.Status = member.Status
	require.NoError(t, g.r.Client.Update(t.Context(), &live))

	g.pass(t, a)
	assert.ElementsMatch(t, []string{rowLabel(homeNick), rowLabel(rowsOwner)}, a.Status.ExcludedLabels,
		"a member of the Home with an Active PlexUser is a managed person")
}
