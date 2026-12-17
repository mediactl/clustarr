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

// known has the feed write a record of each person the fixture holds.
func (k *keeperRig) known(t *testing.T) {
	t.Helper()
	k.plex.play(plexOwner, guidArrival, at(5))
	require.NoError(t, k.feed.Once(t.Context()))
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
	k.turn(t, 2)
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
	k.keeper.Client = interceptor.NewClient(k.client.(client.WithWatch), interceptor.Funcs{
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
	k.plex.play(plexOwner, guidArrival, at(5))
	k.turn(t, 2)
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
	_, err := k.picks.Get(t.Context(), "u-top")
	require.ErrorIs(t, err, events.ErrKeyNotFound, "the answer it was filled from is forgotten")
	_, ok := k.collection(t, personOf("top", owner))
	assert.True(t, ok, "the owner's is its own collection from here on")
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
