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
	"math"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	k8sevents "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/remediation/mediafilestatus"
	"github.com/mediactl/clustarr/app/transcode/admission"
	"github.com/mediactl/clustarr/app/transcode/grafttask"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/records"
)

// Defaults of the manager's --remediation-* flags (F3.4 binds them).
const (
	DefaultConcurrency         = 16
	DefaultBulkWritesPerSecond = 25
	DefaultBulkBurst           = 50
	DefaultIOWorkers           = 8
)

// Env is what Gather may read and what effects write through. Reader is the
// manager's cache; planners hold no writer.
type Env struct {
	Reader    client.Reader
	APIReader client.Reader
	Bus       events.Bus
	IO        *IOExecutor
	Pacer     *records.Pacer
	DataDir   string
	// StartMode is how this start finds its work (--remediation-start, D1):
	// the zero value is StartFull.
	StartMode StartMode
	// StartGate is the start gate the loop opens once a resumed start's
	// plan is queued (D3), shared with the consumers that wait on it; nil
	// is the loop's own.
	StartGate *StartGate
	// Events counts the Events recorded about each item, by the recorders
	// the kinds are given (noted.go): an Event a pass emits is a write of
	// that pass. Nil counts none.
	Events *EventNotes
}

// Config is the loop's tuning (--remediation-*).
type Config struct {
	Concurrency         int
	BulkWritesPerSecond int // 0 disables the status-write limiter
	BulkBurst           int
}

// Actuator runs after the effects against the applied status: replay, then
// rename (§3.9). It writes through c; wake asks for a pass that soon.
type Actuator interface {
	Name() string
	Act(ctx context.Context, env *Env, c client.Client, applied *catalogv1alpha1.MediaFile) (wake time.Duration, err error)
}

// actuatorOrder is §3.4 step 10's.
var actuatorOrder = []string{"replay", "rename"}

// Reconciler is the remediation loop.
type Reconciler struct {
	// Clock is the pass's clock; NewReconciler sets time.Now.
	Clock func() time.Time
	// Items is the item path (loop spec §3.12): the loop's second key type.
	// app/remediation/manager.Register sets it before SetupWithManager.
	Items ItemReconciler
	// Ledger is the transcode admission ledger the loop observes into and
	// takes grants from (loop spec §5.5); app/remediation/manager.Register
	// sets it, and transcode-admission shares it. Nil observes nothing.
	Ledger *admission.Ledger
	// SubtitleProfileWake is S1''s subtitleProfileWake (loop spec §2.13):
	// called when a file's subtitles profile or phase changes, never
	// blocking. app/remediation/manager.Register sets it; nil signals
	// nothing.
	SubtitleProfileWake func()
	c                   client.Client
	env                 *Env
	recorder            k8sevents.EventRecorder
	cfg                 Config
	planners            []Bound
	acts                []Actuator
	limiter             *WriteLimiter
	keys                keyStates
	// wakes is what asked for each queued key (wakes.go); watched the
	// loop's one watch a kind, once it is set up.
	wakes   *wakeTable
	watched *watches
	// passes counts the passes running and refuses them once the loop is
	// stopping (stop.go).
	passes passGate
	// Progress, when set before SetupWithManager, is told what the loop
	// does that a start needs to know (floors.go). Nil records nothing.
	Progress ProgressWriter
	// Start, when set with Progress, is what the last manager recorded: the
	// loop reckons from it what a start that passed only what changed would
	// wake, and holds the start-up pass against that (shadow.go).
	Start StartReader
	// AuditPeriod is the pacer's audit period (--audit-period); zero is
	// DefaultAuditPeriod.
	AuditPeriod time.Duration
	// Library feeds the library kinds from their change feeds (the
	// ADR-0025 batch, E2); the manager's cache holds none, so a loop that
	// watches one needs it.
	Library *library.Store
	// FeedFloors are where a loop with no start plan (no Progress or
	// Start: a test rig) follows each library kind's feed from, by kind,
	// read before anything it must see was written. A loop with a plan
	// follows each from its head.
	FeedFloors map[string]int64
	// ResetConsumers, when set, resets the consumers the start gate holds,
	// under resume, before it opens (D7).
	ResetConsumers func(context.Context) error
	// OnPassed, when set, is told of each pass that ended well and when it
	// began (the delivery book's Passed, D6).
	OnPassed func(k Key, began time.Time)
	// IndexCheck, when set, holds the object an audit pass read to its
	// index rows (C4; the architect's condition on D-2).
	IndexCheck IndexChecker
	// fanOut is the loop's rate-limited enqueue for an event naming many
	// keys (C3); nil until SetupWithManager, and without a pacer reader.
	fanOut *FanOut
}

// FanOut is the loop's fan-out (nil when the loop has no recorded
// progress): what an event naming many keys hands them to.
func (r *Reconciler) FanOut() *FanOut { return r.fanOut }

