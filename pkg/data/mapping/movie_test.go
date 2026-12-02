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
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// A Movie maps to one message that is the film, not its manifest: what a
// person set, what the provider said and what the controllers wrote, flat,
// with its file and what was read from it.
func TestAMovieMapsToItsMessage(t *testing.T) {
	added := metav1.NewTime(time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC))
	probed := metav1.NewTime(time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC))
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{
			Name: "heat-1995", Namespace: "media", ResourceVersion: "41", CreationTimestamp: added,
			Annotations: map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteFiles, catalogv1.AnnotationDeleteError: "the folder is not empty"},
		},
		Spec: catalogv1.MovieSpec{
			TmdbID: 949, Monitored: ptr.To(true), MinimumAvailability: catalogv1.MinimumAvailabilityReleased, AvailabilityDelayDays: 3,
			QualityProfileRef: "hd", RootFolderRef: "movies", DelayProfileRef: ptr.To("patient"), Folder: ptr.To("Heat (1995)"),
			Region: "US", Tags: []string{"crime"},
		},
		Status: catalogv1.MovieStatus{
			Phase: catalogv1.MoviePhaseImported, Available: true, Path: "/data/media/movies/Heat (1995)", HasFile: true, CutoffMet: true,
			FileRef: ptr.To("heat-1995-file"), FileQuality: &commonv1.Quality{Name: "Bluray-1080p", Source: commonv1.SourceBluray, Resolution: 1080},
			Metadata: &catalogv1.MovieMetadata{
				Title: "Heat", SortTitle: "heat", Year: 1995, Overview: "A crew.", RuntimeMinutes: 170, Genres: []string{"Crime"},
				Status: catalogv1.MovieReleaseStatusReleased, ExternalIDs: map[string]string{"imdb": "tt0113277"},
				Images: []catalogv1.Image{{Type: catalogv1.ImageTypePoster, URL: "https://img/heat.jpg", Language: "en"}},
			},
			Downloads: []catalogv1.DownloadEntry{{
				ID: "heat-grab", Client: "usenet", Phase: commonv1.DownloadPhaseImported, GrabbedBy: commonv1.GrabSourceSearch,
				Release: catalogv1.DownloadRelease{Title: "Heat.1995.1080p.BluRay", IndexerName: "geek", SizeBytes: 9 << 30},
			}},
		},
	}
	file := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "heat-1995-file", ResourceVersion: "7"},
		Spec: catalogv1.MediaFileSpec{
			Path: "/data/media/movies/Heat (1995)/Heat (1995).mp4", SizeBytes: 9 << 30, ReleaseGroup: "GRP", Languages: []string{"en"},
			Quality: commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080}, Revision: commonv1.Revision{Version: 2},
			ImportedFrom: &catalogv1.ImportSource{DownloadRef: "heat-grab"},
		},
		Status: catalogv1.MediaFileStatus{
			ProbedAt: &probed,
			MediaInfo: &commonv1.MediaInfo{
				Container: "mp4", VideoCodec: "hevc", Width: 1920, Height: 800, Hdr: commonv1.HdrFormatNone, RuntimeMillis: 10_200_000,
				Audio:     []commonv1.AudioStream{{Codec: "eac3", Language: "en", Channels: 6, Default: true}},
				Subtitles: []commonv1.SubtitleStream{{Codec: "mov_text", Language: "en", Forced: true}},
			},
			Transcode: &catalogv1.TranscodeState{Phase: catalogv1.TranscodePhaseSucceeded, Profile: "hevc-small", Attempts: 1, Compliant: true},
		},
	}

	got := Movie(m, []*catalogv1.MediaFile{file})

	assert.Equal(t, "heat-1995", got.GetId())
	assert.Equal(t, int64(949), got.GetTmdbId())
	assert.True(t, got.GetMonitored())
	assert.Equal(t, pb.MinimumAvailability_MINIMUM_AVAILABILITY_RELEASED, got.GetMinimumAvailability())
	assert.Equal(t, []string{"hd", "movies", "patient", "", "Heat (1995)", "US"},
		[]string{got.GetQualityProfile(), got.GetRootFolder(), got.GetDelayProfile(), got.GetTranscodeProfile(), got.GetFolder(), got.GetRegion()})
	assert.Equal(t, "41", got.GetVersion())
	assert.Equal(t, timestamppb.New(added.Time), got.GetCreatedAt())
	// What the provider said, flat.
	assert.Equal(t, "Heat", got.GetTitle())
	assert.Equal(t, int32(1995), got.GetYear())
	assert.Equal(t, "released", got.GetReleaseStatus())
	assert.Equal(t, "tt0113277", got.GetExternalIds()["imdb"])
	require.Len(t, got.GetImages(), 1)
	assert.Equal(t, "poster", got.GetImages()[0].GetType())
	// Where it stands.
	st := got.GetState()
	assert.Equal(t, pb.MoviePhase_MOVIE_PHASE_IMPORTED, st.GetPhase())
	assert.True(t, st.GetHasFile() && st.GetAvailable() && st.GetCutoffMet())
	assert.Equal(t, "Bluray-1080p", st.GetFileQuality().GetName())
	assert.True(t, st.GetDeleteRequested())
	assert.Equal(t, "the folder is not empty", st.GetDeleteError())
	require.Len(t, st.GetDownloads(), 1)
	assert.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_IMPORTED, st.GetDownloads()[0].GetPhase())
	assert.Equal(t, "Heat.1995.1080p.BluRay", st.GetDownloads()[0].GetTitle())
	// Its file, and what was read from it.
	require.Len(t, got.GetFiles(), 1)
	f := got.GetFiles()[0]
	assert.Equal(t, "heat-1995-file", f.GetId())
	assert.Equal(t, int64(9<<30), f.GetSizeBytes())
	assert.Equal(t, int32(2), f.GetRevision())
	assert.Equal(t, "heat-grab", f.GetDownload())
	assert.Equal(t, "hevc", f.GetMediaInfo().GetVideoCodec())
	assert.Equal(t, int32(6), f.GetMediaInfo().GetAudio()[0].GetChannels())
	assert.True(t, f.GetMediaInfo().GetSubtitles()[0].GetForced())
	assert.Equal(t, pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED, f.GetTranscode().GetPhase())
	assert.Equal(t, timestamppb.New(probed.Time), f.GetProbedAt())

	// A Movie with neither metadata nor a file is still a message.
	bare := Movie(&catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "new"}, Spec: catalogv1.MovieSpec{TmdbID: 1}}, nil)
	assert.Empty(t, bare.GetTitle())
	assert.Empty(t, bare.GetFiles())
	assert.Equal(t, pb.MoviePhase_MOVIE_PHASE_UNSPECIFIED, bare.GetState().GetPhase())
}

