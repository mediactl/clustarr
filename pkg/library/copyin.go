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
	"encoding/json"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

// CopyIn writes an object read from an apiserver as the row the store would
// hold for it: its body without its status, its resourceVersion and its
// ownership records, and those two in their own columns. Nothing is
// defaulted, validated or recomputed: its uid, creation time, generation,
// finalizers and owners stay, and its ownership records are the
// apiserver's, so the next apply to it merges with what was recorded there.
// The trigger gives it a version. A row already there is left alone, and
// the answer is whether one was written.
//
// It is the cutover's (hack/librarycopy, docs/runbooks/
// library-store-cutover.md) and goes when that tool does: nothing else may
// write a row this way.
func (s *Store) CopyIn(ctx context.Context, sch *Schema, u *unstructured.Unstructured) (bool, error) {
	content := u.DeepCopy().Object
	managed, _, _ := unstructured.NestedSlice(content, "metadata", "managedFields")
	unstructured.RemoveNestedField(content, "metadata", "managedFields")
	unstructured.RemoveNestedField(content, "metadata", "resourceVersion")
	status, hasStatus := content["status"]
	delete(content, "status")
	body, err := json.Marshal(content)
	if err != nil {
		return false, err
	}
	var statusArg any
	if hasStatus && status != nil {
		raw, err := json.Marshal(status)
		if err != nil {
			return false, err
		}
		statusArg = string(raw)
	}
	if managed == nil {
		managed = []any{}
	}
	owned, err := json.Marshal(managed)
	if err != nil {
		return false, err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO library.`+sch.Table+` (namespace, name, body, status, managed)
		 VALUES ($1, $2, $3::jsonb, $4::jsonb, $5::jsonb) ON CONFLICT (namespace, name) DO NOTHING`,
		u.GetNamespace(), u.GetName(), string(body), statusArg, string(owned))
	if err != nil {
		return false, fmt.Errorf("library: copy %s %s/%s in: %w", sch.GVK.Kind, u.GetNamespace(), u.GetName(), err)
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Check reports what the store would refuse a write of obj for: the values
// its schema does not take, in the whole object and in its status alone (a
// status write is held to the status), and the kind's rules that hold of an
// object by itself. It is how the cutover learns, before the manager does,
// of a copied object the apiserver served and the store would not let
// change.
func (sch *Schema) Check(obj map[string]any) field.ErrorList {
	errs := validateValues(sch.validator, nil, obj)
	errs = append(errs, validateValues(sch.statusValidator, field.NewPath("status"), obj["status"])...)
	return append(errs, validateRules(sch.structural, obj, nil)...)
}

// DropEventsAfter removes a kind's outbox rows above seq (EventHead, read
// before the copy) and says how many.
// A copied row's INSERT counts as a move of every evented column from NULL
// and writes an event for it; the copy is no such move, and the relay
// would publish them as if it were.
func (s *Store) DropEventsAfter(ctx context.Context, seq int64, kind string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM library.event WHERE seq > $1 AND kind = $2`, seq, kind)
	if err != nil {
		return 0, fmt.Errorf("library: drop the copy's events: %w", err)
	}
	return res.RowsAffected()
}

// RowCount is how many rows the kind's table holds in the namespace (every
// namespace when it is empty).
func (s *Store) RowCount(ctx context.Context, sch *Schema, namespace string) (int64, error) {
	var n int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM library.`+sch.Table+` WHERE $1 = '' OR namespace = $1`, namespace).Scan(&n); err != nil {
		return 0, fmt.Errorf("library: count the %s rows: %w", sch.GVK.Kind, err)
	}
	return n, nil
}

// ReplaceRows deletes the rows of the kind's table in the namespace (every
// row when it is empty), and the kind's copy markers that covered them
// (the namespace's, and the every-namespace one), in one
// transaction: the first step of a copy made again over a copy that failed
// or that was gone back from (hack/librarycopy --replace). A copy of one
// namespace must not take another's rows with it. Each deleted row is
// written to the change feed as any delete is (the indexes follow the feed,
// so a stale index entry would otherwise outlive its row). It answers how
// many rows went.
func (s *Store) ReplaceRows(ctx context.Context, sch *Schema, namespace string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("library: replace the %s rows: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM library.`+sch.Table+` WHERE $1 = '' OR namespace = $1`, namespace)
	if err != nil {
		return 0, fmt.Errorf("library: replace the %s rows: %w", sch.GVK.Kind, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM library.copied WHERE kind = $1 AND ($2 = '' OR namespace IN ($2, ''))`, sch.GVK.Kind, namespace); err != nil {
		return 0, fmt.Errorf("library: replace the %s rows: %w", sch.GVK.Kind, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// CopyMark is one copy marker: the kind and the namespace its copy covered
// (” is every namespace).
type CopyMark struct{ Kind, Namespace string }

// ForgetCopied deletes the copy markers of the kinds in the namespace (” is
// every namespace's): the cutover's way back (hack/librarycopy --forget-copy,
// and --reparent --write). A marker says the rows are the apiserver's objects
// under their uids; once the custom resources are the truth again, or were
// restored under new uids, it is a lie that would let the manager start over
// stale rows. A namespace's forget also takes the kind's marker for every
// namespace, which covered it.
func (s *Store) ForgetCopied(ctx context.Context, namespace string, kinds ...string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM library.copied WHERE kind = ANY($1::text[]) AND ($2 = '' OR namespace IN ($2, ''))`, kinds, namespace); err != nil {
		return fmt.Errorf("library: forget the copy markers: %w", err)
	}
	return nil
}

