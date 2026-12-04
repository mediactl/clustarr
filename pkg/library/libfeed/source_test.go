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
	"strconv"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

// feedRig is a store and a feed source of Issues over it, recording each
// event, with a kept projection (spec.monitored) and a hashed one (the
// labels).
type feedRig struct {
	t      *testing.T
	st     *library.Store
	sch    *library.Schema
	mu     sync.Mutex
	events []libfeed.Event
}

func newFeedRig(t *testing.T) *feedRig {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Issue"))
	require.NotNil(t, sch)
	return &feedRig{t: t, st: st, sch: sch}
}

var projections = []libfeed.Projection{
	{Name: "monitored", Keep: true, Of: func(o client.Object) string {
		if m := o.(*catalogv1.Issue).Spec.Monitored; m != nil {
			return strconv.FormatBool(*m)
		}
		return ""
	}},
	{Name: "labels", Of: func(o client.Object) string { return o.GetLabels()["tier"] }},
}

// run starts a source from from (nil: the head) until the answer is called.
func (r *feedRig) run(from func(context.Context) (int64, bool, error), gone func(context.Context) ([]types.NamespacedName, error)) (stop func()) {
	r.t.Helper()
	return r.runWith(from, gone, nil)
}

// runWith is run with a hook after each row the seed reads.
func (r *feedRig) runWith(from func(context.Context) (int64, bool, error), gone func(context.Context) ([]types.NamespacedName, error), afterSeedRow func()) (stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	o := libfeed.SourceOptions[string]{
		Store: r.st, Schema: r.sch, Consumer: "test", Poll: 20 * time.Millisecond,
		New:         func() client.Object { return &catalogv1.Issue{} },
		Projections: projections, From: from, Gone: gone,
		Handle: func(_ context.Context, e libfeed.Event, _ workqueue.TypedRateLimitingInterface[string]) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.events = append(r.events, e)
		},
	}
	if afterSeedRow != nil {
		libfeed.AfterSeedRow(&o, afterSeedRow)
	}
	require.NoError(r.t, libfeed.Source(o).Start(ctx, nil))
	return cancel
}

func (r *feedRig) take(n int) []libfeed.Event {
	r.t.Helper()
	require.Eventually(r.t, func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.events) >= n }, 5*time.Second, 10*time.Millisecond,
		"expected %d events", n)
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func issueAt(name string, monitored bool, tier string) *unstructured.Unstructured {
	u := issue(name)
	_ = unstructured.SetNestedField(u.Object, monitored, "spec", "monitored")
	if tier != "" {
		u.SetLabels(map[string]string{"tier": tier})
	}
	return u
}

func (r *feedRig) write(name string, monitored bool, tier string) {
	r.t.Helper()
	_, err := r.st.Apply(r.t.Context(), issueAt(name, monitored, tier), "test", false, true)
	require.NoError(r.t, err)
}

// TestAProjectionChangesOnlyWhenItsValueDoes (the ADR-0025 batch, E1): an
// object's first sight changes every projection; a later write changes the
// projections whose values moved and no other; a kept projection carries
// its old value in Previous, a hashed one none; a delete carries the kept
// values it had.
func TestAProjectionChangesOnlyWhenItsValueDoes(t *testing.T) {
	r := newFeedRig(t)
	defer r.run(nil, nil)()
	r.write("saga-1", false, "")
	e := r.take(1)[0]
	assert.Equal(t, watch.Added, e.Type)
	assert.Equal(t, map[string]bool{"monitored": true, "labels": true}, e.Changed, "a first sight changes every projection")

	r.write("saga-1", true, "")
	e = r.take(1)[0]
	assert.Equal(t, watch.Modified, e.Type)
	assert.Equal(t, map[string]bool{"monitored": true}, e.Changed)
	assert.Equal(t, map[string]string{"monitored": "false"}, e.Previous, "the kept old value")

	r.write("saga-1", true, "gold")
	e = r.take(1)[0]
	assert.Equal(t, map[string]bool{"labels": true}, e.Changed, "only what moved")
	assert.Empty(t, e.Previous, "a hashed projection keeps no value")

	require.NoError(t, r.st.Delete(t.Context(), r.sch, "default", "saga-1", library.Preconditions{}))
	e = r.take(1)[0]
	assert.Equal(t, watch.Deleted, e.Type)
	assert.Equal(t, map[string]string{"monitored": "true"}, e.Previous, "a delete carries the kept values")

	var m float64
	r.write("saga-2", true, "")
	r.take(1)
	require.Eventually(t, func() bool {
		m = gaugeValue(t, metrics.LibraryProjectionBytes.WithLabelValues("Issue", "test"))
		return m > 0
	}, 2*time.Second, 10*time.Millisecond)
	assert.Equal(t, float64(8*2+len("true")), m, "8 bytes a hash per projection, and each kept value")
}

