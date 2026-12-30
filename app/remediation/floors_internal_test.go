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
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/priorityqueue"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
)

// recordedProgress is a ProgressWriter that writes down, in order, what it
// is told, with the adds a loggedQueue saw between.
type recordedProgress struct {
	mu   sync.Mutex
	log  []string
	gen  uint64
	live map[Key]uint64
}

func (p *recordedProgress) say(format string, args ...any) {
	p.mu.Lock()
	p.log = append(p.log, fmt.Sprintf(format, args...))
	p.mu.Unlock()
}

func (p *recordedProgress) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.log
	p.log = nil
	return out
}

func (p *recordedProgress) Begin(k Key) uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.live[k]
}

func (p *recordedProgress) Passed(k Key, began uint64, pass Pass) {
	uid, due := pass.UID, pass.NextDue
	p.mu.Lock()
	settled := ""
	if gen, owed := p.live[k]; owed && gen == began {
		delete(p.live, k)
		settled = " settles"
	}
	p.mu.Unlock()
	d := "none"
	if !due.IsZero() {
		d = due.UTC().Format("15:04:05")
	}
	extra := ""
	if pass.PlannersVersion != PlannersVersionOf(k.Kind) {
		extra += " version=" + pass.PlannersVersion
	}
	if pass.Audited {
		extra += " audited"
	}
	if len(pass.Parents) > 0 {
		var parents []string
		for _, k := range pass.Parents {
			parents = append(parents, string(k.Kind)+"/"+k.Name)
		}
		extra += " parents=" + strings.Join(parents, ",")
	}
	p.say("passed %s uid=%s due=%s%s%s", k.Name, uid, d, extra, settled)
}

func (p *recordedProgress) Owe(trigger string, keys ...Key) {
	p.mu.Lock()
	if p.live == nil {
		p.live = map[Key]uint64{}
	}
	for _, k := range keys {
		p.gen++
		p.live[k] = p.gen
	}
	p.mu.Unlock()
	for _, k := range keys {
		p.say("owe %s %s", trigger, k.Name)
	}
}

func (p *recordedProgress) Handled(kind, _, name, rv string) {
	p.say("handled %s/%s %s", kind, name, rv)
}

func (p *recordedProgress) Named(kind, _, name string, keys []Key) {
	names := make([]string, 0, len(keys))
	for _, k := range keys {
		names = append(names, k.Name)
	}
	p.say("named %s/%s %v", kind, name, names)
}

func (p *recordedProgress) Floor(source, created string, floor int64) {
	if created != "" {
		source += "@" + created
	}
	p.say("floor %s %d", source, floor)
}
func (p *recordedProgress) Forget(kind, _, name string) { p.say("forget %s/%s", kind, name) }

// loggedQueue writes each add into the progress's log, so a test reads
// what was told to the writer before and after it.
type loggedQueue struct {
	priorityqueue.PriorityQueue[Key]
	p *recordedProgress
}

func (q loggedQueue) Add(k Key) { q.p.say("add %s", k.Name); q.PriorityQueue.Add(k) }
func (q loggedQueue) AddWithOpts(o priorityqueue.AddOpts, keys ...Key) {
	for _, k := range keys {
		q.p.say("add %s", k.Name)
	}
	q.PriorityQueue.AddWithOpts(o, keys...)
}

// wakesFor is a handler that adds, for every event of an object, the keys fn
// names.
func wakesFor(fn func(o client.Object) []Key) handler.TypedEventHandler[client.Object, Key] {
	add := func(o client.Object, q workqueue.TypedRateLimitingInterface[Key]) {
		for _, k := range fn(o) {
			q.Add(k)
		}
	}
	return handler.TypedFuncs[client.Object, Key]{
		CreateFunc: func(_ context.Context, e event.TypedCreateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			add(e.Object, q)
		},
		UpdateFunc: func(_ context.Context, e event.TypedUpdateEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			add(e.ObjectNew, q)
		},
		DeleteFunc: func(_ context.Context, e event.TypedDeleteEvent[client.Object], q workqueue.TypedRateLimitingInterface[Key]) {
			add(e.Object, q)
		},
	}
}

func floorHarness(t *testing.T) (*wakeTable, *watches, *recordedProgress, loggedQueue) {
	t.Helper()
	q := priorityqueue.New[Key]("floors-test")
	t.Cleanup(q.ShutDown)
	p := &recordedProgress{}
	w := newWakeTable()
	w.progress = p
	return w, newWatches(w), p, loggedQueue{PriorityQueue: q, p: p}
}

