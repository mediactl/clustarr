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

// Package inference is what the manager and an agent share about a served
// model (ADR-0035): its state as the manager's model controller publishes
// it in events.BucketModels, so an agent learns a model's phase and address
// over NATS and reads no resource.
package inference

import (
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/events"
)

// The phases of a State, the Model's own (clustarr.io/v1alpha1 ModelPhase).
const (
	PhaseAsleep = "Asleep"
	PhaseWaking = "Waking"
	PhaseReady  = "Ready"
	PhaseFailed = "Failed"
)

// State is one Model as the manager last decided it: the value at
// StateKey(namespace, name) in events.BucketModels. The key is deleted with
// the Model.
type State struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Generation is the Model's metadata.generation the state was decided
	// from.
	Generation int64 `json:"generation"`
	// Phase is PhaseAsleep, PhaseWaking, PhaseReady or PhaseFailed.
	Phase string `json:"phase"`
	// Reason says why a model that is not Ready is not, in the scheduler's
	// or the container's own words.
	Reason string `json:"reason,omitempty"`
	// URL is the server's root, without /v1. It answers only in PhaseReady.
	URL string `json:"url"`
	// ContextTokens is the context the engine gives the model; zero is the
	// engine's own default.
	ContextTokens int32 `json:"contextTokens,omitempty"`
	// Since is when the model entered Phase.
	Since time.Time `json:"since"`
	// Holders are the ids of the holds the manager had counted when it
	// decided Phase, sorted. A caller believes a Ready record only when it
	// names its own hold: one written before that may be of a model the
	// manager is stopping (pkg/inference/hold).
	Holders []string `json:"holders,omitempty"`
}

// Equal reports whether s and o say the same of a model.
func (s State) Equal(o State) bool {
	return s.Namespace == o.Namespace && s.Name == o.Name && s.Generation == o.Generation &&
		s.Phase == o.Phase && s.Reason == o.Reason && s.URL == o.URL &&
		s.ContextTokens == o.ContextTokens && s.Since.Equal(o.Since) &&
		slices.Equal(s.Holders, o.Holders)
}

// StateKey is a Model's key in events.BucketModels: its namespace and name,
// not its UID, since a caller names a model as its configuration does.
func StateKey(namespace, name string) string {
	return events.KVKeyToken(namespace) + "." + events.KVKeyToken(name)
}
