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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/mediactl/clustarr/pkg/iptv/tables"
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

	assert.ElementsMatch(t, made, managerNeed("clustarr", "clustarr").Schemas)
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
	assert.YAMLEq(t, `
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata:
  name: clustarr-postgres
  namespace: media
spec:
  instances: 1
  storage:
    size: 5Gi
  bootstrap:
    initdb:
      database: clustarr
      owner: clustarr
`, firstDocument(t, out))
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

// firstDocument is the first YAML document of out.
func firstDocument(t *testing.T, out string) string {
	t.Helper()
	docs := bytes.Split([]byte(out), []byte("---\n"))
	require.GreaterOrEqual(t, len(docs), 2, "render prints each resource after a document start: %q", out)
	return string(docs[1])
}
