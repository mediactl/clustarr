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
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/internal/cli/manager"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
)

// A declared database's password Secrets made by External Secrets
// (postgres.cnpg.externalSecrets, ADR-0033). Like the Cluster, the
// ExternalSecrets are the manager's to declare and not the chart's to
// render, so these guards go through both, as postgres_declared_test.go's
// do.

// externalOn is declaredOn with the passwords handed to External Secrets.
func externalOn(args ...string) []string {
	return declaredOn(append([]string{"--set", "postgres.cnpg.externalSecrets.enabled=true"}, args...)...)
}

// managerDeclares is everything `manager postgres render` makes of a
// declaration, by kind and name. flags are the ones the pod declares the
// file with that render takes too.
func managerDeclares(t *testing.T, declaration string, flags ...string) map[string]*unstructured.Unstructured {
	t.Helper()
	file := filepath.Join(t.TempDir(), "postgres.yaml")
	require.NoError(t, os.WriteFile(file, []byte(declaration), 0o600))
	cmd := manager.NewCommandWith(nil)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs(append([]string{"postgres", "render", "--file", file, "--namespace", "default"}, flags...))
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	got := map[string]*unstructured.Unstructured{}
	for _, o := range installtest.Objects(t, out.Bytes()) {
		got[o.GetKind()+"/"+o.GetName()] = o
	}
	return got
}

// ofExternalSecrets are the rendered objects External Secrets would act
// on: its own resources, not their definitions.
func ofExternalSecrets(t *testing.T, out []byte) []string {
	t.Helper()
	var got []string
	for _, o := range installtest.Objects(t, out) {
		if strings.HasSuffix(o.GetObjectKind().GroupVersionKind().Group, cnpg.ExternalSecretsGroup) {
			got = append(got, o.GetKind()+"/"+o.GetName())
		}
	}
	return got
}

// The chart draws no password and renders no ExternalSecret: it says, in
// the declaration, that External Secrets makes the Secrets, and the manager
// declares the generator and an ExternalSecret for each. That is what lets
// one install bring External Secrets and use it: a rendered ExternalSecret
// is refused while the operator's resources are not served.
func TestExternalSecretsAreDeclaredByTheManagerAndNotRendered(t *testing.T) {
	out := installtest.RenderChart(t, externalOn(
		"--set", "external-secrets.enabled=true", "--set", "cloudnative-pg.enabled=true",
		"--set-json", `postgres.cnpg.roles=[{"name":"clustarr_ro","login":true,"passwordSecret":{"name":"clustarr-postgres-ro"}}]`,
		"--set-json", `postgres.cnpg.secrets=[{"name":"clustarr-postgres-ro","role":"clustarr_ro","database":"clustarr"}]`,
	)...)
	assert.Empty(t, ofExternalSecrets(t, out), "the chart renders nothing External Secrets acts on")
	assert.Nil(t, object(t, out, "Secret", "clustarr-seaweedfs-filer-store"), "and no password")
	require.NotNil(t, object(t, out, "Deployment", "clustarr-external-secrets"), "the operator this chart was asked to install")

	objs := managerDeclares(t, declarations(t, out)["postgres.yaml"])
	generator := objs["Password/clustarr-postgres-password"]
	require.NotNil(t, generator, "the generator is named for the Cluster")
	assert.Equal(t, cnpg.GeneratorsGroup+"/"+cnpg.GeneratorsVersion, generator.GetAPIVersion())
	assert.EqualValues(t, 40, nested(t, generator.Object, "spec", "length"))
	assert.EqualValues(t, 0, nested(t, generator.Object, "spec", "symbols"), "no symbols unless asked for, as the manager's own passwords have none")

	for name, role := range map[string]string{"clustarr-seaweedfs-filer-store": "seaweedfs", "clustarr-postgres-ro": "clustarr_ro"} {
		es := objs["ExternalSecret/"+name]
		require.NotNil(t, es, name)
		assert.Equal(t, cnpg.ExternalSecretsGroup+"/"+cnpg.ExternalSecretsVersion, es.GetAPIVersion())
		assert.Equal(t, name, nested(t, es.Object, "spec", "target", "name"), "the Secret the role's passwordSecret names")
		assert.Equal(t, role, nested(t, es.Object, "spec", "target", "template", "data", "username"))
		assert.Equal(t, "true", nested(t, es.Object, "spec", "target", "template", "metadata", "labels", cnpg.ReloadLabel))
		assert.Equal(t, "CreatedOnce", nested(t, es.Object, "spec", "refreshPolicy"), "no rotation unless asked for")
	}
	require.NotNil(t, objs["Cluster/clustarr-postgres"], "beside what CloudNativePG is asked for")

	// The manager's pod may apply and read them.
	role := &rbacv1.Role{}
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(object(t, out, "Role", "clustarr-manager-postgres").Object, role))
	grants := installtest.GrantsOf(role.Rules)
	for _, resource := range []string{"external-secrets.io/externalsecrets", "generators.external-secrets.io/passwords"} {
		group, name, _ := strings.Cut(resource, "/")
		for _, verb := range []string{"create", "get", "patch"} {
			assert.True(t, grants[installtest.Grant{Group: group, Resource: name, Verb: verb}], "%s %s", verb, resource)
		}
	}
}

