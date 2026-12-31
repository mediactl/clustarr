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

package controller

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	metav1ac "k8s.io/client-go/applyconfigurations/meta/v1"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
)

func recommender() *clustarrv1.Model {
	class := "local-path"
	return &clustarrv1.Model{
		Name: "recommender", Namespace: "clustarr-system", Generation: 1,
		Spec: clustarrv1.ModelSpec{
			Source:        "hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS",
			ContextTokens: 32768,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("1"), corev1.ResourceMemory: resource.MustParse("32Gi")},
				Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("6"), corev1.ResourceMemory: resource.MustParse("32Gi")},
			},
			GPU: &clustarrv1.ModelGPU{Count: 1, RuntimeClassName: "nvidia"},
			Placement: clustarrv1.ModelPlacement{
				NodeSelector:      map[string]string{"nvidia.com/gpu.present": "true"},
				Tolerations:       []corev1.Toleration{{Key: "gpu", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}},
				PriorityClassName: "models",
			},
			Cache: &clustarrv1.ModelCache{StorageClassName: &class, Size: resource.MustParse("200Gi")},
			Mode:  clustarrv1.ModelModeAwake,
		},
	}
}

var testRuntime = Runtime{Image: "example.test/model:1", Service: "clustarr-models"}

func TestParseSource(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    Source
		wantErr bool
	}{
		{in: "hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS", want: Source{HF: "unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS"}},
		{in: "hf://ggml-org/gpt-oss-20b-GGUF", want: Source{HF: "ggml-org/gpt-oss-20b-GGUF"}},
		{in: "pvc://weights/qwen/model.gguf", want: Source{Claim: "weights", Path: "qwen/model.gguf"}},
		{in: "hf://norepository", wantErr: true},
		{in: "pvc://claimonly", wantErr: true},
		{in: "https://example.test/model.gguf", wantErr: true},
		{in: "", wantErr: true},
	} {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseSource(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// The engine's line is cmd/model's: a --flag=value word for each setting,
// none for one left unset but the GPU layers, which follow spec.gpu.
func TestArgs(t *testing.T) {
	base := []string{"--bind-address=:8080", "--name=recommender"}
	hf := []string{"--source=hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS", "--cache=/models"}
	line := slices.Concat[[]string]
	bare := func(s *clustarrv1.ModelSpec) {
		*s = clustarrv1.ModelSpec{Source: s.Source, GPU: s.GPU}
	}
	for _, tc := range []struct {
		name string
		set  func(*clustarrv1.ModelSpec)
		want []string
	}{
		{"an hf source with a GPU puts every layer on it", bare, line(base, hf, []string{"--gpu-layers=-1"})},
		{"no GPU puts none", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.GPU = nil
		}, line(base, hf, []string{"--gpu-layers=0"})},
		{"gpuLayers wins over spec.gpu", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.GPULayers = new(int32(30))
		}, line(base, hf, []string{"--gpu-layers=30"})},
		{"gpuLayers 0 with a GPU is none", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.GPULayers = new(int32(0))
		}, line(base, hf, []string{"--gpu-layers=0"})},
		{"a pvc source names its file and has no cache", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.Source = "pvc://weights/qwen/model.gguf"
		}, line(base, []string{"--file=/model/qwen/model.gguf", "--gpu-layers=-1"})},
		{"one slot, no threads and no experts are not written", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.Slots = 1
		}, line(base, hf, []string{"--gpu-layers=-1"})},
		{"every setting", func(s *clustarrv1.ModelSpec) {
			s.Slots, s.Threads, s.CPUExpertLayers = 4, 6, 14
			s.CPUTensors = []string{"per_layer_token_embd", "blk\\.0\\..*"}
			s.LazyLoad = clustarrv1.ModelLazyLoadOff
		}, line(base, hf, []string{
			"--context-tokens=32768", "--slots=4", "--threads=6", "--gpu-layers=-1", "--cpu-expert-layers=14",
			"--cpu-tensor=per_layer_token_embd", "--cpu-tensor=blk\\.0\\..*", "--lazy=off",
		})},
		{"lazy load auto", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.LazyLoad = clustarrv1.ModelLazyLoadAuto
		}, line(base, hf, []string{"--gpu-layers=-1", "--lazy=auto"})},
		{"lazy load on", func(s *clustarrv1.ModelSpec) {
			bare(s)
			s.LazyLoad = clustarrv1.ModelLazyLoadOn
		}, line(base, hf, []string{"--gpu-layers=-1", "--lazy=on"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := recommender()
			tc.set(&m.Spec)
			src, err := ParseSource(m.Spec.Source)
			require.NoError(t, err)
			assert.Equal(t, tc.want, Args(m, src))
		})
	}
}

