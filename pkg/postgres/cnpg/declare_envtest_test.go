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
	"net/url"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/postgres"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
	"github.com/mediactl/clustarr/test/librarytest"
)

// The API these tests declare to is a real apiserver serving the pinned
// operator's own CustomResourceDefinitions, so a spec is held to the schema
// and the rules talos's operator has. No operator runs: where a test needs
// one it writes the status the operator would. The server a Cluster that
// was there before is asked about is a real PostgreSQL, which the test
// fills as an install's history would have.

var (
	gvrCluster  = schema.GroupVersionResource{Group: cnpg.Group, Version: cnpg.Version, Resource: "clusters"}
	gvrRole     = schema.GroupVersionResource{Group: cnpg.Group, Version: cnpg.Version, Resource: "databaseroles"}
	gvrDatabase = schema.GroupVersionResource{Group: cnpg.Group, Version: cnpg.Version, Resource: "databases"}

	gvrConfigMap = schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
)

type api struct {
	objects dynamic.Interface
	core    kubernetes.Interface
}

var (
	apiOnce sync.Once
	shared  api
)

// TestMain stops the one apiserver the envtests share.
func TestMain(m *testing.M) {
	code := m.Run()
	if stopAPI != nil {
		stopAPI()
	}
	os.Exit(code)
}

var stopAPI func()

func newAPI(t *testing.T) api {
	t.Helper()
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	apiOnce.Do(func() {
		env := &envtest.Environment{
			CRDs: slices.Concat(installtest.CloudNativePGCRDs(t, cnpg.KindCluster, cnpg.KindDatabaseRole, cnpg.KindDatabase),
				installtest.ExternalSecretsCRDs(t, cnpg.KindExternalSecret, cnpg.KindPassword),
				installtest.CertManagerCRDs(t, cnpg.KindCertificate, cnpg.KindIssuer, "CertificateRequest")),
		}
		cfg, err := env.Start()
		require.NoError(t, err, "start envtest")
		// These tests look every 20ms; a client that paced itself to
		// five requests a second would be what they time.
		cfg.QPS = -1
		stopAPI = func() { _ = env.Stop() }
		shared.objects, err = dynamic.NewForConfig(cfg)
		require.NoError(t, err)
		shared.core, err = kubernetes.NewForConfig(cfg)
		require.NoError(t, err)
	})
	require.NotNil(t, shared.objects, "the shared apiserver did not start")
	return shared
}

// namespace makes a namespace of the test's own and a Client on it.
func (a api) namespace(t *testing.T, name string) cnpg.Client {
	t.Helper()
	_, err := a.core.CoreV1().Namespaces().Create(context.Background(),
		&corev1.Namespace{Name: name}, metav1.CreateOptions{})
	require.NoError(t, err)
	return cnpg.Client{
		Objects:   a.objects,
		Secrets:   a.core.CoreV1(),
		Namespace: name,
		Manager:   "clustarr-postgres",
		Every:     20 * time.Millisecond,
	}
}

