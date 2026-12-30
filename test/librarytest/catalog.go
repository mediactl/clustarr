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

package librarytest

import (
	"database/sql"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

// catalogQueries each answer one line per thing a schema holds: enough of it
// that two databases with the same lines were made by the same statements.
var catalogQueries = []string{
	`SELECT 'schema ' || nspname || ' owner=' || pg_get_userbyid(nspowner) || ' comment=' || coalesce(obj_description(oid, 'pg_namespace'), '')
	   FROM pg_namespace WHERE nspname = ANY($1)`,
	`SELECT 'relation ' || n.nspname || '.' || c.relname || ' kind=' || c.relkind::text || ' owner=' || pg_get_userbyid(c.relowner)
	        || ' comment=' || coalesce(obj_description(c.oid, 'pg_class'), '')
	   FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ANY($1)`,
	`SELECT 'column ' || c.table_schema || '.' || c.table_name || '.' || c.column_name || ' ' || c.ordinal_position::text || ' ' || c.udt_name
	        || ' null=' || c.is_nullable || ' default=' || coalesce(c.column_default, '') || ' generated=' || coalesce(c.generation_expression, '')
	        || ' comment=' || coalesce(col_description((quote_ident(c.table_schema) || '.' || quote_ident(c.table_name))::regclass, c.ordinal_position), '')
	   FROM information_schema.columns c WHERE c.table_schema = ANY($1)`,
	`SELECT 'index ' || schemaname || '.' || indexname || ' ' || indexdef FROM pg_indexes WHERE schemaname = ANY($1)`,
	`SELECT 'constraint ' || n.nspname || '.' || c.conname || ' on ' || c.conrelid::regclass::text || ' ' || pg_get_constraintdef(c.oid)
	   FROM pg_constraint c JOIN pg_namespace n ON n.oid = c.connamespace WHERE n.nspname = ANY($1)`,
	`SELECT 'function ' || n.nspname || '.' || p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ') owner=' || pg_get_userbyid(p.proowner)
	        || ' comment=' || coalesce(obj_description(p.oid, 'pg_proc'), '') || ' ' || md5(pg_get_functiondef(p.oid))
	   FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname = ANY($1) AND p.prokind = 'f'`,
	`SELECT 'trigger ' || n.nspname || '.' || c.relname || ' ' || t.tgname || ' enabled=' || t.tgenabled::text || ' ' || pg_get_triggerdef(t.oid)
	   FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
	  WHERE n.nspname = ANY($1) AND NOT t.tgisinternal`,
}

// Catalog is what db holds in schemas, one sorted line per schema,
// relation, column, index, constraint, function and trigger, each with its
// definition, its owner and its comment. Two databases whose Catalog is
// equal hold the same schema: a test of a schema made two ways compares
// them.
func Catalog(tb testing.TB, db *sql.DB, schemas ...string) []string {
	tb.Helper()
	var out []string
	for _, q := range catalogQueries {
		out = append(out, catalogLines(tb, db, q, schemas)...)
	}
	slices.Sort(out)
	return out
}

func catalogLines(tb testing.TB, db *sql.DB, query string, schemas []string) []string {
	tb.Helper()
	rows, err := db.QueryContext(tb.Context(), query, schemas)
	require.NoError(tb, err, query)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		require.NoError(tb, rows.Scan(&line))
		out = append(out, line)
	}
	require.NoError(tb, rows.Err())
	return out
}
