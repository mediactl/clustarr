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
	"archive/zip"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

type fakeFiles struct {
	pb.FileServiceClient
	files map[string]*pb.MediaFile
}

func (f fakeFiles) GetFile(_ context.Context, in *pb.GetFileRequest, _ ...grpc.CallOption) (*pb.MediaFile, error) {
	if m, ok := f.files[in.GetId()]; ok {
		return m, nil
	}
	return nil, status.Error(codes.NotFound, "no file")
}

type fakeComics struct {
	pb.ComicServiceClient
	comic *pb.Comic
}

func (f fakeComics) GetComic(context.Context, *pb.GetComicRequest, ...grpc.CallOption) (*pb.Comic, error) {
	return f.comic, nil
}

type fakeIssues struct {
	pb.IssueServiceClient
	issues []*pb.Issue
	asked  *pb.ListIssuesRequest
}

func (f *fakeIssues) ListIssues(_ context.Context, in *pb.ListIssuesRequest, _ ...grpc.CallOption) (*pb.ListIssuesResponse, error) {
	f.asked = in
	return &pb.ListIssuesResponse{Issues: f.issues, NextPageToken: "tok2"}, nil
}

// writeCBZ writes a comic archive whose entries are out of reading order.
func writeCBZ(t *testing.T, path string) {
	t.Helper()
	fh, err := os.Create(path)
	require.NoError(t, err)
	z := zip.NewWriter(fh)
	for _, name := range []string{"p10.jpg", "p2.jpg", "notes.txt", "p1.jpg"} {
		w, err := z.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte("image " + name))
		require.NoError(t, err)
	}
	require.NoError(t, z.Close())
	require.NoError(t, fh.Close())
}

// opdsRig is a ui serving OPDS from a media root holding one comic
// archive, one EPUB, a film, and a link out of the root.
func opdsRig(t *testing.T) (*Server, *fakeIssues, string) {
	t.Helper()
	root := t.TempDir()
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "comics", "Saga"), 0o755))
	cbz := filepath.Join(root, "comics", "Saga", "Saga 001.cbz")
	writeCBZ(t, cbz)
	epub := filepath.Join(root, "books", "Dune.epub")
	require.NoError(t, os.MkdirAll(filepath.Dir(epub), 0o755))
	require.NoError(t, os.WriteFile(epub, []byte("0123456789epub"), 0o644))
	secret := filepath.Join(outside, "secret.epub")
	require.NoError(t, os.WriteFile(secret, []byte("secret"), 0o644))
	link := filepath.Join(root, "books", "link.epub")
	require.NoError(t, os.Symlink(secret, link))

	files := map[string]*pb.MediaFile{
		"saga-1-file": {Id: "saga-1-file", Path: cbz, Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_ISSUE, Name: "saga-1"}, MediaInfo: &pb.MediaInfo{PageCount: 3}},
		"dune-file":   {Id: "dune-file", Path: epub, Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_BOOK, Name: "dune"}},
		"film":        {Id: "film", Path: epub, Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_MOVIE, Name: "dune-film"}},
		"escape":      {Id: "escape", Path: secret, Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_BOOK, Name: "x"}},
		"link":        {Id: "link", Path: link, Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_BOOK, Name: "x"}},
		"dotdot":      {Id: "dotdot", Path: filepath.Join(root, "..", filepath.Base(outside), "secret.epub"), Media: &pb.MediaRef{Kind: pb.MediaKind_MEDIA_KIND_BOOK, Name: "x"}},
	}
	issues := &fakeIssues{issues: []*pb.Issue{{
		Id: "saga-1", Uid: "u-1", Number: "1", Title: "Chapter One", CoverUrl: "https://covers.example/1.jpg",
		Credits: []*pb.Credit{{Name: "Brian K. Vaughan"}}, Files: []*pb.MediaFile{files["saga-1-file"]},
	}}}
	s := NewServer(t.Context(), Options{
		AuthMode: AuthModeAnonymous, OPDSRoot: root,
		Data: &dataclient.Client{
			Files:  fakeFiles{files: files},
			Comics: fakeComics{comic: &pb.Comic{Id: "saga", Uid: "c-1", Metadata: &pb.ComicMetadata{Title: "Saga", Year: 2012}}},
			Issues: issues,
		},
	})
	return s, issues, root
}

