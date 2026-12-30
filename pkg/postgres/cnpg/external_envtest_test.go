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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
)

// The ExternalSecret and the generator are applied to an apiserver serving
// the pinned External Secrets chart's own CustomResourceDefinitions, so
// what is declared is held to the schema that operator has. It does not
// run: where a test needs it, the test writes the status it would.

var (
	gvrExternalSecret = schema.GroupVersionResource{Group: cnpg.ExternalSecretsGroup, Version: cnpg.ExternalSecretsVersion, Resource: "externalsecrets"}
	gvrPassword       = schema.GroupVersionResource{Group: cnpg.GeneratorsGroup, Version: cnpg.GeneratorsVersion, Resource: "passwords"}
)

// synced writes the status of an ExternalSecret whose Secret is made.
func (a api) synced(t *testing.T, ns, name string) {
	t.Helper()
	obj := a.get(t, gvrExternalSecret, ns, name)
	obj.Object["status"] = map[string]any{"conditions": []any{map[string]any{
		"type": "Ready", "status": "True", "reason": "SecretSynced", "message": "secret synced",
		"lastTransitionTime": time.Now().UTC().Format(time.RFC3339),
	}}}
	_, err := a.objects.Resource(gvrExternalSecret).Namespace(ns).UpdateStatus(context.Background(), obj, metav1.UpdateOptions{FieldManager: "operator"})
	require.NoError(t, err)
}

// made writes the status CloudNativePG would on everything of external it
// makes: the Cluster has a primary, and the role and the database are
// applied.
func (a api) made(t *testing.T, ns string) {
	t.Helper()
	a.serving(t, ns, "clustarr-postgres")
	a.operate(t, gvrRole, ns, "clustarr-postgres-clustarr-ro", map[string]any{"applied": true})
	a.operate(t, gvrDatabase, ns, "clustarr-postgres-clustarr", map[string]any{"applied": true})
}

// waited is what a Wait that is given a moment ends with.
func waited(c cnpg.Client, s cnpg.Settled) error {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	return c.Wait(ctx, s)
}

func TestDeclareHasExternalSecretsMakeThePasswords(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "external-made")
	ctx := context.Background()
	d := parse(t, external).With(need)
	settled, err := c.Declare(ctx, d)
	require.NoError(t, err)

	// No password is drawn here.
	secrets, err := a.core.CoreV1().Secrets(c.Namespace).List(ctx, metav1.ListOptions{})
	require.NoError(t, err)
	assert.Empty(t, secrets.Items)

	generator := a.get(t, gvrPassword, c.Namespace, "clustarr-postgres-password")
	assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(generator))
	length, _, _ := unstructured.NestedInt64(generator.Object, "spec", "length")
	assert.EqualValues(t, 40, length)

	ro := a.get(t, gvrExternalSecret, c.Namespace, "clustarr-postgres-ro")
	assert.Equal(t, map[string]string{"clustarr-postgres": "Apply"}, managers(ro))
	assert.Equal(t, "clustarr_ro", templateData(t, ro)["username"])
	policy, _, _ := unstructured.NestedString(ro.Object, "spec", "refreshPolicy")
	assert.Equal(t, "CreatedOnce", policy)
	a.get(t, gvrExternalSecret, c.Namespace, "clustarr-seaweedfs-filer-store")

	// The manager does not start on a role whose password is not made.
	a.made(t, c.Namespace)
	err = waited(c, settled)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, "ExternalSecret clustarr-seaweedfs-filer-store: not synced yet")
	require.ErrorContains(t, err, "ExternalSecret clustarr-postgres-ro: not synced yet")
	a.synced(t, c.Namespace, "clustarr-seaweedfs-filer-store")
	err = waited(c, settled)
	require.ErrorContains(t, err, "ExternalSecret clustarr-postgres-ro: not synced yet")
	assert.NotContains(t, err.Error(), "clustarr-seaweedfs-filer-store")
	a.synced(t, c.Namespace, "clustarr-postgres-ro")
	require.NoError(t, waited(c, settled))

	// Declared again, as at every start, with the Secrets External Secrets
	// made by then: the ExternalSecrets are the declaration's still, and
	// the same declaration is no write.
	for _, name := range []string{"clustarr-seaweedfs-filer-store", "clustarr-postgres-ro"} {
		_, err := a.core.CoreV1().Secrets(c.Namespace).Create(ctx, &corev1.Secret{
			Name: name, Namespace: c.Namespace, Type: corev1.SecretTypeBasicAuth,
			StringData: map[string]string{"username": "u", "password": "generated"},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	c.Postgres = newServer(t).connect
	before := map[string]string{
		"generator": generator.GetResourceVersion(),
		"ro":        a.get(t, gvrExternalSecret, c.Namespace, "clustarr-postgres-ro").GetResourceVersion(),
	}
	require.NoError(t, declare(ctx, c, d))
	assert.Equal(t, before["generator"], a.get(t, gvrPassword, c.Namespace, "clustarr-postgres-password").GetResourceVersion())
	assert.Equal(t, before["ro"], a.get(t, gvrExternalSecret, c.Namespace, "clustarr-postgres-ro").GetResourceVersion())

	// And a change to it is declared.
	d.ExternalSecrets.Spec = map[string]any{"refreshInterval": "24h"}
	require.NoError(t, declare(ctx, c, d))
	ro = a.get(t, gvrExternalSecret, c.Namespace, "clustarr-postgres-ro")
	interval, _, _ := unstructured.NestedString(ro.Object, "spec", "refreshInterval")
	assert.Equal(t, "24h", interval)
	_, has, _ := unstructured.NestedString(ro.Object, "spec", "refreshPolicy")
	assert.False(t, has, "a field the declaration stops stating is let go")
}

// External Secrets writes a generated password over whatever a Secret holds
// the first time it syncs. An install that turns it on has Secrets whose
// passwords its processes hold: they stay.
func TestDeclareLeavesASecretThatWasThereOutOfExternalSecrets(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "external-kept")
	ctx := context.Background()
	theirs := &corev1.Secret{
		Name: "clustarr-seaweedfs-filer-store", Namespace: c.Namespace,
		Type:       corev1.SecretTypeBasicAuth,
		StringData: map[string]string{"username": "seaweedfs", "password": "the-filers-hold-this"},
	}
	_, err := a.core.CoreV1().Secrets(c.Namespace).Create(ctx, theirs, metav1.CreateOptions{})
	require.NoError(t, err)

	settled, err := c.Declare(ctx, parse(t, external).With(need))
	require.NoError(t, err)
	_, err = a.objects.Resource(gvrExternalSecret).Namespace(c.Namespace).Get(ctx, "clustarr-seaweedfs-filer-store", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "no ExternalSecret for a Secret that was there: %v", err)
	got, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, "clustarr-seaweedfs-filer-store", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "the-filers-hold-this", string(got.Data["password"]))
	a.get(t, gvrExternalSecret, c.Namespace, "clustarr-postgres-ro")
	a.get(t, gvrPassword, c.Namespace, "clustarr-postgres-password")

	// Nothing is waited for on its account.
	a.made(t, c.Namespace)
	a.synced(t, c.Namespace, "clustarr-postgres-ro")
	require.NoError(t, waited(c, settled))
}

