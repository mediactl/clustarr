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
package controller_test

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/recommend/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// listedRig is a due rig whose Due is told of the libraries' stamps as the
// manager wires it: by the models scheduler, over the real models' store.
type listedRig struct {
	*dueRig
	libraries []controller.LibraryTitles
	models    *controller.Models
}

func listedNew(t *testing.T) *listedRig {
	t.Helper()
	r := &listedRig{dueRig: dueNew(t), libraries: []controller.LibraryTitles{
		{Library: "Movies", Kind: recommend.KindMovie, IDs: []int32{11, 12, 949}},
	}}
	r.models = &controller.Models{
		Store:     r.rig.bus.ObjectStore(events.BucketRecommendModels),
		Libraries: func() ([]controller.LibraryTitles, bool) { return r.libraries, true },
	}
	r.due.Lists = r.models.Stamps
	r.due.Written = r.rig.bus.KV(events.BucketRecommendLists)
	return r
}

// written writes the owner's list as the agent does at a settle.
func (r *listedRig) written(t *testing.T) {
	t.Helper()
	require.NoError(t, list.Put(t.Context(), r.due.Written, list.Record{
		Account: owner, Library: "Movies", Kind: recommend.KindMovie, BuiltAt: r.clock.Now(),
	}))
}

// settled runs passes until the stamps have stood, and returns how many
// settle tasks they published.
func (r *listedRig) settled(t *testing.T) int {
	t.Helper()
	before := len(r.bus.settles(t))
	for range 4 {
		require.NoError(t, r.due.Once(t.Context()))
		if len(r.bus.settles(t)) > before {
			r.written(t)
		}
		r.clock.Advance(time.Minute)
	}
	return len(r.bus.settles(t)) - before
}

func (r *listedRig) model(t *testing.T, built time.Time) {
	t.Helper()
	_, err := r.models.Store.Put(t.Context(), train.ModelObject("Movies"), strings.NewReader("model"),
		events.ObjectMeta{Metadata: train.Meta{Library: "Movies", Built: built}.Metadata("test")})
	require.NoError(t, err)
}

func TestAPersonIsSettledForANewModelAChangedLibraryAndAWeekOldListAndForNothingElse(t *testing.T) {
	r := listedNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	assert.Equal(t, 2, r.settled(t), "the first: one with their first turn, one once the stamps have stood")
	assert.Zero(t, r.settled(t), "nothing changed")

	r.clock.Advance(controller.StampSettleEvery)
	r.model(t, r.clock.Now())
	assert.Equal(t, 1, r.settled(t), "a new model")
	assert.Zero(t, r.settled(t))

	r.clock.Advance(controller.StampSettleEvery)
	r.libraries[0].IDs = append(r.libraries[0].IDs, 1538)
	before := len(r.bus.settles(t))
	require.NoError(t, r.due.Once(t.Context()))
	assert.Len(t, r.bus.settles(t), before, "not before the agent's read of the catalog has lapsed")
	assert.Equal(t, 1, r.settled(t), "a title added")
	assert.Zero(t, r.settled(t))

	r.libraries = append(r.libraries, controller.LibraryTitles{Library: "Anime", Kind: recommend.KindMovie, IDs: []int32{5}})
	assert.Zero(t, r.settled(t), "a library none of their collections is in")

	// A manager that restarts asks nothing again.
	due := r.newDue()
	due.Lists, due.Written = r.models.Stamps, r.due.Written
	r.due = due
	assert.Zero(t, r.settled(t))

	r.clock.Advance(controller.DueWeekly)
	assert.Equal(t, 1, r.settled(t), "a week old")
	assert.Zero(t, r.settled(t))
}

func TestAScanThatAddsTitlesPassAfterPassSettlesAPersonOnceInHalfAnHour(t *testing.T) {
	r := listedNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	r.settled(t)
	r.clock.Advance(controller.StampSettleEvery)
	total := 0
	for i := range int32(5) {
		r.libraries[0].IDs = append(r.libraries[0].IDs, 2000+i)
		total += r.settled(t)
	}
	assert.Equal(t, 1, total, "five passes, each with a title more")
	r.clock.Advance(controller.StampSettleEvery)
	assert.Equal(t, 1, r.settled(t), "what arrived inside the window fires when it ends")
	assert.Zero(t, r.settled(t))
}

