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
	"maps"
	"slices"
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// What woke a pass (ADR-0025, part 11; the resumable-reconcile design
// §3.1). The queue's key is its whole payload, so nothing said why a pass
// ran: a settled half hour on talos passed 2,900 keys to change 650
// (2026-11-28), and a start 63,000 to change 200. Every source is handed
// the queue through a wrapper that notes its name against each key it
// adds, and a pass takes its key's notes as it begins.
//
// A trigger is a source's name as the loop registers it ("S1", "S2'/Movie",
// "S16/clustarr-probes", "own/Series" for a kind's own watch of Series),
// with StartSuffix for an add made from the cache's initial list, or one of
// the three below. The set is closed: the sources are registered in code.
const (
	// TriggerTimer is a pass no source asked for since the key's last
	// pass began: the queue fired an add made with a delay -- a planner's
	// due time, an idle item's wake.
	TriggerTimer = "timer"
	// TriggerRetry is the pass before asking to run again soon: a planner's
	// Again, a conflict, a paced write, a transient fault's backoff.
	TriggerRetry = "retry"
	// TriggerError is the pass before returning an error.
	TriggerError = "error"
	// StartSuffix marks an add a source made from the cache's initial list.
	StartSuffix = "@start"
	// triggerFileItems is the item arm of S1: an item woken by its file.
	triggerFileItems = "S1/items"
	// wakeNotesMax bounds the triggers kept for one key between passes.
	wakeNotesMax = 8
)

// wakeTable is the triggers noted against each key since its last pass
// began, and the retry a pass left for its next. Its size is the queue's:
// a key's entry goes when its pass begins. A nil table notes nothing.
type wakeTable struct {
	mu    sync.Mutex
	now   map[Key][]string
	later map[Key]string
	// queue is the controller's queue, seen at a source's first add;
	// running counts the passes begun and not ended; started is when the
	// first began, which starts the watch for the start to settle.
	queue   workqueue.TypedRateLimitingInterface[Key]
	running int
	started time.Time
	// names is every source name a handler or raw source was tagged with:
	// with StartSuffix and the three non-source triggers, the whole set a
	// pass can be counted under.
	names map[string]struct{}
	// settleQuiet and settlePoll are the quiet that ends a start and how
	// often it is looked for; a test shortens them.
	settleQuiet, settlePoll time.Duration
}

func newWakeTable() *wakeTable {
	return &wakeTable{now: map[Key][]string{}, later: map[Key]string{}, names: map[string]struct{}{}, settleQuiet: 5 * time.Second, settlePoll: time.Second}
}

// named records a source's name as one a pass can be counted under.
func (w *wakeTable) named(name string) {
	w.mu.Lock()
	w.names[name] = struct{}{}
	w.mu.Unlock()
}

// TriggerNames is every source name the loop registered, sorted: what
// clustarr_remediation_passes_total's trigger label can read, beside each
// with StartSuffix and TriggerTimer, TriggerRetry and TriggerError. It is
// complete once SetupWithManager has returned. No name is built from data:
// each is a literal, a bucket's constant or a Go kind's name, and a guard
// test holds the set against a checked-in list.
func (r *Reconciler) TriggerNames() []string {
	if r.wakes == nil {
		return nil
	}
	r.wakes.mu.Lock()
	defer r.wakes.mu.Unlock()
	return slices.Sorted(maps.Keys(r.wakes.names))
}

// done ends the pass take began.
func (w *wakeTable) done() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.running--
	w.mu.Unlock()
}

// settle watches for the start to end: the first settleQuiet with nothing
// queued and no pass running since the first pass began, reported once in
// clustarr_manager_start_settled_seconds. What a start queues with a delay
// (an idle item's wake) is not part of it.
func (w *wakeTable) settle() {
	quiet := time.Duration(0)
	for {
		time.Sleep(w.settlePoll)
		w.mu.Lock()
		busy := w.running > 0 || (w.queue != nil && w.queue.Len() > 0)
		started := w.started
		w.mu.Unlock()
		if busy {
			quiet = 0
			continue
		}
		if quiet += w.settlePoll; quiet >= w.settleQuiet {
			at := time.Now().Add(-quiet)
			metrics.RemediationStartSettledSeconds.WithLabelValues().Set(at.Sub(started).Seconds())
			metrics.RemediationStartSettledTimestamp.WithLabelValues().Set(float64(at.UnixMilli()) / 1000)
			return
		}
	}
}

