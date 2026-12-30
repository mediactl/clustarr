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

package cnpg_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// declared is a declaration that makes its Cluster, as an installer writes
// one.
const declared = `
labels:
  app.kubernetes.io/name: clustarr
cluster:
  metadata:
    name: clustarr-postgres
    labels:
      app.kubernetes.io/component: postgres
  spec:
    instances: 3
    storage:
      size: 5Gi
    postgresql:
      parameters:
        jit: "off"
roles:
- spec:
    name: clustarr_ro
    login: true
    passwordSecret:
      name: clustarr-postgres-ro
databases:
- metadata:
    name: clustarr-seaweedfs
  spec:
    name: seaweedfs
    owner: seaweedfs
secrets:
- name: clustarr-postgres-ro
  role: clustarr_ro
  database: clustarr
`

// referenced names a Cluster somebody else made.
const referenced = `
cluster:
  metadata:
    name: shared
`

func parse(t *testing.T, doc string) cnpg.Declaration {
	t.Helper()
	d, err := cnpg.Parse([]byte(doc))
	require.NoError(t, err)
	return d
}

// first is d settled over nothing: what a first install is given.
func first(t *testing.T, d cnpg.Declaration) cnpg.Settled {
	t.Helper()
	s, err := d.Settle(cnpg.Live{})
	require.NoError(t, err)
	return s
}

func byKind(objs []*unstructured.Unstructured, kind, name string) *unstructured.Unstructured {
	for _, o := range objs {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	return nil
}

func TestADeclarationWithAKeyItDoesNotHaveIsRefused(t *testing.T) {
	for name, doc := range map[string]string{
		"a misspelt top-level key": "cluster: {metadata: {name: a}}\ndatabase: []\n",
		"a key beside spec":        "cluster: {metadata: {name: a}, specs: {}}\n",
		"a key of a secret":        "cluster: {metadata: {name: a}}\nsecrets: [{name: s, role: r, db: x}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := cnpg.Parse([]byte(doc))
			assert.Error(t, err)
		})
	}
}

