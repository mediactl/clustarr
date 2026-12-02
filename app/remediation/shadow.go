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
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The shadow start (the resumable-reconcile design §4 step 2.2, §9). A
// start still passes every key, woken by the caches' initial lists. Beside
// it, the loop works out what a start that passed only what changed would
// have woken -- the keys owed a pass, and for each library kind the rows
// written since the kind's floor, run through the kind's sources, with the
// keys their events last woke -- and then watches the start-up pass: a key
// it writes for, that the reckoning did not name and that was not due, is
// a miss, counted and logged. Nothing depends on the reckoning until it has
// missed nothing over starts that had something to miss.

// StartReader is what a start reads of what the last manager recorded.
type StartReader interface {
	// Cursors is every source's stored floor and incarnation.
	Cursors(ctx context.Context) (map[string]StoredCursor, error)
	// Owed is the keys asked for and not yet passed.
	Owed(ctx context.Context) ([]Key, error)
	// Due is the keys whose next due time is at or before until.
	Due(ctx context.Context, until time.Time) ([]Key, error)
	// RowsSince is the rows of a library kind written after floor, with
	// their versions; RowsGone the kind's keys that have progress and no
	// row; Head the kind's last sequence.
	RowsSince(ctx context.Context, kind string, floor int64) ([]types.NamespacedName, []int64, error)
	RowsGone(ctx context.Context, kind string) ([]types.NamespacedName, error)
	Head(ctx context.Context, kind string) (int64, error)
	// RowsReplaced is the kind's keys whose live row is another object than
	// the one their progress was recorded for (made again under the name);
	// Trim the oldest sequence the kind's feed holds; AllKeys every key of
	// the kind, for a kind that falls back to a whole pass (D2b).
	RowsReplaced(ctx context.Context, kind string) ([]types.NamespacedName, error)
	Trim(ctx context.Context, kind string) (int64, error)
	AllKeys(ctx context.Context, kind string) ([]types.NamespacedName, error)
	// Refs is the keys an object's events last woke.
	Refs(ctx context.Context, kind, namespace, name string) ([]Key, error)
	// Handled is, for each custom resource of kind the store has one for,
	// the resourceVersion whose event's wakes are durable; Passed the
	// resources of kind a pass was ever recorded for.
	Handled(ctx context.Context, kind string) (map[types.NamespacedName]string, error)
	Passed(ctx context.Context, kind string) (map[types.NamespacedName]struct{}, error)
	// Known reports whether a pass of k has ever been recorded; Unrecorded
	// is a library kind's rows that no pass was ever recorded for.
	Known(ctx context.Context, k Key) (bool, error)
	Unrecorded(ctx context.Context, kind string) ([]types.NamespacedName, error)
	// HasDue reports whether the store holds a due time for k, whenever
	// it falls.
	HasDue(ctx context.Context, k Key) (bool, error)
	// DueOf is k's due time as the store holds it, zero for none; PassedAt
	// when a pass of k was last recorded, zero for never.
	DueOf(ctx context.Context, k Key) (time.Time, error)
	PassedAt(ctx context.Context, k Key) (time.Time, error)
}

// StoredCursor is a source's floor as the store holds it.
type StoredCursor struct {
	Floor   int64
	Created string
}

// DueHorizon is how far ahead of a start a key's stored due time still
// counts as due in the reckoning. Work in flight recovers through its due
// time: a waiter the dispatch ledger refused retries in a minute or two, a
// graft in flight rechecks every minute, a search unanswered for a quarter
// of an hour is given up and asked again. The start-up pass reaches such a
// key at once, where a start that passed only what changed reaches it when
// it falls due; what it writes then is not missed, only later. The horizon
// is the longest of those intervals (TestTheDueHorizonCoversTheInFlightRetries).
// A key due in twenty hours whose start-up pass writes is still a miss:
// that is work a resumable start would leave for twenty hours.
const DueHorizon = 15 * time.Minute

// shadowMissLog is how many of a start's misses are logged one by one, for
// each kind and what wrote: the first armed start's hundred were all one
// planner's, and the eleven worth reading were not among them.
const shadowMissLog = 200

