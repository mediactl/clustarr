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

// Package agent is the recommend domain (spec 2026-12-16, §14): it takes
// one recommended collection's question from the manager, asks the model
// to choose and explain among its candidates, and writes the picks to
// clustarr-recommend under the collection's UID.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/llm"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend"
)

// Builder answers one collection's question and writes its picks.
type Builder struct {
	// KV is clustarr-recommend; the builder is its only writer.
	KV events.KV
	// Model asks the default model, URL's ModelName, which the picks
	// record as their ranker. NewModel is a question's own model, when it
	// names a URL or a model (nil asks Model regardless).
	Model     recommend.Asker
	URL       string
	ModelName string
	NewModel  func(url, model string) recommend.Asker
	// MaxDeliver is the consumer's: the last delivery writes the fallback
	// rather than failing.
	MaxDeliver int
	// Timeout bounds one ranking.
	Timeout time.Duration
	Clock   clockwork.Clock

	mu sync.Mutex
}

// heartbeat is how often a build in hand tells the bus it is: a third of
// the consumer's AckWait.
const heartbeat = 20 * time.Second

// Handle is the consumer's handler.
func (b *Builder) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.agent.Handle")
	defer span.End()
	env := m.Envelope()
	if env.Schema != (schema.RecommendTask{}).Schema() {
		return events.Discard("not a recommendation build", fmt.Errorf("schema %q", env.Schema))
	}
	var task schema.RecommendTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("undecodable recommendation build", err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	defer keepAlive(ctx, m)()
	last := b.MaxDeliver > 0 && m.Attempt() >= uint64(b.MaxDeliver)
	err := b.Build(ctx, task.Task, last)
	tracing.RecordError(span, err)
	return err
}

// Build has the model choose among the question's candidates and writes
// the picks. A failed ranking fails the build, unless last is set: then the
// candidates go out in score order with no reason, so a collection is never
// empty because the model could not be asked.
func (b *Builder) Build(ctx context.Context, task recommend.Task, last bool) error {
	log := logging.FromContext(ctx).With("collection", task.Namespace+"/"+task.Name)
	m, name := b.asker(task)
	out := recommend.Picks{Collection: task.Collection, BuiltAt: b.clock().Now().UTC(), Model: name, Inputs: task.Inputs}
	picks, err := b.rank(ctx, m, task.Ask)
	outcome := "ranked"
	switch {
	case err == nil:
	case ctx.Err() != nil:
		return ctx.Err()
	case last || errors.Is(err, llm.ErrRefused):
		log.WarnContext(ctx, "recommend: the model could not rank; keeping the candidates in score order", "err", err)
		picks, out.Model, outcome = recommend.Fallback(task.Ask), "", "fallback"
	default:
		metrics.RecommendBuildsTotal.WithLabelValues("failed").Inc()
		return fmt.Errorf("recommend: rank for %s/%s: %w", task.Namespace, task.Name, err)
	}
	out.Picks = picks
	data, err := json.Marshal(out)
	if err == nil {
		_, err = b.KV.Put(ctx, task.Collection, data)
	}
	if err != nil {
		metrics.RecommendBuildsTotal.WithLabelValues("failed").Inc()
		return fmt.Errorf("recommend: write the picks for %s/%s: %w", task.Namespace, task.Name, err)
	}
	metrics.RecommendBuildsTotal.WithLabelValues(outcome).Inc()
	log.InfoContext(ctx, "recommend: picks written", "picks", len(out.Picks), "outcome", outcome)
	return nil
}

// asker is the model task names, else the default.
func (b *Builder) asker(task recommend.Task) (recommend.Asker, string) {
	if b.NewModel == nil || (task.URL == "" && task.Model == "") {
		return b.Model, b.ModelName
	}
	url, name := task.URL, task.Model
	if url == "" {
		url = b.URL
	}
	if name == "" {
		name = b.ModelName
	}
	return b.NewModel(url, name), name
}

func (b *Builder) rank(ctx context.Context, m recommend.Asker, a recommend.Ask) ([]recommend.Pick, error) {
	if len(a.Candidates) == 0 {
		return nil, nil
	}
	if b.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, b.Timeout)
		defer cancel()
	}
	began := b.clock().Now()
	picks, err := recommend.Choose(ctx, m, a)
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	metrics.RecommendLLMSeconds.WithLabelValues(outcome).Observe(b.clock().Since(began).Seconds())
	return picks, err
}

func (b *Builder) clock() clockwork.Clock {
	if b.Clock == nil {
		return clockwork.NewRealClock()
	}
	return b.Clock
}

// keepAlive heartbeats m until the returned stop is called.
func keepAlive(ctx context.Context, m events.Message) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(heartbeat)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := m.InProgress(ctx); err != nil && ctx.Err() == nil {
					logging.FromContext(ctx).WarnContext(ctx, "recommend: heartbeat failed", "err", err)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
