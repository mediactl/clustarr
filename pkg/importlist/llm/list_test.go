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

package llm_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	importllm "github.com/mediactl/clustarr/pkg/importlist/llm"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/recommend"
)

var now = time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

// model answers content and counts what it was asked.
type model struct {
	content string
	asked   []llm.Request
}

func (m *model) JSON(_ context.Context, req llm.Request, out any) (llm.Usage, error) {
	m.asked = append(m.asked, req)
	return llm.Usage{}, json.Unmarshal([]byte(m.content), out)
}

type store struct {
	a  importllm.Answer
	ok bool
}

func (s *store) Load(context.Context) (importllm.Answer, bool, error) { return s.a, s.ok, nil }
func (s *store) Save(_ context.Context, a importllm.Answer) error {
	s.a, s.ok = a, true
	return nil
}

func histories() importllm.Histories {
	return func(context.Context) ([]recommend.History, error) {
		return []recommend.History{
			{Account: 1, Username: "owner", Owner: true, Recent: []recommend.Watched{
				{Kind: recommend.KindMovie, Title: "Arrival", Year: 2016, TmdbID: 329865, ViewedAt: now},
			}, Candidates: []recommend.Candidate{
				{Kind: recommend.KindMovie, Title: "Interstellar", Year: 2014, TmdbID: 157336, Score: 900},
				{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true, Score: 800},
				{Kind: recommend.KindSeries, Title: "Dark", Year: 2017, TmdbID: 70523, TvdbID: 334824, Score: 700},
			}},
			{Account: 2, Username: "kid", Candidates: []recommend.Candidate{
				{Kind: recommend.KindMovie, Title: "Paddington", Year: 2014, TmdbID: 116149, Score: 900},
			}},
		}, nil
	}
}

func noSearch(context.Context, commonv1.MediaKind, string, int32) ([]metadata.SearchHit, error) {
	panic("a grounded list searches nothing")
}

func TestAGroundedListAddsWhatTheModelChoseOfTheOwnersCandidatesTheLibraryLacks(t *testing.T) {
	m := &model{content: `{"picks":[{"id":"c1","reason":"Vast."}]}`}
	s := &store{}
	l, err := importllm.New("sci-fi", commonv1.MediaKindMovie, importlist.LLMConfig{Prompt: "big ideas", Model: "q", URL: "http://m"},
		m, histories(), noSearch, s)
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Interstellar", items[0].Title)
	assert.Equal(t, "157336", items[0].ExternalIDs.TMDB)
	user := m.asked[0].Messages[1].Content
	assert.Contains(t, user, "big ideas")
	assert.Contains(t, user, "c1: Interstellar (2014)")
	assert.NotContains(t, user, "Contact", "the library holds it")
	assert.NotContains(t, user, "Paddington", "the list names nobody: the owner's")
	assert.Equal(t, 10, m.asked[0].Schema["properties"].(map[string]any)["picks"].(map[string]any)["maxItems"], "the default limit")

	again, err := l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, items, again)
	assert.Len(t, m.asked, 1, "an unchanged question is not asked again")
}

func TestAGroundedListOfAnotherPersonWithNothingToChooseAsksNothing(t *testing.T) {
	m := &model{}
	l, err := importllm.New("kid", commonv1.MediaKindSeries, importlist.LLMConfig{Prompt: "x", Users: []string{"kid"}, Model: "q"},
		m, histories(), noSearch, nil)
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Empty(t, m.asked)
}

func TestAFreeformListLooksUpWhatTheModelNamedAndDropsWhatIsNotFound(t *testing.T) {
	m := &model{content: `{"titles":[{"title":"Heat","year":1995,"reason":"Taut."},{"title":"The Heist That Never Was","year":2001,"reason":"?"},` +
		`{"title":"Ronin","year":1997,"reason":"Cars."}]}`}
	var searched []string
	search := func(_ context.Context, kind commonv1.MediaKind, title string, year int32) ([]metadata.SearchHit, error) {
		searched = append(searched, string(kind)+" "+title)
		switch title {
		case "Heat":
			return []metadata.SearchHit{
				{Title: "Heat", Year: 1986, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "1"}},
				{Title: "Heat", Year: 1995, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "949"}},
			}, nil
		case "Ronin":
			return []metadata.SearchHit{{Title: "Ronin", Year: 1998, IDs: metadata.ExternalIDs{metadata.KeyTMDB: "8195"}}}, nil
		}
		return nil, nil
	}
	l, err := importllm.New("heists", commonv1.MediaKindMovie, importlist.LLMConfig{Prompt: "nineties heists", Freeform: true, IgnoreHistory: true, Limit: 3, Model: "q"},
		m, func(context.Context) ([]recommend.History, error) { panic("no history asked") }, search, nil)
	require.NoError(t, err)
	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, importlist.Item{Title: "Heat", Year: 1995, ExternalIDs: importlist.ExternalIDs{TMDB: "949"}}, items[0], "the year tells the two apart")
	assert.Equal(t, "8195", items[1].ExternalIDs.TMDB, "a year out by one is the same film")
	assert.Equal(t, []string{"movie Heat", "movie The Heist That Never Was", "movie Ronin"}, searched)
	assert.NotContains(t, m.asked[0].Messages[1].Content, "Recently watched")
}

func TestMatchWantsTheTitleAndAYearWithinOne(t *testing.T) {
	hits := []metadata.SearchHit{{Title: "Dune", Year: 1984}, {Title: "Dune: Part Two", Year: 2024}, {Title: "Dune", Year: 2021}}
	h, ok := importllm.Match(hits, "dune", 2021)
	require.True(t, ok)
	assert.Equal(t, int32(2021), h.Year)
	_, ok = importllm.Match(hits, "Dune", 2010)
	assert.False(t, ok)
	h, ok = importllm.Match(hits, "Dune", 0)
	require.True(t, ok)
	assert.Equal(t, int32(1984), h.Year, "no year: the provider's first")
}

func TestAnLLMListYieldsOnlyFilmsAndSeries(t *testing.T) {
	_, err := importllm.New("x", commonv1.MediaKindAlbum, importlist.LLMConfig{}, &model{}, histories(), noSearch, nil)
	assert.ErrorIs(t, err, importllm.ErrUnsupportedKind)
}
