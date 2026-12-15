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
	"cmp"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediainfo/pages"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/opds"
)

// OPDS for books and comics (docs/superpowers/specs/2026-12-15-plex-sign-in-and-opds-design.md
// §3): OPDS 1.2 feeds, each one page of the data service mapped entry by
// entry; a book's or issue's file from the read-only media mount; and a
// comic archive's pages one at a time (OPDS-PSE). Who may read is
// ui/auth.go's.

// opdsPageSize is the entries of one feed page.
const opdsPageSize = 50

func (s *Server) opdsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /opds", s.opdsOn(s.handleOPDSRoot))
	mux.HandleFunc("GET /opds/search.xml", s.opdsOn(s.handleOPDSOpenSearch))
	mux.HandleFunc("GET /opds/search", s.opdsOn(s.handleOPDSSearch))
	mux.HandleFunc("GET /opds/authors", s.opdsOn(s.handleOPDSAuthors))
	mux.HandleFunc("GET /opds/authors/{id}", s.opdsOn(s.handleOPDSAuthor))
	mux.HandleFunc("GET /opds/books", s.opdsOn(s.handleOPDSBooks))
	mux.HandleFunc("GET /opds/comics", s.opdsOn(s.handleOPDSComics))
	mux.HandleFunc("GET /opds/comics/{id}", s.opdsOn(s.handleOPDSComic))
	mux.HandleFunc("GET /opds/files/{id}", s.opdsOn(s.handleOPDSFile))
	mux.HandleFunc("GET /opds/pages/{id}/{n}", s.opdsOn(s.handleOPDSPage))
}

// opdsOn serves h when OPDS is on (--opds-root) and the data service is
// wired.
func (s *Server) opdsOn(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opts.OPDSRoot == "" || s.opts.Data == nil {
			http.Error(w, "OPDS is off: the ui has no --opds-root", http.StatusNotFound)
			return
		}
		h(w, r)
	}
}

func (s *Server) writeFeed(w http.ResponseWriter, r *http.Request, kind string, f *opds.Feed) {
	f.Updated = s.now()
	f.Links = append([]opds.Link{
		{Rel: opds.RelStart, Type: opds.NavigationType, Href: "/opds", Title: "clustarr"},
		{Rel: opds.RelSearch, Type: opds.OpenSearchType, Href: "/opds/search.xml"},
		{Rel: opds.RelSelf, Type: kind, Href: r.URL.RequestURI()},
	}, f.Links...)
	w.Header().Set("Content-Type", kind+";charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	if _, err := f.WriteTo(w); err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "write an OPDS feed", "err", err)
	}
}

// opdsFailed answers a data service error.
func opdsFailed(w http.ResponseWriter, r *http.Request, what string, err error) {
	if status.Code(err) == codes.NotFound {
		http.Error(w, what+" does not exist", http.StatusNotFound)
		return
	}
	logging.FromContext(r.Context()).ErrorContext(r.Context(), "read for OPDS", "what", what, "err", err)
	http.Error(w, what+" could not be read; try again", http.StatusServiceUnavailable)
}

// nextLink is a feed's link to its next page, when there is one.
func nextLink(r *http.Request, kind, token string) []opds.Link {
	if token == "" {
		return nil
	}
	q := r.URL.Query()
	q.Set("page", token)
	return []opds.Link{{Rel: opds.RelNext, Type: kind, Href: r.URL.Path + "?" + q.Encode()}}
}

func (s *Server) handleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	nav := func(id, title, href, kind, summary string) opds.Entry {
		return opds.Entry{
			ID: "urn:clustarr:opds:" + id, Title: title, Updated: s.now(), Content: summary,
			Links: []opds.Link{{Rel: opds.RelSubsection, Type: kind, Href: href}},
		}
	}
	s.writeFeed(w, r, opds.NavigationType, &opds.Feed{
		ID: "urn:clustarr:opds", Title: "clustarr",
		Entries: []opds.Entry{
			nav("authors", "Authors", "/opds/authors", opds.NavigationType, "Books by author."),
			nav("books", "All books", "/opds/books", opds.AcquisitionType, "Every book on disk, by title."),
			nav("comics", "Comics", "/opds/comics", opds.NavigationType, "Comics and manga, by series."),
		},
	})
}

func (s *Server) handleOPDSOpenSearch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", opds.OpenSearchType+";charset=utf-8")
	if err := opds.WriteOpenSearch(w, "clustarr", "Books and comics in clustarr", "/opds/search?q={searchTerms}"); err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "write the OPDS search description", "err", err)
	}
}

