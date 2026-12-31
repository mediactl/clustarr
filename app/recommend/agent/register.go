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

package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jonboulle/clockwork"
	"golang.org/x/time/rate"
	ctrl "sigs.k8s.io/controller-runtime"

	catalogagent "github.com/mediactl/clustarr/app/catalog/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/inference/ask"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/mcp/media"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content/embed"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/ratings"
	"github.com/mediactl/clustarr/pkg/recommend/wants"
)

// rankTimeout bounds one request to the model: a cold model load on
// llama-swap and a reasoning model's answer.
const rankTimeout = 5 * time.Minute

// Options is the recommend domain's.
type Options struct {
	k8s.Options
	// LLMURL is the OpenAI-compatible server's root (llama-swap's
	// Service); LLMModel the model it is asked for. With no LLMURL, LLMModel
	// is a Model clustarr serves, awake while it is asked. A collection's
	// own spec.recommended.url and model override them.
	LLMURL, LLMModel string
	// LLMContext is the model's context in tokens; 32768 when zero.
	LLMContext int
	// RatingsDataset is the public ratings dataset the operator switched on
	// (ADR-0034); "" is off, and nothing is fetched.
	RatingsDataset string
	// EmbedURL is an OpenAI-compatible embeddings server's root and
	// EmbedModel the model it is asked for, for the cards content encoder
	// (ADR-0034); both "" with none.
	EmbedURL, EmbedModel string
	// ScratchDir is where the ratings are fetched and compacted.
	ScratchDir string
}

// fetchEvery paces the requests for a dataset's archive.
const fetchEvery = time.Minute

const (
	// embedTimeout bounds one request of sixteen cards, a slow CPU's
	// included; embedEvery paces the requests.
	embedTimeout = 2 * time.Minute
	embedEvery   = 100 * time.Millisecond
)

