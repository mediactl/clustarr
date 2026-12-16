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
	ctrl "sigs.k8s.io/controller-runtime"

	catalogagent "github.com/mediactl/clustarr/app/catalog/agent"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// rankTimeout bounds one ranking: a cold model load on llama-swap and a
// reasoning model's answer.
const rankTimeout = 5 * time.Minute

// Options is the recommend domain's.
type Options struct {
	k8s.Options
	// LLMURL is the OpenAI-compatible server's root (llama-swap's
	// Service); LLMModel the model it is asked for.
	LLMURL, LLMModel string
}

// Register subscribes the recommend domain's consumer.
func Register(_ context.Context, mgr ctrl.Manager, bus events.Bus, o Options) (catalogagent.Registration, error) {
	if bus == nil {
		return catalogagent.Registration{}, errors.New("recommend domain: Register needs the bus")
	}
	if o.LLMURL == "" || o.LLMModel == "" {
		return catalogagent.Registration{}, errors.New("recommend domain: --llm-url and --llm-model are required")
	}
	spec, ok := o.BusTopology().Consumer(events.ConsumerRecommend)
	if !ok {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: consumer %s missing from topology", events.ConsumerRecommend)
	}
	b := &Builder{
		KV:        bus.KV(events.BucketRecommend),
		Model:     &llm.Client{BaseURL: o.LLMURL, Model: o.LLMModel, HTTP: &http.Client{Timeout: rankTimeout}},
		URL:       o.LLMURL,
		ModelName: o.LLMModel,
		NewModel: func(url, model string) recommend.Asker {
			return &llm.Client{BaseURL: url, Model: model, HTTP: &http.Client{Timeout: rankTimeout}}
		},
		MaxDeliver: spec.MaxDeliver,
		Timeout:    rankTimeout,
		Clock:      clockwork.NewRealClock(),
	}
	sub := spec.Subscription()
	if err := mgr.Add(k8s.EveryReplica(func(ctx context.Context) error {
		stop, err := bus.Subscribe(logging.Subsystem(ctx, "recommend.agent"), sub, b.Handle)
		if err != nil {
			return fmt.Errorf("recommend domain: subscribe %s: %w", sub.Durable, err)
		}
		defer stop()
		<-ctx.Done()
		return nil
	})); err != nil {
		return catalogagent.Registration{}, fmt.Errorf("recommend domain: add %s consumer: %w", sub.Durable, err)
	}
	return catalogagent.Registration{}, nil
}