// NewReconciler binds the planners in Order and the actuators in their order.
func NewReconciler(c client.Client, env *Env, rec k8sevents.EventRecorder, cfg Config, planners []Bound, actuators ...Actuator) (*Reconciler, error) {
	seen := map[PlannerName]bool{}
	for _, p := range planners {
		if seen[p.Name()] {
			return nil, fmt.Errorf("remediation: planner %q is bound twice", p.Name())
		}
		seen[p.Name()] = true
		if !slices.Contains(Order, p.Name()) && p.Name() != PlannerAdopt {
			return nil, fmt.Errorf("remediation: planner %q is not in remediation.Order", p.Name())
		}
	}
	sorted := slices.Clone(planners)
	slices.SortStableFunc(sorted, func(a, b Bound) int { return orderIndex(a.Name()) - orderIndex(b.Name()) })
	acts := slices.Clone(actuators)
	slices.SortStableFunc(acts, func(a, b Actuator) int {
		return slices.Index(actuatorOrder, a.Name()) - slices.Index(actuatorOrder, b.Name())
	})
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = DefaultConcurrency
	}
	if cfg.BulkBurst <= 0 {
		cfg.BulkBurst = DefaultBulkBurst
	}
	r := &Reconciler{
		Clock: time.Now, c: c, env: env, recorder: rec, cfg: cfg, planners: sorted, acts: acts,
		limiter: NewWriteLimiter(cfg.BulkWritesPerSecond, cfg.BulkBurst),
		wakes:   newWakeTable(),
	}
	mode := StartFull
	if env != nil && env.StartMode != "" {
		mode = env.StartMode
	}
	r.wakes.passesAll = mode.PassesAll()
	r.wakes.mode = mode
	if env != nil {
		r.wakes.gate = env.StartGate
	}
	if r.wakes.gate == nil {
		r.wakes.gate = NewStartGate()
	}
	if mode.PassesAll() {
		r.wakes.gate.Open() // a full start: the old order holds
	}
	for _, m := range []StartMode{StartFull, StartResume} {
		metrics.RemediationStartMode.WithLabelValues(string(m)).Set(map[bool]float64{true: 1}[m == mode])
	}
	r.wakes.clock = func() time.Time { // the passes' clock, which a test may set after this
		if r.Clock != nil {
			return r.Clock()
		}
		return time.Now()
	}
	return r, nil
}

func orderIndex(n PlannerName) int {
	if n == PlannerAdopt {
		return -1
	}
	return slices.Index(Order, n)
}

// PlannerNames is the bound planners' names in the order a pass runs them.
func (r *Reconciler) PlannerNames() []PlannerName {
	out := make([]PlannerName, 0, len(r.planners))
	for _, p := range r.planners {
		out = append(out, p.Name())
	}
	return out
}

// Reconcile runs one key's pass: a file key's (§3.4), or an item key's
// through Items (§3.12).
func (r *Reconciler) Reconcile(ctx context.Context, k Key) (reconcile.Result, error) {
	// A stopping loop begins no pass (stop.go): the key keeps what it held.
	if !r.passes.enter() {
		return reconcile.Result{}, nil
	}
	defer r.passes.leave()
	// The start's reckoning holds what it would replay before any pass can
	// release it (shadow.go): the first passes wait for it.
	if sh := r.wakes.shadowOf(); sh != nil {
		sh.wait(ctx)
	}
	var began uint64
	if progress := r.wakes.writer(); progress != nil {
		began = progress.Begin(k) // before the notes are taken: what asks from here on is the next pass's
	}
	passBegan := r.wakes.moment()
	// The pass's record; one a caller already made (Reported: a test that
	// reads the pass's own account) is the one this pass fills.
	info, _ := ctx.Value(passInfoKey{}).(*passInfo)
	if info == nil {
		info = &passInfo{}
	}
	ctx = context.WithValue(withTriggers(logging.Subsystem(ctx, "remediation"), r.wakes.take(k)), passInfoKey{}, info)
	defer r.wakes.done()
	// The pass's lists of a library kind are read once (the architect,
	// 2026-12-02: its stages and its kind's own pass each listed a series'
	// Episodes, 41% of the settled manager's allocation); a write through
	// the store forgets them, and they end with the pass.
	ctx, doneLists := library.WithListMemo(ctx)
	defer doneLists()
	// An audit pass's key's due as it stood before the pass (its own flush
	// may move it): the drift line needs it (C4); and when the key was last
	// passed before it, which tells a key the start should have woken from
	// an event mapping missed in steady state (condition B).
	var dueBefore, lastPass time.Time
	if auditOnly(Triggers(ctx)) && r.Start != nil {
		dueBefore, _ = r.Start.DueOf(ctx, k)
		lastPass, _ = r.Start.PassedAt(ctx, k)
	}
	res, err := r.pass(ctx, k)
	// What this pass leaves its next (read when no source asks meanwhile: a
	// due time's requeue is the timer's, anything sooner a retry), and what
	// it leaves on record (floors.go).
	timed := res.Priority != nil && *res.Priority == PriorityTimed
	now := r.wakes.moment()
	r.wakes.ended(ctx, k, began, info, reconcileResult{after: res.RequeueAfter, timed: timed}, err, now)
	if err == nil && r.OnPassed != nil {
		// What the pass rendered is in status: an advisory waiting on it is
		// acked (D6).
		r.OnPassed(k, passBegan)
	}
	if planner, drifted := driftOf(Triggers(ctx), dueBefore, now, info); drifted && err == nil {
		countAuditDrift(ctx, k, Triggers(ctx), planner, info.fields, driftAt{started: r.wakes.shadowOf().startedAt(), lastPass: lastPass, now: now,
			providerAhead: providerAheadOfDue(k.Kind, dueBefore, now, info.writers)})
	}
	r.auditIndex(ctx, info)
	// A due beyond the loader's window is on the key's progress row now
	// (ended): the loader brings it back, so the queue does not hold it --
	// across a restart it would be lost, and for hours it is memory (C2).
	if timed && err == nil && res.RequeueAfter > dueWindow && r.dueLoader() {
		res.RequeueAfter, res.Priority = 0, nil
	}
	return res, err
}

