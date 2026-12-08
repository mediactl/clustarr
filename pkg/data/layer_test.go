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

package data_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

var (
	issueKind = catalogv1.GroupVersion.WithKind("Issue")
	movieKind = catalogv1.GroupVersion.WithKind("Movie")
)

// rig is the data layer as the manager builds it: the manager's client
// (the library store behind its byte cache, the apiserver stood for by a
// fake) and the layer over it.
type rig struct {
	t *testing.T
	// mgr is the manager's client; other is another process writing the
	// store, which the manager's cache hears of by the feed alone.
	mgr, other client.Client
	informers  *informertest.FakeInformers
	layer      *data.Layer
}

// shelf is a registered index of Issue, as a controller registers one.
func shelf(o client.Object) []string {
	is := o.(*catalogv1.Issue)
	return []string{fmt.Sprintf("%s:%t", is.Spec.ComicRef, ptr.Deref(is.Spec.Monitored, false))}
}

// newRig builds the rig. withStore runs it over a real Postgres (the test
// is skipped without one); otherwise the layer serves custom resources
// alone.
func newRig(t *testing.T, withStore bool) *rig {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	r := &rig{t: t, informers: &informertest.FakeInformers{Scheme: scheme}}
	inner := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&catalogv1.Movie{}).Build()
	r.mgr, r.other = inner, inner
	o := data.Options{Client: inner, Informers: r.informers, Groups: []string{catalogv1.GroupVersion.Group}}
	if withStore {
		st := librarytest.Start(t).Store(t, nil)
		reg := &libindex.Registry{}
		reg.Register(issueKind, "shelf", 1, shelf)
		indexer := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 20 * time.Millisecond}
		go func() { _ = indexer.Start(t.Context()) }()
		cache := bytecache.New(1 << 20)
		mgr := readwrite.NewClient(inner, st, true, "clustarr")
		mgr.WithQuery(&library.Query{
			Bytes: cache,
			Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
				fn, ok := reg.Registered(gvk)[name]
				return fn, ok
			},
			Ready: func(gvk schema.GroupVersionKind) <-chan struct{} { return indexer.Ready(gvk) },
			// As the leader wires it (queried.Add): a list by an index
			// waits until the indexer has indexed every write before it.
			Indexed: func(ctx context.Context, gvk schema.GroupVersionKind, seq int64) bool {
				return indexer.WaitThrough(ctx, gvk, seq, 5*time.Second)
			},
		})
		r.mgr, r.other = mgr, readwrite.NewClient(inner, st, false, "clustarr")
		go func() {
			_ = (&libfeed.Invalidator{Store: st, Cache: cache, Poll: 20 * time.Millisecond}).Start(t.Context())
		}()
		// Armed: the cache takes a fill of the kind.
		require.Eventually(t, func() bool {
			cache.End(cache.Begin("Issue", "default", "probe"), []byte("{}"), 1)
			_, _, ok := cache.Get("Issue", "default", "probe")
			return ok
		}, 10*time.Second, 10*time.Millisecond)
		cache.Invalidate("Issue", "default", "probe", bytecache.Deleted)
		o.Client, o.Store = mgr, st
		o.Indexes = func(gvk schema.GroupVersionKind) []string {
			var names []string
			for name := range reg.Registered(gvk) {
				names = append(names, name)
			}
			return names
		}
	}
	layer, err := data.New(o)
	require.NoError(t, err)
	r.layer = layer
	go func() { _ = layer.Start(t.Context()) }()
	return r
}

func issue(name, comic, number string, centis int32, monitored bool, tier string) *catalogv1.Issue {
	return &catalogv1.Issue{
		TypeMeta:   metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "Issue"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: map[string]string{"tier": tier}},
		Spec:       catalogv1.IssueSpec{ComicRef: comic, Number: number, CalculatedNumberCentis: centis, Monitored: ptr.To(monitored)},
	}
}

func movie(name, profile string, tmdb int64, tier string) *catalogv1.Movie {
	return &catalogv1.Movie{
		// The apiserver names a custom resource's uid; the fake does not.
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name), Labels: map[string]string{"tier": tier}},
		Spec:       catalogv1.MovieSpec{TmdbID: tmdb, QualityProfileRef: profile, RootFolderRef: "movies"},
	}
}

func counter(t *testing.T, c interface{ Write(*dto.Metric) error }) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

