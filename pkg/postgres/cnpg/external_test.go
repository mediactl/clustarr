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
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// external is a declaration whose passwords External Secrets makes: one a
// role's alone, one with what a client connects by.
const external = `
labels:
  app.kubernetes.io/name: clustarr
cluster:
  metadata:
    name: clustarr-postgres
  spec:
    instances: 1
    storage:
      size: 1Gi
roles:
- spec:
    name: clustarr_ro
    login: true
    passwordSecret:
      name: clustarr-postgres-ro
secrets:
- name: clustarr-seaweedfs-filer-store
  role: seaweedfs
  labels:
    app.kubernetes.io/component: seaweedfs-filer-store
- name: clustarr-postgres-ro
  role: clustarr_ro
  database: clustarr
externalSecrets:
  generator:
    metadata:
      name: clustarr-postgres-password
    spec:
      length: 40
      digits: 8
      symbols: 0
      noUpper: false
      allowRepeat: true
`

// withSpec is external with spec as what every ExternalSecret also holds.
func withSpec(t *testing.T, spec map[string]any) cnpg.Declaration {
	t.Helper()
	d := parse(t, external)
	d.ExternalSecrets.Spec = spec
	return d
}

// rendered is what External Secrets makes of a template's value for a
// password: Go's template with the one function of sprig's the values use,
// as sprig defines it.
func rendered(t *testing.T, value, password string) string {
	t.Helper()
	tpl, err := template.New("value").Funcs(template.FuncMap{
		"replace": func(old, with, in string) string { return strings.ReplaceAll(in, old, with) },
	}).Parse(value)
	require.NoError(t, err, value)
	var out bytes.Buffer
	require.NoError(t, tpl.Execute(&out, map[string]string{"password": password}))
	return out.String()
}

func templateData(t *testing.T, externalSecret *unstructured.Unstructured) map[string]string {
	t.Helper()
	data, found, err := unstructured.NestedStringMap(externalSecret.Object, "spec", "target", "template", "data")
	require.NoError(t, err)
	require.True(t, found)
	return data
}

// The manifests are the ones CloudNativePG's page on External Secrets has
// for a DatabaseRole's password
// (cloudnative-pg.io/docs/1.31/cncf-projects/external-secrets): a Password
// generator, and an ExternalSecret whose template is a basic-auth Secret
// with the role as username and the label the operator follows.
func TestExternalSecretsAreDeclaredAsCloudNativePGDocumentsThem(t *testing.T) {
	objs := first(t, parse(t, external).With(cnpg.Need{Database: "clustarr", Owner: "clustarr"})).Objects("media")
	var kinds []string
	for _, o := range objs {
		kinds = append(kinds, o.GetKind()+"/"+o.GetName())
	}
	assert.Equal(t, []string{
		"Password/clustarr-postgres-password",
		"ExternalSecret/clustarr-seaweedfs-filer-store",
		"ExternalSecret/clustarr-postgres-ro",
		"Cluster/clustarr-postgres",
		"DatabaseRole/clustarr-postgres-clustarr-ro",
		"Database/clustarr-postgres-clustarr",
	}, kinds, "what makes a password is declared before what reads it")

	generator := byKind(objs, cnpg.KindPassword, "clustarr-postgres-password")
	assert.Equal(t, "generators.external-secrets.io/v1alpha1", generator.GetAPIVersion())
	assert.Equal(t, "media", generator.GetNamespace())
	assert.Equal(t, map[string]any{"length": float64(40), "digits": float64(8), "symbols": float64(0), "noUpper": false, "allowRepeat": true},
		generator.Object["spec"], "the generator's spec is passed on as it is written")
	assert.Equal(t, map[string]string{"app.kubernetes.io/name": "clustarr"}, generator.GetLabels())

	ro := byKind(objs, cnpg.KindExternalSecret, "clustarr-postgres-ro")
	assert.Equal(t, "external-secrets.io/v1", ro.GetAPIVersion())
	assert.Equal(t, map[string]any{
		"refreshPolicy": "CreatedOnce",
		"target": map[string]any{
			"name":           "clustarr-postgres-ro",
			"creationPolicy": "CreateOrMerge",
			"template": map[string]any{
				"type": "kubernetes.io/basic-auth",
				"metadata": map[string]any{"labels": map[string]any{
					"app.kubernetes.io/name": "clustarr",
					"cnpg.io/reload":         "true",
				}},
				"data": map[string]any{
					"username": "clustarr_ro",
					"password": "{{ .password }}",
					"host":     "clustarr-postgres-rw",
					"port":     "5432",
					"dbname":   "clustarr",
					"uri":      `postgresql://clustarr_ro:{{ .password | urlquery | replace "+" "%20" }}@clustarr-postgres-rw.media:5432/clustarr`,
				},
			},
		},
		"dataFrom": []any{map[string]any{"sourceRef": map[string]any{"generatorRef": map[string]any{
			"apiVersion": "generators.external-secrets.io/v1alpha1",
			"kind":       "Password",
			"name":       "clustarr-postgres-password",
		}}}},
	}, ro.Object["spec"])

	filer := byKind(objs, cnpg.KindExternalSecret, "clustarr-seaweedfs-filer-store")
	assert.Equal(t, map[string]string{"username": "seaweedfs", "password": "{{ .password }}"}, templateData(t, filer),
		"no database named: only what the operator reads")
	assert.Equal(t, "seaweedfs-filer-store", filer.GetLabels()["app.kubernetes.io/component"])
	labels, _, _ := unstructured.NestedStringMap(filer.Object, "spec", "target", "template", "metadata", "labels")
	assert.Equal(t, "seaweedfs-filer-store", labels["app.kubernetes.io/component"], "the Secret gets the labels one made here has")
}

