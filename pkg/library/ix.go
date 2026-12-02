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
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"k8s.io/apimachinery/pkg/types"
)

// The index tables (the ADR-0025 batch, B2 and B2b; its decision D-2):
// beside each kind's table, library.<table>_ix holds, per object, the values
// of each field index the manager reads by -- computed by the leader's
// indexer (pkg/library/libindex) from the change feed with the same
// functions an informer's index ran -- so a read by index is a lookup, with
// no informer. library.<table>_ixv holds the row version each object's
// index rows were computed from (a delete: its sequence number), so a write
// never goes back (the monotonic rule) and a row whose version is above its
// index's shows a missed change (C4's index_stale). library.ix_state holds,
// per kind, the version the rows are indexed through and the epoch of the
// writer that holds them; library.ix_version, per index, the version of its
// extractor the rows were computed by and whether it is being rebuilt.
//
// Who may read _ix: the leader's own consumers, behind the indexer's Ready.
// Any other reader asks IndexUsable first and treats an index being rebuilt
// as unknown, never as empty.

// ixStateDDL is the indexes' state tables, made with the base.
const ixStateDDL = `
CREATE TABLE IF NOT EXISTS library.ix_state (
	kind    text   PRIMARY KEY,
	indexed bigint NOT NULL,
	epoch   bigint NOT NULL
);
CREATE TABLE IF NOT EXISTS library.ix_version (
	kind       text    NOT NULL,
	ix         text    NOT NULL,
	version    integer NOT NULL,
	rebuilding boolean NOT NULL,
	PRIMARY KEY (kind, ix)
);`

// IxTable is the kind's index table, unqualified.
func (s *Schema) IxTable() string { return s.Table + "_ix" }

// IxvTable is the kind's index-version table, unqualified.
func (s *Schema) IxvTable() string { return s.Table + "_ixv" }

// ixDDL is the statements that make the kind's index tables. A value
// compares bytewise (collation "C"), so a prefix range and a read in value
// order use the lookup index whatever the database's collation.
func (s *Schema) ixDDL() []string {
	t := `library.` + pgx.Identifier{s.IxTable()}.Sanitize()
	return []string{
		`CREATE TABLE IF NOT EXISTS ` + t + ` (
	namespace text NOT NULL,
	name      text NOT NULL,
	ix        text NOT NULL,
	value     text COLLATE "C" NOT NULL,
	PRIMARY KEY (namespace, name, ix, value)
)`,
		`CREATE INDEX IF NOT EXISTS ` + pgx.Identifier{s.IxTable() + "_lookup"}.Sanitize() + ` ON ` + t + ` (ix, value)`,
		`CREATE TABLE IF NOT EXISTS library.` + pgx.Identifier{s.IxvTable()}.Sanitize() + ` (
	namespace text   NOT NULL,
	name      text   NOT NULL,
	version   bigint NOT NULL,
	PRIMARY KEY (namespace, name)
)`,
	}
}

// ErrIndexFenced is a write by an indexer whose term another has taken
// over: a deposed leader's, refused whole.
var ErrIndexFenced = errors.New("library: another indexer holds the kind's index rows")

func (s *Store) ixQualified(sch *Schema) (ix, ixv string, err error) {
	return `library.` + pgx.Identifier{sch.IxTable()}.Sanitize(), `library.` + pgx.Identifier{sch.IxvTable()}.Sanitize(), nil
}

// ixStatements counts the statements the index writes sent, for the test
// that pins a page's.
var ixStatements atomic.Int64

// IndexRow is one object's index values: by index name, the values it is
// indexed under, computed from the object at Version. A Gone object's rows
// go; its Version is the delete's sequence number.
type IndexRow struct {
	Namespace, Name string
	Version         int64
	Values          map[string][]string
	Gone            bool
}

// IndexVersion is an index's stored state: the version of the extractor
// its rows were computed by, and whether they are being rebuilt.
type IndexVersion struct {
	Version    int
	Rebuilding bool
}

