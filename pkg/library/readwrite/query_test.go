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

package readwrite_test

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/queried"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

var issueKind = catalogv1.GroupVersion.WithKind("Issue")

// queryRig is a store with the manager's queried client over it, a client
// that writes without telling it (another writer), the leader's indexer of
// an index "shelf" and the byte cache's follower.
type queryRig struct {
	t       *testing.T
	store   *library.Store
	sch     *library.Schema
	c       *readwrite.Client // the manager's, queried
	other   *readwrite.Client // a writer the queried client is not told of
	cache   *bytecache.Cache
	indexer *libindex.Indexer
	query   *library.Query
}

func shelf(o client.Object) []string {
	is := o.(*catalogv1.Issue)
	return []string{fmt.Sprintf("%s:%t", is.Spec.ComicRef, ptr.Deref(is.Spec.Monitored, false))}
}

func newQueryRig(t *testing.T) *queryRig {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	reg := &libindex.Registry{}
	reg.Register(issueKind, "shelf", 1, shelf)
	r := &queryRig{
		t: t, store: st, sch: st.Schemas().For(issueKind), cache: bytecache.New(1 << 20),
		indexer: &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 20 * time.Millisecond},
	}
	q := &library.Query{
		Bytes: r.cache,
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: func(gvk schema.GroupVersionKind) <-chan struct{} { return r.indexer.Ready(gvk) },
	}
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	r.c = readwrite.NewClient(inner, st, true, "clustarr")
	r.c.WithQuery(q)
	r.query = q
	r.other = readwrite.NewClient(inner, st, false, "clustarr")
	return r
}

// runIndexer runs the indexer until the answer is called.
func (r *queryRig) runIndexer() (stop func()) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan error, 1)
	go func() { done <- r.indexer.Start(ctx) }()
	return func() {
		cancel()
		require.NoError(r.t, <-done)
	}
}

// runInvalidator follows the feeds for the byte cache until the test ends,
// once the Issue kind is armed.
func (r *queryRig) runInvalidator() {
	r.runThe(&libfeed.Invalidator{Store: r.store, Cache: r.cache, Poll: 20 * time.Millisecond})
}

func (r *queryRig) runThe(inv *libfeed.Invalidator) {
	r.t.Helper()
	go func() { _ = inv.Start(r.t.Context()) }()
	// Armed: a fill is taken.
	require.Eventually(r.t, func() bool {
		r.cache.End(r.cache.Begin("Issue", "default", "probe"), []byte("{}"), 1)
		_, _, ok := r.cache.Get("Issue", "default", "probe")
		return ok
	}, 5*time.Second, 10*time.Millisecond)
	r.cache.Invalidate("Issue", "default", "probe", bytecache.Deleted)
}

func (r *queryRig) create(c client.Client, name string, monitored bool) {
	r.t.Helper()
	require.NoError(r.t, c.Create(r.t.Context(), &catalogv1.Issue{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       catalogv1.IssueSpec{ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100, Monitored: ptr.To(monitored)},
	}))
}

func (r *queryRig) setMonitored(c client.Client, name string, monitored bool) {
	r.t.Helper()
	var is catalogv1.Issue
	require.NoError(r.t, r.other.Get(r.t.Context(), types.NamespacedName{Namespace: "default", Name: name}, &is))
	is.Spec.Monitored = ptr.To(monitored)
	require.NoError(r.t, c.Update(r.t.Context(), &is))
}

func names(items []client.Object) []string {
	out := []string{}
	for _, o := range items {
		out = append(out, o.GetName())
	}
	sort.Strings(out)
	return out
}

