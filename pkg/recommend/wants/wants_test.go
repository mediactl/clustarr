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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

var now = time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

// film is a catalog document of a cluster: titles of one cluster share every
// feature, titles of two share almost nothing.
func film(cluster string, n int64) recommend.Title {
	return recommend.Title{
		ID: recommend.TitleID(recommend.KindMovie, n), Kind: recommend.KindMovie, TmdbID: n, ImdbID: fmt.Sprintf("tt%07d", n),
		Title: fmt.Sprintf("%s %d", cluster, n), Year: 2000, Language: "en", Runtime: 100,
		Genres: []string{cluster + "-genre"}, Keywords: []string{cluster + "-a", cluster + "-b", cluster + "-c"},
		Directors: []string{cluster + "-director"}, Franchise: cluster + "-collection",
		Certification: "PG-13", Rating: 7, Votes: 3_000_000,
		OnServer: true, Section: "Movies", AddedAt: now.Add(-400 * day),
	}
}

// off is a title of a cluster the server lacks.
func off(cluster string, n int64, mod func(*recommend.Title)) recommend.Title {
	t := film(cluster, n)
	t.OnServer, t.Section, t.AddedAt = false, "", time.Time{}
	if mod != nil {
		mod(&t)
	}
	return t
}

// world is a library of space (m1..m6), romance (m11..m13) and horror
// (m21..m23) films and the titles it lacks.
func world() []recommend.Title {
	var ts []recommend.Title
	for n := int64(1); n <= 6; n++ {
		ts = append(ts, film("space", n))
	}
	for n := int64(11); n <= 13; n++ {
		ts = append(ts, film("romance", n))
	}
	for n := int64(21); n <= 23; n++ {
		ts = append(ts, film("horror", n))
	}
	return ts
}

var ratings = map[int64]int32{1: 10, 2: 9, 3: 8, 11: 10, 21: 2}

// record is built through the real producer: each rated film played once.
func record(access *signals.Access, ratings map[int64]int32) signals.Record {
	in := signals.Input{Items: map[string]signals.Item{}}
	for n, r := range ratings {
		it := signals.Item{Kind: recommend.KindMovie, TmdbID: n, Title: fmt.Sprint("t", n)}
		id := it.ID()
		in.Items[id] = it
		in.Plays = append(in.Plays, signals.Play{ID: id, At: now})
		in.Standings = append(in.Standings, signals.Standing{ID: id, Rated: true, Rating: r, RatedAt: now, Count: 1, LastAt: now})
	}
	return signals.Build(signals.Record{Account: 9, Username: "Ann", Access: access}, in, now)
}

func work(t *testing.T, rec signals.Record, titles []recommend.Title, prev *wants.Record) wants.Record {
	t.Helper()
	return wants.Work(profile.Build(rec, titles, nil, now), rec, titles, prev, now)
}

func ids(r wants.Record) []string {
	out := []string{}
	for _, w := range r.Wants {
		out = append(out, w.ID)
	}
	return out
}

func TestWhatIsWanted(t *testing.T) {
	loved := record(nil, ratings)
	tests := map[string]struct {
		rec    signals.Record
		extra  []recommend.Title
		wanted []string
	}{
		"a title the server lacks, like what they loved": {
			rec: loved, extra: []recommend.Title{off("space", 42, nil)}, wanted: []string{"m42"},
		},
		"a title the server has is not wanted": {
			rec: loved, extra: []recommend.Title{func() recommend.Title { t := off("space", 42, nil); t.OnServer = true; return t }()},
		},
		"a title they watched is not wanted": {
			rec: loved, extra: []recommend.Title{off("space", 1, nil)},
		},
		"a title ruled out by a rated dislike is not wanted": {
			rec: loved, extra: []recommend.Title{off("horror", 42, func(t *recommend.Title) { t.Rating = 9.5 })},
		},
		"a title under the floor is not wanted": {
			rec: loved, extra: []recommend.Title{off("space", 42, func(t *recommend.Title) { t.Rating = 3 })},
		},
		"a title nothing they watched resembles is not wanted, however well rated": {
			rec: loved, extra: []recommend.Title{off("western", 42, func(t *recommend.Title) { t.Rating = 9.9 })},
		},
		"a title their share does not let them play is not wanted": {
			rec:   record(&signals.Access{ExcludeRatings: map[string][]string{"movie": {"R"}}}, ratings),
			extra: []recommend.Title{off("space", 42, func(t *recommend.Title) { t.Certification = "R" })},
		},
		"a title their share lets them play is wanted though it is in no section": {
			rec:    record(&signals.Access{Sections: []string{"Movies"}, AllowRatings: map[string][]string{"movie": {"PG-13"}}}, ratings),
			extra:  []recommend.Title{off("space", 42, nil)},
			wanted: []string{"m42"},
		},
		"a series is wanted as a film is": {
			rec: loved, extra: []recommend.Title{off("space", 42, func(t *recommend.Title) {
				t.ID, t.Kind = recommend.TitleID(recommend.KindSeries, 42), recommend.KindSeries
			})},
			wanted: []string{"s42"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := work(t, tt.rec, append(world(), tt.extra...), nil)
			assert.Equal(t, 9, int(got.Account))
			assert.Equal(t, "Ann", got.Username)
			assert.Equal(t, wants.Version, got.TasteVersion)
			assert.Equal(t, now, got.UpdatedAt)
			wanted := tt.wanted
			if wanted == nil {
				wanted = []string{}
			}
			assert.Equal(t, wanted, ids(got))
		})
	}
}

