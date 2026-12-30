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
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/test/installtest"
)

// Who may start without its database's Secret (owner, 2026-12-30: "this way
// the init container can populate the external secret and wait for the
// secret before the container runs", and of every other workload "we should
// not set the ref as optional - in order to block them running until they
// can connect").
//
// A required reference has the kubelet hold a container until the Secret
// is there. An optional one starts it without, and the environment is read
// once: a pod that started so runs without its address until its next
// restart. So one reference is optional, the manager's where its own pod
// declares the database, because there the declaring init container ends
// only when that Secret's key holds an address.
//
// A database's address is also a file in the pod, the same Secret's key as
// a volume (TestEveryDatabaseAddressIsAlsoAFile): a volume is a reference
// as the variable is, held by the kubelet when required, so each is in the
// list below and optional exactly where its variable is.

// secretRef is one container's reference to a Secret.
type secretRef struct {
	Workload, Container, Var, Secret, Key string
	Optional                              bool
}

// secretRefs are the Secret references of every pod a render makes:
// environment variables, whole-Secret environments and volumes.
func secretRefs(t *testing.T, out []byte) []secretRef {
	t.Helper()
	var refs []secretRef
	for _, o := range installtest.Objects(t, out) {
		path := []string{"spec", "template"}
		switch o.GetKind() {
		case "Deployment", "StatefulSet", "DaemonSet", "Job":
		case "CronJob":
			path = []string{"spec", "jobTemplate", "spec", "template"}
		default:
			continue
		}
		raw, has, err := unstructured.NestedMap(o.Object, path...)
		require.NoError(t, err)
		require.True(t, has, "%s %s has no pod template", o.GetKind(), o.GetName())
		var pod corev1.PodTemplateSpec
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &pod))
		optional := func(b *bool) bool { return b != nil && *b }
		for _, c := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
			for _, e := range c.Env {
				if e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil {
					continue
				}
				r := e.ValueFrom.SecretKeyRef
				refs = append(refs, secretRef{o.GetName(), c.Name, e.Name, r.Name, r.Key, optional(r.Optional)})
			}
			for _, e := range c.EnvFrom {
				if e.SecretRef != nil {
					refs = append(refs, secretRef{o.GetName(), c.Name, "", e.SecretRef.Name, "", optional(e.SecretRef.Optional)})
				}
			}
		}
		for _, v := range pod.Spec.Volumes {
			if v.Secret != nil {
				// A volume of one key reads that key, as a variable does.
				key := ""
				if len(v.Secret.Items) == 1 {
					key = v.Secret.Items[0].Key
				}
				refs = append(refs, secretRef{o.GetName(), "", v.Name, v.Secret.SecretName, key, optional(v.Secret.Optional)})
			}
			if v.Projected == nil {
				continue
			}
			for _, s := range v.Projected.Sources {
				if s.Secret != nil {
					refs = append(refs, secretRef{o.GetName(), "", v.Name, s.Secret.Name, "", optional(s.Secret.Optional)})
				}
			}
		}
	}
	return refs
}

