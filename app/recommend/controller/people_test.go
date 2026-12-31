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
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// forEveryone is a recommended PlexCollection of the Movies library that
// says everyone: a declaration for each person.
func forEveryone(name string, uid types.UID) *catalogv1.PlexCollection {
	summary, sortTitle := "Chosen for {name} alone.", "!10 {name}"
	return &catalogv1.PlexCollection{
		Namespace: ns, Name: name, UID: uid,
		Spec: catalogv1.PlexCollectionSpec{
			Library: "Movies", Title: "Recommended for {name}", ItemType: catalogv1.PlexItemMovie,
			Summary: &summary, SortTitle: &sortTitle,
			Visibility:  &catalogv1.PlexVisibility{LibraryRecommended: true, Home: true},
			Recommended: &catalogv1.PlexRecommended{Limit: 5, Rows: 3, Everyone: true},
		},
	}
}

// personOf is the name of the collection of declaration for account.
func personOf(declaration string, account int64) string {
	return declaration + "-" + strconv.FormatInt(account, 10)
}

// known has the feed write a record of each person the fixture holds, the
// owner and the friend each with recommend.MinEvidence plays of the Movies
// library, and has the catalog pass index the library for the keeper's
// evidence gate.
func (k *keeperRig) known(t *testing.T) {
	t.Helper()
	for _, account := range []int64{plexOwner, friend} {
		for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
			k.plex.play(account, guid, at(5+i))
		}
	}
	require.NoError(t, k.feed.Once(t.Context()))
	k.gate(t)
}

// gate has the keeper read evidence through the catalog's index: one
// complete pass of the catalog.
func (k *keeperRig) gate(t *testing.T) {
	t.Helper()
	require.NoError(t, k.cat.Once(t.Context()))
	k.keeper.Library = k.cat
}

func (k *keeperRig) collection(t *testing.T, name string) (catalogv1.PlexCollection, bool) {
	t.Helper()
	var pc catalogv1.PlexCollection
	err := k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: name}, &pc)
	if apierrors.IsNotFound(err) {
		return pc, false
	}
	require.NoError(t, err)
	return pc, true
}

// uids gives each collection the keeper made the UID an apiserver would
// have: the fake client gives none, and the picks are kept by it.
func (k *keeperRig) uids(t *testing.T) {
	t.Helper()
	var list catalogv1.PlexCollectionList
	require.NoError(t, k.client.List(t.Context(), &list, client.InNamespace(ns)))
	for i := range list.Items {
		if pc := &list.Items[i]; pc.UID == "" {
			pc.UID = types.UID("u-" + pc.Name)
			require.NoError(t, k.client.Update(t.Context(), pc))
		}
	}
}

func TestACollectionForEveryoneIsOneForTheOwnerAndEachManagedPersonAndNoneOfItsOwn(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))

	mine, ok := k.collection(t, personOf("for-you", owner))
	require.True(t, ok, "the owner is given one")
	assert.Equal(t, "Recommended for owner", mine.Spec.Title)
	assert.Equal(t, "Chosen for owner alone.", *mine.Spec.Summary)
	assert.Equal(t, "!10 owner", *mine.Spec.SortTitle)
	assert.Equal(t, "Movies", mine.Spec.Library)
	assert.Equal(t, catalogv1.PlexItemMovie, mine.Spec.ItemType)
	assert.Equal(t, &catalogv1.PlexRecommended{Limit: 5, Rows: 3, Users: []string{"owner"}}, mine.Spec.Recommended,
		"it names its person alone and is not itself for everyone")
	assert.Equal(t, &catalogv1.PlexVisibility{LibraryRecommended: true, Home: true}, mine.Spec.Visibility, "the owner's is where the declaration says")
	assert.Equal(t, map[string]string{
		clustarrv1.LabelOrigin:   clustarrv1.OriginRecommend,
		controller.LabelEveryone: "u-for-you",
		controller.LabelPerson:   strconv.FormatInt(owner, 10),
	}, mine.Labels)
	require.Len(t, mine.OwnerReferences, 1)
	assert.Equal(t, types.UID("u-for-you"), mine.OwnerReferences[0].UID, "it goes with its declaration")
	assert.True(t, *mine.OwnerReferences[0].Controller)

	theirs, ok := k.collection(t, personOf("for-you", friend))
	require.True(t, ok, "a managed person is given one")
	assert.Equal(t, "Recommended for friend", theirs.Spec.Title)
	assert.Equal(t, []string{"friend"}, theirs.Spec.Recommended.Users)
	assert.Equal(t, &catalogv1.PlexVisibility{FriendsHome: true}, theirs.Spec.Visibility,
		"one that is not the owner's is on the Home of the people shared with and nowhere the owner would see everybody's")

	_, ok = k.collection(t, personOf("for-you", homeUser))
	assert.False(t, ok, "a person no PlexUser manages is given none: their rows could not be hidden from the rest")
	_, ok = k.collection(t, personOf("for-you", gone))
	assert.False(t, ok)

	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	accounts := map[string][]int64{}
	for _, d := range declared {
		accounts[d.Name] = d.Accounts
	}
	assert.Equal(t, map[string][]int64{
		personOf("for-you", owner):  {owner},
		personOf("for-you", friend): {friend},
	}, accounts, "the declaration is nobody's: only each person's is the agent's to fill")
}

