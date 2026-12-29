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

package recommended_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/recommended"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

func title(kind recommend.Kind, n int64, onServer bool, rating float64) recommend.Title {
	t := recommend.Title{
		ID: recommend.TitleID(kind, n), Kind: kind, TmdbID: n, ImdbID: fmt.Sprintf("tt%07d", n), Title: fmt.Sprint("space ", n), Year: 2001,
		Language: "en", Runtime: 100, Genres: []string{"space-genre"}, Keywords: []string{"space-a", "space-b", "space-c"},
		Directors: []string{"space-director"}, Franchise: "space-collection", Certification: "PG-13", Rating: rating, Votes: 3_000_000,
	}
	if onServer {
		t.OnServer, t.Section, t.AddedAt = true, "Movies", now.Add(-400*24*time.Hour)
	}
	if kind == recommend.KindSeries {
		t.TvdbID = n + 5000
	}
	return t
}

// store holds the record the recommend agent would write for a person who
// loved three space films, with titles it lacks of several ratings, worked
// out through the real producers.
func store(t *testing.T) wants.Store {
	t.Helper()
	titles := []recommend.Title{
		title(recommend.KindMovie, 1, true, 7), title(recommend.KindMovie, 2, true, 7), title(recommend.KindMovie, 3, true, 7),
		title(recommend.KindMovie, 42, false, 7), title(recommend.KindMovie, 43, false, 3), title(recommend.KindMovie, 44, false, 9),
		title(recommend.KindSeries, 50, false, 7),
	}
	in := signals.Input{Items: map[string]signals.Item{}}
	for n, r := range map[int64]int32{1: 10, 2: 9, 3: 8} {
		it := signals.Item{Kind: recommend.KindMovie, TmdbID: n, Title: fmt.Sprint("t", n)}
		in.Items[it.ID()] = it
		in.Plays = append(in.Plays, signals.Play{ID: it.ID(), At: now})
		in.Standings = append(in.Standings, signals.Standing{ID: it.ID(), Rated: true, Rating: r, RatedAt: now, Count: 1, LastAt: now})
	}
	rec := signals.Build(signals.Record{Account: 9, Username: "Ann"}, in, now)
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	_, _, err := s.Replace(t.Context(), 9, func(prev *wants.Record) wants.Record {
		return wants.Work(profile.Build(rec, titles, nil, now), rec, titles, prev, now)
	})
	require.NoError(t, err)
	return s
}

func fetch(t *testing.T, s wants.Store, kind commonv1.MediaKind, cfg importlist.RecommendedConfig) []importlist.Item {
	t.Helper()
	l, err := recommended.New("ann", kind, cfg, s.All)
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	return items
}

func tmdbs(items []importlist.Item) []string {
	out := []string{}
	for _, i := range items {
		out = append(out, i.ExternalIDs.TMDB)
	}
	return out
}

