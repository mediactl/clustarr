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

// Package ask asks a served model as pkg/llm asks a server: it has the
// model awake for the question (pkg/inference/hold) and takes its address
// from the model's own state. A question is what wakes the model, so a
// caller that finds it has nothing to ask wakes nothing.
package ask

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/llm"
)

const (
	// Linger is how long a model is held after a question: the next of the
	// same piece of work follows within it, and a Model whose
	// spec.sleepAfter is zero is not stopped between the two.
	Linger = 30 * time.Second
	// MaxWait bounds the wait for a model. A wake ends sooner by the
	// Model's own deadline; this is for a manager that does not answer.
	MaxWait = 30 * time.Minute
)

// Models are the served models a process asks, one Model a name.
type Models struct {
	Holds *hold.Client
	// Why is what they are asked for, as the Model's status shows it: no
	// person and no title.
	Why string
	// HTTP asks them; nil is http.DefaultClient.
	HTTP *http.Client

	mu sync.Mutex
	by map[string]*Model
}

// Of is the Model named name.
func (s *Models) Of(name string) *Model {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.by == nil {
		s.by = map[string]*Model{}
	}
	m, ok := s.by[name]
	if !ok {
		m = &Model{Holds: s.Holds, Name: name, Why: s.Why, HTTP: s.HTTP}
		s.by[name] = m
	}
	return m
}

// Model is one served model. Its questions share one hold.
type Model struct {
	Holds     *hold.Client
	Name, Why string
	HTTP      *http.Client
	// Linger and MaxWait override the package's when above zero (tests).
	Linger, MaxWait time.Duration

	mu    sync.Mutex
	held  *hold.Hold
	users int
	idle  *time.Timer
}

// Chat is llm.Client's, of the model once it is awake.
func (m *Model) Chat(ctx context.Context, req llm.Chat) (llm.Answer, error) {
	c, done, err := m.wake(ctx)
	if err != nil {
		return llm.Answer{}, err
	}
	defer done()
	return c.Chat(ctx, req)
}

// JSON is llm.Client's, of the model once it is awake.
func (m *Model) JSON(ctx context.Context, req llm.Request, out any) (llm.Usage, error) {
	c, done, err := m.wake(ctx)
	if err != nil {
		return llm.Usage{}, err
	}
	defer done()
	return c.JSON(ctx, req, out)
}

// wake holds the model and waits for it. A model that does not wake is
// llm.ErrUnavailable, as a server that is down is, and why; the caller's
// own end is its context's error. done ends the use.
func (m *Model) wake(ctx context.Context) (_ *llm.Client, done func(), err error) {
	h, err := m.take(ctx)
	if err != nil {
		return nil, nil, m.unavailable(ctx, err)
	}
	limit := m.MaxWait
	if limit <= 0 {
		limit = MaxWait
	}
	wctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	st, err := h.Wait(wctx)
	if err != nil {
		m.leave(h, 0)
		return nil, nil, m.unavailable(ctx, err)
	}
	linger := m.Linger
	if linger <= 0 {
		linger = Linger
	}
	return &llm.Client{BaseURL: st.URL, Model: m.Name, HTTP: m.HTTP}, func() { m.leave(h, linger) }, nil
}

func (m *Model) unavailable(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: %w", llm.ErrUnavailable, err)
}

// take joins the hold there is, or takes one. It does not end with ctx: the
// hold outlives the question by Linger, and an agent that drains finishes
// what it is asking.
func (m *Model) take(ctx context.Context) (*hold.Hold, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.idle != nil {
		m.idle.Stop()
		m.idle = nil
	}
	if m.held == nil {
		h, err := m.Holds.Take(context.WithoutCancel(ctx), m.Name, m.Why)
		if err != nil {
			return nil, err
		}
		m.held = h
	}
	m.users++
	return m.held, nil
}

// leave ends one use of h, and lets the model go linger after the last.
func (m *Model) leave(h *hold.Hold, linger time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.users--
	if m.users > 0 {
		return
	}
	if linger <= 0 {
		m.held = nil
		h.Release()
		return
	}
	m.idle = time.AfterFunc(linger, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		// A question that came meanwhile has its own end.
		if m.users == 0 && m.held == h {
			m.held, m.idle = nil, nil
			h.Release()
		}
	})
}
