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
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/tracing"
	"github.com/mediactl/clustarr/pkg/postgres/cnpg"
	"github.com/mediactl/clustarr/test/installtest"
)

// The manager's own container takes its address from a Secret by a
// reference the chart marks optional where this command runs first in its
// pod (owner, 2026-12-30), so the kubelet starts it with or without the
// Secret: the command is what holds it. A first install, the test in the
// operator's place: the declare has not ended when everything it declared
// is made, nor when the Secret is there without the key, and ends when the
// key --address-secret and --address-key name holds an address.
func TestPostgresDeclareEndsOnlyWhenTheAddressIsInTheSecretItsFlagsName(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CLUSTARR_REQUIRE_TOOLS") == "1" {
			t.Fatal("KUBEBUILDER_ASSETS is unset and CLUSTARR_REQUIRE_TOOLS=1")
		}
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	env := &envtest.Environment{CRDs: installtest.CloudNativePGCRDs(t, cnpg.KindCluster, cnpg.KindDatabaseRole, cnpg.KindDatabase)}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, env.Stop()) })
	objects, err := dynamic.NewForConfig(cfg)
	require.NoError(t, err)
	core, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	const ns = "default"

	file := filepath.Join(t.TempDir(), "postgres.yaml")
	require.NoError(t, os.WriteFile(file, []byte(`
cluster:
  metadata: {name: clustarr-postgres}
  spec: {instances: 1, storage: {size: 1Gi}}
`), 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runPostgresDeclare(ctx, logging.Options{}, tracing.Options{}, postgresOptions{
			File: file, Namespace: ns, Database: "clustarr", Owner: "clustarr",
			// Not the Cluster's own application Secret, nor its key: the
			// installer's, as library.existingSecret and secretKey name them.
			AddressSecret: "pg-manager", AddressKey: "dsn",
			Every: 20 * time.Millisecond, RESTConfig: cfg,
		})
	}()
	waiting := func(why string) {
		t.Helper()
		select {
		case err := <-done:
			require.Failf(t, "the declare ended", "%s: %v", why, err)
		case <-time.After(750 * time.Millisecond):
		}
	}

	// The operator makes the primary and the manager's database.
	clusters := objects.Resource(schema.GroupVersionResource{Group: cnpg.Group, Version: cnpg.Version, Resource: "clusters"}).Namespace(ns)
	databases := objects.Resource(schema.GroupVersionResource{Group: cnpg.Group, Version: cnpg.Version, Resource: "databases"}).Namespace(ns)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		cluster, err := clusters.Get(ctx, "clustarr-postgres", metav1.GetOptions{})
		require.NoError(c, err)
		cluster.Object["status"] = map[string]any{"currentPrimary": "clustarr-postgres-1"}
		_, err = clusters.UpdateStatus(ctx, cluster, metav1.UpdateOptions{})
		require.NoError(c, err)
		made, err := databases.List(ctx, metav1.ListOptions{})
		require.NoError(c, err)
		require.Len(c, made.Items, 1, "the manager's own database")
		for i := range made.Items {
			db := &made.Items[i]
			db.Object["status"] = map[string]any{"applied": true, "observedGeneration": db.GetGeneration()}
			_, err = databases.UpdateStatus(ctx, db, metav1.UpdateOptions{})
			require.NoError(c, err)
		}
	}, 30*time.Second, 50*time.Millisecond)
	waiting("everything declared is made, and no Secret holds the address")

	secret, err := core.CoreV1().Secrets(ns).Create(ctx, &corev1.Secret{
		Name: "pg-manager",
		Data: map[string][]byte{"username": []byte("clustarr"), "password": []byte("hunter2")},
	}, metav1.CreateOptions{})
	require.NoError(t, err)
	waiting("the Secret is there, without the key")

	secret.Data["dsn"] = []byte("postgresql://clustarr:hunter2@clustarr-postgres-rw:5432/clustarr")
	_, err = core.CoreV1().Secrets(ns).Update(ctx, secret, metav1.UpdateOptions{})
	require.NoError(t, err)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		require.Fail(t, "the declare did not end once the key held the address")
	}
}
