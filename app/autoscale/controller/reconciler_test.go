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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sevents "k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/mediactl/clustarr/app/autoscale/controller"
	"github.com/mediactl/clustarr/pkg/agentdomain"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// Someone else's HPA made a moment before the Deployment is not in the cache
// yet: it is still left alone, not taken over by the forced apply.
func TestAnHPATheCacheHasNotSeenIsLeftAlone(t *testing.T) {
	const ns, name = "clustarr-system", "agent-foreign"
	foreign := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{APIVersion: "apps/v1", Kind: "Deployment", Name: name},
			MinReplicas:    new(int32(1)), MaxReplicas: 5,
		},
	}
	server := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).
		WithObjects(foreign, deployment(ns, name, agentdomain.Import, nil)).Build()
	cached := interceptor.NewClient(server, interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*autoscalingv2.HorizontalPodAutoscaler); ok {
				return apierrors.NewNotFound(autoscalingv2.Resource("horizontalpodautoscalers"), key.Name)
			}
			return c.Get(ctx, key, obj, opts...)
		},
	})
	rec := k8sevents.NewFakeRecorder(10)
	r := &controller.Reconciler{Client: cached, Reader: server, Recorder: rec, Namespace: ns}

	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(foreign)})
	require.NoError(t, err)

	var got autoscalingv2.HorizontalPodAutoscaler
	require.NoError(t, server.Get(t.Context(), client.ObjectKeyFromObject(foreign), &got))
	assert.Equal(t, int32(5), got.Spec.MaxReplicas)
	assert.Empty(t, got.OwnerReferences)
	require.Len(t, rec.Events, 1)
	assert.Contains(t, <-rec.Events, controller.ReasonAutoscaleConflict)
}
