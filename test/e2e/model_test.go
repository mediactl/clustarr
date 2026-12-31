//go:build e2e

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

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	modelcontroller "github.com/mediactl/clustarr/app/inference/controller"
)

// modelsService is config/e2e/models.yaml's headless Service, the
// manager's --model-service.
const modelsService = "models"

func describeModel(key client.ObjectKey) func() string {
	return func() string {
		var m clustarrv1.Model
		if err := k8sClient.Get(context.Background(), key, &m); err != nil {
			return fmt.Sprintf("model %s: %v", key.Name, err)
		}
		msg := ""
		for _, c := range m.Status.Conditions {
			if c.Type == clustarrv1.ConditionReady {
				msg = c.Reason + ": " + c.Message
			}
		}
		return fmt.Sprintf("model %s mode=%s phase=%s node=%q ready=%s", key.Name, m.Spec.Mode, m.Status.Phase, m.Status.Node, msg)
	}
}

func waitForModelPhase(ctx context.Context, t *testing.T, key client.ObjectKey, want clustarrv1.ModelPhase) clustarrv1.Model {
	t.Helper()
	var m clustarrv1.Model
	waitFor(t, ctx, 4*time.Minute, fmt.Sprintf("model %s is %s", key.Name, want), func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, key, &m); err != nil {
			//nolint:nilerr // keep polling
			return false, nil
		}
		return m.Status.Phase == want, nil
	}, describeModel(key))
	return m
}

func setModelMode(ctx context.Context, t *testing.T, key client.ObjectKey, mode clustarrv1.ModelMode) {
	t.Helper()
	var m clustarrv1.Model
	require.NoError(t, k8sClient.Get(ctx, key, &m))
	base := m.DeepCopy()
	m.Spec.Mode = mode
	require.NoError(t, k8sClient.Patch(ctx, &m, client.MergeFrom(base)))
}

// hubStub is config/e2e/hub-stub.yaml's Service, the manager's
// --model-hub-endpoint: the hub a Model's engine downloads from.
const hubStub = "hub-stub"

// The repositories hub-stub serves: llama.cpp's test model, which writes
// text, and an embedding model.
const (
	hubChatRepo  = "clustarr/e2e-model"
	hubEmbedRepo = "clustarr/e2e-embed"
)

// hubRequests is what hub-stub has answered so far for repo.
func hubRequests(ctx context.Context, t *testing.T, repo string) (manifests, downloads int64) {
	t.Helper()
	base, stop := portForwardService(ctx, t, hubStub, 80)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/_stub/requests?repo="+url.QueryEscape(repo), nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var n struct{ Manifests, Downloads int64 }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&n))
	return n.Manifests, n.Downloads
}