// shadowStart is one start's reckoning and what the start-up pass did
// against it.
type shadowStart struct {
	// done is closed when the reckoning is made, or has failed: the loop's
	// first passes wait on it, so that what the reckoning holds is held
	// before any pass can release it.
	done   chan struct{}
	reader StartReader
	// given is, for a key neither named nor due whose pass in this start
	// asked to be run again within DueHorizon, what it asked for and what
	// the store held for it before: what a miss on a timer is read by
	// (shortDue).
	given map[Key]givenDue
	// listed is how long the reckoning waits for the resource kinds'
	// initial lists; resourcesListedWithin when zero (a test's).
	listed time.Duration

	mu sync.Mutex
	// armed is whether every library kind the loop watches had a stored
	// cursor: with one missing (the first start that has the tables) the
	// reckoning cannot say what it would have woken, and nothing is
	// compared. closed ends the comparison: the start has settled.
	armed, closed bool
	// wake is the keys the reckoning named, each with whether its first
	// pass has been seen: a named key stays named for the whole start.
	wake   map[Key]bool
	due    map[Key]struct{}
	missed map[string]int // kind/planner
	// held is the misses a live wake may yet excuse, woke the excusing
	// sources' wakes seen in this start, live the excused by kind/source
	// (livewake.go).
	held map[Key]heldMiss
	woke map[Key]map[string]bool
	live map[string]int
	// timers are the due times passes of this start asked for, each key's
	// in order, with whether the pass that asked was explained (T1).
	timers map[Key][]askedTimer
	// leased is when this manager came to hold the lease: a worker's
	// answer to a request made before it is no consequence of the start-up
	// pass (livewake.go's R1b).
	leased time.Time
	// stored is the cursors the store held when this manager started, read
	// once (cursors). early is the keys named before the reckoning was
	// made, by a bucket's waker catching up. blind is the sources this
	// start cannot answer for (uncompared): a bucket whose cursor was
	// missing or another incarnation's, the custom resources before a
	// start has recorded them, a library kind with no cursor. The start is
	// compared for the rest -- but for a library kind, which disarms it --
	// and does not count among those that show the cursors miss nothing.
	storedOnce sync.Once
	stored     map[string]StoredCursor
	storedErr  error
	early      []Key
	blind      []string
	// wide names the resources whose replay reached more keys than refs
	// hold: a start with any is the library's, and is counted out of the
	// starts that show the cursors miss nothing.
	wide     []string
	deadline time.Time
}

// pureHandler marks a source's handler whose Create does nothing but name
// keys from the object it is handed: one a replay may run on an object's
// current state, with no queue behind it and nothing else stirred. A
// handler built by the loop's own constructors over a map function is one
// (pure); a hand-written handler is not until it is declared so, and at a
// replay its keys are the ones its object's events last woke (the stored
// refs). A source whose keys depend on what the object WAS (it answers
// only updates, by comparing old with new) is not pure for a replay,
// however side-effect free: it must not be declared.
//
// The declaration covers Create and nothing else: a dry run calls no other
// method. A handler whose Update, Delete or Generic does more than name
// keys may still be declared (S1's Update tells the profile wake of a
// file's change), and the marker says nothing of those.
//
// The review rule (the architect, 2026-11-28): a source whose Create gains
// a reference to a book, a ledger or a wake loses its declaration. The
// dry run's test on the manager cannot see those -- they are built inside
// it -- so the closed list of declared sources
// (TestEveryReplaySourceIsListed) is where one shows.
type pureHandler struct {
	handlerOf
}

// handlerOf is the event handler type the loop's sources share.
type handlerOf = interface {
	Create(context.Context, event.TypedCreateEvent[client.Object], workqueue.TypedRateLimitingInterface[Key])
	Update(context.Context, event.TypedUpdateEvent[client.Object], workqueue.TypedRateLimitingInterface[Key])
	Delete(context.Context, event.TypedDeleteEvent[client.Object], workqueue.TypedRateLimitingInterface[Key])
	Generic(context.Context, event.TypedGenericEvent[client.Object], workqueue.TypedRateLimitingInterface[Key])
}

// Pure declares h a handler a replay may dry-run (pureHandler).
func Pure(h handlerOf) handlerOf { return pureHandler{handlerOf: h} }

// dryKey marks a context as a dry run's.
type dryKey struct{}

// IsDry reports whether ctx is a dry run of a source: its handler names
// keys and does nothing else.
func IsDry(ctx context.Context) bool { return ctx.Value(dryKey{}) != nil }

// collectingQueue gathers the keys a dry-run handler adds. It is no
// priority queue: a handler that asks for one adds plainly.
type collectingQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	keys *[]Key
}

