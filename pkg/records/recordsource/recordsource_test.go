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

package recordsource

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/natsbus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
	"github.com/mediactl/clustarr/pkg/records/agentrecords"
)

// topology is the shipped single-node topology pruned to the two records
// buckets these tests watch and the two streams every topology must carry.
func topology(t *testing.T) events.Topology {
	t.Helper()
	def := events.Default().ForSingleNode()
	var top events.Topology
	for _, s := range def.Streams {
		if s.Name == events.StreamDLQ || s.Name == events.StreamAdvisories {
			top.Streams = append(top.Streams, s)
		}
	}
	for _, b := range def.Buckets {
		if b.Name == events.BucketTranscodes || b.Name == events.BucketSearches {
			top.Buckets = append(top.Buckets, b)
		}
	}
	require.Len(t, top.Buckets, 2)
	return top
}

// realBus is natsbus on an embedded JetStream server: the waker's behaviour
// rests on JetStream's UpdatesOnly and ResumeFromRevision, which membus only
// mirrors.
func realBus(t *testing.T) (*natsbus.Bus, jetstream.JetStream) {
	t.Helper()
	dir, err := os.MkdirTemp(t.TempDir(), "jetstream")
	require.NoError(t, err)
	srv, err := natsserver.NewServer(&natsserver.Options{
		ServerName: "recordsource", Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dir, NoLog: true, NoSigs: true,
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(20*time.Second))
	t.Cleanup(srv.Shutdown)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	bus, err := natsbus.New(nc)
	require.NoError(t, err)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), topology(t)))
	return bus, bus.JetStream()
}

func put(t *testing.T, kv events.KV, uid, state string) uint64 {
	t.Helper()
	b, err := json.Marshal(struct{ schema.RecordHeader }{schema.RecordHeader{
		MediaFile: schema.Ref{Namespace: "media", Name: uid, UID: uid}, Seq: 1, State: state,
	}})
	require.NoError(t, err)
	rev, err := kv.Put(context.Background(), events.RecordKey(uid), b)
	require.NoError(t, err)
	return rev
}

func name(r schema.Ref) (string, bool) { return r.Namespace + "/" + r.Name, r.Name != "" }

type added struct {
	key      string
	priority int
}

// recordingQueue records every key enqueued and its priority.
type recordingQueue struct {
	workqueue.TypedRateLimitingInterface[string]
	mu  sync.Mutex
	got []added
}

var _ priorityqueue.PriorityQueue[string] = (*recordingQueue)(nil)

func newRecordingQueue(t *testing.T) *recordingQueue {
	q := &recordingQueue{TypedRateLimitingInterface: workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]())}
	t.Cleanup(q.ShutDown)
	return q
}

func (q *recordingQueue) Add(k string) { q.AddWithOpts(priorityqueue.AddOpts{}, k) }

func (q *recordingQueue) AddWithOpts(o priorityqueue.AddOpts, ks ...string) {
	p := 0
	if o.Priority != nil {
		p = *o.Priority
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, k := range ks {
		q.got = append(q.got, added{k, p})
	}
}

func (q *recordingQueue) GetWithPriority() (string, int, bool) { panic("unused") }

func (q *recordingQueue) keys() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make([]string, 0, len(q.got))
	for _, a := range q.got {
		out = append(out, a.key)
	}
	return out
}

func (q *recordingQueue) priorityOf(k string) (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, a := range q.got {
		if a.key == k {
			return a.priority, true
		}
	}
	return 0, false
}

func shorten(t *testing.T) {
	t.Helper()
	oi, om, oc, od := reopenInitial, reopenMax, recreateCheck, openDeadline
	reopenInitial, reopenMax, recreateCheck, openDeadline = 100*time.Millisecond, 200*time.Millisecond, 50*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { reopenInitial, reopenMax, recreateCheck, openDeadline = oi, om, oc, od })
}