func owner() *metav1ac.OwnerReferenceApplyConfiguration {
	return metav1ac.OwnerReference().WithAPIVersion("clustarr.io/v1alpha1").WithKind("Model").WithName("recommender").WithUID("uid-1").WithController(true)
}

func TestBuildStatefulSet(t *testing.T) {
	m := recommender()
	src, err := ParseSource(m.Spec.Source)
	require.NoError(t, err)
	sts := BuildStatefulSet(m, src, 1, testRuntime, owner())

	assert.Equal(t, "model-recommender", *sts.Name)
	assert.Equal(t, "clustarr-system", *sts.Namespace)
	require.Len(t, sts.OwnerReferences, 1)
	spec := sts.Spec
	assert.Equal(t, int32(1), *spec.Replicas)
	assert.Equal(t, "clustarr-models", *spec.ServiceName, "the pod answers under the chart's headless Service")
	assert.Equal(t, appsv1.ParallelPodManagement, *spec.PodManagementPolicy, "a pod that never becomes ready must still be replaced by a fixed template")
	assert.Equal(t, map[string]string{LabelComponent: ComponentModel, LabelModel: "recommender"}, spec.Selector.MatchLabels)
	for k, v := range spec.Selector.MatchLabels {
		assert.Equal(t, v, spec.Template.Labels[k], "the pod carries the selector's label %s", k)
	}

	pod := spec.Template.Spec
	assert.Equal(t, "nvidia", *pod.RuntimeClassName)
	assert.Equal(t, map[string]string{"nvidia.com/gpu.present": "true"}, pod.NodeSelector)
	assert.Equal(t, "models", *pod.PriorityClassName)
	require.Len(t, pod.Tolerations, 1)
	assert.Equal(t, "gpu", *pod.Tolerations[0].Key)
	assert.False(t, *pod.EnableServiceLinks)
	assert.True(t, *pod.SecurityContext.RunAsNonRoot)

	require.Len(t, pod.Containers, 1)
	c := pod.Containers[0]
	assert.Equal(t, "example.test/model:1", *c.Image)
	assert.Equal(t, []string{"/usr/bin/model"}, c.Command)
	assert.Equal(t, int64(1000), *pod.SecurityContext.RunAsUser)
	assert.Equal(t, Args(m, src), c.Args)
	one := resource.MustParse("1")
	assert.True(t, one.Equal((*c.Resources.Limits)[GPUResource]), "the GPU is a limit")
	assert.True(t, one.Equal((*c.Resources.Requests)[GPUResource]), "and the request follows it")
	mem := resource.MustParse("32Gi")
	assert.True(t, mem.Equal((*c.Resources.Limits)[corev1.ResourceMemory]))
	assert.Equal(t, "/health", *c.ReadinessProbe.HTTPGet.Path)
	assert.Equal(t, "/health", *c.StartupProbe.HTTPGet.Path)
	assert.GreaterOrEqual(t, int(*c.StartupProbe.FailureThreshold)*int(*c.StartupProbe.PeriodSeconds), 3600, "a first start downloads tens of gigabytes")

	env := map[string]string{}
	for _, e := range c.Env {
		if e.Value != nil {
			env[*e.Name] = *e.Value
		}
	}
	assert.Equal(t, map[string]string{"CUDA_CACHE_PATH": "/models/.cuda", "CUDA_CACHE_MAXSIZE": "4294967296"}, env,
		"the engine is told everything by its arguments; these are the driver's")

	var claim string
	for _, v := range pod.Volumes {
		if v.PersistentVolumeClaim != nil {
			claim = *v.PersistentVolumeClaim.ClaimName
			assert.Nil(t, v.PersistentVolumeClaim.ReadOnly, "the engine downloads into its cache")
		}
	}
	assert.Equal(t, "model-recommender", claim)
}

