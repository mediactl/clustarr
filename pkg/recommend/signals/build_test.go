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

package signals_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

const day = 24 * time.Hour

var (
	film = signals.Item{Kind: recommend.KindMovie, Name: "the-matrix-1999", TmdbID: 603, Title: "The Matrix", Year: 1999}
	show = signals.Item{Kind: recommend.KindSeries, Name: "breaking-bad", TmdbID: 1396, TvdbID: 81189, Title: "Breaking Bad", Year: 2008}
)

func items(its ...signals.Item) map[string]signals.Item {
	out := map[string]signals.Item{}
	for _, it := range its {
		out[it.ID()] = it
	}
	return out
}

// one builds a record from in and answers its only entry.
func one(t *testing.T, in signals.Input) signals.Entry {
	t.Helper()
	rec := signals.Build(signals.Record{Account: 7}, in, now)
	require.Len(t, rec.Entries, 1)
	return rec.Entries[0]
}

func TestBuildFilm(t *testing.T) {
	id := film.ID()
	tests := []struct {
		name  string
		plays []signals.Play
		stand []signals.Standing
		want  func(t *testing.T, e signals.Entry)
	}{
		{
			name:  "played through once",
			plays: []signals.Play{{ID: id, At: ago(3 * day)}},
			stand: []signals.Standing{{ID: id, Count: 1, LastAt: ago(3 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(1), e.Plays)
				assert.False(t, e.Marked)
				assert.Equal(t, ago(3*day), e.FirstAt)
				assert.Equal(t, ago(3*day), e.LastAt)
				assert.Zero(t, e.Progress)
				assert.True(t, e.Watched())
			},
		},
		{
			name: "played three times and rated",
			plays: []signals.Play{
				{ID: id, At: ago(400 * day)}, {ID: id, At: ago(30 * day)}, {ID: id, At: ago(200 * day)},
			},
			stand: []signals.Standing{{ID: id, Count: 3, Rated: true, Rating: 9, RatedAt: ago(29 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(3), e.Plays)
				assert.Equal(t, ago(400*day), e.FirstAt)
				assert.Equal(t, ago(30*day), e.LastAt)
				assert.True(t, e.Rated)
				assert.Equal(t, int32(9), e.Rating)
				assert.Equal(t, ago(29*day), e.RatedAt)
			},
		},
		{
			name:  "marked as watched is no play",
			plays: []signals.Play{{ID: id, At: ago(2 * day), Marked: true}},
			stand: []signals.Standing{{ID: id, Count: 1, LastAt: ago(2 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Zero(t, e.Plays)
				assert.True(t, e.Marked)
				assert.Equal(t, ago(2*day), e.LastAt)
				assert.True(t, e.Watched())
			},
		},
		{
			name:  "counted by Plex with no play or mark to show for it",
			stand: []signals.Standing{{ID: id, Count: 2, LastAt: ago(50 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Zero(t, e.Plays)
				assert.True(t, e.Marked)
				assert.Equal(t, ago(50*day), e.LastAt)
			},
		},
		{
			name:  "a mark beside a play is a play",
			plays: []signals.Play{{ID: id, At: ago(9 * day), Marked: true}, {ID: id, At: ago(4 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(1), e.Plays)
				assert.False(t, e.Marked)
				assert.Equal(t, ago(9*day), e.FirstAt)
			},
		},
		{
			name:  "stopped a quarter of the way",
			stand: []signals.Standing{{ID: id, Offset: 30 * 60_000, Length: 120 * 60_000, LastAt: ago(20 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Zero(t, e.Plays)
				assert.False(t, e.Marked)
				assert.Equal(t, int32(250), e.Progress)
				assert.Equal(t, ago(20*day), e.ProgressAt)
				assert.False(t, e.Watched())
				assert.True(t, e.Touched())
			},
		},
		{
			name:  "a stopping point on a film already played through says nothing",
			plays: []signals.Play{{ID: id, At: ago(90 * day)}},
			stand: []signals.Standing{{ID: id, Count: 1, Offset: 10 * 60_000, Length: 120 * 60_000, LastAt: ago(1 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(1), e.Plays)
				assert.Zero(t, e.Progress)
				assert.True(t, e.ProgressAt.IsZero())
			},
		},
		{
			name:  "rated and never played",
			stand: []signals.Standing{{ID: id, Rated: true, Rating: 4, RatedAt: ago(1 * day)}},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.True(t, e.Rated)
				assert.Zero(t, e.Plays)
				assert.False(t, e.Marked)
				assert.False(t, e.Watched())
				assert.True(t, e.Touched())
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.want(t, one(t, signals.Input{Items: items(film), Plays: tt.plays, Standings: tt.stand}))
		})
	}
}

func TestBuildSeries(t *testing.T) {
	id := show.ID()
	held := map[string]map[int32]int32{id: {0: 4, 1: 3, 2: 2}}
	ep := func(season, episode int32, at time.Time) signals.Play {
		return signals.Play{ID: id, At: at, Season: season, Episode: episode}
	}
	marked := func(season, episode int32, at time.Time) signals.Play {
		p := ep(season, episode, at)
		p.Marked = true
		return p
	}
	tests := []struct {
		name  string
		plays []signals.Play
		stand []signals.Standing
		want  func(t *testing.T, e signals.Entry)
	}{
		{
			name: "a season through in two days and the next begun",
			plays: []signals.Play{
				ep(1, 1, ago(10*day)), ep(1, 2, ago(10*day-2*time.Hour)), ep(1, 3, ago(9*day-2*time.Hour)),
				ep(2, 1, ago(2*day)),
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(4), e.Plays)
				assert.Equal(t, int32(4), e.Episodes)
				assert.Equal(t, int32(5), e.Held, "specials are not held")
				assert.Equal(t, int32(1), e.Seasons)
				assert.Equal(t, int32(2), e.BusiestDays)
				assert.Equal(t, ago(10*day), e.FirstAt)
				assert.Equal(t, ago(2*day), e.LastAt)
				assert.False(t, e.Marked)
				assert.False(t, e.Watched())
			},
		},
		{
			name: "a rewatched episode is one episode and two plays",
			plays: []signals.Play{
				ep(1, 1, ago(300*day)), ep(1, 1, ago(5*day)),
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(2), e.Plays)
				assert.Equal(t, int32(1), e.Episodes)
				assert.Zero(t, e.Seasons)
			},
		},
		{
			name:  "specials count for nothing",
			plays: []signals.Play{ep(0, 1, ago(3*day)), ep(0, 2, ago(3*day)), ep(1, 1, ago(8*day))},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(1), e.Plays)
				assert.Equal(t, int32(1), e.Episodes)
				assert.Equal(t, ago(8*day), e.LastAt)
			},
		},
		{
			name: "marked through and never played here",
			plays: []signals.Play{
				marked(1, 1, ago(4*day)), marked(1, 2, ago(4*day)), marked(1, 3, ago(4*day)),
				marked(2, 1, ago(4*day)), marked(2, 2, ago(4*day)),
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Zero(t, e.Plays)
				assert.True(t, e.Marked)
				assert.Equal(t, int32(5), e.Episodes)
				assert.Equal(t, int32(2), e.Seasons)
				assert.Zero(t, e.BusiestDays, "a marked season took no days to play")
				assert.True(t, e.Watched())
			},
		},
		{
			name: "a season part marked and part played is through, and took no days",
			plays: []signals.Play{
				marked(1, 1, ago(40*day)), ep(1, 2, ago(6*day)), ep(1, 3, ago(5*day)),
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(2), e.Plays)
				assert.Equal(t, int32(3), e.Episodes)
				assert.Equal(t, int32(1), e.Seasons)
				assert.Zero(t, e.BusiestDays)
				assert.False(t, e.Marked)
			},
		},
		{
			name:  "an episode Plex counts with no row to show for it is seen",
			plays: []signals.Play{ep(1, 1, ago(12*day))},
			stand: []signals.Standing{
				{ID: id, OfEpisode: true, Season: 1, Episode: 1, Count: 1, LastAt: ago(12 * day)},
				{ID: id, OfEpisode: true, Season: 1, Episode: 2, Count: 1, LastAt: ago(11 * day)},
				{ID: id, OfEpisode: true, Season: 1, Episode: 3, Count: 0, Offset: 600_000, LastAt: ago(1 * day)},
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.Equal(t, int32(1), e.Plays)
				assert.Equal(t, int32(2), e.Episodes)
				assert.Equal(t, ago(11*day), e.LastAt)
				assert.Zero(t, e.Progress, "a series has no stopping point")
			},
		},
		{
			name:  "the series' rating, not an episode's",
			plays: []signals.Play{ep(1, 1, ago(12*day))},
			stand: []signals.Standing{
				{ID: id, Rated: true, Rating: 10, RatedAt: ago(2 * day)},
				{ID: id, OfEpisode: true, Season: 1, Episode: 1, Count: 1, Rated: true, Rating: 2, RatedAt: ago(1 * day)},
			},
			want: func(t *testing.T, e signals.Entry) {
				t.Helper()
				assert.True(t, e.Rated)
				assert.Equal(t, int32(10), e.Rating)
				assert.Equal(t, ago(2*day), e.RatedAt)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.want(t, one(t, signals.Input{Items: items(show), Plays: tt.plays, Standings: tt.stand, Held: held}))
		})
	}
}

// A new season is one that arrived after the person's latest play of a
// series they had watched every held episode of up to it.
func TestBuildSaysWhenANewSeasonArrived(t *testing.T) {
	id := show.ID()
	ep := func(season, episode int32, at time.Time) signals.Play {
		return signals.Play{ID: id, At: at, Season: season, Episode: episode}
	}
	through := []signals.Play{ep(1, 1, ago(90*day)), ep(1, 2, ago(89*day)), ep(1, 3, ago(88*day))}
	tests := []struct {
		name    string
		plays   []signals.Play
		held    map[int32]int32
		arrived map[int32]time.Time
		want    time.Time
	}{
		{
			name:  "the next season arrived after their last episode",
			plays: through,
			held:  map[int32]int32{0: 4, 1: 3, 2: 2},
			arrived: map[int32]time.Time{
				0: ago(2 * day), // a special arriving is no season
				1: ago(200 * day), 2: ago(5 * day),
			},
			want: ago(5 * day),
		},
		{
			name:    "the next season was there as they stopped",
			plays:   through,
			held:    map[int32]int32{1: 3, 2: 2},
			arrived: map[int32]time.Time{1: ago(200 * day), 2: ago(100 * day)},
		},
		{
			name:    "part way through the season they are on",
			plays:   through[:2],
			held:    map[int32]int32{1: 3, 2: 2},
			arrived: map[int32]time.Time{1: ago(200 * day), 2: ago(5 * day)},
		},
		{
			name:    "an earlier season skipped is not caught up",
			plays:   []signals.Play{ep(2, 1, ago(90*day)), ep(2, 2, ago(89*day))},
			held:    map[int32]int32{1: 3, 2: 2, 3: 4},
			arrived: map[int32]time.Time{3: ago(5 * day)},
		},
		{
			name:    "the season they are on has begun: Plex's own Continue Watching has it",
			plays:   append(slices.Clone(through), ep(2, 1, ago(3*day))),
			held:    map[int32]int32{1: 3, 2: 2},
			arrived: map[int32]time.Time{2: ago(5 * day)},
		},
		{
			name:  "nothing follows",
			plays: through,
			held:  map[int32]int32{0: 4, 1: 3},
		},
		{
			name:  "a season Plex gives no arrival for",
			plays: through,
			held:  map[int32]int32{1: 3, 2: 2},
		},
		{
			name:  "two seasons arrived: the first of them is what follows",
			plays: through,
			held:  map[int32]int32{1: 3, 2: 2, 3: 6},
			arrived: map[int32]time.Time{
				2: ago(20 * day), 3: ago(4 * day),
			},
			want: ago(20 * day),
		},
		{
			name:    "watched by marking counts as watching",
			plays:   []signals.Play{{ID: id, At: ago(90 * day), Season: 1, Episode: 1, Marked: true}, {ID: id, At: ago(90 * day), Season: 1, Episode: 2, Marked: true}, {ID: id, At: ago(90 * day), Season: 1, Episode: 3, Marked: true}},
			held:    map[int32]int32{1: 3, 2: 2},
			arrived: map[int32]time.Time{2: ago(5 * day)},
			want:    ago(5 * day),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := one(t, signals.Input{
				Items: items(show), Plays: tt.plays,
				Held: map[string]map[int32]int32{id: tt.held}, Arrived: map[string]map[int32]time.Time{id: tt.arrived},
			})
			assert.Equal(t, tt.want, e.NewSeasonAt)
		})
	}
}

// The arrival is the one event the person did not cause, told once.
func TestDiffTellsOfANewSeasonOnce(t *testing.T) {
	id := show.ID()
	in := signals.Input{
		Items: items(show),
		Plays: []signals.Play{
			{ID: id, At: ago(90 * day), Season: 1, Episode: 1}, {ID: id, At: ago(89 * day), Season: 1, Episode: 2},
		},
		Held: map[string]map[int32]int32{id: {1: 2}},
	}
	who := signals.Record{Account: 7}
	before := signals.Build(who, in, now)
	for _, e := range signals.Diff(signals.Record{}, before) {
		assert.NotEqual(t, signals.Arrived, e.What, "the first build tells of the watching alone")
	}

	in.Held[id][2] = 4
	in.Arrived = map[string]map[int32]time.Time{id: {2: ago(3 * day)}}
	after := signals.Build(who, in, now)
	assert.False(t, signals.Same(before, after), "the arrival is a change to write")
	assert.Equal(t, []signals.Event{{At: ago(3 * day), ID: id, What: signals.Arrived}}, signals.Diff(before, after))
	assert.Empty(t, signals.Diff(after, signals.Build(who, in, now.Add(time.Hour))), "and not again")

	// Plex says when the season arrived only later: that alone is a change.
	unknown := in
	unknown.Arrived = nil
	assert.False(t, signals.Same(signals.Build(who, unknown, now), after))

	// They start it: nothing more arrives, and the play is the news.
	in.Plays = append(in.Plays, signals.Play{ID: id, At: ago(time.Hour), Season: 2, Episode: 1})
	started := signals.Build(who, in, now)
	e, _ := started.Entry(id)
	assert.True(t, e.NewSeasonAt.IsZero())
	assert.Equal(t, []signals.Event{{At: ago(time.Hour), ID: id, What: signals.Played}}, signals.Diff(after, started))
}

func TestBuildKeepsWhoAndLeavesOutWhatTheLibraryLacks(t *testing.T) {
	who := signals.Record{Account: 7, Local: 1, Username: "owner", Owner: true, Managed: true}
	rec := signals.Build(who, signals.Input{
		Items: items(film),
		Plays: []signals.Play{
			{ID: film.ID(), At: ago(day)},
			{ID: "m999", At: ago(day)}, // no item: the library does not hold it
			{ID: "", At: ago(day)},
		},
		Standings: []signals.Standing{{ID: "s5", Rated: true, Rating: 8}},
	}, now)
	assert.Equal(t, int64(7), rec.Account)
	assert.Equal(t, int64(1), rec.Local)
	assert.Equal(t, "owner", rec.Username)
	assert.True(t, rec.Owner)
	assert.True(t, rec.Managed)
	assert.Equal(t, now, rec.BuiltAt)
	require.Len(t, rec.Entries, 1)
	assert.Equal(t, signals.Entry{
		ID: "m603", Kind: recommend.KindMovie, Name: "the-matrix-1999", TmdbID: 603, Title: "The Matrix", Year: 1999,
		FirstAt: ago(day), LastAt: ago(day), Plays: 1,
	}, rec.Entries[0])
}

func TestBuildOrdersByLastTouchAndCapsTheUnrated(t *testing.T) {
	in := signals.Input{Items: map[string]signals.Item{}}
	// MaxUnrated+20 films played a day apart, the first the most recent;
	// two of the oldest are rated, long after they were played.
	total := signals.MaxUnrated + 20
	for i := range total {
		it := signals.Item{Kind: recommend.KindMovie, Name: fmt.Sprintf("film-%d", i), TmdbID: int64(i + 1), Title: "Film"}
		in.Items[it.ID()] = it
		in.Plays = append(in.Plays, signals.Play{ID: it.ID(), At: ago(time.Duration(i+10) * day)})
	}
	oldest, older := recommend.TitleID(recommend.KindMovie, int64(total)), recommend.TitleID(recommend.KindMovie, int64(total-1))
	in.Standings = []signals.Standing{
		{ID: oldest, Count: 1, Rated: true, Rating: 8, RatedAt: ago(time.Hour)},
		{ID: older, Count: 1, Rated: true, Rating: 3, RatedAt: ago(5000 * day)},
	}
	rec := signals.Build(signals.Record{Account: 7}, in, now)

	require.Len(t, rec.Entries, signals.MaxUnrated+2, "every rated entry and the most recent of the rest")
	assert.Equal(t, oldest, rec.Entries[0].ID, "rated an hour ago: the most recently touched")
	assert.Equal(t, "m1", rec.Entries[1].ID)
	assert.Equal(t, older, rec.Entries[len(rec.Entries)-1].ID, "kept for its rating, however old")
	for i := 1; i < len(rec.Entries); i++ {
		a, b := rec.Entries[i-1], rec.Entries[i]
		touched := func(e signals.Entry) time.Time {
			if e.RatedAt.After(e.LastAt) {
				return e.RatedAt
			}
			return e.LastAt
		}
		assert.False(t, touched(a).Before(touched(b)), "entry %d is older than the one after it", i-1)
	}
	_, dropped := rec.Entry(recommend.TitleID(recommend.KindMovie, int64(total-2)))
	assert.False(t, dropped, "an old unrated entry falls to the cap")
}

func TestDiff(t *testing.T) {
	fid, sid := film.ID(), show.ID()
	base := signals.Record{Account: 7, BuiltAt: ago(time.Hour)}
	rec := func(entries ...signals.Entry) signals.Record {
		r := base
		r.BuiltAt = now
		r.Entries = entries
		return r
	}
	f := func(mut func(*signals.Entry)) signals.Entry {
		e := signals.Entry{ID: fid, Kind: recommend.KindMovie, TmdbID: 603}
		mut(&e)
		return e
	}
	s := func(mut func(*signals.Entry)) signals.Entry {
		e := signals.Entry{ID: sid, Kind: recommend.KindSeries, TmdbID: 1396, Held: 10}
		mut(&e)
		return e
	}
	tests := []struct {
		name          string
		before, after signals.Record
		want          []signals.Event
	}{
		{
			name:   "a film played through for the first time is finished",
			before: rec(),
			after:  rec(f(func(e *signals.Entry) { e.Plays, e.LastAt = 1, ago(day) })),
			want:   []signals.Event{{At: ago(day), ID: fid, What: signals.Finished}},
		},
		{
			name:   "played again",
			before: rec(f(func(e *signals.Entry) { e.Plays, e.LastAt = 1, ago(90*day) })),
			after:  rec(f(func(e *signals.Entry) { e.Plays, e.LastAt = 2, ago(day) })),
			want:   []signals.Event{{At: ago(day), ID: fid, What: signals.Played}},
		},
		{
			name:   "rated, after the play that is not new",
			before: rec(f(func(e *signals.Entry) { e.Plays, e.LastAt = 1, ago(9*day) })),
			after: rec(f(func(e *signals.Entry) {
				e.Plays, e.LastAt = 1, ago(9*day)
				e.Rated, e.Rating, e.RatedAt = true, 9, ago(time.Minute)
			})),
			want: []signals.Event{{At: ago(time.Minute), ID: fid, What: signals.Rated, Rating: 9}},
		},
		{
			name: "a changed rating is a rating",
			before: rec(f(func(e *signals.Entry) {
				e.Plays, e.Rated, e.Rating, e.RatedAt = 1, true, 9, ago(9*day)
			})),
			after: rec(f(func(e *signals.Entry) {
				e.Plays, e.Rated, e.Rating, e.RatedAt = 1, true, 4, ago(time.Minute)
			})),
			want: []signals.Event{{At: ago(time.Minute), ID: fid, What: signals.Rated, Rating: 4}},
		},
		{
			name: "a cleared rating, at the rebuild that found it",
			before: rec(f(func(e *signals.Entry) {
				e.Plays, e.Rated, e.Rating, e.RatedAt = 1, true, 9, ago(9*day)
			})),
			after: rec(f(func(e *signals.Entry) { e.Plays = 1 })),
			want:  []signals.Event{{At: now, ID: fid, What: signals.Unrated}},
		},
		{
			name:   "marked as watched",
			before: rec(),
			after:  rec(f(func(e *signals.Entry) { e.Marked, e.LastAt = true, ago(time.Hour) })),
			want:   []signals.Event{{At: ago(time.Hour), ID: fid, What: signals.Marked}},
		},
		{
			name:   "stopped, and stopped further on",
			before: rec(f(func(e *signals.Entry) { e.Progress, e.ProgressAt = 100, ago(2*day) })),
			after:  rec(f(func(e *signals.Entry) { e.Progress, e.ProgressAt = 400, ago(time.Hour) })),
			want:   []signals.Event{{At: ago(time.Hour), ID: fid, What: signals.Stopped}},
		},
		{
			name:   "a film begun",
			before: rec(),
			after:  rec(f(func(e *signals.Entry) { e.Progress, e.ProgressAt = 5, ago(time.Minute) })),
			want:   []signals.Event{{At: ago(time.Minute), ID: fid, What: signals.Stopped}},
		},
		{
			name:   "a film that is playing says nothing at each look",
			before: rec(f(func(e *signals.Entry) { e.Progress, e.ProgressAt = 100, ago(time.Minute) })),
			after:  rec(f(func(e *signals.Entry) { e.Progress, e.ProgressAt = 105, ago(30 * time.Second) })),
		},
		{
			name:   "an episode played",
			before: rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 2, 2, ago(2*day) })),
			after:  rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 3, 3, ago(time.Hour) })),
			want:   []signals.Event{{At: ago(time.Hour), ID: sid, What: signals.Played}},
		},
		{
			name:   "the episode that takes a series to four fifths finishes it",
			before: rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 7, 7, ago(2*day) })),
			after:  rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 8, 8, ago(time.Hour) })),
			want: []signals.Event{
				{At: ago(time.Hour), ID: sid, What: signals.Played},
				{At: ago(time.Hour), ID: sid, What: signals.Finished},
			},
		},
		{
			name:   "episodes marked",
			before: rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 2, 2, ago(2*day) })),
			after:  rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 2, 5, ago(time.Hour) })),
			want:   []signals.Event{{At: ago(time.Hour), ID: sid, What: signals.Marked}},
		},
		{
			name:   "more episodes held is nothing the person did",
			before: rec(s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 9, 9, ago(2*day) })),
			after: rec(s(func(e *signals.Entry) {
				e.Plays, e.Episodes, e.LastAt, e.Held = 9, 9, ago(2*day), 20
			})),
		},
		{
			name:   "a title unmarked in Plex is cleared",
			before: rec(f(func(e *signals.Entry) { e.Marked, e.LastAt = true, ago(9*day) })),
			after:  rec(),
			want:   []signals.Event{{At: now, ID: fid, What: signals.Cleared}},
		},
		{
			name: "oldest first",
			before: rec(
				f(func(e *signals.Entry) { e.Plays, e.LastAt = 1, ago(90*day) }),
			),
			after: rec(
				f(func(e *signals.Entry) { e.Plays, e.LastAt = 2, ago(time.Hour) }),
				s(func(e *signals.Entry) { e.Plays, e.Episodes, e.LastAt = 1, 1, ago(3*time.Hour) }),
			),
			want: []signals.Event{
				{At: ago(3 * time.Hour), ID: sid, What: signals.Played},
				{At: ago(time.Hour), ID: fid, What: signals.Played},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, signals.Diff(tt.before, tt.after))
		})
	}
}

