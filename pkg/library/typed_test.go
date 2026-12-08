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

package library_test

import (
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

var catalogGroup = "catalog.clustarr.io"

// alterLog records the typed-column ALTERs a migration sends.
type alterLog struct {
	mu    sync.Mutex
	stmts map[string][]string
}

func recordAlters(t *testing.T) *alterLog {
	l := &alterLog{stmts: map[string][]string{}}
	t.Cleanup(library.SetAlterHookForTest(func(table, stmt string) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.stmts[table] = append(l.stmts[table], stmt)
	}))
	return l
}

func (l *alterLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stmts = map[string][]string{}
}

func (l *alterLog) get(table string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.stmts[table]...)
}

func (l *alterLog) total() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.stmts {
		n += len(s)
	}
	return n
}

func migrate(t *testing.T, dsn string, schemas library.Schemas) *library.Store {
	t.Helper()
	st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true, Schemas: schemas})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// generated reads a table's generated columns: name to type, comment, and
// whether it is STORED.
func generated(t *testing.T, db *sql.DB, table string) map[string][3]string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `
		SELECT a.attname, format_type(a.atttypid, a.atttypmod), COALESCE(d.description, ''), a.attgenerated::text
		FROM pg_attribute a LEFT JOIN pg_description d ON d.objoid = a.attrelid AND d.objsubid = a.attnum
		WHERE a.attrelid = ('library.' || $1)::regclass AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated <> ''`, table)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string][3]string{}
	for rows.Next() {
		var name, typ, comment, gen string
		require.NoError(t, rows.Scan(&name, &typ, &comment, &gen))
		out[name] = [3]string{typ, comment, gen}
	}
	require.NoError(t, rows.Err())
	return out
}

