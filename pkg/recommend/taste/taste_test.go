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

package taste_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

func ago(d time.Duration) time.Time { return now.Add(-d) }

var (
	film = signals.Item{Kind: recommend.KindMovie, Name: "heat-1995", TmdbID: 949, Title: "Heat", Year: 1995}
	show = signals.Item{Kind: recommend.KindSeries, Name: "severance", TmdbID: 95396, TvdbID: 371980, Title: "Severance", Year: 2022}
)

// entry builds the person's only entry through the real producer.
func entry(t *testing.T, it signals.Item, in signals.Input) signals.Entry {
	t.Helper()
	in.Items = map[string]signals.Item{it.ID(): it}
	rec := signals.Build(signals.Record{Account: 1}, in, now)
	require.Len(t, rec.Entries, 1)
	return rec.Entries[0]
}

func plays(id string, n int, at time.Time) []signals.Play {
	var out []signals.Play
	for i := range n {
		out = append(out, signals.Play{ID: id, At: at.Add(time.Duration(i) * day)})
	}
	return out
}

// eps is one play of each episode 1..n of each season in order, a day apart
// from start, or all on one day when apart is 0.
func eps(id string, seasons, perSeason int32, start time.Time, apart time.Duration, marked bool) []signals.Play {
	var out []signals.Play
	at := start
	for s := int32(1); s <= seasons; s++ {
		for e := int32(1); e <= perSeason; e++ {
			out = append(out, signals.Play{ID: id, At: at, Season: s, Episode: e, Marked: marked})
			at = at.Add(apart)
		}
	}
	return out
}

func held(id string, seasons, perSeason int32) map[string]map[int32]int32 {
	m := map[int32]int32{}
	for s := int32(1); s <= seasons; s++ {
		m[s] = perSeason
	}
	return map[string]map[int32]int32{id: m}
}

func near(t *testing.T, want, got float64) {
	t.Helper()
	assert.InDelta(t, want, got, 1e-9)
}

