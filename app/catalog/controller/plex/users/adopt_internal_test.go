/*
Copyright (C) 2026 The Clustarr Authors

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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
)

// everyone is the fake's plex.tv with four people nobody declared: a
// friend held to content ratings on a list of libraries, a member of the
// owner's Plex Home with a name alone and every library, a friend invited
// and not yet accepted, and a member of the Home with an account of its
// own.
func everyone(f *sharingtest.Fake) {
	f.Users = []sharingtest.User{
		{
			ID: 5, Username: "alice", Email: "alice@example.com", Title: "Alice", Sync: true,
			Movies: "contentRating=G%2CPG", Television: "contentRating!=TV-MA|label=kids",
			Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine}},
		},
		{
			ID: 6, Title: "Kid Room", Home: true, Tuners: true, TunerLevel: 2, SubtitleAdmin: true,
			Shares: []sharingtest.Share{{ID: 78, Machine: sharingtest.Machine, All: true}},
		},
		{
			ID: 7, Username: "bob", Email: "bob@example.com",
			Shares: []sharingtest.Share{{ID: 79, Machine: sharingtest.Machine, Pending: true}},
		},
		{
			ID: 8, Username: "Dana.D", Email: "dana@example.com", Title: "Dana", Home: true, Sync: true, Camera: true,
			Shares: []sharingtest.Share{{ID: 80, Machine: sharingtest.Machine}},
		},
	}
	f.Held[77] = []int{10, 11}
	f.Held[80] = []int{10}
}

// adoptAll runs the pass's adopting against a fresh read of the fake and
// returns what it came to with the PlexUsers the client now holds.
func (g *rig) adoptAll(t *testing.T, have ...catalogv1alpha1.PlexUser) (adoption, map[string]*catalogv1alpha1.PlexUser) {
	t.Helper()
	w, err := sharing.Load(t.Context(), g.r.Server, g.r.TV)
	require.NoError(t, err)
	got := g.r.adopt(t.Context(), w, "ns", have, claimedBy(w, have))
	var list catalogv1alpha1.PlexUserList
	require.NoError(t, g.r.Client.List(t.Context(), &list, client.InNamespace("ns")))
	out := map[string]*catalogv1alpha1.PlexUser{}
	for i := range list.Items {
		out[list.Items[i].Name] = &list.Items[i]
	}
	return got, out
}

func TestAShareNobodyDeclaredIsDeclaredAsPlexTVHoldsItAndNothingIsWritten(t *testing.T) {
	g := newRig(t)
	everyone(g.f)

	got, made := g.adoptAll(t)
	assert.ElementsMatch(t, []string{"alice", "kid-room", "dana-d"}, got.made)
	assert.Empty(t, got.left, "a pending invite is not a share to declare, and is not reported")
	require.Len(t, made, 3)

	// The friend: its two libraries by title, downloads, and the ratings
	// and labels plex.tv holds it to.
	assert.Equal(t, catalogv1alpha1.PlexUserSpec{
		Account: "alice",
		Share: catalogv1alpha1.PlexShare{
			Libraries: []string{"Movies", "TV"}, AllowDownloads: true,
			Restrictions: &catalogv1alpha1.PlexRestrictions{
				Movies:     &catalogv1alpha1.PlexContentFilter{AllowRatings: []string{"G", "PG"}},
				Television: &catalogv1alpha1.PlexContentFilter{ExcludeRatings: []string{"TV-MA"}, AllowLabels: []string{"kids"}},
			},
		},
	}, made["alice"].Spec)
	// The member with a name alone: by that name, home, and no library
	// named for a share of every library.
	assert.Equal(t, catalogv1alpha1.PlexUserSpec{
		Account: "Kid Room", Home: true,
		Share: catalogv1alpha1.PlexShare{AllowLiveTV: true},
	}, made["kid-room"].Spec)
	// The member with an account of its own: by its username, home.
	assert.Equal(t, catalogv1alpha1.PlexUserSpec{
		Account: "Dana.D", Home: true,
		Share: catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}, AllowDownloads: true, AllowCameraUpload: true},
	}, made["dana-d"].Spec)
	for name, u := range made {
		assert.Equal(t, OriginAdopted, u.Labels[clustarrv1.LabelOrigin], name)
		assert.Empty(t, u.OwnerReferences, "%s: deleting the PlexSharing must end nobody's share", name)
	}

	// Declared, each is what plex.tv holds: the pass that follows asks
	// plex.tv for nothing.
	g.f.Reset()
	for name, u := range made {
		u.Generation = 1
		c := g.pass(t, u)
		assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, "%s: %s", name, c.Message)
		assert.Equal(t, "plex.tv holds the share the spec states", c.Message, name)
		assert.Equal(t, catalogv1alpha1.PlexUserActive, u.Status.State, name)
	}
	assert.Empty(t, g.f.Writes(), "declaring a share as plex.tv holds it changes nothing there")

	// And the next pass finds nobody left to declare.
	var have []catalogv1alpha1.PlexUser
	for _, u := range made {
		have = append(have, *u)
	}
	again, after := g.adoptAll(t, have...)
	assert.Empty(t, again.made)
	assert.Empty(t, again.left)
	assert.Len(t, after, 3)
}

func TestARowLabelASharesExcludesIsNotDeclared(t *testing.T) {
	g := newRig(t)
	g.f.Users = []sharingtest.User{{
		ID: 5, Username: "alice", Email: "alice@example.com",
		Movies:     "label!=Clustarr-rec-9%2Cgrown-ups",
		Television: "label!=Clustarr-rec-9",
		Shares:     []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true}},
	}}
	_, made := g.adoptAll(t)
	require.Contains(t, made, "alice")
	// The label of somebody's recommended rows is the pass's to exclude,
	// for whoever it is not for: what is declared is what a person chose.
	assert.Equal(t, catalogv1alpha1.PlexShare{
		Restrictions: &catalogv1alpha1.PlexRestrictions{
			Movies: &catalogv1alpha1.PlexContentFilter{ExcludeLabels: []string{"grown-ups"}},
		},
	}, made["alice"].Spec.Share)
}

func TestAShareAPlexUserCannotStateWholeIsLeft(t *testing.T) {
	tests := []struct {
		name string
		user sharingtest.User
		why  string
	}{
		{
			name: "a filter key a PlexUser has no field for",
			user: sharingtest.User{ID: 5, Username: "alice", Movies: "contentRating=G|year=2020"},
			why:  "alice (plex.tv holds more in filterMovies than a PlexUser states)",
		},
		{
			name: "content ratings on music, which is held to labels alone",
			user: sharingtest.User{ID: 5, Username: "alice", MusicTags: "contentRating=G"},
			why:  "alice (plex.tv holds more in filterMusic than a PlexUser states)",
		},
		{
			name: "a member of the Home with no name",
			user: sharingtest.User{ID: 5, Home: true},
			why:  "5 (the Home gives its name to more than one member, or none)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newRig(t)
			tt.user.Shares = []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true}}
			g.f.Users = []sharingtest.User{tt.user}
			got, made := g.adoptAll(t)
			assert.Empty(t, got.made)
			assert.Equal(t, []string{tt.why}, got.left)
			assert.Empty(t, made)
			assert.Empty(t, g.f.Writes())
		})
	}
}

func TestTwoMembersOfANameAreLeftAndAPersonAPlexUserNamesIsNotDeclaredTwice(t *testing.T) {
	g := newRig(t)
	g.f.Users = []sharingtest.User{
		{ID: 5, Title: "Sam", Home: true, Shares: []sharingtest.Share{{ID: 77, Machine: sharingtest.Machine, All: true}}},
		{ID: 6, Title: "sam", Home: true, Shares: []sharingtest.Share{{ID: 78, Machine: sharingtest.Machine, All: true}}},
		{ID: 7, Title: "Nick", Home: true, Shares: []sharingtest.Share{{ID: 79, Machine: sharingtest.Machine, All: true}}},
	}
	// A PlexUser names Nick without spec.home: it is refused and claims
	// nobody, and adopting must not make a second PlexUser of the name.
	refused := *plexUser("Nick", catalogv1alpha1.PlexShare{})
	got, made := g.adoptAll(t, refused)
	assert.Empty(t, got.made)
	assert.ElementsMatch(t, []string{
		"Sam (the Home gives its name to more than one member, or none)",
		"sam (the Home gives its name to more than one member, or none)",
		"Nick (a PlexUser names it already)",
	}, got.left)
	assert.Empty(t, made)
}

func TestAnAdoptedNameThatIsTakenFallsBackToTheAccountID(t *testing.T) {
	taken := map[string]bool{"alice": true}
	assert.Equal(t, "user-5", adoptedName("Alice", 5, taken))
	assert.Equal(t, "kid-room", adoptedName("Kid Room", 6, taken))
	assert.Equal(t, "user-7", adoptedName("!!!", 7, taken))
	assert.Equal(t, "a-b-example-com", adoptedName("a.b@example.com", 8, taken))
}

func TestThePlexSharingSaysWhatWasDeclaredOnlyWhenItAdopts(t *testing.T) {
	g := newRig(t)
	everyone(g.f)
	w, err := sharing.Load(t.Context(), g.r.Server, g.r.TV)
	require.NoError(t, err)
	a := adoption{made: []string{"alice"}, left: []string{"bob (its share was not read)"}}

	ps := &catalogv1alpha1.PlexSharing{}
	ps.Name, ps.Namespace = "plex", "ns"
	_, v := g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), a)
	assert.NotContains(t, v.Message, "declared")

	ps.Spec.Adopt = true
	_, v = g.r.judgeSharing(t.Context(), w, nil, ps, claimedBy(w, nil), a)
	assert.Contains(t, v.Message, "declared 1 shares nobody had (alice); not declared: bob (its share was not read)")
	assert.True(t, adopts([]catalogv1alpha1.PlexSharing{*ps}))
	assert.False(t, adopts([]catalogv1alpha1.PlexSharing{{}}))
}

// The path a restricted member of the Home takes on a live server: its
// share holds a restriction profile's ratings as Plex wrote them, nobody
// declared it, and the first sync of the PlexUser made for it adds the
// owner's row label.
func TestAnAdoptedSharesRatingsAreDeclaredAsTheyReadAndWrittenBackAsPlexWroteThem(t *testing.T) {
	const profile = "contentRating=G%2CTV-Y%2Cgb%2FUc%2CUK%3A+Uc%2CFSK+0%2Cfr%2FTous+publics%2C0%2B%2C2"
	g := newRigWith(t, rowsSharing(), rowsCollection("owner-recs"))
	g.f.Users = []sharingtest.User{{
		ID: 6, Title: "Kid Room", Home: true, Movies: profile, Television: profile,
		Shares: []sharingtest.Share{{ID: 78, Machine: sharingtest.Machine, All: true}},
	}}

	got, made := g.adoptAll(t)
	require.Equal(t, []string{"kid-room"}, got.made, "left: %v", got.left)
	kid := made["kid-room"]
	require.NotNil(t, kid.Spec.Share.Restrictions)
	ratings := []string{"G", "TV-Y", "gb/Uc", "UK: Uc", "FSK 0", "fr/Tous publics", "0+", "2"}
	assert.Equal(t, ratings, kid.Spec.Share.Restrictions.Movies.AllowRatings, "the ratings as they read, not as they are written")
	assert.Equal(t, ratings, kid.Spec.Share.Restrictions.Television.AllowRatings)
	assert.Empty(t, g.f.Writes(), "declaring it wrote nothing")

	c := g.pass(t, kid)
	require.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason, c.Message)
	movies, tv := rowsSent(t, g)
	assert.Equal(t, profile+"|label!="+rowLabel(rowsOwner), movies, "the list Plex wrote, byte for byte, and the label beside it")
	assert.Equal(t, profile+"|label!="+rowLabel(rowsOwner), tv)
	assert.Equal(t, profile+"|label!="+rowLabel(rowsOwner), g.f.Users[0].Movies)

	// And it stands: the next pass reads the same share and writes nothing.
	c = g.pass(t, kid)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonSynced, c.Reason)
	assert.Len(t, g.f.Writes(), 1)
}