func key(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: "default", Name: name}
}

// into decodes an object of the layer as a reader does.
func into(t *testing.T, o data.Object, obj client.Object) {
	t.Helper()
	require.NoError(t, json.Unmarshal(o.JSON, obj))
	obj.SetResourceVersion(o.ResourceVersion)
	obj.GetObjectKind().SetGroupVersionKind(schema.GroupVersionKind{})
}

// get reads an object through the layer into obj.
func (r *rig) get(gvk schema.GroupVersionKind, name string, obj client.Object) error {
	o, err := r.layer.Get(r.t.Context(), gvk, key(name), nil)
	if err != nil {
		return err
	}
	into(r.t, o, obj)
	return nil
}

func doc(t *testing.T, obj any) []byte {
	t.Helper()
	b, err := json.Marshal(obj)
	require.NoError(t, err)
	return b
}

// TestTheLayerReadsWhatTheManagerReads (ADR-0028): an object read through
// the layer's byte face is the object the manager's own client reads, a
// library kind and a custom resource alike; a library object's second read
// is answered from the manager's byte cache, with no read of the store; and
// a write by another process is read once the kind's feed has told the
// cache.
func TestTheLayerReadsWhatTheManagerReads(t *testing.T) {
	r := newRig(t, true)
	ctx := t.Context()
	require.NoError(t, r.other.Create(ctx, issue("saga-1", "saga", "1", 100, true, "x")))
	require.NoError(t, r.other.Create(ctx, movie("heat", "hd", 949, "x")))

	var byBytes, own catalogv1.Issue
	require.NoError(t, r.get(issueKind, "saga-1", &byBytes))
	require.NoError(t, r.mgr.Get(ctx, key("saga-1"), &own))
	assert.Equal(t, own, byBytes, "the layer's Issue is the manager's")
	assert.NotEmpty(t, byBytes.ResourceVersion)

	var movieBytes, ownMovie catalogv1.Movie
	require.NoError(t, r.get(movieKind, "heat", &movieBytes))
	require.NoError(t, r.mgr.Get(ctx, key("heat"), &ownMovie))
	assert.Equal(t, ownMovie, movieBytes, "the layer's Movie is the manager's")

	hits := counter(t, metrics.LibraryCacheHits.WithLabelValues("Issue"))
	misses := counter(t, metrics.LibraryCacheMisses.WithLabelValues("Issue"))
	require.NoError(t, r.get(issueKind, "saga-1", &byBytes))
	assert.Equal(t, hits+1, counter(t, metrics.LibraryCacheHits.WithLabelValues("Issue")), "the second read is the byte cache's")
	assert.Equal(t, misses, counter(t, metrics.LibraryCacheMisses.WithLabelValues("Issue")))

	// Another process writes; the feed tells the manager's cache.
	var fresh catalogv1.Issue
	require.NoError(t, r.other.Get(ctx, key("saga-1"), &fresh))
	fresh.Spec.Monitored = ptr.To(false)
	require.NoError(t, r.other.Update(ctx, &fresh))
	require.Eventually(t, func() bool {
		var got catalogv1.Issue
		return r.get(issueKind, "saga-1", &got) == nil && !ptr.Deref(got.Spec.Monitored, true)
	}, 10*time.Second, 20*time.Millisecond)

	assert.True(t, apierrors.IsNotFound(r.get(issueKind, "nothing", &byBytes)))
	_, err := r.layer.Get(ctx, schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, key("x"), nil)
	assert.True(t, apierrors.IsNotFound(err), "a kind outside the served groups is not served: %v", err)
}

