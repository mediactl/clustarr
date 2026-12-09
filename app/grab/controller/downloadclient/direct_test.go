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

package downloadclient

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	appsv1ac "k8s.io/client-go/applyconfigurations/apps/v1"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/binpath"
)

func directClient(name string) *downloadv1alpha1.DownloadClient {
	return &downloadv1alpha1.DownloadClient{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: downloadv1alpha1.DownloadClientSpec{
			Protocol: commonv1alpha1.ProtocolDirect,
			Direct:   &downloadv1alpha1.DirectSpec{},
		},
	}
}

// buildDirectStatefulSet is the direct engine's workload as the reconciler
// builds it: one replica, no Secret to hash.
func buildDirectStatefulSet(dc *downloadv1alpha1.DownloadClient, rt EngineRuntime) *appsv1ac.StatefulSetApplyConfiguration {
	return buildEngineStatefulSet(dc, directReplicas, dc.Name+"-engine", "img", "/data", "/scratch", "clustarr-data", rt, nil, fakeOwnerRef())
}

// A direct client's engine is the agent's direct-engine domain, named
// ordinal 0: one engine, whatever the client is called (ADR-0031).
func TestDirectEngineCommand(t *testing.T) {
	published := directClient("http")
	published.Spec.Direct.PublishDir = "/data/direct/complete"
	scratched := directClient("my-http")
	scratched.Spec.Direct.Scratch = &downloadv1alpha1.ScratchSpec{Path: "/data/direct/incomplete"}
	for name, tc := range map[string]struct {
		dc   *downloadv1alpha1.DownloadClient
		want []string
	}{
		"plain":   {directClient("http"), []string{"--domain=direct-engine", "--engine=http-0", "--data-dir=/data", "--scratch-dir=/scratch"}},
		"publish": {published, []string{"--domain=direct-engine", "--engine=http-0", "--data-dir=/data", "--scratch-dir=/scratch", "--publish-dir=/data/direct/complete"}},
		"scratch": {scratched, []string{"--domain=direct-engine", "--engine=my-http-0", "--data-dir=/data", "--scratch-dir=/data/direct/incomplete"}},
	} {
		t.Run(name, func(t *testing.T) {
			cmd, args := EngineCommand(tc.dc, "/data", "/scratch")
			assert.Equal(t, []string{binpath.Agent}, cmd)
			assert.Equal(t, tc.want, args)
		})
	}
}

// The workload is a StatefulSet of one, with the data mount, a scratch
// volume and /tmp, and the memory limit a direct engine needs: it streams a
// file to disk and holds none of it.
func TestBuildDirectStatefulSetShape(t *testing.T) {
	sts := buildDirectStatefulSet(directClient("http"), EngineRuntime{})
	require.NotNil(t, sts.Spec.Replicas)
	assert.Equal(t, int32(1), *sts.Spec.Replicas)

	require.Len(t, sts.Spec.Template.Spec.Containers, 1)
	c := sts.Spec.Template.Spec.Containers[0]
	assert.Equal(t, []string{binpath.Agent}, c.Command)
	assert.Equal(t, []string{"--domain=direct-engine", "--engine=http-0", "--data-dir=/data", "--scratch-dir=/scratch"}, c.Args)

	mounted := map[string]string{}
	for _, m := range c.VolumeMounts {
		mounted[*m.MountPath] = *m.Name
	}
	assert.Equal(t, map[string]string{"/data": dataVolumeName, "/scratch": scratchVolumeName, tmpDir: tmpVolumeName}, mounted)
	env := envOf(c.Env)
	assert.Equal(t, "fieldRef:spec.nodeName", env["NODE_NAME"], "the engine names its node in its record")

	require.NotNil(t, c.Resources)
	limit := (*c.Resources.Limits)[corev1.ResourceMemory]
	assert.Equal(t, DefaultDirectMemoryLimit, limit.String())
	request := (*c.Resources.Requests)[corev1.ResourceMemory]
	assert.Equal(t, "512Mi", request.String())

	// spec.resources still wins.
	own := directClient("http")
	own.Spec.Resources.Limits = corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}
	c = buildDirectStatefulSet(own, EngineRuntime{}).Spec.Template.Spec.Containers[0]
	limit = (*c.Resources.Limits)[corev1.ResourceMemory]
	assert.Equal(t, "1Gi", limit.String())

	// A scratch path on the data volume mounts no scratch volume.
	onData := directClient("http")
	onData.Spec.Direct.Scratch = &downloadv1alpha1.ScratchSpec{Path: "/data/direct/incomplete"}
	c = buildDirectStatefulSet(onData, EngineRuntime{}).Spec.Template.Spec.Containers[0]
	for _, m := range c.VolumeMounts {
		assert.NotEqual(t, scratchVolumeName, *m.Name, "the working area is a directory of the data mount")
	}
}

// Both directories an engine is told must be on the data mount: a publish
// is a rename, and a rename does not cross a mount.
func TestValidateEngineDirsCoversDirect(t *testing.T) {
	dc := directClient("http")
	require.NoError(t, validateEngineDirs(dc, "/data"), "no directories set")
	dc.Spec.Direct.Scratch = &downloadv1alpha1.ScratchSpec{Path: "/data/direct/incomplete"}
	dc.Spec.Direct.PublishDir = "/data/direct/complete"
	require.NoError(t, validateEngineDirs(dc, "/data"))

	dc.Spec.Direct.Scratch.Path = "/data2/direct/incomplete"
	err := validateEngineDirs(dc, "/data")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec.direct.scratch.path")

	dc.Spec.Direct.Scratch.Path = "/data/direct/incomplete"
	dc.Spec.Direct.PublishDir = "/scratch/out"
	err = validateEngineDirs(dc, "/data")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "spec.direct.publishDir")
}

// The stall and download timeouts are the manager's judgement on a
// transfer's record: changing one restarts no engine. What the engine reads
// at start does.
func TestTheDirectConfigHashIgnoresTheManagersTimeouts(t *testing.T) {
	dc := directClient("http")
	base := engineConfigHash(dc, nil)
	dc.Spec.Direct.StallTimeout = &metav1.Duration{Duration: 10 * time.Minute}
	dc.Spec.Direct.DownloadTimeout = &metav1.Duration{Duration: time.Hour}
	assert.Equal(t, base, engineConfigHash(dc, nil))
	dc.Spec.Direct.MaxActive = new(int32(7))
	assert.NotEqual(t, base, engineConfigHash(dc, nil))
}