func counter(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

// TestAnIndexedListNeverReturnsARowThatNoLongerMatches (the ADR-0025
// batch, E4; Review Focus 4): a MatchingFields on a registered index reads
// the rows the kind's index table names, and the table follows the rows by
// the feed -- so a row changed since its index rows were written is checked
// again with the index's extractor and left out when it no longer matches,
// typed, unstructured or metadata alike. The list waits for the leader's
// indexer to have caught the kind up.
func TestAnIndexedListNeverReturnsARowThatNoLongerMatches(t *testing.T) {
	r := newQueryRig(t)
	r.create(r.other, "a", true)
	r.create(r.other, "b", true)
	r.create(r.other, "c", false)
	stop := r.runIndexer()
	listed := make(chan []string, 1)
	go func() {
		var l catalogv1.IssueList
		if err := r.c.List(t.Context(), &l, client.MatchingFields{"shelf": "saga:true"}); err != nil {
			listed <- []string{err.Error()}
			return
		}
		var items []client.Object
		for i := range l.Items {
			items = append(items, &l.Items[i])
		}
		listed <- names(items)
	}()
	select {
	case got := <-listed:
		assert.Equal(t, []string{"a", "b"}, got)
	case <-time.After(30 * time.Second):
		t.Fatal("the list never answered")
	}
	// The indexer stops: the index table keeps a under saga:true.
	stop()
	r.setMonitored(r.other, "a", false)
	keys, err := r.store.IndexKeys(t.Context(), r.sch, "", "shelf", "saga:true")
	require.NoError(t, err)
	require.Len(t, keys, 2, "the index table still names a")

	var typed catalogv1.IssueList
	require.NoError(t, r.c.List(t.Context(), &typed, client.MatchingFields{"shelf": "saga:true"}))
	require.Len(t, typed.Items, 1)
	assert.Equal(t, "b", typed.Items[0].Name, "a, no longer monitored, is left out")

	u := &unstructured.UnstructuredList{}
	u.SetGroupVersionKind(catalogv1.GroupVersion.WithKind("IssueList"))
	require.NoError(t, r.c.List(t.Context(), u, client.MatchingFields{"shelf": "saga:true"}))
	require.Len(t, u.Items, 1)
	assert.Equal(t, "b", u.Items[0].GetName())

	m := &metav1.PartialObjectMetadataList{}
	m.SetGroupVersionKind(catalogv1.GroupVersion.WithKind("IssueList"))
	require.NoError(t, r.c.List(t.Context(), m, client.MatchingFields{"shelf": "saga:true"}, client.InNamespace("default")))
	require.Len(t, m.Items, 1)
	assert.Equal(t, "b", m.Items[0].GetName())
}

// TestAMatchingFieldsOnAnUnknownNameIsRefused (E4): a field that is neither
// a registered index nor one the kind selects by is refused before any row
// is read -- never a read of the whole kind to filter.
func TestAMatchingFieldsOnAnUnknownNameIsRefused(t *testing.T) {
	r := newQueryRig(t)
	r.create(r.other, "a", true)
	rows := metrics.LibraryListRows.WithLabelValues("Issue")
	before := counter(t, rows)
	var l catalogv1.IssueList
	err := r.c.List(t.Context(), &l, client.MatchingFields{"spec.noSuchIndex": "x"})
	require.Error(t, err)
	assert.True(t, apierrors.IsBadRequest(err), "%v", err)
	assert.Equal(t, before, counter(t, rows), "no row was read")
}

// TestAGetSeesAWriteOnceTheFeedDeliversIt (E4): a Get reads through the
// byte cache -- a second Get of an unchanged object is a hit, no read of
// the store -- and a write by another writer is seen once the kind's feed
// delivers it; this process's own write is seen at once.
func TestAGetSeesAWriteOnceTheFeedDeliversIt(t *testing.T) {
	r := newQueryRig(t)
	r.runInvalidator()
	r.create(r.other, "a", true)
	key := types.NamespacedName{Namespace: "default", Name: "a"}
	hits := metrics.LibraryCacheHits.WithLabelValues("Issue")
	get := func() bool {
		var is catalogv1.Issue
		require.NoError(t, r.c.Get(t.Context(), key, &is))
		assert.Empty(t, is.ManagedFields, "a queried read answers no ownership records")
		return ptr.Deref(is.Spec.Monitored, false)
	}
	// A fill the create's own delivery overtakes puts nothing; once the
	// feed has delivered it, a Get fills the cache and the next one hits.
	require.Eventually(t, func() bool {
		assert.True(t, get())
		before := counter(t, hits)
		assert.True(t, get())
		return counter(t, hits) == before+1
	}, 5*time.Second, 10*time.Millisecond, "a second Get is answered from the cache")

	r.setMonitored(r.other, "a", false)
	require.Eventually(t, func() bool { return !get() }, 5*time.Second, 10*time.Millisecond,
		"the feed's delivery of the other writer's write invalidates the entry")

	r.setMonitored(r.c, "a", true)
	assert.True(t, get(), "this process's own write is seen at once")
}

// TestKeysOfAKindDecodeNoRow (E5): the manager's client lists a library
// kind's keys, and its objects' metadata, from the store's index tables and
// columns -- no row read by a list, no Get of a body -- as the start
// rebuild of admission and every fan-out of the loop read them.
func TestKeysOfAKindDecodeNoRow(t *testing.T) {
	r := newQueryRig(t)
	r.create(r.other, "a", true)
	r.create(r.other, "b", true)
	r.create(r.other, "c", false)
	var is catalogv1.Issue
	require.NoError(t, r.other.Get(t.Context(), types.NamespacedName{Namespace: "default", Name: "a"}, &is))
	is.Labels = map[string]string{"tier": "gold"}
	require.NoError(t, r.other.Update(t.Context(), &is))
	defer r.runIndexer()()

	rows := metrics.LibraryListRows.WithLabelValues("Issue")
	misses := metrics.LibraryCacheMisses.WithLabelValues("Issue")
	beforeRows, beforeMisses := counter(t, rows), counter(t, misses)

	keys, err := k8s.Keys(t.Context(), r.c, &catalogv1.IssueList{}, client.MatchingFields{"shelf": "saga:true"})
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "default", Name: "a"}, {Namespace: "default", Name: "b"}}, keys)

	metas, err := k8s.Metadata(t.Context(), r.c, &catalogv1.IssueList{}, client.MatchingFields{"shelf": "saga:true"}, client.InNamespace("default"))
	require.NoError(t, err)
	require.Len(t, metas, 2)
	assert.Equal(t, "a", metas[0].Name)
	assert.Equal(t, map[string]string{"tier": "gold"}, metas[0].Labels)
	assert.NotEmpty(t, metas[0].UID)
	assert.NotEmpty(t, metas[0].ResourceVersion)

	assert.Equal(t, beforeRows, counter(t, rows), "no row was read by a list")
	assert.Equal(t, beforeMisses, counter(t, misses), "no body was read by a Get")
}

