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
	"hash/fnv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	op "k8s.io/apimachinery/pkg/selection"
)

// The native reads (the native-columns design, §2.3). A Get is one round
// trip: a batch of BEGIN REPEATABLE READ READ ONLY, the parent row and
// every child table's rows of that object, and COMMIT, so a parent and its
// children are read at one version. A full List declares a cursor per
// table in one repeatable-read transaction, each ordered by uid and its
// keys, and merges them page by page: what it holds at once is bounded by
// the tables and the page, however large the kind.

// nativePage is how many rows a List fetches from a cursor at a time.
const nativePage = 500

// nativePeak is the most rows any List's cursor has held at once.
var nativePeak atomic.Int64

// withConn runs fn on one of the pool's connections as pgx's own.
func (s *Store) withConn(ctx context.Context, fn func(*pgx.Conn) error) error {
	c, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("library: %w", err)
	}
	defer func() { _ = c.Close() }()
	return c.Raw(func(driverConn any) error {
		return fn(driverConn.(*stdlib.Conn).Conn())
	})
}

// columnsSQL is t's columns as a SELECT lists them.
func columnsSQL(t *Table, alias string) string {
	cols := make([]string, len(t.Columns))
	for i, c := range t.Columns {
		ref := Quote(c.Name)
		if alias != "" {
			ref = alias + "." + ref
		}
		if c.Type == TypeUUID && !c.Array {
			ref += "::text"
		}
		cols[i] = ref
	}
	return strings.Join(cols, ", ")
}

// readRow scans one row of t from rows.
func readRow(t *Table, rows pgx.Rows) (Row, error) {
	vals, err := rows.Values()
	if err != nil {
		return nil, err
	}
	row := Row{}
	for i, c := range t.Columns {
		row[c.Name] = fromDB(c, vals[i])
	}
	return row, fillDefaults(t, row)
}

// fillDefaults gives a NULL defaulted column its schema default where the
// objects on its path within the row's item are there: a row written
// before the column was added, which the apiserver would default as it
// read it. Every write defaults before it encodes, so no other row holds
// such a NULL; filling the row, not only the object, keeps a write's diff
// from seeing the default as a change, and no version moves for it.
func fillDefaults(t *Table, row Row) error {
	for _, c := range t.Columns {
		if c.Role != RoleLeaf || c.DefaultValue == nil || row[c.Name] != nil {
			continue
		}
		there := true
		parts := strings.Split(c.Path, ".")
		for i := 1; i < len(parts) && there; i++ {
			prefix := strings.Join(parts[:i], ".")
			for _, p := range t.Columns {
				if p.Role == RolePresence && p.Path == prefix && row[p.Name] != true {
					there = false
				}
			}
		}
		if !there {
			continue
		}
		v, err := (&encoder{}).value(c, runtime.DeepCopyJSONValue(c.DefaultValue))
		if err != nil {
			return fmt.Errorf("the default of %s: %w", c.Path, err)
		}
		row[c.Name] = v
	}
	return nil
}

// fromDB is a value as the driver returned it, as the codec holds it.
func fromDB(c Column, v any) any {
	if v == nil {
		return nil
	}
	if c.Array {
		list, ok := v.([]any)
		if !ok {
			return v
		}
		switch c.Type {
		case TypeInteger, TypeBigint:
			out := make([]int64, len(list))
			for i, x := range list {
				out[i] = toInt(x)
			}
			return out
		case TypeBoolean:
			out := make([]bool, len(list))
			for i, x := range list {
				out[i], _ = x.(bool)
			}
			return out
		case TypeTimestamptz:
			out := make([]time.Time, len(list))
			for i, x := range list {
				ts, _ := x.(time.Time)
				out[i] = ts.UTC()
			}
			return out
		}
		out := make([]string, len(list))
		for i, x := range list {
			out[i] = fmt.Sprint(x)
		}
		return out
	}
	switch t := v.(type) {
	case int32:
		return int64(t)
	case int16:
		return int64(t)
	case time.Time:
		return t.UTC()
	}
	return v
}

// getNative reads one live object, in one round trip.
func (s *Store) getNative(ctx context.Context, sch *Schema, namespace, name string) (*unstructured.Unstructured, error) {
	u, _, err := s.getNativeHeld(ctx, sch, namespace, name)
	return u, err
}