// scoredAs is a taste whose score of some titles is set by hand: the edges
// of the bars are numbers no fixture lands on.
type scoredAs struct {
	recommend.Taste
	s map[string]recommend.Scored
}

func (t scoredAs) Score(id string) recommend.Scored {
	if s, ok := t.s[id]; ok {
		return s
	}
	return t.Taste.Score(id)
}

// TestAScoreJustUnderABarIsUnderIt: the record keeps a score to 0.01, and a
// title at 7.996 must not read 8.0 to a list whose bar is 8.0, nor one at
// 6.996 pass the floor, nor a confidence of 0.196 pass 0.2.
func TestAScoreJustUnderABarIsUnderIt(t *testing.T) {
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil), off("space", 43, nil), off("space", 44, nil), off("space", 45, nil))
	taste := scoredAs{Taste: profile.Build(rec, titles, nil, now), s: map[string]recommend.Scored{
		"m42": {Steadied: 7.996, Confidence: 0.5},
		"m43": {Steadied: 6.996, Confidence: 0.5},
		"m44": {Steadied: 9, Confidence: 0.196},
		"m45": {Steadied: wants.DefaultMinScore, Confidence: wants.MinConfidence},
	}}
	got := wants.Work(taste, rec, titles, nil, now)
	by := map[string]wants.Want{}
	for _, w := range got.Wants {
		by[w.ID] = w
	}
	require.Contains(t, by, "m42")
	assert.InDelta(t, 7.99, by["m42"].Score, 1e-9, "cut, not rounded up")
	assert.Less(t, by["m42"].Score, wants.DefaultMinScore)
	assert.NotContains(t, by, "m43", "under the floor")
	assert.NotContains(t, by, "m44", "under the confidence the record asks")
	require.Contains(t, by, "m45", "a title at the bar is at it")
	assert.InDelta(t, wants.DefaultMinScore, by["m45"].Score, 1e-9)
	assert.InDelta(t, wants.MinConfidence, by["m45"].Confidence, 1e-9)
}

func TestAWantsFields(t *testing.T) {
	titles := append(world(), off("space", 42, func(t *recommend.Title) { t.TvdbID = 77 }))
	got := work(t, record(nil, ratings), titles, nil)
	require.Len(t, got.Wants, 1)
	w := got.Wants[0]
	assert.Equal(t, "m42", w.ID)
	assert.Equal(t, recommend.KindMovie, w.Kind)
	assert.EqualValues(t, 42, w.TmdbID)
	assert.EqualValues(t, 77, w.TvdbID)
	assert.Equal(t, "tt0000042", w.ImdbID)
	assert.Equal(t, "space 42", w.Title)
	assert.EqualValues(t, 2000, w.Year)
	assert.GreaterOrEqual(t, w.Score, wants.DefaultMinScore, "loved space films put it past the owner's bar")
	assert.GreaterOrEqual(t, w.Confidence, wants.MinConfidence)
	assert.InDelta(t, w.Score, float64(int(w.Score*100+0.5))/100, 1e-9, "to 0.01")
	assert.Equal(t, []string{"m1", "m2", "m3"}, w.Nearest, "the space films they watched, the most alike first")
	assert.Equal(t, now, w.At)
}

func TestWantsAreOrderedAndCut(t *testing.T) {
	titles := world()
	for n := int64(100); n < 100+wants.Max+10; n++ {
		// Titles of 200 alike on every feature are common ground and alike to
		// nothing: each shares one keyword with what they watched and no more.
		titles = append(titles, off("space", n, func(t *recommend.Title) {
			t.Rating = 7 + float64(n%30)/10
			t.Keywords, t.Directors, t.Franchise = []string{"space-a", fmt.Sprint("k", n)}, []string{fmt.Sprint("d", n)}, fmt.Sprint("f", n)
		}))
	}
	got := work(t, record(nil, ratings), titles, nil)
	require.Len(t, got.Wants, wants.Max)
	for i := 1; i < len(got.Wants); i++ {
		a, b := got.Wants[i-1], got.Wants[i]
		assert.True(t, a.Score > b.Score || (a.Score == b.Score && a.ID < b.ID), "%s then %s", a.ID, b.ID)
	}
}

