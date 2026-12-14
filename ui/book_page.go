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
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// A book's page (2026-11-10 design §9.3; plan W4b.2) is the movie page for
// one book, filled from what the cluster already holds: the Book, its
// author's library card (or its own, standalone) and its MediaFile. The
// hero carries the cover, title and subtitle, the author, the reading
// order, the release date, pages, publisher and provider logos, the facts
// (status with the catalog's cutoff reason, quality, profile, path,
// monitored, ISBN, languages); then the editions, the Files table and the
// neighbouring books in series order. Nothing here fetches from a provider,
// and nothing here writes.

// handleBookXPage serves GET /library/{namespace}/book/{name}, the page a
// book's title opens (and preloads): an author's book's, or a standalone
// book's, which is the page its card opens.
func (s *Server) handleBookXPage(w http.ResponseWriter, r *http.Request) {
	s.renderBookXPage(w, r, true)
}

// renderBookXPage answers the book's page, preloadable when the route is
// one a link preloads; not found when the book, its author's card (or its
// own) or the reader is missing -- unless Add New just created a standalone
// Book the library view does not list yet, which is told to wait.
func (s *Server) renderBookXPage(w http.ResponseWriter, r *http.Request, preload bool) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	v, ok := s.bookXPage(r.Context(), ns, name)
	if !ok {
		if s.standaloneBookJustAdded(r.Context(), ns, name) {
			s.renderAddPending(w, r, name)
			return
		}
		notFound(w, r)
		return
	}
	if preload {
		preloadable(w)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.BookXPage(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render book page", "err", err)
	}
}

// standaloneBookJustAdded reports a Book without an authorRef that is in
// the cluster but not yet in the library view: Add New's standalone Book,
// told to wait rather than 404. An author's book the view does not hold
// (its author's card missing) is still not found, as before.
func (s *Server) standaloneBookJustAdded(ctx context.Context, ns, name string) bool {
	b, ok := s.getBook(ctx, name)
	return ok && b.Author == nil
}

// bookXPage builds a book's page. The book's card is its author's card
// with the book's own cover, title, year, monitoring and profile (the
// book's own, else the author's), or the standalone book's own card from
// the data service.
func (s *Server) bookXPage(ctx context.Context, ns, name string) (views.BookXView, bool) {
	b, ok := s.getBook(ctx, name)
	if !ok {
		return views.BookXView{}, false
	}
	st, md := b.GetState(), b.GetMetadata()
	row := bookRow(ns, b, time.Now())
	v := views.BookXView{Row: row, Standalone: row.Author == "", CutoffReason: st.GetCutoffReason()}
	var parent cards.LibraryItem
	var nb around // a standalone book's neighbours on its tab
	if v.Standalone {
		parent, nb, ok = s.libraryItemAround(ctx, ns, string(mediakind.Book), b.GetId())
	} else {
		parent, ok = s.libraryItem(ctx, ns, string(mediakind.Author), row.Author)
	}
	if !ok {
		return views.BookXView{}, false
	}
	// A standalone book has a folder of its own (bookHasFolder), so its
	// bar renders Delete (design §9.3), and Refresh & Scan and Rename once
	// its file is placed, when the folder is on disk (as itemFolder admits
	// it; a fileless one shows Refresh alone); an author's book takes its
	// author's folder, profile and root: its bar renders Refresh, its
	// author's Rename pair and an Edit of its monitoring (views.bookXToolbar,
	// R5-item-other-1), and no Delete, which import refuses for it.
	v.Detail = views.Detail{
		Item: bookXItem(ns, b, row, parent, v.Standalone), Path: st.GetPath(), Links: bookXLinks(b),
		CanScan: bookOwnsFolder(b), HasFolder: bookOwnsFolder(b) && st.GetHasFile(),
	}
	if !v.Standalone {
		v.AuthorTitle, v.AuthorURL, v.Author = parent.Title, views.DetailPath(parent), parent
	}
	if md != nil {
		v.Overview, v.Genres = md.GetOverview(), md.GetGenres()
		v.Pages, v.Publisher = md.GetPageCount(), md.GetPublisher()
		for _, l := range md.GetLanguages() {
			v.Languages = append(v.Languages, languageName(l))
		}
		v.ISBN = bookXISBN(b)
		v.Editions = bookXEditions(b)
	}
	v.Quality = st.GetFileFormat()
	if name := st.GetFileQuality().GetName(); name != "" {
		v.Quality = name
	}
	if st.GetHasFile() {
		for _, f := range b.GetFiles() {
			row, _ := fileRowOf(st.GetPath(), f)
			// The file is the book's whatever its media says, so the
			// Files table draws the book columns.
			if row.Kind == "" {
				row.Kind = mediakind.Book
			}
			v.Files = append(v.Files, row)
		}
	}
	if v.Standalone {
		v.Prev, v.Next = nb.prev, nb.next
	} else {
		v.Prev, v.Next, v.NeighbourOrder = s.bookXNeighbours(ctx, ns, b)
	}
	return v, true
}

