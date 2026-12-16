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

package plex

import (
	"context"
	"path"
	"strconv"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
)

// Index is what the provider asks of the library: lookups, each of one item
// or of the few that answer one question. It has no method that answers the
// library, a kind of it or a part of it chosen by anything but a key: the
// provider holds nothing of the library and computes nothing over it (the
// stateless ui design, 2026-12-03, phase 4). [LookupIndex] answers it from
// the data service's LookupService, for one request.
//
// A lookup that finds nothing answers false (or none); one whose service
// failed ends the request in a 500 -- never "not found", which Plex would
// take as the item's removal.
type Index interface {
	// Namespace is the namespace every object of the index is of; a name
	// lookup in another finds nothing.
	Namespace() string
	// Music reports whether the music and audiobook lookups answer: with
	// no music provider every one answers "not found".
	Music() bool

	// ByUID is the Movie, Series, Episode (or, with music, Artist, Album,
	// Author or Audiobook) with the given UID. A season has no object.
	ByUID(uid string) (proto.Message, bool)
	MovieByUID(uid string) (*pb.Movie, bool)
	SeriesByUID(uid string) (*pb.Series, bool)
	EpisodeByUID(uid string) (*pb.Episode, bool)
	ArtistByUID(uid string) (*pb.Artist, bool)
	AlbumByUID(uid string) (*pb.Album, bool)
	AuthorByUID(uid string) (*pb.Author, bool)
	AudiobookByUID(uid string) (*pb.Audiobook, bool)

	// ByTMDB, ByIMDb: the movie or series (kind) holding the provider id.
	ByTMDB(kind mediakind.Kind, id int64) (proto.Message, bool)
	ByIMDb(kind mediakind.Kind, id string) (proto.Message, bool)
	ByTVDB(id int64) (*pb.Series, bool)
	// ByMBID is an artist or an album by its MusicBrainz id; ByASIN an
	// audiobook by its ASIN.
	ByMBID(kind mediakind.Kind, id string) (proto.Message, bool)
	ByASIN(asin string) (*pb.Audiobook, bool)
	// ByPlexID is what a Plex metadata id names, in ParseKey's shape; an
	// id two items claim names neither.
	ByPlexID(id string) (uid string, season int32, isSeason, ok bool)

	// Episodes are a series' episodes; SeriesOfEpisode the reverse.
	Episodes(seriesUID string) []*pb.Episode
	SeriesOfEpisode(episodeUID string) (*pb.Series, bool)
	// AlbumsOf are an artist's albums by release date then title;
	// ArtistOfAlbum the reverse. AudiobooksOf and AuthorOfAudiobook are
	// the same for an author.
	AlbumsOf(artistUID string) []*pb.Album
	ArtistOfAlbum(albumUID string) (*pb.Artist, bool)
	AudiobooksOf(authorUID string) []*pb.Audiobook
	AuthorOfAudiobook(audiobookUID string) (*pb.Author, bool)

	// FilesEndingWith are the movie and episode MediaFiles (and, with
	// music, the album and audiobook ones) whose path ends with "/"+rel.
	FilesEndingWith(rel string) []*pb.MediaFile

	// The object a reference of the namespace names.
	MovieByName(namespace, name string) (*pb.Movie, bool)
	SeriesByName(namespace, name string) (*pb.Series, bool)
	EpisodeByName(namespace, name string) (*pb.Episode, bool)
	ArtistByName(namespace, name string) (*pb.Artist, bool)
	AlbumByName(namespace, name string) (*pb.Album, bool)
	AuthorByName(namespace, name string) (*pb.Author, bool)
	AudiobookByName(namespace, name string) (*pb.Audiobook, bool)
	// MediaFileByName is an album's or an audiobook's file, with music.
	MediaFileByName(namespace, name string) (*pb.MediaFile, bool)

	// The items of a kind having a title key (pkg/plex/titles): VideoNorm
	// of a movie's or show's title, NameNorm of a music or book name.
	MatchMovies(key string) []*pb.Movie
	MatchSeries(key string) []*pb.Series
	MatchArtists(key string) []*pb.Artist
	MatchAlbums(key string) []*pb.Album
	MatchAuthors(key string) []*pb.Author
	MatchAudiobooks(key string) []*pb.Audiobook

	// CollectionMovies are a TMDB collection's movies, oldest first;
	// CollectionByPlexID resolves a collection's Plex id to its TMDB id
	// (an id two collections claim names neither); CollectionsNamed are
	// the collections whose name has the key, by TMDB id.
	CollectionMovies(tmdbID int64) []*pb.Movie
	CollectionByPlexID(id string) (int64, bool)
	CollectionsNamed(key string) []*pb.MovieCollection

	// UnlinkedAudiobooks are the audiobooks no author holds under the
	// first author's name (by release date, then title). UnlinkedAuthors
	// are the names such audiobooks are under, with them: the audiobooks
	// root's synthetic artists, which a ratingKey names by a hash of the
	// name and so cannot be asked for by it. Neither is the library.
	UnlinkedAudiobooks(name string) []*pb.Audiobook
	UnlinkedAuthors() []*pb.UnlinkedAuthor

	// EachPoster reads the movies' and series' posters a page at a time,
	// in the service's order, handing each to fn as it is read; nothing is
	// held beyond the page.
	EachPoster(fn func(*pb.ItemPoster))
}

