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
package ui_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/mirror"
)

// TestPlexRequestsShareOneCatalogueIndex is the review's per-request rebuild
// seen through the real Server: the Plex provider reads the index the
// mirror's movies are built into once per projection.IndexTTL, so a movie
// the mirror learns between two requests inside it is not in the second.
// (The TTL's expiry is ui/projection/index_memo_test.go's, against a
// settable clock.)
func TestPlexRequestsShareOneCatalogueIndex(t *testing.T) {
	movie := func(name, uid string, tmdb int64) *catalogv1.Movie {
		return &catalogv1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(uid)},
			Spec:       catalogv1.MovieSpec{TmdbID: tmdb, QualityProfileRef: "q", RootFolderRef: "r"},
			Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: name, Year: 1995}},
		}
	}
	const heat, ronin = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(movie("heat", heat, 949)).Build()
	m := mirror.New(datatest.Serve(t, c, datatest.Options{Namespace: "default"}), nil,
		mirror.Movies, mirror.Series, mirror.Episodes, mirror.Files)
	require.NoError(t, m.Refresh(t.Context()))
	h := ui.NewServer(context.Background(), ui.Options{
		Namespace: "default",
		Mirror:    m,
		Plex:      &ui.PlexOptions{ExternalURL: "http://ui.example"},
	}).Handler()
	get := func(uid string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plex/movies/library/metadata/"+uid, nil))
		return rec.Code
	}

	require.Equal(t, http.StatusOK, get(heat))
	require.NoError(t, c.Create(t.Context(), movie("ronin", ronin, 8195)))
	require.NoError(t, m.Refresh(t.Context()))
	require.Equal(t, http.StatusNotFound, get(ronin), "the second request inside the TTL built the index again")
	require.Equal(t, http.StatusOK, get(heat))
}
