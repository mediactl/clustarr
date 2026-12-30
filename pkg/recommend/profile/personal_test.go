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

package profile_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/score"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
	"github.com/mediactl/clustarr/test/recommendtest"
)

// personRecord is the signals of a person who did watches and has the wanted
// titles on a watchlist, built by signals.Build as the feed builds them, with
// pr as their declared profile.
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

func build(titles []recommend.Title, pr *recommend.PersonProfile, wanted []string, watches ...recommendtest.Watch) *profile.Profile {
	return profile.Build(personRecord(titles, pr, wanted, watches...), titles, nil, recommendtest.Now)
}

func withKeyword(titles []recommend.Title, id string, kw ...string) []recommend.Title {
	out := slices.Clone(titles)
	for i := range out {
		if out[i].ID == id {
			out[i].Keywords = append(slices.Clone(out[i].Keywords), kw...)
		}
	}
	return out
}

// TestAnAvoidLeavesATitleOutOfTheCandidates: the crime film with a horror
// keyword is a candidate for a person who loves crime films until they avoid
// horror; its neighbours stay.
func TestAnAvoidLeavesATitleOutOfTheCandidates(t *testing.T) {
	scary := recommendtest.ID("crime", 10)
	tame := recommendtest.ID("crime", 11)
	titles := withKeyword(recommendtest.Catalog(), scary, "Horror")
	watches := recommendtest.Loved()
	cands := func(pr *recommend.PersonProfile) []string {
		return build(titles, pr, nil, watches...).Candidates(recommendtest.Section, recommend.KindMovie)
	}
	require.Contains(t, cands(nil), scary, "the control: with no avoid it is a candidate")
	for _, avoid := range []string{"horror", "Horror ", "HORROR"} {
		got := cands(&recommend.PersonProfile{Avoids: []string{avoid}})
		assert.NotContains(t, got, scary, avoid)
		assert.Contains(t, got, tame, avoid)
	}
	assert.Contains(t, cands(&recommend.PersonProfile{Likes: []string{"horror"}}), scary, "a like is not an avoid")
}

// TestAPersonWithNothingInTheirRecordHasNoReason: the library's best-rated
// title is no reason; a declared like is.
func TestAPersonWithNothingInTheirRecordHasNoReason(t *testing.T) {
	titles := recommendtest.Catalog()
	for _, pr := range []*recommend.PersonProfile{nil, {}, {Likes: []string{"opera"}}} {
		p := build(titles, pr, nil)
		for _, id := range p.Candidates(recommendtest.Section, recommend.KindMovie) {
			assert.False(t, p.Reasoned(id), id)
		}
	}
	p := build(titles, &recommend.PersonProfile{Likes: []string{"Comedy"}}, nil)
	var reasoned []string
	for _, id := range p.Candidates(recommendtest.Section, recommend.KindMovie) {
		if p.Reasoned(id) {
			reasoned = append(reasoned, id)
		}
	}
	require.Len(t, reasoned, 14, "the comedy films, and no others")
	for _, id := range reasoned {
		title, _ := p.Title(id)
		assert.Contains(t, title.Genres, "comedy")
	}
}

// TestALikeLiftsTheMatchingTitle: two titles alike in everything but one
// keyword; the like adds score.LikeLift to the steadied score and nothing
// else.
func TestALikeLiftsTheMatchingTitle(t *testing.T) {
	a, b := recommendtest.ID("comedy", 1), recommendtest.ID("comedy", 2)
	titles := recommendtest.Catalog()
	for i := range titles {
		if titles[i].ID == a || titles[i].ID == b {
			titles[i].Year, titles[i].Rating, titles[i].Votes = 2001, 7, 5000
			titles[i].Keywords = []string{"slapstick"}
		}
	}
	titles = withKeyword(titles, a, "Western")
	// No record: the keyword then moves nothing but the like.
	plain := build(titles, nil, nil)
	liked := build(titles, &recommend.PersonProfile{Likes: []string{"westerns"}}, nil)
	assert.InDelta(t, plain.Score(a).Steadied, plain.Score(b).Steadied, 1e-9, "the control: equal but for a keyword they share no like of")
	assert.InDelta(t, score.LikeLift, liked.Score(a).Steadied-liked.Score(b).Steadied, 1e-9)
	assert.InDelta(t, plain.Score(a).Affinity, liked.Score(a).Affinity, 1e-12, "a like is not a record")
	assert.InDelta(t, plain.Score(a).Confidence, liked.Score(a).Confidence, 1e-12)
	assert.True(t, liked.Reasoned(a))
}