// With every Secret there already, nothing is asked of External Secrets,
// which need not be installed for the declaration to be made.
func TestDeclareAsksNothingOfExternalSecretsWhenEverySecretIsThere(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "external-none")
	ctx := context.Background()
	for _, name := range []string{"clustarr-seaweedfs-filer-store", "clustarr-postgres-ro"} {
		_, err := a.core.CoreV1().Secrets(c.Namespace).Create(ctx, &corev1.Secret{
			Name: name, Namespace: c.Namespace, Type: corev1.SecretTypeBasicAuth,
			StringData: map[string]string{"username": "u", "password": "p"},
		}, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	settled, err := c.Declare(ctx, parse(t, external).With(need))
	require.NoError(t, err)
	_, err = a.objects.Resource(gvrPassword).Namespace(c.Namespace).Get(ctx, "clustarr-postgres-password", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err), "no generator with nothing to generate: %v", err)
	a.made(t, c.Namespace)
	require.NoError(t, waited(c, settled))
}

// A Secret External Secrets makes of a template is the Secret that is made
// here without it, key for key, label for label: what reads the one reads
// the other.
func TestAnExternalSecretsTemplateIsTheSecretMadeHere(t *testing.T) {
	a := newAPI(t)
	c := a.namespace(t, "external-same")
	ctx := context.Background()
	d := parse(t, external).With(need)
	drawnHere := d
	drawnHere.ExternalSecrets = nil
	require.NoError(t, declare(ctx, c, drawnHere))

	for _, name := range []string{"clustarr-seaweedfs-filer-store", "clustarr-postgres-ro"} {
		made, err := a.core.CoreV1().Secrets(c.Namespace).Get(ctx, name, metav1.GetOptions{})
		require.NoError(t, err)
		es := byKind(first(t, d).Objects(c.Namespace), cnpg.KindExternalSecret, name)
		require.NotNil(t, es)
		want := map[string]string{}
		for k, v := range made.Data {
			want[k] = string(v)
		}
		got := map[string]string{}
		for k, v := range templateData(t, es) {
			got[k] = rendered(t, v, string(made.Data["password"]))
		}
		assert.Equal(t, want, got, name)
		labels, _, _ := unstructured.NestedStringMap(es.Object, "spec", "target", "template", "metadata", "labels")
		assert.Equal(t, made.Labels, labels, name)
		kind, _, _ := unstructured.NestedString(es.Object, "spec", "target", "template", "type")
		assert.Equal(t, string(made.Type), kind, name)
	}
}