func TestAPersonsCollectionIsFilledAndTheDeclarationIsNot(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.uids(t)
	k.turn(t, 4)
	require.NoError(t, k.keeper.Once(t.Context()))

	held := k.members(t, personOf("for-you", owner))
	assert.GreaterOrEqual(t, len(held), 2)
	declaration, ok := k.collection(t, "for-you")
	require.True(t, ok)
	assert.Nil(t, declaration.Spec.Members, "a declaration for each person holds no titles")
	assert.Empty(t, declaration.Spec.Labels)
	_, err := k.picks.Get(t.Context(), "u-for-you")
	require.ErrorIs(t, err, events.ErrKeyNotFound, "and is asked for none")

	// The members are the keeper's other manager's: the person's
	// collection is not applied again for them, and a change of the
	// declaration leaves them be.
	var tmpl catalogv1.PlexCollection
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "for-you"}, &tmpl))
	tmpl.Spec.Title = "Tonight, {name}"
	require.NoError(t, k.client.Update(t.Context(), &tmpl))
	require.NoError(t, k.keeper.Once(t.Context()))
	mine, _ := k.collection(t, personOf("for-you", owner))
	assert.Equal(t, "Tonight, owner", mine.Spec.Title)
	assert.Equal(t, held, k.members(t, personOf("for-you", owner)), "a change of the declaration takes no titles away")
}

func TestAPersonsCollectionThatStandsIsNotAppliedAgain(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	applies := 0
	k.keeper.Client = interceptor.NewClient(statusAsApply(k.client.(client.WithWatch)), interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			ao := &client.ApplyOptions{}
			ao.ApplyOptions(opts)
			if ao.FieldManager == string(k8s.ManagerCatalogRecommendPeople) {
				applies++
			}
			return c.Apply(ctx, obj, opts...)
		},
	})
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Equal(t, 2, applies, "the owner's and the friend's, each under the people's own manager")
	require.NoError(t, k.keeper.Once(t.Context()))
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, 2, applies, "what stands is left alone")
}

func TestACollectionSomebodyDeclaredForOnePersonIsTheirsAndTheDeclarationMakesNoSecond(t *testing.T) {
	theirs := keeperCollection("friends-own", "u-friends-own", "Friend")
	elsewhere := keeperCollection("owners-shows", "u-owners-shows")
	elsewhere.Spec.Library, elsewhere.Spec.ItemType = "TV Shows", catalogv1.PlexItemShow
	both := keeperCollection("both", "u-both", "owner", "friend")
	k := keeperNew(t, forEveryone("for-you", "u-for-you"), theirs, elsewhere, both)
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok := k.collection(t, personOf("for-you", friend))
	assert.False(t, ok, "the friend has one of this library already, declared by hand")
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok, "one of another library, and one that names two people, are not the owner's of this library")
}

func TestAPersonNoLongerManagedLosesTheirCollection(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, ok := k.collection(t, personOf("for-you", friend))
	require.True(t, ok)

	var pu catalogv1.PlexUser
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "friend"}, &pu))
	pu.Status.State = catalogv1.PlexUserRemoved
	require.NoError(t, k.client.Status().Update(t.Context(), &pu)) //nolint:forbidigo // the users controller's status, changed on the fake client
	require.NoError(t, k.feed.Once(t.Context()))
	require.False(t, k.record(t, friend).Managed)
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who the people are
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok = k.collection(t, personOf("for-you", friend))
	assert.False(t, ok, "it goes with their being managed")
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok)
}

