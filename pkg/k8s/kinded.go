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

package k8s

import (
	"context"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"
)

// KindRequest is a reconcile request that names its object's kind: the key
// of one controller serving several kinds through one queue, where one
// controller per kind stood before (the library delete, metadata refresh
// and history replay handlers, 2026-12-02). Each controller costs its
// queue's five goroutines, its start and its workers, whatever it does:
// those three families were 29 of the manager's 54 controllers.
type KindRequest struct {
	GVK schema.GroupVersionKind
	types.NamespacedName
}

// String names the request in logs.
func (r KindRequest) String() string { return r.GVK.Kind + " " + r.NamespacedName.String() }

// KindRequestFor is the request for an object of gvk named key.
func KindRequestFor(gvk schema.GroupVersionKind) func(types.NamespacedName) KindRequest {
	return func(key types.NamespacedName) KindRequest { return KindRequest{GVK: gvk, NamespacedName: key} }
}

// KindSource is the cache's watch of obj's kind (gvk) as KindRequests,
// filtered by predicates: what For(obj) was to a controller of one kind.
func KindSource(c cache.Cache, gvk schema.GroupVersionKind, obj client.Object, predicates ...predicate.Predicate) source.TypedSource[KindRequest] {
	key := KindRequestFor(gvk)
	return source.TypedKind(c, obj, handler.TypedEnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []KindRequest {
		return []KindRequest{key(client.ObjectKeyFromObject(o))}
	}), predicates...)
}

// ByKind is each kind's reconciler, for a controller of KindRequests. Its
// Dispatch hands a request to its kind's reconciler as the request it
// served when it was a controller of its own; a kind it holds no
// reconciler for is answered with nothing. The controller's own Reconcile
// names its subsystem and calls Dispatch.
type ByKind map[schema.GroupVersionKind]reconcile.Reconciler

// Dispatch hands req to its kind's reconciler.
func (b ByKind) Dispatch(ctx context.Context, req KindRequest) (reconcile.Result, error) {
	r, ok := b[req.GVK]
	if !ok {
		return reconcile.Result{}, nil
	}
	return r.Reconcile(ctx, reconcile.Request{NamespacedName: req.NamespacedName})
}

// MetadataOf reads the object of gvk named key through c as its typed kind
// and answers its metadata, for a handler that acts on annotations alone.
// A Get of a PartialObjectMetadata through the manager's cached client
// starts a metadata informer beside the typed one the cache already keeps
// of the kind -- a second watch and a second copy of every object's
// metadata -- so the typed read is the one to make.
func MetadataOf(ctx context.Context, c client.Client, gvk schema.GroupVersionKind, key types.NamespacedName) (*metav1.PartialObjectMetadata, error) {
	o, err := c.Scheme().New(gvk)
	if err != nil {
		return nil, fmt.Errorf("k8s: %s: %w", gvk, err)
	}
	obj, ok := o.(client.Object)
	if !ok {
		return nil, fmt.Errorf("k8s: %s is not a client.Object", gvk)
	}
	if err := c.Get(ctx, key, obj); err != nil {
		return nil, err
	}
	om, ok := obj.(metav1.ObjectMetaAccessor)
	if !ok {
		return nil, fmt.Errorf("k8s: %s carries no ObjectMeta", gvk)
	}
	meta, ok := om.GetObjectMeta().(*metav1.ObjectMeta)
	if !ok {
		return nil, fmt.Errorf("k8s: %s's ObjectMeta is a %T", gvk, om.GetObjectMeta())
	}
	p := &metav1.PartialObjectMetadata{ObjectMeta: *meta}
	p.SetGroupVersionKind(gvk)
	return p, nil
}
