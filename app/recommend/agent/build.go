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

// Package agent is the recommend domain (the recommender design,
// 2026-12-16): it hosts clustarr-media, the MCP server, and runs a person's
// turn with the model through the harness (§7), answering in
// clustarr-recommend under each collection's UID; a second consumer settles
// a person's pools, Up next and panels with no model (settle.go).
package agent

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/recommend/harness"
)

// Turns runs a person's turns, one at a time, as the model does.
type Turns struct {
	Harness *harness.Harness
	// MaxDeliver is the consumer's: the last delivery tops the shelf up
	// rather than failing (§9).
	MaxDeliver int

	mu sync.Mutex
}

// heartbeat is how often a turn in hand tells the bus it is: a third of
// the consumer's AckWait.
const heartbeat = 20 * time.Second

// Handle is the consumer's handler.
func (t *Turns) Handle(ctx context.Context, m events.Message) error {
	ctx, span := tracing.Start(logging.Subsystem(ctx, "recommend.agent"), "recommend.agent.Handle")
	defer span.End()
	env := m.Envelope()
	if env.Schema != (schema.RecommendTurnTask{}).Schema() {
		// The earlier engine's collection question (catalog.RecommendTask)
		// is retired: no one publishes it, and a turn answers instead.
		return events.Discard("not a recommendation turn", fmt.Errorf("schema %q", env.Schema))
	}
	var task schema.RecommendTurnTask
	if err := schema.Decode(env.Schema, env.Data, &task); err != nil {
		return events.Discard("undecodable recommendation turn", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	defer keepAlive(ctx, m)()
	last := t.MaxDeliver > 0 && m.Attempt() >= uint64(t.MaxDeliver)
	err := t.Harness.Run(ctx, task.Turn, last)
	tracing.RecordError(span, err)
	return err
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
