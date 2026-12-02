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

package mapping

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A Series maps to one message that is the show: what a person set, what
// the provider said, what the Series counts, and its seasons -- each one
// the Series counts or a person set, a person's word over the Series' own,
// with the provider's title and images for it.
func TestASeriesMapsToItsMessageWithItsSeasons(t *testing.T) {
	next := metav1.NewTime(time.Date(2026, 12, 6, 2, 0, 0, 0, time.UTC))
	m := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "the-wire-79126", Namespace: "media", ResourceVersion: "9",
			Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteRecords}},
		Spec: catalogv1.SeriesSpec{
			TvdbID: 79126, SeriesType: catalogv1.SeriesTypeAnime, Monitored: ptr.To(true), SeasonFolder: ptr.To(true),
			EpisodeOrder: catalogv1.EpisodeOrderDVD, QualityProfileRef: "hd", RootFolderRef: "tv", SubtitleProfileRef: ptr.To("english"),
			Tags: []string{"hbo"},
			// A person unmonitored season 2 and named a season the Series
			// counts nothing for yet.
			Seasons: []catalogv1.SeasonSpec{{Number: 2, Monitored: ptr.To(false)}, {Number: 5, Monitored: ptr.To(true)}, {Number: 1}},
		},
		Status: catalogv1.SeriesStatus{
			Phase: catalogv1.SeriesPhaseReady, Path: "/data/media/tv/The Wire", EpisodeCount: 25, EpisodeFileCount: 13, MissingEpisodeCount: 12,
			NextAiring: &next,
			Seasons: []catalogv1.SeasonStatus{
				{Number: 2, Monitored: true, EpisodeCount: 12, NextAiring: &next},
				{Number: 1, Monitored: true, EpisodeCount: 13, EpisodeFileCount: 13, SizeBytes: 40 << 30},
			},
			Metadata: &catalogv1.SeriesMetadata{
				Title: "The Wire", SortTitle: "wire", Year: 2002, Network: "HBO", AirTime: "21:00", RuntimeMinutes: 60,
				Status: "ended", ExternalIDs: map[string]string{"imdb": "tt0306414"},
				SeasonTitles: []catalogv1.SeasonTitle{{Season: 1, Title: "The Towers"}, {Season: 9, Title: "No Such Season"}},
				SeasonImages: []catalogv1.SeasonImage{{Season: 2, Type: catalogv1.ImageTypePoster, URL: "https://img/s2.jpg"}},
			},
		},
	}
	got := Series(m)
	assert.Equal(t, "the-wire-79126", got.GetId())
	assert.Equal(t, int64(79126), got.GetTvdbId())
	assert.Equal(t, pb.SeriesType_SERIES_TYPE_ANIME, got.GetSeriesType())
	assert.Equal(t, pb.EpisodeOrder_EPISODE_ORDER_DVD, got.GetEpisodeOrder())
	assert.True(t, got.GetMonitored())
	assert.True(t, got.GetSeasonFolder())
	assert.Equal(t, "english", got.GetSubtitleProfile())
	assert.Empty(t, got.GetDelayProfile(), "a profile that is not set reads as none")
	assert.Equal(t, "The Wire", got.GetTitle())
	assert.Equal(t, "HBO", got.GetNetwork())
	assert.Equal(t, "ended", got.GetRunStatus())
	assert.Equal(t, "tt0306414", got.GetExternalIds()["imdb"])
	assert.Equal(t, "9", got.GetVersion())
	st := got.GetState()
	assert.Equal(t, pb.SeriesPhase_SERIES_PHASE_READY, st.GetPhase())
	assert.Equal(t, int32(12), st.GetMissingEpisodeCount())
	assert.Equal(t, next.Unix(), st.GetNextAiring().GetSeconds())
	assert.True(t, st.GetDeleteRequested())

	seasons := got.GetSeasons()
	require.Len(t, seasons, 3, "seasons 1 and 2 the Series counts, and 5 a person set; the provider's title alone makes none")
	one, two, five := seasons[0], seasons[1], seasons[2]
	assert.Equal(t, []int32{1, 2, 5}, []int32{one.GetNumber(), two.GetNumber(), five.GetNumber()}, "in order")
	assert.Equal(t, "the-wire-79126", one.GetSeries())
	assert.True(t, one.GetMonitored(), "a season a person named without a word keeps the Series' own")
	assert.Equal(t, "The Towers", one.GetTitle())
	assert.Equal(t, int32(13), one.GetEpisodeFileCount())
	assert.Equal(t, int64(40<<30), one.GetSizeBytes())
	assert.False(t, two.GetMonitored(), "a person's word is over the Series' own")
	assert.Equal(t, int32(12), two.GetEpisodeCount())
	require.Len(t, two.GetImages(), 1)
	assert.Equal(t, "https://img/s2.jpg", two.GetImages()[0].GetUrl())
	assert.Equal(t, next.Unix(), two.GetNextAiring().GetSeconds())
	assert.True(t, five.GetMonitored())
	assert.Zero(t, five.GetEpisodeCount())

	// A Series the provider has not answered for yet.
	bare := Series(&catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "new"}, Spec: catalogv1.SeriesSpec{TvdbID: 1}})
	assert.Empty(t, bare.GetTitle())
	assert.Empty(t, bare.GetSeasons())
	assert.Equal(t, pb.SeriesPhase_SERIES_PHASE_UNSPECIFIED, bare.GetState().GetPhase())
}