// TestASourceResumesFromItsRecordedPosition (E1; A1-1): writes made while
// the source was stopped are delivered at its next start, from the
// consumer's recorded position, not from the head.
func TestASourceResumesFromItsRecordedPosition(t *testing.T) {
	r := newFeedRig(t)
	stop := r.run(nil, nil)
	r.write("before", false, "")
	r.take(1)
	stop()
	pos, err := r.st.Head(t.Context(), r.sch)
	require.NoError(t, err)
	r.write("while-stopped", false, "")
	defer r.run(func(context.Context) (int64, bool, error) { return pos, true, nil }, nil)()
	e := r.take(1)[0]
	assert.Equal(t, "while-stopped", e.Key.Name, "delivered from the recorded position")
}

// TestAnExpiredSourceCatchesUpAndLosesNothing (E1; A1-2): a source whose
// position is behind the feed's trim catches up by version -- every row
// written since, delivered -- and its consumer's anti-join gives the
// deletes made meanwhile, with no projections.
func TestAnExpiredSourceCatchesUpAndLosesNothing(t *testing.T) {
	r := newFeedRig(t)
	r.write("old", false, "")
	r.write("gone", false, "")
	pos, err := r.st.Head(t.Context(), r.sch)
	require.NoError(t, err)
	r.write("new", true, "")
	r.write("old", true, "")
	require.NoError(t, r.st.Delete(t.Context(), r.sch, "default", "gone", library.Preconditions{}))
	require.NoError(t, r.st.Trim(t.Context(), 0))
	defer r.run(func(context.Context) (int64, bool, error) { return pos, true, nil },
		func(context.Context) ([]types.NamespacedName, error) {
			return []types.NamespacedName{{Namespace: "default", Name: "gone"}}, nil
		})()
	got := map[string]watch.EventType{}
	for _, e := range r.take(3) {
		got[e.Key.Name] = e.Type
	}
	assert.Equal(t, map[string]watch.EventType{"new": watch.Added, "old": watch.Added, "gone": watch.Deleted}, got,
		"every row written since the position, and the delete")
}

func gaugeValue(t *testing.T, g interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, g.Write(&m))
	return m.GetGauge().GetValue()
}

// TestTheFirstChangeAfterAStartIsADiffAgainstTheSeed: a source that starts at
// the head seeds each existing row's projections, waking nothing, so the
// first write to a row after the start is an ordinary Modified: only the
// projections whose values moved are Changed, with the seeded value as
// Previous. A label-only write changes the labels alone; a write that moves
// no projection changes none; a row created after the start is Added.
func TestTheFirstChangeAfterAStartIsADiffAgainstTheSeed(t *testing.T) {
	r := newFeedRig(t)
	r.write("saga-1", false, "")
	r.write("saga-2", false, "")
	r.write("saga-3", true, "gold")
	defer r.run(nil, nil)()

	r.write("saga-1", true, "")
	e := r.take(1)[0]
	assert.Equal(t, watch.Modified, e.Type, "the row is known from the seed")
	assert.Equal(t, map[string]bool{"monitored": true}, e.Changed, "only what moved")
	assert.Equal(t, map[string]string{"monitored": "false"}, e.Previous, "the seeded value")

	r.write("saga-2", false, "gold")
	e = r.take(1)[0]
	assert.Equal(t, watch.Modified, e.Type)
	assert.Equal(t, map[string]bool{"labels": true}, e.Changed, "a label-only first write moves no monitored")

	_, err := r.st.Patch(t.Context(), r.sch, "default", "saga-3", []byte(`{"status":{"title":"Saga"}}`), "test", true)
	require.NoError(t, err)
	e = r.take(1)[0]
	assert.Equal(t, watch.Modified, e.Type)
	assert.Empty(t, e.Changed, "a write that moves no projection changes none")

	r.write("saga-4", false, "")
	e = r.take(1)[0]
	assert.Equal(t, watch.Added, e.Type, "a create after the start is an addition")
	assert.Equal(t, map[string]bool{"monitored": true, "labels": true}, e.Changed)
}

// TestAWriteDuringTheSeedIsDelivered: the seed reads in one snapshot and the
// feed is followed from that snapshot's sequence number, so a write that
// commits while the seed reads -- to a row it has read, to one it has not,
// and a create -- is in the feed after it, and no change falls between the
// two.
func TestAWriteDuringTheSeedIsDelivered(t *testing.T) {
	r := newFeedRig(t)
	r.write("saga-1", false, "")
	r.write("saga-2", false, "")
	once := sync.Once{}
	defer r.runWith(nil, nil, func() {
		once.Do(func() {
			r.write("saga-1", true, "")
			r.write("saga-2", true, "")
			r.write("saga-3", false, "")
		})
	})()

	got := map[string]libfeed.Event{}
	for _, e := range r.take(3) {
		got[e.Key.Name] = e
	}
	require.Len(t, got, 3)
	for _, name := range []string{"saga-1", "saga-2"} {
		assert.Equal(t, watch.Modified, got[name].Type, name)
		assert.Equal(t, map[string]bool{"monitored": true}, got[name].Changed, name+": a diff against the seeded value, not a first sight")
		assert.Equal(t, map[string]string{"monitored": "false"}, got[name].Previous, name)
	}
	assert.Equal(t, watch.Added, got["saga-3"].Type, "a create committed during the seed")
}