// A library that is not shared with a person plays them nothing: no title
// of it can be chosen for them, whatever they watched there once or say
// they like. talos, 2026-12-30: a managed member whose share held three
// libraries was listed in a fourth by a like, and their collection there
// stood empty and was asked for at every turn.
func TestAPersonIsGivenNoCollectionOfALibraryThatIsNotSharedWithThem(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, ok := k.collection(t, personOf("for-you", friend))
	require.True(t, ok, "the friend's share holds Movies, and they watched three of its films")

	// The owner shares another library with them instead.
	var pu catalogv1.PlexUser
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "friend"}, &pu))
	pu.Spec.Share.Libraries = []string{"TV Shows"}
	require.NoError(t, k.client.Update(t.Context(), &pu))
	k.clock.Advance(30 * time.Second)
	require.NoError(t, k.feed.Once(t.Context()))
	require.Equal(t, []string{"TV Shows"}, k.record(t, friend).Access.Sections)
	require.Len(t, k.record(t, friend).Entries, 3, "what they watched there is still theirs")
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who the people are
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok = k.collection(t, personOf("for-you", friend))
	assert.False(t, ok, "three films watched in a library they can no longer play are no list of it")
	for _, p := range k.people(t, "for-you") {
		assert.NotEqual(t, friend, p.Account, "nor are they waiting for one: the declaration is not for them")
	}
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok)
}

func TestTwoPeopleOneNameAnswersToAreGivenNone(t *testing.T) {
	const twin = int64(20020009)
	other := &catalogv1.PlexUser{Namespace: ns, Name: "twin"}
	other.Spec.Account, other.Spec.Home = "Friend", true
	other.Status.State, other.Status.ID, other.Status.Title, other.Status.Home = catalogv1.PlexUserActive, twin, "Friend", true
	k := keeperNew(t, forEveryone("for-you", "u-for-you"), other)
	k.known(t)
	require.True(t, k.record(t, twin).Managed)
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok := k.collection(t, personOf("for-you", friend))
	assert.False(t, ok, "a collection that names them would be both's")
	_, ok = k.collection(t, personOf("for-you", twin))
	assert.False(t, ok)
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok)
}

func TestACollectionThatComesToSayEveryoneGivesUpWhatItHeldAsOnePersons(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
		k.plex.play(plexOwner, guid, at(5+i))
	}
	k.keeper.Library = k.cat
	k.turn(t, 4)
	require.NoError(t, k.keeper.Once(t.Context()))
	require.GreaterOrEqual(t, len(k.members(t, "top")), 2)
	held, _ := k.collection(t, "top")
	require.Equal(t, []string{recommend.RowLabel(owner)}, held.Spec.Labels)

	held.Spec.Recommended.Everyone = true
	require.NoError(t, k.client.Update(t.Context(), &held))
	require.NoError(t, k.keeper.Once(t.Context()))

	declaration, _ := k.collection(t, "top")
	assert.Nil(t, declaration.Spec.Members, "its titles were the owner's, and it is nobody's now")
	assert.Empty(t, declaration.Spec.Labels, "and so was its label")
	_, ok := k.collection(t, personOf("top", owner))
	assert.True(t, ok, "the owner's is its own collection from here on")

	k.clock.Advance(controller.ForgetAfter)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, err := k.picks.Get(t.Context(), "u-top")
	require.ErrorIs(t, err, events.ErrKeyNotFound, "the answer it was filled from is forgotten, as any with no collection is")
	declaration, _ = k.collection(t, "top")
	assert.Nil(t, declaration.Spec.Members, "and while it stood it filled nothing")
}

func TestADeclarationThatNoLongerSaysEveryoneKeepsNoneOfThePeoplesCollections(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	_, ok := k.collection(t, personOf("for-you", friend))
	require.True(t, ok)

	declaration, _ := k.collection(t, "for-you")
	declaration.Spec.Recommended.Everyone = false
	require.NoError(t, k.client.Update(t.Context(), &declaration))
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok = k.collection(t, personOf("for-you", friend))
	assert.False(t, ok)
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.False(t, ok)
	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	require.Len(t, declared, 1)
	assert.Equal(t, "for-you", declared[0].Name)
	assert.Equal(t, []int64{owner}, declared[0].Accounts, "it is the owner's own, as any that names nobody")
}

