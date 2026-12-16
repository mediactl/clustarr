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

package recommend_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
)

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

func watched(kind recommend.Kind, title string, year int32, tmdb int64, daysAgo int) recommend.Watched {
	return recommend.Watched{Kind: kind, Title: title, Year: year, TmdbID: tmdb, ViewedAt: now.Add(-time.Duration(daysAgo) * 24 * time.Hour)}
}

func TestCandidatesMergeScoreAndDrop(t *testing.T) {
	arrival := watched(recommend.KindMovie, "Arrival", 2016, 329865, 1)
	sicario := watched(recommend.KindMovie, "Sicario", 2015, 273481, 120)
	severance := watched(recommend.KindSeries, "Severance", 2022, 95396, 3)
	sources := []recommend.Source{
		{Watched: arrival, Similar: []recommend.Similar{
			{Title: "Annihilation", Year: 2018, TmdbID: 300668},
			{Title: "Dune", Year: 2021, TmdbID: 438631, Poster: "https://image.tmdb.org/t/p/w500/dune.jpg"},
			{Title: "Sicario", Year: 2015, TmdbID: 273481}, // watched
			{Title: "Owned", Year: 2020, TmdbID: 1},        // in the library
			{Title: "Gone", Year: 2019, TmdbID: 2},         // dismissed
		}},
		{Watched: sicario, Similar: []recommend.Similar{
			{Title: "Dune", Year: 2021, TmdbID: 438631},
			{Title: "Wind River", Year: 2017, TmdbID: 395834},
		}},
		{Watched: severance, Similar: []recommend.Similar{{Title: "Dark", Year: 2017, TmdbID: 70523, TvdbID: 334824}}},
	}
	owned := func(k recommend.Kind, id int64) bool { return k == recommend.KindMovie && id == 1 }
	got := recommend.Candidates(now, sources, owned, map[string]bool{"movie:2": true})

	var keys []string
	for _, c := range got {
		keys = append(keys, c.Key())
	}
	assert.Equal(t, []string{"movie:438631", "movie:300668", "movie:395834", "movie:1", "series:70523"}, keys,
		"Dune is beside two watched films; the recent Arrival outweighs the old Sicario; "+
			"a kind's titles in the library after the rest; movies before series")
	assert.Equal(t, []string{"Arrival (2016)", "Sicario (2015)"}, got[0].Because, "most recent first")
	assert.False(t, got[0].InLibrary)
	assert.True(t, got[3].InLibrary, "a title the library holds is the library's own candidate, not dropped")
	assert.Equal(t, int64(334824), got[4].TvdbID)
	assert.Equal(t, "https://image.tmdb.org/t/p/w500/dune.jpg", got[0].Poster, "the poster of whichever source names one")
	assert.Equal(t, "https://image.tmdb.org/t/p/w500/dune.jpg", recommend.Fallback(recommend.Task{Candidates: got}, recommend.Shelf{Kind: recommend.KindMovie})[0].Poster,
		"a pick keeps its candidate's poster")
	assert.Greater(t, got[0].Score, got[1].Score)
}

func TestAWatchedTitleWithNoSimilarIsNeverACandidate(t *testing.T) {
	arrival := watched(recommend.KindMovie, "Arrival", 2016, 329865, 1)
	dune := watched(recommend.KindMovie, "Dune", 2021, 438631, 9)
	got := recommend.Candidates(now, []recommend.Source{
		{Watched: arrival, Similar: []recommend.Similar{{Title: "Dune", Year: 2021, TmdbID: 438631}, {Title: "Contact", TmdbID: 686}}},
		{Watched: dune},
	}, func(recommend.Kind, int64) bool { return true }, nil)
	require.Len(t, got, 1)
	assert.Equal(t, "Contact", got[0].Title, "the person watched Dune, though nothing is recommended beside it")
}

func TestCandidatesCapPerShelf(t *testing.T) {
	var sims []recommend.Similar
	for i := range 120 {
		sims = append(sims, recommend.Similar{Title: "T", TmdbID: int64(1000 + i)})
	}
	owned := func(_ recommend.Kind, id int64) bool { return id%2 == 0 }
	got := recommend.Candidates(now, []recommend.Source{{Watched: watched(recommend.KindMovie, "W", 2000, 1, 0), Similar: sims}}, owned, nil)
	assert.Len(t, recommend.Shelf{Kind: recommend.KindMovie}.Of(got), recommend.MaxCandidates)
	assert.Len(t, recommend.Shelf{Kind: recommend.KindMovie, InLibrary: true}.Of(got), recommend.MaxCandidates)
}

