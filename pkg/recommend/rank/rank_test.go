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

package rank_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rank"
)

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
	at := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	return []recommend.Watched{{Kind: recommend.KindMovie, Title: "Arrival", Year: 2016, TmdbID: 329865, ViewedAt: at}}
}

func TestChooseKeepsOnlyCandidatesInTheModelsOrder(t *testing.T) {
	m := &fakeModel{content: `{"picks":[{"id":"c2","reason":" Eerie. "},{"id":"c9","reason":"invented"},{"id":"c2","reason":"again"},{"id":"c1","reason":"Epic."}]}`}
	got, err := rank.Choose(t.Context(), m, recommend.AskOf(recommend.KindMovie, false, false, "", recent(), cands(), 5))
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
	got, err := rank.Choose(t.Context(), m, recommend.AskOf(recommend.KindMovie, true, false, "something hopeful", recent(), cands(), 20))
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
	_, err := rank.Choose(t.Context(), &fakeModel{content: `{"picks":[{"id":"c7","reason":"x"}]}`}, a)
	require.ErrorIs(t, err, llm.ErrBadAnswer)
	_, err = rank.Choose(t.Context(), &fakeModel{err: llm.ErrUnavailable}, a)
	assert.ErrorIs(t, err, llm.ErrUnavailable)
}

func TestSuggestNamesTitlesOnceWithinTheLimit(t *testing.T) {
	m := &fakeModel{content: `{"titles":[{"title":" Heat ","year":1995,"reason":"Taut."},{"title":"heat","year":1995,"reason":"again"},` +
		`{"title":"","year":2000,"reason":"blank"},{"title":"Ronin","year":1998,"reason":"Cars."},{"title":"Thief","year":1981,"reason":"over"}]}`}
	got, err := rank.Suggest(t.Context(), m, recommend.AskOf(recommend.KindMovie, false, true, "nineties heists", nil, nil, 2))
	require.NoError(t, err)
	assert.Equal(t, []recommend.Pick{
		{Kind: recommend.KindMovie, Title: "Heat", Year: 1995, Reason: "Taut.", Rank: 1},
		{Kind: recommend.KindMovie, Title: "Ronin", Year: 1998, Reason: "Cars.", Rank: 2},
	}, got)
	assert.NotContains(t, m.got.Messages[1].Content, "Recently watched", "no history, none shown")
	assert.Contains(t, m.got.Messages[1].Content, "Name up to 2 films.")
	assert.Contains(t, m.got.Messages[0].Content, "Name real, released films")
	_, err = rank.Suggest(t.Context(), &fakeModel{content: `{"titles":[]}`}, recommend.Ask{Kind: recommend.KindSeries, Limit: 3})
	assert.ErrorIs(t, err, llm.ErrBadAnswer)
}

func TestFallbackIsScoreOrderWithoutReasons(t *testing.T) {
	got := rank.Fallback(recommend.AskOf(recommend.KindSeries, false, false, "", nil, cands(), 5))
	require.Len(t, got, 1)
	assert.Equal(t, recommend.Pick{Kind: recommend.KindSeries, Title: "Dark", TmdbID: 70523, Rank: 1}, got[0])
}
