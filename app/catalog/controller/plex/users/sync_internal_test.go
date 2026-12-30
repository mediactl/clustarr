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
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

var testNow = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

const (
	invitePath = "/api/servers/" + sharingtest.Machine + "/shared_servers"
	sharePath  = invitePath + "/77"
	// shareV2 is where plex.tv reads and updates share 77.
	shareV2 = "/api/v2/shared_servers/77"
)

type rig struct {
	f *sharingtest.Fake
	r *Reconciler
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return newRigWith(t)
}

// newRigWith is a rig whose manager client holds objs, which is where the
// reconciler reads the recommended collections, the sharing and the other
// PlexUsers.
func newRigWith(t *testing.T, objs ...client.Object) *rig {
	t.Helper()
	f := sharingtest.New(t)
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	return &rig{f: f, r: &Reconciler{Client: c, Server: f.Server(), TV: f.TV(), Now: func() time.Time { return testNow }}}
}

// pass judges u as one reconcile does -- against a fresh read of the fake
// -- and keeps its status, as the apply would.
func (g *rig) pass(t *testing.T, u *catalogv1alpha1.PlexUser) metav1.Condition {
	t.Helper()
	w, err := sharing.Load(t.Context(), g.r.Server, g.r.TV)
	st, _ := g.r.judgeUser(t.Context(), w, err, u)
	u.Status = st
	c := syncedOf(st.Conditions)
	require.NotNil(t, c)
	return *c
}

func plexUser(account string, share catalogv1alpha1.PlexShare) *catalogv1alpha1.PlexUser {
	return &catalogv1alpha1.PlexUser{
		ObjectMeta: metav1.ObjectMeta{Name: "u", Namespace: "ns", Generation: 1},
		Spec:       catalogv1alpha1.PlexUserSpec{Account: account, Share: share},
	}
}

// alice is a friend of the owner's with share 77 of this server holding
// Movies.
func alice(f *sharingtest.Fake, pending bool) {
	f.Users = []sharingtest.User{{
		ID: 5, Username: "alice", Email: "alice@example.com", Title: "Alice",
		Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, Pending: pending, LastSeen: 1764600000}},
	}}
	f.Held[77] = []int{10}
}

func TestAnInviteIsSentOncePerGeneration(t *testing.T) {
	g := newRig(t)
	u := plexUser("bob@example.com", catalogv1alpha1.PlexShare{})

	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonInvited, c.Reason)
	assert.Equal(t, metav1.ConditionTrue, c.Status)
	assert.Equal(t, catalogv1alpha1.PlexUserInvited, u.Status.State)
	assert.EqualValues(t, 1, u.Status.InvitedGeneration)
	require.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))
	var sent struct {
		Server string `json:"server_id"`
		Shared struct {
			Email string  `json:"invited_email"`
			IDs   []int64 `json:"library_section_ids"`
		} `json:"shared_server"`
	}
	require.NoError(t, json.Unmarshal([]byte(g.f.Writes()[0].Body), &sent))
	assert.Equal(t, sharingtest.Machine, sent.Server)
	assert.Equal(t, "bob@example.com", sent.Shared.Email)
	assert.Equal(t, []int64{10, 11, 12}, sent.Shared.IDs, "no libraries named shares them all")

	// plex.tv shows no invite now (it was declined): none is sent again.
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonDeclined, c.Reason)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))

	// A change of what the invite is for is a new generation, which may be
	// invited again.
	u.Generation = 2
	u.Spec.Share.Libraries = []string{"Movies"}
	g.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, invitePath))
}