func TestAWantKeepsItsAtAcrossARewrite(t *testing.T) {
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil))
	first := work(t, rec, titles, nil)
	later := wants.Work(profile.Build(rec, append(titles, off("space", 43, nil)), nil, now), rec, append(titles, off("space", 43, nil)), &first, now.Add(3*day))
	require.Len(t, later.Wants, 2)
	for _, w := range later.Wants {
		switch w.ID {
		case "m42":
			assert.Equal(t, now, w.At, "first wanted")
		case "m43":
			assert.Equal(t, now.Add(3*day), w.At, "new")
		}
	}
}

func TestSame(t *testing.T) {
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil))
	a := work(t, rec, titles, nil)
	b := wants.Work(profile.Build(rec, titles, nil, now), rec, titles, &a, now.Add(day))
	assert.True(t, wants.Same(a, b), "only UpdatedAt moved")
	b.Wants[0].Score += 0.01
	assert.False(t, wants.Same(a, b))
	b = wants.Work(profile.Build(rec, titles, nil, now), rec, titles, &a, now)
	b.TasteVersion++
	assert.False(t, wants.Same(a, b))
	b = a
	b.Wants = nil
	assert.False(t, wants.Same(a, b))
}

func TestStoreWritesOnlyWhatChanged(t *testing.T) {
	bus := membus.New(nil)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := wants.Store{KV: bus.KV(events.BucketRecommendWants)}
	rec := record(nil, ratings)
	titles := append(world(), off("space", 42, nil))
	next := func(at time.Time) func(*wants.Record) wants.Record {
		return func(prev *wants.Record) wants.Record {
			return wants.Work(profile.Build(rec, titles, nil, now), rec, titles, prev, at)
		}
	}

	_, ok, err := s.Read(t.Context(), 9)
	require.NoError(t, err)
	assert.False(t, ok)

	r, wrote, err := s.Replace(t.Context(), 9, next(now))
	require.NoError(t, err)
	assert.True(t, wrote)
	assert.Equal(t, []string{"m42"}, ids(r))
	_, wrote, err = s.Replace(t.Context(), 9, next(now.Add(day)))
	require.NoError(t, err)
	assert.False(t, wrote, "unchanged")
	got, ok, err := s.Read(t.Context(), 9)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, now, got.UpdatedAt, "not rewritten")

	titles = append(titles, off("space", 43, nil))
	_, wrote, err = s.Replace(t.Context(), 9, next(now.Add(2*day)))
	require.NoError(t, err)
	assert.True(t, wrote)
	all, err := s.All(t.Context())
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, []string{"m42", "m43"}, ids(all[0]))
}

// TestLeadsAreTheTitlesBesideWhatTheyAreForThatTheCatalogLacks: the films a
// person rated 10, 9 and 8 list titles beside them; the ones no catalog row
// holds are leads, the most voted for first. What a disliked film lists is
// no lead, nor is a title the catalog holds, on the server or not.
func TestLeadsAreTheTitlesBesideWhatTheyAreForThatTheCatalogLacks(t *testing.T) {
	titles := world()
	titles = append(titles, off("space", 7, nil))
	for i := range titles {
		switch titles[i].TmdbID {
		case 1: // rated 10
			titles[i].Similar = []string{"m900", "m901", "m4", "m7", "s950"}
		case 2: // rated 9
			titles[i].Similar = []string{"m901", "m902"}
		case 21: // rated 2
			titles[i].Similar = []string{"m903"}
		case 4: // not watched
			titles[i].Similar = []string{"m904"}
		}
	}
	rec := record(nil, ratings)
	p := profile.Build(rec, titles, nil, now)

	got := wants.Leads(p, 0)
	var order []string
	votes := map[string]float64{}
	for _, l := range got {
		order = append(order, l.ID)
		votes[l.ID] = l.Vote
	}
	assert.Equal(t, "m901", order[0], "listed beside two films they love: %v", order)
	assert.ElementsMatch(t, []string{"m900", "m901", "m902", "s950"}, order,
		"not m4 or m7, which the catalog holds; not m903, beside a dislike; not m904, beside a film they did not watch")
	assert.Greater(t, votes["m901"], votes["m900"])
	assert.Greater(t, votes["m900"], votes["m902"], "the film rated 10 pulls more than the one rated 9")
	for _, l := range got {
		if l.ID == "s950" {
			assert.Equal(t, recommend.KindSeries, l.Kind)
			assert.Equal(t, int64(950), l.TmdbID)
		}
	}

	require.Len(t, wants.Leads(p, 2), 2)
	assert.Equal(t, "m901", wants.Leads(p, 2)[0].ID)

	// A lead looked up and scored is wanted as a catalog title is.
	lead := off("space", 901, func(t *recommend.Title) { t.Rating = 9 })
	titles = append(titles, lead)
	w := work(t, rec, titles, nil)
	assert.Contains(t, ids(w), "m901")
}
