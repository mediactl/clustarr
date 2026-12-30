/*
Copyright (C) 2026 The Clustarr Authors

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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/postgres/script"
	"github.com/mediactl/clustarr/test/librarytest"
)

// headRows are the kinds library.head lists, which the schema's statements
// insert and the catalog does not show.
func headRows(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT kind FROM library.head ORDER BY kind`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var kind string
		require.NoError(t, rows.Scan(&kind))
		out = append(out, kind)
	}
	require.NoError(t, rows.Err())
	return out
}

func open(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// Script is run by something that is not the store (a CloudNativePG
// Cluster's initdb, ADR-0033), so it must make what a migration makes and
// nothing else: one empty database is given the script as one batch, another
// is migrated, and the two hold the same schema, object for object.
func TestTheScriptMakesTheSchemaAMigrationMakes(t *testing.T) {
	pg := librarytest.Start(t)

	text, err := library.Script(nil)
	require.NoError(t, err)
	again, err := library.Script(nil)
	require.NoError(t, err)
	require.Equal(t, text, again, "the script of one build is one text")

	scripted := open(t, pg.DSN(t))
	_, err = scripted.ExecContext(t.Context(), text)
	require.NoError(t, err, "the script runs as one batch in an empty database")

	migrated := pg.Store(t, nil)

	want := librarytest.Catalog(t, migrated.DB(), library.PostgresSchema)
	require.Greater(t, len(want), 100, "the catalog of a migrated store is not being read")
	assert.Equal(t, want, librarytest.Catalog(t, scripted, library.PostgresSchema))
	assert.Equal(t, headRows(t, migrated.DB()), headRows(t, scripted))

	// And both say which build's schema they hold.
	revision, err := library.Revision(nil)
	require.NoError(t, err)
	for name, db := range map[string]*sql.DB{"scripted": scripted, "migrated": migrated.DB()} {
		marked, err := script.Marked(t.Context(), db, library.PostgresSchema, revision)
		require.NoError(t, err)
		assert.True(t, marked, name)
	}
}

// brokenIndex is an index of the schema a test drops to see whether a start
// sent the schema's statements: a migration makes it again, and a start
// that sends none leaves it gone.
const brokenIndex = "library.progress_audited"

func hasIndex(t *testing.T, db *sql.DB) bool {
	t.Helper()
	var there bool
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT to_regclass($1) IS NOT NULL`, brokenIndex).Scan(&there))
	return there
}

func dropIndex(t *testing.T, db *sql.DB) {
	t.Helper()
	require.True(t, hasIndex(t, db), "%s is not an index of the schema: this test drops nothing", brokenIndex)
	_, err := db.ExecContext(t.Context(), `DROP INDEX `+brokenIndex)
	require.NoError(t, err)
}

// A start with Scripted sends the schema to a database that does not hold
// this build's, and none to one that does (ADR-0033): which of the two
// happened is read from an index dropped beforehand.
func TestAScriptedStartMigratesOnlyWhatIsNotThisBuildsSchema(t *testing.T) {
	pg := librarytest.Start(t)
	start := func(t *testing.T, dsn string, o library.Options) {
		t.Helper()
		o.Migrate = true
		st, err := library.Open(t.Context(), dsn, o)
		require.NoError(t, err)
		require.NoError(t, st.Close())
	}
	scriptedDatabase := func(t *testing.T) (string, *sql.DB) {
		t.Helper()
		dsn := pg.DSN(t)
		db := open(t, dsn)
		text, err := library.Script(nil)
		require.NoError(t, err)
		_, err = db.ExecContext(t.Context(), text)
		require.NoError(t, err)
		return dsn, db
	}

	t.Run("the script's schema is left as it is", func(t *testing.T) {
		dsn, db := scriptedDatabase(t)
		dropIndex(t, db)
		start(t, dsn, library.Options{Scripted: true})
		assert.False(t, hasIndex(t, db), "a scripted start sent the schema to a database that holds it")
	})
	t.Run("without Scripted every start migrates", func(t *testing.T) {
		dsn, db := scriptedDatabase(t)
		dropIndex(t, db)
		start(t, dsn, library.Options{})
		assert.True(t, hasIndex(t, db), "a start that is not scripted puts the schema right")
	})
	t.Run("an empty database is migrated, and then left", func(t *testing.T) {
		dsn := pg.DSN(t)
		db := open(t, dsn)
		start(t, dsn, library.Options{Scripted: true})
		require.True(t, hasIndex(t, db), "nobody ran the script here: the start makes the schema")
		dropIndex(t, db)
		start(t, dsn, library.Options{Scripted: true})
		assert.False(t, hasIndex(t, db), "the migration marked the schema as this build's")
	})
	t.Run("another build's schema is migrated", func(t *testing.T) {
		dsn, db := scriptedDatabase(t)
		_, err := db.ExecContext(t.Context(), script.Mark(library.PostgresSchema, script.Revision([]string{"an older build's statements"})))
		require.NoError(t, err)
		dropIndex(t, db)
		start(t, dsn, library.Options{Scripted: true})
		assert.True(t, hasIndex(t, db), "a schema of another revision is brought to this build's")
		revision, err := library.Revision(nil)
		require.NoError(t, err)
		marked, err := script.Marked(t.Context(), db, library.PostgresSchema, revision)
		require.NoError(t, err)
		assert.True(t, marked, "and marked as this build's")
	})
}

// The store's role need not own its schema: one that may create in it
// migrated there before there was a revision, and its start must not fail
// now for a comment it may not write. The schema is migrated and holds no
// revision, so a scripted start migrates it too.
func TestAStoreMigratesInASchemaItsRoleDoesNotOwn(t *testing.T) {
	pg := librarytest.Start(t)
	dsn := pg.DSN(t)
	db := open(t, dsn)
	ctx := t.Context()
	for _, stmt := range []string{
		`CREATE ROLE library_guest LOGIN PASSWORD 'guest'`,
		`CREATE SCHEMA library`,
		`GRANT CREATE, USAGE ON SCHEMA library TO library_guest`,
		`DO $$ BEGIN EXECUTE format('GRANT CREATE ON DATABASE %I TO library_guest', current_database()); END $$`,
	} {
		_, err := db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	guest := strings.Replace(dsn, "postgres:postgres@", "library_guest:guest@", 1)
	require.NotEqual(t, dsn, guest)

	for _, scripted := range []bool{false, true} {
		st, err := library.Open(ctx, guest, library.Options{Migrate: true, Scripted: scripted})
		require.NoError(t, err, "scripted=%v", scripted)
		require.NoError(t, st.Close())
	}
	assert.NotEmpty(t, headRows(t, db), "the schema is migrated")
	var comment sql.NullString
	require.NoError(t, db.QueryRowContext(ctx, `SELECT obj_description('library'::regnamespace)`).Scan(&comment))
	assert.False(t, comment.Valid, "and holds no revision: %q", comment.String)
}