func (a api) get(t *testing.T, gvr schema.GroupVersionResource, ns, name string) *unstructured.Unstructured {
	t.Helper()
	got, err := a.objects.Resource(gvr).Namespace(ns).Get(context.Background(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return got
}

// operate writes status on the object as the operator does, for the
// object's current generation unless generation says another.
func (a api) operate(t *testing.T, gvr schema.GroupVersionResource, ns, name string, status map[string]any) {
	t.Helper()
	obj := a.get(t, gvr, ns, name)
	if _, has := status["observedGeneration"]; !has && gvr != gvrCluster {
		status["observedGeneration"] = obj.GetGeneration()
	}
	obj.Object["status"] = status
	_, err := a.objects.Resource(gvr).Namespace(ns).UpdateStatus(context.Background(), obj, metav1.UpdateOptions{FieldManager: "operator"})
	require.NoError(t, err)
}

// server is a PostgreSQL of the test's own, the way to it for a Client, and
// a way to run statements on it as its superuser. database is the empty
// database the address names.
type server struct {
	connect  cnpg.Connect
	database string
}

func newServer(t *testing.T) server {
	t.Helper()
	cfg, err := postgres.Config(librarytest.Start(t).DSN(t), "cnpg-test")
	require.NoError(t, err)
	return server{connect: cnpg.Connector(cfg), database: cfg.Database}
}

// run runs each statement in database; the empty name is the server's own.
func (s server) run(t *testing.T, database string, statements ...string) {
	t.Helper()
	conn, err := s.connect(context.Background(), database)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	for _, q := range statements {
		_, err := conn.Exec(context.Background(), q)
		require.NoError(t, err, q)
	}
}

// serving writes the status of a Cluster that has a primary.
func (a api) serving(t *testing.T, ns, name string) {
	t.Helper()
	a.operate(t, gvrCluster, ns, name, map[string]any{"currentPrimary": name + "-1", "phase": "Cluster in healthy state"})
}

func managers(obj *unstructured.Unstructured) map[string]string {
	out := map[string]string{}
	for _, mf := range obj.GetManagedFields() {
		out[mf.Manager] = string(mf.Operation)
	}
	return out
}

// whole is a declaration with every part: a Cluster as the chart renders
// talos's, a role with a password made here, the application's database
// with schemas and extensions, and a second database.
const whole = `
labels:
  app.kubernetes.io/name: clustarr
  app.kubernetes.io/instance: clustarr
cluster:
  metadata:
    name: clustarr-postgres
    labels:
      app.kubernetes.io/component: postgres
  spec:
    instances: 3
    primaryUpdateStrategy: unsupervised
    primaryUpdateMethod: switchover
    affinity:
      enablePodAntiAffinity: true
      podAntiAffinityType: required
      topologyKey: kubernetes.io/hostname
    postgresql:
      synchronous:
        method: any
        number: 1
        dataDurability: preferred
      parameters:
        shared_buffers: 512MB
        jit: "off"
    resources:
      requests:
        cpu: 50m
        memory: 768Mi
      limits:
        memory: 2Gi
    storage:
      size: 5Gi
    managed:
      roles:
      - name: seaweedfs
        ensure: present
        login: true
        connectionLimit: 40
        passwordSecret:
          name: clustarr-seaweedfs-filer-store
roles:
- spec:
    name: clustarr_ro
    login: true
    comment: reads the library
    passwordSecret:
      name: clustarr-postgres-ro
databases:
- metadata:
    name: clustarr-seaweedfs
  spec:
    name: seaweedfs
    owner: seaweedfs
    databaseReclaimPolicy: retain
    encoding: UTF8
    localeCType: C
    localeCollate: C
secrets:
- name: clustarr-seaweedfs-filer-store
  role: seaweedfs
- name: clustarr-postgres-ro
  role: clustarr_ro
  database: clustarr
`

var need = cnpg.Need{
	Database: "clustarr", Owner: "clustarr",
	Schemas:    []string{"library", "livetv"},
	Extensions: []cnpg.Extension{{Name: "pg_trgm", Schema: "library"}},
}

func TestDeclareMakesTheClusterItsRolesItsDatabasesAndTheirPasswords(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-whole")
	ctx := context.Background()
	d := parse(t, whole).With(need)
	require.NoError(t, declare(ctx, c, d))

	cluster := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(cluster), "one server-side apply, under the declaration's manager")
	instances, _, _ := unstructured.NestedInt64(cluster.Object, "spec", "instances")
	assert.EqualValues(t, 3, instances)
	initdb, _, _ := unstructured.NestedMap(cluster.Object, "spec", "bootstrap", "initdb")
	assert.Equal(t, "clustarr", initdb["database"])
	assert.Equal(t, "clustarr", initdb["owner"])
	assert.Equal(t, "postgres", cluster.GetLabels()["app.kubernetes.io/component"])

	role := a.get(t, gvrRole, c.Namespace, "clustarr-postgres-clustarr-ro")
	name, _, _ := unstructured.NestedString(role.Object, "spec", "name")
	assert.Equal(t, "clustarr_ro", name)
	of, _, _ := unstructured.NestedString(role.Object, "spec", "cluster", "name")
	assert.Equal(t, "clustarr-postgres", of)

	db := a.get(t, gvrDatabase, c.Namespace, "clustarr-postgres-clustarr")
	schemas, _, _ := unstructured.NestedSlice(db.Object, "spec", "schemas")
	assert.Len(t, schemas, 2)
	extensions, _, _ := unstructured.NestedSlice(db.Object, "spec", "extensions")
	require.Len(t, extensions, 1)
	assert.Equal(t, "library", extensions[0].(map[string]any)["schema"])
	a.get(t, gvrDatabase, c.Namespace, "clustarr-seaweedfs")

	// The passwords: one a role's alone, one with what a client connects by.
	filer, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, "clustarr-seaweedfs-filer-store", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, corev1.SecretTypeBasicAuth, filer.Type)
	assert.Equal(t, "true", filer.Labels[cnpg.ReloadLabel], "the operator follows a labelled Secret's changes")
	assert.Equal(t, "clustarr", filer.Labels["app.kubernetes.io/name"])
	assert.Equal(t, "seaweedfs", string(filer.Data["username"]))
	assert.GreaterOrEqual(t, len(filer.Data["password"]), 26)
	assert.NotContains(t, filer.Data, "uri", "no database named: only what the operator reads")

	ro, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, "clustarr-postgres-ro", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "clustarr-postgres-rw", string(ro.Data["host"]))
	assert.Equal(t, "5432", string(ro.Data["port"]))
	assert.Equal(t, "clustarr", string(ro.Data["dbname"]))
	address, err := url.Parse(string(ro.Data["uri"]))
	require.NoError(t, err)
	assert.Equal(t, "postgresql", address.Scheme)
	assert.Equal(t, "clustarr-postgres-rw.declare-whole:5432", address.Host)
	assert.Equal(t, "/clustarr", address.Path)
	assert.Equal(t, "clustarr_ro", address.User.Username())
	password, _ := address.User.Password()
	assert.Equal(t, string(ro.Data["password"]), password)
	assert.NotEqual(t, string(filer.Data["password"]), password, "each password is drawn for itself")

	// Declared again, as at every start, over a server that holds nothing
	// of it yet: nothing is written anew.
	a.serving(t, c.Namespace, "clustarr-postgres")
	c.Postgres = newServer(t).connect
	before := map[string]string{}
	for _, obj := range first(t, d).Objects(c.Namespace) {
		before[obj.GetKind()+"/"+obj.GetName()] = a.get(t, resourceOf(obj), c.Namespace, obj.GetName()).GetResourceVersion()
	}
	require.Len(t, before, 4)
	require.NoError(t, declare(ctx, c, d))
	for _, obj := range first(t, d).Objects(c.Namespace) {
		assert.Equal(t, before[obj.GetKind()+"/"+obj.GetName()], a.get(t, resourceOf(obj), c.Namespace, obj.GetName()).GetResourceVersion(),
			"the same declaration is no write of %s %s", obj.GetKind(), obj.GetName())
	}
	again, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, "clustarr-postgres-ro", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, ro.Data["password"], again.Data["password"], "a password is made once")
}

