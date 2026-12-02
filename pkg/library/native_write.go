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
	"errors"
	"fmt"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	structuralpruning "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/apimachinery/pkg/util/validation/field"

	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// The native writes (the native-columns design, §6). Every step before
// the rows is the store's as it was -- pruning, nulls, defaults, the
// protected metadata, the validators and the Go-coded rules, the row lock
// and the version compare -- but the merge: a write is composed under the
// ownership table (pkg/library/ownership), and one outside its share is
// refused whole. The rows it makes are compared with the live rows and only
// what changed is sent: the parent's changed columns, a changed child
// table's rows replaced, the parent touched when only its children
// changed, nothing when nothing did. A delete is soft.

// ErrNotOwner is a write static ownership refused: every path it sent
// outside its writer's share. Nothing of the write is made.
type ErrNotOwner struct {
	Kind    string
	Refused []ownership.NotOwner
}

func (e *ErrNotOwner) Error() string {
	paths := make([]string, len(e.Refused))
	for i, r := range e.Refused {
		paths[i] = r.Path
	}
	sh := ownership.Share{}
	if len(e.Refused) > 0 {
		sh = e.Refused[0].Share
	}
	sub := sh.Subresource
	if sub == "" {
		sub = "main"
	}
	return fmt.Sprintf("library: %s's share of %s (%s) does not hold %s", sh.Manager, e.Kind, sub, strings.Join(paths, ", "))
}

// Status answers as the apiserver's Forbidden: a refusal is no conflict,
// and a retry of the same write is refused again.
func (e *ErrNotOwner) Status() metav1.Status {
	return metav1.Status{Status: metav1.StatusFailure, Code: 403, Reason: metav1.StatusReasonForbidden, Message: e.Error()}
}

// nativeStatements counts the write statements the native storage sent: a
// test reads what one write sent.
var nativeStatements atomic.Int64

// nativeWriteNanos and nativeComposeNanos are the time native writes took
// and the part of it composing ownership took (the native-columns plan's
// N12 measurement of Compose's share).
var nativeWriteNanos, nativeComposeNanos atomic.Int64

// insertRows writes a new object's rows, its parent's first (the trigger
// stamps it), in one batch.
func insertRows(ctx context.Context, tx pgx.Tx, l *Layout, rows Rows) error {
	b := &pgx.Batch{}
	for _, t := range l.Tables() {
		queueInserts(b, l, t, rows[t.Name])
	}
	return sendBatch(ctx, tx, b)
}

