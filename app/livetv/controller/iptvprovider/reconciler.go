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

package iptvprovider

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/records"

	coordinationv1 "k8s.io/api/coordination/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/livetv/index"
	"github.com/mediactl/clustarr/app/livetv/tunerconfig"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstore"
)

// Tuner is what the Live TV executor's tuner says of a provider: its latest
// status record (app/livetv/statussource).
type Tuner interface {
	Snapshot(types.NamespacedName) (livetvstatus.Snapshot, bool)
}

// recorder is a Tuner that also answers the record a snapshot came in
// (statussource.Source).
type recorder interface {
	Record(types.NamespacedName) (livetvstatus.Record, bool)
}

// ofProvider is a Tuner that answers for one provider and never for another
// of its name: the status records are kept by name, and a provider deleted
// and made again is another provider, of which the executor has said
// nothing yet.
type ofProvider struct {
	Tuner
	uid string
}

func (o ofProvider) Record(key types.NamespacedName) (livetvstatus.Record, bool) {
	rec, ok := o.Tuner.(recorder)
	if !ok {
		return livetvstatus.Record{}, false
	}
	got, has := rec.Record(key)
	if !has || (o.uid != "" && (got.Item == nil || got.Item.UID != o.uid)) {
		return livetvstatus.Record{}, false
	}
	return got, true
}

func (o ofProvider) Snapshot(key types.NamespacedName) (livetvstatus.Snapshot, bool) {
	if _, ok := o.Tuner.(recorder); !ok {
		return o.Tuner.Snapshot(key)
	}
	rec, ok := o.Record(key)
	return rec.Snapshot, ok
}

// tunerOf is what the executor says of p, and of no earlier provider of its
// name.
func (r *Reconciler) tunerOf(p *clustarrv1.IPTVProvider) ofProvider {
	return ofProvider{Tuner: r.Tuner, uid: string(p.UID)}
}

// Plans is where the reconciler writes what the Live TV executor serves
// (tunerconfig.Planner): a provider's whole Config, credentials left out,
// and its withdrawal.
type Plans interface {
	Publish(ctx context.Context, provider schema.Ref, c tunerconfig.Config, refs tunerconfig.SecretRefs) (digest string, written bool, err error)
	Withdraw(ctx context.Context, key types.NamespacedName) error
}

// Reconciler reconciles IPTVProvider.
type Reconciler struct {
	Client client.Client
	// SecretReader reads the provider's credentials Secret by name: the
	// manager caches no Secret, so this is its API reader.
	SecretReader client.Reader
	Tuner        Tuner
	Plans        Plans
	// Synced waits until Tuner holds the executor's records, false when ctx
	// ended first; nil does not wait. A pass that read a provider as
	// unserved would publish its planned blocks before any render serves
	// them.
	Synced func(context.Context) bool
	// Address is the livetv Service's cluster FQDN and port, which each
	// block's Path is under: Plex is given http://<Address><Path>.
	Address string
	// PlanReader reads the provider's stored lineup plan; ok is false when
	// none is stored yet.
	PlanReader func(ctx context.Context, key types.NamespacedName) (*livetvstore.LineupPlan, bool, error)
	// ExecutorService names the livetv Service, in ExecutorNamespace: its
	// EndpointSlices say whether the Live TV executor is reachable, and wake
	// every provider when they change. Empty sets no ExecutorReporting
	// condition.
	ExecutorService, ExecutorNamespace string
	// Executor reports whether the executor has a ready endpoint; nil reads
	// ExecutorService's EndpointSlices through the cache.
	Executor func(context.Context) (ready bool, err error)
	// Events carries the notices of the provider's status record moving.
	Events <-chan event.GenericEvent
	// Now is the clock for Lease expiry; time.Now when nil.
	Now func() time.Time

	mu sync.Mutex
	// executorDownSince is when a pass first found the executor without a
	// ready endpoint, zero while it has one. It is this process's: a manager
	// that starts into an outage counts the grace from its own first pass.
	executorDownSince time.Time
}

// endpointSliceController is the EndpointSlice controller's managed-by
// label value: the slices it derives from a Service's selector.
const endpointSliceController = "endpointslice-controller.k8s.io"

// executorGrace is how long the Live TV executor may have no ready endpoint
// before ExecutorReporting says so: it is one replica rolled by Recreate,
// so every roll is an outage of its endpoint, and a roll is not news.
const executorGrace = 2 * time.Minute

