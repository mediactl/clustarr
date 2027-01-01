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
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/obs/logging"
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
	// TriggerPacer is the pacer's audit lane (C3) and TriggerVersion its
	// version lane; TriggerAudit is its on-demand lane (C9). A pass by any
	// stamps audited_at; an audit-lane pass that writes is drift (C4).
	TriggerPacer = "pacer"
	// TriggerInvariant passes a key a structural invariant found (C4).
	TriggerInvariant = "invariant"
	TriggerVersion   = "version"
	// TriggerDue is the due loader's (C2): a key's due time, read from its
	// progress row. The judge reads it as it reads the timer.
	TriggerDue   = "due"
	TriggerAudit = "audit"
	// TriggerError is the pass before returning an error.
	TriggerError = "error"
	// StartSuffix marks an add a source made from the cache's initial list.
	StartSuffix = "@start"
	// triggerFileItems is the item arm of S1: an item woken by its file.
	triggerFileItems = "S1/items"
	// wakeNotesMax bounds the triggers kept for one key between passes.
	wakeNotesMax = 6
	// wakeTableShrink is the size past which the table, once empty again,
	// is made anew: a Go map keeps the room of its largest size, and a
	// start queues every key.
	wakeTableShrink = 4096
)

// wakeNote is the triggers noted against one key, in the order they asked,
// as indices into the table's names: a start notes four to six triggers
// against each of 63,000 queued keys, which as strings was 15 MB of the
// manager's heap (talos, 2026-11-28).
type wakeNote struct {
	n   uint8
	ids [wakeNotesMax]uint8
}

// wakeTable is the triggers noted against each key since its last pass
// began, and the retry a pass left for its next. Its size is the queue's:
// a key's entry goes when its pass begins. A nil table notes nothing.
type wakeTable struct {
	mu    sync.Mutex
	now   map[Key]wakeNote
	later map[Key]uint8
	// triggers are the trigger strings by index, and index their indices:
	// the registered source names, each with StartSuffix, and the three
	// non-source triggers. peak is the table's largest size since it was
	// last made.
	triggers []string
	index    map[string]uint8
	peak     int
	// The sources' sequences (floors.go): seqs and moreSeqs are what each
	// queued key holds, flying what each running pass took; sources the
	// ordered sources by index; progress the writer, nil for none.
	seqs     map[Key]seqNote
	moreSeqs map[Key][]srcSeq
	flying   map[Key][]srcSeq
	sources  []*floorSource
	srcIndex map[string]uint8
	progress ProgressWriter
	// bucketWakers are the wakers that read each record bucket.
	bucketWakers map[string][]string
	// shadow is this start's reckoning (shadow.go), nil when the loop has
	// nothing to read one from; log the loop's logger, for what is said
	// outside a pass.
	shadow *shadowStart
	log    *slog.Logger
	// passesAll is whether this start passes every key: the caches' first
	// lists wake them all (the start-up pass). It is what lets a settled
	// start lift a kind's cursor that no reckoning opened (settledFloors).
	// Step 2.4 removes the start-up pass: from then it is set only for a
	// start that falls back to one, when the reckoning failed or came too
	// late.
	passesAll bool
	// resources is the custom resources the start's reckoning found in the
	// cache, with the versions it found them at: what a settled start that
	// passed every key writes down as handled (resources.go). live is
	// those a watch event has been dealt with for since, whose handled
	// version is that event's. Both are nil outside a start.
	resources []resourceAt
	live      map[resourceName]struct{}
	// first is each custom resource's version as the loop's own handler
	// was handed it in its initial list: the version a start compares, and
	// not one listed later, which this manager's own controllers may have
	// written since. held is the handled versions of the live events dealt
	// with before the reckoning has read the stored ones: written then,
	// they would be what the reckoning compares against. Both are non-nil
	// from the loop's setup until the reckoning has read the store.
	first map[resourceName]string
	held  map[resourceName]string
	// gone is the objects the reckoning found recorded and no longer
	// there, forgotten once the start has settled.
	gone []resourceName
	// opened is the buckets whose wakers opened at the bucket's end with
	// no cursor to resume from: a settled start that passed every key
	// writes their first (settledFloors).
	opened []bucketOpening
	// reckoned carries the keys the reckoning holds floors for to the
	// source that queues them (reckonSource).
	reckoned chan []Key
	// queue is the controller's queue, seen at a source's first add;
	// running counts the passes begun and not ended; started is when the
	// first began, which starts the watch for the start to settle.
	queue   workqueue.TypedRateLimitingInterface[Key]
	running int
	started time.Time
	// names is every source name a handler or raw source was tagged with:
	// with StartSuffix and the three non-source triggers, the whole set a
	// pass can be counted under. raw is those of them that are raw sources.
	names map[string]struct{}
	raw   map[string]struct{}
	// settleQuiet and settlePoll are the quiet that ends a start and how
	// often it is looked for; a test shortens them.
	settleQuiet, settlePoll time.Duration
	// reportSettled tells the metrics a start that began at started ended at
	// at; a test reads its own table's here, not the process's gauge.
	reportSettled func(started, at time.Time)
	// answers are the live record answers not yet seen taken in
	// (answercheck.go), timed by clock: the passes' own.
	answers map[Key]*answerCheck
	clock   func() time.Time
	// inflight reads the keys with work in flight (D2), nil when the loop
	// has no store to read them from.
	inflight func(ctx context.Context) ([]Key, error)
	// mode is the start's (D1); gate the start gate the records' wakers
	// wait on (D3); planned carries a resumed start's plan to the queue.
	mode    StartMode
	gate    *StartGate
	planned chan map[Key]string
	// feeds says the library kinds are fed by their change feeds (E2): a
	// full start's every key then comes from its plan, not an initial list.
	feeds bool
}

