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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

func grab(id, title string, phase commonv1.DownloadPhase) catalogv1.DownloadEntry {
	at := metav1.NewTime(asked)
	return catalogv1.DownloadEntry{
		ID: id, UID: "uid-" + id, Client: "usenet", Phase: phase, GrabbedBy: "search", GrabbedAt: at,
		Release:  catalogv1.DownloadRelease{Title: title, Protocol: commonv1.ProtocolUsenet},
		Source:   commonv1.DownloadSource{NZBURL: ptr.To("https://indexer/get/" + id)},
		Dispatch: catalogv1.Dispatch{Seq: 1, DispatchedAt: at},
	}
}

// TestDownloadsAreListedAndAskedOfTheItemsThatOwnThem (ADR-0028, the
// design's §3A; ADR-0019 §6.10): the queue is the downloads of every item
// with one in hand, whichever store the item is kept in; and what a person
// asks of a download is the annotation on its item the grab lifecycle
// reads, a standing list keeping what other requests put in it.
func TestDownloadsAreListedAndAskedOfTheItemsThatOwnThem(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	dl := r.c.Downloads

	// A Movie and a Series are custom resources; an Album is a row.
	r.add(library[0])
	r.add(library[1])
	m := r.stored("heat")
	m.Status.DownloadPhase = commonv1.DownloadPhaseDownloading
	m.Status.Downloads = []catalogv1.DownloadEntry{grab("d1", "Heat.1995.1080p", commonv1.DownloadPhaseDownloading)}
	require.NoError(t, r.api.Status().Update(ctx, m))
	// Ronin's one download is done with: it has none in hand.
	done := r.stored("ronin")
	done.Status.Downloads = []catalogv1.DownloadEntry{grab("old", "Ronin.1998.720p", commonv1.DownloadPhaseImported)}
	require.NoError(t, r.api.Status().Update(ctx, done))
	r.addShow(show{name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true})
	s := r.show("the-wire")
	s.Status.DownloadPhase = commonv1.DownloadPhaseQueued
	s.Status.Downloads = []catalogv1.DownloadEntry{
		grab("s1", "The.Wire.S01", commonv1.DownloadPhaseImported), grab("s2", "The.Wire.S02", commonv1.DownloadPhaseQueued),
	}
	require.NoError(t, r.api.Status().Update(ctx, s))
	album := &catalogv1.Album{
		ObjectMeta: metav1.ObjectMeta{Name: "kind-of-blue", Namespace: ns},
		Spec:       catalogv1.AlbumSpec{ArtistRef: "miles-davis", ReleaseGroupID: "8e8a594f-2175-38c7-a871-abb68ec363e7", Monitored: ptr.To(true)},
	}
	require.NoError(t, r.api.Create(ctx, album))
	r.get("kind-of-blue", album)
	album.Status.DownloadPhase = commonv1.DownloadPhaseFailed
	album.Status.Downloads = []catalogv1.DownloadEntry{grab("a1", "Miles.Davis-Kind.of.Blue-FLAC", commonv1.DownloadPhaseFailed)}
	require.NoError(t, r.api.Status().Update(ctx, album))

	rows := func(in []*pb.QueuedDownload) []string {
		out := []string{}
		for _, d := range in {
			out = append(out, d.GetOwner()+"/"+d.GetDownload().GetId())
		}
		return out
	}
	// The queue: every download of the items with one in hand, and not
	// Ronin, which has none.
	queue, err := dl.ListDownloads(ctx, &pb.ListDownloadsRequest{})
	require.NoError(t, err)
	assert.Equal(t, []string{"heat/d1", "the-wire/s1", "the-wire/s2", "kind-of-blue/a1"}, rows(queue.GetDownloads()))
	assert.False(t, queue.GetTruncated())
	first := queue.GetDownloads()[0]
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_MOVIE, first.GetOwnerKind())
	assert.Equal(t, "Heat.1995.1080p", first.GetDownload().GetTitle())
	assert.Equal(t, pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, first.GetDownload().GetPhase())
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_ALBUM, queue.GetDownloads()[3].GetOwnerKind())

	moving, err := dl.ListDownloads(ctx, &pb.ListDownloadsRequest{
		Phases: []pb.DownloadPhase{pb.DownloadPhase_DOWNLOAD_PHASE_DOWNLOADING, pb.DownloadPhase_DOWNLOAD_PHASE_QUEUED},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"heat/d1", "the-wire/s2"}, rows(moving.GetDownloads()))
	music, err := dl.ListDownloads(ctx, &pb.ListDownloadsRequest{OwnerKinds: []pb.MediaKind{pb.MediaKind_MEDIA_KIND_ALBUM}})
	require.NoError(t, err)
	assert.Equal(t, []string{"kind-of-blue/a1"}, rows(music.GetDownloads()))
	_, err = dl.ListDownloads(ctx, &pb.ListDownloadsRequest{OwnerKinds: []pb.MediaKind{pb.MediaKind_MEDIA_KIND_EPISODE}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "an episode's downloads are its series': %v", err)

	// Pausing is a standing list on the item: each request keeps the
	// others', and the last one out clears it.
	of := func(kind pb.MediaKind, owner, id string) *pb.DownloadRef {
		return &pb.DownloadRef{OwnerKind: kind, Owner: owner, Download: id}
	}
	wire := pb.MediaKind_MEDIA_KIND_SERIES
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(wire, "the-wire", "s1"), Paused: true})
	require.NoError(t, err)
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(wire, "the-wire", "s2"), Paused: true})
	require.NoError(t, err)
	assert.Equal(t, "s1,s2", r.show("the-wire").Annotations[catalogv1.AnnotationDownloadPaused])
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(wire, "the-wire", "s1")})
	require.NoError(t, err)
	assert.Equal(t, "s2", r.show("the-wire").Annotations[catalogv1.AnnotationDownloadPaused])
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(wire, "the-wire", "s2")})
	require.NoError(t, err)
	assert.NotContains(t, r.show("the-wire").Annotations, catalogv1.AnnotationDownloadPaused)
	assert.Len(t, r.show("the-wire").Status.Downloads, 2, "a request leaves the item's status alone")

	_, err = dl.SetDownloadPriority(ctx, &pb.SetDownloadPriorityRequest{Download: of(wire, "the-wire", "s2"), Priority: pb.DownloadPriority_DOWNLOAD_PRIORITY_HIGH})
	require.NoError(t, err)
	_, err = dl.SetDownloadPriority(ctx, &pb.SetDownloadPriorityRequest{Download: of(wire, "the-wire", "s1"), Priority: pb.DownloadPriority_DOWNLOAD_PRIORITY_LOW})
	require.NoError(t, err)
	_, err = dl.SetDownloadPriority(ctx, &pb.SetDownloadPriorityRequest{Download: of(wire, "the-wire", "s2"), Priority: pb.DownloadPriority_DOWNLOAD_PRIORITY_NORMAL})
	require.NoError(t, err)
	assert.Equal(t, "s1=low,s2=normal", r.show("the-wire").Annotations[catalogv1.AnnotationDownloadPriority])

	// The same of a row of the library store.
	rec := pb.MediaKind_MEDIA_KIND_ALBUM
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(rec, "kind-of-blue", "a1"), Paused: true})
	require.NoError(t, err)
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(rec, "kind-of-blue", "a2"), Paused: true})
	require.NoError(t, err)
	r.get("kind-of-blue", album)
	assert.Equal(t, "a1,a2", album.Annotations[catalogv1.AnnotationDownloadPaused])
	assert.Equal(t, commonv1.DownloadPhaseFailed, album.Status.DownloadPhase)

	// The one-shot requests, each opening with the time it was asked.
	film := pb.MediaKind_MEDIA_KIND_MOVIE
	_, err = dl.RemoveDownload(ctx, &pb.RemoveDownloadRequest{Download: of(film, "heat", "d1"), DeleteData: true, Blocklist: true})
	require.NoError(t, err)
	_, err = dl.ResumeDownload(ctx, &pb.ResumeDownloadRequest{Download: of(film, "heat", "d1")})
	require.NoError(t, err)
	_, err = dl.ImportDownload(ctx, &pb.ImportDownloadRequest{Download: of(film, "heat", "d1"), TargetKind: film, Target: "ronin", Override: true})
	require.NoError(t, err)
	_, err = dl.UnblockRelease(ctx, &pb.UnblockReleaseRequest{OwnerKind: film, Owner: "heat", Indexer: "geek", Guid: "g-1", Global: true})
	require.NoError(t, err)
	a := r.stored("heat").Annotations
	assert.Equal(t, "1796200000000 d1 data blocklist", a[catalogv1.AnnotationDownloadRemove])
	assert.Equal(t, "1796200000000 d1", a[catalogv1.AnnotationDownloadResume])
	assert.Equal(t, "1796200000000 d1 target=movie/ronin override", a[catalogv1.AnnotationDownloadImport])
	assert.Equal(t, "1796200000000 geek/g-1 global", a[catalogv1.AnnotationDownloadUnblock])

	// What cannot be asked.
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(film, "nothing", "d1"), Paused: true})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = dl.RemoveDownload(ctx, &pb.RemoveDownloadRequest{Download: of(film, "nothing", "d1")})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(pb.MediaKind_MEDIA_KIND_EPISODE, "the-wire-s01e01", "d1"), Paused: true})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = dl.PauseDownload(ctx, &pb.PauseDownloadRequest{Download: of(film, "heat", "d1,d2"), Paused: true})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = dl.RemoveDownload(ctx, &pb.RemoveDownloadRequest{Download: of(film, "", "d1")})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = dl.SetDownloadPriority(ctx, &pb.SetDownloadPriorityRequest{Download: of(film, "heat", "d1")})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no priority: %v", err)
}

