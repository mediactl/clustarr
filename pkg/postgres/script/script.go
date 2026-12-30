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

// Package script writes a migration down as SQL somebody else can run, and
// says whether a database holds what that SQL makes.
//
// A migration here is Go that reads the catalog and sends what is missing.
// Run against a database that holds nothing, what it sends is the whole
// schema, and [Record] is that run: a database/sql driver that answers every
// read with no rows and keeps every statement executed. The script is then
// the migration's own statements and cannot drift from them, which a second
// copy of the schema kept beside the code would.
//
// A script ends by writing its [Revision], the hash of its statements, as
// the comment of the schema it makes ([Mark]). Code that finds its own
// revision there ([Marked]) knows the schema is the one it would have made
// and sends nothing; code that does not migrates, and marks it. That is how
// a schema made by a CloudNativePG Cluster's init SQL (pkg/postgres/cnpg)
// and a schema made by a start of the manager are told apart from one of an
// older build.
package script

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

// Record runs fn against a database that holds nothing and returns the
// statements fn executed, in order. Every read fn makes finds no rows. A
// statement executed with arguments is an error: a script has nowhere to
// put them.
func Record(ctx context.Context, fn func(ctx context.Context, db *sql.DB) error) ([]string, error) {
	rec := &recorder{}
	db := sql.OpenDB(rec)
	defer func() { _ = db.Close() }()
	if err := fn(ctx, db); err != nil {
		return nil, err
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	return rec.statements, nil
}

// Text is statements as one script: each ended, in order.
func Text(statements []string) string {
	var b strings.Builder
	for _, stmt := range statements {
		stmt = strings.TrimSpace(stmt)
		if stmt == "" {
			continue
		}
		b.WriteString(stmt)
		if !strings.HasSuffix(stmt, ";") {
			// On a line of its own: a statement may end in a comment.
			b.WriteString("\n;")
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Revision names what statements make: the hash of their text.
func Revision(statements []string) string {
	sum := sha256.Sum256([]byte(Text(statements)))
	return hex.EncodeToString(sum[:])
}

// markPrefix begins the comment of a schema that holds a revision.
const markPrefix = "clustarr.io/schema-revision="

// Mark is the statement that writes revision on schema, which must be there.
func Mark(schema, revision string) string {
	return `COMMENT ON SCHEMA ` + pgx.Identifier{schema}.Sanitize() + ` IS '` + markPrefix + revision + `'`
}

// ErrNotMarked is a revision the server would not take.
var ErrNotMarked = errors.New("the schema's revision was not written")

// Execer is the transaction [MarkIn] writes in: a *sql.Tx.
type Execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// MarkIn writes revision on schema in tx, whose statements have just made
// the schema whole.
//
// The revision is a note for a later start, and a migration that is
// otherwise done must not fail for it: a role that may create in a schema
// somebody else owns migrates there, and cannot comment on it. So the
// statement runs under a savepoint. A refusal undoes that statement alone,
// leaves tx as it was, and is returned as [ErrNotMarked]; what it costs is
// that a start told to trust the revision ([Marked]) migrates instead, as
// every start did before there was one. Any other error is tx's own.
func MarkIn(ctx context.Context, tx Execer, schema, revision string) error {
	const savepoint = "clustarr_schema_revision"
	if _, err := tx.ExecContext(ctx, `SAVEPOINT `+savepoint); err != nil {
		return fmt.Errorf("write the revision of schema %s: %w", schema, err)
	}
	if _, refused := tx.ExecContext(ctx, Mark(schema, revision)); refused != nil {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT `+savepoint); err != nil {
			return fmt.Errorf("write the revision of schema %s: %w", schema, errors.Join(refused, err))
		}
		return fmt.Errorf("%w on %s: %w", ErrNotMarked, schema, refused)
	}
	if _, err := tx.ExecContext(ctx, `RELEASE SAVEPOINT `+savepoint); err != nil {
		return fmt.Errorf("write the revision of schema %s: %w", schema, err)
	}
	return nil
}

// Querier is the read [Marked] makes: a *sql.DB, *sql.Conn or *sql.Tx.
type Querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Marked reports whether schema is there and holds revision.
func Marked(ctx context.Context, db Querier, schema, revision string) (bool, error) {
	var comment sql.NullString
	err := db.QueryRowContext(ctx,
		`SELECT obj_description(oid, 'pg_namespace') FROM pg_namespace WHERE nspname = $1`, schema).Scan(&comment)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read the revision of schema %s: %w", schema, err)
	}
	return comment.Valid && comment.String == markPrefix+revision, nil
}

// recorder is the driver: one connection's worth of nothing.
type recorder struct {
	mu         sync.Mutex
	statements []string
}

func (r *recorder) Connect(context.Context) (driver.Conn, error) { return &conn{rec: r}, nil }
func (r *recorder) Driver() driver.Driver                        { return unopened{} }

// unopened is the recorder's driver.Driver, which database/sql asks a
// Connector for and never opens through.
type unopened struct{}

func (unopened) Open(string) (driver.Conn, error) {
	return nil, errors.New("script: the recorder is opened by Record")
}

type conn struct{ rec *recorder }

func (c *conn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("script: a prepared statement cannot be written down")
}
func (c *conn) Close() error              { return nil }
func (c *conn) Begin() (driver.Tx, error) { return tx{}, nil }
func (c *conn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return tx{}, nil
}

func (c *conn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if len(args) > 0 {
		return nil, fmt.Errorf("script: a statement with arguments cannot be written down: %.80q", strings.TrimSpace(query))
	}
	c.rec.mu.Lock()
	c.rec.statements = append(c.rec.statements, query)
	c.rec.mu.Unlock()
	return driver.RowsAffected(0), nil
}

func (c *conn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return none{}, nil
}

// tx is a transaction of the recorder's: the statements are kept as they
// are sent, whether or not it commits, and Record discards them all when fn
// fails.
type tx struct{}

func (tx) Commit() error   { return nil }
func (tx) Rollback() error { return nil }

// none is the answer to every read.
type none struct{}

func (none) Columns() []string         { return nil }
func (none) Close() error              { return nil }
func (none) Next([]driver.Value) error { return io.EOF }