// StartMode is how a manager's start finds its work (--remediation-start;
// the ADR-0025 batch, D1; the resumable-reconcile design's step 2.4).
type StartMode string

const (
	// StartFull is the start-up pass: the caches' first lists wake every
	// key, whatever changed; the shadow judge reckons each start against
	// it, and the start gate opens at once. It is what a settled start
	// stands on when no reckoning accounts for a kind (wakeTable.passesAll).
	StartFull StartMode = "full"
	// StartResume is the start sequence (D3): initial-list events wake
	// nothing, a start's work is what its reckoning names -- the in-flight
	// keys, the owed keys, the floors' replay and the dues -- and the shadow
	// is off. It passes every key only when the reckoning falls back (D5).
	StartResume StartMode = "resume"
)

// ParseStartMode is s as a start mode: full or resume, empty being full.
func ParseStartMode(s string) (StartMode, error) {
	switch m := StartMode(strings.TrimSpace(s)); m {
	case "", StartFull:
		return StartFull, nil
	case StartResume:
		return StartResume, nil
	default:
		return "", fmt.Errorf("start mode %q: must be %s or %s", s, StartFull, StartResume)
	}
}

// PassesAll reports whether a start in m passes every key: a full start
// does; a resumed one only when its reckoning falls back (D5), which sets
// the table's passesAll itself.
func (m StartMode) PassesAll() bool { return m != StartResume }

// moment is the passes' clock (the reconciler's, set as clock), and the
// process's while none was set, as in a table a test builds alone: the
// start's judge times the lease on it, so a pass and the judge read one
// clock (test/guards' clock rule).
func (w *wakeTable) moment() time.Time {
	if w != nil && w.clock != nil {
		return w.clock()
	}
	return time.Now()
}

func newWakeTable() *wakeTable {
	w := &wakeTable{
		now: map[Key]wakeNote{}, later: map[Key]uint8{}, names: map[string]struct{}{}, raw: map[string]struct{}{}, index: map[string]uint8{},
		seqs: map[Key]seqNote{}, moreSeqs: map[Key][]srcSeq{}, flying: map[Key][]srcSeq{}, srcIndex: map[string]uint8{},
		bucketWakers: map[string][]string{},
		settleQuiet:  5 * time.Second, settlePoll: time.Second,
		reportSettled: func(started, at time.Time) {
			metrics.RemediationStartSettledSeconds.WithLabelValues().Set(at.Sub(started).Seconds())
			metrics.RemediationStartSettledTimestamp.WithLabelValues().Set(float64(at.UnixMilli()) / 1000)
		},
		passesAll: StartFull.PassesAll(),
		reckoned:  make(chan []Key, 1),
		planned:   make(chan map[Key]string, 1),
	}
	// Index 0 is the timer's: a note that cannot be indexed reads as it.
	for _, t := range []string{TriggerTimer, TriggerRetry, TriggerError} {
		w.id(t)
	}
	return w
}