func (r *Reconciler) pass(ctx context.Context, k Key) (reconcile.Result, error) {
	if k.Kind != KindMediaFile {
		return r.Items.Reconcile(ctx, k)
	}
	defer observePhase(KindMediaFile, PassPhaseTotal, time.Now())
	return r.reconcileFile(ctx, k.NamespacedName())
}

// Pass phases, clustarr_remediation_pass_seconds' phase label.
const (
	PassPhaseTotal   = "total"
	PassPhaseStages  = "stages"
	PassPhaseItem    = "item"
	PassPhaseSets    = "sets"
	PassPhaseEffects = "effects"
)

// observePhase records phase of a kind's pass as begun at start.
func observePhase(kind KeyKind, phase string, start time.Time) {
	metrics.RemediationPassSeconds.WithLabelValues(string(kind), phase).Observe(time.Since(start).Seconds())
}

// Pass outcomes, clustarr_remediation_passes_total's outcome label.
const (
	passApplied   = "applied"
	passUnchanged = "unchanged"
	// passNoop is an item pass that sent its catalog apply and changed
	// nothing: the store wrote none of what it sent (the architect,
	// 2026-12-02; "applied" read as "changed" once too often).
	passNoop     = "noop"
	passConflict = "conflict"
	passStale    = "stale"
	passPaced    = "paced"
	passError    = "error"
)

func (r *Reconciler) count(ctx context.Context, outcome string, res reconcile.Result) reconcile.Result {
	metrics.RemediationPassesTotal.WithLabelValues(string(KindMediaFile), outcome, Triggers(ctx)[0]).Inc()
	return res
}