// bookXItem is the book's library card as its page reads it: a standalone
// book's own card from the data service, else one built from the Book over
// its author's -- the author's tab, root folder and quality profile unless
// the book names its own -- with the book's cover from status.artwork
// (through /art, ADR-0011), its first publication year, its monitoring,
// phase and file.
func bookXItem(ns string, b *pb.Book, row views.BookRow, parent cards.LibraryItem, standalone bool) cards.LibraryItem {
	item := parent
	if !standalone {
		item = cards.LibraryItem{
			Ref: cards.Ref{Namespace: ns, Name: b.GetId()}, Kind: mediakind.Book,
			Title: row.DisplayTitle(), Tab: parent.Tab, RootFolder: parent.RootFolder,
			QualityProfileRef: parent.QualityProfileRef,
		}
		item.Poster, _ = artAt(mediakind.Book, b.GetUid(), b.GetState().GetArtwork(), artPoster, cards.ArtWidthCard)
		item.ArtKey = cards.ArtKeyOf(string(mediakind.Book), b.GetUid(), artPoster)
		if released, ok := at(b.GetMetadata().GetReleaseDate()); ok {
			item.Year = int32(released.Year()) //nolint:gosec // a year
		}
	}
	if ref := b.GetQualityProfile(); ref != "" {
		item.QualityProfileRef = ref
	}
	if ref := b.GetRootFolder(); ref != "" {
		item.RootFolder = ref
	}
	// The page reads the live Book, not a card read earlier.
	item.Monitored, item.Phase, item.HasFile = row.Monitored, row.Phase, row.HasFile
	return item
}

// bookXLinks are the book's provider pages with a logo: its Open Library
// work (spec.workID), then the Hardcover, Goodreads and Wikipedia pages the
// metadata's links name, and a Goodreads page built from the goodreads
// external id when the links name none. A Hardcover page is the metadata's
// links entry of type hardcover, which the Hardcover client records from
// the row's slug (or the gateway's PageProvider ask, for a work Open
// Library answered, by its Hardcover id or its first edition's ISBN-13);
// the numeric Hardcover id alone makes no link, since Hardcover's site
// addresses a book by slug.
func bookXLinks(b *pb.Book) []views.Link {
	var links []views.Link
	if id := b.GetWorkId(); id != "" {
		links = append(links, views.Link{Label: "Open Library", Href: "https://openlibrary.org/works/" + id, Provider: views.ProviderOpenLibrary})
	}
	md := b.GetMetadata()
	links = append(links, providerLinksOf(md.GetLinks())...)
	if id := md.GetExternalIds()["goodreads"]; id != "" && !hasProvider(links, views.ProviderGoodreads) {
		links = append(links, views.Link{Label: "Goodreads", Href: "https://www.goodreads.com/book/show/" + id, Provider: views.ProviderGoodreads})
	}
	return links
}

// hasProvider reports whether links already carry provider's page.
func hasProvider(links []views.Link, provider string) bool {
	for _, l := range links {
		if l.Provider == provider {
			return true
		}
	}
	return false
}

// bookXISBN is the ISBN the page shows: the work's isbn13 external id, else
// the pinned edition's, else the first edition's that has one.
func bookXISBN(b *pb.Book) string {
	md := b.GetMetadata()
	if id := md.GetExternalIds()["isbn13"]; id != "" {
		return id
	}
	if pinned := b.GetEditionId(); pinned != "" {
		for _, e := range md.GetEditions() {
			if e.GetId() == pinned && e.GetIsbn13() != "" {
				return e.GetIsbn13()
			}
		}
	}
	for _, e := range md.GetEditions() {
		if e.GetIsbn13() != "" {
			return e.GetIsbn13()
		}
	}
	return ""
}

// bookOwnsFolder is whether the book has a folder of its own under a root
// folder: a standalone book stored under one. An author's book is in its
// author's folder.
func bookOwnsFolder(b *pb.Book) bool {
	return b.GetAuthor() == "" && b.GetRootFolder() != ""
}

