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
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// ArtPath builds the exact route ui/art.go's handleArt serves, with the
// digest carried as ?v so a cache can tell a fresh link from a stale one.
func TestArtPath(t *testing.T) {
	got := projection.ArtPath(string(mediakind.Movie), "11111111-1111-1111-1111-111111111111", projection.ImagePoster, "deadbeef")
	require.Equal(t, "/art/movie/11111111-1111-1111-1111-111111111111/poster?v=deadbeef", got)
}

// TestArtPathVariesByEveryPart: two calls differing in only one part of the
// path or the digest never collide, since handleArt keys strictly on
// kind/uid/type and compares ?v against the digest it actually served.
func TestArtURLVariesByEveryPart(t *testing.T) {
	base := projection.ArtPath(string(mediakind.Movie), "uid", projection.ImagePoster, "digest")
	require.NotEqual(t, base, projection.ArtPath(string(mediakind.Series), "uid", projection.ImagePoster, "digest"))
	require.NotEqual(t, base, projection.ArtPath(string(mediakind.Movie), "other-uid", projection.ImagePoster, "digest"))
	require.NotEqual(t, base, projection.ArtPath(string(mediakind.Movie), "uid", projection.ImageFanart, "digest"))
	require.NotEqual(t, base, projection.ArtPath(string(mediakind.Movie), "uid", projection.ImagePoster, "other-digest"))
}

// TestLibraryPosterPrefersOverlayOverArtworkOnMovieAndSeries: when the
// renderer has written status.overlay (Movie and Series only, spec §B.3),
// the card's Poster is the overlay's ArtPath, not the plain status.artwork
// poster entry's -- a viewer sees the rating badge, not the bare original.
func TestLibraryPosterPrefersOverlayOverArtworkOnMovieAndSeries(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "arrival", Namespace: "default", UID: "arrival-uid"},
		Spec:       catalogv1.MovieSpec{TmdbID: 1, QualityProfileRef: "hd-bluray-web", RootFolderRef: "movies"},
		Status: catalogv1.MovieStatus{
			Artwork: []catalogv1.ArtworkEntry{{
				Type: catalogv1.ImageTypePoster, Source: catalogv1.ArtworkSourceProvider,
				SourceURL: "https://img.example/original.jpg", Digest: "original-digest", SizeBytes: 1,
				UpdatedAt: metav1.Now(),
			}},
			Overlay: &catalogv1.OverlayEntry{
				ProfileRef: "default", Digest: "overlay-digest", RenderedFrom: "original-digest",
				UpdatedAt: metav1.Now(),
			},
		},
	}
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default", UID: "andor-uid"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 1, QualityProfileRef: "web-1080p", RootFolderRef: "tv"},
		Status: catalogv1.SeriesStatus{
			Artwork: []catalogv1.ArtworkEntry{{
				Type: catalogv1.ImageTypePoster, Source: catalogv1.ArtworkSourceProvider,
				SourceURL: "https://img.example/original.jpg", Digest: "series-original-digest", SizeBytes: 1,
				UpdatedAt: metav1.Now(),
			}},
			Overlay: &catalogv1.OverlayEntry{
				ProfileRef: "default", Digest: "series-overlay-digest", RenderedFrom: "series-original-digest",
				UpdatedAt: metav1.Now(),
			},
		},
	}

	fakeClient := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(movie, series).Build()
	proj := projectionOver(t, fakeClient, "default", time.Hour)
	ctx := t.Context()
	go func() { _ = proj.Run(ctx) }()

	var items []projection.LibraryItem
	require.Eventually(t, func() bool {
		items = proj.Library(ctx)
		return len(items) == 2
	}, 2*time.Second, 10*time.Millisecond)

	byName := map[string]projection.LibraryItem{}
	for _, it := range items {
		byName[it.Ref.Name] = it
	}

	require.Equal(t,
		projection.ArtPath(string(mediakind.Movie), "arrival-uid", projection.ImagePoster, "overlay-digest"),
		byName["arrival"].Poster, "the overlay, not the plain artwork entry")
	require.Equal(t,
		projection.ArtPath(string(mediakind.Series), "andor-uid", projection.ImagePoster, "series-overlay-digest"),
		byName["andor"].Poster, "the overlay, not the plain artwork entry")
}