// What an operator sets of the generator and of the ExternalSecrets reaches
// the manager as it was written.
func TestExternalSecretsTakeTheGeneratorAndSpecTheOperatorSets(t *testing.T) {
	out := installtest.RenderChart(t, externalOn(
		"--set", "postgres.cnpg.externalSecrets.generator.name=shared-passwords",
		"--set", "postgres.cnpg.externalSecrets.generator.create=false",
		"--set", "postgres.cnpg.externalSecrets.spec.refreshInterval=24h",
	)...)
	objs := managerDeclares(t, declarations(t, out)["postgres.yaml"])
	for key := range objs {
		assert.False(t, strings.HasPrefix(key, "Password/"), "a generator that is there already is not declared: %s", key)
	}
	es := objs["ExternalSecret/clustarr-seaweedfs-filer-store"]
	require.NotNil(t, es)
	assert.Equal(t, "24h", nested(t, es.Object, "spec", "refreshInterval"))
	_, has, _ := unstructured.NestedString(es.Object, "spec", "refreshPolicy")
	assert.False(t, has)
	ref := nested(t, es.Object, "spec", "dataFrom").([]any)[0].(map[string]any)["sourceRef"].(map[string]any)["generatorRef"].(map[string]any)
	assert.Equal(t, "shared-passwords", ref["name"])
}

// Plex's database is declared by the manager too, from a file of its own
// with keys of its own: its Secrets go to External Secrets when its own
// key says so, under a generator named for its Cluster.
func TestExternalSecretsMakeThePasswordsOfPlexDatabaseToo(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn(
		"--set", "cluster-plex.enabled=true",
		"--set", "plexDatabase.cnpg.externalSecrets.enabled=true",
		"--set-json", `plexDatabase.cnpg.secrets=[{"name":"plex-reader","role":"plex_ro","database":"plex"}]`,
	)...)
	assert.Empty(t, ofExternalSecrets(t, out))
	objs := managerDeclares(t, declarations(t, out)["plex-db.yaml"], "--database=")
	require.NotNil(t, objs["Password/clustarr-plex-db-password"])
	es := objs["ExternalSecret/plex-reader"]
	require.NotNil(t, es)
	assert.Equal(t, "plex_ro", nested(t, es.Object, "spec", "target", "template", "data", "username"))
	assert.Equal(t, "clustarr-plex-db-rw", nested(t, es.Object, "spec", "target", "template", "data", "host"))

	// The manager's own stays as it was: each declaration has its own key.
	own, err := cnpg.Parse([]byte(declarations(t, out)["postgres.yaml"]))
	require.NoError(t, err)
	assert.Nil(t, own.ExternalSecrets)
	role := &rbacv1.Role{}
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(object(t, out, "Role", "clustarr-manager-postgres").Object, role))
	assert.True(t, installtest.GrantsOf(role.Rules)[installtest.Grant{Group: cnpg.ExternalSecretsGroup, Resource: "externalsecrets", Verb: "patch"}])
}

// Off, which is the default, nothing of it is in an install: no operator,
// no key in the declaration, no right to its resources.
func TestExternalSecretsAreOffByDefault(t *testing.T) {
	out := installtest.RenderChart(t, declaredOn()...)
	for _, o := range installtest.Objects(t, out) {
		assert.NotContains(t, o.GetName(), "external-secrets", "%s", o.GetKind())
		assert.NotContains(t, o.GetObjectKind().GroupVersionKind().Group, cnpg.ExternalSecretsGroup)
	}
	decl, err := cnpg.Parse([]byte(declarations(t, out)["postgres.yaml"]))
	require.NoError(t, err)
	assert.Nil(t, decl.ExternalSecrets)
	role := &rbacv1.Role{}
	require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(object(t, out, "Role", "clustarr-manager-postgres").Object, role))
	for grant := range installtest.GrantsOf(role.Rules) {
		assert.NotContains(t, grant.Group, cnpg.ExternalSecretsGroup)
	}

	// The operator alone is an install of its own choosing.
	alone := installtest.RenderChart(t, "--set", "external-secrets.enabled=true")
	require.NotNil(t, object(t, alone, "Deployment", "clustarr-external-secrets"))
}

// The ExternalSecrets are the manager's to declare: where it declares no
// database, the chart has nobody to hand them to, and says so.
func TestExternalSecretsAreRefusedWhereTheManagerDeclaresNothing(t *testing.T) {
	stderr, failed := renderErr(t, "--set", "postgres.cnpg.externalSecrets.enabled=true")
	require.True(t, failed)
	assert.Contains(t, stderr, "postgres.cnpg.enabled=true", "the refusal names the way out")
}
