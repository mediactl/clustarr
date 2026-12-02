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
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The native storage evolves by adding only (the native-columns design,
// section 7): tables, columns, indexes and view bodies. A drop, a rename or
// a type change ships as its deploy's script, with every library-reading
// pod rolled together.

// migrateLockTimeout bounds how long a migration's lock waits: an ADD
// COLUMN queued behind a long reader would queue every other reader behind
// it, so it gives up instead and the migration tries again.
var (
	migrateLockTimeout = 5 * time.Second
	migrateTries       = 24
)

// liveColumns is each library table's columns and their types as Postgres
// spells them (format_type), by table.
type liveColumns map[string]map[string]string

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func readLiveColumns(ctx context.Context, q queryer) (liveColumns, error) {
	rows, err := q.QueryContext(ctx, `
SELECT c.relname, a.attname, format_type(a.atttypid, a.atttypmod)
FROM pg_attribute a
JOIN pg_class c ON c.oid = a.attrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'library' AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := liveColumns{}
	for rows.Next() {
		var table, column, typ string
		if err := rows.Scan(&table, &column, &typ); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]string{}
		}
		out[table][column] = typ
	}
	return out, rows.Err()
}

// pgType is c's type as format_type spells it.
func pgType(c Column) string {
	t := string(c.Type)
	if c.Type == TypeTimestamptz {
		t = "timestamp with time zone"
	}
	if c.Array {
		t += "[]"
	}
	return t
}

// layoutProblems is what of the layouts the live tables lack or hold
// otherwise: a table or a column missing, or a column of another type.
func (s *Store) layoutProblems(live liveColumns) ([]string, error) {
	var out []string
	for _, sch := range s.schemas.Sorted() {
		l, err := sch.Layout()
		if err != nil {
			return nil, err
		}
		for _, t := range l.Tables() {
			cols, ok := live[t.Name]
			if !ok {
				out = append(out, "table library."+t.Name+" is missing")
				continue
			}
			for _, c := range t.Columns {
				switch got, ok := cols[c.Name]; {
				case !ok:
					out = append(out, fmt.Sprintf("column %s.%s is missing", t.Name, c.Name))
				case got != pgType(c):
					out = append(out, fmt.Sprintf("column %s.%s is %s, the layout reads %s", t.Name, c.Name, got, pgType(c)))
				}
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// CheckLayout holds the live tables to this binary's layouts: every table
// and column a layout reads must be there, of its type. A process left on
// an old image after a destructive change refuses to start rather than
// misread. Columns the layouts do not read (a newer binary's) are fine.
func (s *Store) CheckLayout(ctx context.Context) error {
	if err := s.checkStamps(ctx); err != nil {
		return err
	}
	if s.storage != StorageNative {
		return nil
	}
	live, err := readLiveColumns(ctx, s.db)
	if err != nil {
		return fmt.Errorf("library: check the layout: %w", err)
	}
	problems, err := s.layoutProblems(live)
	if err != nil {
		return err
	}
	if len(problems) > 0 {
		return fmt.Errorf("library: the database does not hold this binary's layout (%d): %s", len(problems), strings.Join(problems, "; "))
	}
	return nil
}

// StorageName is a storage as the database's marker and the setting spell
// it: json or native.
func StorageName(storage Storage) string {
	if storage == StorageNative {
		return "native"
	}
	return "json"
}

// StoredStorage is the storage the library at db is in: its marker
// (library.meta); json for a library with no marker (one made before it);
// "" for a database with no library yet.
func StoredStorage(ctx context.Context, db queryer) (string, error) {
	var head, meta bool
	rows, err := db.QueryContext(ctx, `SELECT to_regclass('library.head') IS NOT NULL, to_regclass('library.meta') IS NOT NULL`)
	if err != nil {
		return "", err
	}
	for rows.Next() {
		if err := rows.Scan(&head, &meta); err != nil {
			_ = rows.Close()
			return "", err
		}
	}
	_ = rows.Close()
	if !meta {
		if head {
			return "json", nil
		}
		return "", nil
	}
	rows, err = db.QueryContext(ctx, `SELECT storage FROM library.meta LIMIT 1`)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	stored := ""
	for rows.Next() {
		if err := rows.Scan(&stored); err != nil {
			return "", err
		}
	}
	if stored == "" && head {
		stored = "json"
	}
	return stored, rows.Err()
}

// checkStorage refuses, before anything else touches the database, a
// library in another storage than this process is set to: a pod whose
// values drifted to the default would otherwise migrate its own triggers
// over the other storage's tables.
func (s *Store) checkStorage(ctx context.Context) error {
	stored, err := StoredStorage(ctx, s.db)
	if err != nil {
		return fmt.Errorf("library: read the library's storage: %w", err)
	}
	if want := StorageName(s.storage); stored != "" && stored != want {
		return fmt.Errorf("library: the database's library is in the %s storage, and this process is set to %s ($%s, --library-storage)", stored, want, EnvStorage)
	}
	return nil
}

// markStorage writes the library's storage marker where it has none.
func markStorage(ctx context.Context, tx *sql.Tx, storage Storage) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO library.meta (storage) SELECT $1 WHERE NOT EXISTS (SELECT 1 FROM library.meta)`, StorageName(storage))
	return err
}

// checkStamps refuses a kind's table that is there without its stamp
// trigger enabled, under either storage: without it a write takes no
// version and the feed tells nothing, and nothing else shows it (a
// conversion or a reverse that failed between turning it off and on).
func (s *Store) checkStamps(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `
SELECT c.relname, coalesce(t.tgenabled::text, '')
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'library'
LEFT JOIN pg_trigger t ON t.tgrelid = c.oid AND t.tgname = 'stamp'
WHERE c.relkind = 'r'`)
	if err != nil {
		return fmt.Errorf("library: check the stamps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stamp := map[string]string{}
	for rows.Next() {
		var table, enabled string
		if err := rows.Scan(&table, &enabled); err != nil {
			return fmt.Errorf("library: check the stamps: %w", err)
		}
		stamp[table] = enabled
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var off []string
	for _, sch := range s.schemas.Sorted() {
		if enabled, there := stamp[sch.Table]; there && enabled != "O" {
			off = append(off, sch.Table)
		}
	}
	if len(off) > 0 {
		return fmt.Errorf("library: the stamp trigger of %s is missing or disabled: a write would take no version", strings.Join(off, ", "))
	}
	return nil
}

// evolveNative makes what the layouts have and the database lacks: a table
// whole, a column added (NULL in the rows it finds: a read fills a schema
// default there, as the apiserver defaults on read, and no version moves),
// and every index. A column of another type is refused: a type change is a
// deploy's script.
func (s *Store) evolveNative(ctx context.Context, tx *sql.Tx) (concurrent []string, err error) {
	live, err := readLiveColumns(ctx, tx)
	if err != nil {
		return nil, fmt.Errorf("library: migrate: %w", err)
	}
	for _, sch := range s.schemas.Sorted() {
		l, err := sch.Layout()
		if err != nil {
			return nil, err
		}
		_, existed := live[l.Parent.Name]
		for _, t := range l.Tables() {
			cols, ok := live[t.Name]
			if !ok {
				if _, err := tx.ExecContext(ctx, l.TableDDL(t)); err != nil {
					return nil, fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
				}
				continue
			}
			for _, c := range t.Columns {
				got, ok := cols[c.Name]
				if ok {
					if got != pgType(c) {
						return nil, fmt.Errorf("library: migrate %s: column %s.%s is %s and the layout reads %s: a type change ships as its deploy's script, not a migration",
							sch.GVK.Kind, t.Name, c.Name, got, pgType(c))
					}
					continue
				}
				if c.Role == RoleKey || c.Role == RoleMeta {
					return nil, fmt.Errorf("library: migrate %s: %s.%s is a key or metadata column the table lacks: that is a deploy's script", sch.GVK.Kind, t.Name, c.Name)
				}
				if _, err := tx.ExecContext(ctx, `ALTER TABLE library.`+t.Name+` ADD COLUMN `+Quote(c.Name)+` `+c.SQLType()); err != nil {
					return nil, fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
				}
				logging.FromContext(ctx).Info("the library store added a column", "table", t.Name, "column", c.Name)
			}
		}
		if existed {
			// A table with rows: its indexes are built after the commit,
			// concurrently, so its readers are not held behind a build.
			concurrent = append(concurrent, l.IndexDDL()...)
			continue
		}
		for _, stmt := range l.IndexDDL() {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return nil, fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
			}
		}
	}
	return concurrent, nil
}

// indexLock serialises the concurrent index builds of managers that start
// together (a roll's two leaders).
const indexLock = migrationLock + 1

// buildIndexes makes stmts' indexes with CREATE INDEX CONCURRENTLY, outside
// any transaction: a build takes no lock a reader or a writer waits on. An
// index a build left invalid (interrupted) is dropped and built again.
func (s *Store) buildIndexes(ctx context.Context, stmts []string) error {
	if len(stmts) == 0 {
		return nil
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("library: build indexes: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, int64(indexLock)); err != nil {
		return fmt.Errorf("library: build indexes: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock($1)`, int64(indexLock))
	}()
	rows, err := conn.QueryContext(ctx, `
SELECT c.relname FROM pg_index i
JOIN pg_class c ON c.oid = i.indexrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'library' AND NOT i.indisvalid`)
	if err != nil {
		return fmt.Errorf("library: build indexes: %w", err)
	}
	var invalid []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("library: build indexes: %w", err)
		}
		invalid = append(invalid, name)
	}
	_ = rows.Close()
	for _, name := range invalid {
		logging.FromContext(ctx).Warn("the library store drops an index a build left invalid, to build it again", "index", name)
		if _, err := conn.ExecContext(ctx, `DROP INDEX CONCURRENTLY IF EXISTS library.`+Quote(name)); err != nil {
			return fmt.Errorf("library: build indexes: %w", err)
		}
	}
	for _, stmt := range stmts {
		stmt = strings.Replace(stmt, "INDEX IF NOT EXISTS", "INDEX CONCURRENTLY IF NOT EXISTS", 1)
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("library: build indexes: %w", err)
		}
	}
	return nil
}

// lockTimedOut reports whether err is a lock wait that gave up.
func lockTimedOut(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "55P03"
}
