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

package dataserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestAModelIsItsSettingsAndItsState (ADR-0035): every setting of a Model
// is carried to the custom resource by name, what its controller says comes
// back as its state, and waking it is a change of its mode alone.
func TestAModelIsItsSettingsAndItsState(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()

	_, err := r.c.Models.CreateModel(ctx, &pb.CreateModelRequest{Model: &pb.Model{
		Id: "oss", Source: "hf://owner/repo:Q4", SourceSecret: &pb.ModelSecretRef{Name: "oss-credentials"},
		ContextTokens: 8192, Slots: 4, Threads: 6, GpuLayers: new(int32(0)), CpuExpertLayers: 14,
		CpuTensors: []string{"per_layer_token_embd", "output"}, LazyLoad: "Off",
		Resources: &pb.Resources{Limits: map[string]string{"memory": "32Gi"}},
		Gpu:       &pb.ModelGpu{Count: 1, RuntimeClassName: "nvidia"},
		Placement: &pb.ModelPlacement{
			NodeSelector: map[string]string{"gpu": "t4"}, PriorityClassName: "low",
			Tolerations: []*pb.Toleration{{Key: "gpu", Operator: "Exists", Effect: "NoSchedule"}},
		},
		Cache:        &pb.ModelCache{Size: "50Gi"},
		Mode:         pb.ModelMode_MODEL_MODE_ASLEEP,
		WakeDeadline: durationpb.New(5 * time.Minute),
		SleepAfter:   durationpb.New(15 * time.Minute),
		WakeAhead:    durationpb.New(time.Minute),
	}})
	require.NoError(t, err)

	var m clustarrv1.Model
	r.get("oss", &m)
	assert.Equal(t, "oss-credentials", m.Spec.SourceSecretRef.Name, "the token is named, never carried")
	assert.Equal(t, int32(4), m.Spec.Slots)
	assert.Equal(t, int32(6), m.Spec.Threads)
	require.NotNil(t, m.Spec.GPULayers, "0 layers is a setting, not an unset one")
	assert.Equal(t, int32(0), *m.Spec.GPULayers)
	assert.Equal(t, int32(14), m.Spec.CPUExpertLayers)
	assert.Equal(t, []string{"per_layer_token_embd", "output"}, m.Spec.CPUTensors)
	assert.Equal(t, clustarrv1.ModelLazyLoadOff, m.Spec.LazyLoad)
	assert.Equal(t, "32Gi", m.Spec.Resources.Limits.Memory().String())
	assert.Equal(t, int32(1), m.Spec.GPU.Count)
	assert.Equal(t, "Exists", string(m.Spec.Placement.Tolerations[0].Operator))
	assert.Equal(t, "50Gi", m.Spec.Cache.Size.String())
	assert.Equal(t, clustarrv1.ModelModeAsleep, m.Spec.Mode)
	assert.Equal(t, 5*time.Minute, m.Spec.WakeDeadline.Duration)
	assert.Equal(t, 15*time.Minute, m.Spec.SleepAfter.Duration)
	assert.Equal(t, time.Minute, m.Spec.WakeAhead.Duration)

	m.Status = clustarrv1.ModelStatus{
		Phase: clustarrv1.ModelPhaseWaking, Node: "talos-t4", URL: "http://oss.clustarr-models",
		Holds: 2, LastHeld: &metav1.Time{Time: time.Unix(1800000000, 0)},
		Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionFalse, Reason: clustarrv1.ReasonModelUnschedulable,
			Message: "0/3 nodes are available", LastTransitionTime: metav1.Now(),
		}},
	}
	require.NoError(t, r.api.Update(ctx, &m))

	_, err = r.c.Models.UpdateModel(ctx, &pb.UpdateModelRequest{
		Model: &pb.Model{Id: "oss", Mode: pb.ModelMode_MODEL_MODE_AUTO}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"mode"}},
	})
	require.NoError(t, err)

	got, err := r.c.Models.GetModel(ctx, &pb.GetModelRequest{Id: "oss"})
	require.NoError(t, err)
	assert.Equal(t, pb.ModelMode_MODEL_MODE_AUTO, got.GetMode())
	assert.Equal(t, "hf://owner/repo:Q4", got.GetSource(), "a masked update keeps the rest")
	assert.Equal(t, "50Gi", got.GetCache().GetSize())
	require.NotNil(t, got.GpuLayers)
	assert.Equal(t, int32(0), got.GetGpuLayers())
	assert.Equal(t, []string{"per_layer_token_embd", "output"}, got.GetCpuTensors())
	assert.Equal(t, "Off", got.GetLazyLoad())
	assert.Equal(t, pb.ModelPhase_MODEL_PHASE_WAKING, got.GetState().GetPhase())
	assert.Equal(t, "talos-t4", got.GetState().GetNode())
	assert.Equal(t, int32(2), got.GetState().GetHolds())
	assert.Equal(t, int64(1800000000), got.GetState().GetLastHeld().GetSeconds())
	require.Len(t, got.GetState().GetConditions(), 1)
	assert.Equal(t, "0/3 nodes are available", got.GetState().GetConditions()[0].GetMessage())
}
