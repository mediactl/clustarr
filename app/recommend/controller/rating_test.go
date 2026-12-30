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

package controller_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/recommend"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// certify gives the library's films the certifications by, as the
// metadata gateway's answer does.
func certify(t *testing.T, c client.Client, by map[string]string) {
	t.Helper()
	for name, cert := range by {
		var m catalogv1.Movie
		require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &m))
		m.Status.Metadata.Certification = cert
		require.NoError(t, c.Update(t.Context(), &m))
	}
}

func ratingOn(pc catalogv1.PlexCollection) string {
	if pc.Spec.ContentRating == nil {
		return ""
	}
	return *pc.Spec.ContentRating
}

// The fixture's friend has a share that plays PG-13 and PG films and no
// others. Plex shows such a person only the collections whose own content
// rating is one of those, and gives a collection none: the keeper states
// one, the rating of the collection's first title as the share spells it.
// The owner, held to nothing, is given none.
func TestACollectionOfAPersonHeldToRatingsCarriesARatingTheyMayPlay(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"), keeperCollection("friends", "u-friends", "friend"))
	// The catalog spells a certification its own way; the share's is Plex's.
	certify(t, k.client, map[string]string{
		"arrival": "pg-13", "heat": "pg-13", "ronin": "pg-13", "thief": "pg-13", "manhunter": "pg-13", "collateral": "R", "annihilation": "R",
	})
	k.plex.play(plexOwner, guidAnnihilation, at(9))
	k.plex.play(friend, guidAnnihilation, at(9))
	k.turn(t, 5)
	require.NoError(t, k.keeper.Once(t.Context()))

	members := k.members(t, "friends")
	require.NotEmpty(t, members)
	for _, m := range members {
		assert.Contains(t, []string{"arrival", "heat", "ronin", "thief", "manhunter"}, m, "the turn chose only what the share plays")
	}
	theirs, _ := k.collection(t, "friends")
	assert.Equal(t, "PG-13", ratingOn(theirs), "the first title's rating, as the share's list spells it")
	assert.Equal(t, []string{recommend.RowLabel(friend)}, theirs.Spec.Labels, "and the label stands beside it")
	owners, _ := k.collection(t, "top")
	require.NotEmpty(t, k.members(t, "top"))
	assert.Empty(t, ratingOn(owners), "a person held to no list is given none")

	// Kept again with nothing changed, it stands and is not applied again.
	before := theirs.ResourceVersion
	require.NoError(t, k.keeper.Once(t.Context()))
	theirs, _ = k.collection(t, "friends")
	assert.Equal(t, before, theirs.ResourceVersion)

	// The share comes to play everything: the rating goes with the list.
	var u catalogv1.PlexUser
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "friend"}, &u))
	u.Spec.Share.Restrictions = nil
	require.NoError(t, k.client.Update(t.Context(), &u))
	require.NoError(t, k.feed.Once(t.Context()))
	require.Nil(t, k.record(t, friend).Access.AllowRatings["movie"])
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who people are
	require.NoError(t, k.keeper.Once(t.Context()))
	theirs, _ = k.collection(t, "friends")
	assert.Empty(t, ratingOn(theirs), "a rating the keeper gave is released when it gives none")
	assert.Equal(t, []string{recommend.RowLabel(friend)}, theirs.Spec.Labels)
}

