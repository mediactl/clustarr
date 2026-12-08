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

package admission

import (
	"strings"
	"sync"
	"time"
	"unique"

	"github.com/jonboulle/clockwork"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	transcodev1alpha1 "github.com/mediactl/clustarr/api/transcode/v1alpha1"
	"github.com/mediactl/clustarr/app/transcode/controller/pool"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
)

// The ledger's timings (loop spec §5.3).
const (
	// GrantPriority is the queue priority a grant, a directive or a changed
	// wait reason wakes its file at: above the initial list's LowPriority,
	// so a grant jumps the startup flood rather than expiring behind it.
	GrantPriority = 100
	// grantTTL is how long a grant nobody took lives.
	grantTTL = 2 * time.Minute
	// grantBackoffMax caps the backoff an expired grant puts its file on.
	grantBackoffMax = 30 * time.Minute
	// grantBackoffMin is the first backoff.
	grantBackoffMin = time.Minute
	// admissionBackstop is the longest an admission pass waits for the next.
	admissionBackstop = time.Minute
	// taskSweepEvery is how often the task sweep runs: it
	// withdraws a task no file answers for, which a pool would otherwise
	// pick up and encode.
	taskSweepEvery = 5 * time.Minute
)

// Options configures a Ledger.
type Options struct {
	Slots  map[string]int32 // --slots
	Window int              // --job-window; 0 is unlimited (§5.11)
	// GraftConcurrency is --graft-concurrency: standalone graft slots per
	// namespace (§5.13); 0 is graftplan.DefaultConcurrency.
	GraftConcurrency int
	Clock            clockwork.Clock // nil: the real clock
}

// Snapshot is one file's admission state as the transcode planner reads it.
type Snapshot = transcodeplan.Ledger

type entry struct {
	view       FileView
	observedAt time.Time
	// key is view.Key.String(), built once: the backlog sorts by it.
	key string
}

// compact returns v with its strings made cheap to keep for the life of the
// ledger (20,000 files held about 19 MB on talos, 2026-12-08). key is
// v.Key.String(), built once for the backlog's order: the view's name is a
// slice of it, so a file's name is stored once. The strings an observation
// may have sliced out of a large decoded document are cloned, so none keeps
// that document alive; the low-cardinality ones are interned, so a pool or
// a profile is stored once for every file that names it.
func compact(v FileView, key string) FileView {
	ns := len(v.Key.Namespace)
	v.Key = types.NamespacedName{Namespace: intern(v.Key.Namespace), Name: key[ns+1:]}
	v.UID = types.UID(strings.Clone(string(v.UID)))
	v.Pool = intern(v.Pool)
	v.Profile = intern(v.Profile)
	v.ProfileUID = types.UID(intern(string(v.ProfileUID)))
	v.Encoder = intern(v.Encoder)
	v.GraftReason = intern(v.GraftReason)
	v.GraftJobName = strings.Clone(v.GraftJobName)
	v.Class = transcodev1alpha1.Hardware(intern(string(v.Class)))
	v.Hardware = transcodev1alpha1.Hardware(intern(string(v.Hardware)))
	v.Phase = catalogv1alpha1.TranscodePhase(intern(string(v.Phase)))
	v.GraftPhase = catalogv1alpha1.GraftPhase(intern(string(v.GraftPhase)))
	return v
}

// intern is the one copy of s shared by every string equal to it; it also
// detaches s from whatever larger string it was sliced from.
func intern(s string) string {
	if s == "" {
		return ""
	}
	return unique.Make(s).Value()
}

type grant struct {
	kind    transcodeplan.GrantKind
	class   transcodev1alpha1.Hardware
	profile string
	expires time.Time
	inUse   bool
}

type backoff struct {
	until time.Time
	delay time.Duration
}

type wait struct{ reason, cause string }

// Ledger is admission's memory (loop spec §5.5): every file it has seen,
// the grants and directives it issued, and each pool's state. It writes
// nothing: the loop's transcode planner acts on what it grants, and the slim
// TranscodeProfile reconciler sizes the pools from what it counts. One
// mutex guards everything; every method is O(1) but Pass and the rebuild.
type Ledger struct {
	mu                sync.Mutex
	o                 Options
	clock             clockwork.Clock
	files             map[types.UID]*entry
	byKey             map[types.NamespacedName]types.UID
	grants            map[types.UID]*grant
	backoffs          map[types.UID]backoff
	directives        map[types.UID]transcodeplan.Directive
	pools             map[pool.Key]*PoolState
	devices           map[transcodev1alpha1.Hardware]transcodeplan.Device
	waits             map[types.UID]wait
	leaseMissingSince map[types.UID]time.Time
	publishFailed     map[types.UID]string
	withdrawFailed    map[types.UID]string
	profileUIDs       map[string]types.UID
	dispatched        map[pool.Key]int32
	rebuilt           bool
	waker             func(types.NamespacedName, int) // LoopSource's; nil until the loop starts
	// windowWaker is waker for a window grant's wake, marked as one (the
	// loop's start tells a file planned on admission's own grant from one
	// its start-up pass planned); nil falls back to waker.
	windowWaker func(types.NamespacedName, int)
	wake        chan event.GenericEvent // the admission pass, buffer 1
	profileWake chan event.GenericEvent // the slim TranscodeProfile reconciler, buffer 64
}