func relfilenode(t *testing.T, db *sql.DB, table string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT relfilenode::bigint FROM pg_class WHERE oid = ('library.' || $1)::regclass`, table).Scan(&n))
	return n
}

// TestAFreshMigrationAddsTheTypedColumns: every kind's table gets every column
// of the registry, STORED, of its type, with the fingerprint in its comment,
// and a selectable field's expression index is not made where a column's
// serves it.
func TestAFreshMigrationAddsTheTypedColumns(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	for _, sch := range st.Schemas().Sorted() {
		got := generated(t, st.DB(), sch.Table)
		cols := append(sch.TypedColumns(), sch.DerivedColumns()...)
		require.NotEmpty(t, cols, "%s has typed columns", sch.GVK.Kind)
		require.Len(t, got, len(cols), sch.GVK.Kind)
		for _, c := range cols {
			g, ok := got[c.Name]
			require.True(t, ok, "%s.%s is missing", sch.Table, c.Name)
			assert.Equal(t, string(c.Type), g[0], c.Name)
			assert.True(t, strings.HasPrefix(g[1], "clustarr:typed:") && len(g[1]) == len("clustarr:typed:")+64, "%s's comment is %q", c.Name, g[1])
			assert.Equal(t, "s", g[2], "%s must be STORED: a virtual column cannot be indexed", c.Name)
		}
		for path := range sch.SelectableIndexNames() {
			var n int
			require.NoError(t, st.DB().QueryRowContext(t.Context(),
				`SELECT count(*) FROM pg_indexes WHERE schemaname = 'library' AND tablename = $1 AND indexname LIKE '%\_sel\_%'`, sch.Table).Scan(&n))
			_ = path
			switch sch.Table {
			case "mediafile":
			case "movie", "series":
				// Their provider ids (spec.tmdbID, spec.tvdbID) are integers: the
				// selector reads the JSON expression, which keeps its index; the
				// download phase's column replaced its own.
				assert.Equal(t, 1, n, "%s keeps the provider id's expression index and no other", sch.Table)
			default:
				assert.Zero(t, n, "%s keeps an expression index a typed column replaces", sch.Table)
			}
		}
	}
}

// TestASecondMigrationAltersNothing: the columns are as the registry says, so
// the second start sends no ALTER and does not rewrite a table.
func TestASecondMigrationAltersNothing(t *testing.T) {
	log := recordAlters(t)
	dsn := librarytest.Start(t).DSN(t)
	first := migrate(t, dsn, nil)
	withColumns := 0
	for _, sch := range first.Schemas() {
		if len(sch.TypedColumns())+len(sch.DerivedColumns()) > 0 {
			withColumns++
		}
	}
	assert.Equal(t, withColumns, log.total(), "one ALTER per kind with columns on a fresh database")
	before := relfilenode(t, first.DB(), "mediafile")
	log.reset()
	second := migrate(t, dsn, nil)
	assert.Zero(t, log.total(), "nothing differs, so nothing is altered")
	assert.Equal(t, before, relfilenode(t, second.DB(), "mediafile"), "the table was rewritten")
}

// TestAChangedOrRemovedColumnIsReplacedInOneAlter: a column whose expression
// changed is dropped and added in the one ALTER of its kind; one the registry
// lost is dropped; a column the registry did not make is left alone.
func TestAChangedOrRemovedColumnIsReplacedInOneAlter(t *testing.T) {
	log := recordAlters(t)
	dsn := librarytest.Start(t).DSN(t)
	st := migrate(t, dsn, nil)
	issue := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "Issue"})
	require.NotNil(t, issue)
	_, err := st.DB().ExecContext(t.Context(), `ALTER TABLE library.issue ADD COLUMN mine text GENERATED ALWAYS AS (body #>> '{spec,number}') STORED`)
	require.NoError(t, err)
	old := generated(t, st.DB(), "issue")["calculated_number_centis"]
	require.NotEmpty(t, old[1])
	log.reset()

	// Changed: the column's type and so its expression.
	var changed []library.TypedColumn
	for _, c := range issue.TypedColumns() {
		if c.Name == "calculated_number_centis" {
			c.Type = library.TypeInteger
		}
		changed = append(changed, c)
	}
	alt, err := issue.WithTypedForTest(changed)
	require.NoError(t, err)
	migrate(t, dsn, schemasWith(t, alt))
	stmts := log.get("issue")
	require.Len(t, stmts, 1, "one ALTER for the kind")
	assert.Equal(t, 1, strings.Count(stmts[0], "DROP COLUMN"))
	assert.Equal(t, 1, strings.Count(stmts[0], "ADD COLUMN"))
	assert.Zero(t, log.total()-1, "no other kind is altered")
	now := generated(t, st.DB(), "issue")
	assert.Equal(t, "integer", now["calculated_number_centis"][0])
	assert.NotEqual(t, old[1], now["calculated_number_centis"][1], "the fingerprint follows the expression")
	assert.Contains(t, now, "mine", "a column that is not the registry's is not touched")

	// Removed.
	log.reset()
	var fewer []library.TypedColumn
	for _, c := range issue.TypedColumns() {
		if c.Name != "calculated_number_centis" {
			fewer = append(fewer, c)
		}
	}
	alt, err = issue.WithTypedForTest(fewer)
	require.NoError(t, err)
	migrate(t, dsn, schemasWith(t, alt))
	stmts = log.get("issue")
	require.Len(t, stmts, 1)
	assert.NotContains(t, stmts[0], "ADD COLUMN")
	assert.NotContains(t, generated(t, st.DB(), "issue"), "calculated_number_centis")

	// And back: the registry's column returns.
	log.reset()
	migrate(t, dsn, nil)
	assert.Len(t, log.get("issue"), 1)
	assert.Contains(t, generated(t, st.DB(), "issue"), "calculated_number_centis")
}

func schemasWith(t *testing.T, alt *library.Schema) library.Schemas {
	t.Helper()
	all, err := library.Embedded()
	require.NoError(t, err)
	all[alt.GVK.GroupKind()] = alt
	return all
}

// TestARegistryThatTheCRDRefusesDoesNotBuild: a path the CRD lacks, a type
// that does not fit the field, and an integer column for an unbounded field.
func TestARegistryThatTheCRDRefusesDoesNotBuild(t *testing.T) {
	all, err := library.Embedded()
	require.NoError(t, err)
	sch := all[schema.GroupKind{Group: catalogGroup, Kind: "MediaFile"}]
	for name, c := range map[string]struct {
		col  library.TypedColumn
		want string
	}{
		"missing path": {library.TypedColumn{Name: "x", Path: "spec.nope", Type: library.TypeText}, `no field "nope"`},
		"wrong type":   {library.TypedColumn{Name: "x", Path: "spec.sizeBytes", Type: library.TypeText}, "not a string"},
		"int64 as int": {library.TypedColumn{Name: "x", Path: "spec.sizeBytes", Type: library.TypeInteger}, "int32"},
		"reserved":     {library.TypedColumn{Name: "body", Path: "spec.path", Type: library.TypeText}, "usable column name"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := sch.WithTypedForTest([]library.TypedColumn{c.col})
			require.ErrorContains(t, err, c.want)
		})
	}
}

