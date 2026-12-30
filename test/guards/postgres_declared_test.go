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

package guards

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/internal/cli/manager"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
)

// The database declared by the manager (ADR-0033). The chart renders a
// declaration and `manager postgres` makes CloudNativePG's resources of it,
// so these guards go through both: the chart is rendered, and the
// declaration it rendered is given to the manager's own command.

const cnpgAPI = cnpg.Group + "/" + cnpg.Version

// declaredOn turns the declaration on for the manager's database, and for
// Plex's when the render has cluster-plex.
func declaredOn(args ...string) []string {
	return append(append([]string{}, args...), "--set", "postgres.cnpg.enabled=true", "--set", "cluster-plex.postgres.cnpg.enabled=true")
}

func cnpgObjects(t *testing.T, out []byte) map[string]*unstructured.Unstructured {
	t.Helper()
	got := map[string]*unstructured.Unstructured{}
	for _, o := range installtest.Objects(t, out) {
		if o.GetAPIVersion() == cnpgAPI {
			got[o.GetKind()+"/"+o.GetName()] = o
		}
	}
	return got
}

func object(t *testing.T, out []byte, kind, name string) *unstructured.Unstructured {
	t.Helper()
	for _, o := range installtest.Objects(t, out) {
		if o.GetKind() == kind && o.GetName() == name {
			return o
		}
	}
	return nil
}

// declarationConfigMap is the one ConfigMap a render's declarations are in.
const declarationConfigMap = "clustarr-postgres-declaration"

// declarations are the declarations a render holds, by the file each is:
// postgres.yaml the manager's own Cluster, plex-db.yaml Plex's.
func declarations(t *testing.T, out []byte) map[string]string {
	t.Helper()
	cm := object(t, out, "ConfigMap", declarationConfigMap)
	if cm == nil {
		return nil
	}
	got, _, _ := unstructured.NestedStringMap(cm.Object, "data")
	require.NotEmpty(t, got, "%s holds no declaration", declarationConfigMap)
	return got
}

// declareArgs are the arguments the manager's pod declares file with: the
// init container that names it, less the command and the file.
func declareArgs(t *testing.T, out []byte, file string) []string {
	t.Helper()
	inits, _, _ := unstructured.NestedSlice(object(t, out, "Deployment", "clustarr-manager").Object, "spec", "template", "spec", "initContainers")
	for _, c := range inits {
		args, _, _ := unstructured.NestedStringSlice(c.(map[string]any), "args")
		if len(args) > 2 && args[0] == "postgres" && args[1] == "declare" && args[2] == "--file=/etc/clustarr-postgres/"+file {
			return args[3:]
		}
	}
	require.Failf(t, "not declared", "no init container of the manager declares %s", file)
	return nil
}