func TestDeclareLeavesASecretThatIsAlreadyThere(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-secret-kept")
	ctx := context.Background()
	theirs := &corev1.Secret{
		Name: "clustarr-postgres-ro", Namespace: c.Namespace, Labels: map[string]string{"owner": "somebody"},
		Type:       corev1.SecretTypeBasicAuth,
		StringData: map[string]string{"username": "clustarr_ro", "password": "written-elsewhere"},
	}
	_, err := a.core.CoreV1().Secrets(c.Namespace).Create(ctx, theirs, metav1.CreateOptions{})
	require.NoError(t, err)

	require.NoError(t, declare(ctx, c, parse(t, whole).With(need)))
	got, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, "clustarr-postgres-ro", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "written-elsewhere", string(got.Data["password"]))
	assert.Equal(t, map[string]string{"owner": "somebody"}, got.Labels)
	assert.NotContains(t, got.Data, "uri")
}

func TestDeclareReturnsWhatTheAPIRefuses(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-refused")
	for name, tc := range map[string]struct{ doc, says string }{
		"a field the Cluster does not have": {
			doc: `
cluster:
  metadata: {name: c1}
  spec: {instances: 1, storage: {size: 1Gi}, instanses: 3}
`,
			says: ".spec.instanses: field not declared in schema",
		},
		"a role name the operator reserves": {
			doc: `
cluster:
  metadata: {name: c2}
  spec: {instances: 1, storage: {size: 1Gi}}
roles:
- spec: {name: postgres, login: true}
`,
			says: "the role name postgres is reserved",
		},
		"an extension with no name": {
			doc: `
cluster:
  metadata: {name: c3}
  spec: {instances: 1, storage: {size: 1Gi}}
databases:
- spec: {name: d, owner: o, extensions: [{schema: public}]}
`,
			says: "spec.extensions[0].name",
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			err := declare(ctx, c, parse(t, tc.doc))
			require.Error(t, err)
			require.NoError(t, ctx.Err(), "a refusal is returned at once, not tried again until the caller gives up")
			assert.Contains(t, err.Error(), tc.says)
		})
	}
}