// reconcileFile is one file's pass (§3.4).
func (r *Reconciler) reconcileFile(ctx context.Context, nn types.NamespacedName) (reconcile.Result, error) {
	ctx, span := tracing.Start(ctx, "remediation.Reconcile", trace.WithAttributes(
		attribute.String("key.kind", string(KindMediaFile)),
		attribute.String("key.namespace", nn.Namespace), attribute.String("key.name", nn.Name)))
	defer span.End()
	ctx = logging.With(ctx, "mediafile", nn.Name, "namespace", nn.Namespace)
	ks := r.keys.get(nn)

	// 1. Load.
	var mf catalogv1alpha1.MediaFile
	if err := r.env.Reader.Get(ctx, nn, &mf); err != nil {
		if apierrors.IsNotFound(err) {
			r.keys.forget(nn)
			r.forgetTranscode(ctx, nn)
			r.forgetGraftJobs(ctx, nn)
			notePassGone(ctx)
			return reconcile.Result{}, nil
		}
		return r.count(ctx, passError, reconcile.Result{RequeueAfter: ks.transientBackoff(), Priority: new(0)}), nil
	}
	notePassObject(ctx, string(mf.UID))
	notePassParents(ctx, ItemKeys(&mf))
	notePassRead(ctx, &mf)
	if k8s.IsDeleting(&mf) {
		return reconcile.Result{}, nil
	}

	// 2. View.
	now := metav1.NewTime(r.Clock().UTC().Truncate(time.Second))
	v := &View{File: mf.DeepCopy(), Now: now, seqFloor: mf.Status.LastSeq}
	if r.Ledger != nil {
		v.Ledger = r.Ledger.Snapshot(mf.UID)
		// A grant the transcode planner took but did not confirm -- a
		// conflict, an error, a panic -- goes back (§5.5).
		defer r.Ledger.ReleaseUnconfirmed(mf.UID)
	}
	v.Prev = &v.File.Status
	v.Stale = ks.stale(mf.UID, v.Prev, now.Time)
	// A block left under a hash these bytes had at an earlier path is
	// carried to the probe hash before any planner reads it
	// (MediaFileStatus.CarryBytes); carried forces the status write below,
	// since the view the pass compares its render with now holds it too.
	carried := v.Prev.CarryBytes()
	v.Draft = v.Prev.DeepCopy()

	// 3. Gather. A planner after the probe gathers nothing while the stored
	// probe is pending: it would read a summary of bytes that are gone
	// (§3.5's structural gate; W4.14's replacement).
	gated := r.gate()
	prevCurrent := (&catalogv1alpha1.MediaFile{Status: *v.Prev}).ProbeCurrent()
	ins := make([]any, len(r.planners))
	fails := make([]outcome, len(r.planners))
	skipped := make([]bool, len(r.planners))
	// The planners gather through one pass reader: the file's item and its
	// Series are read once for all of them (passReader).
	env := *r.env
	env.Reader = newPassReader(r.env.Reader)
	for i, p := range r.planners {
		if !p.Applies(v.File) {
			continue
		}
		if gated[i] && !prevCurrent {
			skipped[i] = true
			continue
		}
		fails[i] = r.isolate(ctx, p.Name(), "gather", gatherTimeout(p.Name()), func(ctx context.Context) error {
			in, err := p.gather(ctx, &env, v)
			ins[i] = in
			return err
		})
	}

	// 4. Plan, in Order, each over the draft the planners before it left.
	results := make([]Result, len(r.planners))
	for i, p := range r.planners {
		next := v.Draft.DeepCopy()
		switch {
		case gated[i] && !v.ProbeCurrent():
			p.Copy(v.Prev, next) // §3.5: its last block, while the probe is pending
		case gated[i] && skipped[i]:
			p.Copy(v.Prev, next) // the probe landed this pass; its Gather did not run
			results[i] = Result{Again: true}
		case !p.Applies(v.File):
			p.Copy(&catalogv1alpha1.MediaFileStatus{}, next)
		case fails[i].failed():
			p.Copy(v.Prev, next)
		default:
			out := v.Draft.DeepCopy()
			fails[i] = r.isolate(ctx, p.Name(), "plan", 0, func(context.Context) error {
				var err error
				results[i], err = p.plan(v, ins[i], out)
				return err
			})
			if fails[i].failed() {
				results[i] = Result{}
				p.Copy(v.Prev, next)
			} else {
				p.Copy(out, next)
			}
		}
		v.Draft = next
		if p.Name() == PlannerProbe {
			v.Main = results[i].Main
			// When the probe took a change of path alone this pass, the
			// later planners' blocks follow the bytes to their new hash in
			// the same status write, so no stored status ever reads as a
			// file that changed. Those planners are gated while the stored
			// probe is pending and copy v.Prev's block, so it is carried in
			// v.Prev as well as in the draft; their own pass comes next and
			// finds the blocks about the bytes it has.
			carried = v.Prev.CarryBytesTo(v.Draft.ProbeHash, v.Draft.FormerProbeHashes) || carried
			carried = v.Draft.CarryBytes() || carried
		}
	}

	// 5. Loop-owned fields.
	draft := v.Draft
	draft.ObservedGeneration = mf.Generation
	draft.LastSeq = v.seqFloor
	r.markPlannerConditions(&mf, &draft.Conditions, fails, ks)
	k8s.MarkDeadLettered(&mf, &draft.Conditions)                  // §2.8: the loop's own condition
	renderedValue, drops := mediafilestatus.Render(v.Prev, draft) // F2.2: clamp, C1, a stored value never re-clamped
	rendered := &renderedValue

	// 6. Main resource.
	viewRV, viewGen := mf.ResourceVersion, mf.Generation
	if mac, changed := renderMain(&mf, rendered, v.Main); changed {
		applied, err := k8s.Apply(ctx, r.c, k8s.ManagerCatalog, mac.WithResourceVersion(mf.ResourceVersion))
		switch {
		case apierrors.IsConflict(err):
			return r.count(ctx, passConflict, reconcile.Result{RequeueAfter: ks.conflictBackoff(), Priority: new(0)}), nil
		case err != nil && IsTransient(err):
			return r.count(ctx, passError, reconcile.Result{RequeueAfter: ks.transientBackoff(), Priority: new(0)}), nil
		case err != nil:
			return reconcile.Result{}, fmt.Errorf("remediation: main apply: %w", err)
		}
		if applied.ObjectMetaApplyConfiguration != nil {
			viewRV, viewGen = ptr.Deref(applied.ResourceVersion, viewRV), ptr.Deref(applied.Generation, viewGen)
		}
		rendered.ObservedGeneration = viewGen // the loop's own spec change is observed
	}

	// 7. Status: one compare-and-swap at the resourceVersion the pass
	// planned from (or its own main apply returned).
	changed := carried || !equality.Semantic.DeepEqual(normalize(rendered), normalize(v.Prev))
	if changed && !anyUnpaced(results) {
		if wait := r.limiter.Admit(mf.UID, now.Time); wait > 0 {
			return r.count(ctx, passPaced, reconcile.Result{RequeueAfter: wait, Priority: new(PriorityTimed)}), nil
		}
	}
	outcomeLabel := passUnchanged
	appliedStatus := v.Prev
	observed := v.Prev
	if changed {
		// The stored object, not the view: the view's status may hold
		// blocks carried to the probe hash (CarryBytes), and compared with
		// it a pass that only carried would read as already stored.
		_, ok, err := k8s.PatchStatusCAS(ctx, viewReader{obj: &mf, rv: viewRV, gen: viewGen}, r.c, k8s.ManagerCatalog,
			nn, newMediaFile, func(fresh *catalogv1alpha1.MediaFile) (*catalogac.MediaFileApplyConfiguration, bool, error) {
				if equality.Semantic.DeepEqual(normalize(rendered), normalize(&fresh.Status)) {
					return nil, true, nil
				}
				ac, err := statusApply(fresh.Name, fresh.Namespace, rendered)
				return ac, false, err
			}, 1)
		switch {
		case apierrors.IsConflict(err):
			return r.count(ctx, passConflict, reconcile.Result{RequeueAfter: ks.conflictBackoff(), Priority: new(0)}), nil
		case err != nil && IsTransient(err):
			return r.count(ctx, passError, reconcile.Result{RequeueAfter: ks.transientBackoff(), Priority: new(0)}), nil
		case err != nil:
			return reconcile.Result{}, fmt.Errorf("remediation: status apply: %w", err)
		}
		observed = rendered // applied now, or already what is stored
		if ok {
			ks.remember(mf.UID, rendered, now.Time)
			appliedStatus, outcomeLabel = rendered, passApplied
			notePassWrote(ctx, "status")
			// Which blocks of the file's status moved, by name: what a miss
			// held against a start's reckoning is read by.
			notePassFields(ctx, itemstatus.MovedFields(statusOf{v.Prev}, statusOf{rendered}))
			r.countRecords(results)
			r.emitDrops(&mf, drops)
		}
	} else if v.Stale {
		// The cache has not caught up with this process's last apply: a
		// quiet pass now would end on a view that is behind (§3.7).
		return r.count(ctx, passStale, reconcile.Result{RequeueAfter: ks.conflictBackoff(), Priority: new(0)}), nil
	}

	// The admission ledger counts the file from the status that is stored
	// now, never from a stale view (§3.4 step 8, §5.5).
	r.observeTranscode(&mf, observed, results)

	// 8. Effects, in Order, after the status that owes them landed.
	var casMissed, transient, withdrew bool
	var paced []PlannerName // planners every effect of which that ran was a paced request
	unpaced := false
	for i, p := range r.planners {
		if len(results[i].Effects) == 0 {
			continue
		}
		eo := r.runEffects(ctx, string(mf.UID), p, results[i].Effects)
		if !eo.failed.failed() {
			noteEffects(ctx, string(p.Name()), results[i].Effects) // its effects ran
			if left, all := pacedEffects(results[i].Effects); left && all {
				paced = append(paced, p.Name())
			} else if left {
				unpaced = true
			}
		}
		casMissed = casMissed || eo.casMiss
		transient = transient || eo.transient
		withdrew = withdrew || eo.withdrew
		if eo.failed.failed() {
			ks.effectFailures[p.Name()] = eo.failed
		} else {
			delete(ks.effectFailures, p.Name())
		}
	}
	notePacedStatus(ctx, paced, unpaced)
	r.emitEvents(&mf, appliedStatus, results)

	// 9. Actuators, against the applied status.
	appliedFile := v.File.DeepCopy()
	appliedFile.Status = *appliedStatus
	if v.Main != nil && v.Main.Path != "" {
		appliedFile.Spec.Path, appliedFile.Spec.SizeBytes, appliedFile.Spec.ModTime = v.Main.Path, v.Main.SizeBytes, v.Main.ModTime
	}
	appliedFile.ResourceVersion, appliedFile.Generation = viewRV, viewGen
	var wakes []time.Duration
	for _, a := range r.acts {
		wake, err := a.Act(ctx, r.env, r.c, appliedFile)
		if err != nil {
			if !IsTransient(err) {
				logging.FromContext(ctx).Warn("remediation: actuator failed", "actuator", a.Name(), "err", err)
			}
			transient = true
		}
		if wake > 0 {
			wakes = append(wakes, wake)
		}
	}

	// 10. Result. A withdrawal that landed owes the pass that reads its
	// withdrawn record and closes the block (§5.10), which nothing else
	// wakes: this pass's apply is status-only (§3.3) and the records waker
	// skips the loop's own withdrawn (S16 to S21). It requeues as Again does.
	res := r.result(ks, now.Time, results, fails, wakes, casMissed || withdrew, transient)
	if !casMissed && !transient && !slices.ContainsFunc(fails, outcome.failed) {
		ks.clean()
	}
	return r.count(ctx, outcomeLabel, res), nil
}