// id is trigger's index, given on first sight; w.mu is held, or the table
// is not yet shared. The triggers are a closed set (TriggerNames) well
// under what a byte holds; past that a trigger reads as the timer's.
func (w *wakeTable) id(trigger string) uint8 {
	if i, ok := w.index[trigger]; ok {
		return i
	}
	if len(w.triggers) > 255 {
		return 0
	}
	i := uint8(len(w.triggers)) //nolint:gosec // bounded above
	w.triggers = append(w.triggers, trigger)
	w.index[trigger] = i
	return i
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
			w.settledFloors()
			w.settledResources()
			w.closeShadow()
			w.reportSettled(started, time.Now().Add(-quiet))
			return
		}
	}
}

// wakeAt is what an add carries beside its trigger (floors.go): the
// sequence of the ordered source whose event it answers, whether it is
// owed (asked for by something no floor replays), and where the keys one
// event added are gathered.
type wakeAt struct {
	hasSeq bool
	src    uint8
	seq    int64
	owe    bool
	named  *[]Key
	// requested is when the request a record bucket's live entry answers
	// was made, by the record's own stamp; zero for every other add
	// (livewake.go's R1b).
	requested time.Time
	// windowGrant marks admission's wake of a file it granted a window
	// place (admission.WindowGranted; livewake.go's R1c).
	windowGrant bool
}

// note records that trigger asked for k now.
func (w *wakeTable) note(k Key, trigger string) { w.noteAt(k, trigger, wakeAt{}, false) }

// delayed counts an add made with a delay: it is a request, but the pass
// it leads to runs when the queue fires it, which nothing here sees, so it
// reads TriggerTimer.
func (w *wakeTable) delayed(k Key, trigger string) { w.noteAt(k, trigger, wakeAt{}, true) }

// noteAt records a request for k before its add reaches the queue: the
// trigger (unless the add is delayed), the source's sequence it holds, and
// the owe when nothing replays what asked. The owe is told to the writer
// here, before the add: an add made first lets a pass begin, and end,
// before the owe exists, and nothing would settle it.
func (w *wakeTable) noteAt(k Key, trigger string, at wakeAt, delayed bool) {
	if w == nil {
		return
	}
	w.liveWake(k, trigger, at)
	w.armAnswerCheck(k, trigger, at)
	metrics.RemediationWakesTotal.WithLabelValues(string(k.Kind), trigger).Inc()
	w.mu.Lock()
	if !delayed {
		id, note := w.id(trigger), w.now[k]
		seen := false
		for _, have := range note.ids[:note.n] {
			seen = seen || have == id
		}
		if !seen && note.n < wakeNotesMax {
			note.ids[note.n] = id
			note.n++
			w.now[k] = note
			w.peak = max(w.peak, len(w.now))
		}
	}
	if at.hasSeq {
		w.holdLocked(k, at.src, at.seq)
	}
	progress := w.progress
	w.mu.Unlock()
	if at.named != nil {
		*at.named = append(*at.named, k)
	}
	if at.owe && progress != nil {
		progress.Owe(trigger, k)
	}
}

// requeued records what the pass that just ended left k: TriggerRetry or
// TriggerError, read by k's next pass when no source asked meanwhile.
func (w *wakeTable) requeued(k Key, trigger string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.later[k] = w.id(trigger)
	w.mu.Unlock()
}

// beginSettle begins the settle watch if no pass has begun it: a start
// whose plan queued nothing settles all the same.
func (w *wakeTable) beginSettle() {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.beginSettleLocked()
}

