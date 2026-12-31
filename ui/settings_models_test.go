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

package ui_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
)

// A settings row draws the first line of a card's description and nothing
// after it, so a model's first line is why it is not up, while it is waking
// or failed, who needs it, while somebody does, and its source otherwise; its badge is its phase.
func TestSettingsModelsCards(t *testing.T) {
	since := metav1.NewTime(time.Date(2026, 12, 30, 14, 5, 0, 0, time.UTC))
	model := func(name string, phase clustarrv1.ModelPhase, status metav1.ConditionStatus, message string) *clustarrv1.Model {
		return &clustarrv1.Model{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       clustarrv1.ModelSpec{Source: "hf://owner/" + name, Mode: clustarrv1.ModelModeAwake},
			Status: clustarrv1.ModelStatus{
				Phase: phase, Since: &since, Node: "node-" + name,
				Conditions: []metav1.Condition{
					{Type: "Ready", Status: status, Reason: "R", Message: message, LastTransitionTime: since},
				},
			},
		}
	}
	// firstLine is what the list draws of a card: its description up to
	// the first line break, tags removed.
	firstLine := func(t *testing.T, body, name string) string {
		t.Helper()
		_, card, ok := strings.Cut(body, `data-model="media/`+name+`"`)
		require.True(t, ok, "no card for %s", name)
		_, desc, ok := strings.Cut(card, `data-slot="card-description"`)
		require.True(t, ok, "the card of %s has no description", name)
		_, desc, _ = strings.Cut(desc, ">")
		desc, _, _ = strings.Cut(desc, "</div>")
		desc, _, _ = strings.Cut(desc, "<br")
		return strings.TrimSpace(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(desc, ""))
	}
	for _, tc := range []struct {
		name  string
		phase clustarrv1.ModelPhase
		ready metav1.ConditionStatus
		badge string
		line  string
		held  bool
	}{
		{"waking", clustarrv1.ModelPhaseWaking, metav1.ConditionFalse, "waking", "words of the scheduler", true},
		{"failed", clustarrv1.ModelPhaseFailed, metav1.ConditionFalse, "failed", "words of the scheduler", false},
		{"ready", clustarrv1.ModelPhaseReady, metav1.ConditionTrue, "ready", "hf://owner/ready", false},
		{"needed", clustarrv1.ModelPhaseReady, metav1.ConditionTrue, "ready", "Needed by recommend agent (a turn)", true},
		{"asleep", clustarrv1.ModelPhaseAsleep, metav1.ConditionFalse, "asleep", "hf://owner/asleep", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := model(tc.name, tc.phase, tc.ready, "words of the scheduler")
			if tc.held {
				m.Status.Conditions = append(m.Status.Conditions, metav1.Condition{
					Type: clustarrv1.ConditionModelHeld, Status: metav1.ConditionTrue, Reason: "Held",
					Message: "recommend agent (a turn)", LastTransitionTime: since,
				})
			}
			srv, _ := settingsServer(t, m)
			rec := get(t, srv, "/settings/models")
			require.Equal(t, http.StatusOK, rec.Code)
			body := rec.Body.String()
			requireTag(t, body, `data-model="media/`+tc.name+`"`, `data-model-phase="`+tc.badge+`"`, `data-model-mode="awake"`)
			assert.Equal(t, tc.line, firstLine(t, body, tc.name))
			assert.Contains(t, body, "hf://owner/"+tc.name)
			assert.Contains(t, body, "Node node-"+tc.name)
			assert.Equal(t, tc.held, strings.Contains(body, "Needed by recommend agent (a turn)"))
			assert.Contains(t, body, `datetime="2026-12-30T14:05:00Z"`)
			assert.Contains(t, body, `href="/settings/edit/models/media/`+tc.name+`"`)
		})
	}
}

