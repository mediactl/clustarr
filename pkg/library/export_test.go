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
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"time"

	"context"

	"github.com/jackc/pgx/v5"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
)

// ListConditions is the WHERE a list with these selectors sends to the
// database, with its arguments: what a test explains to see the index used.
func (s *Schema) ListConditions(field fields.Selector, label labels.Selector) (conds []string, args []any) {
	var a sqlArgs
	conds = s.narrow(selection{labels: label, fields: field}, &a)
	return conds, a.args
}

// SelectableIndexNames are the names of the indexes a migration makes for
// the kind's selectable fields, by the field's path.
func (s *Schema) SelectableIndexNames() map[string]string {
	out := map[string]string{}
	for _, ix := range s.selectableIndexes() {
		for path, expr := range s.fieldSQL {
			if expr == ix.expr {
				out[path] = ix.name
			}
		}
	}
	return out
}

// ApplyForTest is server-side apply of applied over live as manager, by the
// kind's own field managers and nothing else the store does (no
// validation, no prepare): what static ownership is proved equal to.
func (s *Schema) ApplyForTest(live, applied *unstructured.Unstructured, manager string, status bool) (*unstructured.Unstructured, error) {
	out, err := fieldManager(s, status).Apply(live.DeepCopy(), applied.DeepCopy(), manager, true)
	if err != nil {
		return nil, err
	}
	return out.(*unstructured.Unstructured), nil
}

// MergeForTest is a JSON merge patch of live as manager, as Patch makes it.
func (s *Schema) MergeForTest(live *unstructured.Unstructured, patch map[string]any, manager string, status bool) *unstructured.Unstructured {
	patched := &unstructured.Unstructured{Object: mergeJSON(runtime.DeepCopyJSON(live.Object), runtime.DeepCopyJSON(patch)).(map[string]any)}
	decode(s, patched)
	return fieldManager(s, status).UpdateNoErrors(live.DeepCopy(), patched, manager).(*unstructured.Unstructured)
}

// StructuralForTest is the kind's structural schema.
func (s *Schema) StructuralForTest() *structuralschema.Structural { return s.structural }

// InsertNativeForTest writes u, a new object with its uid, to a native
// store as its rows, as a create does.
func (s *Store) InsertNativeForTest(ctx context.Context, sch *Schema, u *unstructured.Unstructured) error {
	l, err := sch.Layout()
	if err != nil {
		return err
	}
	rows, _, err := l.Encode(u, nil)
	if err != nil {
		return err
	}
	return s.withConn(ctx, func(c *pgx.Conn) error {
		tx, err := c.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := insertRows(ctx, tx, l, rows); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
}

// GetNativeForTest is getNative.
func (s *Store) GetNativeForTest(ctx context.Context, sch *Schema, namespace, name string) (*unstructured.Unstructured, error) {
	return s.getNative(ctx, sch, namespace, name)
}

// HoldersNativeForTest is the holders of a native object's shared paths.
func (s *Store) HoldersNativeForTest(ctx context.Context, sch *Schema, namespace, name string) (ownership.Holders, error) {
	_, h, err := s.getNativeHeld(ctx, sch, namespace, name)
	return h, err
}

// ListNativeForTest is listNative's objects, by name in uid order, and the
// kind's sequence at their snapshot.
func (s *Store) ListNativeForTest(ctx context.Context, sch *Schema, namespace string, f fields.Selector, l labels.Selector) ([]*unstructured.Unstructured, int64, error) {
	var out []*unstructured.Unstructured
	v, err := s.listNative(ctx, sch, namespace, selection{fields: f, labels: l}, func(u *unstructured.Unstructured) error {
		out = append(out, u)
		return nil
	})
	return out, v, err
}

// NativePage is how many rows a List's cursor fetches at a time.
const NativePage = nativePage

// NativePeakForTest is the most rows a native List's cursor has held.
func NativePeakForTest() int { return int(nativePeak.Load()) }

// NativeStatementsForTest is how many write statements the native storage
// has sent.
func NativeStatementsForTest() int64 { return nativeStatements.Load() }

// SetMigrateLockTimeoutForTest sets how long a native migration's lock
// waits, for a test of a migration queued behind a reader.
func SetMigrateLockTimeoutForTest(d time.Duration) (restore func()) {
	prev := migrateLockTimeout
	migrateLockTimeout = d
	return func() { migrateLockTimeout = prev }
}

// DefaultForTest is u with the schema's defaults filled, as every write
// fills them before it encodes.
func (s *Schema) DefaultForTest(u *unstructured.Unstructured) *unstructured.Unstructured {
	c := u.DeepCopy()
	applyDefaults(c.Object, s.structural)
	return c
}

// WithMutateForTest is o, its conversion changing each object with f
// before it is written: the checks must name what f changed.
func WithMutateForTest(o ConvertOptions, f func(*unstructured.Unstructured)) ConvertOptions {
	o.mutate = f
	return o
}

// NativeWriteTimesForTest are the native writes' total time and the part
// of it composing ownership took, in nanoseconds.
func NativeWriteTimesForTest() (write, compose int64) {
	return nativeWriteNanos.Load(), nativeComposeNanos.Load()
}

// KeysSQL is the statement Store.Keys sends for these selectors.
func KeysSQL(sch *Schema, namespace string, field fields.Selector, label labels.Selector) string {
	q, _, _ := sch.keysQuery(namespace, selection{labels: label, fields: field})
	return q
}

// IndexStatementsForTest is how many statements the index writes have
// sent (B2b: a page is at most four).
func IndexStatementsForTest() int64 { return ixStatements.Load() }
