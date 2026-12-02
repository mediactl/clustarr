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
	"errors"
	"fmt"
	"sort"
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
// leader-only runnable. Each start of a kind takes a new term (the epoch
// that fences any earlier writer, B2b); an index whose extractor's version
// changed is emptied and rebuilt alone, the others caught up by version
// from where the rows are indexed through; the rows of objects gone
// meanwhile are dropped; then the kind is Ready and the feed followed from
// the head read before the catch-up.
type Indexer struct {
	Store  *library.Store
	Scheme *runtime.Scheme
	// Registry is the indexes; nil is Default.
	Registry *Registry
	// Poll is the feed's fallback read; zero is the store's default.
	Poll time.Duration

	mu      sync.Mutex
	ready   map[schema.GroupVersionKind]chan struct{}
	through map[schema.GroupVersionKind]*watermark
}

// watermark is how far this process's indexer has written a kind's index
// rows: every change at or below seq is indexed. changed is closed and
// replaced at each advance.
type watermark struct {
	seq     int64
	changed chan struct{}
	// following is whether this indexer is writing the kind's rows: from
	// its start until its follow ends (fenced by another indexer, stopped).
	following bool
}

func (ix *Indexer) mark(gvk schema.GroupVersionKind) *watermark {
	if ix.through == nil {
		ix.through = map[schema.GroupVersionKind]*watermark{}
	}
	w := ix.through[gvk]
	if w == nil {
		w = &watermark{changed: make(chan struct{})}
		ix.through[gvk] = w
	}
	return w
}

// advance records that gvk's index rows are written through seq.
func (ix *Indexer) advance(gvk schema.GroupVersionKind, seq int64) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	w := ix.mark(gvk)
	if seq <= w.seq {
		return
	}
	w.seq = seq
	close(w.changed)
	w.changed = make(chan struct{})
}

// following records whether this indexer is writing gvk's rows.
func (ix *Indexer) setFollowing(gvk schema.GroupVersionKind, on bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	w := ix.mark(gvk)
	w.following = on
	close(w.changed) // a waiter re-reads whether to wait at all
	w.changed = make(chan struct{})
}