// A new Series carries what a person sets and nothing a controller
// writes; an enum left unspecified leaves the kind's default.
func TestANewSeriesCarriesOnlyWhatAPersonSets(t *testing.T) {
	m, err := NewSeries(&pb.Series{
		Title: "The Wire", TvdbId: 79126, Monitored: true, QualityProfile: "hd", RootFolder: "tv",
		EpisodeOrder: pb.EpisodeOrder_EPISODE_ORDER_ABSOLUTE, Folder: "The Wire", Tags: []string{"hbo"},
	}, "media", "the-wire-79126")
	require.NoError(t, err)
	assert.Equal(t, "Series", m.Kind)
	assert.Equal(t, "media", m.Namespace)
	assert.Equal(t, catalogv1.SeriesSpec{
		TvdbID: 79126, Monitored: ptr.To(true), SeasonFolder: ptr.To(false), EpisodeOrder: catalogv1.EpisodeOrderAbsolute,
		QualityProfileRef: "hd", RootFolderRef: "tv", Folder: ptr.To("The Wire"), Tags: []string{"hbo"},
	}, m.Spec, "no series type: the kind's default stands")
	assert.Equal(t, catalogv1.SeriesStatus{}, m.Status)

	for name, p := range map[string]*pb.Series{
		"a state":          {TvdbId: 1, State: &pb.SeriesState{EpisodeCount: 3}},
		"seasons":          {TvdbId: 1, Seasons: []*pb.Season{{Number: 1}}},
		"the provider's":   {TvdbId: 1, Network: "HBO"},
		"a version":        {TvdbId: 1, Version: "3"},
		"no TVDB id":       {Title: "X"},
		"no such type":     {TvdbId: 1, SeriesType: pb.SeriesType(42)},
		"no such ordering": {TvdbId: 1, EpisodeOrder: pb.EpisodeOrder(42)},
	} {
		_, err := NewSeries(p, "media", "x")
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}
}

// An update of a Series is a merge patch of the spec leaves its mask names.
func TestASeriesUpdateIsAPatchOfTheSpecLeavesItsMaskNames(t *testing.T) {
	p := &pb.Series{
		Id: "the-wire", Monitored: true, SeasonFolder: false, SeriesType: pb.SeriesType_SERIES_TYPE_DAILY,
		EpisodeOrder: pb.EpisodeOrder_EPISODE_ORDER_DVD, TranscodeProfile: "", Folder: "The Wire", Version: "12",
		RootFolder: "elsewhere",
	}
	patch, err := SeriesPatch(p, []string{"monitored", "season_folder", "series_type", "episode_order", "transcode_profile", "folder", "tags"})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(patch, &got))
	assert.Equal(t, map[string]any{
		"metadata": map[string]any{"resourceVersion": "12"},
		"spec": map[string]any{
			"monitored": true, "seasonFolder": false, "seriesType": "daily", "episodeOrder": "dvd",
			"transcodeProfileRef": nil, "folder": "The Wire", "tags": nil,
		},
	}, got)

	for name, tc := range map[string]struct {
		p    *pb.Series
		mask []string
	}{
		"no mask":                {p, nil},
		"the provider's":         {p, []string{"network"}},
		"the TVDB id":            {p, []string{"tvdb_id"}},
		"its seasons":            {p, []string{"seasons"}},
		"no root folder":         {&pb.Series{Id: "x"}, []string{"root_folder"}},
		"a type left unset":      {&pb.Series{Id: "x"}, []string{"series_type"}},
		"an ordering left unset": {&pb.Series{Id: "x"}, []string{"episode_order"}},
	} {
		_, err := SeriesPatch(tc.p, tc.mask)
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}
}

