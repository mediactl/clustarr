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
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/importlist/letterboxd"
)

// A Letterboxd list's films are kept in clustarr-importlist under the
// list's own key, and read back as they were saved; before the first save
// there are none.
func TestLetterboxdFilmsAreKeptInTheImportListBucket(t *testing.T) {
	ctx := t.Context()
	bus := membus.New(clockwork.NewRealClock())
	require.NoError(t, bus.Ensure(ctx, events.Default()))
	t.Cleanup(func() { _ = bus.Close() })
	kv := bus.KV(events.BucketImportList)
	store := kvFilms{kv: kv, key: importliststate.LetterboxdFilmsKey("6d80c144-734e-4e1b-afca-7b95707b3322")}

	films, err := store.Load(ctx)
	require.NoError(t, err)
	assert.Empty(t, films)

	want := map[string]letterboxd.Film{"spirited-away": {TMDB: "129", TMDBType: "movie", IMDb: "tt0245429"}}
	require.NoError(t, store.Save(ctx, want))
	films, err = store.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, want, films)

	// The ImportList controller's snapshot watch reads a value's "list"
	// field; this one has none, so it wakes no list.
	e, err := kv.Get(ctx, store.key)
	require.NoError(t, err)
	var head map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(e.Value, &head))
	assert.NotContains(t, head, "list")
	assert.Equal(t, "letterboxd."+events.KVKeyToken("6d80c144-734e-4e1b-afca-7b95707b3322"), store.key)
}

// A Letterboxd list yields films only.
func TestALetterboxdListIsBuiltForMoviesOnly(t *testing.T) {
	il := &catalogv1alpha1.ImportList{
		Name: "top-250-animated-films", Namespace: "clustarr-system",
		Spec: catalogv1alpha1.ImportListSpec{Letterboxd: &catalogv1alpha1.LetterboxdList{
			URL: "https://letterboxd.com/official/list/top-250-animated-films/",
		}},
	}
	p, err := BuildProvider(t.Context(), nil, il, commonv1.MediaKindMovie, nil, ProviderOptions{})
	require.NoError(t, err)
	assert.IsType(t, &letterboxd.List{}, p)
	assert.Equal(t, "top-250-animated-films", p.Name())

	_, err = BuildProvider(t.Context(), nil, il, commonv1.MediaKindSeries, nil, ProviderOptions{})
	require.ErrorIs(t, err, ErrUnsupportedProviderKind)
}

// beats is an events.Message that counts InProgress.
type beats struct {
	events.Message
	mu sync.Mutex
	n  int
}

func (b *beats) InProgress(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.n++
	return nil
}

// A sync longer than its delivery's deadline keeps its task: the worker
// sends InProgress while it runs, and none after. Without it a Letterboxd
// sync was handed out again at BackOff[0] and two ran side by side.
func TestASyncSendsInProgressWhileItRuns(t *testing.T) {
	w := &Worker{HeartbeatEvery: 5 * time.Millisecond}
	m := &beats{}
	w.keepAlive(t.Context(), m, func() { time.Sleep(60 * time.Millisecond) })
	m.mu.Lock()
	during := m.n
	m.mu.Unlock()
	assert.GreaterOrEqual(t, during, 5)
	time.Sleep(20 * time.Millisecond)
	m.mu.Lock()
	defer m.mu.Unlock()
	assert.Equal(t, during, m.n, "no beat after the sync returned")
}

// Two syncs of one list run one after the other, the second keeping its
// task alive while it waits; another list's sync does not wait.
func TestSyncsOfOneListRunOneAtATime(t *testing.T) {
	w := &Worker{HeartbeatEvery: 5 * time.Millisecond}
	var mu sync.Mutex
	running, most := 0, 0
	step := func() {
		mu.Lock()
		running++
		most = max(most, running)
		mu.Unlock()
		time.Sleep(40 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
	}
	first, second := &beats{}, &beats{}
	var wg sync.WaitGroup
	wg.Go(func() { assert.NoError(t, w.runSync(t.Context(), first, "list-a", step)) })
	time.Sleep(5 * time.Millisecond)
	wg.Go(func() { assert.NoError(t, w.runSync(t.Context(), second, "list-a", step)) })
	wg.Wait()
	assert.Equal(t, 1, most, "one sync of a list at a time")
	assert.GreaterOrEqual(t, second.n, 5, "the waiting copy beats while it waits")

	start := time.Now()
	wg.Go(func() {
		assert.NoError(t, w.runSync(t.Context(), &beats{}, "list-a", func() { time.Sleep(40 * time.Millisecond) }))
	})
	time.Sleep(5 * time.Millisecond)
	require.NoError(t, w.runSync(t.Context(), &beats{}, "list-b", func() {}))
	assert.Less(t, time.Since(start), 30*time.Millisecond, "another list does not wait")
	wg.Wait()

	ctx, cancel := context.WithCancel(t.Context())
	wg.Go(func() {
		assert.NoError(t, w.runSync(t.Context(), &beats{}, "list-a", func() { time.Sleep(40 * time.Millisecond) }))
	})
	time.Sleep(5 * time.Millisecond)
	cancel()
	require.ErrorIs(t, w.runSync(ctx, &beats{}, "list-a", func() { t.Error("ran after its context ended") }), context.Canceled)
	wg.Wait()
}
