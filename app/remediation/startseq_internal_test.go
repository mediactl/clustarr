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
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
)

// syncQueue records the keys added, safe for a source's goroutine.
type syncQueue struct {
	workqueue.TypedRateLimitingInterface[Key]
	mu   sync.Mutex
	keys []Key
}

func (q *syncQueue) Add(k Key)                       { q.mu.Lock(); q.keys = append(q.keys, k); q.mu.Unlock() }
func (q *syncQueue) AddAfter(k Key, _ time.Duration) { q.Add(k) }
func (q *syncQueue) added() []Key {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Key{}, q.keys...)
}

// TestTheLoaderReadsAtItsStart (the ADR-0025 batch, D3; the architect): a
// resumed start's due key is the loader's, so its first read is at the
// start, not a dueEvery later.
func TestTheLoaderReadsAtItsStart(t *testing.T) {
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "due-now"}
	s := &dueSource{reader: &dueRows{dues: map[Key]time.Time{k: time.Now().Add(-time.Minute)}}}
	q := &syncQueue{}
	require.NoError(t, s.Start(t.Context(), q))
	assert.Eventually(t, func() bool { return len(q.added()) == 1 }, 2*time.Second, 10*time.Millisecond, "the due key is read at the start")
}

// recordsWaker is a records source: a bucket's waker.
type recordsWaker struct{ started atomic.Bool }

func (*recordsWaker) Bucket() string { return "clustarr-probes" }
func (s *recordsWaker) Start(context.Context, workqueue.TypedRateLimitingInterface[Key]) error {
	s.started.Store(true)
	return nil
}

// TestTheStartGateHoldsTheRecordsWakers (D3): under resume a records waker
// starts only once the gate opens -- what its bucket replays reaches no
// pass before the start's plan is queued -- and another raw source at once.
func TestTheStartGateHoldsTheRecordsWakers(t *testing.T) {
	w := newWakeTable()
	w.mode, w.gate = StartResume, NewStartGate()
	waker, other := &recordsWaker{}, &recordsWaker{}
	q := &syncQueue{}
	require.NoError(t, w.tagSource("S16/clustarr-probes", waker).Start(t.Context(), q))
	require.NoError(t, w.tagSource("backlog", sourceFunc(func(context.Context, workqueue.TypedRateLimitingInterface[Key]) error {
		other.started.Store(true)
		return nil
	})).Start(t.Context(), q))
	assert.True(t, other.started.Load(), "a source that is no records waker starts at once")
	time.Sleep(50 * time.Millisecond)
	assert.False(t, waker.started.Load(), "the records waker waits for the gate")
	w.gate.Open()
	assert.Eventually(t, waker.started.Load, time.Second, 5*time.Millisecond, "and starts once it opens")
}

// TestAPlanIsQueuedUnderItsReasons (D3): a resumed start's plan reaches the
// queue each key under its reason -- the trigger its pass is made under --
// and says when it is queued, which is when the gate may open.
func TestAPlanIsQueuedUnderItsReasons(t *testing.T) {
	w := newWakeTable()
	q := priorityqueue.New[Key]("plan-test")
	t.Cleanup(q.ShutDown)
	done := make(chan struct{})
	require.NoError(t, planSource{w: w, keys: w.planned, fanOut: func() *FanOut { return nil }, done: done}.Start(t.Context(), q))
	owed, inflight := Key{Kind: KindEpisode, Namespace: "media", Name: "owed"}, Key{Kind: KindMediaFile, Namespace: "media", Name: "busy"}
	w.planned <- map[Key]string{owed: reasonOwed, inflight: reasonInFlight}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the plan was never queued")
	}
	assert.Equal(t, 2, q.Len())
	assert.Equal(t, []string{reasonOwed}, w.take(owed), "each key under its reason")
	w.done()
	assert.Equal(t, []string{reasonInFlight}, w.take(inflight))
	w.done()
}

// TestAFullStartIsPacedLikeAResumedOne (owner, 2026-12-02): a full start's
// start-up pass reaches the fan-out, which releases 25 keys a second, and
// not the queue at once -- 70,641 keys at once pinned the manager's CPU for
// 20 minutes on talos. Falsify by queueing reasonStart's keys directly.
func TestAFullStartIsPacedLikeAResumedOne(t *testing.T) {
	w := newWakeTable()
	q := priorityqueue.New[Key]("plan-test")
	t.Cleanup(q.ShutDown)
	f := &FanOut{w: w}
	done := make(chan struct{})
	require.NoError(t, planSource{w: w, keys: w.planned, fanOut: func() *FanOut { return f }, done: done}.Start(t.Context(), q))
	plan := map[Key]string{}
	for i := range 100 {
		plan[Key{Kind: KindMediaFile, Namespace: "media", Name: fmt.Sprintf("f%03d", i)}] = reasonStart
	}
	w.planned <- plan
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the plan was never handed on")
	}
	assert.Zero(t, q.Len(), "a full start's keys went to the queue at once")
	assert.Equal(t, 100, f.Pending(), "a full start's keys are the fan-out's to release")
}

// TestOnlyAResumedStartHoldsItsGate (D3): a full start's gate is open at
// once (the old order holds); a resumed one's opens when its plan is
// queued.
func TestOnlyAResumedStartHoldsItsGate(t *testing.T) {
	full, err := NewReconciler(nil, &Env{StartMode: StartFull}, nil, Config{}, nil)
	require.NoError(t, err)
	assert.True(t, full.wakes.gate.IsOpen())
	resumed, err := NewReconciler(nil, &Env{StartMode: StartResume}, nil, Config{}, nil)
	require.NoError(t, err)
	assert.False(t, resumed.wakes.gate.IsOpen())
}