func TestBuildStatefulSetVariants(t *testing.T) {
	t.Run("asleep is no replica of the same template", func(t *testing.T) {
		m := recommender()
		src, _ := ParseSource(m.Spec.Source)
		awake, asleep := BuildStatefulSet(m, src, 1, testRuntime, owner()), BuildStatefulSet(m, src, 0, testRuntime, owner())
		assert.Equal(t, int32(0), *asleep.Spec.Replicas)
		assert.Equal(t, awake.Spec.Template, asleep.Spec.Template, "waking must not also roll the pod")
	})
	t.Run("a gated repository's token comes from its Secret", func(t *testing.T) {
		m := recommender()
		m.Spec.SourceSecretRef = &clustarrv1.ModelSecretRef{Name: "hf"}
		src, _ := ParseSource(m.Spec.Source)
		c := BuildStatefulSet(m, src, 1, testRuntime, owner()).Spec.Template.Spec.Containers[0]
		var found bool
		for _, e := range c.Env {
			if *e.Name == "HF_TOKEN" {
				found = true
				assert.Equal(t, "hf", *e.ValueFrom.SecretKeyRef.Name)
				assert.Equal(t, "token", *e.ValueFrom.SecretKeyRef.Key)
			}
		}
		assert.True(t, found)
	})
	t.Run("a pvc source mounts its claim read-only and has no cache", func(t *testing.T) {
		m := recommender()
		m.Spec.Source, m.Spec.Cache = "pvc://weights/qwen/model.gguf", nil
		src, _ := ParseSource(m.Spec.Source)
		pod := BuildStatefulSet(m, src, 1, testRuntime, owner()).Spec.Template.Spec
		var claims []string
		for _, v := range pod.Volumes {
			if v.PersistentVolumeClaim != nil {
				claims = append(claims, *v.PersistentVolumeClaim.ClaimName)
				assert.True(t, *v.PersistentVolumeClaim.ReadOnly)
			}
		}
		assert.Equal(t, []string{"weights"}, claims)
	})
	t.Run("no GPU asks for none, and the engine is still named", func(t *testing.T) {
		m := recommender()
		m.Spec.GPU = nil
		src, _ := ParseSource(m.Spec.Source)
		pod := BuildStatefulSet(m, src, 1, Runtime{Image: "i", Service: "s"}, owner()).Spec.Template.Spec
		assert.Nil(t, pod.RuntimeClassName)
		assert.Equal(t, []string{"/usr/bin/model"}, pod.Containers[0].Command)
		_, ok := (*pod.Containers[0].Resources.Limits)[GPUResource]
		assert.False(t, ok)
	})
}

