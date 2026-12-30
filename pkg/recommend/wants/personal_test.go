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
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
	"github.com/mediactl/clustarr/pkg/recommend/window"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// personRecord is the signals of a person who did watches and has the wanted
// titles on a watchlist, built by signals.Build as the feed builds them.
func personRecord(titles []recommend.Title, pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) signals.Record {
	byID := map[string]recommend.Title{}
	for _, t := range titles {
		byID[t.ID] = t
	}
	item := func(id string) signals.Item {
		t := byID[id]
		return signals.Item{Kind: t.Kind, Name: t.Name, TmdbID: t.TmdbID, TvdbID: t.TvdbID, Title: t.Title, Year: t.Year}
	}
	ago := func(days float64) time.Time {
		return recommendtest.Now.Add(-time.Duration(days * float64(recommendtest.Day)))
	}
	in := signals.Input{Items: map[string]signals.Item{}, Wanted: map[string]time.Time{}}
	for _, w := range watches {
		in.Items[w.ID] = item(w.ID)
		in.Plays = append(in.Plays, signals.Play{ID: w.ID, At: ago(w.DaysAgo)})
		st := signals.Standing{ID: w.ID, Count: 1, LastAt: ago(w.DaysAgo)}
		if w.Rating > 0 {
			st.Rated, st.Rating, st.RatedAt = true, w.Rating, ago(w.DaysAgo)
		}
		in.Standings = append(in.Standings, st)
	}
	for _, id := range wanted {
		in.Items[id] = item(id)
		in.Wanted[id] = ago(3)
	}
	rec := signals.Build(signals.Record{Account: recommendtest.Account, Username: "owner"}, in, recommendtest.Now)
	rec.Profile = pr
	return rec
}

// absent is a crime film the server lacks, rated well, alike to the crime
// films of the fixture.
func absent(n int64, keywords ...string) recommend.Title {
	t := recommendtest.Catalog()[12]
	t.TmdbID = 900 + n
	t.ID = recommend.TitleID(recommend.KindMovie, t.TmdbID)
	t.Title, t.Name = "absent crime", "absent-crime"
	t.OnServer, t.Section, t.AddedAt = false, "", time.Time{}
	t.Rating, t.Votes, t.Franchise, t.Similar = 8.8, 40000, "", nil
	t.Keywords = append(slices.Clone(t.Keywords), keywords...)
	return t
}

func personWork(titles []recommend.Title, pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) wants.Record {
	rec := personRecord(titles, pr, wanted, watches...)
	p := profile.Build(rec, titles, nil, recommendtest.Now)
	return wants.Work(p, rec, titles, nil, recommendtest.Now)
}

func wantIDs(r wants.Record) []string {
	var out []string
	for _, w := range r.Wants {
		out = append(out, w.ID)
	}
	return out
}

// TestAnAvoidLeavesATitleOffTheWantsList: an absent crime film a crime
// lover would be glad of is wanted until one of its keywords is avoided.
func TestAnAvoidLeavesATitleOffTheWantsList(t *testing.T) {
	scary, tame := absent(1, "Horror"), absent(2)
	titles := append(recommendtest.Catalog(), scary, tame)
	watches := recommendtest.Loved()
	require.Contains(t, wantIDs(personWork(titles, nil, nil, watches...)), scary.ID, "the control: with no avoid it is wanted")
	got := wantIDs(personWork(titles, &recommend.PersonProfile{Avoids: []string{"horror"}}, nil, watches...))
	assert.NotContains(t, got, scary.ID)
	assert.Contains(t, got, tame.ID)
}

// TestAWantIsOnlyWhatThePersonHasAReasonFor: a title that scores over the bar
// by everyone's rating alone, with nothing in the person for it, is no want.
func TestAWantIsOnlyWhatThePersonHasAReasonFor(t *testing.T) {
	lonely := absent(3)
	lonely.Genres, lonely.Keywords, lonely.Directors, lonely.Cast = []string{"musical"}, []string{"opera"}, []string{"Nobody"}, []string{"Nobody"}
	lonely.Rating, lonely.Votes = 9.6, 900000
	titles := append(recommendtest.Catalog(), lonely)
	assert.NotContains(t, wantIDs(personWork(titles, nil, nil, recommendtest.Loved()...)), lonely.ID)
	assert.Empty(t, wantIDs(personWork(titles, nil, nil)), "a person with nothing in their record wants nothing")
}

// TestAFilmLikeOneTheyTurnedOffIsNoWant: it reaches the bar by its community
// rating and has evidence behind it, but the evidence is against it.
func TestAFilmLikeOneTheyTurnedOffIsNoWant(t *testing.T) {
	odd := absent(7)
	odd.Genres, odd.Keywords = []string{"comedy"}, []string{"slapstick"}
	odd.Directors, odd.Cast = []string{"Brooks"}, []string{"Candy"}
	odd.Rating, odd.Votes = 9.9, 900000
	titles := append(recommendtest.Catalog(), odd)
	rec := personRecord(titles, nil, nil, recommendtest.Loved()...)
	p := profile.Build(rec, titles, nil, recommendtest.Now)
	sc := p.Score(odd.ID)
	require.GreaterOrEqual(t, sc.Steadied, wants.Floor, "it reaches the bar")
	require.GreaterOrEqual(t, sc.Confidence, wants.MinConfidence)
	require.Negative(t, sc.Affinity)
	assert.NotContains(t, wantIDs(wants.Work(p, rec, titles, nil, recommendtest.Now)), odd.ID)
}

// TestTheDeclaredFieldsOfAnotherKindMoveNothing: two profiles that differ in
// sex, region, politics and notes alone give the same scores, windows and
// wants; they are for the model's prompt.
func TestTheDeclaredFieldsOfAnotherKindMoveNothing(t *testing.T) {
	titles := append(recommendtest.Catalog(), absent(4), absent(5))
	base := recommend.PersonProfile{BirthYear: 1990, Likes: []string{"space"}, Avoids: []string{"sketch"}}
	other := base
	// Values that are topics of the catalog: a leak into a like or an avoid
	// would move the comparison.
	other.Sex, other.Region, other.Politics, other.Notes = "heist", "comedy", "buddy", "dystopia"
	watches := recommendtest.Loved()

	a := personRecord(titles, &base, []string{recommendtest.ID("scifi", 5)}, watches...)
	b := personRecord(titles, &other, []string{recommendtest.ID("scifi", 5)}, watches...)
	pa, pb := profile.Build(a, titles, nil, recommendtest.Now), profile.Build(b, titles, nil, recommendtest.Now)
	for _, ti := range titles {
		assert.Equal(t, pa.Score(ti.ID), pb.Score(ti.ID), ti.ID)
		assert.Equal(t, pa.Reasoned(ti.ID), pb.Reasoned(ti.ID), ti.ID)
	}
	for _, kind := range []recommend.Kind{recommend.KindMovie, recommend.KindSeries} {
		sec := recommendtest.Section
		if kind == recommend.KindSeries {
			sec = recommendtest.Shows
		}
		assert.Equal(t, pa.Candidates(sec, kind), pb.Candidates(sec, kind))
		assert.Equal(t, window.Top(pa, sec, kind, 40, nil), window.Top(pb, sec, kind, 40, nil))
	}
	wa := wants.Work(pa, a, titles, nil, recommendtest.Now)
	wb := wants.Work(pb, b, titles, nil, recommendtest.Now)
	assert.True(t, wants.Same(wa, wb))
	assert.NotEmpty(t, wa.Wants, "the comparison is of something")
}
