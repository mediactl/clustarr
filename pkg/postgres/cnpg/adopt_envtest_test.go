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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// earlier applies d's Cluster the way an installer did before the
// declaration was the install's, and gives it a primary.
func (a api) earlier(t *testing.T, c cnpg.Client, d cnpg.Declaration) {
	t.Helper()
	cluster := first(t, d).Objects(c.Namespace)[0]
	require.Equal(t, cnpg.KindCluster, cluster.GetKind())
	_, err := a.objects.Resource(gvrCluster).Namespace(c.Namespace).Apply(context.Background(), cluster.GetName(), cluster,
		metav1.ApplyOptions{FieldManager: "helm", Force: true})
	require.NoError(t, err)
	a.serving(t, c.Namespace, cluster.GetName())
}

func (a api) absent(t *testing.T, kind string, ns, name string) {
	t.Helper()
	gvr := resourceOf(&unstructured.Unstructured{Object: map[string]any{"kind": kind}})
	_, err := a.objects.Resource(gvr).Namespace(ns).Get(context.Background(), name, metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "%s %s is not there (%v)", kind, name, err)
}

const adopting = `
cluster:
  metadata: {name: clustarr-postgres}
  spec: {instances: 1, storage: {size: 1Gi}}
roles:
- spec:
    name: reader
`

// An install whose database and roles were made by statements (the
// bootstrap's, the application's own, a person's) is declared where it
// stands: each gets an object, and no object says anything of it that was
// not already so.
func TestDeclareAdoptsWhatPostgresHoldsAndChangesNothing(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "adopt-held")
	pg := newServer(t)
	c.Postgres = pg.connect
	ctx := context.Background()

	pg.run(t, "",
		`CREATE ROLE owner LOGIN`,
		`CREATE ROLE reader LOGIN CREATEDB CONNECTION LIMIT 7 VALID UNTIL '2031-01-02 03:04:05+00' IN ROLE pg_read_all_data, pg_monitor`,
		`COMMENT ON ROLE reader IS 'reads the reports'`,
		`ALTER DATABASE `+pg.database+` OWNER TO owner`,
		`CREATE SCHEMA library AUTHORIZATION reader`,
	)
	// The code's need, as it would make a database of its own: its role
	// owning everything, and an extension in one of its schemas.
	d := parse(t, adopting).With(cnpg.Need{
		Database: pg.database, Owner: "clustarr",
		Schemas:    []string{"library", "livetv"},
		Extensions: []cnpg.Extension{{Name: "plpgsql", Schema: "library"}},
	})
	a.earlier(t, c, d)

	settled, err := c.Declare(ctx, d)
	require.NoError(t, err)

	role := a.get(t, gvrRole, c.Namespace, "clustarr-postgres-reader")
	assert.Equal(t, map[string]any{
		"cluster":                   map[string]any{"name": "clustarr-postgres"},
		"name":                      "reader",
		"ensure":                    "present",
		"databaseRoleReclaimPolicy": "retain",
		"login":                     true,
		"superuser":                 false,
		"createdb":                  true,
		"createrole":                false,
		"inherit":                   true,
		"replication":               false,
		"bypassrls":                 false,
		"connectionLimit":           int64(7),
		"inRoles":                   []any{"pg_monitor", "pg_read_all_data"},
		"validUntil":                "2031-01-02T03:04:05Z",
		"comment":                   "reads the reports",
	}, role.Object["spec"], "the role as PostgreSQL had it: the file stated its name alone")
	assert.Equal(t, map[string]string{"clustarr-postgres-adopted": "Apply", "clustarr-postgres": "Apply"}, managers(role),
		"what the role had is recorded under a manager of its own, so the declaration's later applies do not release it")

	object := cnpg.ObjectName("clustarr-postgres", pg.database)
	db := a.get(t, gvrDatabase, c.Namespace, object)
	owner, _, _ := unstructured.NestedString(db.Object, "spec", "owner")
	assert.Equal(t, "owner", owner, "the database stays with the owner it has")
	schemas, _, _ := unstructured.NestedSlice(db.Object, "spec", "schemas")
	assert.Equal(t, []any{
		map[string]any{"name": "library", "owner": "reader", "ensure": "present"},
		map[string]any{"name": "livetv", "owner": "clustarr", "ensure": "present"},
	}, schemas, "a schema that is there keeps its owner; one that is missing is the need's")
	extensions, _, _ := unstructured.NestedSlice(db.Object, "spec", "extensions")
	assert.Equal(t, []any{map[string]any{"name": "plpgsql", "schema": "pg_catalog", "ensure": "present"}}, extensions,
		"an extension that is installed stays in the schema it is in")
	policy, _, _ := unstructured.NestedString(db.Object, "spec", "databaseReclaimPolicy")
	assert.Equal(t, "retain", policy, "deleting the object would leave the database")

	assert.Len(t, settled.Adopted, 1)
	assert.Contains(t, settled.Notes, "database "+pg.database+" exists with no Database of its own: "+object+" adopts it")

	// Every later start: the objects are there, nothing is adopted, and
	// the declaration writes nothing.
	before := role.GetResourceVersion()
	again, err := c.Declare(ctx, d)
	require.NoError(t, err)
	assert.Empty(t, again.Adopted)
	role = a.get(t, gvrRole, c.Namespace, "clustarr-postgres-reader")
	assert.Equal(t, before, role.GetResourceVersion(), "the same declaration is no write")
	assert.Equal(t, db.GetResourceVersion(), a.get(t, gvrDatabase, c.Namespace, object).GetResourceVersion())

	// What the file comes to state is done, and only that.
	d.Roles[0].Spec["login"] = false
	_, err = c.Declare(ctx, d)
	require.NoError(t, err)
	role = a.get(t, gvrRole, c.Namespace, "clustarr-postgres-reader")
	login, _, _ := unstructured.NestedBool(role.Object, "spec", "login")
	assert.False(t, login, "the declaration is the say on what it states")
	limit, _, _ := unstructured.NestedInt64(role.Object, "spec", "connectionLimit")
	assert.EqualValues(t, 7, limit, "and leaves what it does not")
}