// pass runs k's pass as the loop does around it: begin, take, end.
func pass(w *wakeTable, p *recordedProgress, k Key, res reconcileResult, err error, gone bool) {
	began := p.Begin(k)
	w.take(k)
	w.done()
	w.ended(context.Background(), k, began, &passInfo{uid: "uid-" + k.Name, gone: gone}, res, err, time.Date(2026, 11, 28, 16, 0, 0, 0, time.UTC))
}

// A library kind's floor is one less than the lowest of its versions a key
// still holds, else the highest its watch has delivered: it passes an event
// only once that event's wakes are passed, or owed. A pass's own record is
// told before the floor it frees; a failed pass leaves its key owed and
// does not hold the floor; the cache's initial list moves nothing.
func TestAKindsFloorFollowsWhatIsNotYetPassed(t *testing.T) {
	w, ws, p, q := floorHarness(t)
	item := func(name string) Key { return Key{Kind: "Movie", Namespace: "media", Name: name} }
	// A file's event wakes its movie, but for files named "quiet-*".
	ws.add("S1/items", &catalogv1alpha1.MediaFile{}, wakesFor(func(o client.Object) []Key {
		if len(o.GetName()) > 5 && o.GetName()[:5] == "quiet" {
			return nil
		}
		return []Key{item(o.GetName())}
	}))
	mux := ws.by[ws.order[0]]
	require.True(t, mux.row)
	file := func(name, rv string) client.Object {
		return &catalogv1alpha1.MediaFile{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name, ResourceVersion: rv}}
	}
	ctx := context.Background()
	update := func(name, rv string) {
		mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: file(name, "0"), ObjectNew: file(name, rv)}, q)
	}
	src := kindSource("MediaFile")

	// The initial list: its keys are added and named, and no cursor moves.
	mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: file("heat", "3"), IsInInitialList: true}, q)
	assert.Equal(t, []string{"add heat"}, p.take(), "the initial list wrote a cursor, or the keys it woke")
	pass(w, p, item("heat"), reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed heat uid=uid-heat due=none"}, p.take(), "the initial list moved a floor")
	// The start settles, having passed every key: the kind's cursor is free
	// to follow its watch (floorSource.open).
	w.settledFloors()
	assert.Equal(t, []string{"floor " + src + " 0"}, p.take(), "a settled start left a kind nothing has been written to without a cursor")
	w.settledFloors()
	assert.Empty(t, p.take(), "the cursor at 0 was written twice")

	// Version 5 wakes heat: the floor stops below it.
	update("heat", "5")
	assert.Equal(t, []string{"add heat", "named MediaFile/heat [heat]", "floor " + src + " 4"}, p.take())
	// Version 6 wakes nothing, 7 wakes ronin: the floor waits on heat.
	update("quiet-one", "6")
	update("ronin", "7")
	assert.Equal(t, []string{"add ronin", "named MediaFile/ronin [ronin]"}, p.take(), "an event that woke nothing erased the keys its object's events wake")
	// Heat is asked for again at 8 before its pass: it holds 5 still.
	update("heat", "8")
	p.take()

	// Ronin's pass ends first: heat still holds the floor at 4.
	pass(w, p, item("ronin"), reconcileResult{after: time.Hour, timed: true}, nil, false)
	assert.Equal(t, []string{"passed ronin uid=uid-ronin due=17:00:00"}, p.take(), "a floor passed an event whose key was not passed")
	// Heat's pass ends: its record, then the floor, at the highest version seen.
	pass(w, p, item("heat"), reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed heat uid=uid-heat due=none", "floor " + src + " 8"}, p.take())

	// A pass that fails is written down as owed and frees the floor: a key
	// that keeps failing does not hold a source back.
	update("heat", "9")
	p.take()
	pass(w, p, item("heat"), reconcileResult{}, errors.New("the store is away"), false)
	assert.Equal(t, []string{"owe error heat", "floor " + src + " 9"}, p.take())
	// So is one that asks to run again at once; the pass after it settles.
	update("heat", "10")
	p.take()
	pass(w, p, item("heat"), reconcileResult{after: time.Second}, nil, false)
	assert.Equal(t, []string{"owe retry heat", "floor " + src + " 10"}, p.take())
	pass(w, p, item("heat"), reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed heat uid=uid-heat due=none settles"}, p.take())

	// A key whose object is gone is forgotten; a deleted file is too, after
	// the keys its delete wakes are added.
	update("heat", "11")
	p.take()
	pass(w, p, item("heat"), reconcileResult{}, nil, true)
	assert.Equal(t, []string{"forget Movie/heat", "floor " + src + " 11"}, p.take())
	mux.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: file("ronin", "12")}, q)
	assert.Equal(t, []string{"add ronin", "forget MediaFile/ronin"}, p.take(), "the delete's wake is held: the floor stays below it")
	pass(w, p, item("ronin"), reconcileResult{}, nil, true)
	assert.Equal(t, []string{"forget Movie/ronin", "floor " + src + " 12"}, p.take())
	assert.Empty(t, w.seqs)
	assert.Empty(t, w.flying)
}