// TestWeighTable is §4.2's table, one row each, from entries the real
// producer builds.
func TestWeighTable(t *testing.T) {
	fid, sid := film.ID(), show.ID()
	tests := []struct {
		name        string
		it          signals.Item
		in          signals.Input
		weight      float64
		conf        float64
		dropped     bool
		provisional bool
	}{
		{name: "film, 3 plays", it: film, in: signals.Input{Plays: plays(fid, 3, ago(40*day))}, weight: 9.0, conf: 0.8},
		{name: "film, 2 plays", it: film, in: signals.Input{Plays: plays(fid, 2, ago(40*day))}, weight: 8.2, conf: 0.8},
		{name: "film, finished once", it: film, in: signals.Input{Plays: plays(fid, 1, ago(40*day))}, weight: 7.0, conf: 0.4},
		{
			name: "film, stopped at 40% and not resumed in 14 days",
			it:   film,
			in: signals.Input{Standings: []signals.Standing{
				{ID: fid, Offset: 400, Length: 1000, LastAt: ago(20 * day)},
			}},
			// Left part way says little: trusted less than a film finished.
			weight: 4.6, conf: 0.2, dropped: true,
		},
		{
			name: "film, stopped at 40% yesterday: not yet a drop",
			it:   film,
			in: signals.Input{Standings: []signals.Standing{
				{ID: fid, Offset: 400, Length: 1000, LastAt: ago(1 * day)},
			}},
		},
		{
			name: "film, stopped before 10%: sampled",
			it:   film,
			in: signals.Input{Standings: []signals.Standing{
				{ID: fid, Offset: 50, Length: 1000, LastAt: ago(30 * day)},
			}},
		},
		{
			// Watched somewhere and thought worth marking: for it, a little.
			name:   "film, marked as watched, never played",
			it:     film,
			in:     signals.Input{Plays: []signals.Play{{ID: fid, At: ago(30 * day), Marked: true}}},
			weight: 6.8, conf: 0.25,
		},
		{
			// Every held episode of 3 seasons, each season over more than a week.
			name:   "series, 3 seasons through",
			it:     show,
			in:     signals.Input{Plays: eps(sid, 3, 4, ago(200*day), 3*day, false), Held: held(sid, 3, 4)},
			weight: 8.8, conf: 0.7,
		},
		{
			// 12 episodes a day apart: each season (4 episodes) takes 4 days, so 8.8 + 0.6.
			name:   "series, 3 seasons, a season inside 7 days",
			it:     show,
			in:     signals.Input{Plays: eps(sid, 3, 4, ago(200*day), day, false), Held: held(sid, 3, 4)},
			weight: 9.4, conf: 0.7,
		},
		{
			// 8 of 10 episodes is 80%: 8.0. One season held, only 8 seen: no season is whole.
			name:   "series, 80% of what is held",
			it:     show,
			in:     signals.Input{Plays: eps(sid, 1, 8, ago(100*day), 2*day, false), Held: map[string]map[int32]int32{sid: {1: 10}}},
			weight: 8.0, conf: 0.7,
		},
		{
			name: "series, played in the last 30 days, unfinished",
			it:   show,
			in: signals.Input{
				Plays: eps(sid, 1, 2, ago(4*day), day, false),
				Held:  map[string]map[int32]int32{sid: {1: 10}},
			},
			weight: 7.2, conf: 0.3, provisional: true,
		},
		{
			name: "series, 2 episodes then none for 40 days with more held",
			it:   show,
			in: signals.Input{
				Plays: eps(sid, 1, 2, ago(45*day), day, false),
				Held:  map[string]map[int32]int32{sid: {1: 10}},
			},
			weight: 4.4, conf: 0.25, dropped: true,
		},
		{
			// A series marked through is not weighed as watched through (8.8
			// at 0.7): it is for it a little, as a marked film is.
			name:   "series, every episode marked as watched",
			it:     show,
			in:     signals.Input{Plays: eps(sid, 3, 4, ago(200*day), 0, true), Held: held(sid, 3, 4)},
			weight: 6.8, conf: 0.25,
		},
		{
			// Two of ten marked: they saw some of it somewhere, which says nothing.
			name: "series, a few episodes marked as watched",
			it:   show,
			in:   signals.Input{Plays: eps(sid, 1, 2, ago(200*day), 0, true), Held: map[string]map[int32]int32{sid: {1: 10}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := entry(t, tt.it, tt.in)
			ev := taste.Weigh(e, taste.NewScale(nil), now)
			assert.InDelta(t, tt.conf, ev.Confidence, 1e-9)
			if tt.conf > 0 {
				assert.InDelta(t, tt.weight, ev.Weight, 1e-9)
			}
			assert.Equal(t, tt.dropped, ev.Dropped)
			assert.Equal(t, tt.provisional, ev.Provisional)
			assert.Equal(t, tt.conf > 0, ev.Has())
		})
	}
}

// TestRatingOverridesPlays: a film watched twice and rated 2 stars is a
// dislike, and a rating is never lifted.
func TestRatingOverridesPlays(t *testing.T) {
	fid := film.ID()
	in := signals.Input{
		Plays:     plays(fid, 2, ago(10*day)),
		Standings: []signals.Standing{{ID: fid, Rated: true, Rating: 4, RatedAt: ago(9 * day), Count: 2, LastAt: ago(9 * day)}},
	}
	e := entry(t, film, in)
	ev := taste.Weigh(e, taste.NewScale(nil), now)
	// Default scale: a rating is its own weight; watched again adds 0.4.
	near(t, 4.4, ev.Weight)
	near(t, 1.0, ev.Confidence)
	assert.True(t, ev.Rated)
	lifted := taste.Lift(ev, 1)
	assert.Equal(t, ev, lifted, "a rating is not lifted")

	w := taste.Settle(e, ev, 0, taste.NewScale(nil), now)
	assert.Equal(t, recommend.RoleDislike, w.Role)
	assert.Equal(t, recommend.ClassDisliked, w.Class) // pull (4.4-6) x ~1 = -1.6
}

// TestScale is §4.3.
func TestScale(t *testing.T) {
	t.Run("no ratings: a rating is its own weight", func(t *testing.T) {
		sc := taste.NewScale(nil)
		near(t, 6, sc.Centre)
		near(t, 2, sc.Spread)
		near(t, 10, sc.Weight(10))
		near(t, 8, sc.Weight(8))
	})
	t.Run("ten ratings of 9", func(t *testing.T) {
		r := make([]int32, 10)
		for i := range r {
			r[i] = 9
		}
		sc := taste.NewScale(r)
		// centre = (90 + 5x6) / 15 = 8; sd 0, so spread = (0 + 5x2)/15 = 0.667, held at 1.
		near(t, 8, sc.Centre)
		near(t, 1, sc.Spread)
		// weight = 6 + 2 x (rating - 8) / 1
		near(t, 4, sc.Weight(7))
		near(t, 8, sc.Weight(9))
		near(t, 10, sc.Weight(10))
		assert.Equal(t, 10, sc.Count)
	})
	t.Run("spread shrinks towards 2", func(t *testing.T) {
		// 4 and 10: mean 7, sd 3. centre = (14+30)/7; spread = (2x3 + 5x2)/7 = 16/7.
		sc := taste.NewScale([]int32{4, 10})
		near(t, 44.0/7, sc.Centre)
		near(t, 16.0/7, sc.Spread)
	})
}

// TestTwoClocks is §4.4: age lowers confidence and leaves weight alone.
func TestTwoClocks(t *testing.T) {
	near(t, 0.5, taste.Lasting(1, 2*365*day, taste.LastingFloor))
	near(t, 0.4, taste.Lasting(1, 8*365*day, 0.4)) // 0.0625 -> held at the floor
	near(t, 0.7, taste.Lasting(1, 8*365*day, 0.7))
	near(t, 0.5, taste.Mood(1, 45*day))
	near(t, 0.25, taste.Mood(1, 90*day))

	fid := film.ID()
	// Rated 10 two years ago: the floor for a rating well above the centre is 0.7.
	e := entry(t, film, signals.Input{
		Plays:     plays(fid, 1, ago(2*365*day)),
		Standings: []signals.Standing{{ID: fid, Rated: true, Rating: 10, RatedAt: ago(2 * 365 * day), Count: 1, LastAt: ago(2 * 365 * day)}},
	})
	ev := taste.Weigh(e, taste.NewScale(nil), now)
	w := taste.Settle(e, ev, 0, taste.NewScale(nil), now)
	near(t, 10, w.Weight)                          // age leaves the weight alone
	near(t, 0.7, w.Lasting)                        // 0.5 after two years, held at 0.7
	assert.Less(t, w.Mood, 1e-4)                   // fades to nothing
	assert.Equal(t, recommend.ClassLoved, w.Class) // pull 4 x 0.7 = 2.8 >= 2.4

	// The same age, a plain finish: floor 0.4, and 0.4 conf x 0.5 = 0.2.
	e2 := entry(t, film, signals.Input{Plays: plays(fid, 1, ago(2*365*day))})
	ev2 := taste.Weigh(e2, taste.NewScale(nil), now)
	w2 := taste.Settle(e2, ev2, 0, taste.NewScale(nil), now)
	near(t, 7, w2.Weight)
	assert.InDelta(t, 0.2, w2.Lasting, 1e-3)
	assert.Equal(t, recommend.ClassSeen, w2.Class) // pull 0.2 is within 0.4 of nothing
}

// TestClassesAndRoles: §4.5 and §5.1 for rated and unrated titles.
func TestClassesAndRoles(t *testing.T) {
	fid := film.ID()
	rated := func(r int32) signals.Input {
		return signals.Input{
			Plays:     plays(fid, 1, now),
			Standings: []signals.Standing{{ID: fid, Rated: true, Rating: r, RatedAt: now, Count: 1, LastAt: now}},
		}
	}
	tests := []struct {
		name  string
		in    signals.Input
		class recommend.Class
		role  recommend.Role
		share float64
	}{
		// pull = (weight - 6) x 1: 4.0 loved, 2.0 liked, 1.0 watched.
		{"5 stars", rated(10), recommend.ClassLoved, recommend.RoleSeed, 1.0},
		{"4 stars", rated(8), recommend.ClassLiked, recommend.RoleSeed, 0.5},
		{"3.5 stars", rated(7), recommend.ClassWatched, recommend.RoleEdge, 0.2},
		{"3 stars", rated(6), recommend.ClassSeen, recommend.RoleEdge, 0.2},
		{"2.5 stars", rated(5), recommend.ClassSeen, recommend.RoleNone, 0},
		{"2 stars", rated(4), recommend.ClassDisliked, recommend.RoleDislike, 0},
		{"1 star", rated(2), recommend.ClassDisliked, recommend.RoleDislike, 0},
		// 7.0 at 0.4: pull 0.4 is watched; finished once is an edge.
		{"finished once", signals.Input{Plays: plays(fid, 1, now)}, recommend.ClassWatched, recommend.RoleEdge, 0.2},
		// 8.2 at 0.8: pull 1.76 liked, a seed at weight 8+ and confidence 0.6+.
		{"watched twice", signals.Input{Plays: plays(fid, 2, now)}, recommend.ClassLiked, recommend.RoleSeed, 1.76 / 4},
		// 6.8 at 0.25: pull 0.2 is under watched; marked is an edge, as finished once is.
		{"marked as watched", signals.Input{Plays: []signals.Play{{ID: fid, At: now, Marked: true}}}, recommend.ClassSeen, recommend.RoleEdge, 0.2},
		// 4.6 at 0.2: pull -0.28; a title they left is a drop whatever it counts for.
		{
			"stopped part way",
			signals.Input{Standings: []signals.Standing{{ID: fid, Offset: 400, Length: 1000, LastAt: ago(20 * day)}}},
			recommend.ClassDropped, recommend.RoleDislike, 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := entry(t, film, tt.in)
			sc := taste.NewScale(nil)
			w := taste.Settle(e, taste.Weigh(e, sc, now), 0, sc, now)
			assert.Equal(t, tt.class, w.Class)
			assert.Equal(t, tt.role, w.Role)
			assert.InDelta(t, tt.share, taste.Share(w), 1e-9)
		})
	}
}

