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

package controller_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/app/inference/controller"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/inference"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
)

const (
	wait = 20 * time.Second
	tick = 100 * time.Millisecond
)

var cfg *rest.Config

func TestMain(m *testing.M) {
	var stop func()
	if os.Getenv("KUBEBUILDER_ASSETS") != "" {
		env := &envtest.Environment{CRDDirectoryPaths: []string{"../../../config/crd/bases"}, ErrorIfCRDPathMissing: true}
		var err error
		if cfg, err = env.Start(); err != nil {
			fmt.Fprintln(os.Stderr, "start envtest:", err)
			os.Exit(1)
		}
		stop = func() { _ = env.Stop() }
	}
	code := m.Run()
	if stop != nil {
		stop()
	}
	os.Exit(code)
}

// rig is one test's namespace with the model controller running in it, as
// the manager wires it: the manager's client, an uncached pod reader and
// the models bucket.
type rig struct {
	t      *testing.T
	c      client.Client
	ns     string
	states events.KV
}

func start(t *testing.T) *rig {
	t.Helper()
	if cfg == nil {
		t.Skip("KUBEBUILDER_ASSETS is unset; run via `make test`")
	}
	c, err := librarytest.NewClient(cfg, client.Options{Scheme: k8s.MustNewScheme()})
	require.NoError(t, err)
	ns := &corev1.Namespace{GenerateName: "models-"}
	require.NoError(t, c.Create(context.Background(), ns))

	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(context.Background(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })

	mgr, err := librarytest.NewManager(cfg, ctrl.Options{
		Scheme:                 k8s.MustNewScheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: new(true)},
	})
	require.NoError(t, err)
	r := &controller.Reconciler{
		Client: mgr.GetClient(), Pods: mgr.GetAPIReader(), States: bus.KV(events.BucketModels),
		Namespace: ns.Name,
		Runtime:   controller.Runtime{Image: "example.test/llama:1", Command: []string{"llama-server"}, Service: "clustarr-models"},
	}
	require.NoError(t, r.SetupWithManager(mgr))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = mgr.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	return &rig{t: t, c: c, ns: ns.Name, states: bus.KV(events.BucketModels)}
}

func (g *rig) model(name string, mode clustarrv1.ModelMode) *clustarrv1.Model {
	return &clustarrv1.Model{
		Name: name, Namespace: g.ns,
		Spec: clustarrv1.ModelSpec{
			Source: "hf://unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS", ContextTokens: 32768,
			Args: []string{"--jinja"}, Mode: mode,
			GPU:   &clustarrv1.ModelGPU{},
			Cache: &clustarrv1.ModelCache{Size: resource.MustParse("1Gi")},
		},
	}
}

func (g *rig) get(name string) *clustarrv1.Model {
	g.t.Helper()
	var m clustarrv1.Model
	require.NoError(g.t, g.c.Get(context.Background(), types.NamespacedName{Namespace: g.ns, Name: name}, &m))
	return &m
}

// phase waits for the Model to report want and returns it.
func (g *rig) phase(name string, want clustarrv1.ModelPhase) *clustarrv1.Model {
	g.t.Helper()
	var m *clustarrv1.Model
	require.Eventually(g.t, func() bool {
		m = g.get(name)
		return m.Status.Phase == want
	}, wait, tick, "the Model never reported %s", want)
	return m
}

func (g *rig) workload(name string) *appsv1.StatefulSet {
	g.t.Helper()
	var sts appsv1.StatefulSet
	require.Eventually(g.t, func() bool {
		return g.c.Get(context.Background(), types.NamespacedName{Namespace: g.ns, Name: controller.WorkloadName(name)}, &sts) == nil
	}, wait, tick, "the Model's StatefulSet was never applied")
	return &sts
}

