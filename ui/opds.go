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
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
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
//
// The feeds take the shapes readers are built against (§3.1, 2026-12-15):
// comics as Kavita and Komga serve them -- a navigation entry per series,
// with its cover, summary, publisher and genres, opening on its issues --
// and books as calibre's content server lays them out: newest, by title,
// and by author, series, publisher, language and subject, each book with
// its series and position, subjects, identifiers and rating. Every link is
// absolute, and every cover is served from this host as JPEG or PNG
// (/art's ?nowebp): readers resolve a relative image URL each their own
// way, and the object store's public host refuses a request carrying the
// reader's Basic credential (403), which a reader sends to every host.

// opdsPageSize is the entries of one feed page.
const opdsPageSize = 50

func (s *Server) opdsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /opds", s.opdsOn(s.handleOPDSRoot))
	mux.HandleFunc("GET /opds/search.xml", s.opdsOn(s.handleOPDSOpenSearch))
	mux.HandleFunc("GET /opds/search", s.opdsOn(s.handleOPDSSearch))
	mux.HandleFunc("GET /opds/authors", s.opdsOn(s.handleOPDSAuthors))
	mux.HandleFunc("GET /opds/authors/{id}", s.opdsOn(s.handleOPDSAuthor))
	mux.HandleFunc("GET /opds/books", s.opdsOn(s.handleOPDSBooks))
	mux.HandleFunc("GET /opds/books/new", s.opdsOn(s.handleOPDSNewBooks))
	mux.HandleFunc("GET /opds/books/{field}", s.opdsOn(s.handleOPDSBookGroups))
	mux.HandleFunc("GET /opds/books/{field}/{value}", s.opdsOn(s.handleOPDSBookGroup))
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
	absolute(externalBase(r), f)
	w.Header().Set("Content-Type", kind+";charset=utf-8")
	w.Header().Set("Cache-Control", "private, no-cache")
	if _, err := f.WriteTo(w); err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "write an OPDS feed", "err", err)
	}
}