// The add form makes a Model of what it posts; the edit form wakes it by its
// mode and cannot move its cache.
func TestSettingsModelsForm(t *testing.T) {
	srv, c := settingsServer(t)
	rec := post(t, srv, "/settings/new/models", url.Values{
		"__name": {"oss"}, "source": {"hf://owner/repo:Q4"}, "mode": {"Auto"}, "sleepAfter": {"15m"}, "wakeAhead": {"0s"}, "contextTokens": {"8192"},
		"slots": {"4"}, "threads": {"6"}, "gpuLayers": {"0"}, "cpuExpertLayers": {"14"},
		"cpuTensors": {"per_layer_token_embd\r\noutput\r\n\r\n"}, "lazyLoad": {"Off"},
		"resources.limits.__k.0": {"memory"}, "resources.limits.__v.0": {"32Gi"},
		"gpu.count":                    {"1"},
		"placement.nodeSelector.__k.0": {"gpu"}, "placement.nodeSelector.__v.0": {"t4"},
		"placement.tolerations.0.key": {"gpu"}, "placement.tolerations.0.operator": {"Exists"},
		"cache.size": {"50Gi"}, "__secret.sourceSecretRef.token": {"hf_x"},
	})
	require.Contains(t, []int{http.StatusOK, http.StatusSeeOther}, rec.Code, rec.Body.String())
	key := types.NamespacedName{Namespace: "media", Name: "oss"}
	var m clustarrv1.Model
	require.NoError(t, c.Get(t.Context(), key, &m), rec.Body.String())
	assert.Equal(t, clustarrv1.ModelModeAuto, m.Spec.Mode)
	require.NotNil(t, m.Spec.SleepAfter)
	assert.Equal(t, 15*time.Minute, m.Spec.SleepAfter.Duration)
	require.NotNil(t, m.Spec.WakeAhead, "0s is a setting, not an unset one")
	assert.Zero(t, m.Spec.WakeAhead.Duration)
	assert.Equal(t, int32(4), m.Spec.Slots)
	assert.Equal(t, int32(6), m.Spec.Threads)
	require.NotNil(t, m.Spec.GPULayers, "0 layers is a setting, not an unset one")
	assert.Equal(t, int32(0), *m.Spec.GPULayers)
	assert.Equal(t, int32(14), m.Spec.CPUExpertLayers)
	assert.Equal(t, []string{"per_layer_token_embd", "output"}, m.Spec.CPUTensors)
	assert.Equal(t, clustarrv1.ModelLazyLoadOff, m.Spec.LazyLoad)
	assert.Equal(t, int32(8192), m.Spec.ContextTokens)
	assert.Equal(t, "32Gi", m.Spec.Resources.Limits.Memory().String())
	assert.Equal(t, map[string]string{"gpu": "t4"}, m.Spec.Placement.NodeSelector)
	require.Len(t, m.Spec.Placement.Tolerations, 1)
	require.NotNil(t, m.Spec.Cache)
	assert.Equal(t, resource.MustParse("50Gi"), m.Spec.Cache.Size)
	require.NotNil(t, m.Spec.SourceSecretRef)
	var secret corev1.Secret
	require.NoError(t, c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: m.Spec.SourceSecretRef.Name}, &secret))
	assert.Equal(t, "hf_x", string(secret.Data["token"])+secret.StringData["token"])

	edit := get(t, srv, "/settings/edit/models/media/oss")
	require.Equal(t, http.StatusOK, edit.Code)
	requireTag(t, edit.Body.String(), `name="cache.size"`, `readonly`)
	requireTag(t, edit.Body.String(), `name="cache.storageClassName"`, `readonly`)
	assert.NotContains(t, edit.Body.String(), `name="engine"`, "one engine, so no choice of it")
	assert.NotContains(t, edit.Body.String(), "hf_x", "a token is never read back")

	// A save that changes the mode alone keeps everything else, the
	// read-only cache among it.
	rec = post(t, srv, "/settings/edit/models/media/oss", url.Values{
		"source": {"hf://owner/repo:Q4"}, "mode": {"Awake"}, "contextTokens": {"8192"},
		"slots": {"4"}, "threads": {"6"}, "gpuLayers": {"0"}, "cpuExpertLayers": {"14"},
		"cpuTensors": {"per_layer_token_embd\noutput"}, "lazyLoad": {"Off"},
		"resources.limits.__k.0": {"memory"}, "resources.limits.__v.0": {"32Gi"},
		"gpu.count":                    {"1"},
		"placement.nodeSelector.__k.0": {"gpu"}, "placement.nodeSelector.__v.0": {"t4"},
		"placement.tolerations.0.key": {"gpu"}, "placement.tolerations.0.operator": {"Exists"},
		"cache.size": {"50Gi"}, "sourceSecretRef.name": {m.Spec.SourceSecretRef.Name},
	})
	require.Contains(t, []int{http.StatusOK, http.StatusSeeOther}, rec.Code, rec.Body.String())
	var after clustarrv1.Model
	require.NoError(t, c.Get(t.Context(), key, &after))
	assert.Equal(t, clustarrv1.ModelModeAwake, after.Spec.Mode, rec.Body.String())
	want := m.Spec.DeepCopy()
	want.Mode = clustarrv1.ModelModeAwake
	assert.Equal(t, want.Cache.Size.String(), after.Spec.Cache.Size.String())
	assert.Equal(t, want.Slots, after.Spec.Slots)
	assert.Equal(t, want.Threads, after.Spec.Threads)
	assert.Equal(t, want.GPULayers, after.Spec.GPULayers)
	assert.Equal(t, want.CPUExpertLayers, after.Spec.CPUExpertLayers)
	assert.Equal(t, want.CPUTensors, after.Spec.CPUTensors)
	assert.Equal(t, want.LazyLoad, after.Spec.LazyLoad)
	assert.Equal(t, want.GPU, after.Spec.GPU)
	assert.Equal(t, want.Placement, after.Spec.Placement)
	assert.Equal(t, want.SourceSecretRef, after.Spec.SourceSecretRef)

	// Blanking the GPU layers and the lazy load hands both back to the
	// engine.
	rec = post(t, srv, "/settings/edit/models/media/oss", url.Values{
		"source": {"hf://owner/repo:Q4"}, "mode": {"Awake"}, "contextTokens": {"8192"},
		"slots": {"4"}, "threads": {"6"}, "gpuLayers": {""}, "cpuExpertLayers": {"14"},
		"cpuTensors": {""}, "lazyLoad": {""},
		"resources.limits.__k.0": {"memory"}, "resources.limits.__v.0": {"32Gi"},
		"gpu.count":                    {"1"},
		"placement.nodeSelector.__k.0": {"gpu"}, "placement.nodeSelector.__v.0": {"t4"},
		"placement.tolerations.0.key": {"gpu"}, "placement.tolerations.0.operator": {"Exists"},
		"cache.size": {"50Gi"}, "sourceSecretRef.name": {m.Spec.SourceSecretRef.Name},
	})
	require.Contains(t, []int{http.StatusOK, http.StatusSeeOther}, rec.Code, rec.Body.String())
	var blanked clustarrv1.Model
	require.NoError(t, c.Get(t.Context(), key, &blanked))
	assert.Nil(t, blanked.Spec.GPULayers, rec.Body.String())
	assert.Empty(t, blanked.Spec.LazyLoad)
	assert.Empty(t, blanked.Spec.CPUTensors)
	assert.Equal(t, int32(4), blanked.Spec.Slots)
}
