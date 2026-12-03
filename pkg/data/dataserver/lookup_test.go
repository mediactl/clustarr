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
	"context"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/pkg/data/lookup"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/plex/titles"
)

// The Plex provider's reads are lookups by one key (the stateless ui
// design, 2026-12-03, phase 4): an item by its uid, its ids, its Plex id or
// its name; a parent's children; the files a path's tail names; the items a
// title is known by; a collection's movies; the posters, a page at a time.

// movieWith makes a Movie and answers its uid, which the store assigns: a
// row's uid is its own (ADR-0030), never one a test chose.
func (r *rig) movieWith(name string, tmdb int64, md *catalogv1.MovieMetadata) string {
	r.t.Helper()
	m := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       catalogv1.MovieSpec{TmdbID: tmdb, QualityProfileRef: "hd", RootFolderRef: "movies"},
	}
	require.NoError(r.t, r.api.Create(r.t.Context(), m))
	r.status(m, func() { m.Status.Metadata = md })
	return string(m.UID)
}

func lookupOf(t *testing.T, r *rig, req *pb.LookupItemRequest) (*pb.LookupItemResponse, error) {
	t.Helper()
	return r.c.Lookup.LookupItem(t.Context(), req)
}

func TestAnItemIsLookedUpByOneKey(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	matrixUID := r.movieWith("matrix", 603, &catalogv1.MovieMetadata{
		Title: "The Matrix", Year: 1999, AlternateTitles: []string{"Matrix"},
		ExternalIDs: map[string]string{"imdb": "tt0133093", "plex": "5d776825880197001ec967c8"},
		Collection:  &catalogv1.CollectionRef{TmdbID: 2344, Name: "The Matrix Collection", PlexID: "5d776825880197001ec96800"},
	})
	reloadedUID := r.movieWith("reloaded", 604, &catalogv1.MovieMetadata{
		Title: "The Matrix Reloaded", Year: 2003, ExternalIDs: map[string]string{"plex": "5d776825880197001ec96700"},
		Collection: &catalogv1.CollectionRef{TmdbID: 2344, Name: "The Matrix Collection", PlexID: "5d776825880197001ec96800"},
	})
	series := &catalogv1.Series{
		ObjectMeta: metav1.ObjectMeta{Name: "americans", Namespace: ns},
		Spec:       catalogv1.SeriesSpec{TvdbID: 261690, QualityProfileRef: "hd", RootFolderRef: "tv"},
	}
	require.NoError(t, r.api.Create(ctx, series))
	r.status(series, func() {
		series.Status.Metadata = &catalogv1.SeriesMetadata{
			Title: "The Americans (2013)", ExternalIDs: map[string]string{"plex": "5d776825880197001ec96722", "tmdb": "46533"},
			PlexSeasons: []catalogv1.PlexSeasonRef{{Number: 2, ID: "5d776825880197001ec96711"}},
		}
	})
	for _, e := range []struct {
		name string
		n    int32
	}{{"americans-s01e02", 2}, {"americans-s01e01", 1}} {
		ep := &catalogv1.Episode{
			ObjectMeta: metav1.ObjectMeta{Name: e.name, Namespace: ns},
			Spec:       catalogv1.EpisodeSpec{SeriesRef: "americans", SeasonNumber: 1, EpisodeNumber: e.n, Monitored: ptr.To(true)},
		}
		require.NoError(t, r.api.Create(ctx, ep))
	}
	var ep catalogv1.Episode
	r.get("americans-s01e01", &ep)
	r.status(&ep, func() { ep.Status.PlexID = "5d776825880197001ec96700" })
	r.file("matrix-file", commonv1.MediaKindMovie, "matrix", func(*catalogv1.MediaFile) {})
	r.file("ep-file", commonv1.MediaKindEpisode, "americans-s01e01", func(*catalogv1.MediaFile) {})

	// By uid, any kind; a store kind's too.
	got, err := lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_Uid{Uid: matrixUID}})
	require.NoError(t, err)
	assert.Equal(t, "matrix", got.GetMovie().GetId())
	r.get("americans-s01e02", &ep)
	got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_Uid{Uid: string(ep.UID)}, Kind: pb.MediaKind_MEDIA_KIND_EPISODE})
	require.NoError(t, err)
	assert.Equal(t, "americans-s01e02", got.GetEpisode().GetId())
	_, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_Uid{Uid: matrixUID}, Kind: pb.MediaKind_MEDIA_KIND_SERIES})
	assert.Equal(t, codes.NotFound, status.Code(err), "the kind narrows the lookup")

	// By a provider's id.
	for _, ext := range []*pb.ExternalID{
		{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Source: "tmdb", Id: "603"},
		{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Source: "imdb", Id: "tt0133093"},
	} {
		got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_External{External: ext}})
		require.NoError(t, err, ext)
		assert.Equal(t, "matrix", got.GetMovie().GetId(), ext)
	}
	got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_External{External: &pb.ExternalID{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Source: "tmdb", Id: "46533"}}})
	require.NoError(t, err)
	assert.Equal(t, "americans", got.GetSeries().GetId())

	// By a Plex id: a season's names its series and number; one two items
	// claim names neither.
	got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_PlexId{PlexId: "5d776825880197001ec96711"}})
	require.NoError(t, err)
	assert.Equal(t, "americans", got.GetSeries().GetId())
	assert.True(t, got.GetIsSeason())
	assert.EqualValues(t, 2, got.GetSeason())
	got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_PlexId{PlexId: "5d776825880197001ec96722"}})
	require.NoError(t, err)
	assert.False(t, got.GetIsSeason())
	_, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_PlexId{PlexId: "5d776825880197001ec96700"}})
	assert.Equal(t, codes.NotFound, status.Code(err), "never a guess")

	// By name; a file's with no kind.
	got, err = lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_Name{Name: &pb.LibraryItemRef{Name: "ep-file"}}})
	require.NoError(t, err)
	assert.Equal(t, "ep-file", got.GetFile().GetId())

	// A series' episodes, by its uid.
	kids, err := r.c.Lookup.ListChildren(ctx, &pb.ListChildrenRequest{ParentUid: string(series.UID)})
	require.NoError(t, err)
	require.Len(t, kids.GetEpisodes(), 2)
	assert.Equal(t, "americans-s01e01", kids.GetEpisodes()[0].GetId())

	// The files a path's tail names, at a segment.
	files, err := r.c.Lookup.FindFiles(ctx, &pb.FindFilesRequest{Tail: "matrix-file.mkv"})
	require.NoError(t, err)
	require.Len(t, files.GetFiles(), 1)
	assert.Equal(t, "matrix-file", files.GetFiles()[0].GetId())
	files, err = r.c.Lookup.FindFiles(ctx, &pb.FindFilesRequest{Tail: "media/matrix-file.mkv"})
	require.NoError(t, err)
	require.Len(t, files.GetFiles(), 1, "a tail of whole segments")
	files, err = r.c.Lookup.FindFiles(ctx, &pb.FindFilesRequest{Tail: "edia/matrix-file.mkv"})
	require.NoError(t, err)
	assert.Empty(t, files.GetFiles(), "a tail that cuts a segment names nothing")
	files, err = r.c.Lookup.FindFiles(ctx, &pb.FindFilesRequest{Tail: "matrix-file.mkv", Kinds: []pb.MediaKind{pb.MediaKind_MEDIA_KIND_EPISODE}})
	require.NoError(t, err)
	assert.Empty(t, files.GetFiles())

	// By title: an alternate title, a series' title without its year.
	match, err := r.c.Lookup.MatchTitle(ctx, &pb.MatchTitleRequest{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Key: titles.VideoNorm("Matrix")})
	require.NoError(t, err)
	require.Len(t, match.GetMovies(), 1)
	assert.Equal(t, "matrix", match.GetMovies()[0].GetId())
	match, err = r.c.Lookup.MatchTitle(ctx, &pb.MatchTitleRequest{Kind: pb.MediaKind_MEDIA_KIND_SERIES, Key: titles.VideoNorm("The Americans")})
	require.NoError(t, err)
	require.Len(t, match.GetSeries(), 1)

	// A collection's movies, by its TMDB id, its Plex id and its name.
	for _, req := range []*pb.ListCollectionRequest{
		{Key: &pb.ListCollectionRequest_TmdbId{TmdbId: 2344}},
		{Key: &pb.ListCollectionRequest_PlexId{PlexId: "5d776825880197001ec96800"}},
		{Key: &pb.ListCollectionRequest_NameKey{NameKey: titles.VideoNorm("The Matrix Collection")}},
	} {
		cols, err := r.c.Lookup.ListCollection(ctx, req)
		require.NoError(t, err, req)
		require.Len(t, cols.GetCollections(), 1, req)
		movies := cols.GetCollections()[0].GetMovies()
		require.Len(t, movies, 2)
		assert.Equal(t, "matrix", movies[0].GetId(), "by year")
	}

	// The posters, a page at a time, in uid order.
	page, err := r.c.Lookup.ListPosters(ctx, &pb.ListPostersRequest{PageSize: 2})
	require.NoError(t, err)
	require.Len(t, page.GetPosters(), 2)
	uids := []string{matrixUID, reloadedUID, string(series.UID)}
	slices.Sort(uids)
	assert.Equal(t, uids[:2], []string{page.GetPosters()[0].GetUid(), page.GetPosters()[1].GetUid()})
	rest, err := r.c.Lookup.ListPosters(ctx, &pb.ListPostersRequest{PageSize: 2, PageToken: page.GetNextPageToken()})
	require.NoError(t, err)
	require.Len(t, rest.GetPosters(), 1)
	assert.Equal(t, uids[2], rest.GetPosters()[0].GetUid())
	assert.Empty(t, rest.GetNextPageToken())
}