// absolute makes every link of f that names a path on this host a URL
// under base.
func absolute(base string, f *opds.Feed) {
	abs := func(href string) string {
		if strings.HasPrefix(href, "/") && !strings.HasPrefix(href, "//") {
			return base + href
		}
		return href
	}
	f.Icon = abs(f.Icon)
	for i := range f.Links {
		f.Links[i].Href = abs(f.Links[i].Href)
	}
	for i := range f.Entries {
		for j := range f.Entries[i].Links {
			f.Entries[i].Links[j].Href = abs(f.Entries[i].Links[j].Href)
		}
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

// bookFields are the fields books are browsed by, in the root's order,
// each with its path under /opds/books and its root entry.
var bookFields = []struct {
	path    string
	field   pb.BookField
	title   string
	summary string
}{
	{"series", pb.BookField_BOOK_FIELD_SERIES, "Books by series", "Books by series, each in its order."},
	{"publishers", pb.BookField_BOOK_FIELD_PUBLISHER, "Books by publisher", "Books by publisher."},
	{"languages", pb.BookField_BOOK_FIELD_LANGUAGE, "Books by language", "Books by language."},
	{"subjects", pb.BookField_BOOK_FIELD_SUBJECT, "Books by subject", "Books by genre and subject."},
}

// bookFieldOf is the field a /opds/books/{field} path names.
func bookFieldOf(path string) (pb.BookField, string, bool) {
	for _, f := range bookFields {
		if f.path == path {
			return f.field, f.title, true
		}
	}
	return 0, "", false
}

// handleOPDSRoot is the catalog's start, laid out as calibre's: newest
// books, books by title, then by author and each field a book on disk
// holds a value of, then comics by series.
func (s *Server) handleOPDSRoot(w http.ResponseWriter, r *http.Request) {
	nav := func(id, title, href, kind, summary string) opds.Entry {
		return opds.Entry{
			ID: "urn:clustarr:opds:" + id, Title: title, Updated: s.now(), Content: summary,
			Links: []opds.Link{{Rel: opds.RelSubsection, Type: kind, Href: href}},
		}
	}
	entries := []opds.Entry{
		nav("books:new", "Newest books", "/opds/books/new", opds.AcquisitionType, "Books on disk, newest added first."),
		nav("books", "Books by title", "/opds/books", opds.AcquisitionType, "Every book on disk, by title."),
		nav("authors", "Books by author", "/opds/authors", opds.NavigationType, "Books by author."),
	}
	for _, f := range bookFields {
		resp, err := s.opts.Data.Books.BrowseBooks(r.Context(), &pb.BrowseBooksRequest{Field: f.field, PageSize: 1})
		if err != nil {
			// The start stays up without one list: a data service older than
			// BrowseBooks answers Unimplemented while the ui rolls ahead of it.
			logging.FromContext(r.Context()).WarnContext(r.Context(), "count books for the OPDS start", "list", f.path, "err", err)
			continue
		}
		if resp.GetTotal() > 0 {
			entries = append(entries, nav("books:"+f.path, f.title, "/opds/books/"+f.path, opds.NavigationType, f.summary))
		}
	}
	entries = append(entries, nav("comics", "Comics", "/opds/comics", opds.NavigationType, "Comics and manga, by series."))
	s.writeFeed(w, r, opds.NavigationType, &opds.Feed{ID: "urn:clustarr:opds", Title: "clustarr", Entries: entries})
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
	names := map[string]string{a.GetId(): name}
	for _, b := range resp.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, names))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

func (s *Server) handleOPDSBooks(w http.ResponseWriter, r *http.Request) {
	s.writeBooks(w, r, "urn:clustarr:opds:books", "Books by title", "/opds", &pb.BrowseBooksRequest{})
}

func (s *Server) handleOPDSNewBooks(w http.ResponseWriter, r *http.Request) {
	s.writeBooks(w, r, "urn:clustarr:opds:books:new", "Newest books", "/opds", &pb.BrowseBooksRequest{Order: pb.BookOrder_BOOK_ORDER_ADDED})
}

// writeBooks is the acquisition feed of a page of the books req picks,
// each with its files.
func (s *Server) writeBooks(w http.ResponseWriter, r *http.Request, id, title, up string, req *pb.BrowseBooksRequest) {
	req.IncludeFiles, req.PageSize, req.PageToken = true, opdsPageSize, r.URL.Query().Get("page")
	resp, err := s.opts.Data.Books.BrowseBooks(r.Context(), req)
	if err != nil {
		opdsFailed(w, r, "the books", err)
		return
	}
	f := &opds.Feed{
		ID: id, Title: title, TotalResults: int(resp.GetTotal()), ItemsPerPage: opdsPageSize,
		Links: append([]opds.Link{{Rel: opds.RelUp, Type: opds.NavigationType, Href: up}}, nextLink(r, opds.AcquisitionType, resp.GetNextPageToken())...),
	}
	names := s.authorNames(r.Context(), resp.GetBooks())
	for _, b := range resp.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, names))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

// handleOPDSBookGroups is a navigation feed of the values a field takes
// among the books on disk -- the series, publishers, languages or
// subjects -- each opening on its books, its cover its first book's.
func (s *Server) handleOPDSBookGroups(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("field")
	field, title, ok := bookFieldOf(path)
	if !ok {
		http.Error(w, "no such list of books", http.StatusNotFound)
		return
	}
	resp, err := s.opts.Data.Books.BrowseBooks(r.Context(), &pb.BrowseBooksRequest{
		Field: field, PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page"),
	})
	if err != nil {
		opdsFailed(w, r, "the books", err)
		return
	}
	f := &opds.Feed{
		ID: "urn:clustarr:opds:books:" + path, Title: title, TotalResults: int(resp.GetTotal()), ItemsPerPage: opdsPageSize,
		Links: append([]opds.Link{{Rel: opds.RelUp, Type: opds.NavigationType, Href: "/opds"}}, nextLink(r, opds.NavigationType, resp.GetNextPageToken())...),
	}
	for _, g := range resp.GetGroups() {
		e := opds.Entry{
			ID: "urn:clustarr:opds:books:" + path + ":" + url.PathEscape(g.GetValue()), Title: bookGroupTitle(field, g.GetValue()),
			Updated: s.now(), Content: booksOnDisk(g.GetCount()),
			Links: []opds.Link{{Rel: opds.RelSubsection, Type: opds.AcquisitionType, Href: "/opds/books/" + path + "/" + url.PathEscape(g.GetValue())}},
		}
		if first := g.GetFirst(); first != nil {
			e.Links = append(e.Links, images(mediakind.Book, first.GetUid(), first.GetState().GetArtwork())...)
		}
		f.Entries = append(f.Entries, e)
	}
	s.writeFeed(w, r, opds.NavigationType, f)
}

