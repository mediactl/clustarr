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

package tables_test

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/test/librarytest"
)

// Script is run by what makes the database (a CloudNativePG Cluster's
// initdb, ADR-0033) and Migrate by a start of the manager: the two leave
// the same schema, and a scripted start tells which it found by the
// schema's revision. An index dropped beforehand says whether a start sent
// the schema: a migration makes it again.
func TestTheScriptMakesWhatMigrateMakesAndAScriptedStartLeavesIt(t *testing.T) {
	pg := librarytest.Start(t)
	fresh := func() *sql.DB {
		db, err := sql.Open("pgx", pg.DSN(t))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	ctx := t.Context()
	const index = "livetv.programme_window"
	has := func(db *sql.DB) bool {
		var there bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, index).Scan(&there))
		return there
	}
	drop := func(db *sql.DB) {
		require.True(t, has(db), "%s is not an index of the schema: this test drops nothing", index)
		_, err := db.ExecContext(ctx, `DROP INDEX `+index)
		require.NoError(t, err)
	}

	migrated, scripted := fresh(), fresh()
	require.NoError(t, tables.Migrate(ctx, migrated, ""))
	_, err := scripted.ExecContext(ctx, tables.Script())
	require.NoError(t, err, "the script runs as one batch in an empty database")
	want := librarytest.Catalog(t, migrated, tables.PostgresSchema)
	require.Greater(t, len(want), 20, "the catalog of the migrated schema is not being read")
	assert.Equal(t, want, librarytest.Catalog(t, scripted, tables.PostgresSchema))

	drop(scripted)
	require.NoError(t, tables.Scripted(ctx, scripted, ""))
	assert.False(t, has(scripted), "a scripted start sent the schema to a database that holds it")
	require.NoError(t, tables.Migrate(ctx, scripted, ""))
	assert.True(t, has(scripted), "a start that is not scripted puts the schema right")

	// A database nobody ran the script in is migrated by a scripted start,
	// and is this build's from then on.
	empty := fresh()
	require.NoError(t, tables.Scripted(ctx, empty, ""))
	require.True(t, has(empty))
	drop(empty)
	require.NoError(t, tables.Scripted(ctx, empty, ""))
	assert.False(t, has(empty))
}

// The executor's role need not own the livetv schema: one that may create
// in it migrated there before there was a revision, and must not fail now
// for a comment it may not write.
func TestMigrateInASchemaItsRoleDoesNotOwn(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	admin, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	ctx := t.Context()
	for _, stmt := range []string{
		`CREATE ROLE livetv_guest LOGIN PASSWORD 'guest'`,
		`CREATE SCHEMA livetv`,
		`GRANT CREATE, USAGE ON SCHEMA livetv TO livetv_guest`,
		`DO $$ BEGIN EXECUTE format('GRANT CREATE ON DATABASE %I TO livetv_guest', current_database()); END $$`,
	} {
		_, err = admin.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	guest, err := sql.Open("pgx", strings.Replace(dsn, "postgres:postgres@", "livetv_guest:guest@", 1))
	require.NoError(t, err)
	defer func() { _ = guest.Close() }()

	require.NoError(t, tables.Migrate(ctx, guest, ""))
	require.NoError(t, tables.Scripted(ctx, guest, ""))
	var there bool
	require.NoError(t, admin.QueryRowContext(ctx, `SELECT to_regclass('livetv.programme_window') IS NOT NULL`).Scan(&there))
	assert.True(t, there, "the tables are migrated")
	var comment sql.NullString
	require.NoError(t, admin.QueryRowContext(ctx, `SELECT obj_description('livetv'::regnamespace)`).Scan(&comment))
	assert.False(t, comment.Valid, "and their schema holds no revision: %q", comment.String)
}