// IndexTerm is a writer's term over a kind's index rows.
type IndexTerm struct {
	// Epoch fences every earlier writer: their next write is refused.
	Epoch int64
	// Indexed is the kind's version the rows are indexed through.
	Indexed int64
	// Versions is each stored index's state, by name.
	Versions map[string]IndexVersion
}

// IndexStart begins a writer's term over the kind's index rows: it raises
// the kind's epoch and reads where the rows are indexed through in the
// same statement, so a writer that committed before it is behind that
// point and one that commits after it is refused (ErrIndexFenced).
func (s *Store) IndexStart(ctx context.Context, sch *Schema) (IndexTerm, error) {
	if _, _, err := s.ixQualified(sch); err != nil {
		return IndexTerm{}, err
	}
	var term IndexTerm
	if err := s.db.QueryRowContext(ctx, `INSERT INTO library.ix_state AS st (kind, indexed, epoch) VALUES ($1, 0, 1)
		ON CONFLICT (kind) DO UPDATE SET epoch = st.epoch + 1 RETURNING epoch, indexed`, sch.GVK.Kind).Scan(&term.Epoch, &term.Indexed); err != nil {
		return IndexTerm{}, fmt.Errorf("library: start the %s index: %w", sch.GVK.Kind, err)
	}
	versions, err := s.indexVersions(ctx, sch)
	if err != nil {
		return IndexTerm{}, err
	}
	term.Versions = versions
	return term, nil
}

func (s *Store) indexVersions(ctx context.Context, sch *Schema) (map[string]IndexVersion, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT ix, version, rebuilding FROM library.ix_version WHERE kind = $1`, sch.GVK.Kind)
	if err != nil {
		return nil, fmt.Errorf("library: the %s index versions: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]IndexVersion{}
	for rows.Next() {
		var name string
		var v IndexVersion
		if err := rows.Scan(&name, &v.Version, &v.Rebuilding); err != nil {
			return nil, fmt.Errorf("library: the %s index versions: %w", sch.GVK.Kind, err)
		}
		out[name] = v
	}
	return out, rows.Err()
}

// IndexState is where the kind's index rows are indexed through (0 when
// never indexed) and each index's stored state.
func (s *Store) IndexState(ctx context.Context, sch *Schema) (indexed int64, versions map[string]IndexVersion, err error) {
	if _, _, err := s.ixQualified(sch); err != nil {
		return 0, nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT indexed FROM library.ix_state WHERE kind = $1`, sch.GVK.Kind).Scan(&indexed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, fmt.Errorf("library: index state of %s: %w", sch.GVK.Kind, err)
	}
	versions, err = s.indexVersions(ctx, sch)
	return indexed, versions, err
}

// IndexUsable reports whether a reader off the leader may read index ix of
// the kind: it is known and not being rebuilt.
func (s *Store) IndexUsable(ctx context.Context, sch *Schema, ix string) (bool, error) {
	if _, _, err := s.ixQualified(sch); err != nil {
		return false, err
	}
	var rebuilding bool
	err := s.db.QueryRowContext(ctx, `SELECT rebuilding FROM library.ix_version WHERE kind = $1 AND ix = $2`, sch.GVK.Kind, ix).Scan(&rebuilding)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("library: is the %s index %s usable: %w", sch.GVK.Kind, ix, err)
	}
	return !rebuilding, nil
}

// fence holds the kind's state row for the transaction, refusing a writer
// whose term is over.
func fence(ctx context.Context, tx *sql.Tx, sch *Schema, epoch int64) error {
	var held int64
	err := tx.QueryRowContext(ctx, `SELECT epoch FROM library.ix_state WHERE kind = $1 FOR UPDATE`, sch.GVK.Kind).Scan(&held)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && held != epoch) {
		return ErrIndexFenced
	}
	return err
}