// IndexFunc returns the [Index] one request reads through; it holds
// nothing between requests.
type IndexFunc func(context.Context) (Index, error)

// postersPage is how many posters one call of the service answers.
const postersPage = 500

// lookupFailure is a lookup the service could not answer, carried by panic
// out of an [Index] method (which has no error to return, so that no caller
// can take a failure for "not found") to [Handler]'s recover, which
// answers 500.
type lookupFailure struct{ err error }

// LookupIndex is an [IndexFunc] over the data service's LookupService, in
// namespace ns; with music the music and audiobook lookups answer.
func LookupIndex(c pb.LookupServiceClient, ns string, music bool) IndexFunc {
	return func(ctx context.Context) (Index, error) {
		return &lookupIndex{ctx: ctx, c: c, ns: ns, music: music}, nil
	}
}

// lookupIndex is [Index] over the service, bound to one request's context.
type lookupIndex struct {
	ctx   context.Context
	c     pb.LookupServiceClient
	ns    string
	music bool
}

func (x *lookupIndex) Namespace() string { return x.ns }
func (x *lookupIndex) Music() bool       { return x.music }

// fail ends the request: err is not "not found".
func fail(err error) { panic(lookupFailure{err}) }

// missing reports whether err is the service saying there is no such item.
func missing(err error) bool { return status.Code(err) == codes.NotFound }

// item asks for one item; nil for none.
func (x *lookupIndex) item(req *pb.LookupItemRequest) *pb.LookupItemResponse {
	resp, err := x.c.LookupItem(x.ctx, req)
	if err != nil {
		if missing(err) {
			return nil
		}
		fail(err)
	}
	return resp
}

func (x *lookupIndex) byUID(uid string, kind mediakind.Kind) *pb.LookupItemResponse {
	if uid == "" {
		return nil
	}
	req := &pb.LookupItemRequest{Key: &pb.LookupItemRequest_Uid{Uid: uid}}
	if kind != "" {
		req.Kind = cards.KindEnum(kind)
	}
	return x.item(req)
}

func (x *lookupIndex) external(kind mediakind.Kind, source, id string) *pb.LookupItemResponse {
	if id == "" {
		return nil
	}
	return x.item(&pb.LookupItemRequest{Key: &pb.LookupItemRequest_External{External: &pb.ExternalID{Kind: cards.KindEnum(kind), Source: source, Id: id}}})
}

