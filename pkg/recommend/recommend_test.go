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
		}},
		{Watched: sicario, Similar: []recommend.Similar{
			{Title: "Dune", Year: 2021, TmdbID: 438631},
			{Title: "Wind River", Year: 2017, TmdbID: 395834},
		}},
		{Watched: severance, Similar: []recommend.Similar{{Title: "Dark", Year: 2017, TmdbID: 70523, TvdbID: 334824}}},
	}
	owned := func(k recommend.Kind, id int64) bool { return k == recommend.KindMovie && id == 1 }
	got := recommend.Candidates(now, sources, owned)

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
	assert.Equal(t, "https://image.tmdb.org/t/p/w500/dune.jpg", recommend.Fallback(recommend.AskOf(recommend.KindMovie, false, false, "", nil, got, 5))[0].Poster,
		"a pick keeps its candidate's poster")
	assert.Greater(t, got[0].Score, got[1].Score)
}

func TestAWatchedTitleWithNoSimilarIsNeverACandidate(t *testing.T) {
	arrival := watched(recommend.KindMovie, "Arrival", 2016, 329865, 1)
	dune := watched(recommend.KindMovie, "Dune", 2021, 438631, 9)
	got := recommend.Candidates(now, []recommend.Source{
		{Watched: arrival, Similar: []recommend.Similar{{Title: "Dune", Year: 2021, TmdbID: 438631}, {Title: "Contact", TmdbID: 686}}},
		{Watched: dune},
	}, func(recommend.Kind, int64) bool { return true })
	require.Len(t, got, 1)
	assert.Equal(t, "Contact", got[0].Title, "the person watched Dune, though nothing is recommended beside it")
}