func TestALibraryWithNoStampStopsNoTriggerOfTheOthers(t *testing.T) {
	r := listedNew(t)
	anime := recommended("anime", "u-anime", "")
	anime.Spec.Library = "Anime"
	require.NoError(t, r.client.Create(t.Context(), anime))
	require.NoError(t, r.feed.Once(t.Context()))
	r.settled(t)
	r.clock.Advance(controller.StampSettleEvery)
	r.model(t, r.clock.Now())
	assert.Equal(t, 1, r.settled(t), "a new model of the library that has a stamp")
}

func TestAPersonIsSettledAgainWhenTheirListWasNeverWritten(t *testing.T) {
	r := listedNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	passes := func(d time.Duration) int {
		before := len(r.bus.settles(t))
		for range int(d / (10 * time.Minute)) {
			require.NoError(t, r.due.Once(t.Context()))
			r.clock.Advance(10 * time.Minute)
		}
		return len(r.bus.settles(t)) - before
	}
	passes(30 * time.Minute)
	assert.Equal(t, 2, passes(2*time.Hour), "no list came of the task: once an hour")
	r.written(t)
	assert.Zero(t, passes(3*time.Hour), "a list written is not asked for again")
	r.clock.Advance(controller.DueWeekly)
	r.written(t)
	require.NoError(t, r.due.Once(t.Context()))
}

var shownFilms = []int64{tmdbRonin, tmdbCollateral, tmdbThief, tmdbManhunter}

func (k *keeperRig) change(t *testing.T, account int64, fn func(*signals.Record)) {
	t.Helper()
	rec := k.record(t, account)
	fn(&rec)
	b, err := json.Marshal(rec)
	require.NoError(t, err)
	_, err = k.sig.Put(t.Context(), signals.Key(account), b)
	require.NoError(t, err)
}

func (k *keeperRig) rowMembers(t *testing.T) []string {
	t.Helper()
	return k.members(t, "top-next")
}

func TestATitleWatchedLeavesTheCollectionAndItsRowsAtTheKeepersNextPass(t *testing.T) {
	k := keeperNew(t, func() *catalogv1.PlexCollection {
		c := keeperCollection("top", "u-top")
		c.Spec.Recommended.Rows = 3
		return c
	}())
	k.known(t)
	all := append([]int64{329865}, shownFilms...)
	row := recommend.Row{Kind: recommend.RowNext, Key: "next", Title: "Up next", Picks: filmPicks(append([]int64{300668}, shownFilms...)...)}
	// The answer names titles they have watched too: nothing wrote it since.
	k.answer(t, "u-top", owner, all, row)
	require.NoError(t, k.keeper.Once(t.Context()))
	want := []string{"ronin", "collateral", "thief", "manhunter"}
	assert.Equal(t, want, k.members(t, "top"), "arrival is watched")
	assert.Equal(t, want, k.rowMembers(t), "and annihilation off the row")

	k.change(t, owner, func(r *signals.Record) {
		r.Entries = append(r.Entries, signals.Entry{ID: "m949", Kind: recommend.KindMovie, TmdbID: 949, Plays: 1})
	})
	k.answer(t, "u-top", owner, append(all, 949), row)
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Equal(t, want, k.members(t, "top"))
}

func TestACollectionOfSeveralPeopleShowsNothingAnyOfThemMayNotBeShown(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top", "owner", "friend"))
	k.rate(t, "PG")
	k.known(t)
	k.answer(t, "u-top", 0, append([]int64{949}, shownFilms...))
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Len(t, k.members(t, "top"), 4)

	k.change(t, friend, func(r *signals.Record) {
		r.Entries = append(r.Entries, signals.Entry{ID: "m8195", Kind: recommend.KindMovie, TmdbID: 8195, Plays: 1})
	})
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Empty(t, k.members(t, "top"), "ronin left for the friend, and three are no row")

	k.answer(t, "u-top", 0, append([]int64{949}, shownFilms...))
	k.change(t, friend, func(r *signals.Record) { r.Entries = nil })
	k.change(t, owner, func(r *signals.Record) {
		r.Entries = nil
		r.Profile = &recommend.PersonProfile{Avoids: []string{"heist"}}
	})
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Empty(t, k.members(t, "top"), "one of them avoids them all")
}