func TestTheListIsThePersonsWantsAtItsBar(t *testing.T) {
	s := store(t)
	rec, _, err := s.Read(t.Context(), 9)
	require.NoError(t, err)
	byID := map[string]wants.Want{}
	for _, w := range rec.Wants {
		byID[w.ID] = w
	}
	require.Contains(t, byID, "m42")
	require.Contains(t, byID, "m44")
	require.Contains(t, byID, "s50")
	require.NotContains(t, byID, "m43", "a poor title is not wanted at all")
	require.Greater(t, byID["m44"].Score, byID["m42"].Score)

	// A bar between the two splits them.
	mid := int((byID["m42"].Score + byID["m44"].Score) / 2 * 10)
	tests := map[string]struct {
		kind commonv1.MediaKind
		cfg  importlist.RecommendedConfig
		want []string
	}{
		"the default bar is 8.0":      {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann"}, nil},
		"a lower bar adds more":       {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann", MinScore: 60}, []string{"44", "42"}},
		"a bar in between":            {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann", MinScore: mid}, []string{"44"}},
		"a score may pass 10":         {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann", MinScore: 100}, []string{"44"}},
		"the user is matched by case": {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "ANN", MinScore: 60}, []string{"44", "42"}},
		"series are its own kind":     {commonv1.MediaKindSeries, importlist.RecommendedConfig{User: "Ann", MinScore: 60}, []string{"50"}},
		"someone else has no wants":   {commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Bob", MinScore: 60}, []string{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := tmdbs(fetch(t, s, tt.kind, tt.cfg))
			if tt.want == nil { // the default bar: whatever the record has at 8.0
				tt.want = []string{}
				for _, w := range rec.Wants {
					if w.Kind == recommend.KindMovie && w.Score >= 8.0 {
						tt.want = append(tt.want, fmt.Sprint(w.TmdbID))
					}
				}
			}
			assert.Equal(t, tt.want, got)
		})
	}

	t.Run("an item carries the ids the add needs", func(t *testing.T) {
		items := fetch(t, s, commonv1.MediaKindSeries, importlist.RecommendedConfig{User: "Ann", MinScore: 60})
		require.Len(t, items, 1)
		assert.Equal(t, "50", items[0].ExternalIDs.TMDB)
		assert.Equal(t, "5050", items[0].ExternalIDs.TVDB)
		assert.Equal(t, "tt0000050", items[0].ExternalIDs.IMDb)
		assert.Equal(t, "space 50", items[0].Title)
		assert.EqualValues(t, 2001, items[0].Year)
	})
}

func TestAPersonWithNoRecordYetIsAnEmptyList(t *testing.T) {
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	assert.Empty(t, fetch(t, s, commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann"}))
}

// TestTheBarIsHeldToTheHundredth: the record keeps a score to 0.01, cut and
// never rounded up, and the bar is in tenths.
func TestTheBarIsHeldToTheHundredth(t *testing.T) {
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	want := func(n int64, score float64) wants.Want {
		return wants.Want{ID: recommend.TitleID(recommend.KindMovie, n), Kind: recommend.KindMovie, TmdbID: n, Title: fmt.Sprint("t", n), Score: score, Confidence: 0.5}
	}
	_, _, err := s.Replace(t.Context(), 9, func(*wants.Record) wants.Record {
		return wants.Record{Account: 9, Username: "Ann", UpdatedAt: now, Wants: []wants.Want{
			want(4, 8.29), want(3, 8.1), want(2, 8.0), want(1, 7.99),
		}}
	})
	require.NoError(t, err)
	for bar, listed := range map[int][]string{
		80: {"4", "3", "2"},
		81: {"4", "3"},
		82: {"4"},
		83: {},
	} {
		assert.Equal(t, listed, tmdbs(fetch(t, s, commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann", MinScore: bar})), "bar %d", bar)
	}
}

// TestAListThatNamesNobodyIsEmpty: no name is nobody, not everyone whose
// record carries none.
func TestAListThatNamesNobodyIsEmpty(t *testing.T) {
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	_, _, err := s.Replace(t.Context(), 7, func(*wants.Record) wants.Record {
		return wants.Record{Account: 7, UpdatedAt: now, Wants: []wants.Want{
			{ID: "m1", Kind: recommend.KindMovie, TmdbID: 1, Title: "t1", Score: 9, Confidence: 0.5},
		}}
	})
	require.NoError(t, err)
	for _, user := range []string{"", "  "} {
		assert.Empty(t, fetch(t, s, commonv1.MediaKindMovie, importlist.RecommendedConfig{User: user}), "user %q", user)
	}
}

func TestAReadFailureIsAnError(t *testing.T) {
	l, err := recommended.New("ann", commonv1.MediaKindMovie, importlist.RecommendedConfig{User: "Ann"},
		func(context.Context) ([]wants.Record, error) { return nil, assert.AnError })
	require.NoError(t, err)
	_, err = l.Fetch(t.Context())
	require.ErrorIs(t, err, assert.AnError)
}

func TestOnlyFilmsAndSeries(t *testing.T) {
	_, err := recommended.New("ann", commonv1.MediaKindAlbum, importlist.RecommendedConfig{User: "Ann"}, nil)
	require.ErrorIs(t, err, recommended.ErrUnsupportedKind)
}
