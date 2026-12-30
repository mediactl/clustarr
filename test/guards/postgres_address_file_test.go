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
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/mediactl/clustarr/test/installtest"
)

// A process that is given a database's address through its environment
// alone holds the password the Secret had when its container started, for
// as long as it runs: a password that is rotated locks it out at its next
// connection, and nothing restarts it (owner, 2026-12-30: "Read the
// password at each connection (no restart)"). So every such variable has
// the file beside it, which the process reads for every connection it
// opens (pkg/postgres, File) and the kubelet rewrites when the Secret
// changes:
//
//   - <VARIABLE>_FILE names it;
//   - the container mounts its directory whole, since a subPath mount is
//     never rewritten;
//   - the volume is the variable's own Secret and key, optional exactly
//     where the variable's reference is.
//
// A new workload that reads a database's address is held to it by the
// count below not being the whole of the check: the rule is over every
// container either installer renders.
func addressFiles(t *testing.T, out []byte) []string {
	t.Helper()
	var found []string
	for _, o := range installtest.Objects(t, out) {
		at := []string{"spec", "template"}
		switch o.GetKind() {
		case "Deployment", "StatefulSet", "DaemonSet", "Job":
		case "CronJob":
			at = []string{"spec", "jobTemplate", "spec", "template"}
		default:
			continue
		}
		raw, has, err := unstructured.NestedMap(o.Object, at...)
		require.NoError(t, err)
		require.True(t, has, "%s %s has no pod template", o.GetKind(), o.GetName())
		var pod corev1.PodTemplateSpec
		require.NoError(t, runtime.DefaultUnstructuredConverter.FromUnstructured(raw, &pod))
		volumes := map[string]corev1.Volume{}
		for _, v := range pod.Spec.Volumes {
			volumes[v.Name] = v
		}
		for _, c := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
			env := map[string]corev1.EnvVar{}
			for _, e := range c.Env {
				env[e.Name] = e
			}
			for _, e := range c.Env {
				if !strings.HasSuffix(e.Name, "_DSN") || e.ValueFrom == nil || e.ValueFrom.SecretKeyRef == nil {
					continue
				}
				ref := e.ValueFrom.SecretKeyRef
				who := o.GetName() + "/" + c.Name + " " + e.Name
				file := env[e.Name+"_FILE"].Value
				if !assert.NotEmpty(t, file, "%s is read from the environment alone: a rotated password locks the process out", who) {
					continue
				}
				var mount *corev1.VolumeMount
				for i := range c.VolumeMounts {
					if c.VolumeMounts[i].MountPath == path.Dir(file) {
						mount = &c.VolumeMounts[i]
					}
				}
				if !assert.NotNil(t, mount, "%s: nothing is mounted at %s", who, path.Dir(file)) {
					continue
				}
				assert.Empty(t, mount.SubPath+mount.SubPathExpr, "%s: a subPath mount is never rewritten", who)
				assert.True(t, mount.ReadOnly, "%s", who)
				secret := volumes[mount.Name].Secret
				if !assert.NotNil(t, secret, "%s: volume %s is not a Secret", who, mount.Name) {
					continue
				}
				assert.Equal(t, ref.Name, secret.SecretName, "%s: the file is of another Secret than the variable", who)
				assert.Equal(t, []corev1.KeyToPath{{Key: ref.Key, Path: path.Base(file)}}, secret.Items, "%s: the file is not the variable's key", who)
				assert.Equal(t, ref.Optional != nil && *ref.Optional, secret.Optional != nil && *secret.Optional,
					"%s: the volume and the variable must be held, or not, alike", who)
				found = append(found, who+" = "+file)
			}
		}
	}
	sort.Strings(found)
	return found
}

func TestEveryDatabaseAddressIsAlsoAFile(t *testing.T) {
	chart := []string{
		"clustarr-agent-catalog/agent-catalog CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
		"clustarr-agent-events/agent-events CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
		"clustarr-agent-import/agent-import CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
		"clustarr-agent-index/agent-index CLUSTARR_INDEX_DSN = /var/run/secrets/clustarr/index/address",
		"clustarr-agent-metadata/agent-metadata CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
		"clustarr-livetv/livetv CLUSTARR_LIVETV_DSN = /var/run/secrets/clustarr/livetv/address",
		"clustarr-manager/manager CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
	}
	whole := []string{
		"--set", "postgres.enabled=true", "--set", "seaweedfs.enabled=true", "--set", "cluster-plex.enabled=true",
		"--set", "library.readOnly.role=clustarr_ro", "--set", "library.readOnly.existingSecret=pg-ro",
		"--set", "library.livetv.role=clustarr_livetv", "--set", "library.livetv.existingSecret=pg-livetv",
	}
	t.Run("the chart", func(t *testing.T) {
		assert.Equal(t, chart, addressFiles(t, installtest.RenderChart(t, whole...)))
	})
	t.Run("the chart, the manager declaring its database", func(t *testing.T) {
		assert.Equal(t, chart, addressFiles(t, installtest.RenderChart(t, declaredOn(whole...)...)))
	})
	t.Run("the chart, a Secret and key of the installer's", func(t *testing.T) {
		assert.Equal(t, chart, addressFiles(t, installtest.RenderChart(t, append(append([]string{}, whole...),
			"--set", "library.existingSecret=pg-manager", "--set", "library.secretKey=dsn",
			"--set", "library.livetv.secretKey=address")...)))
	})
	t.Run("kustomize", func(t *testing.T) {
		kustomize := installtest.FindTool(t, "kustomize")
		root, err := filepath.Abs("../..")
		require.NoError(t, err)
		assert.Equal(t, []string{
			"agent-catalog/agent-catalog CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
			"agent-events/agent-events CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
			"agent-import/agent-import CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
			"agent-index/agent-index CLUSTARR_INDEX_DSN = /var/run/secrets/clustarr/index/address",
			"agent-metadata/agent-metadata CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
			"manager/manager CLUSTARR_LIBRARY_DSN = /var/run/secrets/clustarr/library/address",
		}, addressFiles(t, installtest.Run(t, root, kustomize, "build", buildPostgresKustomizeOverlay(t, root))))
	})
}
