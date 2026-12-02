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

// evolveNative makes what the layouts have and the database lacks: a table
// whole, a column added (NULL in the rows it finds: a read fills a schema
// default there, as the apiserver defaults on read, and no version moves),
// and every index. A column of another type is refused: a type change is a
// deploy's script.
func (s *Store) evolveNative(ctx context.Context, tx *sql.Tx) error {
	live, err := readLiveColumns(ctx, tx)
	if err != nil {
		return fmt.Errorf("library: migrate: %w", err)
	}
	for _, sch := range s.schemas.Sorted() {
		l, err := sch.Layout()
		if err != nil {
			return err
		}
		for _, t := range l.Tables() {
			cols, ok := live[t.Name]
			if !ok {
				if _, err := tx.ExecContext(ctx, l.TableDDL(t)); err != nil {
					return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
				}
				continue
			}
			for _, c := range t.Columns {
				got, ok := cols[c.Name]
				if ok {
					if got != pgType(c) {
						return fmt.Errorf("library: migrate %s: column %s.%s is %s and the layout reads %s: a type change ships as its deploy's script, not a migration",
							sch.GVK.Kind, t.Name, c.Name, got, pgType(c))
					}
					continue
				}
				if c.Role == RoleKey || c.Role == RoleMeta {
					return fmt.Errorf("library: migrate %s: %s.%s is a key or metadata column the table lacks: that is a deploy's script", sch.GVK.Kind, t.Name, c.Name)
				}
				if _, err := tx.ExecContext(ctx, `ALTER TABLE library.`+t.Name+` ADD COLUMN `+Quote(c.Name)+` `+c.SQLType()); err != nil {
					return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
				}
				logging.FromContext(ctx).Info("the library store added a column", "table", t.Name, "column", c.Name)
			}
		}
		for _, stmt := range l.IndexDDL() {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("library: migrate %s: %w", sch.GVK.Kind, err)
			}
		}
	}
	return nil
}

// lockTimedOut reports whether err is a lock wait that gave up.
func lockTimedOut(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "55P03"
}