// bookGroupTitle is a value as a reader lists it: a language by its name.
func bookGroupTitle(field pb.BookField, value string) string {
	if field == pb.BookField_BOOK_FIELD_LANGUAGE {
		return languageName(value)
	}
	return value
}

// handleOPDSBookGroup is the books holding one value of a field: a
// series' in its order, the rest by title.
func (s *Server) handleOPDSBookGroup(w http.ResponseWriter, r *http.Request) {
	path := r.PathValue("field")
	field, _, ok := bookFieldOf(path)
	if !ok {
		http.Error(w, "no such list of books", http.StatusNotFound)
		return
	}
	value := r.PathValue("value")
	s.writeBooks(w, r, "urn:clustarr:opds:books:"+path+":"+url.PathEscape(value), bookGroupTitle(field, value), "/opds/books/"+path,
		&pb.BrowseBooksRequest{Field: field, Value: value})
}

// authorNames are the names of the authors of books, by id; an author
// that cannot be read is left out, its books listed without a name.
func (s *Server) authorNames(ctx context.Context, books []*pb.Book) map[string]string {
	names := map[string]string{}
	for _, b := range books {
		id := b.GetAuthor()
		if _, ok := names[id]; ok || id == "" {
			continue
		}
		a, err := s.opts.Data.Authors.GetAuthor(ctx, &pb.GetAuthorRequest{Id: id})
		if err != nil {
			logging.FromContext(ctx).WarnContext(ctx, "read a book's author for OPDS", "author", id, "err", err)
			names[id] = ""
			continue
		}
		names[id] = cmp.Or(a.GetMetadata().GetName(), id)
	}
	return names
}

func (s *Server) handleOPDSComics(w http.ResponseWriter, r *http.Request) {
	resp, err := s.opts.Data.Comics.ListComics(r.Context(), &pb.ListComicsRequest{PageSize: opdsPageSize, PageToken: r.URL.Query().Get("page")})
	if err != nil {
		opdsFailed(w, r, "the comics", err)
		return
	}
	f := &opds.Feed{ID: "urn:clustarr:opds:comics", Title: "Comics", Links: nextLink(r, opds.NavigationType, resp.GetNextPageToken())}
	for _, c := range resp.GetComics() {
		f.Entries = append(f.Entries, s.comicEntry(c))
	}
	s.writeFeed(w, r, opds.NavigationType, f)
}

