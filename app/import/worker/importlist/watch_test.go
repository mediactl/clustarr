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
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importliststate"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// A list of the Home's managed members, watched: synced at the first look,
// left alone while nothing changes, synced at the first round after a member
// adds a title, and a sync that failed is tried again rather than taken as
// done. No task and no schedule has a part in it.
func TestAWatchedPlexListIsSyncedWhenAMembersWatchlistChanges(t *testing.T) {
	films := []int{438631}
	var reads int
	var broken bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/home/users", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"users":[{"id":1,"uuid":"o","title":"Owner","admin":true},{"id":2,"uuid":"s","title":"Sam","restricted":true}]}`))
	})
	mux.HandleFunc("POST /api/v2/home/users/s/switch", func(w http.ResponseWriter, _ *http.Request) {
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
	round := func() {
		now = now.Add(watchInterval)
		w.watchOnce(t.Context(), seen)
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
	round()
	assert.Equal(t, 4, reads)
	assert.Len(t, seen, 1, "a disabled list is not watched")
}
