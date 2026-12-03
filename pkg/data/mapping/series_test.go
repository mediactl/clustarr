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
	"github.com/mediactl/clustarr/pkg/names"
)

// A Series maps to one message that is the show: what a person set, what
// the provider said, what the Series counts, and its seasons -- each one
// the Series counts or a person set, a person's word over the Series' own,
// with the provider's title and images for it.
func TestASeriesMapsToItsMessageWithItsSeasons(t *testing.T) {
	next := metav1.NewTime(time.Date(2026, 12, 6, 2, 0, 0, 0, time.UTC))
	m := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{
			Name: "the-wire-79126", Namespace: "media", ResourceVersion: "9",
			Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteRecords},
		},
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
	m.UID = "uid-wire"
	m.Status.Artwork = []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypeFanart, Digest: "sha256:wire"}}
	m.Status.PendingGrabs = []catalogv1.PendingGrab{{}, {}}
	held := metav1.NewTime(time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	m.Status.Downloads = []catalogv1.DownloadEntry{{
		ID: "wire-s01", UID: "u-wire-s01", Client: "usenet", Phase: commonv1.DownloadPhaseDownloading, GrabbedBy: commonv1.GrabSourceSearch,
		Release:  catalogv1.DownloadRelease{Title: "The.Wire.S01.1080p.BluRay", IndexerName: "geek"},
		Episodes: []catalogv1.EpisodeNumber{{Season: 1, Number: 1}, {Season: 1, Number: 2}},
		Import: &catalogv1.DownloadImportSummary{
			Phase: catalogv1.ImportPhaseHeld, Class: commonv1.ImportRejectionClass("release"), Message: "sample", Attempts: 2,
			HeldSince: &held, Files: 1, Target: "the-wire-s01e02", Override: true,
		},
	}}
	answered := metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	m.Status.SeasonSearch = &catalogv1.SeasonSearchState{
		Request: catalogv1.SeasonSearchRequest{Name: "the-wire-abc", UID: "u"},
		Seasons: []catalogv1.SeasonSearchSeason{{Number: 2, Phase: catalogv1.SeasonSearchAnswered, Candidates: 9, Approved: 3, AnsweredAt: &answered}},
	}
	got := Shows.Message(m)
	assert.Equal(t, "the-wire-79126", got.GetId())
	assert.Equal(t, "uid-wire", got.GetUid())
	assert.Equal(t, int64(79126), got.GetTvdbId())
	assert.Equal(t, pb.SeriesType_SERIES_TYPE_ANIME, got.GetSeriesType())
	assert.Equal(t, pb.EpisodeOrder_EPISODE_ORDER_DVD, got.GetEpisodeOrder())
	assert.True(t, got.GetMonitored())
	assert.True(t, got.GetSeasonFolder())
	assert.Equal(t, "english", got.GetSubtitleProfile())
	assert.Empty(t, got.GetDelayProfile(), "a profile that is not set reads as none")
	md := got.GetMetadata()
	assert.Equal(t, "The Wire", md.GetTitle())
	assert.Equal(t, "HBO", md.GetNetwork())
	assert.Equal(t, "ended", md.GetStatus())
	assert.Equal(t, "tt0306414", md.GetExternalIds()["imdb"])
	require.Len(t, md.GetSeasonTitles(), 2)
	assert.Equal(t, "9", got.GetVersion())
	st := got.GetState()
	assert.Equal(t, pb.SeriesPhase_SERIES_PHASE_READY, st.GetPhase())
	assert.Equal(t, int32(12), st.GetMissingEpisodeCount())
	assert.Equal(t, next.Unix(), st.GetNextAiring().GetSeconds())
	assert.True(t, st.GetDeleteRequested())
	assert.False(t, st.GetDeleteFiles(), "the records alone")
	assert.Equal(t, int32(2), st.GetGrabsPending())
	require.Len(t, st.GetDownloads(), 1, "a series holds its episodes' grabs")
	assert.Equal(t, "The.Wire.S01.1080p.BluRay", st.GetDownloads()[0].GetTitle())
	assert.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, st.GetDownloads()[0].GetPhase())
	grab := st.GetDownloads()[0]
	assert.Equal(t, "u-wire-s01", grab.GetUid(), "the uid its records are kept under")
	require.Len(t, grab.GetEpisodes(), 2)
	assert.EqualValues(t, 2, grab.GetEpisodes()[1].GetNumber())
	assert.EqualValues(t, 1, grab.GetEpisodes()[1].GetSeason())
	imp := grab.GetImport()
	assert.Equal(t, pb.ImportPhase_IMPORT_PHASE_HELD, imp.GetPhase())
	assert.Equal(t, "release", imp.GetClass())
	assert.Equal(t, "sample", imp.GetMessage())
	assert.EqualValues(t, 2, imp.GetAttempts())
	assert.Equal(t, held.Time, imp.GetHeldSince().AsTime())
	assert.EqualValues(t, 1, imp.GetFiles())
	assert.Equal(t, "the-wire-s01e02", imp.GetTarget())
	assert.True(t, imp.GetOverride())
	assert.Equal(t, "sha256:wire", st.GetArtwork()[0].GetDigest())
	search := st.GetSeasonSearch()
	assert.Equal(t, "the-wire-abc", search.GetRequest().GetName())
	require.Len(t, search.GetSeasons(), 1)
	assert.Equal(t, "Answered", search.GetSeasons()[0].GetPhase())
	assert.Equal(t, int32(3), search.GetSeasons()[0].GetApproved())
	// Its own seasons are what a person set; the seasons as they stand
	// are a view of the Series (ListSeasons).
	require.Len(t, got.GetSeasons(), 3)
	assert.Equal(t, int32(2), got.GetSeasons()[0].GetNumber())
	assert.Nil(t, got.GetSeasons()[2].Monitored, "a season named without a word")
	require.Len(t, st.GetSeasons(), 2)

	seasons := Seasons(m)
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
	fresh := &catalogv1.Series{ObjectMeta: metav1.ObjectMeta{Name: "new"}, Spec: catalogv1.SeriesSpec{TvdbID: 1}}
	bare := Shows.Message(fresh)
	assert.Empty(t, bare.GetMetadata().GetTitle())
	assert.Empty(t, Seasons(fresh))
	assert.Equal(t, pb.SeriesPhase_SERIES_PHASE_UNSPECIFIED, bare.GetState().GetPhase())
}

