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

package librelay_test

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/librelay"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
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

type rig struct {
	t         *testing.T
	store     *library.Store
	bus       *membus.Bus
	positions *readwrite.Progress
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))
	return &rig{t: t, store: st, bus: bus, positions: &readwrite.Progress{DB: st.DB()}}
}

// start runs a relay until the returned stop is called, which waits for it
// to end; recordEvery 0 is the relay's default.
func (r *rig) start(recordEvery time.Duration) (stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	relay := &librelay.Relay{
		Store: r.store, Positions: r.positions, Bus: r.bus, Source: "manager@test",
		Poll: 50 * time.Millisecond, RecordEvery: recordEvery,
	}
	go func() { defer close(done); _ = relay.Start(ctx) }()
	require.Eventually(r.t, func() bool { // every kind has a position: the relay is following
		for _, sch := range r.store.Schemas().Sorted() {
			if _, ok, err := r.positions.Position(r.t.Context(), librelay.PositionSource(sch.GVK.Kind)); err != nil || !ok {
				return false
			}
		}
		return true
	}, 10*time.Second, 20*time.Millisecond)
	return func() { cancel(); <-done }
}

// relayed is every message the stream holds, in order.
func (r *rig) relayed() []schema.LibraryChange {
	r.t.Helper()
	fill, err := r.bus.StreamFill(r.t.Context(), events.StreamLibrary)
	require.NoError(r.t, err)
	var out []schema.LibraryChange
	for seq := uint64(1); seq <= fill.Messages; seq++ {
		subject, env, err := r.bus.Message(r.t.Context(), events.StreamLibrary, seq)
		require.NoError(r.t, err)
		var c schema.LibraryChange
		require.NoError(r.t, schema.Decode(env.Schema, env.Data, &c))
		require.Equal(r.t, events.LibrarySubject(c.Kind), subject)
		out = append(out, c)
	}
	return out
}

func (r *rig) waitFor(n int) []schema.LibraryChange {
	r.t.Helper()
	var got []schema.LibraryChange
	require.Eventually(r.t, func() bool { got = r.relayed(); return len(got) >= n }, 10*time.Second, 20*time.Millisecond,
		"wanted %d relayed changes", n)
	return got
}

func (r *rig) issueHead() int64 {
	r.t.Helper()
	head, err := r.store.Head(r.t.Context(), r.store.Schemas().For(catalogv1.GroupVersion.WithKind("Issue")))
	require.NoError(r.t, err)
	return head
}

// value is a counter's count.
func value(c prometheus.Counter) float64 {
	var m dto.Metric
	if err := c.Write(&m); err != nil {
		return -1
	}
	return m.GetCounter().GetValue()
}

func short(c schema.LibraryChange) string { return c.Op + " " + c.Ref.Name }

// TestEveryChangeIsRelayedInOrder: each write after the relay's first start
// is published on its kind's subject in the feed's order, as a signal --
// the key, the version the object's resourceVersion now is, what happened
// -- and nothing written before the first start is.
func TestEveryChangeIsRelayedInOrder(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	_, err := r.store.Create(ctx, issue("before"), "clustarr")
	require.NoError(t, err)
	stop := r.start(0)
	defer stop()

	created, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	r.waitFor(1)
	created.SetLabels(map[string]string{"x": "y"})
	_, err = r.store.Update(ctx, created, "clustarr", false)
	require.NoError(t, err)
	r.waitFor(2)
	sch := r.store.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	require.NoError(t, r.store.Delete(ctx, sch, "default", "a", library.Preconditions{}))
	got := r.waitFor(3)

	var ops []string
	for _, c := range got {
		ops = append(ops, short(c))
		assert.Equal(t, "Issue", c.Kind)
		assert.Equal(t, "default", c.Ref.Namespace)
	}
	assert.Equal(t, []string{"added a", "modified a", "deleted a"}, ops)
	assert.Less(t, got[0].Version, got[1].Version)
	assert.Less(t, got[1].Version, got[2].Version)
	assert.Equal(t, r.issueHead(), got[2].Version, "the delete carries its own sequence")
}

// TestARestartResumesFromItsPosition: a relay stopped and started again
// publishes what was written while it was away, and nothing it had
// published, from the position it recorded when it stopped.
func TestARestartResumesFromItsPosition(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	stop := r.start(time.Hour) // only the stop records
	_, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	r.waitFor(1)
	stop()

	_, err = r.store.Create(ctx, issue("b"), "clustarr")
	require.NoError(t, err)
	before := value(metrics.LibraryRelayed.WithLabelValues("Issue", "duplicate"))
	stop = r.start(0)
	defer stop()
	r.waitFor(2)
	time.Sleep(200 * time.Millisecond) // a republish of "a" would show by now
	got := r.relayed()
	require.Len(t, got, 2)
	assert.Equal(t, []string{"added a", "added b"}, []string{short(got[0]), short(got[1])})
	assert.InDelta(t, before, value(metrics.LibraryRelayed.WithLabelValues("Issue", "duplicate")), 0,
		"nothing was published again")
}

// TestARepublishIsAbsorbed: two relays from one position -- a leader that
// had not recorded its position when a new one began -- publish the same
// changes, and the stream keeps each once: the Msg-Id is the kind's
// sequence. Falsify by giving a change a Msg-Id of its own each time.
func TestARepublishIsAbsorbed(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	stop1 := r.start(time.Hour)
	defer stop1()
	_, err := r.store.Create(ctx, issue("a"), "clustarr")
	require.NoError(t, err)
	r.waitFor(1)

	before := value(metrics.LibraryRelayed.WithLabelValues("Issue", "duplicate"))
	stop2 := r.start(time.Hour)
	defer stop2()
	require.Eventually(t, func() bool {
		return value(metrics.LibraryRelayed.WithLabelValues("Issue", "duplicate")) > before
	}, 10*time.Second, 20*time.Millisecond, "the second relay published the change again")
	assert.Len(t, r.relayed(), 1, "the stream kept the change once")
}

// TestATrimmedFeedIsARelist: a relay whose position the feed was trimmed
// past -- the manager away longer than the feed keeps changes -- publishes
// a relist marker at the kind's head instead of skipping silently, and
// relays on from there. Falsify by answering the head from the catch-up
// with no marker.
func TestATrimmedFeedIsARelist(t *testing.T) {
	r := newRig(t)
	ctx := t.Context()
	stop := r.start(0)
	stop()

	for _, n := range []string{"c", "d"} {
		_, err := r.store.Create(ctx, issue(n), "clustarr")
		require.NoError(t, err)
	}
	require.NoError(t, r.store.Trim(ctx, 0))
	head := r.issueHead()
	before := value(metrics.LibraryRelayRelists.WithLabelValues("Issue"))
	stop = r.start(0)
	defer stop()
	got := r.waitFor(1)
	assert.Equal(t, schema.LibraryChange{Kind: "Issue", Version: head, Op: schema.LibraryRelist}, got[0])
	assert.InDelta(t, before+1, value(metrics.LibraryRelayRelists.WithLabelValues("Issue")), 0)

	_, err := r.store.Create(ctx, issue("e"), "clustarr")
	require.NoError(t, err)
	got = r.waitFor(2)
	assert.Equal(t, "added e", short(got[1]))
}
