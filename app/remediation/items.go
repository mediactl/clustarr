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
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	k8sevents "k8s.io/client-go/tools/events"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/backlog"
	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
	"github.com/mediactl/clustarr/app/catalog/controller/itemstatus"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	cataloghistory "github.com/mediactl/clustarr/app/catalog/history"
	"github.com/mediactl/clustarr/app/dispatch"
	"github.com/mediactl/clustarr/app/intake"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/dubs"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// ItemReconciler is the loop's item path (loop spec §3.12): one rollup.Item
// per item kind, reconciled by its own ReconcileItem, woken by its own
// non-file watches adapted to Key and by the item arm of the MediaFile
// source (S1, S1'), which replaced every item kind's MediaFile watch.
//
// Since ADR-0019 (A3.3, ruling R5) a pass also runs the item stages around
// ReconcileItem: each stage plans beside the rollups, its catalog
// contribution rides the context into the kind's one catalog apply
// (itempass), and every other manager's set is applied here, chained on
// the resourceVersion the apply before it returned (§7.0); then the stages'
// effects run, then their Events.
type ItemReconciler struct {
	// Library is the store Watch follows the library kinds' feeds from,
	// each from its floor in FeedFloors (by kind), read before anything the
	// path must see was written: the item path alone has no start plan.
	// The loop's own registration uses the Reconciler's.
	Library    *library.Store
	FeedFloors map[string]int64
	Items      map[KeyKind]rollup.Item
	Stages     []ItemStage
	Env        *Env
	// Dispatch is the admission ledger DispatchPublish and DispatchAnswered
	// confirm; Book the delivery book planners render from.
	Dispatch *dispatch.Ledger
	Book     *dispatch.DeliveryBook
	// Inbox is the candidate inbox: S30's wakes and SettleCandidate.
	Inbox *intake.Inbox
	// DeliveryWakes are the advisory intake's wakes (a resolved nak or term).
	DeliveryWakes <-chan cataloghistory.Target
	// BacklogWakes are the BacklogSearch controller's grants
	// (backlog.Book.Wakes): every granted item, and a season unit's Series,
	// enqueued at normal priority so the grant is searched within its
	// lapse.
	BacklogWakes <-chan schema.ItemRef
	// Backlog is that controller's grant book, which a GrantSearch effect
	// grants in as well. Nil grants none.
	Backlog *backlog.Book
	// Dubs is the process's MAL-Dubs index: its changes wake the anime they
	// move (dubSource). Nil wakes none.
	Dubs *dubs.Index
	// Applies remembers each item's last catalog apply, so a pass that
	// would apply the same declaration to an item nothing has written since
	// sends none (itemstatus.Apply). Nil sends every apply.
	Applies itempass.Applies
	// Client writes the item's finalizer, the other managers' sets and the
	// effects' objects.
	Client client.Client
	// Recorder is mgr.GetEventRecorder: an ItemEvent's recorder by name.
	Recorder func(name string) k8sevents.EventRecorder
	// SpecWriter applies a placed file's MediaFile spec (A3.8).
	SpecWriter SpecWriter
	// Clock is the pass's clock; nil is time.Now.
	Clock func() time.Time
}

// itemEffectRetry is when a pass whose item effect failed transiently runs
// again.
const itemEffectRetry = 5 * time.Second

