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

package wants_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// western is a film the server lacks that nothing they watched resembles.
func western(mod func(*recommend.Title)) recommend.Title { return off("western", 42, mod) }

func TestWhatTheCrowdFoundIsWanted(t *testing.T) {
	loved := record(nil, ratings)
	found := func(value float64, evidence int, listed bool) *wants.Crowd {
		return &wants.Crowd{
			ID: "m42", TmdbID: 42, Value: value, Evidence: evidence, Listed: listed,
			Because: []string{"m2", "m1", "m3", "m11"},
		}
	}
	rated := func(r float64) func(*recommend.Title) { return func(t *recommend.Title) { t.Rating = r } }
	avoiding := record(nil, ratings)
	avoiding.Profile = &recommend.PersonProfile{Avoids: []string{"western-genre"}}
	restricted := record(&signals.Access{ExcludeRatings: map[string][]string{"movie": {"PG-13"}}}, ratings)

	for name, tt := range map[string]struct {
		rec   signals.Record
		title recommend.Title
		crowd *wants.Crowd
		// score is the want's, 0 for none.
		score float64
	}{
		// Community 7 (3,000,000 votes) + 2 x 1 x 10/13.
		"the best lead with much evidence": {loved, western(nil), found(1, 10, false), 8.53},
		// 7.5 + 2 x 0.5 x 2/5: the least evidence that counts.
		"two positives":                       {loved, western(rated(7.5)), found(0.5, 2, false), 7.89},
		"one positive is a coincidence":       {loved, western(rated(9)), found(1, 1, false), 0},
		"under the quality gate":              {loved, western(rated(5.99)), found(1, 1000, false), 0},
		"at the quality gate, under the bar":  {loved, western(rated(6.01)), found(0.1, 2, false), 0},
		"the crowd's when the taste has none": {loved, western(rated(9)), found(0.1, 2, false), 9.08},
		"a value of 0 is no crowd want":       {loved, western(rated(9)), found(0, 10, false), 0},
		"unrated reads as average and fails":  {loved, western(rated(0)), found(1, 1000, false), 0},
		"ten votes are no rating":             {loved, western(func(t *recommend.Title) { t.Rating, t.Votes = 9.5, 10 }), found(1, 1000, false), 0},
		"one vote short":                      {loved, western(func(t *recommend.Title) { t.Rating, t.Votes = 9.5, wants.MinVotes-1 }), found(1, 1000, false), 0},
		// (100 x 9.5 + 300 x 6.5) / 400 = 7.25, + 2 x 10/13.
		"the fewest votes":                    {loved, western(func(t *recommend.Title) { t.Rating, t.Votes = 9.5, wants.MinVotes }), found(1, 10, false), 8.78},
		"a film a dislike rules out":          {loved, off("horror", 42, rated(9.5)), found(1, 10, false), 0},
		"an avoid":                            {avoiding, western(nil), found(1, 10, false), 0},
		"a share that does not let them play": {restricted, western(nil), found(1, 10, false), 0},
		// Only the crowd put it forward, so the taste alone may not want it.
		"gated, and the taste would have it": {loved, off("space", 42, nil), found(1, 1, false), 0},
	} {
		t.Run(name, func(t *testing.T) {
			titles := append(world(), tt.title)
			crowd := map[string]wants.Crowd{tt.crowd.ID: *tt.crowd}
			got := wants.WorkCrowd(profile.Build(tt.rec, titles, nil, now), tt.rec, titles, crowd, nil, now)
			if tt.score == 0 {
				assert.Empty(t, got.Wants)
				return
			}
			require.Len(t, got.Wants, 1)
			w := got.Wants[0]
			assert.InDelta(t, tt.score, w.Score, 0.011)
			assert.Equal(t, wants.SourceCrowd, w.Source)
			assert.Equal(t, []string{"m2", "m1", "m3"}, w.Nearest, "what carries it, as the crowd orders them")
		})
	}
}