// TestTrendLift is §4.2: a film finished once weighs 7.0 at 0.4, and with
// three others like it finished (trend about 0.92) about 8.1 at 0.76, a seed.
func TestTrendLift(t *testing.T) {
	fid := film.ID()
	e := entry(t, film, signals.Input{Plays: plays(fid, 1, ago(1*day))})
	sc := taste.NewScale(nil)
	ev := taste.Weigh(e, sc, now)

	trend := taste.TrendOf(1.375) // three others at about 0.46 each, over 1.5
	near(t, 1.375/1.5, trend)
	got := taste.Lift(ev, trend)
	assert.InDelta(t, 8.1, got.Weight, 0.01)        // 7.0 + 1.2 x 0.9167
	assert.InDelta(t, 0.767, got.Confidence, 0.001) // 0.4 + 0.4 x 0.9167
	w := taste.Settle(e, got, trend, sc, now)
	assert.Equal(t, recommend.RoleSeed, w.Role)

	near(t, 1, taste.TrendOf(9))
	assert.InDelta(t, 0.0, taste.TrendOf(-1), 1e-9)

	// A weaker trend leaves it an edge: weight 7.6 at conf 0.6 is below 8.
	weak := taste.Lift(ev, 0.5)
	near(t, 7.6, weak.Weight)
	assert.Equal(t, recommend.RoleEdge, taste.Settle(e, weak, 0.5, sc, now).Role)

	// A drop is pushed down by the others like it, and trusted more.
	drop := taste.Weigh(entry(t, film, signals.Input{Standings: []signals.Standing{
		{ID: fid, Offset: 400, Length: 1000, LastAt: ago(20 * day)},
	}}), sc, now)
	dl := taste.Lift(drop, 1)
	near(t, 3.4, dl.Weight)
	near(t, 0.6, dl.Confidence)

	// A film marked as watched among three they liked is lifted as a film
	// finished is, to the seed's bar and no further (8.0 at 0.65); short of
	// a full trend it stays an edge.
	marked := entry(t, film, signals.Input{Plays: []signals.Play{{ID: fid, At: ago(day), Marked: true}}})
	ml := taste.Lift(taste.Weigh(marked, sc, now), 1)
	near(t, 8.0, ml.Weight)
	near(t, 0.65, ml.Confidence)
	assert.Equal(t, recommend.RoleEdge, taste.Settle(marked, taste.Lift(taste.Weigh(marked, sc, now), 0.9), 0.9, sc, now).Role)

	// No evidence, nothing to lift.
	none := taste.Weigh(entry(t, film, signals.Input{Standings: []signals.Standing{
		{ID: fid, Offset: 50, Length: 1000, LastAt: ago(30 * day)},
	}}), sc, now)
	assert.False(t, none.Has())
	assert.Equal(t, none, taste.Lift(none, 1))
}

