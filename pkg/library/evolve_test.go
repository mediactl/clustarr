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
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// episodeWithout is the Episode schema with the fields at paths removed:
// the previous schema of a change that added them.
func episodeWithout(t *testing.T, paths ...string) *library.Schema {
	t.Helper()
	return episodeVariant(t, false, paths...)
}

// episodeVariant is episodeWithout, and with no selectable fields (so no
// selector indexes) when unselectable is set.
func episodeVariant(t *testing.T, unselectable bool, paths ...string) *library.Schema {
	t.Helper()
	raw, err := os.ReadFile("schemas/catalog.clustarr.io_episodes.yaml")
	require.NoError(t, err)
	var crd map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &crd))
	version := crd["spec"].(map[string]any)["versions"].([]any)[0].(map[string]any)
	if unselectable {
		delete(version, "selectableFields")
	}
	root := version["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)
	for _, p := range paths {
		node := root
		parts := strings.Split(p, ".")
		for _, part := range parts[:len(parts)-1] {
			node = node["properties"].(map[string]any)[part].(map[string]any)
		}
		last := parts[len(parts)-1]
		delete(node["properties"].(map[string]any), last)
		if req, ok := node["required"].([]any); ok {
			node["required"] = slices.DeleteFunc(req, func(x any) bool { return x == last })
		}
	}
	out, err := yaml.Marshal(crd)
	require.NoError(t, err)
	sch, err := library.NewSchema(out)
	require.NoError(t, err)
	return sch
}

func episodeStore(t *testing.T, dsn string, sch *library.Schema, migrate bool) (*library.Store, error) {
	t.Helper()
	st, err := library.Open(t.Context(), dsn, library.Options{Migrate: migrate, Storage: library.StorageNative,
		Schemas: library.Schemas{sch.GVK.GroupKind(): sch}})
	if err == nil {
		t.Cleanup(func() { _ = st.Close() })
	}
	return st, err
}

