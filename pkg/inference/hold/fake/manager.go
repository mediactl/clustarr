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

// Package fake plays the manager's model controller for tests of what
// holds a model: it counts the holds on the bus and answers them in the
// model's state.
package fake

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/jonboulle/clockwork"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference"
)

// Manager is one served model's.
type Manager struct {
	t      testing.TB
	bus    events.Bus
	states events.KV
	name   string

	mu     sync.Mutex
	phase  string
	reason string
	url    string
	holds  map[string]schema.ModelHold
	// taken is every hold there was, by the order it came.
	taken []schema.ModelHold
}

// New serves the model name in Namespace over a bus of its own, answering
// each hold with phase.
func New(tb testing.TB, name, url, phase string) *Manager {
	tb.Helper()
	bus := membus.New(clockwork.NewRealClock())
	if err := bus.Ensure(context.Background(), events.Default()); err != nil {
		tb.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	tb.Cleanup(func() { cancel(); _ = bus.Close() })
	m := &Manager{t: tb, bus: bus, states: bus.KV(events.BucketModels), name: name, phase: phase, url: url, holds: map[string]schema.ModelHold{}}
	ch, err := bus.KV(events.BucketProgress).Watch(ctx, events.HoldPrefix+">")
	if err != nil {
		tb.Fatal(err)
	}
	m.Say(phase, "")
	go func() {
		for e := range ch {
			m.mu.Lock()
			if e.Operation == events.KVPut {
				var h schema.ModelHold
				if json.Unmarshal(e.Value, &h) == nil && h.Model == name {
					if _, had := m.holds[e.Key]; !had {
						m.taken = append(m.taken, h)
					}
					m.holds[e.Key] = h
				}
			} else {
				delete(m.holds, e.Key)
			}
			m.write(ctx)
			m.mu.Unlock()
		}
	}()
	return m
}

// Namespace is the one the model is served in.
const Namespace = "models"

// Bus is the bus the model's callers are on.
func (m *Manager) Bus() events.Bus { return m.bus }

// Say has the model be in phase from now on.
func (m *Manager) Say(phase, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.phase, m.reason = phase, reason
	m.write(context.Background())
}

// Held are the holds on the model now, and Taken every one there was.
func (m *Manager) Held() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.holds)
}

// Taken is every hold there was, in the order they came.
func (m *Manager) Taken() []schema.ModelHold {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.taken)
}

func (m *Manager) write(ctx context.Context) {
	st := inference.State{Namespace: Namespace, Name: m.name, Phase: m.phase, Reason: m.reason, URL: m.url}
	for _, h := range m.holds {
		st.Holders = append(st.Holders, h.ID)
	}
	b, err := json.Marshal(st)
	if err != nil {
		m.t.Error(err)
		return
	}
	if _, err := m.states.Put(ctx, inference.StateKey(Namespace, m.name), b); err != nil && ctx.Err() == nil {
		m.t.Logf("fake manager: write the state: %v", err)
	}
}
