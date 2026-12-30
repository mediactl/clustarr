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

// Package users reconciles PlexUsers and PlexSharings into plex.tv and Plex
// (docs/superpowers/specs/2026-12-02-plex-users-design.md, as amended
// 2026-12-03 and 2026-12-08): a PlexUser is one person's share of the
// server -- invited, brought to its libraries, features and filters, removed
// when it expires or is deleted -- and a PlexSharing's status carries the
// server's library catalog and the shares no PlexUser declares. The manager
// owns both kinds end to end: their status and PlexUser's finalizer are
// written here; the server's libraries are read from Plex's own API, and
// plex.tv is called directly on the owner's token (ADR-0027's amendments of
// 2026-12-03 and 2026-12-08).
package users

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	catalogac "github.com/mediactl/clustarr/api/applyconfiguration/catalog/v1alpha1"
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexusers;plexsharings,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexusers/status;plexsharings/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=plexusers/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

const (
	// passName is the one request a namespace's pass is queued under:
	// every PlexUser and PlexSharing of it is judged against one read of
	// Plex and plex.tv.
	passName = "plex-sharing"

	defaultEvery = 5 * time.Minute
	defaultRetry = time.Minute
)

// Reconciler runs a namespace's pass: what Plex and plex.tv hold is read
// once, then every PlexUser's share is brought to its spec and every
// PlexSharing's status is written. A pass runs when a PlexUser or a
// PlexSharing is created, its spec changes or its deletion begins, and
// every Every besides, which is how an invite accepted on plex.tv is seen.
type Reconciler struct {
	// Client is the manager's client: the cache for lists, and every write.
	Client client.Client
	// Reader reads a PlexUser afresh before it is judged; nil reads
	// through Client.
	Reader   client.Reader
	Server   *sharing.Server
	TV       *sharing.TV
	Recorder events.EventRecorder
	// Now is the pass's clock; required.
	Now func() time.Time
	// Every is how often a pass runs besides on a change; Retry how soon
	// after Plex or plex.tv did not answer. Defaults 5m and 1m.
	Every, Retry time.Duration

	// mu guards asked: what this process last asked plex.tv of each share,
	// by the share's id (syncShare's hold).
	mu    sync.Mutex
	asked map[int64]ask

	// again is where a pass is asked for out of turn (Again).
	again chan event.GenericEvent
}

func (r *Reconciler) reader() client.Reader {
	if r.Reader != nil {
		return r.Reader
	}
	return r.Client
}

// SetupWithManager queues a namespace's pass for any change of its
// PlexUsers or PlexSharings that is not a status write.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	toPass := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: passName}}}
	})
	changed := builder.WithPredicates(predicate.Funcs{UpdateFunc: func(e event.UpdateEvent) bool {
		return e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() ||
			e.ObjectOld.GetDeletionTimestamp().IsZero() && !e.ObjectNew.GetDeletionTimestamp().IsZero()
	}})
	r.again = make(chan event.GenericEvent, againBuffer)
	return ctrl.NewControllerManagedBy(mgr).
		Named("plexusers").
		WatchesRawSource(source.Channel(r.again, toPass)).
		Watches(&catalogv1alpha1.PlexUser{}, toPass, changed).
		Watches(&catalogv1alpha1.PlexSharing{}, toPass, changed).
		Watches(&catalogv1alpha1.PlexCollection{}, toPass, builder.WithPredicates(collectionsChanged())).
		WithOptions(controller.Options{ReconciliationTimeout: 5 * time.Minute}).
		Complete(r)
}