func episodeColumns(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT column_name FROM information_schema.columns WHERE table_schema = 'library' AND table_name = 'episode' ORDER BY 1`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		out = append(out, c)
	}
	return out
}

// TestMigrateOnlyAdds: a schema that gains fields adds their columns to
// the tables that are there; a migration of the previous schema after it
// drops nothing.
func TestMigrateOnlyAdds(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	old, err := episodeStore(t, dsn, episodeWithout(t, "spec.monitored", "status.title"), true)
	require.NoError(t, err)
	before := episodeColumns(t, old.DB())
	assert.NotContains(t, before, "spec_monitored")

	_, err = episodeStore(t, dsn, librarySchema(t, "Episode"), true)
	require.NoError(t, err)
	after := episodeColumns(t, old.DB())
	assert.Subset(t, after, before)
	assert.Contains(t, after, "spec_monitored")
	assert.Contains(t, after, "spec_monitored__holders")
	assert.Contains(t, after, "status_title")

	_, err = episodeStore(t, dsn, episodeWithout(t, "spec.monitored", "status.title"), true)
	require.NoError(t, err, "the previous schema migrates over the new tables")
	assert.Equal(t, after, episodeColumns(t, old.DB()), "and drops nothing")
}

// TestADefaultAddedLaterIsReadWithoutMovingTheVersion: a row written
// before a defaulted column was added reads the default where the field's
// object is there, as the apiserver defaults on read; no version moves for
// it, and a write of the same value sends nothing.
func TestADefaultAddedLaterIsReadWithoutMovingTheVersion(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	old, err := episodeStore(t, dsn, episodeWithout(t, "spec.monitored"), true)
	require.NoError(t, err)
	oldSch := episodeWithout(t, "spec.monitored")
	ctx := t.Context()
	_, err = old.Create(ctx, newEpisode("pilot"), "clustarr-ui")
	require.NoError(t, err)
	before, err := old.Get(ctx, oldSch, "media", "pilot", false)
	require.NoError(t, err)

	st, err := episodeStore(t, dsn, librarySchema(t, "Episode"), true)
	require.NoError(t, err)
	sch := librarySchema(t, "Episode")
	got, err := st.Get(ctx, sch, "media", "pilot", false)
	require.NoError(t, err)
	monitored, found, _ := unstructured.NestedBool(got.Object, "spec", "monitored")
	assert.True(t, found && monitored, "the default is read")
	assert.Equal(t, before.GetResourceVersion(), got.GetResourceVersion(), "and no version moved")
	var stored sql.NullBool
	require.NoError(t, st.DB().QueryRowContext(ctx, `SELECT spec_monitored FROM library.episode WHERE name = 'pilot'`).Scan(&stored))
	assert.False(t, stored.Valid, "the row was not written")

	sent := library.NativeStatementsForTest()
	same, err := st.Patch(ctx, sch, "media", "pilot", []byte(`{"spec":{"monitored":true}}`), "clustarr-ui", false)
	require.NoError(t, err)
	assert.Equal(t, int64(0), library.NativeStatementsForTest()-sent, "the same value: nothing sent")
	assert.Equal(t, before.GetResourceVersion(), same.GetResourceVersion())
}

// TestARetypedColumnRefusesTheStart: a column of another type than the
// layout reads refuses every process's start, and the migration, which
// only adds, refuses it too.
func TestARetypedColumnRefusesTheStart(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	st, err := episodeStore(t, dsn, librarySchema(t, "Episode"), true)
	require.NoError(t, err)
	_, err = st.DB().ExecContext(t.Context(), `ALTER TABLE library.episode ALTER COLUMN spec_series_ref TYPE integer USING NULL`)
	require.NoError(t, err)
	_, err = episodeStore(t, dsn, librarySchema(t, "Episode"), false)
	require.ErrorContains(t, err, "column episode.spec_series_ref is integer, the layout reads text")
	_, err = episodeStore(t, dsn, librarySchema(t, "Episode"), true)
	require.ErrorContains(t, err, "a type change ships as its deploy's script")
	_, err = st.DB().ExecContext(t.Context(), `ALTER TABLE library.episode DROP COLUMN status_title`)
	require.NoError(t, err)
	_, err = episodeStore(t, dsn, episodeWithout(t, "spec.seriesRef"), false)
	require.ErrorContains(t, err, "column episode.status_title is missing")
}

// TestAnOldWriterLeavesNewColumnsAlone: a writer left on the previous
// schema through a roll writes over the new tables -- a create, a patch,
// an apply of its share -- and every column it cannot see keeps its value:
// a field its own apply would hold (status.title, the series' status) as
// much as one another share holds (spec.monitored).
func TestAnOldWriterLeavesNewColumnsAlone(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	sch := librarySchema(t, "Episode")
	st, err := episodeStore(t, dsn, sch, true)
	require.NoError(t, err)
	oldSch := episodeWithout(t, "spec.monitored", "status.title")
	old, err := episodeStore(t, dsn, oldSch, false)
	require.NoError(t, err, "the previous binary starts over the new tables")
	ctx := t.Context()

	_, err = st.Create(ctx, newEpisode("pilot"), "clustarr-ui")
	require.NoError(t, err)
	_, err = st.Patch(ctx, sch, "media", "pilot", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	_, err = st.Apply(ctx, episodeStatus("pilot", map[string]any{"title": "Pilot", "overview": "o1"}), "catalog-series", true, true)
	require.NoError(t, err)

	t.Log("the old writer: a patch, an apply of the share that holds the title, a create")
	_, err = old.Patch(ctx, oldSch, "media", "pilot", []byte(`{"metadata":{"labels":{"tier":"gold"}}}`), "clustarr-ui", false)
	require.NoError(t, err)
	_, err = old.Apply(ctx, episodeStatus("pilot", map[string]any{"overview": "o2"}), "catalog-series", true, true)
	require.NoError(t, err)
	_, err = old.Create(ctx, newEpisode("second"), "clustarr-ui")
	require.NoError(t, err)

	got, err := st.Get(ctx, sch, "media", "pilot", false)
	require.NoError(t, err)
	title, _, _ := unstructured.NestedString(got.Object, "status", "title")
	overview, _, _ := unstructured.NestedString(got.Object, "status", "overview")
	monitored, _, _ := unstructured.NestedBool(got.Object, "spec", "monitored")
	assert.Equal(t, "Pilot", title, "the old writer's apply released only what it could see")
	assert.Equal(t, "o2", overview)
	assert.False(t, monitored, "another share's field it cannot see stands")
	assert.Equal(t, "gold", got.GetLabels()["tier"])
	second, err := st.Get(ctx, sch, "media", "second", false)
	require.NoError(t, err)
	m, found, _ := unstructured.NestedBool(second.Object, "spec", "monitored")
	assert.True(t, found && m, "an old writer's create reads the default it could not write")
}

// TestMigrateWaitsBehindALongReaderWithoutBlockingOthers: a migration that
// must add a column while a long reader holds the table gives its lock up
// after the lock timeout and tries again, so the readers that come after
// the long one are never queued behind it for longer than that; it lands
// once the long reader is done.
func TestMigrateWaitsBehindALongReaderWithoutBlockingOthers(t *testing.T) {
	restore := library.SetMigrateLockTimeoutForTest(300 * time.Millisecond)
	defer restore()
	dsn := librarytest.Start(t).DSN(t)
	old, err := episodeStore(t, dsn, episodeWithout(t, "status.title"), true)
	require.NoError(t, err)
	ctx := t.Context()
	long, err := old.DB().BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = long.ExecContext(ctx, `SELECT count(*) FROM library.episode`)
	require.NoError(t, err)

	migrated := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := library.Open(context.WithoutCancel(ctx), dsn, library.Options{Migrate: true, Storage: library.StorageNative,
			Schemas: library.Schemas{librarySchema(t, "Episode").GVK.GroupKind(): librarySchema(t, "Episode")}})
		migrated <- err
	}()

	var mu sync.Mutex
	var slowest time.Duration
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		t0 := time.Now()
		var n int
		require.NoError(t, old.DB().QueryRowContext(ctx, `SELECT count(*) FROM library.episode`).Scan(&n))
		mu.Lock()
		slowest = max(slowest, time.Since(t0))
		mu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case err := <-migrated:
		t.Fatalf("the migration landed while the long reader held the table: %v", err)
	default:
	}
	assert.Less(t, slowest, 1500*time.Millisecond, "a reader queued behind the waiting migration for longer than its lock timeout")
	require.NoError(t, long.Commit())
	require.NoError(t, <-migrated)
	assert.Greater(t, time.Since(start), 2*time.Second, "the migration waited for the long reader")
	assert.Contains(t, episodeColumns(t, old.DB()), "status_title")
}

// TestMigrateBuildsIndexesWithoutHoldingReaders: a migration that adds a
// column and the selector indexes to a filled table commits the column
// first (a brief lock) and builds the indexes after, concurrently, so the
// table's readers never wait out a build; an index a build left invalid is
// dropped and built again.
func TestMigrateBuildsIndexesWithoutHoldingReaders(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	old, err := episodeStore(t, dsn, episodeVariant(t, true, "status.title"), true)
	require.NoError(t, err)
	ctx := t.Context()
	db := old.DB()
	for _, stmt := range []string{
		`ALTER TABLE library.episode DISABLE TRIGGER stamp`,
		`INSERT INTO library.episode (uid, namespace, name, version, spec_series_ref, spec, status, status_download_phase)
		 SELECT gen_random_uuid(), 'media', 'e-' || g, g, 's-' || (g % 997), true, true, (ARRAY['Wanted','Grabbed','Imported'])[1 + g % 3]
		 FROM generate_series(1, 500000) g`,
		`ALTER TABLE library.episode ENABLE TRIGGER stamp`,
		`ANALYZE library.episode`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	var selIndexes int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = 'library' AND indexname LIKE 'episode_sel_%'`).Scan(&selIndexes))
	require.Zero(t, selIndexes, "the previous schema has no selector indexes")

	migrated := make(chan error, 1)
	go func() {
		_, err := library.Open(context.WithoutCancel(ctx), dsn, library.Options{Migrate: true, Storage: library.StorageNative,
			Schemas: library.Schemas{librarySchema(t, "Episode").GVK.GroupKind(): librarySchema(t, "Episode")}})
		migrated <- err
	}()
	var slowest time.Duration
	reads := 0
	for done := false; !done; {
		select {
		case err := <-migrated:
			require.NoError(t, err)
			done = true
		default:
			t0 := time.Now()
			var n int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM library.episode WHERE name = 'e-7'`).Scan(&n))
			slowest = max(slowest, time.Since(t0))
			reads++
		}
	}
	t.Logf("%d reads during the migration, the slowest %v", reads, slowest)
	assert.Less(t, slowest, 500*time.Millisecond, "a reader waited out an index build")
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM pg_indexes WHERE schemaname = 'library' AND indexname LIKE 'episode_sel_%'`).Scan(&selIndexes))
	assert.Positive(t, selIndexes, "the selector indexes were built")

	t.Log("an index a build left invalid is built again")
	_, err = db.ExecContext(ctx, `UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'library.episode_version'::regclass`)
	require.NoError(t, err)
	_, err = episodeStore(t, dsn, librarySchema(t, "Episode"), true)
	require.NoError(t, err)
	var valid bool
	require.NoError(t, db.QueryRowContext(ctx, `SELECT indisvalid FROM pg_index WHERE indexrelid = 'library.episode_version'::regclass`).Scan(&valid))
	assert.True(t, valid)
}

