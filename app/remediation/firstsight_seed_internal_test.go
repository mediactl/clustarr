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
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/test/librarytest"
)

// prioLog is a priority queue that remembers each add and its priority.
type prioLog struct {
	priorityqueue.PriorityQueue[Key]
	mu   sync.Mutex
	prio []int
}

func (q *prioLog) Add(Key) { q.mu.Lock(); q.prio = append(q.prio, 0); q.mu.Unlock() }
func (q *prioLog) AddWithOpts(o priorityqueue.AddOpts, ks ...Key) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for range ks {
		q.prio = append(q.prio, ptr.Deref(o.Priority, 0))
	}
}

func (q *prioLog) priorities() []int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]int(nil), q.prio...)
}

// TestTheFirstMediaFileWritesAfterAStartWakeAtTheirOwnPriority (S1): a file's
// first status-only write after a start moves nothing the S1 feed compares
// and wakes nothing -- not a user-priority wake, which a source that took
// every row's first write for every projection changed made of each of the
// ~35k files on talos, queued ahead of real intents after every start. A
// spec change after it wakes at the normal priority, and an intent
// annotation at PriorityUser.
func TestTheFirstMediaFileWritesAfterAStartWakeAtTheirOwnPriority(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := createRow(t, st, "MediaFile", &catalogv1alpha1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "f"},
		Spec:       catalogv1alpha1.MediaFileSpec{Path: "/data/f.mkv", MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "film"}},
	})
	projs, feed := mediaFileFeed(nil, nil)
	pq := &prioLog{}
	seen := followFrom(t, st, sch, func() client.Object { return &catalogv1alpha1.MediaFile{} }, projs,
		func(ctx context.Context, e libfeed.Event, _ workqueue.TypedRateLimitingInterface[Key]) {
			feed(ctx, e, pq)
		}, &wakeLog{})

	_, err := st.Patch(t.Context(), sch, "default", "f", []byte(`{"status":{"observedGeneration":1}}`), "catalog", true)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(seen()) >= 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Empty(t, pq.priorities(), "a first status-only write wakes nothing, at any priority")

	_, err = st.Patch(t.Context(), sch, "default", "f", []byte(`{"spec":{"path":"/data/g.mkv"}}`), "import", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(pq.priorities()) >= 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []int{0}, pq.priorities(), "a spec change wakes at the normal priority")

	_, err = st.Patch(t.Context(), sch, "default", "f",
		[]byte(`{"metadata":{"annotations":{"`+catalogv1alpha1.AnnotationReprobe+`":"1"}}}`), "clustarr-ui", false)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(pq.priorities()) >= 2 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []int{0, PriorityUser}, pq.priorities(), "an intent wakes at PriorityUser")
}
