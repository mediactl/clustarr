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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

// firstGet runs f before the first Get of the bucket.
type firstGet struct {
	events.KV
	once sync.Once
	f    func()
}

func (h *firstGet) Get(ctx context.Context, key string) (events.Entry, error) {
	h.once.Do(h.f)
	return h.KV.Get(ctx, key)
}

// failingGet is a bucket one key of which cannot be read.
type failingGet struct {
	events.KV
	key string
}

func (h failingGet) Get(ctx context.Context, key string) (events.Entry, error) {
	if key == h.key {
		return events.Entry{}, errors.New("nats: timeout")
	}
	return h.KV.Get(ctx, key)
}

// restarted is the keeper of a manager that has just started, reading
// evidence through library.
func (k *keeperRig) restarted(library controller.Library) *controller.Collections {
	return &controller.Collections{
		Client: statusAsApply(k.client.(client.WithWatch)), Namespace: ns, Signals: k.sig, Picks: k.picks, Clock: k.clock.Now, Library: library,
	}
}

func (k *keeperRig) stand(t *testing.T, declaration string, why string) {
	t.Helper()
	for _, who := range []int64{owner, friend} {
		_, ok := k.collection(t, personOf(declaration, who))
		assert.True(t, ok, "the collection of %d stands: %s", who, why)
	}
}

// A keeping asks the reading that named its people, never the catalog as
// it is a moment later. The manager starts, the keeper reads the people
// while the catalog has not been through the library, and the catalog's
// first pass ends before the keeper comes to the collection: what was not
// read is not "no evidence", and the collection keeps its titles.
func TestACatalogPassThatEndsDuringAKeepingEmptiesNothing(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	for i, guid := range []string{guidArrival, guidAnnihilation, keeperFilms[0].guid} {
		k.plex.play(plexOwner, guid, at(5+i))
	}
	require.NoError(t, k.feed.Once(t.Context()))
	k.answer(t, "u-top", owner, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter})

	k.keeper.Library = k.cat
	k.keeper.Picks = &firstGet{KV: k.picks, f: func() { require.NoError(t, k.cat.Once(t.Context())) }}
	require.NoError(t, k.keeper.Once(t.Context()))
	require.True(t, k.cat.Indexed(), "the pass ended while the keeper kept")
	assert.Len(t, k.members(t, "top"), 4, "the owner's three plays were not counted, which is not their having none")
	assert.Empty(t, k.people(t, "top"), "and nothing is said of where they stand")

	// The next keeping reads the people again, through the index.
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Len(t, k.members(t, "top"), 4)
	people := k.people(t, "top")
	require.Len(t, people, 1)
	assert.Equal(t, catalogv1.PlexRecommendedListed, people[0].State)
	assert.EqualValues(t, 3, people[0].Evidence)
}

// A record of the signals that is there and does not decode is not a
// person who is gone: nobody's collection is deleted, and none is made,
// until the feed has written it again.
func TestARecordThatDoesNotDecodeIsNotAPersonWhoIsGone(t *testing.T) {
	other := forEveryone("also", "u-also")
	other.Spec.Title = "Also for {name}"
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "made")

	whole, err := k.sig.Get(t.Context(), signals.Key(friend))
	require.NoError(t, err)
	_, err = k.sig.Put(t.Context(), signals.Key(friend), []byte("{"))
	require.NoError(t, err)
	require.NoError(t, k.client.Create(t.Context(), other))
	k.clock.Advance(6 * time.Minute) // past the keeper's reading of who the people are
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "a record that does not decode")
	_, ok := k.collection(t, personOf("also", owner))
	assert.False(t, ok, "who the people are is not all known: none is made")

	// The record is written again, as a rebuild of the feed writes it.
	_, err = k.sig.Put(t.Context(), signals.Key(friend), whole.Value)
	require.NoError(t, err)
	k.clock.Advance(6 * time.Minute)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "read again")
	k.stand(t, "also", "and the reading is whole")
}

// A record whose read fails, fails the keeping: the next one reads again.
func TestARecordThatCannotBeReadFailsTheKeeping(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "made")

	k.keeper.Signals = failingGet{KV: k.sig, key: signals.Key(friend)}
	k.clock.Advance(6 * time.Minute)
	require.Error(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "a read that failed")
}