// state waits for the model's state record to say phase.
func (g *rig) state(name string, phase string) inference.State {
	g.t.Helper()
	var st inference.State
	require.Eventually(g.t, func() bool {
		e, err := g.states.Get(context.Background(), inference.StateKey(g.ns, name))
		if err != nil {
			return false
		}
		st = inference.State{}
		return json.Unmarshal(e.Value, &st) == nil && st.Phase == phase
	}, wait, tick, "the model's state never said %s", phase)
	return st
}

// run plays the StatefulSet controller and the kubelet, which envtest has
// none of: the model's pod on node, and the StatefulSet's status as one
// ready pod of its current template.
func (g *rig) run(name, node string) {
	g.t.Helper()
	ctx := context.Background()
	pod := &corev1.Pod{
		Name: controller.PodName(name), Namespace: g.ns,
		Spec: corev1.PodSpec{NodeName: node, Containers: []corev1.Container{{Name: "engine", Image: "example.test/llama:1"}}},
	}
	if err := g.c.Create(ctx, pod); err != nil {
		require.Contains(g.t, err.Error(), "already exists", "create the pod: %v", err)
	}
	sts := g.workload(name)
	sts.Status = appsv1.StatefulSetStatus{
		ObservedGeneration: sts.Generation, Replicas: 1, ReadyReplicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1,
		CurrentRevision: fmt.Sprintf("rev-%d", sts.Generation), UpdateRevision: fmt.Sprintf("rev-%d", sts.Generation),
	}
	require.NoError(g.t, g.c.Status().Update(ctx, sts)) //nolint:forbidigo // plays the StatefulSet controller envtest lacks
}

func ready(m *clustarrv1.Model) *metav1.Condition {
	for i := range m.Status.Conditions {
		if m.Status.Conditions[i].Type == clustarrv1.ConditionReady {
			return &m.Status.Conditions[i]
		}
	}
	return nil
}

// An awake Model is a claim and a StatefulSet of one pod, both its own;
// it is Waking until that pod is ready and Ready after, at the pod's own
// address under the chart's Service, with the node it is on; and its state
// in the models bucket says the same.
func TestAnAwakeModelIsWokenAndReportedReady(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	require.NoError(t, g.c.Create(ctx, g.model("recommender", clustarrv1.ModelModeAwake)))

	sts := g.workload("recommender")
	assert.Equal(t, int32(1), *sts.Spec.Replicas)
	assert.Equal(t, "clustarr-models", sts.Spec.ServiceName)
	require.Len(t, sts.OwnerReferences, 1)
	assert.Equal(t, "Model", sts.OwnerReferences[0].Kind)
	c := sts.Spec.Template.Spec.Containers[0]
	assert.Equal(t, []string{"llama-server"}, c.Command)
	assert.Equal(t, []string{"--host", "0.0.0.0", "--port", "8080", "--alias", "recommender", "-hf", "unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS", "--ctx-size", "32768", "--jinja"}, c.Args)
	one := resource.MustParse("1")
	assert.True(t, one.Equal(c.Resources.Limits[controller.GPUResource]), "spec.gpu's defaults reach the pod")
	assert.Equal(t, "nvidia", *sts.Spec.Template.Spec.RuntimeClassName)

	var pvc corev1.PersistentVolumeClaim
	require.NoError(t, g.c.Get(ctx, types.NamespacedName{Namespace: g.ns, Name: controller.ClaimName("recommender")}, &pvc))
	require.Len(t, pvc.OwnerReferences, 1)

	url := "http://model-recommender-0.clustarr-models." + g.ns + ".svc:8080"
	m := g.phase("recommender", clustarrv1.ModelPhaseWaking)
	assert.Equal(t, url, m.Status.URL)
	require.NotNil(t, ready(m))
	assert.Equal(t, metav1.ConditionFalse, ready(m).Status)
	st := g.state("recommender", inference.PhaseWaking)
	assert.NotEmpty(t, st.Reason, "a model that is not ready says why")

	g.run("recommender", "gpu-1")
	m = g.phase("recommender", clustarrv1.ModelPhaseReady)
	assert.Equal(t, "gpu-1", m.Status.Node)
	assert.Equal(t, metav1.ConditionTrue, ready(m).Status)
	require.NotNil(t, m.Status.Since)
	st = g.state("recommender", inference.PhaseReady)
	assert.Equal(t, url, st.URL)
	assert.Equal(t, int32(32768), st.ContextTokens)
	assert.Empty(t, st.Reason)

	// The status is the model controller's alone.
	for _, f := range m.ManagedFields {
		if f.Subresource == "status" {
			assert.Equal(t, string(k8s.ManagerModel), f.Manager)
		}
	}
}

