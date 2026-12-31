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
	"io"
	"net/http"
	"net/http/httptest"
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
	"github.com/mediactl/clustarr/pkg/recommend"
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
		"no url":   {bus, agent.Options{LLMModel: "m"}},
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
