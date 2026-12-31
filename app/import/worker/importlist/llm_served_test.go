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

package importlist

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/hold/fake"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// An llm list whose model has no URL asks the Model of that name, woken for
// it; one whose question is unchanged wakes nothing; and one with a URL asks
// there and holds nothing.
func TestAnLLMListAsksAServedModel(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body.Model)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"picks\":[{\"id\":\"c1\",\"reason\":\"Vast.\"}]}"},"finish_reason":"stop"}]}`))
	}))
	t.Cleanup(srv.Close)
	mgr := fake.New(t, "q", srv.URL, inference.PhaseReady)
	hist, err := json.Marshal(recommend.History{
		Account: 1, Username: "owner", Owner: true,
		Candidates: []recommend.Candidate{{Kind: recommend.KindMovie, Title: "Interstellar", Year: 2014, TmdbID: 157336, Score: 900}},
	})
	require.NoError(t, err)
	_, err = mgr.Bus().KV(events.BucketRecommendHistory).Put(t.Context(), "1", hist)
	require.NoError(t, err)

	fetch := func(w *Worker, llm catalogv1alpha1.LLMList) error {
		il := &catalogv1alpha1.ImportList{Name: "l", Namespace: "media", UID: "u"}
		il.Spec.LLM = &llm
		p, err := BuildProvider(t.Context(), nil, il, commonv1.MediaKindMovie, nil, ProviderOptions{LLM: w.llmOptions()})
		if err != nil {
			return err
		}
		items, err := p.Fetch(t.Context())
		if err == nil {
			assert.Len(t, items, 1)
		}
		return err
	}
	w := &Worker{Bus: mgr.Bus(), LLMModel: "q", Namespace: fake.Namespace}
	require.NoError(t, fetch(w, catalogv1alpha1.LLMList{Prompt: "big ideas"}))
	require.NoError(t, fetch(w, catalogv1alpha1.LLMList{Prompt: "big ideas"}))
	assert.Equal(t, []string{"q"}, asked, "an unchanged question is not asked again")
	require.Eventually(t, func() bool { return len(mgr.Taken()) == 1 }, 5*time.Second, time.Millisecond)
	assert.Equal(t, "import agent", mgr.Taken()[0].Who)

	require.NoError(t, fetch(w, catalogv1alpha1.LLMList{Prompt: "small ideas", URL: srv.URL, Model: "other"}))
	assert.Equal(t, []string{"q", "other"}, asked)
	assert.Len(t, mgr.Taken(), 1, "a server of its own is not held")

	require.ErrorContains(t, fetch(&Worker{Bus: mgr.Bus()}, catalogv1alpha1.LLMList{Prompt: "x"}), "needs a model")
}