// The waker enqueues the file of every worker write after it opened, and
// skips the loop's own writes (requested, withdrawn), deletes, garbage, and
// whatever was written before it opened: that is read by the pass the
// informer's initial list enqueues (loop spec §4.9).
func TestSourceSkipsTheLoopsOwnWrites(t *testing.T) {
	bus, _ := realBus(t)
	kv := bus.KV(events.BucketTranscodes)
	put(t, kv, "before", records.StateAnswered)
	q := newRecordingQueue(t)
	require.NoError(t, New(bus, events.BucketTranscodes, name).Start(t.Context(), q))

	put(t, kv, "requested", records.StateRequested)
	put(t, kv, "withdrawn", records.StateWithdrawn)
	put(t, kv, "claimed", records.StateClaimed)
	put(t, kv, "answered", records.StateAnswered)
	put(t, kv, "failed", records.StateFailed)
	_, err := kv.Put(t.Context(), events.RecordKey("garbage"), []byte("{not json"))
	require.NoError(t, err)
	require.NoError(t, kv.Delete(t.Context(), events.RecordKey("before")))

	require.Eventually(t, func() bool { return len(q.keys()) >= 3 }, 10*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.ElementsMatch(t, []string{"media/claimed", "media/answered", "media/failed"}, q.keys())
}

// closingBus lets a test close the watch under a live source, as nats.go does
// when its ordered consumer gives up, and records how each watch opened.
type closingBus struct {
	inner   Bus
	mu      sync.Mutex
	cancels []context.CancelFunc
	opened  []events.WatchOptions
}

func (b *closingBus) KV(bucket string) events.KV { return &closingKV{KV: b.inner.KV(bucket), b: b} }

func (b *closingBus) closeLatest() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancels[len(b.cancels)-1]()
}

func (b *closingBus) opens() []events.WatchOptions {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]events.WatchOptions(nil), b.opened...)
}

type closingKV struct {
	events.KV
	b *closingBus
}

func (k *closingKV) Watch(ctx context.Context, pattern string, opts ...events.WatchOption) (<-chan events.Entry, error) {
	wctx, cancel := context.WithCancel(ctx)
	k.b.mu.Lock()
	k.b.cancels = append(k.b.cancels, cancel)
	k.b.opened = append(k.b.opened, events.ResolveWatchOptions(opts))
	k.b.mu.Unlock()
	return k.KV.Watch(wctx, pattern, opts...)
}

// A watch that closes while the source runs is opened again after a backoff
// from the revision after the last one seen: nothing written in the gap is
// lost, and nothing before it is delivered twice.
func TestSourceResumesFromRevisionAfterAClose(t *testing.T) {
	shorten(t)
	real, _ := realBus(t)
	bus := &closingBus{inner: real}
	kv := real.KV(events.BucketTranscodes)
	q := newRecordingQueue(t)
	require.NoError(t, New(bus, events.BucketTranscodes, name).Start(t.Context(), q))
	revA := put(t, kv, "a", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 1 }, 10*time.Second, 10*time.Millisecond)

	bus.closeLatest()
	put(t, kv, "b", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 2 }, 10*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, []string{"media/a", "media/b"}, q.keys(), "b once, a not again")
	opens := bus.opens()
	require.GreaterOrEqual(t, len(opens), 2)
	assert.True(t, opens[0].UpdatesOnly, "the first open replays nothing")
	assert.False(t, opens[1].UpdatesOnly)
	assert.Equal(t, revA+1, opens[1].FromRevision, "the reopen resumes after the last revision seen")
}

// A bucket deleted and created again under the source (a lost NATS volume, an
// operator's purge) is replayed at low priority, and every file whose status
// shows an outstanding request is woken, since its record went with the old
// bucket (loop spec §4.9, §5.15).
func TestSourceSurvivesABucketRecreatedUnderIt(t *testing.T) {
	shorten(t)
	bus, js := realBus(t)
	var woke atomic.Int32
	q := newRecordingQueue(t)
	src := New(bus, events.BucketTranscodes, name, OnRecreated[string](func(_ context.Context, enqueue func(string)) {
		woke.Add(1)
		enqueue("media/outstanding-in-status")
	}))
	require.NoError(t, src.Start(t.Context(), q))
	put(t, bus.KV(events.BucketTranscodes), "old", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 1 }, 10*time.Second, 10*time.Millisecond)

	require.NoError(t, js.DeleteKeyValue(t.Context(), events.BucketTranscodes))
	require.NoError(t, bus.Ensure(t.Context(), topology(t)))
	put(t, bus.KV(events.BucketTranscodes), "new", records.StateAnswered)

	require.Eventually(t, func() bool {
		_, outstanding := q.priorityOf("media/outstanding-in-status")
		_, fresh := q.priorityOf("media/new")
		return outstanding && fresh
	}, 15*time.Second, 20*time.Millisecond)
	assert.EqualValues(t, 1, woke.Load())
	p, _ := q.priorityOf("media/outstanding-in-status")
	assert.Equal(t, handler.LowPriority, p)
}

