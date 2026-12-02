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

	"github.com/jackc/pgx/v5"
	"k8s.io/apimachinery/pkg/types"
)

// The index tables (the ADR-0025 batch, B2; its decision D-2): beside each
// kind's table, library.<table>_ix holds, per object, the values of each
// field index the manager reads by -- computed by the leader's indexer
// (pkg/library/libindex) from the change feed with the same functions an
// informer's index ran -- so a read by index is a lookup, with no informer.
// library.ix_state holds, per kind, the version of the set of functions the
// rows were computed by and the kind's version they are indexed through.

// ixStateDDL is the indexes' state table, made with the base.
const ixStateDDL = `
CREATE TABLE IF NOT EXISTS library.ix_state (
	kind        text   PRIMARY KEY,
	set_version text   NOT NULL,
	indexed     bigint NOT NULL
);`

// IxTable is the kind's index table, unqualified.
func (s *Schema) IxTable() string { return s.Table + "_ix" }

// ixDDL is the statements that make the kind's index table.
func (s *Schema) ixDDL() []string {
	t := `library.` + pgx.Identifier{s.IxTable()}.Sanitize()
	return []string{
		`CREATE TABLE IF NOT EXISTS ` + t + ` (
	namespace text NOT NULL,
	name      text NOT NULL,
	ix        text NOT NULL,
	value     text NOT NULL,
	PRIMARY KEY (namespace, name, ix, value)
)`,
		`CREATE INDEX IF NOT EXISTS ` + pgx.Identifier{s.IxTable() + "_lookup"}.Sanitize() + ` ON ` + t + ` (ix, value)`,
	}
}

// ErrIndexNative is an index-table call under the native storage, which
// has none: the index tables serve the JSON storage's reads.
var ErrIndexNative = errors.New("library: the index tables are the JSON storage's")

func (s *Store) ixQualified(sch *Schema) (string, error) {
	if s.storage == StorageNative {
		return "", ErrIndexNative
	}
	return `library.` + pgx.Identifier{sch.IxTable()}.Sanitize(), nil
}

// IndexRow is one object's index values: by index name, the values it is
// indexed under. A Gone object's rows go.
type IndexRow struct {
	Namespace, Name string
	Values          map[string][]string
	Gone            bool
}

// PutIndex writes rows in one transaction: each named object's rows are
// replaced by its values (a Gone object's deleted), and the kind is
// recorded as indexed through the version through.
func (s *Store) PutIndex(ctx context.Context, sch *Schema, rows []IndexRow, through int64) error {
	t, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, r := range rows {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE namespace = $1 AND name = $2`, r.Namespace, r.Name); err != nil {
			return fmt.Errorf("library: index %s %s/%s: %w", sch.GVK.Kind, r.Namespace, r.Name, err)
		}
		if r.Gone {
			continue
		}
		names := make([]string, 0, len(r.Values))
		for ix := range r.Values {
			names = append(names, ix)
		}
		sort.Strings(names)
		for _, ix := range names {
			for _, v := range r.Values[ix] {
				if _, err := tx.ExecContext(ctx, `INSERT INTO `+t+` (namespace, name, ix, value) VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`,
					r.Namespace, r.Name, ix, v); err != nil {
					return fmt.Errorf("library: index %s %s/%s: %w", sch.GVK.Kind, r.Namespace, r.Name, err)
				}
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library.ix_state SET indexed = greatest(indexed, $2) WHERE kind = $1`, sch.GVK.Kind, through); err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	return nil
}

// IndexState is the version of the set of functions the kind's index rows
// were computed by ("" when never indexed) and the kind's version they are
// indexed through.
func (s *Store) IndexState(ctx context.Context, sch *Schema) (setVersion string, indexed int64, err error) {
	if _, err := s.ixQualified(sch); err != nil {
		return "", 0, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT set_version, indexed FROM library.ix_state WHERE kind = $1`, sch.GVK.Kind).Scan(&setVersion, &indexed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("library: index state of %s: %w", sch.GVK.Kind, err)
	}
	return setVersion, indexed, nil
}

// ResetIndex empties the kind's index rows for a new set of functions
// (setVersion), indexed through nothing: the indexer computes every row
// again.
func (s *Store) ResetIndex(ctx context.Context, sch *Schema, setVersion string) error {
	t, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: reset the %s index: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`DELETE FROM ` + t, nil},
		{`INSERT INTO library.ix_state (kind, set_version, indexed) VALUES ($1, $2, 0)
			ON CONFLICT (kind) DO UPDATE SET set_version = $2, indexed = 0`, []any{sch.GVK.Kind, setVersion}},
	} {
		if _, err := tx.ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			return fmt.Errorf("library: reset the %s index: %w", sch.GVK.Kind, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: reset the %s index: %w", sch.GVK.Kind, err)
	}
	return nil
}

// IndexOrphans deletes the index rows of objects that are no longer there
// (an anti-join): what a catch-up by version cannot see, a delete.
func (s *Store) IndexOrphans(ctx context.Context, sch *Schema) error {
	t, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM `+t+` ix WHERE NOT EXISTS (
		SELECT 1 FROM library.`+sch.Table+` o WHERE o.namespace = ix.namespace AND o.name = ix.name)`); err != nil {
		return fmt.Errorf("library: drop the %s index's orphans: %w", sch.GVK.Kind, err)
	}
	return nil
}

// IndexKeys answers the keys of the kind's objects indexed under ix with
// value (of one namespace when it is named), in the apiserver's order.
func (s *Store) IndexKeys(ctx context.Context, sch *Schema, namespace, ix, value string) ([]types.NamespacedName, error) {
	t, err := s.ixQualified(sch)
	if err != nil {
		return nil, err
	}
	q := `SELECT namespace, name FROM ` + t + ` WHERE ix = $1 AND value = $2`
	args := []any{ix, value}
	if namespace != "" {
		q += ` AND namespace = $3`
		args = append(args, namespace)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: %s by %s: %w", sch.GVK.Kind, ix, err)
	}
	defer func() { _ = rows.Close() }()
	var out []types.NamespacedName
	for rows.Next() {
		var k types.NamespacedName
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: %s by %s: %w", sch.GVK.Kind, ix, err)
		}
		out = append(out, k)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("library: %s by %s: %w", sch.GVK.Kind, ix, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name })
	return out, nil
}

// RowsSince answers up to limit of the kind's objects whose version is
// above since, in version order: a catch-up by version (over the kind's
// version index), which sees every object written since but not a delete.
func (s *Store) RowsSince(ctx context.Context, sch *Schema, since int64, limit int) ([]Raw, error) {
	if s.storage == StorageNative {
		return nil, ErrIndexNative
	}
	rows, err := s.db.QueryContext(ctx, `SELECT namespace, name, version, `+objectSQL("")+` FROM library.`+sch.Table+`
		WHERE version > $1 ORDER BY version LIMIT $2`, since, limit)
	if err != nil {
		return nil, fmt.Errorf("library: %s since %d: %w", sch.GVK.Kind, since, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Raw
	for rows.Next() {
		var r Raw
		if err := rows.Scan(&r.Namespace, &r.Name, &r.Version, &r.Body); err != nil {
			return nil, fmt.Errorf("library: %s since %d: %w", sch.GVK.Kind, since, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Subscribe answers a channel signalled after a write to kind commits, and
// whenever the listener cannot tell (its connection was lost); stop
// releases it. A follower of the feed reads at each signal.
func (s *Store) Subscribe(kind string) (wake <-chan struct{}, stop func()) {
	return s.subscribe(kind)
}
