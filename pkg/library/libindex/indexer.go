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

package libindex

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// catchUpPage is how many rows a catch-up by version reads at a time.
const catchUpPage = 500

// Indexer keeps each registered kind's index rows from its change feed: a
// leader-only runnable. At its start a kind whose set of indexes changed is
// emptied; then it catches up by version from where its rows are indexed
// through, drops the rows of objects gone meanwhile, is Ready, and follows
// the feed from the head it read before the catch-up.
type Indexer struct {
	Store  *library.Store
	Scheme *runtime.Scheme
	// Registry is the indexes; nil is Default.
	Registry *Registry
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration

	mu    sync.Mutex
	ready map[schema.GroupVersionKind]chan struct{}
}

// NeedLeaderElection: the leader alone writes the index rows.
func (ix *Indexer) NeedLeaderElection() bool { return true }

func (ix *Indexer) registry() *Registry {
	if ix.Registry != nil {
		return ix.Registry
	}
	return Default
}

// Ready is closed once gvk's rows have caught up with its table.
func (ix *Indexer) Ready(gvk schema.GroupVersionKind) <-chan struct{} { return ix.readyChan(gvk) }

func (ix *Indexer) readyChan(gvk schema.GroupVersionKind) chan struct{} {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	if ix.ready == nil {
		ix.ready = map[schema.GroupVersionKind]chan struct{}{}
	}
	if ix.ready[gvk] == nil {
		ix.ready[gvk] = make(chan struct{})
	}
	return ix.ready[gvk]
}

// Start keeps every registered kind's rows until ctx ends.
func (ix *Indexer) Start(ctx context.Context) error {
	ctx = logging.Subsystem(ctx, "library.index")
	var wg sync.WaitGroup
	for _, gvk := range ix.registry().Kinds() {
		sch := ix.Store.Schemas().For(gvk)
		if sch == nil {
			return fmt.Errorf("libindex: %s is no library kind", gvk.Kind)
		}
		ready := ix.readyChan(gvk)
		wg.Add(1)
		go func() {
			defer wg.Done()
			ix.run(ctx, gvk, sch, ready)
		}()
	}
	wg.Wait()
	return nil
}

// run keeps one kind's rows: it retries its start until it succeeds, then
// follows the feed until ctx ends.
func (ix *Indexer) run(ctx context.Context, gvk schema.GroupVersionKind, sch *library.Schema, ready chan struct{}) {
	log := logging.FromContext(ctx)
	var head int64
	for {
		var err error
		if head, err = ix.start(ctx, gvk, sch); err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		log.Error("the index could not catch up; it is tried again", "kind", gvk.Kind, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	close(ready)
	fns := ix.registry().Registered(gvk)
	var behind time.Time
	lag := metrics.LibraryIndexLag.WithLabelValues(gvk.Kind)
	follower := &libfeed.Follower{
		Store: ix.Store, Schema: sch, Poll: ix.Poll,
		Handle: func(ctx context.Context, changes []library.Change, next int64) error {
			if behind.IsZero() {
				behind = time.Now()
			}
			lag.Set(time.Since(behind).Seconds())
			rows := make([]library.IndexRow, 0, len(changes))
			for _, c := range changes {
				if c.Op == 'D' {
					rows = append(rows, library.IndexRow{Namespace: c.Namespace, Name: c.Name, Gone: true})
					continue
				}
				row, err := ix.indexRow(gvk, fns, c.Raw)
				if err != nil {
					return err
				}
				rows = append(rows, row)
			}
			return ix.put(ctx, sch, rows, next)
		},
		Expired: func(ctx context.Context) (int64, error) { return ix.start(ctx, gvk, sch) },
		Idle: func() {
			behind = time.Time{}
			lag.Set(0)
		},
	}
	follower.Run(ctx, head)
}

// start brings the kind's rows up to its table: emptied when its set of
// indexes changed, caught up by version from where they are indexed
// through, the rows of objects gone meanwhile dropped. It answers the head
// read before the catch-up, from which the feed is followed.
func (ix *Indexer) start(ctx context.Context, gvk schema.GroupVersionKind, sch *library.Schema) (int64, error) {
	reg := ix.registry()
	set := reg.SetVersion(gvk)
	stored, indexed, err := ix.Store.IndexState(ctx, sch)
	if err != nil {
		return 0, err
	}
	if stored != set {
		if err := ix.Store.ResetIndex(ctx, sch, set); err != nil {
			return 0, err
		}
		indexed = 0
	}
	head, err := ix.Store.Head(ctx, sch)
	if err != nil {
		return 0, err
	}
	fns := reg.Registered(gvk)
	for {
		page, err := ix.Store.RowsSince(ctx, sch, indexed, catchUpPage)
		if err != nil {
			return 0, err
		}
		if len(page) == 0 {
			break
		}
		rows := make([]library.IndexRow, 0, len(page))
		for _, raw := range page {
			row, err := ix.indexRow(gvk, fns, raw)
			if err != nil {
				return 0, err
			}
			rows = append(rows, row)
		}
		indexed = page[len(page)-1].Version
		if err := ix.put(ctx, sch, rows, indexed); err != nil {
			return 0, err
		}
		if len(page) < catchUpPage {
			break
		}
	}
	if err := ix.Store.IndexOrphans(ctx, sch); err != nil {
		return 0, err
	}
	return head, nil
}

func (ix *Indexer) put(ctx context.Context, sch *library.Schema, rows []library.IndexRow, through int64) error {
	if err := ix.Store.PutIndex(ctx, sch, rows, through); err != nil {
		return err
	}
	metrics.LibraryIndexRowsWritten.WithLabelValues(sch.GVK.Kind).Add(float64(len(rows)))
	return nil
}

// indexRow is one object's values under every index of its kind, decoded
// into its Go type as an informer's index saw it.
func (ix *Indexer) indexRow(gvk schema.GroupVersionKind, fns map[string]Func, raw library.Raw) (library.IndexRow, error) {
	var obj client.Object
	if typed, err := ix.Scheme.New(gvk); err == nil {
		if o, ok := typed.(client.Object); ok {
			obj = o
		}
	}
	if obj == nil {
		obj = &unstructured.Unstructured{}
	}
	if err := json.Unmarshal(raw.Body, obj); err != nil {
		return library.IndexRow{}, fmt.Errorf("libindex: decode %s %s/%s: %w", gvk.Kind, raw.Namespace, raw.Name, err)
	}
	row := library.IndexRow{Namespace: raw.Namespace, Name: raw.Name, Values: map[string][]string{}}
	for name, fn := range fns {
		row.Values[name] = fn(obj)
	}
	return row, nil
}