// ResetIndexes empties the rows of the changed indexes, records each at
// its new version as being rebuilt, and removes the rows and state of the
// gone ones; the other indexes keep theirs.
func (s *Store) ResetIndexes(ctx context.Context, sch *Schema, epoch int64, changed map[string]int, gone []string) error {
	t, _, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	names := append([]string(nil), gone...)
	for name := range changed {
		names = append(names, name)
	}
	sort.Strings(names)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: reset the %s indexes: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fence(ctx, tx, sch, epoch); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE ix = ANY($1)`, names); err != nil {
		return fmt.Errorf("library: reset the %s indexes: %w", sch.GVK.Kind, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM library.ix_version WHERE kind = $1 AND ix = ANY($2)`, sch.GVK.Kind, gone); err != nil {
		return fmt.Errorf("library: reset the %s indexes: %w", sch.GVK.Kind, err)
	}
	for name, version := range changed {
		if _, err := tx.ExecContext(ctx, `INSERT INTO library.ix_version (kind, ix, version, rebuilding) VALUES ($1, $2, $3, true)
			ON CONFLICT (kind, ix) DO UPDATE SET version = $3, rebuilding = true`, sch.GVK.Kind, name, version); err != nil {
			return fmt.Errorf("library: reset the %s indexes: %w", sch.GVK.Kind, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: reset the %s indexes: %w", sch.GVK.Kind, err)
	}
	return nil
}

// IndexesBuilt records the named indexes' rebuilds as done.
func (s *Store) IndexesBuilt(ctx context.Context, sch *Schema, epoch int64, names []string) error {
	if _, _, err := s.ixQualified(sch); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: the %s indexes built: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fence(ctx, tx, sch, epoch); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library.ix_version SET rebuilding = false WHERE kind = $1 AND ix = ANY($2)`, sch.GVK.Kind, names); err != nil {
		return fmt.Errorf("library: the %s indexes built: %w", sch.GVK.Kind, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: the %s indexes built: %w", sch.GVK.Kind, err)
	}
	return nil
}

// PutIndex writes a page of rows in one transaction under the writer's
// term (epoch), in at most four statements whatever the page's size -- the
// fenced state update, then the versions, the deletes and the inserts, each
// set-based: each object's version is advanced, its rows replaced by its values (a Gone
// object's deleted), and the kind recorded as indexed through the version
// through. An object whose stored version is not below its row's is left
// alone: a write never goes back. With only set (a rebuild of those
// indexes), only those indexes' rows are replaced, an equal version is
// written again, and through is 0 (a rebuild moves nothing forward).
func (s *Store) PutIndex(ctx context.Context, sch *Schema, epoch int64, rows []IndexRow, only []string, through int64) error {
	t, tv, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	// One row per object, its highest version: the upsert may touch an
	// object once.
	last := map[[2]string]IndexRow{}
	for _, r := range rows {
		k := [2]string{r.Namespace, r.Name}
		if was, ok := last[k]; !ok || r.Version >= was.Version {
			last[k] = r
		}
	}
	var nss, names []string
	var versions []int64
	for k, r := range last {
		nss, names, versions = append(nss, k[0]), append(names, k[1]), append(versions, r.Version)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	defer func() { _ = tx.Rollback() }()
	exec := func(q string, args ...any) (*sql.Rows, error) {
		ixStatements.Add(1)
		return tx.QueryContext(ctx, q, args...)
	}
	// The fence first (the architect, 2026-12-01): the state row is locked
	// and the term checked before any row is written, so writes to the kind
	// are ordered by that lock from their first statement and a fenced
	// writer writes nothing. The rows' advance rides the same statement and
	// goes with a rollback.
	state, err := exec(`UPDATE library.ix_state SET indexed = greatest(indexed, $2) WHERE kind = $1 AND epoch = $3 RETURNING kind`,
		sch.GVK.Kind, through, epoch)
	if err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	held := state.Next()
	if err := state.Close(); err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	if !held {
		return ErrIndexFenced
	}
	if len(last) > 0 {
		guard := `<`
		if only != nil {
			guard = `<=`
		}
		advanced, err := exec(`INSERT INTO `+tv+` AS v (namespace, name, version)
			SELECT * FROM unnest($1::text[], $2::text[], $3::bigint[])
			ON CONFLICT (namespace, name) DO UPDATE SET version = EXCLUDED.version WHERE v.version `+guard+` EXCLUDED.version
			RETURNING namespace, name`, nss, names, versions)
		if err != nil {
			return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
		}
		var keepNS, keepName []string
		for advanced.Next() {
			var ns, name string
			if err := advanced.Scan(&ns, &name); err != nil {
				_ = advanced.Close()
				return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
			}
			keepNS, keepName = append(keepNS, ns), append(keepName, name)
		}
		if err := advanced.Close(); err != nil {
			return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
		}
		if len(keepNS) > 0 {
			del := `DELETE FROM ` + t + ` WHERE (namespace, name) IN (SELECT * FROM unnest($1::text[], $2::text[]))`
			args := []any{keepNS, keepName}
			if only != nil {
				del += ` AND ix = ANY($3)`
				args = append(args, only)
			}
			if err := run(exec, del, args...); err != nil {
				return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
			}
			var vNS, vName, vIx, vValue []string
			keep := map[string]bool{}
			for _, ix := range only {
				keep[ix] = true
			}
			for i := range keepNS {
				r := last[[2]string{keepNS[i], keepName[i]}]
				if r.Gone {
					continue
				}
				for ix, values := range r.Values {
					if only != nil && !keep[ix] {
						continue
					}
					for _, v := range values {
						vNS, vName, vIx, vValue = append(vNS, r.Namespace), append(vName, r.Name), append(vIx, ix), append(vValue, v)
					}
				}
			}
			if len(vNS) > 0 {
				if err := run(exec, `INSERT INTO `+t+` (namespace, name, ix, value)
					SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[]) ON CONFLICT DO NOTHING`, vNS, vName, vIx, vValue); err != nil {
					return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("library: index %s: %w", sch.GVK.Kind, err)
	}
	return nil
}

// run sends a statement that answers no rows.
func run(exec func(string, ...any) (*sql.Rows, error), q string, args ...any) error {
	rows, err := exec(q, args...)
	if err != nil {
		return err
	}
	return rows.Close()
}

// IndexOrphans deletes the index rows and versions of objects that are no
// longer there (an anti-join): what a catch-up by version cannot see, a
// delete. Safe for any writer: an orphan is wrong under every term.
func (s *Store) IndexOrphans(ctx context.Context, sch *Schema) error {
	t, tv, err := s.ixQualified(sch)
	if err != nil {
		return err
	}
	for _, q := range []string{t, tv} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+q+` ix WHERE NOT EXISTS (
			SELECT 1 FROM library.`+sch.Table+` o WHERE o.namespace = ix.namespace AND o.name = ix.name)`); err != nil {
			return fmt.Errorf("library: drop the %s index's orphans: %w", sch.GVK.Kind, err)
		}
	}
	return nil
}

// IndexKeys answers the keys of the kind's objects indexed under ix with
// value (of one namespace when it is named), in the apiserver's order.
func (s *Store) IndexKeys(ctx context.Context, sch *Schema, namespace, ix, value string) ([]types.NamespacedName, error) {
	t, _, err := s.ixQualified(sch)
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

// IndexValues is one object's index values by index name, and the version
// they were computed from (0 when the object has no index rows): the audit
// compares them with its extractors' answer for the object it read
// (the ADR-0025 batch, C4; the architect's condition on D-2).
func (s *Store) IndexValues(ctx context.Context, sch *Schema, namespace, name string) (map[string][]string, int64, error) {
	t, tv, err := s.ixQualified(sch)
	if err != nil {
		return nil, 0, err
	}
	var version int64
	err = s.db.QueryRowContext(ctx, `SELECT version FROM `+tv+` WHERE namespace = $1 AND name = $2`, namespace, name).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("library: the %s index values of %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ix, value FROM `+t+` WHERE namespace = $1 AND name = $2 ORDER BY ix, value`, namespace, name)
	if err != nil {
		return nil, 0, fmt.Errorf("library: the %s index values of %s/%s: %w", sch.GVK.Kind, namespace, name, err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]string{}
	for rows.Next() {
		var ix, value string
		if err := rows.Scan(&ix, &value); err != nil {
			return nil, 0, fmt.Errorf("library: the %s index values of %s/%s: %w", sch.GVK.Kind, namespace, name, err)
		}
		out[ix] = append(out[ix], value)
	}
	return out, version, rows.Err()
}