// An edit of the profile, of admin or of the OPDS generation is a new
// generation and is no reason to ask a person who declined, or was removed,
// to join again; an edit of the share, the expiry, the invite or the account
// is. (Risk 4 of the personal collections plan.)
func TestAProfileEditInvitesNobodyAgainAndAShareEditDoes(t *testing.T) {
	g := newRig(t)
	u := plexUser("bob@example.com", catalogv1alpha1.PlexShare{})
	require.Equal(t, catalogv1alpha1.PlexUserReasonInvited, g.pass(t, u).Reason)
	require.Equal(t, catalogv1alpha1.PlexUserReasonDeclined, g.pass(t, u).Reason)
	hash := u.Status.ShareHash
	require.NotEmpty(t, hash)

	for i, edit := range []func(){
		func() { u.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Avoids: []string{"horror"}} },
		func() { u.Spec.Admin = true },
		func() { u.Spec.OPDSGeneration = 2 },
	} {
		edit()
		u.Generation = int64(i + 2)
		c := g.pass(t, u)
		assert.Equal(t, catalogv1alpha1.PlexUserReasonDeclined, c.Reason, "edit %d: %s", i, c.Message)
		assert.EqualValues(t, i+2, u.Status.ObservedGeneration)
		assert.Equal(t, hash, u.Status.ShareHash)
	}
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath), "no invite for an edit that changes none")

	// An existing status that has no hash yet: the first pass after an
	// upgrade invites nobody, in the generation it had or a later one.
	u.Status.ShareHash = ""
	assert.Equal(t, catalogv1alpha1.PlexUserReasonDeclined, g.pass(t, u).Reason)
	assert.Equal(t, hash, u.Status.ShareHash)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))

	// Each of what an invite is sent for still asks.
	for i, edit := range []func(){
		func() { u.Spec.Share.AllowDownloads = true },
		func() { u.Spec.Share.Libraries = []string{"Movies"} },
		func() { exp := metav1.NewTime(testNow.Add(time.Hour)); u.Spec.Expires = &exp },
	} {
		edit()
		u.Generation += 10
		g.pass(t, u)
		assert.Equal(t, 2+i, g.f.Count(http.MethodPost, invitePath), "share edit %d invites again", i)
		assert.NotEqual(t, hash, u.Status.ShareHash)
		hash = u.Status.ShareHash
		g.pass(t, u) // declined again
	}
}

// A refused invite stays refused over a profile edit.
func TestAProfileEditDoesNotRetryARefusedInvite(t *testing.T) {
	g := newRig(t)
	g.f.Fail[http.MethodPost+" "+invitePath] = http.StatusBadRequest
	u := plexUser("nobody", catalogv1alpha1.PlexShare{})
	require.Equal(t, catalogv1alpha1.PlexUserReasonRefused, g.pass(t, u).Reason)
	u.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Notes: "x"}
	u.Generation = 2
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, g.pass(t, u).Reason)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))
}

func TestAPendingInviteIsInvitedAndNotEdited(t *testing.T) {
	g := newRig(t)
	g.f.PostAddsInvite = true
	u := plexUser("bob@example.com", catalogv1alpha1.PlexShare{})
	g.pass(t, u)
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonInvited, c.Reason)
	assert.Equal(t, catalogv1alpha1.PlexUserInvited, u.Status.State)
	assert.Len(t, g.f.Writes(), 1, "the pending invite is neither sent again nor edited")
}

func TestAFriendWithoutThisServersShareIsInvitedByID(t *testing.T) {
	g := newRig(t)
	g.f.Users = []sharingtest.User{{
		ID: 5, Username: "alice", Email: "alice@example.com",
		Shares: []sharingtest.Share{{ID: 90, Machine: "another-server"}},
	}}
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.pass(t, u)
	require.Len(t, g.f.Writes(), 1)
	var sent struct {
		Shared map[string]any `json:"shared_server"`
	}
	require.NoError(t, json.Unmarshal([]byte(g.f.Writes()[0].Body), &sent))
	assert.EqualValues(t, 5, sent.Shared["invited_id"])
	assert.NotContains(t, sent.Shared, "invited_email")
	assert.EqualValues(t, 5, u.Status.ID)
}