// byName is the item of kind ("" for a file) the name names in namespace.
func (x *lookupIndex) byName(namespace string, kind mediakind.Kind, name string) *pb.LookupItemResponse {
	if namespace != x.ns || name == "" {
		return nil
	}
	ref := &pb.LibraryItemRef{Name: name}
	if kind != "" {
		ref.Kind = cards.KindEnum(kind)
	}
	return x.item(&pb.LookupItemRequest{Key: &pb.LookupItemRequest_Name{Name: ref}})
}

// musicKind reports whether k is one of the music and audiobook roots'.
func musicKind(k mediakind.Kind) bool {
	switch k {
	case mediakind.Artist, mediakind.Album, mediakind.Author, mediakind.Audiobook:
		return true
	}
	return false
}

func (x *lookupIndex) ByUID(uid string) (proto.Message, bool) {
	r := x.byUID(uid, "")
	switch v := r.GetItem().(type) {
	case *pb.LookupItemResponse_Movie:
		return v.Movie, true
	case *pb.LookupItemResponse_Series:
		return v.Series, true
	case *pb.LookupItemResponse_Episode:
		return v.Episode, true
	case *pb.LookupItemResponse_Artist:
		return v.Artist, x.music
	case *pb.LookupItemResponse_Album:
		return v.Album, x.music
	case *pb.LookupItemResponse_Author:
		return v.Author, x.music
	case *pb.LookupItemResponse_Audiobook:
		return v.Audiobook, x.music
	}
	return nil, false
}

func (x *lookupIndex) MovieByUID(uid string) (*pb.Movie, bool) {
	m := x.byUID(uid, mediakind.Movie).GetMovie()
	return m, m != nil
}

func (x *lookupIndex) SeriesByUID(uid string) (*pb.Series, bool) {
	s := x.byUID(uid, mediakind.Series).GetSeries()
	return s, s != nil
}

func (x *lookupIndex) EpisodeByUID(uid string) (*pb.Episode, bool) {
	e := x.byUID(uid, mediakind.Episode).GetEpisode()
	return e, e != nil
}

func (x *lookupIndex) ArtistByUID(uid string) (*pb.Artist, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byUID(uid, mediakind.Artist).GetArtist()
	return a, a != nil
}

func (x *lookupIndex) AlbumByUID(uid string) (*pb.Album, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byUID(uid, mediakind.Album).GetAlbum()
	return a, a != nil
}

func (x *lookupIndex) AuthorByUID(uid string) (*pb.Author, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byUID(uid, mediakind.Author).GetAuthor()
	return a, a != nil
}

func (x *lookupIndex) AudiobookByUID(uid string) (*pb.Audiobook, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byUID(uid, mediakind.Audiobook).GetAudiobook()
	return a, a != nil
}

// answer is the movie or series r holds, as a message.
func answer(r *pb.LookupItemResponse) (proto.Message, bool) {
	switch v := r.GetItem().(type) {
	case *pb.LookupItemResponse_Movie:
		return v.Movie, true
	case *pb.LookupItemResponse_Series:
		return v.Series, true
	case *pb.LookupItemResponse_Artist:
		return v.Artist, true
	case *pb.LookupItemResponse_Album:
		return v.Album, true
	}
	return nil, false
}

func (x *lookupIndex) ByTMDB(kind mediakind.Kind, id int64) (proto.Message, bool) {
	if kind != mediakind.Movie && kind != mediakind.Series || id == 0 {
		return nil, false
	}
	return answer(x.external(kind, "tmdb", strconv.FormatInt(id, 10)))
}

func (x *lookupIndex) ByIMDb(kind mediakind.Kind, id string) (proto.Message, bool) {
	if kind != mediakind.Movie && kind != mediakind.Series {
		return nil, false
	}
	return answer(x.external(kind, "imdb", id))
}

func (x *lookupIndex) ByTVDB(id int64) (*pb.Series, bool) {
	if id == 0 {
		return nil, false
	}
	s := x.external(mediakind.Series, "tvdb", strconv.FormatInt(id, 10)).GetSeries()
	return s, s != nil
}