// Like what they loved, a film's own score is over the crowd's for the least
// of its leads, and is the want's.
func TestTheTastesScoreWinsWhenItIsLarger(t *testing.T) {
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil))
	taste := profile.Build(rec, titles, nil, now)
	own := wants.Work(taste, rec, titles, nil, now)
	require.Len(t, own.Wants, 1)
	require.Greater(t, own.Wants[0].Score, 8.0, "the crowd's would be its rating, 7")
	got := wants.WorkCrowd(taste, rec, titles, map[string]wants.Crowd{
		"m42": {ID: "m42", Value: 0.01, Evidence: 2},
	}, nil, now)
	require.Len(t, got.Wants, 1)
	assert.InDelta(t, own.Wants[0].Score, got.Wants[0].Score, 1e-9)
	assert.InDelta(t, own.Wants[0].Confidence, got.Wants[0].Confidence, 1e-9)
	assert.Equal(t, wants.SourceCrowd, got.Wants[0].Source)
}

// A film the crowd and the provider's lists both put forward, which the
// crowd's gates do not pass, is the lists' as it was.
func TestAListedFilmTheCrowdMayNotWantIsTheListsStill(t *testing.T) {
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil))
	taste := profile.Build(rec, titles, nil, now)
	got := wants.WorkCrowd(taste, rec, titles, map[string]wants.Crowd{
		"m42": {ID: "m42", Value: 1, Evidence: 1, Listed: true},
	}, nil, now)
	require.Len(t, got.Wants, 1)
	assert.Equal(t, wants.SourceLists, got.Wants[0].Source)
	assert.Equal(t, wants.Work(taste, rec, titles, nil, now), got)
}

// A series is wanted as it was, whatever the crowd found beside it, and a
// source alone makes a record another.
func TestASeriesIsWantedAsBefore(t *testing.T) {
	rec := record(nil, ratings)
	series := off("space", 42, func(t *recommend.Title) {
		t.ID, t.Kind = recommend.TitleID(recommend.KindSeries, 42), recommend.KindSeries
	})
	titles := append(world(), series, western(nil))
	taste := profile.Build(rec, titles, nil, now)
	before := wants.Work(taste, rec, titles, nil, now)
	after := wants.WorkCrowd(taste, rec, titles, map[string]wants.Crowd{
		"m42": {ID: "m42", Value: 1, Evidence: 10},
	}, nil, now)
	require.Equal(t, []string{"s42"}, ids(before))
	require.ElementsMatch(t, []string{"s42", "m42"}, ids(after))
	for _, w := range after.Wants {
		if w.ID == "s42" {
			assert.Equal(t, before.Wants[0], w)
		}
	}
	moved := before
	moved.Wants = []wants.Want{before.Wants[0]}
	moved.Wants[0].Source = wants.SourceCrowd
	assert.False(t, wants.Same(before, moved))
}

func TestPlaces(t *testing.T) {
	crowd := func(n int, held ...int) []wants.Crowd {
		var out []wants.Crowd
		for i := range n {
			out = append(out, wants.Crowd{
				ID: recommend.TitleID(recommend.KindMovie, int64(1000+i)), TmdbID: int64(1000 + i),
				Held: slices.Contains(held, i),
			})
		}
		return out
	}
	lists := func(kind recommend.Kind, first, n int) []wants.Lead {
		var out []wants.Lead
		for i := range n {
			id := int64(first + i)
			out = append(out, wants.Lead{ID: recommend.TitleID(kind, id), Kind: kind, TmdbID: id})
		}
		return out
	}
	films, series := lists(recommend.KindMovie, 2000, 100), lists(recommend.KindSeries, 1, 100)
	mixed := append(lists(recommend.KindSeries, 1, 10), films...)
	for name, tt := range map[string]struct {
		crowd []wants.Crowd
		lists []wants.Lead
		// The lookups of each: the crowd's, the lists' films and series.
		byCrowd, films, series int
	}{
		"no crowd: the lists' first 40, as before":   {nil, mixed, 0, 30, 10},
		"films alone, half each":                     {crowd(100), films, 20, 20, 0},
		"series alone, as before":                    {crowd(100), series, 0, 0, 40},
		"both: the films have what the series leave": {crowd(100), mixed, 15, 15, 10},
		"an odd number left":                         {crowd(100), append(lists(recommend.KindSeries, 1, 11), films...), 14, 15, 11},
		"few of the lists: the crowd takes the rest": {crowd(100), films[:5], 35, 5, 0},
		"few of the crowd: the lists take the rest":  {crowd(3), films, 3, 37, 0},
		"no lists": {crowd(100), nil, 40, 0, 0},
		// Twelve of the top 20 are held: nothing below the 20th moves up, and
		// their places are not the lists' either.
		"held films keep their places": {crowd(100, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 25), films, 8, 20, 0},
		// A film both put forward takes one place, the crowd's.
		"both put forward": {crowd(10), lists(recommend.KindMovie, 1000, 40), 10, 30, 0},
	} {
		t.Run(name, func(t *testing.T) {
			got, chosen := wants.Places(tt.crowd, tt.lists)
			assert.LessOrEqual(t, len(got), wants.MaxLeads)
			seen := map[string]bool{}
			var byCrowd, films, series int
			var order []string
			for _, l := range got {
				assert.False(t, seen[l.ID], "%s twice", l.ID)
				seen[l.ID] = true
				switch _, c := chosen[l.ID]; {
				case c:
					byCrowd++
				case l.Kind == recommend.KindSeries:
					series++
					order = append(order, l.ID)
				default:
					films++
				}
			}
			assert.Equal(t, []int{tt.byCrowd, tt.films, tt.series}, []int{byCrowd, films, series})
			assert.Len(t, chosen, tt.byCrowd)
			// The series are today's, in today's order.
			var today []string
			for _, l := range tt.lists[:min(len(tt.lists), wants.MaxLeads)] {
				if l.Kind == recommend.KindSeries {
					today = append(today, l.ID)
				}
			}
			assert.Equal(t, fmt.Sprint(today), fmt.Sprint(order))
		})
	}
	_, chosen := wants.Places(crowd(1), []wants.Lead{{ID: "m1000", Kind: recommend.KindMovie, TmdbID: 1000}})
	assert.True(t, chosen["m1000"].Listed)
}

