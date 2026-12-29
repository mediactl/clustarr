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

// homeFred is a member the owner added to the Plex Home from a Plex app:
// a name and nothing else. It holds no share of a server, so plex.tv's list
// of users has no row of it and only the Home's own list names it (owner's
// talos, 2026-12-29).
const homeFred = 21

const createShare = "/api/v2/shared_servers"

func fred(f *sharingtest.Fake) {
	f.Users = append(f.Users, sharingtest.User{ID: homeFred, Title: "Fred", Home: true})
}

// madeShare is the request that made a share, as plex.tv was sent it.
type madeShare struct {
	Machine  string         `json:"machineIdentifier"`
	Invited  int64          `json:"invitedId"`
	IDs      []int64        `json:"librarySectionIds"`
	Settings map[string]any `json:"settings"`
}

func madeShares(t *testing.T, f *sharingtest.Fake) []madeShare {
	t.Helper()
	var out []madeShare
	for _, w := range f.Writes() {
		if w.Method == http.MethodPost && w.Path == createShare {
			var m madeShare
			require.NoError(t, json.Unmarshal([]byte(w.Body), &m))
			out = append(out, m)
		}
	}
	return out
}

func TestAHomeMemberWithNoShareOfTheServerIsGivenOne(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	w := mustLoad(t, g)
	m, several := w.MatchHome("Fred", 0)
	require.NotNil(t, m, "the member is read from the Home's own list: plex.tv's list of users has no row of one with no share")
	require.False(t, several)
	require.Nil(t, w.ShareOn(m))

	u := homeUser("Fred", catalogv1alpha1.PlexShare{
		AllowDownloads: true, AllowLiveTV: true,
		Restrictions: &catalogv1alpha1.PlexRestrictions{Movies: &catalogv1alpha1.PlexContentFilter{ExcludeLabels: []string{"grown-ups"}}},
	})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, "gave Fred a share of "+sharingtest.ServerName, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	assert.EqualValues(t, homeFred, u.Status.ID)
	assert.True(t, u.Status.Home)
	assert.EqualValues(t, 1, u.Status.InvitedGeneration)
	require.NotNil(t, u.Status.Observed)
	assert.Equal(t, []string{"Movies", "TV", "Music"}, u.Status.Observed.Libraries)
	assert.True(t, u.Status.Observed.AllowDownloads)
	assert.True(t, u.Status.Observed.AllowLiveTV)
	assert.Len(t, u.Status.Libraries, 3)

	made := madeShares(t, g.f)
	require.Len(t, made, 1)
	assert.Equal(t, sharingtest.Machine, made[0].Machine)
	assert.EqualValues(t, homeFred, made[0].Invited, "the member is named by its id: it has no username and no email to invite")
	assert.Empty(t, made[0].IDs, "no library named is every library: no section is named to plex.tv")
	assert.Equal(t, true, made[0].Settings["allowSync"])
	assert.EqualValues(t, 1, made[0].Settings["allowTuners"])
	assert.Equal(t, "label!=grown-ups", made[0].Settings["filterMovies"])
	assert.Zero(t, g.f.Count(http.MethodPost, invitePath), "a Home member is never invited")
	assert.Len(t, g.f.Writes(), 1, "plex.tv kept what the share was made with: nothing more is sent")

	// The next pass reads the share plex.tv now lists and changes nothing.
	g.f.Reset()
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	assert.Empty(t, g.f.Writes())
}

func TestAHomeMembersNewShareHoldsTheLibrariesTheSpecNames(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	u := homeUser("Fred", catalogv1alpha1.PlexShare{Libraries: []string{"TV"}})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	made := madeShares(t, g.f)
	require.Len(t, made, 1)
	assert.Equal(t, []int64{11}, made[0].IDs)
	require.NotNil(t, u.Status.Observed)
	assert.Equal(t, []string{"TV"}, u.Status.Observed.Libraries)

	// A library the server has none of sends nothing.
	g2 := newRig(t)
	fred(g2.f)
	u2 := homeUser("Fred", catalogv1alpha1.PlexShare{Libraries: []string{"Cartoons"}})
	c = g2.pass(t, u2)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonLibraryNotFound, c.Reason)
	assert.Empty(t, g2.f.Writes())
}