func (q collectingQueue) Add(k Key)                       { *q.keys = append(*q.keys, k) }
func (q collectingQueue) AddAfter(k Key, _ time.Duration) { *q.keys = append(*q.keys, k) }
func (q collectingQueue) AddRateLimited(k Key)            { *q.keys = append(*q.keys, k) }

// dry is the keys the kind's pure sources name for o as it stands now, as
// if it had just appeared, and the names of the sources that were not run.
func (m *watchMux) dry(ctx context.Context, o client.Object) (keys []Key, skipped []string) {
	ctx = context.WithValue(ctx, dryKey{}, true)
	e := event.TypedCreateEvent[client.Object]{Object: o}
	q := collectingQueue{keys: &keys}
	for i := range m.subs {
		s := &m.subs[i]
		if s.replay != nil {
			keys = append(keys, s.replay(ctx, o)...)
			continue
		}
		if _, pure := s.handler.(pureHandler); !pure {
			skipped = append(skipped, s.name)
			continue
		}
		if passes(s.predicates, func(p predicate.Predicate) bool { return p.Create(e) }) {
			s.handler.Create(ctx, e, q)
		}
	}
	return keys, skipped
}

// ReplaySources is every source of a kind the loop watches, a library kind
// or a custom resource, as "Kind: source", by how a start's replay runs it:
// its handler declared pure (Pure), a replay function of its own
// (Source.Replay), or neither. A source that is neither is not replayed: a
// library row's stored refs answer for it, and a custom resource has
// nothing that does, so the manager's guard holds that list empty. Nil
// before the loop is set up.
func (r *Reconciler) ReplaySources() (pure, replayed, undeclared []string) {
	if r.watched == nil {
		return nil, nil, nil
	}
	for _, t := range r.watched.order {
		m := r.watched.by[t]
		for i := range m.subs {
			name := m.kind + ": " + m.subs[i].name
			_, declared := m.subs[i].handler.(pureHandler)
			switch {
			case m.subs[i].replay != nil:
				replayed = append(replayed, name)
			case declared:
				pure = append(pure, name)
			default:
				undeclared = append(undeclared, name)
			}
		}
	}
	slices.Sort(pure)
	slices.Sort(replayed)
	slices.Sort(undeclared)
	return pure, replayed, undeclared
}

// DryRun runs o, an object of a kind the loop watches, through its kind's
// sources as a start's replay does, and returns the keys they name; false
// when the loop does not watch o's kind.
func (r *Reconciler) DryRun(ctx context.Context, o client.Object) ([]Key, bool) {
	if r.watched == nil {
		return nil, false
	}
	m, ok := r.watched.by[reflect.TypeOf(o)]
	if !ok {
		return nil, false
	}
	keys, _ := m.dry(ctx, o)
	return keys, true
}