// Start fails, rather than leaving the loop deaf, when the bucket never
// appears within openDeadline; controller-runtime then fails the controller.
// A bucket that appears inside the window is watched (on the real bus: a
// membus KV handle binds its bucket when it is made, natsbus's on each call).
func TestStartFailsWhenTheBucketNeverAppears(t *testing.T) {
	shorten(t)
	bus := membus.New(nil)
	t.Cleanup(func() { _ = bus.Close() })
	require.NoError(t, bus.Ensure(t.Context(), events.Default().ForSingleNode()))

	began := time.Now()
	err := New(bus, "clustarr-no-such-bucket", name).Start(t.Context(), newRecordingQueue(t))
	require.ErrorIs(t, err, events.ErrBucketNotFound)
	assert.GreaterOrEqual(t, time.Since(began), 250*time.Millisecond, "it retried before giving up")

	real, _ := realBus(t)
	const late = "clustarr-late-bucket"
	withLate := topology(t)
	withLate.Buckets = append(withLate.Buckets, events.BucketSpec{Name: late, History: 1, Storage: events.StorageMemory, Replicas: 1})
	ensured := make(chan error, 1)
	go func() {
		time.Sleep(150 * time.Millisecond)
		ensured <- real.Ensure(context.Background(), withLate)
	}()
	q := newRecordingQueue(t)
	require.NoError(t, New(real, late, name).Start(t.Context(), q), "a bucket that appears inside the window is watched")
	require.NoError(t, <-ensured)
	put(t, real.KV(late), "after", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 1 }, 5*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{"media/after"}, q.keys())
}

// TestNewItemsEnqueuesEveryKeyAndSkipsDeletes (ADR-0019 §8.1): an item-keyed
// bucket's waker decodes each worker write's item and enqueues every key
// toKeys returns for it -- a search record of an Episode wakes the Episode
// and its Series -- and enqueues nothing for a delete, a requested or
// withdrawn state, a record with no item, garbage, or a write before it
// opened.
func TestNewItemsEnqueuesEveryKeyAndSkipsDeletes(t *testing.T) {
	bus, _ := realBus(t)
	kv := bus.KV(events.BucketSearches)
	w := records.NewWriter(kv, agentrecords.Searches(), "catalog-0", "v-test")
	ref := func(kind, n string) *schema.ItemRef {
		return &schema.ItemRef{Kind: kind, Ref: schema.Ref{Namespace: "media", Name: n, UID: "uid-" + n}}
	}
	search := func(it, container *schema.ItemRef, task, state string) {
		t.Helper()
		v, err := w.Write(t.Context(), agentrecords.SearchKey(task), &schema.SearchRecord{
			RecordHeader: schema.RecordHeader{Item: it, Seq: 1, State: state},
			Task:         task,
			Container:    container,
		})
		require.NoError(t, err)
		require.Equal(t, records.Wrote, v)
	}
	toKeys := func(it schema.ItemRef, value []byte) []string {
		keys := []string{it.Kind + "/" + it.Namespace + "/" + it.Name}
		var r schema.SearchRecord
		if json.Unmarshal(value, &r) == nil && r.Container != nil {
			keys = append(keys, r.Container.Kind+"/"+r.Container.Namespace+"/"+r.Container.Name)
		}
		return keys
	}

	search(ref("Movie", "before"), nil, "task-before", records.StateAnswered)
	q := newRecordingQueue(t)
	require.NoError(t, NewItems(bus, events.BucketSearches, toKeys).Start(t.Context(), q))

	series := ref("Series", "show")
	search(ref("Episode", "s01e01"), series, "task-episode", records.StateAnswered)
	search(ref("Movie", "heat"), nil, "task-movie", records.StateFailed)
	search(ref("Movie", "asked"), nil, "task-requested", records.StateRequested)
	search(ref("Movie", "gone"), nil, "task-withdrawn", records.StateWithdrawn)
	search(nil, nil, "task-no-item", records.StateAnswered)
	_, err := kv.Put(t.Context(), agentrecords.SearchKey("task-garbage"), []byte("{not json"))
	require.NoError(t, err)
	require.NoError(t, kv.Delete(t.Context(), agentrecords.SearchKey("task-episode")))
	require.NoError(t, kv.Delete(t.Context(), agentrecords.SearchKey("task-before")))
	search(ref("Movie", "last"), nil, "task-last", records.StateAnswered)

	want := []string{"Episode/media/s01e01", "Series/media/show", "Movie/media/heat", "Movie/media/last"}
	require.Eventually(t, func() bool { return len(q.keys()) >= len(want) }, 10*time.Second, 10*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, want, q.keys(), "every key of each worker write, in revision order, and nothing else")
}

