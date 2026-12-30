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

package mediuxcache_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/mediux"
	"github.com/mediactl/clustarr/pkg/metadata/mediuxcache"
)

// fake is MediUX as the cache sees it, counting every question.
type fake struct {
	calls map[string]int
	shows map[string]*mediux.Show
	tvdb  map[string]string
	fail  error
}

func (f *fake) ShowByTVDB(_ context.Context, tvdb string) (string, error) {
	f.calls["tvdb"]++
	if f.fail != nil {
		return "", f.fail
	}
	if id, ok := f.tvdb[tvdb]; ok {
		return id, nil
	}
	return "", fmt.Errorf("x: %w", metadata.ErrNotFound)
}

func (f *fake) ShowSets(_ context.Context, tmdb string) (*mediux.Show, error) {
	f.calls["show"]++
	if f.fail != nil {
		return nil, f.fail
	}
	if s, ok := f.shows[tmdb]; ok {
		return s, nil
	}
	return nil, fmt.Errorf("x: %w", metadata.ErrNotFound)
}

func (f *fake) MovieSets(context.Context, string) (*mediux.Movie, error) {
	f.calls["movie"]++
	return nil, fmt.Errorf("x: %w", metadata.ErrNotFound)
}

func (f *fake) CollectionSets(_ context.Context, id string) (*mediux.Collection, error) {
	f.calls["collection"]++
	return &mediux.Collection{ID: id, Sets: []mediux.CollectionSet{{ID: "14690", Downloads: 802}}}, nil
}

func harness(t *testing.T) (*mediuxcache.Cache, *fake, *clockwork.FakeClock) {
	t.Helper()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 10, 22, 8, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	ctx := context.Background()
	require.NoError(t, bus.Ensure(ctx, events.Default().ForSingleNode()))
	f := &fake{
		calls: map[string]int{},
		shows: map[string]*mediux.Show{"105248": {ID: "105248", Title: "Cyberpunk: Edgerunners", Sets: []mediux.ShowSet{{
			ID: "41471", Downloads: 1640, Poster: &mediux.File{ID: "p", Extension: "webp", Language: "en"},
			SeasonPosters: []mediux.SeasonPoster{{File: mediux.File{ID: "s1"}, Season: 1}},
			Titlecards:    []mediux.Titlecard{{File: mediux.File{ID: "e1"}, Season: 1, Episode: 1}},
		}}}},
		tvdb: map[string]string{"384541": "105248"},
	}
	c := &mediuxcache.Cache{KV: bus.KV(events.BucketMediux), Lookup: f, Now: clock.Now}
	return c, f, clock
}

func TestAShowsSetsAreAskedOnceAWeek(t *testing.T) {
	c, f, clock := harness(t)
	ctx := context.Background()
	show, err := c.ShowSets(ctx, "105248")
	require.NoError(t, err)
	require.Equal(t, "41471", show.Sets[0].ID)
	for range 5 {
		show, err = c.ShowSets(ctx, "105248")
		require.NoError(t, err)
	}
	require.Equal(t, 1, f.calls["show"], "five more reads, no more questions")
	require.Equal(t, *f.shows["105248"], *show, "a cached show comes back whole: its sets' files, languages, seasons and episodes")
	clock.Advance(8 * 24 * time.Hour)
	_, err = c.ShowSets(ctx, "105248")
	require.NoError(t, err)
	require.Equal(t, 2, f.calls["show"], "a week on, asked again")
}

// MediUX has no list of every item with a set any more: the lookup by an
// item's TMDB id is the question, and its "no" is kept a day.
func TestAnItemMediUXHasNothingForIsAskedOnceADay(t *testing.T) {
	c, f, clock := harness(t)
	ctx := context.Background()
	for range 3 {
		_, err := c.ShowSets(ctx, "777")
		require.ErrorIs(t, err, metadata.ErrNotFound)
		_, err = c.MovieSets(ctx, "778")
		require.ErrorIs(t, err, metadata.ErrNotFound)
	}
	require.Equal(t, 1, f.calls["show"])
	require.Equal(t, 1, f.calls["movie"])
	clock.Advance(23 * time.Hour)
	_, err := c.ShowSets(ctx, "777")
	require.ErrorIs(t, err, metadata.ErrNotFound)
	require.Equal(t, 1, f.calls["show"], "within the day, the negative entry stands")
	// The next day MediUX may have gained a set.
	f.shows["777"] = &mediux.Show{ID: "777"}
	clock.Advance(2 * time.Hour)
	show, err := c.ShowSets(ctx, "777")
	require.NoError(t, err)
	require.Equal(t, "777", show.ID)
	require.Equal(t, 2, f.calls["show"])
}