// An install that rendered its Cluster through the chart (helm, by
// server-side apply on talos) is taken over where it stands: the
// declaration says the fields it sets, and what only the earlier writer set
// is left.
func TestDeclareTakesOverAClusterAnotherManagerMade(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-takeover")
	c.Postgres = newServer(t).connect
	ctx := context.Background()
	d := parse(t, whole).With(need)

	earlier := first(t, d).Objects(c.Namespace)[0].DeepCopy()
	require.Equal(t, cnpg.KindCluster, earlier.GetKind())
	require.NoError(t, unstructured.SetNestedField(earlier.Object, int64(1), "spec", "instances"))
	require.NoError(t, unstructured.SetNestedField(earlier.Object, "ghcr.io/cloudnative-pg/postgresql:18.6-system-trixie", "spec", "imageName"))
	earlier.SetAnnotations(map[string]string{"helm.sh/resource-policy": "keep"})
	_, err := a.objects.Resource(gvrCluster).Namespace(c.Namespace).Apply(ctx, earlier.GetName(), earlier,
		metav1.ApplyOptions{FieldManager: "helm", Force: true})
	require.NoError(t, err)
	a.serving(t, c.Namespace, "clustarr-postgres")

	require.NoError(t, declare(ctx, c, d))
	got := a.get(t, gvrCluster, c.Namespace, "clustarr-postgres")
	instances, _, _ := unstructured.NestedInt64(got.Object, "spec", "instances")
	assert.EqualValues(t, 3, instances, "the declaration is the say on a field it sets")
	image, _, _ := unstructured.NestedString(got.Object, "spec", "imageName")
	assert.Equal(t, "ghcr.io/cloudnative-pg/postgresql:18.6-system-trixie", image, "a field it does not set is left")
	assert.Equal(t, "keep", got.GetAnnotations()["helm.sh/resource-policy"])
	assert.Equal(t, map[string]string{"helm": "Apply", "clustarr-postgres": "Apply", "operator": "Update"}, managers(got))
}

func TestWaitReturnsWhenTheOperatorHasMadeEverything(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "wait-whole")
	c.Postgres = newServer(t).connect
	d, err := c.Declare(context.Background(), parse(t, whole).With(need))
	require.NoError(t, err)

	waited := func(d cnpg.Settled) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return c.Wait(ctx, d)
	}

	// Nothing made yet: the wait names all four.
	err = waited(d)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	for _, part := range []string{
		"Cluster clustarr-postgres: no primary yet",
		"DatabaseRole clustarr-postgres-clustarr-ro: not reconciled yet",
		"Database clustarr-seaweedfs: not reconciled yet",
		"Database clustarr-postgres-clustarr: not reconciled yet",
	} {
		assert.Contains(t, err.Error(), part)
	}

	// The primary is up and has made the role and one database; the other
	// failed, and the operator said why.
	a.operate(t, gvrCluster, c.Namespace, "clustarr-postgres", map[string]any{
		"currentPrimary": "clustarr-postgres-1", "phase": "Cluster in healthy state",
		// One instance of three is down: not Ready, and serving.
		"instances": int64(3), "readyInstances": int64(2),
		"conditions": []any{map[string]any{
			"type": "Ready", "status": "False", "reason": "ClusterIsNotReady", "message": "Cluster Is Not Ready",
			"lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
		}},
	})
	a.operate(t, gvrRole, c.Namespace, "clustarr-postgres-clustarr-ro", map[string]any{"applied": true})
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-seaweedfs", map[string]any{"applied": true})
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-postgres-clustarr", map[string]any{
		"applied": false, "message": `reconciliation error: role "clustarr" does not exist`,
	})
	err = waited(d)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), `Database clustarr-postgres-clustarr: reconciliation error: role "clustarr" does not exist`)
	assert.NotContains(t, err.Error(), "seaweedfs")
	assert.NotContains(t, err.Error(), "Cluster clustarr-postgres:", "a Cluster with a primary is not waited for, Ready or not")

	// Everything made.
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-postgres-clustarr", map[string]any{"applied": true})
	require.NoError(t, waited(d))

	// The declaration changes: what the operator made of the last one does
	// not count for this one.
	changed, err := c.Declare(context.Background(), parse(t, whole).With(need).
		With(cnpg.Need{Database: "clustarr", Owner: "clustarr", Extensions: []cnpg.Extension{{Name: "unaccent"}}}))
	require.NoError(t, err)
	err = waited(changed)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "Database clustarr-postgres-clustarr: not reconciled yet")
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-postgres-clustarr", map[string]any{"applied": true})
	require.NoError(t, waited(changed))
}