// Reconcile runs k's item path. A timer the item asks for (an air date, an
// availability date, a conflict requeue) is a Due requeue, at PriorityTimed
// (§3.11). The pass is spanned and counted as a file pass is (§3.19); an
// item apply is never skipped (§3.12), so a pass that returns no error
// counts as applied.
func (ir *ItemReconciler) Reconcile(ctx context.Context, k Key) (reconcile.Result, error) {
	ctx = logging.Subsystem(ctx, "remediation.items")
	if auditOnly(Triggers(ctx)) {
		// A container's audit fans out whatever its memo says (C5).
		ctx = childsync.WithAudit(ctx)
	}
	it, ok := ir.Items[k.Kind]
	if !ok {
		return reconcile.Result{}, reconcile.TerminalError(fmt.Errorf("remediation: no item path for %s %s/%s", k.Kind, k.Namespace, k.Name))
	}
	ctx, span := tracing.Start(ctx, "remediation.Reconcile", trace.WithAttributes(
		attribute.String("key.kind", string(k.Kind)),
		attribute.String("key.namespace", k.Namespace), attribute.String("key.name", k.Name)))
	defer span.End()
	defer observePhase(k.Kind, PassPhaseTotal, time.Now())
	var (
		res reconcile.Result
		err error
		// unchanged: the kind's catalog apply was kept back as a no-op
		// (ApplyMemo); sent: it was sent.
		unchanged, sent bool
	)
	if len(ir.Stages) == 0 || ir.Env == nil {
		res, err = it.ReconcileItem(ctx, types.NamespacedName{Namespace: k.Namespace, Name: k.Name})
	} else {
		res, err = ir.staged(ctx, it, k, &unchanged, &sent)
	}
	wrote := true // a pass with no record of its own (a test's) is counted as before
	if p, ok := ctx.Value(passInfoKey{}).(*passInfo); ok {
		wrote = p.wrote
	}
	metrics.RemediationPassesTotal.WithLabelValues(string(k.Kind), itemOutcome(err, unchanged, sent, wrote), Triggers(ctx)[0]).Inc()
	if res.RequeueAfter > 0 && res.Priority == nil {
		res.Priority = new(PriorityTimed)
	}
	return res, err
}

// itemOutcome is an item pass's outcome: error; unchanged, its catalog
// apply kept back as the item is; noop, an apply sent that changed nothing
// (sent and nothing wrote); else applied.
func itemOutcome(err error, unchanged, sent, wrote bool) string {
	switch {
	case err != nil:
		return passError
	case unchanged:
		return passUnchanged
	case sent && !wrote:
		return passNoop
	}
	return passApplied
}