// A ready Model whose arguments change is not Ready on the word of the pod
// that ran the old ones: the StatefulSet has not seen the new template yet.
// Set to Asleep it has no replica and no node, and it wakes again.
func TestAChangedModelIsNotReadyOnItsOldPodAndAModelSleepsAndWakes(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	require.NoError(t, g.c.Create(ctx, g.model("recommender", clustarrv1.ModelModeAwake)))
	g.phase("recommender", clustarrv1.ModelPhaseWaking)
	g.run("recommender", "gpu-1")
	before := g.phase("recommender", clustarrv1.ModelPhaseReady)

	m := g.get("recommender")
	m.Spec.Args = []string{"--jinja", "--threads", "6"}
	require.NoError(t, g.c.Update(ctx, m))
	after := g.phase("recommender", clustarrv1.ModelPhaseWaking)
	assert.Contains(t, g.workload("recommender").Spec.Template.Spec.Containers[0].Args, "--threads")
	assert.Equal(t, after.Generation, ready(after).ObservedGeneration)
	assert.False(t, after.Status.Since.Time.Before(before.Status.Since.Time))

	g.run("recommender", "gpu-1")
	g.phase("recommender", clustarrv1.ModelPhaseReady)

	m = g.get("recommender")
	m.Spec.Mode = clustarrv1.ModelModeAsleep
	require.NoError(t, g.c.Update(ctx, m))
	asleep := g.phase("recommender", clustarrv1.ModelPhaseAsleep)
	assert.Empty(t, asleep.Status.Node)
	assert.Equal(t, clustarrv1.ReasonModelAsleep, ready(asleep).Reason)
	require.Eventually(t, func() bool { return *g.workload("recommender").Spec.Replicas == 0 }, wait, tick)
	g.state("recommender", inference.PhaseAsleep)

	m = g.get("recommender")
	m.Spec.Mode = clustarrv1.ModelModeAwake
	require.NoError(t, g.c.Update(ctx, m))
	require.Eventually(t, func() bool { return *g.workload("recommender").Spec.Replicas == 1 }, wait, tick)
	// The status the test last wrote is of the StatefulSet before the
	// wake: the model waits for one that has seen it.
	g.phase("recommender", clustarrv1.ModelPhaseWaking)
	g.run("recommender", "gpu-1")
	g.phase("recommender", clustarrv1.ModelPhaseReady)
}

// A model that is not ready by its wake deadline is Failed, with why; its
// pod is kept, and it is Ready when the pod is.
func TestAModelPastItsWakeDeadlineIsFailedUntilItsPodIsReady(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	m := g.model("slow", clustarrv1.ModelModeAwake)
	m.Spec.WakeDeadline = &metav1.Duration{Duration: 2 * time.Second}
	require.NoError(t, g.c.Create(ctx, m))

	failed := g.phase("slow", clustarrv1.ModelPhaseFailed)
	assert.Contains(t, ready(failed).Message, "not ready 2s after it was woken")
	assert.Equal(t, int32(1), *g.workload("slow").Spec.Replicas, "a failed model keeps its pod")
	st := g.state("slow", inference.PhaseFailed)
	assert.Contains(t, st.Reason, "not ready 2s")

	g.run("slow", "gpu-1")
	g.phase("slow", clustarrv1.ModelPhaseReady)
}

