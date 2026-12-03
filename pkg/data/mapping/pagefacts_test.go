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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestAnItemsMessageCarriesWhatItsPageDraws (ADR-0028, the design's §6):
// the ui draws an item's page from its message and nothing else, so the
// message says what the page shows that is no setting and no metadata --
// the uid its artwork is served under and each image's digest, the
// download in hand and the grab waiting out its delay, and the removal
// asked for as the Delete dialog words it.
func TestAnItemsMessageCarriesWhatItsPageDraws(t *testing.T) {
	album := &catalogv1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "dsotm", UID: "uid-1", Annotations: map[string]string{
			catalogv1.AnnotationDelete: catalogv1.DeleteFiles, catalogv1.AnnotationDeleteAddExclusion: "true",
			catalogv1.AnnotationDeleteError: "the folder is not empty",
		}},
		Status: catalogv1.AlbumStatus{
			ActiveDownloadRef: ptr.To("e1"), PendingGrab: &catalogv1.PendingGrab{},
			Artwork: []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypePoster, Source: catalogv1.ArtworkSourceProvider, Digest: "sha256:abc", SizeBytes: 9}},
		},
	}
	msg := Albums.Message(album)
	assert.Equal(t, "uid-1", msg.GetUid())
	st := msg.GetState()
	require.Len(t, st.GetArtwork(), 1)
	assert.Equal(t, "poster", st.GetArtwork()[0].GetType())
	assert.Equal(t, "sha256:abc", st.GetArtwork()[0].GetDigest())
	assert.Equal(t, "e1", st.GetActiveDownload())
	assert.True(t, st.GetGrabPending())
	assert.True(t, st.GetDeleteRequested())
	assert.True(t, st.GetDeleteFiles())
	assert.True(t, st.GetDeleteAddExclusion())
	assert.Equal(t, "the folder is not empty", st.GetDeleteError())

	// A removal of the records alone, and an item nothing is asked of.
	album.Annotations = map[string]string{catalogv1.AnnotationDelete: catalogv1.DeleteRecords}
	album.Status.ActiveDownloadRef, album.Status.PendingGrab = nil, nil
	st = Albums.Message(album).GetState()
	assert.True(t, st.GetDeleteRequested())
	assert.False(t, st.GetDeleteFiles())
	assert.False(t, st.GetDeleteAddExclusion())
	assert.Nil(t, st.ActiveDownload)
	assert.False(t, st.GetGrabPending())
	plain := Artists.Message(&catalogv1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: "pink-floyd", UID: "uid-2"},
		Status:     catalogv1.ArtistStatus{Artwork: []catalogv1.ArtworkEntry{{Type: catalogv1.ImageTypeFanart, Digest: "sha256:def"}}},
	})
	assert.Equal(t, "uid-2", plain.GetUid())
	assert.Equal(t, "fanart", plain.GetState().GetArtwork()[0].GetType())
	assert.False(t, plain.GetState().GetDeleteRequested())
}

// A file's message carries what the Files table draws of it: the languages
// of its audio as the probe read them (none unless every track says its
// own), a book's pages, an audio track's sample rate and bit depth, and
// its marked segments or why it has none.
func TestAFilesMessageCarriesWhatTheFilesTableDraws(t *testing.T) {
	mf := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "f1"},
		Spec:       catalogv1.MediaFileSpec{Path: "/data/a.flac", Languages: []string{"English"}},
		Status: catalogv1.MediaFileStatus{
			MediaInfo: &commonv1.MediaInfo{PageCount: 212, Audio: []commonv1.AudioStream{
				{Codec: "flac", Language: "eng", SampleRateHz: 96000, BitDepth: 24}, {Codec: "ac3", Language: "fre"},
			}},
			Markers: &catalogv1.FileMarkers{Result: catalogv1.MarkersFound, Segments: []catalogv1.MarkerSegment{
				{Kind: catalogv1.MarkerIntro, StartMs: 1000, EndMs: 61000, Source: catalogv1.SegmentSourceChapters},
			}},
		},
	}
	msg := MediaFile(mf)
	assert.Equal(t, []string{"en", "fr"}, msg.GetAudioLanguages())
	assert.Equal(t, int32(212), msg.GetMediaInfo().GetPageCount())
	assert.Equal(t, int32(96000), msg.GetMediaInfo().GetAudio()[0].GetSampleRateHz())
	assert.Equal(t, int32(24), msg.GetMediaInfo().GetAudio()[0].GetBitDepth())
	require.Len(t, msg.GetMarkers().GetSegments(), 1)
	seg := msg.GetMarkers().GetSegments()[0]
	assert.Equal(t, "intro", seg.GetKind())
	assert.Equal(t, int64(61000), seg.GetEndMs())
	assert.Equal(t, "chapters", seg.GetSource())
	assert.Equal(t, "Found", msg.GetMarkers().GetResult())

	// One track that does not say its language makes them all unknown.
	mf.Status.MediaInfo.Audio[1].Language = "und"
	mf.Status.Markers = &catalogv1.FileMarkers{Result: catalogv1.MarkersNotFound, Analysis: &catalogv1.SegmentAnalysis{Result: catalogv1.MarkersNotFound}}
	msg = MediaFile(mf)
	assert.Empty(t, msg.GetAudioLanguages())
	assert.Equal(t, "NotFound", msg.GetMarkers().GetAnalysisResult())
	assert.Nil(t, MediaFile(&catalogv1.MediaFile{}).GetMarkers())
}