func mediaFile(name string, spec, status map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec":     spec,
	}}
	if status != nil {
		u.Object["status"] = status
	}
	return u
}

type mediaCols struct {
	kind, name, transcode, subtitles sql.NullString
	naming                           sql.NullBool
	size                             sql.NullInt64
}

func readMedia(t *testing.T, st *library.Store, name string) mediaCols {
	t.Helper()
	var c mediaCols
	require.NoError(t, st.DB().QueryRowContext(t.Context(),
		`SELECT media_ref_kind, media_ref_name, transcode_phase, subtitles_phase, naming_current, size_bytes FROM library.mediafile WHERE name = $1`, name).
		Scan(&c.kind, &c.name, &c.transcode, &c.subtitles, &c.naming, &c.size))
	return c
}

// TestTheColumnsFollowTheJSON: after a create and a status patch through the
// store, each column holds what its path holds, and a later write moves it.
func TestTheColumnsFollowTheJSON(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "MediaFile"})
	ctx := t.Context()
	_, err := st.Create(ctx, mediaFile("f1", map[string]any{
		"path": "/data/f1.mkv", "sizeBytes": int64(5368709120),
		"mediaRef": map[string]any{"kind": "episode", "name": "show-s01e01"},
	}, nil), "clustarr")
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "default", "f1", []byte(`{"status":{"transcode":{"phase":"Running"},"naming":{"current":true}}}`), "catalog", true)
	require.NoError(t, err)

	c := readMedia(t, st, "f1")
	assert.Equal(t, "episode", c.kind.String)
	assert.Equal(t, "show-s01e01", c.name.String)
	assert.Equal(t, "Running", c.transcode.String)
	assert.Equal(t, int64(5368709120), c.size.Int64, "a size past int32 is a bigint")
	assert.True(t, c.naming.Valid && c.naming.Bool)
	assert.Equal(t, "", c.subtitles.String, "a selectable field's absent value is '' in its column")
	assert.True(t, c.subtitles.Valid)

	_, err = st.Patch(ctx, sch, "default", "f1", []byte(`{"status":{"transcode":{"phase":"Succeeded"},"naming":{"current":false}}}`), "catalog", true)
	require.NoError(t, err)
	c = readMedia(t, st, "f1")
	assert.Equal(t, "Succeeded", c.transcode.String)
	assert.True(t, c.naming.Valid && !c.naming.Bool)

	// A Book's creation time is metadata, and a text column.
	var created sql.NullString
	book := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Book",
		"metadata": map[string]any{"name": "b1", "namespace": "default"},
		"spec":     map[string]any{"workID": "OL1W", "authorRef": "someone"},
	}}
	_, err = st.Create(ctx, book, "clustarr")
	require.NoError(t, err)
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT created FROM library.book WHERE name = 'b1'`).Scan(&created))
	assert.True(t, created.Valid && strings.HasSuffix(created.String, "Z"), "created is %q", created.String)
}

// TestAnOddValueIsNullAndTheWriteSucceeds: a value of another type, or none,
// is NULL in a number or boolean column, and the write is not refused. The
// rows come in through CopyIn, which validates nothing, so that an object the
// CRD would refuse is there to be read.
func TestAnOddValueIsNullAndTheWriteSucceeds(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(schema.GroupVersionKind{Group: catalogGroup, Version: "v1alpha1", Kind: "MediaFile"})
	for name, c := range map[string]struct{ spec, status map[string]any }{
		"strings":  {map[string]any{"sizeBytes": "huge", "mediaRef": "not-an-object"}, map[string]any{"naming": map[string]any{"current": "yes"}, "transcode": map[string]any{"phase": int64(7)}}},
		"nulls":    {map[string]any{"sizeBytes": nil}, map[string]any{"naming": nil}},
		"missing":  {map[string]any{}, nil},
		"fraction": {map[string]any{"sizeBytes": 12.0}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			wrote, err := st.CopyIn(t.Context(), sch, mediaFile("odd-"+name, c.spec, c.status))
			require.NoError(t, err)
			require.True(t, wrote)
			got := readMedia(t, st, "odd-"+name)
			if name == "fraction" {
				assert.Equal(t, int64(12), got.size.Int64)
				return
			}
			assert.False(t, got.size.Valid, "size_bytes")
			assert.False(t, got.naming.Valid, "naming_current")
			assert.Empty(t, got.kind.String)
		})
	}
}