func TestAnActiveShareIsBroughtToTheSpec(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	u := plexUser("Alice@Example.com", catalogv1alpha1.PlexShare{
		Libraries: []string{"Movies", "tv"}, AllowDownloads: true,
		Restrictions: &catalogv1alpha1.PlexRestrictions{Movies: &catalogv1alpha1.PlexContentFilter{AllowRatings: []string{"G", "PG"}}},
	})

	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason)
	assert.Equal(t, "brought plex.tv's share to the spec", c.Message)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	w := g.f.Writes()
	require.Len(t, w, 1, "one update of the share: its libraries and settings together")
	assert.Equal(t, http.MethodPost+" "+shareV2, w[0].Method+" "+w[0].Path)
	var sent struct {
		IDs      []int64        `json:"librarySectionIds"`
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal([]byte(w[0].Body), &sent))
	assert.ElementsMatch(t, []int64{10, 11}, sent.IDs)
	assert.Equal(t, true, sent.Settings["allowSync"])
	assert.EqualValues(t, 0, sent.Settings["allowTuners"])
	assert.Equal(t, false, sent.Settings["allowChannels"], "the retired channels flag is sent back as plex.tv holds it")
	assert.Equal(t, "contentRating=G%2CPG", sent.Settings["filterMovies"])
	assert.Zero(t, g.f.Count(http.MethodPut, "/api/v2/sharings/5"), "plex.tv answers python-plexapi's update 404")
	assert.Equal(t, []catalogv1alpha1.PlexUserLibrary{
		{Title: "Movies", Type: "movie", Ratings: []string{"G", "PG"}},
		{Title: "TV", Type: "show", Ratings: []string{"TV-14", "TV-MA", "TV-Y"}},
	}, u.Status.Libraries, "each library with the ratings the user's filter leaves")
	require.NotNil(t, u.Status.Observed)
	assert.Equal(t, []string{"Movies", "TV"}, u.Status.Observed.Libraries)
	assert.True(t, u.Status.Observed.AllowDownloads)
	assert.Equal(t, "alice@example.com", u.Status.Email)
	assert.Equal(t, time.Unix(1764600000, 0).UTC(), u.Status.LastSeenAt.Time)

	// plex.tv now holds it: nothing is written.
	g.f.Reset()
	c = g.pass(t, u)
	assert.Equal(t, "plex.tv holds the share the spec states", c.Message)
	assert.Empty(t, g.f.Writes())
}

func TestNoLibrariesNamedSharesEveryLibraryThoseAddedLaterToo(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	u := plexUser("alice", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, "brought plex.tv's share to the spec", c.Message)
	// Every library is no section named, as plex.tv's web client sends it:
	// a list of every section is a list, and plex.tv keeps it as one.
	var sent struct {
		IDs []int64 `json:"librarySectionIds"`
	}
	require.NoError(t, json.Unmarshal([]byte(g.f.Writes()[0].Body), &sent))
	assert.NotNil(t, sent.IDs, "librarySectionIds is sent, and empty")
	assert.Empty(t, sent.IDs)
	assert.Equal(t, []string{"Movies", "TV", "Music"}, u.Status.Observed.Libraries)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, "plex.tv keeps every library: %s", c.Message)

	// plex.tv holds it as every library: nothing is written again.
	g.f.Reset()
	c = g.pass(t, u)
	assert.Equal(t, "plex.tv holds the share the spec states", c.Message)
	assert.Empty(t, g.f.Writes())
}

// Live TV for a friend outside the owner's Plex Home: plex.tv takes the
// update and keeps allowTuners at 0 (iptvtunerr's notes; a friend's Live TV
// is off on talos). The update is sent once a generation, not every pass.
func TestLiveTVPlexTVKeepsOffIsAskedOnceAGeneration(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].Shares[0].All = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{AllowDownloads: true, AllowLiveTV: true})

	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonNotKept, c.Reason)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Contains(t, c.Message, "Live TV")
	assert.Contains(t, c.Message, "Plex Home")
	assert.Equal(t, 1, g.f.Count(http.MethodPost, shareV2))
	assert.True(t, u.Status.Observed.AllowDownloads, "what plex.tv kept of the update")
	assert.False(t, u.Status.Observed.AllowLiveTV)

	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonNotKept, c.Reason)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, shareV2), "not asked again while the spec and the share stay")

	// The share changed in Plex Web: asked once more.
	g.f.Users[0].Sync = false
	g.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, shareV2))

	// A new generation is asked again too.
	u.Generation = 2
	g.pass(t, u)
	assert.Equal(t, 3, g.f.Count(http.MethodPost, shareV2))

	// Live TV off in the spec: in sync, nothing sent.
	u.Spec.Share.AllowLiveTV = false
	u.Generation = 3
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason)
	assert.Equal(t, 3, g.f.Count(http.MethodPost, shareV2))
}

