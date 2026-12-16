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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// The books on disk are browsed as calibre's catalog browses them: a
// field's values with their counts, and one value's books, a series' in
// its order.
func TestBooksOnDiskAreBrowsedByField(t *testing.T) {
	r := newRig(t, true, "", "")
	ctx := t.Context()

	type book struct {
		id, work, title, publisher, lang string
		series                           []catalogv1.SeriesLink
		subjects, genres                 []string
		onDisk                           bool
	}
	for _, bk := range []book{
		{
			id: "hobbit", work: "OL100W", title: "The Hobbit", publisher: "Allen & Unwin", lang: "en", onDisk: true,
			series: []catalogv1.SeriesLink{{Series: "Middle-earth", Position: "1"}}, subjects: []string{"Fantasy", "nyt:hardcover-fiction=1937-09-21"},
		},
		{
			id: "silmarillion", work: "OL101W", title: "The Silmarillion", publisher: "Allen & Unwin", lang: "en", onDisk: true,
			series: []catalogv1.SeriesLink{{Series: "Middle-earth", Position: "0.5"}}, genres: []string{"Fantasy"}, subjects: []string{"Mythology"},
		},
		{
			id: "unfinished", work: "OL102W", title: "Unfinished Tales", publisher: "HarperCollins", lang: "en", onDisk: true,
			series: []catalogv1.SeriesLink{{Series: "Middle-earth"}},
		},
		{id: "stranger", work: "OL103W", title: "L'Étranger", publisher: "Gallimard", lang: "fr", onDisk: true},
		{
			id: "wanted", work: "OL104W", title: "The Fall of Arthur", publisher: "HarperCollins", lang: "en",
			series: []catalogv1.SeriesLink{{Series: "Middle-earth", Position: "2"}},
		},
	} {
		_, err := r.c.Books.CreateBook(ctx, &pb.CreateBookRequest{Book: &pb.Book{
			Id: bk.id, WorkId: bk.work, QualityProfile: ptr.To("ebook"), RootFolder: ptr.To("books"),
		}})
		require.NoError(t, err)
		var b catalogv1.Book
		b.Name = bk.id
		r.status(&b, func() {
			b.Status.Metadata = &catalogv1.BookMetadata{
				Title: bk.title, Publisher: bk.publisher, Language: bk.lang, SeriesLinks: bk.series, Subjects: bk.subjects, Genres: bk.genres,
			}
			if bk.onDisk {
				b.Status.Phase, b.Status.HasFile, b.Status.FileRef = commonv1.LeafPhaseImported, true, ptr.To(bk.id+"-file")
			}
		})
		if bk.onDisk {
			r.fileOf(bk.id+"-file", commonv1.MediaRef{Kind: commonv1.MediaKindBook, Name: bk.id}, "/data/media/books/"+bk.title+".epub")
		}
	}
	groups := func(field pb.BookField) map[string]int32 {
		t.Helper()
		resp, err := r.c.Books.BrowseBooks(ctx, &pb.BrowseBooksRequest{Field: field})
		require.NoError(t, err)
		out := map[string]int32{}
		for _, g := range resp.GetGroups() {
			out[g.GetValue()] = g.GetCount()
			assert.NotEmpty(t, g.GetFirst().GetId(), "a group carries the book its cover is")
		}
		assert.Empty(t, resp.GetBooks())
		return out
	}
	ids := func(req *pb.BrowseBooksRequest) []string {
		t.Helper()
		resp, err := r.c.Books.BrowseBooks(ctx, req)
		require.NoError(t, err)
		var out []string
		for _, b := range resp.GetBooks() {
			out = append(out, b.GetId())
		}
		return out
	}

	assert.Equal(t, map[string]int32{"Middle-earth": 3}, groups(pb.BookField_BOOK_FIELD_SERIES), "only books on disk are counted")
	assert.Equal(t, map[string]int32{"Allen & Unwin": 2, "HarperCollins": 1, "Gallimard": 1}, groups(pb.BookField_BOOK_FIELD_PUBLISHER))
	assert.Equal(t, map[string]int32{"en": 3, "fr": 1}, groups(pb.BookField_BOOK_FIELD_LANGUAGE))
	assert.Equal(t, map[string]int32{"Fantasy": 2, "Mythology": 1}, groups(pb.BookField_BOOK_FIELD_SUBJECT),
		"genres and subjects, but a provider's key=value")

	assert.Equal(t, []string{"silmarillion", "hobbit", "unfinished"},
		ids(&pb.BrowseBooksRequest{Field: pb.BookField_BOOK_FIELD_SERIES, Value: "Middle-earth"}),
		"a series' books by position, the unnumbered last")
	assert.Equal(t, []string{"hobbit", "silmarillion"},
		ids(&pb.BrowseBooksRequest{Field: pb.BookField_BOOK_FIELD_PUBLISHER, Value: "Allen & Unwin"}))
	assert.Equal(t, []string{"stranger", "hobbit", "silmarillion", "unfinished"},
		ids(&pb.BrowseBooksRequest{}), "every book on disk by title, whatever its case")

	page, err := r.c.Books.BrowseBooks(ctx, &pb.BrowseBooksRequest{PageSize: 3, IncludeFiles: true})
	require.NoError(t, err)
	assert.Equal(t, int32(4), page.GetTotal())
	require.Len(t, page.GetBooks(), 3)
	assert.Len(t, page.GetBooks()[0].GetFiles(), 1, "include_files carries the file")
	rest, err := r.c.Books.BrowseBooks(ctx, &pb.BrowseBooksRequest{PageSize: 3, PageToken: page.GetNextPageToken()})
	require.NoError(t, err)
	require.Len(t, rest.GetBooks(), 1)
	assert.Equal(t, "unfinished", rest.GetBooks()[0].GetId())
	assert.Empty(t, rest.GetNextPageToken())

	_, err = r.c.Books.BrowseBooks(ctx, &pb.BrowseBooksRequest{Value: "Middle-earth"})
	require.Error(t, err, "a value picks books only of a field")
}
