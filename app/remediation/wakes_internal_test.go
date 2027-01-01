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
	"sync/atomic"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

func wakesCounted(kind KeyKind, trigger string) float64 {
	var m dto.Metric
	if err := metrics.RemediationWakesTotal.WithLabelValues(string(kind), trigger).Write(&m); err != nil {
		panic(err)
	}
	return m.GetCounter().GetValue()
}

// A pass is labelled by what asked for it since its key's last pass began:
// the sources in the order they asked, else what the pass before left,
// else the timer.
func TestAPassTakesWhatAskedForIt(t *testing.T) {
	w := newWakeTable()
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "heat"}
	other := Key{Kind: KindMediaFile, Namespace: "media", Name: "ronin"}

	assert.Equal(t, []string{TriggerTimer}, w.take(k), "a pass nothing asked for is the timer's")

	w.note(k, "S16/clustarr-probes")
	w.note(k, "S1")
	w.note(k, "S16/clustarr-probes")
	w.note(other, "S1")
	assert.Equal(t, []string{"S16/clustarr-probes", "S1"}, w.take(k), "the triggers in the order they asked, each once")
	assert.Equal(t, []string{TriggerTimer}, w.take(k), "a pass's triggers outlived it")
	assert.Equal(t, []string{"S1"}, w.take(other))

	// What a pass leaves its next is read only when no source asks meanwhile.
	w.requeued(k, TriggerRetry)
	assert.Equal(t, []string{TriggerRetry}, w.take(k))
	w.requeued(k, TriggerRetry)
	w.note(k, "S1")
	assert.Equal(t, []string{"S1"}, w.take(k))
	assert.Equal(t, []string{TriggerTimer}, w.take(k), "a retry outlived the pass that answered it")

	// The table is the queue's size: nothing is kept for a key at rest, and
	// one key's notes are bounded.
	for i := range 3 * wakeNotesMax {
		w.note(k, "source-"+string(rune('a'+i)))
	}
	assert.Len(t, w.take(k), wakeNotesMax)
	assert.Empty(t, w.now)
	assert.Empty(t, w.later)

	// A start queues every key; once they are passed the table gives the
	// room back.
	for i := range 2 * wakeTableShrink {
		w.note(Key{Kind: KindMediaFile, Namespace: "media", Name: fmt.Sprint(i)}, "S1"+StartSuffix)
	}
	require.Equal(t, 2*wakeTableShrink, w.peak)
	for i := range 2 * wakeTableShrink {
		require.Equal(t, []string{"S1" + StartSuffix}, w.take(Key{Kind: KindMediaFile, Namespace: "media", Name: fmt.Sprint(i)}))
	}
	assert.Zero(t, w.peak, "the table kept the room of a start's queue")

	var none *wakeTable
	none.note(k, "S1")
	none.requeued(k, TriggerRetry)
	assert.Equal(t, []string{TriggerTimer}, none.take(k), "a loop built without a table")
}

