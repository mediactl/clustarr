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

package dataserver

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/activity"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// activityService is clustarr.v1.ActivityService: the dashboard's and the
// Activity pages' lists (the stateless ui design, 2026-12-03, phase 2). A
// list's files are picked in the store by the state they are in (a
// transcode's or subtitles' phase, a video file's kind), cut to what a row
// shows, and ordered and paged here by pkg/data/activity's rules; a grab's
// owners are read from the manager's cache or the store. The ui keeps no
// copy and counts nothing.
type activityService struct {
	pb.UnimplementedActivityServiceServer
	*Server
}

// maxActivityPage bounds a page of one list.
const maxActivityPage = 1000

// The activities a list belongs to.
const (
	actTranscodes = iota
	actDownloads
	actSubtitles
	actMarkers
)

func activityOf(list pb.ActivityList) (int, bool) {
	switch {
	case list >= pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING && list <= pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED:
		return actTranscodes, true
	case list >= pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE && list <= pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED:
		return actDownloads, true
	case list >= pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING && list <= pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED:
		return actSubtitles, true
	case list >= pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING && list <= pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR:
		return actMarkers, true
	}
	return 0, false
}

// gathered is the grab lists, each ordered, and the imported grabs
// counted beside them.
type gathered struct {
	downloads map[pb.ActivityList][]*pb.DownloadActivity
	imported  int
}

// ListActivity implements clustarr.v1.ActivityService. A transcode,
// subtitles or markers list is a page of SQL over MediaFile's activity
// columns (derived.*, the typed-columns design's phase 3b): the files the
// page shows are read, in the list's order, and mapped by pkg/data/activity's
// rule, and the list's length is counted -- no file a page does not show
// is read. The grab lists read the items' grabs.
func (s activityService) ListActivity(ctx context.Context, req *pb.ListActivityRequest) (*pb.ListActivityResponse, error) {
	asked := map[int]bool{}
	for _, p := range req.GetLists() {
		act, ok := activityOf(p.GetList())
		if !ok {
			return nil, status.Errorf(codes.InvalidArgument, "list %d is no activity list", p.GetList())
		}
		if p.GetOffset() < 0 || p.GetLimit() < 0 || p.GetLimit() > maxActivityPage {
			return nil, status.Errorf(codes.InvalidArgument, "the page of list %s is out of range", p.GetList())
		}
		asked[act] = true
	}
	g := gathered{downloads: map[pb.ActivityList][]*pb.DownloadActivity{}}
	if asked[actDownloads] {
		if err := s.downloads(ctx, &g); err != nil {
			return nil, refusal(err)
		}
	}
	resp := &pb.ListActivityResponse{DownloadsImported: int32(g.imported)} //nolint:gosec // a count
	if asked[actTranscodes] {
		n, err := s.layer.Count(ctx, mediaFileKind, data.Query{
			Namespace: s.namespace, Where: []data.Match{{Path: "status.transcode.phase", Values: []string{string(catalogv1.TranscodePhaseSucceeded)}}},
		})
		if err != nil {
			return nil, refusal(err)
		}
		resp.TranscodesSucceeded = int32(n) //nolint:gosec // a count
	}
	for _, p := range req.GetLists() {
		list := p.GetList()
		page := &pb.ActivityPage{List: list}
		from, limit := int(p.GetOffset()), int(p.GetLimit())
		var err error
		switch act, _ := activityOf(list); act {
		case actDownloads:
			rows := g.downloads[list]
			page.Total, page.Downloads = int32(len(rows)), window(rows, from, limit) //nolint:gosec // a count
			err = s.cover(ctx, page.Downloads)
		case actTranscodes:
			page.Total, err = s.filePage(ctx, list, from, limit, func(mf *pb.MediaFile) {
				if row, _, ok := activity.Transcode(mf); ok {
					page.Transcodes = append(page.Transcodes, row)
				}
			})
		default:
			rule := activity.Markers
			if act == actSubtitles {
				rule = activity.Subtitles
			}
			page.Total, err = s.filePage(ctx, list, from, limit, func(mf *pb.MediaFile) {
				if row, _, ok := rule(mf); ok {
					page.Files = append(page.Files, row)
				}
			})
		}
		if err != nil {
			return nil, refusal(err)
		}
		resp.Lists = append(resp.Lists, page)
	}
	return resp, nil
}