// result is §3.11: the earliest Due and actuator wake, floored at 1 s;
// Again, a CAS miss or a landed withdrawal (soon) in 1 s at priority 0; a
// transient fault on the per-key backoff; a planner error or panic after
// plannerFailedRetry.
func (r *Reconciler) result(ks *keyState, now time.Time, results []Result, fails []outcome, wakes []time.Duration,
	soon, transient bool,
) reconcile.Result {
	var after time.Duration
	shorten := func(d time.Duration) {
		if after == 0 || d < after {
			after = d
		}
	}
	for _, res := range results {
		if !res.Due.IsZero() {
			shorten(max(res.Due.Sub(now), time.Second))
		}
	}
	for _, w := range wakes {
		shorten(w)
	}
	prio := PriorityTimed
	if anyAgain(results) || soon || slices.ContainsFunc(fails, outcome.casMiss) {
		shorten(time.Second)
		prio = 0
	}
	if transient || slices.ContainsFunc(fails, outcome.transient) {
		shorten(ks.transientBackoff())
	}
	if anyFailed(fails) || len(ks.effectFailures) > 0 {
		shorten(plannerFailedRetry)
	}
	if after == 0 {
		return reconcile.Result{}
	}
	return reconcile.Result{RequeueAfter: after, Priority: new(prio)}
}

// markPlannerConditions sets each planner's <Planner>PlannerError from its
// isolation outcome (an error or panic sets it, success removes it, a
// transient fault or a CAS miss leaves it as it stands) or, failing that,
// from an effect failure remembered from the last pass.
func (r *Reconciler) markPlannerConditions(mf *catalogv1alpha1.MediaFile, conds *[]metav1.Condition, fails []outcome, ks *keyState) {
	for i, p := range r.planners {
		typ := conditionFor(p.Name())
		if typ == "" {
			continue
		}
		o := fails[i]
		if !o.failed() {
			if ef, ok := ks.effectFailures[p.Name()]; ok {
				o = ef
			}
		}
		switch {
		case o.transient(), o.casMiss():
		case o.failed():
			reason := catalogv1alpha1.MediaFileReasonPlannerError
			if o.reason == failPanic {
				reason = catalogv1alpha1.MediaFileReasonPlannerPanic
			}
			k8s.MarkTrue(mf, conds, typ, reason, "%s", k8s.ClampText(o.message, k8s.MaxConditionMessage))
		default:
			k8s.RemoveCondition(conds, typ)
		}
	}
}

// emitEvents records each planner's Events on the file (recorder
// "mediafile", action the planner's name unless the Event names one).
func (r *Reconciler) emitEvents(mf *catalogv1alpha1.MediaFile, _ *catalogv1alpha1.MediaFileStatus, results []Result) {
	if r.recorder == nil {
		return
	}
	for i, res := range results {
		for _, e := range res.Events {
			action := e.Action
			if action == "" {
				action = string(r.planners[i].Name())
			}
			r.recorder.Eventf(mf, nil, e.Type, e.Reason, action, "%s", e.Message)
		}
	}
}

