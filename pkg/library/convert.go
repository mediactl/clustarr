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
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utiljson "k8s.io/apimachinery/pkg/util/json"

	"github.com/mediactl/clustarr/pkg/library/ownership"
)

// The cutover of a library from the JSON storage to the native one, in
// place (the native-columns design, sections 5.3 to 5.6b), and back. Both
// run with the fence up: nothing else connected to the database.

// ConvertOptions are a conversion's: the kinds (nil, every library kind)
// and the roles the native migration grants.
type ConvertOptions struct {
	Schemas                        Schemas
	UIRole, ReadRole, ContractRole string
	// mutate, for a test, changes an object as it is converted: the
	// checks must name it.
	mutate func(*unstructured.Unstructured)
}

// ConvertReport is what a conversion did, kind by kind.
type ConvertReport struct {
	Kinds []*KindReport
}

// KindReport is one kind's conversion: its objects, the classes of
// normalisation applied to them (each counted; none is expected that is
// not explained), and what the checks found wrong (nothing, or the
// conversion fails).
type KindReport struct {
	Kind    string
	Objects int
	Head    int64
	// HoldersSeeded is the shared paths given holders from an object's
	// ownership records (design 3.2).
	HoldersSeeded int
	// OrphanKeys are the label, annotation and finalizer keys no share
	// owns (design 5.6b), removed: "<namespace>/<name> <path>".
	OrphanKeys []string
	// NullMetadata is the objects whose labels or annotations were a null
	// an apply's release left, which read as absent.
	NullMetadata int
	// DefaultsFilled is the objects a native read gives a schema default
	// their JSON row lacked (a row older than the default).
	DefaultsFilled int
	// CanonicalDates is the date values the encoding rewrote.
	CanonicalDates int
	// Problems are what the checks found: an object that reads back
	// otherwise, a count, a length, the head.
	Problems []string
}

func (r *ConvertReport) problems() []string {
	var out []string
	for _, k := range r.Kinds {
		for _, p := range k.Problems {
			out = append(out, k.Kind+": "+p)
		}
	}
	return out
}

// otherSessions is how many sessions besides this one are connected to
// the database: the fence holds while it is zero.
func otherSessions(ctx context.Context, db *sql.DB) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND pid <> pg_backend_pid() AND backend_type = 'client backend'`).Scan(&n)
	return n, err
}

// Convert moves the JSON library at dsn to the native storage: the schema
// renamed library_json, the manager's memory (progress, cursor, owed) moved
// into a new library, the native layout migrated, each kind converted in
// one transaction keeping every uid and version, the head copied with its
// floor at its sequence (every reader lists again), the checks, ANALYZE.
// It fails, before anything starts, on any problem the checks find.
func Convert(ctx context.Context, dsn string, o ConvertOptions) (*ConvertReport, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	if n, err := otherSessions(ctx, db); err != nil || n > 0 {
		return nil, fmt.Errorf("library: convert: %d other sessions are connected; raise the fence first (%v)", n, err)
	}
	for _, stmt := range []string{
		`ALTER SCHEMA library RENAME TO library_json`,
		`CREATE SCHEMA library`,
		`ALTER TABLE library_json.progress SET SCHEMA library`,
		`ALTER TABLE library_json.cursor SET SCHEMA library`,
		`ALTER TABLE library_json.owed SET SCHEMA library`,
		`DROP TABLE IF EXISTS library_json.applied`,
		`CREATE FUNCTION pg_temp.jsonb_texts(jsonb) RETURNS text[] LANGUAGE sql IMMUTABLE AS
			$$ SELECT CASE WHEN jsonb_typeof($1) = 'array' THEN ARRAY(SELECT jsonb_array_elements_text($1)) END $$`,
		`ALTER TABLE library.progress ALTER COLUMN refs TYPE text[] USING pg_temp.jsonb_texts(refs)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("library: convert: %s: %w", stmt, err)
		}
	}
	_ = db.Close()
	st, err := Open(ctx, dsn, Options{Migrate: true, Storage: StorageNative, Schemas: o.Schemas,
		UIRole: o.UIRole, ReadRole: o.ReadRole, ContractRole: o.ContractRole, MaxConns: 2})
	if err != nil {
		return nil, fmt.Errorf("library: convert: migrate the native layout: %w", err)
	}
	defer func() { _ = st.Close() }()
	report := &ConvertReport{}
	for _, sch := range st.schemas.Sorted() {
		k := &KindReport{Kind: sch.GVK.Kind}
		report.Kinds = append(report.Kinds, k)
		if err := st.convertKind(ctx, sch, o, k); err != nil {
			return report, err
		}
		if err := st.checkKind(ctx, sch, k); err != nil {
			return report, err
		}
	}
	if _, err := st.db.ExecContext(ctx, `ANALYZE`); err != nil {
		return report, fmt.Errorf("library: convert: analyze: %w", err)
	}
	if p := report.problems(); len(p) > 0 {
		return report, fmt.Errorf("library: convert: the checks found %d problems: %s", len(p), strings.Join(p, "; "))
	}
	return report, nil
}

