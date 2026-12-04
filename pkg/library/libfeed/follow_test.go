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

package libfeed_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

func issue(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Issue",
		"metadata": map[string]any{"name": name, "namespace": "default"},
		"spec":     map[string]any{"comicRef": "saga", "number": "1", "calculatedNumberCentis": int64(100)},
	}}
}

// TestAnExpiredCursorIsCountedNotSkipped (A1-2): a follower whose cursor
// is behind the feed's trim is never left to skip: the catch-up is counted
// (cause expired) and run, and the follow goes on from the cursor it
// answers, missing no later write.
func TestAnExpiredCursorIsCountedNotSkipped(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	require.NotNil(t, sch)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, n := range []string{"a", "b"} {
		_, err := st.Create(ctx, issue(n), "clustarr")
		require.NoError(t, err)
	}
	require.NoError(t, st.Trim(ctx, 0))
	head, err := st.Head(ctx, sch)
	require.NoError(t, err)

	var mu sync.Mutex
	seen := map[string]bool{}
	caughtUp := 0
	f := &libfeed.Follower{
		Store: st, Schema: sch, Poll: 50 * time.Millisecond, Consumer: "test-consumer",
		Handle: func(_ context.Context, changes []library.Change, _ int64) error {
			mu.Lock()
			defer mu.Unlock()
			for _, c := range changes {
				seen[c.Name] = true
			}
			return nil
		},
		Expired: func(context.Context) (int64, error) {
			mu.Lock()
			defer mu.Unlock()
			caughtUp++
			seen["a"], seen["b"] = true, true // what a catch-up by version reads
			return head, nil
		},
	}
	before := counterValue(t, metrics.LibraryFeedCatchups.WithLabelValues("Issue", "test-consumer", "expired"))
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx, 0) }()
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return caughtUp == 1 }, 10*time.Second, 20*time.Millisecond)
	_, err = st.Create(ctx, issue("c"), "clustarr")
	require.NoError(t, err)
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return seen["c"] }, 10*time.Second, 20*time.Millisecond, "a write after the catch-up is followed")
	cancel()
	<-done
	assert.Equal(t, before+1, counterValue(t, metrics.LibraryFeedCatchups.WithLabelValues("Issue", "test-consumer", "expired")))
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, 1, caughtUp, "caught up once, then followed")
}

// TestACatchUpThatReachesNoFurtherWaitsForTheNextWake: a catch-up that
// answers the cursor it was given (the head behind the cursor) is tried
// again at the next poll, not in a loop with no wait.
func TestACatchUpThatReachesNoFurtherWaitsForTheNextWake(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	require.NotNil(t, sch)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for _, n := range []string{"a", "b"} {
		_, err := st.Create(ctx, issue(n), "clustarr")
		require.NoError(t, err)
	}
	require.NoError(t, st.Trim(ctx, 0))
	var calls atomic.Int64
	f := &libfeed.Follower{
		Store: st, Schema: sch, Poll: 100 * time.Millisecond, Consumer: "test-spin",
		Handle:  func(context.Context, []library.Change, int64) error { return nil },
		Expired: func(context.Context) (int64, error) { calls.Add(1); return 0, nil },
	}
	done := make(chan struct{})
	go func() { defer close(done); f.Run(ctx, 0) }()
	time.Sleep(550 * time.Millisecond)
	cancel()
	<-done
	assert.Positive(t, calls.Load())
	assert.LessOrEqual(t, calls.Load(), int64(8), "about one try per poll")
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}
