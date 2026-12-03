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
	"fmt"
	"testing"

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

func paths(files []*pb.MediaFile) []string {
	out := []string{}
	for _, f := range files {
		out = append(out, f.GetPath())
	}
	return out
}

// TestAnItemsFilesAreItsOwnOrItsChildrens (ADR-0028, the design's §6): a
// page that shows what an item holds on disk -- a movie's file, a series'
// episodes' -- asks for the item's files and reads no child of it itself.
// They come by path, a file two children share once, a file that is gone
// left out; an item over the limit answers none and says so, which is what
// keeps a 1,400-episode series' page from reading 1,400 files.
func TestAnItemsFilesAreItsOwnOrItsChildrens(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	items := r.c.Items
	const (
		movie   = pb.MediaKind_MEDIA_KIND_MOVIE
		series  = pb.MediaKind_MEDIA_KIND_SERIES
		episode = pb.MediaKind_MEDIA_KIND_EPISODE
	)
	r.add(library[0])
	r.fileOf("heat-file", commonv1.MediaRef{Kind: commonv1.MediaKindMovie, Name: "heat"}, "/data/movies/Heat (1995)/Heat.mp4")
	r.addShow(show{name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true})
	r.addShow(show{name: "oz", title: "Oz", year: 1997, tvdb: 70682, monitored: true})
	// Two episodes of one file (a double episode), one of its own, one with
	// none, one whose file is gone, a special whose file is last by path
	// though it is the first episode, and another series' episode.
	r.addEpisode("the-wire", 0, 1, true, catalogv1.EpisodePhaseImported, "wire-special")
	first := r.addEpisode("the-wire", 1, 1, true, catalogv1.EpisodePhaseImported, "wire-s01e01e02")
	r.addEpisode("the-wire", 1, 2, true, catalogv1.EpisodePhaseImported, "wire-s01e01e02")
	r.addEpisode("the-wire", 2, 1, true, catalogv1.EpisodePhaseImported, "wire-s02e01")
	r.addEpisode("the-wire", 2, 2, true, catalogv1.EpisodePhaseWanted, "")
	r.addEpisode("the-wire", 2, 3, true, catalogv1.EpisodePhaseImported, "wire-gone")
	r.addEpisode("oz", 1, 1, true, catalogv1.EpisodePhaseImported, "oz-s01e01")
	ref := func(name string) commonv1.MediaRef {
		return commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: name}
	}
	r.fileOf("wire-s02e01", ref("the-wire-s02e01"), "/data/tv/The Wire/Season 02/S02E01.mp4")
	r.fileOf("wire-s01e01e02", ref(first), "/data/tv/The Wire/Season 01/S01E01-E02.mp4")
	r.fileOf("wire-special", ref("the-wire-s00e01"), "/data/tv/The Wire/Specials/S00E01.mp4")
	r.fileOf("oz-s01e01", ref("oz-s01e01"), "/data/tv/Oz/Season 01/S01E01.mp4")

	got, err := items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: series, Id: "the-wire"})
	require.NoError(t, err)
	assert.Equal(t, []string{
		"/data/tv/The Wire/Season 01/S01E01-E02.mp4", "/data/tv/The Wire/Season 02/S02E01.mp4", "/data/tv/The Wire/Specials/S00E01.mp4",
	}, paths(got.GetFiles()))
	assert.False(t, got.GetOverLimit())
	assert.Equal(t, "the-wire-s02e01", got.GetFiles()[1].GetMedia().GetName(), "a file is the whole file")

	got, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: movie, Id: "heat"})
	require.NoError(t, err)
	assert.Equal(t, []string{"/data/movies/Heat (1995)/Heat.mp4"}, paths(got.GetFiles()))
	got, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: episode, Id: first})
	require.NoError(t, err)
	assert.Equal(t, []string{"/data/tv/The Wire/Season 01/S01E01-E02.mp4"}, paths(got.GetFiles()))

	// Over the limit: none, and said. At it: all of them.
	got, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: series, Id: "the-wire", Limit: 3})
	require.NoError(t, err)
	assert.True(t, got.GetOverLimit(), "four files are named, one of them gone")
	assert.Empty(t, got.GetFiles())
	got, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: series, Id: "the-wire", Limit: 4})
	require.NoError(t, err)
	assert.False(t, got.GetOverLimit())
	assert.Len(t, got.GetFiles(), 3)

	// A series with no episodes has none; a movie that is not there is not
	// found; a request must name its item and a kind of item.
	got, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: series, Id: "nothing"})
	require.NoError(t, err)
	assert.Empty(t, got.GetFiles())
	_, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: movie, Id: "nothing"})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)
	_, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Kind: movie})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = items.ListItemFiles(ctx, &pb.ListItemFilesRequest{Id: "heat"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}

// TestAnItemsFolderIsItsRootAndItsPathBelowIt (ADR-0028, the design's §6):
// "Refresh & Scan" and a rename name an item's folder as a root folder and
// a path below it, which the service works out of the item and its root so
// that no page reads either. A kind with no folder of its own, an item
// with nothing on disk, a folder that is its root or outside it, and an
// item that is not there have none: the scan is then not offered, and
// never falls back to the whole root.
func TestAnItemsFolderIsItsRootAndItsPathBelowIt(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()
	items := r.c.Items
	for name, path := range map[string]string{"movies": "/data/movies", "tv": "/data/tv", "books": "/data/books"} {
		require.NoError(t, r.api.Create(ctx, &catalogv1.RootFolder{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: catalogv1.RootFolderSpec{Path: path},
		}))
	}
	for i := range 3 {
		r.add(library[i])
	}
	at := func(name, path string) {
		m := r.stored(name)
		m.Status.Path = path
		require.NoError(t, r.api.Status().Update(ctx, m))
	}
	at("heat", "/data/movies/Heat (1995)")
	at("ronin", "/data/movies")
	at("thief", "/data/elsewhere/Thief (1981)")
	r.addShow(show{name: "the-wire", title: "The Wire", year: 2002, tvdb: 79126, monitored: true})
	sr := r.show("the-wire")
	sr.Status.Path = "/data/tv/The Wire"
	require.NoError(t, r.api.Status().Update(ctx, sr))
	ep := r.addEpisode("the-wire", 1, 1, true, catalogv1.EpisodePhaseImported, "")

	// A standalone book with a file has a folder: its own, or -- while its
	// path is still its root's -- its file's. An author's book has none.
	works := 0
	book := func(name string, author *string, path, file string) {
		works++
		b := &catalogv1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: catalogv1.BookSpec{
				AuthorRef: author, RootFolderRef: ptr.To("books"), QualityProfileRef: ptr.To("ebook"),
				WorkID: fmt.Sprintf("OL%dW", works), Monitored: ptr.To(true),
			},
		}
		require.NoError(t, r.api.Create(ctx, b))
		r.get(name, b)
		b.Status.Path, b.Status.HasFile = path, file != ""
		if file != "" {
			b.Status.FileRef = &file
		}
		require.NoError(t, r.api.Status().Update(ctx, b))
	}
	book("dune", nil, "/data/books/Dune", "dune-file")
	book("emma", nil, "/data/books", "emma-file")
	book("ulysses", nil, "/data/books/Ulysses", "")
	book("dubliners", ptr.To("joyce"), "/data/books/James Joyce", "dubliners-file")
	r.fileOf("emma-file", commonv1.MediaRef{Kind: commonv1.MediaKindBook, Name: "emma"}, "/data/books/Emma/Emma.epub")

	for _, c := range []struct {
		kind          pb.MediaKind
		id            string
		root, subpath string
	}{
		{pb.MediaKind_MEDIA_KIND_MOVIE, "heat", "movies", "Heat (1995)"},
		{pb.MediaKind_MEDIA_KIND_SERIES, "the-wire", "tv", "The Wire"},
		{pb.MediaKind_MEDIA_KIND_BOOK, "dune", "books", "Dune"},
		{pb.MediaKind_MEDIA_KIND_BOOK, "emma", "books", "Emma"},
		{pb.MediaKind_MEDIA_KIND_MOVIE, "ronin", "", ""},
		{pb.MediaKind_MEDIA_KIND_MOVIE, "thief", "", ""},
		{pb.MediaKind_MEDIA_KIND_MOVIE, "nothing", "", ""},
		{pb.MediaKind_MEDIA_KIND_EPISODE, ep, "", ""},
		{pb.MediaKind_MEDIA_KIND_BOOK, "ulysses", "", ""},
		{pb.MediaKind_MEDIA_KIND_BOOK, "dubliners", "", ""},
	} {
		got, err := items.GetItemFolder(ctx, &pb.GetItemFolderRequest{Kind: c.kind, Id: c.id})
		require.NoError(t, err, c.id)
		assert.Equal(t, fmt.Sprintf("%s|%s", c.root, c.subpath), fmt.Sprintf("%s|%s", got.GetRootFolder(), got.GetSubpath()), c.id)
	}
	_, err := items.GetItemFolder(ctx, &pb.GetItemFolderRequest{Id: "heat"})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
	_, err = items.GetItemFolder(ctx, &pb.GetItemFolderRequest{Kind: pb.MediaKind_MEDIA_KIND_MOVIE})
	assert.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)
}
