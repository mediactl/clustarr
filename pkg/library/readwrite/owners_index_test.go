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
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestADeletedOwnersObjectsAreLookedUp holds the two halves of collecting
// for one deleted owner together, under each storage: the migration makes
// an index over the owners each object of each kind names, and the
// statement the collector sends is planned through it. Without it a deleted
// Series reads every row of every kind it may own (ADR-0025, part 4: no
// whole-table read for one change).
func TestADeletedOwnersObjectsAreLookedUp(t *testing.T) {
	for _, storage := range []library.Storage{library.StorageJSON, library.StorageNative} {
		st := librarytest.Start(t).StoreWith(t, library.Options{Storage: storage})
		for _, sch := range st.Schemas().Sorted() {
			t.Run(fmt.Sprintf("%q/%s", storage, sch.GVK.Kind), func(t *testing.T) {
				index := sch.OwnersIndexName()
				if storage == library.StorageNative {
					l, err := sch.Layout()
					require.NoError(t, err)
					index = l.Parent.Name + "__owner_references_owner"
				}
				var def string
				require.NoError(t, st.DB().QueryRowContext(t.Context(),
					`SELECT indexdef FROM pg_indexes WHERE schemaname = 'library' AND indexname = $1`, index).Scan(&def),
					"the migration made no owners index for the kind")

				tx, err := st.DB().BeginTx(t.Context(), nil)
				require.NoError(t, err)
				defer func() { _ = tx.Rollback() }()
				// An empty table is read whole whatever its indexes; with that
				// plan priced out, the planner shows whether it can use the
				// index at all.
				_, err = tx.ExecContext(t.Context(), `SET LOCAL enable_seqscan = off`)
				require.NoError(t, err)
				// The statement holds the lookup, and the lookup alone is
				// what the index answers: in one namespace, as talos is, the
				// namespace narrows nothing.
				query, err := library.OwnedBySQL(sch, storage)
				require.NoError(t, err)
				table, cond, err := library.OwnedByLookup(sch, storage)
				require.NoError(t, err)
				require.Contains(t, query, "FROM "+table)
				require.Contains(t, query, cond)
				rows, err := tx.QueryContext(t.Context(), `EXPLAIN SELECT 1 FROM `+table+` WHERE `+cond, `[{"uid": "0f0e0d0c-0000-4000-8000-000000000000"}]`)
				require.NoError(t, err)
				defer func() { _ = rows.Close() }()
				var plan []string
				for rows.Next() {
					var line string
					require.NoError(t, rows.Scan(&line))
					plan = append(plan, line)
				}
				require.NoError(t, rows.Err())
				assert.Contains(t, strings.Join(plan, "\n"), index, "the collector's statement is not planned through the owners index")
			})
		}
	}
}
