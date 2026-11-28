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
package readwrite_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestADeletedOwnersObjectsAreLookedUp holds the two halves of collecting
// for one deleted owner together: the migration makes an index over the
// owners each object of each kind names, and the statement the collector
// sends is that index's expression to the letter, which is what lets the
// planner use it. Without it a deleted Series reads every row of every kind
// it may own (ADR-0025, part 4: no whole-table read for one change).
func TestADeletedOwnersObjectsAreLookedUp(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	for _, sch := range st.Schemas().Sorted() {
		t.Run(sch.GVK.Kind, func(t *testing.T) {
			var def string
			require.NoError(t, st.DB().QueryRowContext(t.Context(),
				`SELECT indexdef FROM pg_indexes WHERE schemaname = 'library' AND tablename = $1 AND indexname = $2`,
				sch.Table, sch.OwnersIndexName()).Scan(&def), "the migration made no owners index for the kind")
			assert.Contains(t, def, "jsonb_path_ops")

			tx, err := st.DB().BeginTx(t.Context(), nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			// An empty table is read whole whatever its indexes; with that
			// plan priced out, the planner shows whether it can use the
			// index at all.
			_, err = tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan = off`)
			require.NoError(t, err)
			// The statement holds the condition, and the condition alone is
			// what the index answers: in one namespace, as talos is, the
			// namespace narrows nothing.
			require.Contains(t, readwrite.OwnedBySQL(sch), readwrite.OwnedByCond)
			cond := strings.ReplaceAll(readwrite.OwnedByCond, "$1", `'[{"uid": "0f0e0d0c"}]'`)
			rows, err := tx.QueryContext(t.Context(), `EXPLAIN SELECT t.namespace, t.name FROM library.`+sch.Table+` t WHERE `+cond)
			require.NoError(t, err)
			defer func() { _ = rows.Close() }()
			var plan []string
			for rows.Next() {
				var line string
				require.NoError(t, rows.Scan(&line))
				plan = append(plan, line)
			}
			require.NoError(t, rows.Err())
			assert.Contains(t, strings.Join(plan, "\n"), sch.OwnersIndexName(), "the collector's condition is not the index's expression")
		})
	}
}
