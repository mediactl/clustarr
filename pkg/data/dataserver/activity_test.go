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

package dataserver_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The dashboard's and the Activity pages' lists are the service's (the
// stateless ui design, 2026-12-03, phase 2): it picks each state's files and
// grabs where they are, orders them -- what runs or waits the
// longest-waiting first, what ended the newest first -- and answers a page
// of each with its total.

func at(minute int) *metav1.Time {
	t := metav1.NewTime(time.Date(2026, 12, 1, 12, minute, 0, 0, time.UTC))
	return &t
}

// file makes a file of item (a movie or an episode) and sets its status.
func (r *rig) file(name string, kind commonv1.MediaKind, item string, set func(*catalogv1.MediaFile)) {
	r.t.Helper()
	mf := &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: kind, Name: item}, Path: "/data/media/" + name + ".mkv", SizeBytes: 1 << 30,
			Quality: commonv1.Quality{Name: "Bluray-1080p", Source: commonv1.SourceBluray, Resolution: 1080},
		},
	}
	require.NoError(r.t, r.api.Create(r.t.Context(), mf))
	r.status(mf, func() { set(mf) })
}

func (r *rig) activity(lists ...*pb.ActivityPageRequest) *pb.ListActivityResponse {
	r.t.Helper()
	resp, err := r.c.Activity.ListActivity(r.t.Context(), &pb.ListActivityRequest{Lists: lists})
	require.NoError(r.t, err)
	return resp
}

func page(list pb.ActivityList, offset, limit int32) *pb.ActivityPageRequest {
	return &pb.ActivityPageRequest{List: list, Offset: offset, Limit: limit}
}

func fileNames(rows []*pb.FileActivity) []string {
	out := []string{}
	for _, f := range rows {
		out = append(out, f.GetFile())
	}
	return out
}

