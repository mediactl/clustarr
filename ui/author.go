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
	"net/http"
	"sort"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// An author's page (2026-11-10 design §9.3; plan W4b.2) is the series
// page's shape with the author's books as the one table: the hero with the
// author's photo, name, born and died dates, genres and provider logos, the
// Status fact read from the container rollup, the action bar (Refresh &
// Scan, Search, Rename, Edit, Delete -- no interactive search of its own)
// and the books table inline, each title opening its Book page. The books
// are listed through the reader's spec.authorRef index (ui/reader.go),
// never a namespace List filtered in memory. Nothing here writes.

// handleAuthorXPage serves GET /library/{namespace}/author/{name}, the
// author's page (a literal route, so it wins over the generic item route).
// An author Add New just created is in the cluster before the library
// view's next rebuild, and is told to wait rather than 404.
func (s *Server) handleAuthorXPage(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	item, nb, ok := s.libraryItemAround(r.Context(), ns, string(mediakind.Author), name)
	if !ok {
		s.notFoundUnlessJustAdded(w, r, ns, string(mediakind.Author), name)
		return
	}
	preloadable(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.AuthorXPage(s.authorXPage(r.Context(), item, nb)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render author page", "err", err)
	}
}

// authorXPage builds the author's page: the item page's details (the
// photo, path, overview, genres, neighbours and the Edit dialog's profiles,
// itemDetail's), the Author's own dates, links and counts, and its books.
func (s *Server) authorXPage(ctx context.Context, item cards.LibraryItem, nb around) views.AuthorXView {
	v := views.AuthorXView{Detail: s.itemDetail(ctx, item, nb)}
	if a, ok := s.getAuthor(ctx, item.Ref.Name); ok {
		st := a.GetState()
		v.Links = authorXLinks(a)
		v.BookCount, v.BookFileCount = st.GetBookCount(), st.GetBookFileCount()
		v.BookTracked = st.GetBookFileCount() + st.GetMissingChildCount() + st.GetDownloadingChildCount()
		v.Born, v.Died = a.GetMetadata().GetBorn(), a.GetMetadata().GetDied()
	}
	books, err := s.bookXRows(ctx, item.Ref.Namespace, item.Ref.Name)
	if err != nil {
		logging.FromContext(ctx).Error("list an author's books", "author", item.Ref.String(), "err", err)
	}
	v.Books = books
	audiobooks, err := s.audiobookTiles(ctx, item.Ref.Namespace, item.Ref.Name)
	if err != nil {
		logging.FromContext(ctx).ErrorContext(ctx, "list an author's audiobooks", "author", item.Ref.String(), "err", err)
	}
	v.Audiobooks = audiobooks
	return v
}

// audiobookTiles lists the Audiobooks that name author (spec.authorRef),
// which the data service picks, in reading order: the ones of a series
// first, series by series in their places, then the rest oldest first; a
// tie goes to the older, then to the title. Nil with no data service.
func (s *Server) audiobookTiles(ctx context.Context, namespace, author string) ([]views.AudiobookTile, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	type placed struct {
		tile   views.AudiobookTile
		series string
		place  float64
	}
	var all []placed
	req := &pb.ListAudiobooksRequest{Author: author, PageSize: listPage}
	for {
		page, err := s.opts.Data.Audiobooks.ListAudiobooks(ctx, req)
		if err != nil {
			return nil, err
		}
		for _, a := range page.GetAudiobooks() {
			p := placed{tile: audiobookTile(namespace, a), series: a.GetMetadata().GetSeries().GetSeries()}
			// A place that is no number ("1-3", "") sorts before the first.
			p.place, _ = strconv.ParseFloat(a.GetMetadata().GetSeries().GetPosition(), 64)
			all = append(all, p)
		}
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		a, b := all[i], all[j]
		switch {
		case (a.series == "") != (b.series == ""):
			return a.series != ""
		case a.series != b.series:
			return a.series < b.series
		case a.series != "" && a.place != b.place:
			return a.place < b.place
		case a.tile.ReleaseDate != b.tile.ReleaseDate:
			return a.tile.ReleaseDate < b.tile.ReleaseDate
		}
		return a.tile.DisplayTitle() < b.tile.DisplayTitle()
	})
	tiles := make([]views.AudiobookTile, 0, len(all))
	for _, p := range all {
		tiles = append(tiles, p.tile)
	}
	return tiles, nil
}