// comicEntry is a series as Kavita and Komga list one: a navigation
// subsection opening on its issues, with its cover, summary, publisher,
// language and genres, and what it holds on disk.
func (s *Server) comicEntry(c *pb.Comic) opds.Entry {
	m := c.GetMetadata()
	facts := []string{issuesOnDisk(c.GetState().GetIssueFileCount())}
	for _, v := range []string{m.GetPublisher(), m.GetStatus()} {
		if v != "" {
			facts = append(facts, v)
		}
	}
	e := opds.Entry{
		ID: "urn:clustarr:comic:" + c.GetUid(), Title: comicTitle(c), Updated: s.now(), Summary: providerText(m.GetOverview()),
		Content: strings.Join(facts, " · "), Publisher: m.GetPublisher(), Language: m.GetLanguage(),
		Categories: m.GetGenres(),
		Links:      []opds.Link{{Rel: opds.RelSubsection, Type: opds.NavigationType, Href: "/opds/comics/" + url.PathEscape(c.GetId()), Title: comicTitle(c)}},
	}
	if m.GetYear() > 0 {
		e.Issued = strconv.Itoa(int(m.GetYear()))
	}
	e.Links = append(e.Links, images(mediakind.Comic, c.GetUid(), c.GetState().GetArtwork())...)
	return e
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
	if img := images(mediakind.Comic, c.GetUid(), c.GetState().GetArtwork()); len(img) > 0 {
		f.Icon = img[0].Href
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
	names := s.authorNames(ctx, books.GetBooks())
	for _, b := range books.GetBooks() {
		f.Entries = append(f.Entries, s.bookEntry(b, names))
	}
	issues, err := s.opts.Data.Issues.ListIssues(ctx, &pb.ListIssuesRequest{Query: q, IncludeFiles: true, HasFile: new(true), PageSize: opdsPageSize})
	if err != nil {
		opdsFailed(w, r, "the issues", err)
		return
	}
	comics := map[string]*pb.Comic{}
	for _, i := range issues.GetIssues() {
		c, ok := comics[i.GetComic()]
		if !ok && i.GetComic() != "" {
			if c, err = s.opts.Data.Comics.GetComic(ctx, &pb.GetComicRequest{Id: i.GetComic()}); err != nil {
				logging.FromContext(ctx).WarnContext(ctx, "read an issue's comic for OPDS", "comic", i.GetComic(), "err", err)
				c = nil
			}
			comics[i.GetComic()] = c
		}
		f.Entries = append(f.Entries, s.issueEntry(i, c))
	}
	s.writeFeed(w, r, opds.AcquisitionType, f)
}

// images are an item's cover links: its stored poster from this host's
// /art, JPEG or PNG (?nowebp), its bytes sent from here (?inline), never
// a redirect to the object store's public host; else none.
func images(kind mediakind.Kind, uid string, artwork []*pb.Artwork) []opds.Link {
	full, _ := art(kind, uid, artwork, cards.ImagePoster)
	if full == "" {
		return nil
	}
	full += "&" + cards.ArtNoWebP + "=1&" + cards.ArtInline + "=1"
	return []opds.Link{
		{Rel: opds.RelImage, Type: "image/jpeg", Href: full},
		{Rel: opds.RelThumbnail, Type: "image/jpeg", Href: full},
	}
}

// opdsMaxSubjects caps a book's categories: a provider's subject list runs
// to dozens.
const opdsMaxSubjects = 12

// bookEntry is a book with its files, as calibre's content server writes
// one: its author (from names, by author id), series and position,
// subjects as categories, identifiers, publisher, language and issued
// date, and a content block of the series, rating, subjects and page
// count above its description.
func (s *Server) bookEntry(b *pb.Book, names map[string]string) opds.Entry {
	m := b.GetMetadata()
	title := cmp.Or(m.GetTitle(), b.GetId())
	if m.GetSubtitle() != "" {
		title += ": " + m.GetSubtitle()
	}
	e := opds.Entry{
		ID: "urn:clustarr:book:" + b.GetUid(), Title: title, Updated: updatedOf(b.GetFiles(), b.GetCreatedAt().AsTime()),
		Summary: providerText(m.GetOverview()), Language: m.GetLanguage(), Publisher: m.GetPublisher(), Categories: bookSubjects(m),
	}
	if name := names[b.GetAuthor()]; name != "" {
		e.Authors = []opds.Person{{Name: name}}
	}
	if m.GetReleaseDate() != nil {
		t := m.GetReleaseDate().AsTime()
		e.Published, e.Issued = &t, t.UTC().Format(time.DateOnly)
	}
	for _, ed := range m.GetEditions() {
		if ed.GetId() == b.GetEditionId() && ed.GetIsbn13() != "" {
			e.Identifiers = append(e.Identifiers, "urn:isbn:"+ed.GetIsbn13())
		}
	}
	e.Content, e.ContentHTML = bookContent(m, e.Categories), true
	e.Links = append(images(mediakind.Book, b.GetUid(), b.GetState().GetArtwork()), fileLinks(b.GetFiles())...)
	return e
}

// bookSubjects are a book's genres and subjects a reader browses by -- not
// a provider's key=value -- each once, at most opdsMaxSubjects.
func bookSubjects(m *pb.BookMetadata) []string {
	var out []string
	for _, v := range slices.Concat(m.GetGenres(), m.GetSubjects()) {
		v = strings.TrimSpace(v)
		if v == "" || strings.Contains(v, "=") || slices.Contains(out, v) {
			continue
		}
		if out = append(out, v); len(out) == opdsMaxSubjects {
			break
		}
	}
	return out
}

// bookContent is calibre's content block: SERIES, RATING, TAGS and PAGES
// lines, then the description.
func bookContent(m *pb.BookMetadata, subjects []string) string {
	var lines []string
	for _, l := range m.GetSeriesLinks() {
		if l.GetSeries() == "" {
			continue
		}
		line := "SERIES: " + html.EscapeString(l.GetSeries())
		if l.GetPosition() != "" {
			line += " [" + html.EscapeString(l.GetPosition()) + "]"
		}
		lines = append(lines, line)
	}
	if stars := ratingStars(m.GetRatings()); stars != "" {
		lines = append(lines, "RATING: "+stars)
	}
	if len(subjects) > 0 {
		lines = append(lines, "TAGS: "+html.EscapeString(strings.Join(subjects, ", ")))
	}
	if n := bookPages(m); n > 0 {
		lines = append(lines, "PAGES: "+strconv.Itoa(int(n)))
	}
	var out strings.Builder
	if len(lines) > 0 {
		out.WriteString("<p>" + strings.Join(lines, "<br/>") + "</p>")
	}
	for _, para := range strings.Split(providerText(m.GetOverview()), "\n\n") {
		if para != "" {
			out.WriteString("<p>" + html.EscapeString(para) + "</p>")
		}
	}
	return out.String()
}

// ratingStars is the first rating as five stars, as calibre shows one; ""
// for none.
func ratingStars(rs []*pb.Rating) string {
	for _, r := range rs {
		if r.GetValueCentis() <= 0 {
			continue
		}
		n := min(5, max(0, int((r.GetValueCentis()+100)/200)))
		return strings.Repeat("★", n) + strings.Repeat("☆", 5-n)
	}
	return ""
}

// bookPages is a book's page count: its editions' first.
func bookPages(m *pb.BookMetadata) int32 {
	for _, ed := range m.GetEditions() {
		if ed.GetPageCount() > 0 {
			return ed.GetPageCount()
		}
	}
	return 0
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
		Summary: providerText(i.GetOverview()), Content: fileFacts(i.GetFiles()),
	}
	if comic != nil {
		e.Publisher, e.Language = comic.GetMetadata().GetPublisher(), comic.GetMetadata().GetLanguage()
	}
	for _, c := range i.GetCredits() {
		if c.GetName() != "" && len(e.Authors) < 8 {
			e.Authors = append(e.Authors, opds.Person{Name: c.GetName()})
		}
	}
	if i.GetDate() != nil {
		t := i.GetDate().AsTime()
		e.Published, e.Issued = &t, t.UTC().Format(time.DateOnly)
	}
	// An issue's cover is its own: the provider's, else the first page of
	// its archive (as Komga and Kavita take one), else its series'.
	switch first := firstPage(i.GetFiles()); {
	case i.GetCoverUrl() != "":
		e.Links = append(e.Links, opds.Link{Rel: opds.RelImage, Type: "image/jpeg", Href: i.GetCoverUrl()},
			opds.Link{Rel: opds.RelThumbnail, Type: "image/jpeg", Href: i.GetCoverUrl()})
	case first != "":
		e.Links = append(e.Links, opds.Link{Rel: opds.RelImage, Type: "image/jpeg", Href: first},
			opds.Link{Rel: opds.RelThumbnail, Type: "image/jpeg", Href: first})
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
			Title: strings.ToUpper(strings.TrimPrefix(ext, ".")), Length: f.GetSizeBytes(),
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

// firstPage is the PSE URL of the first page of the first comic archive
// among files whose pages were counted, "" for none.
func firstPage(files []*pb.MediaFile) string {
	for _, f := range files {
		if f.GetMediaInfo().GetPageCount() > 0 && streamable[strings.ToLower(filepath.Ext(f.GetPath()))] {
			return "/opds/pages/" + url.PathEscape(f.GetId()) + "/0"
		}
	}
	return ""
}

// fileFacts are what a reader lists of an entry's files, as Komga writes
// them: "CBZ · 34.2 MB · 24 pages".
func fileFacts(files []*pb.MediaFile) string {
	var out []string
	for _, f := range files {
		facts := []string{strings.ToUpper(strings.TrimPrefix(filepath.Ext(f.GetPath()), "."))}
		if n := f.GetSizeBytes(); n > 0 {
			facts = append(facts, megabytes(n))
		}
		if n := f.GetMediaInfo().GetPageCount(); n > 0 {
			facts = append(facts, strconv.Itoa(int(n))+" pages")
		}
		out = append(out, strings.Join(facts, " · "))
	}
	return strings.Join(out, "; ")
}

// megabytes is a size in MB to one place.
func megabytes(n int64) string {
	return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + " MB"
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