// A new Movie is made from what a person sets, each field its spec leaf;
// one that carries what only a provider or a controller writes is refused.
func TestANewMovieCarriesOnlyWhatAPersonSets(t *testing.T) {
	m, err := NewMovie(&pb.Movie{
		TmdbId: 949, Monitored: true, MinimumAvailability: pb.MinimumAvailability_MINIMUM_AVAILABILITY_IN_CINEMAS,
		QualityProfile: "hd", RootFolder: "movies", SubtitleProfile: "english", Tags: []string{"crime"}, Title: "Heat",
	}, "media", "heat-1995")
	require.NoError(t, err)
	assert.Equal(t, "heat-1995", m.Name)
	assert.Equal(t, "media", m.Namespace)
	assert.Equal(t, catalogv1.MovieSpec{
		TmdbID: 949, Monitored: ptr.To(true), MinimumAvailability: catalogv1.MinimumAvailabilityInCinemas,
		QualityProfileRef: "hd", RootFolderRef: "movies", SubtitleProfileRef: ptr.To("english"), Tags: []string{"crime"},
	}, m.Spec)
	assert.Equal(t, catalogv1.MovieStatus{}, m.Status)

	for name, p := range map[string]*pb.Movie{
		"a state":       {TmdbId: 949, State: &pb.MovieState{HasFile: true}},
		"a file":        {TmdbId: 949, Files: []*pb.MediaFile{{Id: "x"}}},
		"a year":        {TmdbId: 949, Year: 1995},
		"a version":     {TmdbId: 949, Version: "3"},
		"no TMDB id":    {QualityProfile: "hd"},
		"external ids":  {TmdbId: 949, ExternalIds: map[string]string{"imdb": "tt1"}},
		"a create time": {TmdbId: 949, CreatedAt: timestamppb.Now()},
	} {
		_, err := NewMovie(p, "media", "x")
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}
}