func TestCandidatesCapPerShelf(t *testing.T) {
	var sims []recommend.Similar
	for i := range 2*recommend.MaxCandidates + 20 {
		sims = append(sims, recommend.Similar{Title: "T", TmdbID: int64(1000 + i)})
	}
	owned := func(_ recommend.Kind, id int64) bool { return id%2 == 0 }
	got := recommend.Candidates(now, []recommend.Source{{Watched: watched(recommend.KindMovie, "W", 2000, 1, 0), Similar: sims}}, owned)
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

func cands() []recommend.Candidate {
	return []recommend.Candidate{
		{Kind: recommend.KindMovie, Title: "Dune", Year: 2021, TmdbID: 438631, Because: []string{"Arrival (2016)"}, Score: 900},
		{Kind: recommend.KindMovie, Title: "Annihilation", Year: 2018, TmdbID: 300668, Score: 800},
		{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, Score: 700},
		{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true, Score: 600},
	}
}

func recent() []recommend.Watched {
	return []recommend.Watched{watched(recommend.KindMovie, "Arrival", 2016, 329865, 1)}
}

func TestAnAskHoldsOneShelfOfCandidatesAndNoneFreeform(t *testing.T) {
	a := recommend.AskOf(recommend.KindMovie, false, false, " cozy ", recent(), cands(), 5)
	assert.Equal(t, "cozy", a.Prompt)
	require.Len(t, a.Candidates, 2)
	assert.Equal(t, "Dune", a.Candidates[0].Title)
	own := recommend.AskOf(recommend.KindMovie, true, false, "", recent(), cands(), 5)
	require.Len(t, own.Candidates, 1)
	assert.Equal(t, "Contact", own.Candidates[0].Title)
	free := recommend.AskOf(recommend.KindMovie, false, true, "cozy", recent(), cands(), 5)
	assert.Nil(t, free.Candidates, "a freeform ask names titles of its own")
	assert.Len(t, free.Recent, 1)
}

func TestHistoriesAreChosenByUsernameOrTheOwnerAndMerged(t *testing.T) {
	owner := recommend.History{Account: 1, Username: "Owner", Owner: true, Recent: recent(), Candidates: []recommend.Candidate{
		{Kind: recommend.KindMovie, Title: "Dune", TmdbID: 438631, Because: []string{"Arrival (2016)"}, Score: 500},
		{Kind: recommend.KindMovie, Title: "Heat", TmdbID: 949, Score: 400},
	}}
	kid := recommend.History{Account: 2, Username: "kid", Recent: []recommend.Watched{watched(recommend.KindMovie, "Heat", 1995, 949, 0)},
		Candidates: []recommend.Candidate{
			{Kind: recommend.KindMovie, Title: "Dune", TmdbID: 438631, Because: []string{"Sicario (2015)"}, Score: 300},
		}}
	hs := []recommend.History{owner, kid}
	assert.Equal(t, []recommend.History{owner}, recommend.Of(hs, nil), "naming nobody is the owner's")
	assert.Equal(t, []recommend.History{kid}, recommend.Of(hs, []string{" KID "}), "a username without regard to case")
	assert.Empty(t, recommend.Of(hs, []string{"nobody"}))

	r, cs := recommend.Merge(hs)
	require.Len(t, r, 2)
	assert.Equal(t, "Heat", r[0].Title, "newest first")
	require.Len(t, cs, 1, "Heat is a candidate of the owner's that the kid watched")
	assert.Equal(t, int64(800), cs[0].Score, "a shared candidate's scores add")
	assert.Equal(t, []string{"Arrival (2016)", "Sicario (2015)"}, cs[0].Because)
	assert.Equal(t, []string{"Arrival (2016)"}, owner.Candidates[0].Because, "merging leaves the histories alone")
}

func TestHistoriesReadEveryRecordAndSkipAnUnreadableOne(t *testing.T) {
	bus := membus.New(clockwork.NewFakeClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketRecommendHistory)
	b, err := json.Marshal(recommend.History{Account: 7, Username: "a", Recent: recent()})
	require.NoError(t, err)
	_, err = kv.Put(t.Context(), recommend.AccountKey(7), b)
	require.NoError(t, err)
	_, err = kv.Put(t.Context(), "8", []byte("{"))
	require.NoError(t, err)
	hs, err := recommend.Histories(t.Context(), kv)
	require.NoError(t, err)
	require.Len(t, hs, 1)
	assert.Equal(t, "a", hs[0].Username)
}

func TestChooseKeepsOnlyCandidatesInTheModelsOrder(t *testing.T) {
	m := &fakeModel{content: `{"picks":[{"id":"c2","reason":" Eerie. "},{"id":"c9","reason":"invented"},{"id":"c2","reason":"again"},{"id":"c1","reason":"Epic."}]}`}
	got, err := recommend.Choose(t.Context(), m, recommend.AskOf(recommend.KindMovie, false, false, "", recent(), cands(), 5))
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "Annihilation", got[0].Title)
	assert.Equal(t, "Eerie.", got[0].Reason)
	assert.Equal(t, 1, got[0].Rank)
	assert.Equal(t, "Dune", got[1].Title)
	assert.Equal(t, []string{"Arrival (2016)"}, got[1].Because)

	picks := m.got.Schema["properties"].(map[string]any)["picks"].(map[string]any)
	assert.Equal(t, 5, picks["maxItems"], "the ask's limit")
	assert.Equal(t, []any{"c1", "c2"}, picks["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"])
	assert.Contains(t, m.got.Messages[1].Content, "c1: Dune (2021) -- beside Arrival (2016)")
	assert.NotContains(t, m.got.Messages[1].Content, "Dark")
	assert.NotContains(t, m.got.Messages[1].Content, "Contact", "the library's own are another shelf")
	assert.NotContains(t, m.got.Messages[1].Content, "What they ask for", "no prompt, none shown")
	assert.NotContains(t, m.got.Messages[0].Content, "already in their library")
}

func TestChooseTheLibrarysOwnForAPromptSaysBoth(t *testing.T) {
	m := &fakeModel{content: `{"picks":[{"id":"c1","reason":"Quiet wonder."}]}`}
	got, err := recommend.Choose(t.Context(), m, recommend.AskOf(recommend.KindMovie, true, false, "something hopeful", recent(), cands(), 20))
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, recommend.Pick{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, Reason: "Quiet wonder.", Rank: 1}, got[0])
	assert.Contains(t, m.got.Messages[0].Content, "already in their library and they have not watched it")
	assert.Contains(t, m.got.Messages[0].Content, "every title must answer it")
	assert.Contains(t, m.got.Messages[1].Content, "What they ask for:\nsomething hopeful")
	assert.Contains(t, m.got.Messages[1].Content, "Candidate films in their library")
}