// reckon makes the start's reckoning: what a start that passed only what
// changed would wake (shadowStart.wake), holding each replayed row's keys
// at the row's version so that no floor passes them before they are
// passed. It sets each kind's cursor to what the store holds. get reads an
// object of a watched kind from the cache.
func (w *wakeTable) reckon(ctx context.Context, ws *watches, get func(ctx context.Context, m *watchMux, nn types.NamespacedName) (client.Object, error), list func(ctx context.Context, m *watchMux) ([]client.Object, error)) error {
	sh := w.shadow
	r := sh.reader
	sh.leaseHeld(w.moment())
	// Whatever becomes of the reckoning, the handled versions held for it
	// are written when it is over (resources.go).
	defer w.releaseHandled()
	cursors, err := sh.cursors(ctx)
	if err != nil {
		return err
	}
	due, err := r.Due(ctx, time.Now().Add(DueHorizon))
	if err != nil {
		return err
	}
	dueSet := make(map[Key]struct{}, len(due))
	for _, k := range due {
		dueSet[k] = struct{}{}
	}
	armed := true
	type hold struct {
		k   Key
		src uint8
		seq int64
	}
	var (
		holds    []hold
		replayed []uint8
		unknown  int
		gone     []resourceName
		kinds    []string
	)
	muxOf := map[string]*watchMux{}
	// Each kind's cursor is set to what the store holds, and its first list
	// awaited, before its rows are read (the plan's name reads them from the
	// cache).
	for _, t := range ws.order {
		m := ws.by[t]
		if !m.row {
			continue
		}
		head, err := r.Head(ctx, m.kind)
		if err != nil {
			return err
		}
		c, ok := cursors[kindSource(m.kind)]
		if !ok && head == 0 {
			// A kind that has never had a row written (no audiobook, no
			// issue): nothing can have changed in it, and its floor is
			// where its sequence is, at the beginning. A settled start
			// wrote no cursor for one until 2026-11-28 -- it lifted a
			// kind's to its first list's version, which is 0 here -- and
			// every start read as uncompared for it (talos' set 7).
			ok = true
		}
		if !ok && w.mode != StartResume {
			// Never recorded: its first floor is written when this start
			// settles. What changed in it is unknown, and what it wakes
			// is every kind's keys, so nothing is compared.
			armed = false
			w.uncompared(kindSource(m.kind))
			if !w.feeds {
				continue // its informer's initial list wakes every key
			}
			// On the feeds there is no initial list: the start-up pass is
			// the plan's every key, so the kind is in the plan all the same,
			// its floor at the head its feed follows from (E2).
			c = StoredCursor{Floor: head}
			if cursors == nil {
				cursors = map[string]StoredCursor{}
			}
			cursors[kindSource(m.kind)] = c
		}
		// Under resume a kind never recorded is replayed whole from 0: the
		// plan passes it, the reason no_cursor (D2b, D5).
		floor := c.Floor
		if head < floor {
			// The kind's versions went backwards while no manager ran (a
			// failover that lost commits, a restore): the stored floor is
			// above writes still to come. The kind starts over, and every
			// row of it is replayed, once (the plan's versions_backwards).
			logging.FromContext(ctx).Warn("remediation: a library kind's sequence is behind its stored floor; the kind is replayed whole", "kind", m.kind, "head", head, "floor", floor)
			floor = 0
			c.Created = time.Now().UTC().Format(time.RFC3339Nano)
			metrics.LibraryRelistsTotal.WithLabelValues(m.kind, "backwards-at-start").Inc()
		}
		w.mu.Lock()
		s := w.sources[m.src]
		s.created, s.seen, s.told = c.Created, floor, floor
		w.mu.Unlock()
		if floor == 0 && c.Floor != 0 {
			w.progress.Floor(s.name, c.Created, 0)
		}
		if err := w.listedFirst(ctx, m.src); err != nil {
			return err
		}
		kinds = append(kinds, m.kind)
		muxOf[m.kind] = m
		replayed = append(replayed, m.src)
	}
	// The start's state, keys only (D2b). The keys with work in flight (D2):
	// a resumed start passes each, so a full start's judge counts none as a
	// miss. An index the leader's indexer is still building leaves them
	// uncompared, never waited for: the reckoning must be made before the
	// first passes stop waiting.
	inflight := w.inflight
	if inflight != nil {
		inflight = func(ctx context.Context) ([]Key, error) {
			keys, err := w.inflight(ctx)
			if errors.Is(err, ErrIndexNotReady) {
				logging.FromContext(ctx).Info("remediation: an index the in-flight keys are read from is still being built; they are not compared at this start", "err", err)
				w.uncompared(sourceInFlight)
				return nil, nil
			}
			if err == nil {
				metrics.StartShadowKeys.WithLabelValues("inflight").Set(float64(len(keys)))
			}
			return keys, err
		}
	}
	readMode := StartResume // the judge's reckoning: the named alone
	if w.feeds && w.mode != StartResume {
		readMode = StartFull // and the start-up pass's every key, from the store (E2)
	}
	state, err := ReadStartState(ctx, r, cursors, kinds, readMode, inflight)
	if err != nil {
		return err
	}
	for _, ks := range state.Kinds {
		unknown += len(ks.Unrecorded)
		for _, nn := range ks.Gone {
			gone = append(gone, resourceName{ks.Kind, nn.Namespace, nn.Name})
		}
	}
	// What a row names: its kind's sources' keys for the object as it
	// stands (read from the cache: the one body read), and the keys its
	// events last woke. The plan is the decision; this is its one input
	// that reads a body.
	var nameErr error
	name := func(kind string, nn types.NamespacedName, live bool) []Key {
		var keys []Key
		if m := muxOf[kind]; live && m != nil {
			o, err := get(ctx, m, nn)
			switch {
			case err == nil:
				keys, _ = m.dry(ctx, o)
			case client.IgnoreNotFound(err) != nil && nameErr == nil:
				nameErr = err
			}
		}
		refs, err := r.Refs(ctx, kind, nn.Namespace, nn.Name)
		if err != nil && nameErr == nil {
			nameErr = err
		}
		return append(keys, refs...)
	}
	plan := PlanStart(state, name)
	if nameErr != nil {
		return nameErr
	}
	if w.mode == StartResume {
		for kind, reason := range plan.Fallback {
			metrics.StartFallbackTotal.WithLabelValues(reason).Inc()
			logging.FromContext(ctx).Warn("remediation: a library kind is passed whole at this start; the start does not count", "kind", kind, "reason", reason)
		}
	}
	owed := state.Owed
	wake := make(map[Key]bool, len(plan.Named))
	for k := range plan.Named {
		wake[k] = false
	}
	for _, h := range plan.Holds {
		if m := muxOf[h.Kind]; m != nil {
			holds = append(holds, hold{k: h.Key, src: m.src, seq: h.Version})
		}
	}
	// The custom resources (resources.go). A watch event dealt with from
	// here on is the later word on its object than what is found now.
	var res reckonedResources
	// What the resources changed or deleted while no manager ran wake: the
	// judge's under full, and passed under resume (reason resource).
	resWake := map[Key]bool{}
	if list != nil {
		_, compare := cursors[resourcesSource]
		// Each resource is compared at the version its kind's handler was
		// handed in its initial list, so every such handler must have
		// dealt with its whole list first. One that has not within the
		// bound leaves the resources uncompared: never the version listed
		// now, which this manager's own controllers may have written.
		if !w.resourcesListed(ctx, ws, w.shadow.listedWithin()) {
			logging.FromContext(ctx).Warn("remediation: a resource kind's initial list was not dealt with in time for the start's reckoning; the resources are not compared", "within", w.shadow.listedWithin().String())
			compare = false
		}
		w.mu.Lock()
		w.live = map[resourceName]struct{}{}
		w.mu.Unlock()
		if res, err = w.reckonResources(ctx, ws, compare, list, resWake); err != nil {
			return err
		}
		for k := range resWake {
			wake[k] = false
		}
		// The store has been read: the handled versions held for that are
		// written, and a live event writes its own from here.
		w.releaseHandled()
		if !compare {
			// The rows and the buckets are compared all the same: a
			// resource edited while no manager ran would then show as a
			// miss, to be read by hand, and the start does not count.
			w.uncompared(resourcesSource)
		}
		unknown += res.unknown
		w.mu.Lock()
		w.resources, w.gone = res.found, append(gone, res.gone...)
		if w.resources == nil {
			w.resources = []resourceAt{} // found, and none: the cursor is still written
		}
		w.mu.Unlock()
	}
	// The holds, and the kinds' cursors opened over them, in one step with
	// the check that no pass has begun: a pass that stopped waiting
	// (shadowStart.wait) may already have passed a replayed key, whose hold
	// placed now nothing would release.
	sh.mu.Lock()
	if sh.closed {
		sh.mu.Unlock()
		return errReckonedLate
	}
	w.mu.Lock()
	for _, h := range holds {
		w.holdLocked(h.k, h.src, h.seq)
	}
	opened := map[uint8]struct{}{}
	for _, src := range replayed {
		s := w.sources[src]
		s.open = true
		s.seen = max(s.seen, s.pending)
		opened[src] = struct{}{}
	}
	told := w.tellLocked(opened)
	progress := w.progress
	w.mu.Unlock()
	for _, t := range told {
		progress.Floor(t.name, t.created, t.floor)
	}
	// Every key that holds a floor is queued: the start-up pass leaves out
	// an item it judges idle, and its hold would stand for good.
	if len(holds) > 0 {
		held := make([]Key, 0, len(holds))
		seen := make(map[Key]struct{}, len(holds))
		for _, h := range holds {
			if _, ok := seen[h.k]; !ok {
				seen[h.k] = struct{}{}
				held = append(held, h.k)
			}
		}
		select {
		case w.reckoned <- held:
		default: // one reckoning a process
		}
	}
	for _, k := range sh.early { // named by a bucket's waker before this was made
		if _, ok := wake[k]; !ok {
			wake[k] = false
		}
	}
	sh.early = nil
	sh.armed, sh.wake, sh.due, sh.wide = armed, wake, dueSet, res.wide
	switch {
	case w.mode == StartResume:
		// A resumed start passes its plan (D3): the judge, which measures a
		// full start's plan against what the start-up pass wrote, is off.
		// The plan is what it names, the keys no pass was recorded for, and
		// what the custom resources changed or deleted while no manager ran
		// wake -- the last named for the judge alone until 2026-12-02, so
		// that under resume nothing passed them.
		sh.armed = false
		planned := maps.Clone(plan.Keys)
		for k := range resWake {
			if planned[k] == "" {
				planned[k] = reasonResource
			}
		}
		for _, k := range res.unrecorded {
			if planned[k] == "" {
				planned[k] = reasonUnrecorded
			}
		}
		select {
		case w.planned <- planned:
		default:
		}
	case w.feeds:
		// A full start on the feeds: its start-up pass is the plan's every
		// key, the library kinds' read from the store (E2).
		select {
		case w.planned <- plan.Keys:
		default:
		}
	}
	sh.mu.Unlock()
	metrics.StartShadowKeys.WithLabelValues("fanout").Set(float64(len(res.wide)))
	metrics.StartShadowKeys.WithLabelValues("unknown").Set(float64(unknown))
	metrics.StartShadowKeys.WithLabelValues("wake").Set(float64(len(wake)))
	metrics.StartShadowKeys.WithLabelValues("owed").Set(float64(len(owed)))
	metrics.StartShadowKeys.WithLabelValues("due").Set(float64(len(dueSet)))
	logging.FromContext(ctx).Info("remediation: the start's reckoning", "armed", armed, "wake", len(wake), "owed", len(owed), "due", len(dueSet), "unknown", unknown,
		"resourcesChanged", res.changed, "resourcesDeleted", res.deleted, "fanOuts", strings.Join(res.wide, " "))
	return nil
}

