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

// Package server reconciles the PlexServer and its PlexLibraries into the
// Plex deployment (ADR-0032, docs/superpowers/specs/
// 2026-12-16-plex-configuration-resources-design.md): their specs, with
// the RootFolders the libraries name, are one declaration, put whole to
// cluster-plex's /api/v1/config, and cluster-plex's answer is written to
// their status. cluster-plex watches neither kind; the manager owns both
// end to end, and the PlexServer's finalizer hands the server back to its
// own configuration when it is deleted.
package server

import (
	"context"
	"errors"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexservers;plexlibraries,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexservers/status;plexlibraries/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexservers/finalizers,verbs=update
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=rootfolders,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Finalizer is the PlexServer's: its deletion releases the server.
const Finalizer = "catalog.clustarr.io/plexserver"

// The conditions' reasons beside Declare's.
const (
	ReasonApplied     = "Applied"
	ReasonPaused      = "Paused"
	ReasonPlanned     = "Planned"
	ReasonRejected    = "Rejected"
	ReasonUnavailable = "Unavailable"
	ReasonNoServer    = "NoPlexServer"
	ReasonNotApplied  = "NotApplied"
	ReasonDrifted     = "AgentDrifted"
	ReasonOnAgent     = "OnAgent"
)

const (
	defaultEvery = 10 * time.Minute
	defaultRetry = time.Minute
	// maxPlan caps the plan written to status (its MaxItems).
	maxPlan = 64
	// maxUndeclared caps the undeclared sections written to status.
	maxUndeclared = 64
)

// Receiver is what the reconciler needs of plexpush.Client.
type Receiver interface {
	PutConfig(ctx context.Context, d plexpush.Declaration, dryRun bool) (plexpush.ConfigResult, error)
}

// Reconciler puts a namespace's PlexServer and PlexLibraries to Plex.
type Reconciler struct {
	// Client is the manager's client: the cache for reads, and every write.
	Client   client.Client
	Receiver Receiver
	// ProviderURL is the ui's address, which serves clustarr's providers
	// under /plex (--plex-provider-url).
	ProviderURL string
	// Now is the clock; required.
	Now func() time.Time
	// Every is how often the declaration is put besides on a change; Retry
	// how soon after cluster-plex did not answer. Defaults 10m and 1m.
	Every, Retry time.Duration
}

// SetupWithManager queues the namespace's PlexServer for any change of it,
// of a PlexLibrary or of a RootFolder that is not a status write.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	toServer := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		return []reconcile.Request{{Namespace: o.GetNamespace(), Name: catalogv1alpha1.PlexServerName}}
	})
	changed := builder.WithPredicates(predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
			e.ObjectOld.GetDeletionTimestamp().IsZero() && !e.ObjectNew.GetDeletionTimestamp().IsZero()
	}})
	return ctrl.NewControllerManagedBy(mgr).
		Named("plexserver").
		Watches(&catalogv1alpha1.PlexServer{}, toServer, changed).
		Watches(&catalogv1alpha1.PlexLibrary{}, toServer, changed).
		Watches(&catalogv1alpha1.RootFolder{}, toServer, changed).
		WithOptions(controller.Options{MaxConcurrentReconciles: 1, ReconciliationTimeout: 6 * time.Minute}).
		Complete(r)
}

func (r *Reconciler) every() time.Duration {
	if r.Every > 0 {
		return r.Every
	}
	return defaultEvery
}

func (r *Reconciler) retry() time.Duration {
	if r.Retry > 0 {
		return r.Retry
	}
	return defaultRetry
}

