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

// Package agent is the recommend domain (spec 2026-12-16): it takes one
// person's candidates from the manager's pass, asks the model to choose and
// explain among them, and writes the picks to clustarr-recommend under the
// person's account.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// Builder ranks one person's candidates and writes their picks.
type Builder struct {
	// KV is clustarr-recommend; the builder is its only writer.
	KV events.KV
	// Model asks the model; ModelName is what the picks record as their
	// ranker.
	Model     recommend.Asker
	ModelName string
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

// Build ranks each shelf's candidates and writes the picks. A failed
// ranking fails the build, unless last is set: then that shelf's candidates
// go out in score order with no reason, so a page is never empty because
// the model could not be asked.
func (b *Builder) Build(ctx context.Context, task recommend.Task, last bool) error {
	log := logging.FromContext(ctx)
	out := recommend.Picks{Account: task.Account, Username: task.Username, BuiltAt: b.clock().Now().UTC(), Model: b.ModelName, Inputs: task.Inputs}
	fellBack := false
	for _, shelf := range recommend.Shelves {
		picks, err := b.rank(ctx, task, shelf)
		switch {
		case err == nil:
		case ctx.Err() != nil:
			return ctx.Err()
		case last || errors.Is(err, llm.ErrRefused):
			log.WarnContext(ctx, "recommend: the model could not rank; keeping the candidates in score order",
				"account", task.Account, "kind", shelf.Kind, "inLibrary", shelf.InLibrary, "err", err)
			picks, fellBack = recommend.Fallback(task, shelf), true
		default:
			metrics.RecommendBuildsTotal.WithLabelValues("failed").Inc()
			return fmt.Errorf("recommend: rank %s (in the library: %t) for %d: %w", shelf.Kind, shelf.InLibrary, task.Account, err)
		}
		out.Picks = append(out.Picks, picks...)
	}
	if fellBack {
		out.Model = ""
	}
	data, err := json.Marshal(out)
	if err == nil {
		_, err = b.KV.Put(ctx, recommend.AccountKey(task.Account), data)
	}
	if err != nil {
		metrics.RecommendBuildsTotal.WithLabelValues("failed").Inc()
		return fmt.Errorf("recommend: write the picks for %d: %w", task.Account, err)
	}
	outcome := "ranked"
	if fellBack {
		outcome = "fallback"
	}
	metrics.RecommendBuildsTotal.WithLabelValues(outcome).Inc()
	log.InfoContext(ctx, "recommend: picks written", "account", task.Account, "picks", len(out.Picks), "outcome", outcome)
	return nil
}

func (b *Builder) rank(ctx context.Context, task recommend.Task, shelf recommend.Shelf) ([]recommend.Pick, error) {
	if !slices.ContainsFunc(task.Candidates, func(c recommend.Candidate) bool { return shelf.Holds(c.Kind, c.InLibrary) }) {
		return nil, nil
	}
	if b.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, b.Timeout)
		defer cancel()
	}
	began := b.clock().Now()
	picks, err := recommend.Rank(ctx, b.Model, task, shelf)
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
