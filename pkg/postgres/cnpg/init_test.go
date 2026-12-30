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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// scripted is a database whose schema comes as init SQL: a script the
// declarer keeps, one in a ConfigMap and one in a Secret that others keep,
// beside a reference the file's own Cluster spec already states.
const scripted = `
labels: {app.kubernetes.io/instance: media}
cluster:
  metadata: {name: app-db}
  spec:
    instances: 1
    storage: {size: 1Gi}
    bootstrap:
      initdb:
        database: app
        owner: app
        postInitApplicationSQLRefs:
          configMapRefs:
          - {name: own-sql, key: own.sql}
needs:
- database: app
  owner: app
  schemas: [app]
  init:
  - {key: schema.sql, sql: "CREATE TABLE app.t (id bigint);\n"}
  - {configMap: others-sql, key: init.sql}
  - {secret: seed, key: seed.sql}
`

func initRefs(t *testing.T, s cnpg.Settled) any {
	t.Helper()
	cluster := spec(t, s, cnpg.KindCluster, "app-db")
	initdb := cluster["bootstrap"].(map[string]any)["initdb"].(map[string]any)
	return initdb["postInitApplicationSQLRefs"]
}

// A Cluster the declaration makes creates its database with the needs' init
// SQL in it, as CloudNativePG's own postInitApplicationSQLRefs: what the
// file's bootstrap lists first, then each script in the need's order, a
// Secret's among the Secrets. A script the declarer keeps is in a ConfigMap
// named for the Cluster and the database, and is run as the database's
// owner.
func TestAClusterTheDeclarationMakesIsGivenItsInitSQL(t *testing.T) {
	s := first(t, parse(t, scripted))

	assert.Equal(t, map[string]any{
		"configMapRefs": []any{
			map[string]any{"name": "own-sql", "key": "own.sql"},
			map[string]any{"name": "app-db-app-init-sql", "key": "schema.sql"},
			map[string]any{"name": "others-sql", "key": "init.sql"},
		},
		"secretRefs": []any{
			map[string]any{"name": "seed", "key": "seed.sql"},
		},
	}, initRefs(t, s))

	assert.Equal(t, map[string]map[string]string{
		"app-db-app-init-sql": {"schema.sql": "SET ROLE \"app\";\nCREATE TABLE app.t (id bigint);\nRESET ROLE;\n"},
	}, s.Scripts, "only the script the declarer keeps is the declarer's to write")

	objs := s.Objects("ns")
	require.Equal(t, cnpg.KindConfigMap, objs[0].GetKind(), "the script is there before the Cluster that reads it")
	assert.Equal(t, "app-db-app-init-sql", objs[0].GetName())
	assert.Equal(t, map[string]string{"app.kubernetes.io/instance": "media"}, objs[0].GetLabels())
	assert.Equal(t, map[string]any{"schema.sql": "SET ROLE \"app\";\nCREATE TABLE app.t (id bigint);\nRESET ROLE;\n"}, objs[0].Object["data"])
	assert.Equal(t, cnpg.KindCluster, objs[1].GetKind())
}

// CloudNativePG runs init SQL when it creates a database and never again,
// so a Cluster that is there is told nothing new: one made without the
// scripts is given none (the code makes its schema, as it did), and one made
// with them keeps them, every later apply stating what the first did.
func TestAClusterThatIsThereKeepsTheInitSQLItWasMadeWith(t *testing.T) {
	d := parse(t, scripted)
	made := spec(t, first(t, d), cnpg.KindCluster, "app-db")

	t.Run("made with them", func(t *testing.T) {
		s, err := d.Settle(cnpg.Live{Cluster: made})
		require.NoError(t, err)
		assert.Equal(t, initRefs(t, first(t, d)), initRefs(t, s))
		assert.Equal(t, first(t, d).Scripts, s.Scripts, "its script is kept as this build writes it")
		assert.NotContains(t, strings.Join(s.Notes, "\n"), "init SQL")
	})
	t.Run("made without them", func(t *testing.T) {
		earlier := map[string]any{"bootstrap": map[string]any{"initdb": map[string]any{
			"database": "app", "owner": "app",
			"postInitApplicationSQLRefs": map[string]any{"configMapRefs": []any{map[string]any{"name": "own-sql", "key": "own.sql"}}},
		}}}
		s, err := d.Settle(cnpg.Live{Cluster: earlier})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{
			"configMapRefs": []any{map[string]any{"name": "own-sql", "key": "own.sql"}},
		}, initRefs(t, s), "what the file's own spec states is the file's, as ever")
		assert.Empty(t, s.Scripts)
		assert.Contains(t, strings.Join(s.Notes, "\n"),
			"database app: Cluster app-db was made without its init SQL (app-db-app-init-sql/schema.sql, others-sql/init.sql, seed/seed.sql), which is not run now")
	})
	t.Run("made with one of them", func(t *testing.T) {
		earlier := map[string]any{"bootstrap": map[string]any{"initdb": map[string]any{
			"database": "app", "owner": "app",
			"postInitApplicationSQLRefs": map[string]any{"configMapRefs": []any{map[string]any{"name": "app-db-app-init-sql", "key": "schema.sql"}}},
		}}}
		s, err := d.Settle(cnpg.Live{Cluster: earlier})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{
			"configMapRefs": []any{
				map[string]any{"name": "own-sql", "key": "own.sql"},
				map[string]any{"name": "app-db-app-init-sql", "key": "schema.sql"},
			},
		}, initRefs(t, s))
		assert.Len(t, s.Scripts, 1)
	})
}