// jsonRow is one row of a JSON kind table.
type jsonRow struct {
	namespace, name string
	version         int64
	object          *unstructured.Unstructured
	managed         []metav1.ManagedFieldsEntry
}

// jsonRows reads every row of a JSON kind table under schema.
func jsonRows(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, schema, table string, visit func(jsonRow) error) error {
	rows, err := q.QueryContext(ctx, `SELECT namespace, name, version, `+objectSQL("")+`, managed FROM `+schema+`.`+table+` ORDER BY namespace, name`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r jsonRow
		var body, managed []byte
		if err := rows.Scan(&r.namespace, &r.name, &r.version, &body, &managed); err != nil {
			return err
		}
		r.object = &unstructured.Unstructured{}
		if err := utiljson.Unmarshal(body, &r.object.Object); err != nil { // int64 kept whole
			return fmt.Errorf("%s/%s: %w", r.namespace, r.name, err)
		}
		if len(managed) > 0 {
			if err := json.Unmarshal(managed, &r.managed); err != nil {
				return fmt.Errorf("%s/%s's ownership records: %w", r.namespace, r.name, err)
			}
		}
		if err := visit(r); err != nil {
			return err
		}
	}
	return rows.Err()
}

// normalise is what a reader sees of a JSON object natively, and what the
// conversion writes: a null labels or annotations is absent, and a key no
// share owns is removed (design 5.6b). It reports what it did.
func normalise(kind string, u *unstructured.Unstructured) (nullMeta bool, orphans []string) {
	md, _ := u.Object["metadata"].(map[string]any)
	for _, f := range []string{"labels", "annotations"} {
		if v, has := md[f]; has && v == nil {
			delete(md, f)
			nullMeta = true
		}
		m, _ := md[f].(map[string]any)
		for k := range m {
			if _, ok := ownershipTable.Rule(kind, "metadata."+f+"["+k+"]"); !ok {
				delete(m, k)
				orphans = append(orphans, "metadata."+f+"["+k+"]")
			}
		}
		if m != nil && len(m) == 0 {
			delete(md, f)
		}
	}
	if fins, _ := md["finalizers"].([]any); fins != nil {
		kept := fins[:0]
		for _, f := range fins {
			s, _ := f.(string)
			if _, ok := ownershipTable.Rule(kind, "metadata.finalizers["+s+"]"); !ok {
				orphans = append(orphans, "metadata.finalizers["+s+"]")
				continue
			}
			kept = append(kept, f)
		}
		if len(kept) == 0 {
			delete(md, "finalizers")
		} else {
			md["finalizers"] = kept
		}
	}
	sort.Strings(orphans)
	return nullMeta, orphans
}

// convertKind writes the kind's JSON rows as native rows in one
// transaction, the stamp off so every row keeps its version, and copies the
// head with its floor at its sequence.
func (s *Store) convertKind(ctx context.Context, sch *Schema, o ConvertOptions, k *KindReport) error {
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
		if _, err := tx.Exec(ctx, `ALTER TABLE library.`+l.Parent.Name+` DISABLE TRIGGER stamp`); err != nil {
			return err
		}
		var objects []jsonRow
		if err := jsonRowsPgx(ctx, tx, "library_json", sch.Table, func(r jsonRow) error {
			objects = append(objects, r)
			return nil
		}); err != nil {
			return fmt.Errorf("library: convert %s: %w", sch.GVK.Kind, err)
		}
		for _, r := range objects {
			u := r.object
			nullMeta, orphans := normalise(sch.GVK.Kind, u)
			if nullMeta {
				k.NullMetadata++
			}
			for _, p := range orphans {
				k.OrphanKeys = append(k.OrphanKeys, r.namespace+"/"+r.name+" "+p)
			}
			if o.mutate != nil {
				o.mutate(u)
			}
			holders, err := ownership.HoldersFromManaged(ownershipTable, sch.GVK.Kind, r.managed)
			if err != nil {
				return fmt.Errorf("library: convert %s %s/%s: %w", sch.GVK.Kind, r.namespace, r.name, err)
			}
			k.HoldersSeeded += len(holders)
			unstructured.RemoveNestedField(u.Object, "metadata", "managedFields")
			rows, canon, err := l.Encode(u, holders)
			if err != nil {
				return fmt.Errorf("library: convert %s %s/%s: %w", sch.GVK.Kind, r.namespace, r.name, err)
			}
			k.CanonicalDates += int(canon)
			rows[l.Parent.Name][0]["version"] = r.version
			b := &pgx.Batch{}
			for _, t := range l.Tables() {
				queueInsertsKeeping(b, l, t, rows[t.Name])
			}
			if err := sendBatch(ctx, tx, b); err != nil {
				return fmt.Errorf("library: convert %s %s/%s: %w", sch.GVK.Kind, r.namespace, r.name, err)
			}
			k.Objects++
		}
		if err := tx.QueryRow(ctx, `UPDATE library.head SET seq = j.seq, floor = j.seq
			FROM library_json.head j WHERE j.kind = $1 AND library.head.kind = $1 RETURNING j.seq`, sch.GVK.Kind).Scan(&k.Head); err != nil {
			return fmt.Errorf("library: convert %s: copy the head: %w", sch.GVK.Kind, err)
		}
		if _, err := tx.Exec(ctx, `ALTER TABLE library.`+l.Parent.Name+` ENABLE TRIGGER stamp`); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
}

