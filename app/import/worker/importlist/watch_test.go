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

package importlist

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/importlist/watch"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// A list of the Home's managed members, watched: synced at the first look,
// left alone while nothing changes, synced at the first round after a member
// adds a title, and a sync that failed is tried again rather than taken as
// done. No task and no schedule has a part in it.
func TestAWatchedPlexListIsSyncedWhenAMembersWatchlistChanges(t *testing.T) {
	films := []int{438631}
	var reads, switches int
	var broken bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/home/users", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"users":[{"id":1,"uuid":"o","title":"Owner","admin":true},{"id":2,"uuid":"s","title":"Sam","restricted":true}]}`))
	})
	mux.HandleFunc("POST /api/v2/home/users/s/switch", func(w http.ResponseWriter, _ *http.Request) {
		switches++
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uuid":"s","authToken":"sams"}`))
	})
	mux.HandleFunc("GET /library/sections/watchlist/all", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("type") == "" { // a look
			_, _ = fmt.Fprintf(w, `{"MediaContainer":{"totalSize":%d,"Metadata":[{"ratingKey":"%d"}]}}`, len(films), films[len(films)-1])
			return
		}
		reads++
		if broken {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		var out []map[string]any
		for _, id := range films {
			out = append(out, map[string]any{"title": fmt.Sprint(id), "year": 2021, "Guid": []map[string]string{{"id": fmt.Sprintf("tmdb://%d", id)}}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"Metadata": out}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	scheme := k8s.MustNewScheme()
	off := false
	plexList := func(name string, enabled *bool) *catalogv1alpha1.ImportList {
		return &catalogv1alpha1.ImportList{
			Namespace: "clustarr-system", Name: name, UID: types.UID(name + "-uid"),
			Spec: catalogv1alpha1.ImportListSpec{
				Enabled: enabled, Kinds: []string{"movie"}, SecretRef: &corev1.LocalObjectReference{Name: "plex-token"},
				Plex: &catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged},
			},
		}
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&corev1.Secret{Namespace: "clustarr-system", Name: "plex-token", Data: map[string][]byte{"token": []byte("owners")}},
		plexList("home", nil), plexList("off", &off),
	).Build()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })

	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	w := NewWorker(c, bus)
	w.PlexBaseURL, w.PlexTVBaseURL = srv.URL, srv.URL
	w.Clock = func() time.Time { return now }
	seen := map[types.UID]*watched{}
	var running sync.WaitGroup
	round := func() {
		now = now.Add(watch.DefaultInterval)
		w.watchOnce(t.Context(), seen, &running)
		running.Wait()
	}
	snapshot := func() schema.ListSnapshot {
		e, err := bus.KV(events.BucketImportList).Get(t.Context(), importliststate.SnapshotKey("home-uid", 0))
		require.NoError(t, err)
		var s schema.ListSnapshot
		require.NoError(t, json.Unmarshal(e.Value, &s))
		return s
	}

	round()
	require.Len(t, snapshot().Kinds[0].Items, 1, "the first look syncs")
	round()
	round()
	assert.Equal(t, 1, reads, "nothing changed, so nothing is read")

	films = append(films, 346648)
	round()
	got := snapshot()
	require.Len(t, got.Kinds[0].Items, 2)
	assert.Equal(t, []string{"Sam"}, got.Kinds[0].Items[1].RequestedBy)
	assert.Equal(t, now, got.SyncedAt.UTC(), "in the round that saw it")
	assert.Equal(t, 2, reads)

	films, broken = append(films, 354912), true
	round()
	assert.NotEmpty(t, snapshot().Error)
	broken = false
	round()
	assert.Empty(t, snapshot().Error)
	assert.Len(t, snapshot().Kinds[0].Items, 3, "the failed sync is tried again in the next round")
	assert.Equal(t, 1, switches, "the syncs read on the token the watch keeps")
	round()
	assert.Equal(t, 4, reads)
	assert.Len(t, seen, 1, "a disabled list is not watched")
}

