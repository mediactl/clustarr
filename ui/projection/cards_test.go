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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
)

// cardsOf runs a projection over objs in namespace media until it has n
// cards, and answers them by name, with its grab rows.
func cardsOf(t *testing.T, n int, objs ...client.Object) (map[string]projection.LibraryItem, []projection.DownloadRow) {
	t.Helper()
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objs...).Build()
	proj := projectionOver(t, c, "media", time.Hour)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = proj.Run(ctx) }()
	var items []projection.LibraryItem
	require.Eventually(t, func() bool { items = proj.Library(ctx); return len(items) == n }, 5*time.Second, 5*time.Millisecond)
	out := map[string]projection.LibraryItem{}
	for _, it := range items {
		out[it.Ref.Name] = it
	}
	return out, proj.Downloads(ctx)
}

func cardFile(name, item string, size int64, made time.Time) *catalogv1.MediaFile {
	return &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media", CreationTimestamp: metav1.NewTime(made)},
		Spec: catalogv1.MediaFileSpec{
			Path: "/data/media/movies/" + name + ".mkv", SizeBytes: size,
			MediaRef: commonv1.MediaRef{Kind: mediakind.Movie, Name: item},
		},
	}
}

// A movie's card reads the file the movie names as its own, else the
// newest file naming it; a removal asked of an item says whether it takes
// the files.
func TestAMovieCardReadsItsOwnFileAndItsRemoval(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	own := "heat-old"
	heat := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "media", UID: "heat-uid"}}
	heat.Status.FileRef = &own
	ronin := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{
		Name: "ronin", Namespace: "media", UID: "ronin-uid",
		Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteFiles},
	}}
	thief := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{
		Name: "thief", Namespace: "media", UID: "thief-uid",
		Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteRecords},
	}}
	cards, _ := cardsOf(t, 3, heat, ronin, thief,
		cardFile("heat-old", "heat", 100, day(1)), cardFile("heat-new", "heat", 200, day(2)),
		cardFile("ronin-old", "ronin", 300, day(1)), cardFile("ronin-new", "ronin", 400, day(3)), cardFile("ronin-mid", "ronin", 500, day(2)),
	)
	assert.EqualValues(t, 100, cards["heat"].SizeBytes, "the file the movie names, not the newer one")
	assert.EqualValues(t, 400, cards["ronin"].SizeBytes, "with none named, the newest")
	assert.Equal(t, "files", cards["ronin"].DeleteMode)
	assert.Equal(t, "records", cards["thief"].DeleteMode)
	assert.Empty(t, cards["heat"].DeleteMode)
}

// A series grab's row names the episodes it covers by their ids, by season
// and number.
func TestASeriesGrabNamesTheEpisodesItCovers(t *testing.T) {
	wire := &catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "wire", Namespace: "media", UID: "wire-uid"}}
	wire.Status.Downloads = []catalogv1.DownloadEntry{{
		ID: "pack", Phase: commonv1.DownloadPhaseDownloading,
		Episodes: []catalogv1.EpisodeNumber{{Season: 1, Number: 2}, {Season: 3, Number: 1}},
	}}
	episode := func(name string, season, number int32) *catalogv1.Episode {
		return &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "media"},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "wire", SeasonNumber: season, EpisodeNumber: number},
		}
	}
	_, rows := cardsOf(t, 1, wire,
		episode("wire-s01e02", 1, 2), episode("wire-s02e01", 2, 1), episode("wire-s03e01", 3, 1), episode("wire-s01e03", 1, 3))
	require.Len(t, rows, 1)
	assert.Equal(t, []string{"wire-s01e02", "wire-s03e01"}, rows[0].Covered)
	assert.Equal(t, "Series", rows[0].Owner.Kind)
}