// NewLedger is an empty ledger: it grants nothing until Rebuild has run.
func NewLedger(o Options) *Ledger {
	clk := o.Clock
	if clk == nil {
		clk = clockwork.NewRealClock()
	}
	return &Ledger{
		o: o, clock: clk, files: map[types.UID]*entry{}, byKey: map[types.NamespacedName]types.UID{},
		grants: map[types.UID]*grant{}, backoffs: map[types.UID]backoff{}, directives: map[types.UID]transcodeplan.Directive{},
		pools: map[pool.Key]*PoolState{}, devices: map[transcodev1alpha1.Hardware]transcodeplan.Device{},
		waits: map[types.UID]wait{}, leaseMissingSince: map[types.UID]time.Time{}, publishFailed: map[types.UID]string{},
		withdrawFailed: map[types.UID]string{},
		profileUIDs:    map[string]types.UID{}, dispatched: map[pool.Key]int32{},
		wake: make(chan event.GenericEvent, 1), profileWake: make(chan event.GenericEvent, 64),
	}
}

// Observe merges one view: it replaces the entry only when (Seq, rank) is
// lexicographically >= the entry's (§5.5), so a stale view never frees a
// slot. A view whose UID differs from the one recorded under its key
// retires the old UID's entry (a file deleted and recreated under its name;
// the task sweep withdraws whatever the old UID left).
//
// It wakes a pass only when it gave one something to read (ADR-0025, part
// 4). Every file pass of the loop observes its file, whether or not the
// file moved, and each wake was a pass over every file in the ledger: on
// talos (2026-11-28) 1,590 passes in a settled 30 minutes, a fifth of the
// settled manager's CPU, nearly all of them answering an observation
// identical to the one before it. A pass reads the views and the grants,
// directives, waits and failure marks an observation can clear; when none
// of those changed there is nothing a pass would decide differently, and
// what changes with time alone is the pass's own next wake.
//
// A pass also reads things that are neither in the ledger nor watched:
// the encoders' health in clustarr-progress (Reconciler.devices). Those
// used to be re-read about once a second on the back of these wakes; they
// are now re-read at the next pass anything else causes, at most
// admissionBackstop later. ADR-0025's wave 2 owes each a cursor.
func (l *Ledger) Observe(v FileView) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur, had := l.files[v.UID]
	var before FileView
	if had {
		before = cur.view
	}
	held := l.heldLocked()
	l.observeLocked(v, l.clock.Now())
	now, has := l.files[v.UID]
	if had != has || (has && !now.view.same(before)) || held != l.heldLocked() {
		l.signalLocked()
	}
}

// ledgerHeld is how much of each thing an observation can add or clear the
// ledger holds: equal before and after one, with the file's view equal too,
// the observation changed nothing a pass reads.
type ledgerHeld struct {
	files, keys, grants, directives, waits, leaseMissing, publishFailed, withdrawFailed int
}

func (l *Ledger) heldLocked() ledgerHeld {
	return ledgerHeld{
		files: len(l.files), keys: len(l.byKey), grants: len(l.grants), directives: len(l.directives),
		waits: len(l.waits), leaseMissing: len(l.leaseMissingSince),
		publishFailed: len(l.publishFailed), withdrawFailed: len(l.withdrawFailed),
	}
}

func (l *Ledger) observeLocked(v FileView, now time.Time) bool {
	if old, ok := l.byKey[v.Key]; ok && old != v.UID {
		l.retireLocked(old)
	}
	cur, ok := l.files[v.UID]
	if ok && (v.Seq < cur.view.Seq || (v.Seq == cur.view.Seq && rank(v.Phase) < rank(cur.view.Phase))) {
		return false
	}
	l.storeLocked(v, cur, now)
	return true
}

// storeLocked records v over cur (which may be nil).
func (l *Ledger) storeLocked(v FileView, cur *entry, now time.Time) {
	if cur != nil && !v.EligibleKnown {
		v.Eligible, v.EligibleKnown = cur.view.Eligible, cur.view.EligibleKnown
	}
	if v.ProfileUID == "" {
		v.ProfileUID = l.profileUIDs[v.Profile]
	}
	key := v.Key.String()
	v = compact(v, key)
	l.files[v.UID] = &entry{view: v, observedAt: now, key: key}
	l.byKey[v.Key] = v.UID
	if g := l.grants[v.UID]; g != nil && !g.inUse {
		switch {
		case g.kind == transcodeplan.GrantGraftSlot:
			if graftHoldsSlot(v) {
				delete(l.grants, v.UID) // the graft slot is held by the block now
			}
		case windowPhase(v.Phase):
			delete(l.grants, v.UID) // the place is held by the block now
		case g.kind == transcodeplan.GrantDispatch:
			// A dispatch grant is a Planned file's: one observed with no
			// block (a clear) or a verdict holds no slot (§5.5).
			delete(l.grants, v.UID)
		}
	}
	if d, ok := l.directives[v.UID]; ok && (!slotPhase(v.Phase) || v.DispatchSeq != d.Seq) {
		delete(l.directives, v.UID) // acted on
	}
	if v.Phase != catalogv1alpha1.TranscodePhasePlanned {
		delete(l.waits, v.UID)
	}
	if !slotPhase(v.Phase) {
		delete(l.leaseMissingSince, v.UID)
		delete(l.publishFailed, v.UID)
		delete(l.withdrawFailed, v.UID)
	}
}

