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

package library

import (
	"context"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// FeedBarrier orders a feed source's delivery after what the process's
// reads depend on (the architect's H1 on the ADR-0025 batch): before a
// source hands on a window of changes ending at next, the barrier makes
// the byte cache drop each changed object and waits for the leader's
// indexer to have indexed through next, so a pass a change woke reads that
// change -- the order an informer kept by updating its store and indexes
// before calling a handler.
type FeedBarrier func(ctx context.Context, sch *Schema, changes []Change, next int64)

// hooks are what the manager's wiring tells the store's readers.
type hooks struct {
	mu      sync.RWMutex
	barrier FeedBarrier
	ready   func(schema.GroupVersionKind) <-chan struct{}
}

func (s *Store) hooks() *hooks { return &s.order }

// SetFeedBarrier sets the barrier every feed source of the store calls
// before it delivers a window.
func (s *Store) SetFeedBarrier(b FeedBarrier) {
	h := s.hooks()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.barrier = b
}

// Barrier runs the feed barrier, when one is set.
func (s *Store) Barrier(ctx context.Context, sch *Schema, changes []Change, next int64) {
	h := s.hooks()
	h.mu.RLock()
	b := h.barrier
	h.mu.RUnlock()
	if b != nil {
		b(ctx, sch, changes, next)
	}
}

// SetIndexReady sets where a reader of an index learns that this
// process's indexer has caught a kind up: the leader's Ready, nil off the
// leader.
func (s *Store) SetIndexReady(ready func(schema.GroupVersionKind) <-chan struct{}) {
	h := s.hooks()
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ready = ready
}

// IndexReady is the channel closed once this process's indexer has caught
// gvk's index rows up, nil when no indexer of this process says so.
func (s *Store) IndexReady(gvk schema.GroupVersionKind) <-chan struct{} {
	h := s.hooks()
	h.mu.RLock()
	ready := h.ready
	h.mu.RUnlock()
	if ready == nil {
		return nil
	}
	return ready(gvk)
}