// TestAStuckInvalidatorFailsClosed (the architect's H2 on the ADR-0025
// batch): a kind whose feed the byte cache's follower cannot read is
// disarmed once its last good read is older than the bound -- a Get reads
// the store, not a body the follower could no longer invalidate -- and is
// cached again once the follower reads to the head.
func TestAStuckInvalidatorFailsClosed(t *testing.T) {
	r := newQueryRig(t)
	r.runThe(&libfeed.Invalidator{Store: r.store, Cache: r.cache, Poll: 50 * time.Millisecond, Stale: 300 * time.Millisecond})
	r.create(r.other, "a", true)
	key := types.NamespacedName{Namespace: "default", Name: "a"}
	hits := metrics.LibraryCacheHits.WithLabelValues("Issue")
	misses := metrics.LibraryCacheMisses.WithLabelValues("Issue")
	get := func() {
		var is catalogv1.Issue
		require.NoError(t, r.c.Get(t.Context(), key, &is))
	}
	cached := func() bool {
		get()
		before := counter(t, hits)
		get()
		return counter(t, hits) == before+1
	}
	require.Eventually(t, cached, 5*time.Second, 10*time.Millisecond, "setup: the object is never cached")

	// The feed cannot be read: its follower's reads fail.
	_, err := r.store.DB().ExecContext(t.Context(), `ALTER TABLE library.change RENAME TO change_stuck`)
	require.NoError(t, err)
	restore := func() {
		_, _ = r.store.DB().ExecContext(context.Background(), `ALTER TABLE library.change_stuck RENAME TO change`)
	}
	defer restore()
	require.Eventually(t, func() bool {
		before := counter(t, misses)
		get()
		return counter(t, misses) == before+1
	}, 5*time.Second, 20*time.Millisecond, "a Get is still answered from a cache no follower can invalidate")
	before := counter(t, hits)
	get()
	get()
	assert.Equal(t, before, counter(t, hits), "the disarmed kind takes no fill")

	restore()
	require.Eventually(t, cached, 5*time.Second, 20*time.Millisecond, "the kind is cached again once its follower reads to the head")
}