// emitDrops records one Warning Event per entry Render dropped (F2.2: a path
// or name over its cap is dropped, never truncated).
func (r *Reconciler) emitDrops(mf *catalogv1alpha1.MediaFile, drops []mediafilestatus.Drop) {
	if r.recorder == nil {
		return
	}
	for _, d := range drops {
		r.recorder.Eventf(mf, nil, corev1.EventTypeWarning, mediafilestatus.EventReasonEntryDropped, "render",
			"%s dropped: %s (%d bytes)", d.Field, d.Reason, d.Bytes)
	}
}

// countRecords counts each planner's record notes once its apply landed.
func (r *Reconciler) countRecords(results []Result) {
	for i, res := range results {
		for _, n := range res.Records {
			if n.TimedOut {
				metrics.RecordTimeoutsTotal.WithLabelValues(string(r.planners[i].Name())).Inc()
				continue
			}
			metrics.RecordIncorporationsTotal.WithLabelValues(string(r.planners[i].Name()), n.State).Inc()
		}
	}
}

func anyUnpaced(rs []Result) bool {
	return slices.ContainsFunc(rs, func(r Result) bool { return r.Unpaced })
}

func anyAgain(rs []Result) bool {
	return slices.ContainsFunc(rs, func(r Result) bool { return r.Again })
}

// anyFailed reports an error or a panic: a transient fault and a CAS miss
// set no condition and retry on their own timers.
func anyFailed(os []outcome) bool {
	return slices.ContainsFunc(os, func(o outcome) bool { return o.failed() && !o.transient() && !o.casMiss() })
}

// gate marks every planner after the probe planner in Order, when one is
// bound (§3.5's structural gate; TestNoPlannerPlansFromAPendingProbe).
func (r *Reconciler) gate() []bool {
	out := make([]bool, len(r.planners))
	probe := slices.IndexFunc(r.planners, func(p Bound) bool { return p.Name() == PlannerProbe })
	if probe < 0 {
		return out
	}
	for i := probe + 1; i < len(r.planners); i++ {
		out[i] = true
	}
	return out
}

// FeedErrors are the loop's library-kind sources that answer no change
// feed (E2): a handler that is no map, or a predicate that is no projector
// (k8s.ProjectorOf), with no Feed of its own. Each would fail its kind's
// watch at Start; SetupWithManager refuses them when the loop reads the
// library kinds through their feeds, and they are worked out whether or not
// it does, so a test of the loop as registered fails without a store
// (TestEveryLibraryKindSourceAnswersAFeed).
func (r *Reconciler) FeedErrors() []error {
	if r.watched == nil {
		return nil
	}
	var errs []error
	for _, t := range r.watched.order {
		for _, s := range r.watched.by[t].subs {
			if s.feedErr != nil {
				errs = append(errs, s.feedErr)
			}
		}
	}
	return errs
}