// sequencedQueue is a recordingQueue that takes each entry's revision
// (Sequenced), and writes down what it was told, in order.
type sequencedQueue struct {
	*recordingQueue
	mu  sync.Mutex
	log []string
}

func (q *sequencedQueue) say(s string) {
	q.mu.Lock()
	q.log = append(q.log, s)
	q.mu.Unlock()
}

func (q *sequencedQueue) told() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string(nil), q.log...)
}

func (q *sequencedQueue) At(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[string] {
	q.say(fmt.Sprintf("at %s %d", bucket, revision))
	if created == "" {
		q.say("no incarnation")
	}
	return entryQueue{sequencedQueue: q}
}

func (q *sequencedQueue) Dealt(bucket, _ string, revision uint64) {
	q.say(fmt.Sprintf("dealt %s %d", bucket, revision))
}

// entryQueue is the queue At hands back for one entry's adds.
type entryQueue struct{ *sequencedQueue }

func (q entryQueue) Add(k string) { q.say("add " + k); q.recordingQueue.Add(k) }
func (q entryQueue) AddWithOpts(o priorityqueue.AddOpts, ks ...string) {
	for _, k := range ks {
		q.say("add " + k)
	}
	q.recordingQueue.AddWithOpts(o, ks...)
}

// A waker started with a queue that takes revisions hands it every entry
// it is delivered, in order, whatever becomes of the entry: the revision
// before the entry's adds and "dealt" after them, for a worker's write, the
// loop's own, garbage and a delete alike. The queue's owner keeps the
// bucket's floor on that (ADR-0025, part 3), and a floor that waited only
// on entries that woke something would never pass the others.
func TestSourceHandsEveryEntrysRevisionToASequencedQueue(t *testing.T) {
	bus, _ := realBus(t)
	kv := bus.KV(events.BucketTranscodes)
	q := &sequencedQueue{recordingQueue: newRecordingQueue(t)}
	src := New(bus, events.BucketTranscodes, name)
	assert.Equal(t, events.BucketTranscodes, src.Bucket())
	require.NoError(t, src.Start(t.Context(), q))

	r1 := put(t, kv, "requested", records.StateRequested)
	r2 := put(t, kv, "answered", records.StateAnswered)
	r3, err := kv.Put(t.Context(), events.RecordKey("garbage"), []byte("{not json"))
	require.NoError(t, err)
	require.NoError(t, kv.Delete(t.Context(), events.RecordKey("garbage")))
	r5 := put(t, kv, "failed", records.StateFailed)

	b := events.BucketTranscodes
	want := []string{
		fmt.Sprintf("at %s %d", b, r1), fmt.Sprintf("dealt %s %d", b, r1),
		fmt.Sprintf("at %s %d", b, r2), "add media/answered", fmt.Sprintf("dealt %s %d", b, r2),
		fmt.Sprintf("at %s %d", b, r3), fmt.Sprintf("dealt %s %d", b, r3),
		fmt.Sprintf("at %s %d", b, r3+1), fmt.Sprintf("dealt %s %d", b, r3+1),
		fmt.Sprintf("at %s %d", b, r5), "add media/failed", fmt.Sprintf("dealt %s %d", b, r5),
	}
	require.Eventually(t, func() bool { return len(q.told()) >= len(want) }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, want, q.told())
}

// resumingQueue is a sequencedQueue that keeps a floor for the bucket
// (Resumer): floor 0 is no floor.
type resumingQueue struct {
	*sequencedQueue
	floor uint64
}

func (q *resumingQueue) CaughtUp(bucket string, entries int, _ time.Duration, complete bool) {
	q.say(fmt.Sprintf("caught up %s entries=%d complete=%t", bucket, entries, complete))
}

func (q *resumingQueue) Resume(bucket, created string, first, last uint64) uint64 {
	if first > last {
		q.say("first revision past the last")
	}
	q.say(fmt.Sprintf("resume %s last=%d", bucket, last))
	if created == "" {
		q.say("no incarnation")
	}
	if q.floor == 0 {
		return 0
	}
	return q.floor + 1
}

func (q *resumingQueue) Behind(bucket, _ string, revision uint64) workqueue.TypedRateLimitingInterface[string] {
	q.say(fmt.Sprintf("behind %s %d", bucket, revision))
	return behindQueue{resumingQueue: q}
}

// behindQueue takes an entry written while no waker watched: its keys are
// told, and never reach the queue.
type behindQueue struct{ *resumingQueue }

func (q behindQueue) Add(k string) { q.say("named " + k) }
func (q behindQueue) AddWithOpts(_ priorityqueue.AddOpts, ks ...string) {
	for _, k := range ks {
		q.say("named " + k)
	}
}

// A waker whose queue keeps the bucket's floor opens its first watch
// there, not at the bucket's end (ADR-0025, part 3): what a worker wrote
// while no waker watched is handed to the queue's owner, each entry as one
// written behind, in order, before Start returns -- so before any worker of
// the controller runs -- and what is written afterwards is an entry like
// any other. With no floor it opens at the end, as every waker did, and
// what was written before is never delivered.
func TestAWakerOpensFromItsQueuesFloor(t *testing.T) {
	bus, _ := realBus(t)
	kv := bus.KV(events.BucketTranscodes)
	b := events.BucketTranscodes
	r1 := put(t, kv, "passed", records.StateAnswered) // at the floor: its wakes are passed
	r2 := put(t, kv, "while-down", records.StateAnswered)
	r3 := put(t, kv, "requested", records.StateRequested) // the loop's own write: no key
	r4 := put(t, kv, "last", records.StateFailed)

	q := &resumingQueue{sequencedQueue: &sequencedQueue{recordingQueue: newRecordingQueue(t)}, floor: r1}
	require.NoError(t, New(bus, b, name).Start(t.Context(), q))
	// Start has returned: everything written while no waker watched has
	// been dealt with already.
	assert.Equal(t, []string{
		fmt.Sprintf("resume %s last=%d", b, r4),
		fmt.Sprintf("behind %s %d", b, r2), "named media/while-down", fmt.Sprintf("dealt %s %d", b, r2),
		fmt.Sprintf("behind %s %d", b, r3), fmt.Sprintf("dealt %s %d", b, r3),
		fmt.Sprintf("behind %s %d", b, r4), "named media/last", fmt.Sprintf("dealt %s %d", b, r4),
		fmt.Sprintf("caught up %s entries=3 complete=true", b),
	}, q.told())
	assert.Empty(t, q.keys(), "an entry written while no waker watched reached the queue")

	r5 := put(t, kv, "live", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 1 }, 10*time.Second, 10*time.Millisecond)
	told := q.told()
	assert.Equal(t, []string{fmt.Sprintf("at %s %d", b, r5), "add media/live", fmt.Sprintf("dealt %s %d", b, r5)}, told[len(told)-3:])

	// No floor: the bucket's end, and nothing of what was written before.
	none := &resumingQueue{sequencedQueue: &sequencedQueue{recordingQueue: newRecordingQueue(t)}}
	require.NoError(t, New(bus, b, name).Start(t.Context(), none))
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, []string{fmt.Sprintf("resume %s last=%d", b, r5)}, none.told())
	// A floor at the bucket's end: nothing was written while no waker
	// watched, and the watch opens at the end.
	level := &resumingQueue{sequencedQueue: &sequencedQueue{recordingQueue: newRecordingQueue(t)}, floor: r5}
	require.NoError(t, New(bus, b, name).Start(t.Context(), level))
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, []string{fmt.Sprintf("resume %s last=%d", b, r5)}, level.told())

	// The bucket's last revision is of an entry that is gone, as one that
	// expired is: the catch-up ends on the watch's own mark, not on a
	// revision that will never be delivered.
	gone := &resumingQueue{sequencedQueue: &sequencedQueue{recordingQueue: newRecordingQueue(t)}, floor: r4}
	began := time.Now()
	require.NoError(t, New(endedLater{Bus: bus}, b, name).Start(t.Context(), gone))
	assert.Less(t, time.Since(began), 5*time.Second, "the catch-up waited for a revision that was never coming")
	told = gone.told()
	assert.Equal(t, []string{
		fmt.Sprintf("resume %s last=%d", b, r5+3),
		fmt.Sprintf("behind %s %d", b, r5), "named media/live", fmt.Sprintf("dealt %s %d", b, r5),
		fmt.Sprintf("caught up %s entries=1 complete=true", b),
	}, told)
}