func TestAnUpdateKeepsTheSettingsClustarrDoesNotHold(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].SubtitleAdmin = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true})
	g.pass(t, u)
	var sent struct {
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal([]byte(g.f.Writes()[0].Body), &sent))
	assert.Equal(t, true, sent.Settings["allowSubtitleAdmin"])
	assert.True(t, g.f.Users[0].SubtitleAdmin)
}

// An update plex.tv does not answer keeps the share the last sync recorded
// but not the account's last use: that is this pass's read.
func TestAFailedUpdateKeepsTheShareAndReadsTheLastUse(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	was := u.Status.DeepCopy()

	u.Spec.Share.AllowDownloads = true
	u.Generation = 2
	g.f.Users[0].Shares[0].LastSeen = 1764700000
	g.f.Fail[http.MethodPost+" "+shareV2] = http.StatusBadGateway
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason)
	assert.Equal(t, was.Observed, u.Status.Observed)
	assert.Equal(t, was.ObservedGeneration, u.Status.ObservedGeneration)
	assert.Equal(t, time.Unix(1764700000, 0).UTC(), u.Status.LastSeenAt.Time)

	delete(g.f.Fail, http.MethodPost+" "+shareV2)
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason)
	assert.True(t, u.Status.Observed.AllowDownloads)
}

// A sync plex.tv did not answer records neither the generation nor the
// share of the spec it could not bring there, whichever request went
// unanswered and however often: the status keeps both, and the generation
// the invite was sent in, as the last sync that got through recorded them.
// The condition alone is of the generation the sync was tried for.
func TestAnUnansweredSyncRecordsTheGenerationAndTheShareOfTheLastThatGotThrough(t *testing.T) {
	profile := func(u *catalogv1alpha1.PlexUser) {
		u.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Notes: "x"}
	}
	share := func(u *catalogv1alpha1.PlexUser) { u.Spec.Share.AllowDownloads = true }
	for name, tc := range map[string]struct {
		edit func(u *catalogv1alpha1.PlexUser)
		// fail is the request plex.tv does not answer.
		fail string
		// later is how long after the first sync the edit is synced.
		later time.Duration
		// then is how the sync ends once plex.tv answers.
		then string
	}{
		"a profile edit and the read of the share": {
			profile, http.MethodGet + " " + shareV2, 0, catalogv1alpha1.PlexUserReasonSynced,
		},
		"a share edit and the read of the share": {
			share, http.MethodGet + " " + shareV2, 0, catalogv1alpha1.PlexUserReasonSynced,
		},
		"a share edit and the update of the share": {
			share, http.MethodPost + " " + shareV2, 0, catalogv1alpha1.PlexUserReasonSynced,
		},
		"a profile edit and the removal of an expired share": {
			profile, http.MethodDelete + " " + sharePath, 2 * time.Hour, catalogv1alpha1.PlexUserReasonExpired,
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			u := plexUser("alice@example.com", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
			expires := metav1.NewTime(testNow.Add(time.Hour))
			u.Spec.Expires = &expires
			// She is invited, and accepts: the invite and the share are of
			// one generation.
			require.Equal(t, catalogv1alpha1.PlexUserReasonInvited, g.pass(t, u).Reason)
			alice(g.f, false)
			require.Equal(t, catalogv1alpha1.PlexUserReasonSynced, g.pass(t, u).Reason)
			was := u.Status.DeepCopy()
			require.EqualValues(t, 1, was.ObservedGeneration)
			require.EqualValues(t, 1, was.InvitedGeneration)
			require.NotEmpty(t, was.ShareHash)

			tc.edit(u)
			u.Generation = 2
			g.r.Now = func() time.Time { return testNow.Add(tc.later) }
			g.f.Fail[tc.fail] = http.StatusBadGateway
			for pass := range 2 {
				c := g.pass(t, u)
				require.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason, c.Message)
				assert.EqualValues(t, 2, c.ObservedGeneration, "pass %d: the condition is of the generation that was tried", pass)
				assert.Equal(t, was.ObservedGeneration, u.Status.ObservedGeneration, "pass %d: plex.tv was not brought to generation 2", pass)
				assert.Equal(t, was.ShareHash, u.Status.ShareHash, "pass %d", pass)
				assert.Equal(t, was.InvitedGeneration, u.Status.InvitedGeneration, "pass %d", pass)
				assert.Equal(t, was.State, u.Status.State, "pass %d", pass)
			}

			delete(g.f.Fail, tc.fail)
			c := g.pass(t, u)
			assert.Equal(t, tc.then, c.Reason, c.Message)
			assert.EqualValues(t, 2, u.Status.ObservedGeneration)
			assert.Equal(t, shareHash(u.Spec), u.Status.ShareHash)
			assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath), "nobody is invited again")
		})
	}
}