func TestChooseWithNoCandidateChosenIsABadAnswer(t *testing.T) {
	a := recommend.AskOf(recommend.KindMovie, false, false, "", recent(), cands(), 5)
	_, err := recommend.Choose(t.Context(), &fakeModel{content: `{"picks":[{"id":"c7","reason":"x"}]}`}, a)
	require.ErrorIs(t, err, llm.ErrBadAnswer)
	_, err = recommend.Choose(t.Context(), &fakeModel{err: llm.ErrUnavailable}, a)
	assert.ErrorIs(t, err, llm.ErrUnavailable)
}

func TestSuggestNamesTitlesOnceWithinTheLimit(t *testing.T) {
	m := &fakeModel{content: `{"titles":[{"title":" Heat ","year":1995,"reason":"Taut."},{"title":"heat","year":1995,"reason":"again"},` +
		`{"title":"","year":2000,"reason":"blank"},{"title":"Ronin","year":1998,"reason":"Cars."},{"title":"Thief","year":1981,"reason":"over"}]}`}
	got, err := recommend.Suggest(t.Context(), m, recommend.AskOf(recommend.KindMovie, false, true, "nineties heists", nil, nil, 2))
	require.NoError(t, err)
	assert.Equal(t, []recommend.Pick{
		{Kind: recommend.KindMovie, Title: "Heat", Year: 1995, Reason: "Taut.", Rank: 1},
		{Kind: recommend.KindMovie, Title: "Ronin", Year: 1998, Reason: "Cars.", Rank: 2},
	}, got)
	assert.NotContains(t, m.got.Messages[1].Content, "Recently watched", "no history, none shown")
	assert.Contains(t, m.got.Messages[1].Content, "Name up to 2 films.")
	assert.Contains(t, m.got.Messages[0].Content, "Name real, released films")
	_, err = recommend.Suggest(t.Context(), &fakeModel{content: `{"titles":[]}`}, recommend.Ask{Kind: recommend.KindSeries, Limit: 3})
	assert.ErrorIs(t, err, llm.ErrBadAnswer)
}

func TestFallbackIsScoreOrderWithoutReasons(t *testing.T) {
	got := recommend.Fallback(recommend.AskOf(recommend.KindSeries, false, false, "", nil, cands(), 5))
	require.Len(t, got, 1)
	assert.Equal(t, recommend.Pick{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, Rank: 1}, got[0])
}

func TestADigestChangesWithWhatTheModelIsShownNotWithScoresOrOrder(t *testing.T) {
	a := recommend.AskOf(recommend.KindMovie, false, false, "cozy", recent(), cands(), 5)
	d := recommend.Digest(a, "http://m", "q")

	faded := a
	faded.Candidates = []recommend.Candidate{a.Candidates[1], a.Candidates[0]}
	faded.Candidates[0].Score, faded.Candidates[1].Score = 4, 3
	assert.Equal(t, d, recommend.Digest(faded, "http://m", "q"), "scores fade and reorder; the inputs are the same")

	fewer := a
	fewer.Candidates = a.Candidates[:1]
	assert.NotEqual(t, d, recommend.Digest(fewer, "http://m", "q"))
	prompt := a
	prompt.Prompt = "grim"
	assert.NotEqual(t, d, recommend.Digest(prompt, "http://m", "q"), "a new prompt is a new question")
	assert.NotEqual(t, d, recommend.Digest(a, "http://m", "other"), "another model answers anew")
	free := recommend.AskOf(recommend.KindMovie, false, true, "cozy", recent(), cands(), 5)
	assert.NotEqual(t, d, recommend.Digest(free, "http://m", "q"))

	assert.True(t, recommend.Stands("q", d, now.Add(-time.Hour), d, now))
	assert.False(t, recommend.Stands("", d, now.Add(-time.Hour), d, now), "a fallback is asked again")
	assert.False(t, recommend.Stands("q", d, now.Add(-recommend.MaxAge), d, now), "too old")
	assert.False(t, recommend.Stands("q", "other", now, d, now))
}
