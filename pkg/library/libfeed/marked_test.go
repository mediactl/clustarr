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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
	"github.com/mediactl/clustarr/pkg/library/libindex"
)

// requests records each request added.
type requests struct {
	workqueue.TypedRateLimitingInterface[reconcile.Request]
	mu    sync.Mutex
	names []string
}

func (q *requests) Add(r reconcile.Request) {
	q.mu.Lock()
	q.names = append(q.names, r.Name)
	q.mu.Unlock()
}

func (q *requests) got() []string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]string{}, q.names...)
}

// TestAMarkedSourceHandsWhatWasMarkedWhileStopped (the ADR-0025 batch,
// E3): at its start a marked source hands every object its index holds
// marked -- a request made while no manager ran -- and then each object
// whose mark appears or changes; a write that leaves the mark as it was,
// and a mark taken away, ask nothing.
func TestAMarkedSourceHandsWhatWasMarkedWhileStopped(t *testing.T) {
	r := newFeedRig(t)
	const ann = "clustarr.io/replay"
	mark := func(name, value string) {
		t.Helper()
		u := issueAt(name, false, "")
		if value != "" {
			u.SetAnnotations(map[string]string{ann: value})
		}
		_, err := r.st.Apply(t.Context(), u, "test", false, true)
		require.NoError(t, err)
	}
	mark("before", "1") // marked while no manager ran
	mark("plain", "")

	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	reg := &libindex.Registry{}
	reg.Register(catalogv1.GroupVersion.WithKind("Issue"), "replay", 1, func(o client.Object) []string {
		if _, ok := o.GetAnnotations()[ann]; ok {
			return []string{"true"}
		}
		return nil
	})
	ix := &libindex.Indexer{Store: r.st, Scheme: scheme, Registry: reg, Poll: 20 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = ix.Start(ctx) }()

	q := &requests{}
	src := libfeed.Marked(libfeed.MarkedOptions{
		Store: r.st, Schema: r.sch, Consumer: "test", New: func() client.Object { return &catalogv1.Issue{} },
		Marker: func(o client.Object) (string, bool) { v, ok := o.GetAnnotations()[ann]; return v, ok },
		Index:  "replay", Value: "true",
	})
	require.NoError(t, src.Start(ctx, q))
	require.Eventually(t, func() bool { return len(q.got()) == 1 }, 10*time.Second, 20*time.Millisecond, "the start hands the marked set")
	assert.Equal(t, []string{"before"}, q.got())

	mark("after", "1")
	require.Eventually(t, func() bool { return len(q.got()) == 2 }, 5*time.Second, 20*time.Millisecond, "a new mark is handed")
	mark("after", "1")  // the same mark again: nothing
	mark("before", "")  // the mark taken away: nothing
	mark("before", "2") // marked again: handed
	require.Eventually(t, func() bool { return len(q.got()) == 3 }, 5*time.Second, 20*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	assert.Equal(t, []string{"before", "after", "before"}, q.got())
}

// TestAMarkedStartReadWaitsForTheLeadersIndex (the architect's L2 on the
// ADR-0025 batch): on the leader a marked source's start read waits for its
// indexer to have caught the kind up (Store.IndexReady), even while the
// index is usable from an earlier leader's rows -- a rebuild could be about
// to empty them.
func TestAMarkedStartReadWaitsForTheLeadersIndex(t *testing.T) {
	r := newFeedRig(t)
	const ann = "clustarr.io/replay"
	u := issueAt("before", false, "")
	u.SetAnnotations(map[string]string{ann: "1"})
	_, err := r.st.Apply(t.Context(), u, "test", false, true)
	require.NoError(t, err)

	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	reg := &libindex.Registry{}
	issue := catalogv1.GroupVersion.WithKind("Issue")
	reg.Register(issue, "replay", 1, func(o client.Object) []string {
		if _, ok := o.GetAnnotations()[ann]; ok {
			return []string{"true"}
		}
		return nil
	})
	ix := &libindex.Indexer{Store: r.st, Scheme: scheme, Registry: reg, Poll: 20 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = ix.Start(ctx) }()
	select {
	case <-ix.Ready(issue):
	case <-time.After(10 * time.Second):
		t.Fatal("setup: the index was never built")
	}
	leaderReady := make(chan struct{})
	r.st.SetIndexReady(func(gvk schema.GroupVersionKind) <-chan struct{} { return leaderReady })

	q := &requests{}
	src := libfeed.Marked(libfeed.MarkedOptions{
		Store: r.st, Schema: r.sch, Consumer: "test", New: func() client.Object { return &catalogv1.Issue{} },
		Marker: func(o client.Object) (string, bool) { v, ok := o.GetAnnotations()[ann]; return v, ok },
		Index:  "replay", Value: "true",
	})
	require.NoError(t, src.Start(ctx, q))
	require.Never(t, func() bool { return len(q.got()) > 0 }, 300*time.Millisecond, 20*time.Millisecond,
		"the start read the marked set before the leader's indexer caught the kind up")
	close(leaderReady)
	require.Eventually(t, func() bool { return len(q.got()) == 1 }, 5*time.Second, 20*time.Millisecond, "the start never read the marked set")
}