func TestStrength(t *testing.T) {
	fid := film.ID()
	sc := taste.NewScale(nil)
	settle := func(in signals.Input) recommend.Weighted {
		e := entry(t, film, in)
		return taste.Settle(e, taste.Weigh(e, sc, now), 0, sc, now)
	}
	// Rated 2: pull -4, strength min(1, 4/2) = 1.
	r2 := settle(signals.Input{
		Plays:     plays(fid, 1, ago(day)),
		Standings: []signals.Standing{{ID: fid, Rated: true, Rating: 2, RatedAt: ago(day), Count: 1, LastAt: ago(day)}},
	})
	near(t, 1, taste.Strength(r2))
	// A drop counts half: pull -0.7, strength max(0.5, 0.35) x 0.5.
	drop := settle(signals.Input{Standings: []signals.Standing{{ID: fid, Offset: 400, Length: 1000, LastAt: ago(20 * day)}}})
	near(t, 0.25, taste.Strength(drop))
	// A seed pushes nothing down.
	seed := settle(signals.Input{Plays: plays(fid, 3, ago(day))})
	near(t, 0, taste.Strength(seed))
}

func TestHabits(t *testing.T) {
	sc := taste.NewScale(nil)
	docs := map[string]recommend.Title{}
	var ws []recommend.Weighted
	add := func(tmdb int64, kind recommend.Kind, genres []string, year int32, cert string, runtime int32, at time.Time) {
		id := recommend.TitleID(kind, tmdb)
		docs[id] = recommend.Title{ID: id, Kind: kind, Genres: genres, Year: year, Language: "en", Certification: cert, Runtime: runtime}
		it := signals.Item{Kind: kind, TmdbID: tmdb, Title: id}
		e := entry(t, it, signals.Input{
			Plays:     plays(id, 1, at),
			Standings: []signals.Standing{{ID: id, Rated: true, Rating: 10, RatedAt: at, Count: 1, LastAt: at}},
		})
		ws = append(ws, taste.Settle(e, taste.Weigh(e, sc, now), 0, sc, now))
	}
	// 2026-12-12 is a Saturday, 2026-12-14 a Monday.
	sat := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	mon := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	add(1, recommend.KindMovie, []string{"Drama", "Crime"}, 1995, "R", 170, sat)
	add(2, recommend.KindMovie, []string{"Drama"}, 1999, "R", 130, mon)
	add(3, recommend.KindMovie, []string{"Drama"}, 2003, "R", 90, mon.Add(day))
	add(4, recommend.KindSeries, []string{"Comedy"}, 2012, "TV-MA", 30, mon)

	h := taste.WorkHabits(ws, sc, func(id string) (recommend.Title, bool) { d, ok := docs[id]; return d, ok },
		map[string]time.Time{"m1": ago(10 * day), "m2": ago(10 * day)})
	// Every title is rated 10 and weighs pull 4: total 16. Drama is in 3 of them.
	require.NotEmpty(t, h.Genres)
	assert.Equal(t, "Drama", h.Genres[0].Name)
	assert.InDelta(t, 0.75, h.Genres[0].Share, 1e-3)
	assert.InDelta(t, 0.75, h.MovieShare, 1e-3)
	assert.Equal(t, "R", h.TopCertification) // three finished R titles (TV-MA has one)
	assert.Equal(t, 170, h.WeekendMinutes)
	assert.Equal(t, 130, h.WeeknightMinutes) // median of 130, 90 is the upper one
	assert.Equal(t, 2, h.ShelfPicked)
	assert.Equal(t, 2, h.ShelfWatched) // both were played after being picked
	assert.Equal(t, "1990s", h.Decades[0].Name)
	assert.False(t, math.IsNaN(h.Centre))
}

// TestASeasonWatchedInADayIsSaidSo: the basis is read by the owner on the
// why page and by the model; one day is "a day", not "1 days".
func TestASeasonWatchedInADayIsSaidSo(t *testing.T) {
	const sid = "s1396"
	show := signals.Item{Kind: recommend.KindSeries, TmdbID: 1396, Title: "A show"}
	for apart, want := range map[time.Duration]string{
		time.Hour: ", a season in a day",
		day:       ", a season in 4 days",
	} {
		e := entry(t, show, signals.Input{Plays: eps(sid, 1, 4, ago(200*day), apart, false), Held: held(sid, 1, 4)})
		ev := taste.Weigh(e, taste.NewScale(nil), now)
		assert.True(t, strings.HasSuffix(ev.Basis, want), "episodes %s apart: %q", apart, ev.Basis)
	}
}
