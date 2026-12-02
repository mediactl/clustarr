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

// Package libindex is the manager's side of the library's index tables (the
// ADR-0025 batch, B2; decision D-2): the field indexes registered per kind,
// and the leader's indexer that keeps their rows from the change feed with
// the same functions an informer's index ran, so a read by index needs no
// informer.
package libindex

import (
	"fmt"
	"sort"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Func is an index's extractor: the values an object is indexed under.
type Func func(client.Object) []string

type entry struct {
	version int
	fn      Func
}

// Registry is the indexes registered per kind.
type Registry struct {
	mu    sync.RWMutex
	kinds map[schema.GroupVersionKind]map[string]entry
}

// Default is the manager's registry.
var Default = &Registry{}

// Register adds an index of gvk named name to the default registry.
// version names the extractor's logic: raise it whenever fn's logic
// changes, and the indexer computes every row again.
func Register(gvk schema.GroupVersionKind, name string, version int, fn Func) {
	Default.Register(gvk, name, version, fn)
}

// Registered is the default registry's indexes of gvk, by name.
func Registered(gvk schema.GroupVersionKind) map[string]Func { return Default.Registered(gvk) }

// Register adds an index of gvk. The same name at the same version again
// replaces its function: a process that builds a second manager (a test
// binary) registers its indexes again. The same name at another version is
// a bug.
func (r *Registry) Register(gvk schema.GroupVersionKind, name string, version int, fn Func) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.kinds == nil {
		r.kinds = map[schema.GroupVersionKind]map[string]entry{}
	}
	if r.kinds[gvk] == nil {
		r.kinds[gvk] = map[string]entry{}
	}
	if was, dup := r.kinds[gvk][name]; dup && was.version != version {
		panic(fmt.Sprintf("libindex: %s index %q registered at versions %d and %d", gvk.Kind, name, was.version, version))
	}
	r.kinds[gvk][name] = entry{version: version, fn: fn}
}

// Registered is gvk's indexes, by name.
func (r *Registry) Registered(gvk schema.GroupVersionKind) map[string]Func {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]Func{}
	for name, e := range r.kinds[gvk] {
		out[name] = e.fn
	}
	return out
}

// Kinds are the kinds with an index, sorted.
func (r *Registry) Kinds() []schema.GroupVersionKind {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]schema.GroupVersionKind, 0, len(r.kinds))
	for gvk := range r.kinds {
		out = append(out, gvk)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

// Versions is gvk's indexes' versions, by name: the indexer rebuilds an
// index whose stored version differs.
func (r *Registry) Versions(gvk schema.GroupVersionKind) map[string]int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := map[string]int{}
	for name, e := range r.kinds[gvk] {
		out[name] = e.version
	}
	return out
}