// Picks of the keeper's library by TMDB id: the films nobody has played.
const (
	tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter = 8195, 1538, 11, 12
)

// answer is the agent's answer for the collection with uid: the films with
// the TMDB ids as its picks, and rows beside them.
func (k *keeperRig) answer(t *testing.T, uid string, account int64, tmdb []int64, rows ...recommend.Row) {
	t.Helper()
	_, err := recommend.UpdatePicks(t.Context(), k.picks, uid, func(p *recommend.Picks) error {
		p.BuiltAt, p.Model, p.Account, p.Rows = now, "m", account, rows
		p.Picks = filmPicks(tmdb...)
		return nil
	})
	require.NoError(t, err)
}

func filmPicks(tmdb ...int64) []recommend.Pick {
	var out []recommend.Pick
	for i, id := range tmdb {
		out = append(out, recommend.Pick{Kind: recommend.KindMovie, TmdbID: id, Rank: i + 1})
	}
	return out
}

// declare gives the person's record the profile the users controller and the
// feed will carry there.
func (k *keeperRig) declare(t *testing.T, account int64, profile recommend.PersonProfile) {
	t.Helper()
	rec := k.record(t, account)
	rec.Profile = &profile
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = k.sig.Put(t.Context(), signals.Key(account), b)
	require.NoError(t, err)
}

func (k *keeperRig) people(t *testing.T, name string) []catalogv1.PlexRecommendedPerson {
	t.Helper()
	pc, ok := k.collection(t, name)
	require.True(t, ok)
	if pc.Status.Recommended == nil {
		return nil
	}
	return pc.Status.Recommended.People
}

func TestAPersonWithNoEvidenceIsWaitingAndOneWithEvidenceIsListed(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
		k.plex.play(plexOwner, guid, at(5+i))
	}
	// The friend played three films too, one of them in another library:
	// two count here.
	k.sections.by[keeperFilms[0].guid] = "Anime"
	for i, guid := range []string{guidArrival, guidAnnihilation} {
		k.plex.play(friend, guid, at(5+i))
	}
	k.plex.play(friend, keeperFilms[0].guid, at(8))
	require.NoError(t, k.feed.Once(t.Context()))
	k.gate(t)
	require.NoError(t, k.keeper.Once(t.Context()))

	_, ok := k.collection(t, personOf("for-you", friend))
	assert.False(t, ok, "two titles of the library, and a third in another library: no evidence enough")
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.False(t, ok, "the heat the owner played is in the other library too: two titles of this one")

	// The owner plays a third film of the Movies library.
	k.plex.play(plexOwner, keeperFilms[1].guid, at(1))
	require.NoError(t, k.feed.Once(t.Context()))
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who the people are
	require.NoError(t, k.keeper.Once(t.Context()))
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok, "three titles of the library list them")
	_, ok = k.collection(t, personOf("for-you", friend))
	assert.False(t, ok)

	assert.Equal(t, []catalogv1.PlexRecommendedPerson{
		{Name: "owner", Account: owner, State: catalogv1.PlexRecommendedListed, Evidence: 3, Collection: personOf("for-you", owner)},
		{Name: "friend", Account: friend, State: catalogv1.PlexRecommendedWaiting, Evidence: 2},
	}, k.people(t, "for-you"), "the declaration says who has a list and who waits, and for what")
}

func TestALikeTheLibraryMatchesListsAPersonWithNoPlays(t *testing.T) {
	for _, tc := range []struct {
		name     string
		westerns int
		listed   bool
	}{
		{"four titles match", 4, true},
		{"three do not", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := keeperNew(t, forEveryone("for-you", "u-for-you"))
			for i, f := range keeperFilms[:tc.westerns] {
				var m catalogv1.Movie
				require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: f.name}, &m))
				m.Status.Metadata.Genres = []string{"Western"}
				require.NoError(t, k.client.Update(t.Context(), &m))
				_ = i
			}
			// A person who has played one film of another library.
			k.sections.by[guidSeverance] = "TV Shows"
			k.plex.play(friend, guidSeverance, at(5))
			k.plex.play(plexOwner, guidArrival, at(5))
			require.NoError(t, k.feed.Once(t.Context()))
			k.declare(t, friend, recommend.PersonProfile{Likes: []string{"Westerns"}})
			k.gate(t)
			require.NoError(t, k.keeper.Once(t.Context()))

			_, ok := k.collection(t, personOf("for-you", friend))
			assert.Equal(t, tc.listed, ok)
			var friendStanding catalogv1.PlexRecommendedPerson
			for _, p := range k.people(t, "for-you") {
				if p.Account == friend {
					friendStanding = p
				}
			}
			assert.Equal(t, tc.listed, friendStanding.Liked)
		})
	}
}

