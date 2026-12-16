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

const uid = "c0ffee00-0000-4000-8000-000000000001"

func task() recommend.Task {
	return recommend.Task{
		Collection: uid, Namespace: "clustarr-system", Name: "weeknight",
		Inputs: "digest",
		Ask: recommend.Ask{
			Kind: recommend.KindMovie, InLibrary: true, Prompt: "something hopeful", Limit: 2,
			Candidates: []recommend.Candidate{
				{Kind: recommend.KindMovie, Title: "Contact", Year: 1997, TmdbID: 686, InLibrary: true},
				{Kind: recommend.KindMovie, Title: "Interstellar", Year: 2014, TmdbID: 157336, InLibrary: true},
				{Kind: recommend.KindMovie, Title: "Gravity", Year: 2013, TmdbID: 49047, InLibrary: true},
			},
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

func read(t *testing.T, kv events.KV) recommend.Picks {
	t.Helper()
	e, err := kv.Get(t.Context(), uid)
	require.NoError(t, err)
	var p recommend.Picks
	require.NoError(t, json.Unmarshal(e.Value, &p))
	return p
}

func TestABuildWritesTheCollectionsPicks(t *testing.T) {
	b, kv := setup(t, &model{answers: map[string]string{
		"Contact": `{"picks":[{"id":"c2","reason":"Hope in the dark."},{"id":"c1","reason":"Quiet wonder."},{"id":"c3","reason":"over"}]}`,
	}})
	require.NoError(t, b.Build(t.Context(), task(), false))
	p := read(t, kv)
	assert.Equal(t, uid, p.Collection)
	assert.Equal(t, "gpt-oss-20b", p.Model)
	assert.Equal(t, "digest", p.Inputs, "the keeper reads what these were built from")
	require.Len(t, p.Picks, 2, "the collection's limit")
	assert.Equal(t, recommend.Pick{Kind: recommend.KindMovie, Title: "Interstellar", Year: 2014, TmdbID: 157336, Reason: "Hope in the dark.", Rank: 1}, p.Picks[0])
	assert.Equal(t, "Contact", p.Picks[1].Title)
}

func TestACollectionThatNamesItsModelIsAskedThere(t *testing.T) {
	b, kv := setup(t, &model{err: llm.ErrUnavailable})
	var asked []string
	b.URL = "http://llama-swap:8080"
	b.NewModel = func(url, name string) recommend.Asker {
		asked = append(asked, url+" "+name)
		return &model{answers: map[string]string{"Contact": `{"picks":[{"id":"c1","reason":"Quiet wonder."}]}`}}
	}
	tk := task()
	tk.Model = "qwen4-35b-a3b"
	require.NoError(t, b.Build(t.Context(), tk, false))
	assert.Equal(t, []string{"http://llama-swap:8080 qwen4-35b-a3b"}, asked, "its model on the default server")
	assert.Equal(t, "qwen4-35b-a3b", read(t, kv).Model)
}

func TestAModelThatCannotRankIsRetriedThenFallsBack(t *testing.T) {
	b, kv := setup(t, &model{err: llm.ErrUnavailable})
	require.ErrorIs(t, b.Build(t.Context(), task(), false), llm.ErrUnavailable, "retried before the last delivery")
	_, err := kv.Get(t.Context(), uid)
	require.ErrorIs(t, err, events.ErrKeyNotFound, "nothing written")

	require.NoError(t, b.Build(t.Context(), task(), true))
	p := read(t, kv)
	assert.Empty(t, p.Model, "the fallback names no model")
	require.Len(t, p.Picks, 2)
	assert.Equal(t, "Contact", p.Picks[0].Title, "score order")
	assert.Empty(t, p.Picks[0].Reason)
}

func TestARefusedRequestFallsBackAtOnce(t *testing.T) {
	b, kv := setup(t, &model{err: llm.ErrRefused})
	require.NoError(t, b.Build(t.Context(), task(), false), "asking again will not help")
	assert.Len(t, read(t, kv).Picks, 2)
}