// queueInserts queues t's rows, each with its non-NULL columns: no column
// has a DEFAULT, so one left out is NULL, and a role inserts only the
// columns it is granted (the ui never names a status column).
func queueInserts(b *pgx.Batch, l *Layout, t *Table, rows []Row) {
	for _, r := range rows {
		var cols, marks []string
		var args []any
		for _, c := range t.Columns {
			if t == l.Parent && (c.Name == "version" || c.Name == "deleted_seq") {
				continue
			}
			if r[c.Name] == nil {
				continue
			}
			cols = append(cols, Quote(c.Name))
			args = append(args, r[c.Name])
			marks = append(marks, fmt.Sprintf("$%d", len(args)))
		}
		b.Queue(`INSERT INTO library.`+t.Name+` (`+strings.Join(cols, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
	}
}

func sendBatch(ctx context.Context, tx pgx.Tx, b *pgx.Batch) error {
	if b.Len() == 0 {
		return nil
	}
	nativeStatements.Add(int64(b.Len()))
	br := tx.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	for range b.Len() {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return br.Close()
}

// readNativeTx is one live object's rows, its parent's row locked, in tx;
// nil when it has none.
func readNativeTx(ctx context.Context, tx pgx.Tx, l *Layout, namespace, name string) (Rows, error) {
	out := Rows{}
	rows, err := tx.Query(ctx, `SELECT `+columnsSQL(l.Parent, "")+` FROM library.`+l.Parent.Name+
		` WHERE namespace = $1 AND name = $2 AND deleted_seq IS NULL FOR UPDATE`, namespace, name)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		r, err := readRow(l.Parent, rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out[l.Parent.Name] = append(out[l.Parent.Name], r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out[l.Parent.Name]) == 0 {
		return nil, nil
	}
	uid := out[l.Parent.Name][0]["uid"]
	b := &pgx.Batch{}
	tables := l.Tables()[1:]
	for _, t := range tables {
		b.Queue(`SELECT `+columnsSQL(t, "")+` FROM library.`+t.Name+` WHERE uid = $1 ORDER BY `+quoteAll(t.Keys), uid)
	}
	br := tx.SendBatch(ctx, b)
	defer func() { _ = br.Close() }()
	for _, t := range tables {
		rs, err := br.Query()
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			r, err := readRow(t, rs)
			if err != nil {
				rs.Close()
				return nil, err
			}
			out[t.Name] = append(out[t.Name], r)
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	return out, br.Close()
}

// nativeWrite is what a write to an existing object needs.
type nativeWrite struct {
	op     ownership.Op
	share  ownership.Share
	body   map[string]any
	rv     string    // a resourceVersion precondition, "" for none
	uid    types.UID // a uid precondition, "" for none
	status bool
	// patchJSON, when set, makes the body from the live object (a JSON
	// patch is composed as the update it results in).
	patchJSON func(live *unstructured.Unstructured) (*unstructured.Unstructured, error)
	// create is the object an apply makes when none is there.
	create bool
}

// writeNative composes w on the live object and writes what changed.
func (s *Store) writeNative(ctx context.Context, sch *Schema, namespace, name string, w nativeWrite) (*unstructured.Unstructured, error) {
	// A write that may create (an apply) and loses the create to another
	// writer tries again, and then applies to the object the other made, as
	// the JSON storage's apply does.
	for try := 1; ; try++ {
		out, err := s.writeNativeOnce(ctx, sch, namespace, name, w)
		if w.create && try < 3 && apierrors.IsAlreadyExists(err) {
			continue
		}
		return out, err
	}
}

// writeNativeOnce is one transaction of writeNative.
func (s *Store) writeNativeOnce(ctx context.Context, sch *Schema, namespace, name string, w nativeWrite) (*unstructured.Unstructured, error) {
	start := time.Now()
	defer func() { nativeWriteNanos.Add(int64(time.Since(start))) }()
	l, err := sch.Layout()
	if err != nil {
		return nil, err
	}
	var out *unstructured.Unstructured
	err = s.withConn(ctx, func(c *pgx.Conn) error {
		tx, err := c.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		liveRows, err := readNativeTx(ctx, tx, l, namespace, name)
		if err != nil {
			return err
		}
		if liveRows == nil {
			if !w.create || w.status {
				return notFound(sch, name)
			}
			if w.rv != "" {
				return conflict(sch, name)
			}
			u := &unstructured.Unstructured{Object: w.body}
			out, err = s.createNativeTx(ctx, tx, sch, l, u, w.share.Manager, w.op == ownership.OpApply)
			if err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		live, holders, err := l.Decode(liveRows)
		if err != nil {
			return err
		}
		if w.rv != "" && w.rv != live.GetResourceVersion() {
			return conflict(sch, name)
		}
		if w.uid != "" && w.uid != live.GetUID() {
			return apierrors.NewConflict(sch.GroupResource(), name,
				fmt.Errorf("precondition failed: UID in precondition: %v, UID in object meta: %v", w.uid, live.GetUID()))
		}
		body := w.body
		if w.patchJSON != nil {
			patched, err := w.patchJSON(live.DeepCopy())
			if err != nil {
				return err
			}
			decode(sch, patched)
			body = patched.Object
		}
		composing := time.Now()
		composed, next, refused, err := ownership.Compose(ownershipTable, sch.GVK.Kind, live, holders, ownership.Write{Op: w.op, Share: w.share, Body: body})
		nativeComposeNanos.Add(int64(time.Since(composing)))
		if err != nil {
			return err
		}
		if len(refused) > 0 {
			sub := w.share.Subresource
			if sub == "" {
				sub = "main"
			}
			metrics.LibraryOwnershipRefusals.WithLabelValues(sch.GVK.Kind, w.share.Manager, sub).Inc()
			return &ErrNotOwner{Kind: sch.GVK.Kind, Refused: refused}
		}
		obj := composed.DeepCopy()
		if w.op == ownership.OpApply {
			keepUnowned(sch, live.Object, obj.Object, body, w.status)
			emptiedRoot(sch, live.Object, obj.Object, w.status)
		}
		if w.op == ownership.OpApply {
			// An apply is judged with its nulls, as server-side apply
			// judges it: a null where the schema takes none is invalid.
			decodeApplied(sch, obj)
		} else {
			decode(sch, obj)
		}
		next = ownership.TakeDefaulted(ownershipTable, sch.GVK.Kind, ownership.Write{Op: w.op, Share: w.share, Body: body}, live, composed, obj, holders, next)
		prepare(obj, live, w.status)
		var errs field.ErrorList
		if w.status {
			errs = validateValues(sch.statusValidator, field.NewPath("status"), obj.Object["status"])
		} else {
			errs = validateValues(sch.validator, nil, obj.Object)
		}
		errs = append(errs, validateRules(sch.structural, obj.Object, live.Object)...)
		if len(errs) > 0 {
			return invalid(sch, name, errs)
		}
		uid := string(live.GetUID())
		if live.GetDeletionTimestamp() != nil && len(obj.GetFinalizers()) == 0 {
			version, err := softDelete(ctx, tx, l, uid)
			if err != nil {
				return err
			}
			obj.SetResourceVersion(strconv.FormatInt(version, 10))
			out = obj
			return tx.Commit(ctx)
		}
		obj.SetResourceVersion(live.GetResourceVersion())
		newRows, _, err := l.Encode(obj, next)
		if err != nil {
			return err
		}
		version, changed, err := writeDiff(ctx, tx, l, liveRows, newRows, uid)
		if err != nil {
			return err
		}
		if changed {
			obj.SetResourceVersion(strconv.FormatInt(version, 10))
		}
		out = obj
		return tx.Commit(ctx)
	})
	if err != nil {
		var status apierrors.APIStatus
		if errors.As(err, &status) {
			return nil, err
		}
		return nil, fmt.Errorf("library: write %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	return out, nil
}

// writeDiff sends what changed from live to next: the parent's changed
// columns (or a touch when only children changed) and each changed child
// table's rows replaced. It answers the version the write took, and
// whether it wrote at all.
func writeDiff(ctx context.Context, tx pgx.Tx, l *Layout, live, next Rows, uid string) (int64, bool, error) {
	old, cur := live[l.Parent.Name][0], next[l.Parent.Name][0]
	var sets []string
	var args []any
	for _, c := range l.Parent.Columns {
		if c.Name == "uid" || c.Name == "version" || c.Name == "deleted_seq" {
			continue
		}
		if !sameValue(old[c.Name], cur[c.Name]) {
			args = append(args, cur[c.Name])
			sets = append(sets, fmt.Sprintf("%s = $%d", Quote(c.Name), len(args)))
		}
	}
	b := &pgx.Batch{}
	for _, t := range l.Tables()[1:] {
		if sameRows(live[t.Name], next[t.Name]) {
			continue
		}
		b.Queue(`DELETE FROM library.`+t.Name+` WHERE uid = $1`, uid)
		queueInserts(b, l, t, next[t.Name])
	}
	if len(sets) == 0 && b.Len() == 0 {
		return 0, false, nil
	}
	if len(sets) == 0 {
		sets = []string{`version = version`} // a touch: the version moves
	}
	args = append(args, uid)
	var version int64
	nativeStatements.Add(1)
	if err := tx.QueryRow(ctx, `UPDATE library.`+l.Parent.Name+` SET `+strings.Join(sets, ", ")+
		fmt.Sprintf(` WHERE uid = $%d RETURNING version`, len(args)), args...).Scan(&version); err != nil {
		return 0, false, err
	}
	if err := sendBatch(ctx, tx, b); err != nil {
		return 0, false, err
	}
	return version, true, nil
}

// softDelete deletes an object: its row stays, deleted_seq set, until the
// feed's trim passes it.
func softDelete(ctx context.Context, tx pgx.Tx, l *Layout, uid string) (int64, error) {
	var version int64
	nativeStatements.Add(1)
	err := tx.QueryRow(ctx, `UPDATE library.`+l.Parent.Name+` SET deleted_seq = 0 WHERE uid = $1 RETURNING version`, uid).Scan(&version)
	return version, err
}

func sameRows(a, b []Row) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		// Both rows' columns, so a column one of them lacks reads as a
		// change rather than as no column at all.
		for k, v := range b[i] {
			if !sameValue(a[i][k], v) {
				return false
			}
		}
		for k, v := range a[i] {
			if _, ok := b[i][k]; !ok && !sameValue(v, nil) {
				return false
			}
		}
	}
	return true
}

// ownershipTable is the library kinds' static ownership, built once.
var ownershipTable = ownership.Default()

func sameValue(a, b any) bool {
	if ta, ok := a.(time.Time); ok {
		tb, ok := b.(time.Time)
		return ok && ta.Equal(tb)
	}
	return reflect.DeepEqual(a, b)
}

// createNative makes a new object in its own transaction.
func (s *Store) createNative(ctx context.Context, sch *Schema, obj *unstructured.Unstructured, manager string) (*unstructured.Unstructured, error) {
	l, err := sch.Layout()
	if err != nil {
		return nil, err
	}
	var out *unstructured.Unstructured
	err = s.withConn(ctx, func(c *pgx.Conn) error {
		tx, err := c.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		out, err = s.createNativeTx(ctx, tx, sch, l, obj, manager, false)
		if err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
	if err != nil {
		var status apierrors.APIStatus
		if errors.As(err, &status) {
			return nil, err
		}
		return nil, fmt.Errorf("library: create %s %s/%s: %w", sch.GVK.Kind, obj.GetNamespace(), obj.GetName(), err)
	}
	return out, nil
}

// createNativeTx makes a new object in tx: any field, under the creator's
// share, which holds every shared field it set.
// An apply that creates owns what it sent and not the schema's defaults (a
// create, like an update, owns them too).
func (s *Store) createNativeTx(ctx context.Context, tx pgx.Tx, sch *Schema, l *Layout, in *unstructured.Unstructured, manager string, applied bool) (*unstructured.Unstructured, error) {
	obj := in.DeepCopy()
	obj.SetGroupVersionKind(sch.GVK)
	decode(sch, obj)
	unstructured.RemoveNestedField(obj.Object, "status")
	obj.SetGeneration(1)
	obj.SetUID(uuid.NewUUID())
	obj.SetCreationTimestamp(metav1.NewTime(s.now().UTC().Truncate(time.Second)))
	unstructured.RemoveNestedField(obj.Object, "metadata", "deletionTimestamp")
	unstructured.RemoveNestedField(obj.Object, "metadata", "deletionGracePeriodSeconds")
	unstructured.RemoveNestedField(obj.Object, "metadata", "resourceVersion")
	errs := validateValues(sch.validator, nil, obj.Object)
	errs = append(errs, validateRules(sch.structural, obj.Object, nil)...)
	if len(errs) > 0 {
		return nil, invalid(sch, obj.GetName(), errs)
	}
	held := obj.Object
	if applied {
		sent := in.DeepCopy()
		structuralpruning.Prune(sent.Object, sch.structural, true)
		held = sent.Object
	}
	_, h, _, err := ownership.Compose(ownershipTable, sch.GVK.Kind, nil, nil,
		ownership.Write{Op: ownership.OpCreate, Share: ownership.Share{Manager: manager}, Body: held})
	if err != nil {
		return nil, err
	}
	rows, _, err := l.Encode(obj, h)
	if err != nil {
		return nil, err
	}
	if err := insertRows(ctx, tx, l, rows); err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return nil, apierrors.NewAlreadyExists(sch.GroupResource(), obj.GetName())
		}
		return nil, err
	}
	var version int64
	if err := tx.QueryRow(ctx, `SELECT version FROM library.`+l.Parent.Name+` WHERE uid = $1`, string(obj.GetUID())).Scan(&version); err != nil {
		return nil, err
	}
	obj.SetResourceVersion(strconv.FormatInt(version, 10))
	return obj, nil
}

// deleteNative deletes an object: softly at once without finalizers, or
// marked deleting with them, as the JSON storage's Delete does.
func (s *Store) deleteNative(ctx context.Context, sch *Schema, namespace, name string, pre Preconditions) error {
	l, err := sch.Layout()
	if err != nil {
		return err
	}
	return s.withConn(ctx, func(c *pgx.Conn) error {
		tx, err := c.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		liveRows, err := readNativeTx(ctx, tx, l, namespace, name)
		if err != nil {
			return err
		}
		if liveRows == nil {
			return notFound(sch, name)
		}
		live, h, err := l.Decode(liveRows)
		if err != nil {
			return err
		}
		if pre.UID != "" && pre.UID != live.GetUID() {
			return apierrors.NewConflict(sch.GroupResource(), name,
				fmt.Errorf("precondition failed: UID in precondition: %v, UID in object meta: %v", pre.UID, live.GetUID()))
		}
		if pre.ResourceVersion != "" && pre.ResourceVersion != live.GetResourceVersion() {
			return apierrors.NewConflict(sch.GroupResource(), name,
				fmt.Errorf("precondition failed: ResourceVersion in precondition: %v, ResourceVersion in object meta: %v", pre.ResourceVersion, live.GetResourceVersion()))
		}
		uid := string(live.GetUID())
		if len(live.GetFinalizers()) == 0 {
			if _, err := softDelete(ctx, tx, l, uid); err != nil {
				return err
			}
			return tx.Commit(ctx)
		}
		if live.GetDeletionTimestamp() != nil {
			return nil
		}
		now := metav1.NewTime(s.now().UTC().Truncate(time.Second))
		live.SetDeletionTimestamp(&now)
		zero := int64(0)
		live.SetDeletionGracePeriodSeconds(&zero)
		if g := live.GetGeneration(); g > 0 {
			live.SetGeneration(g + 1)
		}
		next, _, err := l.Encode(live, h)
		if err != nil {
			return err
		}
		if _, _, err := writeDiff(ctx, tx, l, liveRows, next, uid); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
}

// emptiedRoot nulls the root an apply's release left holding nothing. It is
// kept for equivalence with the JSON storage (server-side apply) through the
// cutover; after the JSON storage is gone (N14) it is dropped or kept on
// purpose, not by inertia.
// Server-side apply prunes the applier's last set with the root, a named
// field, in it, and keeps the root only while some field set holds a field
// under it; one it does not keep comes out null, which the schema refuses.
// So a release that leaves nothing held under status (or spec) is refused,
// as the apiserver refuses it.
func emptiedRoot(sch *Schema, live, obj map[string]any, status bool) {
	root := "spec"
	if status {
		root = "status"
	}
	var rs *structuralschema.Structural
	if p, ok := sch.structural.Properties[root]; ok {
		rs = &p
	}
	before, _ := live[root].(map[string]any)
	after, has := obj[root].(map[string]any)
	if !has && obj[root] != nil {
		return
	}
	if heldUnder(before, rs) && !heldUnder(after, rs) {
		obj[root] = nil
	}
}

// keepUnowned puts back the empty granular lists (map or set) an apply's
// release took: such a list is in no field set, so server-side apply's
// prune leaves it where it is, unless its parent goes whole (a container
// no field holds up any more). A list the apply itself sent is the
// apply's to change. Kept for equivalence, as emptiedRoot is.
func keepUnowned(sch *Schema, live, obj, body map[string]any, status bool) {
	root := "spec"
	if status {
		root = "status"
	}
	p, ok := sch.structural.Properties[root]
	if !ok {
		return
	}
	was, _ := live[root].(map[string]any)
	now, _ := obj[root].(map[string]any)
	sent, _ := body[root].(map[string]any)
	keepUnownedIn(&p, was, now, sent)
}

func keepUnownedIn(s *structuralschema.Structural, was, now, sent map[string]any) {
	if s == nil || was == nil || now == nil {
		return
	}
	for k, v := range was {
		p, ok := s.Properties[k]
		if !ok {
			continue
		}
		_, inSent := sent[k]
		switch x := v.(type) {
		case []any:
			if _, has := now[k]; !has && !inSent && len(x) == 0 && p.XListType != nil && *p.XListType != "atomic" {
				now[k] = []any{}
			}
		case map[string]any:
			child, _ := now[k].(map[string]any)
			sentChild, _ := sent[k].(map[string]any)
			keepUnownedIn(&p, x, child, sentChild)
		}
	}
}

// heldUnder reports whether the object m holds a field some field set
// counts: a value, an atomic list (empty too), an item of a granular list
// (map or set), or an object, empty or not, that holds one. A granular list
// with no items is in no field set, so it holds nothing up.
func heldUnder(m map[string]any, s *structuralschema.Structural) bool {
	for k, v := range m {
		var cs *structuralschema.Structural
		if s != nil {
			if p, ok := s.Properties[k]; ok {
				cs = &p
			} else if s.AdditionalProperties != nil {
				cs = s.AdditionalProperties.Structural
			}
		}
		if held(v, cs) {
			return true
		}
	}
	return false
}

func held(v any, s *structuralschema.Structural) bool {
	switch x := v.(type) {
	case nil:
		return false
	case map[string]any:
		return len(x) == 0 || heldUnder(x, s)
	case []any:
		if len(x) > 0 {
			return true
		}
		return s == nil || s.Extensions.XListType == nil || *s.Extensions.XListType == "atomic"
	default:
		return true
	}
}