// A share edited while plex.tv did not answer, and gone before it did, is
// offered again: the edit is a generation plex.tv was never asked in. (The
// failed pass recorded the edit's hash beside the generation before it,
// which the next pass read as an edit of the profile carried over from that
// generation: "none is sent again until the spec changes", for a spec that
// had.) An edit of the profile through the same outage still invites nobody.
func TestAShareEditedWhilePlexTVDidNotAnswerAndThenGoneIsOfferedAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		edit    func(u *catalogv1alpha1.PlexUser)
		fail    string
		want    string
		invites int
	}{
		"the share": {
			func(u *catalogv1alpha1.PlexUser) { u.Spec.Share.AllowDownloads = true },
			http.MethodPost + " " + shareV2, catalogv1alpha1.PlexUserReasonInvited, 1,
		},
		"the profile": {
			func(u *catalogv1alpha1.PlexUser) { u.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Notes: "x"} },
			http.MethodGet + " " + shareV2, catalogv1alpha1.PlexUserReasonRemoved, 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			alice(g.f, false)
			u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
			require.Equal(t, catalogv1alpha1.PlexUserReasonSynced, g.pass(t, u).Reason)

			tc.edit(u)
			u.Generation = 2
			g.f.Fail[tc.fail] = http.StatusBadGateway
			require.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, g.pass(t, u).Reason)

			// She leaves the server before plex.tv answers again.
			delete(g.f.Fail, tc.fail)
			g.f.Users[0].Shares = nil
			c := g.pass(t, u)
			assert.Equal(t, tc.want, c.Reason, c.Message)
			assert.Equal(t, tc.invites, g.f.Count(http.MethodPost, invitePath))
			assert.EqualValues(t, 2, u.Status.ObservedGeneration)
		})
	}
}

// An account whose first sync failed on the read of the share it held, and
// that left before the next, is invited: nothing was sent for it yet. (The
// failed pass left the spec's hash in a status of no generation, and the
// next took the invite for sent in this one: Declined, "the invite sent
// for this generation is gone", with none ever sent.)
func TestAnAccountWhoseFirstSyncFailedIsNotTakenForInvited(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.f.Fail[http.MethodGet+" "+shareV2] = http.StatusBadGateway
	c := g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason, c.Message)
	assert.Zero(t, u.Status.ObservedGeneration)
	assert.Empty(t, u.Status.ShareHash)
	assert.Zero(t, u.Status.InvitedGeneration)
	assert.EqualValues(t, 5, u.Status.ID, "the account is this pass's read")

	delete(g.f.Fail, http.MethodGet+" "+shareV2)
	g.f.Users[0].Shares = nil
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonInvited, c.Reason, c.Message)
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))
	assert.EqualValues(t, 1, u.Status.InvitedGeneration)
}

func TestAnExpiredUserLosesTheShareOrTheInvite(t *testing.T) {
	past := metav1.NewTime(testNow.Add(-time.Hour))
	for name, tc := range map[string]struct {
		set  func(f *sharingtest.Fake)
		want string
	}{
		"a share": {func(f *sharingtest.Fake) { alice(f, false) }, http.MethodDelete + " " + sharePath},
		"an invite": {func(f *sharingtest.Fake) {
			f.Invites = []sharingtest.Invite{{ID: 31, Email: "alice@example.com", Server: sharingtest.ServerName, Friend: true, OfSrvr: true}}
		}, http.MethodDelete + " /api/invites/requested/31"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newRig(t)
			tc.set(g.f)
			u := plexUser("alice@example.com", catalogv1alpha1.PlexShare{})
			u.Spec.Expires = &past
			c := g.pass(t, u)
			assert.Equal(t, catalogv1alpha1.PlexUserReasonExpired, c.Reason)
			assert.Equal(t, catalogv1alpha1.PlexUserExpired, u.Status.State)
			w := g.f.Writes()
			require.Len(t, w, 1)
			assert.Equal(t, tc.want, w[0].Method+" "+w[0].Path)
		})
	}
}

