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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/mediactl/clustarr/app/recommend/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/hold/fake"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/list/fixture"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// registerMgr is the part of a controller manager Register uses: it keeps
// what is added to it.
type registerMgr struct {
	ctrl.Manager
	runnables []manager.Runnable
}

func (m *registerMgr) Add(r manager.Runnable) error {
	m.runnables = append(m.runnables, r)
	return nil
}

func TestRegisterNeedsTheBusAndTheModel(t *testing.T) {
	bus := membus.New(clockwork.NewFakeClockAt(rt.Now))
	for name, tc := range map[string]struct {
		bus events.Bus
		o   agent.Options
	}{
		"no bus":   {nil, agent.Options{LLMURL: "http://x", LLMModel: "m"}},
		"no model": {bus, agent.Options{LLMURL: "http://x"}},
	} {
		_, err := agent.Register(t.Context(), &registerMgr{}, tc.bus, tc.o)
		assert.Error(t, err, name)
	}
}

// openAI is a llama-swap that speaks the chat shape: it makes no tool
// calls and answers a request with a schema by naming the first ids the
// schema allows.
func openAI(t *testing.T, requests *[]map[string]any, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		assert.NoError(t, json.Unmarshal(b, &body))
		mu.Lock()
		*requests = append(*requests, body)
		mu.Unlock()
		content := ""
		if rf, ok := body["response_format"].(map[string]any); ok {
			schema := rf["json_schema"].(map[string]any)["schema"].(map[string]any)
			enum := schema["properties"].(map[string]any)["top"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)["id"].(map[string]any)["enum"].([]any)
			var top []map[string]any
			for _, id := range enum[:2] {
				top = append(top, map[string]any{"id": id, "reason": "A patient one.", "basis": []string{}})
			}
			out, _ := json.Marshal(map[string]any{"top": top, "notes": []any{}, "passed": []any{}})
			content = string(out)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"role": "assistant", "content": content}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 2},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRegisterSubscribesTheConsumersAndATurnReachesTheModelOverHTTP(t *testing.T) {
	clock := clockwork.NewFakeClockAt(rt.Now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	// What the manager's feed and catalog pass would have written.
	rec := rt.Record(false, rt.Catalog(), rt.Loved()...)
	b, _ := json.Marshal(rec)
	_, err := bus.KV(events.BucketRecommendSignals).Put(t.Context(), "7", b)
	require.NoError(t, err)
	for _, title := range rt.Catalog() {
		tb, _ := json.Marshal(title)
		_, err := bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), tb)
		require.NoError(t, err)
	}

	var requests []map[string]any
	var mu sync.Mutex
	srv := openAI(t, &requests, &mu)
	mgr := &registerMgr{}
	_, err = agent.Register(t.Context(), mgr, bus, agent.Options{LLMURL: srv.URL, LLMModel: "qwen", LLMContext: 16384})
	require.NoError(t, err)
	require.Len(t, mgr.runnables, 4, "the turns, the settling, the engine's tasks and the models' watch")

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{}, len(mgr.runnables))
	for _, r := range mgr.runnables {
		go func() { _ = r.Start(ctx); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		for range mgr.runnables {
			<-done
		}
	})

	d := rt.Declared(1, 2)
	turns := turnRig{clock: clock, bus: bus}
	turns.publish(t, turnTask(recommend.TurnRebuild))
	kv := bus.KV(events.BucketRecommend)
	require.Eventually(t, func() bool {
		clock.Advance(time.Second) // the bus polls its consumers on its fake clock
		e, err := kv.Get(t.Context(), d.UID)
		if err != nil {
			return false
		}
		var p recommend.Picks
		return json.Unmarshal(e.Value, &p) == nil && len(p.Picks) == 2
	}, 10*time.Second, 20*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, requests)
	assert.Equal(t, "qwen", requests[0]["model"])
	assert.NotEmpty(t, requests[0]["tools"], "the six tools go to the model")
	assert.Equal(t, "high", requests[0]["reasoning_effort"])
}