// TestDiffOfBuilds runs the two through the real producer: what a person
// did between two rebuilds is what Diff says.
func TestDiffOfBuilds(t *testing.T) {
	who := signals.Record{Account: 7}
	held := map[string]map[int32]int32{show.ID(): {1: 2}}
	before := signals.Build(who, signals.Input{
		Items: items(film, show), Held: held,
		Plays: []signals.Play{{ID: show.ID(), At: ago(3 * day), Season: 1, Episode: 1}},
		Standings: []signals.Standing{
			{ID: film.ID(), Offset: 600_000, Length: 6_000_000, LastAt: ago(4 * day)},
		},
	}, ago(time.Hour))
	after := signals.Build(who, signals.Input{
		Items: items(film, show), Held: held,
		Plays: []signals.Play{
			{ID: show.ID(), At: ago(3 * day), Season: 1, Episode: 1},
			{ID: show.ID(), At: ago(30 * time.Minute), Season: 1, Episode: 2},
			{ID: film.ID(), At: ago(20 * time.Minute)},
		},
		Standings: []signals.Standing{
			{ID: film.ID(), Count: 1, LastAt: ago(20 * time.Minute), Rated: true, Rating: 8, RatedAt: ago(10 * time.Minute)},
		},
	}, now)

	assert.False(t, signals.Same(before, after))
	assert.Equal(t, []signals.Event{
		{At: ago(30 * time.Minute), ID: show.ID(), What: signals.Played},
		{At: ago(30 * time.Minute), ID: show.ID(), What: signals.Finished},
		{At: ago(20 * time.Minute), ID: film.ID(), What: signals.Finished},
		{At: ago(10 * time.Minute), ID: film.ID(), What: signals.Rated, Rating: 8},
	}, signals.Diff(before, after))

	again := signals.Build(who, signals.Input{
		Items: items(film, show), Held: held,
		Plays: []signals.Play{
			{ID: film.ID(), At: ago(20 * time.Minute)},
			{ID: show.ID(), At: ago(30 * time.Minute), Season: 1, Episode: 2},
			{ID: show.ID(), At: ago(3 * day), Season: 1, Episode: 1},
		},
		Standings: []signals.Standing{
			{ID: film.ID(), Count: 1, LastAt: ago(20 * time.Minute), Rated: true, Rating: 8, RatedAt: ago(10 * time.Minute)},
		},
	}, now.Add(time.Hour))
	assert.True(t, signals.Same(after, again), "the same activity in another order, built later, is the same record")
	assert.Empty(t, signals.Diff(after, again))
}