// managerRenders is what `manager postgres render` makes of a declaration:
// what a first install is given. flags are the ones the pod declares the
// file with that render takes too (--database).
func managerRenders(t *testing.T, declaration string, flags ...string) map[string]*unstructured.Unstructured {
	t.Helper()
	file := filepath.Join(t.TempDir(), "postgres.yaml")
	require.NoError(t, os.WriteFile(file, []byte(declaration), 0o600))
	cmd := manager.NewCommandWith(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(append([]string{"postgres", "render", "--file", file, "--namespace", "default"}, flags...))
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	return cnpgObjects(t, out.Bytes())
}

// An install that turns the declaration on keeps its databases only if the
// manager declares the objects the chart rendered: the same names, the same
// specs. Whatever postgres.cluster and plexDatabase are set to.
func TestTheManagerDeclaresTheObjectsTheChartRendered(t *testing.T) {
	for name, args := range map[string][]string{
		"the defaults":              nil,
		"the release index in it":   {"--set", "postgres.enabled=true"},
		"no object store beside it": {"--set", "seaweedfs.enabled=false", "--set", "objectStorage.endpoint=http://s3.example.invalid:8333"},
		"three instances, as talos'": {
			"--set", "postgres.enabled=true", "--set", "postgres.cluster.instances=3",
			"--set", "postgres.cluster.primaryUpdateMethod=switchover",
			"--set-json", `postgres.cluster.affinity={"enablePodAntiAffinity":true,"podAntiAffinityType":"required","topologyKey":"kubernetes.io/hostname","tolerations":[{"key":"node-role.kubernetes.io/control-plane","operator":"Exists","effect":"NoSchedule"}]}`,
			"--set-json", `postgres.cluster.managedRoles=[{"name":"clustarr_ro","login":true,"passwordSecret":{"name":"clustarr-library-ro"}}]`,
			"--set-string", "postgres.cluster.parameters.max_connections=200",
			"--set", "postgres.cluster.storage.storageClass=local-path",
		},
		"on a placement profile": placementOn("--set", "postgres.cluster.placement=controlPlane"),
		"with Plex's database": {
			"--set", "cluster-plex.enabled=true", "--set", "plexDatabase.instances=3",
			"--set-string", "plexDatabase.parameters.max_connections=500",
		},
		"with Plex's database on a placement profile": placementOn("--set", "cluster-plex.enabled=true",
			"--set", "plexDatabase.placement=controlPlane", "--set-json", "cluster-plex.plex.affinity="+cpAffinity),
	} {
		t.Run(name, func(t *testing.T) {
			rendered := cnpgObjects(t, installtest.RenderChart(t, args...))
			require.NotEmpty(t, rendered, "the chart rendered no CloudNativePG object: this guard is not reading what it thinks it is")

			out := installtest.RenderChart(t, declaredOn(args...)...)
			assert.Empty(t, cnpgObjects(t, out), "with the declaration on the chart renders no CloudNativePG object")
			declared := map[string]*unstructured.Unstructured{}
			for file, doc := range declarations(t, out) {
				// As the pod runs it: the manager's own database is added
				// to its own Cluster and to no other.
				var flags []string
				for _, arg := range declareArgs(t, out, file) {
					if strings.HasPrefix(arg, "--database") {
						flags = append(flags, arg)
					}
				}
				for key, o := range managerRenders(t, doc, flags...) {
					require.NotContains(t, declared, key, "declared twice")
					declared[key] = o
				}
			}

			for key, was := range rendered {
				is := declared[key]
				if !assert.NotNil(t, is, "%s was rendered by the chart and is not declared: a second object for the same database", key) {
					continue
				}
				// What a first install is given beside the chart's spec:
				// the manager's schema as init SQL, on its own Cluster.
				// (A Cluster that is there is not given it: pkg/postgres/cnpg,
				// TestDeclareOverAClusterMadeWithoutInitSQLGivesItNone.)
				refs, given, _ := unstructured.NestedMap(is.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQLRefs")
				if key == "Cluster/clustarr-postgres" {
					assert.Equal(t, map[string]any{"configMapRefs": []any{
						map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "library.sql"},
						map[string]any{"name": "clustarr-postgres-clustarr-init-sql", "key": "livetv.sql"},
					}}, refs)
				} else {
					assert.False(t, given, "%s is given no init SQL by the manager", key)
				}
				unstructured.RemoveNestedField(is.Object, "spec", "bootstrap", "initdb", "postInitApplicationSQLRefs")
				assert.Equal(t, was.Object["spec"], is.Object["spec"], "%s is declared with another spec than the chart rendered", key)
			}
		})
	}
}

func TestADeclaredInstallRunsTheDeclarationBeforeTheManager(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn()...)

	dep := object(t, out, "Deployment", "clustarr-manager")
	require.NotNil(t, dep)
	var d appsv1.Deployment
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(dep.Object, &d))
	pod := d.Spec.Template
	require.Len(t, pod.Spec.InitContainers, 1)
	init := pod.Spec.InitContainers[0]
	main := pod.Spec.Containers[0]
	assert.Equal(t, main.Image, init.Image, "the manager's own binary declares")
	assert.Equal(t, []string{"/usr/bin/manager"}, init.Command)
	assert.Equal(t, []string{
		"postgres", "declare", "--file=/etc/clustarr-postgres/postgres.yaml",
		// The Secret the manager's own address is read from: a Cluster
		// that was there before is asked what it holds through it.
		"--address-secret=clustarr-postgres-app", "--address-key=uri",
	}, init.Args)
	var address string
	for _, e := range main.Env {
		if e.Name == "CLUSTARR_LIBRARY_DSN" {
			address = e.ValueFrom.SecretKeyRef.Name + "/" + e.ValueFrom.SecretKeyRef.Key
		}
	}
	assert.Equal(t, "clustarr-postgres-app/uri", address, "the declaring container asks the server the manager connects to")
	assert.Equal(t, main.SecurityContext, init.SecurityContext)
	assert.NotEmpty(t, init.Resources.Requests, "an init container with no requests makes the pod's the larger of none and the manager's")
	for _, e := range init.Env {
		// On a first install it is what makes the Cluster, and the
		// Secret is the operator's to write after: a container that
		// took its address from the Secret would never start.
		assert.Nil(t, e.ValueFrom.SecretKeyRef, "the declaring container must start before the database's Secret exists: %s", e.Name)
	}
	var mounted string
	for _, m := range init.VolumeMounts {
		if m.MountPath == "/etc/clustarr-postgres" {
			mounted = m.Name
		}
	}
	require.NotEmpty(t, mounted, "the declaration is mounted where --file reads it")
	var from string
	for _, v := range pod.Spec.Volumes {
		if v.Name == mounted && v.ConfigMap != nil {
			from = v.ConfigMap.Name
		}
	}
	assert.Equal(t, declarationConfigMap, from)
	require.Contains(t, declarations(t, out), "postgres.yaml")
	assert.NotContains(t, declarations(t, out), "plex-db.yaml", "no Plex, no declaration of its database")

	// A change to the declaration starts the manager again, which is when
	// it is declared.
	sum := pod.Annotations["checksum/postgres-declaration"]
	require.NotEmpty(t, sum)
	changed := object(t, installtest.RenderChart(t, declaredOn("--set", "postgres.cluster.instances=3")...), "Deployment", "clustarr-manager")
	changedSum, _, _ := unstructured.NestedString(changed.Object, "spec", "template", "metadata", "annotations", "checksum/postgres-declaration")
	assert.NotEqual(t, sum, changedSum)

	// The right to apply it, in the release's namespace alone.
	role := object(t, out, "Role", "clustarr-manager-postgres")
	require.NotNil(t, role)
	rules, _, _ := unstructured.NestedSlice(role.Object, "rules")
	assert.Equal(t, []any{
		map[string]any{
			"apiGroups": []any{cnpg.Group},
			"resources": []any{"clusters", "databaseroles", "databases"},
			"verbs":     []any{"create", "get", "list", "patch"},
		},
		// The manager's schema as init SQL, kept for its own Cluster.
		map[string]any{
			"apiGroups": []any{""},
			"resources": []any{"configmaps"},
			"verbs":     []any{"create", "get", "patch"},
		},
	}, rules, "apply needs create and patch, the wait get, the look at what is declared already list; nothing is watched or deleted")

	// The manager is told its schema may have come with the database, and
	// only where it declares that database's Cluster.
	initSQL := func(c corev1.Container) string {
		for _, e := range c.Env {
			if e.Name == "CLUSTARR_POSTGRES_INIT_SQL" {
				return e.Value
			}
		}
		return ""
	}
	assert.Equal(t, "true", initSQL(main), "the manager would send the schema to a database that came with it")
	binding := object(t, out, "RoleBinding", "clustarr-manager-postgres")
	require.NotNil(t, binding)
	subjects, _, _ := unstructured.NestedSlice(binding.Object, "subjects")
	require.Len(t, subjects, 1)
	assert.Equal(t, d.Spec.Template.Spec.ServiceAccountName, subjects[0].(map[string]any)["name"])

	// The filers' password is the manager's to make: no template draws one.
	assert.Nil(t, object(t, out, "Secret", "clustarr-seaweedfs-filer-store"))
	decl, err := cnpg.Parse([]byte(declarations(t, out)["postgres.yaml"]))
	require.NoError(t, err)
	require.Len(t, decl.Secrets, 1)
	assert.Equal(t, cnpg.Password{
		Name: "clustarr-seaweedfs-filer-store", Role: "seaweedfs",
		Labels: map[string]string{"app.kubernetes.io/component": "seaweedfs-filer-store"},
	}, decl.Secrets[0])

	// Off, nothing of it is rendered.
	off := installtest.RenderChart(t)
	assert.Empty(t, declarations(t, off))
	assert.Nil(t, object(t, off, "Role", "clustarr-manager-postgres"))
	offDep := object(t, off, "Deployment", "clustarr-manager")
	_, has, _ := unstructured.NestedSlice(offDep.Object, "spec", "template", "spec", "initContainers")
	assert.False(t, has)
	var offD appsv1.Deployment
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(offDep.Object, &offD))
	assert.Empty(t, initSQL(offD.Spec.Template.Spec.Containers[0]), "a start migrates every time where the chart renders the Cluster")
}