func TestRankMergesTheLibraries(t *testing.T) {
	c := func(id string, value float64, evidence int) wants.Crowd {
		return wants.Crowd{ID: id, Value: value, Evidence: evidence}
	}
	for name, tt := range map[string]struct {
		libraries [][]wants.Crowd
		want      []wants.Crowd
	}{
		"none": {nil, nil},
		"both libraries' films, the best first": {
			[][]wants.Crowd{{c("m1", 0.9, 2)}, {c("m2", 1, 2), c("m3", 0.5, 2)}},
			[]wants.Crowd{c("m2", 1, 2), c("m1", 0.9, 2), c("m3", 0.5, 2)},
		},
		"the larger value": {
			[][]wants.Crowd{{c("m1", 0.4, 9)}, {c("m1", 0.6, 2)}},
			[]wants.Crowd{c("m1", 0.6, 2)},
		},
		"a tie keeps the larger evidence": {
			[][]wants.Crowd{{c("m1", 1, 2)}, {c("m1", 1, 7)}},
			[]wants.Crowd{c("m1", 1, 7)},
		},
		"whichever library is first": {
			[][]wants.Crowd{{c("m1", 1, 7)}, {c("m1", 1, 2)}},
			[]wants.Crowd{c("m1", 1, 7)},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.ElementsMatch(t, tt.want, wants.Rank(tt.libraries...))
			if len(tt.want) > 0 {
				assert.Equal(t, tt.want[0].ID, wants.Rank(tt.libraries...)[0].ID)
			}
		})
	}
}

// manyFilms are n films nothing watched resembles, rated 9 to 8 by number,
// each a crowd lead of much evidence.
func manyFilms(first, n int) ([]recommend.Title, map[string]wants.Crowd) {
	var titles []recommend.Title
	crowd := map[string]wants.Crowd{}
	for i := range n {
		id := int64(first + i)
		title := off("western", id, func(t *recommend.Title) { t.Rating = 9 - float64(i)/float64(n) })
		titles = append(titles, title)
		crowd[title.ID] = wants.Crowd{ID: title.ID, TmdbID: id, Value: 1, Evidence: 10}
	}
	return titles, crowd
}