// staged is one item pass with its stages (A3.3 step 3). sent says its
// catalog apply was sent (landed, not kept back).
func (ir *ItemReconciler) staged(ctx context.Context, it rollup.Item, k Key, unchanged, sent *bool) (reconcile.Result, error) {
	nn := types.NamespacedName{Namespace: k.Namespace, Name: k.Name}
	clock := ir.Clock
	if clock == nil {
		clock = time.Now
	}

	// 1. Load. A key NotFound in the cache is decided on the APIReader's
	// answer only when a stage holds evidence for it (§6.7).
	item, ok := newItemObject(k.Kind)
	if !ok {
		return it.ReconcileItem(ctx, nn)
	}
	// The pass reads through one pass reader: the item, its Series, an
	// Indexer are read once for every stage (passReader).
	env := *ir.Env
	env.Reader = newPassReader(ir.Env.Reader)
	if err := env.Reader.Get(ctx, nn, item); err != nil {
		if !apierrors.IsNotFound(err) {
			return reconcile.Result{RequeueAfter: itemEffectRetry, Priority: new(0)}, nil
		}
		notePassGone(ctx)
		return ir.ownerGone(ctx, k)
	}
	notePassObject(ctx, string(item.GetUID()))
	notePassParents(ctx, ir.parentsOf(ctx, item))
	notePassRead(ctx, item)

	// 2. Stages, in StageOrder, each in isolation.
	phaseStart := time.Now()
	// The pass's one moment: the stages plan at it, to the second, and the
	// kind's own pass at the same reading (itempass.Now).
	moment := clock().UTC()
	v := &ItemView{Key: k, Item: item.DeepCopyObject().(client.Object), Now: metav1.NewTime(moment.Truncate(time.Second))}
	var (
		merged         itempass.Contribution
		sets           = map[k8s.FieldManager]itempass.Set{}
		results        = map[ItemStageName]ItemResult{}
		failed         bool
		stageTransient bool
		order          []ItemStageName
		// skipSets are the managers a failed stage declares fields of: their
		// sets would be incomplete this pass (SetDeclarer).
		skipSets = map[k8s.FieldManager]bool{}
	)
	for _, name := range StageOrder {
		for _, s := range ir.Stages {
			if s.Name() != name || !s.Applies(k.Kind) {
				continue
			}
			so := runStage(ctx, &env, s, v)
			if so.failed.failed() {
				if so.failed.transient() {
					stageTransient = true
				} else {
					failed = true
				}
				if sd, ok := s.(SetDeclarer); ok {
					for _, m := range sd.DeclaresSets(k.Kind) {
						skipSets[m] = true
					}
				}
				logging.FromContext(ctx).Warn("remediation: item stage failed; its stored values stand this pass",
					"stage", name, "reason", so.failed.reason, "err", so.failed.message)
				continue
			}
			// 3. Merge: each field from at most one stage.
			if err := mergeContribution(&merged, so.res.Contribution, name); err != nil {
				panic(err)
			}
			if err := mergeSets(sets, so.res.Sets, name); err != nil {
				panic(err)
			}
			if name == StageGrab {
				v.NewEntries = so.res.NewEntries
				v.StillWants = so.res.StillWants
			}
			if so.res.Downloads != nil {
				v.Downloads = so.res.Downloads
			}
			results[name] = so.res
			order = append(order, name)
		}
	}

	observePhase(k.Kind, PassPhaseStages, phaseStart)

	// 4. The kind's own pass, with the contribution on its context. A pass
	// that did not land (a conflict, an error, a path that returned before
	// applying) stops here: no set, no effect.
	phaseStart = time.Now()
	pass := &itempass.Pass{Contribution: merged, Admitter: ir.admitterFor(k), View: item, Now: moment}
	if ir.Applies != nil {
		pass.Applies = ir.Applies
	}
	// What the kind's own code writes beside its status apply -- a task it
	// publishes, a child it creates -- its handles note in the pass's
	// record themselves (noted.go). An Event has no context to be noted
	// by: it is laid to this pass by the item it is about.
	eventsBefore := ir.Env.Events.of(item.GetUID())
	res, err := it.ReconcileItem(itempass.With(ctx, pass), nn)
	if ir.Env.Events.of(item.GetUID()) != eventsBefore {
		notePassWrote(ctx, "event")
	}
	observePhase(k.Kind, PassPhaseItem, phaseStart)
	*unchanged = pass.Unchanged()
	if _, landed := pass.LandedRV(); landed && !*unchanged {
		*sent = true
	}
	if pass.Wrote() {
		notePassWrote(ctx, "item")
		notePassFields(ctx, pass.MovedFields())
	}
	rv, landed := pass.LandedRV()
	if err != nil || !landed {
		return res, err
	}

	// 5. Every other manager's set, CAS-chained, skipped when equal at its
	// own paths.
	phaseStart = time.Now()
	setManagers := map[string]bool{}
	var setMoved []string
	for _, s := range orderedSets(sets) {
		if skipSets[s.Manager] || itemstatus.SetEqual(item, s) {
			continue
		}
		moved := itemstatus.SetMoved(item, s)
		next, conflicted, err := itemstatus.ApplySet(ctx, ir.Client, item, rv, s)
		if err != nil {
			return reconcile.Result{}, fmt.Errorf("remediation: %s set: %w", s.Manager, err)
		}
		if conflicted {
			return reconcile.Result{RequeueAfter: time.Second, Priority: new(0)}, nil
		}
		if next != rv {
			notePassWrote(ctx, string(s.Manager)) // the set moved the version
			notePassSetFields(ctx, moved)
			setManagers[string(s.Manager)], setMoved = true, append(setMoved, moved...)
		}
		rv = next
	}
	observePhase(k.Kind, PassPhaseSets, phaseStart)

	// 6. Effects, in StageOrder, each stage's in its own order; the first
	// failure stops that stage's batch. Then the Events.
	phaseStart = time.Now()
	transient, effectFailed := false, false
	var paced []ItemStageName // stages every effect of which that ran was a paced request
	unpaced := false
	for _, name := range order {
		ran := make([]any, 0, len(results[name].Effects))
		for _, eff := range results[name].Effects {
			o := ir.isolateEffect(ctx, name, item, eff)
			if !o.failed() {
				noteEffects(ctx, string(name), []any{eff}) // an effect ran: a record written, a task published
				ran = append(ran, eff)
				continue
			}
			if o.transient() || o.casMiss() {
				transient = true
			} else {
				effectFailed = true
				logging.FromContext(ctx).Warn("remediation: item effect failed", "stage", name, "effect", eff.Kind(), "err", o.message)
			}
			break
		}
		if left, all := pacedEffects(ran); left && all {
			paced = append(paced, name)
		} else if left {
			unpaced = true
		}
	}
	owner := map[string]ItemStageName{}
	for _, name := range order {
		for _, set := range results[name].Sets {
			for f := range set.Fields {
				owner[f] = name
			}
		}
	}
	notePacedItem(ctx, paced, unpaced, setManagers, setMoved, owner)
	for _, name := range order {
		ir.emitItemEvents(item, k, results[name].Events)
	}
	observePhase(k.Kind, PassPhaseEffects, phaseStart)

	// 7. Requeue at the earliest of the kind's result, every stage's Due,
	// Again, a failed effect's backoff and a failed stage's retry.
	now := v.Now.Time
	after := res.RequeueAfter
	prio := res.Priority
	shorten := func(d time.Duration, p int) {
		if after == 0 || d < after {
			after, prio = d, new(p)
		}
	}
	for _, name := range order {
		r := results[name]
		if !r.Due.IsZero() {
			shorten(max(r.Due.Sub(now), time.Second), PriorityTimed)
		}
		if r.Again {
			shorten(time.Second, 0)
		}
	}
	if transient || stageTransient {
		shorten(itemEffectRetry, 0)
	}
	if d := pass.RetryAfter(); d > 0 {
		shorten(d, PriorityTimed)
	}
	if failed || effectFailed {
		shorten(plannerFailedRetry, PriorityTimed)
	}
	res.RequeueAfter, res.Priority = after, prio
	return res, nil
}

