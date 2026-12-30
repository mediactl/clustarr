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
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	commonv1alpha1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	downloadv1alpha1 "github.com/mediactl/clustarr/api/download/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// TestAnEngineWhoseDeploymentCannotGoRunsOnAsIt (the architect, 2026-12-02):
// a usenet client whose engine still runs as the Deployment it was before it
// became a StatefulSet, under a manager whose role may not delete
// Deployments (a chart from before the fleet: talos ran 0.6.19's RBAC from
// rev 340), keeps its engine as that Deployment and the reconcile goes on
// with its replicas -- budgets, durables, status -- and asks for no retry.
// It aborted and retried every 70 s instead, and wrote none of those.
// Falsify by returning the delete's error.
func TestAnEngineWhoseDeploymentCannotGoRunsOnAsIt(t *testing.T) {
	dc := &downloadv1alpha1.DownloadClient{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "usenet"},
		Spec:       downloadv1alpha1.DownloadClientSpec{Protocol: commonv1alpha1.ProtocolUsenet},
	}
	name := engineWorkloadName(dc.Name)
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
		Status:     appsv1.DeploymentStatus{Replicas: 1, ReadyReplicas: 1},
	}
	deletes := 0
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(dep).WithStatusSubresource(dep).
		WithInterceptorFuncs(interceptor.Funcs{Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			deletes++
			return apierrors.NewForbidden(schema.GroupResource{Group: "apps", Resource: "deployments"}, name, nil)
		}}).Build()
	r := &Reconciler{Client: c}
	for range 2 {
		desired, replicas, ready, err := r.reconcileWorkload(t.Context(), dc, name, 1, nil)
		require.NoError(t, err, "a delete the role refuses aborted the reconcile")
		assert.Equal(t, [3]int32{1, 1, 1}, [3]int32{desired, replicas, ready}, "the Deployment's engine is the client's engine")
	}
	assert.Equal(t, 2, deletes)
	var sts appsv1.StatefulSet
	assert.True(t, apierrors.IsNotFound(c.Get(t.Context(), types.NamespacedName{Namespace: "media", Name: name}, &sts)),
		"a StatefulSet was applied beside the Deployment")
}