// A Model asleep from the start has its claim and a StatefulSet of none.
func TestAnAsleepModelHasNoPod(t *testing.T) {
	g := start(t)
	require.NoError(t, g.c.Create(context.Background(), g.model("idle", "")))
	m := g.phase("idle", clustarrv1.ModelPhaseAsleep)
	assert.Equal(t, clustarrv1.ModelModeAsleep, m.Spec.Mode, "the CRD's default")
	assert.Equal(t, int32(0), *g.workload("idle").Spec.Replicas)
	g.state("idle", inference.PhaseAsleep)
}

// A Model outside the manager's namespace gets no workload: the Service
// that gives a model its address is not there.
func TestAModelOutsideTheManagersNamespaceIsRefused(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	other := &corev1.Namespace{GenerateName: "elsewhere-"}
	require.NoError(t, g.c.Create(ctx, other))
	m := g.model("stray", clustarrv1.ModelModeAwake)
	m.Namespace = other.Name
	require.NoError(t, g.c.Create(ctx, m))

	key := types.NamespacedName{Namespace: other.Name, Name: "stray"}
	var got clustarrv1.Model
	require.Eventually(t, func() bool {
		return g.c.Get(ctx, key, &got) == nil && got.Status.Phase == clustarrv1.ModelPhaseFailed
	}, wait, tick)
	assert.Equal(t, clustarrv1.ReasonModelNamespace, ready(&got).Reason)
	var sts appsv1.StatefulSet
	err := g.c.Get(ctx, types.NamespacedName{Namespace: other.Name, Name: controller.WorkloadName("stray")}, &sts)
	assert.True(t, client.IgnoreNotFound(err) == nil && err != nil, "no StatefulSet is applied for it: %v", err)
}

// A deleted Model's state leaves the bucket.
func TestADeletedModelsStateIsRemoved(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	require.NoError(t, g.c.Create(ctx, g.model("gone", "")))
	g.state("gone", inference.PhaseAsleep)
	require.NoError(t, g.c.Delete(ctx, g.get("gone")))
	require.Eventually(t, func() bool {
		_, err := g.states.Get(ctx, inference.StateKey(g.ns, "gone"))
		return errors.Is(err, events.ErrKeyNotFound)
	}, wait, tick, "the state outlived its Model")
}

// The CRD's own rules, which only an apiserver runs.
func TestTheModelSchemaRefusesWhatTheControllerCannotRun(t *testing.T) {
	g := start(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		edit func(*clustarrv1.Model)
		want string
	}{
		{name: "a source that is neither", edit: func(m *clustarrv1.Model) { m.Spec.Source = "https://example.test/m.gguf" }, want: "spec.source"},
		{name: "a claim's file that is not a gguf", edit: func(m *clustarrv1.Model) { m.Spec.Source = "pvc://weights/model.bin" }, want: "spec.source"},
		{name: "a token for a claim", edit: func(m *clustarrv1.Model) {
			m.Spec.Source, m.Spec.Cache = "pvc://weights/model.gguf", nil
			m.Spec.SourceSecretRef = &clustarrv1.ModelSecretRef{Name: "hf"}
		}, want: "sourceSecretRef is for an hf:// source"},
		{name: "a name its pod cannot carry", edit: func(m *clustarrv1.Model) { m.Name = strings.Repeat("a", 51) }, want: "at most 50 characters"},
		{name: "a mode of phase 2", edit: func(m *clustarrv1.Model) { m.Spec.Mode = "Auto" }, want: "spec.mode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := g.model("bad", "")
			tc.edit(m)
			err := g.c.Create(ctx, m)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	t.Run("a pvc source is admitted", func(t *testing.T) {
		m := g.model("claimed", "")
		m.Spec.Source, m.Spec.Cache = "pvc://weights/qwen/model.gguf", nil
		require.NoError(t, g.c.Create(ctx, m))
	})
	t.Run("the cache cannot be changed", func(t *testing.T) {
		require.NoError(t, g.c.Create(ctx, g.model("fixed", "")))
		m := g.get("fixed")
		m.Spec.Cache.Size = resource.MustParse("2Gi")
		err := g.c.Update(ctx, m)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cache cannot be changed")
	})
}
