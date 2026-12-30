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

package manager

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/yaml"

	"github.com/mediactl/clustarr/pkg/iptv/tables"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/librarytest"
)

// The manager declares the schemas its migrations write (ADR-0033), so a
// migration that starts writing another must be declared too: the two
// migrations are run on an empty database, and what they made is what
// managerNeed names.
func TestTheManagerDeclaresEverySchemaItsMigrationsMake(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	require.NoError(t, tables.Migrate(t.Context(), st.DB(), ""))

	rows, err := st.DB().QueryContext(t.Context(),
		`SELECT nspname FROM pg_namespace
		  WHERE nspname !~ '^pg_' AND nspname NOT IN ('information_schema', 'public')
		  ORDER BY nspname`)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var made []string
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		made = append(made, name)
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, made, "the migrations made no schema: this test is not reading what it thinks it is")

	need, err := managerNeed("clustarr", "clustarr")
	require.NoError(t, err)
	assert.ElementsMatch(t, made, need.Schemas)
}

// The manager's schema reaches a new install as init SQL (ADR-0033): what
// `manager postgres` puts in the ConfigMap the Cluster's bootstrap names is
// run the way CloudNativePG runs it -- each file one batch, as the
// superuser, in the database it has just made for the owner -- and the
// database is then the one the manager's own start would have made, object
// for object and owner for owner. A manager started on it with
// --postgres-init-sql sends it no schema: an index dropped beforehand stays
// dropped, where a start without the switch makes it again.
func TestTheManagersInitSQLMakesTheDatabaseItsStartMakes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "postgres.yaml")
	require.NoError(t, os.WriteFile(file, []byte("cluster:\n  metadata: {name: clustarr-postgres}\n  spec: {instances: 1}\n"), 0o600))
	out, err := postgresCommand(t, "render", "--file", file, "--namespace", "media")
	require.NoError(t, err)

	// What the Cluster is told to run, in its order, from where it is told
	// to read it.
	cluster := document(t, out, cnpg.KindCluster)
	refs, _, err := unstructured.NestedSlice(cluster, "spec", "bootstrap", "initdb", "postInitApplicationSQLRefs", "configMapRefs")
	require.NoError(t, err)
	require.Equal(t, []any{
		map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "library.sql"},
		map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "livetv.sql"},
	}, refs)
	kept := document(t, out, cnpg.KindConfigMap)
	require.Equal(t, "clustarr-postgres-clustarr-init-sql", kept["metadata"].(map[string]any)["name"])
	files, _, err := unstructured.NestedStringMap(kept, "data")
	require.NoError(t, err)

	pg := librarytest.Start(t)
	admin, err := sql.Open("pgx", pg.DSN(t))
	require.NoError(t, err)
	defer func() { _ = admin.Close() }()
	_, err = admin.ExecContext(t.Context(), `CREATE ROLE clustarr LOGIN PASSWORD 'clustarr'`)
	require.NoError(t, err)
	// database is an empty database owned by clustarr, as the superuser
	// and as clustarr reach it.
	database := func() (super *sql.DB, own string) {
		dsn := pg.DSN(t)
		super, err := sql.Open("pgx", dsn)
		require.NoError(t, err)
		t.Cleanup(func() { _ = super.Close() })
		_, err = super.ExecContext(t.Context(), `DO $$ BEGIN EXECUTE format('ALTER DATABASE %I OWNER TO clustarr', current_database()); END $$`)
		require.NoError(t, err)
		return super, strings.Replace(dsn, "postgres:postgres@", "clustarr:clustarr@", 1)
	}
	start := func(dsn string, scripted bool) {
		st, err := library.Open(t.Context(), dsn, library.Options{Migrate: true, Scripted: scripted})
		require.NoError(t, err)
		defer func() { _ = st.Close() }()
		migrate := tables.Migrate
		if scripted {
			migrate = tables.Scripted
		}
		require.NoError(t, migrate(t.Context(), st.DB(), ""))
	}
	schemas := []string{library.PostgresSchema, tables.PostgresSchema}

	initialised, initialisedDSN := database()
	for _, ref := range refs {
		key := ref.(map[string]any)["key"].(string)
		require.NotEmpty(t, files[key], "the ConfigMap has the key the Cluster names: %s", key)
		_, err := initialised.ExecContext(t.Context(), files[key])
		require.NoError(t, err, key)
	}
	migrated, migratedDSN := database()
	start(migratedDSN, false)

	want := librarytest.Catalog(t, migrated, schemas...)
	require.Greater(t, len(want), 100, "the catalog of a migrated database is not being read")
	assert.Equal(t, want, librarytest.Catalog(t, initialised, schemas...))
	for _, line := range want {
		if strings.HasPrefix(line, "relation ") || strings.HasPrefix(line, "schema ") || strings.HasPrefix(line, "function ") {
			require.Contains(t, line, " owner=clustarr", "the manager's role owns what its start makes")
		}
	}

	dropped := []string{"library.progress_audited", "livetv.programme_window"}
	there := func() []bool {
		out := make([]bool, len(dropped))
		for i, index := range dropped {
			require.NoError(t, initialised.QueryRowContext(t.Context(), `SELECT to_regclass($1) IS NOT NULL`, index).Scan(&out[i]))
		}
		return out
	}
	require.Equal(t, []bool{true, true}, there(), "the indexes this test drops are the schema's")
	for _, index := range dropped {
		_, err := initialised.ExecContext(t.Context(), `DROP INDEX `+index)
		require.NoError(t, err)
	}
	start(initialisedDSN, true)
	assert.Equal(t, []bool{false, false}, there(), "a start with --postgres-init-sql sent the schema to a database that came with it")
	start(initialisedDSN, false)
	assert.Equal(t, []bool{true, true}, there(), "a start without it migrates, as it always did")
}