// executorCondition is ExecutorReporting as this pass finds it, and how long
// until a pass must look again. Inside the grace it says nothing (the zero
// condition: what the status has stands) and comes back at the grace's end;
// nothing polls, since the executor's endpoints wake the controller when
// they change.
func (r *Reconciler) executorCondition(ctx context.Context, p *clustarrv1.IPTVProvider, now time.Time) (metav1.Condition, time.Duration, error) {
	if r.Executor == nil {
		return metav1.Condition{}, 0, nil
	}
	ready, err := r.Executor(ctx)
	if err != nil {
		return metav1.Condition{}, 0, err
	}
	r.mu.Lock()
	if ready {
		r.executorDownSince = time.Time{}
	} else if r.executorDownSince.IsZero() {
		r.executorDownSince = now
	}
	since := r.executorDownSince
	r.mu.Unlock()
	cond := func(status metav1.ConditionStatus, reason, message string) metav1.Condition {
		return metav1.Condition{Type: clustarrv1.ConditionExecutorReporting, Status: status, Reason: reason, Message: message}
	}
	if !ready {
		if down := now.Sub(since); down < executorGrace {
			return metav1.Condition{}, executorGrace - down, nil
		}
		return cond(metav1.ConditionFalse, clustarrv1.ReasonNoReadyEndpoints,
			"the Live TV executor has had no ready endpoint since "+since.UTC().Format(time.RFC3339)+"; this status is as it last reported"), 0, nil
	}
	if got, has := r.tunerOf(p).Record(types.NamespacedName{Namespace: p.Namespace, Name: p.Name}); has && got.PlanError != "" {
		return cond(metav1.ConditionFalse, clustarrv1.ReasonPlanNotApplied, "the Live TV executor did not apply the provider's plan and serves what it had: "+got.PlanError), 0, nil
	}
	return cond(metav1.ConditionTrue, "Reporting", "the Live TV executor has a ready endpoint"), 0, nil
}

// Reconcile converges one provider.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, "livetv.iptvprovider")
	key := req.NamespacedName
	if r.Synced != nil && !r.Synced(ctx) {
		return ctrl.Result{}, ctx.Err()
	}
	var p clustarrv1.IPTVProvider
	if err := r.Client.Get(ctx, key, &p); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, r.Plans.Withdraw(ctx, key)
		}
		return ctrl.Result{}, err
	}
	if !p.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.Plans.Withdraw(ctx, key)
	}

	res, valid := r.resolve(ctx, &p)
	channels, err := index.ChannelsOf(ctx, r.Client, p.Namespace, p.Name)
	if err != nil {
		return ctrl.Result{}, err
	}
	pl, err := r.planBlocks(ctx, &p, channels)
	if err != nil {
		return ctrl.Result{}, err
	}
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	at := now()
	leaseNext, err := r.owners(ctx, p.Namespace, pl.blocks, at)
	if err != nil {
		return ctrl.Result{}, err
	}
	executor, executorAgain, err := r.executorCondition(ctx, &p, at)
	if err != nil {
		return ctrl.Result{}, err
	}
	pl.executor = executor
	again := func() ctrl.Result { return sooner(leaseRequeue(leaseNext, at), executorAgain) }

	switch {
	case valid.Status != "True":
		// No plan is written, so the executor keeps serving what it last
		// had: a deleted Secret must not take a device off Plex.
	case !p.Spec.EnabledOrDefault():
		if err := r.Plans.Withdraw(ctx, key); err != nil {
			return ctrl.Result{}, err
		}
		return again(), r.writeStatus(ctx, &p, pl, valid, res, true, now())
	default:
		digest, _, err := r.Plans.Publish(ctx, schema.Ref{Namespace: p.Namespace, Name: p.Name, UID: string(p.UID)}, buildConfig(&p, tunerBlocks(pl), res, channels), res.refs)
		switch {
		case errors.Is(err, records.ErrTooLarge):
			// The executor serves a plan whole or not at all: the plan on
			// record stands, and the status says why this one did not go.
			pl.planned = unplanned
			pl.reason, pl.message = clustarrv1.ReasonTooManyChannels, fmt.Sprintf("the provider's %d channels do not fit a plan record (%d KiB)", len(channels), tunerconfig.MaxPlanValue>>10)
		case err != nil:
			return ctrl.Result{}, err
		default:
			pl.planned = digest
		}
	}
	return again(), r.writeStatus(ctx, &p, pl, valid, res, false, now())
}