// With no URL the model is one clustarr serves: the turn holds it, asks nothing
// while it wakes, and lets it go. The wait costs no delivery.
func TestATurnWakesTheModelClustarrServes(t *testing.T) {
	var requests []map[string]any
	var mu sync.Mutex
	srv := openAI(t, &requests, &mu)
	m := fake.New(t, "qwen", srv.URL, inference.PhaseWaking)
	bus := m.Bus()
	b, _ := json.Marshal(rt.Record(false, rt.Catalog(), rt.Loved()...))
	_, err := bus.KV(events.BucketRecommendSignals).Put(t.Context(), "7", b)
	require.NoError(t, err)
	for _, title := range rt.Catalog() {
		tb, _ := json.Marshal(title)
		_, err := bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), tb)
		require.NoError(t, err)
	}
	mgr := &registerMgr{}
	o := agent.Options{Options: k8s.Options{Namespace: fake.Namespace}, LLMModel: "qwen", LLMContext: 16384}
	_, err = agent.Register(t.Context(), mgr, bus, o)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{}, len(mgr.runnables))
	for _, r := range mgr.runnables {
		go func() { _ = r.Start(ctx); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		for range mgr.runnables {
			<-done
		}
	})
	require.Zero(t, m.Held(), "nothing is asked, so nothing is held")

	turns := turnRig{clock: clockwork.NewFakeClockAt(rt.Now), bus: bus.(*membus.Bus)}
	turns.publish(t, turnTask(recommend.TurnRebuild))
	require.Eventually(t, func() bool { return m.Held() == 1 }, 10*time.Second, 10*time.Millisecond)
	mu.Lock()
	assert.Empty(t, requests, "a model that wakes is not asked")
	mu.Unlock()
	hold := m.Taken()[0]
	assert.Equal(t, "recommend agent", hold.Who)
	assert.Equal(t, "a recommendation turn", hold.Why, "no person and no title")

	m.Say(inference.PhaseReady, "")
	kv := bus.KV(events.BucketRecommend)
	require.Eventually(t, func() bool {
		_, err := kv.Get(t.Context(), rt.Declared(1, 2).UID)
		return err == nil
	}, 20*time.Second, 20*time.Millisecond)
	assert.Len(t, m.Taken(), 1, "one hold for the whole turn, of one delivery")
}

