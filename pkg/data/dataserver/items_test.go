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
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/names"
)

// fileOf puts a file row in the library store for an item.
func (r *rig) fileOf(name string, ref commonv1.MediaRef, path string) {
	r.t.Helper()
	require.NoError(r.t, r.api.Create(r.t.Context(), &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: ref, Path: path, SizeBytes: 40 << 20,
			Quality: commonv1.Quality{Name: "FLAC", Source: commonv1.SourceUnknown},
		},
	}))
}

// status writes what a controller would have of an object made here.
func (r *rig) status(obj client.Object, set func()) {
	r.t.Helper()
	r.get(obj.GetName(), obj)
	set()
	require.NoError(r.t, r.api.Status().Update(r.t.Context(), obj))
}

// search is the Search request object a call made.
func (r *rig) search(id string) catalogv1.SearchSpec {
	r.t.Helper()
	var s catalogv1.Search
	r.get(id, &s)
	return s.Spec
}

// TestTheMusicLibraryIsArtistsAlbumsAndTracksWithTheirFiles (ADR-0028, the
// design's §3A): an artist is a custom resource and its albums rows of the
// library store; an album is answered with its tracks, each with its file;
// and both are added, listed, changed, refreshed, searched for and removed
// as a Movie is -- by the annotations and request objects their
// controllers act on.
func TestTheMusicLibraryIsArtistsAlbumsAndTracksWithTheirFiles(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()

	// An artist is added under the name every other adder gives it.
	made, err := r.c.Artists.CreateArtist(ctx, &pb.CreateArtistRequest{
		Artist: &pb.Artist{
			MusicBrainzId: "561d854a-6a28-4aa7-8c99-323e6ce46c2a", Monitored: ptr.To(true), QualityProfile: "lossless", RootFolder: "music",
			AddOptions: &pb.ArtistAddOptions{Monitor: pb.ArtistMonitor_ARTIST_MONITOR_LATEST},
			Metadata:   &pb.ArtistMetadata{Name: "Miles Davis", Overview: "not a person's to say"},
			State:      &pb.ArtistState{AlbumCount: 99},
		},
		SearchOnAdd: true,
	})
	require.NoError(t, err)
	miles := names.Artist("Miles Davis", "561d854a-6a28-4aa7-8c99-323e6ce46c2a")
	assert.Equal(t, miles, made.GetId())
	var artist catalogv1.Artist
	r.get(miles, &artist)
	assert.Equal(t, catalogv1.ArtistSpec{
		MusicBrainzID: "561d854a-6a28-4aa7-8c99-323e6ce46c2a", Monitored: ptr.To(true), QualityProfileRef: "lossless", RootFolderRef: "music",
		AddOptions: catalogv1.ArtistAddOptions{Monitor: catalogv1.ArtistMonitorLatest, SearchForMissing: ptr.To(true)},
		// The row's schema defaults what the create left out (ADR-0030).
		MonitorNewItems: "all",
		MetadataProfile: catalogv1.MusicMetadataProfile{PrimaryTypes: []string{"album", "ep"}, SecondaryTypes: []string{"studio"}, ReleaseStatuses: []string{"official"}},
	}, artist.Spec)
	assert.Equal(t, catalogv1.ArtistStatus{}, artist.Status, "the metadata and the state of a create are not written")
	_, err = r.c.Artists.CreateArtist(ctx, &pb.CreateArtistRequest{Artist: &pb.Artist{MusicBrainzId: "x"}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "nothing to name it by: %v", err)
	_, err = r.c.Artists.CreateArtist(ctx, &pb.CreateArtistRequest{Artist: &pb.Artist{Id: "coltrane", MusicBrainzId: "b625448e", Monitored: ptr.To(false), QualityProfile: "lossless", RootFolder: "music"}})
	require.NoError(t, err)

	r.status(&artist, func() {
		artist.Status.Metadata = &catalogv1.ArtistMetadata{Name: "Miles Davis", SortName: "Davis, Miles", Genres: []string{"jazz"}}
		artist.Status.Phase, artist.Status.AlbumCount = catalogv1.ContainerPhaseReady, 2
	})
	var other catalogv1.Artist
	other.Name = "coltrane"
	r.status(&other, func() {
		other.Status.Metadata = &catalogv1.ArtistMetadata{Name: "John Coltrane", SortName: "Coltrane, John"}
	})

	listed, err := r.c.Artists.ListArtists(ctx, &pb.ListArtistsRequest{IncludeTotal: true})
	require.NoError(t, err)
	require.Len(t, listed.GetArtists(), 2)
	assert.Equal(t, []string{"coltrane", miles}, []string{listed.GetArtists()[0].GetId(), listed.GetArtists()[1].GetId()}, "by sort name")
	assert.Equal(t, int64(2), listed.GetTotal())
	assert.Equal(t, "Miles Davis", listed.GetArtists()[1].GetMetadata().GetName())
	assert.Equal(t, pb.ContainerPhase_CONTAINER_PHASE_READY, listed.GetArtists()[1].GetState().GetPhase())
	listed, err = r.c.Artists.ListArtists(ctx, &pb.ListArtistsRequest{Query: "miles", Descending: true})
	require.NoError(t, err)
	require.Len(t, listed.GetArtists(), 1)
	listed, err = r.c.Artists.ListArtists(ctx, &pb.ListArtistsRequest{Monitored: ptr.To(false)})
	require.NoError(t, err)
	require.Len(t, listed.GetArtists(), 1)
	assert.Equal(t, "coltrane", listed.GetArtists()[0].GetId())

	// The artist's controller makes its albums; one has a track on disk.
	for _, a := range []struct {
		name, artist, title string
		released            time.Time
	}{
		{"kind-of-blue", miles, "Kind of Blue", time.Date(1959, 8, 17, 0, 0, 0, 0, time.UTC)},
		{"bitches-brew", miles, "Bitches Brew", time.Date(1970, 3, 30, 0, 0, 0, 0, time.UTC)},
		{"giant-steps", "coltrane", "Giant Steps", time.Date(1960, 2, 1, 0, 0, 0, 0, time.UTC)},
	} {
		album := &catalogv1.Album{
			ObjectMeta: metav1.ObjectMeta{Name: a.name, Namespace: ns},
			Spec:       catalogv1.AlbumSpec{ArtistRef: a.artist, ReleaseGroupID: "8e8a594f-2175-38c7-a871-abb68ec363e7", Monitored: ptr.To(true)},
		}
		require.NoError(t, r.api.Create(ctx, album))
		r.status(album, func() {
			album.Status.Phase = commonv1.LeafPhaseWanted
			album.Status.Metadata = &catalogv1.AlbumMetadata{Title: a.title, ReleaseDate: ptr.To(metav1.NewTime(a.released))}
			if a.name == "kind-of-blue" {
				album.Status.Tracks = []catalogv1.Track{
					{RecordingID: "rec-1", Medium: 1, Number: 1, Title: "So What", DurationMs: 562000, FileRef: ptr.To("so-what-file")},
					{RecordingID: "rec-2", Medium: 1, Number: 2, Title: "Freddie Freeloader"},
				}
				album.Status.TrackFileCount, album.Status.HasFile = 1, true
			}
		})
	}
	r.fileOf("so-what-file", commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: "kind-of-blue", Track: "rec-1"},
		"/data/media/music/Miles Davis/Kind of Blue/01 - So What.flac")

	// An album is its tracks, and a track its file.
	album, err := r.c.Albums.GetAlbum(ctx, &pb.GetAlbumRequest{Id: "kind-of-blue"})
	require.NoError(t, err)
	assert.Equal(t, miles, album.GetArtist())
	assert.Equal(t, "Kind of Blue", album.GetMetadata().GetTitle())
	assert.Equal(t, pb.LeafPhase_LEAF_PHASE_WANTED, album.GetState().GetPhase())
	require.Len(t, album.GetTracks(), 2)
	assert.Equal(t, "So What", album.GetTracks()[0].GetTitle())
	assert.Equal(t, "/data/media/music/Miles Davis/Kind of Blue/01 - So What.flac", album.GetTracks()[0].GetMediaFile().GetPath())
	assert.Nil(t, album.GetTracks()[1].GetMediaFile(), "a track that is not on disk has no file")

	of, err := r.c.Albums.ListAlbums(ctx, &pb.ListAlbumsRequest{Artist: miles, IncludeTotal: true})
	require.NoError(t, err)
	require.Len(t, of.GetAlbums(), 2, "one artist's albums")
	assert.Equal(t, []string{"kind-of-blue", "bitches-brew"}, []string{of.GetAlbums()[0].GetId(), of.GetAlbums()[1].GetId()}, "by release date")
	assert.Equal(t, int64(2), of.GetTotal())
	assert.Nil(t, of.GetAlbums()[0].GetTracks()[0].GetMediaFile(), "a list carries no files unless asked")
	of, err = r.c.Albums.ListAlbums(ctx, &pb.ListAlbumsRequest{Artist: miles, Descending: true, IncludeFiles: true, PageSize: 1})
	require.NoError(t, err)
	require.Len(t, of.GetAlbums(), 1)
	assert.Equal(t, "bitches-brew", of.GetAlbums()[0].GetId())
	of, err = r.c.Albums.ListAlbums(ctx, &pb.ListAlbumsRequest{Artist: miles, PageToken: of.GetNextPageToken(), Descending: true, IncludeFiles: true, PageSize: 1})
	require.NoError(t, err)
	require.Len(t, of.GetAlbums(), 1)
	assert.NotNil(t, of.GetAlbums()[0].GetTracks()[0].GetMediaFile())
	every, err := r.c.Albums.ListAlbums(ctx, &pb.ListAlbumsRequest{Query: "giant"})
	require.NoError(t, err)
	require.Len(t, every.GetAlbums(), 1)
	assert.Equal(t, "giant-steps", every.GetAlbums()[0].GetId())

	// A change by mask leaves the rest, and the row's status, alone.
	changed, err := r.c.Albums.UpdateAlbum(ctx, &pb.UpdateAlbumRequest{
		Album: &pb.Album{Id: "kind-of-blue", Monitored: ptr.To(false)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored"}},
	})
	require.NoError(t, err)
	assert.False(t, changed.GetMonitored())
	var stored catalogv1.Album
	r.get("kind-of-blue", &stored)
	assert.Equal(t, miles, stored.Spec.ArtistRef)
	assert.Equal(t, ptr.To(false), stored.Spec.Monitored)
	assert.Len(t, stored.Status.Tracks, 2)
	_, err = r.c.Albums.UpdateAlbum(ctx, &pb.UpdateAlbumRequest{
		Album: &pb.Album{Id: "kind-of-blue"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"tracks"}},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "its tracks are the provider's: %v", err)

	// The requests: a refresh and a removal are annotations, a search a
	// Search of the item.
	_, err = r.c.Albums.RefreshAlbumMetadata(ctx, &pb.RefreshAlbumMetadataRequest{Id: "kind-of-blue"})
	require.NoError(t, err)
	found, err := r.c.Albums.SearchAlbum(ctx, &pb.SearchAlbumRequest{Id: "kind-of-blue"})
	require.NoError(t, err)
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: "kind-of-blue"}, r.search(found.GetSearch()).MediaRef)
	_, err = r.c.Albums.DeleteAlbum(ctx, &pb.DeleteAlbumRequest{Id: "kind-of-blue", DeleteFiles: true})
	require.NoError(t, err)
	r.get("kind-of-blue", &stored)
	assert.Equal(t, "1796200000", stored.Annotations[catalogv1.AnnotationRefreshMetadata])
	assert.Equal(t, catalogv1.DeleteFiles, stored.Annotations[catalogv1.AnnotationDelete])
	album, err = r.c.Albums.GetAlbum(ctx, &pb.GetAlbumRequest{Id: "kind-of-blue"})
	require.NoError(t, err)
	assert.True(t, album.GetState().GetDeleteRequested(), "asked for, and there until it is carried out")

	whole, err := r.c.Artists.SearchArtist(ctx, &pb.SearchArtistRequest{Id: miles})
	require.NoError(t, err)
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindArtist, Name: miles}, r.search(whole.GetSearch()).MediaRef)
	_, err = r.c.Artists.DeleteArtist(ctx, &pb.DeleteArtistRequest{Id: miles, AddExclusion: true})
	require.NoError(t, err)
	r.get(miles, &artist)
	assert.Equal(t, catalogv1.DeleteRecords, artist.Annotations[catalogv1.AnnotationDelete])
	assert.Equal(t, "true", artist.Annotations[catalogv1.AnnotationDeleteAddExclusion])
	_, err = r.c.Albums.SearchAlbum(ctx, &pb.SearchAlbumRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Albums.GetAlbum(ctx, &pb.GetAlbumRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}

// TestBooksAudiobooksAndComicsAreServedWithTheirFiles (§3A): the book and
// comic libraries as the music one is -- an author's books, a book with its
// file, an audiobook with its parts, a comic's issues in the order of their
// numbers, each with its file.
func TestBooksAudiobooksAndComicsAreServedWithTheirFiles(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()

	author, err := r.c.Authors.CreateAuthor(ctx, &pb.CreateAuthorRequest{Author: &pb.Author{
		OpenLibraryId: "OL21594A", QualityProfile: "ebook", RootFolder: "books", Metadata: &pb.AuthorMetadata{Name: "Ursula K. Le Guin"},
		MonitorNewItems: pb.MonitorNewChildren_MONITOR_NEW_CHILDREN_ALL,
	}})
	require.NoError(t, err)
	assert.Equal(t, names.Author("Ursula K. Le Guin", "OL21594A"), author.GetId())

	// A book is added under an author, or alone.
	book, err := r.c.Books.CreateBook(ctx, &pb.CreateBookRequest{Book: &pb.Book{
		Author: ptr.To(author.GetId()), WorkId: "OL59800W", Monitored: ptr.To(true), Metadata: &pb.BookMetadata{Title: "The Dispossessed"},
	}})
	require.NoError(t, err)
	assert.Equal(t, names.Book("The Dispossessed", "OL59800W"), book.GetId())
	_, err = r.c.Books.CreateBook(ctx, &pb.CreateBookRequest{Book: &pb.Book{
		Id: "dune", WorkId: "OL893415W", QualityProfile: ptr.To("ebook"), RootFolder: ptr.To("books"),
	}})
	require.NoError(t, err)
	var b catalogv1.Book
	b.Name = book.GetId()
	r.status(&b, func() {
		b.Status.Metadata = &catalogv1.BookMetadata{Title: "The Dispossessed"}
		b.Status.Phase, b.Status.HasFile, b.Status.FileRef, b.Status.FileFormat = commonv1.LeafPhaseImported, true, ptr.To("dispossessed-file"), "epub"
	})
	assert.Equal(t, ptr.To(author.GetId()), b.Spec.AuthorRef)
	r.fileOf("dispossessed-file", commonv1.MediaRef{Kind: commonv1.MediaKindBook, Name: b.Name}, "/data/media/books/The Dispossessed.epub")
	got, err := r.c.Books.GetBook(ctx, &pb.GetBookRequest{Id: b.Name})
	require.NoError(t, err)
	require.Len(t, got.GetFiles(), 1)
	assert.Equal(t, "/data/media/books/The Dispossessed.epub", got.GetFiles()[0].GetPath())
	assert.Equal(t, "epub", got.GetState().GetFileFormat())
	of, err := r.c.Books.ListBooks(ctx, &pb.ListBooksRequest{Author: author.GetId(), IncludeFiles: true})
	require.NoError(t, err)
	require.Len(t, of.GetBooks(), 1, "one author's books")
	assert.Len(t, of.GetBooks()[0].GetFiles(), 1)
	all, err := r.c.Books.ListBooks(ctx, &pb.ListBooksRequest{})
	require.NoError(t, err)
	assert.Len(t, all.GetBooks(), 2)
	assert.Empty(t, all.GetBooks()[0].GetFiles())
	onDisk, err := r.c.Books.ListBooks(ctx, &pb.ListBooksRequest{HasFile: new(true)})
	require.NoError(t, err)
	require.Len(t, onDisk.GetBooks(), 1, "has_file picks the book with a file")
	assert.Equal(t, b.Name, onDisk.GetBooks()[0].GetId())
	found, err := r.c.Books.SearchBook(ctx, &pb.SearchBookRequest{Id: "dune"})
	require.NoError(t, err)
	assert.Equal(t, commonv1.MediaKindBook, r.search(found.GetSearch()).MediaRef.Kind)

	// An audiobook's files are its parts, in their order.
	audio, err := r.c.Audiobooks.CreateAudiobook(ctx, &pb.CreateAudiobookRequest{
		Audiobook:   &pb.Audiobook{Asin: "B002V1BPOQ", Region: "us", QualityProfile: "audio", RootFolder: "audiobooks", Metadata: &pb.AudiobookMetadata{Title: "Dune"}},
		SearchOnAdd: true,
	})
	require.NoError(t, err)
	var a catalogv1.Audiobook
	a.Name = audio.GetId()
	r.status(&a, func() { a.Status.FileRefs, a.Status.PartCount = []string{"dune-part-2", "dune-part-1"}, 2 })
	assert.Equal(t, ptr.To(true), a.Spec.AddOptions.SearchForMissing)
	r.fileOf("dune-part-1", commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: a.Name}, "/data/media/audiobooks/Dune/Dune - 01.m4b")
	r.fileOf("dune-part-2", commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: a.Name}, "/data/media/audiobooks/Dune/Dune - 02.m4b")
	heard, err := r.c.Audiobooks.GetAudiobook(ctx, &pb.GetAudiobookRequest{Id: a.Name})
	require.NoError(t, err)
	require.Len(t, heard.GetFiles(), 2)
	assert.Equal(t, "/data/media/audiobooks/Dune/Dune - 01.m4b", heard.GetFiles()[0].GetPath(),
		"in the order its parts play, whatever order the audiobook names them in: parts with no number, by path")
	assert.Equal(t, int32(2), heard.GetState().GetFileCount())
	// A part its tags number plays before the ones with no number,
	// wherever its path sorts.
	require.NoError(t, r.api.Create(ctx, &catalogv1.MediaFile{
		ObjectMeta: metav1.ObjectMeta{Name: "dune-prologue", Namespace: ns},
		Spec: catalogv1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindAudiobook, Name: a.Name},
			Path:     "/data/media/audiobooks/Dune/Dune - Prologue.m4b", SizeBytes: 1 << 20, PartIndex: 1,
			Quality: commonv1.Quality{Name: "M4B", Source: commonv1.SourceUnknown},
		},
	}))
	r.status(&a, func() { a.Status.FileRefs = []string{"dune-part-2", "dune-part-1", "dune-prologue", "dune-gone"} })
	heard, err = r.c.Audiobooks.GetAudiobook(ctx, &pb.GetAudiobookRequest{Id: a.Name})
	require.NoError(t, err)
	var order []string
	for _, f := range heard.GetFiles() {
		order = append(order, f.GetId())
	}
	assert.Equal(t, []string{"dune-prologue", "dune-part-1", "dune-part-2"}, order)
	assert.Equal(t, int32(1), heard.GetFiles()[0].GetPartIndex())
	assert.Equal(t, int32(4), heard.GetState().GetFileCount(), "the files it names, one of them gone")

	// A comic's issues, in the order of their numbers.
	comic, err := r.c.Comics.CreateComic(ctx, &pb.CreateComicRequest{Comic: &pb.Comic{
		Source: "comicvine", SourceId: "18166", Kind: pb.ComicKind_COMIC_KIND_COMIC, QualityProfile: "comics", RootFolder: "comics",
		Metadata: &pb.ComicMetadata{Title: "Saga"},
	}})
	require.NoError(t, err)
	assert.Equal(t, names.Comic("Saga", "comicvine", "18166"), comic.GetId())
	_, err = r.c.Comics.CreateComic(ctx, &pb.CreateComicRequest{Comic: &pb.Comic{SourceId: "1", Metadata: &pb.ComicMetadata{Title: "X"}}})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "no source: %v", err)
	for _, i := range []struct {
		number string
		centis int32
		file   string
	}{{"10", 1000, ""}, {"2", 200, "saga-2-file"}, {"1", 100, ""}} {
		issue := &catalogv1.Issue{
			ObjectMeta: metav1.ObjectMeta{Name: "saga-" + i.number, Namespace: ns},
			Spec:       catalogv1.IssueSpec{ComicRef: comic.GetId(), Number: i.number, CalculatedNumberCentis: i.centis, Monitored: ptr.To(true)},
		}
		require.NoError(t, r.api.Create(ctx, issue))
		r.status(issue, func() {
			issue.Status.Title, issue.Status.Phase = "Chapter "+i.number, commonv1.LeafPhaseWanted
			if i.file != "" {
				issue.Status.FileRef, issue.Status.HasFile = &i.file, true
			}
		})
	}
	r.fileOf("saga-2-file", commonv1.MediaRef{Kind: commonv1.MediaKindIssue, Name: "saga-2"}, "/data/media/comics/Saga/Saga 002.cbz")
	issues, err := r.c.Issues.ListIssues(ctx, &pb.ListIssuesRequest{Comic: comic.GetId(), IncludeFiles: true})
	require.NoError(t, err)
	require.Len(t, issues.GetIssues(), 3)
	assert.Equal(t, []string{"1", "2", "10"}, []string{issues.GetIssues()[0].GetNumber(), issues.GetIssues()[1].GetNumber(), issues.GetIssues()[2].GetNumber()})
	assert.Equal(t, "Chapter 2", issues.GetIssues()[1].GetTitle(), "what the provider says of an issue is the issue's own")
	require.Len(t, issues.GetIssues()[1].GetFiles(), 1)
	assert.Equal(t, "/data/media/comics/Saga/Saga 002.cbz", issues.GetIssues()[1].GetFiles()[0].GetPath())
	// has_file picks the issues on disk, or the ones not (an OPDS feed
	// lists only what can be read, 2026-12-15 Plex sign-in design §3).
	held, err := r.c.Issues.ListIssues(ctx, &pb.ListIssuesRequest{Comic: comic.GetId(), HasFile: new(true)})
	require.NoError(t, err)
	require.Len(t, held.GetIssues(), 1)
	assert.Equal(t, "2", held.GetIssues()[0].GetNumber())
	missing, err := r.c.Issues.ListIssues(ctx, &pb.ListIssuesRequest{Comic: comic.GetId(), HasFile: new(false)})
	require.NoError(t, err)
	assert.Len(t, missing.GetIssues(), 2)
	_, err = r.c.Issues.UpdateIssue(ctx, &pb.UpdateIssueRequest{
		Issue: &pb.Issue{Id: "saga-10", Monitored: ptr.To(false)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"monitored"}},
	})
	require.NoError(t, err)
	var stored catalogv1.Issue
	r.get("saga-10", &stored)
	assert.Equal(t, ptr.To(false), stored.Spec.Monitored)
	assert.Equal(t, "10", stored.Spec.Number)
	assert.Equal(t, "Chapter 10", stored.Status.Title)
	_, err = r.c.Issues.UpdateIssue(ctx, &pb.UpdateIssueRequest{
		Issue: &pb.Issue{Id: "saga-10", Title: "mine"}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"title"}},
	})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "a title is the provider's: %v", err)
	single, err := r.c.Issues.SearchIssue(ctx, &pb.SearchIssueRequest{Id: "saga-10"})
	require.NoError(t, err)
	assert.Equal(t, &commonv1.MediaRef{Kind: commonv1.MediaKindIssue, Name: "saga-10"}, r.search(single.GetSearch()).MediaRef)
	_, err = r.c.Comics.RefreshComicMetadata(ctx, &pb.RefreshComicMetadataRequest{Id: comic.GetId()})
	require.NoError(t, err)
	_, err = r.c.Comics.DeleteComic(ctx, &pb.DeleteComicRequest{Id: comic.GetId()})
	require.NoError(t, err)
	gone, err := r.c.Comics.GetComic(ctx, &pb.GetComicRequest{Id: comic.GetId()})
	require.NoError(t, err)
	assert.True(t, gone.GetState().GetDeleteRequested())
}

