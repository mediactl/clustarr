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

// Package ahead wakes a served model before the work that needs it (model
// host design §5.6): the manager, which knows when a piece of work will be
// published, holds the model from Lead before that and publishes the work
// once the model is ready, so no delivery is spent on a model asleep.
package ahead

import (
	"context"
	"errors"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/inference/hold"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

const (
	// DefaultLead is spec.wakeAhead for a Model that carries none.
	DefaultLead = 2 * time.Minute
	// RetryAfter is how long a model that would not wake is left alone: a
	// hold kept on it would keep a pod that fails on its GPU.
	RetryAfter = 15 * time.Minute
)

// Model is one served model, held while work for it is near. It is one
// goroutine's.
type Model struct {
	// Reader reads the Model for its spec.wakeAhead.
	Reader client.Reader
	Holds  *hold.Client
	Name   string
	// Why is shown on the Model's status: no person and no title.
	Why string
	// Now is the clock; nil is time.Now.
	Now func() time.Time

	held  *hold.Hold
	after time.Time
	said  string
}

func (m *Model) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Lead is how long before work the model is to be held.
func (m *Model) Lead(ctx context.Context) time.Duration {
	var o clustarrv1.Model
	key := types.NamespacedName{Namespace: m.Holds.Namespace, Name: m.Name}
	if err := m.Reader.Get(ctx, key, &o); err != nil || o.Spec.WakeAhead == nil {
		return DefaultLead
	}
	return max(0, o.Spec.WakeAhead.Duration)
}

// Ready holds the model and reports whether it answers now. One that failed
// or is set to stay asleep is let go and looked at again after RetryAfter.
func (m *Model) Ready(ctx context.Context) bool {
	if m.held == nil {
		if m.now().Before(m.after) {
			return false
		}
		h, err := m.Holds.Take(ctx, m.Name, m.Why)
		if err != nil {
			m.say(ctx, err.Error())
			return false
		}
		m.held = h
	}
	st, counted, err := m.held.Look(ctx)
	switch {
	case errors.Is(err, hold.ErrUnknown):
		m.giveUp(ctx, err.Error())
	case err != nil:
		m.say(ctx, err.Error())
	case !counted:
	case st.Phase == inference.PhaseReady:
		m.said = ""
		return true
	case st.Phase == inference.PhaseFailed, st.Phase == inference.PhaseAsleep:
		m.giveUp(ctx, st.Reason)
	}
	return false
}

// Idle lets the model go: no work for it is near.
func (m *Model) Idle() {
	if m.held != nil {
		m.held.Release()
		m.held = nil
	}
}

func (m *Model) giveUp(ctx context.Context, why string) {
	m.Idle()
	m.after = m.now().Add(RetryAfter)
	m.say(ctx, why)
}

// say logs why work waits, once a reason.
func (m *Model) say(ctx context.Context, why string) {
	if why != m.said {
		logging.FromContext(ctx).WarnContext(ctx, "work waits for a model that is not up", "model", m.Name, "reason", why)
	}
	m.said = why
}
