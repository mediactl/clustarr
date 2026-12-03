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

package projection_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/projection"
)

// watched is a projection over a served data service whose watch is real
// (fake informers stand for the manager's): what it lists of c is counted,
// and a change is announced on the informers as the manager's would.
type watched struct {
	proj      *projection.Projection
	c         client.Client
	informers *informertest.FakeInformers
	lists     *atomic.Int64
}

func watchedFixture(t *testing.T, interval time.Duration) watched {
	t.Helper()
	heat := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default", UID: "heat-uid"},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: "Heat"}},
	}
	lists := &atomic.Int64{}
	sch := testScheme(t)
	c := interceptor.NewClient(fake.NewClientBuilder().WithScheme(sch).WithObjects(heat).Build(), interceptor.Funcs{
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			lists.Add(1)
			return c.List(ctx, list, opts...)
		},
	})
	informers := &informertest.FakeInformers{Scheme: sch}
	served := datatest.Serve(t, c, datatest.Options{Namespace: "default", Layer: func(o *data.Options) { o.Informers = informers }})
	return watched{proj: projection.New(served, "default", interval), c: c, informers: informers, lists: lists}
}

// added makes a movie and announces it.
func (w watched) added(t *testing.T, name string) {
	t.Helper()
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)},
		Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: name}},
	}
	require.NoError(t, w.c.Create(t.Context(), m))
	inf, err := w.informers.FakeInformerFor(t.Context(), &catalogv1.Movie{})
	require.NoError(t, err)
	inf.Add(m)
}

func libraryOf(ch <-chan []projection.LibraryItem, n int) func() bool {
	return func() bool {
		select {
		case items := <-ch:
			return len(items) == n
		default:
			return false
		}
	}
}

// TestAWatchedLibraryIsListedOnce: the projection's mirror lists the data
// service once its watch is in place, and from then on a tick with nothing
// changed builds nothing and a change reaches a subscriber with no list at
// all: the manager lists once and streams the changes (ADR-0028).
func TestAWatchedLibraryIsListedOnce(t *testing.T) {
	w := watchedFixture(t, 20*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = w.proj.Run(ctx) }()
	ch, unsub := w.proj.SubscribeLibrary()
	defer unsub()
	require.Eventually(t, func() bool { return w.proj.Mirror().Watched() && w.proj.Projected() }, 5*time.Second, 5*time.Millisecond)
	require.Eventually(t, libraryOf(ch, 1), 5*time.Second, 5*time.Millisecond)

	// The first round may list before the watch is in place, and the
	// watch's own list is a change: the rounds settle once both are done.
	settled(t, w.proj)
	listed, rounds := w.lists.Load(), projection.Rounds(w.proj)
	time.Sleep(150 * time.Millisecond) // seven ticks, nothing changed
	require.Equal(t, rounds, projection.Rounds(w.proj), "a tick with nothing changed built a round")

	w.added(t, "ronin")
	require.Eventually(t, libraryOf(ch, 2), 5*time.Second, 5*time.Millisecond, "a change never reached the subscriber")
	require.Equal(t, listed, w.lists.Load(), "a change was listed again rather than followed")
}

// TestNoSubscriberNoRebuild: with no stream open, ticks build nothing even
// when something changed; the first round still runs, so /readyz turns
// ready (Projected), and a page read past the interval projects the change
// on demand, so no page is staler than one interval.
func TestNoSubscriberNoRebuild(t *testing.T) {
	const interval = 20 * time.Millisecond
	w := watchedFixture(t, interval)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = w.proj.Run(ctx) }()

	require.Eventually(t, func() bool { return w.proj.Mirror().Watched() && w.proj.Projected() }, 5*time.Second, 5*time.Millisecond,
		"the first round must run with no subscriber: /readyz waits on it")
	require.Eventually(t, func() bool { return len(w.proj.Library(ctx)) == 1 }, 5*time.Second, 5*time.Millisecond)

	settled(t, w.proj)
	w.added(t, "ronin")
	require.Eventually(t, func() bool { _, ok := mirrorMovie(w.proj, "ronin"); return ok }, 5*time.Second, 5*time.Millisecond)
	rounds := projection.Rounds(w.proj)
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, rounds, projection.Rounds(w.proj), "a tick rebuilt with nobody subscribed")

	require.Len(t, w.proj.Library(ctx), 2, "a page read did not see a change older than the interval")
	rounds = projection.Rounds(w.proj)
	time.Sleep(2 * interval)
	require.Len(t, w.proj.Library(ctx), 2)
	require.Equal(t, rounds, projection.Rounds(w.proj), "an unchanged page read built a round")
}

// TestAnUnwatchedMirrorIsListedForSubscribers: where the data service
// gives no watch, the mirror lists every round, so a subscriber still sees
// every change.
func TestAnUnwatchedMirrorIsListedForSubscribers(t *testing.T) {
	heat := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default", UID: "heat-uid"}}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(heat).Build()
	proj := projectionOver(t, c, "default", 20*time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _ = proj.Run(ctx) }()
	ch, unsub := proj.SubscribeLibrary()
	defer unsub()
	require.Eventually(t, proj.Projected, 5*time.Second, 5*time.Millisecond)
	require.False(t, proj.Mirror().Watched())

	require.NoError(t, c.Create(ctx, &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "ronin", Namespace: "default", UID: "ronin-uid"}}))
	require.Eventually(t, libraryOf(ch, 2), 5*time.Second, 5*time.Millisecond)
}

// settled waits until p's rounds stop: no round for ten ticks' time.
func settled(t *testing.T, p *projection.Projection) {
	t.Helper()
	last := projection.Rounds(p)
	require.Eventually(t, func() bool {
		time.Sleep(100 * time.Millisecond)
		now := projection.Rounds(p)
		defer func() { last = now }()
		return now == last
	}, 5*time.Second, time.Millisecond)
}