// TestAWriteThroughTheLayerIsTheManagersWrite (ADR-0028): a create, a
// patch, an update and a delete through the layer go through the manager's
// client, so the manager reads each at once -- its cache's entry is dropped
// by the write, not later by the feed -- none of them can change status,
// and the kind's validation refuses what it refuses of any writer.
func TestAWriteThroughTheLayerIsTheManagersWrite(t *testing.T) {
	r := newRig(t, true)
	ctx := t.Context()
	opts := data.WriteOptions{FieldManager: "clustarr-api"}

	made, err := r.layer.Create(ctx, issueKind, doc(t, issue("saga-1", "saga", "1", 100, true, "x")), opts)
	require.NoError(t, err)
	var own catalogv1.Issue
	require.NoError(t, r.mgr.Get(ctx, key("saga-1"), &own), "the manager reads what the layer created")
	assert.Equal(t, own.ResourceVersion, made.ResourceVersion)
	_, err = r.layer.Create(ctx, issueKind, doc(t, issue("saga-1", "saga", "1", 100, true, "x")), opts)
	assert.True(t, apierrors.IsAlreadyExists(err))

	// The manager's read filled its cache; the patch drops the entry.
	_, err = r.layer.Patch(ctx, issueKind, key("saga-1"), data.MergePatch, []byte(`{"spec":{"monitored":false}}`), opts)
	require.NoError(t, err)
	require.NoError(t, r.mgr.Get(ctx, key("saga-1"), &own))
	assert.False(t, ptr.Deref(own.Spec.Monitored, true), "the manager reads the layer's patch at once")

	// The manager writes status; a write through the layer cannot.
	st := own.DeepCopy()
	st.Status.DownloadPhase = "Downloading"
	require.NoError(t, r.mgr.Status().Update(ctx, st))
	var read catalogv1.Issue
	require.NoError(t, r.get(issueKind, "saga-1", &read))
	require.Equal(t, "Downloading", string(read.Status.DownloadPhase))
	read.TypeMeta = metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "Issue"}
	read.Status.DownloadPhase = "Imported"
	read.Spec.Monitored = ptr.To(true)
	_, err = r.layer.Update(ctx, issueKind, doc(t, &read), opts)
	require.NoError(t, err)
	require.NoError(t, r.mgr.Get(ctx, key("saga-1"), &own))
	assert.True(t, ptr.Deref(own.Spec.Monitored, false))
	assert.Equal(t, "Downloading", string(own.Status.DownloadPhase), "an update through the layer leaves status as the manager wrote it")

	// The kind's rules hold: an immutable field, then a stale version.
	fixed := own.DeepCopy()
	fixed.TypeMeta = read.TypeMeta
	fixed.Spec.Number = "1.5"
	_, err = r.layer.Update(ctx, issueKind, doc(t, fixed), opts)
	assert.True(t, apierrors.IsInvalid(err), "spec.number is immutable: %v", err)
	stale := own.DeepCopy()
	stale.TypeMeta = read.TypeMeta
	stale.ResourceVersion = "1"
	stale.Spec.Monitored = ptr.To(false)
	_, err = r.layer.Update(ctx, issueKind, doc(t, stale), opts)
	assert.True(t, apierrors.IsConflict(err))

	// A delete under a precondition that does not hold is refused; the
	// delete itself is read by the manager at once.
	assert.True(t, apierrors.IsConflict(r.layer.Delete(ctx, issueKind, key("saga-1"), data.Preconditions{UID: "not-it"})))
	require.NoError(t, r.layer.Delete(ctx, issueKind, key("saga-1"), data.Preconditions{}))
	assert.True(t, apierrors.IsNotFound(r.mgr.Get(ctx, key("saga-1"), &own)))

	// A custom resource is written through the same calls.
	m := movie("heat", "hd", 949, "x")
	m.TypeMeta = metav1.TypeMeta{APIVersion: catalogv1.GroupVersion.String(), Kind: "Movie"}
	_, err = r.layer.Create(ctx, movieKind, doc(t, m), opts)
	require.NoError(t, err)
	_, err = r.layer.Patch(ctx, movieKind, key("heat"), data.MergePatch, []byte(`{"spec":{"qualityProfileRef":"uhd"}}`), opts)
	require.NoError(t, err)
	var got catalogv1.Movie
	require.NoError(t, r.mgr.Get(ctx, key("heat"), &got))
	assert.Equal(t, "uhd", got.Spec.QualityProfileRef)
}

// names lists what a query answers, in the order it came, with its
// continue token.
func (r *rig) names(gvk schema.GroupVersionKind, q data.Query) ([]string, string) {
	r.t.Helper()
	var out []string
	meta, err := r.layer.List(r.t.Context(), gvk, q, func(o data.Object) error {
		out = append(out, o.Name)
		return nil
	})
	require.NoError(r.t, err)
	return out, meta.Continue
}

