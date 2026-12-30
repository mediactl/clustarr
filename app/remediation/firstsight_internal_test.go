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

package remediation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/test/librarytest"
)

// wakeLog is a queue that remembers what was added.
type wakeLog struct {
	workqueue.TypedRateLimitingInterface[Key]
	mu   sync.Mutex
	keys []Key
}

func (q *wakeLog) Add(k Key)                       { q.mu.Lock(); q.keys = append(q.keys, k); q.mu.Unlock() }
func (q *wakeLog) AddAfter(k Key, _ time.Duration) { q.Add(k) }
func (q *wakeLog) woken() []Key {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Key(nil), q.keys...)
}

// createRow writes a row of kind before any source follows its feed.
func createRow(t *testing.T, st *library.Store, kind string, o client.Object) *library.Schema {
	t.Helper()
	sch := st.Schemas().For(catalogv1alpha1.GroupVersion.WithKind(kind))
	require.NotNil(t, sch)
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
	require.NoError(t, err)
	u := &unstructured.Unstructured{Object: m}
	u.SetAPIVersion("catalog.clustarr.io/v1alpha1")
	u.SetKind(kind)
	_, err = st.Create(t.Context(), u, "clustarr")
	require.NoError(t, err)
	return sch
}

// followFrom starts a source of the schema's kind at the head, as the loop
// does (it seeds what it compares from the rows that exist and wakes nothing),
// and records the type of each event it delivers.
func followFrom(t *testing.T, st *library.Store, sch *library.Schema, newObj func() client.Object, projs []libfeed.Projection, feed FeedFunc, q *wakeLog) (types_ func() []watch.EventType) {
	t.Helper()
	var mu sync.Mutex
	var seen []watch.EventType
	src := libfeed.Source(libfeed.SourceOptions[Key]{
		Store: st, Schema: sch, Consumer: "firstsight", Poll: 20 * time.Millisecond, Projections: projs,
		New: newObj,
		Handle: func(ctx context.Context, e libfeed.Event, _ workqueue.TypedRateLimitingInterface[Key]) {
			mu.Lock()
			seen = append(seen, e.Type)
			mu.Unlock()
			feed(ctx, e, q)
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	require.NoError(t, src.Start(ctx, nil))
	time.Sleep(100 * time.Millisecond)
	return func() []watch.EventType { mu.Lock(); defer mu.Unlock(); return append([]watch.EventType(nil), seen...) }
}

// TestTheFirstEpisodeChangeAfterAStartWakes: a watch of updates only (an
// UpdateOf predicate passes no create) answers from the Episode's feed as the
// loop starts it, at the head. An Episode written before the start was seeded,
// so its first change is a diff against the seeded value: it wakes, and is not
// taken for a create.
func TestTheFirstEpisodeChangeAfterAStartWakes(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := createRow(t, st, "Episode", &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "show-s01e01"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 1, Monitored: ptr.To(true)},
	})

	w := rollup.Watch{
		Object: &catalogv1alpha1.Episode{},
		Map: func(_ context.Context, o client.Object) []reconcile.Request {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}}}
		},
		Predicates: []predicate.Predicate{k8s.UpdateOf(func(o client.Object) bool { return ptr.Deref(o.(*catalogv1alpha1.Episode).Spec.Monitored, true) })},
	}
	projs, feed, err := feedOf("Episode/monitored", watchHandler(KindEpisode, w), w.Predicates, nil, nil)
	require.NoError(t, err)
	q := &wakeLog{}
	seen := followFrom(t, st, sch, func() client.Object { return &catalogv1alpha1.Episode{} }, projs, feed, q)

	_, err = st.Patch(t.Context(), sch, "default", "show-s01e01", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, watch.Modified, seen()[0], "the first change of a seeded row is a change")
	require.Eventually(t, func() bool { return len(q.woken()) > 0 }, 5*time.Second, 10*time.Millisecond,
		"the first change after a start wakes")
	assert.Equal(t, []Key{{Kind: KindEpisode, Namespace: "default", Name: "show-s01e01"}}, q.woken())

	_, err = st.Patch(t.Context(), sch, "default", "show-s01e01", []byte(`{"spec":{"monitored":true}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(q.woken()) >= 2 }, 5*time.Second, 10*time.Millisecond, "and so does the next")
}

// TestTheFirstUnrelatedEpisodeWriteAfterAStartWakesNothing: an Episode's first
// write after a start that moves nothing its watch compares -- a label, a
// status field -- is a diff against the seed that changes no projection, and
// wakes nothing; the toggle after it does. (A source that delivered each
// row's first write as every projection changed woke a pass for each of
// the ~28k Episodes written once after a start.)
func TestTheFirstUnrelatedEpisodeWriteAfterAStartWakesNothing(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := createRow(t, st, "Episode", &catalogv1alpha1.Episode{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "show-s01e01"},
		Spec:       catalogv1alpha1.EpisodeSpec{SeriesRef: "show", SeasonNumber: 1, EpisodeNumber: 1, Monitored: ptr.To(true)},
	})
	w := rollup.Watch{
		Object: &catalogv1alpha1.Episode{},
		Map: func(_ context.Context, o client.Object) []reconcile.Request {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: o.GetNamespace(), Name: o.GetName()}}}
		},
		Predicates: []predicate.Predicate{k8s.UpdateOf(func(o client.Object) bool { return ptr.Deref(o.(*catalogv1alpha1.Episode).Spec.Monitored, true) })},
	}
	projs, feed, err := feedOf("Episode/monitored", watchHandler(KindEpisode, w), w.Predicates, nil, nil)
	require.NoError(t, err)
	q := &wakeLog{}
	seen := followFrom(t, st, sch, func() client.Object { return &catalogv1alpha1.Episode{} }, projs, feed, q)

	_, err = st.Patch(t.Context(), sch, "default", "show-s01e01", []byte(`{"metadata":{"labels":{"tier":"gold"}}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 1 }, 5*time.Second, 10*time.Millisecond, "the source took the label")
	_, err = st.Patch(t.Context(), sch, "default", "show-s01e01", []byte(`{"status":{"observedGeneration":1}}`), "catalog", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 2 }, 5*time.Second, 10*time.Millisecond, "the source took the status")
	assert.Empty(t, q.woken(), "a write that moves no compared value wakes nothing")

	_, err = st.Patch(t.Context(), sch, "default", "show-s01e01", []byte(`{"spec":{"monitored":false}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(q.woken()) == 1 }, 5*time.Second, 10*time.Millisecond, "the toggle wakes")
}