func TestTheCrowdAddsFiveNewWantsAWeek(t *testing.T) {
	rec := record(nil, ratings)
	work := func(extra []recommend.Title, crowd map[string]wants.Crowd, prev *wants.Record, at time.Duration) wants.Record {
		titles := append(world(), extra...)
		return wants.WorkCrowd(profile.Build(rec, titles, nil, now), rec, titles, crowd, prev, now.Add(at))
	}
	titles, crowd := manyFilms(100, 8)
	first := work(titles, crowd, nil, 0)
	assert.Equal(t, []string{"m100", "m101", "m102", "m103", "m104"}, ids(first), "the best five")
	require.Len(t, first.CrowdNew, wants.MaxNewCrowd)

	// The five standing stay and are not new again; no more join them.
	same := work(titles, crowd, &first, day)
	assert.Equal(t, ids(first), ids(same))
	assert.True(t, wants.Same(first, same))

	// A week on, those still standing are not new: three more join them.
	later := work(titles, crowd, &first, wants.NewCrowdWindow)
	assert.Len(t, later.Wants, 8)
	assert.Len(t, later.CrowdNew, 3)

	// They are downloaded and gone: the count stays, through a new version and
	// a record read back.
	b, err := json.Marshal(first)
	require.NoError(t, err)
	var read wants.Record
	require.NoError(t, json.Unmarshal(b, &read))
	read.TasteVersion = 1
	gone := work(titles[5:], crowd, &read, wants.NewCrowdWindow-time.Minute)
	assert.Empty(t, gone.Wants)
	assert.Len(t, gone.CrowdNew, 5)
	assert.False(t, wants.Same(first, gone))

	after := work(titles[5:], crowd, &gone, wants.NewCrowdWindow)
	assert.Equal(t, []string{"m105", "m106", "m107"}, ids(after), "a week on")
	assert.Len(t, after.CrowdNew, 3)

	// One that comes back inside the week was counted already.
	back := work(titles[:1], crowd, &gone, 2*day)
	assert.Equal(t, []string{"m100"}, ids(back))
	assert.Len(t, back.CrowdNew, 5)

	forgot := first
	forgot.CrowdNew = nil
	assert.False(t, wants.Same(first, forgot), "the count alone is written")
}

// Past the count, a film the lists put forward too is wanted as they would.
func TestPastTheCountTheListsStillWant(t *testing.T) {
	rec := record(nil, ratings)
	many, crowd := manyFilms(100, 5)
	space := off("space", 42, func(t *recommend.Title) { t.Rating = 3.0 })
	liked := off("space", 43, nil)
	crowd[liked.ID] = wants.Crowd{ID: liked.ID, Value: 0.01, Evidence: 2, Listed: true}
	titles := append(append(world(), many...), space, liked)
	for i := range titles {
		if titles[i].ID == liked.ID {
			titles[i].Rating = 6.6
		}
	}
	taste := profile.Build(rec, titles, nil, now)
	own := wants.Work(taste, rec, titles, nil, now)
	require.Contains(t, ids(own), "m43")
	got := wants.WorkCrowd(taste, rec, titles, crowd, nil, now)
	by := map[string]string{}
	for _, w := range got.Wants {
		by[w.ID] = w.Source
	}
	require.Len(t, got.CrowdNew, 5)
	assert.Equal(t, wants.SourceLists, by["m43"], "the sixth by score")
}

func TestKeepCrowd(t *testing.T) {
	rec := record(nil, ratings)
	avoiding := record(nil, ratings)
	avoiding.Profile = &recommend.PersonProfile{Avoids: []string{"western-genre"}}
	restricted := record(&signals.Access{ExcludeRatings: map[string][]string{"movie": {"PG-13"}}}, ratings)
	stood := func(id string) wants.Want { return wants.Want{ID: id, Score: 8, Source: wants.SourceCrowd, At: now} }
	for name, tt := range map[string]struct {
		rec     signals.Record
		want    wants.Want
		extra   recommend.Title
		catalog map[string]bool
		kept    bool
	}{
		"stands":                  {rec, stood("m42"), western(nil), nil, true},
		"stands with no document": {rec, stood("m42"), recommend.Title{}, nil, true},
		"touched":                 {rec, stood("m1"), recommend.Title{}, nil, false},
		"ruled out":               {rec, stood("m42"), off("horror", 42, nil), nil, false},
		"in the catalog":          {rec, stood("m42"), western(nil), map[string]bool{"m42": true}, false},
		"avoided":                 {avoiding, stood("m42"), western(nil), nil, false},
		"their share":             {restricted, stood("m42"), western(nil), nil, false},
		"a list's":                {rec, wants.Want{ID: "m42", Source: wants.SourceLists}, western(nil), nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			titles := append(world(), tt.extra)
			got := wants.KeepCrowd(wants.Record{Wants: []wants.Want{{ID: "m3", Score: 8.5, Source: wants.SourceLists}}},
				&wants.Record{Wants: []wants.Want{tt.want}}, profile.Build(tt.rec, titles, nil, now), tt.rec, tt.catalog)
			if !tt.kept {
				assert.Equal(t, []string{"m3"}, ids(got))
				return
			}
			assert.Equal(t, []string{"m3", tt.want.ID}, ids(got))
			assert.Equal(t, tt.want, got.Wants[1], "as it was")
		})
	}
	// An entry of their record is a touch, whether or not the taste weighs it.
	entry := rec
	entry.Entries = append(slices.Clone(rec.Entries), signals.Entry{ID: "m42"})
	assert.Empty(t, wants.KeepCrowd(wants.Record{}, &wants.Record{Wants: []wants.Want{stood("m42")}},
		profile.Build(rec, world(), nil, now), entry, nil).Wants)
	// As it was, over what the lists would make of it now.
	taste := profile.Build(rec, world(), nil, now)
	got := wants.KeepCrowd(wants.Record{Wants: []wants.Want{{ID: "m42", Score: 9.9, Source: wants.SourceLists}}},
		&wants.Record{Wants: []wants.Want{stood("m42")}}, taste, rec, nil)
	assert.Equal(t, []wants.Want{stood("m42")}, got.Wants)
}