// window is rows[from:from+limit], within rows.
func window[R any](rows []R, from, limit int) []R {
	from = min(from, len(rows))
	return rows[from:min(from+limit, len(rows))]
}

// The paths a list's file reads: its name, lasting id and age, its path and
// item, and the states the lists hold it by.
var fileMask = []string{
	"metadata.name", "metadata.uid", "metadata.creationTimestamp",
	"spec.path", "spec.mediaRef", "status.probeHash", "status.transcode", "status.subtitles", "status.markers",
}

// fileList is what picks a file list's files and when each began, by
// MediaFile's columns: the SQL twins of pkg/data/activity's Transcode,
// Subtitles and Markers (pkg/library/typed_derived.go).
type fileList struct {
	where []data.Match
	// since is the path of when each file began, as text: '' for a file
	// with no time, which sorts first as Go's zero time does.
	since string
}

func listOf(path string, values ...string) []data.Match {
	return []data.Match{{Path: path, Values: values}}
}

const (
	transcodePhase = "status.transcode.phase"
	transcodeSince = "derived.transcodeSince"
	subtitlesList  = "derived.subtitlesList"
	subtitlesSince = "derived.subtitlesSince"
	markersState   = "derived.markersState"
	markersSince   = "derived.markersSince"
)

var fileLists = map[pb.ActivityList]fileList{
	pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING: {listOf(transcodePhase, string(catalogv1.TranscodePhaseRunning), string(catalogv1.TranscodePhaseSwapping)), transcodeSince},
	pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING: {listOf(transcodePhase, string(catalogv1.TranscodePhasePending), string(catalogv1.TranscodePhasePlanned), string(catalogv1.TranscodePhaseQueued)), transcodeSince},
	pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED:  {listOf(transcodePhase, string(catalogv1.TranscodePhaseFailed)), transcodeSince},
	pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED: {listOf(transcodePhase, string(catalogv1.TranscodePhaseSkipped)), transcodeSince},

	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING: {listOf(subtitlesList, "searching"), subtitlesSince},
	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED:    {listOf(subtitlesList, "wanted"), subtitlesSince},
	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED:    {listOf(subtitlesList, "failed"), subtitlesSince},
	pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED: {listOf(subtitlesList, "satisfied"), subtitlesSince},

	pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING:   {listOf(markersState, "pending"), markersSince},
	pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND:     {listOf(markersState, "found"), markersSince},
	pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND: {listOf(markersState, "none"), markersSince},
	pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR:     {listOf(markersState, "error"), markersSince},
}

// filePage hands row each file of one page of list, from offset, in the
// list's order -- activity.Order's: the newest first for what has ended,
// the longest-waiting first otherwise, then by name -- each cut to
// fileMask, and answers how many files the list holds.
func (s activityService) filePage(ctx context.Context, list pb.ActivityList, offset, limit int, row func(*pb.MediaFile)) (int32, error) {
	fl, ok := fileLists[list]
	if !ok {
		return 0, status.Errorf(codes.Internal, "list %s has no files", list)
	}
	n, err := s.layer.Count(ctx, mediaFileKind, data.Query{Namespace: s.namespace, Where: fl.where})
	if err != nil {
		return 0, err
	}
	if limit == 0 || int64(offset) >= n {
		return int32(n), nil //nolint:gosec // a count
	}
	// The store pages by its own token; a page at an offset reads the rows
	// before it by the list's index and passes them by.
	q := data.Query{
		Namespace: s.namespace, Where: fl.where, Mask: fileMask, Limit: int64(offset + limit),
		OrderBy: []data.Order{{Path: fl.since, Descending: activity.NewestFirst(list)}},
	}
	seen := 0
	_, err = s.layer.List(ctx, mediaFileKind, q, func(o data.Object) error {
		if seen++; seen <= offset {
			return nil
		}
		var mf catalogv1.MediaFile
		if err := decodeObject(o, &mf); err != nil {
			return err
		}
		row(mapping.MediaFile(&mf))
		return nil
	})
	return int32(n), err //nolint:gosec // a count
}

