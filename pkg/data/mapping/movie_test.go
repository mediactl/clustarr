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
	"google.golang.org/protobuf/types/known/timestamppb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

// A Movie maps to one message that is the film, not its manifest: its own
// fields what a person set, its metadata what the provider said, its state
// what the controllers wrote; and its file to what was read from it.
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
			Source: &commonv1.AddSource{ImportListRef: "home-watchlists", RequestedBy: []string{"Robin", "Sam"}},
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

	m.UID = "uid-heat"
	m.Status.Artwork = []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypePoster, Digest: "sha256:heat"}}
	m.Status.PendingGrab = &catalogv1.PendingGrab{}
	got := Movies.Message(m)

	assert.Equal(t, "heat-1995", got.GetId())
	assert.Equal(t, int64(949), got.GetTmdbId())
	assert.True(t, got.GetMonitored())
	assert.Equal(t, pb.MinimumAvailability_MINIMUM_AVAILABILITY_RELEASED, got.GetMinimumAvailability())
	assert.Equal(t, []string{"hd", "movies", "patient", "", "Heat (1995)", "US"},
		[]string{got.GetQualityProfile(), got.GetRootFolder(), got.GetDelayProfile(), got.GetTranscodeProfile(), got.GetFolder(), got.GetRegion()})
	assert.Equal(t, "41", got.GetVersion())
	assert.True(t, added.Time.Equal(got.GetCreatedAt().AsTime()))
	assert.Equal(t, "uid-heat", got.GetUid())
	assert.Nil(t, got.TranscodeProfile, "a setting no one set is not set")
	assert.Equal(t, "home-watchlists", got.GetSource().GetImportList())
	assert.Equal(t, []string{"Robin", "Sam"}, got.GetSource().GetRequestedBy(), "who asked, for a list of a Plex Home's members")
	// What the provider said.
	md := got.GetMetadata()
	assert.Equal(t, "Heat", md.GetTitle())
	assert.Equal(t, int32(1995), md.GetYear())
	assert.Equal(t, "released", md.GetStatus())
	assert.Equal(t, "tt0113277", md.GetExternalIds()["imdb"])
	require.Len(t, md.GetImages(), 1)
	assert.Equal(t, "poster", md.GetImages()[0].GetType())
	// Where it stands.
	st := got.GetState()
	assert.Equal(t, pb.MoviePhase_MOVIE_PHASE_IMPORTED, st.GetPhase())
	assert.True(t, st.GetHasFile() && st.GetAvailable() && st.GetCutoffMet())
	assert.Equal(t, "Bluray-1080p", st.GetFileQuality().GetName())
	assert.True(t, st.GetDeleteRequested())
	assert.True(t, st.GetDeleteFiles())
	assert.Equal(t, "the folder is not empty", st.GetDeleteError())
	assert.True(t, st.GetGrabPending(), "a release waits out its delay")
	require.Len(t, st.GetArtwork(), 1)
	assert.Equal(t, "sha256:heat", st.GetArtwork()[0].GetDigest())
	require.Len(t, st.GetDownloads(), 1)
	assert.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_IMPORTED, st.GetDownloads()[0].GetPhase())
	assert.Equal(t, "Heat.1995.1080p.BluRay", st.GetDownloads()[0].GetTitle())
	// Its file, which the service joins to it, and what was read from it.
	assert.Empty(t, got.GetFiles())
	f := MediaFile(file)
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
	bare := Movies.Message(&catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "new"}, Spec: catalogv1.MovieSpec{TmdbID: 1}})
	assert.Empty(t, bare.GetMetadata().GetTitle())
	assert.Nil(t, bare.Monitored, "one that says nothing of its monitoring is monitored by the default")
	assert.Empty(t, bare.GetFiles())
	assert.Equal(t, pb.MoviePhase_MOVIE_PHASE_UNSPECIFIED, bare.GetState().GetPhase())
}

