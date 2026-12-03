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
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/import/importtarget"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// TestAnItemIsAskedByItsKindAndItsID (ADR-0028, the design's §6): what a
// page asks of an item whatever its kind -- monitored or not, its metadata
// again, its removal and that withdrawn -- is one call naming the kind and
// the id, and what it writes is what the item's controllers read: the
// setting, or the annotation, on the custom resource or the row that holds
// it, with nothing else of it touched. A series switched on has its
// seasons switched on with it, the specials left as they were set; an
// episode and an issue are refused what only their parent is asked.
func TestAnItemIsAskedByItsKindAndItsID(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	items := r.c.Items
	const (
		movie   = pb.MediaKind_MEDIA_KIND_MOVIE
		series  = pb.MediaKind_MEDIA_KIND_SERIES
		episode = pb.MediaKind_MEDIA_KIND_EPISODE
	)

	// A Movie and a Series are custom resources; an Episode is a row.
	r.add(library[0])
	before := r.stored("heat").Spec
	r.addShow(show{
		name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: false,
		seasons: []catalogv1.SeasonSpec{{Number: 0, Monitored: ptr.To(false)}, {Number: 1, Monitored: ptr.To(false)}},
		counted: []catalogv1.SeasonStatus{{Number: 0}, {Number: 1}, {Number: 2}},
	})
	ep := r.addEpisode("the-wire", 1, 1, true, catalogv1.EpisodePhaseWanted, "")
	monitored := func(seasons []catalogv1.SeasonSpec) map[int32]bool {
		out := map[int32]bool{}
		for _, s := range seasons {
			out[s.Number] = ptr.Deref(s.Monitored, true)
		}
		return out
	}

	// Monitored or not is the item's own setting, and nothing else of it.
	_, err := items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: movie, Id: "heat", Monitored: false})
	require.NoError(t, err)
	want := before
	want.Monitored = ptr.To(false)
	assert.Equal(t, want, r.stored("heat").Spec)
	_, err = items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: episode, Id: ep, Monitored: false})
	require.NoError(t, err)
	var row catalogv1.Episode
	r.get(ep, &row)
	assert.Equal(t, ptr.To(false), row.Spec.Monitored, "a row is set as a custom resource is")
	assert.Equal(t, "the-wire", row.Spec.SeriesRef)

	// A series switched on brings its seasons, the specials as they were.
	set, err := items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: series, Id: "the-wire", Monitored: true})
	require.NoError(t, err)
	assert.True(t, set.GetSeasons())
	wire := r.show("the-wire")
	assert.Equal(t, ptr.To(true), wire.Spec.Monitored)
	assert.Equal(t, map[int32]bool{0: false, 1: true, 2: true}, monitored(wire.Spec.Seasons),
		"every season the series sets or its provider names, but the specials")
	assert.Equal(t, int64(79126), wire.Spec.TvdbID)
	// One already on keeps the seasons a person switched off.
	_, err = r.c.Series.UpdateSeason(ctx, &pb.UpdateSeasonRequest{Season: &pb.Season{Series: "the-wire", Number: 2, Monitored: false}})
	require.NoError(t, err)
	set, err = items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: series, Id: "the-wire", Monitored: true})
	require.NoError(t, err)
	assert.False(t, set.GetSeasons())
	assert.Equal(t, map[int32]bool{0: false, 1: true, 2: false}, monitored(r.show("the-wire").Spec.Seasons))
	// Switched off, its seasons stay as they are.
	set, err = items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: series, Id: "the-wire", Monitored: false})
	require.NoError(t, err)
	assert.False(t, set.GetSeasons())
	wire = r.show("the-wire")
	assert.Equal(t, ptr.To(false), wire.Spec.Monitored)
	assert.Equal(t, map[int32]bool{0: false, 1: true, 2: false}, monitored(wire.Spec.Seasons))

	// A refresh is the annotation the metadata stage acts on once.
	_, err = items.RefreshItemMetadata(ctx, &pb.RefreshItemMetadataRequest{Kind: movie, Id: "heat"})
	require.NoError(t, err)
	heat := r.stored("heat")
	assert.Equal(t, strconv.FormatInt(asked.Unix(), 10), heat.Annotations[catalogv1.AnnotationRefreshMetadata])
	assert.Equal(t, want, heat.Spec)
	_, err = items.RefreshItemMetadata(ctx, &pb.RefreshItemMetadataRequest{Kind: episode, Id: ep})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "an episode's metadata is its series': %v", err)

	// A removal is the request the library-delete controller carries out;
	// asked again, it is the request as last asked, an earlier refusal
	// cleared.
	_, err = items.DeleteItem(ctx, &pb.DeleteItemRequest{Kind: movie, Id: "heat", DeleteFiles: true, AddExclusion: true})
	require.NoError(t, err)
	heat = r.stored("heat")
	assert.Equal(t, catalogv1.DeleteFiles, heat.Annotations[catalogv1.AnnotationDelete])
	assert.Equal(t, "true", heat.Annotations[catalogv1.AnnotationDeleteAddExclusion])
	heat.Annotations[catalogv1.AnnotationDeleteError] = "the folder is not empty"
	require.NoError(t, r.api.Update(ctx, heat))
	_, err = items.DeleteItem(ctx, &pb.DeleteItemRequest{Kind: movie, Id: "heat"})
	require.NoError(t, err)
	heat = r.stored("heat")
	assert.Equal(t, catalogv1.DeleteRecords, heat.Annotations[catalogv1.AnnotationDelete])
	assert.NotContains(t, heat.Annotations, catalogv1.AnnotationDeleteAddExclusion)
	assert.NotContains(t, heat.Annotations, catalogv1.AnnotationDeleteError)
	_, err = items.DeleteItem(ctx, &pb.DeleteItemRequest{Kind: episode, Id: ep})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "an episode goes with its series: %v", err)
	r.get(ep, &row)
	assert.NotContains(t, row.Annotations, catalogv1.AnnotationDelete)

	// Withdrawn, the request is gone and the refresh asked before is not.
	_, err = items.CancelItemDelete(ctx, &pb.CancelItemDeleteRequest{Kind: movie, Id: "heat"})
	require.NoError(t, err)
	heat = r.stored("heat")
	assert.NotContains(t, heat.Annotations, catalogv1.AnnotationDelete)
	assert.Contains(t, heat.Annotations, catalogv1.AnnotationRefreshMetadata)

	// What names no item is refused, and an item that is not there is not
	// made.
	for name, call := range map[string]func() error{
		"no kind": func() error {
			_, err := items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Id: "heat"})
			return err
		},
		"a kind that is no item": func() error {
			_, err := items.CancelItemDelete(ctx, &pb.CancelItemDeleteRequest{Kind: pb.MediaKind(99), Id: "heat"})
			return err
		},
		"no id": func() error {
			_, err := items.DeleteItem(ctx, &pb.DeleteItemRequest{Kind: movie})
			return err
		},
	} {
		assert.Equal(t, codes.InvalidArgument, status.Code(call()), name)
	}
	_, err = items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: movie, Id: "nothing", Monitored: true})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = items.SetItemMonitored(ctx, &pb.SetItemMonitoredRequest{Kind: series, Id: "nothing", Monitored: true})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = items.RefreshItemMetadata(ctx, &pb.RefreshItemMetadataRequest{Kind: episode + 1, Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	assert.Len(t, mapping.Items(), 10)
}

// TestAScanAssignsFilesToTheItemAPersonNames (the Unmatched page's assign,
// app/import/worker/rescan "Manual assignment"): a scan that assigns is a
// full scan of one folder carrying the item in the annotation the import
// worker parses, read back here with its parser.
func TestAScanAssignsFilesToTheItemAPersonNames(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	require.NoError(t, r.api.Create(ctx, &catalogv1.RootFolder{
		ObjectMeta: metav1.ObjectMeta{Name: "tv", Namespace: ns},
		Spec:       catalogv1.RootFolderSpec{Path: "/data/tv", Kind: catalogv1.RootFolderKindSeries},
	}))
	assigned := func(req *pb.ScanRootFolderRequest) (catalogv1.LibraryScan, error) {
		req.Id = "tv"
		made, err := r.c.RootFolders.ScanRootFolder(ctx, req)
		var scan catalogv1.LibraryScan
		if err == nil {
			r.get(made.GetScan(), &scan)
		}
		return scan, err
	}

	scan, err := assigned(&pb.ScanRootFolderRequest{Subpath: "The Wire/extras", Assign: &pb.MediaRef{
		Kind: pb.MediaKind_MEDIA_KIND_SERIES, Name: "the-wire", Keys: []string{"the-wire-s01e01"},
	}})
	require.NoError(t, err)
	assert.Equal(t, catalogv1.LibraryScanSpec{RootFolderRef: "tv", Subpath: "The Wire/extras", Mode: catalogv1.ScanModeFull}, scan.Spec)
	assert.Contains(t, scan.Name, "assign-")
	d, err := importtarget.ReadDirectives(scan.Annotations)
	require.NoError(t, err, "the import worker must parse what the service writes")
	require.NotNil(t, d.Target)
	assert.Equal(t, importtarget.ImportTarget{Kind: "series", Name: "the-wire", Key: "the-wire-s01e01"}, *d.Target)
	assert.Equal(t, mapping.AnnotationAssign, importtarget.AnnotationImportTarget)

	scan, err = assigned(&pb.ScanRootFolderRequest{Subpath: "Heat (1995)", Assign: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: "heat"}})
	require.NoError(t, err)
	assert.Equal(t, "movie/heat", scan.Annotations[importtarget.AnnotationImportTarget])
	// A scan that assigns nothing carries no target.
	scan, err = assigned(&pb.ScanRootFolderRequest{Subpath: "The Wire"})
	require.NoError(t, err)
	assert.Empty(t, scan.Annotations)

	var scans catalogv1.LibraryScanList
	require.NoError(t, r.api.List(ctx, &scans))
	made := len(scans.Items)
	movie := pb.MediaKind_MEDIA_KIND_MOVIE
	for name, req := range map[string]*pb.ScanRootFolderRequest{
		"the whole root":        {Assign: &pb.MediaRef{Kind: movie, Name: "heat"}},
		"no kind of item":       {Subpath: "x", Assign: &pb.MediaRef{Name: "heat"}},
		"no item":               {Subpath: "x", Assign: &pb.MediaRef{Kind: movie}},
		"a name that is no id":  {Subpath: "x", Assign: &pb.MediaRef{Kind: movie, Name: "Heat/1995"}},
		"a key of a movie":      {Subpath: "x", Assign: &pb.MediaRef{Kind: movie, Name: "heat", Keys: []string{"a"}}},
		"two episodes":          {Subpath: "x", Assign: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Name: "the-wire", Keys: []string{"a", "b"}}},
		"a key that is no id":   {Subpath: "x", Assign: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_COMIC, Name: "saga", Keys: []string{"a/b"}}},
		"one track of an album": {Subpath: "x", Assign: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_ALBUM, Name: "ok-computer", Track: "t1"}},
		"a rename with it":      {Subpath: "x", Rename: pb.ScanRename_SCAN_RENAME_APPLY, Assign: &pb.MediaRef{Kind: movie, Name: "heat"}},
		"a dry run of it":       {Subpath: "x", DryRun: true, Assign: &pb.MediaRef{Kind: movie, Name: "heat"}},
	} {
		_, err := assigned(req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	require.NoError(t, r.api.List(ctx, &scans))
	assert.Len(t, scans.Items, made, "refused, so no scan is made")
}