func (s *Server) handleOPDSAuthors(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	resp, err := s.opts.Data.Authors.ListAuthors(ctx, &pb.ListAuthorsRequest{PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page")})
	if err != nil {
		opdsFailed(w, r, "the authors", err)
		return
	}
	f := &opds.Feed{ID: "urn:clustarr:opds:authors", Title: "Authors", Links: nextLink(r, opds.NavigationType, resp.GetNextPageToken())}
	for _, a := range resp.GetAuthors() {
		e := opds.Entry{
			ID: "urn:clustarr:author:" + a.GetUid(), Title: cmp.Or(a.GetMetadata().GetName(), a.GetId()), Updated: s.now(),
			Content: booksOnDisk(a.GetState().GetBookFileCount()),
			Links:   []opds.Link{{Rel: opds.RelSubsection, Type: opds.AcquisitionType, Href: "/opds/authors/" + url.PathEscape(a.GetId())}},
		}
		e.Links = append(e.Links, images(mediakind.Author, a.GetUid(), a.GetState().GetArtwork())...)
		f.Entries = append(f.Entries, e)
	}
	s.writeFeed(w, r, opds.NavigationType, f)
}

func booksOnDisk(n int32) string {
	if n == 1 {
		return "1 book"
	}
	return strconv.Itoa(int(n)) + " books"
}

func (s *Server) handleOPDSAuthor(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := s.opts.Data.Authors.GetAuthor(ctx, &pb.GetAuthorRequest{Id: r.PathValue("id")})
	if err != nil {
		opdsFailed(w, r, "the author", err)
		return
	}
	resp, err := s.opts.Data.Books.ListBooks(ctx, &pb.ListBooksRequest{
		Author: a.GetId(), IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page"),
	})
	if err != nil {
		opdsFailed(w, r, "the author's books", err)
		return
	}
	name := cmp.Or(a.GetMetadata().GetName(), a.GetId())
	f := &opds.Feed{
		ID: "urn:clustarr:author:" + a.GetUid(), Title: name,
		Links: append([]opds.Link{{Rel: opds.RelUp, Type: opds.NavigationType, Href: "/opds/authors"}}, nextLink(r, opds.AcquisitionType, resp.GetNextPageToken())...),
	}
	for _, b := range resp.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, name))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

func (s *Server) handleOPDSBooks(w http.ResponseWriter, r *http.Request) {
	resp, err := s.opts.Data.Books.ListBooks(r.Context(), &pb.ListBooksRequest{
		IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page"),
	})
	if err != nil {
		opdsFailed(w, r, "the books", err)
		return
	}
	f := &opds.Feed{ID: "urn:clustarr:opds:books", Title: "All books", Links: nextLink(r, opds.AcquisitionType, resp.GetNextPageToken())}
	for _, b := range resp.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, ""))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