func TestADeclarationTakesWhatTheOperatorListsBesideTheCluster(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn(
		"--set", "postgres.cnpg.cluster.imageName=ghcr.io/cloudnative-pg/postgresql:18.6-system-trixie",
		"--set", "postgres.cnpg.cluster.postgresql.parameters.work_mem=32MB",
		"--set-json", `postgres.cnpg.roles=[{"name":"clustarr_ro","login":true,"passwordSecret":{"name":"clustarr-postgres-ro"}}]`,
		"--set-json", `postgres.cnpg.databases=[{"name":"clustarr","extensions":[{"name":"pg_trgm"}]},{"name":"reports","owner":"clustarr_ro"}]`,
		"--set-json", `postgres.cnpg.secrets=[{"name":"clustarr-postgres-ro","role":"clustarr_ro","database":"clustarr"}]`,
	)...)
	objs := managerRenders(t, declarations(t, out)["postgres.yaml"])

	cluster := objs["Cluster/clustarr-postgres"]
	require.NotNil(t, cluster)
	assert.Equal(t, "ghcr.io/cloudnative-pg/postgresql:18.6-system-trixie", nested(t, cluster.Object, "spec", "imageName"), "a field postgres.cluster has no key for")
	assert.Equal(t, "32MB", nested(t, cluster.Object, "spec", "postgresql", "parameters", "work_mem"), "laid over what postgres.cluster produced")
	assert.Equal(t, "512MB", nested(t, cluster.Object, "spec", "postgresql", "parameters", "shared_buffers"), "key by key: the rest stays")

	role := objs["DatabaseRole/clustarr-postgres-clustarr-ro"]
	require.NotNil(t, role)
	assert.Equal(t, "clustarr_ro", nested(t, role.Object, "spec", "name"))
	assert.Equal(t, "clustarr-postgres", nested(t, role.Object, "spec", "cluster", "name"))

	own := objs["Database/clustarr-postgres-clustarr"]
	require.NotNil(t, own, "an entry named for the manager's own database adds to it")
	assert.Equal(t, "clustarr", nested(t, own.Object, "spec", "owner"))
	assert.Equal(t, []any{map[string]any{"name": "pg_trgm"}}, nested(t, own.Object, "spec", "extensions"))
	assert.Len(t, nested(t, own.Object, "spec", "schemas"), 2)
	require.NotNil(t, objs["Database/clustarr-postgres-reports"])
	require.NotNil(t, objs["Database/clustarr-seaweedfs"], "the chart's own stay beside the operator's")

	decl, err := cnpg.Parse([]byte(declarations(t, out)["postgres.yaml"]))
	require.NoError(t, err)
	assert.Contains(t, decl.Secrets, cnpg.Password{Name: "clustarr-postgres-ro", Role: "clustarr_ro", Database: "clustarr"})
}