// Reconcile puts the namespace's declaration and writes what came of it.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, "catalog.plexserver")
	ctx, span := tracing.Start(ctx, "plexserver.Reconcile")
	defer span.End()
	log := logging.FromContext(ctx).With("namespace", req.Namespace)

	var libs catalogv1alpha1.PlexLibraryList
	if err := r.Client.List(ctx, &libs, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var srv catalogv1alpha1.PlexServer
	err := r.Client.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: catalogv1alpha1.PlexServerName}, &srv)
	switch {
	case apierrors.IsNotFound(err):
		// Nothing is declared: each library says so.
		for i := range libs.Items {
			l := &libs.Items[i]
			st := libraryStatus(l, nil, notApplied(ReasonNoServer, "no PlexServer named plex declares the server"), r.Now())
			if err := r.applyLibraryStatus(ctx, l, st); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	case err != nil:
		return ctrl.Result{}, err
	}

	if !srv.DeletionTimestamp.IsZero() {
		return r.release(ctx, &srv)
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &srv, Finalizer); err != nil {
		return ctrl.Result{}, err
	}

	var roots catalogv1alpha1.RootFolderList
	if err := r.Client.List(ctx, &roots, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	byName := make(map[string]catalogv1alpha1.RootFolder, len(roots.Items))
	for _, rf := range roots.Items {
		byName[rf.Name] = rf
	}
	decl, left := Declare(&srv, libs.Items, byName, r.ProviderURL)
	paused := srv.Spec.Paused
	res, putErr := r.Receiver.PutConfig(ctx, decl, paused)
	now := r.Now()

	verdict := applied(paused)
	requeue := r.every()
	if putErr != nil {
		verdict, requeue = failed(putErr), r.retry()
		log.WarnContext(ctx, "cluster-plex did not take the Plex declaration", "err", putErr)
	}
	if err := r.applyServerStatus(ctx, &srv, serverStatus(&srv, decl, res, putErr, verdict, now)); err != nil {
		return ctrl.Result{}, err
	}
	results := make(map[string]plexpush.LibraryResult, len(res.Libraries))
	for _, lr := range res.Libraries {
		results[lr.Name] = lr
	}
	for i := range libs.Items {
		l := &libs.Items[i]
		if !l.DeletionTimestamp.IsZero() {
			continue
		}
		v := verdict
		if lv, ok := left[l.Name]; ok {
			v = notApplied(lv.Reason, lv.Message)
		}
		var lr *plexpush.LibraryResult
		if got, ok := results[l.Spec.Title]; ok {
			lr = &got
			if got.Error != "" && putErr == nil {
				v = notApplied(ReasonRejected, got.Error)
			}
		}
		if err := r.applyLibraryStatus(ctx, l, libraryStatus(l, lr, v, now)); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// release hands the server back to its own configuration, then lets the
// PlexServer go. Nothing in Plex is removed.
func (r *Reconciler) release(ctx context.Context, srv *catalogv1alpha1.PlexServer) (ctrl.Result, error) {
	if !k8s.HasFinalizer(srv, Finalizer) {
		return ctrl.Result{}, nil
	}
	if _, err := r.Receiver.PutConfig(ctx, plexpush.Declaration{Release: true}, false); err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "cluster-plex did not take the release; the PlexServer waits", "err", err)
		return ctrl.Result{RequeueAfter: r.retry()}, nil
	}
	if _, err := k8s.RemoveFinalizer(ctx, r.Client, srv, Finalizer); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// verdict is the Applied condition a pass writes.
type verdict struct {
	status          metav1.ConditionStatus
	reason, message string
}

func applied(paused bool) verdict {
	if paused {
		return verdict{metav1.ConditionFalse, ReasonPaused, "paused: cluster-plex answered a plan and changed nothing"}
	}
	return verdict{metav1.ConditionTrue, ReasonApplied, "cluster-plex applied the declaration"}
}

func notApplied(reason, message string) verdict {
	return verdict{metav1.ConditionFalse, reason, message}
}

func failed(err error) verdict {
	if errors.Is(err, plexpush.ErrRejected) || errors.Is(err, plexpush.ErrNotTaken) {
		return notApplied(ReasonRejected, err.Error())
	}
	return notApplied(ReasonUnavailable, err.Error())
}

func setCondition(conds *[]metav1.Condition, gen int64, typ string, v verdict, now time.Time) {
	apimeta.SetStatusCondition(conds, metav1.Condition{
		Type: typ, Status: v.status, Reason: v.reason, Message: v.message,
		ObservedGeneration: gen, LastTransitionTime: metav1.NewTime(now),
	})
}

// serverStatus is the PlexServer's whole status after a put. A put that
// failed keeps what the last answer said.
func serverStatus(srv *catalogv1alpha1.PlexServer, decl plexpush.Declaration, res plexpush.ConfigResult, putErr error, v verdict, now time.Time) catalogv1alpha1.PlexServerStatus {
	st := *srv.Status.DeepCopy()
	st.ObservedGeneration = srv.Generation
	if putErr == nil {
		st.Source = catalogv1alpha1.PlexSourceValues
		if res.Source == plexpush.SourceDeclared {
			st.Source = catalogv1alpha1.PlexSourceDeclared
		}
		st.Leader = res.Leader
		st.Providers = nil
		for _, p := range res.Providers {
			state := catalogv1alpha1.PlexProviderRegistered
			if p.State == plexpush.ProviderRefused {
				state = catalogv1alpha1.PlexProviderRefused
			}
			st.Providers = append(st.Providers, catalogv1alpha1.PlexProviderStatus{
				URI: p.URI, Identifier: p.Identifier, State: state, Message: truncate(p.Message, 512),
			})
		}
		st.Undeclared = capped(res.Undeclared, maxUndeclared)
		st.Plan = nil
		if srv.Spec.Paused {
			st.Plan = capped(res.Plan, maxPlan)
		} else {
			st.DeclarationHash = decl.Sum()
			t := metav1.NewTime(now)
			st.LastAppliedAt = &t
		}
	}
	setCondition(&st.Conditions, srv.Generation, catalogv1alpha1.PlexConditionApplied, v, now)
	if srv.Spec.Paused && putErr == nil {
		setCondition(&st.Conditions, srv.Generation, catalogv1alpha1.PlexConditionPlanned,
			verdict{metav1.ConditionTrue, ReasonPlanned, "the plan is in status.plan"}, now)
	} else {
		apimeta.RemoveStatusCondition(&st.Conditions, catalogv1alpha1.PlexConditionPlanned)
	}
	return st
}

// libraryStatus is a PlexLibrary's whole status: lr is cluster-plex's word
// on it, nil when it had none.
func libraryStatus(l *catalogv1alpha1.PlexLibrary, lr *plexpush.LibraryResult, v verdict, now time.Time) catalogv1alpha1.PlexLibraryStatus {
	st := *l.Status.DeepCopy()
	st.ObservedGeneration = l.Generation
	if lr != nil {
		st.SectionKey = lr.SectionKey
		st.Agent = lr.Agent
		st.Locations = capped(lr.Locations, 16)
		drift := verdict{metav1.ConditionFalse, ReasonOnAgent, "the section is on the declared agent"}
		if lr.Drifted {
			drift = verdict{metav1.ConditionTrue, ReasonDrifted, "the section is on " + lr.Agent + "; switchAgent is off, so it is left there"}
		}
		setCondition(&st.Conditions, l.Generation, catalogv1alpha1.PlexConditionDrifted, drift, now)
	}
	setCondition(&st.Conditions, l.Generation, catalogv1alpha1.PlexConditionApplied, v, now)
	return st
}

func capped(s []string, n int) []string {
	if len(s) > n {
		s = s[:n]
	}
	return slices.Clone(s)
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// applyServerStatus applies the whole status: a field left out is released.
func (r *Reconciler) applyServerStatus(ctx context.Context, srv *catalogv1alpha1.PlexServer, st catalogv1alpha1.PlexServerStatus) error {
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexServerStatusApplyConfiguration]([]catalogv1alpha1.PlexServerStatus{st})
	if err != nil {
		return err
	}
	_, err = k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.PlexServer(srv.Name, srv.Namespace).WithStatus(acs[0]))
	return err
}

// applyLibraryStatus applies the whole status: a field left out is
// released.
func (r *Reconciler) applyLibraryStatus(ctx context.Context, l *catalogv1alpha1.PlexLibrary, st catalogv1alpha1.PlexLibraryStatus) error {
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexLibraryStatusApplyConfiguration]([]catalogv1alpha1.PlexLibraryStatus{st})
	if err != nil {
		return err
	}
	_, err = k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.PlexLibrary(l.Name, l.Namespace).WithStatus(acs[0]))
	return err
}