// A password with anything in it reaches a client whole through the
// address: a generator may be given symbols.
func TestTheAddressInATemplateTakesAnyPassword(t *testing.T) {
	ro := byKind(first(t, parse(t, external)).Objects("media"), cnpg.KindExternalSecret, "clustarr-postgres-ro")
	data := templateData(t, ro)
	for _, password := range []string{"plain40", "-_$@", "a b+c", "p@ss:w/rd?#%&=", `~!^*(){}|[]\"<>,.`} {
		address, err := url.Parse(rendered(t, data["uri"], password))
		require.NoError(t, err, password)
		got, _ := address.User.Password()
		assert.Equal(t, password, got)
		assert.Equal(t, "clustarr_ro", address.User.Username())
		assert.Equal(t, "clustarr-postgres-rw.media:5432", address.Host)
		assert.Equal(t, "/clustarr", address.Path)
		assert.Equal(t, password, rendered(t, data["password"], password))
	}
}

// What the file says of an ExternalSecret is kept, and what makes the
// Secret the one a role reads is not the file's to change.
func TestAnExternalSecretsSpecIsLaidUnderWhatASecretNeeds(t *testing.T) {
	d := withSpec(t, map[string]any{
		"refreshInterval": "24h",
		"target": map[string]any{
			"name":           "another",
			"creationPolicy": "Owner",
			"deletionPolicy": "Retain",
			"template": map[string]any{
				"type": "Opaque",
				"data": map[string]any{"username": "somebody", "pgpass": "clustarr-postgres-rw:5432:clustarr:clustarr_ro:{{ .password }}"},
			},
		},
	})
	ro := byKind(first(t, d).Objects("media"), cnpg.KindExternalSecret, "clustarr-postgres-ro")
	spec := ro.Object["spec"].(map[string]any)
	assert.Equal(t, "24h", spec["refreshInterval"])
	assert.NotContains(t, spec, "refreshPolicy", "a password that is refreshed is not one made once")
	target := spec["target"].(map[string]any)
	assert.Equal(t, "Owner", target["creationPolicy"])
	assert.Equal(t, "Retain", target["deletionPolicy"])
	assert.Equal(t, "clustarr-postgres-ro", target["name"])
	assert.Equal(t, "kubernetes.io/basic-auth", target["template"].(map[string]any)["type"])
	data := templateData(t, ro)
	assert.Equal(t, "clustarr_ro", data["username"], "the operator reads the role from the Secret")
	assert.Equal(t, "clustarr-postgres-rw:5432:clustarr:clustarr_ro:{{ .password }}", data["pgpass"], "a further key is kept")

	// The file's own map is not written into.
	assert.Equal(t, "another", d.ExternalSecrets.Spec["target"].(map[string]any)["name"])

	once := byKind(first(t, withSpec(t, map[string]any{"refreshPolicy": "OnChange"})).Objects("media"), cnpg.KindExternalSecret, "clustarr-postgres-ro")
	assert.Equal(t, "OnChange", once.Object["spec"].(map[string]any)["refreshPolicy"])
}