// TestAFileIsReadAndAskedOfByItsOwnService (§3A; ADR-0016): the files of
// an item are listed for it, and what a person asks of a file -- of its
// transcode, its subtitles, its probe -- is the annotation on the file's
// row the remediation loop's planners read: a nonce for a request made
// once, a value kept for a standing one.
func TestAFileIsReadAndAskedOfByItsOwnService(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	movie := commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}
	r.fileOf("heat-b", movie, "/data/media/movies/Heat (1995)/Heat (1995) - b.mp4")
	r.fileOf("heat-a", movie, "/data/media/movies/Heat (1995)/Heat (1995) - a.mp4")
	r.fileOf("heat-album", commonv1.MediaRef{Kind: commonv1.MediaKindAlbum, Name: "heat"}, "/data/media/music/Heat/01.flac")
	r.fileOf("ronin-a", commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "ronin"}, "/data/media/movies/Ronin (1998)/Ronin.mp4")
	var mf catalogv1.MediaFile
	mf.Name = "heat-a"
	r.status(&mf, func() {
		mf.Status.Transcode = &catalogv1.TranscodeState{Phase: catalogv1.TranscodePhaseFailed, Reason: "EncoderError", Attempts: 3, Blocked: true, Priority: 5}
		mf.Status.Sidecars = []catalogv1.Sidecar{{Name: "Heat (1995) - a.en.srt", Language: "en"}}
	})

	got, err := r.c.Files.GetFile(ctx, &pb.GetFileRequest{Id: "heat-a"})
	require.NoError(t, err)
	assert.Equal(t, "/data/media/movies/Heat (1995)/Heat (1995) - a.mp4", got.GetPath())
	assert.Equal(t, pb.MediaKind_MEDIA_KIND_MOVIE, got.GetMedia().GetKind())
	assert.Equal(t, "heat", got.GetMedia().GetName())
	assert.Equal(t, pb.TranscodePhase_TRANSCODE_PHASE_FAILED, got.GetTranscode().GetPhase())
	assert.True(t, got.GetTranscode().GetBlocked())
	assert.Equal(t, int32(5), got.GetTranscode().GetPriority())
	assert.Equal(t, "en", got.GetSidecars()[0].GetLanguage())

	// An item's files, in the order of their paths; a kind tells two
	// items of one name apart.
	of, err := r.c.Files.ListFiles(ctx, &pb.ListFilesRequest{Media: "heat", MediaKind: pb.MediaKind_MEDIA_KIND_MOVIE})
	require.NoError(t, err)
	require.Len(t, of.GetFiles(), 2)
	assert.Equal(t, []string{"heat-a", "heat-b"}, []string{of.GetFiles()[0].GetId(), of.GetFiles()[1].GetId()})
	named, err := r.c.Files.ListFiles(ctx, &pb.ListFilesRequest{Media: "heat"})
	require.NoError(t, err)
	assert.Len(t, named.GetFiles(), 3)
	// With no item, every file, by id; a kind alone names no item.
	every, err := r.c.Files.ListFiles(ctx, &pb.ListFilesRequest{PageSize: 2})
	require.NoError(t, err)
	require.Len(t, every.GetFiles(), 2, "paged")
	require.NotEmpty(t, every.GetNextPageToken())
	rest, err := r.c.Files.ListFiles(ctx, &pb.ListFilesRequest{PageSize: 500, PageToken: every.GetNextPageToken()})
	require.NoError(t, err)
	assert.Len(t, append(every.GetFiles(), rest.GetFiles()...), 4, "heat's three and ronin's")
	_, err = r.c.Files.ListFiles(ctx, &pb.ListFilesRequest{MediaKind: pb.MediaKind_MEDIA_KIND_MOVIE})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	// The requests made once: each a nonce of the time it was asked.
	_, err = r.c.Files.RetryTranscode(ctx, &pb.RetryTranscodeRequest{Id: "heat-a"})
	require.NoError(t, err)
	_, err = r.c.Files.CancelTranscode(ctx, &pb.CancelTranscodeRequest{Id: "heat-a"})
	require.NoError(t, err)
	_, err = r.c.Files.SearchSubtitles(ctx, &pb.SearchSubtitlesRequest{Id: "heat-a"})
	require.NoError(t, err)
	_, err = r.c.Files.ReprobeFile(ctx, &pb.ReprobeFileRequest{Id: "heat-a"})
	require.NoError(t, err)
	r.get("heat-a", &mf)
	for _, key := range []string{catalogv1.AnnotationTranscodeRetry, catalogv1.AnnotationTranscodeCancel, catalogv1.AnnotationSubtitleSearch, catalogv1.AnnotationReprobe} {
		assert.Equal(t, "1796200000000", mf.Annotations[key], key)
		assert.True(t, catalogv1.ValidNonce(mf.Annotations[key]), key)
	}
	assert.Equal(t, int32(3), mf.Status.Transcode.Attempts, "a request leaves the file's status alone")

	// The standing ones: what the request carries is set, the rest left.
	_, err = r.c.Files.SetTranscodeOptions(ctx, &pb.SetTranscodeOptionsRequest{
		Id: "heat-a", Suspended: ptr.To(true), Priority: ptr.To(int32(-3)), Hardware: pb.Hardware_HARDWARE_NVIDIA, Excluded: ptr.To(true),
	})
	require.NoError(t, err)
	r.get("heat-a", &mf)
	assert.Equal(t, "true", mf.Annotations[catalogv1.AnnotationTranscodeSuspend])
	assert.Equal(t, "-3", mf.Annotations[catalogv1.AnnotationTranscodePriority])
	assert.Equal(t, "nvidia", mf.Annotations[catalogv1.AnnotationTranscodeHardware])
	assert.Equal(t, "true", mf.Annotations[catalogv1.AnnotationTranscodeExclude])
	_, err = r.c.Files.SetTranscodeOptions(ctx, &pb.SetTranscodeOptionsRequest{
		Id: "heat-a", Suspended: ptr.To(false), ClearPriority: true, Upgradeable: ptr.To(true),
	})
	require.NoError(t, err)
	r.get("heat-a", &mf)
	assert.NotContains(t, mf.Annotations, catalogv1.AnnotationTranscodeSuspend)
	assert.NotContains(t, mf.Annotations, catalogv1.AnnotationTranscodePriority)
	assert.Equal(t, "nvidia", mf.Annotations[catalogv1.AnnotationTranscodeHardware], "an option the request leaves unset is left")
	assert.Equal(t, "true", mf.Annotations[catalogv1.AnnotationTranscodeExclude])
	assert.Equal(t, "true", mf.Annotations[catalogv1.AnnotationUpgradeable])
	_, err = r.c.Files.SetTranscodeOptions(ctx, &pb.SetTranscodeOptionsRequest{Id: "heat-a", ClearHardware: true})
	require.NoError(t, err)
	r.get("heat-a", &mf)
	assert.NotContains(t, mf.Annotations, catalogv1.AnnotationTranscodeHardware)

	for name, bad := range map[string]*pb.SetTranscodeOptionsRequest{
		"nothing":         {Id: "heat-a"},
		"set and clear":   {Id: "heat-a", Priority: ptr.To(int32(1)), ClearPriority: true},
		"two encoders":    {Id: "heat-a", Hardware: pb.Hardware_HARDWARE_CPU, ClearHardware: true},
		"no such encoder": {Id: "heat-a", Hardware: pb.Hardware(77)},
	} {
		_, err = r.c.Files.SetTranscodeOptions(ctx, bad)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	_, err = r.c.Files.RetryTranscode(ctx, &pb.RetryTranscodeRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = r.c.Files.GetFile(ctx, &pb.GetFileRequest{Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
}