func (x *lookupIndex) ByMBID(kind mediakind.Kind, id string) (proto.Message, bool) {
	if !x.music || kind != mediakind.Artist && kind != mediakind.Album {
		return nil, false
	}
	return answer(x.external(kind, "musicbrainz", id))
}

func (x *lookupIndex) ByASIN(asin string) (*pb.Audiobook, bool) {
	if !x.music {
		return nil, false
	}
	a := x.external(mediakind.Audiobook, "asin", asin).GetAudiobook()
	return a, a != nil
}

func (x *lookupIndex) ByPlexID(id string) (uid string, season int32, isSeason, ok bool) {
	if id == "" {
		return "", 0, false, false
	}
	r := x.item(&pb.LookupItemRequest{Key: &pb.LookupItemRequest_PlexId{PlexId: id}})
	switch v := r.GetItem().(type) {
	case *pb.LookupItemResponse_Movie:
		uid = v.Movie.GetUid()
	case *pb.LookupItemResponse_Series:
		uid = v.Series.GetUid()
	case *pb.LookupItemResponse_Episode:
		uid = v.Episode.GetUid()
	default:
		return "", 0, false, false
	}
	return uid, r.GetSeason(), r.GetIsSeason(), true
}

// children asks for a parent's children; none for no such parent.
func (x *lookupIndex) children(uid string) *pb.ListChildrenResponse {
	if uid == "" {
		return nil
	}
	resp, err := x.c.ListChildren(x.ctx, &pb.ListChildrenRequest{ParentUid: uid})
	if err != nil {
		if missing(err) {
			return nil
		}
		fail(err)
	}
	return resp
}

func (x *lookupIndex) Episodes(seriesUID string) []*pb.Episode {
	return x.children(seriesUID).GetEpisodes()
}

func (x *lookupIndex) SeriesOfEpisode(episodeUID string) (*pb.Series, bool) {
	ep, ok := x.EpisodeByUID(episodeUID)
	if !ok {
		return nil, false
	}
	s := x.byName(x.ns, mediakind.Series, ep.GetSeries()).GetSeries()
	return s, s != nil
}

func (x *lookupIndex) AlbumsOf(artistUID string) []*pb.Album {
	if !x.music {
		return nil
	}
	return x.children(artistUID).GetAlbums()
}

func (x *lookupIndex) ArtistOfAlbum(albumUID string) (*pb.Artist, bool) {
	al, ok := x.AlbumByUID(albumUID)
	if !ok {
		return nil, false
	}
	return x.ArtistByName(x.ns, al.GetArtist())
}

func (x *lookupIndex) AudiobooksOf(authorUID string) []*pb.Audiobook {
	if !x.music {
		return nil
	}
	return x.children(authorUID).GetAudiobooks()
}

func (x *lookupIndex) AuthorOfAudiobook(audiobookUID string) (*pb.Author, bool) {
	ab, ok := x.AudiobookByUID(audiobookUID)
	if !ok {
		return nil, false
	}
	return x.AuthorByName(x.ns, ab.GetAuthor())
}

func (x *lookupIndex) FilesEndingWith(rel string) []*pb.MediaFile {
	if path.Clean("/"+rel) == "/" {
		return nil
	}
	kinds := []pb.MediaKind{pb.MediaKind_MEDIA_KIND_MOVIE, pb.MediaKind_MEDIA_KIND_EPISODE}
	if x.music {
		kinds = append(kinds, pb.MediaKind_MEDIA_KIND_ALBUM, pb.MediaKind_MEDIA_KIND_AUDIOBOOK)
	}
	resp, err := x.c.FindFiles(x.ctx, &pb.FindFilesRequest{Tail: rel, Kinds: kinds})
	if err != nil {
		fail(err)
	}
	return resp.GetFiles()
}