func TestDiffDoesNotClearWhatFellToTheCap(t *testing.T) {
	in := signals.Input{Items: map[string]signals.Item{}}
	for i := range signals.MaxUnrated {
		it := signals.Item{Kind: recommend.KindMovie, Name: fmt.Sprintf("film-%d", i), TmdbID: int64(i + 1), Title: "Film"}
		in.Items[it.ID()] = it
		in.Plays = append(in.Plays, signals.Play{ID: it.ID(), At: ago(time.Duration(i+10) * day)})
	}
	before := signals.Build(signals.Record{Account: 7}, in, ago(time.Hour))
	require.Len(t, before.Entries, signals.MaxUnrated)

	fresh := signals.Item{Kind: recommend.KindMovie, Name: "fresh", TmdbID: 90000, Title: "Fresh"}
	in.Items[fresh.ID()] = fresh
	in.Plays = append(in.Plays, signals.Play{ID: fresh.ID(), At: ago(time.Minute)})
	after := signals.Build(signals.Record{Account: 7}, in, now)
	require.Len(t, after.Entries, signals.MaxUnrated)

	assert.Equal(t, []signals.Event{{At: ago(time.Minute), ID: fresh.ID(), What: signals.Finished}},
		signals.Diff(before, after), "the oldest entry left for the cap, not because the person cleared it")
}