// Register subscribes the recommend domain's consumers: a person's turn with
// the model, their lists, Top picks and rows made with none (the list task),
// and the recommendation engine's tasks (ADR-0034), whose models it also
// holds for the list task.
func Register(_ context.Context, mgr ctrl.Manager, bus events.Bus, o Options) (catalogagent.Registration, error) {
	if bus == nil {
		return catalogagent.Registration{}, errors.New("recommend domain: Register needs the bus")
	}
	if o.LLMModel == "" {
		return catalogagent.Registration{}, errors.New("recommend domain: --llm-model is required")
	}
	turnSpec, ok := o.BusTopology().Consumer(events.ConsumerRecommend)
	if !ok {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: consumer %s missing from topology", events.ConsumerRecommend)
	}
	settleSpec, ok := o.BusTopology().Consumer(events.ConsumerRecommendSettle)
	if !ok {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: consumer %s missing from topology", events.ConsumerRecommendSettle)
	}
	trainSpec, ok := o.BusTopology().Consumer(events.ConsumerRecommendTrain)
	if !ok {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: consumer %s missing from topology", events.ConsumerRecommendTrain)
	}
	if o.RatingsDataset != "" {
		if _, ok := ratings.Lookup(o.RatingsDataset); !ok {
			return catalogagent.Registration{}, fmt.Errorf("recommend domain: unknown ratings dataset %q", o.RatingsDataset)
		}
	}
	if (o.EmbedURL == "") != (o.EmbedModel == "") {
		return catalogagent.Registration{}, errors.New("recommend domain: the embeddings endpoint needs both its URL and its model")
	}
	if o.EmbedURL != "" {
		if err := embed.CheckURL(o.EmbedURL); err != nil {
			return catalogagent.Registration{}, fmt.Errorf("recommend domain: --content-embed-url: %w", err)
		}
	}
	served := &ask.Models{
		Holds: &hold.Client{
			Holds: bus.KV(events.BucketProgress), States: bus.KV(events.BucketModels),
			Namespace: o.Namespace, Who: "recommend agent",
		},
		Why: "a recommendation turn", HTTP: &http.Client{Timeout: rankTimeout},
	}
	newModel := func(url, model string) harness.Model {
		if url == "" {
			return served.Of(model)
		}
		return &llm.Client{BaseURL: url, Model: model, HTTP: &http.Client{Timeout: rankTimeout}}
	}
	memKV := bus.KV(events.BucketRecommendMemory)
	loader := &profile.Loader{
		Signals: bus.KV(events.BucketRecommendSignals),
		Catalog: bus.KV(events.BucketRecommendCatalog),
		Memory:  memKV,
	}
	// One gateway for the turns and the settler: a document either looked
	// up is kept for both.
	gateway := &media.BusGateway{Bus: bus}
	h := &harness.Harness{
		Model: newModel(o.LLMURL, o.LLMModel), ModelName: o.LLMModel, URL: o.LLMURL, NewModel: newModel,
		Profiles: loader,
		Gateway:  gateway,
		Memory:   memory.Store{KV: memKV},
		Signals:  bus.KV(events.BucketRecommendSignals),
		Picks:    bus.KV(events.BucketRecommend),
		Lists:    bus.KV(events.BucketRecommendLists),
		Context:  o.LLMContext,
	}
	turns := &Turns{Harness: h, MaxDeliver: turnSpec.MaxDeliver}
	models := bus.ObjectStore(events.BucketRecommendModels)
	holders := &Holders{Store: models}
	h.Libraries = holders
	settler := &Settler{
		Lists:    bus.KV(events.BucketRecommendLists),
		Signals:  bus.KV(events.BucketRecommendSignals),
		Models:   holders,
		Picks:    bus.KV(events.BucketRecommend),
		Memory:   memory.Store{KV: memKV},
		Profiles: loader,
		Clock:    clockwork.NewRealClock(),
		Wants:    wants.Store{KV: bus.KV(events.BucketRecommendWants)},
		Catalog:  loader,
		Leads:    gateway,
	}

	h.Form = func(ctx context.Context, account int64, cols []recommend.Declared) error {
		return settler.Settle(ctx, recommend.Settle{Account: account, Collections: cols})
	}

	engine := &Engine{
		Ratings: &Ratings{
			Store: models, Dataset: o.RatingsDataset, ScratchDir: o.ScratchDir,
			Limiter: rate.NewLimiter(rate.Every(fetchEvery), 1),
		},
		Trainer: &Trainer{
			Catalog: bus.KV(events.BucketRecommendCatalog), Signals: bus.KV(events.BucketRecommendSignals),
			Store: models, Clock: clockwork.NewRealClock(),
		},
	}
	if o.EmbedURL != "" {
		engine.Trainer.EmbedModel = o.EmbedModel
		engine.Trainer.Embed = &embed.Client{
			BaseURL: o.EmbedURL, Model: o.EmbedModel, HTTP: &http.Client{Timeout: embedTimeout},
			Limiter: rate.NewLimiter(rate.Every(embedEvery), 1),
		}
	}
	if err := mgr.Add(k8s.EveryReplica(holders.Run)); err != nil {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: add the models' watch: %w", err)
	}

	for _, c := range []struct {
		sub    events.Subscription
		handle events.Handler
	}{
		{turnSpec.Subscription(), turns.Handle},
		{settleSpec.Subscription(), settler.Handle},
		{trainSpec.Subscription(), engine.Handle},
	} {
		if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
			stop, err := bus.Subscribe(logging.Subsystem(ctx, "recommend.agent"), c.sub, c.handle)
			if err != nil {
				return fmt.Errorf("recommend domain: subscribe %s: %w", c.sub.Durable, err)
			}
			defer stop()
			<-ctx.Done()
			return nil
		})); err != nil {
			return catalogagent.Registration{}, fmt.Errorf("recommend domain: add %s consumer: %w", c.sub.Durable, err)
		}
	}
	return catalogagent.Registration{}, nil
}