// audiobookTile is one audiobook on its author's page.
func audiobookTile(ns string, a *pb.Audiobook) views.AudiobookTile {
	st, md := a.GetState(), a.GetMetadata()
	t := views.AudiobookTile{
		Namespace: ns, Name: a.GetId(), Title: md.GetTitle(),
		Monitored: monitoredOrDefault(a.Monitored), HasFile: st.GetHasFile(), Phase: word(st.GetPhase()),
	}
	if series := md.GetSeries(); series != nil {
		t.Series = seriesPlace(series.GetSeries(), series.GetPosition())
	}
	if released, ok := at(md.GetReleaseDate()); ok {
		t.ReleaseDate = released.Format(time.DateOnly)
	}
	t.Cover, _ = artAt(mediakind.Audiobook, a.GetUid(), st.GetArtwork(), artPoster, cards.ArtWidthRow)
	return t
}

// authorXLinks are the author's provider pages, each with a logo the ui
// holds (views.Providers): Open Library from spec.openLibraryID, or the
// Audible author page from spec.asin in its region's marketplace, then the
// Goodreads, Wikipedia and Hardcover pages the metadata's links name. A
// Hardcover page is the metadata's links entry of type hardcover, which
// the Hardcover client records from the row's slug (or the gateway's
// PageProvider ask, for an author Open Library answered, by the
// spec.hardcoverID the gateway threads beside the Open Library key); the
// numeric spec.hardcoverID alone makes no link, since Hardcover's site
// addresses an author by slug.
func authorXLinks(a *pb.Author) []views.Link {
	var links []views.Link
	if id := a.GetOpenLibraryId(); id != "" {
		links = append(links, views.Link{Label: "Open Library", Href: "https://openlibrary.org/authors/" + id, Provider: views.ProviderOpenLibrary})
	} else if asin := a.GetAsin(); asin != "" {
		links = append(links, views.Link{Label: "Audible", Href: audibleAuthorURL(asin, a.GetRegion()), Provider: views.ProviderAudible})
	}
	return append(links, providerLinksOf(a.GetMetadata().GetLinks())...)
}

// getAuthor reads an author from the data service; false when it is not
// there, the service is away or none is configured.
func (s *Server) getAuthor(ctx context.Context, name string) (*pb.Author, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	a, err := s.opts.Data.Authors.GetAuthor(ctx, &pb.GetAuthorRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an author for its page", "author", name, "err", err)
		}
		return nil, false
	}
	return a, true
}

// getBook reads a book, with its file, from the data service, as getAuthor
// does an author.
func (s *Server) getBook(ctx context.Context, name string) (*pb.Book, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	b, err := s.opts.Data.Books.GetBook(ctx, &pb.GetBookRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read a book for its page", "book", name, "err", err)
		}
		return nil, false
	}
	return b, true
}

// providerLinksOf turns the metadata's links into the hero's logos, for the
// providers the ui has a logo for and in a fixed order: Hardcover,
// Goodreads, Wikipedia. The rest (Wikidata, VIAF, LibraryThing, an
// author's homepage) have no logo and are not shown.
func providerLinksOf(links []*pb.Link) []views.Link {
	var out []views.Link
	for _, want := range []struct{ typ, label, provider string }{
		{"hardcover", "Hardcover", views.ProviderHardcover},
		{"goodreads", "Goodreads", views.ProviderGoodreads},
		{"wikipedia", "Wikipedia", views.ProviderWikipedia},
	} {
		for _, l := range links {
			if l.GetType() == want.typ && l.GetUrl() != "" {
				out = append(out, views.Link{Label: want.label, Href: l.GetUrl(), Provider: want.provider})
				break
			}
		}
	}
	return out
}

// bookXRows lists an author's Books through the reader's spec.authorRef
// index (ui.BookAuthorRefField) and orders them as the books table does:
// an undated book first, then oldest first, then by title.
func (s *Server) bookXRows(ctx context.Context, namespace, author string) ([]views.BookRow, error) {
	books, err := s.bookXList(ctx, author)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	rows := make([]views.BookRow, 0, len(books))
	for _, b := range books {
		rows = append(rows, bookRow(namespace, b, now))
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].ReleaseDate != rows[j].ReleaseDate {
			return rows[i].ReleaseDate < rows[j].ReleaseDate
		}
		return rows[i].DisplayTitle() < rows[j].DisplayTitle()
	})
	return rows, nil
}

// bookXList is an author's Books as the reader holds them, by the
// spec.authorRef index; nil with no reader.
func (s *Server) bookXList(ctx context.Context, author string) ([]*pb.Book, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.Book
	req := &pb.ListBooksRequest{Author: author, PageSize: listPage}
	for {
		page, err := s.opts.Data.Books.ListBooks(ctx, req)
		if err != nil {
			return nil, err
		}
		out = append(out, page.GetBooks()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}