// TestUpNextKeepsWhatANewSeasonArrivedOf: a title of theirs is on no Top
// picks, and stays on Up next when a new season of it has arrived.
func TestUpNextKeepsWhatANewSeasonArrivedOf(t *testing.T) {
	c := keeperCollection("top", "u-top")
	c.Spec.Recommended.Rows = 3
	k := keeperNew(t, c)
	k.known(t)
	k.change(t, owner, func(r *signals.Record) {
		for i := range r.Entries {
			if r.Entries[i].ID == "m949" {
				r.Entries[i].NewSeasonAt = k.clock.Now()
			}
		}
	})
	all := append([]int64{949}, shownFilms...)
	k.answer(t, "u-top", owner, all, recommend.Row{Kind: recommend.RowNext, Key: "next", Title: "Up next", Picks: filmPicks(all...)})
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.NotContains(t, k.members(t, "top"), "heat")
	assert.Contains(t, k.rowMembers(t), "heat")
}

// TestATitleWatchedLeavesACollectionWithAPromptAndOneWithoutAlike: the
// keeper filters the turn's picks as it does a list's.
func TestATitleWatchedLeavesACollectionWithAPromptAndOneWithoutAlike(t *testing.T) {
	asked := keeperCollection("asked", "u-asked")
	asked.Spec.Recommended.Prompt = "lighter things for a weeknight"
	// Two films more, so that each collection still has a row's worth when one
	// film is avoided and one watched.
	extra := []int64{38985, 1620}
	objs := []client.Object{keeperCollection("top", "u-top"), asked}
	for i, name := range []string{"sorcerer", "hitman"} {
		m := known(movie(name, types.UID("u-"+name), extra[i]), "plex://movie/bbb"+strconv.Itoa(i), name, 1977)
		m.Status.Metadata.ExternalIDs["tmdb"] = strconv.FormatInt(extra[i], 10)
		m.Status.HasFile = true
		objs = append(objs, m)
	}
	asked.Spec.Recommended.Limit, objs[0].(*catalogv1.PlexCollection).Spec.Recommended.Limit = 8, 8
	k := keeperNew(t, objs...)
	k.sections.by["plex://movie/bbb0"], k.sections.by["plex://movie/bbb1"] = "Movies", "Movies"
	// One film is a western, which the person avoids: only serve leaves that
	// out, whatever a collection's prompt.
	var western catalogv1.Movie
	require.NoError(t, k.client.Get(t.Context(), types.NamespacedName{Namespace: ns, Name: "manhunter"}, &western))
	western.Status.Metadata.Genres = []string{"Western"}
	require.NoError(t, k.client.Update(t.Context(), &western))
	k.known(t)
	k.change(t, owner, func(r *signals.Record) { r.Profile = &recommend.PersonProfile{Avoids: []string{"western"}} })
	all := append(append([]int64{949}, shownFilms...), extra...)
	k.answer(t, "u-top", owner, all)
	turned := slices.Clone(all)
	slices.Reverse(turned)
	k.answer(t, "u-asked", owner, turned)
	require.NoError(t, k.keeper.Once(t.Context()))
	for _, name := range []string{"top", "asked"} {
		assert.NotContains(t, k.members(t, name), "heat", "%s holds nothing watched", name)
		assert.Len(t, k.members(t, name), 5, name)
		assert.NotContains(t, k.members(t, name), "manhunter", "%s holds nothing they avoid", name)
	}
	k.change(t, owner, func(r *signals.Record) {
		r.Entries = append(r.Entries, signals.Entry{ID: "m" + strconv.FormatInt(tmdbRonin, 10), Kind: recommend.KindMovie, TmdbID: tmdbRonin, Plays: 1})
	})
	require.NoError(t, k.keeper.Once(t.Context()))
	for _, name := range []string{"top", "asked"} {
		assert.NotContains(t, k.members(t, name), "ronin", name)
	}
}