// An artist's albums by release date; the audiobooks no author holds,
// under their first author's name; music by its names' keys.
func TestTheMusicLookups(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	artist := &catalogv1.Artist{
		ObjectMeta: metav1.ObjectMeta{Name: "miles", Namespace: ns},
		Spec:       catalogv1.ArtistSpec{MusicBrainzID: "561d854a", QualityProfileRef: "lossless", RootFolderRef: "music"},
	}
	require.NoError(t, r.api.Create(ctx, artist))
	r.status(artist, func() {
		artist.Status.Metadata = &catalogv1.ArtistMetadata{Name: "Miles Davis", SortName: "Davis, Miles", Aliases: []string{"Miles Dewey Davis III"}}
	})
	album := func(name, title string, released time.Time) {
		a := &catalogv1.Album{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec:       catalogv1.AlbumSpec{ArtistRef: "miles", ReleaseGroupID: name + "-rg"},
		}
		require.NoError(t, r.api.Create(ctx, a))
		r.status(a, func() {
			when := metav1.NewTime(released)
			a.Status.Metadata = &catalogv1.AlbumMetadata{Title: title, ReleaseDate: &when}
		})
	}
	album("bitches-brew", "Bitches Brew", time.Date(1970, 3, 30, 0, 0, 0, 0, time.UTC))
	album("kind-of-blue", "Kind of Blue", time.Date(1959, 8, 17, 0, 0, 0, 0, time.UTC))

	kids, err := r.c.Lookup.ListChildren(ctx, &pb.ListChildrenRequest{ParentUid: string(artist.UID)})
	require.NoError(t, err)
	require.Len(t, kids.GetAlbums(), 2)
	assert.Equal(t, "kind-of-blue", kids.GetAlbums()[0].GetId(), "by release date")

	got, err := lookupOf(t, r, &pb.LookupItemRequest{Key: &pb.LookupItemRequest_External{External: &pb.ExternalID{Kind: pb.MediaKind_MEDIA_KIND_ALBUM, Source: "musicbrainz", Id: "kind-of-blue-rg"}}})
	require.NoError(t, err)
	assert.Equal(t, "kind-of-blue", got.GetAlbum().GetId())

	match, err := r.c.Lookup.MatchTitle(ctx, &pb.MatchTitleRequest{Kind: pb.MediaKind_MEDIA_KIND_ARTIST, Key: titles.NameNorm("Miles Dewey Davis III")})
	require.NoError(t, err)
	require.Len(t, match.GetArtists(), 1, "an alias")
	match, err = r.c.Lookup.MatchTitle(ctx, &pb.MatchTitleRequest{Kind: pb.MediaKind_MEDIA_KIND_ALBUM, Key: titles.NameNorm("Kind of Blue (Legacy Edition)")})
	require.NoError(t, err)
	require.Len(t, match.GetAlbums(), 1, "the disambiguation dropped")

	book := func(name, title, author string) {
		ab := &catalogv1.Audiobook{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec:       catalogv1.AudiobookSpec{ASIN: name, QualityProfileRef: "audio", RootFolderRef: "audiobooks"},
		}
		require.NoError(t, r.api.Create(ctx, ab))
		r.status(ab, func() {
			ab.Status.Metadata = &catalogv1.AudiobookMetadata{Title: title, Authors: []catalogv1.NamedRef{{Name: author}}}
		})
	}
	book("B0000001", "Dune", "Frank Herbert")
	book("B0000002", "Emma", "Jane Austen")
	unlinked, err := r.c.Lookup.ListUnlinkedAudiobooks(ctx, &pb.ListUnlinkedAudiobooksRequest{})
	require.NoError(t, err)
	require.Len(t, unlinked.GetAuthors(), 2)
	assert.Equal(t, "Frank Herbert", unlinked.GetAuthors()[0].GetName())
	one, err := r.c.Lookup.ListUnlinkedAudiobooks(ctx, &pb.ListUnlinkedAudiobooksRequest{Author: "Jane Austen"})
	require.NoError(t, err)
	require.Len(t, one.GetAuthors(), 1)
	assert.Equal(t, "B0000002", one.GetAuthors()[0].GetAudiobooks()[0].GetId())
}