// TestAModelIsWokenAskedAndPutToSleep is the model host (ADR-0035,
// ADR-0036) end to end, with the engine production runs: a Model set Awake
// becomes a StatefulSet of one engine pod with its weights claim; the
// engine downloads the weights its source names from the hub to that
// claim, loads them, and the Model is Ready at an address a pod in the
// cluster reaches, where it lists itself under the Model's name and
// answers a chat with text of its own. Set Asleep it has no pod and keeps
// its claim; set Awake again it is Ready on the weights it kept, asking the
// hub what the source names and downloading nothing; deleted, its workload
// and its claim go with it. The hub is hub-stub and the weights are
// llama.cpp's 1.1 MB test model: the rig reaches nothing outside itself.
func TestAModelIsWokenAskedAndPutToSleep(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, modelsService)
	requireFixtureService(ctx, t, hubStub)
	_, downloadsBefore := hubRequests(ctx, t, hubChatRepo)

	m := &clustarrv1.Model{
		Name: uniqueName("e2e-model"), Namespace: Namespace, Labels: map[string]string{PartOfLabel: PartOfValue},
		Spec: clustarrv1.ModelSpec{
			Source:        "hf://" + hubChatRepo + ":Q4",
			ContextTokens: 512,
			Slots:         2,
			Threads:       2,
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("64Mi")},
			},
			Cache: &clustarrv1.ModelCache{Size: resource.MustParse("64Mi")},
			Mode:  clustarrv1.ModelModeAwake,
		},
	}
	require.NoError(t, k8sClient.Create(ctx, m))
	key := client.ObjectKeyFromObject(m)
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), m) })

	// Awake: Ready, on a node, at its pod's own name under the Service.
	ready := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)
	host := fmt.Sprintf("%s.%s.%s.svc:%d", modelcontroller.PodName(m.Name), modelsService, Namespace, modelcontroller.Port)
	assert.Equal(t, "http://"+host, ready.Status.URL)
	assert.NotEmpty(t, ready.Status.Node)

	var sts appsv1.StatefulSet
	stsKey := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.WorkloadName(m.Name)}
	require.NoError(t, k8sClient.Get(ctx, stsKey, &sts))
	assert.Equal(t, int32(1), sts.Status.ReadyReplicas)
	var pvc corev1.PersistentVolumeClaim
	pvcKey := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.ClaimName(m.Name)}
	require.NoError(t, k8sClient.Get(ctx, pvcKey, &pvc))
	claimUID := pvc.UID

	// The address in status is one a pod in the cluster connects to.
	probe := &corev1.Pod{
		Name: uniqueName("e2e-model-probe"), Namespace: Namespace,
		Labels: map[string]string{PartOfLabel: PartOfValue, "app.kubernetes.io/component": "e2e-model-probe"},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot:   new(true),
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "probe", Image: fixturesImage(ctx, t), ImagePullPolicy: corev1.PullIfNotPresent,
				Args:                     []string{"egress-probe", "--reach=" + host, "--timeout=5s"},
				TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: new(false),
					ReadOnlyRootFilesystem:   new(true),
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
			}},
		},
	}
	require.NoError(t, k8sClient.Create(ctx, probe))
	t.Cleanup(func() { _ = k8sClient.Delete(context.Background(), probe) })
	var probed corev1.Pod
	waitFor(t, ctx, 3*time.Minute, "probe pod "+probe.Name+" finished", func(ctx context.Context) (bool, error) {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(probe), &probed); err != nil {
			//nolint:nilerr // keep polling
			return false, nil
		}
		return probed.Status.Phase == corev1.PodSucceeded || probed.Status.Phase == corev1.PodFailed, nil
	})
	require.Equalf(t, corev1.PodSucceeded, probed.Status.Phase, "no pod reaches the model at %s:\n%s", host, terminationMessage(&probed))

	// The engine downloaded its weights from the hub, lists itself under
	// the Model's name, and answers a chat with what the weights write.
	manifestsAwake, downloadsAwake := hubRequests(ctx, t, hubChatRepo)
	assert.Equal(t, downloadsBefore+1, downloadsAwake, "the engine downloads the one file its source names, once")
	base, stop := portForwardService(ctx, t, modelsService, modelcontroller.Port)
	do := func(method, path, body string, out any) int {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		if out != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
		return resp.StatusCode
	}
	assert.Equal(t, http.StatusOK, do(http.MethodGet, "/health", "", nil))
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.Equal(t, http.StatusOK, do(http.MethodGet, "/v1/models", "", &listed))
	require.Len(t, listed.Data, 1)
	assert.Equal(t, m.Name, listed.Data[0].ID)
	var answer struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/v1/chat/completions",
		`{"model":"`+m.Name+`","messages":[{"role":"user","content":"Once upon a time"}],"max_tokens":16,"temperature":0}`, &answer))
	require.Len(t, answer.Choices, 1)
	assert.NotEmpty(t, strings.TrimSpace(answer.Choices[0].Message.Content), "the model answers with text")
	assert.Equal(t, "length", answer.Choices[0].FinishReason, "sixteen tokens of a story is not its end")
	assert.Equal(t, 16, answer.Usage.CompletionTokens)
	assert.Positive(t, answer.Usage.PromptTokens)
	// A request the engine refuses is refused as the recommender's client
	// reads it: a 400, and the pod goes on answering.
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/v1/chat/completions", `{"model":"`+m.Name+`","messages":[]}`, nil))
	assert.Equal(t, http.StatusOK, do(http.MethodGet, "/health", "", nil))
	stop()

	// Asleep: no pod, the claim kept.
	setModelMode(ctx, t, key, clustarrv1.ModelModeAsleep)
	asleep := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseAsleep)
	assert.Empty(t, asleep.Status.Node)
	podKey := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.PodName(m.Name)}
	waitFor(t, ctx, 3*time.Minute, "the sleeping model's pod is gone", func(ctx context.Context) (bool, error) {
		var p corev1.Pod
		return apierrors.IsNotFound(k8sClient.Get(ctx, podKey, &p)), nil
	})
	require.NoError(t, k8sClient.Get(ctx, pvcKey, &pvc))
	assert.Equal(t, claimUID, pvc.UID, "a sleeping model keeps its weights")

	// Awake again: Ready on the same claim, with a since of this wake.
	setModelMode(ctx, t, key, clustarrv1.ModelModeAwake)
	again := waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)
	require.NotNil(t, again.Status.Since)
	assert.False(t, again.Status.Since.Time.Before(asleep.Status.Since.Time))
	require.NoError(t, k8sClient.Get(ctx, pvcKey, &pvc))
	assert.Equal(t, claimUID, pvc.UID)
	manifestsAgain, downloadsAgain := hubRequests(ctx, t, hubChatRepo)
	assert.Greater(t, manifestsAgain, manifestsAwake, "a wake asks the hub what the source names")
	assert.Equal(t, downloadsAwake, downloadsAgain, "a wake on the claim downloads nothing")

	// Deleted: its workload and its claim go with it.
	require.NoError(t, k8sClient.Delete(ctx, m))
	waitFor(t, ctx, 3*time.Minute, "the deleted model's StatefulSet and claim are gone", func(ctx context.Context) (bool, error) {
		var p corev1.PersistentVolumeClaim
		return apierrors.IsNotFound(k8sClient.Get(ctx, stsKey, &sts)) && apierrors.IsNotFound(k8sClient.Get(ctx, pvcKey, &p)), nil
	})
}

