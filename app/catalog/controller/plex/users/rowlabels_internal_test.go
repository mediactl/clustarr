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
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

const (
	rowsOwner = int64(1000)
	rowsAlice = int64(5)
	rowsBob   = int64(6)
	rowsHank  = int64(8)
	rowsCara  = int64(9)
	rowsGina  = int64(10)
)

func rowsSharing() *catalogv1alpha1.PlexSharing {
	s := &catalogv1alpha1.PlexSharing{Name: "plex", Namespace: "ns"}
	s.Status.OwnerID = rowsOwner
	return s
}

func rowsPerson(name string, id int64, state catalogv1alpha1.PlexUserState, home bool) *catalogv1alpha1.PlexUser {
	u := &catalogv1alpha1.PlexUser{
		Name: name, Namespace: "ns",
		Spec: catalogv1alpha1.PlexUserSpec{Account: name},
	}
	u.Status.ID, u.Status.State, u.Status.Home = id, state, home
	return u
}

// rowsHomeMember is a member of the owner's Plex Home whose PlexUser says
// so (spec.home), which is the only way one is Active.
func rowsHomeMember(name string, id int64) *catalogv1alpha1.PlexUser {
	u := rowsPerson(name, id, catalogv1alpha1.PlexUserActive, true)
	u.Spec.Home = true
	return u
}

func rowsCollection(name string, users ...string) *catalogv1alpha1.PlexCollection {
	return &catalogv1alpha1.PlexCollection{
		Name: name, Namespace: "ns",
		Spec: catalogv1alpha1.PlexCollectionSpec{
			Library: "Movies", Title: name, ItemType: catalogv1alpha1.PlexItemMovie,
			Recommended: &catalogv1alpha1.PlexRecommended{Users: users, Rows: 1},
		},
	}
}

// rowsFriends are who plex.tv lists beside Alice.
func rowsFriends(g *rig) {
	alice(g.f, false)
	g.f.Users = append(g.f.Users,
		sharingtest.User{ID: int(rowsBob), Username: "bob", Email: "bob@example.com", Title: "Bob"},
		sharingtest.User{ID: int(rowsHank), Username: "hank", Email: "hank@example.com", Title: "Hank", Home: true},
		sharingtest.User{ID: int(rowsCara), Username: "cara", Email: "cara@example.com", Title: "Cara"},
		sharingtest.User{ID: int(rowsGina), Title: "Gina", Home: true},
	)
}

func rowsObjects(extra ...client.Object) []client.Object {
	return append([]client.Object{
		rowsSharing(),
		rowsPerson("alice", rowsAlice, catalogv1alpha1.PlexUserActive, false),
		rowsPerson("bob", rowsBob, catalogv1alpha1.PlexUserActive, false),
		rowsHomeMember("hank", rowsHank),
		rowsPerson("cara", rowsCara, catalogv1alpha1.PlexUserInvited, false),
		rowsPerson("gina", rowsGina, catalogv1alpha1.PlexUserFailed, true),
	}, extra...)
}

func rowsSent(t *testing.T, g *rig) (movies, tv string) {
	t.Helper()
	w := g.f.Writes()
	require.Len(t, w, 1)
	var sent struct {
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal([]byte(w[0].Body), &sent))
	movies, _ = sent.Settings["filterMovies"].(string)
	tv, _ = sent.Settings["filterTelevision"].(string)
	return movies, tv
}

func rowLabel(account int64) string { return recommend.RowLabel(account) }

func TestAShareExcludesEveryOtherManagedPersonsRowsAndTheOwners(t *testing.T) {
	g := newRigWith(t, rowsObjects(
		rowsCollection("owner-recs"),
		rowsCollection("alice-recs", "alice"),
		rowsCollection("bob-recs", "bob"),
	)...)
	rowsFriends(g)
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "TV"}})
	g.pass(t, u)

	want := []string{rowLabel(rowsBob), rowLabel(rowsOwner)}
	assert.ElementsMatch(t, want, u.Status.ExcludedLabels, "not her own")
	assert.NotContains(t, u.Status.ExcludedLabels, rowLabel(rowsAlice))
	movies, tv := rowsSent(t, g)
	for _, l := range want {
		assert.Contains(t, movies, l)
		assert.Contains(t, tv, l)
	}
	assert.NotContains(t, movies, rowLabel(rowsAlice))
	assert.Contains(t, movies, "label!=")

	// plex.tv holds it now: nothing more is written.
	g.f.Reset()
	g.pass(t, u)
	assert.Empty(t, g.f.Writes())
}