// With the manager's indexes in place a lookup reads by its index, never
// the kind whole: the client refuses any read of a kind that names no
// field, and the lookups still answer.
func TestALookupReadsByItsIndex(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	b := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&catalogv1.Movie{}, &catalogv1.Series{})
	for _, i := range lookup.Indexes() {
		b = b.WithIndex(i.Object, i.Name, client.IndexerFunc(i.Extract))
	}
	matrix := &catalogv1.Movie{
		ObjectMeta: metav1.ObjectMeta{Name: "matrix", Namespace: ns, UID: "matrix-uid"},
		Spec:       catalogv1.MovieSpec{TmdbID: 603, QualityProfileRef: "hd", RootFolderRef: "movies"},
		Status: catalogv1.MovieStatus{Metadata: &catalogv1.MovieMetadata{
			Title: "The Matrix", AlternateTitles: []string{"Matrix"}, ExternalIDs: map[string]string{"plex": "5d776825880197001ec967c8"},
		}},
	}
	whole := 0
	c := interceptor.NewClient(b.WithObjects(matrix).Build(), interceptor.Funcs{
		List: func(ctx context.Context, cl client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			o := (&client.ListOptions{}).ApplyOptions(opts)
			if _, movies := list.(*catalogv1.MovieList); movies && o.FieldSelector == nil {
				whole++
				return apierrors.NewBadRequest("a lookup read the movies whole")
			}
			return cl.List(ctx, list, opts...)
		},
	})
	dc := datatest.Serve(t, c, datatest.Options{Namespace: ns})
	ctx := t.Context()
	for _, req := range []*pb.LookupItemRequest{
		{Key: &pb.LookupItemRequest_Uid{Uid: "matrix-uid"}, Kind: pb.MediaKind_MEDIA_KIND_MOVIE},
		{Key: &pb.LookupItemRequest_External{External: &pb.ExternalID{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Source: "tmdb", Id: "603"}}},
		{Key: &pb.LookupItemRequest_PlexId{PlexId: "5d776825880197001ec967c8"}},
	} {
		got, err := dc.Lookup.LookupItem(ctx, req)
		require.NoError(t, err, req)
		assert.Equal(t, "matrix", got.GetMovie().GetId(), req)
	}
	match, err := dc.Lookup.MatchTitle(ctx, &pb.MatchTitleRequest{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Key: titles.VideoNorm("Matrix")})
	require.NoError(t, err)
	require.Len(t, match.GetMovies(), 1)
	assert.Zero(t, whole, "no lookup read the movies whole")
}