// A key asked for by more ordered sources than its entry holds in place
// keeps the rest beside it, exactly: each source's floor waits on it and is
// freed by its pass.
func TestAKeyHoldsEverySourceThatAskedForIt(t *testing.T) {
	w, _, p, _ := floorHarness(t)
	k := Key{Kind: "Series", Namespace: "media", Name: "show"}
	var srcs []uint8
	for i := range seqSlots + 2 {
		srcs = append(srcs, w.source(fmt.Sprintf("kind/K%d", i)))
	}
	w.settledFloors() // a settled start: the kinds' cursors follow their watches
	p.take()
	for i, src := range srcs {
		w.noteAt(k, "S", wakeAt{hasSeq: true, src: src, seq: int64(10 + i)}, false)
		w.noteAt(k, "S", wakeAt{hasSeq: true, src: src, seq: int64(20 + i)}, false) // a later one: the lowest stands
		w.seen(src, int64(20+i))
	}
	var want []string
	for i := range srcs {
		want = append(want, fmt.Sprintf("floor kind/K%d %d", i, 9+i))
	}
	assert.Equal(t, want, p.take(), "a floor passed a sequence a key still holds")
	require.Len(t, w.moreSeqs[k], 2)
	pass(w, p, k, reconcileResult{}, nil, false)
	got := p.take()
	require.Len(t, got, 1+len(srcs))
	assert.Equal(t, "passed show uid=uid-show due=none", got[0])
	for i := range srcs {
		assert.Contains(t, got[1:], fmt.Sprintf("floor kind/K%d %d", i, 20+i))
	}
	assert.Empty(t, w.moreSeqs)
}

// A resource has no sequence to rely on: what one of its events wakes is
// written down as owed before the add, and its resourceVersion as handled
// after every source has dealt with the event. The cache's initial list
// writes neither -- the start compares what is stored with the cache -- and
// a delete forgets the object. A book's wake nothing replays is owed too;
// one its consumer redelivers is not.
func TestAResourcesWakesAreOwedBeforeTheyAreAdded(t *testing.T) {
	w, ws, p, q := floorHarness(t)
	episode := func(name string) Key { return Key{Kind: "Episode", Namespace: "media", Name: name} }
	ws.add("own/RootFolder", &catalogv1alpha1.RootFolder{}, wakesFor(func(o client.Object) []Key {
		return []Key{episode(o.GetName() + "-s01e01"), episode(o.GetName() + "-s01e02")}
	}))
	ws.add("S24/RootFolder", &catalogv1alpha1.RootFolder{}, wakesFor(func(client.Object) []Key { return nil }))
	mux := ws.by[ws.order[0]]
	require.False(t, mux.row)
	show := func(rv string) client.Object {
		return &catalogv1alpha1.RootFolder{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "show", ResourceVersion: rv}}
	}
	ctx := context.Background()

	mux.Create(ctx, event.TypedCreateEvent[client.Object]{Object: show("40"), IsInInitialList: true}, q)
	assert.Equal(t, []string{"add show-s01e01", "add show-s01e02"}, p.take(), "the initial list wrote a cursor or an owe")

	mux.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: show("40"), ObjectNew: show("41")}, q)
	assert.Equal(t, []string{
		"owe own/RootFolder show-s01e01", "add show-s01e01",
		"owe own/RootFolder show-s01e02", "add show-s01e02",
		// What the event woke, which a start has of the series if it is
		// deleted while no manager runs, and then the version handled.
		"named RootFolder/show [show-s01e01 show-s01e02]",
		"handled RootFolder/show 41",
	}, p.take())
	// The pass the add causes settles the owe.
	pass(w, p, episode("show-s01e01"), reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed show-s01e01 uid=uid-show-s01e01 due=none settles"}, p.take())

	mux.Delete(ctx, event.TypedDeleteEvent[client.Object]{Object: show("42")}, q)
	got := p.take()
	assert.Equal(t, "forget RootFolder/show", got[len(got)-1])
	assert.Contains(t, got, "owe own/RootFolder show-s01e01")

	// The books.
	for name, owed := range map[string]bool{"backlog": true, "dubs": true, "slots/wake": false, "S30": false, "delivery": false, "ledger": false} {
		k := episode("from-" + name)
		src := w.tagSource(name, sourceFunc(func(_ context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
			q.Add(k)
			return nil
		}))
		require.NoError(t, src.Start(ctx, q))
		want := []string{"add " + k.Name}
		if owed {
			want = []string{"owe " + name + " " + k.Name, "add " + k.Name}
		}
		assert.Equal(t, want, p.take(), name)
	}
}