// postgresCommand runs `manager postgres <args>` and answers what it
// printed.
func postgresCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCommandWith(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(append([]string{"postgres"}, args...))
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestPostgresRenderPrintsTheFilesDeclarationWithTheManagersOwnDatabase(t *testing.T) {
	file := filepath.Join(t.TempDir(), "postgres.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`
cluster:
  metadata:
    name: clustarr-postgres
  spec:
    instances: 1
    storage:
      size: 5Gi
`), 0o600))

	out, err := postgresCommand(t, "render", "--file", file, "--namespace", "media")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1",
		"kind":       "Cluster",
		"metadata":   map[string]any{"name": "clustarr-postgres", "namespace": "media"},
		"spec": map[string]any{
			"instances": int64(1),
			"storage":   map[string]any{"size": "5Gi"},
			"bootstrap": map[string]any{"initdb": map[string]any{
				"database": "clustarr",
				"owner":    "clustarr",
				"postInitApplicationSQLRefs": map[string]any{"configMapRefs": []any{
					map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "library.sql"},
					map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "livetv.sql"},
				}},
			}},
		},
	}, document(t, out, cnpg.KindCluster))
	assert.Contains(t, out, "kind: Database")
	assert.Contains(t, out, "name: clustarr-postgres-clustarr")
	assert.Contains(t, out, "- ensure: present\n    name: library\n    owner: clustarr")
	assert.Contains(t, out, "- ensure: present\n    name: livetv\n    owner: clustarr")

	// Another database and owner: an install whose own are not the chart's.
	out, err = postgresCommand(t, "render", "--file", file, "--namespace", "media", "--database", "media", "--owner", "app")
	require.NoError(t, err)
	assert.Contains(t, out, "database: media\n      owner: app")
	assert.Contains(t, out, "name: clustarr-postgres-media")

	// A Cluster that holds no database of the manager's (Plex's): the file
	// alone.
	out, err = postgresCommand(t, "render", "--file", file, "--namespace", "media", "--database=")
	require.NoError(t, err)
	assert.NotContains(t, out, "kind: Database")
	assert.NotContains(t, out, "bootstrap")
}

// The address a Cluster that was there before is asked by is read from the
// Secret its clients use, when it is first wanted. An address holds a
// password: nothing said about one quotes it.
func TestPostgresConnectReadsTheAddressFromTheSecret(t *testing.T) {
	dsn := librarytest.Start(t).DSN(t)
	core := fake.NewClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "app"}, Data: map[string][]byte{
			"uri": []byte(dsn), "broken": []byte("postgres://clustarr:hunter2@[::1/clustarr"),
		}},
	)

	conn, err := postgresConnect(core, "media", "app", "uri")(t.Context(), "")
	require.NoError(t, err)
	var database string
	require.NoError(t, conn.QueryRow(t.Context(), `select current_database()`).Scan(&database))
	require.NoError(t, conn.Close(t.Context()))
	assert.True(t, strings.HasSuffix(dsn, "/"+database+"?sslmode=disable"), "the database the address names")

	conn, err = postgresConnect(core, "media", "app", "uri")(t.Context(), "postgres")
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), `select current_database()`).Scan(&database))
	require.NoError(t, conn.Close(t.Context()))
	assert.Equal(t, "postgres", database, "another database of the same server")

	for name, tc := range map[string]struct{ secret, key, says string }{
		"no such Secret": {"absent", "uri", `the address in Secret absent: secrets "absent" not found`},
		"no such key":    {"app", "dsn", "the address in Secret app: it has no key dsn"},
		"no address":     {"app", "broken", "postgres: the address does not parse"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := postgresConnect(core, "media", tc.secret, tc.key)(t.Context(), "")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.says)
			assert.NotContains(t, err.Error(), "hunter2")
		})
	}
}

func TestPostgresRefusesWhatItCannotDeclare(t *testing.T) {
	dir := t.TempDir()
	write := func(name, doc string) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, []byte(doc), 0o600))
		return path
	}
	for name, tc := range map[string]struct {
		args []string
		says string
	}{
		"no file":      {[]string{"render", "--namespace", "media"}, "--file is required"},
		"no namespace": {[]string{"render", "--file", write("ok.yaml", "cluster: {metadata: {name: c}}\n"), "--namespace", ""}, "--namespace is required"},
		"a file that is not there": {
			[]string{"render", "--file", filepath.Join(dir, "absent.yaml"), "--namespace", "media"}, "read the declaration",
		},
		"a key the declaration does not have": {
			[]string{"render", "--file", write("typo.yaml", "cluster: {metadata: {name: c}}\ndatabase: []\n"), "--namespace", "media"}, "parse the declaration",
		},
		"no cluster named": {
			[]string{"render", "--file", write("nameless.yaml", "cluster: {}\n"), "--namespace", "media"}, "cluster.metadata.name is empty",
		},
		// declare refuses the same before it reaches for a cluster.
		"declare with no cluster named": {
			[]string{"declare", "--file", write("nameless2.yaml", "cluster: {}\n"), "--namespace", "media"}, "cluster.metadata.name is empty",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := postgresCommand(t, tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.says)
		})
	}
}

// document is the one resource of kind that out, what render printed,
// holds.
func document(t *testing.T, out, kind string) map[string]any {
	t.Helper()
	var found []map[string]any
	for doc := range strings.SplitSeq("\n"+out, "\n---\n") {
		if strings.TrimSpace(doc) == "" {
			continue
		}
		obj := map[string]any{}
		require.NoError(t, yaml.Unmarshal([]byte(doc), &obj), "render prints each resource after a document start")
		u := unstructured.Unstructured{Object: obj}
		if u.GetKind() == kind {
			// As the API's own decoding has it: whole numbers are int64.
			require.NoError(t, u.UnmarshalJSON(mustJSON(t, obj)))
			found = append(found, u.Object)
		}
	}
	require.Len(t, found, 1, "render prints one %s", kind)
	return found[0]
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return raw
}
