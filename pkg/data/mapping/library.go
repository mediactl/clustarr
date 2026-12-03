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
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

// The music, book and comic kinds. Each is its settings, the provider's
// metadata lifted beside them, and a state; its files and its downloads are
// set by code, from the rows and the entries they are kept as.

var (
	_ = enum[commonv1.LeafPhase, pb.LeafPhase](
		commonv1.LeafPhasePending, commonv1.LeafPhaseUnavailable, commonv1.LeafPhaseWanted, commonv1.LeafPhaseDelayed,
		commonv1.LeafPhaseDownloading, commonv1.LeafPhaseImported, commonv1.LeafPhaseCutoffUnmet,
		commonv1.LeafPhaseCutoffUnevaluated, commonv1.LeafPhaseUnmonitored)
	_ = enum[catalogv1.ContainerPhase, pb.ContainerPhase](
		catalogv1.ContainerPhasePending, catalogv1.ContainerPhaseReady, catalogv1.ContainerPhaseUnmonitored)
	_ = enumTable(downloadPhases)
	_ = enum[catalogv1.ArtistMonitorMode, pb.ArtistMonitor](
		catalogv1.ArtistMonitorAll, catalogv1.ArtistMonitorFuture, catalogv1.ArtistMonitorMissing, catalogv1.ArtistMonitorExisting,
		catalogv1.ArtistMonitorLatest, catalogv1.ArtistMonitorFirst, catalogv1.ArtistMonitorNone)
	_ = enum[catalogv1.AuthorMonitorMode, pb.AuthorMonitor](
		catalogv1.AuthorMonitorAll, catalogv1.AuthorMonitorFuture, catalogv1.AuthorMonitorMissing,
		catalogv1.AuthorMonitorExisting, catalogv1.AuthorMonitorNone)
	_ = enum[catalogv1.MonitorNewChildrenMode, pb.MonitorNewChildren](catalogv1.MonitorNewChildrenAll, catalogv1.MonitorNewChildrenNone)
	_ = enum[catalogv1.ComicKind, pb.ComicKind](catalogv1.ComicKindComic, catalogv1.ComicKindManga)
	_ = enum[catalogv1.ComicMonitorMode, pb.ComicMonitor](
		catalogv1.ComicMonitorAll, catalogv1.ComicMonitorFuture, catalogv1.ComicMonitorMissing,
		catalogv1.ComicMonitorExisting, catalogv1.ComicMonitorNone)
	_ = enum[catalogv1.ComicSpecialVersion, pb.ComicSpecialVersion](
		catalogv1.ComicSpecialVersionNormal, catalogv1.ComicSpecialVersionTPB, catalogv1.ComicSpecialVersionOneShot,
		catalogv1.ComicSpecialVersionHardCover, catalogv1.ComicSpecialVersionOmnibus, catalogv1.ComicSpecialVersionVolumeAsIssue)
	_ = enum[catalogv1.MangaFlag, pb.MangaFlag](
		catalogv1.MangaFlagUnknown, catalogv1.MangaFlagNo, catalogv1.MangaFlagYes, catalogv1.MangaFlagYesAndRightToLeft)
)

// removal are the two fields of a state that say a removal was asked for.
var removal = []string{"state.delete_requested", "state.delete_error", "state.delete_files", "state.delete_add_exclusion"}

// asked sets on a message's state what the annotations of obj say was
// asked of it: a removal, and why it could not be carried out.
func asked(obj client.Object, msg proto.Message) {
	m := msg.ProtoReflect()
	fd := m.Descriptor().Fields().ByName(fieldState)
	if fd == nil {
		return
	}
	state := m.Mutable(fd).Message()
	fields := state.Descriptor().Fields()
	a := obj.GetAnnotations()
	if f := fields.ByName("delete_requested"); f != nil {
		state.Set(f, protoreflect.ValueOfBool(a[catalogv1.AnnotationDelete] != ""))
	}
	if f := fields.ByName("delete_error"); f != nil {
		state.Set(f, protoreflect.ValueOfString(a[catalogv1.AnnotationDeleteError]))
	}
	if f := fields.ByName("delete_files"); f != nil {
		state.Set(f, protoreflect.ValueOfBool(a[catalogv1.AnnotationDelete] == catalogv1.DeleteFiles))
	}
	if f := fields.ByName("delete_add_exclusion"); f != nil {
		state.Set(f, protoreflect.ValueOfBool(a[catalogv1.AnnotationDeleteAddExclusion] == "true"))
	}
}

// Artist and Album.
var (
	Artists = Kind[catalogv1.Artist, *catalogv1.Artist, *pb.Artist]{
		GVK: catalogv1.GroupVersion.WithKind("Artist"), Lifted: []string{"metadata"}, Computed: removal,
		Unexposed: []string{
			"status.addOptionsApplied", "status.metadata.schemaVersion", "status.metadataDispatch",
		},
		Read: func(a *catalogv1.Artist, p *pb.Artist) { asked(a, p) },
	}
	// An album's tracks carry their files as messages (tracks.media_file),
	// which a service joins from the rows the tracks name.
	Albums = Kind[catalogv1.Album, *catalogv1.Album, *pb.Album]{
		GVK: catalogv1.GroupVersion.WithKind("Album"), Lifted: []string{"metadata", "tracks"},
		Computed: append([]string{"state.downloads", "state.grab_pending", "tracks.media_file"}, removal...),
		Unexposed: []string{
			"status.downloadNonces", "status.downloads",
			"status.metadata.schemaVersion", "status.metadataDispatch", "status.pendingGrab", "status.searchAttempts",
			"status.searchDispatch", "status.tracks.fileRef",
		},
		Read: func(a *catalogv1.Album, p *pb.Album) {
			asked(a, p)
			p.State.Downloads = Downloads(a.Status.Downloads)
			p.State.GrabPending = a.Status.PendingGrab != nil
		},
	}
)

