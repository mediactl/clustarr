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
)

// TestPlexRequestsKeepNothingBetweenThem is the stateless ui seen through
// the real Server: the Plex provider asks the data service for each request,
// so a movie created between two requests is there for the second -- no
// index is built, memoised or aged (the stateless ui design, 2026-12-03,
// phase 4).
func TestPlexRequestsKeepNothingBetweenThem(t *testing.T) {
	movie := func(name, uid string, tmdb int64) *catalogv1.Movie {
		return &catalogv1.Movie{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(uid)},
			Spec:       catalogv1.MovieSpec{TmdbID: tmdb, QualityProfileRef: "q", RootFolderRef: "r"},
			Status:     catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{Title: name, Year: 1995}},
		}
	}
	const heat, ronin = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"
	c := fake.NewClientBuilder().WithScheme(libraryTestScheme(t)).WithObjects(movie("heat", heat, 949)).Build()
	h := ui.NewServer(context.Background(), ui.Options{
		Namespace: "default",
		Data:      datatest.Serve(t, c, datatest.Options{Namespace: "default"}),
		Plex:      &ui.PlexOptions{ExternalURL: "http://ui.example"},
	}).Handler()
	get := func(uid string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plex/movies/library/metadata/"+uid, nil))
		return rec.Code
	}

	require.Equal(t, http.StatusOK, get(heat))
	require.Equal(t, http.StatusNotFound, get(ronin))
	require.NoError(t, c.Create(t.Context(), movie("ronin", ronin, 8195)))
	require.Equal(t, http.StatusOK, get(ronin), "a movie created after the last request is in the next")
	require.Equal(t, http.StatusOK, get(heat))
}