func get(t *testing.T, h http.Handler, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestAComicsFeedListsItsIssuesWithTheirPages (2026-12-15 design §3): an
// acquisition feed of the issues on disk, each with its file and, from the
// page count stored at import, its PSE stream.
func TestAComicsFeedListsItsIssuesWithTheirPages(t *testing.T) {
	s, issues, _ := opdsRig(t)
	w := get(t, s.Handler(), "/opds/comics/saga")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Header().Get("Content-Type"), "kind=acquisition")
	require.NotNil(t, issues.asked)
	assert.True(t, issues.asked.GetHasFile() && issues.asked.HasFile != nil, "only the issues on disk are asked for")
	assert.True(t, issues.asked.GetIncludeFiles())

	var feed struct {
		Title string `xml:"title"`
		Links []struct {
			Rel  string `xml:"rel,attr"`
			Href string `xml:"href,attr"`
		} `xml:"link"`
		Entries []struct {
			Title string `xml:"title"`
			Links []struct {
				Rel   string `xml:"rel,attr"`
				Type  string `xml:"type,attr"`
				Href  string `xml:"href,attr"`
				Count int    `xml:"http://vaemendis.net/opds-pse/ns count,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	require.NoError(t, xml.Unmarshal(w.Body.Bytes(), &feed))
	assert.Equal(t, "Saga (2012)", feed.Title)
	require.Len(t, feed.Entries, 1)
	assert.Equal(t, "Saga #1: Chapter One", feed.Entries[0].Title)
	links := map[string]string{}
	for _, l := range feed.Entries[0].Links {
		links[l.Rel] = l.Href
		if l.Rel == "http://vaemendis.net/opds-pse/stream" {
			assert.Equal(t, 3, l.Count)
		}
		if l.Rel == "http://opds-spec.org/acquisition" {
			assert.Equal(t, "application/vnd.comicbook+zip", l.Type)
		}
	}
	assert.Equal(t, "http://example.com/opds/files/saga-1-file", links["http://opds-spec.org/acquisition"])
	assert.Equal(t, "http://example.com/opds/pages/saga-1-file/{pageNumber}?width={maxWidth}", links["http://vaemendis.net/opds-pse/stream"])
	assert.Equal(t, "https://covers.example/1.jpg", links["http://opds-spec.org/image"])
	var next string
	for _, l := range feed.Links {
		if l.Rel == "next" {
			next = l.Href
		}
	}
	assert.Equal(t, "http://example.com/opds/comics/saga?page=tok2", next, "every link is absolute")
}

// TestOPDSServesABooksOrAnIssuesFileUnderTheMount: a file is served with
// ranges, and nothing outside the read-only mount nor any other kind's file.
func TestOPDSServesABooksOrAnIssuesFileUnderTheMount(t *testing.T) {
	s, _, _ := opdsRig(t)
	h := s.Handler()

	w := get(t, h, "/opds/files/dune-file")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "0123456789epub", w.Body.String())
	assert.Equal(t, "application/epub+zip", w.Header().Get("Content-Type"))
	assert.Contains(t, w.Header().Get("Content-Disposition"), `filename=Dune.epub`)

	w = get(t, h, "/opds/files/dune-file", "Range", "bytes=10-")
	assert.Equal(t, http.StatusPartialContent, w.Code)
	assert.Equal(t, "epub", w.Body.String())

	for id, why := range map[string]string{
		"film":   "a film's file is no book's",
		"escape": "a path outside the mount",
		"link":   "a link out of the mount",
		"dotdot": "a path that climbs out of the mount",
		"nobody": "no such file",
	} {
		w := get(t, h, "/opds/files/"+id)
		assert.Equal(t, http.StatusNotFound, w.Code, why)
		assert.NotContains(t, w.Body.String(), "secret", why)
	}
}

// TestOPDSStreamsAComicPage: page N is the Nth image in reading order, as
// the archive holds it.
func TestOPDSStreamsAComicPage(t *testing.T) {
	s, _, _ := opdsRig(t)
	h := s.Handler()
	for n, want := range []string{"image p1.jpg", "image p2.jpg", "image p10.jpg"} {
		w := get(t, h, "/opds/pages/saga-1-file/"+string(rune('0'+n))+"?width=800")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, "image/jpeg", w.Header().Get("Content-Type"))
		body, _ := io.ReadAll(w.Body)
		assert.Equal(t, want, string(body))
	}
	assert.Equal(t, http.StatusNotFound, get(t, h, "/opds/pages/saga-1-file/3").Code, "the archive has three pages")
	assert.Equal(t, http.StatusBadRequest, get(t, h, "/opds/pages/saga-1-file/-1").Code)
	assert.Equal(t, http.StatusNotFound, get(t, h, "/opds/pages/dune-file/0").Code, "an EPUB has no pages to stream")
}

func TestOPDSIsOffWithoutARoot(t *testing.T) {
	s := NewServer(t.Context(), Options{AuthMode: AuthModeAnonymous, Data: &dataclient.Client{}})
	assert.Equal(t, http.StatusNotFound, get(t, s.Handler(), "/opds").Code)
	assert.Contains(t, get(t, s.Handler(), "/opds").Body.String(), "--opds-root")
}