// grabbed is an item that holds grabs, as the grab lists read it.
type grabbed struct {
	Metadata struct {
		Name string `json:"name"`
		UID  string `json:"uid"`
	} `json:"metadata"`
	Status struct {
		Downloads []catalogv1.DownloadEntry `json:"downloads"`
	} `json:"status"`
}

// downloads gathers every item's grabs into the lists by phase, the
// longest-waiting or the newest first by when each was grabbed.
func (s activityService) downloads(ctx context.Context, g *gathered) error {
	err := s.eachGrabbed(ctx, func(kind pb.MediaKind, it grabbed) {
		for _, d := range mapping.Downloads(it.Status.Downloads) {
			list, imported, ok := activity.Download(d.GetPhase())
			if !ok {
				continue
			}
			if imported {
				g.imported++
			}
			g.downloads[list] = append(g.downloads[list], &pb.DownloadActivity{OwnerKind: kind, Owner: it.Metadata.Name, OwnerUid: it.Metadata.UID, Download: d})
		}
	})
	if err != nil {
		return err
	}
	for list, rows := range g.downloads {
		// A list comes in the owners' order; its own is by when each grab
		// was made, then by its id.
		slices.SortStableFunc(rows, func(a, b *pb.DownloadActivity) int {
			if a.GetDownload().GetId() < b.GetDownload().GetId() {
				return -1
			}
			if a.GetDownload().GetId() > b.GetDownload().GetId() {
				return 1
			}
			return 0
		})
		activity.Order(list, rows, func(r *pb.DownloadActivity) *timestamppb.Timestamp { return r.GetDownload().GetGrabbedAt() })
	}
	return nil
}