// What the keeper cannot read it does not act on: evidence read from no
// index, or from half of one, reads as none, and a manager restart would
// delete everyone's collection.
func TestWhileTheCatalogHasNotBeenThroughTheLibraryTheKeeperNeitherMakesNorDeletes(t *testing.T) {
	failing := func(k *keeperRig) *controller.Catalog {
		sections := catalogSections{by: map[string]string{guidArrival: "Movies", guidAnnihilation: "Movies", guidSeverance: "TV Shows"}, fail: map[string]bool{}}
		for _, f := range keeperFilms {
			sections.by[f.guid] = "Movies"
		}
		for guid := range sections.by { // Plex is down: more than a pass may fail and still say where titles are
			sections.fail[guid] = true
		}
		return k.catalog(sections)
	}
	for _, tc := range []struct {
		name    string
		library func(k *keeperRig) controller.Library
	}{
		{"no catalog at all", func(*keeperRig) controller.Library { return nil }},
		{"a catalog that has not run", func(k *keeperRig) controller.Library { return k.catalog(k.sections) }},
		{"a first pass that failed on most titles", func(k *keeperRig) controller.Library {
			c := failing(k)
			require.Error(t, c.Once(t.Context()), "a title Plex could not place")
			require.True(t, c.Ready(), "the pass was through the library, as the scheduler reads it")
			return c
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := forEveryone("also", "u-also")
			other.Spec.Title = "Also for {name}"
			k := keeperNew(t, forEveryone("for-you", "u-for-you"))
			k.known(t)
			require.NoError(t, k.keeper.Once(t.Context()))
			for _, who := range []int64{owner, friend} {
				_, ok := k.collection(t, personOf("for-you", who))
				require.True(t, ok)
			}
			require.NoError(t, k.client.Create(t.Context(), other))

			// The manager restarts: the library is not indexed, and what
			// the feed wrote may not be read yet.
			restarted := &controller.Collections{Client: statusAsApply(k.client.(client.WithWatch)), Namespace: ns, Signals: k.sig, Picks: k.picks, Clock: k.clock.Now, Library: tc.library(k)}
			keys, err := k.sig.Keys(t.Context())
			require.NoError(t, err)
			for _, key := range keys {
				require.NoError(t, k.sig.Delete(t.Context(), key))
			}
			require.NoError(t, restarted.Once(t.Context()))

			for _, who := range []int64{owner, friend} {
				_, ok := k.collection(t, personOf("for-you", who))
				assert.True(t, ok, "the collection of %d stands", who)
				_, ok = k.collection(t, personOf("also", who))
				assert.False(t, ok, "and none is made")
			}
		})
	}
}

// A pass that fails after a complete one leaves the index of the complete
// one: what it saw stands.
func TestAPassThatFailsAfterACompleteOneLeavesItsIndex(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.True(t, k.cat.Indexed())
	_, _, ok := k.cat.Place(recommend.TitleID(recommend.KindMovie, 329865))
	require.True(t, ok)

	k.sections.fail[guidAnnihilation] = true
	k.clock.Advance(7 * time.Hour) // past what the Placer remembers
	require.Error(t, k.cat.Once(t.Context()))
	assert.True(t, k.cat.Indexed())
	_, _, ok = k.cat.Place(recommend.TitleID(recommend.KindMovie, 300668))
	assert.True(t, ok, "Annihilation is where the last complete pass put it")

	require.NoError(t, k.keeper.Once(t.Context()))
	_, ok = k.collection(t, personOf("for-you", owner))
	assert.True(t, ok)
}