// TestAWokenPassReadsItsChange (the architect's H1 on the ADR-0025 batch):
// with the byte cache, the indexer and a feed source in one process, a
// change the source hands on is the change a Get and a list by index then
// read -- the source's window waits on the store's feed barrier, which drops
// the changed objects from the cache and waits for the indexer to have
// indexed through it. Here the cache's own follower lags (none runs) and
// the indexer is slow to index the change, the order an informer kept by
// updating its store and indexes before its handlers. Falsify by setting no
// barrier.
func TestAWokenPassReadsItsChange(t *testing.T) {
	ctx := t.Context()
	st := librarytest.Start(t).Store(t, nil)
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	sch := st.Schemas().For(issueKind)
	reg := &libindex.Registry{}
	reg.Register(issueKind, "shelf", 1, func(o client.Object) []string {
		if ptr.Deref(o.(*catalogv1.Issue).Spec.Monitored, false) {
			time.Sleep(400 * time.Millisecond) // the indexer is slow to index the change
		}
		return shelf(o)
	})
	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 20 * time.Millisecond}
	ixCtx, stop := context.WithCancel(ctx)
	defer stop()
	go func() { _ = ix.Start(ixCtx) }()
	select {
	case <-ix.Ready(issueKind):
	case <-time.After(30 * time.Second):
		t.Fatal("setup: the index was never built")
	}
	cache := bytecache.New(1 << 20)
	cache.Arm("Issue") // its follower lags: no invalidator runs
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	c := readwrite.NewClient(inner, st, true, "clustarr")
	c.WithQuery(&library.Query{
		Bytes: cache,
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: func(gvk schema.GroupVersionKind) <-chan struct{} { return ix.Ready(gvk) },
	})
	other := readwrite.NewClient(inner, st, false, "clustarr")
	st.SetFeedBarrier(queried.Barrier(cache, func(ctx context.Context, sch *library.Schema, next int64) bool {
		return ix.WaitThrough(ctx, sch.GVK, next, queried.BarrierWait)
	}))

	require.NoError(t, other.Create(ctx, &catalogv1.Issue{
		ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "default"},
		Spec:       catalogv1.IssueSpec{ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100, Monitored: ptr.To(false)},
	}))
	key := types.NamespacedName{Namespace: "default", Name: "x"}
	var was catalogv1.Issue
	require.NoError(t, c.Get(ctx, key, &was)) // the cache holds x as it is

	type seen struct {
		monitored bool
		listed    []string
	}
	woken := make(chan seen, 4)
	src := libfeed.Source(libfeed.SourceOptions[string]{
		Store: st, Schema: sch, Consumer: "test", Poll: 20 * time.Millisecond,
		New: func() client.Object { return &catalogv1.Issue{} },
		Projections: []libfeed.Projection{{Name: "monitored", Of: func(o client.Object) string {
			return fmt.Sprint(ptr.Deref(o.(*catalogv1.Issue).Spec.Monitored, false))
		}}},
		Handle: func(ctx context.Context, e libfeed.Event, _ workqueue.TypedRateLimitingInterface[string]) {
			if e.Type == watch.Deleted || !e.Changed["monitored"] {
				return
			}
			// The pass the change woke.
			var is catalogv1.Issue
			require.NoError(t, c.Get(ctx, key, &is))
			var l catalogv1.IssueList
			require.NoError(t, c.List(ctx, &l, client.MatchingFields{"shelf": "saga:true"}))
			var names []string
			for _, i := range l.Items {
				names = append(names, i.Name)
			}
			woken <- seen{monitored: ptr.Deref(is.Spec.Monitored, false), listed: names}
		},
	})
	srcCtx, stopSrc := context.WithCancel(ctx)
	defer stopSrc()
	require.NoError(t, src.Start(srcCtx, nil))
	time.Sleep(100 * time.Millisecond) // the source is at the head

	was.Spec.Monitored = ptr.To(true)
	require.NoError(t, other.Update(ctx, &was))
	select {
	case s := <-woken:
		assert.True(t, s.monitored, "the woken pass read x as it was before the change")
		assert.Equal(t, []string{"x"}, s.listed, "the woken pass's list by index missed x")
	case <-time.After(10 * time.Second):
		t.Fatal("the change woke nothing")
	}
}