// A season's monitoring is the Series' whole list of seasons with that one
// set -- a merge patch replaces a list, so the others ride along as they
// were -- in order, at the version the Series was read at.
func TestASeasonIsSetInTheSeriesListOfSeasons(t *testing.T) {
	m := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "the-wire", ResourceVersion: "30"},
		Spec:       catalogv1.SeriesSpec{Seasons: []catalogv1.SeasonSpec{{Number: 3, Monitored: ptr.To(true)}, {Number: 1, Monitored: ptr.To(false)}}},
	}
	patch, err := SeasonPatch(m, 2, false)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"30"},"spec":{"seasons":[
		{"number":1,"monitored":false},{"number":2,"monitored":false},{"number":3,"monitored":true}]}}`, string(patch))
	patch, err = SeasonPatch(m, 1, true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"30"},"spec":{"seasons":[{"number":1,"monitored":true},{"number":3,"monitored":true}]}}`, string(patch))
	assert.Equal(t, ptr.To(false), m.Spec.Seasons[1].Monitored, "the Series read is not changed")
	// Season 0 is a season: the specials.
	patch, err = SeasonPatch(&catalogv1.Series{}, 0, true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"spec":{"seasons":[{"number":0,"monitored":true}]}}`, string(patch))
}

// An episode maps to one message with its file.
func TestAnEpisodeMapsToItsMessage(t *testing.T) {
	aired := metav1.NewTime(time.Date(2002, 6, 2, 0, 0, 0, 0, time.UTC))
	e := &catalogv1.Episode{
		ObjectMeta: metav1.ObjectMeta{Name: "the-wire-s01e01", ResourceVersion: "77"},
		Spec:       catalogv1.EpisodeSpec{SeriesRef: "the-wire", SeasonNumber: 1, EpisodeNumber: 1, Monitored: ptr.To(true)},
		Status: catalogv1.EpisodeStatus{
			Phase: catalogv1.EpisodePhaseCutoffUnmet, Title: "The Target", AirDate: &aired, RuntimeMinutes: 62, AbsoluteNumber: ptr.To(int32(1)),
			TvdbID: 127131, HasFile: true, FileRef: ptr.To("f"), FileQuality: &commonv1.Quality{Name: "HDTV-720p", Resolution: 720},
			CutoffReason: "below the cutoff", DownloadPhase: commonv1.DownloadPhaseDownloading,
		},
	}
	got := Episode(e, []*catalogv1.MediaFile{{ObjectMeta: metav1.ObjectMeta{Name: "f"}, Spec: catalogv1.MediaFileSpec{Path: "/data/x.mp4", SizeBytes: 5}}})
	assert.Equal(t, "the-wire-s01e01", got.GetId())
	assert.Equal(t, "the-wire", got.GetSeries())
	assert.Equal(t, []int32{1, 1}, []int32{got.GetSeasonNumber(), got.GetEpisodeNumber()})
	assert.True(t, got.GetMonitored())
	assert.Equal(t, "The Target", got.GetTitle())
	assert.Equal(t, aired.Unix(), got.GetAirDate().GetSeconds())
	assert.Equal(t, int32(1), got.GetAbsoluteNumber())
	assert.Equal(t, int64(127131), got.GetTvdbId())
	assert.Equal(t, "77", got.GetVersion())
	st := got.GetState()
	assert.Equal(t, pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNMET, st.GetPhase())
	assert.True(t, st.GetHasFile())
	assert.Equal(t, int32(720), st.GetFileQuality().GetResolution())
	assert.Equal(t, "below the cutoff", st.GetCutoffReason())
	assert.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, st.GetDownloadPhase())
	require.Len(t, got.GetFiles(), 1)
	assert.Equal(t, "/data/x.mp4", got.GetFiles()[0].GetPath())

	bare := Episode(&catalogv1.Episode{}, nil)
	assert.Nil(t, bare.AbsoluteNumber, "an episode with no absolute number has none, not number 0")
	assert.Nil(t, bare.GetState().GetFileQuality())
	assert.Empty(t, bare.GetFiles())

	patch, err := MonitoredPatch(false, "77")
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"resourceVersion":"77"},"spec":{"monitored":false}}`, string(patch))
}

// Every value of a Series' and an episode's enums stands for one a
// controller or a person writes, each for its own.
func TestEverySeriesEnumValueHasItsName(t *testing.T) {
	assert.Len(t, seriesTypes, len(pb.SeriesType_name)-1)
	assert.Len(t, episodeOrders, len(pb.EpisodeOrder_name)-1)
	assert.Len(t, seriesPhases, len(pb.SeriesPhase_name)-1)
	assert.Len(t, episodePhases, len(pb.EpisodePhase_name)-1)
	seen := map[pb.EpisodePhase]bool{}
	for name, v := range episodePhases {
		assert.NotEqual(t, pb.EpisodePhase_EPISODE_PHASE_UNSPECIFIED, v, name)
		assert.False(t, seen[v], "%s shares its enum", name)
		seen[v] = true
		assert.Equal(t, string(name), EpisodePhaseName(v))
	}
	kinds := map[pb.SeriesType]bool{}
	for name, v := range seriesTypes {
		assert.False(t, kinds[v], "%s shares its enum", name)
		kinds[v] = true
		assert.Equal(t, string(name), SeriesTypeName(v))
	}
	assert.Empty(t, SeriesTypeName(pb.SeriesType_SERIES_TYPE_UNSPECIFIED))
	assert.Empty(t, EpisodePhaseName(pb.EpisodePhase(99)))
}