// TestATitleTheCatalogCannotDescribeStaysAMember: an entry missing from the
// catalog, or one that does not decode, is no word that the title is gone.
func TestATitleTheCatalogCannotDescribeStaysAMember(t *testing.T) {
	k := keeperNew(t, keeperCollection("top", "u-top"))
	k.known(t)
	k.answer(t, "u-top", owner, shownFilms)
	require.NoError(t, k.keeper.Once(t.Context()))
	require.Len(t, k.members(t, "top"), 4)
	cat := k.bus.KV(events.BucketRecommendCatalog)
	for i, id := range shownFilms {
		key := recommend.CatalogKey(recommend.KindMovie, id)
		if i%2 == 0 {
			require.NoError(t, cat.Delete(t.Context(), key))
		} else {
			_, err := cat.Put(t.Context(), key, []byte("not a title"))
			require.NoError(t, err)
		}
	}
	require.NoError(t, k.keeper.Once(t.Context()))
	assert.Len(t, k.members(t, "top"), 4)
}

// TestASettleIsFollowedByThePacketsTurn holds that the manager, which alone
// dispatches a task, asks for the packet's turn once after each settle, and
// for a prompted collection never.
func TestASettleIsFollowedByThePacketsTurn(t *testing.T) {
	r := listedNew(t)
	require.NoError(t, r.client.Create(t.Context(), recommended("asked", "u-asked", "slow films")))
	require.NoError(t, r.feed.Once(t.Context()))
	packets := func() []recommend.Turn {
		var out []recommend.Turn
		for _, turn := range r.bus.turns(t) {
			if turn.Packet {
				out = append(out, turn)
			}
		}
		return out
	}
	r.settled(t)
	first := packets()
	require.NotEmpty(t, first)
	for _, turn := range first {
		assert.Equal(t, owner, turn.Account)
		require.Len(t, turn.Collections, 1)
		assert.Equal(t, "u-top", turn.Collections[0].UID)
	}
	r.settled(t)
	assert.Len(t, packets(), len(first), "no settle, no packet")

	r.clock.Advance(controller.StampSettleEvery)
	r.model(t, r.clock.Now())
	assert.Equal(t, 1, r.settled(t))
	assert.Len(t, packets(), len(first)+1)
}

// TestSettlesAMinuteApartAskForOnePacketTurnAFloor: a waiting packet turn
// holds a place on the turns' consumer, so the settles of a floor are
// followed by one turn, and the last of them still is.
func TestSettlesAMinuteApartAskForOnePacketTurnAFloor(t *testing.T) {
	r := listedNew(t)
	require.NoError(t, r.feed.Once(t.Context()))
	var sent []time.Time // when each packet turn was published
	var turns []recommend.Turn
	pass := func() {
		require.NoError(t, r.due.Once(t.Context()))
		var all []recommend.Turn
		for _, turn := range r.bus.turns(t) {
			if turn.Packet {
				all = append(all, turn)
			}
		}
		for range len(all) - len(turns) {
			sent = append(sent, r.clock.Now())
		}
		turns = all
	}
	var last time.Time
	for i := range 45 {
		last = r.clock.Now()
		r.watch(t, guidArrival, at(i))
		r.written(t)
		r.clock.Advance(30 * time.Second)
		pass()
		r.clock.Advance(30 * time.Second)
	}
	require.Len(t, sent, 2, "45 settles over 45 minutes")
	assert.GreaterOrEqual(t, sent[1].Sub(sent[0]), packet.Floor)
	for range 40 {
		r.clock.Advance(time.Minute)
		pass()
	}
	require.GreaterOrEqual(t, len(sent), 3, "the settles after the second turn are followed too")
	assert.False(t, turns[len(turns)-1].Settled.Before(last), "the last settle gets its turn")
	for i := 1; i < len(sent); i++ {
		assert.GreaterOrEqual(t, sent[i].Sub(sent[i-1]), packet.Floor)
	}
}