// SetupWithManager registers the loop as controller "mediafile": S1, then
// every source a bound planner or actuator declares, deduplicated by name,
// then the item path's sources (the item arm of the MediaFile source and
// each item kind's Watches, §3.12).
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := builder.TypedControllerManagedBy[Key](mgr).Named(ControllerName)
	r.wakes.mu.Lock()
	r.wakes.progress = r.Progress
	r.wakes.mu.Unlock()
	// One watch a kind, its sources in the order registered (watchmux.go).
	ws := newWatches(r.wakes)
	if r.Library != nil {
		// The library kinds are watched through their change feeds (E2).
		ws.lib = r.Library
		r.wakes.feeds = true
	}
	// With no start plan, nothing replays what changed before the feeds
	// were first read: each is followed from the floor it is handed.
	ws.planned, ws.floors = r.Progress != nil && r.Start != nil, r.FeedFloors
	// S1's Create adds the file's own key and nothing else (the subtitle
	// profiles' wake is an update's and a delete's): pure for a replay.
	s1Projs, s1Feed := mediaFileFeed(r.SubtitleProfileWake, r.vacated)
	ws.addFeed("S1", &catalogv1alpha1.MediaFile{}, Pure(mediaFileEvents(r.SubtitleProfileWake, r.vacated)), s1Feed, s1Projs)
	seen := map[string]bool{}
	var watchers []Watcher
	for _, p := range r.planners {
		if w, ok := p.unwrap().(Watcher); ok {
			watchers = append(watchers, w)
		}
	}
	for _, a := range r.acts {
		if w, ok := a.(Watcher); ok {
			watchers = append(watchers, w)
		}
	}
	for _, w := range watchers {
		srcs, err := w.Sources(mgr)
		if err != nil {
			return err
		}
		for _, s := range srcs {
			if seen[s.Name] {
				continue
			}
			seen[s.Name] = true
			if s.Raw != nil {
				b = b.WatchesRawSource(r.wakes.tagSource(s.Name, s.Raw))
				continue
			}
			ws.addSource(s)
		}
	}
	b, err := r.Items.watch(mgr, b, seen, ws)
	if err != nil {
		return err
	}
	if err := ws.needStore(); err != nil {
		return err
	}
	b = ws.register(b, mgr.GetCache())
	r.watched = ws
	if r.Library != nil {
		// A library kind's source with no feed would fail its kind's watch
		// at Start and stop the manager (2026-12-02: the artist's rollup
		// watch of Album): refused here, at registration.
		if errs := r.FeedErrors(); len(errs) > 0 {
			return errors.Join(errs...)
		}
	}
	if due, ok := r.Start.(DueReader); ok && r.Progress != nil {
		b = b.WatchesRawSource(r.wakes.tagSource(TriggerDue, &dueSource{reader: due}))
	}
	// The keys with work in flight, read by the start (D2).
	if ir, ok := r.Start.(InflightReader); ok {
		r.wakes.inflight = func(ctx context.Context) ([]Key, error) { return InflightKeys(ctx, ir, r.env.Reader) }
	}
	// The fan-out notes each add under the trigger of the event that named
	// it, so it is registered untagged; the pacer's adds are its own.
	if pr, ok := r.Start.(PacerReader); ok && r.Progress != nil {
		r.fanOut = &FanOut{w: r.wakes}
		b = b.WatchesRawSource(r.fanOut)
		// The pacer tags each lane's adds with its own trigger.
		r.wakes.named(TriggerPacer)
		r.wakes.named(TriggerVersion)
		pacer := NewPacer(pr, r.AuditPeriod, r.fanOut)
		pacer.w = r.wakes
		b = b.WatchesRawSource(pacer)
		if inv, ok := r.Start.(InvariantReader); ok {
			r.wakes.named(TriggerInvariant)
			b = b.WatchesRawSource(&invariantRunner{reader: inv, fanOut: r.fanOut})
		}
	}
	if r.Progress != nil && r.Start != nil {
		b = b.WatchesRawSource(r.wakes.tagSource(triggerOwed, owedSource{reader: r.Start}))
		b = b.WatchesRawSource(r.wakes.tagSource(triggerReckon, reckonSource{keys: r.wakes.reckoned}))
	}
	planDone := make(chan struct{})
	if (r.wakes.mode == StartResume || r.Library != nil) && r.Progress != nil && r.Start != nil {
		// A start's plan reaches the queue here, each key under its reason,
		// through the fan-out (D3): a resumed start's, and a full start's
		// every key when the library kinds are fed by their feeds, which
		// have no initial list (E2).
		for _, reason := range planReasons {
			r.wakes.named(planTrigger(reason))
		}
		b = b.WatchesRawSource(planSource{w: r.wakes, keys: r.wakes.planned, fanOut: func() *FanOut { return r.fanOut }, done: planDone})
	}
	if r.wakes.mode != StartResume || r.Progress == nil || r.Start == nil {
		// No plan to wait for: nothing holds the gate.
		r.wakes.gate.Open()
	}
	if r.Progress != nil && r.Start != nil {
		sh := &shadowStart{done: make(chan struct{}), reader: r.Start, missed: map[string]int{}, live: map[string]int{}}
		r.wakes.mu.Lock()
		r.wakes.shadow = sh
		r.wakes.mu.Unlock()
		// From the first event the loop keeps each resource's first
		// version and holds its early handled versions for the reckoning.
		r.wakes.awaitResources()
		if err := mgr.Add(k8s.LeaderOnly(func(ctx context.Context) error {
			sh.leaseHeld(r.wakes.moment()) // a leader-only runnable starts once the lease is held
			log := logging.FromContext(logging.Subsystem(ctx, "remediation"))
			r.wakes.mu.Lock()
			r.wakes.log = log
			passesAll := r.wakes.passesAll
			r.wakes.mu.Unlock()
			mode := StartFull
			if r.env != nil && r.env.StartMode != "" {
				mode = r.env.StartMode
			}
			log.Info("remediation: the loop starts", "startMode", mode, "passesAll", passesAll)
			get := func(ctx context.Context, m *watchMux, nn types.NamespacedName) (client.Object, error) {
				o := m.obj.DeepCopyObject().(client.Object)
				return o, r.env.Reader.Get(ctx, nn, o)
			}
			list := func(ctx context.Context, m *watchMux) ([]client.Object, error) {
				gvk, err := apiutil.GVKForObject(m.obj, mgr.GetScheme())
				if err != nil {
					return nil, err
				}
				gvk.Kind += "List"
				l, err := mgr.GetScheme().New(gvk)
				if err != nil {
					return nil, err
				}
				ol, ok := l.(client.ObjectList)
				if !ok {
					return nil, fmt.Errorf("remediation: %s is no list", gvk.Kind)
				}
				if err := r.env.Reader.List(ctx, ol, client.UnsafeDisableDeepCopy); err != nil {
					return nil, err
				}
				items, err := meta.ExtractList(ol)
				if err != nil {
					return nil, err
				}
				out := make([]client.Object, 0, len(items))
				for _, it := range items {
					if o, ok := it.(client.Object); ok {
						out = append(out, o)
					}
				}
				return out, nil
			}
			if err := r.wakes.reckon(ctx, ws, get, list); err != nil {
				// No reckoning: under full nothing is compared, and the
				// start-up pass runs as it always has; under resume the
				// start falls back to passing every key (D5).
				log.Warn("remediation: the start's reckoning could not be made; this start is not compared", "err", err)
				if mode == StartResume {
					reason := fallbackReckonFailed
					if errors.Is(err, errReckonedLate) {
						reason = fallbackReckonLate
					}
					r.wakes.fallBack(ctx, reason, func(ctx context.Context) ([]Key, error) { return r.allKeys(ctx, ws, list) })
				}
			}
			close(sh.done)
			if mode == StartResume {
				// The gate opens once the plan's keys are queued: the
				// records' wakers and the intake bind after them.
				select {
				case <-planDone:
				case <-ctx.Done():
					return nil
				}
				if r.ResetConsumers != nil {
					// What the last leader held is redelivered at once (D7).
					if err := r.ResetConsumers(ctx); err != nil {
						log.Warn("remediation: a consumer the start gate holds could not be reset; its messages come at their AckWait", "err", err)
					}
				}
				r.wakes.gate.Open()
				log.Info("remediation: the start's plan is queued; the start gate opens")
			}
			if mode == StartResume || r.Library != nil {
				// A start whose work is its plan settles once the plan's
				// passes are done -- and at once when the plan is empty: a
				// resumed start with nothing changed passes nothing, and its
				// floors, its gone resources and its reckoning are settled
				// all the same.
				select {
				case <-planDone:
					r.wakes.beginSettle()
				case <-ctx.Done():
					return nil
				}
			}
			<-ctx.Done()
			return nil
		})); err != nil {
			return err
		}
	}
	return b.WithOptions(controller.TypedOptions[Key]{
		MaxConcurrentReconciles: r.cfg.Concurrency,
		RecoverPanic:            new(true),
		ReconciliationTimeout:   5 * time.Minute,
	}).Complete(r)
}

