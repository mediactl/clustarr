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

package dataserver

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// BrowseBooks implements clustarr.v1.BookService: the books with a file,
// read whole and grouped here, as a catalog browses them (the OPDS feeds,
// laid out as calibre's content server lays its out).
func (s bookService) BrowseBooks(ctx context.Context, req *pb.BrowseBooksRequest) (*pb.BrowseBooksResponse, error) {
	if _, ok := pb.BookField_name[int32(req.GetField())]; !ok {
		return nil, status.Errorf(codes.InvalidArgument, "%d is no book field", req.GetField())
	}
	if req.GetField() == pb.BookField_BOOK_FIELD_UNSPECIFIED && req.GetValue() != "" {
		return nil, status.Error(codes.InvalidArgument, "a value picks books only of a field")
	}
	from, err := libraryOffset(req.GetPageToken())
	if err != nil {
		return nil, err
	}
	size := int(pageSize(req.GetPageSize()))
	all, err := s.booksOnDisk(ctx)
	if err != nil {
		return nil, err
	}
	resp := &pb.BrowseBooksResponse{}
	if req.GetField() != pb.BookField_BOOK_FIELD_UNSPECIFIED && req.GetValue() == "" {
		groups := groupBooks(all, req.GetField())
		resp.Total = int32(len(groups)) //nolint:gosec // a count of books' values
		page, next := browsePage(groups, from, size)
		resp.NextPageToken = next
		for _, g := range page {
			first, err := books.message(ctx, s.Server, g.books[0], false)
			if err != nil {
				return nil, refusal(err)
			}
			resp.Groups = append(resp.Groups, &pb.BookGroup{Value: g.value, Count: int32(len(g.books)), First: first}) //nolint:gosec // a count of books
		}
		return resp, nil
	}
	picked := all
	if req.GetField() != pb.BookField_BOOK_FIELD_UNSPECIFIED {
		picked = slices.DeleteFunc(slices.Clone(all), func(b *catalogv1.Book) bool {
			return !slices.Contains(bookValues(b, req.GetField()), req.GetValue())
		})
	}
	sortBooks(picked, req.GetOrder())
	if req.GetField() == pb.BookField_BOOK_FIELD_SERIES {
		inSeriesOrder(picked, req.GetValue())
	}
	resp.Total = int32(len(picked)) //nolint:gosec // a count of books
	page, next := browsePage(picked, from, size)
	resp.NextPageToken = next
	for _, b := range page {
		msg, err := books.message(ctx, s.Server, b, req.GetIncludeFiles())
		if err != nil {
			return nil, refusal(err)
		}
		resp.Books = append(resp.Books, msg)
	}
	return resp, nil
}

// booksOnDisk are every book with a file.
func (s bookService) booksOnDisk(ctx context.Context) ([]*catalogv1.Book, error) {
	var out []*catalogv1.Book
	q := data.Query{Namespace: s.namespace, Where: hasFile(new(true))}
	if _, err := s.layer.List(ctx, books.GVK, q, func(o data.Object) error {
		b := new(catalogv1.Book)
		if err := decodeObject(o, b); err != nil {
			return err
		}
		out = append(out, b)
		return nil
	}); err != nil {
		return nil, refusal(err)
	}
	return out, nil
}

// browsePage is the page of in from offset from, and the token of the next.
func browsePage[T any](in []T, from, size int) ([]T, string) {
	from = min(from, len(in))
	to := min(from+size, len(in))
	if to < len(in) {
		return in[from:to], "o" + strconv.Itoa(to)
	}
	return in[from:to], ""
}

// bookValues are the values a book holds at field, each once.
func bookValues(b *catalogv1.Book, field pb.BookField) []string {
	md := b.Status.Metadata
	if md == nil {
		return nil
	}
	var out []string
	add := func(v string) {
		if v = strings.TrimSpace(v); v != "" && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	switch field {
	case pb.BookField_BOOK_FIELD_SERIES:
		for _, l := range md.SeriesLinks {
			add(l.Series)
		}
	case pb.BookField_BOOK_FIELD_PUBLISHER:
		add(md.Publisher)
	case pb.BookField_BOOK_FIELD_LANGUAGE:
		add(md.Language)
	case pb.BookField_BOOK_FIELD_SUBJECT:
		for _, v := range md.Genres {
			add(v)
		}
		for _, v := range md.Subjects {
			// A provider's own key=value ("nyt:hardcover-fiction=2013-06-09")
			// is a record of a list, not a subject a reader browses by.
			if !strings.Contains(v, "=") {
				add(v)
			}
		}
	}
	return out
}

type bookGroup struct {
	value string
	books []*catalogv1.Book
}

// groupBooks are the values all hold at field, by their text in any case,
// each with its books in title order (series order for a series).
func groupBooks(all []*catalogv1.Book, field pb.BookField) []bookGroup {
	byValue := map[string]*bookGroup{}
	for _, b := range all {
		for _, v := range bookValues(b, field) {
			g, ok := byValue[v]
			if !ok {
				g = &bookGroup{value: v}
				byValue[v] = g
			}
			g.books = append(g.books, b)
		}
	}
	out := make([]bookGroup, 0, len(byValue))
	for _, g := range byValue {
		sortBooks(g.books, pb.BookOrder_BOOK_ORDER_UNSPECIFIED)
		if field == pb.BookField_BOOK_FIELD_SERIES {
			inSeriesOrder(g.books, g.value)
		}
		out = append(out, *g)
	}
	slices.SortFunc(out, func(a, b bookGroup) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.value), strings.ToLower(b.value)), cmp.Compare(a.value, b.value))
	})
	return out
}

// sortBooks orders books by title, or newest added first; their names
// break ties.
func sortBooks(in []*catalogv1.Book, order pb.BookOrder) {
	slices.SortStableFunc(in, func(a, b *catalogv1.Book) int {
		if order == pb.BookOrder_BOOK_ORDER_ADDED {
			if c := b.CreationTimestamp.Compare(a.CreationTimestamp.Time); c != 0 {
				return c
			}
		}
		return cmp.Or(cmp.Compare(strings.ToLower(bookTitle(a)), strings.ToLower(bookTitle(b))), cmp.Compare(a.Name, b.Name))
	})
}

// inSeriesOrder orders a series' books by their position in it, a book
// with no number after the numbered ones, keeping the order they had
// otherwise.
func inSeriesOrder(in []*catalogv1.Book, series string) {
	slices.SortStableFunc(in, func(a, b *catalogv1.Book) int {
		return cmp.Compare(seriesPosition(a, series), seriesPosition(b, series))
	})
}

// seriesPosition is a book's number in series, +Inf when it has none.
func seriesPosition(b *catalogv1.Book, series string) float64 {
	if b.Status.Metadata != nil {
		for _, l := range b.Status.Metadata.SeriesLinks {
			if strings.TrimSpace(l.Series) == series {
				if f, err := strconv.ParseFloat(strings.TrimSpace(l.Position), 64); err == nil {
					return f
				}
			}
		}
	}
	return math.Inf(1)
}

func bookTitle(b *catalogv1.Book) string {
	if b.Status.Metadata != nil && b.Status.Metadata.Title != "" {
		return b.Status.Metadata.Title
	}
	return b.Name
}