// A new Movie is made from what a person sets, each setting its spec
// leaf, under the name made of its title and its TMDB id; what a message
// carries that only a provider or a controller writes makes nothing.
func TestANewMovieCarriesOnlyWhatAPersonSets(t *testing.T) {
	msg := &pb.Movie{
		TmdbId: 949, Monitored: ptr.To(false), MinimumAvailability: pb.MinimumAvailability_MINIMUM_AVAILABILITY_IN_CINEMAS,
		QualityProfile: "hd", RootFolder: "movies", DelayProfile: ptr.To("patient"), Tags: []string{"crime"},
		ImageSet: "none", Artwork: []*pb.ArtworkOverride{{Type: "poster", Url: "https://img/own.jpg"}},
		AddOptions: &pb.MovieAddOptions{Monitor: "movieOnly"},
		Metadata:   &pb.MovieMetadata{Title: "Heat", Year: 1995},
		State:      &pb.MovieState{Phase: pb.MoviePhase_MOVIE_PHASE_IMPORTED, HasFile: true},
	}
	name, err := MovieName(msg)
	require.NoError(t, err)
	assert.Equal(t, names.Movie("Heat", 949), name)
	m, err := Movies.Named(msg, "media", name)
	require.NoError(t, err)
	assert.Equal(t, catalogv1.MovieSpec{
		TmdbID: 949, Monitored: ptr.To(false), MinimumAvailability: catalogv1.MinimumAvailabilityInCinemas,
		QualityProfileRef: "hd", RootFolderRef: "movies", DelayProfileRef: ptr.To("patient"), Tags: []string{"crime"},
		ImageSet: catalogv1.ImageSetNone, Artwork: []catalogv1.ArtworkOverride{{Type: catalogv1.ImageTypePoster, URL: "https://img/own.jpg"}},
		AddOptions: catalogv1.MovieAddOptions{Monitor: catalogv1.MovieMonitorMovieOnly},
	}, m.Spec)
	assert.Equal(t, catalogv1.MovieStatus{}, m.Status, "its metadata and its state are no one's to set")
	assert.Equal(t, "media", m.Namespace)

	_, err = MovieName(&pb.Movie{Metadata: &pb.MovieMetadata{Title: "Heat"}})
	assert.True(t, apierrors.IsBadRequest(err), "a movie is added by its TMDB id: %v", err)
	_, err = MovieName(&pb.Movie{TmdbId: 949})
	assert.True(t, apierrors.IsBadRequest(err), "a title to name it by: %v", err)
}

// An update sets the settings its mask names and keeps every other; with
// no mask it sets them all, a setting the message leaves unset cleared.
func TestAnUpdateSetsTheSettingsItsMaskNames(t *testing.T) {
	stored := func() *catalogv1.Movie {
		return &catalogv1.Movie{Spec: catalogv1.MovieSpec{
			TmdbID: 949, Monitored: ptr.To(true), QualityProfileRef: "hd", RootFolderRef: "movies",
			DelayProfileRef: ptr.To("patient"), Tags: []string{"crime"},
		}}
	}
	msg := &pb.Movie{TmdbId: 949, Monitored: ptr.To(false), QualityProfile: "uhd", RootFolder: "movies"}
	m := stored()
	require.NoError(t, Movies.ApplyMasked(msg, m, []string{"monitored", "quality_profile"}))
	assert.Equal(t, ptr.To(false), m.Spec.Monitored)
	assert.Equal(t, "uhd", m.Spec.QualityProfileRef)
	assert.Equal(t, ptr.To("patient"), m.Spec.DelayProfileRef, "what the mask does not name is kept")
	assert.Equal(t, []string{"crime"}, m.Spec.Tags)

	m = stored()
	require.NoError(t, Movies.ApplyMasked(msg, m, []string{"delay_profile", "tags"}))
	assert.Nil(t, m.Spec.DelayProfileRef, "named and unset, it is cleared")
	assert.Empty(t, m.Spec.Tags)
	assert.Equal(t, ptr.To(true), m.Spec.Monitored)

	m = stored()
	require.NoError(t, Movies.Apply(msg, m))
	assert.Equal(t, catalogv1.MovieSpec{TmdbID: 949, Monitored: ptr.To(false), QualityProfileRef: "uhd", RootFolderRef: "movies"}, m.Spec)
	assert.Error(t, Movies.ApplyMasked(msg, stored(), []string{"title"}), "what is no setting is not named")
}

