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

package watch

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/controller-runtime/pkg/source"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/test/librarytest"
)

// mapped is the one map both branches run: an object's name suffixed.
func mapped(_ context.Context, o client.Object) []reconcile.Request {
	return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName() + "-mapped"}}}
}

func requestsOf(t *testing.T, q workqueue.TypedRateLimitingInterface[reconcile.Request], n int) []string {
	t.Helper()
	require.Eventually(t, func() bool { return q.Len() >= n }, 5*time.Second, 10*time.Millisecond, "expected %d requests", n)
	var out []string
	for q.Len() > 0 {
		r, _ := q.Get()
		out = append(out, r.Name)
		q.Done(r)
	}
	return out
}

func newQueue() workqueue.TypedRateLimitingInterface[reconcile.Request] {
	return workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
}

func episodeRow(t *testing.T, name string, labels map[string]string) *unstructured.Unstructured {
	t.Helper()
	ep := &catalogv1alpha1.Episode{
		TypeMeta:   metav1.TypeMeta{APIVersion: catalogv1alpha1.GroupVersion.String(), Kind: "Episode"},
		ObjectMeta: metav1.ObjectMeta{Namespace: "tv", Name: name, Labels: labels},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 1},
	}
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(ep)
	require.NoError(t, err)
	return &unstructured.Unstructured{Object: m}
}

// TestAKindIsWatchedByItsStore (ADR-0030): a library kind (Episode stands
// in for Movie and Series) is followed through its change feed and a custom
// resource (a QualityProfile) through the informer; a label change enqueues
// the mapped request through both, and an edit no predicate compares enqueues
// none. A library kind with no store is an error.
func TestAKindIsWatchedByItsStore(t *testing.T) {
	scheme := k8s.MustNewScheme()
	informers := &informertest.FakeInformers{Scheme: scheme}

	t.Run("a library kind follows its feed", func(t *testing.T) {
		st := librarytest.Start(t).Store(t, nil)
		src, err := kind(informers, scheme, st, &catalogv1alpha1.Episode{}, "test", mapped, []predicate.Predicate{k8s.LabelsChanged()})
		require.NoError(t, err)
		q := newQueue()
		require.NoError(t, src.Start(t.Context(), q))

		apply := func(labels map[string]string, monitored bool) {
			u := episodeRow(t, "show-s01e01", labels)
			require.NoError(t, unstructured.SetNestedField(u.Object, monitored, "spec", "monitored"))
			_, err := st.Apply(t.Context(), u, "test", false, true)
			require.NoError(t, err)
		}
		apply(nil, true)
		assert.Equal(t, []string{"show-s01e01-mapped"}, requestsOf(t, q, 1), "its first sight")
		apply(map[string]string{"tier": "gold"}, true)
		assert.Equal(t, []string{"show-s01e01-mapped"}, requestsOf(t, q, 1), "a label change")
		apply(map[string]string{"tier": "gold"}, false)
		time.Sleep(300 * time.Millisecond)
		assert.Zero(t, q.Len(), "a spec edit no predicate compares")
	})

	t.Run("a custom resource follows its informer", func(t *testing.T) {
		src, err := kind(informers, scheme, nil, &catalogv1alpha1.QualityProfile{}, "test", mapped, []predicate.Predicate{k8s.LabelsChanged()})
		require.NoError(t, err)
		q := newQueue()
		require.NoError(t, src.Start(t.Context(), q))
		require.NoError(t, src.(source.TypedSyncingSource[reconcile.Request]).WaitForSync(t.Context()))
		inf, err := informers.FakeInformerFor(t.Context(), &catalogv1alpha1.QualityProfile{})
		require.NoError(t, err)
		qp := func(labels map[string]string, gen int64) *catalogv1alpha1.QualityProfile {
			return &catalogv1alpha1.QualityProfile{ObjectMeta: metav1.ObjectMeta{Namespace: "tv", Name: "hd", Labels: labels, Generation: gen}}
		}
		inf.Add(qp(nil, 1))
		assert.Equal(t, []string{"hd-mapped"}, requestsOf(t, q, 1), "its first sight")
		inf.Update(qp(nil, 1), qp(map[string]string{"tier": "gold"}, 1))
		assert.Equal(t, []string{"hd-mapped"}, requestsOf(t, q, 1), "a label change")
		inf.Update(qp(map[string]string{"tier": "gold"}, 1), qp(map[string]string{"tier": "gold"}, 2))
		time.Sleep(100 * time.Millisecond)
		assert.Zero(t, q.Len(), "a spec edit no predicate compares")
	})

	t.Run("a library kind with no store is an error", func(t *testing.T) {
		_, err := kind(informers, scheme, nil, &catalogv1alpha1.Episode{}, "test", mapped, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no library store")
	})

	t.Run("a hand predicate on a library kind is refused", func(t *testing.T) {
		st := librarytest.Start(t).Store(t, nil)
		_, err := kind(informers, scheme, st, &catalogv1alpha1.Episode{}, "test", mapped, []predicate.Predicate{predicate.Funcs{}})
		require.Error(t, err)
	})
}