// A generator with no spec is someone else's: it is named and not declared.
func TestAGeneratorWithNoSpecIsNotDeclared(t *testing.T) {
	d := parse(t, external)
	d.ExternalSecrets.Generator.Spec = nil
	d.ExternalSecrets.Generator.Metadata.Name = "theirs"
	objs := first(t, d).Objects("media")
	for _, o := range objs {
		assert.NotEqual(t, cnpg.KindPassword, o.GetKind())
	}
	ref, _, _ := unstructured.NestedSlice(byKind(objs, cnpg.KindExternalSecret, "clustarr-postgres-ro").Object, "spec", "dataFrom")
	require.Len(t, ref, 1)
	assert.Equal(t, "theirs", ref[0].(map[string]any)["sourceRef"].(map[string]any)["generatorRef"].(map[string]any)["name"])
}

func TestExternalSecretsThatCannotBeDeclaredAreRefused(t *testing.T) {
	noName := parse(t, external)
	noName.ExternalSecrets.Generator.Metadata.Name = ""
	_, err := noName.Settle(cnpg.Live{})
	require.ErrorContains(t, err, "externalSecrets.generator.metadata.name is empty")

	// A role is written into a template.
	action := parse(t, external)
	action.Secrets[0].Role = "sea{{weed"
	_, err = action.Settle(cnpg.Live{})
	require.ErrorContains(t, err, `secret "clustarr-seaweedfs-filer-store"`)

	_, err = cnpg.Parse([]byte(strings.Replace(external, "  generator:", "  generators:", 1)))
	require.Error(t, err, "a misspelt key declares nothing, and is refused")
}

// Without the key a declaration is what it was: no resource of External
// Secrets is in it.
func TestADeclarationWithoutExternalSecretsDeclaresNone(t *testing.T) {
	d := parse(t, external)
	d.ExternalSecrets = nil
	for _, o := range first(t, d).Objects("media") {
		assert.Equal(t, cnpg.Group+"/"+cnpg.Version, o.GetAPIVersion(), "%s %s", o.GetKind(), o.GetName())
	}
}

// A first install may bring External Secrets up beside everything else, as
// it may CloudNativePG: until the operator's resources are served and its
// webhook answers, what it is asked for is offered again.
func TestDeclareTriesAgainWhileExternalSecretsIsNotThere(t *testing.T) {
	c, sent := answering(errNotServed, errNotServed, errNoWebhook, nil)
	c.Secrets = kubefake.NewClientset().CoreV1()
	require.NoError(t, declare(context.Background(), c, parse(t, external)))
	assert.Equal(t, 8, *sent, "the generator offered four times, then two ExternalSecrets, the Cluster and the role")
}

func TestDeclareThatRunsOutOfTimeSaysItWaitedOnExternalSecrets(t *testing.T) {
	c, _ := answering(errNotServed)
	c.Secrets = kubefake.NewClientset().CoreV1()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := declare(ctx, c, parse(t, external))
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "Password clustarr-postgres-password")
	require.ErrorContains(t, err, "External Secrets had not taken it")
}