// Every value of an enum on the wire stands for one a controller writes,
// and none is missing: a phase added to a kind without its enum would read
// as unspecified.
func TestEveryEnumValueHasItsName(t *testing.T) {
	assert.Len(t, moviePhases, len(pb.MoviePhase_name)-1)
	assert.Len(t, minimumAvailabilities, len(pb.MinimumAvailability_name)-1)
	assert.Len(t, transcodePhases, len(pb.TranscodePhase_name)-1)
	assert.Len(t, downloadPhases, len(pb.DownloadPhase_name)-1)
	assert.Len(t, importPhases, len(pb.ImportPhase_name)-1)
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

// An item carries its generation and each condition the generation it
// reports on, so a reader can tell a current condition from one left over
// from an earlier generation.
func TestAnItemCarriesItsGenerationAndWhatItsConditionsReportOn(t *testing.T) {
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Generation: 3},
		Status: catalogv1.MovieStatus{Conditions: []metav1.Condition{
			{Type: catalogv1.MovieConditionMetadataReady, Status: metav1.ConditionTrue, ObservedGeneration: 2},
		}},
	}
	msg := Movies.Message(m)
	assert.EqualValues(t, 3, msg.GetGeneration())
	require.Len(t, msg.GetState().GetConditions(), 1)
	assert.EqualValues(t, 2, msg.GetState().GetConditions()[0].GetObservedGeneration())

	al := &catalogv1.Album{ObjectMeta: metav1.ObjectMeta{Name: "ok-computer", Generation: 5}}
	assert.EqualValues(t, 5, Albums.Message(al).GetGeneration())
}

// A movie, an episode, a book and an issue say the file they name as their
// own.
func TestAnItemSaysTheFileItNames(t *testing.T) {
	file := "heat-a"
	m := &catalogv1.Movie{ObjectMeta: metav1.ObjectMeta{Name: "heat"}}
	m.Status.FileRef = &file
	assert.Equal(t, "heat-a", Movies.Message(m).GetState().GetFile())
	e := &catalogv1.Episode{ObjectMeta: metav1.ObjectMeta{Name: "wire-s01e01"}}
	e.Status.FileRef = &file
	assert.Equal(t, "heat-a", Episodes.Message(e).GetState().GetFile())
	b := &catalogv1.Book{ObjectMeta: metav1.ObjectMeta{Name: "dune"}}
	b.Status.FileRef = &file
	assert.Equal(t, "heat-a", Books.Message(b).GetState().GetFile())
	i := &catalogv1.Issue{ObjectMeta: metav1.ObjectMeta{Name: "saga-1"}}
	i.Status.FileRef = &file
	assert.Equal(t, "heat-a", Issues.Message(i).GetState().GetFile())
	assert.Nil(t, Movies.Message(&catalogv1.Movie{}).GetState().File, "none named")
}

// An album's track says the file that holds it, and an audiobook the files
// of its parts in the order they play.
func TestTracksAndPartsSayTheirFiles(t *testing.T) {
	file := "ok-computer-01"
	al := &catalogv1.Album{ObjectMeta: metav1.ObjectMeta{Name: "ok-computer"}}
	al.Status.Tracks = []catalogv1.Track{{Number: 1, Title: "Airbag", FileRef: &file}, {Number: 2, Title: "Paranoid Android"}}
	tracks := Albums.Message(al).GetTracks()
	require.Len(t, tracks, 2)
	assert.Equal(t, "ok-computer-01", tracks[0].GetFile())
	assert.Nil(t, tracks[1].File, "a track no file holds names none")

	ab := &catalogv1.Audiobook{ObjectMeta: metav1.ObjectMeta{Name: "dune"}}
	ab.Status.FileRefs = []string{"dune-part-1", "dune-part-2"}
	assert.Equal(t, []string{"dune-part-1", "dune-part-2"}, Audiobooks.Message(ab).GetState().GetFiles())
}
