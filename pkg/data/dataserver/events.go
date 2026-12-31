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
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"k8s.io/apimachinery/pkg/runtime/schema"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/mapping"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// eventService is clustarr.v1.EventService: the layer's subscriptions
// (pkg/data's hub) on the wire, each change carried as the message of its
// object's kind.
type eventService struct {
	pb.UnimplementedEventServiceServer
	*Server
}

// watched is one kind a watch can follow: where it is kept, and its
// objects as their message.
type watched struct {
	gvk     schema.GroupVersionKind
	message func(o data.Object) (proto.Message, error)
}

// byName is a kind the mapping by name holds, as a watched one.
func byName[T any, PT mapping.Object[T], M proto.Message](k mapping.Kind[T, PT, M]) watched {
	return watched{gvk: k.GVK, message: func(o data.Object) (proto.Message, error) {
		obj := PT(new(T))
		if err := decodeObject(o, obj); err != nil {
			return nil, err
		}
		return k.Message(obj), nil
	}}
}

// watchable are the kinds a watch can follow, each under the name of the
// field of an Event that carries it; a ResourceKind is that name in upper
// case. An item is mapped without its files.
var watchable = map[string]watched{
	"movie": {gvk: movieKind, message: func(o data.Object) (proto.Message, error) {
		m := &catalogv1.Movie{}
		if err := decodeObject(o, m); err != nil {
			return nil, err
		}
		return mapping.Movies.Message(m), nil
	}},
	"series": {gvk: seriesKind, message: func(o data.Object) (proto.Message, error) {
		m := &catalogv1.Series{}
		if err := decodeObject(o, m); err != nil {
			return nil, err
		}
		return mapping.Shows.Message(m), nil
	}},
	"episode": {gvk: episodeKind, message: func(o data.Object) (proto.Message, error) {
		e := &catalogv1.Episode{}
		if err := decodeObject(o, e); err != nil {
			return nil, err
		}
		return mapping.Episodes.Message(e), nil
	}},
	"file": {gvk: mediaFileKind, message: func(o data.Object) (proto.Message, error) {
		f := &catalogv1.MediaFile{}
		if err := decodeObject(o, f); err != nil {
			return nil, err
		}
		return mapping.MediaFile(f), nil
	}},
	"artist": byName(mapping.Artists), "album": byName(mapping.Albums), "author": byName(mapping.Authors),
	"book": byName(mapping.Books), "audiobook": byName(mapping.Audiobooks), "comic": byName(mapping.Comics),
	"issue": byName(mapping.Issues), "root_folder": byName(mapping.RootFolders),
	"quality_profile": byName(mapping.QualityProfiles), "delay_profile": byName(mapping.DelayProfiles),
	"transcode_profile": byName(mapping.TranscodeProfiles), "subtitle_profile": byName(mapping.SubtitleProfiles),
	"overlay_profile": byName(mapping.OverlayProfiles), "metadata_provider": byName(mapping.MetadataProviders),
	"subtitle_provider": byName(mapping.SubtitleProviders), "import_list": byName(mapping.ImportLists),
	"import_exclusion": byName(mapping.ImportExclusions), "backlog_search": byName(mapping.BacklogSearches),
	"library_scan": byName(mapping.LibraryScans), "indexer": byName(mapping.Indexers),
	"indexer_definition": byName(mapping.IndexerDefinitions), "indexer_proxy": byName(mapping.IndexerProxies),
	"download_client": byName(mapping.DownloadClients), "search": byName(mapping.Searches),
	"plex_collection": byName(mapping.PlexCollections), "plex_hub_layout": byName(mapping.PlexHubLayouts),
	"plex_user": byName(mapping.PlexUsers), "plex_invite": byName(mapping.PlexInvites), "plex_sharing": byName(mapping.PlexSharings),
	"iptv_provider": byName(mapping.IptvProviders), "iptv_channel": byName(mapping.IptvChannels),
	"model": byName(mapping.Models),
}

// kindField is the name of the Event field that carries a kind's objects:
// RESOURCE_KIND_ROOT_FOLDER's is root_folder.
func kindField(kind pb.ResourceKind) string {
	name, ok := strings.CutPrefix(kind.String(), "RESOURCE_KIND_")
	if !ok || kind == pb.ResourceKind_RESOURCE_KIND_UNSPECIFIED {
		return ""
	}
	return strings.ToLower(name)
}

var eventTypes = map[data.EventType]pb.EventType{
	data.Added: pb.EventType_EVENT_TYPE_ADDED, data.Modified: pb.EventType_EVENT_TYPE_MODIFIED, data.Deleted: pb.EventType_EVENT_TYPE_DELETED,
}

// Watch implements clustarr.v1.EventService.
func (s eventService) Watch(req *pb.WatchRequest, stream pb.EventService_WatchServer) error {
	if len(req.GetSelectors()) == 0 {
		return status.Error(codes.InvalidArgument, "a watch names the kinds it follows")
	}
	var sels []data.Selector
	kinds := map[schema.GroupVersionKind]pb.ResourceKind{}
	for _, sel := range req.GetSelectors() {
		w, ok := watchable[kindField(sel.GetKind())]
		if !ok {
			return status.Errorf(codes.InvalidArgument, "kind %d is no kind to watch", sel.GetKind())
		}
		sels = append(sels, data.Selector{GVK: w.gvk, Namespace: s.namespace, Name: sel.GetId()})
		kinds[w.gvk] = sel.GetKind()
	}
	sub, err := s.layer.Subscribe(stream.Context(), sels)
	if err != nil {
		return refusal(err)
	}
	defer sub.Close()
	// The header says the watch is in place: a change made after it is seen.
	if err := stream.SendHeader(metadata.MD{}); err != nil {
		return err
	}
	for ev := range sub.Events() {
		kind := kinds[ev.Object.GVK]
		field := kindField(kind)
		msg, err := watchable[field].message(ev.Object)
		if err != nil {
			return refusal(err)
		}
		out := &pb.Event{Type: eventTypes[ev.Type], Kind: kind, Id: ev.Object.Name, Version: ev.Object.ResourceVersion}
		m := out.ProtoReflect()
		m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(field)), protoreflect.ValueOfMessage(msg.ProtoReflect()))
		if err := stream.Send(out); err != nil {
			return err
		}
	}
	return refusal(sub.Err())
}
