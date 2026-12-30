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

package cnpg_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// withSchema is need with its schema as init SQL: what a binary adds to the
// file's declaration.
func withSchema(sql string) cnpg.Need {
	n := need
	n.Init = []cnpg.Script{{Key: "schema.sql", SQL: sql}}
	return n
}

func refsOf(t *testing.T, cluster *unstructured.Unstructured) []any {
	t.Helper()
	refs, _, err := unstructured.NestedSlice(cluster.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQLRefs", "configMapRefs")
	require.NoError(t, err)
	return refs
}

// A Cluster the declaration makes is applied with its init SQL referenced,
// which the operator's own schema takes, and the script is in its ConfigMap
// under the declaration's field manager. A later build's declaration finds
// the Cluster made so: it states the same reference, and keeps the script
// as it now writes it.
func TestDeclareGivesAClusterItMakesItsInitSQLAndKeepsTheScript(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-init")
	c.Postgres = newServer(t).connect
	ctx := context.Background()
	const name = "clustarr-postgres-clustarr-init-sql"

	_, err := c.Declare(ctx, parse(t, whole).With(withSchema("CREATE SCHEMA library;")))
	require.NoError(t, err)

	cm := a.get(t, gvrConfigMap, c.Namespace, name)
	data, _, _ := unstructured.NestedStringMap(cm.Object, "data")
	assert.Equal(t, map[string]string{"schema.sql": "SET ROLE \"clustarr\";\nCREATE SCHEMA library;\nRESET ROLE;\n"}, data)
	assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(cm))

	cluster := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	assert.Equal(t, []any{map[string]any{"name": name, "key": "schema.sql"}}, refsOf(t, cluster))
	made := cluster.GetGeneration()

	// The next build, over the Cluster as it now serves.
	a.serving(t, c.Namespace, "clustarr-postgres")
	_, err = c.Declare(ctx, parse(t, whole).With(withSchema("CREATE SCHEMA library;\nCREATE TABLE library.t (id bigint);")))
	require.NoError(t, err)
	cm = a.get(t, gvrConfigMap, c.Namespace, name)
	data, _, _ = unstructured.NestedStringMap(cm.Object, "data")
	assert.Equal(t, "SET ROLE \"clustarr\";\nCREATE SCHEMA library;\nCREATE TABLE library.t (id bigint);\nRESET ROLE;\n", data["schema.sql"])
	cluster = a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	assert.Equal(t, []any{map[string]any{"name": name, "key": "schema.sql"}}, refsOf(t, cluster))
	assert.Equal(t, made, cluster.GetGeneration(), "the Cluster's spec is what the first apply made it")
}

// A Cluster that was there before its init SQL was declared (the chart's, on
// an install that is being moved to declarations) is left without it:
// nothing ran, so nothing is said to have, and no script is written for a
// Cluster that would never read it.
func TestDeclareOverAClusterMadeWithoutInitSQLGivesItNone(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-init-later")
	c.Postgres = newServer(t).connect
	ctx := context.Background()

	a.earlier(t, c, parse(t, whole).With(need))
	before := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres").GetGeneration()

	s, err := c.Declare(ctx, parse(t, whole).With(withSchema("CREATE SCHEMA library;")))
	require.NoError(t, err)
	assert.Empty(t, s.Scripts)

	cluster := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	assert.Empty(t, refsOf(t, cluster))
	assert.Equal(t, before, cluster.GetGeneration(), "the Cluster is as it was")
	_, err = a.objects.Resource(gvrConfigMap).Namespace(c.Namespace).Get(ctx, "clustarr-postgres-clustarr-init-sql", metav1.GetOptions{})
	require.Error(t, err, "no script is kept for a Cluster that never reads it")
}

// CloudNativePG runs init SQL as the superuser, in one batch. A script the
// declarer keeps is the application's schema, which the application's role
// must own to alter it later: run so, what it makes is the owner's, and the
// session is the superuser's again for whatever the operator runs next.
func TestAScriptTheDeclarerKeepsMakesWhatItMakesTheOwners(t *testing.T) {
	pg := newServer(t)
	s := first(t, parse(t, `
cluster:
  metadata: {name: app-db}
  spec: {instances: 1}
needs:
- database: `+pg.database+`
  owner: Init "Owner"
  init: [{key: schema.sql, sql: "CREATE SCHEMA app;\nCREATE TABLE app.t (id bigint PRIMARY KEY);\n"}]
`))
	text := s.Scripts[cnpg.ScriptsName("app-db", pg.database)]["schema.sql"]
	require.NotEmpty(t, text)

	pg.run(t, "",
		`DROP ROLE IF EXISTS "Init ""Owner"""`,
		`CREATE ROLE "Init ""Owner"""`,
		`GRANT CREATE ON DATABASE `+pg.database+` TO "Init ""Owner"""`,
	)
	t.Cleanup(func() {
		pg.run(t, "", `DROP OWNED BY "Init ""Owner"""`)
		pg.run(t, pg.database, `DROP OWNED BY "Init ""Owner"""`)
		pg.run(t, "", `DROP ROLE "Init ""Owner"""`)
	})
	pg.run(t, pg.database, text, `CREATE TABLE public.after (id bigint)`)

	conn, err := pg.connect(context.Background(), pg.database)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	owner := func(q string) string {
		var name string
		require.NoError(t, conn.QueryRow(context.Background(), q).Scan(&name))
		return name
	}
	assert.Equal(t, `Init "Owner"`, owner(`SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = 'app'`))
	assert.Equal(t, `Init "Owner"`, owner(`SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid = 'app.t'::regclass`))
	assert.Equal(t, "postgres", owner(`SELECT pg_get_userbyid(relowner) FROM pg_class WHERE oid = 'public.after'::regclass`),
		"what runs after the script runs as the superuser again")
}
