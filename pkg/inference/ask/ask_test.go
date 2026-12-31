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

package ask_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/ask"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/inference/hold/fake"
	"github.com/mediactl/clustarr/pkg/llm"
)

// engine answers every question, once its model is said to be up.
func engine(t *testing.T) (url string, asked func() []string) {
	t.Helper()
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		models = append(models, body.Model)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"{\"ok\":true}"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), models...)
	}
}

func models(m *fake.Manager) *ask.Models {
	return &ask.Models{Why: "a test", Holds: &hold.Client{
		Holds: m.Bus().KV(events.BucketProgress), States: m.Bus().KV(events.BucketModels),
		Namespace: fake.Namespace, Who: "tester",
	}}
}

// A question wakes the model, waits for it and is asked at its address; the
// questions of one piece of work share a hold, which outlives the last by
// the linger alone.
func TestAQuestionWakesTheModel(t *testing.T) {
	url, asked := engine(t)
	mgr := fake.New(t, "q", url, inference.PhaseWaking)
	ms := models(mgr)
	q := ms.Of("q")
	q.Linger = 100 * time.Millisecond
	assert.Same(t, q, ms.Of("q"))
	assert.Empty(t, mgr.Taken(), "a model nobody asks is not woken")

	done := make(chan error, 1)
	go func() {
		var out struct{ OK bool }
		_, err := q.JSON(t.Context(), llm.Request{SchemaName: "x"}, &out)
		done <- err
	}()
	require.Eventually(t, func() bool { return mgr.Held() == 1 }, 5*time.Second, time.Millisecond)
	assert.Empty(t, asked(), "asked before it was ready")
	mgr.Say(inference.PhaseReady, "")
	require.NoError(t, <-done)

	_, err := q.Chat(t.Context(), llm.Chat{})
	require.NoError(t, err)
	assert.Equal(t, []string{"q", "q"}, asked())
	require.Len(t, mgr.Taken(), 1, "the second question joins the first's hold")
	assert.Equal(t, "tester", mgr.Taken()[0].Who)
	assert.Equal(t, "a test", mgr.Taken()[0].Why)
	require.Eventually(t, func() bool { return mgr.Held() == 0 }, 5*time.Second, time.Millisecond, "never let go")

	_, err = q.Chat(t.Context(), llm.Chat{})
	require.NoError(t, err)
	assert.Len(t, mgr.Taken(), 2, "a later question is a hold of its own")
}

// A model that does not come up is a server that is down to its caller, with
// why, and is let go at once.
func TestAModelThatDoesNotWakeIsUnavailable(t *testing.T) {
	mgr := fake.New(t, "q", "http://127.0.0.1:1", inference.PhaseFailed)
	mgr.Say(inference.PhaseFailed, "no GPU is free")
	q := models(mgr).Of("q")
	_, err := q.Chat(t.Context(), llm.Chat{})
	require.ErrorIs(t, err, llm.ErrUnavailable)
	require.ErrorIs(t, err, hold.ErrFailed)
	assert.Contains(t, err.Error(), "no GPU is free")
	require.Eventually(t, func() bool { return mgr.Held() == 0 }, 5*time.Second, time.Millisecond)

	_, err = models(mgr).Of("nobody").Chat(t.Context(), llm.Chat{})
	require.ErrorIs(t, err, llm.ErrUnavailable)
	require.ErrorIs(t, err, hold.ErrUnknown)

	mgr.Say(inference.PhaseWaking, "starting")
	q.MaxWait = 50 * time.Millisecond
	_, err = q.Chat(t.Context(), llm.Chat{})
	require.ErrorIs(t, err, llm.ErrUnavailable)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = q.Chat(ctx, llm.Chat{})
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, llm.ErrUnavailable, "the caller left: the model is not to blame")
}