// eachGrabbed visits every item of the kinds that hold grabs and holds one:
// a custom resource from the manager's cache, a row from the store cut to
// its name, lasting id and grabs.
func (s activityService) eachGrabbed(ctx context.Context, visit func(pb.MediaKind, grabbed)) error {
	for _, kind := range mapping.GrabOwners() {
		gvk, err := mapping.GrabOwner(kind)
		if err != nil {
			return err
		}
		// A row is read cut to what a grab list shows of its owner.
		read := itemRead{mask: []string{"metadata.name", "metadata.uid", "status.downloads"}}
		err = s.eachItem(ctx, gvk, grabOwnerObject(gvk), read, func(_, _ string, decode func() (client.Object, error)) error {
			o, err := decode()
			if err != nil {
				return err
			}
			downloads := downloadsOf(o)
			if len(downloads) == 0 {
				return nil
			}
			var it grabbed
			it.Metadata.Name, it.Metadata.UID, it.Status.Downloads = o.GetName(), string(o.GetUID()), downloads
			visit(kind, it)
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// grabOwnerObject is a new object of a kind that holds grabs, to decode a
// row into.
func grabOwnerObject(gvk schema.GroupVersionKind) func() client.Object {
	return func() client.Object {
		switch gvk.Kind {
		case "Movie":
			return &catalogv1.Movie{}
		case "Series":
			return &catalogv1.Series{}
		case "Comic":
			return &catalogv1.Comic{}
		case "Album":
			return &catalogv1.Album{}
		case "Book":
			return &catalogv1.Book{}
		case "Audiobook":
			return &catalogv1.Audiobook{}
		}
		return &catalogv1.Movie{} // GrabOwner names no other kind
	}
}

// downloadsOf is an item's grabs.
func downloadsOf(o client.Object) []catalogv1.DownloadEntry {
	switch v := o.(type) {
	case *catalogv1.Movie:
		return v.Status.Downloads
	case *catalogv1.Series:
		return v.Status.Downloads
	case *catalogv1.Comic:
		return v.Status.Downloads
	case *catalogv1.Album:
		return v.Status.Downloads
	case *catalogv1.Book:
		return v.Status.Downloads
	case *catalogv1.Audiobook:
		return v.Status.Downloads
	}
	return nil
}

var issueKind = catalogv1.GroupVersion.WithKind("Issue")

// cover names the episodes and issues each grab of rows covers, by their
// ids: a series' episodes by season and number, a comic's issues by
// number, read once for each owner on the page.
func (s activityService) cover(ctx context.Context, rows []*pb.DownloadActivity) error {
	children := map[string]map[string]string{}
	for _, r := range rows {
		var gvk schema.GroupVersionKind
		var parent string
		var key func(o data.Object) (string, error)
		switch {
		case r.GetOwnerKind() == pb.MediaKind_MEDIA_KIND_SERIES && len(r.GetDownload().GetEpisodes()) > 0:
			gvk, parent = episodeKind, "spec.seriesRef"
			key = func(o data.Object) (string, error) {
				var e struct {
					Spec struct {
						Season int32 `json:"seasonNumber"`
						Number int32 `json:"episodeNumber"`
					} `json:"spec"`
				}
				err := json.Unmarshal(o.JSON, &e)
				return episodeKey(e.Spec.Season, e.Spec.Number), err
			}
		case r.GetOwnerKind() == pb.MediaKind_MEDIA_KIND_COMIC && len(r.GetDownload().GetIssues()) > 0:
			gvk, parent = issueKind, "spec.comicRef"
			key = func(o data.Object) (string, error) {
				var i struct {
					Spec struct {
						Number string `json:"number"`
					} `json:"spec"`
				}
				err := json.Unmarshal(o.JSON, &i)
				return i.Spec.Number, err
			}
		default:
			continue
		}
		owner := r.GetOwnerKind().String() + "/" + r.GetOwner()
		ids, ok := children[owner]
		if !ok {
			ids = map[string]string{}
			q := data.Query{
				Namespace: s.namespace, Where: []data.Match{{Path: parent, Values: []string{r.GetOwner()}}},
				Mask: []string{"metadata.name", "spec.seasonNumber", "spec.episodeNumber", "spec.number"},
			}
			_, err := s.layer.List(ctx, gvk, q, func(o data.Object) error {
				k, err := key(o)
				if err != nil {
					return status.Errorf(codes.Internal, "decode %s %s: %v", gvk.Kind, o.Name, err)
				}
				ids[k] = o.Name
				return nil
			})
			if err != nil {
				return err
			}
			children[owner] = ids
		}
		for _, n := range r.GetDownload().GetEpisodes() {
			if id, ok := ids[episodeKey(n.GetSeason(), n.GetNumber())]; ok {
				r.Covered = append(r.Covered, id)
			}
		}
		for _, n := range r.GetDownload().GetIssues() {
			if id, ok := ids[n]; ok {
				r.Covered = append(r.Covered, id)
			}
		}
	}
	return nil
}

func episodeKey(season, number int32) string {
	return strconv.Itoa(int(season)) + "x" + strconv.Itoa(int(number))
}

// GetDownload implements clustarr.v1.ActivityService.
func (s activityService) GetDownload(ctx context.Context, req *pb.GetDownloadRequest) (*pb.DownloadActivity, error) {
	ref := req.GetDownload()
	gvk, err := mapping.GrabOwner(ref.GetOwnerKind())
	if err != nil {
		return nil, refusal(err)
	}
	o, err := s.layer.Get(ctx, gvk, client.ObjectKey{Namespace: s.namespace, Name: ref.GetOwner()}, []string{"metadata.name", "metadata.uid", "status.downloads"})
	if err != nil {
		return nil, refusal(err)
	}
	var it grabbed
	if err := json.Unmarshal(o.JSON, &it); err != nil {
		return nil, status.Errorf(codes.Internal, "decode %s %s: %v", gvk.Kind, o.Name, err)
	}
	for _, d := range mapping.Downloads(it.Status.Downloads) {
		if d.GetId() == ref.GetDownload() {
			row := &pb.DownloadActivity{OwnerKind: ref.GetOwnerKind(), Owner: it.Metadata.Name, OwnerUid: it.Metadata.UID, Download: d}
			if err := s.cover(ctx, []*pb.DownloadActivity{row}); err != nil {
				return nil, refusal(err)
			}
			return row, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "%s %s holds no download %s", gvk.Kind, ref.GetOwner(), ref.GetDownload())
}

var libraryScanKind = catalogv1.GroupVersion.WithKind("LibraryScan")

// ListUnmatched implements clustarr.v1.ActivityService: every scan's
// unattributable files and folders, newest first across the scans, less
// the folders an artist, an author or an audiobook already holds
// (cards.FolderHolderOf): a scan's state stands until its root's next scan.
func (s activityService) ListUnmatched(ctx context.Context, req *pb.ListUnmatchedRequest) (*pb.ListUnmatchedResponse, error) {
	if req.GetPageSize() < 0 || req.GetOffset() < 0 {
		return nil, status.Error(codes.InvalidArgument, "page_size or offset is out of range")
	}
	roots := map[string]*pb.RootFolder{}
	err := s.layer.Cached(ctx, rootFolderKind, s.namespace, func(o client.Object) error {
		if rf, ok := o.(*catalogv1.RootFolder); ok {
			roots[rf.Name] = mapping.RootFolders.Message(rf)
		}
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	var holders []cards.FolderItem
	held := false
	var entries []*pb.UnmatchedEntry
	err = s.layer.Cached(ctx, libraryScanKind, s.namespace, func(o client.Object) error {
		scan, ok := o.(*catalogv1.LibraryScan)
		if !ok {
			return nil
		}
		msg := mapping.LibraryScans.Message(scan)
		root := roots[msg.GetRootFolder()]
		for _, u := range msg.GetState().GetUnmatched() {
			if u.GetFolder() {
				if !held {
					held = true
					var err error
					if holders, err = s.folderHolders(ctx); err != nil {
						return err
					}
				}
				if _, holds := cards.FolderHolderOf(holders, msg.GetRootFolder(), root.GetPath(), u.GetPath()); holds {
					continue
				}
			}
			entries = append(entries, &pb.UnmatchedEntry{Scan: msg.GetId(), RootFolder: msg.GetRootFolder(), RootKind: root.GetKind(), File: u})
		}
		return nil
	})
	if err != nil {
		return nil, refusal(err)
	}
	slices.SortStableFunc(entries, func(a, b *pb.UnmatchedEntry) int {
		return b.GetFile().GetSeenAt().AsTime().Compare(a.GetFile().GetSeenAt().AsTime())
	})
	resp := &pb.ListUnmatchedResponse{Total: int32(len(entries))} //nolint:gosec // a count
	from, err := libraryOffset(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	if req.GetPageToken() == "" {
		from = int(req.GetOffset())
	}
	size := int(req.GetPageSize())
	if size == 0 {
		size = len(entries)
	}
	resp.Entries = window(entries, from, size)
	if to := from + len(resp.Entries); to < len(entries) {
		resp.NextPageToken = "o" + strconv.Itoa(to)
	}
	return resp, nil
}

// folderHolders are the items that may hold a folder of their root: the
// artists, authors and audiobooks, by their pins and paths.
func (s activityService) folderHolders(ctx context.Context) ([]cards.FolderItem, error) {
	var out []cards.FolderItem
	add := func(name, root, pin, path string) {
		out = append(out, cards.FolderItem{Name: name, Root: root, Pin: pin, Path: path})
	}
	for _, k := range cardKinds {
		if k.gvk != mapping.Artists.GVK && k.gvk != mapping.Authors.GVK && k.gvk != mapping.Audiobooks.GVK {
			continue
		}
		read := func(obj client.Object) {
			switch v := obj.(type) {
			case *catalogv1.Artist:
				m := mapping.Artists.Message(v)
				add(m.GetId(), m.GetRootFolder(), m.GetFolder(), m.GetState().GetPath())
			case *catalogv1.Author:
				m := mapping.Authors.Message(v)
				add(m.GetId(), m.GetRootFolder(), m.GetFolder(), m.GetState().GetPath())
			case *catalogv1.Audiobook:
				m := mapping.Audiobooks.Message(v)
				add(m.GetId(), m.GetRootFolder(), m.GetFolder(), m.GetState().GetPath())
			}
		}
		err := s.eachItem(ctx, k.gvk, k.object, itemRead{}, func(_, _ string, decode func() (client.Object, error)) error {
			obj, err := decode()
			if err != nil {
				return err
			}
			read(obj)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