// beginSettleLocked begins the settle watch once, at the start's first
// pass or its empty plan.
func (w *wakeTable) beginSettleLocked() {
	if w.started.IsZero() {
		w.started = time.Now()
		go w.settle()
	}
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
	w.running++
	w.beginSettleLocked()
	note, later := w.now[k], w.later[k]
	delete(w.now, k)
	delete(w.later, k)
	w.takeSeqsLocked(k)
	if len(w.now) == 0 && w.peak > wakeTableShrink {
		w.now, w.peak = map[Key]wakeNote{}, 0
	}
	if note.n == 0 {
		return []string{w.triggers[later]} // index 0, the zero value, is the timer's
	}
	ts := make([]string, note.n)
	for i, id := range note.ids[:note.n] {
		ts[i] = w.triggers[id]
	}
	return ts
}

// tag is q for one source: every add through it is noted under trigger.
func (w *wakeTable) tag(q workqueue.TypedRateLimitingInterface[Key], trigger string) workqueue.TypedRateLimitingInterface[Key] {
	return w.tagAt(q, trigger, wakeAt{})
}

// tagAt is tag for the adds answering one event, or a source whose adds
// are owed.
func (w *wakeTable) tagAt(q workqueue.TypedRateLimitingInterface[Key], trigger string, at wakeAt) workqueue.TypedRateLimitingInterface[Key] {
	if w == nil {
		return q
	}
	w.mu.Lock()
	if w.queue == nil {
		w.queue = q
	}
	w.mu.Unlock()
	if pq, ok := q.(priorityqueue.PriorityQueue[Key]); ok {
		return taggedPriorityQueue{PriorityQueue: pq, w: w, trigger: trigger, at: at}
	}
	return taggedQueue{TypedRateLimitingInterface: q, w: w, trigger: trigger, at: at}
}

// taggedQueue notes a source's adds to a queue with no priorities (a
// test's).
type taggedQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	w       *wakeTable
	trigger string
	at      wakeAt
}

func (q taggedQueue) Add(k Key) {
	q.w.noteAt(k, q.trigger, q.at, false)
	q.TypedRateLimitingInterface.Add(k)
}

func (q taggedQueue) AddAfter(k Key, d time.Duration) {
	q.w.noteAt(k, q.trigger, q.at, d > 0)
	q.TypedRateLimitingInterface.AddAfter(k, d)
}

func (q taggedQueue) AddRateLimited(k Key) {
	q.w.noteAt(k, q.trigger, q.at, false)
	q.TypedRateLimitingInterface.AddRateLimited(k)
}

// taggedPriorityQueue notes a source's adds to the controller's queue. It
// is a priorityqueue.PriorityQueue, as the queue it wraps is: the handlers
// and controller-runtime's own wrappers ask for one by type.
type taggedPriorityQueue struct {
	priorityqueue.PriorityQueue[Key]
	w       *wakeTable
	trigger string
	at      wakeAt
}

func (q taggedPriorityQueue) Add(k Key) {
	q.w.noteAt(k, q.trigger, q.at, false)
	q.PriorityQueue.Add(k)
}

func (q taggedPriorityQueue) AddAfter(k Key, d time.Duration) {
	q.w.noteAt(k, q.trigger, q.at, d > 0)
	q.PriorityQueue.AddAfter(k, d)
}

func (q taggedPriorityQueue) AddRateLimited(k Key) {
	q.w.noteAt(k, q.trigger, q.at, false)
	q.PriorityQueue.AddRateLimited(k)
}

func (q taggedPriorityQueue) AddWithOpts(o priorityqueue.AddOpts, keys ...Key) {
	for _, k := range keys {
		q.w.noteAt(k, q.trigger, q.at, o.After > 0)
	}
	q.PriorityQueue.AddWithOpts(o, keys...)
}

