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

package library

import (
	"context"
	"fmt"
	"runtime/debug"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// WriteOp is the kind of write an Observer is told of.
type WriteOp uint8

const (
	// WriteCreate makes an object (a create, or an apply that found none).
	WriteCreate WriteOp = iota
	// WriteApply is a server-side apply.
	WriteApply
	// WriteMergePatch is a JSON merge patch.
	WriteMergePatch
	// WriteUpdate sends the whole object: an update, or the object a JSON
	// patch made.
	WriteUpdate
)

// ObservedWrite is a write as its writer sent it: the applied
// configuration (undefaulted), the merge patch document, or the whole
// object of an update (as the store decoded it).
type ObservedWrite struct {
	Op      WriteOp
	Manager string
	// Status is a write to the status subresource.
	Status bool
	Body   map[string]any
}

// An Observer is told of every write the store is about to make: the live
// object (nil for a create), the write, and the object the store will
// store. It runs inside the write and must not change either object; what
// it does is its own business. The ownership observer (pkg/library/
// ownership) compares static ownership with server-side apply here before
// the store is rebuilt on it (the native-columns design, §3.4).
type Observer interface {
	Observe(ctx context.Context, sch *Schema, w ObservedWrite, live, result *unstructured.Unstructured)
}

// observe tells the store's observer of a write. Nothing it does reaches
// the write: a panic is recovered and counted.
func (s *Store) observe(ctx context.Context, sch *Schema, w ObservedWrite, live, result *unstructured.Unstructured) {
	if s.observer == nil {
		return
	}
	defer func() {
		if p := recover(); p != nil {
			metrics.LibraryOwnershipErrors.WithLabelValues(sch.GVK.Kind).Inc()
			logging.FromContext(ctx).Error("library: the write observer panicked; the write goes on",
				"kind", sch.GVK.Kind, "manager", w.Manager, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
		}
	}()
	s.observer.Observe(ctx, sch, w, live, result)
}

// Normalize does to u what the store does to a write's body before
// anything reads it: unknown fields pruned, nulls dropped, defaults
// applied, metadata coerced, ownership records dropped. An observer
// comparing two objects normalizes both.
func (s *Schema) Normalize(u *unstructured.Unstructured) { decode(s, u) }
