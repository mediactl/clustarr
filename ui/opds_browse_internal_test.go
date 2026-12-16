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

package ui

import (
	"context"
	"encoding/xml"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// fakeComicList answers a list of comics and GetComic of its first.
type fakeComicList struct {
	pb.ComicServiceClient
	comics []*pb.Comic
}

func (f fakeComicList) ListComics(context.Context, *pb.ListComicsRequest, ...grpc.CallOption) (*pb.ListComicsResponse, error) {
	return &pb.ListComicsResponse{Comics: f.comics}, nil
}

func (f fakeComicList) GetComic(context.Context, *pb.GetComicRequest, ...grpc.CallOption) (*pb.Comic, error) {
	return f.comics[0], nil
}

type fakeBrowse struct {
	pb.BookServiceClient
	groups map[pb.BookField][]*pb.BookGroup
	books  []*pb.Book
	asked  []*pb.BrowseBooksRequest
}

func (f *fakeBrowse) BrowseBooks(_ context.Context, in *pb.BrowseBooksRequest, _ ...grpc.CallOption) (*pb.BrowseBooksResponse, error) {
	f.asked = append(f.asked, proto.CloneOf(in))
	if in.GetField() != pb.BookField_BOOK_FIELD_UNSPECIFIED && in.GetValue() == "" {
		g := f.groups[in.GetField()]
		return &pb.BrowseBooksResponse{Groups: g, Total: int32(len(g))}, nil
	}
	return &pb.BrowseBooksResponse{Books: f.books, Total: int32(len(f.books))}, nil
}

type fakeAuthors struct {
	pb.AuthorServiceClient
	names map[string]string
}

func (f fakeAuthors) GetAuthor(_ context.Context, in *pb.GetAuthorRequest, _ ...grpc.CallOption) (*pb.Author, error) {
	return &pb.Author{Id: in.GetId(), Metadata: &pb.AuthorMetadata{Name: f.names[in.GetId()]}}, nil
}

type xmlLinkT struct {
	Rel    string `xml:"rel,attr"`
	Type   string `xml:"type,attr"`
	Href   string `xml:"href,attr"`
	Length int64  `xml:"length,attr"`
}

type xmlEntryT struct {
	Title       string   `xml:"title"`
	Summary     string   `xml:"summary"`
	Content     string   `xml:"content"`
	Publisher   string   `xml:"http://purl.org/dc/terms/ publisher"`
	Identifiers []string `xml:"http://purl.org/dc/terms/ identifier"`
	Issued      string   `xml:"http://purl.org/dc/terms/ issued"`
	Authors     []string `xml:"author>name"`
	Categories  []struct {
		Term string `xml:"term,attr"`
	} `xml:"category"`
	Links []xmlLinkT `xml:"link"`
}

func (e xmlEntryT) link(rel string) xmlLinkT {
	for _, l := range e.Links {
		if l.Rel == rel {
			return l
		}
	}
	return xmlLinkT{}
}

type xmlFeedT struct {
	Title   string      `xml:"title"`
	Icon    string      `xml:"icon"`
	Entries []xmlEntryT `xml:"entry"`
}

func feedOf(t *testing.T, h http.Handler, path string) xmlFeedT {
	t.Helper()
	w := get(t, h, path)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var f xmlFeedT
	require.NoError(t, xml.Unmarshal(w.Body.Bytes(), &f))
	return f
}

var poster = []*pb.Artwork{{Type: "poster", Digest: "d1"}}

// TestComicsAreSeriesWithTheirCovers (§3.1): a series is listed as Kavita
// and Komga list one -- a navigation subsection opening on its issues --
// with its summary, publisher, genres and a cover this host serves as
// JPEG, at an absolute URL; an issue without a provider's cover takes its
// archive's first page.
func TestComicsAreSeriesWithTheirCovers(t *testing.T) {
	saga := &pb.Comic{
		Id: "saga", Uid: "c-1", State: &pb.ComicState{IssueFileCount: 54, Artwork: poster},
		Metadata: &pb.ComicMetadata{Title: "Saga", Year: 2012, Publisher: "Image", Overview: "<p><i>Star-crossed</i> lovers.</p>", Genres: []string{"Space opera"}, Status: "Ongoing"},
	}
	issues := &fakeIssues{issues: []*pb.Issue{{
		Id: "saga-2", Uid: "u-2", Number: "2", Files: []*pb.MediaFile{{Id: "saga-2-file", Path: "/m/Saga 002.cbz", SizeBytes: 34_200_000, MediaInfo: &pb.MediaInfo{PageCount: 24}}},
	}}}
	s := NewServer(t.Context(), Options{AuthMode: AuthModeAnonymous, OPDSRoot: t.TempDir(), Data: &dataclient.Client{
		Comics: fakeComicList{comics: []*pb.Comic{saga}},
		Issues: issues,
	}})
	h := s.Handler()

	list := feedOf(t, h, "/opds/comics")
	require.Len(t, list.Entries, 1)
	e := list.Entries[0]
	assert.Equal(t, "Saga (2012)", e.Title)
	assert.Equal(t, "Star-crossed lovers.", e.Summary, "a provider's HTML read as prose")
	assert.Equal(t, "54 issues · Image · Ongoing", e.Content)
	assert.Equal(t, "Image", e.Publisher)
	require.Len(t, e.Categories, 1)
	assert.Equal(t, "Space opera", e.Categories[0].Term)
	sub := e.link("subsection")
	assert.Equal(t, "http://example.com/opds/comics/saga", sub.Href)
	assert.Contains(t, sub.Type, "kind=navigation", "a series opens as Kavita's and Komga's do")
	assert.Equal(t, "http://example.com/art/comic/c-1/poster?v=d1&nowebp=1&inline=1", e.link("http://opds-spec.org/image").Href)
	assert.Equal(t, "http://example.com/art/comic/c-1/poster?v=d1&nowebp=1&inline=1", e.link("http://opds-spec.org/image/thumbnail").Href,
		"never the object store's host, which refuses a reader's Basic credential")

	series := feedOf(t, h, "/opds/comics/saga")
	assert.Equal(t, "http://example.com/art/comic/c-1/poster?v=d1&nowebp=1&inline=1", series.Icon)
	require.Len(t, series.Entries, 1)
	i := series.Entries[0]
	assert.Equal(t, "Saga #2", i.Title)
	assert.Equal(t, "CBZ · 34.2 MB · 24 pages", i.Content)
	assert.Equal(t, "Image", i.Publisher)
	assert.Equal(t, "http://example.com/opds/pages/saga-2-file/0", i.link("http://opds-spec.org/image/thumbnail").Href,
		"no provider's cover: the archive's first page")
	assert.Equal(t, int64(34_200_000), i.link("http://opds-spec.org/acquisition").Length)
}

// TestBooksAreBrowsedAsCalibreLaysThemOut (§3.1): the root offers newest,
// by title, by author and each field some book on disk holds; a field
// lists its values with a cover; a value lists its books, each as
// calibre's: author, identifiers, subjects and the series in its content.
func TestBooksAreBrowsedAsCalibreLaysThemOut(t *testing.T) {
	hobbit := &pb.Book{
		Id: "hobbit", Uid: "b-1", Author: new("tolkien"), EditionId: new("OL1M"),
		Metadata: &pb.BookMetadata{
			Title: "The Hobbit", Overview: "There and back again.", Publisher: "Allen & Unwin", Language: "en",
			SeriesLinks: []*pb.SeriesLink{{Series: "Middle-earth", Position: "1"}},
			Subjects:    []string{"Fantasy", "nyt:hardcover-fiction=1937-09-21"},
			Editions:    []*pb.Edition{{Id: "OL1M", Isbn13: "9780261103344", PageCount: 310}},
			Ratings:     []*pb.Rating{{Source: "openlibrary", ValueCentis: 820}},
		},
		State: &pb.BookState{Artwork: poster},
		Files: []*pb.MediaFile{{Id: "hobbit-file", Path: "/m/The Hobbit.epub", SizeBytes: 1234}},
	}
	books := &fakeBrowse{
		groups: map[pb.BookField][]*pb.BookGroup{pb.BookField_BOOK_FIELD_SERIES: {{Value: "Middle-earth", Count: 3, First: hobbit}}},
		books:  []*pb.Book{hobbit},
	}
	s := NewServer(t.Context(), Options{AuthMode: AuthModeAnonymous, OPDSRoot: t.TempDir(), Data: &dataclient.Client{
		Books: books, Authors: fakeAuthors{names: map[string]string{"tolkien": "J.R.R. Tolkien"}},
	}})
	h := s.Handler()

	var root []string
	for _, e := range feedOf(t, h, "/opds").Entries {
		root = append(root, e.Title)
	}
	assert.Equal(t, []string{"Newest books", "Books by title", "Books by author", "Books by series", "Comics"}, root,
		"a field no book on disk holds is not offered")

	groups := feedOf(t, h, "/opds/books/series")
	require.Len(t, groups.Entries, 1)
	g := groups.Entries[0]
	assert.Equal(t, "Middle-earth", g.Title)
	assert.Equal(t, "3 books", g.Content)
	assert.Equal(t, "http://example.com/opds/books/series/Middle-earth", g.link("subsection").Href)
	assert.Equal(t, "http://example.com/art/book/b-1/poster?v=d1&nowebp=1&inline=1", g.link("http://opds-spec.org/image/thumbnail").Href)

	in := feedOf(t, h, "/opds/books/series/Middle-earth")
	last := books.asked[len(books.asked)-1]
	assert.Equal(t, pb.BookField_BOOK_FIELD_SERIES, last.GetField())
	assert.Equal(t, "Middle-earth", last.GetValue())
	assert.True(t, last.GetIncludeFiles())
	require.Len(t, in.Entries, 1)
	b := in.Entries[0]
	assert.Equal(t, []string{"J.R.R. Tolkien"}, b.Authors)
	assert.Equal(t, []string{"urn:isbn:9780261103344"}, b.Identifiers)
	require.Len(t, b.Categories, 1, "a provider's key=value is no subject")
	assert.Equal(t, "Fantasy", b.Categories[0].Term)
	assert.Contains(t, b.Content, "SERIES: Middle-earth [1]")
	assert.Contains(t, b.Content, "RATING: ★★★★☆")
	assert.Contains(t, b.Content, "PAGES: 310")
	assert.Contains(t, b.Content, "There and back again.")
	assert.Equal(t, int64(1234), b.link("http://opds-spec.org/acquisition").Length)

	feedOf(t, h, "/opds/books/new")
	assert.Equal(t, pb.BookOrder_BOOK_ORDER_ADDED, books.asked[len(books.asked)-1].GetOrder())
	assert.Equal(t, http.StatusNotFound, get(t, h, "/opds/books/colours").Code)
}