// TestARowMadeAgainInOneWindowIsAddedAgain: a seeded row deleted and made
// again under its name before the follower reads is, in the feed, one
// change with op A. Whatever the source kept of the row that went is of
// another row, so the new one is a first sight -- not a Modified with no
// projection moved, which wakes nothing.
func TestARowMadeAgainInOneWindowIsAddedAgain(t *testing.T) {
	r := newFeedRig(t)
	r.write("saga-1", true, "gold")
	defer r.run(nil, nil)()

	tx, err := r.st.DB().BeginTx(t.Context(), nil)
	require.NoError(t, err)
	var body []byte
	require.NoError(t, tx.QueryRowContext(t.Context(), `SELECT body FROM library.`+r.sch.Table+` WHERE name='saga-1'`).Scan(&body))
	_, err = tx.ExecContext(t.Context(), `DELETE FROM library.`+r.sch.Table+` WHERE name='saga-1'`)
	require.NoError(t, err)
	_, err = tx.ExecContext(t.Context(), `INSERT INTO library.`+r.sch.Table+` (namespace, name, body) VALUES ('default','saga-1', jsonb_set($1::jsonb, '{metadata,uid}', '"new-uid"'))`, string(body))
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	e := r.take(1)[0]
	assert.Equal(t, watch.Added, e.Type, "a row made is a first sight")
	assert.Equal(t, map[string]bool{"monitored": true, "labels": true}, e.Changed, "every projection")
}

// TestAStartNeverWaitsForAConnectionItsSnapshotHolds: a projection that
// reads the store (a map) is evaluated after the seed's snapshot closes, and
// at most two seeds run at once, so six kinds starting together on a pool of
// four connections cannot each hold one while waiting for another.
func TestAStartNeverWaitsForAConnectionItsSnapshotHolds(t *testing.T) {
	st := librarytest.Start(t).StoreWith(t, library.Options{MaxConns: 4})
	schs := st.Schemas().Sorted()[:6]
	var wg sync.WaitGroup
	errs := make(chan error, len(schs))
	for _, sch := range schs {
		for i := range 5 {
			_, err := st.DB().ExecContext(t.Context(), `INSERT INTO library.`+sch.Table+` (namespace, name, body)
				VALUES ('default', 'r-'||$1::text, jsonb_build_object('apiVersion', $2::text, 'kind', $3::text, 'metadata', jsonb_build_object('name', 'r-'||$1::text, 'namespace', 'default')))`,
				strconv.Itoa(i), sch.GVK.GroupVersion().String(), sch.GVK.Kind)
			require.NoError(t, err)
		}
		read := func(ctx context.Context, o client.Object) string {
			time.Sleep(100 * time.Millisecond) // a map's reads take time; the starts overlap
			h, err := st.Head(ctx, sch)        // a second connection, as a map's reads are
			if err != nil {
				return err.Error()
			}
			return strconv.FormatInt(h, 10)
		}
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			o := libfeed.SourceOptions[string]{
				Store: st, Schema: sch, Consumer: "pool", Poll: time.Hour,
				New:         func() client.Object { return &unstructured.Unstructured{} },
				Projections: []libfeed.Projection{{Name: "mapped", Keep: true, Read: read}},
				Handle:      func(context.Context, libfeed.Event, workqueue.TypedRateLimitingInterface[string]) {},
			}
			errs <- libfeed.Source(o).Start(ctx, nil)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err, "a start must finish, not wait on the pool")
	}
}

// TestASeededReadProjectionIsTheOldValueOfItsFirstChange: a projection that
// reads other state is seeded after the snapshot, and the first change of
// the row diffs against it.
func TestASeededReadProjectionIsTheOldValueOfItsFirstChange(t *testing.T) {
	r := newFeedRig(t)
	r.write("saga-1", false, "")
	var mu sync.Mutex
	state := "before"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	o := libfeed.SourceOptions[string]{
		Store: r.st, Schema: r.sch, Consumer: "test", Poll: 20 * time.Millisecond,
		New: func() client.Object { return &catalogv1.Issue{} },
		Projections: []libfeed.Projection{{Name: "mapped", Keep: true, Read: func(context.Context, client.Object) string {
			mu.Lock()
			defer mu.Unlock()
			return state
		}}},
		Handle: func(_ context.Context, e libfeed.Event, _ workqueue.TypedRateLimitingInterface[string]) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.events = append(r.events, e)
		},
	}
	require.NoError(t, libfeed.Source(o).Start(ctx, nil))
	mu.Lock()
	state = "after"
	mu.Unlock()
	r.write("saga-1", true, "")
	e := r.take(1)[0]
	assert.Equal(t, watch.Modified, e.Type)
	assert.Equal(t, map[string]bool{"mapped": true}, e.Changed)
	assert.Equal(t, map[string]string{"mapped": "before"}, e.Previous)
}
