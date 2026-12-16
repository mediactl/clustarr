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

package agent_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/recommend"
)

type model struct {
	answers map[string]string // by the first candidate's title
	err     error
}

func (m *model) JSON(_ context.Context, req llm.Request, out any) (llm.Usage, error) {
	if m.err != nil {
		return llm.Usage{}, m.err
	}
	for first, a := range m.answers {
		if strings.Contains(req.Messages[1].Content, "c1: "+first) {
			return llm.Usage{}, json.Unmarshal([]byte(a), out)
		}
	}
	return llm.Usage{}, llm.ErrBadAnswer
}

func task() recommend.Task {
	return recommend.Task{
		Account:  886297044,
		Username: "appkins",
		Inputs:   "digest",
		Candidates: []recommend.Candidate{
			{Kind: recommend.KindMovie, Title: "Dune", Year: 2021, TmdbID: 438631},
			{Kind: recommend.KindMovie, Title: "Annihilation", Year: 2018, TmdbID: 300668},
			{Kind: recommend.KindSeries, Title: "Dark", Year: 2017, TmdbID: 70523},
			{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true},
		},
	}
}

func setup(t *testing.T, m recommend.Asker) (*agent.Builder, events.KV) {
	t.Helper()
	clock := clockwork.NewFakeClockAt(time.Date(2026, 12, 16, 6, 0, 0, 0, time.UTC))
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	kv := bus.KV(events.BucketRecommend)
	return &agent.Builder{KV: kv, Model: m, ModelName: "gpt-oss-20b", MaxDeliver: 3, Clock: clock}, kv
}

func read(t *testing.T, kv events.KV, account int64) recommend.Picks {
	t.Helper()
	e, err := kv.Get(t.Context(), recommend.AccountKey(account))
	require.NoError(t, err)
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	return p
}

func TestABuildWritesEachShelfsRankedPicks(t *testing.T) {
	b, kv := setup(t, &model{answers: map[string]string{
		"Dune":    `{"picks":[{"id":"c2","reason":"Eerie."},{"id":"c1","reason":"Epic."}]}`,
		"Dark":    `{"picks":[{"id":"c1","reason":"Twisty."}]}`,
		"Contact": `{"picks":[{"id":"c1","reason":"Quiet wonder."}]}`,
	}})
	require.NoError(t, b.Build(t.Context(), task(), false))
	p := read(t, kv, 886297044)
	assert.Equal(t, "gpt-oss-20b", p.Model)
	assert.Equal(t, "appkins", p.Username, "what the person's collections are titled for")
	assert.Equal(t, "digest", p.Inputs, "the next pass reads what these were built from")
	require.Len(t, p.Picks, 4)
	assert.Equal(t, "Annihilation", p.Picks[0].Title)
	assert.Equal(t, "Dune", p.Picks[1].Title)
	assert.Equal(t, recommend.KindSeries, p.Picks[2].Kind)
	assert.Equal(t, "Twisty.", p.Picks[2].Reason)
	assert.Equal(t, recommend.Pick{
		Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true, Reason: "Quiet wonder.", Rank: 1,
	}, p.Picks[3], "the library's own are ranked on their own shelf")
}

func TestAModelThatCannotRankIsRetriedThenFallsBack(t *testing.T) {
	b, kv := setup(t, &model{err: llm.ErrUnavailable})
	require.ErrorIs(t, b.Build(t.Context(), task(), false), llm.ErrUnavailable, "retried before the last delivery")
	_, err := kv.Get(t.Context(), recommend.AccountKey(886297044))
	require.ErrorIs(t, err, events.ErrKeyNotFound, "nothing written")

	require.NoError(t, b.Build(t.Context(), task(), true))
	p := read(t, kv, 886297044)
	assert.Empty(t, p.Model, "the fallback names no model")
	require.Len(t, p.Picks, 4)
	assert.Equal(t, "Dune", p.Picks[0].Title, "score order")
	assert.Empty(t, p.Picks[0].Reason)
}

func TestARefusedRequestFallsBackAtOnce(t *testing.T) {
	b, kv := setup(t, &model{err: llm.ErrRefused})
	require.NoError(t, b.Build(t.Context(), task(), false), "asking again will not help")
	assert.Len(t, read(t, kv, 886297044).Picks, 4)
}
