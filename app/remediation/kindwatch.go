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

package remediation

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	toolscache "k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The loop's watch of a kind, as a source of its own (the resumable-
// reconcile design §9, "what a start compares a resource with"). It does
// what the controller's Kind source does -- it asks the cache for the
// kind's informer, hands it the kind's one handler (watchMux) and has the
// controller wait until that handler has been handed the informer's whole
// initial list -- and keeps the handler's registration, which the
// controller's own source keeps to itself. The start's reckoning reads it:
// a resource's version at a start is the one this handler was handed in
// its initial list, and the reckoning may compare a kind only once the
// handler has dealt with all of it. Compared with a second list made at
// reckoning time, a resource this manager's own controller had written
// since (a RootFolder's free space, rewritten as its controller starts)
// read as changed while no manager ran, and was replayed to every file
// under it (talos, set 12's start, 2026-11-28).

// kindWatch is one kind's watch.
type kindWatch struct {
	cache cache.Cache
	mux   *watchMux
	// lib feeds a library kind from its change feed (E2); the cache holds
	// none.
	lib *library.Store
	// from, when set, is the floor the feed is followed from
	// (watches.floors); nil follows it from its head.
	from *int64

	mu sync.Mutex
	// reg is the handler's registration with the informer, once made: it
	// says whether the handler has dealt with the whole initial list.
	reg interface{ HasSynced() bool }
	// started carries what Start's goroutine ended with: nil once the
	// handler has been handed the whole initial list.
	started chan error
	cancel  func()
}

// informerRetry is how often the informer is asked for again while the
// cache cannot give it (the controller's own source's rhythm).
const informerRetry = 10 * time.Second

// Start registers the kind's handler with its informer. It returns at
// once; WaitForSync waits for the initial list.
func (k *kindWatch) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	if k.mux != nil && k.mux.row {
		if k.lib == nil {
			return fmt.Errorf("remediation: the library kind %s has no store to follow its feed from", k.mux.kind)
		}
		return k.startFeed(ctx, q)
	}
	if k.cache == nil || k.mux == nil {
		return errors.New("remediation: a kind's watch needs a cache and a handler")
	}
	ctx, k.cancel = context.WithCancel(ctx)
	k.started = make(chan error, 1) // buffered: Start's goroutine never waits for WaitForSync
	go func() {
		log := logging.FromContext(logging.Subsystem(ctx, "remediation"))
		var (
			inf     cache.Informer
			lastErr error
		)
		// The cache blocks here until the informer has listed, or says why
		// it cannot have one (a CRD not installed yet): asked again.
		if err := wait.PollUntilContextCancel(ctx, informerRetry, true, func(ctx context.Context) (bool, error) {
			if inf, lastErr = k.cache.GetInformer(ctx, k.mux.obj); lastErr != nil {
				log.Error("remediation: the cache has no informer for a watched kind; asked again", "kind", k.mux.kind, "err", lastErr)
				return false, nil
			}
			return true, nil
		}); err != nil {
			if lastErr != nil {
				err = fmt.Errorf("remediation: no informer for %s: %w", k.mux.kind, lastErr)
			}
			k.started <- err
			return
		}
		reg, err := inf.AddEventHandler(&muxEvents{ctx: ctx, mux: k.mux, q: q})
		if err != nil {
			k.started <- err
			return
		}
		k.mu.Lock()
		k.reg = reg
		k.mu.Unlock()
		if !k.cache.WaitForCacheSync(ctx) {
			k.started <- errors.New("remediation: the cache did not sync")
			return
		}
		if !toolscache.WaitForCacheSync(ctx.Done(), reg.HasSynced) {
			k.started <- fmt.Errorf("remediation: the watch of %s was not handed its initial list", k.mux.kind)
			return
		}
		close(k.started)
	}()
	return nil
}

// WaitForSync returns once the kind's handler has been handed the
// informer's whole initial list: the controller starts no worker before.
func (k *kindWatch) WaitForSync(ctx context.Context) error {
	select {
	case err := <-k.started:
		return err
	case <-ctx.Done():
		k.cancel()
		if errors.Is(ctx.Err(), context.Canceled) {
			return nil
		}
		return fmt.Errorf("remediation: timed out waiting for the initial list of %s", k.mux.kind)
	}
}

