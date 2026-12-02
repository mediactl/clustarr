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

// Package cacheguard keeps every library kind out of a controller-runtime
// cache: the manager's, every agent's and the ui's. It links no manager
// (controller-runtime's root), so the ui may use it (TestUILinksNoAppOrManagerCode).
package cacheguard

import (
	"context"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// ErrLibraryInformer is an informer, an index or a cache read of a library
// kind asked of a guarded cache, which holds none (the ADR-0025 batch, E5;
// the owner's ruling of 2026-12-02 that every library-kind informer goes):
// the manager and the agents read the library kinds through their client's
// Query and follow them by their change feeds, the ui through its view
// (libview).
var ErrLibraryInformer = fmt.Errorf("library: this cache holds no library kind; read it through the client or the view and follow its change feed")

// Guarded wraps a manager's cache constructor so that its cache refuses
// every informer of a library kind -- an informer asked for, an index
// registered, a Get or a List served from it -- rather than build one: a
// watch of a library kind left on an informer would hold the whole kind in
// memory again. The manager's, every agent's and the ui's cache.
func Guarded(inner cache.NewCacheFunc, schemas library.Schemas, scheme *runtime.Scheme) cache.NewCacheFunc {
	if inner == nil {
		inner = cache.New
	}
	return func(cfg *rest.Config, opts cache.Options) (cache.Cache, error) {
		c, err := inner(cfg, opts)
		if err != nil {
			return nil, err
		}
		return &guard{Cache: c, schemas: schemas, scheme: scheme}, nil
	}
}

type guard struct {
	cache.Cache
	schemas library.Schemas
	scheme  *runtime.Scheme
}

// refuse is ErrLibraryInformer when gvk (or the kind its list lists) is a
// library kind.
func (g *guard) refuse(gvk schema.GroupVersionKind) error {
	kind := gvk.Kind
	if g.schemas.For(gvk) == nil {
		var ok bool
		if kind, ok = strings.CutSuffix(gvk.Kind, "List"); !ok || g.schemas.For(gvk.GroupVersion().WithKind(kind)) == nil {
			return nil
		}
	}
	metrics.LibraryInformerRefusals.WithLabelValues(kind).Inc()
	return fmt.Errorf("%w (%s)", ErrLibraryInformer, kind)
}

func (g *guard) refuseObject(obj runtime.Object) error {
	gvk, err := apiutil.GVKForObject(obj, g.scheme)
	if err != nil {
		return nil // the wrapped cache answers what it cannot name
	}
	return g.refuse(gvk)
}

func (g *guard) GetInformer(ctx context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error) {
	if err := g.refuseObject(obj); err != nil {
		return nil, err
	}
	return g.Cache.GetInformer(ctx, obj, opts...)
}

func (g *guard) GetInformerForKind(ctx context.Context, gvk schema.GroupVersionKind, opts ...cache.InformerGetOption) (cache.Informer, error) {
	if err := g.refuse(gvk); err != nil {
		return nil, err
	}
	return g.Cache.GetInformerForKind(ctx, gvk, opts...)
}

func (g *guard) IndexField(ctx context.Context, obj client.Object, field string, fn client.IndexerFunc) error {
	if err := g.refuseObject(obj); err != nil {
		return err
	}
	return g.Cache.IndexField(ctx, obj, field, fn)
}

func (g *guard) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := g.refuseObject(obj); err != nil {
		return err
	}
	return g.Cache.Get(ctx, key, obj, opts...)
}

func (g *guard) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := g.refuseObject(list); err != nil {
		return err
	}
	return g.Cache.List(ctx, list, opts...)
}
