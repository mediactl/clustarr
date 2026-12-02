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
	"fmt"

	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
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
	return nil
}