func TestAccessPlays(t *testing.T) {
	var everything *signals.Access
	assert.True(t, everything.Plays(recommend.KindMovie, "Movies", "R"))

	a := &signals.Access{
		Sections:       []string{"Movies", "TV Shows"},
		AllowRatings:   map[string][]string{"movie": {"G", "PG", "PG-13"}},
		ExcludeRatings: map[string][]string{"show": {"TV-MA"}},
	}
	tests := []struct {
		kind          recommend.Kind
		section, cert string
		want          bool
	}{
		{recommend.KindMovie, "Movies", "PG", true},
		{recommend.KindMovie, "Movies", "pg-13", true},
		{recommend.KindMovie, "Movies", "R", false},
		{recommend.KindMovie, "Movies", "", false},
		{recommend.KindMovie, "Anime Movies", "PG", false},
		{recommend.KindSeries, "TV Shows", "TV-14", true},
		{recommend.KindSeries, "TV Shows", "TV-MA", false},
		{recommend.KindSeries, "TV Shows", "", true},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, a.Plays(tt.kind, tt.section, tt.cert), "%s %s %q", tt.kind, tt.section, tt.cert)
	}
}

// wantedFilms is n films nobody played, all on a watchlist, the first the
// most recently wanted.
func wantedFilms(n int, in *signals.Input) {
	if in.Wanted == nil {
		in.Wanted = map[string]time.Time{}
	}
	for i := range n {
		it := signals.Item{Kind: recommend.KindMovie, Name: fmt.Sprintf("want-%d", i), TmdbID: int64(100000 + i), Title: "Wanted"}
		in.Items[it.ID()] = it
		in.Wanted[it.ID()] = ago(time.Duration(i+1) * time.Hour)
	}
}