func TestANeedIsFoldedIntoItsDatabaseAndWhatTheFileSaysIsKept(t *testing.T) {
	need := cnpg.Need{
		Database: "clustarr", Owner: "clustarr",
		Schemas:    []string{"library", "livetv"},
		Extensions: []cnpg.Extension{{Name: "pg_trgm", Schema: "library"}, {Name: "unaccent"}},
	}

	t.Run("a Cluster the declaration makes is bootstrapped with the first need's database", func(t *testing.T) {
		d := first(t, parse(t, declared).With(need))
		assert.Equal(t, map[string]any{"initdb": map[string]any{"database": "clustarr", "owner": "clustarr"}},
			d.Cluster.Spec["bootstrap"])
		// What the file set is still there.
		assert.EqualValues(t, 3, d.Cluster.Spec["instances"])
		assert.Empty(t, d.Needs, "a settled declaration has its needs in its databases")
	})

	t.Run("a bootstrap the file gives is the file's", func(t *testing.T) {
		d := parse(t, declared)
		d.Cluster.Spec["bootstrap"] = map[string]any{"recovery": map[string]any{"source": "backup"}}
		assert.Equal(t, map[string]any{"recovery": map[string]any{"source": "backup"}}, first(t, d.With(need)).Cluster.Spec["bootstrap"])
	})

	t.Run("a Cluster that is somebody else's is given no spec", func(t *testing.T) {
		d := first(t, parse(t, referenced).With(need))
		assert.Nil(t, d.Cluster.Spec)
		assert.Nil(t, byKind(d.Objects("ns"), cnpg.KindCluster, "shared"), "a Cluster with no spec is not declared")
	})

	t.Run("the database is declared with the need's schemas and extensions", func(t *testing.T) {
		d := first(t, parse(t, declared).With(need))
		db := byKind(d.Objects("ns"), cnpg.KindDatabase, "clustarr-postgres-clustarr")
		require.NotNil(t, db, "named after the Cluster and the database")
		assert.Equal(t, map[string]any{
			"cluster": map[string]any{"name": "clustarr-postgres"},
			"name":    "clustarr",
			"owner":   "clustarr",
			"schemas": []any{
				map[string]any{"name": "library", "owner": "clustarr", "ensure": "present"},
				map[string]any{"name": "livetv", "owner": "clustarr", "ensure": "present"},
			},
			"extensions": []any{
				map[string]any{"name": "pg_trgm", "schema": "library", "ensure": "present"},
				map[string]any{"name": "unaccent", "ensure": "present"},
			},
		}, db.Object["spec"])
	})

	t.Run("what the file says of the need's database is kept", func(t *testing.T) {
		d := first(t, parse(t, `
cluster:
  metadata:
    name: clustarr-postgres
databases:
- spec:
    name: seaweedfs
    owner: seaweedfs
- spec:
    name: clustarr
    owner: somebody
    connectionLimit: 80
    schemas:
    - name: library
      owner: reader
    extensions:
    - name: pg_trgm
      schema: public
      version: "1.6"
    - name: bloom
`).With(need))
		db := byKind(d.Objects("ns"), cnpg.KindDatabase, "clustarr-postgres-clustarr")
		require.NotNil(t, db)
		assert.Equal(t, map[string]any{
			"cluster":         map[string]any{"name": "clustarr-postgres"},
			"name":            "clustarr",
			"owner":           "somebody",
			"connectionLimit": float64(80),
			"schemas": []any{
				map[string]any{"name": "library", "owner": "reader"},
				map[string]any{"name": "livetv", "owner": "clustarr", "ensure": "present"},
			},
			"extensions": []any{
				map[string]any{"name": "pg_trgm", "schema": "public", "version": "1.6"},
				map[string]any{"name": "bloom"},
				map[string]any{"name": "unaccent", "ensure": "present"},
			},
		}, db.Object["spec"])
		assert.Len(t, d.Databases, 2, "the file's entry is the one added to, not a second")
	})

	t.Run("a need the file writes is folded in after the binary's own", func(t *testing.T) {
		d := first(t, parse(t, `
cluster:
  metadata: {name: plex-db}
  spec: {instances: 1, storage: {size: 1Gi}}
needs:
- database: plex
  owner: plex
  schemas: [plex, plex_fuzzy]
  extensions:
  - {name: fuzzystrmatch, schema: plex_fuzzy}
`))
		assert.Equal(t, map[string]any{"initdb": map[string]any{"database": "plex", "owner": "plex"}}, d.Cluster.Spec["bootstrap"])
		db := byKind(d.Objects("ns"), cnpg.KindDatabase, "plex-db-plex")
		require.NotNil(t, db)
		assert.Equal(t, map[string]any{
			"cluster": map[string]any{"name": "plex-db"},
			"name":    "plex",
			"owner":   "plex",
			"schemas": []any{
				map[string]any{"name": "plex", "owner": "plex", "ensure": "present"},
				map[string]any{"name": "plex_fuzzy", "owner": "plex", "ensure": "present"},
			},
			"extensions": []any{map[string]any{"name": "fuzzystrmatch", "schema": "plex_fuzzy", "ensure": "present"}},
		}, db.Object["spec"])
	})

	t.Run("the declaration it is called on is not changed", func(t *testing.T) {
		d := parse(t, declared)
		_ = first(t, d.With(need))
		assert.NotContains(t, d.Cluster.Spec, "bootstrap")
		assert.Len(t, d.Databases, 1)
		assert.Empty(t, d.Needs)
	})
}