// TestASearchIsMadeForAnItemAndItsResultsGrabbed (§3A): a search is a
// request object for an item or a query; its results are answered without
// the indexers' links; and a grab adds to the results it is to fetch.
func TestASearchIsMadeForAnItemAndItsResultsGrabbed(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	sv := r.c.Searches

	made, err := sv.CreateSearch(ctx, &pb.CreateSearchRequest{Search: &pb.Search{
		Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: "heat"}, Indexers: []string{"geek"}, Limit: 50,
	}})
	require.NoError(t, err)
	assert.Regexp(t, `^heat-.+`, made.GetId(), "named for its item")
	var search catalogv1.Search
	r.get(made.GetId(), &search)
	assert.Equal(t, catalogv1.SearchSpec{
		MediaRef: &commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, IndexerRefs: []string{"geek"}, Limit: 50,
	}, search.Spec, "interactive: nothing is grabbed until a person chooses")
	assert.Equal(t, dataserver.OriginAPI, search.Labels[clustarrv1.LabelOrigin])

	free, err := sv.CreateSearch(ctx, &pb.CreateSearchRequest{Search: &pb.Search{Id: "ubuntu", Query: ptr.To("ubuntu 26.04")}})
	require.NoError(t, err)
	assert.Equal(t, "ubuntu", free.GetId())
	_, err = sv.CreateSearch(ctx, &pb.CreateSearchRequest{Search: &pb.Search{Id: "ubuntu", Query: ptr.To("again")}})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "%v", err)
	for name, bad := range map[string]*pb.Search{
		"neither": {}, "both": {Query: ptr.To("x"), Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: "heat"}},
		"an item with no id":  {Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE}},
		"an item of no kind":  {Media: &pb.MediaRef{Name: "heat"}},
		"a season below zero": {Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Name: "the-wire"}, Season: ptr.To(int32(-1))},
	} {
		_, err = sv.CreateSearch(ctx, &pb.CreateSearchRequest{Search: bad})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	_, err = sv.CreateSearch(ctx, &pb.CreateSearchRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// The search controller writes what was found; the indexer's links
	// stay behind.
	search.Status = catalogv1.SearchStatus{Phase: catalogv1.SearchPhaseCompleted, Results: []commonv1.ReleaseDecision{
		{ReleaseInfo: commonv1.ReleaseInfo{
			GUID: "g-1", Title: "Heat.1995.1080p.BluRay", IndexerRef: "geek", Protocol: commonv1.ProtocolUsenet,
			DownloadURL: "https://indexer/get?apikey=SECRET", MagnetURL: "magnet:?xt=urn:btih:abc&tr=https://tracker/SECRET/announce",
			InfoURL: "https://indexer/details/g-1",
			Quality: commonv1.Quality{Name: "Bluray-1080p", Resolution: 1080},
		}, Approved: true, Rank: 1},
		{ReleaseInfo: commonv1.ReleaseInfo{GUID: "g-2", Title: "Heat.1995.CAM"}, Rejections: []commonv1.Rejection{{Reason: "quality not wanted", Type: commonv1.RejectionPermanent}}},
	}}
	require.NoError(t, r.api.Status().Update(ctx, &search))
	got, err := sv.GetSearch(ctx, &pb.GetSearchRequest{Id: made.GetId()})
	require.NoError(t, err)
	assert.Equal(t, pb.SearchPhase_SEARCH_PHASE_COMPLETED, got.GetState().GetPhase())
	require.Len(t, got.GetState().GetResults(), 2)
	best := got.GetState().GetResults()[0]
	assert.Equal(t, "g-1", best.GetGuid())
	assert.Equal(t, "geek", best.GetIndexer())
	assert.Equal(t, pb.Protocol_PROTOCOL_USENET, best.GetProtocol())
	assert.Equal(t, int32(1080), best.GetQuality().GetResolution())
	assert.True(t, best.GetApproved())
	assert.NotContains(t, got.String(), "SECRET", "where a release is downloaded from carries the indexer's key, and is not answered")
	assert.Equal(t, "https://indexer/details/g-1", best.GetInfoUrl(), "its page on the indexer is what a person opens")
	assert.Equal(t, pb.RejectionType_REJECTION_TYPE_PERMANENT, got.GetState().GetResults()[1].GetRejections()[0].GetType())

	of, err := sv.ListSearches(ctx, &pb.ListSearchesRequest{Media: "heat"})
	require.NoError(t, err)
	require.Len(t, of.GetSearches(), 1)
	assert.Equal(t, made.GetId(), of.GetSearches()[0].GetId())
	all, err := sv.ListSearches(ctx, &pb.ListSearchesRequest{})
	require.NoError(t, err)
	assert.Len(t, all.GetSearches(), 2)

	// A grab adds to what the search is to fetch.
	_, err = sv.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: made.GetId(), Guids: []string{"g-1"}})
	require.NoError(t, err)
	grabbed, err := sv.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: made.GetId(), Guids: []string{"g-2", "g-1"}, Override: true})
	require.NoError(t, err)
	assert.Equal(t, []string{"g-1", "g-2"}, grabbed.GetGrab())
	assert.True(t, grabbed.GetOverride())
	r.get(made.GetId(), &search)
	assert.Equal(t, []string{"g-1", "g-2"}, search.Spec.Grab)
	assert.Len(t, search.Status.Results, 2)
	// Asked again, it is answered as it stands and nothing is written.
	again, err := sv.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: made.GetId(), Guids: []string{"g-2"}, Override: true})
	require.NoError(t, err)
	assert.Equal(t, grabbed.GetVersion(), again.GetVersion())
	assert.Equal(t, []string{"g-1", "g-2"}, again.GetGrab())
	_, err = sv.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: made.GetId()})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = sv.GrabSearchResults(ctx, &pb.GrabSearchResultsRequest{Id: "nothing", Guids: []string{"g"}})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	_, err = sv.DeleteSearch(ctx, &pb.DeleteSearchRequest{Id: "ubuntu"})
	require.NoError(t, err)
	_, err = sv.GetSearch(ctx, &pb.GetSearchRequest{Id: "ubuntu"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}
