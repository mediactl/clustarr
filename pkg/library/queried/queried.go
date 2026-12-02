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

// Package queried wires the manager's queried reads of the library kinds
// (the ADR-0025 batch, E4-E6): its client's Query, and the leader's indexer
// and byte cache feeds it reads by. Only cmd/manager links it (R9: its
// runnables are leader-only); the test managers of test/librarytest build
// the same wiring.
package queried

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// New is the manager's Query (the ADR-0025 batch, E4): a byte cache of
// cacheBytes and the indexes registered with libindex.Default. Set it on
// the wiring before Apply, and add what it reads by with Add once
// the manager is built.
func New(cacheBytes int64) *library.Query {
	return &library.Query{
		Bytes: bytecache.New(cacheBytes),
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := libindex.Registered(gvk)[name]
			return fn, ok
		},
	}
}

// Add adds what a Query reads by to mgr. The leader keeps the
// library's index tables from each kind's feed with the extractors the
// controllers register (B2/B3), and the client answers a MatchingFields on
// a library kind from them: on the leader once its indexer has caught the
// kind up, off it once the index is usable. The byte cache of the client's
// Gets is kept by every kind's feed, which the leader alone follows; a
// replica that does not reads the store at every Get (its kinds are never
// armed).
func Add(mgr ctrl.Manager, store *library.Store, query *library.Query) error {
	indexer := &libindex.Indexer{Store: store, Scheme: mgr.GetScheme()}
	if err := mgr.Add(indexer); err != nil {
		return fmt.Errorf("add the library's indexer: %w", err)
	}
	elected := mgr.Elected()
	query.Ready = func(gvk schema.GroupVersionKind) <-chan struct{} {
		select {
		case <-elected:
			return indexer.Ready(gvk)
		default:
			return nil
		}
	}
	if err := mgr.Add(k8s.LeaderOnly((&libfeed.Invalidator{Store: store, Cache: query.Bytes}).Start)); err != nil {
		return fmt.Errorf("add the byte cache's feeds: %w", err)
	}
	indexed := func(ctx context.Context, gvk schema.GroupVersionKind, seq int64) bool {
		select {
		case <-elected:
			return indexer.WaitThrough(ctx, gvk, seq, BarrierWait)
		default:
			return true // off the leader no indexer of this process writes the rows
		}
	}
	query.Indexed = indexed
	store.SetIndexReady(query.Ready)
	store.SetFeedBarrier(Barrier(query.Bytes, func(ctx context.Context, sch *library.Schema, next int64) bool {
		return indexed(ctx, sch.GVK, next)
	}))
	return nil
}

// BarrierWait bounds how long a feed source's window waits for the
// leader's indexer (H1).
const BarrierWait = 5 * time.Second

// Barrier is the manager's feed barrier (the architect's H1 on the
// ADR-0025 batch): a source's window first drops each changed object from
// the byte cache -- the invalidator does the same, later; twice is
// harmless -- then waits for the indexer to have indexed through the
// window, so the pass it wakes reads the change by key and by index. A
// wait that reaches its bound delivers anyway and is counted.
func Barrier(bytes *bytecache.Cache, indexed func(ctx context.Context, sch *library.Schema, next int64) bool) library.FeedBarrier {
	return func(ctx context.Context, sch *library.Schema, changes []library.Change, next int64) {
		kind := sch.GVK.Kind
		if bytes != nil {
			for _, c := range changes {
				version := c.Version
				if c.Op == 'D' {
					version = bytecache.Deleted
				}
				bytes.Invalidate(kind, c.Namespace, c.Name, version)
			}
		}
		if indexed != nil && !indexed(ctx, sch, next) && ctx.Err() == nil {
			metrics.LibraryFeedIndexWaitTimeouts.WithLabelValues(kind).Inc()
		}
	}
}