// jsonRowsPgx is jsonRows on a pgx transaction.
func jsonRowsPgx(ctx context.Context, tx pgx.Tx, schema, table string, visit func(jsonRow) error) error {
	rows, err := tx.Query(ctx, `SELECT namespace, name, version, `+objectSQL("")+`, managed FROM `+schema+`.`+table+` ORDER BY namespace, name`)
	if err != nil {
		return err
	}
	var out []jsonRow
	for rows.Next() {
		var r jsonRow
		var body, managed []byte
		if err := rows.Scan(&r.namespace, &r.name, &r.version, &body, &managed); err != nil {
			rows.Close()
			return err
		}
		r.object = &unstructured.Unstructured{}
		if err := utiljson.Unmarshal(body, &r.object.Object); err != nil { // int64 kept whole
			rows.Close()
			return fmt.Errorf("%s/%s: %w", r.namespace, r.name, err)
		}
		if len(managed) > 0 {
			if err := json.Unmarshal(managed, &r.managed); err != nil {
				rows.Close()
				return fmt.Errorf("%s/%s's ownership records: %w", r.namespace, r.name, err)
			}
		}
		out = append(out, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range out {
		if err := visit(r); err != nil {
			return err
		}
	}
	return nil
}

// queueInsertsKeeping is queueInserts with the parent's version kept.
func queueInsertsKeeping(b *pgx.Batch, l *Layout, t *Table, rows []Row) {
	for _, r := range rows {
		var cols, marks []string
		var args []any
		for _, c := range t.Columns {
			if t == l.Parent && c.Name == "deleted_seq" {
				continue
			}
			if r[c.Name] == nil {
				continue
			}
			cols = append(cols, Quote(c.Name))
			args = append(args, r[c.Name])
			marks = append(marks, "$"+strconv.Itoa(len(args)))
		}
		b.Queue(`INSERT INTO library.`+t.Name+` (`+strings.Join(cols, ", ")+`) VALUES (`+strings.Join(marks, ", ")+`)`, args...)
	}
}

// sameAsRead reports whether a and b are one object as a reader sees
// them: the same JSON, apart from the version and ownership records.
func sameAsRead(a, b *unstructured.Unstructured) (bool, error) {
	d, err := differenceAsRead(a, b)
	return d == "", err
}

// differenceAsRead is the first path at which a and b differ as a reader
// sees them, "" for none.
func differenceAsRead(a, b *unstructured.Unstructured) (string, error) {
	norm := func(u *unstructured.Unstructured) (any, error) {
		c := u.DeepCopy()
		unstructured.RemoveNestedField(c.Object, "metadata", "managedFields")
		unstructured.RemoveNestedField(c.Object, "metadata", "resourceVersion")
		raw, err := json.Marshal(c.Object)
		if err != nil {
			return nil, err
		}
		var out any
		return out, utiljson.Unmarshal(raw, &out)
	}
	x, err := norm(a)
	if err != nil {
		return "", err
	}
	y, err := norm(b)
	if err != nil {
		return "", err
	}
	return firstDifference(x, y, ""), nil
}

// firstDifference is the first path, in key order, at which x and y differ.
func firstDifference(x, y any, path string) string {
	xm, xok := x.(map[string]any)
	ym, yok := y.(map[string]any)
	if xok && yok {
		keys := map[string]bool{}
		for k := range xm {
			keys[k] = true
		}
		for k := range ym {
			keys[k] = true
		}
		sorted := make([]string, 0, len(keys))
		for k := range keys {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		for _, k := range sorted {
			if d := firstDifference(xm[k], ym[k], path+"."+k); d != "" {
				return d
			}
		}
		return ""
	}
	xl, xok := x.([]any)
	yl, yok := y.([]any)
	if xok && yok && len(xl) == len(yl) {
		for i := range xl {
			if d := firstDifference(xl[i], yl[i], fmt.Sprintf("%s[%d]", path, i)); d != "" {
				return d
			}
		}
		return ""
	}
	if reflect.DeepEqual(x, y) {
		return ""
	}
	if path == "" {
		return "."
	}
	return path
}

// checkKind holds the converted kind to its JSON original (design 5.4):
// each object reads back natively as the original reads (normalised and
// defaulted as a reader sees it) at its version; the counts and the head
// match; every list's length column equals its rows.
func (s *Store) checkKind(ctx context.Context, sch *Schema, k *KindReport) error {
	l, err := sch.Layout()
	if err != nil {
		return err
	}
	n := 0
	err = jsonRows(ctx, s.db, "library_json", sch.Table, func(r jsonRow) error {
		n++
		want := r.object.DeepCopy()
		normalise(sch.GVK.Kind, want)
		defaulted := want.DeepCopy()
		applyDefaults(defaulted.Object, sch.structural)
		if same, _ := sameAsRead(want, defaulted); !same {
			k.DefaultsFilled++
		}
		got, err := s.getNative(ctx, sch, r.namespace, r.name)
		if err != nil {
			k.Problems = append(k.Problems, fmt.Sprintf("%s/%s does not read back: %v", r.namespace, r.name, err))
			return nil
		}
		if got.GetResourceVersion() != strconv.FormatInt(r.version, 10) {
			k.Problems = append(k.Problems, fmt.Sprintf("%s/%s reads at version %s, the original %d", r.namespace, r.name, got.GetResourceVersion(), r.version))
		}
		if d, err := differenceAsRead(defaulted, got); err != nil || d != "" {
			k.Problems = append(k.Problems, fmt.Sprintf("%s/%s reads back otherwise (at %s)", r.namespace, r.name, d))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("library: check %s: %w", sch.GVK.Kind, err)
	}
	var live int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM library.`+l.Parent.Name+` WHERE deleted_seq IS NULL`).Scan(&live); err != nil {
		return err
	}
	if live != n {
		k.Problems = append(k.Problems, fmt.Sprintf("%d native objects, %d originals", live, n))
	}
	var jsonHead, head int64
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT seq FROM library_json.head WHERE kind = $1), (SELECT seq FROM library.head WHERE kind = $1)`, sch.GVK.Kind).Scan(&jsonHead, &head); err != nil {
		return err
	}
	if jsonHead != head {
		k.Problems = append(k.Problems, fmt.Sprintf("head %d, the original %d", head, jsonHead))
	}
	for _, c := range l.Parent.Columns {
		if c.Role != RoleLength {
			continue
		}
		child := childAt(l.Parent, c.Path)
		if child == nil || len(child.Keys) != 2 {
			continue
		}
		var bad int
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM library.`+l.Parent.Name+` p
			WHERE coalesce(p.`+Quote(c.Name)+`, 0) <> (SELECT count(*) FROM library.`+child.Name+` c WHERE c.uid = p.uid)`).Scan(&bad); err != nil {
			return err
		}
		if bad > 0 {
			k.Problems = append(k.Problems, fmt.Sprintf("%d objects' %s length is not their rows", bad, c.Path))
		}
	}
	return nil
}

// Reverse puts a native library at dsn back to the JSON storage: every
// live object, at its version, with empty ownership records -- server-side
// apply learns ownership again as each manager applies -- so nothing
// written since the conversion is lost. The native schema is kept as
// library_native. dump is a file it writes the objects to first.
func Reverse(ctx context.Context, dsn, dump string, o ConvertOptions) (*ConvertReport, error) {
	st, err := Open(ctx, dsn, Options{Storage: StorageNative, Schemas: o.Schemas, MaxConns: 2})
	if err != nil {
		return nil, err
	}
	f, err := os.Create(dump)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	heads := map[string]int64{}
	kinds := st.schemas.Sorted()
	for _, sch := range kinds {
		if _, err := st.listNative(ctx, sch, "", selection{}, func(u *unstructured.Unstructured) error {
			return enc.Encode(map[string]any{"kind": sch.GVK.Kind, "object": u.Object})
		}); err != nil {
			_ = st.Close()
			return nil, fmt.Errorf("library: reverse: dump %s: %w", sch.GVK.Kind, err)
		}
		head, err := st.Head(ctx, sch)
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		heads[sch.GVK.Kind] = head
	}
	if err := w.Flush(); err != nil {
		return nil, err
	}
	_ = f.Close()
	_ = st.Close()

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if n, err := otherSessions(ctx, db); err != nil || n > 0 {
		_ = db.Close()
		return nil, fmt.Errorf("library: reverse: %d other sessions are connected; raise the fence first (%v)", n, err)
	}
	for _, stmt := range []string{
		`ALTER SCHEMA library RENAME TO library_native`,
		`CREATE SCHEMA library`,
		`ALTER TABLE library_native.progress SET SCHEMA library`,
		`ALTER TABLE library_native.cursor SET SCHEMA library`,
		`ALTER TABLE library_native.owed SET SCHEMA library`,
		`ALTER TABLE library.progress ALTER COLUMN refs TYPE jsonb USING to_jsonb(refs)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("library: reverse: %s: %w", stmt, err)
		}
	}
	_ = db.Close()
	js, err := Open(ctx, dsn, Options{Migrate: true, Storage: StorageJSON, Schemas: o.Schemas,
		UIRole: o.UIRole, ReadRole: o.ReadRole, MaxConns: 2})
	if err != nil {
		return nil, fmt.Errorf("library: reverse: migrate the JSON layout: %w", err)
	}
	defer func() { _ = js.Close() }()
	report := &ConvertReport{}
	byKind := map[string]*KindReport{}
	for _, sch := range kinds {
		k := &KindReport{Kind: sch.GVK.Kind, Head: heads[sch.GVK.Kind]}
		byKind[sch.GVK.Kind] = k
		report.Kinds = append(report.Kinds, k)
		if _, err := js.db.ExecContext(ctx, `ALTER TABLE library.`+sch.Table+` DISABLE TRIGGER stamp`); err != nil {
			return report, err
		}
	}
	in, err := os.Open(dump)
	if err != nil {
		return report, err
	}
	defer func() { _ = in.Close() }()
	dec := json.NewDecoder(bufio.NewReader(in))
	tables := map[string]string{}
	for _, sch := range kinds {
		tables[sch.GVK.Kind] = sch.Table
	}
	for dec.More() {
		var line struct {
			Kind   string          `json:"kind"`
			Object json.RawMessage `json:"object"`
		}
		if err := dec.Decode(&line); err != nil {
			return report, fmt.Errorf("library: reverse: read the dump: %w", err)
		}
		u := &unstructured.Unstructured{}
		if err := utiljson.Unmarshal(line.Object, &u.Object); err != nil { // int64 kept whole
			return report, fmt.Errorf("library: reverse: read the dump: %w", err)
		}
		version, err := strconv.ParseInt(u.GetResourceVersion(), 10, 64)
		if err != nil {
			return report, err
		}
		status, hasStatus := u.Object["status"]
		body := u.DeepCopy()
		delete(body.Object, "status")
		unstructured.RemoveNestedField(body.Object, "metadata", "resourceVersion")
		unstructured.RemoveNestedField(body.Object, "metadata", "managedFields")
		bodyJSON, err := json.Marshal(body.Object)
		if err != nil {
			return report, err
		}
		var statusJSON any
		if hasStatus && status != nil {
			b, err := json.Marshal(status)
			if err != nil {
				return report, err
			}
			statusJSON = string(b)
		}
		if _, err := js.db.ExecContext(ctx, `INSERT INTO library.`+tables[line.Kind]+` (namespace, name, version, body, status, managed)
			VALUES ($1, $2, $3, $4::jsonb, $5::jsonb, '[]'::jsonb)`, u.GetNamespace(), u.GetName(), version, string(bodyJSON), statusJSON); err != nil {
			return report, fmt.Errorf("library: reverse %s %s/%s: %w", line.Kind, u.GetNamespace(), u.GetName(), err)
		}
		byKind[line.Kind].Objects++
	}
	for _, sch := range kinds {
		if _, err := js.db.ExecContext(ctx, `UPDATE library.head SET seq = $2, floor = $2 WHERE kind = $1`, sch.GVK.Kind, heads[sch.GVK.Kind]); err != nil {
			return report, err
		}
		if _, err := js.db.ExecContext(ctx, `ALTER TABLE library.`+sch.Table+` ENABLE TRIGGER stamp`); err != nil {
			return report, err
		}
	}
	return report, nil
}