// ownerGone is a NotFound key's pass: the key's slots on the rebuildable
// durables go (dispatch.Ledger.ForgetGone), and a stage that holds evidence
// for it decides on the APIReader's answer and owes effects; otherwise
// nothing (F4.2's behaviour).
func (ir *ItemReconciler) ownerGone(ctx context.Context, k Key) (reconcile.Result, error) {
	if ir.Dispatch != nil {
		// A search in flight held a slot that never lapses.
		ir.Dispatch.ForgetGone(string(k.Kind), k.Namespace, k.Name)
	}
	for _, s := range ir.Stages {
		og, ok := s.(OwnerGone)
		if !ok || !og.Holds(k) {
			continue
		}
		effs, evs, err := og.Gone(ctx, ir.Env, k)
		if err != nil {
			return reconcile.Result{RequeueAfter: itemEffectRetry, Priority: new(0)}, nil
		}
		transient := false
		for _, eff := range effs {
			o := ir.isolateEffect(ctx, s.Name(), nil, eff)
			if o.failed() {
				transient = true
				break
			}
		}
		ir.emitItemEvents(nil, k, evs)
		if transient {
			return reconcile.Result{RequeueAfter: itemEffectRetry, Priority: new(0)}, nil
		}
	}
	return reconcile.Result{}, nil
}