// The process started after the wait takes its address from a Secret, by a
// reference the chart marks optional (owner, 2026-12-30), so the kubelet
// does not hold it: the wait does, until the Secret is there and its key
// holds an address, whoever writes it.
func TestWaitHoldsUntilTheAddressIsInItsSecret(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "wait-address")
	c.Address = cnpg.SecretKey{Name: "clustarr-postgres-app", Key: "uri"}
	d, err := c.Declare(context.Background(), parse(t, whole).With(need))
	require.NoError(t, err)
	waited := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return c.Wait(ctx, d)
	}

	// The operator has made everything it is asked for, and has not
	// written the Cluster's application Secret.
	a.operate(t, gvrCluster, c.Namespace, "clustarr-postgres", map[string]any{"currentPrimary": "clustarr-postgres-1"})
	a.operate(t, gvrRole, c.Namespace, "clustarr-postgres-clustarr-ro", map[string]any{"applied": true})
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-seaweedfs", map[string]any{"applied": true})
	a.operate(t, gvrDatabase, c.Namespace, "clustarr-postgres-clustarr", map[string]any{"applied": true})
	err = waited()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "Secret clustarr-postgres-app: not found")
	assert.NotContains(t, err.Error(), "Cluster clustarr-postgres:")
	assert.NotContains(t, err.Error(), "Database")

	// A Secret of the name that holds a password and no address: what a
	// role's password Secret is before the address is laid in it.
	secrets := a.core.CoreV1().Secrets(c.Namespace)
	made, err := secrets.Create(context.Background(), &corev1.Secret{
		Name: "clustarr-postgres-app",
		Data: map[string][]byte{"username": []byte("clustarr"), "password": []byte("not-to-be-said"), "uri": nil},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	err = waited()
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "Secret clustarr-postgres-app: no key uri yet")
	assert.NotContains(t, err.Error(), "not-to-be-said")

	// The address is written: the wait is over.
	made.Data["uri"] = []byte("postgresql://clustarr:not-to-be-said@clustarr-postgres-rw:5432/clustarr")
	_, err = secrets.Update(context.Background(), made, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, waited())

	// A client that names no Secret waits for none, as before.
	c.Address = cnpg.SecretKey{}
	require.NoError(t, secrets.Delete(context.Background(), "clustarr-postgres-app", metav1.DeleteOptions{}))
	require.NoError(t, waited())
}

// A Cluster that is somebody else's may hold anything, so nothing is
// declared in it before it can be asked: Declare waits for it, and says so.
func TestDeclareWaitsForAClusterThatIsSomebodyElses(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "declare-referenced")
	c.Postgres = newServer(t).connect
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := declare(ctx, c, parse(t, referenced).With(need))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "Cluster shared: not found")
	list, err := a.objects.Resource(gvrDatabase).Namespace(c.Namespace).List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, list.Items, "no database is declared in a Cluster that was not looked at")
}

func resourceOf(obj *unstructured.Unstructured) schema.GroupVersionResource {
	switch obj.GetKind() {
	case cnpg.KindConfigMap:
		return gvrConfigMap
	case cnpg.KindCluster:
		return gvrCluster
	case cnpg.KindDatabaseRole:
		return gvrRole
	default:
		return gvrDatabase
	}
}