// IndexEntry is one object's key and a value it is indexed under.
type IndexEntry struct {
	Key   types.NamespacedName
	Value string
}

// IndexFirst answers up to limit keys of the kind's objects indexed under
// ix with a value that starts with prefix, in value order (bytewise: the
// column's collation is "C"), of one namespace when it is named: the
// oldest first of an index whose values end in a fixed-width UTC time.
func (s *Store) IndexFirst(ctx context.Context, sch *Schema, namespace, ix, prefix string, limit int) ([]types.NamespacedName, error) {
	entries, err := s.IndexFirstValues(ctx, sch, namespace, ix, prefix, limit)
	if err != nil {
		return nil, err
	}
	out := make([]types.NamespacedName, len(entries))
	for i, e := range entries {
		out[i] = e.Key
	}
	return out, nil
}

// IndexFirstValues is IndexFirst with each key's value.
func (s *Store) IndexFirstValues(ctx context.Context, sch *Schema, namespace, ix, prefix string, limit int) ([]IndexEntry, error) {
	t, _, err := s.ixQualified(sch)
	if err != nil {
		return nil, err
	}
	q := `SELECT namespace, name, value FROM ` + t + ` WHERE ix = $1 AND value >= $2`
	args := []any{ix, prefix}
	if upper, ok := prefixUpper(prefix); ok {
		q += ` AND value < $3`
		args = append(args, upper)
	}
	if namespace != "" {
		args = append(args, namespace)
		q += fmt.Sprintf(` AND namespace = $%d`, len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(` ORDER BY value, namespace, name LIMIT $%d`, len(args))
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: %s first by %s: %w", sch.GVK.Kind, ix, err)
	}
	defer func() { _ = rows.Close() }()
	var out []IndexEntry
	for rows.Next() {
		var e IndexEntry
		if err := rows.Scan(&e.Key.Namespace, &e.Key.Name, &e.Value); err != nil {
			return nil, fmt.Errorf("library: %s first by %s: %w", sch.GVK.Kind, ix, err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// IndexCount counts the kind's index rows under ix whose value is at least
// from and below to (bytewise; an empty to has no bound), of one namespace
// when it is named: a queue's size read from the index, no object decoded.
func (s *Store) IndexCount(ctx context.Context, sch *Schema, namespace, ix, from, to string) (int, error) {
	t, _, err := s.ixQualified(sch)
	if err != nil {
		return 0, err
	}
	q := `SELECT count(*) FROM ` + t + ` WHERE ix = $1 AND value >= $2`
	args := []any{ix, from}
	if to != "" {
		args = append(args, to)
		q += fmt.Sprintf(` AND value < $%d`, len(args))
	}
	if namespace != "" {
		args = append(args, namespace)
		q += fmt.Sprintf(` AND namespace = $%d`, len(args))
	}
	var n int
	if err := s.db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("library: count %s by %s: %w", sch.GVK.Kind, ix, err)
	}
	return n, nil
}

// PrefixUpper is the least string above every string that starts with
// prefix, bytewise; false for an empty prefix or one of 0xff bytes only.
func PrefixUpper(prefix string) (string, bool) { return prefixUpper(prefix) }

// prefixUpper is the least string above every string that starts with
// prefix, bytewise; none for an empty prefix or one of 0xff bytes only.
func prefixUpper(prefix string) (string, bool) {
	b := []byte(prefix)
	for i := len(b) - 1; i >= 0; i-- {
		if b[i] < 0xff {
			b[i]++
			return string(b[:i+1]), true
		}
	}
	return "", false
}

// RowsSince answers up to limit of the kind's objects whose version is
// above since, in version order: a catch-up by version (over the kind's
// version index), which sees every object written since but not a delete.
func (s *Store) RowsSince(ctx context.Context, sch *Schema, since int64, limit int) ([]Raw, error) {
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