func TestDeclareOverAClusterItCannotAskWritesNothing(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "adopt-unasked")
	d := parse(t, adopting).With(need)
	a.earlier(t, c, d)

	err := declare(context.Background(), c, d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Cluster clustarr-postgres was there before this declaration, and the client reaches no PostgreSQL to ask what it holds")
	a.absent(t, cnpg.KindDatabaseRole, c.Namespace, "clustarr-postgres-reader")
	a.absent(t, cnpg.KindDatabase, c.Namespace, "clustarr-postgres-clustarr")
}

func TestDeclareThatWouldDropWhatItAdoptsWritesNothing(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "adopt-drop")
	pg := newServer(t)
	c.Postgres = pg.connect
	d := parse(t, adopting)
	d.Roles = nil
	d.Databases = []cnpg.Object{{Spec: map[string]any{"name": pg.database, "owner": "postgres", "ensure": "absent"}}}
	a.earlier(t, c, d)

	err := declare(context.Background(), c, d)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the object that adopts it may drop nothing")
	a.absent(t, cnpg.KindDatabase, c.Namespace, cnpg.ObjectName("clustarr-postgres", pg.database))
}

// A Database somebody applied under a name of their own is the object the
// declaration is applied to: the operator applies one object for a database
// and refuses a second.
func TestDeclareUsesTheObjectThatDeclaresADatabaseAlready(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "adopt-object")
	ctx := context.Background()
	theirs := func(name, cluster string) {
		t.Helper()
		obj := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": cnpg.Group + "/" + cnpg.Version, "kind": cnpg.KindDatabase,
			"metadata": map[string]any{"name": name, "namespace": c.Namespace},
			"spec":     map[string]any{"name": "seaweedfs", "owner": "seaweedfs", "cluster": map[string]any{"name": cluster}},
		}}
		_, err := a.objects.Resource(gvrDatabase).Namespace(c.Namespace).Apply(ctx, name, obj, metav1.ApplyOptions{FieldManager: "kubectl"})
		require.NoError(t, err)
	}
	theirs("made-by-hand", "clustarr-postgres")
	theirs("another-clusters", "another")

	// The file names an object of its own for the database: a second one.
	err := declare(ctx, c, parse(t, whole).With(need))
	require.Error(t, err)
	assert.Contains(t, err.Error(), `database "seaweedfs": Database made-by-hand declares it already, and the operator refuses a second one (clustarr-seaweedfs)`)
	a.absent(t, cnpg.KindCluster, c.Namespace, "clustarr-postgres")

	// Naming none, it is declared on the object that is there.
	d := parse(t, whole).With(need)
	for i := range d.Databases {
		d.Databases[i].Metadata.Name = ""
	}
	require.NoError(t, declare(ctx, c, d))
	got := a.get(t, gvrDatabase, c.Namespace, "made-by-hand")
	assert.Equal(t, map[string]string{"kubectl": "Apply", "clustarr-postgres": "Apply"}, managers(got))
	encoding, _, _ := unstructured.NestedString(got.Object, "spec", "encoding")
	assert.Equal(t, "UTF8", encoding, "the declaration's spec is on it")
	a.absent(t, cnpg.KindDatabase, c.Namespace, "clustarr-seaweedfs")
	a.absent(t, cnpg.KindDatabase, c.Namespace, "clustarr-postgres-seaweedfs")
	other := a.get(t, gvrDatabase, c.Namespace, "another-clusters")
	assert.Equal(t, map[string]string{"kubectl": "Apply"}, managers(other), "another Cluster's database of the same name is not this one's")
}
