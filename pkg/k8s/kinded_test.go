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

package k8s_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
)

type recorded struct{ got []reconcile.Request }

func (r *recorded) Reconcile(_ context.Context, req reconcile.Request) (reconcile.Result, error) {
	r.got = append(r.got, req)
	return reconcile.Result{}, nil
}

// TestByKindHandsEachRequestToItsKind: one queue, each request handed to
// its kind's reconciler as the request it served alone; a kind with no
// reconciler is answered with nothing.
func TestByKindHandsEachRequestToItsKind(t *testing.T) {
	movie, series := catalogv1alpha1.GroupVersion.WithKind("Movie"), catalogv1alpha1.GroupVersion.WithKind("Series")
	movies, shows := &recorded{}, &recorded{}
	byKind := k8s.ByKind{movie: movies, series: shows}
	key := types.NamespacedName{Namespace: "ns", Name: "a"}

	for _, req := range []k8s.KindRequest{
		k8s.KindRequestFor(movie)(key), k8s.KindRequestFor(series)(key),
		{GVK: catalogv1alpha1.GroupVersion.WithKind("Comic"), NamespacedName: key},
	} {
		_, err := byKind.Dispatch(t.Context(), req)
		require.NoError(t, err)
	}
	assert.Equal(t, []reconcile.Request{{NamespacedName: key}}, movies.got)
	assert.Equal(t, []reconcile.Request{{NamespacedName: key}}, shows.got)
	assert.Equal(t, "Movie ns/a", k8s.KindRequestFor(movie)(key).String())
}

// TestMetadataOfReadsTheTypedKind: an annotation handler's read is of the
// typed kind the cache already watches -- a PartialObjectMetadata read
// through the manager's cached client would start a metadata informer
// beside it -- and answers that object's metadata with its kind set.
// Falsify by reading a PartialObjectMetadata.
func TestMetadataOfReadsTheTypedKind(t *testing.T) {
	m := &catalogv1alpha1.Movie{ObjectMeta: metav1.ObjectMeta{
		Namespace: "ns", Name: "m", UID: "u1",
		Annotations: map[string]string{"clustarr.io/refresh-metadata": "1733000000"},
	}}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(m).
		WithInterceptorFuncs(interceptor.Funcs{Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if _, ok := obj.(*metav1.PartialObjectMetadata); ok {
				return errors.New("a metadata-only read: a second informer of the kind")
			}
			return c.Get(ctx, key, obj, opts...)
		}}).Build()
	gvk := catalogv1alpha1.GroupVersion.WithKind("Movie")

	got, err := k8s.MetadataOf(t.Context(), c, gvk, types.NamespacedName{Namespace: "ns", Name: "m"})
	require.NoError(t, err)
	assert.Equal(t, gvk, got.GroupVersionKind())
	assert.Equal(t, "u1", string(got.UID))
	assert.Equal(t, "1733000000", got.Annotations["clustarr.io/refresh-metadata"])

	_, err = k8s.MetadataOf(t.Context(), c, gvk, types.NamespacedName{Namespace: "ns", Name: "gone"})
	assert.True(t, apierrors.IsNotFound(err), "a missing object is NotFound, as the handlers ignore it: %v", err)
}