func (x *lookupIndex) MovieByName(namespace, name string) (*pb.Movie, bool) {
	m := x.byName(namespace, mediakind.Movie, name).GetMovie()
	return m, m != nil
}

func (x *lookupIndex) SeriesByName(namespace, name string) (*pb.Series, bool) {
	s := x.byName(namespace, mediakind.Series, name).GetSeries()
	return s, s != nil
}

func (x *lookupIndex) EpisodeByName(namespace, name string) (*pb.Episode, bool) {
	e := x.byName(namespace, mediakind.Episode, name).GetEpisode()
	return e, e != nil
}

func (x *lookupIndex) ArtistByName(namespace, name string) (*pb.Artist, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byName(namespace, mediakind.Artist, name).GetArtist()
	return a, a != nil
}

func (x *lookupIndex) AlbumByName(namespace, name string) (*pb.Album, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byName(namespace, mediakind.Album, name).GetAlbum()
	return a, a != nil
}

func (x *lookupIndex) AuthorByName(namespace, name string) (*pb.Author, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byName(namespace, mediakind.Author, name).GetAuthor()
	return a, a != nil
}

func (x *lookupIndex) AudiobookByName(namespace, name string) (*pb.Audiobook, bool) {
	if !x.music {
		return nil, false
	}
	a := x.byName(namespace, mediakind.Audiobook, name).GetAudiobook()
	return a, a != nil
}

func (x *lookupIndex) MediaFileByName(namespace, name string) (*pb.MediaFile, bool) {
	if !x.music {
		return nil, false
	}
	f := x.byName(namespace, "", name).GetFile()
	if f == nil {
		return nil, false
	}
	switch f.GetMedia().GetKind() {
	case pb.MediaKind_MEDIA_KIND_ALBUM, pb.MediaKind_MEDIA_KIND_AUDIOBOOK:
		return f, true
	}
	return nil, false
}

// match asks for the items of kind having title key.
func (x *lookupIndex) match(kind mediakind.Kind, key string) *pb.MatchTitleResponse {
	if key == "" || musicKind(kind) && !x.music {
		return nil
	}
	resp, err := x.c.MatchTitle(x.ctx, &pb.MatchTitleRequest{Kind: cards.KindEnum(kind), Key: key})
	if err != nil {
		fail(err)
	}
	return resp
}

func (x *lookupIndex) MatchMovies(key string) []*pb.Movie {
	return x.match(mediakind.Movie, key).GetMovies()
}

func (x *lookupIndex) MatchSeries(key string) []*pb.Series {
	return x.match(mediakind.Series, key).GetSeries()
}

func (x *lookupIndex) MatchArtists(key string) []*pb.Artist {
	return x.match(mediakind.Artist, key).GetArtists()
}

func (x *lookupIndex) MatchAlbums(key string) []*pb.Album {
	return x.match(mediakind.Album, key).GetAlbums()
}

func (x *lookupIndex) MatchAuthors(key string) []*pb.Author {
	return x.match(mediakind.Author, key).GetAuthors()
}

func (x *lookupIndex) MatchAudiobooks(key string) []*pb.Audiobook {
	return x.match(mediakind.Audiobook, key).GetAudiobooks()
}

// collections asks for the collections a key names.
func (x *lookupIndex) collections(req *pb.ListCollectionRequest) []*pb.MovieCollection {
	resp, err := x.c.ListCollection(x.ctx, req)
	if err != nil {
		fail(err)
	}
	return resp.GetCollections()
}

func (x *lookupIndex) CollectionMovies(tmdbID int64) []*pb.Movie {
	for _, c := range x.collections(&pb.ListCollectionRequest{Key: &pb.ListCollectionRequest_TmdbId{TmdbId: tmdbID}}) {
		if c.GetTmdbId() == tmdbID {
			return c.GetMovies()
		}
	}
	return nil
}