func TestOnlyAManagedPersonsRowsAreLabelledAndSoExcluded(t *testing.T) {
	g := newRigWith(t, rowsObjects(
		rowsCollection("gina-recs", "gina"),
		rowsCollection("cara-recs", "cara"),
		rowsCollection("both-recs", "alice", "bob"),
		rowsCollection("stranger-recs", "nobody"),
	)...)
	rowsFriends(g)
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.pass(t, u)
	assert.Equal(t, []string{rowLabel(rowsOwner)}, u.Status.ExcludedLabels,
		"a Home member no PlexUser manages, an invited person, two people and someone plex.tv does not list have no labels; the owner's is always excluded")
}

func TestAManagedHomeMembersRowsAreLabelledByUsernameOrHomeName(t *testing.T) {
	g := newRigWith(t, rowsObjects(rowsCollection("hank-recs", "Hank"))...)
	rowsFriends(g)
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies"}})
	g.pass(t, u)
	assert.ElementsMatch(t, []string{rowLabel(rowsHank), rowLabel(rowsOwner)}, u.Status.ExcludedLabels,
		"a member of the Home whose PlexUser is Active is a managed person")

	// A managed member has no username: the collection names it as the
	// Home does.
	w := mustLoad(t, g)
	assert.Equal(t, rowsGina, accountOf(w, rowsOwner, []string{"gina"}))
	assert.Equal(t, rowsHank, accountOf(w, rowsOwner, []string{"HANK"}))
	assert.Zero(t, accountOf(w, rowsOwner, []string{"Hank Senior"}))
}

func TestAUsersOwnExcludedLabelsStayFirstAndTheCapHolds(t *testing.T) {
	g := newRigWith(t, rowsObjects(rowsCollection("owner-recs"), rowsCollection("bob-recs", "bob"))...)
	rowsFriends(g)
	var own []string
	for i := range 63 {
		own = append(own, fmt.Sprintf("own-%02d", i))
	}
	u := plexUser("alice", catalogv1alpha1.PlexShare{
		Libraries:    []string{"Movies"},
		Restrictions: &catalogv1alpha1.PlexRestrictions{Movies: &catalogv1alpha1.PlexContentFilter{ExcludeLabels: own}},
	})
	g.pass(t, u)
	movies, tv := rowsSent(t, g)
	assert.Contains(t, movies, "own-00%2Cown-01", "the user's own come first, in their order")
	assert.Contains(t, movies, "own-62")
	// One place is left on the movie filter: the first of the two labels
	// (sorted, so the owner's) fits, the second does not. The TV filter has
	// room for both.
	assert.Contains(t, movies, rowLabel(rowsOwner))
	assert.NotContains(t, movies, rowLabel(rowsBob))
	assert.Contains(t, tv, rowLabel(rowsBob))
	assert.Contains(t, tv, rowLabel(rowsOwner))
	assert.ElementsMatch(t, []string{rowLabel(rowsBob), rowLabel(rowsOwner)}, u.Status.ExcludedLabels)
}

func TestAHomeMembersShareIsNeverTouchedForRowLabels(t *testing.T) {
	g := newRigWith(t, rowsObjects(rowsCollection("owner-recs"), rowsCollection("bob-recs", "bob"))...)
	rowsFriends(g)
	g.f.Users[0].Home = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"TV"}})
	g.pass(t, u)
	assert.Empty(t, g.f.Writes())
	assert.Empty(t, u.Status.ExcludedLabels)
}