// MarkCopied records that the cutover's copy of the kind in the namespace
// (” is every namespace) finished, leaving rows rows.
func (s *Store) MarkCopied(ctx context.Context, kind, namespace string, rows int64) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO library.copied (kind, namespace, rows) VALUES ($1, $2, $3)
		ON CONFLICT (kind, namespace) DO UPDATE SET rows = EXCLUDED.rows, at = now()`, kind, namespace, rows)
	if err != nil {
		return fmt.Errorf("library: mark %s copied: %w", kind, err)
	}
	return nil
}

// Copied answers the copy markers, with when.
func (s *Store) Copied(ctx context.Context) (map[CopyMark]time.Time, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind, namespace, at FROM library.copied`)
	if err != nil {
		return nil, fmt.Errorf("library: read the copy markers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[CopyMark]time.Time{}
	for rows.Next() {
		var (
			m  CopyMark
			at time.Time
		)
		if err := rows.Scan(&m.Kind, &m.Namespace, &at); err != nil {
			return nil, fmt.Errorf("library: read the copy markers: %w", err)
		}
		out[m] = at
	}
	return out, rows.Err()
}

// CopiedIn is whether the copy markers cover the kind in the namespace: a
// marker of that namespace, or of every namespace.
func CopiedIn(copied map[CopyMark]time.Time, kind, namespace string) bool {
	_, ok := copied[CopyMark{kind, namespace}]
	_, all := copied[CopyMark{Kind: kind}]
	return ok || all
}

// OwnerRef names an owner as an owner reference does, with its namespace
// (an owned object lives in it).
type OwnerRef struct {
	Namespace, Kind, Name, UID string
}

// Reparent moves the objects of the kind that name owner from owner.UID to
// newUID: in each object's ownerReferences, and in its ownership records
// (an apply that leaves the old uid there would release the reference). With
// write false it only counts them. It is the way back after the five CRDs
// were deleted and restored under new uids (hack/librarycopy --reparent):
// the old release's collector deletes every object whose owner it finds
// under another uid. An UPDATE through the store's trigger, so each
// object gets a version and a feed entry.
func (s *Store) Reparent(ctx context.Context, sch *Schema, owner OwnerRef, newUID string, write bool) (int64, error) {
	match, err := json.Marshal([]map[string]string{{"uid": owner.UID, "kind": owner.Kind, "name": owner.Name}})
	if err != nil {
		return 0, err
	}
	if !write {
		var n int64
		err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM library.`+sch.Table+` WHERE `+OwnersExpr+` @> $1::jsonb AND namespace = $2`,
			string(match), owner.Namespace).Scan(&n)
		return n, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE library.`+sch.Table+` SET
		body = jsonb_set(body, '{metadata,ownerReferences}', (
			SELECT jsonb_agg(CASE WHEN o->>'uid' = $1::text AND o->>'kind' = $3::text AND o->>'name' = $4::text
				THEN jsonb_set(o, '{uid}', to_jsonb($2::text)) ELSE o END ORDER BY ord)
			FROM jsonb_array_elements(body->'metadata'->'ownerReferences') WITH ORDINALITY AS e(o, ord))),
		managed = replace(managed::text, $1::text, $2::text)::jsonb
		WHERE `+OwnersExpr+` @> $5::jsonb AND namespace = $6`,
		owner.UID, newUID, owner.Kind, owner.Name, string(match), owner.Namespace)
	if err != nil {
		return 0, fmt.Errorf("library: reparent the %s objects of %s %s/%s: %w", sch.GVK.Kind, owner.Kind, owner.Namespace, owner.Name, err)
	}
	return res.RowsAffected()
}