// errReckonedLate is a reckoning made after the loop's first passes stopped
// waiting for it: nothing of it is held, and no kind is opened by it.
var errReckonedLate = errors.New("the reckoning was made after the first passes began")

// startPass reports whether every trigger of a pass is the start's: an add
// from a cache's initial list, or the timer (an idle item's delayed wake).
func startPass(triggers []string) bool {
	for _, t := range triggers {
		if t != TriggerTimer && t != TriggerDue && !strings.HasSuffix(t, StartSuffix) {
			return false
		}
	}
	return true
}

// judge holds one ended pass against the reckoning. A key the reckoning
// named is explained by it for the whole start; if its first pass wrote
// nothing it was named for nothing (over-woken). A pass of the start-up pass that wrote,
// for a key neither named nor due, is a miss -- unless no pass of the key
// was ever recorded (unknown: the first start that records them). A pass
// with any live trigger is explained by it.
//
// It reports whether the pass was explained -- named, due, woken by a live
// trigger, or run on a timer an explained pass of the key asked for (T1)
// -- for the timer the pass may ask for in its turn (askedTimer).
func (w *wakeTable) judge(ctx context.Context, k Key, triggers []string, info *passInfo, now time.Time) (explained bool) {
	sh := w.shadow
	if sh == nil {
		return false
	}
	sh.mu.Lock()
	if sh.closed || sh.wake == nil {
		sh.mu.Unlock()
		return false
	}
	passed, named := sh.wake[k]
	_, due := sh.due[k]
	armed := sh.armed
	if named {
		sh.wake[k] = true
	}
	timed := timerOnly(triggers) && sh.firedTimerLocked(k, now)
	sh.mu.Unlock()
	explained = named || due || !startPass(triggers) || timed
	switch {
	case named:
		if !passed && !info.wrote {
			metrics.StartShadowOverwokenTotal.WithLabelValues(string(k.Kind)).Inc()
		}
		return explained
	case !armed || !info.wrote || explained:
		return explained
	}
	known, err := sh.reader.Known(ctx, k)
	if err != nil {
		return false
	}
	if !known {
		metrics.StartShadowUnknownTotal.WithLabelValues(string(k.Kind)).Inc()
		return false
	}
	if info.pacedOnly {
		// It wrote only requests that were waiting for a slot in the record
		// pacer, which this start emptied: brought forward, not missed --
		// provided the store holds the due time a start that left the key
		// alone would write them at. A paced key with none is stranded
		// once nothing passes it at a start, and that is a miss.
		if has, err := sh.reader.HasDue(ctx, k); err == nil && has {
			metrics.StartShadowPacedTotal.WithLabelValues(string(k.Kind), info.by).Inc()
			return false
		}
	}
	// A write a leader-local ledger's own wake would have made: held until
	// the start settles, and counted apart if that wake comes (livewake.go).
	if sh.holdMiss(k, info, triggers) {
		return false
	}
	metrics.StartShadowMissedTotal.WithLabelValues(string(k.Kind), info.by).Inc()
	sh.mu.Lock()
	sh.missed[string(k.Kind)+"/"+info.by]++
	log := sh.missed[string(k.Kind)+"/"+info.by] <= shadowMissLog
	sh.mu.Unlock()
	if log {
		args := []any{"kind", string(k.Kind), "namespace", k.Namespace, "name", k.Name, "wrote", info.by, "triggers", triggers, "fields", strings.Join(info.fields, " ")}
		sh.mu.Lock()
		g, ok := sh.given[k]
		sh.mu.Unlock()
		if ok {
			// The pass that brought this one about, and what the last
			// manager had left the key: whether a start that left the key
			// alone would have run it by now.
			args = append(args, "askedBy", g.by, "askedFor", g.at.UTC().Format(time.RFC3339), "storedDue", g.storedText())
		}
		logging.FromContext(ctx).Info("remediation: the start-up pass wrote for a key a resumable start would not have woken", args...)
	}
	return false
}