// putAt is put with the request's time on record.
func putAt(t *testing.T, kv events.KV, uid, state string, requested time.Time) uint64 {
	t.Helper()
	b, err := json.Marshal(struct{ schema.RecordHeader }{schema.RecordHeader{
		MediaFile: schema.Ref{Namespace: "media", Name: uid, UID: uid}, Seq: 1, State: state, RequestedAt: requested,
	}})
	require.NoError(t, err)
	rev, err := kv.Put(context.Background(), events.RecordKey(uid), b)
	require.NoError(t, err)
	return rev
}

// Requested makes the queue At hands back a Stamped one.
func (q entryQueue) Requested(at time.Time) workqueue.TypedRateLimitingInterface[string] {
	q.say("requested " + at.UTC().Format(time.RFC3339))
	return q
}

// An entry delivered live hands the queue the time its record says the
// request it answers was made, before its adds: what a manager's start
// tells a worker's answer to a request made before it by (the architect's
// R1b). An entry the catch-up delivers carries none (the reckoning's own),
// nor does a record with no stamp, nor a delete.
func TestALiveEntryCarriesItsRequestsStamp(t *testing.T) {
	bus, _ := realBus(t)
	kv := bus.KV(events.BucketTranscodes)
	b := events.BucketTranscodes
	asked := time.Date(2026, 11, 29, 2, 26, 0, 0, time.UTC)
	r1 := put(t, kv, "passed", records.StateAnswered)
	r2 := putAt(t, kv, "while-down", records.StateAnswered, asked)

	q := &resumingQueue{sequencedQueue: &sequencedQueue{recordingQueue: newRecordingQueue(t)}, floor: r1}
	require.NoError(t, New(bus, b, name).Start(t.Context(), q))
	r3 := putAt(t, kv, "live", records.StateAnswered, asked)
	r4 := put(t, kv, "unstamped", records.StateAnswered)
	require.Eventually(t, func() bool { return len(q.keys()) == 2 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{
		fmt.Sprintf("resume %s last=%d", b, r2),
		fmt.Sprintf("behind %s %d", b, r2), "named media/while-down", fmt.Sprintf("dealt %s %d", b, r2),
		fmt.Sprintf("caught up %s entries=1 complete=true", b),
		fmt.Sprintf("at %s %d", b, r3), "requested 2026-11-29T02:26:00Z", "add media/live", fmt.Sprintf("dealt %s %d", b, r3),
		fmt.Sprintf("at %s %d", b, r4), "add media/unstamped", fmt.Sprintf("dealt %s %d", b, r4),
	}, q.told())

	// A bucket whose records name their request another way reads it so.
	src := New(bus, b, name, WithStamp[string](func([]byte) (time.Time, bool) { return asked.Add(time.Hour), true }))
	other := &sequencedQueue{recordingQueue: newRecordingQueue(t)}
	require.NoError(t, src.Start(t.Context(), other))
	r5 := put(t, kv, "own-stamp", records.StateAnswered)
	require.Eventually(t, func() bool { return len(other.keys()) == 1 }, 10*time.Second, 10*time.Millisecond)
	assert.Equal(t, []string{fmt.Sprintf("at %s %d", b, r5), "requested 2026-11-29T03:26:00Z", "add media/own-stamp", fmt.Sprintf("dealt %s %d", b, r5)}, other.told())
}

// endedLater is a bus whose buckets say they ended three revisions later
// than anything they hold: entries written and gone again.
type endedLater struct{ Bus }

func (b endedLater) KV(bucket string) events.KV { return endedLaterKV{KV: b.Bus.KV(bucket)} }

type endedLaterKV struct{ events.KV }

func (k endedLaterKV) Status(ctx context.Context) (events.KVStatus, error) {
	st, err := k.KV.Status(ctx)
	st.LastRevision += 3
	return st, err
}
