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

package script_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/postgres/script"
	"github.com/mediactl/clustarr/test/librarytest"
)

// A migration shaped as the real ones are: it reads the catalog, and sends
// what the read did not find.
func migration(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS app`); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT attname FROM pg_attribute WHERE attrelid = $1::regclass`, "app.t")
	if err != nil {
		return err
	}
	have, err := names(rows)
	if err != nil {
		return err
	}
	if !have["id"] {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE app.t (id bigint PRIMARY KEY);`); err != nil {
			return err
		}
	}
	var comment sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT obj_description('app.t'::regclass)`).Scan(&comment); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !comment.Valid {
		if _, err := tx.ExecContext(ctx, `COMMENT ON TABLE app.t IS 'made' -- by the migration`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func names(rows *sql.Rows) (map[string]bool, error) {
	defer func() { _ = rows.Close() }()
	have := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		have[name] = true
	}
	return have, rows.Err()
}

func TestRecordIsWhatAMigrationSendsToAnEmptyDatabase(t *testing.T) {
	got, err := script.Record(t.Context(), migration)
	require.NoError(t, err)
	assert.Equal(t, []string{
		`CREATE SCHEMA IF NOT EXISTS app`,
		`CREATE TABLE app.t (id bigint PRIMARY KEY);`,
		`COMMENT ON TABLE app.t IS 'made' -- by the migration`,
	}, got)
	// Each statement ended once, and one that ends in a comment ended on a
	// line of its own, where the comment cannot take the semicolon.
	assert.Equal(t, "CREATE SCHEMA IF NOT EXISTS app\n;\n"+
		"CREATE TABLE app.t (id bigint PRIMARY KEY);\n"+
		"COMMENT ON TABLE app.t IS 'made' -- by the migration\n;\n", script.Text(got))
}

func TestRecordRefusesWhatAScriptCannotSay(t *testing.T) {
	_, err := script.Record(t.Context(), func(ctx context.Context, db *sql.DB) error {
		_, err := db.ExecContext(ctx, `INSERT INTO app.t (id) VALUES ($1)`, 7)
		return err
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "a statement with arguments cannot be written down")

	// What a failed migration had sent is no script.
	failed := errors.New("stopped")
	got, err := script.Record(t.Context(), func(ctx context.Context, db *sql.DB) error {
		if _, err := db.ExecContext(ctx, `CREATE SCHEMA app`); err != nil {
			return err
		}
		return failed
	})
	require.ErrorIs(t, err, failed)
	assert.Nil(t, got)
}

func TestRevisionNamesTheStatements(t *testing.T) {
	a := script.Revision([]string{`CREATE SCHEMA app`, `CREATE TABLE app.t (id bigint)`})
	assert.Equal(t, a, script.Revision([]string{`CREATE SCHEMA app`, `CREATE TABLE app.t (id bigint)`}))
	assert.Equal(t, a, script.Revision([]string{"\nCREATE SCHEMA app\n", `CREATE TABLE app.t (id bigint)`}), "the space around a statement is not the statement")
	assert.NotEqual(t, a, script.Revision([]string{`CREATE SCHEMA app`, `CREATE TABLE app.t (id integer)`}))
	assert.NotEqual(t, a, script.Revision([]string{`CREATE TABLE app.t (id bigint)`, `CREATE SCHEMA app`}))
	assert.Len(t, a, 64)
}

// The script of a migration, run as one batch the way CloudNativePG runs an
// init SQL file, leaves a database the migration then has nothing to send
// to; and the mark says so, to that revision and no other.
func TestAScriptMakesWhatItsMigrationMakesAndMarksIt(t *testing.T) {
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := t.Context()

	statements, err := script.Record(ctx, migration)
	require.NoError(t, err)
	revision := script.Revision(statements)

	marked, err := script.Marked(ctx, db, "app", revision)
	require.NoError(t, err)
	assert.False(t, marked, "a schema that is not there holds no revision")

	_, err = db.ExecContext(ctx, script.Text(append(statements, script.Mark("app", revision))))
	require.NoError(t, err)

	marked, err = script.Marked(ctx, db, "app", revision)
	require.NoError(t, err)
	assert.True(t, marked)
	other, err := script.Marked(ctx, db, "app", script.Revision([]string{`CREATE SCHEMA app`}))
	require.NoError(t, err)
	assert.False(t, other, "another build's revision is not this one's")

	// The real migration over the scripted database: every read finds what
	// the script made, so nothing fails on "already exists".
	require.NoError(t, migration(ctx, db))

	// A schema someone else commented holds no revision.
	_, err = db.ExecContext(ctx, `COMMENT ON SCHEMA app IS 'the application'`)
	require.NoError(t, err)
	marked, err = script.Marked(ctx, db, "app", revision)
	require.NoError(t, err)
	assert.False(t, marked)
}

// A role that may create in a schema somebody else owns migrates there, and
// cannot comment on it. The revision is a note for a later start: refused,
// it must cost that start a migration and not this one its transaction.
func TestARevisionTheServerRefusesDoesNotFailItsTransaction(t *testing.T) {
	db, err := sql.Open("pgx", librarytest.Start(t).DSN(t))
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	for _, stmt := range []string{
		`CREATE ROLE script_guest`,
		`CREATE SCHEMA app`,
		`GRANT CREATE, USAGE ON SCHEMA app TO script_guest`,
	} {
		_, err = db.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	has := func(table string) bool {
		var there bool
		require.NoError(t, db.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&there))
		return there
	}

	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []string{`SET LOCAL ROLE script_guest`, `CREATE TABLE app.before (id bigint)`} {
		_, err = tx.ExecContext(ctx, stmt)
		require.NoError(t, err, stmt)
	}
	err = script.MarkIn(ctx, tx, "app", "a-revision")
	require.ErrorIs(t, err, script.ErrNotMarked)
	require.ErrorContains(t, err, "must be owner of schema app", "the refusal says why")
	// A statement that failed outside a savepoint would have ended the
	// transaction here: "current transaction is aborted".
	_, err = tx.ExecContext(ctx, `CREATE TABLE app.after (id bigint)`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	assert.True(t, has("app.before"), "what the transaction made before the revision is kept")
	assert.True(t, has("app.after"))
	marked, err := script.Marked(ctx, db, "app", "a-revision")
	require.NoError(t, err)
	assert.False(t, marked)

	// The schema's owner's revision is taken, and the transaction is the
	// caller's still.
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	require.NoError(t, script.MarkIn(ctx, tx, "app", "a-revision"))
	marked, err = script.Marked(ctx, db, "app", "a-revision")
	require.NoError(t, err)
	assert.False(t, marked, "a revision is the transaction's until it commits")
	require.NoError(t, tx.Commit())
	marked, err = script.Marked(ctx, db, "app", "a-revision")
	require.NoError(t, err)
	assert.True(t, marked)
}