func (s *Server) handleOPDSComics(w http.ResponseWriter, r *http.Request) {
	resp, err := s.opts.Data.Comics.ListComics(r.Context(), &pb.ListComicsRequest{PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page")})
	if err != nil {
		opdsFailed(w, r, "the comics", err)
		return
	}
	f := &opds.Feed{ID: "urn:clustarr:opds:comics", Title: "Comics", Links: nextLink(r, opds.NavigationType, resp.GetNextPageToken())}
	for _, c := range resp.GetComics() {
		m := c.GetMetadata()
		e := opds.Entry{
			ID: "urn:clustarr:comic:" + c.GetUid(), Title: comicTitle(c), Updated: s.now(), Summary: m.GetOverview(),
			Content: issuesOnDisk(c.GetState().GetIssueFileCount()), Publisher: m.GetPublisher(), Language: m.GetLanguage(),
			Categories: m.GetGenres(),
			Links:      []opds.Link{{Rel: opds.RelSubsection, Type: opds.AcquisitionType, Href: "/opds/comics/" + url.PathEscape(c.GetId())}},
		}
		e.Links = append(e.Links, images(mediakind.Comic, c.GetUid(), c.GetState().GetArtwork())...)
		f.Entries = append(f.Entries, e)
	}
	s.writeFeed(w, r, opds.NavigationType, f)
}

func issuesOnDisk(n int32) string {
	if n == 1 {
		return "1 issue"
	}
	return strconv.Itoa(int(n)) + " issues"
}

// comicTitle is a comic's title with its year, as a reader lists it.
func comicTitle(c *pb.Comic) string {
	m := c.GetMetadata()
	title := cmp.Or(m.GetTitle(), c.GetId())
	if m.GetYear() > 0 {
		title += " (" + strconv.Itoa(int(m.GetYear())) + ")"
	}
	return title
}

func (s *Server) handleOPDSComic(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.opts.Data.Comics.GetComic(ctx, &pb.GetComicRequest{Id: r.PathValue("id")})
	if err != nil {
		opdsFailed(w, r, "the comic", err)
		return
	}
	resp, err := s.opts.Data.Issues.ListIssues(ctx, &pb.ListIssuesRequest{
		Comic: c.GetId(), IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page"),
	})
	if err != nil {
		opdsFailed(w, r, "the comic's issues", err)
		return
	}
	f := &opds.Feed{
		ID: "urn:clustarr:comic:" + c.GetUid(), Title: comicTitle(c),
		Links: append([]opds.Link{{Rel: opds.RelUp, Type: opds.NavigationType, Href: "/opds/comics"}}, nextLink(r, opds.AcquisitionType, resp.GetNextPageToken())...),
	}
	for _, i := range resp.GetIssues() {
		f.Entries = append(f.Entries, s.issueEntry(i, c))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

// handleOPDSSearch is one page of the books and one of the issues a
// reader's words find, each on disk.
func (s *Server) handleOPDSSearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	f := &opds.Feed{ID: "urn:clustarr:opds:search:" + url.QueryEscape(q), Title: "Search: " + q}
	if q == "" {
		s.writeFeed(w, r, opds.AcquisitionType, f)
		return
	}
	books, err := s.opts.Data.Books.ListBooks(ctx, &pb.ListBooksRequest{Query: q, IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize})
	if err != nil {
		opdsFailed(w, r, "the books", err)
		return
	}
	for _, b := range books.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, ""))
	}
	issues, err := s.opts.Data.Issues.ListIssues(ctx, &pb.ListIssuesRequest{Query: q, IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize})
	if err != nil {
		opdsFailed(w, r, "the issues", err)
		return
	}
	for _, i := range issues.GetIssues() {
		f.Entries = append(f.Entries, s.issueEntry(i, nil))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

// images are an item's cover links: its stored poster, else none.
func images(kind mediakind.Kind, uid string, artwork []*pb.Artwork) []opds.Link {
	full, _ := art(kind, uid, artwork, "poster")
	if full == "" {
		return nil
	}
	thumb, _ := artAt(kind, uid, artwork, "poster", 300)
	return []opds.Link{
		{Rel: opds.RelImage, Type: "image/jpeg", Href: full},
		{Rel: opds.RelThumbnail, Type: "image/jpeg", Href: cmp.Or(thumb, full)},
	}
}

// bookEntry is a book with its files.
func (s *Server) bookEntry(b *pb.Book, author string) opds.Entry {
	m := b.GetMetadata()
	title := cmp.Or(m.GetTitle(), b.GetId())
	if m.GetSubtitle() != "" {
		title += ": " + m.GetSubtitle()
	}
	e := opds.Entry{
		ID: "urn:clustarr:book:" + b.GetUid(), Title: title, Updated: updatedOf(b.GetFiles(), b.GetCreatedAt().AsTime()),
		Summary: m.GetOverview(), Language: m.GetLanguage(), Publisher: m.GetPublisher(), Categories: m.GetGenres(),
	}
	if author != "" {
		e.Authors = []opds.Person{{Name: author}}
	}
	if m.GetReleaseDate() != nil {
		t := m.GetReleaseDate().AsTime()
		e.Published = &t
	}
	e.Links = append(images(mediakind.Book, b.GetUid(), b.GetState().GetArtwork()), fileLinks(b.GetFiles())...)
	return e
}

// issueEntry is an issue with its files and, for a comic archive, its
// pages; comic is nil when the feed does not hold it.
func (s *Server) issueEntry(i *pb.Issue, comic *pb.Comic) opds.Entry {
	title := "#" + i.GetNumber()
	if comic != nil {
		title = cmp.Or(comic.GetMetadata().GetTitle(), comic.GetId()) + " " + title
	}
	if i.GetTitle() != "" {
		title += ": " + i.GetTitle()
	}
	e := opds.Entry{
		ID: "urn:clustarr:issue:" + i.GetUid(), Title: title, Updated: updatedOf(i.GetFiles(), i.GetCreatedAt().AsTime()),
		Summary: i.GetOverview(),
	}
	for _, c := range i.GetCredits() {
		if c.GetName() != "" && len(e.Authors) < 8 {
			e.Authors = append(e.Authors, opds.Person{Name: c.GetName()})
		}
	}
	if i.GetDate() != nil {
		t := i.GetDate().AsTime()
		e.Published = &t
	}
	switch {
	case i.GetCoverUrl() != "":
		e.Links = append(e.Links, opds.Link{Rel: opds.RelImage, Type: "image/jpeg", Href: i.GetCoverUrl()},
			opds.Link{Rel: opds.RelThumbnail, Type: "image/jpeg", Href: i.GetCoverUrl()})
	case comic != nil:
		e.Links = append(e.Links, images(mediakind.Comic, comic.GetUid(), comic.GetState().GetArtwork())...)
	}
	e.Links = append(e.Links, fileLinks(i.GetFiles())...)
	return e
}

// updatedOf is when an entry last changed: its newest file's time, else
// the item's.
func updatedOf(files []*pb.MediaFile, item time.Time) time.Time {
	out := item
	for _, f := range files {
		if t := f.GetModifiedAt().AsTime(); f.GetModifiedAt() != nil && t.After(out) {
			out = t
		}
	}
	return out
}

// streamable are the archives a page is read from (pkg/mediainfo/pages).
var streamable = map[string]bool{".cbz": true, ".cbr": true, ".cb7": true, ".cbt": true}

// fileLinks are a file's acquisition link and, for a comic archive whose
// pages were counted at import, its PSE stream.
func fileLinks(files []*pb.MediaFile) []opds.Link {
	var out []opds.Link
	for _, f := range files {
		ext := strings.ToLower(filepath.Ext(f.GetPath()))
		out = append(out, opds.Link{
			Rel: opds.RelAcquisition, Type: opds.MediaType(ext), Href: "/opds/files/" + url.PathEscape(f.GetId()),
			Title: strings.ToUpper(strings.TrimPrefix(ext, ".")),
		})
		if n := f.GetMediaInfo().GetPageCount(); n > 0 && streamable[ext] {
			out = append(out, opds.Link{
				Rel: opds.RelPSEStream, Type: "image/jpeg", PSECount: int(n),
				Href: "/opds/pages/" + url.PathEscape(f.GetId()) + "/{pageNumber}?width={maxWidth}",
			})
		}
	}
	return out
}

// readable is a book's or an issue's file and its path under the media
// mount; false, with the answer written, for anything else.
func (s *Server) readable(w http.ResponseWriter, r *http.Request) (*pb.MediaFile, string, bool) {
	f, err := s.opts.Data.Files.GetFile(r.Context(), &pb.GetFileRequest{Id: r.PathValue("id")})
	if err != nil {
		opdsFailed(w, r, "the file", err)
		return nil, "", false
	}
	switch f.GetMedia().GetKind() {
	case pb.MediaKind_MEDIA_KIND_BOOK, pb.MediaKind_MEDIA_KIND_ISSUE:
	default:
		http.Error(w, "the file does not exist", http.StatusNotFound)
		return nil, "", false
	}
	path, ok := underRoot(s.opts.OPDSRoot, f.GetPath())
	if !ok {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "an OPDS file outside the media mount", "file", f.GetId())
		http.Error(w, "the file does not exist", http.StatusNotFound)
		return nil, "", false
	}
	return f, path, true
}

// underRoot is path resolved, links and all, when it lies under root.
func underRoot(root, path string) (string, bool) {
	if root == "" || !filepath.IsAbs(path) {
		return "", false
	}
	realRoot, err := filepath.EvalSymlinks(filepath.Clean(root))
	if err != nil {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(realRoot, resolved)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return resolved, true
}

func (s *Server) handleOPDSFile(w http.ResponseWriter, r *http.Request) {
	_, path, ok := s.readable(w, r)
	if !ok {
		return
	}
	fh, err := os.Open(path)
	if err != nil {
		http.Error(w, "the file could not be opened", http.StatusNotFound)
		return
	}
	defer func() { _ = fh.Close() }()
	st, err := fh.Stat()
	if err != nil || !st.Mode().IsRegular() {
		http.Error(w, "the file could not be opened", http.StatusNotFound)
		return
	}
	name := filepath.Base(path)
	w.Header().Set("Content-Type", opds.MediaType(filepath.Ext(name)))
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, name, st.ModTime(), fh)
}

// handleOPDSPage is one page of a comic archive, as the archive holds it:
// a reader's maxWidth is not acted on, so no image is decoded here.
func (s *Server) handleOPDSPage(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 0 {
		http.Error(w, "a page is a number from 0", http.StatusBadRequest)
		return
	}
	_, path, ok := s.readable(w, r)
	if !ok {
		return
	}
	page, err := pages.Open(path, n)
	switch {
	case errors.Is(err, pages.ErrNoPage):
		http.Error(w, fmt.Sprintf("the archive has no page %d", n), http.StatusNotFound)
		return
	case errors.Is(err, pages.ErrUnsupported):
		http.Error(w, "the file is no comic archive", http.StatusNotFound)
		return
	case err != nil:
		logging.FromContext(r.Context()).WarnContext(r.Context(), "read a comic page", "page", n, "err", err)
		http.Error(w, "the page could not be read", http.StatusUnprocessableEntity)
		return
	}
	defer func() { _ = page.Body.Close() }()
	w.Header().Set("Content-Type", page.ContentType)
	if page.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(page.Size, 10))
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	if _, err := io.Copy(w, page.Body); err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "send a comic page", "page", n, "err", err)
	}
}
