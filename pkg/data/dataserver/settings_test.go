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
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/dataserver"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

func (r *rig) get(name string, obj client.Object) {
	r.t.Helper()
	require.NoError(r.t, r.api.Get(r.t.Context(), types.NamespacedName{Namespace: ns, Name: name}, obj))
}

// TestASettingsObjectIsMadeReadReplacedAndRemoved (ADR-0028, the design's
// §3A): a settings kind is served as its message. A create makes the
// object the message describes; a read and a list answer it with what its
// controller says of it; an update replaces its settings with the
// message's and leaves its status alone; a removal deletes it. Shown on
// the root folders, which every settings kind is served as.
func TestASettingsObjectIsMadeReadReplacedAndRemoved(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	rf := r.c.RootFolders

	made, err := rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{
		Id: "tv", Path: "/data/media/tv", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES,
		Defaults: &pb.RootFolderDefaults{QualityProfile: "hd", Monitored: ptr.To(true), SeasonFolder: ptr.To(true)},
		Naming:   &pb.Naming{Dialect: pb.NamingDialect_NAMING_DIALECT_PLEX, RenameFiles: ptr.To(false)},
		// A state is the controller's to say.
		State: &pb.RootFolderState{Accessible: true, ItemCount: 9},
	}})
	require.NoError(t, err)
	assert.Equal(t, "tv", made.GetId())
	assert.NotEmpty(t, made.GetVersion())
	var stored catalogv1.RootFolder
	r.get("tv", &stored)
	assert.Equal(t, catalogv1.RootFolderSpec{
		Path: "/data/media/tv", Kind: catalogv1.RootFolderKindSeries,
		Defaults: catalogv1.RootDefaults{QualityProfileRef: "hd", Monitored: ptr.To(true), SeasonFolder: ptr.To(true)},
		Naming:   catalogv1.NamingSpec{Dialect: catalogv1.NamingDialectPlex, RenameFiles: ptr.To(false)},
	}, stored.Spec)
	assert.Equal(t, catalogv1.RootFolderStatus{}, stored.Status, "a message's state is not written")

	_, err = rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{Id: "tv", Path: "/elsewhere"}})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "%v", err)
	_, err = rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{Path: "/data/media/x"}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no id: %v", err)
	_, err = rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no root folder: %v", err)
	_, err = rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{Id: "x", Kind: pb.RootFolderKind(77)}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no such kind: %v", err)

	// The controller says what it found; a read answers both.
	stored.Status = catalogv1.RootFolderStatus{
		Accessible: true, FreeBytes: 1 << 40, ItemCount: 509,
		Conditions: []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Scanned"}},
	}
	require.NoError(t, r.api.Status().Update(ctx, &stored))
	got, err := rf.GetRootFolder(ctx, &pb.GetRootFolderRequest{Id: "tv"})
	require.NoError(t, err)
	assert.Equal(t, "/data/media/tv", got.GetPath())
	assert.Equal(t, int32(509), got.GetState().GetItemCount())
	assert.Equal(t, pb.ConditionStatus_CONDITION_STATUS_TRUE, got.GetState().GetConditions()[0].GetStatus())
	_, err = rf.GetRootFolder(ctx, &pb.GetRootFolderRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// An update replaces the settings with the message's: what it leaves
	// out is cleared, and the status is the controller's still.
	got.Path, got.Defaults.Monitored, got.Naming, got.MinFreeBytes = "/data/media/shows", nil, nil, 10<<30
	got.State = nil
	changed, err := rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{RootFolder: got})
	require.NoError(t, err)
	assert.Equal(t, "/data/media/shows", changed.GetPath())
	assert.Equal(t, int32(509), changed.GetState().GetItemCount(), "the answer is the root folder as it then stands")
	assert.NotEqual(t, got.GetVersion(), changed.GetVersion())
	r.get("tv", &stored)
	assert.Equal(t, catalogv1.RootFolderSpec{
		Path: "/data/media/shows", Kind: catalogv1.RootFolderKindSeries, MinFreeBytes: 10 << 30,
		Defaults: catalogv1.RootDefaults{QualityProfileRef: "hd", SeasonFolder: ptr.To(true)},
	}, stored.Spec)
	assert.Equal(t, int32(509), stored.Status.ItemCount, "an update of the settings leaves the status alone")

	// The version read is the version replaced: a stale one is refused,
	// and none makes the last write win.
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{RootFolder: got})
	assert.Equal(t, codes.Aborted, status.Code(err), "an update read at an older version is refused: %v", err)
	got.Version, got.ScanSchedule = "", "0 4 * * *"
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{RootFolder: got})
	require.NoError(t, err)
	r.get("tv", &stored)
	assert.Equal(t, "0 4 * * *", stored.Spec.ScanSchedule)
	// With a mask, only the settings it names are replaced: the rest are
	// kept though the message leaves them out.
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{
		RootFolder: &pb.RootFolder{Id: "tv", MinFreeBytes: 5 << 30, Naming: &pb.Naming{WriteNfo: ptr.To(true)}, Path: "/ignored"},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"min_free_bytes", "naming"}},
	})
	require.NoError(t, err)
	r.get("tv", &stored)
	assert.Equal(t, catalogv1.RootFolderSpec{
		Path: "/data/media/shows", Kind: catalogv1.RootFolderKindSeries, MinFreeBytes: 5 << 30, ScanSchedule: "0 4 * * *",
		Defaults: catalogv1.RootDefaults{QualityProfileRef: "hd", SeasonFolder: ptr.To(true)},
		Naming:   catalogv1.NamingSpec{WriteNFO: ptr.To(true)},
	}, stored.Spec)
	// A part of a setting that is a message is named by a dotted path, and
	// the rest of it kept.
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{
		RootFolder: &pb.RootFolder{Id: "tv", Naming: &pb.Naming{Dialect: pb.NamingDialect_NAMING_DIALECT_PLEX}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"naming.dialect"}},
	})
	require.NoError(t, err)
	r.get("tv", &stored)
	assert.Equal(t, catalogv1.NamingSpec{WriteNFO: ptr.To(true), Dialect: catalogv1.NamingDialectPlex}, stored.Spec.Naming)
	for _, bad := range []string{"state", "id", "version", "naming.nothing", "min_free_bytes.x", "nothing"} {
		_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{
			RootFolder: &pb.RootFolder{Id: "tv"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{bad}},
		})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", bad, err)
	}
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{RootFolder: &pb.RootFolder{Id: "nothing", Path: "/x"}})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// A list is by name, a page at a time, of the kinds asked for.
	for _, more := range []*pb.RootFolder{
		{Id: "movies", Path: "/data/media/movies", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_MOVIE},
		{Id: "anime", Path: "/data/media/anime", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES},
		{Id: "music", Path: "/data/media/music", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_MUSIC},
	} {
		_, err := rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: more})
		require.NoError(t, err)
	}
	named := func(in []*pb.RootFolder) []string {
		out := []string{}
		for _, f := range in {
			out = append(out, f.GetId())
		}
		return out
	}
	first, err := rf.ListRootFolders(ctx, &pb.ListRootFoldersRequest{PageSize: 3})
	require.NoError(t, err)
	assert.Equal(t, []string{"anime", "movies", "music"}, named(first.GetRootFolders()))
	rest, err := rf.ListRootFolders(ctx, &pb.ListRootFoldersRequest{PageSize: 3, PageToken: first.GetNextPageToken()})
	require.NoError(t, err)
	assert.Equal(t, []string{"tv"}, named(rest.GetRootFolders()))
	assert.Empty(t, rest.GetNextPageToken())
	assert.Equal(t, int32(509), rest.GetRootFolders()[0].GetState().GetItemCount())
	video, err := rf.ListRootFolders(ctx, &pb.ListRootFoldersRequest{
		Kinds: []pb.RootFolderKind{pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES, pb.RootFolderKind_ROOT_FOLDER_KIND_MOVIE},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"anime", "movies", "tv"}, named(video.GetRootFolders()))
	_, err = rf.ListRootFolders(ctx, &pb.ListRootFoldersRequest{Kinds: []pb.RootFolderKind{77}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// A scan is a LibraryScan request object for the root, or for one
	// folder under it.
	scanned, err := rf.ScanRootFolder(ctx, &pb.ScanRootFolderRequest{Id: "tv", Subpath: "The Wire/./Season 01/", DryRun: true})
	require.NoError(t, err)
	var scan catalogv1.LibraryScan
	r.get(scanned.GetScan(), &scan)
	assert.Equal(t, catalogv1.LibraryScanSpec{RootFolderRef: "tv", Subpath: "The Wire/Season 01", DryRun: true}, scan.Spec)
	assert.Equal(t, dataserver.OriginAPI, scan.Labels[clustarrv1.LabelOrigin])
	for _, outside := range []string{"../movies", "/etc", "a/../../b"} {
		_, err = rf.ScanRootFolder(ctx, &pb.ScanRootFolderRequest{Id: "tv", Subpath: outside})
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", outside, err)
	}
	_, err = rf.ScanRootFolder(ctx, &pb.ScanRootFolderRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A removal deletes the object.
	_, err = rf.DeleteRootFolder(ctx, &pb.DeleteRootFolderRequest{Id: "music"})
	require.NoError(t, err)
	_, err = rf.GetRootFolder(ctx, &pb.GetRootFolderRequest{Id: "music"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = rf.DeleteRootFolder(ctx, &pb.DeleteRootFolderRequest{Id: "music"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = rf.DeleteRootFolder(ctx, &pb.DeleteRootFolderRequest{})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestPlexCollectionsAndHubLayoutsAreServedByLibrary (§3A): a collection
// is a filter, with its tests nested as they are written, or a list of
// members; collections and layouts are listed for one Plex library; and a
// reset of a library's rows is the annotation cluster-plex acts on, with
// the layout's own list cleared.
func TestPlexCollectionsAndHubLayoutsAreServedByLibrary(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()

	_, err := r.c.PlexCollections.CreatePlexCollection(ctx, &pb.CreatePlexCollectionRequest{PlexCollection: &pb.PlexCollection{
		Id: "nineties-crime", Library: "Movies", Title: "90s Crime", ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE,
		Filter: &pb.PlexFilter{Match: pb.PlexMatch_PLEX_MATCH_ALL, Rules: []*pb.PlexFilterRule{
			{Field: "genre", Operator: pb.PlexOperator_PLEX_OPERATOR_IS, Value: "Crime"},
			{Match: pb.PlexMatch_PLEX_MATCH_ANY, Rules: []*pb.PlexCondition{
				{Field: "decade", Operator: pb.PlexOperator_PLEX_OPERATOR_IS, Value: "1990"},
				{Field: "year", Operator: pb.PlexOperator_PLEX_OPERATOR_GREATER_THAN, Value: "1989"},
			}},
		}},
		Sort: &pb.PlexSort{Field: "year", Descending: true}, Limit: ptr.To(int32(50)), Summary: ptr.To(""),
		Visibility: &pb.PlexVisibility{Home: true},
	}})
	require.NoError(t, err)
	var c catalogv1.PlexCollection
	r.get("nineties-crime", &c)
	assert.Equal(t, catalogv1.PlexCollectionSpec{
		Library: "Movies", Title: "90s Crime", ItemType: catalogv1.PlexItemMovie,
		Filter: &catalogv1.PlexFilter{Match: catalogv1.PlexMatchAll, Rules: []catalogv1.PlexFilterRule{
			{Field: "genre", Operator: catalogv1.PlexOpIs, Value: "Crime"},
			{Match: catalogv1.PlexMatchAny, Rules: []catalogv1.PlexCondition{
				{Field: "decade", Operator: catalogv1.PlexOpIs, Value: "1990"},
				{Field: "year", Operator: catalogv1.PlexOpGreaterThan, Value: "1989"},
			}},
		}},
		Sort: &catalogv1.PlexSort{Field: "year", Descending: true}, Limit: ptr.To(int32(50)), Summary: ptr.To(""),
		Visibility: &catalogv1.PlexVisibility{Home: true},
	}, c.Spec, "an empty summary is a summary set to nothing, where a sort title left out is Plex's own")

	_, err = r.c.PlexCollections.CreatePlexCollection(ctx, &pb.CreatePlexCollectionRequest{PlexCollection: &pb.PlexCollection{
		Id: "mann", Library: "Movies", ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE,
		Members: &pb.PlexMembers{Items: []*pb.PlexMember{{Kind: "Movie", Name: "heat"}, {Kind: "Movie", Name: "thief"}}},
	}})
	require.NoError(t, err)
	_, err = r.c.PlexCollections.CreatePlexCollection(ctx, &pb.CreatePlexCollectionRequest{PlexCollection: &pb.PlexCollection{
		Id: "hbo", Library: "TV Shows", ItemType: pb.PlexItemType_PLEX_ITEM_TYPE_SHOW,
		Filter: &pb.PlexFilter{Rules: []*pb.PlexFilterRule{{Field: "network", Operator: pb.PlexOperator_PLEX_OPERATOR_IS, Value: "HBO"}}},
	}})
	require.NoError(t, err)

	// cluster-plex says what Plex holds of it.
	r.get("mann", &c)
	c.Status = catalogv1.PlexCollectionStatus{RatingKey: "4411", ItemCount: 1, MissingMembers: 1, Missing: []catalogv1.PlexMember{{Kind: "Movie", Name: "thief"}}}
	require.NoError(t, r.api.Status().Update(ctx, &c))

	movies, err := r.c.PlexCollections.ListPlexCollections(ctx, &pb.ListPlexCollectionsRequest{Library: "Movies"})
	require.NoError(t, err)
	require.Len(t, movies.GetPlexCollections(), 2)
	mann := movies.GetPlexCollections()[0]
	assert.Equal(t, "mann", mann.GetId())
	assert.Equal(t, "4411", mann.GetState().GetRatingKey())
	assert.Equal(t, "thief", mann.GetState().GetMissing()[0].GetName())
	assert.Len(t, mann.GetMembers().GetItems(), 2)
	every, err := r.c.PlexCollections.ListPlexCollections(ctx, &pb.ListPlexCollectionsRequest{})
	require.NoError(t, err)
	assert.Len(t, every.GetPlexCollections(), 3)

	// Replacing a list of members with a TMDB collection: one way of
	// choosing items goes as the other comes.
	mann.Members, mann.TmdbCollection = nil, &pb.PlexTmdbCollection{Id: 1234}
	_, err = r.c.PlexCollections.UpdatePlexCollection(ctx, &pb.UpdatePlexCollectionRequest{PlexCollection: mann})
	require.NoError(t, err)
	r.get("mann", &c)
	assert.Nil(t, c.Spec.Members)
	assert.Equal(t, &catalogv1.PlexTMDBCollection{ID: 1234}, c.Spec.TMDBCollection)
	assert.Equal(t, "4411", c.Status.RatingKey)

	_, err = r.c.PlexCollections.DeletePlexCollection(ctx, &pb.DeletePlexCollectionRequest{Id: "hbo"})
	require.NoError(t, err)
	_, err = r.c.PlexCollections.GetPlexCollection(ctx, &pb.GetPlexCollectionRequest{Id: "hbo"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A library's rows, in their order.
	layout, err := r.c.PlexHubLayouts.CreatePlexHubLayout(ctx, &pb.CreatePlexHubLayoutRequest{PlexHubLayout: &pb.PlexHubLayout{
		Id: "movies", Library: "Movies", Hubs: []*pb.PlexHubEntry{
			{Collection: "mann", LibraryRecommended: true, Home: true},
			{Identifier: "movie.recentlyadded", LibraryRecommended: true},
		},
	}})
	require.NoError(t, err)
	assert.Len(t, layout.GetHubs(), 2)
	var l catalogv1.PlexHubLayout
	r.get("movies", &l)
	assert.Equal(t, []catalogv1.PlexHubEntry{
		{Collection: "mann", LibraryRecommended: true, Home: true}, {Identifier: "movie.recentlyadded", LibraryRecommended: true},
	}, l.Spec.Hubs)
	l.Status.Hubs = []catalogv1.PlexHubStatus{{Identifier: "custom.collection.1.4411", Kind: catalogv1.PlexHubCollection, Collection: "mann", Home: true}}
	require.NoError(t, r.api.Status().Update(ctx, &l))
	of, err := r.c.PlexHubLayouts.ListPlexHubLayouts(ctx, &pb.ListPlexHubLayoutsRequest{Library: "Movies"})
	require.NoError(t, err)
	require.Len(t, of.GetPlexHubLayouts(), 1)
	assert.Equal(t, pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION, of.GetPlexHubLayouts()[0].GetState().GetHubs()[0].GetKind())
	none, err := r.c.PlexHubLayouts.ListPlexHubLayouts(ctx, &pb.ListPlexHubLayoutsRequest{Library: "TV Shows"})
	require.NoError(t, err)
	assert.Empty(t, none.GetPlexHubLayouts())

	reset, err := r.c.PlexHubLayouts.ResetPlexHubLayout(ctx, &pb.ResetPlexHubLayoutRequest{Id: "movies"})
	require.NoError(t, err)
	assert.Empty(t, reset.GetHubs(), "the layout's own rows are cleared, so it does not undo the reset")
	r.get("movies", &l)
	assert.Equal(t, "2026-12-02T08:26:40Z", l.Annotations[catalogv1.AnnotationPlexHubsReset])
	assert.Empty(t, l.Spec.Hubs)
	assert.Equal(t, "Movies", l.Spec.Library)
	_, err = r.c.PlexHubLayouts.ResetPlexHubLayout(ctx, &pb.ResetPlexHubLayoutRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	// A library with no layout yet gets one for the reset to be asked of.
	made, err := r.c.PlexHubLayouts.ResetPlexHubLayout(ctx, &pb.ResetPlexHubLayoutRequest{Id: "tv-shows", Library: "TV Shows"})
	require.NoError(t, err)
	assert.Equal(t, "TV Shows", made.GetLibrary())
	var fresh catalogv1.PlexHubLayout
	r.get("tv-shows", &fresh)
	assert.Equal(t, "2026-12-02T08:26:40Z", fresh.Annotations[catalogv1.AnnotationPlexHubsReset])
	assert.Empty(t, fresh.Spec.Hubs)

	// An update that says which settings it read is held to them: one made
	// of a layout another edit changed since is refused, where a version
	// would be refused for every sync cluster-plex records.
	r.get("movies", &l)
	l.Generation = 4
	require.NoError(t, r.api.Update(ctx, &l))
	read, err := r.c.PlexHubLayouts.GetPlexHubLayout(ctx, &pb.GetPlexHubLayoutRequest{Id: "movies"})
	require.NoError(t, err)
	assert.Equal(t, int64(4), read.GetGeneration())
	l.Status.SectionKey = "1"
	require.NoError(t, r.api.Status().Update(ctx, &l))
	edit := &pb.PlexHubLayout{Id: "movies", Generation: 4, Hubs: []*pb.PlexHubEntry{{Collection: "nineties-crime", Home: true}}}
	mask := &fieldmaskpb.FieldMask{Paths: []string{"hubs"}}
	_, err = r.c.PlexHubLayouts.UpdatePlexHubLayout(ctx, &pb.UpdatePlexHubLayoutRequest{PlexHubLayout: edit, UpdateMask: mask})
	require.NoError(t, err, "a change of its status holds nothing back")
	r.get("movies", &l)
	require.Len(t, l.Spec.Hubs, 1)
	assert.Equal(t, int64(4), l.Generation, "the update writes no generation of its own")
	edit.Generation = 3
	edit.Hubs = nil
	_, err = r.c.PlexHubLayouts.UpdatePlexHubLayout(ctx, &pb.UpdatePlexHubLayoutRequest{PlexHubLayout: edit, UpdateMask: mask})
	assert.Equal(t, codes.Aborted, status.Code(err), "%v", err)
	r.get("movies", &l)
	assert.Len(t, l.Spec.Hubs, 1, "refused, so nothing is written")
}

// TestLiveTVProvidersAndTheirChannels (§3A): a provider's channels are
// listed for it; a channel a person adds takes the one name its key has,
// so a second add of the key is refused; and a refresh and the leave to
// collapse a lineup are the annotations the provider's controllers read.
func TestLiveTVProvidersAndTheirChannels(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()

	_, err := r.c.IptvProviders.CreateIptvProvider(ctx, &pb.CreateIptvProviderRequest{IptvProvider: &pb.IptvProvider{
		Id: "argon", Type: "Xtream", Server: "http://tv.example", Credentials: "argon-account", Tuners: ptr.To(int32(2)),
		Lineup:    &pb.Lineup{Enabled: true, Categories: []*pb.LineupCategory{{Name: "News", Base: ptr.To(int32(100)), Groups: []string{"US News"}}}},
		PlexGuide: &pb.PlexGuideLineup{Lineup: "lineup-1", Credentials: &pb.SecretKeyRef{Name: "plex", Key: "token"}, Enabled: true},
		Filters:   []*pb.ChannelFilter{{Name: "us", Type: pb.ChannelFilterType_CHANNEL_FILTER_TYPE_GROUP_TITLE, Include: []string{"US"}}},
		UserAgent: "tv/1",
		Device:    &pb.TunerDevice{FriendlyName: "Argon"},
		Dvr:       &pb.DvrSettings{Single: ptr.To(true)},
		Stream:    &pb.StreamSettings{Buffer: ptr.To("8Mi"), UserAgents: []string{"a", "b"}},
	}})
	require.NoError(t, err)
	var p clustarrv1.IPTVProvider
	r.get("argon", &p)
	assert.Equal(t, "argon-account", p.Spec.CredentialsRef.Name, "the account is named, never carried")
	assert.Equal(t, "token", p.Spec.PlexGuide.CredentialsRef.Key)
	assert.Equal(t, clustarrv1.FilterGroupTitle, p.Spec.Filters[0].Type)
	assert.Equal(t, "8Mi", p.Spec.Stream.Buffer.String())
	assert.Equal(t, ptr.To(int32(100)), p.Spec.Lineup.Categories[0].Base)

	// The requests of a provider.
	refreshed, err := r.c.IptvProviders.RefreshIptvProvider(ctx, &pb.RefreshIptvProviderRequest{Id: "argon"})
	require.NoError(t, err)
	assert.Equal(t, "argon", refreshed.GetId())
	_, err = r.c.IptvProviders.AllowLineupCollapse(ctx, &pb.AllowLineupCollapseRequest{Id: "argon", Allow: true})
	require.NoError(t, err)
	r.get("argon", &p)
	assert.Equal(t, "1796200000", p.Annotations[clustarrv1.AnnotationLiveTVRefresh])
	assert.Equal(t, "true", p.Annotations[clustarrv1.AnnotationLineupAllowCollapse])
	_, err = r.c.IptvProviders.AllowLineupCollapse(ctx, &pb.AllowLineupCollapseRequest{Id: "argon"})
	require.NoError(t, err)
	r.get("argon", &p)
	assert.NotContains(t, p.Annotations, clustarrv1.AnnotationLineupAllowCollapse)
	_, err = r.c.IptvProviders.RefreshIptvProvider(ctx, &pb.RefreshIptvProviderRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	// A channel added by a person is the channel of its key.
	added, err := r.c.IptvChannels.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{
		Provider: "argon", Key: "cnn.us", Number: "101", Name: "CNN", Active: true, Epg: &pb.ChannelGuide{Plex: &pb.ChannelPlexStation{Off: true}},
	}})
	require.NoError(t, err)
	assert.Equal(t, names.ChannelObjectName("argon", "cnn.us"), added.GetId())
	_, err = r.c.IptvChannels.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{Provider: "argon", Key: "cnn.us", Number: "102"}})
	assert.Equal(t, codes.AlreadyExists, status.Code(err), "a key has one channel: %v", err)
	_, err = r.c.IptvChannels.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{Provider: "argon", Number: "102"}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = r.c.IptvChannels.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{Provider: "argon", Key: "bbc.uk", Number: "one"}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a channel has a number in the lineup: %v", err)
	_, err = r.c.IptvChannels.CreateIptvChannel(ctx, &pb.CreateIptvChannelRequest{IptvChannel: &pb.IptvChannel{Provider: "other", Key: "cnn.us", Number: "5.1"}})
	require.NoError(t, err)
	var ch clustarrv1.IPTVChannel
	r.get(added.GetId(), &ch)
	assert.Equal(t, "argon", ch.Spec.ProviderRef)
	assert.Equal(t, dataserver.OriginAPI, ch.Labels[clustarrv1.LabelOrigin], "a channel a person added says so, and is never the lineup's to remove")
	assert.True(t, ch.Spec.EPG.Plex.Off)
	ch.Status.Plex = &clustarrv1.ChannelPlexStatus{Match: clustarrv1.PlexMatchNotInLineup}
	require.NoError(t, r.api.Status().Update(ctx, &ch))

	of, err := r.c.IptvChannels.ListIptvChannels(ctx, &pb.ListIptvChannelsRequest{Provider: "argon"})
	require.NoError(t, err)
	require.Len(t, of.GetIptvChannels(), 1, "one provider's channels")
	assert.Equal(t, pb.ChannelPlexMatch_CHANNEL_PLEX_MATCH_NOT_IN_LINEUP, of.GetIptvChannels()[0].GetState().GetPlex().GetMatch())

	// An edit of a channel is what its mask names.
	_, err = r.c.IptvChannels.UpdateIptvChannel(ctx, &pb.UpdateIptvChannelRequest{
		IptvChannel: &pb.IptvChannel{Id: added.GetId(), Number: "7", Category: ptr.To("News")},
		UpdateMask:  &fieldmaskpb.FieldMask{Paths: []string{"number", "category"}},
	})
	require.NoError(t, err)
	r.get(added.GetId(), &ch)
	assert.Equal(t, "7", ch.Spec.Number)
	assert.Equal(t, ptr.To("News"), ch.Spec.Category)
	assert.Equal(t, "CNN", ch.Spec.Name)
	assert.True(t, ch.Spec.Active)
}

// TestAValidateOnlyWriteStoresNothing (clustarr.v1, the settings forms): a
// create or an update asked to validate only is the apiserver's check of
// the write -- it answers as the write would (and, on an apiserver,
// refuses as the write would: a fake client checks no dry run) -- and
// stores nothing. The settings forms ask it before they write
// a credential, so a write the apiserver refuses changes no Secret.
func TestAValidateOnlyWriteStoresNothing(t *testing.T) {
	r := newRig(t, false, "", "")
	ctx := t.Context()
	rf := r.c.RootFolders
	checked, err := rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{ValidateOnly: true, RootFolder: &pb.RootFolder{
		Id: "tv", Path: "/data/media/tv", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES,
	}})
	require.NoError(t, err)
	assert.Equal(t, "/data/media/tv", checked.GetPath())
	var stored catalogv1.RootFolder
	err = r.api.Get(ctx, types.NamespacedName{Namespace: ns, Name: "tv"}, &stored)
	assert.True(t, apierrors.IsNotFound(err), "a check stores nothing: %v", err)

	_, err = rf.CreateRootFolder(ctx, &pb.CreateRootFolderRequest{RootFolder: &pb.RootFolder{
		Id: "tv", Path: "/data/media/tv", Kind: pb.RootFolderKind_ROOT_FOLDER_KIND_SERIES,
	}})
	require.NoError(t, err)

	checked, err = rf.UpdateRootFolder(ctx, &pb.UpdateRootFolderRequest{
		ValidateOnly: true,
		RootFolder:   &pb.RootFolder{Id: "tv", ScanSchedule: "0 4 * * *"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"scan_schedule"}},
	})
	require.NoError(t, err)
	assert.Equal(t, "0 4 * * *", checked.GetScanSchedule(), "answered as the update would leave it")
	r.get("tv", &stored)
	assert.Empty(t, stored.Spec.ScanSchedule, "and nothing stored")
}