// bucketWaker is a raw source that reads a record bucket, as a records
// waker is: it names its bucket, and hands the queue it was started with
// each entry it is fed.
type bucketWaker struct {
	bucket string
	q      workqueue.TypedRateLimitingInterface[Key]
}

func (b *bucketWaker) Bucket() string { return b.bucket }
func (b *bucketWaker) Start(_ context.Context, q workqueue.TypedRateLimitingInterface[Key]) error {
	b.q = q
	return nil
}

// behind is one entry written while no manager ran reaching the waker as
// it catches up from the floor the loop gave it.
func (b *bucketWaker) behind(created string, revision uint64, keys ...Key) {
	rq := b.q.(interface {
		Behind(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[Key]
		Dealt(bucket, created string, revision uint64)
	})
	q := rq.Behind(b.bucket, created, revision)
	for _, k := range keys {
		q.Add(k)
	}
	rq.Dealt(b.bucket, created, revision)
}

// resume asks the loop where the waker's first watch opens.
func (b *bucketWaker) resume(created string, first, last uint64) uint64 {
	return b.q.(interface {
		Resume(bucket, created string, first, last uint64) uint64
	}).Resume(b.bucket, created, first, last)
}

// entry is one bucket entry reaching the waker: it adds keys, or none.
func (b *bucketWaker) entry(created string, revision uint64, keys ...Key) {
	sq := b.q.(interface {
		At(bucket, created string, revision uint64) workqueue.TypedRateLimitingInterface[Key]
		Dealt(bucket, created string, revision uint64)
	})
	q := sq.At(b.bucket, created, revision)
	for _, k := range keys {
		q.Add(k)
	}
	sq.Dealt(b.bucket, created, revision)
}

// A record bucket's floor waits on every waker that reads it, each on a
// consumer of its own, and on every key an entry woke: it passes a
// revision only once all of them have dealt with it and its keys are
// passed. A bucket made again is another source: its floor starts over
// under the new incarnation.
func TestABucketsFloorWaitsOnEveryWakerThatReadsIt(t *testing.T) {
	w, _, p, q := floorHarness(t)
	transfers, seed := &bucketWaker{bucket: "clustarr-transfers"}, &bucketWaker{bucket: "clustarr-transfers"}
	ctx := context.Background()
	require.NoError(t, w.tagSource("S27/clustarr-transfers", transfers).Start(ctx, q))
	require.NoError(t, w.tagSource("seed/clustarr-transfers", seed).Start(ctx, q))
	show := Key{Kind: "Series", Namespace: "media", Name: "show"}
	src := "bucket/clustarr-transfers@a"

	// The first waker deals with 7 and 8, waking nothing: the floor waits
	// for the second, which has seen nothing yet.
	transfers.entry("a", 7)
	transfers.entry("a", 8)
	assert.Empty(t, p.take(), "a bucket's floor passed entries one of its wakers had not seen")
	// The second deals with 7, waking a key: the floor is below it.
	seed.entry("a", 7, show)
	assert.Equal(t, []string{"add show", "floor " + src + " 6"}, p.take())
	seed.entry("a", 8)
	assert.Empty(t, p.take())
	// The key's pass ends: the floor is what both wakers have dealt with.
	pass(w, p, show, reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed show uid=uid-show due=none", "floor " + src + " 8"}, p.take())
	// One waker ahead of the other: the floor follows the slower.
	transfers.entry("a", 9)
	transfers.entry("a", 10)
	seed.entry("a", 9)
	assert.Equal(t, []string{"floor " + src + " 9"}, p.take())

	// The faster waker wakes a key at a revision the slower has not reached:
	// what lies between may wake keys of its own, so the floor stays where
	// the slower one is, and follows it, below the held revision.
	transfers.entry("a", 11, show)
	assert.Equal(t, []string{"add show"}, p.take(), "a bucket's floor passed revisions its slower waker had not dealt with")
	seed.entry("a", 10)
	seed.entry("a", 11)
	assert.Equal(t, []string{"floor " + src + " 10"}, p.take())
	pass(w, p, show, reconcileResult{}, nil, false)
	assert.Equal(t, []string{"passed show uid=uid-show due=none", "floor " + src + " 11"}, p.take())

	// The bucket is made again: revisions start over under another incarnation.
	transfers.entry("b", 1)
	seed.entry("b", 1)
	assert.Equal(t, []string{"floor bucket/clustarr-transfers@b 1"}, p.take())
}