// Reconcile is one namespace's pass.
func (r *Reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, "catalog.plexusers")
	ctx, span := tracing.Start(ctx, "plexusers.Reconcile")
	defer span.End()
	log := logging.FromContext(ctx).With("namespace", req.Namespace)

	var users catalogv1alpha1.PlexUserList
	if err := r.Client.List(ctx, &users, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var sharings catalogv1alpha1.PlexSharingList
	if err := r.Client.List(ctx, &sharings, client.InNamespace(req.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	if len(users.Items) == 0 && len(sharings.Items) == 0 {
		return ctrl.Result{}, nil
	}
	slices.SortFunc(users.Items, func(a, b catalogv1alpha1.PlexUser) int {
		if c := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})

	w, loadErr := sharing.Load(ctx, r.Server, r.TV)
	if loadErr != nil {
		log.Warn("read Plex and plex.tv", "err", loadErr)
	}
	var claimed claims
	if w != nil {
		claimed = claimedBy(w, users.Items)
	}
	for i := range users.Items {
		if ctx.Err() != nil {
			return ctrl.Result{}, ctx.Err()
		}
		r.reconcileUser(ctx, client.ObjectKeyFromObject(&users.Items[i]), w, loadErr)
	}
	var adopted adoption
	if w != nil && loadErr == nil {
		if adopts(sharings.Items) {
			adopted = r.adopt(ctx, w, req.Namespace, users.Items, claimed)
		}
		if ps := sharesHome(sharings.Items); ps != nil {
			r.declareHome(ctx, w, ps, users.Items, claimed, &adopted)
		}
	}
	for i := range sharings.Items {
		if ctx.Err() != nil {
			return ctrl.Result{}, ctx.Err()
		}
		r.reconcileSharing(ctx, &sharings.Items[i], w, loadErr, claimed, adopted)
	}
	next := cmpDuration(r.Every, defaultEvery)
	if loadErr != nil {
		next = cmpDuration(r.Retry, defaultRetry)
	}
	return ctrl.Result{RequeueAfter: next}, nil
}

func cmpDuration(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// reconcileUser is one PlexUser, read afresh so its status is the last
// written: its deletion, its finalizer, or a sync; then its status and
// Events.
func (r *Reconciler) reconcileUser(ctx context.Context, key client.ObjectKey, w *sharing.World, loadErr error) {
	log := logging.FromContext(ctx).With("plexuser", key)
	var u catalogv1alpha1.PlexUser
	if err := r.reader().Get(ctx, key, &u); err != nil {
		if !apierrors.IsNotFound(err) {
			log.Warn("read the PlexUser", "err", err)
		}
		return
	}
	if k8s.IsDeleting(&u) {
		if !k8s.HasFinalizer(&u, catalogv1alpha1.PlexUserFinalizer) {
			return
		}
		if loadErr != nil {
			log.Warn("remove the share; the finalizer stays", "err", loadErr)
			r.event(&u, true, catalogv1alpha1.PlexUserReasonPlexUnavailable, "could not reach Plex or plex.tv to remove the share: "+loadErr.Error())
			return
		}
		if err := r.removeUser(ctx, w, &u); err != nil {
			log.Warn("remove the share; the finalizer stays", "err", err)
			r.event(&u, true, catalogv1alpha1.PlexUserReasonPlexUnavailable, "could not remove the share: "+err.Error())
			return
		}
		if _, err := k8s.RemoveFinalizer(ctx, r.Client, &u, catalogv1alpha1.PlexUserFinalizer); err != nil {
			log.Warn("release the finalizer", "err", err)
			return
		}
		log.Info("deleted; the share is removed from plex.tv")
		r.event(&u, false, "Deleted", "removed the share (or cancelled the invite) on plex.tv")
		return
	}
	if _, err := k8s.EnsureFinalizer(ctx, r.Client, &u, catalogv1alpha1.PlexUserFinalizer); err != nil {
		log.Warn("add the finalizer", "err", err)
		return
	}

	prev := u.DeepCopy().Status
	prevCond := syncedOf(prev.Conditions)
	st, v := r.judgeUser(ctx, w, loadErr, &u)
	if err := r.applyUserStatus(ctx, &u, st); err != nil {
		log.Warn("write the PlexUser's status", "err", err)
	}
	switch {
	case prevCond == nil || prevCond.Reason != v.Reason || prev.State != st.State:
		if st.State != prev.State {
			log.Info("PlexUser state", "state", st.State, "reason", v.Reason, "message", v.Message)
		}
		if !healthy(v.Reason) {
			log.Warn("the PlexUser is not in sync", "reason", v.Reason, "message", v.Message)
		}
		r.event(&u, !healthy(v.Reason), v.Reason, v.Message)
	case strings.HasPrefix(v.Message, "brought "):
		log.Info("brought plex.tv to the spec", "message", v.Message)
		r.event(&u, false, "Applied", v.Message)
	}
}

// judgeUser is a live PlexUser's new status, whole, and how its sync
// ended: a sync against w, or what the last one recorded when Plex or
// plex.tv did not answer (loadErr).
func (r *Reconciler) judgeUser(ctx context.Context, w *sharing.World, loadErr error, u *catalogv1alpha1.PlexUser) (catalogv1alpha1.PlexUserStatus, verdict) {
	prev := u.DeepCopy().Status
	var (
		st catalogv1alpha1.PlexUserStatus
		v  verdict
	)
	if loadErr != nil {
		st, v = unavailable(prev, loadErr)
	} else {
		st, v = r.syncUser(ctx, w, u)
	}
	now := r.now()
	if v.Reason != catalogv1alpha1.PlexUserReasonPlexUnavailable {
		t := metav1.NewTime(now.UTC())
		st.LastSyncedAt = &t
	}
	st.Conditions = []metav1.Condition{condition(syncedOf(prev.Conditions), v, u.Generation, now)}
	return st, v
}

// judgeSharing is a PlexSharing's new status, whole, and how it ended.
func (r *Reconciler) judgeSharing(ctx context.Context, w *sharing.World, loadErr error, ps *catalogv1alpha1.PlexSharing, claimed claims, adopted adoption) (catalogv1alpha1.PlexSharingStatus, verdict) {
	prev := ps.DeepCopy().Status
	var (
		st catalogv1alpha1.PlexSharingStatus
		v  verdict
	)
	if loadErr != nil {
		st, v = prev, verdict{Reason: catalogv1alpha1.PlexUserReasonPlexUnavailable, Message: loadErr.Error()}
		st.ObservedGeneration = ps.Generation
	} else {
		st, v = r.syncSharing(ctx, w, ps, claimed)
		if note := adopted.note(); note != "" && ps.Spec.Adopt && v.Reason == catalogv1alpha1.PlexUserReasonSynced {
			v.Message += "; " + note
		}
		if note := adopted.homeNote(); note != "" && ps.Spec.ShareHome && v.Reason == catalogv1alpha1.PlexUserReasonSynced {
			v.Message += "; " + note
		}
	}
	now := r.now()
	if v.Reason != catalogv1alpha1.PlexUserReasonPlexUnavailable {
		t := metav1.NewTime(now.UTC())
		st.LastSyncedAt = &t
	}
	st.Conditions = []metav1.Condition{condition(syncedOf(prev.Conditions), v, ps.Generation, now)}
	return st, v
}

// reconcileSharing is one PlexSharing's status.
func (r *Reconciler) reconcileSharing(ctx context.Context, ps *catalogv1alpha1.PlexSharing, w *sharing.World, loadErr error, claimed claims, adopted adoption) {
	log := logging.FromContext(ctx).With("plexsharing", client.ObjectKeyFromObject(ps))
	if k8s.IsDeleting(ps) {
		return
	}
	prevCond := syncedOf(ps.Status.Conditions)
	st, v := r.judgeSharing(ctx, w, loadErr, ps, claimed, adopted)
	if err := r.applySharingStatus(ctx, ps, st); err != nil {
		log.Warn("write the PlexSharing's status", "err", err)
	}
	if (prevCond == nil || prevCond.Reason != v.Reason) && !healthy(v.Reason) {
		log.Warn("the PlexSharing is not in sync", "reason", v.Reason, "message", v.Message)
		r.event(ps, true, v.Reason, v.Message)
	}
}

// applyUserStatus applies the whole status: a field left out is released.
func (r *Reconciler) applyUserStatus(ctx context.Context, u *catalogv1alpha1.PlexUser, st catalogv1alpha1.PlexUserStatus) error {
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexUserStatusApplyConfiguration]([]catalogv1alpha1.PlexUserStatus{st})
	if err != nil {
		return err
	}
	_, err = k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.PlexUser(u.Name, u.Namespace).WithStatus(acs[0]))
	return err
}

// applySharingStatus applies the whole status: a field left out is
// released.
func (r *Reconciler) applySharingStatus(ctx context.Context, ps *catalogv1alpha1.PlexSharing, st catalogv1alpha1.PlexSharingStatus) error {
	acs, err := k8s.ApplyConfigurationsFrom[catalogac.PlexSharingStatusApplyConfiguration]([]catalogv1alpha1.PlexSharingStatus{st})
	if err != nil {
		return err
	}
	_, err = k8s.PatchStatus(ctx, r.Client, k8s.ManagerCatalog, catalogac.PlexSharing(ps.Name, ps.Namespace).WithStatus(acs[0]))
	return err
}

func (r *Reconciler) event(obj client.Object, warning bool, reason, msg string) {
	if r.Recorder == nil {
		return
	}
	kind := corev1.EventTypeNormal
	if warning {
		kind = corev1.EventTypeWarning
	}
	r.Recorder.Eventf(obj, nil, kind, reason, "Reconcile", "%s", msg)
}