func TestRecentIsDistinctNewestFirst(t *testing.T) {
	got := recommend.Recent([]recommend.Watched{
		watched(recommend.KindSeries, "Severance", 2022, 95396, 5),
		watched(recommend.KindMovie, "Arrival", 2016, 329865, 2),
		watched(recommend.KindSeries, "Severance", 2022, 95396, 1),
	})
	require.Len(t, got, 2)
	assert.Equal(t, "Severance", got[0].Title)
	assert.Equal(t, "Arrival", got[1].Title)
}

func TestDismissedKeepsNewestOnce(t *testing.T) {
	var d recommend.Dismissed
	d.Add("movie:1")
	d.Add("movie:2")
	d.Add("movie:1")
	assert.Equal(t, []string{"movie:2", "movie:1"}, d.Keys)
	for i := range recommend.MaxDismissed + 5 {
		d.Add(recommend.Key(recommend.KindSeries, int64(i+10)))
	}
	assert.Len(t, d.Keys, recommend.MaxDismissed)
	assert.False(t, d.Set()["movie:1"], "the oldest went first")
}

// fakeModel answers with content and records the request.
type fakeModel struct {
	content string
	err     error
	got     llm.Request
}

func (f *fakeModel) JSON(_ context.Context, req llm.Request, out any) (llm.Usage, error) {
	f.got = req
	if f.err != nil {
		return llm.Usage{}, f.err
	}
	return llm.Usage{}, json.Unmarshal([]byte(f.content), out)
}

func task() recommend.Task {
	return recommend.Task{
		Account: 42,
		Recent:  []recommend.Watched{watched(recommend.KindMovie, "Arrival", 2016, 329865, 1)},
		Candidates: []recommend.Candidate{
			{Kind: recommend.KindMovie, Title: "Dune", Year: 2021, TmdbID: 438631, Because: []string{"Arrival (2016)"}},
			{Kind: recommend.KindMovie, Title: "Annihilation", Year: 2018, TmdbID: 300668},
			{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523},
			{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true},
		},
	}
}

func TestRankKeepsOnlyCandidatesInTheModelsOrder(t *testing.T) {
	m := &fakeModel{content: `{"picks":[{"id":"c2","reason":" Eerie. "},{"id":"c9","reason":"invented"},{"id":"c2","reason":"again"},{"id":"c1","reason":"Epic."}]}`}
	got, err := recommend.Rank(t.Context(), m, task(), recommend.Shelf{Kind: recommend.KindMovie})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "Annihilation", got[0].Title)
	assert.Equal(t, "Eerie.", got[0].Reason)
	assert.Equal(t, 1, got[0].Rank)
	assert.Equal(t, "Dune", got[1].Title)
	assert.Equal(t, []string{"Arrival (2016)"}, got[1].Because)

	enum := m.got.Schema["properties"].(map[string]any)["picks"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"]
	assert.Equal(t, []any{"c1", "c2"}, enum, "the schema names this shelf's candidates alone")
	assert.Contains(t, m.got.Messages[1].Content, "c1: Dune (2021) -- beside Arrival (2016)")
	assert.NotContains(t, m.got.Messages[1].Content, "Dark")
	assert.NotContains(t, m.got.Messages[1].Content, "Contact", "the library's own are another shelf")
	assert.NotContains(t, m.got.Messages[0].Content, "already in the person's library")
}

func TestRankTheLibrarysOwnSaysSo(t *testing.T) {
	m := &fakeModel{content: `{"picks":[{"id":"c1","reason":"Quiet wonder."}]}`}
	got, err := recommend.Rank(t.Context(), m, task(), recommend.Shelf{Kind: recommend.KindMovie, InLibrary: true})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, recommend.Pick{
		Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true, Reason: "Quiet wonder.", Rank: 1,
	}, got[0])
	assert.Contains(t, m.got.Messages[0].Content, "already in the person's library and they have not watched it")
	assert.Contains(t, m.got.Messages[1].Content, "Candidate films in their library")
	assert.NotContains(t, m.got.Messages[1].Content, "Dune")
}