func TestBuildWanted(t *testing.T) {
	in := signals.Input{
		Items:  items(film, show),
		Plays:  []signals.Play{{ID: film.ID(), At: ago(day)}},
		Wanted: map[string]time.Time{film.ID(): ago(2 * day), show.ID(): ago(time.Hour)},
	}
	rec := signals.Build(signals.Record{Account: 7}, in, now)
	require.Len(t, rec.Entries, 2)

	played, only := rec.Entries[0], rec.Entries[1]
	assert.Equal(t, film.ID(), played.ID, "a touched title comes first")
	assert.True(t, played.Wanted, "a title they played and want is wanted")
	assert.Equal(t, ago(2*day), played.WantedAt)
	assert.Equal(t, int32(1), played.Plays)

	assert.Equal(t, show.ID(), only.ID)
	assert.True(t, only.Wanted)
	assert.False(t, only.Touched(), "a wanted-only title is not touched")
	assert.True(t, only.Evidence())
	assert.Equal(t, "Breaking Bad", only.Title)
	assert.Equal(t, int64(81189), only.TvdbID)

	// A title no Item names has no entry: the library does not hold it.
	in.Wanted["movie:999"] = ago(time.Hour)
	assert.Len(t, signals.Build(signals.Record{Account: 7}, in, now).Entries, 2)
}