// At is the queue for the adds answering one entry of a record bucket: a
// records waker started with this queue hands every entry to it
// (recordsource.Sequenced), and the adds hold the entry's revision until
// their keys are passed.
func (q taggedPriorityQueue) At(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[Key] {
	at := q.at
	at.hasSeq, at.src, at.seq = true, q.w.bucketAt(bucket, created), int64(revision) //nolint:gosec // a stream sequence
	return taggedPriorityQueue{PriorityQueue: q.PriorityQueue, w: q.w, trigger: q.trigger, at: at}
}

// Requested is the queue At returned, its adds stamped with when the
// request the live entry answers was made (recordsource.Stamped).
func (q taggedPriorityQueue) Requested(at time.Time) workqueue.TypedRateLimitingInterface[Key] {
	q.at.requested = at
	return q
}

// Requested is taggedPriorityQueue's, for a test's queue.
func (q taggedQueue) Requested(at time.Time) workqueue.TypedRateLimitingInterface[Key] {
	q.at.requested = at
	return q
}

// WindowGrant is the queue whose adds are admission's wakes of a window
// grant (admission.WindowGranted).
func (q taggedPriorityQueue) WindowGrant() workqueue.TypedRateLimitingInterface[Key] {
	q.at.windowGrant = true
	return q
}

// WindowGrant is taggedPriorityQueue's, for a test's queue.
func (q taggedQueue) WindowGrant() workqueue.TypedRateLimitingInterface[Key] {
	q.at.windowGrant = true
	return q
}

// Resume says where a records waker's first watch of a bucket opens
// (recordsource.Resumer): buckets.go.
func (q taggedPriorityQueue) Resume(bucket, created string, first, last uint64) uint64 {
	return q.w.resume(q.trigger, bucket, created, first, last)
}

// CaughtUp records how much a waker's catch-up delivered and how long it
// took.
func (q taggedPriorityQueue) CaughtUp(bucket string, entries int, took time.Duration, complete bool) {
	metrics.StartShadowBucketCatchUp.WithLabelValues(bucket, "entries").Set(float64(entries))
	metrics.StartShadowBucketCatchUp.WithLabelValues(bucket, "seconds").Set(took.Seconds())
	if !complete {
		q.w.uncompared("bucket/" + bucket + " (catch-up cut short)")
	}
}

// Behind is At for an entry written while no manager ran.
func (q taggedPriorityQueue) Behind(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[Key] {
	at := q.at
	at.hasSeq, at.src, at.seq = true, q.w.bucketAt(bucket, created), int64(revision) //nolint:gosec // a stream sequence
	return behindQueue{q: taggedPriorityQueue{PriorityQueue: q.PriorityQueue, w: q.w, trigger: triggerReckon, at: at}}
}

// Dealt records that this queue's waker has dealt with one entry.
func (q taggedPriorityQueue) Dealt(bucket, created string, revision uint64) {
	q.w.seenBy(q.w.bucketAt(bucket, created), q.trigger, int64(revision)) //nolint:gosec // a stream sequence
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
		if !initialListWakes(t.w.startMode()) {
			return // a resumed start's work is its plan (D4)
		}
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

// How a restart recovers the wakes a raw source had made and the loop had
// not yet passed (the resumable-reconcile design §3.3). A source the loop
// registers as a watch of a kind needs no entry: a library kind's events
// are replayed from the kind's floor, and a resource's are written down as
// owed with its handled resourceVersion (watchmux.go).
const (
	// RecoverFloor is a records waker: its bucket is replayed from the
	// bucket's floor.
	RecoverFloor = "floor"
	// RecoverInFlight wakes only keys with work in flight, which a start
	// enqueues from the indexed status phases.
	RecoverInFlight = "in-flight"
	// RecoverRedelivery is a consumer whose unacknowledged messages come
	// again.
	RecoverRedelivery = "redelivery"
	// RecoverOwed is a leader-local book nothing replays: each of its adds
	// is written down as owed until the key's pass.
	RecoverOwed = "owed"
	// RecoverDue is a key's due time on its progress row: the next start's
	// due loader reads it again (C2), so nothing is owed for the add.
	RecoverDue = "due"
	// RecoverRerun is a source that reads its own state again at the next
	// start and finds the same keys: the pacer's lanes (progress rows) and
	// the invariants (their next hourly run), whose keys owe nothing (C3,
	// C4; the architect).
	RecoverRerun = "re-run"
)

// rawRecovery is every raw source the loop registers and how its wakes
// are recovered. A raw source with no entry fails
// TestEveryRawSourceSaysHowARestartRecoversItsWakes: a new one declares it.
var rawRecovery = map[string]string{
	// The keys owed when the last manager stopped, queued by a start: owed
	// again until each is passed.
	triggerOwed: RecoverOwed,
	// The keys whose due time came (C2): the due is on each key's progress
	// row until its pass moves it.
	TriggerDue: RecoverDue,
	// The pacer's lanes and the invariants: read again by the next start.
	TriggerPacer:     RecoverRerun,
	TriggerVersion:   RecoverRerun,
	TriggerInvariant: RecoverRerun,
	// The keys a start's reckoning names: found again from the floors
	// they hold, at the next start.
	triggerReckon:                RecoverFloor,
	"S15/graft-jobs":             RecoverInFlight,
	"S16/clustarr-probes":        RecoverFloor,
	"S17/clustarr-transcodes":    RecoverFloor,
	"S18/clustarr-grafts":        RecoverFloor,
	"S19/clustarr-subtitles":     RecoverFloor,
	"S20/clustarr-markers":       RecoverFloor,
	"S21/clustarr-segments":      RecoverFloor,
	"S22/admission":              RecoverInFlight,
	"S25/clustarr-item-metadata": RecoverFloor,
	"S26/clustarr-artwork":       RecoverFloor,
	"S27/clustarr-image-sets":    RecoverFloor,
	"S27/clustarr-transfers":     RecoverFloor,
	"S28/clustarr-imports":       RecoverFloor,
	"S29/clustarr-searches":      RecoverFloor,
	"S30":                        RecoverRedelivery,
	"S40/clustarr-nfo":           RecoverFloor,
	"backlog":                    RecoverOwed,
	"delivery":                   RecoverRedelivery,
	"dubs":                       RecoverOwed,
	"engines/clustarr-engines":   RecoverFloor,
	"ledger":                     RecoverInFlight,
	"seed/clustarr-transfers":    RecoverFloor,
	// A download waiting for a slot is Pending with the NoSlot reason: the
	// start reads it through the download index's slotwait values (D2,
	// InflightKeys), since an engine scaled to zero sends no record to wake
	// it by.
	"slots/wake": RecoverInFlight,
}

// SourceRecovery is how a restart recovers raw source name's wakes; false
// for a name with no entry.
func SourceRecovery(name string) (string, bool) {
	r, ok := rawRecovery[name]
	return r, ok
}

// RawSourceNames is the raw sources the loop registered, sorted; complete
// once SetupWithManager has returned.
func (r *Reconciler) RawSourceNames() []string {
	r.wakes.mu.Lock()
	defer r.wakes.mu.Unlock()
	return slices.Sorted(maps.Keys(r.wakes.raw))
}

func (s taggedSource) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	tq := s.w.tagAt(q, s.name, wakeAt{owe: rawRecovery[s.name] == RecoverOwed})
	if g := s.gateOf(); g != nil {
		// A records waker starts after the start gate (D3): what its
		// bucket replays reaches no pass before the start's plan is queued.
		go func() {
			if g.Wait(ctx) != nil {
				return
			}
			if err := s.TypedSource.Start(ctx, tq); err != nil {
				logging.FromContext(ctx).Error("remediation: a records waker could not start after the start gate", "source", s.name, "err", err)
			}
		}()
		return nil
	}
	return s.TypedSource.Start(ctx, tq)
}

// gateOf is the start gate s waits on: a records waker's, under resume.
func (s taggedSource) gateOf() *StartGate {
	if s.w == nil || s.w.gate == nil || s.w.gate.IsOpen() {
		return nil
	}
	if _, ok := s.TypedSource.(interface{ Bucket() string }); !ok {
		return nil
	}
	return s.w.gate
}

func (s taggedSource) String() string { return s.name }

// taggedSyncingSource is taggedSource for a source the controller waits on
// before its workers start.
type taggedSyncingSource struct {
	taggedSource
	syncing source.TypedSyncingSource[Key]
}

func (s taggedSyncingSource) WaitForSync(ctx context.Context) error {
	if g := s.gateOf(); g != nil {
		if err := g.Wait(ctx); err != nil {
			return err
		}
	}
	return s.syncing.WaitForSync(ctx)
}

// tagSource is src noting name against every key it adds.
func (w *wakeTable) tagSource(name string, src source.TypedSource[Key]) source.TypedSource[Key] {
	if w == nil {
		return src
	}
	w.named(name)
	w.mu.Lock()
	w.raw[name] = struct{}{}
	w.mu.Unlock()
	if b, ok := src.(interface{ Bucket() string }); ok {
		w.watching(b.Bucket(), name) // a records waker: its bucket's floor waits on it
	}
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