// isolateEffect runs one item effect under recover and classifies it.
func (ir *ItemReconciler) isolateEffect(ctx context.Context, stage ItemStageName, item client.Object, eff Effect) (o outcome) {
	start := time.Now()
	defer func() {
		metrics.RemediationEffectSeconds.WithLabelValues("item."+string(stage), string(eff.Kind())).Observe(time.Since(start).Seconds())
		if p := recover(); p != nil {
			o = outcome{reason: failPanic, message: fmt.Sprintf("effect panicked: %v", p)}
		}
		label := "ok"
		if o.failed() {
			label = o.reason
		}
		metrics.RemediationEffectsTotal.WithLabelValues("item."+string(stage), string(eff.Kind()), label).Inc()
	}()
	err := ir.runItemEffect(ctx, item, eff)
	switch {
	case err == nil:
		return outcome{}
	case IsCASMiss(err):
		return outcome{reason: failCASMiss, message: err.Error()}
	case IsTransient(err):
		return outcome{reason: failTransient, message: err.Error()}
	default:
		return outcome{reason: failError, message: err.Error()}
	}
}

// emitItemEvents records each stage's Events: on the event's object, else
// the item; under the event's recorder, else the kind's (its lower-cased
// name, the recorders' convention).
func (ir *ItemReconciler) emitItemEvents(item client.Object, k Key, evs []ItemEvent) {
	if ir.Recorder == nil {
		return
	}
	for _, e := range evs {
		on := e.On
		if on == nil {
			on = item
		}
		if on == nil {
			continue
		}
		name := e.Recorder
		if name == "" {
			name = strings.ToLower(string(k.Kind))
		}
		rec := ir.Recorder(name)
		if rec == nil {
			continue
		}
		action := e.Action
		if action == "" {
			action = e.Reason
		}
		rec.Eventf(on, nil, e.Type, e.Reason, action, "%s", e.Message)
	}
}

// newItemObject is an empty object of an item kind.
func newItemObject(kind KeyKind) (client.Object, bool) {
	switch kind {
	case KindMovie:
		return &catalogv1alpha1.Movie{}, true
	case KindEpisode:
		return &catalogv1alpha1.Episode{}, true
	case KindAlbum:
		return &catalogv1alpha1.Album{}, true
	case KindBook:
		return &catalogv1alpha1.Book{}, true
	case KindAudiobook:
		return &catalogv1alpha1.Audiobook{}, true
	case KindIssue:
		return &catalogv1alpha1.Issue{}, true
	case KindSeries:
		return &catalogv1alpha1.Series{}, true
	case KindComic:
		return &catalogv1alpha1.Comic{}, true
	case KindArtist:
		return &catalogv1alpha1.Artist{}, true
	case KindAuthor:
		return &catalogv1alpha1.Author{}, true
	}
	return nil, false
}

// Watch adds the item path's sources to b: the item arm of the MediaFile
// source, then each item kind's Watches, in kind order, then the stages'
// sources (S24, S30, the delivery wakes and each Watcher stage's own),
// deduplicated by name against seen.
func (ir *ItemReconciler) Watch(mgr ctrl.Manager, b *builder.TypedBuilder[Key], seen map[string]bool) (*builder.TypedBuilder[Key], error) {
	ws := newWatches(nil)
	// The item path alone has no start plan: its feeds are followed from
	// the floors it is handed.
	ws.lib, ws.floors = ir.Library, ir.FeedFloors
	b, err := ir.watch(mgr, b, seen, ws)
	if err != nil {
		return nil, err
	}
	if err := ws.needStore(); err != nil {
		return nil, err
	}
	return ws.register(b, mgr.GetCache()), nil
}