// note records that trigger asked for k now.
func (w *wakeTable) note(k Key, trigger string) {
	if w == nil {
		return
	}
	metrics.RemediationWakesTotal.WithLabelValues(string(k.Kind), trigger).Inc()
	w.mu.Lock()
	defer w.mu.Unlock()
	ts := w.now[k]
	for _, t := range ts {
		if t == trigger {
			return
		}
	}
	if len(ts) < wakeNotesMax {
		w.now[k] = append(ts, trigger)
	}
}

// delayed counts an add made with a delay: it is a request, but the pass
// it leads to runs when the queue fires it, which nothing here sees, so it
// reads TriggerTimer.
func (w *wakeTable) delayed(k Key, trigger string) {
	if w == nil {
		return
	}
	metrics.RemediationWakesTotal.WithLabelValues(string(k.Kind), trigger).Inc()
}

// requeued records what the pass that just ended left k: TriggerRetry or
// TriggerError, read by k's next pass when no source asked meanwhile.
func (w *wakeTable) requeued(k Key, trigger string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.later[k] = trigger
	w.mu.Unlock()
}

// take is the triggers of the pass of k that begins now, in the order they
// asked, never empty: what the sources noted, else what its last pass left,
// else TriggerTimer.
//
// A note made while k's pass is already running is taken by nobody until
// the queue runs k again, which it does (the add marked it dirty): that
// pass has the note. But one made between the queue handing k out and this
// call is taken by the pass now beginning, and the run the add then causes
// reads TriggerTimer. So the timer's share holds a few passes a source
// caused; a large share is first a source adding to the queue untagged.
func (w *wakeTable) take(k Key) []string {
	if w == nil {
		return []string{TriggerTimer}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running++; w.started.IsZero() {
		w.started = time.Now()
		go w.settle()
	}
	ts, later := w.now[k], w.later[k]
	delete(w.now, k)
	delete(w.later, k)
	switch {
	case len(ts) > 0:
		return ts
	case later != "":
		return []string{later}
	}
	return []string{TriggerTimer}
}

// tag is q for one source: every add through it is noted under trigger.
func (w *wakeTable) tag(q workqueue.TypedRateLimitingInterface[Key], trigger string) workqueue.TypedRateLimitingInterface[Key] {
	if w == nil {
		return q
	}
	w.mu.Lock()
	if w.queue == nil {
		w.queue = q
	}
	w.mu.Unlock()
	if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok {
		return taggedPriorityQueue{PriorityQueue: pq, w: w, trigger: trigger}
	}
	return taggedQueue{TypedRateLimitingInterface: q, w: w, trigger: trigger}
}

// taggedQueue notes a source's adds to a queue with no priorities (a
// test's).
type taggedQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	w       *wakeTable
	trigger string
}

func (q taggedQueue) Add(k Key) {
	q.w.note(k, q.trigger)
	q.TypedRateLimitingInterface.Add(k)
}

func (q taggedQueue) AddAfter(k Key, d time.Duration) {
	if d > 0 {
		q.w.delayed(k, q.trigger)
	} else {
		q.w.note(k, q.trigger)
	}
	q.TypedRateLimitingInterface.AddAfter(k, d)
}

func (q taggedQueue) AddRateLimited(k Key) {
	q.w.note(k, q.trigger)
	q.TypedRateLimitingInterface.AddRateLimited(k)
}

// taggedPriorityQueue notes a source's adds to the controller's queue. It
// is a priorityqueue.PriorityQueue, as the queue it wraps is: the handlers
// and controller-runtime's own wrappers ask for one by type.
type taggedPriorityQueue struct {
	priorityqueue.PriorityQueue[Key]
	w       *wakeTable
	trigger string
}