func TestAFutureExpiryChangesNothing(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].Shares[0].All = true
	future := metav1.NewTime(testNow.Add(time.Hour))
	u := plexUser("alice", catalogv1alpha1.PlexShare{})
	u.Spec.Expires = &future
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason)
	assert.Empty(t, g.f.Writes())
}

func TestAnUnknownLibrarySendsNothing(t *testing.T) {
	g := newRig(t)
	u := plexUser("bob@example.com", catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "Anime"}})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonLibraryNotFound, c.Reason)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Contains(t, c.Message, `"Anime"`)
	assert.Contains(t, c.Message, `"Movies", "TV", "Music"`)
	assert.Empty(t, g.f.Writes())
}

func TestAHomeUserIsRefusedAndNeverTouched(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].Home = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"TV"}})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Equal(t, catalogv1alpha1.PlexUserFailed, u.Status.State)
	assert.Empty(t, g.f.Writes())
	require.NoError(t, g.r.removeUser(t.Context(), mustLoad(t, g), u))
	assert.Empty(t, g.f.Writes(), "a deleted Home user's share is not removed either")
}

func TestARefusedInviteIsNotAskedAgainUntilTheSpecChanges(t *testing.T) {
	g := newRig(t)
	g.f.Fail[http.MethodPost+" "+invitePath] = http.StatusBadRequest
	u := plexUser("nobody", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Equal(t, catalogv1alpha1.PlexUserFailed, u.Status.State)
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonRefused, c.Reason)
	assert.Contains(t, c.Message, "plex.tv refused the invite")
	assert.Equal(t, 1, g.f.Count(http.MethodPost, invitePath))
}

func TestARateLimitedInviteIsAskedAgain(t *testing.T) {
	g := newRig(t)
	g.f.Fail[http.MethodPost+" "+invitePath] = http.StatusTooManyRequests
	u := plexUser("bob@example.com", catalogv1alpha1.PlexShare{})
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason)
	assert.Zero(t, u.Status.InvitedGeneration)
	delete(g.f.Fail, http.MethodPost+" "+invitePath)
	c = g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonInvited, c.Reason)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, invitePath))
}

func TestPlexTVBeingDownKeepsWhatTheLastSyncRecorded(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users[0].Shares[0].All = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{})
	g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State)
	was := u.Status.DeepCopy()

	g.f.Fail[http.MethodGet+" /api/users"] = http.StatusServiceUnavailable
	c := g.pass(t, u)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Equal(t, was.State, u.Status.State)
	assert.Equal(t, was.Libraries, u.Status.Libraries)
	assert.Equal(t, was.LastSyncedAt, u.Status.LastSyncedAt, "an unanswered sync is not a sync")
}

func TestPlexBeingDownIsPlexUnavailableToo(t *testing.T) {
	g := newRig(t)
	g.f.PlexDown = true
	c := g.pass(t, plexUser("bob@example.com", catalogv1alpha1.PlexShare{}))
	assert.Equal(t, catalogv1alpha1.PlexUserReasonPlexUnavailable, c.Reason)
	assert.Empty(t, g.f.Writes())
}

