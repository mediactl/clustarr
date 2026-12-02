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
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// rawOf is a natively read object as a Raw: its JSON and its version. The
// native storage keeps no ownership records, so Managed is empty.
func rawOf(u *unstructured.Unstructured) (Raw, error) {
	version, err := strconv.ParseInt(u.GetResourceVersion(), 10, 64)
	if err != nil {
		return Raw{}, fmt.Errorf("library: %s %s/%s has no version: %w", u.GetKind(), u.GetNamespace(), u.GetName(), err)
	}
	body, err := json.Marshal(u.Object)
	if err != nil {
		return Raw{}, err
	}
	return Raw{Namespace: u.GetNamespace(), Name: u.GetName(), Version: version, Body: body}, nil
}

// windowEntry is an object's last change in a read of the feed, with its
// parent row's version and delete as they stand.
type windowEntry struct {
	seq     int64
	uid     string
	op      string
	version *int64
	deleted *int64
}

// changesNative is Changes under the native storage: in one repeatable-read
// snapshot, the head, each object's last change in the window -- by uid, so
// a delete and the object made again under its name are two objects -- and
// every row of those objects, the soft-deleted ones too. A change whose row
// stands as it left it is answered (A or M from the live row, D from the
// deleted one); one changed again beyond the window is left for the read
// that reaches it.
func (s *Store) changesNative(ctx context.Context, sch *Schema, cursor int64) (changes []Change, next int64, err error) {
	l, err := sch.Layout()
	if err != nil {
		return nil, 0, err
	}
	kind := sch.GVK.Kind
	tables := l.Tables()
	window := `SELECT uid FROM library.change WHERE kind = $1 AND seq > $2 AND seq <= $2 + $3`
	b := &pgx.Batch{}
	b.Queue(`BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY`)
	b.Queue(`SELECT seq, floor FROM library.head WHERE kind = $1`, kind)
	b.Queue(`
SELECT w.seq, w.uid::text, w.op::text, p.version, p.deleted_seq
FROM (
	SELECT DISTINCT ON (uid) seq, uid, op FROM library.change
	WHERE kind = $1 AND seq > $2 AND seq <= $2 + $3
	ORDER BY uid, seq DESC
) w LEFT JOIN library.`+l.Parent.Name+` p ON p.uid = w.uid
ORDER BY w.seq`, kind, cursor, int64(feedWindow))
	for _, t := range tables {
		b.Queue(`SELECT `+columnsSQL(t, "")+` FROM library.`+t.Name+` WHERE uid IN (`+window+`) ORDER BY `+quoteAll(t.Keys), kind, cursor, int64(feedWindow))
	}
	b.Queue(`COMMIT`)
	var (
		head, floor int64
		entries     []windowEntry
		byUID       = map[string]Rows{}
	)
	err = s.withConn(ctx, func(c *pgx.Conn) error {
		br := c.SendBatch(ctx, b)
		defer func() { _ = br.Close() }()
		if _, err := br.Exec(); err != nil {
			return err
		}
		if err := br.QueryRow().Scan(&head, &floor); err != nil {
			return err
		}
		rows, err := br.Query()
		if err != nil {
			return err
		}
		for rows.Next() {
			var e windowEntry
			if err := rows.Scan(&e.seq, &e.uid, &e.op, &e.version, &e.deleted); err != nil {
				rows.Close()
				return err
			}
			entries = append(entries, e)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, t := range tables {
			rows, err := br.Query()
			if err != nil {
				return err
			}
			for rows.Next() {
				r, err := readRow(t, rows)
				if err != nil {
					rows.Close()
					return err
				}
				uid := fmt.Sprint(r["uid"])
				if byUID[uid] == nil {
					byUID[uid] = Rows{}
				}
				byUID[uid][t.Name] = append(byUID[uid][t.Name], r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		_, err = br.Exec()
		return err
	})
	if err != nil {
		return nil, 0, fmt.Errorf("library: read the %s feed: %w", kind, err)
	}
	if cursor < floor {
		s.noteExpiry(kind, ListExpired)
		return nil, 0, apierrors.NewResourceExpired(fmt.Sprintf("library: the %s feed is trimmed up to %d; %d is too old", kind, floor, cursor))
	}
	next = min(head, cursor+feedWindow)
	if next < cursor {
		s.noteExpiry(kind, ListBackwards)
		return nil, 0, apierrors.NewResourceExpired(fmt.Sprintf("library: the %s feed is at %d, behind the reader's %d", kind, head, cursor))
	}
	for _, e := range entries {
		var op byte
		switch {
		case e.version == nil:
			continue // purged
		case e.deleted == nil && *e.version == e.seq:
			op = 'M'
			if e.op == "A" {
				op = 'A'
			}
		case e.op == "D" && e.deleted != nil && *e.deleted == e.seq:
			op = 'D'
		default:
			continue // changed beyond the window
		}
		u, _, err := l.Decode(byUID[e.uid])
		if err != nil {
			return nil, 0, fmt.Errorf("library: read the %s feed: %w", kind, err)
		}
		raw, err := rawOf(u)
		if err != nil {
			return nil, 0, err
		}
		changes = append(changes, Change{Raw: raw, Op: op})
	}
	return changes, next, nil
}

// purgeNative deletes, in the trim's transaction, every kind's soft-deleted
// rows at or below its floor: no reader can be told of their deletes any
// more (one behind the floor lists again), so their rows go, the children
// with them. The trigger writes no change for a purge.
func (s *Store) purgeNative(ctx context.Context, tx *sql.Tx) error {
	for _, sch := range s.schemas.Sorted() {
		l, err := sch.Layout()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM library.`+l.Parent.Name+`
WHERE deleted_seq IS NOT NULL AND deleted_seq <= (SELECT floor FROM library.head WHERE kind = $1)`, sch.GVK.Kind); err != nil {
			return fmt.Errorf("purge the deleted %s rows: %w", sch.GVK.Kind, err)
		}
	}
	return nil
}

// getRawNative is GetRaw under the native storage.
func (s *Store) getRawNative(ctx context.Context, sch *Schema, namespace, name string) (Raw, error) {
	u, err := s.getNative(ctx, sch, namespace, name)
	if err != nil {
		return Raw{}, err
	}
	return rawOf(u)
}

// scanNative is scan under the native storage: the database applies the
// whole selection, and each object reaches visit as a Raw.
func (s *Store) scanNative(ctx context.Context, sch *Schema, namespace string, sel selection, visit func(Raw) error) (int64, error) {
	return s.listNative(ctx, sch, namespace, sel, func(u *unstructured.Unstructured) error {
		raw, err := rawOf(u)
		if err != nil {
			return err
		}
		return visit(raw)
	})
}

// Storage is how the store keeps the library kinds.
func (s *Store) Storage() Storage { return s.storage }

// OwnersOfSQL reads the distinct owners a kind's objects name, objects
// already going left out: namespace, apiVersion, kind, name and uid.
func OwnersOfSQL(sch *Schema, storage Storage) (string, error) {
	if storage != StorageNative {
		return `
SELECT DISTINCT t.namespace, o->>'apiVersion', o->>'kind', o->>'name', o->>'uid'
FROM library.` + sch.Table + ` t, jsonb_array_elements(t.body->'metadata'->'ownerReferences') o
WHERE jsonb_typeof(t.body->'metadata'->'ownerReferences') = 'array'
  AND t.body->'metadata'->>'deletionTimestamp' IS NULL`, nil
	}
	l, err := sch.Layout()
	if err != nil {
		return "", err
	}
	p := `library.` + l.Parent.Name
	return `
SELECT DISTINCT t.namespace, o.api_version, o.kind, o.name, o.owner_uid::text
FROM ` + p + ` t JOIN ` + p + `__owner_references o ON o.uid = t.uid
WHERE t.deleted_seq IS NULL AND t.deletion_timestamp IS NULL`, nil
}

// OwnedByLookup is the lookup of one owner's objects in a kind that
// OwnedBySQL holds to the letter: the table it reads (aliased w) and its
// condition on $1, a JSON array holding one object with the owner's uid.
// The condition alone is what the kind's owners index answers -- the JSON
// storage's GIN index over OwnersExpr, the native storage's index over its
// owner references' owner_uid -- so a deleted owner costs a lookup and not
// a read of every row of every kind it may own.
func OwnedByLookup(sch *Schema, storage Storage) (table, cond string, err error) {
	if storage != StorageNative {
		return `library.` + sch.Table + ` w`, `w.` + OwnersExpr + ` @> $1::jsonb`, nil
	}
	l, err := sch.Layout()
	if err != nil {
		return "", "", err
	}
	return `library.` + l.Parent.Name + `__owner_references w`, `w.owner_uid = ($1::jsonb->0->>'uid')::uuid`, nil
}

// OwnedBySQL reads a kind's objects that name one owner ($1, as
// OwnedByLookup takes it) in a namespace ($2), a row per owner each has:
// namespace, name, uid, version, and the owner's apiVersion, kind, name and
// uid, ordered by namespace and name.
func OwnedBySQL(sch *Schema, storage Storage) (string, error) {
	table, cond, err := OwnedByLookup(sch, storage)
	if err != nil {
		return "", err
	}
	if storage != StorageNative {
		return `
SELECT w.namespace, w.name, w.body->'metadata'->>'uid', w.version,
       o->>'apiVersion', o->>'kind', o->>'name', o->>'uid'
FROM ` + table + `, jsonb_array_elements(w.` + OwnersExpr + `) o
WHERE ` + cond + `
  AND jsonb_typeof(w.` + OwnersExpr + `) = 'array'
  AND w.namespace = $2
  AND w.body->'metadata'->>'deletionTimestamp' IS NULL
ORDER BY w.namespace, w.name`, nil
	}
	l, err := sch.Layout()
	if err != nil {
		return "", err
	}
	p := `library.` + l.Parent.Name
	return `
SELECT t.namespace, t.name, t.uid::text, t.version,
       o.api_version, o.kind, o.name, o.owner_uid::text
FROM ` + p + ` t JOIN ` + p + `__owner_references o ON o.uid = t.uid
WHERE t.uid IN (SELECT w.uid FROM ` + table + ` WHERE ` + cond + `)
  AND t.namespace = $2
  AND t.deleted_seq IS NULL AND t.deletion_timestamp IS NULL
ORDER BY t.namespace, t.name, o.ord`, nil
}
