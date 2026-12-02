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

package libindex_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/test/librarytest"
)

var issueGVK = catalogv1.GroupVersion.WithKind("Issue")

// rig is a store, a client that writes it as the manager's does, and a way
// to run an indexer over it.
type rig struct {
	t      *testing.T
	store  *library.Store
	sch    *library.Schema
	scheme *runtime.Scheme
	c      client.Client
}

func newRig(t *testing.T) *rig {
	t.Helper()
	st := librarytest.Start(t).Store(t, nil)
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	sch := st.Schemas().For(issueGVK)
	require.NotNil(t, sch)
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	return &rig{t: t, store: st, sch: sch, scheme: scheme, c: readwrite.NewClient(inner, st, false, "clustarr")}
}

// run starts an indexer of reg and waits until the kind is Ready; the
// answer stops it and waits for it to end.
func (r *rig) run(reg *libindex.Registry) (stop func()) {
	r.t.Helper()
	ix := &libindex.Indexer{Store: r.store, Scheme: r.scheme, Registry: reg, Poll: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan error, 1)
	go func() { done <- ix.Start(ctx) }()
	select {
	case <-ix.Ready(issueGVK):
	case <-time.After(30 * time.Second):
		cancel()
		r.t.Fatal("the indexer was never Ready")
	}
	return func() {
		cancel()
		require.NoError(r.t, <-done)
	}
}

func (r *rig) create(name string) {
	r.t.Helper()
	require.NoError(r.t, r.c.Create(r.t.Context(), &catalogv1.Issue{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       catalogv1.IssueSpec{ComicRef: "saga", Number: "1", CalculatedNumberCentis: 100, Monitored: ptr.To(true)},
	}))
}

// setMonitored edits the Issue's one mutable spec field.
func (r *rig) setMonitored(name string, monitored bool) {
	r.t.Helper()
	var is catalogv1.Issue
	require.NoError(r.t, r.c.Get(r.t.Context(), types.NamespacedName{Namespace: "default", Name: name}, &is))
	is.Spec.Monitored = ptr.To(monitored)
	require.NoError(r.t, r.c.Update(r.t.Context(), &is))
}

func (r *rig) delete(name string) {
	r.t.Helper()
	require.NoError(r.t, r.c.Delete(r.t.Context(), &catalogv1.Issue{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}))
}

func (r *rig) keys(value string) []string {
	r.t.Helper()
	ks, err := r.store.IndexKeys(r.t.Context(), r.sch, "", "shelf", value)
	require.NoError(r.t, err)
	out := []string{}
	for _, k := range ks {
		out = append(out, k.Name)
	}
	return out
}

// eventually waits for the shelf index under value to hold exactly names.
func (r *rig) eventually(value string, names ...string) {
	r.t.Helper()
	if names == nil {
		names = []string{}
	}
	require.Eventually(r.t, func() bool { return assert.ObjectsAreEqual(names, r.keys(value)) }, 10*time.Second, 20*time.Millisecond,
		"shelf=%s holds %v, not %v", value, r.keys(value), names)
}

// byShelf indexes an Issue under its comic and whether it is monitored.
func byShelf(transform func(string) string) libindex.Func {
	return func(o client.Object) []string {
		is := o.(*catalogv1.Issue)
		return []string{transform(fmt.Sprintf("%s:%t", is.Spec.ComicRef, ptr.Deref(is.Spec.Monitored, false)))}
	}
}

func registry(version int, transform func(string) string) *libindex.Registry {
	reg := &libindex.Registry{}
	reg.Register(issueGVK, "shelf", version, byShelf(transform))
	return reg
}

func same(s string) string { return s }

// TestTheIndexFollowsTheFeed: a create, an update and a delete written as
// the manager writes them each reach the index rows within the feed's
// delay.
func TestTheIndexFollowsTheFeed(t *testing.T) {
	r := newRig(t)
	stop := r.run(registry(1, same))
	defer stop()

	r.create("x")
	r.eventually("saga:true", "x")

	r.setMonitored("x", false)
	r.eventually("saga:false", "x")
	r.eventually("saga:true")

	r.delete("x")
	r.eventually("saga:false")
}

// TestARaisedVersionRebuildsTheIndex: an extractor whose version is raised
// computes every row again at the indexer's next start -- the old
// extractor's rows are gone and the new one's are there -- though no
// object was written meanwhile.
func TestARaisedVersionRebuildsTheIndex(t *testing.T) {
	r := newRig(t)
	stop := r.run(registry(1, same))
	r.create("x")
	r.eventually("saga:true", "x")
	stop()

	raised := registry(2, strings.ToUpper)
	stop = r.run(raised)
	defer stop()
	assert.Empty(t, r.keys("saga:true"), "the old extractor's rows are gone")
	assert.Equal(t, []string{"x"}, r.keys("SAGA:TRUE"), "the new extractor's rows are there at Ready")
	_, versions, err := r.store.IndexState(t.Context(), r.sch)
	require.NoError(t, err)
	assert.Equal(t, map[string]library.IndexVersion{"shelf": {Version: 2}}, versions, "recorded at its new version, built")
}

// TestTheIndexCatchesUpPastTheTrim: what was written and deleted while no
// indexer ran, with the feed trimmed past where the rows were indexed
// through, is caught up at the next start by version (the writes) and by
// the anti-join (the delete), before Ready.
func TestTheIndexCatchesUpPastTheTrim(t *testing.T) {
	r := newRig(t)
	reg := registry(1, same)
	stop := r.run(reg)
	r.create("a")
	r.create("b")
	r.eventually("saga:true", "a", "b")
	stop()
	indexed, _, err := r.store.IndexState(t.Context(), r.sch)
	require.NoError(t, err)

	r.create("c")
	r.setMonitored("a", false)
	r.delete("b")
	require.NoError(t, r.store.Trim(t.Context(), 0))
	_, _, err = r.store.Changes(t.Context(), r.sch, indexed)
	require.True(t, apierrors.IsResourceExpired(err), "the feed is trimmed past where the rows were indexed through: %v", err)

	starts := counterValue(t, metrics.LibraryFeedCatchups.WithLabelValues("Issue", "index", "start"))
	stop = r.run(reg)
	defer stop()
	assert.Equal(t, starts+1, counterValue(t, metrics.LibraryFeedCatchups.WithLabelValues("Issue", "index", "start")), "the start's catch-up is counted (A1-2)")
	assert.Equal(t, []string{"c"}, r.keys("saga:true"), "the writes are caught up by version and the delete by the anti-join, at Ready")
	assert.Equal(t, []string{"a"}, r.keys("saga:false"))
}

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}