func TestAHomeMembersShareTakenAwayInPlexWebIsNotMadeAgain(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	u := homeUser("Fred", catalogv1alpha1.PlexShare{})
	g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)

	// The owner takes the member's libraries away in Plex Web.
	g.f.Lock()
	g.f.Users[0].Shares = nil
	g.f.Unlock()
	g.f.Reset()
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRemoved, c.Reason)
	assert.Equal(t, catalogv1alpha1.PlexUserRemoved, u.Status.State)
	assert.Nil(t, u.Status.Observed)
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRemoved, c.Reason)
	assert.Empty(t, g.f.Writes(), "what a person took away is not given back by the next pass")

	// A change of the spec asks again.
	u.Generation = 2
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	assert.Len(t, madeShares(t, g.f), 1)
}

func TestAShareForAHomeMemberPlexRefusesIsAskedOnceAGeneration(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	g.f.Fail[http.MethodPost+" "+createShare] = http.StatusUnprocessableEntity
	u := homeUser("Fred", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "plex.tv refused the share")
	assert.Equal(t, catalogv1alpha1.PlexUserFailed, u.Status.State)
	first := c.Message

	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Equal(t, first, c.Message, "the refusal stays as plex.tv worded it")
	assert.Equal(t, 1, g.f.Count(http.MethodPost, createShare), "a share plex.tv refused is not asked again until the spec changes")

	// plex.tv not answering says nothing of the request: it is asked again.
	g2 := newRig(t)
	fred(g2.f)
	g2.f.Fail[http.MethodPost+" "+createShare] = http.StatusBadGateway
	u2 := homeUser("Fred", catalogv1alpha1.PlexShare{})
	c = g2.pass(t, u2)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason)
	g2.pass(t, u2)
	assert.Equal(t, 2, g2.f.Count(http.MethodPost, createShare))
	delete(g2.f.Fail, http.MethodPost+" "+createShare)
	c = g2.pass(t, u2)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u2.Status.State)
}

func TestAHomeMemberWithNoShareIsListedUntilAPlexUserDeclaresIt(t *testing.T) {
	g := newRig(t)
	nick(g.f)
	fred(g.f)
	w := mustLoad(t, g)
	ps := &catalogv1alpha1.PlexSharing{Name: "plex", Namespace: "ns", Generation: 1}

	st, v := g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), adoption{})
	require.Len(t, st.Unmanaged, 2)
	assert.Equal(t, "Fred", st.Unmanaged[0].Title)
	assert.Equal(t, catalogv1alpha1.PlexUserUnshared, st.Unmanaged[0].State)
	assert.True(t, st.Unmanaged[0].Home)
	assert.EqualValues(t, homeFred, st.Unmanaged[0].ID)
	assert.Empty(t, st.Unmanaged[0].Share.Libraries)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, st.Unmanaged[1].State, "Nick holds a share")
	assert.Contains(t, v.Message, "1 users")
	assert.Contains(t, v.Message, "1 of the owner's Plex Home hold no share of it")

	// Declared, the member is its PlexUser's.
	st, _ = g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, []catalogv1alpha1.PlexUser{*homeUser("Fred", catalogv1alpha1.PlexShare{})}), adoption{})
	require.Len(t, st.Unmanaged, 1)
	assert.Equal(t, "Nick", st.Unmanaged[0].Title)

	// The owner is a member of the Home and nobody's user.
	for _, u := range w.Users {
		assert.NotEqualValues(t, sharingtest.OwnerID, u.ID)
	}
}

func TestAdoptingDeclaresNoMemberThatHoldsNoShare(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	w := mustLoad(t, g)
	out := g.r.adopt(t.Context(), w, "ns", nil, claimedBy(w, nil))
	assert.Empty(t, out.made, "adopting states a share as plex.tv holds it and gives nobody a library: that is a person's to do")
	assert.Empty(t, out.left)
	assert.Empty(t, g.f.Writes())
}

func TestNobodyIsInvitedByTheNameOfAHomeMemberWithNoShare(t *testing.T) {
	g := newRig(t)
	fred(g.f)
	u := plexUser("Fred", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "spec.home")
	assert.Empty(t, g.f.Writes(), "an invite to \"Fred\" would go to whoever holds that username at plex.tv")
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