func TestARowLabelIsGivenToTheOwnerWhenACollectionNamesNoOne(t *testing.T) {
	g := newRigWith(t, rowsObjects(rowsCollection("owner-recs"))...)
	rowsFriends(g)
	l := g.r.rowLabelsOf(t.Context(), mustLoad(t, g), "ns")
	assert.Equal(t, rowsOwner, l.owner)
	assert.Equal(t, map[int64]string{rowsOwner: rowLabel(rowsOwner)}, l.people)
	assert.Equal(t, []string{rowLabel(rowsOwner)}, l.excludedFor(rowsAlice, nil))
	assert.Empty(t, l.excludedFor(rowsOwner, nil), "the owner's own share carries no label of the owner's")
	assert.Equal(t, []string{rowLabel(rowsOwner)}, l.excludedFor(0, nil), "an invite not yet accepted excludes them all")
}

func TestAPassIsQueuedWhenTheCollectionsPeopleChange(t *testing.T) {
	mk := func(rec *catalogv1alpha1.PlexRecommended) *catalogv1alpha1.PlexCollection {
		return &catalogv1alpha1.PlexCollection{Spec: catalogv1alpha1.PlexCollectionSpec{Recommended: rec}}
	}
	p := collectionsChanged()
	one := &catalogv1alpha1.PlexRecommended{Users: []string{"bob"}}
	two := &catalogv1alpha1.PlexRecommended{Users: []string{"bob", "alice"}}
	rowsMore := &catalogv1alpha1.PlexRecommended{Users: []string{"bob"}, Rows: 6}

	assert.True(t, p.Create(event.CreateEvent{Object: mk(one)}))
	assert.False(t, p.Create(event.CreateEvent{Object: mk(nil)}), "a collection that is not recommended")
	assert.True(t, p.Delete(event.DeleteEvent{Object: mk(one)}))
	assert.False(t, p.Delete(event.DeleteEvent{Object: mk(nil)}))
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk(one), ObjectNew: mk(two)}), "the people changed")
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk(nil), ObjectNew: mk(one)}), "made recommended")
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk(one), ObjectNew: mk(nil)}))
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: mk(one), ObjectNew: mk(rowsMore)}), "the keeper's own writes change no one")
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: mk(nil), ObjectNew: mk(nil)}))
	assert.False(t, p.Generic(event.GenericEvent{Object: mk(one)}))
}

func TestAPassIsQueuedWhenACollectionsTopicsChange(t *testing.T) {
	mk := func(topics ...string) *catalogv1alpha1.PlexCollection {
		return &catalogv1alpha1.PlexCollection{Spec: catalogv1alpha1.PlexCollectionSpec{Topics: topics}}
	}
	p := collectionsChanged()
	assert.True(t, p.Create(event.CreateEvent{Object: mk("horror")}), "a collection with topics is made")
	assert.False(t, p.Create(event.CreateEvent{Object: mk()}), "one with neither topics nor people")
	assert.True(t, p.Delete(event.DeleteEvent{Object: mk("horror")}))
	assert.False(t, p.Delete(event.DeleteEvent{Object: mk()}))
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk(), ObjectNew: mk("horror")}), "a topic added")
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk("horror"), ObjectNew: mk()}), "a topic taken away")
	assert.True(t, p.Update(event.UpdateEvent{ObjectOld: mk("horror"), ObjectNew: mk("horror", "westerns")}))
	assert.False(t, p.Update(event.UpdateEvent{ObjectOld: mk("horror"), ObjectNew: mk("horror")}), "nothing changed")
}

// topicsCollection is a curated collection about topics, which is what a
// person's avoid can hide.
func topicsCollection(name string, topics ...string) *catalogv1alpha1.PlexCollection {
	return &catalogv1alpha1.PlexCollection{
		Name: name, Namespace: "ns",
		Spec: catalogv1alpha1.PlexCollectionSpec{Library: "Movies", Title: name, ItemType: catalogv1alpha1.PlexItemMovie, Topics: topics},
	}
}