// An update is a merge patch of the spec leaves its mask names and nothing
// else: an optional setting set to nothing is cleared, a required one may
// not be, a field no person sets is refused, and the version the Movie was
// read at rides along.
func TestAnUpdateIsAPatchOfTheSpecLeavesItsMaskNames(t *testing.T) {
	p := &pb.Movie{
		Id: "heat-1995", Monitored: false, QualityProfile: "uhd", DelayProfile: "", Tags: []string{"a", "b"},
		MinimumAvailability: pb.MinimumAvailability_MINIMUM_AVAILABILITY_RELEASED, Version: "41",
		// Not in the mask: left as they are.
		RootFolder: "elsewhere", Region: "GB",
	}
	patch, err := MoviePatch(p, []string{"monitored", "quality_profile", "delay_profile", "tags", "minimum_availability"})
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(patch, &got))
	assert.Equal(t, map[string]any{
		"metadata": map[string]any{"resourceVersion": "41"},
		"spec": map[string]any{
			"monitored": false, "qualityProfileRef": "uhd", "delayProfileRef": nil, "tags": []any{"a", "b"}, "minimumAvailability": "released",
		},
	}, got)

	for name, tc := range map[string]struct {
		p    *pb.Movie
		mask []string
	}{
		"no mask":                    {p, nil},
		"an output field":            {p, []string{"title"}},
		"the TMDB id":                {p, []string{"tmdb_id"}},
		"a required setting cleared": {&pb.Movie{Id: "x"}, []string{"quality_profile"}},
		"no availability":            {&pb.Movie{Id: "x"}, []string{"minimum_availability"}},
	} {
		_, err := MoviePatch(tc.p, tc.mask)
		assert.True(t, apierrors.IsBadRequest(err), "%s: %v", name, err)
	}
}

// Every value of an enum on the wire stands for one a controller writes,
// and none is missing: a phase added to a kind without its enum would read
// as unspecified.
func TestEveryEnumValueHasItsName(t *testing.T) {
	assert.Len(t, moviePhases, len(pb.MoviePhase_name)-1)
	assert.Len(t, minimumAvailabilities, len(pb.MinimumAvailability_name)-1)
	assert.Len(t, transcodePhases, len(pb.TranscodePhase_name)-1)
	assert.Len(t, downloadPhases, len(pb.DownloadPhase_name)-1)
	seen := map[pb.MoviePhase]bool{}
	for name, v := range moviePhases {
		assert.NotEqual(t, pb.MoviePhase_MOVIE_PHASE_UNSPECIFIED, v, name)
		assert.False(t, seen[v], "%s shares its enum", name)
		seen[v] = true
		assert.Equal(t, string(name), MoviePhaseName(v))
	}
	assert.Empty(t, MoviePhaseName(pb.MoviePhase_MOVIE_PHASE_UNSPECIFIED))
}

// The requests a person makes of an item are the annotations its
// controllers read.
func TestARequestIsTheAnnotationItsControllerReads(t *testing.T) {
	patch, err := DeletePatch(true, true)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"annotations":{"catalog.clustarr.io/delete":"files","catalog.clustarr.io/delete-add-exclusion":"true","catalog.clustarr.io/delete-error":null}}}`, string(patch))
	patch, err = DeletePatch(false, false)
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"annotations":{"catalog.clustarr.io/delete":"records","catalog.clustarr.io/delete-add-exclusion":null,"catalog.clustarr.io/delete-error":null}}}`, string(patch))
	patch, err = RefreshPatch(time.Unix(1796200000, 0))
	require.NoError(t, err)
	assert.JSONEq(t, `{"metadata":{"annotations":{"clustarr.io/refresh-metadata":"1796200000"}}}`, string(patch))
}