func TestFewerPicksThanARowHoldsAreNoMembersAndAOnePersonsCollectionKeepsItsLabel(t *testing.T) {
	for _, tc := range []struct {
		name string
		tmdb []int64
		held int
	}{
		{"three", []int64{tmdbRonin, tmdbCollateral, tmdbThief}, 0},
		{"four", []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter}, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := keeperNew(t, keeperCollection("top", "u-top"))
			for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
				k.plex.play(plexOwner, guid, at(5+i))
			}
			require.NoError(t, k.feed.Once(t.Context()))
			k.gate(t)
			k.answer(t, "u-top", owner, tc.tmdb)
			require.NoError(t, k.keeper.Once(t.Context()))
			assert.Len(t, k.members(t, "top"), tc.held)
			pc, _ := k.collection(t, "top")
			assert.Equal(t, []string{recommend.RowLabel(owner)}, pc.Spec.Labels, "its person's label stays whatever it holds")
		})
	}
}

func TestACollectionOfSomeoneWithNoListHoldsNothingAndKeepsTheLabel(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.plex.play(plexOwner, guidArrival, at(5)) // one title: no list
	require.NoError(t, k.feed.Once(t.Context()))
	// What it held, as the keeper made it before there was a gate.
	k.answer(t, "u-top", owner, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter})
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Len(t, k.members(t, "top"), 4)

	k.gate(t)
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who the people are
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Empty(t, k.members(t, "top"), "no evidence, no members, though the agent answered")
	got, _ := k.collection(t, "top")
	assert.Equal(t, []string{recommend.RowLabel(owner)}, got.Spec.Labels, "what Plex still holds is shown to nobody else")
	assert.Equal(t, []catalogv1.PlexRecommendedPerson{{Name: "owner", Account: owner, State: catalogv1.PlexRecommendedWaiting, Evidence: 1}}, k.people(t, "top"))
}

func TestTheAgentIsDeclaredNoCollectionForAPersonWithNoList(t *testing.T) {
	both := keeperCollection("both", "u-both", "owner", "friend")
	friends := keeperCollection("friends", "u-friends", "friend")
	k := keeperNew(t, both, friends)
	for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
		k.plex.play(plexOwner, guid, at(5+i))
	}
	k.plex.play(friend, guidArrival, at(5))
	require.NoError(t, k.feed.Once(t.Context()))

	declared, err := k.keeper.Declared(t.Context())
	require.NoError(t, err)
	assert.Len(t, declared, 2, "while the gate is unknown nobody is left out")

	k.gate(t)
	k.clock.Advance(6 * time.Minute)
	declared, err = k.keeper.Declared(t.Context())
	require.NoError(t, err)
	accounts := map[string][]int64{}
	for _, d := range declared {
		accounts[d.Name] = d.Accounts
	}
	assert.Equal(t, map[string][]int64{"both": {owner}}, accounts, "a collection of nobody is left out, so the scheduler publishes nothing for it")
}

func TestThePeoplesStatusIsWrittenOnlyWhenItChanges(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	var written []string
	k.keeper.Client = interceptor.NewClient(statusAsApply(k.client.(client.WithWatch)), interceptor.Funcs{
		SubResourceApply: func(ctx context.Context, c client.Client, sub string, obj runtime.ApplyConfiguration, opts ...client.SubResourceApplyOption) error {
			ao := &client.SubResourceApplyOptions{}
			ao.ApplyOpts(opts)
			written = append(written, ao.FieldManager)
			return c.SubResource(sub).Apply(ctx, obj, opts...)
		},
	})
	require.NoError(t, k.keeper.Once(t.Context()))
	count := func() (n int) {
		for _, m := range written {
			if m == string(k8s.ManagerCatalogRecommendPeople) {
				n++
			}
		}
		return n
	}
	require.Equal(t, 1, count(), "one write of both people")
	require.NoError(t, k.keeper.Once(t.Context()))
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, 1, count(), "what it already says is not written again")

	// A pick lands: the owner's collection holds four titles.
	k.uids(t)
	k.answer(t, "u-"+personOf("for-you", owner), owner, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter})
	require.NoError(t, k.keeper.Once(t.Context()))
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, 2, count())
	var picks int32
	for _, p := range k.people(t, "for-you") {
		if p.Account == owner {
			picks = p.Picks
		}
	}
	assert.EqualValues(t, 4, picks, "the picks the cache has of their collection")
}

