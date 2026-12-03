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

package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// videoServer is a server reading objs through the data service, with the
// library cards given.
func videoServer(t *testing.T, objs []client.Object, cards ...projection.LibraryItem) *Server {
	t.Helper()
	scheme, err := NewReaderScheme()
	require.NoError(t, err)
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).
		WithIndex(&catalogv1.Episode{}, EpisodeSeriesRefField, IndexEpisodeBySeriesRef).Build()
	return NewServer(t.Context(), Options{
		Data:    datatest.Serve(t, c, datatest.Options{Namespace: "default"}),
		Library: func(context.Context) []projection.LibraryItem { return cards },
	})
}

func card(kind mediakind.Kind, name string) projection.LibraryItem {
	tab := projection.TabMovies
	if kind == mediakind.Series {
		tab = projection.TabTV
	}
	return projection.LibraryItem{Ref: types.NamespacedName{Namespace: "default", Name: name}, Kind: kind, Tab: tab, Title: name, Monitored: true}
}

// An item's page reads the settings its Edit dialog shows in the words
// the dialog's options carry, and the image-set facts: the minimum
// availability as the CRD spells it ("inCinemas"), the series type in
// lower case, whether the image set is chosen for it (any setting but
// "none"), and a set pasted for a season alone as a pasted set.
func TestAnItemsPageReadsItsSettingsInTheDialogsWords(t *testing.T) {
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: "default"},
		Spec: catalogv1.MovieSpec{
			TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies",
			MinimumAvailability: catalogv1.MinimumAvailabilityInCinemas, ImageSet: catalogv1.ImageSetNone,
		},
	}
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "frieren", Namespace: "default"},
		Spec: catalogv1.SeriesSpec{
			TvdbID: 424536, QualityProfileRef: "hd", RootFolderRef: "anime", SeriesType: catalogv1.SeriesTypeAnime,
			SeasonArtwork: []catalogv1.SeasonArtworkOverride{{Season: 1, Type: catalogv1.ImageTypePoster, URL: "https://x/s1.jpg"}},
		},
	}
	srv := videoServer(t, []client.Object{movie, series}, card(mediakind.Movie, "heat"), card(mediakind.Series, "frieren"))

	d := srv.itemDetail(t.Context(), card(mediakind.Movie, "heat"))
	assert.Equal(t, string(catalogv1.MinimumAvailabilityInCinemas), d.MinimumAvailability)
	assert.False(t, d.ImageSetAuto, "the image set is off for it")

	d = srv.itemDetail(t.Context(), card(mediakind.Series, "frieren"))
	assert.Equal(t, string(catalogv1.SeriesTypeAnime), d.SeriesType)
	assert.True(t, d.ImageSetAuto, "unset is chosen")
	require.NotNil(t, d.ImageSet)
	assert.True(t, d.ImageSet.Pasted, "a season's pasted poster is a pasted set")
}

// An episode's status cell reads the episode's own state: a grab in
// flight for it is Downloading and one waiting out its delay Pending,
// whatever its phase has not caught up with yet.
func TestAnEpisodesStatusReadsItsGrabs(t *testing.T) {
	now := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	aired := metav1.NewTime(now.AddDate(0, -1, 0))
	ep := &catalogv1.Episode{}
	ep.Status.Phase, ep.Status.AirDate = catalogv1.EpisodePhaseWanted, &aired
	assert.Equal(t, "missing", episodeStatus(episodeMsg(ep, nil), true, now).Kind)
	ep.Status.ActiveDownloadRef = new("e1")
	assert.Equal(t, "downloading", episodeStatus(episodeMsg(ep, nil), true, now).Kind)
	ep.Status.ActiveDownloadRef = nil
	ep.Status.PendingGrab = &catalogv1.PendingGrab{}
	assert.Equal(t, "pending", episodeStatus(episodeMsg(ep, nil), true, now).Kind)
}