func TestDeletionRemovesTheShareOrCancelsTheInvite(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Invites = []sharingtest.Invite{{ID: 31, Email: "bob@example.com", Server: sharingtest.ServerName, Friend: true, OfSrvr: true}}
	w := mustLoad(t, g)
	require.NoError(t, g.r.removeUser(t.Context(), w, plexUser("alice", catalogv1alpha1.PlexShare{})))
	require.NoError(t, g.r.removeUser(t.Context(), w, plexUser("bob@example.com", catalogv1alpha1.PlexShare{})))
	assert.Equal(t, 1, g.f.Count(http.MethodDelete, sharePath))
	assert.Equal(t, 1, g.f.Count(http.MethodDelete, "/api/invites/requested/31"))

	g.f.Fail[http.MethodDelete+" "+sharePath] = http.StatusNotFound
	require.NoError(t, g.r.removeUser(t.Context(), w, plexUser("alice", catalogv1alpha1.PlexShare{})), "a share already gone is done")
	g.f.Fail[http.MethodDelete+" "+sharePath] = http.StatusBadGateway
	require.Error(t, g.r.removeUser(t.Context(), w, plexUser("alice", catalogv1alpha1.PlexShare{})), "the finalizer stays")
}

func TestSharingListsTheCatalogAndWhatNoPlexUserDeclares(t *testing.T) {
	g := newRig(t)
	alice(g.f, false)
	g.f.Users = append(g.f.Users,
		sharingtest.User{
			ID: 6, Username: "carol", Email: "carol@example.com", Tuners: true, Television: "contentRating!=TV-MA",
			Shares: []sharingtest.Share{{ID: 78, Machine: sharingtest.Machine}},
		},
		sharingtest.User{ID: 7, Username: "zed", Shares: []sharingtest.Share{{ID: 79, Machine: "another-server"}}},
	)
	g.f.Held[78] = []int{11}
	g.f.Invites = []sharingtest.Invite{
		{ID: 40, Email: "dave@example.com", Server: sharingtest.ServerName, Friend: true, OfSrvr: true},
		{ID: 41, Email: "erin@example.com", Server: "another-server", Friend: true, OfSrvr: true},
	}
	w := mustLoad(t, g)
	ps := &catalogv1alpha1.PlexSharing{ObjectMeta: metav1.ObjectMeta{Name: "plex", Namespace: "ns", Generation: 3}}
	st, v := g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, []catalogv1alpha1.PlexUser{*plexUser("alice", catalogv1alpha1.PlexShare{})}), adoption{})

	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, v.Reason)
	assert.EqualValues(t, 3, st.ObservedGeneration)
	assert.Equal(t, &catalogv1alpha1.PlexServerIdentity{Name: sharingtest.ServerName, MachineIdentifier: sharingtest.Machine}, st.Server)
	assert.Equal(t, "owner", st.Owner)
	assert.EqualValues(t, 1, st.OwnerID, "the owner's account id, who signs in as admin")
	assert.Equal(t, []catalogv1alpha1.PlexSharedLibrary{
		{Key: "1", ID: 10, Title: "Movies", Type: "movie", Ratings: []string{"G", "PG", "PG-13", "R"}, Labels: []string{"kids"}},
		{Key: "2", ID: 11, Title: "TV", Type: "show", Ratings: []string{"TV-14", "TV-MA", "TV-Y"}, Labels: []string{}},
		{Key: "3", ID: 12, Title: "Music", Type: "artist", Labels: []string{"live"}},
	}, st.Libraries)
	require.Len(t, st.Unmanaged, 2, "alice is a PlexUser's, zed shares another server, erin's invite is to another server")
	assert.Equal(t, "carol", st.Unmanaged[0].Username)
	assert.Equal(t, catalogv1alpha1.PlexUserActive, st.Unmanaged[0].State)
	assert.Equal(t, catalogv1alpha1.PlexShare{
		Libraries: []string{"TV"}, AllowLiveTV: true,
		Restrictions: &catalogv1alpha1.PlexRestrictions{Television: &catalogv1alpha1.PlexContentFilter{ExcludeRatings: []string{"TV-MA"}}},
	}, st.Unmanaged[0].Share)
	assert.Equal(t, "dave@example.com", st.Unmanaged[1].Email)
	assert.Equal(t, catalogv1alpha1.PlexUserInvited, st.Unmanaged[1].State)
	assert.Empty(t, g.f.Writes(), "reading the sharing changes nothing on plex.tv")
}

func mustLoad(t *testing.T, g *rig) *sharing.World {
	t.Helper()
	w, err := sharing.Load(t.Context(), g.r.Server, g.r.TV)
	require.NoError(t, err)
	return w
}