// The bucket has no TTL, so on a cluster that ran the client of the API
// MediUX retired it still holds what that client wrote: this is film 863's
// entry as talos held it on 2026-12-30, written 2026-11-25. Read as today's
// types it is two sets with no image between them, which would compose as
// "MediUX has nothing". The sets are kept under keys of their own, so it is
// never read: the film is asked for.
func TestAnEntryTheRetiredAPIsClientWroteIsNeverRead(t *testing.T) {
	old, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "data", "metadata", "mediux", "cache_entry_of_the_retired_api_863.json"))
	require.NoError(t, err)
	var entry struct {
		FetchedAt time.Time     `json:"fetchedAt"`
		Movie     *mediux.Movie `json:"movie"`
	}
	require.NoError(t, json.Unmarshal(old, &entry))
	require.NotNil(t, entry.Movie)
	require.Equal(t, "863", entry.Movie.ID)
	for _, s := range append(entry.Movie.Sets, entry.Movie.CollectionSets...) {
		require.Nil(t, s.Poster, "the old shape's images do not read as today's")
	}

	clock := clockwork.NewFakeClockAt(entry.FetchedAt.Add(time.Hour)) // fresh, were it read
	bus := membus.New(clock)
	ctx := context.Background()
	require.NoError(t, bus.Ensure(ctx, events.Default().ForSingleNode()))
	kv := bus.KV(events.BucketMediux)
	_, err = kv.Put(ctx, events.KVKeyToken("sets/movie/863"), old)
	require.NoError(t, err)
	f := &fake{calls: map[string]int{}}
	c := &mediuxcache.Cache{KV: kv, Lookup: f, Now: clock.Now}
	_, err = c.MovieSets(ctx, "863")
	require.ErrorIs(t, err, metadata.ErrNotFound, "the fake has no such film")
	require.Equal(t, 1, f.calls["movie"], "MediUX was asked: the old entry did not answer")
}

func TestAMappingIsKeptForGoodAndAMissForADay(t *testing.T) {
	c, f, clock := harness(t)
	ctx := context.Background()
	id, err := c.ShowTMDB(ctx, "384541")
	require.NoError(t, err)
	require.Equal(t, "105248", id)
	clock.Advance(400 * 24 * time.Hour)
	id, err = c.ShowTMDB(ctx, "384541")
	require.NoError(t, err)
	require.Equal(t, "105248", id)
	require.Equal(t, 1, f.calls["tvdb"], "an id mapping is never asked twice")
	_, err = c.ShowTMDB(ctx, "1")
	require.ErrorIs(t, err, metadata.ErrNotFound)
	_, err = c.ShowTMDB(ctx, "1")
	require.ErrorIs(t, err, metadata.ErrNotFound)
	require.Equal(t, 2, f.calls["tvdb"], "a miss is asked once a day")
	clock.Advance(25 * time.Hour)
	_, _ = c.ShowTMDB(ctx, "1")
	require.Equal(t, 3, f.calls["tvdb"])
}

func TestAStaleAnswerStandsWhenMediUXCannotBeAsked(t *testing.T) {
	c, f, clock := harness(t)
	ctx := context.Background()
	_, err := c.ShowSets(ctx, "105248")
	require.NoError(t, err)
	clock.Advance(8 * 24 * time.Hour)
	f.fail = errors.New("502")
	show, err := c.ShowSets(ctx, "105248")
	require.NoError(t, err, "the week-old answer over none")
	require.Equal(t, "41471", show.Sets[0].ID)
	// Without any answer, the error is the caller's.
	_, err = c.ShowSets(ctx, "999")
	require.Error(t, err)
}

// A collection's list of sets ranks the collection sets of every film in
// it, and is asked for once for all of them.
func TestACollectionsListIsAskedOnceForAllItsFilms(t *testing.T) {
	c, f, clock := harness(t)
	ctx := context.Background()
	for range 3 {
		col, err := c.CollectionSets(ctx, "2344")
		require.NoError(t, err)
		require.Equal(t, "2344", col.ID)
		require.Equal(t, 802, col.Sets[0].Downloads)
	}
	require.Equal(t, 1, f.calls["collection"])
	clock.Advance(8 * 24 * time.Hour)
	_, err := c.CollectionSets(ctx, "2344")
	require.NoError(t, err)
	require.Equal(t, 2, f.calls["collection"], "a week on, asked again")
}