// graftHoldsSlot reports a view whose graft block holds a graft slot.
func graftHoldsSlot(v FileView) bool {
	return holdsGraftSlot(GraftFile{Phase: v.GraftPhase, Reason: v.GraftReason})
}

// Forget handles a NotFound pass: it drops the key's entry and its grant,
// and reports the UID it held and whether that file had a dispatch in
// flight or a grant, so the loop withdraws its task.
func (l *Ledger) Forget(key types.NamespacedName) (types.UID, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	uid, ok := l.byKey[key]
	if !ok {
		return "", false
	}
	e := l.files[uid]
	open := (e != nil && (slotPhase(e.view.Phase) || e.view.Phase == catalogv1alpha1.TranscodePhaseSwapping)) || l.grants[uid] != nil
	l.retireLocked(uid)
	l.signalLocked()
	return uid, open
}

// retireLocked drops every trace of uid.
func (l *Ledger) retireLocked(uid types.UID) {
	if e := l.files[uid]; e != nil {
		delete(l.byKey, e.view.Key)
	}
	delete(l.files, uid)
	delete(l.grants, uid)
	delete(l.backoffs, uid)
	delete(l.directives, uid)
	delete(l.waits, uid)
	delete(l.leaseMissingSince, uid)
	delete(l.publishFailed, uid)
	delete(l.withdrawFailed, uid)
}

// Snapshot is the file's admission state for the planner: its grant (kind
// and class), its directive, the wait reason admission wants written, and
// the device of the granted class.
func (l *Ledger) Snapshot(uid types.UID) Snapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.snapshotLocked(uid)
}

func (l *Ledger) snapshotLocked(uid types.UID) Snapshot {
	var s Snapshot
	if g := l.grants[uid]; g != nil && (g.inUse || l.clock.Now().Before(g.expires)) {
		s.Grant, s.Class, s.Device = g.kind, g.class, l.devices[g.class]
	}
	if d, ok := l.directives[uid]; ok {
		s.Directive = &d
	}
	w := l.waits[uid]
	s.WaitReason, s.WaitCause = w.reason, w.cause
	s.PublishFailed, s.WithdrawFailed = l.publishFailed[uid], l.withdrawFailed[uid]
	return s
}

// Device is the device class's pods last published, as the pass read it.
func (l *Ledger) Device(class transcodev1alpha1.Hardware) transcodeplan.Device {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.devices[class]
}

// Rebuilt reports whether the first quorum read has landed: before it the
// ledger grants nothing and the pool reconciler suspends nothing.
func (l *Ledger) Rebuilt() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rebuilt
}

func (l *Ledger) markRebuilt() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rebuilt = true
	l.signalLocked()
}

// setWaker installs the loop queue's add function (LoopSource).
func (l *Ledger) setWaker(f func(types.NamespacedName, int)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.waker = f
}

// enqueueLocked wakes the file key at prio, when the loop has started.
func (l *Ledger) enqueueLocked(key types.NamespacedName, prio int) {
	if l.waker != nil {
		l.waker(key, prio)
	}
}

// setWindowWaker installs the loop queue's add for a window grant's wake
// (LoopSource).
func (l *Ledger) setWindowWaker(f func(types.NamespacedName, int)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.windowWaker = f
}

// enqueueGrantLocked wakes a granted file: a window grant through
// windowWaker when there is one, marked as admission's own grant.
func (l *Ledger) enqueueGrantLocked(key types.NamespacedName, kind transcodeplan.GrantKind) {
	if kind == transcodeplan.GrantWindow && l.windowWaker != nil {
		l.windowWaker(key, GrantPriority)
		return
	}
	l.enqueueLocked(key, GrantPriority)
}

// signalLocked wakes the admission pass (non-blocking, buffer 1).
func (l *Ledger) signalLocked() {
	select {
	case l.wake <- event.GenericEvent{}:
	default:
	}
}

// Wake asks for one admission pass.
func (l *Ledger) Wake() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.signalLocked()
}

// ProfileWake is the slim TranscodeProfile reconciler's wake: a profile's
// per-pool dispatched count changed (§5.7 step 10).
func (l *Ledger) ProfileWake() <-chan event.GenericEvent { return l.profileWake }

// SetSlots replaces the per-class budget (a flag reload, and tests).
func (l *Ledger) SetSlots(slots map[string]int32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.o.Slots = slots
	l.signalLocked()
}

// SetWindow replaces the per-profile window (a flag reload, and tests).
func (l *Ledger) SetWindow(window int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.o.Window = window
	l.signalLocked()
}