// A declaration that says smart is one title for everyone: each person's
// collection and each of their rows is smart in the same apply that names
// its titles, or two people's of one title would be one list in Plex.
func smartDeclaration() *catalogv1.PlexCollection {
	d := forEveryone("for-you", "u-for-you")
	d.Spec.Title, d.Spec.Summary, d.Spec.SortTitle = "Recommended Movies", nil, nil
	d.Spec.Recommended.Smart = &catalogv1.PlexSmart{Unwatched: true}
	d.Spec.Sort = &catalogv1.PlexSort{Field: "random"}
	return d
}

func upNext() recommend.Row {
	return recommend.Row{Kind: recommend.RowNext, Key: "next", Title: "Up next", Picks: filmPicks(tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter)}
}

func TestASmartFamilyIsOneTitleForEveryoneAndItsRowsAreSmartToo(t *testing.T) {
	k := keeperNew(t, smartDeclaration())
	// The friend's share plays only PG and PG-13, and the keeper holds a
	// pick to that.
	k.rate(t, "PG")
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.uids(t)
	for _, who := range []int64{owner, friend} {
		k.answer(t, "u-"+personOf("for-you", who), who, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter, 949}, upNext())
	}
	require.NoError(t, k.keeper.Once(t.Context()))

	for _, who := range []int64{owner, friend} {
		child, ok := k.collection(t, personOf("for-you", who))
		require.True(t, ok)
		assert.Equal(t, "Recommended Movies", child.Spec.Title, "the same title for everyone")
		assert.Equal(t, &catalogv1.PlexSort{Field: "random"}, child.Spec.Sort)
		assert.Equal(t, &catalogv1.PlexSmart{Unwatched: true}, child.Spec.Recommended.Smart)
		require.NotNil(t, child.Spec.Members)
		assert.Equal(t, &catalogv1.PlexSmart{Unwatched: true}, child.Spec.Members.Smart, "members and smart in one apply")
		assert.GreaterOrEqual(t, len(child.Spec.Members.Items), recommend.MinRowPicks)

		row, ok := k.collection(t, personOf("for-you", who)+"-next")
		require.True(t, ok, "the row is made")
		assert.Equal(t, "Up next", row.Spec.Title, "a row names nobody")
		assert.Equal(t, &catalogv1.PlexSort{Field: "random"}, row.Spec.Sort)
		require.NotNil(t, row.Spec.Members)
		assert.Equal(t, &catalogv1.PlexSmart{Unwatched: true}, row.Spec.Members.Smart)
		assert.Equal(t, []string{recommend.RowLabel(who)}, row.Spec.Labels, "and is shown to its person by a label")
	}
}

// A normal collection of members that has the keeper's picks stands when a
// declaration comes to say smart: the comparison that decides "nothing
// changed" sees the smart setting too.
func TestAPersonsMembersStandingAsNormalAreAppliedAgainWhenTheDeclarationSaysSmart(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.uids(t)
	k.answer(t, "u-"+personOf("for-you", owner), owner, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter, 949})
	require.NoError(t, k.keeper.Once(t.Context()))
	mine, _ := k.collection(t, personOf("for-you", owner))
	require.NotNil(t, mine.Spec.Members)
	require.Nil(t, mine.Spec.Members.Smart)

	declaration, _ := k.collection(t, "for-you")
	declaration.Spec.Recommended.Smart = &catalogv1.PlexSmart{}
	declaration.Spec.Sort = &catalogv1.PlexSort{Field: "random"}
	require.NoError(t, k.client.Update(t.Context(), &declaration))
	require.NoError(t, k.keeper.Once(t.Context())) // the person's spec says smart
	require.NoError(t, k.keeper.Once(t.Context())) // and now its members do
	mine, _ = k.collection(t, personOf("for-you", owner))
	assert.Equal(t, &catalogv1.PlexSmart{}, mine.Spec.Recommended.Smart)
	assert.Equal(t, &catalogv1.PlexSort{Field: "random"}, mine.Spec.Sort)
	assert.Equal(t, &catalogv1.PlexSmart{}, mine.Spec.Members.Smart)
}

// rate gives every film of the library the certification cert.
func (k *keeperRig) rate(t *testing.T, cert string) {
	t.Helper()
	var list catalogv1.MovieList
	require.NoError(t, k.client.List(t.Context(), &list, client.InNamespace(ns)))
	for i := range list.Items {
		m := &list.Items[i]
		if m.Status.Metadata != nil {
			m.Status.Metadata.Certification = cert
			require.NoError(t, k.client.Update(t.Context(), m))
		}
	}
}
