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

package ui_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

// An author's page (2026-11-10 design §9.3) is the series page's shape
// with the books inline: a hero with the author's dates, genres, provider
// logos and the Status fact read from the container rollup, the action bar
// without an interactive search, and the books table whose titles open the
// Book page, preloaded.
func TestAuthorPageIsTheSeriesPageWithItsBooksInline(t *testing.T) {
	srv, _ := bookFixture(t)
	rec := getPath(t, srv, "/library/default/author/le-guin", false)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "private, max-age=10", rec.Header().Get("Cache-Control"), "a book row's title preloads its page; the author's card preloads this one")
	page := rec.Body.String()
	require.Contains(t, page, "<html")

	hero := requireTag(t, page, `data-author-page="le-guin"`, `data-hero`, `data-kind="author"`, `data-monitored="true"`, `data-profile="ebook"`)
	require.Contains(t, hero, `data-ref="default/le-guin"`)
	require.Contains(t, page, ">Ursula K. Le Guin</h1>")
	requireTag(t, page, `data-born="1929-10-21"`)
	require.Contains(t, page, ">Born 1929-10-21<")
	requireTag(t, page, `data-died="2018-01-22"`)
	require.Contains(t, page, ">Died 2018-01-22<")
	require.Contains(t, page, "Science fiction, Fantasy")
	require.Contains(t, page, "Ursula Kroeber Le Guin was an American author.")
	require.Contains(t, page, "/data/books/Ursula K. Le Guin<")

	// The logos: Open Library from the spec's id, Goodreads and Wikipedia
	// from the metadata's links; Wikidata has no logo and Hardcover no URL.
	requireTag(t, page, `data-provider-link="openlibrary"`, `href="https://openlibrary.org/authors/OL1A"`)
	requireTag(t, page, `data-provider-link="goodreads"`, `href="https://www.goodreads.com/author/show/874602"`)
	requireTag(t, page, `data-provider-link="wikipedia"`, `href="https://en.wikipedia.org/wiki/Ursula_K._Le_Guin"`)
	require.NotContains(t, page, "wikidata.org")
	require.NotContains(t, page, `data-provider-link="hardcover"`)

	// The facts: the Status from the rollup (nothing missing or in flight
	// on the card, one file: downloaded), the profile, the book counts --
	// of the books it tracks (owner, 2026-11-28: only monitored releases):
	// the one on disk, the rollup wanting none of the other eight.
	requireTag(t, page, `data-fact="status"`)
	require.Contains(t, page, `data-status="downloaded"`)
	requireTag(t, page, `data-book-count="1 / 1"`)
	require.Contains(t, page, ">1 / 1<")

	// The action bar: Refresh & Scan, Search Monitored Books, Rename, Edit
	// and Delete; an author has no interactive search of its own.
	requireAction(t, page, "refresh-metadata", "Refresh &amp; Scan")
	requireAction(t, page, "search-now", "Search Monitored Books")
	require.Contains(t, page, `data-action="rename-dry-run"`)
	require.Contains(t, page, `data-action="rename-apply"`)
	require.Contains(t, page, `data-edit-dialog="le-guin"`)
	require.Contains(t, page, `data-action="delete-confirm"`)
	require.NotContains(t, page, `author-interactive-search`)

	// The books, inline and in the table's order, each title the book's
	// page; the modal region and the action status once.
	require.Equal(t, 1, strings.Count(page, `data-book-table`), "the books are one table, inline")
	requireTag(t, page, `data-author-books="9"`)
	for _, name := range []string{"dispossessed", "wizard-of-earthsea", "tombs-of-atuan", "firelight", "lathe-of-heaven", "left-hand", "lavinia", "forthcoming", "poems"} {
		requireTag(t, page, `data-book="`+name+`"`, `data-slot="table-row"`)
	}
	require.NotContains(t, page, "Neuromancer", "another author's book is never listed")
	require.NotContains(t, page, `data-book="standalone"`, "a standalone book is no author's")
	require.Less(t, indexOf(page, `data-book="poems"`), indexOf(page, `data-book="wizard-of-earthsea"`), "undated first")
	require.Less(t, indexOf(page, `data-book="tombs-of-atuan"`), indexOf(page, `data-book="lathe-of-heaven"`), "then oldest first")
	requireTag(t, page, `data-book-tile="dispossessed"`, `href="/library/default/book/dispossessed"`, `preload="mouseover"`)
	requireTag(t, page[strings.Index(page, `data-book="dispossessed"`):], `href="/library/default/book/dispossessed"`, `preload="mouseover"`, `data-book-title`)
	require.NotContains(t, page, `hx-trigger="collapsible-open-change[detail.open] once"`, "nothing loads lazily")
	require.Equal(t, 1, strings.Count(page, `id="book-modal"`))
	require.Equal(t, 1, strings.Count(page, `id="action-status"`))

	require.Equal(t, http.StatusNotFound, getPath(t, srv, "/library/default/author/nope", false).Code)
}

