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

package cards_test

import (
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/mapping"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(s))
	return s
}

// itemsOf is the cards of objs as the data service makes them: each object
// mapped to its message by pkg/data/mapping, then built; sorted by title,
// then name. A Series under one of animeRoots is carded on Anime.
func itemsOf(t *testing.T, animeRoots map[string]bool, objs ...client.Object) []cards.LibraryItem {
	t.Helper()
	var out []cards.LibraryItem
	for _, o := range objs {
		ns := o.GetNamespace()
		switch v := o.(type) {
		case *catalogv1.Movie:
			out = append(out, cards.Movie(ns, mapping.Movies.Message(v)))
		case *catalogv1.Series:
			out = append(out, cards.Series(ns, mapping.Shows.Message(v), animeRoots))
		case *catalogv1.Artist:
			out = append(out, cards.Artist(ns, mapping.Artists.Message(v)))
		case *catalogv1.Author:
			out = append(out, cards.Author(ns, mapping.Authors.Message(v)))
		case *catalogv1.Book:
			if li, ok := cards.Book(ns, mapping.Books.Message(v)); ok {
				out = append(out, li)
			}
		case *catalogv1.Audiobook:
			out = append(out, cards.Audiobook(ns, mapping.Audiobooks.Message(v)))
		case *catalogv1.Comic:
			out = append(out, cards.Comic(ns, mapping.Comics.Message(v)))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].Ref.Name < out[j].Ref.Name
	})
	return out
}

func titles(items []cards.LibraryItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Title
	}
	return out
}