// watch is Watch into ws, the loop's one watch a kind (watchmux.go), which
// its caller registers; the raw sources go to b, their adds noted in ws's
// wake table.
func (ir *ItemReconciler) watch(mgr ctrl.Manager, b *builder.TypedBuilder[Key], seen map[string]bool, ws *watches) (*builder.TypedBuilder[Key], error) {
	if len(ir.Items) == 0 {
		return b, nil
	}
	wakes := ws.w
	// The item arm's Create names the items the file covers: pure.
	itemProjs, itemFeed := ir.fileWakesFeed()
	ws.addFeed(triggerFileItems, &catalogv1alpha1.MediaFile{}, Pure(ir.fileWakes()), itemFeed, itemProjs)
	for _, kind := range slices.Sorted(maps.Keys(ir.Items)) {
		for _, w := range ir.Items[kind].Watches() {
			// A kind's own watch: named by what it watches ("own/Series"
			// on an Episode key is the Episode path's watch of Series).
			name := "own/" + reflect.TypeOf(w.Object).Elem().Name()
			// A kind's own watch is a map function from the object to the
			// kind's keys: pure.
			ws.add(name, w.Object, Pure(watchHandler(kind, w)), w.Predicates...)
		}
	}
	srcs, err := ir.sources(mgr)
	if err != nil {
		return nil, err
	}
	for _, s := range srcs {
		if seen[s.Name] {
			continue
		}
		seen[s.Name] = true
		if d, ok := s.Raw.(*dubSource); ok {
			d.w = wakes
		}
		if s.Raw != nil {
			b = b.WatchesRawSource(wakes.tagSource(s.Name, s.Raw))
			continue
		}
		ws.addSource(s)
	}
	return b, nil
}

// fileWakesFeed is the item arm on the MediaFile feed (E2): a file first
// seen or gone wakes the items it covers; a spec change wakes those it
// covers and those it covered (kept); a FileSignature change those it
// covers.
func (ir *ItemReconciler) fileWakesFeed() ([]libfeed.Projection, FeedFunc) {
	items := func(o client.Object) string { return keysString(ItemKeys(asMediaFile(o))) }
	projs := []libfeed.Projection{
		{Name: "S1/items/keys", Keep: true, Of: items},
		{Name: "S1/items/generation", Of: func(o client.Object) string { return strconv.FormatInt(o.GetGeneration(), 10) }},
		{Name: "S1/items/signature", Of: func(o client.Object) string { return fmt.Sprintf("%#v", SignatureOf(asMediaFile(o))) }},
	}
	return projs, func(_ context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[Key]) {
		var keys []Key
		switch {
		case e.Object == nil:
			keys = parseKeys(e.Previous["S1/items/keys"])
		case e.Type != watch.Modified:
			keys = ItemKeys(asMediaFile(e.Object))
		case e.Changed["S1/items/generation"]:
			keys = ItemKeys(asMediaFile(e.Object))
			if e.Changed["S1/items/keys"] {
				keys = append(keys, parseKeys(e.Previous["S1/items/keys"])...)
			}
		case e.Changed["S1/items/signature"]:
			keys = ItemKeys(asMediaFile(e.Object))
		}
		for _, k := range keys {
			if _, ok := ir.Items[k.Kind]; ok {
				q.Add(k)
			}
		}
	}
}

// watchHandler is w's handler: its map to kind's keys, leaving out of the
// cache's initial list what w.SkipInitial reports idle, but for the wake
// w.IdleWake owes it.
func watchHandler(kind KeyKind, w rollup.Watch) handler.TypedEventHandler[client.Object, Key] {
	h := itemHandler(kind, w.Map)
	if w.SkipInitial == nil {
		return h
	}
	funcs := handler.TypedFuncs[client.Object, Key]{
		CreateFunc: func(ctx context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			if e.IsInInitialList && w.SkipInitial(ctx, e.Object) {
				idleWake(ctx, kind, w, e.Object, q)
				return
			}
			h.Create(ctx, e, q)
		},
		UpdateFunc:  h.Update,
		DeleteFunc:  h.Delete,
		GenericFunc: h.Generic,
	}
	// Still a map for a library kind's feed, which has no initial list (E2).
	return skipInitialHandler{TypedFuncs: funcs, m: h.(mapHandler).m}
}