func TestBuildWantedCapNeverEvictsTouched(t *testing.T) {
	in := signals.Input{Items: map[string]signals.Item{}}
	for i := range signals.MaxUnrated {
		it := signals.Item{Kind: recommend.KindMovie, Name: fmt.Sprintf("film-%d", i), TmdbID: int64(i + 1), Title: "Film"}
		in.Items[it.ID()] = it
		in.Plays = append(in.Plays, signals.Play{ID: it.ID(), At: ago(time.Duration(i+10) * day)})
	}
	wantedFilms(signals.MaxWanted+30, &in)

	rec := signals.Build(signals.Record{Account: 7}, in, now)
	touched, wanted := 0, 0
	for _, e := range rec.Entries {
		if e.Touched() {
			touched++
		} else if e.Wanted {
			wanted++
		}
	}
	assert.Equal(t, signals.MaxUnrated, touched, "wanted-only titles evict no touched one")
	assert.Equal(t, signals.MaxWanted, wanted)
	last := rec.Entries[len(rec.Entries)-1]
	assert.Equal(t, ago(time.Duration(signals.MaxWanted)*time.Hour), last.WantedAt,
		"the most recently wanted are kept, the 30 oldest dropped")
	assert.False(t, last.Touched(), "wanted-only entries follow the touched ones")
}