func TestTheActivityListsAreTheServices(t *testing.T) {
	r := newRig(t, true, "", "")
	transcode := func(phase catalogv1.TranscodePhase, started, finished *metav1.Time) func(*catalogv1.MediaFile) {
		return func(mf *catalogv1.MediaFile) {
			mf.Status.Transcode = &catalogv1.TranscodeState{Phase: phase, Profile: "hevc", PlannedAt: at(0), StartedAt: started, FinishedAt: finished}
		}
	}
	r.file("late", commonv1.MediaKindMovie, "late", transcode(catalogv1.TranscodePhaseRunning, at(9), nil))
	r.file("early", commonv1.MediaKindMovie, "early", transcode(catalogv1.TranscodePhaseRunning, at(3), nil))
	r.file("middle", commonv1.MediaKindMovie, "middle", transcode(catalogv1.TranscodePhaseSwapping, at(5), nil))
	r.file("broke-first", commonv1.MediaKindMovie, "broke-first", transcode(catalogv1.TranscodePhaseFailed, at(1), at(2)))
	r.file("broke-last", commonv1.MediaKindMovie, "broke-last", transcode(catalogv1.TranscodePhaseFailed, at(1), at(8)))
	r.file("done", commonv1.MediaKindMovie, "done", transcode(catalogv1.TranscodePhaseSucceeded, at(1), at(2)))

	// What runs, the longest-running first, a page at a time; what failed,
	// the newest first; what succeeded, counted.
	resp := r.activity(
		page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING, 1, 5),
		page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED, 0, 5),
		page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING, 0, 5),
	)
	require.Len(t, resp.GetLists(), 3)
	running := resp.GetLists()[0]
	assert.EqualValues(t, 3, running.GetTotal())
	var names []string
	for _, row := range running.GetTranscodes() {
		names = append(names, row.GetFile())
	}
	assert.Equal(t, []string{"middle", "late"}, names, "after the first, by when each started")
	assert.Equal(t, "Swapping", running.GetTranscodes()[0].GetPhase())
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_MOVIE, running.GetTranscodes()[0].GetItemKind())
	assert.Equal(t, "middle.mkv", running.GetTranscodes()[0].GetName())
	failed := resp.GetLists()[1]
	require.Len(t, failed.GetTranscodes(), 2)
	assert.Equal(t, "broke-last", failed.GetTranscodes()[0].GetFile(), "the newest failure first")
	assert.Zero(t, resp.GetLists()[2].GetTotal())
	assert.EqualValues(t, 1, resp.GetTranscodesSucceeded())

	// Subtitles: a wanted file whose fetch failed is a failure, the rest by
	// their phase.
	subs := func(phase catalogv1.SubtitlesPhase, items ...catalogv1.SubtitleItemStatus) func(*catalogv1.MediaFile) {
		return func(mf *catalogv1.MediaFile) {
			mf.Status.Subtitles = &catalogv1.SubtitlesStatus{Phase: phase, Items: items}
		}
	}
	r.file("subs-wanted", commonv1.MediaKindMovie, "w", subs(catalogv1.SubtitlesPhaseWanted,
		catalogv1.SubtitleItemStatus{LangKey: "en", State: catalogv1.SubtitleStatePending, NextSearchAt: at(30)}))
	r.file("subs-failing", commonv1.MediaKindMovie, "f", subs(catalogv1.SubtitlesPhaseWanted,
		catalogv1.SubtitleItemStatus{LangKey: "fr", State: catalogv1.SubtitleStateFailed, LastError: "no provider answered"}))
	r.file("subs-done", commonv1.MediaKindMovie, "d", subs(catalogv1.SubtitlesPhaseSatisfied,
		catalogv1.SubtitleItemStatus{LangKey: "en", State: catalogv1.SubtitleStateDownloaded, Provider: "opensubtitles", DownloadedAt: at(4)}))
	resp = r.activity(
		page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED, 0, 10),
		page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED, 0, 10),
		page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED, 0, 10),
	)
	assert.Equal(t, []string{"subs-wanted"}, fileNames(resp.GetLists()[0].GetFiles()))
	require.Equal(t, []string{"subs-failing"}, fileNames(resp.GetLists()[1].GetFiles()))
	assert.Equal(t, "Failed", resp.GetLists()[1].GetFiles()[0].GetState())
	assert.Equal(t, "fr: no provider answered", resp.GetLists()[1].GetFiles()[0].GetMessage())
	require.Equal(t, []string{"subs-done"}, fileNames(resp.GetLists()[2].GetFiles()))
	assert.Equal(t, "English from opensubtitles", resp.GetLists()[2].GetFiles()[0].GetDetail())

	// Markers: a probed video file not looked at yet is pending; one with
	// segments, found; an album's file, or an unprobed one, is in no list.
	r.file("ep-pending", commonv1.MediaKindEpisode, "wire-s01e01", func(mf *catalogv1.MediaFile) { mf.Status.ProbeHash = "p1" })
	r.file("ep-found", commonv1.MediaKindEpisode, "wire-s01e02", func(mf *catalogv1.MediaFile) {
		mf.Status.ProbeHash = "p2"
		mf.Status.Markers = &catalogv1.FileMarkers{FetchedAt: *at(6), Segments: []catalogv1.MarkerSegment{{Kind: "intro", StartMs: 0, EndMs: 61_000}}}
	})
	r.file("ep-unprobed", commonv1.MediaKindEpisode, "wire-s01e03", func(mf *catalogv1.MediaFile) {})
	r.file("track", commonv1.MediaKindAlbum, "kind-of-blue", func(mf *catalogv1.MediaFile) { mf.Status.ProbeHash = "p3" })
	resp = r.activity(
		page(pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING, 0, 10),
		page(pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND, 0, 10),
	)
	pending := fileNames(resp.GetLists()[0].GetFiles())
	assert.Contains(t, pending, "ep-pending")
	assert.NotContains(t, pending, "ep-unprobed")
	assert.NotContains(t, pending, "track")
	require.Equal(t, []string{"ep-found"}, fileNames(resp.GetLists()[1].GetFiles()))
	assert.Equal(t, "intro 0:00-1:01 (theintrodb)", resp.GetLists()[1].GetFiles()[0].GetDetail())

	_, err := r.c.Activity.ListActivity(t.Context(), &pb.ListActivityRequest{Lists: []*pb.ActivityPageRequest{{List: 99}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

func TestTheGrabListsReadEveryItemsGrabs(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	grab := func(id string, phase commonv1.DownloadPhase, minute int, episodes ...catalogv1.EpisodeNumber) catalogv1.DownloadEntry {
		// A row holds the schema's rules: the package's valid entry, moved to the minute.
		g := grab(id, id, phase)
		g.UID, g.GrabbedAt, g.Episodes = id+"-uid", *at(minute), episodes
		return g
	}
	movie := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "heat", Namespace: ns},
		Spec:       catalogv1.MovieSpec{TmdbID: 949, QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(t, r.api.Create(ctx, movie))
	r.status(movie, func() {
		movie.Status.Downloads = []catalogv1.DownloadEntry{grab("heat-old", commonv1.DownloadPhaseImported, 1), grab("heat-new", commonv1.DownloadPhaseDownloading, 7)}
	})
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "wire", Namespace: ns},
		Spec:       catalogv1.SeriesSpec{TvdbID: 79126, QualityProfileRef: "hd", RootFolderRef: "tv"},
	}
	require.NoError(t, r.api.Create(ctx, series))
	r.status(series, func() {
		series.Status.Downloads = []catalogv1.DownloadEntry{grab("wire-pack", commonv1.DownloadPhaseDownloading, 2, catalogv1.EpisodeNumber{Season: 1, Number: 2})}
	})
	for _, e := range []struct {
		name           string
		season, number int32
	}{{"wire-s01e01", 1, 1}, {"wire-s01e02", 1, 2}} {
		require.NoError(t, r.api.Create(ctx, &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: e.name, Namespace: ns},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "wire", SeasonNumber: e.season, EpisodeNumber: e.number, Monitored: ptr.To(true)},
		}))
	}

	resp := r.activity(
		page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE, 0, 10),
		page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED, 0, 10),
	)
	active := resp.GetLists()[0].GetDownloads()
	require.Len(t, active, 2)
	assert.Equal(t, "wire-pack", active[0].GetDownload().GetId(), "the oldest grab first")
	assert.Equal(t, []string{"wire-s01e02"}, active[0].GetCovered(), "the episodes it covers, by their ids")
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_SERIES, active[0].GetOwnerKind())
	assert.Equal(t, "heat-new", active[1].GetDownload().GetId())
	require.Len(t, resp.GetLists()[1].GetDownloads(), 1)
	assert.EqualValues(t, 1, resp.GetDownloadsImported())

	got, err := r.c.Activity.GetDownload(ctx, &pb.GetDownloadRequest{Download: &pb.DownloadRef{OwnerKind: pb.MediaKind_MEDIA_KIND_SERIES, Owner: "wire", Download: "wire-pack"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"wire-s01e02"}, got.GetCovered())
	_, err = r.c.Activity.GetDownload(ctx, &pb.GetDownloadRequest{Download: &pb.DownloadRef{OwnerKind: pb.MediaKind_MEDIA_KIND_MOVIE, Owner: "heat", Download: "nope"}})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// What the scans could not attribute, newest first across them; a folder
// an item holds is left out.
func TestTheUnmatchedAreEveryScansLessTheHeldFolders(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	require.NoError(t, r.api.Create(ctx, &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "music", Namespace: ns},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/media/music", Kind: catalogv1.RootFolderKindMusic},
	}))
	artist := &catalogv1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: "miles", Namespace: ns},
		Spec:       catalogv1.ArtistSpec{MusicBrainzID: "561d854a", QualityProfileRef: "lossless", RootFolderRef: "music", Folder: ptr.To("Miles Davis")},
	}
	require.NoError(t, r.api.Create(ctx, artist))
	scan := func(name string, files ...catalogv1.UnmatchedFile) {
		s := &catalogv1.LibraryScan{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec:       catalogv1.LibraryScanSpec{RootFolderRef: "music"},
		}
		require.NoError(t, r.api.Create(ctx, s))
		r.status(s, func() { s.Status.Unmatched = files })
	}
	scan("first",
		catalogv1.UnmatchedFile{Path: "Miles Davis", Reason: "unidentified", Folder: true, SeenAt: *at(9)},
		catalogv1.UnmatchedFile{Path: "loose.flac", Reason: "no tags", SeenAt: *at(2)})
	scan("second", catalogv1.UnmatchedFile{Path: "Coltrane", Reason: "unidentified", Folder: true, SeenAt: *at(5)})

	resp, err := r.c.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{})
	require.NoError(t, err)
	var paths []string
	for _, e := range resp.GetEntries() {
		paths = append(paths, e.GetFile().GetPath())
	}
	assert.Equal(t, []string{"Coltrane", "loose.flac"}, paths, "Miles Davis's folder is held; newest first")
	assert.Equal(t, pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC, resp.GetEntries()[0].GetRootKind())
	assert.Equal(t, "second", resp.GetEntries()[0].GetScan())

	paged, err := r.c.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{PageSize: 1})
	require.NoError(t, err)
	require.Len(t, paged.GetEntries(), 1)
	assert.EqualValues(t, 2, paged.GetTotal())
	rest, err := r.c.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{PageSize: 1, PageToken: paged.GetNextPageToken()})
	require.NoError(t, err)
	require.Len(t, rest.GetEntries(), 1)
	assert.Equal(t, "loose.flac", rest.GetEntries()[0].GetFile().GetPath())
	assert.Empty(t, rest.GetNextPageToken())
	byOffset, err := r.c.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{PageSize: 1, Offset: 1})
	require.NoError(t, err)
	require.Len(t, byOffset.GetEntries(), 1)
	assert.Equal(t, "loose.flac", byOffset.GetEntries()[0].GetFile().GetPath(), "a page named by its offset")
}