// getNativeHeld is getNative with the object's holders.
func (s *Store) getNativeHeld(ctx context.Context, sch *Schema, namespace, name string) (*unstructured.Unstructured, ownership.Holders, error) {
	l, err := sch.Layout()
	if err != nil {
		return nil, nil, err
	}
	tables := l.Tables()
	live := `SELECT uid FROM library.` + l.Parent.Name + ` WHERE namespace = $1 AND name = $2 AND deleted_seq IS NULL`
	b := &pgx.Batch{}
	b.Queue(`BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY`)
	for _, t := range tables {
		if t == l.Parent {
			b.Queue(`SELECT `+columnsSQL(t, "")+` FROM library.`+t.Name+` WHERE namespace = $1 AND name = $2 AND deleted_seq IS NULL`, namespace, name)
			continue
		}
		b.Queue(`SELECT `+columnsSQL(t, "")+` FROM library.`+t.Name+` WHERE uid = (`+live+`) ORDER BY `+quoteAll(t.Keys), namespace, name)
	}
	b.Queue(`COMMIT`)
	got := Rows{}
	err = s.withConn(ctx, func(c *pgx.Conn) error {
		br := c.SendBatch(ctx, b)
		defer func() { _ = br.Close() }()
		if _, err := br.Exec(); err != nil {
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
				got[t.Name] = append(got[t.Name], r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
		}
		_, err := br.Exec()
		return err
	})
	if err != nil {
		return nil, nil, fmt.Errorf("library: get %s %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	if len(got[l.Parent.Name]) == 0 {
		return nil, nil, notFound(sch, name)
	}
	return l.Decode(got)
}

// nativeWhere is the parent's conditions for a list: the namespace, the
// live rows, and the selection, every requirement of which the database
// applies (there is no filter after a read).
func nativeWhere(l *Layout, namespace string, sel selection, a *sqlArgs) (string, error) {
	conds := []string{`p.deleted_seq IS NULL`}
	if namespace != "" {
		conds = append(conds, `p.namespace = `+a.add(namespace))
	}
	if sel.fields != nil {
		for _, r := range sel.fields.Requirements() {
			var col string
			switch r.Field {
			case "metadata.name":
				col = `p.name`
			case "metadata.namespace":
				col = `p.namespace`
			default:
				c := l.leafColumn(r.Field)
				if c == "" {
					return "", apierrors.NewBadRequest(fmt.Sprintf("field label not supported: %s", r.Field))
				}
				col = `COALESCE(p.` + Quote(c) + `::text, '')`
			}
			switch r.Operator {
			case op.Equals, op.DoubleEquals:
				conds = append(conds, col+` = `+a.add(r.Value))
			case op.NotEquals:
				conds = append(conds, col+` <> `+a.add(r.Value))
			default:
				return "", apierrors.NewBadRequest(fmt.Sprintf("field selector operator %s not supported", r.Operator))
			}
		}
	}
	if sel.labels != nil {
		reqs, _ := sel.labels.Requirements()
		labels := `library.` + l.Parent.Name + `__labels`
		for _, r := range reqs {
			key := a.add(r.Key())
			values := r.Values().List()
			marks := make([]string, len(values))
			for i, v := range values {
				marks[i] = a.add(v)
			}
			has := `EXISTS (SELECT 1 FROM ` + labels + ` l WHERE l.uid = p.uid AND l.key = ` + key
			switch r.Operator() {
			case op.Equals, op.DoubleEquals, op.In:
				conds = append(conds, has+` AND l.value IN (`+strings.Join(marks, ", ")+`))`)
			case op.NotEquals, op.NotIn:
				conds = append(conds, `NOT `+has+` AND l.value IN (`+strings.Join(marks, ", ")+`))`)
			case op.Exists:
				conds = append(conds, has+`)`)
			case op.DoesNotExist:
				conds = append(conds, `NOT `+has+`)`)
			default:
				return "", apierrors.NewBadRequest(fmt.Sprintf("label selector operator %s not supported", r.Operator()))
			}
		}
	}
	return strings.Join(conds, ` AND `), nil
}

// leafColumn is the parent's column of a scalar leaf's path, "" for none.
func (l *Layout) leafColumn(path string) string {
	for _, c := range l.Parent.Columns {
		if c.Path == path && c.Role == RoleLeaf && !c.Array {
			return c.Name
		}
	}
	return ""
}

// listNative visits every live object of a kind the selection picks, in
// uid order, from one snapshot, and answers the kind's sequence at it.
func (s *Store) listNative(ctx context.Context, sch *Schema, namespace string, sel selection, visit func(*unstructured.Unstructured) error) (int64, error) {
	l, err := sch.Layout()
	if err != nil {
		return 0, err
	}
	var a sqlArgs
	where, err := nativeWhere(l, namespace, sel, &a)
	if err != nil {
		return 0, err
	}
	var version int64
	read := 0
	defer func() { metrics.LibraryListRows.WithLabelValues(sch.GVK.Kind).Add(float64(read)) }()
	err = s.withConn(ctx, func(c *pgx.Conn) error {
		tx, err := c.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := tx.QueryRow(ctx, `SELECT seq FROM library.head WHERE kind = $1`, sch.GVK.Kind).Scan(&version); err != nil {
			return err
		}
		tables := l.Tables()
		curs := make([]*cursor, len(tables))
		for i, t := range tables {
			// Named by the DECLARE's text: a pooled connection caches a
			// statement's result shape by its text, so "FETCH ... FROM c0"
			// of one kind's list was read with another kind's columns; a
			// name that changes with the query changes with its shape.
			q := `SELECT ` + columnsSQL(t, "p") + ` FROM library.` + t.Name + ` p WHERE ` + where + ` ORDER BY p.uid`
			if t != l.Parent {
				q = `SELECT ` + columnsSQL(t, "c") + ` FROM library.` + t.Name + ` c WHERE c.uid IN (SELECT p.uid FROM library.` +
					l.Parent.Name + ` p WHERE ` + where + `) ORDER BY ` + qualified("c", t.Keys)
			}
			name := cursorName(q)
			if _, err := tx.Exec(ctx, `DECLARE `+name+` NO SCROLL CURSOR FOR `+q, a.args...); err != nil {
				return fmt.Errorf("declare %s: %w", t.Name, err)
			}
			curs[i] = &cursor{tx: tx, name: name, table: t}
		}
		for {
			p, err := curs[0].next(ctx)
			if err != nil {
				return err
			}
			if p == nil {
				return nil
			}
			uid := p["uid"]
			obj := Rows{l.Parent.Name: {p}}
			for _, cur := range curs[1:] {
				rs, err := cur.take(ctx, uid)
				if err != nil {
					return err
				}
				if len(rs) > 0 {
					obj[cur.table.Name] = rs
				}
			}
			u, _, err := l.Decode(obj)
			if err != nil {
				return err
			}
			read++
			if err := visit(u); err != nil {
				return err
			}
		}
	})
	if err != nil {
		return 0, fmt.Errorf("library: list %s: %w", sch.GVK.Kind, err)
	}
	return version, nil
}

// cursorName is a list's cursor over the query: one name per query text,
// so each FETCH's text (and its cached result shape) is that query's.
func cursorName(query string) string {
	h := fnv.New64a()
	_, _ = h.Write([]byte(query))
	return fmt.Sprintf("c_%016x", h.Sum64())
}

func qualified(alias string, names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = alias + "." + Quote(n)
	}
	return strings.Join(q, ", ")
}

// cursor reads one table's rows a page at a time, in uid order.
type cursor struct {
	tx    pgx.Tx
	name  string
	table *Table
	page  []Row
	done  bool
	// peak is the most rows the cursor held at once (the List's bound).
	peak int
}

// next is the cursor's next row, nil at the end.
func (c *cursor) next(ctx context.Context) (Row, error) {
	if len(c.page) == 0 {
		if err := c.fetch(ctx); err != nil {
			return nil, err
		}
	}
	if len(c.page) == 0 {
		return nil, nil
	}
	r := c.page[0]
	c.page = c.page[1:]
	return r, nil
}

// take is every row of the object uid, which comes next in uid order.
func (c *cursor) take(ctx context.Context, uid any) ([]Row, error) {
	var out []Row
	for {
		if len(c.page) == 0 {
			if err := c.fetch(ctx); err != nil {
				return nil, err
			}
			if len(c.page) == 0 {
				return out, nil
			}
		}
		if c.page[0]["uid"] != uid {
			return out, nil
		}
		out = append(out, c.page[0])
		c.page = c.page[1:]
	}
}

func (c *cursor) fetch(ctx context.Context) error {
	if c.done {
		return nil
	}
	rows, err := c.tx.Query(ctx, fmt.Sprintf(`FETCH %d FROM %s`, nativePage, c.name))
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := readRow(c.table, rows)
		if err != nil {
			return err
		}
		c.page = append(c.page, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(c.page) < nativePage {
		c.done = true
	}
	if len(c.page) > c.peak {
		c.peak = len(c.page)
		for {
			cur := nativePeak.Load()
			if int64(c.peak) <= cur || nativePeak.CompareAndSwap(cur, int64(c.peak)) {
				break
			}
		}
	}
	return nil
}