// skipInitialHandler is a watch's map handler that leaves idle items out of
// the cache's initial list, and still says its map.
type skipInitialHandler struct {
	handler.TypedFuncs[client.Object, Key]
	m func(context.Context, client.Object) []Key
}

// MapKeys implements keyMapper.
func (h skipInitialHandler) MapKeys(ctx context.Context, o client.Object) []Key { return h.m(ctx, o) }

// idleWake enqueues the keys of an item w.SkipInitial left out for when
// w.IdleWake says it is owed a pass.
func idleWake(ctx context.Context, kind KeyKind, w rollup.Watch, o client.Object, q workqueue.TypedRateLimitingInterface[Key]) {
	if w.IdleWake == nil {
		return
	}
	d := w.IdleWake(ctx, o)
	if d <= 0 {
		return
	}
	pq, prioritised := q.(priorityqueue.PriorityQueue[Key])
	for _, r := range w.Map(ctx, o) {
		k := Key{Kind: kind, Namespace: r.Namespace, Name: r.Name}
		if prioritised {
			// As the pass's own timed requeue would be (PriorityTimed).
			pq.AddWithOpts(priorityqueue.AddOpts{After: d, Priority: new(PriorityTimed)}, k)
			continue
		}
		q.AddAfter(k, d)
	}
}

// itemHandler adapts an item package's map function to kind's keys.
func itemHandler(kind KeyKind, m handler.MapFunc) handler.TypedEventHandler[client.Object, Key] {
	return newMapHandler(func(ctx context.Context, o client.Object) []Key {
		reqs := m(ctx, o)
		keys := make([]Key, 0, len(reqs))
		for _, r := range reqs {
			keys = append(keys, Key{Kind: kind, Namespace: r.Namespace, Name: r.Name})
		}
		return keys
	})
}

// fileWakes is the item arm of S1 and S1' (§3.3, §2.14): a file appearing or
// going, a spec change, or a FileSignature change enqueues the keys of every
// item the file covers that has a path here. It never enqueues the file key,
// and leaves the cache's initial list to the items' own watches, which list
// every item at the same start and decide which are idle (Watch.SkipInitial)
// -- but for a file that ends before its own chapters do, whose items it
// wakes at a start too.
func (ir *ItemReconciler) fileWakes() handler.TypedEventHandler[client.Object, Key] {
	add := func(q workqueue.TypedRateLimitingInterface[Key], keys []Key) {
		for _, k := range keys {
			if _, ok := ir.Items[k.Kind]; ok {
				q.Add(k)
			}
		}
	}
	return handler.TypedFuncs[client.Object, Key]{
		CreateFunc: func(_ context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			// A file that ends before its own chapters do is the exception
			// at a start: its item may be one its own watch calls idle (a
			// transcoded Episode is), and only a pass holds the file
			// against the item's listed runtime (MediaFile.CutShort). They
			// are few: five of talos' 1,279 movie files (2026-11-25).
			mf := asMediaFile(e.Object)
			if e.IsInInitialList && mf.TruncatedBy() == 0 {
				return
			}
			add(q, ItemKeys(mf))
		},
		UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			add(q, itemWakeKeys(asMediaFile(e.ObjectOld), asMediaFile(e.ObjectNew)))
		},
		DeleteFunc: func(_ context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			add(q, ItemKeys(asMediaFile(e.Object)))
		},
	}
}