// TestAnEmbeddingModelGivesVectors is the engine's other route (ADR-0036)
// end to end: a Model whose weights are an embedding model's is declared
// like any other, and nothing in it says what it is. Woken, its engine
// downloads the weights, reads from the file that they pool, and the Model
// is Ready; it lists itself under the Model's name and answers OpenAI's
// embeddings route with a vector a text, each of the model's dimensions and
// of length one, a paraphrase nearer than another subject. It writes no
// text: the chat route says so. A text longer than its context is refused,
// and it goes on answering.
func TestAnEmbeddingModelGivesVectors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	requireFixtureService(ctx, t, modelsService)
	requireFixtureService(ctx, t, hubStub)
	_, downloadsBefore := hubRequests(ctx, t, hubEmbedRepo)

	// The Service is every model's: this one's pod is asked only when it is
	// the only one behind it.
	waitFor(t, ctx, 3*time.Minute, "no other model's pod is left", func(ctx context.Context) (bool, error) {
		var pods corev1.PodList
		if err := k8sClient.List(ctx, &pods, client.InNamespace(Namespace), client.MatchingLabels{"app.kubernetes.io/component": "model"}); err != nil {
			//nolint:nilerr // keep polling
			return false, nil
		}
		return len(pods.Items) == 0, nil
	})

	m := &clustarrv1.Model{
		Name: uniqueName("e2e-embed"), Namespace: Namespace, Labels: map[string]string{PartOfLabel: PartOfValue},
		Spec: clustarrv1.ModelSpec{
			Source: "hf://" + hubEmbedRepo + ":Q4",
			// More than the model was trained to (512): the engine brings
			// it down.
			ContextTokens: 2048,
			Slots:         2,
			Threads:       2,
			GPULayers:     new(int32(0)),
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("50m"), corev1.ResourceMemory: resource.MustParse("96Mi")},
			},
			Cache: &clustarrv1.ModelCache{Size: resource.MustParse("64Mi")},
			Mode:  clustarrv1.ModelModeAwake,
		},
	}
	require.NoError(t, k8sClient.Create(ctx, m))
	key := client.ObjectKeyFromObject(m)
	cleanupUnlessFailed(t, func() { _ = k8sClient.Delete(context.Background(), m) })

	waitForModelPhase(ctx, t, key, clustarrv1.ModelPhaseReady)
	_, downloadsAwake := hubRequests(ctx, t, hubEmbedRepo)
	assert.Equal(t, downloadsBefore+1, downloadsAwake, "the engine downloads the one file its source names, once")

	base, stop := portForwardService(ctx, t, modelsService, modelcontroller.Port)
	defer stop()
	do := func(method, path, body string, out any) int {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, rd)
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		if out != nil {
			require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
		}
		return resp.StatusCode
	}
	var listed struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	require.Equal(t, http.StatusOK, do(http.MethodGet, "/v1/models", "", &listed))
	require.Len(t, listed.Data, 1)
	require.Equal(t, m.Name, listed.Data[0].ID, "the pod asked is this Model's")

	var answer struct {
		Object string `json:"object"`
		Model  string `json:"model"`
		Data   []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
		Usage struct {
			PromptTokens int `json:"prompt_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	}
	require.Equal(t, http.StatusOK, do(http.MethodPost, "/v1/embeddings", `{"model":"anything","input":[
		"A retired detective takes one last murder case in a rainy city.",
		"An ageing police investigator returns to solve a final killing in a wet town.",
		"A cheerful baking competition where amateurs make cakes in a tent."]}`, &answer))
	assert.Equal(t, "list", answer.Object)
	assert.Equal(t, m.Name, answer.Model)
	require.Len(t, answer.Data, 3)
	dot := func(a, b []float64) float64 {
		var sum float64
		for i := range a {
			sum += a[i] * b[i]
		}
		return sum
	}
	for i, d := range answer.Data {
		assert.Equal(t, i, d.Index)
		require.Len(t, d.Embedding, 384, "bge-micro-v2's dimensions")
		assert.InDelta(t, 1, math.Sqrt(dot(d.Embedding, d.Embedding)), 1e-3, "vector %d is of length one", i)
	}
	near, far := dot(answer.Data[0].Embedding, answer.Data[1].Embedding), dot(answer.Data[0].Embedding, answer.Data[2].Embedding)
	assert.Greater(t, near, far+0.1, "the paraphrase (%.3f) is nearer than the other subject (%.3f)", near, far)
	assert.Positive(t, answer.Usage.PromptTokens)
	assert.Equal(t, answer.Usage.PromptTokens, answer.Usage.TotalTokens)

	// It writes no text, and says where to ask.
	assert.Equal(t, http.StatusNotImplemented, do(http.MethodPost, "/v1/chat/completions",
		`{"model":"`+m.Name+`","messages":[{"role":"user","content":"hello"}]}`, nil))
	// A text past the context the model was trained to is refused, never
	// cut, whatever the Model's contextTokens asked for; and the pod goes on
	// answering.
	long := `{"input":"` + strings.Repeat("word ", 600) + `"}`
	assert.Equal(t, http.StatusBadRequest, do(http.MethodPost, "/v1/embeddings", long, nil))
	assert.Equal(t, http.StatusOK, do(http.MethodPost, "/v1/embeddings", `{"input":"still here"}`, nil))
	assert.Equal(t, http.StatusOK, do(http.MethodGet, "/health", "", nil))
	stop()

	// Deleted: its workload and its claim go with it.
	require.NoError(t, k8sClient.Delete(ctx, m))
	stsKey := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.WorkloadName(m.Name)}
	pvcKey := client.ObjectKey{Namespace: Namespace, Name: modelcontroller.ClaimName(m.Name)}
	waitFor(t, ctx, 3*time.Minute, "the deleted model's StatefulSet and claim are gone", func(ctx context.Context) (bool, error) {
		var sts appsv1.StatefulSet
		var p corev1.PersistentVolumeClaim
		return apierrors.IsNotFound(k8sClient.Get(ctx, stsKey, &sts)) && apierrors.IsNotFound(k8sClient.Get(ctx, pvcKey, &p)), nil
	})
}