// TestAPassListsAKindOnce (the architect, 2026-12-02: 41% of the settled
// manager's allocation was a pass's stages and its kind's own pass each
// listing a series' Episodes again): within library.WithListMemo, a List of
// a library kind with the same options is answered from the pass's first
// read -- no rows are read again, and a write another process makes
// meanwhile is not seen, as a pass is one instant -- while each caller gets
// its own items, a write through the store in the pass forgets what was
// read, and once the pass is done every List reads. Falsify by not memoising,
// by handing out the stored slice, or by not forgetting on a write.
func TestAPassListsAKindOnce(t *testing.T) {
	r := newQueryRig(t)
	for _, n := range []string{"a", "b", "c"} {
		r.create(r.c, n, true)
	}
	ctx, done := library.WithListMemo(t.Context())
	list := func(ctx context.Context) []catalogv1.Issue {
		var l catalogv1.IssueList
		require.NoError(t, r.c.List(ctx, &l, client.InNamespace("default")))
		return l.Items
	}
	itemNames := func(items []catalogv1.Issue) []string {
		out := []string{}
		for _, is := range items {
			out = append(out, is.Name)
		}
		sort.Strings(out)
		return out
	}
	read := func() float64 { return counter(t, metrics.LibraryListRows.WithLabelValues("Issue")) }

	first := list(ctx)
	require.Len(t, first, 3)
	rows := read()
	r.create(r.other, "d", true) // another process's write, not this pass's
	assert.Equal(t, []string{"a", "b", "c"}, itemNames(list(ctx)), "the pass's second list is its first")
	assert.Equal(t, rows, read(), "the second list read rows")
	assert.Equal(t, []string{"a", "b", "c", "d"}, itemNames(list(t.Context())), "outside the pass a list reads")

	// What a caller does to the items it was given is its own.
	first[0].Name = "renamed"
	first[1].Spec.Number = "99"
	sort.Slice(first, func(i, j int) bool { return first[i].Name > first[j].Name })
	again := list(ctx)
	assert.Equal(t, []string{"a", "b", "c"}, itemNames(again), "a caller's change reached the next caller")
	for _, is := range again {
		assert.Equal(t, "1", is.Spec.Number, "a caller's change reached the next caller")
	}

	// A write through the store in the pass forgets what the pass read.
	require.NoError(t, r.c.Create(ctx, &catalogv1.Issue{
		ObjectMeta: metav1.ObjectMeta{Name: "e", Namespace: "default"},
		Spec:       catalogv1.IssueSpec{ComicRef: "saga", Number: "2", CalculatedNumberCentis: 200, Monitored: ptr.To(true)},
	}))
	assert.Equal(t, []string{"a", "b", "c", "d", "e"}, itemNames(list(ctx)), "the pass's own write was not read")

	// Other options are another read; a done pass reads every time.
	var one catalogv1.IssueList
	require.NoError(t, r.c.List(ctx, &one, client.InNamespace("default"), client.MatchingLabels{"none": "x"}))
	assert.Empty(t, one.Items)
	done()
	r.create(r.other, "f", true)
	assert.Contains(t, itemNames(list(ctx)), "f", "a done pass's list was answered from its memo")
}