// askedTimer is a due time a pass of the start asked for (T1): explained
// when the pass that asked was.
type askedTimer struct {
	due       time.Time
	explained bool
}

// timerOnly reports a pass the queue's timer alone asked for.
func timerOnly(triggers []string) bool {
	if len(triggers) == 0 {
		return false
	}
	for _, t := range triggers {
		if t != TriggerTimer && t != TriggerDue {
			return false
		}
	}
	return true
}

// askedTimer records the due time the pass of k that just ended asked for,
// and whether that pass was explained (the architect's T1 on set 18's kill
// start, 2026-12-01: a live wake of an Episode during the start asked for a
// retry, and the retry, triggered by the timer alone, was judged as the
// start-up pass's own).
func (w *wakeTable) askedTimer(k Key, due time.Time, explained bool) {
	sh := w.shadow
	if sh == nil {
		return
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed || sh.wake == nil {
		return
	}
	if sh.timers == nil {
		sh.timers = map[Key][]askedTimer{}
	}
	sh.timers[k] = append(sh.timers[k], askedTimer{due: due, explained: explained})
}

// firedTimerLocked reports whether the timer that fired a timer-only pass
// of k at now was asked for by an explained pass (T1). The queue keeps a
// key's earliest pending due time, so the timer that fired is the earliest
// asked for that has come (a second's slack; a pass runs late, never
// early, under a start's backlog); every timer that has come fired with
// it, and is spent. None that has come is a timer of unknown origin --
// one asked for before the start -- and explains nothing. sh.mu is held.
func (sh *shadowStart) firedTimerLocked(k Key, now time.Time) bool {
	ts := sh.timers[k]
	if len(ts) == 0 {
		return false
	}
	slices.SortStableFunc(ts, func(a, b askedTimer) int { return a.due.Compare(b.due) })
	n := 0
	for n < len(ts) && !ts[n].due.After(now.Add(time.Second)) {
		n++
	}
	if n == 0 {
		return false
	}
	explained := ts[0].explained
	sh.timers[k] = ts[n:]
	return explained
}

// givenDue is a due time a pass of the start asked for, for a key a
// resumable start would have left alone.
type givenDue struct {
	// at is when it asked to be run again; by the triggers of the pass
	// that asked.
	at time.Time
	by []string
	// stored is the due time the store held for the key before that pass,
	// zero for none; unread when the store could not be asked.
	stored time.Time
	unread bool
}

func (g givenDue) storedText() string {
	switch {
	case g.unread:
		return "unread"
	case g.stored.IsZero():
		return "none"
	}
	return g.stored.UTC().Format(time.RFC3339)
}

// shortDueLog bounds the keys a start keeps a given due time for.
const shortDueLog = 500

// shortDue notes that k's pass asked to be run again at at. Kept only for
// a key the reckoning neither named nor found due, asking within
// DueHorizon: such a key had a due time further out on record, or none,
// and its start-up pass has brought it forward. The timer's pass that
// follows is then no start trigger's doing but this pass's, and what it
// writes is a miss: this is what says why. It reads the store's due time
// for the key, which the pass's own record has not replaced yet.
func (w *wakeTable) shortDue(ctx context.Context, k Key, at, now time.Time, triggers []string) {
	sh := w.shadow
	if sh == nil || at.Sub(now) > DueHorizon {
		return
	}
	sh.mu.Lock()
	_, named := sh.wake[k]
	_, due := sh.due[k]
	_, had := sh.given[k]
	skip := sh.closed || sh.wake == nil || !sh.armed || named || due || had || len(sh.given) >= shortDueLog
	sh.mu.Unlock()
	if skip {
		return
	}
	g := givenDue{at: at, by: triggers}
	stored, err := sh.reader.DueOf(ctx, k)
	g.stored, g.unread = stored, err != nil
	sh.mu.Lock()
	if sh.given == nil {
		sh.given = map[Key]givenDue{}
	}
	if _, had := sh.given[k]; !had {
		sh.given[k] = g
	}
	sh.mu.Unlock()
}

// closeShadow ends the comparison: the start has settled.
func (w *wakeTable) closeShadow() {
	sh := w.shadow
	if sh == nil {
		return
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.closed {
		return
	}
	sh.closed = true
	// The misses no live wake excused are misses after all.
	ctx := context.Background()
	if log := w.logger(); log != nil {
		ctx = logging.NewContext(ctx, log)
	}
	sh.releaseHeldLocked(ctx)
	left := 0
	for _, passed := range sh.wake {
		if !passed {
			left++
		}
	}
	summary := make([]string, 0, len(sh.missed))
	for by, n := range sh.missed {
		summary = append(summary, fmt.Sprintf("%s=%d", by, n))
	}
	slices.Sort(summary)
	live := make([]string, 0, len(sh.live))
	for by, n := range sh.live {
		live = append(live, fmt.Sprintf("%s=%d", by, n))
	}
	slices.Sort(live)
	sh.wake, sh.due, sh.woke = nil, nil, nil
	if log := w.logger(); log != nil {
		log.Info("remediation: the shadow start is over", "armed", sh.armed, "counts", sh.armed && len(sh.blind) == 0 && len(sh.wide) == 0,
			"missed", strings.Join(summary, " "), "wokenLive", strings.Join(live, " "), "namedAndNeverPassed", left, "fanOuts", strings.Join(sh.wide, " "), "uncompared", strings.Join(sh.blind, " "))
	}
}

// shadowOf is the start's reckoning, nil when there is none.
// over reports whether the shadow start has ended.
func (sh *shadowStart) over() bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.closed
}

func (w *wakeTable) shadowOf() *shadowStart {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.shadow
}

func (w *wakeTable) logger() *slog.Logger {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.log
}

// shadowWait bounds how long the loop's first passes wait for the start's
// reckoning: the loop must never stand still on a comparison.
const shadowWait = time.Minute

// leaseHeld records when this manager came to hold the lease: the first
// word stands (the leader-only start's, before the reckoning's own).
func (sh *shadowStart) leaseHeld(at time.Time) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.leased.IsZero() {
		sh.leased = at
	}
}

// startedAt is when this manager came to hold the lease: the latest start.
func (sh *shadowStart) startedAt() time.Time {
	if sh == nil {
		return time.Time{}
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	return sh.leased
}

// wait blocks until the reckoning is made, has failed, or shadowWait has
// passed since the first pass asked; after that the start is not compared
// and no pass waits again.
func (sh *shadowStart) wait(ctx context.Context) {
	select {
	case <-sh.done:
		return
	default:
	}
	sh.mu.Lock()
	if sh.deadline.IsZero() {
		sh.deadline = time.Now().Add(shadowWait)
	}
	left := time.Until(sh.deadline)
	sh.mu.Unlock()
	if left <= 0 {
		return
	}
	t := time.NewTimer(left)
	defer t.Stop()
	select {
	case <-sh.done:
	case <-ctx.Done():
	case <-t.C:
		sh.mu.Lock()
		sh.closed = true // too late to hold what it would replay: not compared
		sh.mu.Unlock()
	}
}

// listedWithin is how long the reckoning waits for the resource kinds'
// initial lists.
func (sh *shadowStart) listedWithin() time.Duration {
	if sh.listed > 0 {
		return sh.listed
	}
	return resourcesListedWithin
}