func TestRankWithNoCandidateChosenIsABadAnswer(t *testing.T) {
	_, err := recommend.Rank(t.Context(), &fakeModel{content: `{"picks":[{"id":"c7","reason":"x"}]}`}, task(), recommend.Shelf{Kind: recommend.KindMovie})
	require.ErrorIs(t, err, llm.ErrBadAnswer)
	_, err = recommend.Rank(t.Context(), &fakeModel{err: llm.ErrUnavailable}, task(), recommend.Shelf{Kind: recommend.KindMovie})
	assert.ErrorIs(t, err, llm.ErrUnavailable)
}

func TestFallbackIsScoreOrderWithoutReasons(t *testing.T) {
	got := recommend.Fallback(task(), recommend.Shelf{Kind: recommend.KindSeries})
	require.Len(t, got, 1)
	assert.Equal(t, recommend.Pick{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, Rank: 1}, got[0])
}

func TestTheStoreListsPicksWithoutWhatWasDismissed(t *testing.T) {
	bus := membus.New(clockwork.NewFakeClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	s := &recommend.Store{Picks: bus.KV(events.BucketRecommend), Dismissed: bus.KV(events.BucketRecommendDismissed)}

	_, ok, err := s.List(t.Context(), 7)
	require.NoError(t, err)
	assert.False(t, ok, "nothing built yet")

	b, err := json.Marshal(recommend.Picks{Account: 7, Picks: []recommend.Pick{
		{Kind: recommend.KindMovie, Title: "Dune", TmdbID: 438631, Rank: 1},
		{Kind: recommend.KindMovie, Title: "Contact", TmdbID: 686, Rank: 2},
		{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, Rank: 1},
	}})
	require.NoError(t, err)
	_, err = s.Picks.Put(t.Context(), recommend.AccountKey(7), b)
	require.NoError(t, err)

	require.NoError(t, s.Dismiss(t.Context(), 7, recommend.Key(recommend.KindMovie, 438631)))
	require.NoError(t, s.Dismiss(t.Context(), 7, recommend.Key(recommend.KindSeries, 70523)))
	require.NoError(t, s.Dismiss(t.Context(), 7, recommend.Key(recommend.KindMovie, 438631)), "twice is once")

	p, ok, err := s.List(t.Context(), 7)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, p.Picks, 1)
	assert.Equal(t, "Contact", p.Picks[0].Title)

	other, _, err := s.List(t.Context(), 8)
	require.NoError(t, err)
	assert.Empty(t, other.Picks, "one person's dismissals are theirs")

	e, err := s.Dismissed.Get(t.Context(), recommend.AccountKey(7))
	require.NoError(t, err)
	var d recommend.Dismissed
	require.NoError(t, json.Unmarshal(e.Value, &d))
	assert.Equal(t, []string{"series:70523", "movie:438631"}, d.Keys, "newest last")
}

func TestADigestChangesWithWhatTheModelIsShownNotWithScoresOrOrder(t *testing.T) {
	task := recommend.Task{
		Account: 1, Username: "a",
		Recent: []recommend.Watched{{Kind: recommend.KindMovie, Title: "Arrival", Year: 2016, TmdbID: 329865, ViewedAt: time.Unix(100, 0)}},
		Candidates: []recommend.Candidate{
			{Kind: recommend.KindMovie, Title: "Interstellar", TmdbID: 157336, Because: []string{"Arrival (2016)"}, Score: 900},
			{Kind: recommend.KindMovie, Title: "Contact", TmdbID: 686, Because: []string{"Arrival (2016)"}, Score: 800},
		},
	}
	d := recommend.Digest(task)

	faded := task
	faded.Candidates = []recommend.Candidate{task.Candidates[1], task.Candidates[0]}
	faded.Candidates[0].Score, faded.Candidates[1].Score = 400, 300
	assert.Equal(t, d, recommend.Digest(faded), "scores fade and reorder; the inputs are the same")

	dismissed := task
	dismissed.Candidates = task.Candidates[:1]
	assert.NotEqual(t, d, recommend.Digest(dismissed))

	owned := task
	owned.Candidates = append([]recommend.Candidate(nil), task.Candidates...)
	owned.Candidates[0].InLibrary = true
	assert.NotEqual(t, d, recommend.Digest(owned), "a title the library gained moves shelf")
}