// Register hands the models it holds to the turn: the turn's search for
// titles like one answers what the library's model stands beside it first.
func TestRegisterGivesTheTurnTheLibrarysModels(t *testing.T) {
	clock := clockwork.NewFakeClockAt(rt.Now)
	bus := membus.New(clock)
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	b, err := json.Marshal(rt.Record(true, rt.Catalog(), rt.Loved()...))
	require.NoError(t, err)
	_, err = bus.KV(events.BucketRecommendSignals).Put(t.Context(), "7", b)
	require.NoError(t, err)
	// More films than the turn's request shows it: the search answers only
	// what it has not been shown. The westerns are nothing like a crime film
	// on their facts, and the model stands the last two beside one.
	titles := rt.Catalog()
	for i := range 300 {
		western := rt.Catalog()[0]
		western.TmdbID = int64(700 + i)
		western.ID = recommend.TitleID(recommend.KindMovie, western.TmdbID)
		western.Title, western.Name = fmt.Sprintf("extra %d", i), fmt.Sprintf("extra-%d", i)
		western.Rating, western.Votes = 4, 10
		western.Franchise, western.Similar, western.Genres, western.Keywords = "", nil, []string{"western"}, []string{fmt.Sprintf("extra-%d", i)}
		titles = append(titles, western)
	}
	seed, near := rt.ID("crime", 0), []string{titles[len(titles)-1].ID, titles[len(titles)-2].ID}
	var ids []int32
	for _, title := range titles {
		tb, err := json.Marshal(title)
		require.NoError(t, err)
		_, err = bus.KV(events.BucketRecommendCatalog).Put(t.Context(), recommend.CatalogKey(title.Kind, title.TmdbID), tb)
		require.NoError(t, err)
		if title.Kind == recommend.KindMovie {
			ids = append(ids, int32(title.TmdbID))
		}
	}
	slices.Sort(ids)
	at := func(id string) int {
		_, tmdb, ok := recommend.ParseTitleID(id)
		require.True(t, ok)
		i, ok := slices.BinarySearch(ids, int32(tmdb))
		require.True(t, ok)
		return i
	}
	likes := make([]uint32, len(ids))
	for i := range likes {
		likes[i] = 100
	}
	nb := make([][]linear.Neighbor, len(ids))
	nb[at(seed)] = []linear.Neighbor{{Index: uint32(at(near[0])), Weight: 1}, {Index: uint32(at(near[1])), Weight: 0.5}}
	walk, err := linear.NewTable(linear.Walk, 2, nb)
	require.NoError(t, err)
	model, err := linear.New(fixture.Built, ids, likes, walk)
	require.NoError(t, err)
	putModel(t, bus, model)

	var mu sync.Mutex
	var result string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"messages"`
		}
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		mu.Lock()
		defer mu.Unlock()
		asked := false
		for _, m := range body.Messages {
			if s, ok := m.Content.(string); ok && m.Role == "tool" {
				asked = true
				if result == "" {
					result = s
				}
			}
		}
		message := map[string]any{"role": "assistant", "content": `{"top":[],"notes":[],"passed":[]}`}
		reason := "stop"
		if !asked && result == "" {
			reason = "tool_calls"
			message = map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{
				"id": "s", "type": "function",
				"function": map[string]any{"name": "search_library", "arguments": `{"kind":"movie","like":["` + seed + `"],"limit":25}`},
			}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": reason, "message": message}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 2},
		})
	}))
	t.Cleanup(srv.Close)

	mgr := &registerMgr{}
	_, err = agent.Register(t.Context(), mgr, bus, agent.Options{LLMURL: srv.URL, LLMModel: "qwen", LLMContext: 16384})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{}, len(mgr.runnables))
	for _, r := range mgr.runnables {
		go func() { _ = r.Start(ctx); done <- struct{}{} }()
	}
	t.Cleanup(func() {
		cancel()
		for range mgr.runnables {
			<-done
		}
	})

	// A prompted shelf is the turn's to search for. A settle first: its list
	// names the model only once the models are loaded.
	d := rt.Declared(1, 2)
	d.Prompt = "Something patient."
	turns := turnRig{clock: clock, bus: bus}
	settle := settleTask(1, rt.Account)
	settle.Collections = []recommend.Declared{d}
	turns.publishTo(t, events.WorkRecommendSettleSubject("7"), schema.RecommendSettleTask{Settle: settle})
	require.Eventually(t, func() bool {
		clock.Advance(time.Second)
		rec, ok, err := list.Read(t.Context(), bus.KV(events.BucketRecommendLists), rt.Account, rt.Section)
		return err == nil && ok && rec.Model != ""
	}, 10*time.Second, 20*time.Millisecond)
	turn := turnTask(recommend.TurnRebuild)
	turn.Collections = []recommend.Declared{d}
	turns.publish(t, turn)
	require.Eventually(t, func() bool {
		clock.Advance(time.Second)
		mu.Lock()
		defer mu.Unlock()
		return result != ""
	}, 10*time.Second, 20*time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	var got []string
	for _, m := range regexp.MustCompile(`(?m)^(m\d+) `).FindAllStringSubmatch(result, -1) {
		got = append(got, m[1])
	}
	require.GreaterOrEqual(t, len(got), 2, "the search answered: %s", result)
	assert.Equal(t, near, got[:2])
}

// publishTo publishes p on subject.
func (r *turnRig) publishTo(t *testing.T, subject string, p schema.Payload) {
	t.Helper()
	name, data, err := schema.Encode(p)
	require.NoError(t, err)
	_, err = r.bus.Publish(t.Context(), subject, &events.Envelope{
		ID: fmt.Sprintf("task-%d", r.clock.Now().UnixNano()), Type: "catalog.RecommendSettleTask", Schema: name, Source: "test", Key: "k", Time: r.clock.Now(), Data: data,
	})
	require.NoError(t, err)
}