// TestABirthYearLiftsTheTitlesOfTheirTeens: a film out when they were
// eight to twenty-five is lifted a little; one before they were born, or
// long after, is not.
func TestABirthYearLiftsTheTitlesOfTheirTeens(t *testing.T) {
	ids := map[string]int32{
		recommendtest.ID("comedy", 1): 2000, // 10 at 1990
		recommendtest.ID("comedy", 2): 1975, // before their birth
		recommendtest.ID("comedy", 3): 2020, // 30
		recommendtest.ID("comedy", 4): 1998, // exactly 8
		recommendtest.ID("comedy", 5): 2015, // exactly 25
		recommendtest.ID("comedy", 6): 1997, // 7
	}
	titles := recommendtest.Catalog()
	for i := range titles {
		if y, ok := ids[titles[i].ID]; ok {
			titles[i].Year, titles[i].Rating, titles[i].Votes = y, 7, 5000
		}
	}
	plain := build(titles, nil, nil)
	born := build(titles, &recommend.PersonProfile{BirthYear: 1990}, nil)
	want := map[string]float64{
		recommendtest.ID("comedy", 1): score.YouthLift,
		recommendtest.ID("comedy", 2): 0,
		recommendtest.ID("comedy", 3): 0,
		recommendtest.ID("comedy", 4): score.YouthLift,
		recommendtest.ID("comedy", 5): score.YouthLift,
		recommendtest.ID("comedy", 6): 0,
	}
	for id, lift := range want {
		assert.InDelta(t, lift, born.Score(id).Steadied-plain.Score(id).Steadied, 1e-9, "%s (%d)", id, ids[id])
	}
	assert.False(t, born.Reasoned(recommendtest.ID("comedy", 1)), "a birth year alone is no reason")
}

// TestAWantedTitleIsWeighedAsAFilmFinishedOnce: it is not a candidate, has
// no role and heads no pool, and what resembles it scores higher.
func TestAWantedTitleIsWeighedAsAFilmFinishedOnce(t *testing.T) {
	wanted := []string{recommendtest.ID("crime", 0), recommendtest.ID("crime", 1), recommendtest.ID("crime", 2)}
	titles := recommendtest.Catalog()
	p := build(titles, nil, wanted)
	empty := build(titles, nil, nil)
	for _, id := range wanted {
		w, ok := p.Weight(id)
		require.True(t, ok, id)
		assert.Equal(t, recommend.ClassWanted, w.Class)
		assert.Equal(t, recommend.RoleNone, w.Role, "it heads no panel and joins no pool")
		assert.InDelta(t, taste.WeightWanted, w.Weight, 1e-9)
		assert.InDelta(t, taste.ConfWanted, w.Confidence, 1e-9)
		assert.NotContains(t, p.Candidates(recommendtest.Section, recommend.KindMovie), id, "it is on their list already")
		assert.True(t, p.Seen(id))
	}
	assert.Empty(t, p.Pools(recommendtest.Section, recommend.KindMovie))
	other := recommendtest.ID("crime", 12)
	far := recommendtest.ID("scifi", 12)
	assert.Zero(t, empty.Score(other).Affinity)
	assert.Positive(t, p.Score(other).Affinity, "a crime film resembles what they want")
	assert.Greater(t, p.Score(other).Steadied, empty.Score(other).Steadied)
	assert.True(t, p.Reasoned(other))
	assert.False(t, p.Reasoned(far), "a film that resembles nothing they want or watched")
}