// TestAStoreRefusesAStampThatIsOff: under either storage, a kind's table
// whose stamp trigger is disabled (a conversion or a reverse that failed
// between turning it off and on) refuses every process's start: a write
// would take no version and the feed would tell nothing.
func TestAStoreRefusesAStampThatIsOff(t *testing.T) {
	for _, storage := range []library.Storage{library.StorageJSON, library.StorageNative} {
		t.Run(fmt.Sprintf("%q", storage), func(t *testing.T) {
			dsn := librarytest.Start(t).DSN(t)
			st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true, Storage: storage})
			require.NoError(t, err)
			defer func() { _ = st.Close() }()
			_, err = st.DB().ExecContext(t.Context(), `ALTER TABLE library.issue DISABLE TRIGGER stamp`)
			require.NoError(t, err)
			_, err = library.Open(t.Context(), dsn, library.Options{Storage: storage})
			require.ErrorContains(t, err, "the stamp trigger of issue is missing or disabled")
		})
	}
}

// triggerDefs are the library's triggers as Postgres would make them again.
func triggerDefs(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'library' AND NOT t.tgisinternal ORDER BY 1`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var d string
		require.NoError(t, rows.Scan(&d))
		out = append(out, d)
	}
	return out
}

// TestAStorageMismatchRefusesBeforeAnyDDL: a process set to one storage
// refuses a library in the other before it touches anything -- a JSON
// manager over a native library would put its trigger over the native
// tables -- and a library with no marker (made before it) is the JSON one.
func TestAStorageMismatchRefusesBeforeAnyDDL(t *testing.T) {
	ctx := t.Context()
	for _, c := range []struct{ made, opened library.Storage }{
		{library.StorageNative, library.StorageJSON},
		{library.StorageJSON, library.StorageNative},
	} {
		t.Run(library.StorageName(c.made)+" opened as "+library.StorageName(c.opened), func(t *testing.T) {
			dsn := librarytest.Start(t).DSN(t)
			st, err := library.Open(ctx, dsn, library.Options{Migrate: true, Storage: c.made})
			require.NoError(t, err)
			defer func() { _ = st.Close() }()
			before := triggerDefs(t, st.DB())
			_, err = library.Open(ctx, dsn, library.Options{Migrate: true, Storage: c.opened})
			require.ErrorContains(t, err, "the database's library is in the "+library.StorageName(c.made)+" storage, and this process is set to "+library.StorageName(c.opened))
			assert.Equal(t, before, triggerDefs(t, st.DB()), "no DDL ran")
		})
	}
	t.Run("a library with no marker is the JSON one", func(t *testing.T) {
		dsn := librarytest.Start(t).DSN(t)
		st, err := library.Open(ctx, dsn, library.Options{Migrate: true})
		require.NoError(t, err)
		defer func() { _ = st.Close() }()
		_, err = st.DB().ExecContext(ctx, `DROP TABLE library.meta`)
		require.NoError(t, err)
		stored, err := library.StoredStorage(ctx, st.DB())
		require.NoError(t, err)
		assert.Equal(t, "json", stored)
		_, err = library.Open(ctx, dsn, library.Options{Migrate: true, Storage: library.StorageNative})
		require.Error(t, err)
		again, err := library.Open(ctx, dsn, library.Options{Migrate: true})
		require.NoError(t, err)
		_ = again.Close()
		stored, err = library.StoredStorage(ctx, st.DB())
		require.NoError(t, err)
		assert.Equal(t, "json", stored, "the migration marks it")
	})
}