func TestStandingWantsTakeTheCrowdsPlaces(t *testing.T) {
	var places []wants.Lead
	for i := range 10 {
		places = append(places, wants.Lead{ID: fmt.Sprint("s", i), Kind: recommend.KindSeries})
	}
	for i := range 30 {
		places = append(places, wants.Lead{ID: fmt.Sprint("m", i), Kind: recommend.KindMovie})
	}
	var standing []wants.Want
	for i := range 20 {
		standing = append(standing, wants.Want{ID: fmt.Sprint("m", 100+i), Kind: recommend.KindMovie, Source: wants.SourceCrowd})
	}
	standing = append(standing, wants.Want{ID: "m200", Source: wants.SourceLists})
	got := wants.Standing(places, standing, map[string]bool{"m100": true})
	require.Len(t, got, wants.MaxLeads)
	var series, films, stood int
	for _, l := range got {
		switch {
		case l.Kind == recommend.KindSeries:
			series++
		case len(l.ID) == 4:
			stood++
		default:
			films++
		}
		assert.NotContains(t, []string{"m100", "m200"}, l.ID)
	}
	assert.Equal(t, []int{10, 15, 15}, []int{series, stood, films})
	assert.Equal(t, "m101", got[0].ID, "first, so that the budget reaches them")
	assert.Equal(t, places, wants.Standing(places, nil, nil))
}

// A film that stood as a list want and that the crowd now lifts is a new
// download of the crowd's, so it takes one of the week's places or stays as it
// was.
func TestAStandingListWantTakesACrowdPlaceLikeAnyNewFilm(t *testing.T) {
	rec := record(nil, ratings)
	space := off("space", 42, func(t *recommend.Title) { t.Rating = 3.0 })
	liked := off("space", 43, func(t *recommend.Title) { t.Rating = 6.6 })
	for name, tc := range map[string]struct {
		better int
		listed bool
		source string
		count  int
	}{
		"places left":                       {0, true, wants.SourceCrowd, 1},
		"the week full":                     {5, true, wants.SourceLists, 5},
		"the week full, not among listings": {5, false, wants.SourceLists, 5},
	} {
		t.Run(name, func(t *testing.T) {
			many, crowd := manyFilms(100, tc.better)
			titles := append(append(world(), many...), space, liked)
			taste := profile.Build(rec, titles, nil, now)
			before := wants.Work(taste, rec, titles, nil, now)
			require.Contains(t, ids(before), "m43")
			crowd[liked.ID] = wants.Crowd{ID: liked.ID, Value: 1, Evidence: 10, Listed: tc.listed}

			got := wants.WorkCrowd(taste, rec, titles, crowd, &before, now)
			require.Contains(t, ids(got), "m43", "what stood on its own merits stands")
			for _, w := range got.Wants {
				if w.ID == "m43" {
					assert.Equal(t, tc.source, w.Source)
				}
			}
			assert.Len(t, got.CrowdNew, tc.count)
		})
	}
}