func (x *lookupIndex) CollectionByPlexID(id string) (int64, bool) {
	if id == "" {
		return 0, false
	}
	cs := x.collections(&pb.ListCollectionRequest{Key: &pb.ListCollectionRequest_PlexId{PlexId: id}})
	if len(cs) != 1 {
		return 0, false
	}
	return cs[0].GetTmdbId(), true
}

func (x *lookupIndex) CollectionsNamed(key string) []*pb.MovieCollection {
	if key == "" {
		return nil
	}
	return x.collections(&pb.ListCollectionRequest{Key: &pb.ListCollectionRequest_NameKey{NameKey: key}})
}

// unlinked asks for the audiobooks no author holds, of one first author's
// name or (author "") of every.
func (x *lookupIndex) unlinked(author string) []*pb.UnlinkedAuthor {
	if !x.music {
		return nil
	}
	resp, err := x.c.ListUnlinkedAudiobooks(x.ctx, &pb.ListUnlinkedAudiobooksRequest{Author: author})
	if err != nil {
		fail(err)
	}
	return resp.GetAuthors()
}

func (x *lookupIndex) UnlinkedAudiobooks(name string) []*pb.Audiobook {
	for _, ua := range x.unlinked(name) {
		if ua.GetName() == name {
			return ua.GetAudiobooks()
		}
	}
	return nil
}

func (x *lookupIndex) UnlinkedAuthors() []*pb.UnlinkedAuthor { return x.unlinked("") }

func (x *lookupIndex) EachPoster(fn func(*pb.ItemPoster)) {
	token := ""
	for {
		resp, err := x.c.ListPosters(x.ctx, &pb.ListPostersRequest{PageSize: postersPage, PageToken: token})
		if err != nil {
			fail(err)
		}
		for _, p := range resp.GetPosters() {
			fn(p)
		}
		if token = resp.GetNextPageToken(); token == "" {
			return
		}
	}
}

// FirstAuthorName is an audiobook's first credited author's name, "" for
// one crediting nobody.
func FirstAuthorName(ab *pb.Audiobook) string {
	if authors := ab.GetMetadata().GetAuthors(); len(authors) > 0 {
		return authors[0].GetName()
	}
	return ""
}

// failureOf is the lookup failure a recovered value is, if it is one.
func failureOf(r any) (error, bool) {
	f, ok := r.(lookupFailure)
	return f.err, ok
}

// noLookup is a library with nothing in it: what a provider with no
// Options.Index reads.
type noLookup struct{ pb.LookupServiceClient }

var errNone = status.Error(codes.NotFound, "the library is empty")

func (noLookup) LookupItem(context.Context, *pb.LookupItemRequest, ...grpc.CallOption) (*pb.LookupItemResponse, error) {
	return nil, errNone
}

func (noLookup) ListChildren(context.Context, *pb.ListChildrenRequest, ...grpc.CallOption) (*pb.ListChildrenResponse, error) {
	return nil, errNone
}

func (noLookup) FindFiles(context.Context, *pb.FindFilesRequest, ...grpc.CallOption) (*pb.FindFilesResponse, error) {
	return &pb.FindFilesResponse{}, nil
}

func (noLookup) MatchTitle(context.Context, *pb.MatchTitleRequest, ...grpc.CallOption) (*pb.MatchTitleResponse, error) {
	return &pb.MatchTitleResponse{}, nil
}

func (noLookup) ListCollection(context.Context, *pb.ListCollectionRequest, ...grpc.CallOption) (*pb.ListCollectionResponse, error) {
	return &pb.ListCollectionResponse{}, nil
}

func (noLookup) ListPosters(context.Context, *pb.ListPostersRequest, ...grpc.CallOption) (*pb.ListPostersResponse, error) {
	return &pb.ListPostersResponse{}, nil
}

func (noLookup) ListUnlinkedAudiobooks(context.Context, *pb.ListUnlinkedAudiobooksRequest, ...grpc.CallOption) (*pb.ListUnlinkedAudiobooksResponse, error) {
	return &pb.ListUnlinkedAudiobooksResponse{}, nil
}
