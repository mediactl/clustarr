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

// Package watch is a controller's watch of another kind's objects, whichever
// way the kind is stored (ADR-0030): a custom resource through the manager's
// informer, a library kind through its change feed. The builder's
// Watches(obj, handler, predicates) reads an informer, which the cache refuses
// for a library kind (cacheguard.ErrLibraryInformer); Kind is the one call the
// two controllers that watch Movie, Series and Comic through the builder make
// instead, so the same call serves a kind before and after it moves.
package watch

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/runtime"
	apiwatch "k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// Kind is the source of obj's kind, mapped by m under preds. A library kind
// (lib knows its schema) is followed through its change feed from the head --
// what changed while no manager ran is the controllers' own start's -- and
// needs every predicate to be a k8s.Projector; any other kind is the
// cache's informer, as Watches was. A library kind with no store is an error.
// consumer names the feed in its counts and logs.
func Kind(mgr ctrl.Manager, lib *library.Store, obj client.Object, consumer string, m handler.MapFunc, preds ...predicate.Predicate) (source.TypedSource[reconcile.Request], error) {
	return kind(mgr.GetCache(), mgr.GetScheme(), lib, obj, consumer, m, preds)
}

func kind(c cache.Cache, scheme *runtime.Scheme, lib *library.Store, obj client.Object, consumer string, m handler.MapFunc, preds []predicate.Predicate) (source.TypedSource[reconcile.Request], error) {
	gvk, err := apiutil.GVKForObject(obj, scheme)
	if err != nil {
		return nil, fmt.Errorf("watch: %w", err)
	}
	var sch *library.Schema
	if lib != nil {
		sch = lib.Schemas().For(gvk)
	}
	switch {
	case sch != nil:
		return Feed(lib, sch, obj, consumer, m, preds)
	case library.IsKind(gvk.GroupKind()):
		return nil, fmt.Errorf("watch: %s is a library kind, which a controller follows through its change feed, and there is no library store", gvk.Kind)
	}
	return source.Kind(c, obj, handler.EnqueueRequestsFromMapFunc(m), preds...), nil
}

// Feed is the change feed of sch's kind as a source of requests: m's for
// an object that changed in a value preds compare, as the informer's
// predicates and handler passed it. A create and a delete wake m's requests
// too, unless every predicate passes neither (k8s.UpdatesOnly).
func Feed(lib *library.Store, sch *library.Schema, obj client.Object, consumer string, m handler.MapFunc, preds []predicate.Predicate) (source.TypedSource[reconcile.Request], error) {
	pr, ok := k8s.ProjectorOf(preds)
	if !ok {
		return nil, fmt.Errorf("watch: the feed of %s answers a projector, and a predicate of %s's watch is none", sch.GVK.Kind, consumer)
	}
	var projs []libfeed.Projection
	for _, p := range pr.Projections() {
		projs = append(projs, libfeed.Projection{Name: p.Name, Of: p.Of})
	}
	updatesOnly := k8s.IsUpdatesOnly(pr)
	return libfeed.Source(libfeed.SourceOptions[reconcile.Request]{
		Store: lib, Schema: sch, Consumer: consumer, Projections: projs,
		New: func() client.Object { return obj.DeepCopyObject().(client.Object) },
		Handle: func(ctx context.Context, e libfeed.Event, q workqueue.TypedRateLimitingInterface[reconcile.Request]) {
			if e.Object == nil {
				return
			}
			switch e.Type {
			case apiwatch.Added, apiwatch.Deleted:
				if updatesOnly {
					return
				}
			default:
				if !pr.PassesChanged(e.Changed) {
					return
				}
			}
			for _, r := range m(ctx, e.Object) {
				q.Add(r)
			}
		},
	}), nil
}
