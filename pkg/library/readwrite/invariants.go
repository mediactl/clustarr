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

package readwrite

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mediactl/clustarr/pkg/library"
)

// The library's structural invariants (the ADR-0025 batch, C4; A1-11):
// anti-joins over keys, index values, versions and the manager's rows --
// never a body or a status -- each answering the keys that break it. The
// loop's closed list (app/remediation/invariants.go) names each reason's
// planner, the event mapping to fix and what to do with the keys.
const (
	InvariantIndexOrphan      = "index_orphan"
	InvariantProgressOrphan   = "progress_orphan"
	InvariantOwedOrphan       = "owed_orphan"
	InvariantMediaRefDangling = "media_ref_dangling"
	InvariantDuplicatePath    = "duplicate_path"
	InvariantIndexStale       = "index_stale"
	// InvariantProgressMissing is a row at or below its kind's floor that
	// no pass was ever recorded for and nothing owes: invisible to a
	// resumed start's plan, the version lane and the audit lane, which all
	// read the keys' progress, so only an event would reach it (the
	// architect's condition A, 2026-12-02). A row past the floor is in
	// flight, its wakes not yet passed, and is not read.
	InvariantProgressMissing = "progress_missing"
)

// InvariantIndexes names the index the MediaFile invariants read: the
// item a file backs ("<mediaKind>/<name>") and its path; and FloorSource
// the cursor source a library kind's floor is stored under.
type InvariantIndexes struct {
	Item, Path  string
	FloorSource func(kind string) string
}

// InvariantQuery is one statement of a reason, for one kind: its args end
// with the limit.
type InvariantQuery struct {
	Kind string
	SQL  string
	Args []any
}

func qualified(table string) string { return `library.` + pgx.Identifier{table}.Sanitize() }

// InvariantQueries is a reason's statements over schemas.
func InvariantQueries(schemas library.Schemas, reason string, ix InvariantIndexes, limit int) ([]InvariantQuery, error) {
	var out []InvariantQuery
	var mediaFile *library.Schema
	for _, sch := range schemas {
		if sch.GVK.Kind == "MediaFile" {
			mediaFile = sch
		}
	}
	for _, sch := range sortedSchemas(schemas) {
		t, kind := qualified(sch.Table), sch.GVK.Kind
		switch reason {
		case InvariantIndexOrphan:
			out = append(out, InvariantQuery{kind, `SELECT DISTINCT x.namespace, x.name FROM ` + qualified(sch.IxTable()) + ` x
WHERE NOT EXISTS (SELECT 1 FROM ` + t + ` o WHERE o.namespace = x.namespace AND o.name = x.name) LIMIT $1`, []any{limit}})
		case InvariantProgressOrphan:
			out = append(out, InvariantQuery{kind, `SELECT g.namespace, g.name FROM library.progress g
WHERE g.kind = $1 AND g.uid <> '' AND NOT EXISTS (SELECT 1 FROM ` + t + ` o WHERE o.namespace = g.namespace AND o.name = g.name) LIMIT $2`, []any{kind, limit}})
		case InvariantOwedOrphan:
			out = append(out, InvariantQuery{kind, `SELECT w.namespace, w.name FROM library.owed w
WHERE w.kind = $1 AND NOT EXISTS (SELECT 1 FROM ` + t + ` o WHERE o.namespace = w.namespace AND o.name = w.name) LIMIT $2`, []any{kind, limit}})
		case InvariantProgressMissing:
			if ix.FloorSource == nil {
				return nil, fmt.Errorf("library: the %s invariant needs the floors' sources", reason)
			}
			out = append(out, InvariantQuery{kind, `SELECT o.namespace, o.name FROM ` + t + ` o
JOIN library.cursor c ON c.source = $1
WHERE o.version <= c.floor
AND NOT EXISTS (SELECT 1 FROM library.progress g WHERE g.kind = $2 AND g.namespace = o.namespace AND g.name = o.name AND g.uid <> '')
AND NOT EXISTS (SELECT 1 FROM library.owed w WHERE w.kind = $2 AND w.namespace = o.namespace AND w.name = o.name)
ORDER BY o.namespace, o.name LIMIT $3`, []any{ix.FloorSource(kind), kind, limit}})
		case InvariantIndexStale:
			out = append(out, InvariantQuery{kind, `SELECT o.namespace, o.name FROM ` + t + ` o
JOIN library.ix_state st ON st.kind = $1
LEFT JOIN ` + qualified(sch.IxvTable()) + ` v ON v.namespace = o.namespace AND v.name = o.name
WHERE o.version <= st.indexed AND (v.version IS NULL OR v.version < o.version) LIMIT $2`, []any{kind, limit}})
		case InvariantMediaRefDangling:
			if mediaFile == nil || sch == mediaFile {
				continue
			}
			prefix := strings.ToLower(kind) + "/"
			out = append(out, InvariantQuery{
				"MediaFile", `SELECT DISTINCT x.namespace, x.name FROM ` + qualified(mediaFile.IxTable()) + ` x
WHERE x.ix = $1 AND x.value >= $2 AND x.value < $3
AND NOT EXISTS (SELECT 1 FROM ` + t + ` o WHERE o.namespace = x.namespace AND o.name = substr(x.value, $4)) LIMIT $5`,
				[]any{ix.Item, prefix, strings.TrimSuffix(prefix, "/") + "0", len(prefix) + 1, limit},
			})
		case InvariantDuplicatePath:
			if sch != mediaFile {
				continue
			}
			x := qualified(mediaFile.IxTable())
			out = append(out, InvariantQuery{"MediaFile", `SELECT x.namespace, x.name FROM ` + x + ` x
JOIN (SELECT namespace, value FROM ` + x + ` WHERE ix = $1 GROUP BY namespace, value HAVING count(*) > 1) d
ON d.namespace = x.namespace AND d.value = x.value WHERE x.ix = $1 ORDER BY x.namespace, x.name LIMIT $2`, []any{ix.Path, limit}})
		default:
			return nil, fmt.Errorf("library: no invariant %q", reason)
		}
	}
	return out, nil
}

// Invariant answers up to limit keys of each kind that break reason.
func (p *Progress) Invariant(ctx context.Context, schemas library.Schemas, reason string, ix InvariantIndexes, limit int) ([]Key, error) {
	queries, err := InvariantQueries(schemas, reason, ix, limit)
	if err != nil {
		return nil, err
	}
	var out []Key
	for _, q := range queries {
		keys, err := p.keysOf(ctx, q.Kind, "the "+reason+" invariant", q.SQL, q.Args...)
		if err != nil {
			return nil, err
		}
		out = append(out, keys...)
	}
	return out, nil
}

// keysOf runs q, whose rows are a namespace and a name of kind.
func (p *Progress) keysOf(ctx context.Context, kind, what, q string, args ...any) ([]Key, error) {
	rows, err := p.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("library: read %s of %s: %w", what, kind, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Key
	for rows.Next() {
		k := Key{Kind: kind}
		if err := rows.Scan(&k.Namespace, &k.Name); err != nil {
			return nil, fmt.Errorf("library: read %s of %s: %w", what, kind, err)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func sortedSchemas(schemas library.Schemas) []*library.Schema {
	out := make([]*library.Schema, 0, len(schemas))
	for _, sch := range schemas {
		out = append(out, sch)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].GVK.Kind < out[j-1].GVK.Kind; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}