// Init SQL runs in the one database a Cluster is initialised with. Where
// that is not the need's, or the Cluster is not the declaration's to make,
// there is nothing to hang it on: the declaration says so and goes on, and
// the code makes its schema.
func TestInitSQLThatCannotRunIsSaidAndLeftOut(t *testing.T) {
	for name, tc := range map[string]struct{ doc, says string }{
		"a Cluster that is somebody else's": {
			doc: `
cluster:
  metadata: {name: shared}
needs:
- database: app
  owner: app
  init: [{key: schema.sql, sql: "SELECT 1;"}]
`,
			says: "database app: its init SQL is not run, since Cluster shared is not this declaration's to make",
		},
		"a Cluster initialised with another database": {
			doc: `
cluster:
  metadata: {name: app-db}
  spec:
    instances: 1
    bootstrap: {initdb: {database: other, owner: other}}
needs:
- database: app
  owner: app
  init: [{key: schema.sql, sql: "SELECT 1;"}]
`,
			says: "database app: its init SQL is not run, since Cluster app-db is not initialised with that database",
		},
		"a Cluster restored from a backup": {
			doc: `
cluster:
  metadata: {name: app-db}
  spec:
    instances: 1
    bootstrap: {recovery: {source: origin}}
needs:
- database: app
  owner: app
  init: [{key: schema.sql, sql: "SELECT 1;"}]
`,
			says: "database app: its init SQL is not run, since Cluster app-db is not initialised with that database",
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := first(t, parse(t, tc.doc))
			assert.Contains(t, strings.Join(s.Notes, "\n"), tc.says)
			assert.Empty(t, s.Scripts)
			for _, obj := range s.Objects("ns") {
				assert.NotEqual(t, cnpg.KindConfigMap, obj.GetKind())
				assert.NotContains(t, obj.Object["spec"], "postInitApplicationSQLRefs")
			}
		})
	}
}

// A Cluster with no bootstrap of its own is initialised with the first
// need's database, and so with that need's init SQL.
func TestTheFirstNeedsInitSQLGoesWithTheBootstrapItIsGiven(t *testing.T) {
	s := first(t, parse(t, `
cluster:
  metadata: {name: app-db}
  spec: {instances: 1}
needs:
- database: app
  owner: app
  init: [{key: schema.sql, sql: "SELECT 1;"}]
`))
	assert.Equal(t, map[string]any{"initdb": map[string]any{
		"database": "app", "owner": "app",
		"postInitApplicationSQLRefs": map[string]any{
			"configMapRefs": []any{map[string]any{"name": "app-db-app-init-sql", "key": "schema.sql"}},
		},
	}}, spec(t, s, cnpg.KindCluster, "app-db")["bootstrap"])
}

func TestAScriptIsOneThingUnderAKey(t *testing.T) {
	for name, tc := range map[string]struct{ init, says string }{
		"no key":          {`{sql: "SELECT 1;"}`, "the need of database app: init[0]: key is empty"},
		"nothing to run":  {`{key: a.sql}`, "the need of database app: init[0]: one of sql, configMap and secret is needed, and only one"},
		"two things":      {`{key: a.sql, sql: "SELECT 1;", configMap: other}`, "one of sql, configMap and secret is needed, and only one"},
		"a ConfigMap and": {`{key: a.sql, secret: s, configMap: other}`, "one of sql, configMap and secret is needed, and only one"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(t, `
cluster:
  metadata: {name: app-db}
  spec: {instances: 1}
needs:
- database: app
  owner: app
  init: [`+tc.init+`]
`).Settle(cnpg.Live{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.says)
		})
	}
}