func (q taggedPriorityQueue) Add(k Key) {
	q.w.note(k, q.trigger)
	q.PriorityQueue.Add(k)
}

func (q taggedPriorityQueue) AddAfter(k Key, d time.Duration) {
	if d > 0 {
		q.w.delayed(k, q.trigger)
	} else {
		q.w.note(k, q.trigger)
	}
	q.PriorityQueue.AddAfter(k, d)
}

func (q taggedPriorityQueue) AddRateLimited(k Key) {
	q.w.note(k, q.trigger)
	q.PriorityQueue.AddRateLimited(k)
}

func (q taggedPriorityQueue) AddWithOpts(o priorityqueue.AddOpts, keys ...Key) {
	for _, k := range keys {
		if o.After > 0 {
			q.w.delayed(k, q.trigger)
		} else {
			q.w.note(k, q.trigger)
		}
	}
	q.PriorityQueue.AddWithOpts(o, keys...)
}

// taggedHandler hands h the queue tagged with its source's name, with
// StartSuffix for the cache's initial list. It adds nothing of its own to
// what h does with the queue.
type taggedHandler struct {
	h    handler.TypedEventHandler[client.Object, Key]
	w    *wakeTable
	name string
}

// tagHandler is h noting name against every key it adds.
func (w *wakeTable) tagHandler(name string, h handler.TypedEventHandler[client.Object, Key]) handler.TypedEventHandler[client.Object, Key] {
	if w == nil {
		return h
	}
	w.named(name)
	return taggedHandler{h: h, w: w, name: name}
}

func (t taggedHandler) Create(ctx context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	name := t.name
	if e.IsInInitialList {
		name += StartSuffix
	}
	t.h.Create(ctx, e, t.w.tag(q, name))
}

func (t taggedHandler) Update(ctx context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	t.h.Update(ctx, e, t.w.tag(q, t.name))
}

func (t taggedHandler) Delete(ctx context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	t.h.Delete(ctx, e, t.w.tag(q, t.name))
}

func (t taggedHandler) Generic(ctx context.Context, e event.TypedGenericEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
	t.h.Generic(ctx, e, t.w.tag(q, t.name))
}

// taggedSource starts a raw source (a records waker, a book's channel) with
// the queue tagged with its name.
type taggedSource struct {
	source.TypedSource[Key]
	w    *wakeTable
	name string
}

func (s taggedSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	return s.TypedSource.Start(ctx, s.w.tag(q, s.name))
}

func (s taggedSource) String() string { return s.name }

// taggedSyncingSource is taggedSource for a source the controller waits on
// before its workers start.
type taggedSyncingSource struct {
	taggedSource
	syncing source.TypedSyncingSource[Key]
}

func (s taggedSyncingSource) WaitForSync(ctx context.Context) error {
	return s.syncing.WaitForSync(ctx)
}

// tagSource is src noting name against every key it adds.
func (w *wakeTable) tagSource(name string, src source.TypedSource[Key]) source.TypedSource[Key] {
	if w == nil {
		return src
	}
	w.named(name)
	tagged := taggedSource{TypedSource: src, w: w, name: name}
	if syncing, ok := src.(source.TypedSyncingSource[Key]); ok {
		return taggedSyncingSource{taggedSource: tagged, syncing: syncing}
	}
	return tagged
}

// triggerKey carries a pass's triggers in its context.
type triggerKey struct{}

func withTriggers(ctx context.Context, ts []string) context.Context {
	return context.WithValue(ctx, triggerKey{}, ts)
}

// Triggers is what woke the pass ctx belongs to, in the order asked; the
// first is clustarr_remediation_passes_total's trigger label.
func Triggers(ctx context.Context) []string {
	if ts, ok := ctx.Value(triggerKey{}).([]string); ok && len(ts) > 0 {
		return ts
	}
	return []string{TriggerTimer}
}