// How often a list is asked after is its own spec.refreshInterval, an edit
// of it counted from the last time it was asked, and 15 s at the least.
func TestAPlexListIsAskedAfterAtItsOwnRefreshInterval(t *testing.T) {
	looks := 0
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v2/user":
			_, _ = w.Write([]byte(`{"id":1,"username":"robin"}`))
		case r.URL.Query().Get("type") == "":
			looks++
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"MediaContainer":{"totalSize":0}}`))
		default:
			_, _ = w.Write([]byte(`{"MediaContainer":{}}`))
		}
	}))
	t.Cleanup(srv.Close)
	il := &catalogv1alpha1.ImportList{
		Namespace: "clustarr-system", Name: "own", UID: "own-uid",
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, SecretRef: &corev1.LocalObjectReference{Name: "plex-token"},
			Plex: &catalogv1alpha1.PlexWatchlist{},
		},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(
		&corev1.Secret{Namespace: "clustarr-system", Name: "plex-token", Data: map[string][]byte{"token": []byte("owners")}}, il,
	).Build()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	w := NewWorker(c, bus)
	w.PlexBaseURL, w.PlexTVBaseURL = srv.URL, srv.URL
	w.Clock = func() time.Time { return now }
	seen := map[types.UID]*watched{}
	var running sync.WaitGroup
	// over is how many times the list is asked after in d, tick by tick.
	over := func(d time.Duration) int {
		before := looks
		for end := now.Add(d); now.Before(end); {
			now = now.Add(watchTick)
			w.watchOnce(t.Context(), seen, &running)
			running.Wait()
		}
		return looks - before
	}
	set := func(d time.Duration) {
		il.Spec.RefreshInterval = metav1.Duration{Duration: d}
		require.NoError(t, c.Update(t.Context(), il))
	}

	w.watchOnce(t.Context(), seen, &running)
	running.Wait()
	require.Equal(t, 1, looks, "a new list is asked after at once")
	assert.Equal(t, 5, over(10*time.Minute), "every 2 minutes with none set")
	set(15 * time.Second)
	assert.Equal(t, 40, over(10*time.Minute))
	set(time.Second)
	assert.Equal(t, 40, over(10*time.Minute), "15 s at the least")
	set(45 * time.Minute)
	assert.Equal(t, 4, over(3*time.Hour), "a longer one is kept to as well")
	set(12 * time.Hour)
	assert.Equal(t, 2, over(24*time.Hour))

	set(15 * time.Second)
	over(15 * time.Second)
	status = http.StatusTooManyRequests
	// 15 s after the last, then 15 s, 30 s, 1, 2, 4, 8, 16 and 30 minutes on.
	assert.Equal(t, 9, over(63*time.Minute), "Plex refusing is asked less and less")
	status = http.StatusOK
	over(30 * time.Minute)
	assert.Equal(t, 4, over(time.Minute), "and at the interval again once it answers")
}

// Which lists the watch follows, and how often: a custom feed as a Plex list
// is, but by default only a Plex watchlist's; the others keep to the
// controller's schedule.
func TestTheWatchFollowsWhatCanBeAskedWhetherItChanged(t *testing.T) {
	feed := func(url string) catalogv1alpha1.ImportListSpec {
		return catalogv1alpha1.ImportListSpec{Custom: &catalogv1alpha1.CustomList{URL: url}}
	}
	every := func(s catalogv1alpha1.ImportListSpec, d time.Duration) time.Duration {
		s.RefreshInterval = metav1.Duration{Duration: d}
		return watchInterval(&catalogv1alpha1.ImportList{Spec: s})
	}
	assert.Zero(t, every(feed("https://mdblist.com/lists/a/b/json"), 0))
	assert.Equal(t, 30*time.Second, every(feed("https://mdblist.com/lists/a/b/json"), 30*time.Second))
	assert.Equal(t, watch.DefaultInterval, every(feed("https://rss.plex.tv/a"), 0))
	assert.Zero(t, every(catalogv1alpha1.ImportListSpec{Mdblist: &catalogv1alpha1.MdbList{}}, 30*time.Second))
}

// A list whose source hangs holds up no other, and is not asked again while
// it is being asked.
func TestASlowListHoldsUpNoOther(t *testing.T) {
	release := make(chan struct{})
	var slow, quick atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			slow.Add(1)
			<-release
		} else {
			quick.Add(1)
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	list := func(name string) *catalogv1alpha1.ImportList {
		return &catalogv1alpha1.ImportList{
			Namespace: "clustarr-system", Name: name, UID: types.UID(name),
			Spec: catalogv1alpha1.ImportListSpec{
				Kinds: []string{"movie"}, Custom: &catalogv1alpha1.CustomList{URL: srv.URL + "/" + name, Format: "json"},
				RefreshInterval: metav1.Duration{Duration: 15 * time.Second},
			},
		}
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(list("quick"), list("slow")).Build()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	w := NewWorker(c, bus)
	w.Clock = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	seen := map[types.UID]*watched{}
	var running sync.WaitGroup
	t.Cleanup(running.Wait)
	t.Cleanup(sync.OnceFunc(func() { close(release) }))
	// The quick list is read twice at its first look (the look and the sync
	// it starts) and once at each after.
	for round := range int32(3) {
		w.watchOnce(t.Context(), seen, &running)
		require.Eventually(t, func() bool { return quick.Load() == round+2 && !seen["quick"].busy.Load() }, 10*time.Second, time.Millisecond)
		mu.Lock()
		now = now.Add(15 * time.Second)
		mu.Unlock()
	}
	require.Eventually(t, func() bool { return slow.Load() == 1 }, 10*time.Second, time.Millisecond)
	assert.True(t, seen["slow"].busy.Load())
}

// Every replica of the import agent runs the watch and one looks: another
// takes over at its next tick when the one that watches stops, and once the
// claim is over when it dies.
func TestOneReplicaWatchesAtATime(t *testing.T) {
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	replica := func() (*Worker, *claim) {
		w := NewWorker(nil, bus)
		w.Clock = func() time.Time { return now }
		return w, &claim{}
	}
	a, heldA := replica()
	b, heldB := replica()
	tick := func(w *Worker, held *claim) bool { return w.claimWatch(t.Context(), held) }

	require.True(t, tick(a, heldA))
	for range 20 { // well past one claim's length, for it is said again
		now = now.Add(watchTick)
		require.False(t, tick(b, heldB))
		require.True(t, tick(a, heldA))
	}

	a.releaseWatch(t.Context(), *heldA)
	require.True(t, tick(b, heldB), "given up, it is taken at once")
	*heldA = claim{}
	require.False(t, tick(a, heldA))

	now = now.Add(watchClaimFor - time.Second) // b has died
	require.False(t, tick(a, heldA))
	now = now.Add(2 * time.Second)
	require.True(t, tick(a, heldA), "a claim that is over is taken")
	require.False(t, tick(b, heldB), "and is not the old holder's when it is back")

	stale := claim{rev: heldA.rev - 1}
	b.releaseWatch(t.Context(), stale)
	now = now.Add(watchClaimEvery + time.Second)
	require.True(t, tick(a, heldA), "a replica gives up its own claim alone")
}

// The watch itself keeps to the claim, and gives it up when it ends.
func TestAWatchLooksOnlyWhileItHoldsTheClaim(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(&catalogv1alpha1.ImportList{
		Namespace: "clustarr-system", Name: "feed", UID: "feed",
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds: []string{"movie"}, Custom: &catalogv1alpha1.CustomList{URL: srv.URL, Format: "json"},
			RefreshInterval: metav1.Duration{Duration: 15 * time.Second},
		},
	}).Build()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(t.Context(), events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	kv := bus.KV(events.BucketImportList)
	run := func() (stop func()) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); _ = NewWorker(c, bus).Watch(ctx) }()
		return func() { cancel(); <-done }
	}

	stopFirst := run()
	require.Eventually(t, func() bool { return asked.Load() == 2 }, 10*time.Second, time.Millisecond, "the look and its sync")
	stopSecond := run()
	time.Sleep(300 * time.Millisecond)
	assert.EqualValues(t, 2, asked.Load(), "the second replica asks nothing")
	stopSecond()
	_, err := kv.Get(t.Context(), importliststate.WatchClaimKey)
	require.NoError(t, err, "a replica that never watched gives nothing up")
	stopFirst()
	_, err = kv.Get(t.Context(), importliststate.WatchClaimKey)
	require.ErrorIs(t, err, events.ErrKeyNotFound)
}