// The hub endpoint reaches an engine that downloads, and no other; it
// stands before the token, so the env's order is one every apply repeats.
func TestBuildStatefulSetHubEndpoint(t *testing.T) {
	const hub = "http://hub.example.test:8000"
	for _, tc := range []struct {
		name, source, endpoint string
		want                   []string
	}{
		{"an hf source takes the endpoint", "hf://ggml-org/gpt-oss-20b-GGUF", hub, []string{"HF_ENDPOINT=" + hub, "HF_TOKEN"}},
		{"an hf source with none set has no endpoint", "hf://ggml-org/gpt-oss-20b-GGUF", "", []string{"HF_TOKEN"}},
		{"a pvc source downloads nothing", "pvc://weights/qwen/model.gguf", hub, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := recommender()
			m.Spec.Source = tc.source
			m.Spec.GPU = nil
			m.Spec.SourceSecretRef = &clustarrv1.ModelSecretRef{Name: "hf"}
			src, err := ParseSource(m.Spec.Source)
			require.NoError(t, err)
			rt := testRuntime
			rt.HubEndpoint = tc.endpoint
			var got []string
			for _, e := range BuildStatefulSet(m, src, 1, rt, owner()).Spec.Template.Spec.Containers[0].Env {
				entry := *e.Name
				if e.Value != nil {
					entry += "=" + *e.Value
				}
				got = append(got, entry)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// What the driver compiles is kept on the claim that outlives the pod, or
// every wake compiles it again. A model on no GPU compiles nothing, and a
// pvc source's claim is read-only.
func TestCompiledKernelsAreKeptOnTheClaim(t *testing.T) {
	for _, tc := range []struct {
		name, source string
		gpu, kept    bool
	}{
		{"an hf source on a GPU", "hf://ggml-org/gpt-oss-20b-GGUF", true, true},
		{"an hf source on none", "hf://ggml-org/gpt-oss-20b-GGUF", false, false},
		{"a pvc source on a GPU", "pvc://weights/qwen/model.gguf", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := recommender()
			m.Spec.Source = tc.source
			if !tc.gpu {
				m.Spec.GPU = nil
			}
			src, err := ParseSource(m.Spec.Source)
			require.NoError(t, err)
			c := BuildStatefulSet(m, src, 1, testRuntime, owner()).Spec.Template.Spec.Containers[0]
			dir := ""
			for _, e := range c.Env {
				if *e.Name == "CUDA_CACHE_PATH" {
					dir = *e.Value
				}
			}
			if !tc.kept {
				assert.Empty(t, dir)
				return
			}
			within := ""
			for _, v := range c.VolumeMounts {
				if strings.HasPrefix(dir, *v.MountPath+"/") {
					within = *v.Name
				}
			}
			assert.Equal(t, "models", within, "the weights' claim holds %q", dir)
		})
	}
}

func TestBuildClaim(t *testing.T) {
	m := recommender()
	pvc := BuildClaim(m, owner())
	assert.Equal(t, "model-recommender", *pvc.Name)
	assert.Equal(t, "local-path", *pvc.Spec.StorageClassName)
	want := resource.MustParse("200Gi")
	assert.True(t, want.Equal((*pvc.Spec.Resources.Requests)[corev1.ResourceStorage]))

	m.Spec.Cache = nil
	pvc = BuildClaim(m, owner())
	assert.Nil(t, pvc.Spec.StorageClassName, "the cluster's default class")
	want = resource.MustParse(DefaultCacheSize)
	assert.True(t, want.Equal((*pvc.Spec.Resources.Requests)[corev1.ResourceStorage]))
}

func TestURL(t *testing.T) {
	assert.Equal(t, "http://model-recommender-0.clustarr-models.clustarr-system.svc:8080", URL("recommender", "clustarr-system", "clustarr-models"))
}

func TestPodReason(t *testing.T) {
	for _, tc := range []struct {
		name            string
		pod             corev1.Pod
		reason, message string
	}{
		{
			name: "unschedulable, in the scheduler's words",
			pod: corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
				Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
				Message: "0/7 nodes are available: 1 Insufficient nvidia.com/gpu",
			}}}},
			reason: clustarrv1.ReasonModelUnschedulable, message: "0/7 nodes are available: 1 Insufficient nvidia.com/gpu",
		},
		{
			name: "an image that cannot be pulled",
			pod: corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "Back-off pulling image"}},
			}}}},
			reason: "ImagePullBackOff", message: "Back-off pulling image",
		},
		{
			name: "an engine that exits",
			pod: corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				RestartCount:         3,
				State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff", Message: "back-off 40s"}},
				LastTerminationState: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}},
			}}}},
			reason: "CrashLoopBackOff", message: "the engine exited with code 1 (Error) after 3 restarts",
		},
		{
			name: "loading",
			pod: corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
			}}}},
			reason: clustarrv1.ReasonModelWaking, message: "the engine is loading the model, or downloading it on a first start",
		},
		{
			name: "being created",
			pod: corev1.Pod{Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
				State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ContainerCreating"}},
			}}}},
			reason: clustarrv1.ReasonModelWaking, message: "the pod is starting",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reason, message := PodReason(&tc.pod)
			assert.Equal(t, tc.reason, reason)
			assert.Equal(t, tc.message, message)
		})
	}
}