// A collection that names two people held to different lists carries a
// rating both lists hold, whichever title comes first.
func TestACollectionOfTwoPeopleHeldToRatingsCarriesOneBothMayPlay(t *testing.T) {
	const cousin = int64(20020011)
	second := &catalogv1.PlexUser{Namespace: ns, Name: "cousin"}
	second.Spec.Share = catalogv1.PlexShare{
		Libraries:    []string{"Movies"},
		Restrictions: &catalogv1.PlexRestrictions{Movies: &catalogv1.PlexContentFilter{AllowRatings: []string{"G", "PG"}}},
	}
	second.Status.State, second.Status.ID, second.Status.Username = catalogv1.PlexUserActive, cousin, "cousin"
	k := keeperNew(t, second, keeperCollection("both", "u-both", "friend", "cousin"))
	certify(t, k.client, map[string]string{
		"arrival": "PG-13", "heat": "PG", "ronin": "PG", "collateral": "G", "annihilation": "R", "thief": "PG", "manhunter": "PG",
	})
	k.plex.play(friend, guidAnnihilation, at(9))
	k.plex.play(cousin, guidAnnihilation, at(9))
	k.turn(t, 5)
	require.NoError(t, k.keeper.Once(t.Context()))

	members := k.members(t, "both")
	require.Contains(t, members, "heat", "a title both may play is on the row")
	require.True(t, slices.Contains(members, "arrival") || slices.Contains(members, "collateral"),
		"and one only one of them may: %v", members)
	both, _ := k.collection(t, "both")
	assert.Equal(t, "PG", ratingOn(both))
}

// A row is a collection of its own, and Plex reads its rating apart from
// the declared collection's: each carries the rating of its own first
// title the share plays, in its whole apply.
func TestARowOfAPersonHeldToRatingsCarriesTheRatingOfItsOwnTitles(t *testing.T) {
	sharing := &catalogv1.PlexSharing{Namespace: ns, Name: "plex"}
	sharing.Status.OwnerID, sharing.Status.Owner = owner, "owner"
	held := &catalogv1.PlexUser{Namespace: ns, Name: "friend"}
	held.Spec.Share = catalogv1.PlexShare{
		Restrictions: &catalogv1.PlexRestrictions{Movies: &catalogv1.PlexContentFilter{AllowRatings: []string{"G", "PG"}}},
	}
	held.Status.State, held.Status.ID, held.Status.Username = catalogv1.PlexUserActive, friend, "friend"
	r := childrenNew(t, 6, 0, sharing, held)
	r.edit(t, "weeknight", func(pc *catalogv1.PlexCollection) { pc.Spec.Recommended.Users = []string{"friend"} })

	// Every third film is one the share does not play, the rest G and PG
	// by turns, in the catalog's own spelling.
	certs := map[string]string{}
	n := 0
	for _, ti := range rt.Catalog() {
		if ti.Kind != recommend.KindMovie {
			continue
		}
		certs[fmt.Sprintf("m%d", ti.TmdbID)] = []string{"R", "g", "pg"}[n%3]
		n++
	}
	certify(t, r.client, certs)

	// Who the friend is and what their share plays reaches the keeper as it
	// does in the manager: the feed's record of them.
	plex := newTables(t)
	feed := &controller.Feed{Plex: plex.client(), Reader: r.client, Namespace: ns, Signals: r.keeper.Signals, Clock: r.clock.Now}
	var first string
	for name := range certs {
		first = name
		break
	}
	plex.play(friend, "plex://movie/p"+strings.TrimPrefix(first, "m"), at(5))
	require.NoError(t, feed.Once(t.Context()))

	rs := childrenRows(t, 6)
	r.answerRows(t, friend, rs)
	require.NoError(t, r.keeper.Once(t.Context()))

	kids := r.children(t)
	require.Len(t, kids, len(rs))
	seen := map[string]bool{}
	for _, kid := range kids {
		require.NotNil(t, kid.Spec.Members)
		want := ""
		for _, m := range kid.Spec.Members.Items {
			if c := strings.ToUpper(certs[m.Name]); c != "R" {
				want = c
				break
			}
		}
		require.NotEmpty(t, want, kid.Name)
		assert.Equal(t, want, ratingOn(kid), kid.Name)
		seen[want] = true
	}
	assert.Len(t, seen, 2, "the rows differ in their first title's rating: %v", seen)
	for _, a := range r.applies.by(string(k8s.ManagerCatalogRecommendRows)) {
		if a.name != "weeknight" {
			assert.Contains(t, a.json, `"contentRating"`, "a row's collection is declared whole")
		}
	}
	for _, a := range r.applies.by(string(k8s.ManagerCatalogRecommend)) {
		assert.NotContains(t, a.json, `"contentRating"`, "the members' apply does not carry the rating")
	}
}
