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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

// Newest first is by when a book was added; title breaks a tie.
func TestBooksNewestFirst(t *testing.T) {
	at := func(name, title string, day int) *catalogv1.Book {
		b := &catalogv1.Book{Status: catalogv1.BookStatus{Metadata: &catalogv1.BookMetadata{Title: title}}}
		b.Name, b.CreationTimestamp = name, metav1.NewTime(time.Date(2026, 12, day, 0, 0, 0, 0, time.UTC))
		return b
	}
	in := []*catalogv1.Book{at("a", "Alpha", 1), at("c", "Charlie", 3), at("b", "Bravo", 3), at("d", "Delta", 2)}
	sortBooks(in, pb.BookOrder_BOOK_ORDER_ADDED)
	var got []string
	for _, b := range in {
		got = append(got, b.Name)
	}
	assert.Equal(t, []string{"b", "c", "d", "a"}, got)
}