func avoiding(u *catalogv1alpha1.PlexUser, avoids ...string) *catalogv1alpha1.PlexUser {
	u.Spec.Profile = &catalogv1alpha1.PlexPersonProfile{Avoids: avoids}
	return u
}

func TestAnAvoidedTopicOfALiveCollectionIsExcludedOnMoviesAndTV(t *testing.T) {
	gone := topicsCollection("gone", "westerns")
	now := metav1.Now()
	gone.DeletionTimestamp = &now
	gone.Finalizers = []string{"test"}
	g := newRigWith(t, rowsObjects(topicsCollection("scary", "horror"), gone)...)
	rowsFriends(g)
	u := avoiding(plexUser("alice", catalogv1alpha1.PlexShare{Libraries: []string{"Movies", "TV"}}), "Horror", "Westerns", "Musicals", "horror")
	g.pass(t, u)

	label := topics.Label("horror")
	assert.Equal(t, "Clustarr-topic-horror", label)
	movies, tv := rowsSent(t, g)
	assert.Contains(t, movies, label)
	assert.Contains(t, tv, label)
	assert.NotContains(t, movies, topics.Label("westerns"), "a collection being deleted hides nothing")
	assert.NotContains(t, movies, topics.Label("musicals"), "no collection declares it")
	assert.Equal(t, []string{rowLabel(rowsOwner), label}, u.Status.ExcludedLabels)
}

func TestTheOwnersShareIsNeverGivenATopicExclusion(t *testing.T) {
	l := rowLabels{owner: rowsOwner, people: map[int64]string{}, topics: map[string]bool{"horror": true}}
	assert.Empty(t, l.excludedFor(rowsOwner, []string{"horror"}))
	assert.Equal(t, []string{"Clustarr-topic-horror"}, l.excludedFor(rowsAlice, []string{"horror"})[1:])
}

func TestTopicLabelsAreSortedAndDeduplicatedAfterTheRowLabels(t *testing.T) {
	l := rowLabels{
		owner: rowsOwner, people: map[int64]string{rowsBob: rowLabel(rowsBob)},
		topics: map[string]bool{"horror": true, "scififantasy": true, "western": true},
	}
	got := l.excludedFor(rowsAlice, []string{"Western", "Sci-Fi & Fantasy", "Horror", "horror", "HORROR"})
	assert.Equal(t, []string{
		rowLabel(rowsOwner), rowLabel(rowsBob),
		"Clustarr-topic-horror", "Clustarr-topic-scififantasy", "Clustarr-topic-western",
	}, got)
	assert.Equal(t, []string{rowLabel(rowsOwner), rowLabel(rowsBob)}, l.excludedFor(rowsAlice, nil))
}

// A person who has a share's whole cap of labels in row labels has no room
// for a topic's: it is the topic that is dropped.
func TestRowLabelsComeBeforeTopicLabelsUnderTheCap(t *testing.T) {
	people := map[int64]string{}
	for i := range int64(64) {
		people[100+i] = rowLabel(100 + i)
	}
	l := rowLabels{owner: rowsOwner, people: people, topics: map[string]bool{"horror": true}}
	want := l.excludedFor(rowsAlice, []string{"horror"})
	require.Len(t, want, 66, "64 people and the owner, then the topic")

	var set sharing.Settings
	set, added := withRowLabels(set, want)
	assert.Len(t, set.Movies.ExcludeLabels, maxExcludedLabels)
	assert.NotContains(t, added, "Clustarr-topic-horror")
	assert.NotContains(t, set.Movies.ExcludeLabels, "Clustarr-topic-horror")

	// With one place free, the topic label takes it.
	l.people = map[int64]string{}
	for i := range int64(62) {
		l.people[100+i] = rowLabel(100 + i)
	}
	set, _ = withRowLabels(sharing.Settings{}, l.excludedFor(rowsAlice, []string{"horror"}))
	assert.Len(t, set.Movies.ExcludeLabels, maxExcludedLabels)
	assert.Equal(t, "Clustarr-topic-horror", set.Movies.ExcludeLabels[63])
}

