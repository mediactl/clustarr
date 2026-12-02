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

package artwork_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
)

// TestReaperAgainstARealAPIServer runs the reaper's metadata-only List
// (PartialObjectMetadataList, uncached, paged) against a real apiserver,
// which the fake client in reaper_test.go only imitates.
func TestReaperAgainstARealAPIServer(t *testing.T) {
	ctx := context.Background()
	c := newEnvtestClient(t)
	require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "reap"}}))
	live := &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "reap"},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "q", RootFolderRef: "r"},
	}
	require.NoError(t, c.Create(ctx, live))
	book := &catalogv1alpha1.Book{
		ObjectMeta: metav1.ObjectMeta{Name: "dune", Namespace: "reap"},
		Spec:       catalogv1alpha1.BookSpec{WorkID: "OL893415W", QualityProfileRef: new("lossless"), RootFolderRef: new("books")}, // a book with no author names both (its CEL rule)
	}
	require.NoError(t, c.Create(ctx, book))

	fx := newReapFixture(t)
	keep := []string{
		fx.put(t, commonv1.MediaKindMovie, live.UID, "poster", events.ArtworkVariantOriginal),
		fx.put(t, commonv1.MediaKindMovie, live.UID, "poster", events.ArtworkVariantOverlay),
		fx.put(t, commonv1.MediaKindBook, book.UID, "poster", events.ArtworkVariantOriginal),
	}
	fx.put(t, commonv1.MediaKindMovie, "deleted-long-ago", "fanart", events.ArtworkVariantOriginal)
	fx.put(t, commonv1.MediaKindBook, live.UID, "poster", events.ArtworkVariantOriginal) // a Movie's UID under book/
	fx.clock.Advance(grace + time.Minute)

	deleted, err := fx.reaper(c).Sweep(ctx)
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)
	assert.ElementsMatch(t, keep, fx.names(t))
}

// deletedWhileDown is the E7 start check (the ADR-0025 batch; the
// architect's condition 3): a custom resource deleted while no manager ran
// gives no delete event, so the reaper's start diffs the cache's uids of
// the custom resource kinds against the bucket, and its artwork goes.
func deletedWhileDown(t *testing.T, kind commonv1.MediaKind, obj client.Object) {
	ctx := t.Context()
	c := newEnvtestClient(t)
	require.NoError(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "reap"}}))
	require.NoError(t, c.Create(ctx, obj))
	fx := newReapFixture(t)
	objects := []string{
		fx.put(t, kind, obj.GetUID(), "poster", events.ArtworkVariantOriginal),
		fx.put(t, kind, obj.GetUID(), "poster", events.ArtworkVariantCompact),
	}
	// While no manager runs: the item is deleted, and the grace passes.
	require.NoError(t, c.Delete(ctx, obj))
	fx.clock.Advance(grace + time.Minute)

	r := fx.reaper(c)
	r.Cache = c
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- r.Start(runCtx) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	require.Eventually(t, func() bool {
		names := fx.names(t)
		for _, o := range objects {
			if slices.Contains(names, o) {
				return false
			}
		}
		return true
	}, 30*time.Second, 50*time.Millisecond, "the start check left the artwork of a %s deleted while no manager ran", kind)
}

// TestAMovieDeletedWhileDownLosesItsArtwork (E7). Falsify by leaving the
// custom resource kinds out of the start check.
func TestAMovieDeletedWhileDownLosesItsArtwork(t *testing.T) {
	deletedWhileDown(t, commonv1.MediaKindMovie, &catalogv1alpha1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "reap"},
		Spec:       catalogv1alpha1.MovieSpec{TmdbID: 949, QualityProfileRef: "q", RootFolderRef: "r"},
	})
}

// TestASeriesDeletedWhileDownLosesItsArtwork (E7), the Movie's twin.
func TestASeriesDeletedWhileDownLosesItsArtwork(t *testing.T) {
	deletedWhileDown(t, commonv1.MediaKindSeries, &catalogv1alpha1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "the-wire", Namespace: "reap"},
		Spec:       catalogv1alpha1.SeriesSpec{TvdbID: 79126, QualityProfileRef: "q", RootFolderRef: "r"},
	})
}
