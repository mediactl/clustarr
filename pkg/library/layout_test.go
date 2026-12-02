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

package library_test

import (
	"database/sql"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

var updateLayout = flag.Bool("layout.update", false, "rewrite pkg/library/schemas/ddl from the layouts")

// TestEveryKindHasALayout: each library kind's layout builds from its
// schema, and its DDL is the golden file beside the schemas, so every
// change to a kind's tables shows in review (the native-columns design,
// §2.1). -layout.update rewrites the goldens.
func TestEveryKindHasALayout(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	for _, sch := range schemas.Sorted() {
		t.Run(sch.GVK.Kind, func(t *testing.T) {
			l, err := sch.Layout()
			require.NoError(t, err)
			got := strings.Join(l.DDL(), ";\n\n") + ";\n"
			file := filepath.Join("schemas", "ddl", sch.Table+".sql")
			if *updateLayout {
				require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
				require.NoError(t, os.WriteFile(file, []byte(got), 0o644))
			}
			want, err := os.ReadFile(file)
			require.NoError(t, err, "no golden layout: run with -layout.update")
			assert.Equal(t, string(want), got, "the layout changed: review it and run with -layout.update")
		})
	}
}

// TestTheLayoutsDDLRunsOnPostgres: every kind's DDL, run on an empty
// database, makes its tables and indexes, and runs again unchanged (each
// statement is IF NOT EXISTS).
func TestTheLayoutsDDLRunsOnPostgres(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	db, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.ExecContext(t.Context(), `CREATE SCHEMA library`)
	require.NoError(t, err)
	schemas, err := library.Embedded()
	require.NoError(t, err)
	for range 2 {
		for _, sch := range schemas.Sorted() {
			l, err := sch.Layout()
			require.NoError(t, err)
			for _, stmt := range l.DDL() {
				_, err := db.ExecContext(t.Context(), stmt)
				require.NoError(t, err, "%s: %s", sch.GVK.Kind, stmt)
			}
		}
	}
	var tables int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'library'`).Scan(&tables))
	assert.Equal(t, 75, tables, "the six kinds' tables")
}

// TestColumnNamesAreUniqueAndFit: within a table no column name repeats,
// and no name -- of a column, a table or an index -- passes Postgres's 63
// bytes.
func TestColumnNamesAreUniqueAndFit(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	for _, sch := range schemas.Sorted() {
		l, err := sch.Layout()
		require.NoError(t, err)
		for _, tbl := range l.Tables() {
			assert.LessOrEqual(t, len(tbl.Name), 63, "table %s", tbl.Name)
			seen := map[string]string{}
			for _, c := range tbl.Columns {
				assert.LessOrEqual(t, len(c.Name), 63, "%s.%s", tbl.Name, c.Name)
				if prev, dup := seen[c.Name]; dup {
					t.Errorf("%s: column %s is both %q and %q", tbl.Name, c.Name, prev, c.Path)
				}
				seen[c.Name] = c.Path
			}
		}
	}
}

// TestSharedColumnsCarryHolders: every column the ownership table shares
// has its holders column beside it.
func TestSharedColumnsCarryHolders(t *testing.T) {
	schemas, err := library.Embedded()
	require.NoError(t, err)
	want := map[string][]string{
		"MediaFile": {"spec.path", "spec.sizeBytes", "spec.modTime", "spec.original"},
		"Episode":   {"spec.monitored"},
	}
	for _, sch := range schemas.Sorted() {
		l, err := sch.Layout()
		require.NoError(t, err)
		var got []string
		for _, c := range l.Parent.Columns {
			if c.Role == library.RoleHolders {
				got = append(got, c.Path)
			}
		}
		assert.ElementsMatch(t, want[sch.GVK.Kind], got, sch.GVK.Kind)
	}
}

// TestTheLayoutRefusesWhatItCannotMap: a construct with no column of its
// own -- a number, a free-form object, an embedded resource, a list or map
// inside a map -- refuses the layout, naming its path.
func TestTheLayoutRefusesWhatItCannotMap(t *testing.T) {
	for name, prop := range map[string]string{
		"a number":            "type: number",
		"a free-form object":  "type: object\n                x-kubernetes-preserve-unknown-fields: true",
		"an embedded object":  "type: object\n                x-kubernetes-embedded-resource: true\n                x-kubernetes-preserve-unknown-fields: true",
		"a list inside a map": "type: object\n                additionalProperties:\n                  type: array\n                  items:\n                    type: string",
		// A read fills a defaulted column's NULL with the default, so a
		// null the field takes could not be told apart.
		"a nullable defaulted field": "type: string\n                nullable: true\n                default: a",
	} {
		t.Run(name, func(t *testing.T) {
			sch, err := library.NewSchema([]byte(testCRD(prop)))
			require.NoError(t, err)
			_, err = sch.Layout()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "spec.odd")
		})
	}
}

func testCRD(oddProp string) string {
	return `apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: widgets.catalog.clustarr.io
spec:
  group: catalog.clustarr.io
  names:
    kind: Widget
    listKind: WidgetList
    plural: widgets
    singular: widget
  scope: Namespaced
  versions:
  - name: v1alpha1
    served: true
    storage: true
    subresources:
      status: {}
    schema:
      openAPIV3Schema:
        type: object
        properties:
          apiVersion:
            type: string
          kind:
            type: string
          metadata:
            type: object
          spec:
            type: object
            properties:
              odd:
                ` + oddProp + `
          status:
            type: object
`
}