// Author, Book and Audiobook.
var (
	Authors = Kind[catalogv1.Author, *catalogv1.Author, *pb.Author]{
		GVK: catalogv1.GroupVersion.WithKind("Author"), Lifted: []string{"metadata"}, Computed: removal,
		Unexposed: []string{
			"status.addOptionsApplied", "status.metadata.schemaVersion", "status.metadataDispatch",
		},
		Read: func(a *catalogv1.Author, p *pb.Author) { asked(a, p) },
	}
	Books = Kind[catalogv1.Book, *catalogv1.Book, *pb.Book]{
		GVK: catalogv1.GroupVersion.WithKind("Book"), Lifted: []string{"metadata"},
		Computed: append([]string{"files", "state.downloads", "state.grab_pending"}, removal...),
		Unexposed: []string{
			"status.downloadNonces", "status.downloads", "status.fileRef",
			"status.metadata.schemaVersion", "status.metadataDispatch", "status.pendingGrab", "status.searchAttempts",
			"status.searchDispatch",
		},
		Read: func(b *catalogv1.Book, p *pb.Book) {
			asked(b, p)
			p.State.Downloads = Downloads(b.Status.Downloads)
			p.State.GrabPending = b.Status.PendingGrab != nil
		},
	}
	Audiobooks = Kind[catalogv1.Audiobook, *catalogv1.Audiobook, *pb.Audiobook]{
		GVK: catalogv1.GroupVersion.WithKind("Audiobook"), Lifted: []string{"metadata"},
		Computed: append([]string{"files", "state.downloads", "state.grab_pending", "state.file_count"}, removal...),
		Unexposed: []string{
			"status.addOptionsApplied", "status.downloadNonces", "status.downloads",
			"status.fileRefs", "status.metadata.schemaVersion", "status.metadataDispatch", "status.pendingGrab",
			"status.searchAttempts", "status.searchDispatch",
		},
		Read: func(b *catalogv1.Audiobook, p *pb.Audiobook) {
			asked(b, p)
			p.State.Downloads = Downloads(b.Status.Downloads)
			p.State.GrabPending = b.Status.PendingGrab != nil
			p.State.FileCount = int32(len(b.Status.FileRefs)) //nolint:gosec // bounded by the status list's MaxItems
		},
	}
)

// Comic and Issue. What the provider says of an issue is kept in its
// status beside its state, and is lifted a field at a time.
var (
	Comics = Kind[catalogv1.Comic, *catalogv1.Comic, *pb.Comic]{
		GVK: catalogv1.GroupVersion.WithKind("Comic"), Lifted: []string{"metadata"},
		Computed: append([]string{"state.downloads"}, removal...),
		Unexposed: []string{
			"status.addOptionsApplied", "status.downloadNonces", "status.downloads",
			"status.metadata.schemaVersion", "status.metadataDispatch", "status.pendingGrabs",
			"status.volumeSearch.dispatch", "status.volumeSearch.seasons.seq",
		},
		Read: func(c *catalogv1.Comic, p *pb.Comic) {
			asked(c, p)
			p.State.Downloads = Downloads(c.Status.Downloads)
		},
	}
	Issues = Kind[catalogv1.Issue, *catalogv1.Issue, *pb.Issue]{
		GVK:      catalogv1.GroupVersion.WithKind("Issue"),
		Lifted:   []string{"sourceID", "title", "date", "storeDate", "overview", "coverURL", "credits", "sourceIDs", "volume"},
		Computed: []string{"files", "state.grab_pending"},
		Unexposed: []string{
			"status.fileRef", "status.pendingGrab", "status.searchAttempts", "status.searchDispatch",
		},
		Read: func(i *catalogv1.Issue, p *pb.Issue) { p.State.GrabPending = i.Status.PendingGrab != nil },
	}
)

// named is the name of a new item that names no id: made, as every other
// adder makes it, from what it is called and the id it is known by.
func named(kind, called, id string, make func() string) (string, error) {
	if called == "" || id == "" {
		return "", apierrors.NewBadRequest("a new " + kind + " names its id, or what it is called (in its metadata) and the id it is known by")
	}
	return make(), nil
}

// The names of the new items a create makes when it names no id.
func ArtistName(p *pb.Artist) (string, error) {
	return named("artist", p.GetMetadata().GetName(), p.GetMusicBrainzId(),
		func() string { return names.Artist(p.GetMetadata().GetName(), p.GetMusicBrainzId()) })
}

func AuthorName(p *pb.Author) (string, error) {
	return named("author", p.GetMetadata().GetName(), p.GetOpenLibraryId(),
		func() string { return names.Author(p.GetMetadata().GetName(), p.GetOpenLibraryId()) })
}

func BookName(p *pb.Book) (string, error) {
	return named("book", p.GetMetadata().GetTitle(), p.GetWorkId(),
		func() string { return names.Book(p.GetMetadata().GetTitle(), p.GetWorkId()) })
}

func AudiobookName(p *pb.Audiobook) (string, error) {
	return named("audiobook", p.GetMetadata().GetTitle(), p.GetAsin(),
		func() string { return names.Audiobook(p.GetMetadata().GetTitle(), p.GetAsin()) })
}

func ComicName(p *pb.Comic) (string, error) {
	if p.GetSource() == "" {
		return "", apierrors.NewBadRequest("a new comic names the source it is known to")
	}
	return named("comic", p.GetMetadata().GetTitle(), p.GetSourceId(),
		func() string { return names.Comic(p.GetMetadata().GetTitle(), p.GetSource(), p.GetSourceId()) })
}