// endpointsReady reports whether any endpoint behind the livetv Service is
// ready, from the cache's EndpointSlices.
func (r *Reconciler) endpointsReady(ctx context.Context) (bool, error) {
	var slices discoveryv1.EndpointSliceList
	if err := r.Client.List(ctx, &slices, client.InNamespace(r.ExecutorNamespace), client.MatchingLabels{discoveryv1.LabelServiceName: r.ExecutorService}); err != nil {
		return false, err
	}
	for _, s := range slices.Items {
		// Only the slices Kubernetes derives from the Service's selector:
		// the manager's leader once published a slice of its own for this
		// Service (app/livetv/leaderendpoint, gone with ADR-0025 part 8),
		// which nothing removes and whose endpoint is no executor
		// (docs/runbooks/livetv-executor-cutover.md deletes it).
		if s.Labels[discoveryv1.LabelManagedBy] != endpointSliceController {
			continue
		}
		for _, e := range s.Endpoints {
			// An unset Ready reads as ready (the EndpointSlice API).
			if e.Conditions.Ready == nil || *e.Conditions.Ready {
				return true, nil
			}
		}
	}
	return false, nil
}

// sooner is res coming back no later than after, when after is set.
func sooner(res ctrl.Result, after time.Duration) ctrl.Result {
	if after > 0 && (res.RequeueAfter == 0 || after < res.RequeueAfter) {
		res.RequeueAfter = after
	}
	return res
}

// leaseRequeue is the result that comes back when the first live Lease runs
// out (owners' answer); none when no Lease is live.
func leaseRequeue(next, now time.Time) ctrl.Result {
	if next.IsZero() || !next.After(now) {
		return ctrl.Result{}
	}
	return ctrl.Result{RequeueAfter: next.Sub(now)}
}

// SetupWithManager registers the controller, its channel index, and its
// watches: the provider, its channels, every other provider (the rules
// across providers, spec §3.1), the blocks' Leases, and the tuner.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	if err := index.Register(context.Background(), mgr); err != nil {
		return err
	}
	toProvider := func(_ context.Context, o client.Object) []reconcile.Request {
		ch, ok := o.(*clustarrv1.IPTVChannel)
		if !ok {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: ch.Namespace, Name: ch.Spec.ProviderRef}}}
	}
	// Providers are few, so a change to one re-checks every other.
	toOthers := func(ctx context.Context, o client.Object) []reconcile.Request {
		var all clustarrv1.IPTVProviderList
		if err := mgr.GetClient().List(ctx, &all); err != nil {
			return nil
		}
		out := make([]reconcile.Request, 0, len(all.Items))
		for _, p := range all.Items {
			if p.Namespace != o.GetNamespace() || p.Name != o.GetName() {
				out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: p.Namespace, Name: p.Name}})
			}
		}
		return out
	}
	leaseOwner := func(_ context.Context, o client.Object) []reconcile.Request {
		name := o.GetLabels()[LabelLeaseProvider]
		if name == "" {
			return nil
		}
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: name}}}
	}
	hasProviderLabel := predicate.NewPredicateFuncs(func(o client.Object) bool {
		_, ok := o.GetLabels()[LabelLeaseProvider]
		return ok
	})
	b := ctrl.NewControllerManagedBy(mgr).
		Named("iptvprovider").
		For(&clustarrv1.IPTVProvider{}).
		Watches(&clustarrv1.IPTVChannel{}, handler.EnqueueRequestsFromMapFunc(toProvider)).
		Watches(&clustarrv1.IPTVProvider{}, handler.EnqueueRequestsFromMapFunc(toOthers)).
		Watches(&coordinationv1.Lease{}, handler.EnqueueRequestsFromMapFunc(leaseOwner), builder.WithPredicates(hasProviderLabel))
	if r.Events != nil {
		b = b.WatchesRawSource(source.Channel(r.Events, &handler.EnqueueRequestForObject{}))
	}
	if r.ExecutorService != "" {
		if r.Executor == nil {
			r.Executor = r.endpointsReady
		}
		// A slice names no provider: the executor serves them all.
		every := func(ctx context.Context, _ client.Object) []reconcile.Request {
			var all clustarrv1.IPTVProviderList
			if err := mgr.GetClient().List(ctx, &all); err != nil {
				return nil
			}
			out := make([]reconcile.Request, 0, len(all.Items))
			for _, p := range all.Items {
				out = append(out, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: p.Namespace, Name: p.Name}})
			}
			return out
		}
		ofService := predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetNamespace() == r.ExecutorNamespace && o.GetLabels()[discoveryv1.LabelServiceName] == r.ExecutorService
		})
		b = b.Watches(&discoveryv1.EndpointSlice{}, handler.EnqueueRequestsFromMapFunc(every), builder.WithPredicates(ofService))
	}
	return b.Complete(r)
}