func TestDecide(t *testing.T) {
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	at := t0.Add
	// was is a Model whose status says phase since t0, decided at
	// generation gen; its spec is at generation 1.
	was := func(phase clustarrv1.ModelPhase, gen int64) *clustarrv1.Model {
		m := recommender()
		m.Spec.WakeDeadline = &metav1.Duration{Duration: 10 * time.Minute}
		if phase != "" {
			since := metav1.NewTime(t0)
			m.Status = clustarrv1.ModelStatus{Phase: phase, Since: &since, Conditions: []metav1.Condition{{
				Type: clustarrv1.ConditionReady, Status: metav1.ConditionFalse, Reason: "x", ObservedGeneration: gen,
			}}}
		}
		return m
	}
	asleep := func(m *clustarrv1.Model) *clustarrv1.Model {
		m.Spec.Mode = clustarrv1.ModelModeAsleep
		return m
	}
	notReady := observed{want: 1, node: "gpu-1", reason: clustarrv1.ReasonModelUnschedulable, message: "Insufficient nvidia.com/gpu"}

	for _, tc := range []struct {
		name      string
		m         *clustarrv1.Model
		obs       observed
		now       time.Time
		phase     clustarrv1.ModelPhase
		since     time.Time
		deadline  time.Time
		message   string
		wantsNode string
		dem       demand
	}{
		{
			name: "asleep when none is wanted", m: was("", 0), obs: observed{}, now: at(0),
			phase: clustarrv1.ModelPhaseAsleep, since: at(0), message: "nothing needs the model",
		},
		{
			name: "asleep because it is set to be", m: asleep(was("", 0)), obs: observed{}, now: at(0),
			phase: clustarrv1.ModelPhaseAsleep, since: at(0), message: "the model is set to stay asleep",
		},
		{
			name: "a failed model a new caller holds is tried again", m: was(clustarrv1.ModelPhaseFailed, 1), obs: notReady, dem: demand{newHolder: true}, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseWaking, since: at(time.Hour), deadline: at(time.Hour + 10*time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "a waking model a second caller holds keeps its deadline", m: was(clustarrv1.ModelPhaseWaking, 1), obs: notReady, dem: demand{newHolder: true}, now: at(9 * time.Minute),
			phase: clustarrv1.ModelPhaseWaking, since: at(0), deadline: at(10 * time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "a new model that is wanted is waking, with its deadline from now", m: was("", 0), obs: notReady, now: at(0),
			phase: clustarrv1.ModelPhaseWaking, since: at(0), deadline: at(10 * time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "woken from asleep: the deadline starts at the wake, not at the sleep", m: was(clustarrv1.ModelPhaseAsleep, 1), obs: notReady, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseWaking, since: at(time.Hour), deadline: at(time.Hour + 10*time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "still waking inside the deadline keeps its since", m: was(clustarrv1.ModelPhaseWaking, 1), obs: notReady, now: at(9 * time.Minute),
			phase: clustarrv1.ModelPhaseWaking, since: at(0), deadline: at(10 * time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "past the deadline it is failed, with the pod's reason", m: was(clustarrv1.ModelPhaseWaking, 1), obs: notReady, now: at(10 * time.Minute),
			phase: clustarrv1.ModelPhaseFailed, since: at(10 * time.Minute), message: "not ready 10m0s after it was woken: Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "failed stays failed by the clock alone", m: was(clustarrv1.ModelPhaseFailed, 1), obs: notReady, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseFailed, since: at(0), message: "not ready 10m0s after it was woken: Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "a failed model whose spec moved is woken again", m: was(clustarrv1.ModelPhaseFailed, 0), obs: notReady, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseWaking, since: at(time.Hour), deadline: at(time.Hour + 10*time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "a waking model whose spec moved starts its deadline again", m: was(clustarrv1.ModelPhaseWaking, 0), obs: notReady, now: at(9 * time.Minute),
			phase: clustarrv1.ModelPhaseWaking, since: at(9 * time.Minute), deadline: at(19 * time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "a failed model that became ready is ready", m: was(clustarrv1.ModelPhaseFailed, 1), obs: observed{want: 1, ready: true, node: "gpu-1"}, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseReady, since: at(time.Hour), message: "the engine answers", wantsNode: "gpu-1",
		},
		{
			name: "a ready model whose pod is lost is waking again", m: was(clustarrv1.ModelPhaseReady, 1), obs: notReady, now: at(time.Hour),
			phase: clustarrv1.ModelPhaseWaking, since: at(time.Hour), deadline: at(time.Hour + 10*time.Minute), message: "Insufficient nvidia.com/gpu", wantsNode: "gpu-1",
		},
		{
			name: "refused: no workload, and no node", m: was("", 0), obs: observed{refused: clustarrv1.ReasonModelNamespace, message: "wrong", node: "x"}, now: at(0),
			phase: clustarrv1.ModelPhaseFailed, since: at(0), message: "wrong",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := decide(tc.m, tc.obs, tc.dem, tc.now)
			assert.Equal(t, tc.phase, d.phase)
			assert.True(t, tc.since.Equal(d.since), "since %s, want %s", d.since, tc.since)
			assert.True(t, tc.deadline.Equal(d.deadline), "deadline %s, want %s", d.deadline, tc.deadline)
			assert.Equal(t, tc.message, d.message)
			assert.Equal(t, tc.wantsNode, d.node)
		})
	}
}