// The first pass after a start has no earlier index to carry a title from:
// one whose read failed is not on record as on the server or off it, and a
// person it is evidence for is not said to be below the bar.
func TestATitleTheFirstPassCouldNotPlaceIsNotMissingEvidence(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "made")

	// The manager restarts while Plex cannot say where one film is.
	k.sections.fail[guidAnnihilation] = true
	cat := k.catalog(k.sections)
	require.Error(t, cat.Once(t.Context()))
	require.True(t, cat.Indexed(), "one title of the library failed: the pass makes an index")
	annihilation := recommend.TitleID(recommend.KindMovie, 300668)
	_, _, placed := cat.Place(annihilation)
	require.False(t, placed)
	assert.True(t, cat.Unplaced(annihilation))
	keeper := k.restarted(cat)
	require.NoError(t, keeper.Once(t.Context()))
	k.stand(t, "for-you", "two titles counted and a third not placed")

	// Somebody the film is no evidence for is still said to wait: the
	// friend's record now holds one film, placed.
	other := forEveryone("also", "u-also")
	other.Spec.Title = "Also for {name}"
	require.NoError(t, k.client.Create(t.Context(), other))
	require.NoError(t, keeper.Once(t.Context()))
	_, ok := k.collection(t, personOf("also", owner))
	assert.False(t, ok, "and none is made for a person the index cannot speak for")

	// Plex answers again: the next pass places it, and they are listed.
	delete(k.sections.fail, guidAnnihilation)
	k.clock.Advance(7 * time.Hour) // past what the Placer and the keeper remember
	require.NoError(t, cat.Once(t.Context()))
	assert.False(t, cat.Unplaced(annihilation))
	require.NoError(t, keeper.Once(t.Context()))
	k.stand(t, "for-you", "placed")
	k.stand(t, "also", "placed")
}

// A title that failed in a pass and that the index before did not hold was
// read by that index's pass and was not on the server: it is not unplaced.
func TestATitleAnEarlierPassReadAsOffTheServerIsNotUnplaced(t *testing.T) {
	k := keeperNew(t)
	delete(k.sections.by, guidAnnihilation) // no section holds it
	require.NoError(t, k.cat.Once(t.Context()))
	annihilation := recommend.TitleID(recommend.KindMovie, 300668)
	require.False(t, k.cat.Unplaced(annihilation))

	k.sections.fail[guidAnnihilation] = true
	k.clock.Advance(7 * time.Hour)
	require.Error(t, k.cat.Once(t.Context()))
	_, _, placed := k.cat.Place(annihilation)
	assert.False(t, placed)
	assert.False(t, k.cat.Unplaced(annihilation), "the pass before read it and it was on no shelf")
}

// Plex answers "no section holds it" for every title while it starts: a
// pass that found nothing on the server makes no index, and one that found
// under half of what the index holds is refused twice running.
func TestAPassThatFindsTheServerEmptyOrHalfGoneDoesNotReplaceTheIndex(t *testing.T) {
	k := keeperNew(t, forEveryone("for-you", "u-for-you"))
	held := k.sections.by
	empty := catalogSections{by: map[string]string{}, fail: map[string]bool{}}

	first := k.catalog(empty)
	require.NoError(t, first.Once(t.Context()))
	assert.False(t, first.Indexed(), "a first pass that found nothing on the server is no index")

	k.known(t)
	require.NoError(t, k.keeper.Once(t.Context()))
	k.stand(t, "for-you", "made")
	arrival := recommend.TitleID(recommend.KindMovie, 329865)

	// Plex restarts and places one film of the library for two passes.
	for guid := range held {
		if guid != keeperFilms[0].guid {
			delete(k.sections.by, guid)
		}
	}
	for pass := 1; pass <= 2; pass++ {
		k.clock.Advance(7 * time.Hour)
		require.NoError(t, k.cat.Once(t.Context()))
		_, _, ok := k.cat.Place(arrival)
		assert.True(t, ok, "pass %d: the index of the whole library stands", pass)
		require.NoError(t, k.keeper.Once(t.Context()))
		k.stand(t, "for-you", "the index stands")
	}

	// A third pass in a row says the same: the library is what Plex says.
	k.clock.Advance(7 * time.Hour)
	require.NoError(t, k.cat.Once(t.Context()))
	_, _, ok := k.cat.Place(arrival)
	assert.False(t, ok, "the third pass is believed")
}

// A person whose signals changed is read again at once: the play that
// lists them does not wait out the keeper's reading of the people.
func TestATouchedPersonsEvidenceIsReadAgain(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	for i, guid := range []string{guidArrival, guidAnnihilation} {
		k.plex.play(plexOwner, guid, at(5+i))
	}
	require.NoError(t, k.feed.Once(t.Context()))
	k.gate(t)
	k.answer(t, "u-top", owner, []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter})
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Empty(t, k.members(t, "top"), "two titles: no list")

	k.plex.play(plexOwner, keeperFilms[0].guid, at(1))
	require.NoError(t, k.feed.Once(t.Context()))
	k.keeper.Touch(owner) // as the due pass does for a person whose signals changed
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Len(t, k.members(t, "top"), 4, "the third title lists them, with no wait")
}
