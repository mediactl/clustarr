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

package libindex

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
)

// Versions are the field indexes' versions, by "<Kind>/<index>"; an index
// not named here is at version 1. RAISE an index's version with any change
// to what its extractor answers for the same object: the indexer then
// rebuilds that index alone. TestAnIndexVersionMovesWithItsOutput holds it
// (the architect's condition on the ADR-0025 batch's D-2).
var Versions = map[string]int{
	// 2 (2026-12-14): an audiobook is also filed under its title without
	// Audible's ", Book N" (identity.WithoutBookNumber).
	"Audiobook/rssmatcher.clustarr.io/audiobook-author-title": 2,
}

// Version is the version of kind's index name.
func Version(kind, name string) int {
	if v, ok := Versions[kind+"/"+name]; ok {
		return v
	}
	return 1
}

// Registering wraps a field indexer: an index of a library kind (isLibrary)
// is registered with reg at its version, so the leader's indexer keeps its
// rows (the ADR-0025 batch, B3), and goes no further -- the manager's
// client answers a MatchingFields on a library kind from the index tables
// and its cache holds no library kind (E5); any other kind's index goes to
// the wrapped indexer. The call sites are unchanged: the manager's cache is
// wrapped once (NewCache).
func Registering(fi client.FieldIndexer, scheme *runtime.Scheme, isLibrary func(schema.GroupVersionKind) bool, reg *Registry) client.FieldIndexer {
	return registering{inner: fi, scheme: scheme, isLibrary: isLibrary, reg: reg}
}

type registering struct {
	inner     client.FieldIndexer
	scheme    *runtime.Scheme
	isLibrary func(schema.GroupVersionKind) bool
	reg       *Registry
}

func (r registering) IndexField(ctx context.Context, obj client.Object, field string, fn client.IndexerFunc) error {
	if register(r.scheme, r.isLibrary, r.reg, obj, field, fn) {
		return nil
	}
	return r.inner.IndexField(ctx, obj, field, fn)
}

// register registers an index of a library kind with reg, and says whether
// obj is one.
func register(scheme *runtime.Scheme, isLibrary func(schema.GroupVersionKind) bool, reg *Registry, obj client.Object, field string, fn client.IndexerFunc) bool {
	gvk, err := apiutil.GVKForObject(obj, scheme)
	if err != nil || !isLibrary(gvk) {
		return false
	}
	reg.Register(gvk, field, Version(gvk.Kind, field), Func(fn))
	return true
}

// NewCache wraps a manager's cache constructor so that its cache, the
// manager's field indexer, registers as Registering does, an index of a
// library kind with reg alone.
func NewCache(inner cache.NewCacheFunc, scheme *runtime.Scheme, isLibrary func(schema.GroupVersionKind) bool, reg *Registry) cache.NewCacheFunc {
	if inner == nil {
		inner = cache.New
	}
	return func(cfg *rest.Config, opts cache.Options) (cache.Cache, error) {
		c, err := inner(cfg, opts)
		if err != nil {
			return nil, err
		}
		return &registeringCache{Cache: c, scheme: scheme, isLibrary: isLibrary, reg: reg}, nil
	}
}

type registeringCache struct {
	cache.Cache
	scheme    *runtime.Scheme
	isLibrary func(schema.GroupVersionKind) bool
	reg       *Registry
}

func (c *registeringCache) IndexField(ctx context.Context, obj client.Object, field string, fn client.IndexerFunc) error {
	if register(c.scheme, c.isLibrary, c.reg, obj, field, fn) {
		return nil
	}
	return c.Cache.IndexField(ctx, obj, field, fn)
}