// A file's transcode names the profile its result was made by, and a block
// written before phases were reads as succeeded; a subtitle says when it
// was downloaded.
func TestAFileSaysWhenItsTranscodeAndSubtitlesSettled(t *testing.T) {
	at := metav1.NewTime(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
	mf := &catalogv1.MediaFile{ObjectMeta: metav1.ObjectMeta{Name: "heat-a"}}
	mf.Status.Transcode = &catalogv1.TranscodeState{ProfileTag: "hevc@abc"}
	mf.Status.Subtitles = &catalogv1.SubtitlesStatus{Items: []catalogv1.SubtitleItemStatus{{LangKey: "en", DownloadedAt: &at}}}
	got := MediaFile(mf)
	assert.Equal(t, pb.TranscodePhase_TRANSCODE_PHASE_SUCCEEDED, got.GetTranscode().GetPhase())
	assert.Equal(t, "hevc@abc", got.GetTranscode().GetProfileTag())
	assert.Equal(t, at.Time, got.GetSubtitles().GetItems()[0].GetDownloadedAt().AsTime())

	mf.Status.Transcode = &catalogv1.TranscodeState{}
	assert.Equal(t, pb.TranscodePhase_TRANSCODE_PHASE_UNSPECIFIED, MediaFile(mf).GetTranscode().GetPhase(), "a block with neither is no result")
	mf.Status.Transcode = &catalogv1.TranscodeState{Phase: catalogv1.TranscodePhaseFailed, ProfileTag: "hevc@abc"}
	assert.Equal(t, pb.TranscodePhase_TRANSCODE_PHASE_FAILED, MediaFile(mf).GetTranscode().GetPhase(), "a written phase stands")
}

// A file carries what the activity summaries read of it: its uid, when it
// was made, the probe it was read by, when its transcode was planned and
// on what class, when its markers were fetched and analysed, and when each
// subtitle's fetch was asked and last tried.
func TestAFileCarriesWhatActivityReadsOfIt(t *testing.T) {
	at := func(d int) metav1.Time { return metav1.NewTime(time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC)) }
	planned, tried := at(2), at(3)
	mf := &catalogv1.MediaFile{ObjectMeta: metav1.ObjectMeta{Name: "heat-a", UID: "u-heat-a", CreationTimestamp: at(1)}}
	mf.Status.ProbeHash = "p1"
	mf.Status.Transcode = &catalogv1.TranscodeState{Phase: catalogv1.TranscodePhaseQueued, PlannedAt: &planned, Class: catalogv1.TranscodeClassCPU}
	mf.Status.Markers = &catalogv1.FileMarkers{FetchedAt: at(4), Analysis: &catalogv1.SegmentAnalysis{AnalyzedAt: at(5), Message: "no audio"}}
	mf.Status.Subtitles = &catalogv1.SubtitlesStatus{Items: []catalogv1.SubtitleItemStatus{{
		LangKey: "en", Attempts: commonv1.Attempts{Latest: &tried}, Dispatch: &catalogv1.Dispatch{DispatchedAt: at(6)},
	}}}
	got := MediaFile(mf)
	assert.Equal(t, "u-heat-a", got.GetUid())
	assert.Equal(t, at(1).Time, got.GetCreatedAt().AsTime())
	assert.Equal(t, "p1", got.GetProbeHash())
	assert.Equal(t, planned.Time, got.GetTranscode().GetPlannedAt().AsTime())
	assert.Equal(t, "cpu", got.GetTranscode().GetClass())
	assert.Equal(t, at(4).Time, got.GetMarkers().GetFetchedAt().AsTime())
	assert.Equal(t, at(5).Time, got.GetMarkers().GetAnalyzedAt().AsTime())
	assert.Equal(t, "no audio", got.GetMarkers().GetAnalysisMessage())
	item := got.GetSubtitles().GetItems()[0]
	assert.Equal(t, tried.Time, item.GetLastAttemptAt().AsTime())
	assert.Equal(t, at(6).Time, item.GetDispatchedAt().AsTime())
}
