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
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
	libstore "github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
)

// countingRows is the manager's client of the store, counting each kind's
// lists: every List of a library kind is one ListBytes.
type countingRows struct {
	*readwrite.Client
	mu    sync.Mutex
	lists map[string]int
}

func (c *countingRows) ListBytes(ctx context.Context, sch *libstore.Schema, q libstore.RowQuery, visit func(libstore.Raw) error) (libstore.RowsMeta, error) {
	c.mu.Lock()
	c.lists[sch.GVK.Kind]++
	c.mu.Unlock()
	return c.Client.ListBytes(ctx, sch, q, visit)
}

func (c *countingRows) listed(kind string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lists[kind]
}

// A library kind's cards are kept by its change feed (owner, 2026-12-03):
// the kind is read whole at the first read of a tab, and after that each
// change is carded as it arrives -- a read shows every write made before it
// and reads none of the kind's rows. A change that takes an object out of
// what the kind's read picks (a book that gains an author) takes its card
// with it. Movie, Series, Artist, Author and Comic are rows here as they
// will be (ADR-0030).
func TestTheLibraryCardsFollowTheirKindsFeed(t *testing.T) {
	rows := &countingRows{lists: map[string]int{}}
	r := newRigOf(t, true, schemasWithTheDeclared(t), func(c *readwrite.Client) client.Client {
		rows.Client = c
		return rows
	}, "", "")
	ctx := t.Context()
	movies := func() []string {
		t.Helper()
		return cardNames(r.query(&pb.QueryLibraryRequest{Tab: "movies", PageSize: 10}).GetCards())
	}

	r.film("heat", "Heat", 1995, true, catalogv1.MoviePhaseTranscoded, 1, "hevc")
	r.film("alien", "Alien", 1979, true, catalogv1.MoviePhaseTranscoded, 1, "h264")
	assert.Equal(t, []string{"alien", "heat"}, movies())

	// Each write is shown by the read right after it.
	var alien catalogv1.Movie
	r.get("alien", &alien)
	r.status(&alien, func() { alien.Status.Metadata.Title = "Zodiac" })
	assert.Equal(t, []string{"heat", "alien"}, movies(), "a changed title")
	r.film("ronin", "Ronin", 1998, true, catalogv1.MoviePhaseWanted, 0, "")
	assert.Equal(t, []string{"heat", "ronin", "alien"}, movies(), "a new movie")
	var heat catalogv1.Movie
	r.get("heat", &heat)
	require.NoError(t, r.api.Delete(ctx, &heat))
	assert.Equal(t, []string{"ronin", "alien"}, movies(), "a deleted movie")
	assert.Equal(t, 1, rows.listed("Movie"), "the movies were read whole once, at the first read")

	// A book that gains an author leaves the Books tab, where its author is.
	author := &catalogv1.Author{
		Name: "le-guin", Namespace: ns,
		Spec: catalogv1.AuthorSpec{OpenLibraryID: "OL1A", QualityProfileRef: "ebook", RootFolderRef: "books"},
	}
	require.NoError(t, r.api.Create(ctx, author))
	r.status(author, func() { author.Status.Metadata = &catalogv1.AuthorMetadata{Name: "Ursula K. Le Guin"} })
	book := &catalogv1.Book{
		Name: "ol1w", Namespace: ns,
		Spec: catalogv1.BookSpec{WorkID: "OL1W", QualityProfileRef: new("ebook"), RootFolderRef: new("books")},
	}
	require.NoError(t, r.api.Create(ctx, book))
	r.status(book, func() { book.Status.Metadata = &catalogv1.BookMetadata{Title: "The Dispossessed"} })
	books := func() []string {
		t.Helper()
		return cardNames(r.query(&pb.QueryLibraryRequest{Tab: "books", PageSize: 10}).GetCards())
	}
	assert.Equal(t, []string{"ol1w", "le-guin"}, books(), "a standalone book, and its author-to-be")
	r.get("ol1w", book)
	book.Spec.AuthorRef = new("le-guin")
	require.NoError(t, r.api.Update(ctx, book))
	assert.Equal(t, []string{"le-guin"}, books(), "the book is its author's now")
	assert.Equal(t, 1, rows.listed("Book"), "the books were read whole once")
	assert.Equal(t, 1, rows.listed("Author"), "the authors were read whole once")
}