func TestObjectsAreTheFileAsCloudNativePGTakesIt(t *testing.T) {
	d := parse(t, declared)
	objs := first(t, d).Objects("media")
	require.Len(t, objs, 3)

	cluster := objs[0]
	assert.Equal(t, "postgresql.cnpg.io/v1", cluster.GetAPIVersion())
	assert.Equal(t, cnpg.KindCluster, cluster.GetKind())
	assert.Equal(t, "clustarr-postgres", cluster.GetName())
	assert.Equal(t, "media", cluster.GetNamespace())
	assert.Equal(t, map[string]string{
		"app.kubernetes.io/name":      "clustarr",
		"app.kubernetes.io/component": "postgres",
	}, cluster.GetLabels(), "the declaration's labels under the object's own")
	assert.Equal(t, map[string]any{
		"instances":  float64(3),
		"storage":    map[string]any{"size": "5Gi"},
		"postgresql": map[string]any{"parameters": map[string]any{"jit": "off"}},
	}, cluster.Object["spec"], "the spec as written, with nothing added")

	role := objs[1]
	assert.Equal(t, cnpg.KindDatabaseRole, role.GetKind())
	assert.Equal(t, "clustarr-postgres-clustarr-ro", role.GetName(), "a PostgreSQL name's underscore is a dash in a resource's")
	assert.Equal(t, map[string]any{
		"cluster":        map[string]any{"name": "clustarr-postgres"},
		"name":           "clustarr_ro",
		"login":          true,
		"passwordSecret": map[string]any{"name": "clustarr-postgres-ro"},
	}, role.Object["spec"])

	db := objs[2]
	assert.Equal(t, cnpg.KindDatabase, db.GetKind())
	assert.Equal(t, "clustarr-seaweedfs", db.GetName(), "the name the file gives, which is how an object made earlier is kept")
	assert.Equal(t, map[string]string{"app.kubernetes.io/name": "clustarr"}, db.GetLabels())

	// The objects are copies: changing one does not change the declaration.
	cluster.Object["spec"].(map[string]any)["instances"] = float64(1)
	assert.EqualValues(t, 3, d.Cluster.Spec["instances"])
}

func TestObjectName(t *testing.T) {
	for _, tc := range []struct{ cluster, name, want string }{
		{"clustarr-postgres", "clustarr", "clustarr-postgres-clustarr"},
		{"clustarr-postgres", "clustarr_ro", "clustarr-postgres-clustarr-ro"},
		{"c", "Mixed_Case", "c-mixed-case"},
		{"c", "_leading$", "c-leading"},
	} {
		assert.Equal(t, tc.want, cnpg.ObjectName(tc.cluster, tc.name))
	}
}

func TestSettleSaysWhatCannotBeDeclared(t *testing.T) {
	for name, tc := range map[string]struct{ doc, want string }{
		"no cluster name": {
			doc:  "cluster: {spec: {instances: 1}}\n",
			want: "cluster.metadata.name is empty",
		},
		"a role with no name": {
			doc:  "cluster: {metadata: {name: c}}\nroles: [{spec: {login: true}}]\n",
			want: "roles[0].spec.name is empty",
		},
		"a role that names a cluster of its own": {
			doc:  "cluster: {metadata: {name: c}}\nroles: [{spec: {name: r, cluster: {name: other}}}]\n",
			want: `role "r": spec.cluster`,
		},
		"a database with no owner": {
			doc:  "cluster: {metadata: {name: c}}\ndatabases: [{spec: {name: d}}]\n",
			want: `database "d": spec.owner is empty`,
		},
		"a database declared twice": {
			doc:  "cluster: {metadata: {name: c}}\ndatabases: [{spec: {name: d, owner: o}}, {metadata: {name: other}, spec: {name: d, owner: o}}]\n",
			want: `database "d" is declared twice`,
		},
		"two roles whose names make one resource name": {
			doc:  "cluster: {metadata: {name: c}}\nroles: [{spec: {name: a_b}}, {spec: {name: a-b}}]\n",
			want: `DatabaseRole "c-a-b" is declared for both role a_b and role a-b`,
		},
		"a need with no owner": {
			doc:  "cluster: {metadata: {name: c}}\nneeds: [{database: d}]\n",
			want: "needs[0]: database and owner are both needed",
		},
		"a secret for no role": {
			doc:  "cluster: {metadata: {name: c}}\nsecrets: [{name: s}]\n",
			want: "secrets[0]: name and role are both needed",
		},
		"one secret for two roles": {
			doc:  "cluster: {metadata: {name: c}}\nsecrets: [{name: s, role: a}, {name: s, role: b}]\n",
			want: `Secret "s" is declared for both role a and role b`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parse(t, tc.doc).Settle(cnpg.Live{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
	first(t, parse(t, declared))
	first(t, parse(t, referenced))
}