// An author the service holds with no books or facts yet renders from its
// card alone: no books, no dates, no counts.
func TestAuthorPageRendersFromTheCardWithoutAReader(t *testing.T) {
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default", &catalogv1.Author{
		ObjectMeta: metav1.ObjectMeta{Name: "le-guin", Namespace: "default", UID: "le-guin-uid"},
		Spec:       catalogv1.AuthorSpec{OpenLibraryID: "OL1A", Monitored: new(true)},
		Status:     catalogv1.AuthorStatus{Metadata: &catalogv1.AuthorMetadata{Name: "Ursula K. Le Guin"}},
	}))
	rec := getPath(t, srv, "/library/default/author/le-guin", false)
	require.Equal(t, http.StatusOK, rec.Code)
	page := rec.Body.String()
	requireTag(t, page, `data-author-page="le-guin"`)
	require.NotContains(t, page, `data-born=`)
	require.NotContains(t, page, `data-fact="books"`)
	requireTag(t, page, `data-author-books="0"`)
	require.Contains(t, page, "Nothing here yet.")
}

// An author's biography and a book's description are read, not printed
// (the owner, 2026-12-30: "Dostoyevsky's author page has html and markdown
// - we should use shadcn-templ's typeset to remedy this"): Open Library's
// text, as the library stores it (test/data/prose), is Markdown inside the
// provider's own wrappers, and the page drew "<div lang="en">Russian
// novelist **Fyodor…". The hero's overview is now the typeset's container
// with the text's paragraphs, emphasis and links in it, under the clamp
// and "More" every item page has; none of the provider's marks is left as
// text, and nothing of its markup but what ui/prose writes.
func TestAnAuthorsBiographyIsReadNotPrinted(t *testing.T) {
	stored := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "test", "data", "prose", name))
		require.NoError(t, err)
		return string(b)
	}
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default",
		&catalogv1.Author{
			ObjectMeta: metav1.ObjectMeta{Name: "dostoyevsky", Namespace: "default", UID: "dostoyevsky-uid"},
			Spec:       catalogv1.AuthorSpec{OpenLibraryID: "OL22242A", Monitored: new(true)},
			Status: catalogv1.AuthorStatus{Metadata: &catalogv1.AuthorMetadata{
				Name: "Fyodor Dostoyevsky", Overview: stored("openlibrary-author-bio.md"),
			}},
		},
		&catalogv1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: "poor-folk", Namespace: "default", UID: "poor-folk-uid"},
			Spec:       catalogv1.BookSpec{WorkID: "OL-poor-folk", AuthorRef: new("dostoyevsky"), Monitored: new(true)},
			Status: catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{
				Title: "Poor Folk", Overview: stored("openlibrary-book-html.md"),
			}},
		},
		&catalogv1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: "pictures", Namespace: "default", UID: "pictures-uid"},
			Spec:       catalogv1.BookSpec{WorkID: "OL-pictures", AuthorRef: new("dostoyevsky"), Monitored: new(true)},
			Status: catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{
				Title: "Pictures", Overview: `<img src="https://example.org/cover.png">`,
			}},
		},
	))
	// overview is the hero's clamp: the typeset's container, then "More".
	overview := func(page string) string {
		from := indexOf(page, "data-clamp")
		require.Positive(t, from)
		to := indexOf(page[from:], "data-clamp-more")
		require.Positive(t, to)
		return page[from : from+to]
	}

	rec := getPath(t, srv, "/library/default/author/dostoyevsky", false)
	require.Equal(t, http.StatusOK, rec.Code)
	bio := overview(rec.Body.String())
	requireTag(t, bio, `data-overview`, `data-prose`, `class="typeset typeset-docs line-clamp-3"`)
	require.Contains(t, bio, `<p lang="en">Russian novelist <strong>Fyodor Mikhailovitch Dostoyevsky</strong> was a journalist`)
	require.Contains(t, bio, `<a href="http://en.wikipedia.org/wiki/Fyodor_Dostoyevsky" target="_blank" rel="noreferrer nofollow">Source</a>`)
	require.Contains(t, bio, `<hr><p lang="ru">Фёдор`)
	for _, mark := range []string{"&lt;div", "**", "](http", "<div lang", `\[`} {
		require.NotContains(t, bio, mark, "the provider's mark is read, not printed")
	}

	rec = getPath(t, srv, "/library/default/book/poor-folk", false)
	require.Equal(t, http.StatusOK, rec.Code)
	about := overview(rec.Body.String())
	requireTag(t, about, `data-overview`, `class="typeset typeset-docs line-clamp-3"`)
	require.Contains(t, about, "<p>In 1840s St. Petersburg the ageing copyist")
	require.Contains(t, about, `<em>Poor Folk</em> was <a href="https://standardebooks.org/ebooks/fyodor-dostoevsky"`)
	require.NotContains(t, about, "&lt;p&gt;")
	require.NotContains(t, about, "abbr")

	// A description with nothing to draw draws no overview, and no "More".
	rec = getPath(t, srv, "/library/default/book/pictures", false)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "data-clamp-more")
	require.NotContains(t, rec.Body.String(), "example.org/cover.png")
}

