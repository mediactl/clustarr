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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	importllm "github.com/mediactl/clustarr/pkg/importlist/llm"
	"github.com/mediactl/clustarr/pkg/inference/ask"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/rank"
)

// llmTimeout bounds one question to the model: a cold model load on
// llama-swap and a reasoning model's answer.
const llmTimeout = 5 * time.Minute

// llmOptions are the agent's llm list options on its bus.
func (w *Worker) llmOptions() *LLMOptions {
	hist := w.Bus.KV(events.BucketRecommendHistory)
	lists := w.Bus.KV(events.BucketImportList)
	w.served.once.Do(func() {
		w.served.models = &ask.Models{
			Holds: &hold.Client{
				Holds: w.Bus.KV(events.BucketProgress), States: w.Bus.KV(events.BucketModels),
				Namespace: w.Namespace, Who: "import agent",
			},
			Why: "an AI import list", HTTP: &http.Client{Timeout: llmTimeout},
		}
	})
	return &LLMOptions{
		Served: func(model string) rank.Asker { return w.served.models.Of(model) },
		URL:    w.LLMURL, Model: w.LLMModel,
		HTTP:      &http.Client{Timeout: llmTimeout},
		Histories: func(ctx context.Context) ([]recommend.History, error) { return recommend.Histories(ctx, hist) },
		Search:    w.searchTitle,
		Store: func(il *catalogv1alpha1.ImportList, kind commonv1.MediaKind) importllm.Store {
			return kvAnswer{kv: lists, key: importliststate.LLMAnswerKey(string(il.UID), string(kind))}
		},
	}
}

// searchTitle asks the gateway's search for kind named title.
func (w *Worker) searchTitle(ctx context.Context, kind commonv1.MediaKind, title string, year int32) ([]metadata.SearchHit, error) {
	timeout := w.MetadataTimeout
	if timeout <= 0 {
		timeout = defaultMetadataTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var resp schema.MetadataResponse
	req := schema.MetadataRequest{Kind: kind, Text: title, Year: year}
	if err := w.Bus.Request(ctx, events.RPCMetadataSearch, req, &resp); err != nil {
		return nil, events.DescribeRequestError(events.RPCMetadataSearch, err)
	}
	if resp.Error != "" {
		return nil, errors.New(resp.Error)
	}
	hits := make([]metadata.SearchHit, 0, len(resp.Results))
	for _, raw := range resp.Results {
		var h metadata.SearchHit
		if err := json.Unmarshal(raw, &h); err != nil {
			return nil, fmt.Errorf("decode a %s search hit: %w", kind, err)
		}
		hits = append(hits, h)
	}
	return hits, nil
}

// kvAnswer is an llm list's answer store in clustarr-importlist.
type kvAnswer struct {
	kv  events.KV
	key string
}

// Load implements importllm.Store; no value yet, or one this cannot read,
// is no answer.
func (s kvAnswer) Load(ctx context.Context) (importllm.Answer, bool, error) {
	e, err := s.kv.Get(ctx, s.key)
	if errors.Is(err, events.ErrKeyNotFound) {
		return importllm.Answer{}, false, nil
	}
	if err != nil {
		return importllm.Answer{}, false, err
	}
	var a importllm.Answer
	if err := json.Unmarshal(e.Value, &a); err != nil {
		return importllm.Answer{}, false, nil //nolint:nilerr // an unreadable answer is asked again
	}
	return a, true, nil
}

// Save implements importllm.Store.
func (s kvAnswer) Save(ctx context.Context, a importllm.Answer) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = s.kv.Put(ctx, s.key, b)
	return err
}
