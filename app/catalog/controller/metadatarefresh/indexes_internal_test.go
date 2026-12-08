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

package metadatarefresh

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
)

type recordedIndexes map[string][]string

func (r recordedIndexes) IndexField(_ context.Context, obj client.Object, field string, _ client.IndexerFunc) error {
	kind := obj.GetObjectKind().GroupVersionKind().Kind
	if kind == "" {
		kind = typeName(obj)
	}
	r[kind] = append(r[kind], field)
	return nil
}

func typeName(o client.Object) string {
	switch o.(type) {
	case *catalogv1alpha1.Movie:
		return "Movie"
	case *catalogv1alpha1.Series:
		return "Series"
	case *catalogv1alpha1.Artist:
		return "Artist"
	case *catalogv1alpha1.Album:
		return "Album"
	case *catalogv1alpha1.Author:
		return "Author"
	case *catalogv1alpha1.Book:
		return "Book"
	case *catalogv1alpha1.Audiobook:
		return "Audiobook"
	case *catalogv1alpha1.Comic:
		return "Comic"
	}
	return "?"
}

// TestEveryRefreshKindThatIsARowIsIndexedByItsRequests (ADR-0030, plan task
// 10): a refresh request made while no manager ran is read at a start from
// the kind's RefreshIndex, so every refresh kind that is a row of the
// library store -- the five declared kinds with Album, Book and Audiobook --
// registers it. A kind missing from RegisterIndexes loses its requests
// across a restart.
func TestEveryRefreshKindThatIsARowIsIndexedByItsRequests(t *testing.T) {
	got := recordedIndexes{}
	assert.NoError(t, RegisterIndexes(t.Context(), got))
	rows := 0
	for gvk := range refreshKinds {
		if !library.IsKind(gvk.GroupKind()) {
			continue
		}
		rows++
		assert.Contains(t, got[gvk.Kind], RefreshIndex, "%s is a row whose refresh requests a start reads by this index", gvk.Kind)
	}
	assert.Equal(t, 8, rows, "all eight refresh kinds are rows")
}