// bookXEditions are the work's editions as the Editions table lists them:
// the pinned one first and marked, then the rest in the metadata's order;
// each with its monitoring override from spec.editions (true without one).
func bookXEditions(b *pb.Book) []views.BookXEdition {
	editions := b.GetMetadata().GetEditions()
	if len(editions) == 0 {
		return nil
	}
	pinned := b.GetEditionId()
	monitored := map[string]bool{}
	for _, e := range b.GetEditions() {
		monitored[e.GetId()] = monitoredOrDefault(e.Monitored)
	}
	rows := make([]views.BookXEdition, 0, len(editions))
	for _, e := range editions {
		row := views.BookXEdition{
			ID: e.GetId(), Title: e.GetTitle(), Format: e.GetFormat(), Language: languageName(e.GetLanguage()), Publisher: e.GetPublisher(),
			ISBN13: e.GetIsbn13(), Pages: e.GetPageCount(), Ebook: e.GetIsEbook(), Pinned: pinned != "" && e.GetId() == pinned, Monitored: true,
		}
		if m, ok := monitored[e.GetId()]; ok {
			row.Monitored = m
		}
		if released, ok := at(e.GetReleaseDate()); ok {
			row.Release = released.Format(time.DateOnly)
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Pinned && !rows[j].Pinned })
	return rows
}

// bookXNeighbours are the pages of the books either side of b among its
// author's, in series order when b is in a reading order two or more of
// the author's books share (its primary series, by position), else by
// release date as the books table lists them. order says which ("series"
// or "release"), for the tests.
func (s *Server) bookXNeighbours(ctx context.Context, ns string, b *pb.Book) (prev, next, order string) {
	if b.Author == nil {
		return "", "", ""
	}
	books, err := s.bookXList(ctx, b.GetAuthor())
	if err != nil {
		logging.FromContext(ctx).Error("list books for a book's neighbours", "err", err)
		return "", "", ""
	}
	now := time.Now()
	series, _ := bookXPrimary(b)
	var ordered []bookXOrdered
	if series != "" {
		for _, other := range books {
			if s, pos := bookXPrimary(other); s == series {
				ordered = append(ordered, bookXOrdered{bookRow(ns, other, now), pos})
			}
		}
	}
	if len(ordered) >= 2 {
		order = "series"
		sort.SliceStable(ordered, func(i, j int) bool { return bookXBefore(ordered[i], ordered[j]) })
	} else {
		order = "release"
		ordered = ordered[:0]
		for _, other := range books {
			ordered = append(ordered, bookXOrdered{row: bookRow(ns, other, now)})
		}
		sort.SliceStable(ordered, func(i, j int) bool { return bookXReleasedBefore(ordered[i].row, ordered[j].row) })
	}
	for i := range ordered {
		if ordered[i].row.Name != b.GetId() {
			continue
		}
		if i > 0 {
			prev = ordered[i-1].row.URL()
		}
		if i+1 < len(ordered) {
			next = ordered[i+1].row.URL()
		}
		break
	}
	return prev, next, order
}

// bookXOrdered is a book's row with its position in the reading order the
// neighbours are taken from.
type bookXOrdered struct {
	row      views.BookRow
	position string
}

// bookXReleasedBefore is the books table's order: an undated book first,
// then oldest first, then by title.
func bookXReleasedBefore(a, b views.BookRow) bool {
	if a.ReleaseDate != b.ReleaseDate {
		return a.ReleaseDate < b.ReleaseDate
	}
	return a.DisplayTitle() < b.DisplayTitle()
}

// bookXPrimary is the reading order a book is chiefly part of and its
// position in it: the primary series link, else the first; "" for none.
func bookXPrimary(b *pb.Book) (series, position string) {
	return primarySeries(b.GetMetadata().GetSeriesLinks())
}

// bookXBefore orders two books of one reading order: by position (as
// numbers when both read as one -- "1", "2.5", "10" -- else as text), then
// by release date, then by title.
func bookXBefore(a, b bookXOrdered) bool {
	na, oka := bookXNumber(a.position)
	nb, okb := bookXNumber(b.position)
	switch {
	case oka && okb && na != nb:
		return na < nb
	case (!oka || !okb) && a.position != b.position:
		return a.position < b.position
	default:
		return bookXReleasedBefore(a.row, b.row)
	}
}

// bookXNumberRE is the leading number of a position, "2.5" in "2.5" and
// "1" in "1-3".
var bookXNumberRE = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?`)

// bookXNumber reads a position as a number, false when it starts with
// none.
func bookXNumber(pos string) (float64, bool) {
	m := bookXNumberRE.FindString(pos)
	if m == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(m, 64)
	return n, err == nil
}