// A season's own name is the series' episode order's, else the aired
// order's.
func TestASeasonsNameIsItsOrders(t *testing.T) {
	sr := &catalogv1.Series{Spec: catalogv1.SeriesSpec{EpisodeOrder: catalogv1.EpisodeOrderDVD}, Status: catalogv1.SeriesStatus{
		Metadata: &catalogv1.SeriesMetadata{SeasonTitles: []catalogv1.SeasonTitle{
			{Season: 1, Title: "Aired"}, {Season: 1, Title: "On Disc", Order: string(catalogv1.EpisodeOrderDVD)}, {Season: 2, Title: "Second"},
		}},
	}}
	assert.Equal(t, "On Disc", seasonName(seriesMsg(sr), 1))
	assert.Equal(t, "Second", seasonName(seriesMsg(sr), 2), "the aired order's when its own has none")
	sr.Spec.EpisodeOrder = ""
	assert.Equal(t, "Aired", seasonName(seriesMsg(sr), 1))
}

// A transcoded file kept as the release it was imported from says so.
func TestATranscodedFileSaysItIsUpgradeable(t *testing.T) {
	f := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{catalogv1.AnnotationUpgradeable: "true"}},
		Status:     catalogv1.MediaFileStatus{MediaInfo: &commonv1.MediaInfo{VideoCodec: "hevc", TranscodeProfile: "hevc-small@1"}},
	}
	assert.Equal(t, views.Cell{Label: "Transcoded", Tone: "done", Title: "tagged hevc-small@1; upgradeable: read as the release it was imported from"},
		transcodeCell(fileMsg(f)))
}

// An episode's page links its neighbours in season and episode order, and
// names the folder its file is in; a toggle answers with the episode's row
// as it now stands with the toggle as it was asked, whatever a read racing
// the write says.
func TestAnEpisodesPageAndRow(t *testing.T) {
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "andor", Namespace: "default"},
		Spec:       catalogv1.SeriesSpec{TvdbID: 393189, QualityProfileRef: "hd", RootFolderRef: "tv"},
		Status:     catalogv1.SeriesStatus{Path: "/data/tv/Andor"},
	}
	objs := []client.Object{series}
	for _, n := range [][2]int32{{2, 1}, {1, 2}, {1, 1}} {
		name := "andor-s0" + string(rune('0'+n[0])) + "e0" + string(rune('0'+n[1]))
		ep := &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "andor", SeasonNumber: n[0], EpisodeNumber: n[1], Monitored: new(true)},
		}
		objs = append(objs, ep)
	}
	mid := objs[2].(*catalogv1.Episode)
	mid.Status.HasFile, mid.Status.FileRef = true, new("s01e02-file")
	objs = append(objs, &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "s01e02-file", Namespace: "default"},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: mediakind.Episode, Name: mid.Name},
			Path:     "/data/tv/Andor/Season 01/Andor - S01E02.mkv",
		},
	})
	srv := videoServer(t, objs, card(mediakind.Series, "andor"))

	v, ok := srv.episodePage(t.Context(), "default", "andor-s01e02")
	require.True(t, ok)
	assert.Equal(t, views.EpisodeRow{Namespace: "default", Name: "andor-s01e01"}.URL(), v.Prev)
	assert.Equal(t, views.EpisodeRow{Namespace: "default", Name: "andor-s02e01"}.URL(), v.Next)
	assert.Equal(t, "/data/tv/Andor/Season 01", v.Path)

	rec := httptest.NewRecorder()
	srv.replyEpisodeRow(rec, httptest.NewRequest(http.MethodPost, "/library/default/episode/andor-s01e01/monitor", nil), "default", "andor-s01e01", false, nil)
	assert.Contains(t, rec.Body.String(), `data-monitored="false"`, "the toggle as it was asked, which this read has not seen")
	rec = httptest.NewRecorder()
	srv.replyEpisodeRow(rec, httptest.NewRequest(http.MethodPost, "/library/default/episode/gone/monitor", nil), "default", "gone", true, nil)
	assert.Contains(t, rec.Body.String(), `data-monitored="true"`, "an episode that is not there is a bare row")
}