// itemWakeKeys is the item arm for an update: a spec change wakes the items
// of the old and the new object; a status-only change wakes the file's items
// only when an input to their rollups moved. Labels, annotations and every
// other status field wake no item.
func itemWakeKeys(old, cur *catalogv1alpha1.MediaFile) []Key {
	switch {
	case old == nil || cur == nil:
		return ItemKeys(cur)
	case old.Generation != cur.Generation:
		keys := ItemKeys(old)
		for _, k := range ItemKeys(cur) {
			if !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		return keys
	case SignatureOf(old) != SignatureOf(cur):
		return ItemKeys(cur)
	default:
		return nil
	}
}

// FileSignature is what of a MediaFile's status the item rollups read
// (§3.3 S1'): the Transcoded verdict, the probed audio languages, whether it
// is probed at all, its Ready status, the transcode and graft phases, the
// graft block's tag, the file's flat status.graftTag (status.audio.graft
// reads done from it, §2.14), the shape of its picture and whether it ends
// before its chapters do. A status write
// that moves none of them --
// a graft message alone, say -- wakes no item.
type FileSignature struct {
	Transcoded     bool
	AudioLanguages string
	Probed         bool
	Ready          metav1.ConditionStatus
	TranscodePhase catalogv1alpha1.TranscodePhase
	GraftPhase     catalogv1alpha1.GraftPhase
	GraftBlockTag  string
	GraftTag       string
	// Aspect is the shape of the probed picture (AspectOf), "" until a
	// probe reads it: a file probed before ProbeVersion 5 gains it with no
	// other field moving, and its Episode is then held against its
	// series' shape.
	Aspect catalogv1alpha1.AspectRatio
	// ShortOfChapters is the probed length, in milliseconds, of a file
	// that ends before its own chapters do (MediaFile.TruncatedBy), zero
	// for one that does not: the file's half of a download cut short
	// (CutShort). A probe alone can move it, and its item then judges the
	// length against its listed runtime; a whole file's length wakes none.
	ShortOfChapters int64
	// VideoCodec and Hdr are the probe's, which a Movie's status carries
	// for the library page (status.fileVideoCodec, fileHdr): a re-probe
	// alone can move them.
	VideoCodec string
	Hdr        commonv1.HdrFormat
}

// SignatureOf is mf's FileSignature.
func SignatureOf(mf *catalogv1alpha1.MediaFile) FileSignature {
	s := FileSignature{
		Transcoded:     rollup.Transcoded(mf),
		AudioLanguages: rollup.AudioLanguagesObject(mf),
		Probed:         mf.Status.ProbeHash != "",
	}
	if c := meta.FindStatusCondition(mf.Status.Conditions, catalogv1alpha1.MediaFileConditionReady); c != nil {
		s.Ready = c.Status
	}
	if t := mf.Status.Transcode; t != nil {
		s.TranscodePhase = t.Phase
	}
	if g := mf.Status.Graft; g != nil {
		s.GraftPhase, s.GraftBlockTag = g.Phase, g.Tag
	}
	s.GraftTag = mf.Status.GraftTag
	if mi := mf.Status.MediaInfo; mi != nil {
		s.Aspect = catalogv1alpha1.AspectOf(mi.DisplayAspectMilli)
		s.VideoCodec, s.Hdr = mi.VideoCodec, mi.Hdr
	}
	if mf.TruncatedBy() > 0 {
		s.ShortOfChapters = mf.Status.MediaInfo.RuntimeMillis
	}
	return s
}

func asMediaFile(o client.Object) *catalogv1alpha1.MediaFile {
	mf, _ := o.(*catalogv1alpha1.MediaFile)
	return mf
}

// parentsOf is the keys the item kinds' watches wake for obj -- its
// containers and dependants (a Series for an Episode, an Author for a Book,
// the Audiobooks of a Book) -- each once: what a delete of obj must wake
// once its body is gone (Pass.Parents).
func (ir *ItemReconciler) parentsOf(ctx context.Context, obj client.Object) []Key {
	var keys []Key
	for _, kind := range slices.Sorted(maps.Keys(ir.Items)) {
		for _, w := range ir.Items[kind].Watches() {
			if w.Object == nil || w.Map == nil || reflect.TypeOf(w.Object) != reflect.TypeOf(obj) {
				continue
			}
			for _, r := range w.Map(ctx, obj) {
				k := Key{Kind: kind, Namespace: r.Namespace, Name: r.Name}
				if !slices.Contains(keys, k) {
					keys = append(keys, k)
				}
			}
		}
	}
	return keys
}