func sorted(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func selector(t *testing.T, s string) labels.Selector {
	t.Helper()
	sel, err := labels.Parse(s)
	require.NoError(t, err)
	return sel
}

// TestAListIsMatchedSearchedOrderedPagedAndCut (ADR-0028): a list through
// the layer takes the same query whichever way the kind is kept -- a
// library kind, for which the database matches, searches, orders, pages and
// cuts, and a custom resource, for which the layer does in memory -- and
// answers the same objects in the same order.
func TestAListIsMatchedSearchedOrderedPagedAndCut(t *testing.T) {
	texts := []string{"Alpha one", "beta", "ALPHA two", "gamma", "delta"}
	nums := []int64{30, 4, 100, 25, 7}
	tiers := []string{"x", "y", "x", "y", "x"}
	for _, tc := range []struct {
		name      string
		store     bool
		kind      schema.GroupVersionKind
		make      func(i int, name string) client.Object
		text, num string
		// flag is a boolean path set on a, c and e; on the custom resource it
		// is left out of the others, as a false boolean is.
		flag string
	}{
		{
			name: "a library kind", store: true, kind: issueKind, text: "spec.number", num: "spec.calculatedNumberCentis", flag: "spec.monitored",
			make: func(i int, name string) client.Object {
				return issue(name, "saga", texts[i], int32(nums[i]), i%2 == 0, tiers[i])
			},
		},
		{
			name: "a custom resource", kind: movieKind, text: "spec.qualityProfileRef", num: "spec.tmdbID", flag: "status.hasFile",
			make: func(i int, name string) client.Object {
				m := movie(name, texts[i], nums[i], tiers[i])
				m.Status.HasFile = i%2 == 0
				return m
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, tc.store)
			ctx := t.Context()
			all := []string{"a", "b", "c", "d", "e"}
			for i, name := range all {
				require.NoError(t, r.other.Create(ctx, tc.make(i, name)))
			}
			base := data.Query{Namespace: "default"}

			got, more := r.names(tc.kind, base)
			assert.Equal(t, all, sorted(got), "every object, in no promised order")
			assert.Empty(t, more)

			q := base
			q.Labels = selector(t, "tier=x")
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"a", "c", "e"}, sorted(got), "by label")

			q = base
			q.Search, q.SearchPaths = "alpha", []string{tc.text}
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"a", "c"}, sorted(got), "a search finds the text in any letter case")
			q.Search = "al%a"
			got, _ = r.names(tc.kind, q)
			assert.Empty(t, got, "a search's text is text, not a pattern")

			// A match picks by a value; a false boolean matches the objects
			// that leave it out too.
			q = base
			q.Where = []data.Match{{Path: tc.flag, Values: []string{"true"}}}
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"a", "c", "e"}, sorted(got))
			q.Where = []data.Match{{Path: tc.flag, Values: []string{"false"}, OrAbsent: true}}
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"b", "d"}, sorted(got))
			q.Where = []data.Match{{Path: tc.flag, Values: []string{"true"}}, {Path: tc.text, Values: []string{"delta", "beta"}}}
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"e"}, got, "every match must hold")
			n, err := r.layer.Count(ctx, tc.kind, q)
			require.NoError(t, err)
			assert.Equal(t, int64(1), n, "a count takes the matches")

			q = base
			q.OrderBy = []data.Order{{Path: tc.num, Descending: true, Numeric: true}}
			got, _ = r.names(tc.kind, q)
			assert.Equal(t, []string{"c", "a", "d", "e", "b"}, got, "by a number, descending: 100, 30, 25, 7, 4")

			// Pages of two, in that order, to the end.
			var paged []string
			q.Limit = 2
			for pages := 0; ; pages++ {
				require.Less(t, pages, 5)
				page, more := r.names(tc.kind, q)
				paged = append(paged, page...)
				if more == "" {
					assert.Len(t, page, 1, "the last page holds what is left")
					break
				}
				assert.Len(t, page, 2)
				q.Continue = more
			}
			assert.Equal(t, []string{"c", "a", "d", "e", "b"}, paged, "the pages are the list, with nothing twice or missing")

			// A limit with no order pages by namespace and name.
			q = base
			q.Limit = 3
			first, more := r.names(tc.kind, q)
			assert.Equal(t, []string{"a", "b", "c"}, first)
			require.NotEmpty(t, more)
			q.Continue = more
			rest, more := r.names(tc.kind, q)
			assert.Equal(t, []string{"d", "e"}, rest)
			assert.Empty(t, more)

			// A cut keeps the paths named and what identifies the object.
			q = base
			q.Fields = fields.OneTermEqualSelector("metadata.name", "c")
			q.Mask = []string{tc.text}
			var cut map[string]any
			_, err = r.layer.List(ctx, tc.kind, q, func(o data.Object) error { return json.Unmarshal(o.JSON, &cut) })
			require.NoError(t, err)
			require.NotNil(t, cut, "a list by name answers the object")
			assert.Equal(t, tc.kind.Kind, cut["kind"])
			meta, _ := cut["metadata"].(map[string]any)
			assert.Equal(t, "c", meta["name"])
			assert.NotEmpty(t, meta["uid"])
			assert.NotContains(t, meta, "labels", "the cut drops what was not named")
			spec, _ := cut["spec"].(map[string]any)
			assert.Len(t, spec, 1)
			assert.Equal(t, "ALPHA two", spec[tc.text[len("spec."):]])

			n, err = r.layer.Count(ctx, tc.kind, base)
			require.NoError(t, err)
			assert.Equal(t, int64(5), n)

			if tc.kind == issueKind {
				// By a selectable field, and by a registered index, which
				// is ordered and cut too.
				q = base
				q.Fields = fields.OneTermEqualSelector("spec.comicRef", "saga")
				got, _ = r.names(tc.kind, q)
				assert.Len(t, got, 5)
				q.Fields = fields.OneTermEqualSelector("shelf", "saga:true")
				q.Mask = []string{"spec.number"}
				q.OrderBy = []data.Order{{Path: tc.num, Numeric: true}}
				got, _ = r.names(tc.kind, q)
				assert.Equal(t, []string{"e", "a", "c"}, got, "a registered index answers a field selector")
			}

			// A field the kind does not offer is refused, not listed whole.
			q = base
			q.Fields = fields.OneTermEqualSelector("spec.nothing", "1")
			_, err = r.layer.Count(ctx, tc.kind, q)
			assert.True(t, apierrors.IsBadRequest(err), "%v", err)
		})
	}
}