// A new Series is made from what a person sets, each setting its spec
// leaf, under the name made of its title and its TVDB id; an enum left
// unspecified leaves the kind's default, and what only a provider or a
// controller writes makes nothing.
func TestANewSeriesCarriesOnlyWhatAPersonSets(t *testing.T) {
	msg := &pb.Series{
		TvdbId: 79126, Monitored: ptr.To(true), QualityProfile: "hd", RootFolder: "tv",
		EpisodeOrder: pb.EpisodeOrder_EPISODE_ORDER_ABSOLUTE, Folder: ptr.To("The Wire"), Tags: []string{"hbo"},
		Seasons:     []*pb.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}},
		AspectRatio: "fullscreen",
		Metadata:    &pb.SeriesMetadata{Title: "The Wire", Network: "HBO"},
		State:       &pb.SeriesState{EpisodeCount: 3},
	}
	name, err := SeriesName(msg)
	require.NoError(t, err)
	assert.Equal(t, names.Series("The Wire", 79126), name)
	m, err := Shows.Named(msg, "media", name)
	require.NoError(t, err)
	assert.Equal(t, "media", m.Namespace)
	assert.Equal(t, catalogv1.SeriesSpec{
		TvdbID: 79126, Monitored: ptr.To(true), EpisodeOrder: catalogv1.EpisodeOrderAbsolute,
		QualityProfileRef: "hd", RootFolderRef: "tv", Folder: ptr.To("The Wire"), Tags: []string{"hbo"},
		Seasons: []catalogv1.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}}, AspectRatio: catalogv1.AspectRatioFullscreen,
	}, m.Spec, "no series type: the kind's default stands")
	assert.Equal(t, catalogv1.SeriesStatus{}, m.Status, "its metadata and its state are no one's to set")

	_, err = SeriesName(&pb.Series{Metadata: &pb.SeriesMetadata{Title: "X"}})
	assert.True(t, apierrors.IsBadRequest(err), "a series is added by its TVDB id: %v", err)
	_, err = SeriesName(&pb.Series{TvdbId: 1})
	assert.True(t, apierrors.IsBadRequest(err), "a title to name it by: %v", err)
	_, err = Shows.Named(&pb.Series{TvdbId: 1, SeriesType: pb.SeriesType(42)}, "media", "x")
	assert.Error(t, err, "a type that is none")
}

// An update of a Series sets the settings its mask names and keeps every
// other.
func TestASeriesUpdateSetsTheSettingsItsMaskNames(t *testing.T) {
	m := &catalogv1.Series{Spec: catalogv1.SeriesSpec{
		TvdbID: 79126, Monitored: ptr.To(false), SeriesType: catalogv1.SeriesTypeStandard, QualityProfileRef: "hd", RootFolderRef: "tv",
		TranscodeProfileRef: ptr.To("hevc"), Tags: []string{"hbo"}, Seasons: []catalogv1.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}},
	}}
	msg := &pb.Series{
		Id: "the-wire", Monitored: ptr.To(true), SeriesType: pb.SeriesType_SERIES_TYPE_DAILY,
		EpisodeOrder: pb.EpisodeOrder_EPISODE_ORDER_DVD, Folder: ptr.To("The Wire"), RootFolder: "elsewhere",
	}
	require.NoError(t, Shows.ApplyMasked(msg, m, []string{"monitored", "series_type", "episode_order", "transcode_profile", "folder", "tags"}))
	assert.Equal(t, catalogv1.SeriesSpec{
		TvdbID: 79126, Monitored: ptr.To(true), SeriesType: catalogv1.SeriesTypeDaily, EpisodeOrder: catalogv1.EpisodeOrderDVD,
		QualityProfileRef: "hd", RootFolderRef: "tv", Folder: ptr.To("The Wire"),
		Seasons: []catalogv1.SeasonSpec{{Number: 1, Monitored: ptr.To(false)}},
	}, m.Spec, "the named settings set -- a profile and the tags named and unset are cleared -- and its root folder and seasons kept")
	assert.Error(t, Shows.ApplyMasked(msg, m, []string{"network"}), "what is no setting is not named")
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

// An episode maps to one message: its settings, what the provider says of
// it, and where it stands.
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
	e.Status.PendingGrab = &catalogv1.PendingGrab{}
	e.Status.FinaleType = "season"
	got := Episodes.Message(e)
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
	assert.True(t, st.GetGrabPending())
	assert.Equal(t, "season", got.GetFinaleType())
	assert.Empty(t, got.GetFiles(), "its file is joined to it by the service")

	bare := Episodes.Message(&catalogv1.Episode{})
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

// A comic's grab says the issues it covers.
func TestAComicsGrabSaysItsIssues(t *testing.T) {
	got := Downloads([]catalogv1.DownloadEntry{{ID: "saga-tpb", Issues: []string{"1", "2", "3"}}})
	require.Len(t, got, 1)
	assert.Equal(t, []string{"1", "2", "3"}, got[0].GetIssues())
	assert.Nil(t, got[0].GetImport(), "no import asked")
}