// WaitThrough waits until gvk's index rows are written through seq, at most
// timeout, and reports whether they are (the architect's H1 on the ADR-0025
// batch: a feed source delivers a window once the index holds it). A kind
// this indexer keeps no index of, or is not writing -- not yet started, or
// fenced by another indexer -- is not waited for: nothing of this process
// would move its rows.
func (ix *Indexer) WaitThrough(ctx context.Context, gvk schema.GroupVersionKind, seq int64, timeout time.Duration) bool {
	if len(ix.registry().Registered(gvk)) == 0 {
		return true
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		ix.mu.Lock()
		w := ix.mark(gvk)
		at, changed, following := w.seq, w.changed, w.following
		ix.mu.Unlock()
		if at >= seq || !following {
			return true
		}
		select {
		case <-changed:
		case <-deadline.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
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
// follows the feed until ctx ends or another indexer takes the kind over.
func (ix *Indexer) run(ctx context.Context, gvk schema.GroupVersionKind, sch *library.Schema, ready chan struct{}) {
	log := logging.FromContext(ctx)
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var term started
	for {
		var err error
		if term, err = ix.start(ctx, gvk, sch); err == nil {
			break
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, library.ErrIndexFenced) {
			log.Info("another indexer holds the kind's index rows", "kind", gvk.Kind)
			return
		}
		log.Error("the index could not catch up; it is tried again", "kind", gvk.Kind, "err", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	metrics.LibraryFeedCatchups.WithLabelValues(gvk.Kind, consumer, "start").Inc()
	log.Info("the index caught up", "kind", gvk.Kind, "rows", term.rows, "head", term.head)
	ix.advance(gvk, term.head)
	ix.setFollowing(gvk, true)
	defer ix.setFollowing(gvk, false)
	close(ready)
	fns := ix.registry().Registered(gvk)
	epoch := term.epoch
	var behind time.Time
	lag := metrics.LibraryIndexLag.WithLabelValues(gvk.Kind)
	fenced := func(err error) error {
		if errors.Is(err, library.ErrIndexFenced) {
			log.Info("another indexer took the kind's index rows over", "kind", gvk.Kind)
			stop()
		}
		return err
	}
	follower := &libfeed.Follower{
		Store: ix.Store, Schema: sch, Poll: ix.Poll, Consumer: consumer,
		Handle: func(ctx context.Context, changes []library.Change, next int64) error {
			if behind.IsZero() {
				behind = time.Now()
			}
			lag.Set(time.Since(behind).Seconds())
			rows := make([]library.IndexRow, 0, len(changes))
			for _, c := range changes {
				if c.Op == 'D' {
					rows = append(rows, library.IndexRow{Namespace: c.Namespace, Name: c.Name, Version: c.Version, Gone: true})
					continue
				}
				row, err := ix.indexRow(gvk, fns, c.Raw)
				if err != nil {
					return err
				}
				rows = append(rows, row)
			}
			if err := fenced(ix.put(ctx, sch, epoch, rows, nil, next)); err != nil {
				return err
			}
			ix.advance(gvk, next)
			return nil
		},
		Expired: func(ctx context.Context) (int64, error) {
			t, err := ix.start(ctx, gvk, sch)
			if err != nil {
				return 0, fenced(err)
			}
			epoch = t.epoch
			log.Info("the index caught up past the feed's trim", "kind", gvk.Kind, "rows", t.rows)
			ix.advance(gvk, t.head)
			return t.head, nil
		},
		Idle: func() {
			behind = time.Time{}
			lag.Set(0)
		},
	}
	follower.Run(ctx, term.head)
}

// consumer is the indexer's name in the feed's catch-up count.
const consumer = "index"

// started is a start's outcome: the head the feed is followed from, the
// term's epoch, and the rows the catch-up wrote.
type started struct {
	head, epoch int64
	rows        int
}

// start brings the kind's rows up to its table under a new term: an index
// whose extractor's version changed (or whose last rebuild did not finish)
// is emptied, the others keep their rows; every index is caught up by
// version from where the rows are indexed through; the changed ones are
// then rebuilt alone from the first version; the rows of objects gone
// meanwhile are dropped. It answers the head read before the catch-up,
// from which the feed is followed.
func (ix *Indexer) start(ctx context.Context, gvk schema.GroupVersionKind, sch *library.Schema) (started, error) {
	reg := ix.registry()
	term, err := ix.Store.IndexStart(ctx, sch)
	if err != nil {
		return started{}, err
	}
	want := reg.Versions(gvk)
	changed := map[string]int{}
	for name, v := range want {
		if st, ok := term.Versions[name]; !ok || st.Version != v || st.Rebuilding {
			changed[name] = v
		}
	}
	var gone []string
	for name := range term.Versions {
		if _, ok := want[name]; !ok {
			gone = append(gone, name)
		}
	}
	if len(changed)+len(gone) > 0 {
		if err := ix.Store.ResetIndexes(ctx, sch, term.Epoch, changed, gone); err != nil {
			return started{}, err
		}
	}
	head, err := ix.Store.Head(ctx, sch)
	if err != nil {
		return started{}, err
	}
	fns := reg.Registered(gvk)
	rows, err := ix.catchUp(ctx, gvk, sch, term.Epoch, fns, term.Indexed, nil)
	if err != nil {
		return started{}, err
	}
	if len(changed) > 0 {
		began := time.Now()
		only := make([]string, 0, len(changed))
		subset := map[string]Func{}
		for name := range changed {
			only = append(only, name)
			subset[name] = fns[name]
		}
		sort.Strings(only)
		rebuilt, err := ix.catchUp(ctx, gvk, sch, term.Epoch, subset, 0, only)
		if err != nil {
			return started{}, err
		}
		if err := ix.Store.IndexesBuilt(ctx, sch, term.Epoch, only); err != nil {
			return started{}, err
		}
		took := time.Since(began)
		metrics.LibraryIndexRebuildSeconds.WithLabelValues(gvk.Kind).Set(took.Seconds())
		logging.FromContext(ctx).Info("rebuilt the kind's changed indexes", "kind", gvk.Kind, "indexes", only, "rows", rebuilt, "took", took)
		rows += rebuilt
	}
	if err := ix.Store.IndexOrphans(ctx, sch); err != nil {
		return started{}, err
	}
	return started{head: head, epoch: term.Epoch, rows: rows}, nil
}

// catchUp writes the rows of every object whose version is above from, in
// pages, under fns: all of the kind's indexes, or (only set) a rebuild of
// those alone, which moves nothing forward.
func (ix *Indexer) catchUp(ctx context.Context, gvk schema.GroupVersionKind, sch *library.Schema, epoch int64, fns map[string]Func, from int64, only []string) (int, error) {
	n := 0
	for {
		page, err := ix.Store.RowsSince(ctx, sch, from, catchUpPage)
		if err != nil {
			return n, err
		}
		if len(page) == 0 {
			return n, nil
		}
		rows := make([]library.IndexRow, 0, len(page))
		for _, raw := range page {
			row, err := ix.indexRow(gvk, fns, raw)
			if err != nil {
				return n, err
			}
			rows = append(rows, row)
		}
		from = page[len(page)-1].Version
		through := from
		if only != nil {
			through = 0
		}
		if err := ix.put(ctx, sch, epoch, rows, only, through); err != nil {
			return n, err
		}
		n += len(rows)
		if len(page) < catchUpPage {
			return n, nil
		}
	}
}

func (ix *Indexer) put(ctx context.Context, sch *library.Schema, epoch int64, rows []library.IndexRow, only []string, through int64) error {
	if err := ix.Store.PutIndex(ctx, sch, epoch, rows, only, through); err != nil {
		return err
	}
	metrics.LibraryIndexRowsWritten.WithLabelValues(sch.GVK.Kind).Add(float64(len(rows)))
	return nil
}

// indexRow is one object's values under every index of fns, decoded into
// its Go type as an informer's index saw it, at the object's version.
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
		return library.IndexRow{}, fmt.Errorf("libindex: decode %s %s/%s at %d: %w", gvk.Kind, raw.Namespace, raw.Name, raw.Version, err)
	}
	row := library.IndexRow{Namespace: raw.Namespace, Name: raw.Name, Version: raw.Version, Values: map[string][]string{}}
	for name, fn := range fns {
		row.Values[name] = fn(obj)
	}
	return row, nil
}