// vacated is the files the actuators hold until path frees (D9).
func (r *Reconciler) vacated(path string, peek bool) []Key {
	var out []Key
	for _, a := range r.acts {
		if pw, ok := a.(PathWaiters); ok {
			out = append(out, pw.Vacated(path, peek)...)
		}
	}
	return out
}

// allKeys is every key of the watched kinds: the library kinds' from the
// store (keys only) and the item custom resources' from the cache -- a
// fallen-back start's whole pass (D5).
func (r *Reconciler) allKeys(ctx context.Context, ws *watches, list func(ctx context.Context, m *watchMux) ([]client.Object, error)) ([]Key, error) {
	var rows []string
	var out []Key
	for _, t := range ws.order {
		m := ws.by[t]
		if m.row {
			rows = append(rows, m.kind)
			continue
		}
		if !slices.Contains(itemKeyKinds, KeyKind(m.kind)) {
			continue
		}
		objs, err := list(ctx, m)
		if err != nil {
			return out, err
		}
		for _, o := range objs {
			out = append(out, Key{Kind: KeyKind(m.kind), Namespace: o.GetNamespace(), Name: o.GetName()})
		}
	}
	keys, err := keysOfKinds(ctx, r.Start, rows)
	return append(out, keys...), err
}

// observeTranscode hands the admission ledger the file's view from st, the
// status that is stored after this pass, with the transcode planner's
// eligibility when it ran.
func (r *Reconciler) observeTranscode(mf *catalogv1alpha1.MediaFile, st *catalogv1alpha1.MediaFileStatus, results []Result) {
	if r.Ledger == nil {
		return
	}
	var e *transcodeplan.Eligibility
	for i := range results {
		if results[i].Eligibility != nil {
			e = results[i].Eligibility
		}
	}
	r.Ledger.Observe(admission.FileViewOf(mf, st, e))
}

// forgetTranscode handles a NotFound pass for the admission ledger: the
// file's entry and grant go, and a dispatch it had out is withdrawn at
// math.MaxInt64 through the transcode planner (§5.10's withdrawAll; no
// MediaFile finalizer, D11). A failure is logged and left to admission's
// sweep.
// forgetGraftJobs deletes the graft Jobs of a MediaFile that is gone. Each
// names the file as its controlling owner, and while a MediaFile was a
// custom resource the apiserver's garbage collector deleted the Job with it.
// A MediaFile is a row now (ADR-0024): that collector cannot resolve the
// owner and leaves the Job alone, so the loop removes it here, at the pass
// the file's delete wakes. A Job this misses (the manager down at that
// moment) ends at its own deadline and goes at its TTL.
func (r *Reconciler) forgetGraftJobs(ctx context.Context, nn types.NamespacedName) {
	var jobs batchv1.JobList
	if err := r.env.Reader.List(ctx, &jobs, client.InNamespace(nn.Namespace), client.HasLabels{grafttask.LabelGraftOf}); err != nil {
		logging.FromContext(ctx).Warn("listing the graft Jobs of a deleted file failed; they end at their deadline", "err", err)
		return
	}
	for i := range jobs.Items {
		keys := GraftJobKeys(ctx, &jobs.Items[i])
		if len(keys) != 1 || keys[0].Name != nn.Name {
			continue
		}
		err := r.c.Delete(ctx, &jobs.Items[i], client.PropagationPolicy(metav1.DeletePropagationBackground))
		if client.IgnoreNotFound(err) != nil {
			logging.FromContext(ctx).Warn("deleting a deleted file's graft Job failed; it ends at its deadline",
				"job", jobs.Items[i].Name, "err", err)
		}
	}
}

func (r *Reconciler) forgetTranscode(ctx context.Context, nn types.NamespacedName) {
	if r.Ledger == nil {
		return
	}
	uid, open := r.Ledger.Forget(nn)
	if !open {
		return
	}
	for _, p := range r.planners {
		w, ok := p.unwrap().(Withdrawer)
		if p.Name() != PlannerTranscode || !ok {
			continue
		}
		if err := w.Withdraw(ctx, r.env, Withdraw{UID: string(uid), Seq: math.MaxInt64}); err != nil {
			logging.FromContext(ctx).Warn("remediation: could not withdraw a deleted file's transcode; the sweep will",
				"uid", string(uid), "err", err)
		}
	}
}

// statusOf marshals a file's status as an object's, for
// itemstatus.MovedFields.
type statusOf struct {
	Status *catalogv1alpha1.MediaFileStatus `json:"status"`
}

// dueLoader reports whether the due loader runs: progress is recorded and
// the start's reader reads dues. Without it a pass's due stays queued.
func (r *Reconciler) dueLoader() bool {
	_, ok := r.Start.(DueReader)
	return ok && r.Progress != nil
}