func TestDiffWantedOnce(t *testing.T) {
	in := signals.Input{Items: items(film, show), Plays: []signals.Play{{ID: film.ID(), At: ago(day)}}}
	before := signals.Build(signals.Record{Account: 7}, in, ago(time.Hour))

	in.Wanted = map[string]time.Time{film.ID(): ago(30 * time.Minute), show.ID(): ago(20 * time.Minute)}
	after := signals.Build(signals.Record{Account: 7}, in, now)
	assert.ElementsMatch(t, []signals.Event{
		{At: ago(30 * time.Minute), ID: film.ID(), What: signals.Wanted},
		{At: ago(20 * time.Minute), ID: show.ID(), What: signals.Wanted},
	}, signals.Diff(before, after))
	assert.False(t, signals.Same(before, after))

	again := signals.Build(signals.Record{Account: 7}, in, now.Add(time.Hour))
	assert.Empty(t, signals.Diff(after, again), "and not again")
	assert.True(t, signals.Same(after, again))

	// A title leaving the list clears its flag and says nothing.
	delete(in.Wanted, show.ID())
	gone := signals.Build(signals.Record{Account: 7}, in, now.Add(2*time.Hour))
	assert.Empty(t, signals.Diff(again, gone))
	assert.False(t, signals.Same(again, gone))
	_, ok := gone.Entry(show.ID())
	assert.False(t, ok)
}

func TestSameComparesProfile(t *testing.T) {
	a := signals.Record{Account: 7, Profile: &recommend.PersonProfile{Likes: []string{"Westerns"}}}
	same := signals.Record{Account: 7, Profile: &recommend.PersonProfile{Likes: []string{"Westerns"}}}
	other := signals.Record{Account: 7, Profile: &recommend.PersonProfile{Likes: []string{"Westerns"}, Avoids: []string{"Horror"}}}
	none := signals.Record{Account: 7}
	empty := signals.Record{Account: 7, Profile: &recommend.PersonProfile{}}

	assert.True(t, signals.Same(a, same))
	assert.False(t, signals.Same(a, other))
	assert.False(t, signals.Same(a, none))
	assert.True(t, signals.Same(none, empty), "no profile and an empty one say the same")
	assert.Empty(t, signals.Diff(a, other), "a profile edit has no events")
}