func TestOnlyTheDeclaringManagerMayStartBeforeItsDatabasesSecret(t *testing.T) {
	// Every consumer of a database's Secret the chart has: the library
	// store's readers each on a role and Secret of its own, the release
	// index, the Live TV rows, the filers' store and Plex.
	whole := []string{
		"--set", "postgres.enabled=true",
		"--set", "seaweedfs.enabled=true",
		"--set", "cluster-plex.enabled=true",
		"--set", "library.readOnly.role=clustarr_ro", "--set", "library.readOnly.existingSecret=pg-ro",
		"--set", "library.livetv.role=clustarr_livetv", "--set", "library.livetv.existingSecret=pg-livetv",
	}
	// The Secrets that hold a database's address or password: each
	// Cluster's own application Secret, by the Clusters the chart renders
	// where it renders them, the two named above, and the filers'.
	databases := map[string]bool{"pg-ro": true, "pg-livetv": true}
	rendered := installtest.RenderChart(t, whole...)
	for _, o := range cnpgObjects(t, rendered) {
		if o.GetKind() == "Cluster" {
			databases[o.GetName()+"-app"] = true
		}
	}
	require.Len(t, databases, 4, "the manager's Cluster and Plex's: %v", databases)
	for _, r := range secretRefs(t, rendered) {
		if r.Var == "WEED_POSTGRES2_PASSWORD" {
			databases[r.Secret] = true
		}
	}
	require.Len(t, databases, 5, "and the filers' store: %v", databases)

	// who holds a reference to a database's Secret, and which of them are
	// optional.
	consumers := func(out []byte) (all, optional []string) {
		for _, r := range secretRefs(t, out) {
			if !databases[r.Secret] {
				continue
			}
			line := r.Workload + "/" + r.Container + " " + r.Var + " <- " + r.Secret + "/" + r.Key
			all = append(all, line)
			if r.Optional {
				optional = append(optional, line)
			}
		}
		sort.Strings(all)
		sort.Strings(optional)
		return all, optional
	}
	// A line with no container is a volume of the pod's.
	every := []string{
		"clustarr-agent-catalog/ library-address <- pg-ro/uri",
		"clustarr-agent-catalog/agent-catalog CLUSTARR_LIBRARY_DSN <- pg-ro/uri",
		"clustarr-agent-events/ library-address <- pg-ro/uri",
		"clustarr-agent-events/agent-events CLUSTARR_LIBRARY_DSN <- pg-ro/uri",
		"clustarr-agent-import/ library-address <- pg-ro/uri",
		"clustarr-agent-import/agent-import CLUSTARR_LIBRARY_DSN <- pg-ro/uri",
		"clustarr-agent-index/ index-address <- clustarr-postgres-app/uri",
		"clustarr-agent-index/agent-index CLUSTARR_INDEX_DSN <- clustarr-postgres-app/uri",
		"clustarr-agent-metadata/ library-address <- pg-ro/uri",
		"clustarr-agent-metadata/agent-metadata CLUSTARR_LIBRARY_DSN <- pg-ro/uri",
		"clustarr-livetv/ livetv-address <- pg-livetv/uri",
		"clustarr-livetv/livetv CLUSTARR_LIVETV_DSN <- pg-livetv/uri",
		"clustarr-manager/ library-address <- clustarr-postgres-app/uri",
		"clustarr-manager/manager CLUSTARR_LIBRARY_DSN <- clustarr-postgres-app/uri",
		"clustarr-seaweedfs-filer/seaweedfs WEED_POSTGRES2_PASSWORD <- clustarr-seaweedfs-filer-store/password",
		"plex/plex CLUSTERPLEX_POSTGRES_PASSWORD <- clustarr-plex-db-app/password",
	}

	for name, tc := range map[string]struct {
		args     []string
		optional []string
	}{
		// The chart renders the Clusters: no pod has an init container
		// that waits, so the kubelet holds every one of them.
		"rendered by the chart": {args: whole},
		"declared by the manager": {
			args: declaredOn(whole...),
			// Its address twice over: a required volume would hold the
			// pod before the init container that has the Secret made.
			optional: []string{
				"clustarr-manager/ library-address <- clustarr-postgres-app/uri",
				"clustarr-manager/manager CLUSTARR_LIBRARY_DSN <- clustarr-postgres-app/uri",
			},
		},
		// Plex's database alone is declared: the manager's pod declares
		// it, and nothing in that pod waits for the manager's own.
		"only Plex's declared": {args: append(append([]string{}, whole...), "--set", "cluster-plex.postgres.cnpg.enabled=true")},
	} {
		t.Run(name, func(t *testing.T) {
			all, optional := consumers(installtest.RenderChart(t, tc.args...))
			assert.Equal(t, every, all, "the list above is every reference to a database's Secret; a new one is required unless it is the declaring manager's")
			assert.Equal(t, tc.optional, optional)
		})
	}

	// What the declaring init container waits for is the key the manager
	// reads, under a Secret and key of the installer's own too: the
	// optional reference is safe only while the two are one.
	out := installtest.RenderChart(t, declaredOn("--set", "library.existingSecret=pg-manager", "--set", "library.secretKey=dsn")...)
	var read *corev1.SecretKeySelector
	var mounted string
	for _, r := range secretRefs(t, out) {
		if r.Workload == "clustarr-manager" && r.Var == "CLUSTARR_LIBRARY_DSN" {
			read = &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: r.Secret}, Key: r.Key}
			assert.True(t, r.Optional)
		}
		if r.Workload == "clustarr-manager" && r.Var == "library-address" {
			mounted = r.Secret + "/" + r.Key
			assert.True(t, r.Optional)
		}
	}
	require.NotNil(t, read)
	assert.Equal(t, "pg-manager/dsn", mounted, "the file the manager reads is that key too")
	assert.Equal(t, []string{"--address-secret=" + read.Name, "--address-key=" + read.Key}, declareArgs(t, out, "postgres.yaml"))
	assert.Equal(t, "pg-manager/dsn", read.Name+"/"+read.Key)
}
