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

package importlist_test

import (
	"context"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	worker "github.com/mediactl/clustarr/app/import/worker/importlist"
	"github.com/mediactl/clustarr/test/fixtures/importliststub"
)

// A list of a Plex Home's managed members, through the import agent's
// worker and the ImportList controller against the stub as plex.tv and
// Discover: the member behind a PIN is read with the PIN the list's Secret
// holds, and each film the list adds says whose watchlists hold it
// (spec.source.requestedBy). The list declares that at every sync, so when
// it comes to read one member alone, the films it still holds name that
// member alone; a film that left it keeps what was last written.
func TestAHomeListsFilmsSayWhoAskedAtEverySync(t *testing.T) {
	c := requireEnvtest(t)
	ctx := context.Background()
	ns := createNamespace(t, ctx, c, "il-plexhome")
	bus := newBus(t, ctx)
	stub := httptest.NewServer(importliststub.NewHandler("../../../../test/data/importlist", slog.New(slog.DiscardHandler)))
	t.Cleanup(stub.Close)

	require.NoError(t, c.Create(ctx, &corev1.Secret{
		Namespace: ns, Name: "plex-token",
		StringData: map[string]string{"token": "the-owners-token", "pins": "Jo: " + importliststub.HomeMemberPIN},
	}))
	il := &catalogv1alpha1.ImportList{
		Namespace: ns, Name: "home",
		Spec: catalogv1alpha1.ImportListSpec{
			Kinds:     []string{"movie"},
			SecretRef: &corev1.LocalObjectReference{Name: "plex-token"},
			Plex:      &catalogv1alpha1.PlexWatchlist{Accounts: catalogv1alpha1.PlexAccountsManaged},
			Defaults:  catalogv1alpha1.ListDefaults{QualityProfileRef: "hd-1080p", RootFolderRef: "movies"},
			SyncLevel: catalogv1alpha1.SyncLevelLogOnly,
		},
	}
	require.NoError(t, c.Create(ctx, il))

	w := worker.NewWorker(c, bus)
	w.PlexBaseURL, w.PlexTVBaseURL = stub.URL, stub.URL
	syncList(t, ctx, c, bus, w, il)

	whoAsked := func() map[int64][]string {
		t.Helper()
		var movies catalogv1alpha1.MovieList
		require.NoError(t, c.List(ctx, &movies, client.InNamespace(ns)))
		out := map[int64][]string{}
		for _, m := range movies.Items {
			require.NotNil(t, m.Spec.Source, m.Name)
			require.Equal(t, il.Name, m.Spec.Source.ImportListRef, m.Name)
			out[m.Spec.TmdbID] = m.Spec.Source.RequestedBy
		}
		return out
	}
	const dune, paddington2, coco, up = 438631, 346648, 354912, 14160
	status := lastResult(t, ctx, c, il)
	require.Empty(t, status.LastError)
	require.EqualValues(t, 4, status.AddedCount)
	assert.Equal(t, map[int64][]string{
		dune: {"Robin", "Sam"}, paddington2: {"Robin"}, coco: {"Sam", "Jo"}, up: {"Jo"},
	}, whoAsked())

	// The list comes to follow Sam alone.
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(il), il))
	il.Spec.Plex.Members = []string{"Sam"}
	require.NoError(t, c.Update(ctx, il))
	syncList(t, ctx, c, bus, w, il)
	require.Empty(t, lastResult(t, ctx, c, il).LastError)
	assert.Equal(t, map[int64][]string{
		dune: {"Sam"}, coco: {"Sam"},
		// Off the list now, and a logOnly list leaves them as they were.
		paddington2: {"Robin"}, up: {"Jo"},
	}, whoAsked())

	// A Secret without Jo's PIN: the sync fails, names Jo and no PIN, and
	// changes nothing.
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(il), il))
	il.Spec.Plex.Members = nil
	require.NoError(t, c.Update(ctx, il))
	var sec corev1.Secret
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns, Name: "plex-token"}, &sec))
	sec.Data["pins"] = []byte("Jo: 0000")
	require.NoError(t, c.Update(ctx, &sec))
	syncList(t, ctx, c, bus, w, il)
	failed := lastResult(t, ctx, c, il)
	assert.Contains(t, failed.LastError, `"Jo"`)
	assert.Contains(t, failed.LastError, "pins")
	assert.NotContains(t, failed.LastError, "0000")
	assert.Equal(t, map[int64][]string{dune: {"Sam"}, coco: {"Sam"}, paddington2: {"Robin"}, up: {"Jo"}}, whoAsked())
}
