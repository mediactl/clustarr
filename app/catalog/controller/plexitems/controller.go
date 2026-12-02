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

package plexitems

import (
	"context"
	"errors"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/plexitems"
)

// The kinds told, as the pusher keys them.
const (
	KindMovie  = "Movie"
	KindSeries = "Series"
)

// subsystem is the package's logging subsystem.
const subsystem = "catalog.plexitems"

// reconciler tells the receiver one kind's items: it reads the object the
// request names from the manager's cache and hands its document, or its
// absence, to the Pusher. It writes nothing to Kubernetes.
type reconciler struct {
	pusher *Pusher
	kind   string
	// item reads the named object and answers its document; false when it
	// is gone.
	item func(ctx context.Context, key client.ObjectKey) (plexitems.Item, bool, error)
}

func (r *reconciler) Reconcile(ctx context.Context, req reconcile.Request) (ctrl.Result, error) {
	ctx = logging.Subsystem(ctx, subsystem)
	ctx, span := tracing.Start(ctx, "plexitems.Reconcile")
	defer span.End()
	if req.Namespace != r.pusher.Namespace {
		return ctrl.Result{}, nil
	}
	it, found, err := r.item(ctx, req.NamespacedName)
	if err != nil {
		return ctrl.Result{}, err
	}
	var doc *plexitems.Item
	if found {
		doc = &it
	}
	wait, err := r.pusher.Tell(ctx, r.kind, req.Name, doc)
	if err != nil {
		logging.FromContext(ctx).Warn("telling Plex an item failed; trying again", "kind", r.kind, "name", req.Name, "err", err)
		return ctrl.Result{}, err
	}
	// A full sync being waited out: come back when it may be tried.
	return ctrl.Result{RequeueAfter: wait}, nil
}

// +kubebuilder:rbac:groups=catalog.clustarr.io,resources=movies;series,verbs=get;list;watch
// The Plex token the receiver checks, read from its Secret at each push.
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// Setup registers the Movie and the Series controller over one Pusher.
// Both run under the manager's lease, one reconcile at a time each.
func Setup(mgr ctrl.Manager, p *Pusher) error {
	if p.Now == nil || p.Reader == nil || p.Receiver == nil {
		return errors.New("plexitems: the pusher needs its reader, its receiver and a clock")
	}
	reader := mgr.GetClient()
	movies := &reconciler{pusher: p, kind: KindMovie,
		item: func(ctx context.Context, key client.ObjectKey) (plexitems.Item, bool, error) {
			var m catalogv1.Movie
			if err := reader.Get(ctx, key, &m); err != nil {
				return plexitems.Item{}, false, ignoreNotFound(err)
			}
			return MovieItem(&m), true, nil
		}}
	series := &reconciler{pusher: p, kind: KindSeries,
		item: func(ctx context.Context, key client.ObjectKey) (plexitems.Item, bool, error) {
			var s catalogv1.Series
			if err := reader.Get(ctx, key, &s); err != nil {
				return plexitems.Item{}, false, ignoreNotFound(err)
			}
			return SeriesItem(&s), true, nil
		}}
	opts := controller.Options{MaxConcurrentReconciles: 1, ReconciliationTimeout: 5 * time.Minute}
	if err := ctrl.NewControllerManagedBy(mgr).Named("plexitems-movie").For(&catalogv1.Movie{}).WithOptions(opts).Complete(movies); err != nil {
		return err
	}
	return ctrl.NewControllerManagedBy(mgr).Named("plexitems-series").For(&catalogv1.Series{}).WithOptions(opts).Complete(series)
}

func ignoreNotFound(err error) error {
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