// subscribe follows sels once the layer runs.
func (r *rig) subscribe(sels ...data.Selector) *data.Subscription {
	r.t.Helper()
	var sub *data.Subscription
	require.Eventually(r.t, func() bool {
		var err error
		sub, err = r.layer.Subscribe(r.t.Context(), sels)
		return err == nil
	}, 10*time.Second, 10*time.Millisecond, "the layer starts")
	r.t.Cleanup(sub.Close)
	return sub
}

func next(t *testing.T, sub *data.Subscription) data.Event {
	t.Helper()
	select {
	case e, ok := <-sub.Events():
		require.True(t, ok, "the subscription ended: %v", sub.Err())
		return e
	case <-time.After(15 * time.Second):
		t.Fatal("no event came")
		return data.Event{}
	}
}

func none(t *testing.T, sub *data.Subscription) {
	t.Helper()
	select {
	case e := <-sub.Events():
		t.Fatalf("an event came for what the subscription did not select: %d %s", e.Type, e.Object.Name)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestASubscriptionCarriesEachChangesNewValue (ADR-0028): once a caller is
// subscribed, every change of what it selects arrives with the object as
// the change left it -- a create, a change (by another process: it comes by
// the kind's feed), and a delete with the object as it last was -- and a
// change of anything else does not.
func TestASubscriptionCarriesEachChangesNewValue(t *testing.T) {
	r := newRig(t, true)
	ctx := t.Context()
	sub := r.subscribe(data.Selector{GVK: issueKind, Namespace: "default", Labels: selector(t, "tier=x")})

	require.NoError(t, r.other.Create(ctx, issue("saga-1", "saga", "1", 100, true, "x")))
	e := next(t, sub)
	assert.Equal(t, data.Added, e.Type)
	var got, own catalogv1.Issue
	into(t, e.Object, &got)
	require.NoError(t, r.other.Get(ctx, key("saga-1"), &own))
	own.ManagedFields = nil
	assert.Equal(t, own, got, "the event carries the object as stored")

	require.NoError(t, r.other.Create(ctx, issue("other", "saga", "2", 200, true, "y")))
	none(t, sub)

	own.Spec.Monitored = ptr.To(false)
	require.NoError(t, r.other.Update(ctx, &own))
	e = next(t, sub)
	assert.Equal(t, data.Modified, e.Type)
	into(t, e.Object, &got)
	assert.False(t, ptr.Deref(got.Spec.Monitored, true), "the change's new value")
	assert.Equal(t, own.ResourceVersion, got.ResourceVersion)

	// A read the event prompts sees the change: the cache was told first.
	var read catalogv1.Issue
	require.NoError(t, r.get(issueKind, "saga-1", &read))
	assert.Equal(t, got.ResourceVersion, read.ResourceVersion)

	require.NoError(t, r.other.Delete(ctx, &own))
	e = next(t, sub)
	assert.Equal(t, data.Deleted, e.Type)
	into(t, e.Object, &got)
	assert.Equal(t, "saga-1", got.Name)
	assert.False(t, ptr.Deref(got.Spec.Monitored, true), "a delete carries the object as it last was")
}

// TestASubscriptionToACustomResourceFollowsTheManagersInformer (ADR-0028,
// phase 1): a custom resource's changes come from the manager's informer of
// the kind, each with its new value, and a resync that hands the same
// version over again is no change.
func TestASubscriptionToACustomResourceFollowsTheManagersInformer(t *testing.T) {
	r := newRig(t, false)
	sub := r.subscribe(data.Selector{GVK: movieKind, Name: "heat"})
	inf, err := r.informers.FakeInformerFor(t.Context(), &catalogv1.Movie{})
	require.NoError(t, err)

	heat := movie("heat", "hd", 949, "x")
	heat.ResourceVersion = "7"
	inf.Add(heat)
	e := next(t, sub)
	assert.Equal(t, data.Added, e.Type)
	var got catalogv1.Movie
	into(t, e.Object, &got)
	assert.Equal(t, int64(949), got.Spec.TmdbID)
	assert.Equal(t, "7", got.ResourceVersion)

	inf.Add(movie("ronin", "hd", 8195, "x"))
	inf.Update(heat, heat) // a resync
	none(t, sub)

	changed := heat.DeepCopy()
	changed.ResourceVersion, changed.Spec.QualityProfileRef = "8", "uhd"
	inf.Update(heat, changed)
	e = next(t, sub)
	assert.Equal(t, data.Modified, e.Type)
	into(t, e.Object, &got)
	assert.Equal(t, "uhd", got.Spec.QualityProfileRef)

	inf.Delete(changed)
	assert.Equal(t, data.Deleted, next(t, sub).Type)
}

// TestASubscriberThatFallsBehindIsDropped (ADR-0028; slow consumers are
// shed, ADR-0020): a subscriber that does not read is ended once its buffer
// is full -- a publish never waits for it -- and says so; the others go on.
func TestASubscriberThatFallsBehindIsDropped(t *testing.T) {
	r := newRig(t, false)
	ctx := t.Context()
	slow := r.subscribe(data.Selector{GVK: movieKind})
	reader := r.subscribe(data.Selector{GVK: movieKind})
	read := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range reader.Events() {
			read++
		}
	}()
	inf, err := r.informers.FakeInformerFor(ctx, &catalogv1.Movie{})
	require.NoError(t, err)
	const sent = data.SubscriptionBuffer + 10
	for i := range sent {
		inf.Add(movie(fmt.Sprintf("m%d", i), "hd", int64(i), "x"))
		// The reader keeps up: its buffer is never the one that fills.
		require.Eventually(t, func() bool { return len(reader.Events()) < data.SubscriptionBuffer/2 }, 5*time.Second, time.Millisecond)
	}
	held := 0
	for range slow.Events() {
		held++
	}
	assert.Equal(t, data.SubscriptionBuffer, held, "the slow subscriber kept its buffer and was then ended")
	assert.ErrorIs(t, slow.Err(), data.ErrSlow)
	reader.Close()
	<-done
	assert.Equal(t, sent, read, "the subscriber that read lost nothing")
	assert.NoError(t, reader.Err())
}

// TestKindsSaysWhereEachKindIsKept (ADR-0028): the layer names each kind it
// serves and whether it is a row of the store or a custom resource.
func TestKindsSaysWhereEachKindIsKept(t *testing.T) {
	r := newRig(t, true)
	kept := map[string]data.KindInfo{}
	for _, k := range r.layer.Kinds() {
		kept[k.GVK.Kind] = k
	}
	require.Contains(t, kept, "Issue")
	assert.Equal(t, data.BackendStore, kept["Issue"].Backend)
	assert.Equal(t, "issues", kept["Issue"].Resource)
	assert.Contains(t, kept["Issue"].SelectableFields, "spec.comicRef")
	assert.Equal(t, []string{"shelf"}, kept["Issue"].Indexes)
	require.Contains(t, kept, "Movie")
	assert.Equal(t, data.BackendStore, kept["Movie"].Backend, "the declared kinds are rows too (ADR-0030)")
	assert.Equal(t, "movies", kept["Movie"].Resource)
	require.Contains(t, kept, "RootFolder")
	assert.Equal(t, data.BackendKube, kept["RootFolder"].Backend)
	assert.NotContains(t, kept, "MovieList")
	// A kind whose name ends in List is a kind; its list is not.
	require.Contains(t, kept, "ImportList")
	assert.Equal(t, data.BackendKube, kept["ImportList"].Backend)
	assert.NotContains(t, kept, "ImportListList")
}

// A kind that belongs to no namespace (a quality profile; its definition
// says so) is named by its name alone: the namespace a caller names with
// it -- a service has one namespace for every kind -- is dropped on every
// read and write, where a namespaced kind keeps it. A test's client knows
// no scope, so without this an object made as a cluster's is not found.
func TestAKindOfNoNamespaceIsNamedByItsNameAlone(t *testing.T) {
	r := newRig(t, false)
	ctx := t.Context()
	qp := catalogv1.GroupVersion.WithKind("QualityProfile")
	at := client.ObjectKey{Namespace: "media", Name: "hd"}

	made, err := r.layer.Create(ctx, qp, []byte(`{"apiVersion":"catalog.clustarr.io/v1alpha1","kind":"QualityProfile",
		"metadata":{"name":"hd","namespace":"media"},"spec":{"cutoffFormatScore":7}}`), data.WriteOptions{})
	require.NoError(t, err)
	assert.Empty(t, made.Namespace)
	var stored catalogv1.QualityProfile
	require.NoError(t, r.mgr.Get(ctx, client.ObjectKey{Name: "hd"}, &stored), "it is the cluster's, in no namespace")

	got, err := r.layer.Get(ctx, qp, at, nil)
	require.NoError(t, err)
	assert.Equal(t, "hd", got.Name)
	n := 0
	_, err = r.layer.List(ctx, qp, data.Query{Namespace: "media"}, func(data.Object) error { n++; return nil })
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	count, err := r.layer.Count(ctx, qp, data.Query{Namespace: "media"})
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	_, err = r.layer.Patch(ctx, qp, at, data.MergePatch, []byte(`{"spec":{"cutoffFormatScore":9}}`), data.WriteOptions{})
	require.NoError(t, err)
	require.NoError(t, r.mgr.Get(ctx, client.ObjectKey{Name: "hd"}, &stored))
	assert.EqualValues(t, 9, stored.Spec.CutoffFormatScore)
	stored.Spec.CutoffFormatScore = 11
	stored.Namespace = "media"
	stored.APIVersion, stored.Kind = catalogv1.GroupVersion.String(), "QualityProfile"
	doc, err := json.Marshal(&stored)
	require.NoError(t, err)
	_, err = r.layer.Update(ctx, qp, doc, data.WriteOptions{})
	require.NoError(t, err)
	require.NoError(t, r.layer.Delete(ctx, qp, at, data.Preconditions{}))
	assert.True(t, apierrors.IsNotFound(r.mgr.Get(ctx, client.ObjectKey{Name: "hd"}, &stored)))

	// A namespaced kind is in the namespace named, and in no other.
	rf := catalogv1.GroupVersion.WithKind("RootFolder")
	_, err = r.layer.Create(ctx, rf, []byte(`{"apiVersion":"catalog.clustarr.io/v1alpha1","kind":"RootFolder",
		"metadata":{"name":"tv","namespace":"media"},"spec":{"path":"/data/tv","kind":"series"}}`), data.WriteOptions{})
	require.NoError(t, err)
	_, err = r.layer.Get(ctx, rf, client.ObjectKey{Namespace: "media", Name: "tv"}, nil)
	require.NoError(t, err)
	_, err = r.layer.Get(ctx, rf, client.ObjectKey{Namespace: "other", Name: "tv"}, nil)
	assert.True(t, apierrors.IsNotFound(err), "%v", err)
}