// lastFilterMovies is filterMovies of the last update plex.tv was sent.
func lastFilterMovies(t *testing.T, g *rig) string {
	t.Helper()
	w := g.f.Writes()
	require.NotEmpty(t, w)
	var sent struct {
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal([]byte(w[len(w)-1].Body), &sent))
	movies, _ := sent.Settings["filterMovies"].(string)
	return movies
}

// A share plex.tv keeps other than the spec -- Live TV, for a friend outside
// the owner's Plex Home -- is not updated every pass, but a row label to
// exclude is a new thing to ask of it. talos, 2026-12-16: the one share had
// been held since 2026-12-03, and its status listed a label plex.tv was
// never sent.
func TestAHeldShareIsAskedAgainWhenARowLabelIsNewToIt(t *testing.T) {
	g := newRigWith(t, rowsObjects()...)
	rowsFriends(g)
	g.f.Users[0].Shares[0].All = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{AllowLiveTV: true})

	c := g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserReasonNotKept, c.Reason)
	require.Equal(t, 1, g.f.Count(http.MethodPost, shareV2))
	g.pass(t, u)
	require.Equal(t, 1, g.f.Count(http.MethodPost, shareV2), "held: Live TV is not asked every pass")
	require.Equal(t, []string{rowLabel(rowsOwner)}, u.Status.ExcludedLabels, "the owner's, whatever")

	// Bob is given rows: his label is to be hidden from Alice too.
	require.NoError(t, g.r.Client.Create(t.Context(), rowsCollection("bob-recs", "bob")))
	c = g.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, shareV2), "the label is asked of a held share")
	assert.Contains(t, lastFilterMovies(t, g), rowLabel(rowsBob))
	assert.Contains(t, lastFilterMovies(t, g), rowLabel(rowsOwner))
	assert.ElementsMatch(t, []string{rowLabel(rowsBob), rowLabel(rowsOwner)}, u.Status.ExcludedLabels)
	assert.Equal(t, catalogv1alpha1.PlexUserReasonNotKept, c.Reason, "Live TV is still not kept")
	assert.NotContains(t, c.Message, "restrictions", "plex.tv holds the labels")

	g.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, shareV2), "and held again")

	// His collection goes: the label is taken off, one more ask.
	require.NoError(t, g.r.Client.Delete(t.Context(), rowsCollection("bob-recs", "bob")))
	g.pass(t, u)
	assert.Equal(t, 3, g.f.Count(http.MethodPost, shareV2))
	assert.NotContains(t, lastFilterMovies(t, g), rowLabel(rowsBob))
}

// The status says what plex.tv holds and that it was not kept, not what it
// was asked: a status can list a label plex.tv was never sent (the one the
// build before this wrote on talos). So a new process asks a held share
// once, then holds it as the last did.
func TestANewProcessAsksAHeldShareOnce(t *testing.T) {
	g := newRigWith(t, rowsObjects(rowsCollection("owner-recs"))...)
	rowsFriends(g)
	g.f.Users[0].Shares[0].All = true
	u := plexUser("alice", catalogv1alpha1.PlexShare{AllowLiveTV: true})
	c := g.pass(t, u)
	require.Equal(t, catalogv1alpha1.PlexUserReasonNotKept, c.Reason)
	require.Equal(t, 1, g.f.Count(http.MethodPost, shareV2))

	// plex.tv loses the label (as if it had never been sent) and the status
	// still lists it, held: what the build before this left.
	g.f.Users[0].Movies, g.f.Users[0].Television = "", ""
	u.Status.Observed.Restrictions = nil
	require.Equal(t, []string{rowLabel(rowsOwner)}, u.Status.ExcludedLabels)

	next := &rig{f: g.f, r: &Reconciler{Client: g.r.Client, Server: g.f.Server(), TV: g.f.TV(), Now: g.r.Now}}
	next.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, shareV2), "a new process asks once")
	assert.Contains(t, lastFilterMovies(t, g), "label!="+rowLabel(rowsOwner))
	next.pass(t, u)
	assert.Equal(t, 2, g.f.Count(http.MethodPost, shareV2), "and then holds")
}