// A source's adds reach the queue as they did, at the priority they had,
// and are noted under its name: the cache's initial list at low priority
// under "<name>@start", a user's intent at PriorityUser, a delayed add
// counted and left to the timer.
func TestATaggedSourceAddsAsItDidAndIsNoted(t *testing.T) {
	file := func(rv string, annotations map[string]string) client.Object {
		return &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "heat", ResourceVersion: rv, Annotations: annotations}}
	}
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "heat"}
	intent := catalogv1alpha1.IntentAnnotations()[0]

	for _, tagged := range []bool{false, true} {
		q := priorityqueue.New[Key]("wakes-test")
		t.Cleanup(q.ShutDown)
		w := newWakeTable()
		h := mediaFileEvents(nil, nil)
		if tagged {
			h = w.tagHandler("S1", h)
		}
		ctx := context.Background()
		next := func() int {
			t.Helper()
			got, prio, shutdown := q.GetWithPriority()
			require.False(t, shutdown)
			require.Equal(t, k, got)
			q.Done(got)
			return prio
		}

		h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("1", nil), IsInInitialList: true}, q)
		assert.Equal(t, handler.LowPriority, next(), "tagged=%v: the initial list's priority", tagged)
		if tagged {
			assert.Equal(t, []string{"S1" + StartSuffix}, w.take(k))
		}

		h.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("1", nil)}, q)
		assert.Equal(t, 0, next(), "tagged=%v: a new file's priority", tagged)
		if tagged {
			assert.Equal(t, []string{"S1"}, w.take(k))
		}

		h.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: file("1", nil), ObjectNew: file("2", map[string]string{intent: "x"})}, q)
		assert.Equal(t, PriorityUser, next(), "tagged=%v: a user's intent", tagged)
		if tagged {
			assert.Equal(t, []string{"S1"}, w.take(k))
		}
	}

	// A raw source, and a delayed add.
	q := priorityqueue.New[Key]("wakes-test-raw")
	t.Cleanup(q.ShutDown)
	w := newWakeTable()
	item := Key{Kind: "Episode", Namespace: "media", Name: "show-s01e01"}
	src := w.tagSource("S30", sourceFunc(func(_ context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
		addWithPriority(q, item, PriorityUser)
		q.(priorityqueue.PriorityQueue[Key]).AddWithOpts(priorityqueue.AddOpts{After: time.Hour}, k)
		return nil
	}))
	before, delayed := wakesCounted("Episode", "S30"), wakesCounted(KindMediaFile, "S30")
	require.NoError(t, src.Start(context.Background(), q))
	got, prio, _ := q.GetWithPriority()
	assert.Equal(t, item, got)
	assert.Equal(t, PriorityUser, prio)
	assert.Equal(t, []string{"S30"}, w.take(item))
	assert.Equal(t, before+1, wakesCounted("Episode", "S30"))
	assert.Equal(t, delayed+1, wakesCounted(KindMediaFile, "S30"), "a delayed add is a request")
	assert.Equal(t, []string{TriggerTimer}, w.take(k), "a delayed add was noted against a pass that may run before it fires")
}

type sourceFunc func(context.Context, workqueue.TypedRateLimitingInterface[Key]) error

func (f sourceFunc) Start(ctx context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	return f(ctx, q)
}

// A start has settled at the first quiet after its first pass: nothing
// queued, no pass running. It is reported once, less the quiet itself.
func TestAStartSettlesAtItsFirstQuiet(t *testing.T) {
	var took atomic.Int64
	settled := func() float64 { return time.Duration(took.Load()).Seconds() }
	q := priorityqueue.New[Key]("wakes-test-settle")
	t.Cleanup(q.ShutDown)
	w := newWakeTable()
	w.settleQuiet, w.settlePoll = 60*time.Millisecond, 5*time.Millisecond
	gauge := w.reportSettled
	// This table's own report: another test's manager settles in the
	// process's gauge at its own time.
	w.reportSettled = func(started, at time.Time) { gauge(started, at); took.Store(int64(at.Sub(started))) }
	k := Key{Kind: KindMediaFile, Namespace: "media", Name: "heat"}
	w.tag(q, "S1").Add(k)

	w.take(k) // the first pass begins; the key is still queued
	time.Sleep(150 * time.Millisecond)
	assert.Zero(t, settled(), "a start settled with a pass running and a key queued")
	got, _ := q.Get()
	q.Done(got)
	time.Sleep(150 * time.Millisecond)
	assert.Zero(t, settled(), "a start settled with a pass running")
	w.done()
	require.Eventually(t, func() bool { return settled() > 0 }, 2*time.Second, 5*time.Millisecond, "the start never settled")
	assert.InDelta(t, 0.3, settled(), 0.15, "the time to settle is from the first pass to the start of the quiet")
	var m dto.Metric
	require.NoError(t, metrics.RemediationStartSettledTimestamp.WithLabelValues().Write(&m))
	assert.InDelta(t, float64(time.Now().Unix()), m.GetGauge().GetValue(), 5, "when it settled is not exported")
}