// String names the watch as the controller's own source names one.
func (k *kindWatch) String() string { return fmt.Sprintf("kind source: %T", k.mux.obj) }

// listed reports that the kind's handler has dealt with every object of
// the informer's initial list.
func (k *kindWatch) listed() bool {
	k.mu.Lock()
	reg := k.reg
	k.mu.Unlock()
	return reg != nil && reg.HasSynced()
}

// muxEvents hands an informer's events to a kind's handler, as the
// controller's own source hands them to a handler: the object as the
// event carried it, a delete's tombstone opened.
type muxEvents struct {
	ctx context.Context
	mux *watchMux
	q   workqueue.TypedRateLimitingInterface[Key]
}

func (e *muxEvents) OnAdd(obj any, isInInitialList bool) {
	o, ok := obj.(client.Object)
	if !ok {
		e.unreadable("add", obj)
		return
	}
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: o, IsInInitialList: isInInitialList}, e.q)
}

func (e *muxEvents) OnUpdate(oldObj, newObj any) {
	old, ok := oldObj.(client.Object)
	if !ok {
		e.unreadable("update", oldObj)
		return
	}
	nw, ok := newObj.(client.Object)
	if !ok {
		e.unreadable("update", newObj)
		return
	}
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: old, ObjectNew: nw}, e.q)
}

func (e *muxEvents) OnDelete(obj any) {
	d := event.TypedDeleteEvent[client.Object]{}
	if _, ok := obj.(client.Object); !ok {
		// The watch missed the delete and learned of it from a later list:
		// the object is as it was last seen.
		tombstone, ok := obj.(toolscache.DeletedFinalStateUnknown)
		if !ok {
			e.unreadable("delete", obj)
			return
		}
		d.DeleteStateUnknown = true
		obj = tombstone.Obj
	}
	o, ok := obj.(client.Object)
	if !ok {
		e.unreadable("delete", obj)
		return
	}
	d.Object = o
	ctx, cancel := context.WithCancel(e.ctx)
	defer cancel()
	e.mux.Delete(ctx, d, e.q)
}

func (e *muxEvents) unreadable(what string, obj any) {
	logging.FromContext(logging.Subsystem(e.ctx, "remediation")).Error("remediation: a watch event carried no object", "event", what, "kind", e.mux.kind, "type", fmt.Sprintf("%T", obj))
}

// startFeed watches a library kind through its change feed (E2): from the
// head, with no initial list of events -- what changed while no manager ran
// is the start's plan's. The source seeds its projections from the rows that
// exist, waking nothing, so a row's first change after the start is a diff
// like any other. Every source answers from its projections. The kind
// counts as listed, and the watch as synced, at once.
func (k *kindWatch) startFeed(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	var projs []libfeed.Projection
	seen := map[string]bool{}
	for _, s := range k.mux.subs {
		if s.feedErr != nil {
			return s.feedErr
		}
		for _, p := range s.projections {
			if !seen[p.Name] {
				seen[p.Name] = true
				projs = append(projs, p)
			}
		}
	}
	sch := k.lib.Schemas().For(catalogv1alpha1.GroupVersion.WithKind(k.mux.kind))
	if sch == nil {
		return fmt.Errorf("remediation: %s is no library kind", k.mux.kind)
	}
	opts := libfeed.SourceOptions[Key]{
		Store: k.lib, Schema: sch, Consumer: "loop", Projections: projs,
		New:    func() client.Object { return k.mux.obj.DeepCopyObject().(client.Object) },
		Handle: k.mux.feedEvent,
	}
	if k.from != nil {
		floor := *k.from
		opts.From = func(context.Context) (int64, bool, error) { return floor, true, nil }
	}
	src := libfeed.Source(opts)
	if err := src.Start(ctx, q); err != nil {
		return err
	}
	k.mux.w.listedFeed(k.mux.src)
	k.mu.Lock()
	k.reg = feedSynced{}
	k.mu.Unlock()
	k.started = make(chan error)
	close(k.started)
	return nil
}

// feedSynced is a feed's registration: synced from its start.
type feedSynced struct{}

func (feedSynced) HasSynced() bool { return true }