// TestNoPassMutatesAMemoisedList (the architect, 2026-12-02): what a pass's
// lists share beneath their item structs -- maps, a slice's elements -- must
// not be written, or the pass's next caller reads the change. Under
// librarytest the memo keeps a digest of each list it keeps and compares it
// when the pass's lists are dropped, naming the kind and the caller that
// listed it; the test that let a pass write one fails. Falsify by not
// comparing.
func TestNoPassMutatesAMemoisedList(t *testing.T) {
	r := newQueryRig(t)
	r.create(r.c, "a", true)
	ctx, done := library.WithListMemo(t.Context())
	var l catalogv1.IssueList
	require.NoError(t, r.c.List(ctx, &l, client.InNamespace("default")))
	require.Len(t, l.Items, 1)
	l.Items[0].Labels = map[string]string{} // its own: the item struct is the caller's
	l.Items = append(l.Items, catalogv1.Issue{})
	done()
	assert.Empty(t, library.ListMemoViolations(), "a caller's own fields read as a change to the kept list")

	ctx, done = library.WithListMemo(t.Context())
	var again catalogv1.IssueList
	require.NoError(t, r.c.List(ctx, &again, client.InNamespace("default")))
	require.NoError(t, r.c.List(ctx, &again, client.InNamespace("default"))) // from the memo
	*again.Items[0].Spec.Monitored = false                                   // beneath the item: the kept list's own pointer
	done()
	found := library.ListMemoViolations()
	require.Len(t, found, 1, "a write beneath a kept item went unseen")
	assert.Contains(t, found[0], "Issue")
	assert.Contains(t, found[0], "TestNoPassMutatesAMemoisedList", "the violation names the caller that listed it")
}

// TestAListWaitingOnAnUnbuiltIndexSaysSoOnce (the architect, 2026-12-02):
// off the leader a list by an index waits until the manager's indexer has
// built it -- a fresh install's agents and ui wait for the manager's first
// build -- and a wait that says nothing looks like a hang. After a while it
// is logged once, naming the kind and the index; it goes on waiting.
// Falsify by not logging, or logging at every poll.
func TestAListWaitingOnAnUnbuiltIndexSaysSoOnce(t *testing.T) {
	r := newQueryRig(t) // the indexer is never run: the shelf index is never built
	r.query.WaitLogAfter = 200 * time.Millisecond
	var logged strings.Builder
	ctx, cancel := context.WithTimeout(logging.NewContext(t.Context(), slog.New(slog.NewTextHandler(&lockedWriter{w: &logged}, nil))), 3500*time.Millisecond)
	defer cancel()
	var l catalogv1.IssueList
	err := r.c.List(ctx, &l, client.MatchingFields{"shelf": "saga:true"})
	require.Error(t, err, "the list read an index never built")
	out := logged.String()
	assert.Equal(t, 1, strings.Count(out, "waits for an index"), "the wait was not said once: %s", out)
	assert.Contains(t, out, "Issue")
	assert.Contains(t, out, "shelf")
}

// lockedWriter is a writer the log's handler and the test share.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}