// Plex's database is the manager's to declare too: cluster-plex applies no
// CloudNativePG object, and its bootstrap waits for what this declares.
func TestPlexsDatabaseIsDeclaredByTheManagerWithWhatClusterPlexNeeds(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn("--set", "cluster-plex.enabled=true")...)

	assert.Equal(t, []string{"--address-secret=clustarr-plex-db-app", "--address-key=uri", "--database="},
		declareArgs(t, out, "plex-db.yaml"), "asked by the Secret the operator writes for Plex, and given no database of the manager's")
	declareArgs(t, out, "postgres.yaml")

	objs := managerRenders(t, declarations(t, out)["plex-db.yaml"], "--database=")
	require.Len(t, objs, 2, "the Cluster and its one database: nothing of the manager's own")
	db := objs["Database/clustarr-plex-db-plex"]
	require.NotNil(t, db)
	assert.Equal(t, map[string]any{
		"cluster": map[string]any{"name": "clustarr-plex-db"},
		"name":    "plex",
		"owner":   "plex",
		// What cluster-plex's bootstrap made for itself before
		// (pkg/plex/bootstrap, InitSchema and plex_schema.sql), and waits
		// for now.
		"schemas": []any{
			map[string]any{"name": "plex", "owner": "plex", "ensure": "present"},
			map[string]any{"name": "plex_fuzzy", "owner": "plex", "ensure": "present"},
			map[string]any{"name": "clusterplex", "owner": "plex", "ensure": "present"},
		},
		"extensions": []any{
			map[string]any{"name": "pg_trgm", "schema": "plex", "ensure": "present"},
			map[string]any{"name": "unaccent", "schema": "plex", "ensure": "present"},
			map[string]any{"name": "fuzzystrmatch", "schema": "plex_fuzzy", "ensure": "present"},
		},
	}, db.Object["spec"])

	// The schema Plex's tables are in is cluster-plex's to name.
	other := installtest.RenderChart(t, declaredOn("--set", "cluster-plex.enabled=true", "--set", "cluster-plex.postgres.schema=media")...)
	decl, err := cnpg.Parse([]byte(declarations(t, other)["plex-db.yaml"]))
	require.NoError(t, err)
	require.Len(t, decl.Needs, 1)
	assert.Equal(t, []string{"media", "plex_fuzzy", "clusterplex"}, decl.Needs[0].Schemas)
	assert.Equal(t, cnpg.Extension{Name: "pg_trgm", Schema: "media"}, decl.Needs[0].Extensions[0])

	// Declared for Plex alone, the manager's own Cluster is still the
	// chart's.
	alone := installtest.RenderChart(t, "--set", "cluster-plex.enabled=true", "--set", "cluster-plex.postgres.cnpg.enabled=true")
	assert.Contains(t, cnpgObjects(t, alone), "Cluster/clustarr-postgres")
	assert.NotContains(t, cnpgObjects(t, alone), "Cluster/clustarr-plex-db")
	assert.Equal(t, []string{"plex-db.yaml"}, keys(declarations(t, alone)))
	require.NotNil(t, object(t, alone, "Role", "clustarr-manager-postgres"))
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A Cluster the chart renders is refused by the operator's webhook until
// the operator is up, so a first install that brings the operator was two
// steps. A declaration is offered again until it is taken: one step.
func TestAFirstInstallWithTheOperatorIsOneStepWhenDeclared(t *testing.T) {
	stderr, failed := renderErr(t, "--set", "cloudnative-pg.enabled=true")
	require.True(t, failed, "a rendered Cluster beside the operator's own install is still refused")
	assert.Contains(t, stderr, "postgres.cnpg.enabled=true", "the refusal names the way out")

	_, failed = renderErr(t, "--set", "cloudnative-pg.enabled=true", "--set", "postgres.cnpg.enabled=true")
	assert.False(t, failed)
	_, failed = renderErr(t, "--set", "cloudnative-pg.enabled=true", "--set", "postgres.cnpg.enabled=true", "--set", "postgres.enabled=true")
	assert.False(t, failed)

	// Plex's Cluster is its own: declared for the manager alone, it is
	// still rendered, and still refused.
	_, failed = renderErr(t, "--set", "cloudnative-pg.enabled=true", "--set", "postgres.cnpg.enabled=true", "--set", "cluster-plex.enabled=true")
	assert.True(t, failed)
	_, failed = renderErr(t, declaredOn("--set", "cloudnative-pg.enabled=true", "--set", "cluster-plex.enabled=true")...)
	assert.False(t, failed)
}

func TestTheDeclarationIsRefusedWhereTheChartHasNoCluster(t *testing.T) {
	stderr, failed := renderErr(t, "--set", "postgres.cnpg.enabled=true", "--set", "library.cluster=false")
	require.True(t, failed)
	assert.Contains(t, stderr, "postgres.cnpg.enabled")
}