// An author of an audiobook root is the audiobooks' artist (owner,
// 2026-12-13: "Our audio book library should include author images and
// metadata like the music library for artist"): carded on the Audiobooks
// tab and not on Books, its page the author's page with the audiobooks
// that name it -- each cover its audiobook's page, oldest first -- in place
// of a Books section, since an author known by an Audible id lists no
// book, and each of those audiobooks' pages links back to it.
func TestAnAudiobookAuthorsPageListsItsAudiobooks(t *testing.T) {
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(name + "-uid")}
	}
	audiobook := func(name, title, position, author string, released time.Time) *catalogv1.Audiobook {
		ab := &catalogv1.Audiobook{
			ObjectMeta: meta(name),
			Spec:       catalogv1.AudiobookSpec{ASIN: "B0" + strings.ToUpper(name), QualityProfileRef: "audiobook", RootFolderRef: "audio", Monitored: new(true)},
			Status: catalogv1.AudiobookStatus{Metadata: &catalogv1.AudiobookMetadata{
				Title: title, Authors: []catalogv1.NamedRef{{Name: "J.K. Rowling", ASIN: "B000AP9A6K"}}, ReleaseDate: new(metav1.NewTime(released)),
			}},
		}
		if position != "" {
			ab.Status.Metadata.Series = &catalogv1.SeriesLink{Series: "Harry Potter", Position: position}
		}
		if author != "" {
			ab.Spec.AuthorRef = new(author)
		}
		return ab
	}
	srv := ui.NewServer(t.Context(), libraryOpts(t, "default",
		&catalogv1.RootFolder{
			ObjectMeta: meta("audio"),
			Spec:       catalogv1.RootFolderSpec{Path: "/data/audio", Kind: catalogv1.RootFolderKindAudiobook},
		},
		&catalogv1.Author{
			ObjectMeta: meta("rowling"),
			Spec:       catalogv1.AuthorSpec{ASIN: "B000AP9A6K", QualityProfileRef: "audiobook", RootFolderRef: "audio", Monitored: new(true)},
			Status: catalogv1.AuthorStatus{Path: "/data/audio/J.K. Rowling", Metadata: &catalogv1.AuthorMetadata{
				Name: "J.K. Rowling", Overview: "Rowling is the author of the Harry Potter series.",
			}},
		},
		// The first of the series was released after the second: its
		// place in the series orders it, not its date.
		audiobook("chamber", "Harry Potter and the Chamber of Secrets", "2", "rowling", time.Date(2025, time.November, 4, 0, 0, 0, 0, time.UTC)),
		audiobook("stone", "Harry Potter and the Sorcerer's Stone", "1", "rowling", time.Date(2025, time.December, 16, 0, 0, 0, 0, time.UTC)),
		audiobook("ickabog", "The Ickabog", "", "", time.Date(2020, time.November, 10, 0, 0, 0, 0, time.UTC)),
	))

	rec := getPath(t, srv, "/library/default/author/rowling", false)
	require.Equal(t, http.StatusOK, rec.Code)
	page := rec.Body.String()
	requireTag(t, page, `data-author-page="rowling"`, `data-kind="author"`)
	require.Contains(t, page, ">J.K. Rowling</h1>")
	require.Contains(t, page, "Rowling is the author of the Harry Potter series.")
	require.Contains(t, page, `href="/library/audiobooks"`, "its tab is the audiobooks'")
	require.NotContains(t, page, `data-provider-link="openlibrary"`, "no Open Library key, no link to one")
	require.Contains(t, page, `href="https://www.audible.com/author/B000AP9A6K"`, "its provider page is Audible's, by its ASIN")
	require.Contains(t, page, `data-art-slot="audiobook"`, "a tile's cover is an art slot of its kind")

	requireTag(t, page, `data-section="audiobooks"`, `data-author-audiobooks="2"`)
	requireTag(t, page, `data-audiobook-tile="stone"`, `href="/library/default/audiobook/stone"`, `preload="mouseover"`)
	requireTag(t, page, `data-audiobook-tile="chamber"`, `href="/library/default/audiobook/chamber"`)
	require.Less(t, indexOf(page, `data-audiobook-tile="stone"`), indexOf(page, `data-audiobook-tile="chamber"`), "in the series' order")
	require.Contains(t, page, "Harry Potter #1")
	require.NotContains(t, page, `data-audiobook-tile="ickabog"`, "an audiobook naming no author is no author's")
	require.NotContains(t, page, `data-section="books"`, "an author of audiobooks alone has no Books section")

	// The tab's cards are the author, who holds her audiobooks as an
	// artist holds albums, and the audiobook no author holds.
	audiobooks := getPath(t, srv, "/library/audiobooks", false).Body.String()
	require.Contains(t, audiobooks, `data-ref="default/rowling"`, "the author is carded with the audiobooks")
	require.Contains(t, audiobooks, `data-ref="default/ickabog"`, "an audiobook naming no author keeps its card")
	require.NotContains(t, audiobooks, `data-ref="default/stone"`, "an audiobook is under its author's card")
	require.NotContains(t, getPath(t, srv, "/library/books", false).Body.String(), `data-ref="default/rowling"`)

	stone := getPath(t, srv, "/library/default/audiobook/stone", false).Body.String()
	requireTag(t, stone, `data-author-link`, `href="/library/default/author/rowling"`)
}
