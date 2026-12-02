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

package rssmatcher

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/indexer/worker/rss"
	"github.com/mediactl/clustarr/pkg/newznab"
	"github.com/mediactl/clustarr/pkg/torznab"
)

// TestEveryWayAnIndexerNamesABookFindsIt: the titles nzb-life and nzbgeek
// answered a search for Camus's The Stranger and The Fall with (talos,
// 2026-12-01), each built by the index's own projection and matched against
// the indexes the agent registers. Every one was refused as unparsable; the
// one naming the book first ("The stranger - Albert Camus") is found by its
// names the other way round, as the identity check reads it.
func TestEveryWayAnIndexerNamesABookFindsIt(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	b := fake.NewClientBuilder().WithScheme(scheme)
	for _, ix := range FieldIndexes() {
		b = b.WithIndex(ix.Object, ix.Name, ix.Extract)
	}
	author := &catalogv1alpha1.Author{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "albert-camus"},
		Status: catalogv1alpha1.AuthorStatus{Metadata: &catalogv1alpha1.AuthorMetadata{
			Name: "Albert Camus", SortName: "Camus, Albert",
		}},
	}
	book := func(name, title string, editions ...string) *catalogv1alpha1.Book {
		md := &catalogv1alpha1.BookMetadata{Title: title}
		for i, e := range editions {
			md.Editions = append(md.Editions, catalogv1alpha1.Edition{ID: name + string(rune('a'+i)), Title: e})
		}
		return &catalogv1alpha1.Book{
			ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: name},
			Spec:       catalogv1alpha1.BookSpec{AuthorRef: new("albert-camus")},
			Status:     catalogv1alpha1.BookStatus{Metadata: md},
		}
	}
	c := b.WithObjects(author,
		book("stranger", "Stranger", "The Stranger", "The Outsider"),
		book("fall", "The Fall", "The fall, & Exile and the kingdom."),
	).Build()

	for title, want := range map[string]string{
		"Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook":       "stranger",
		"Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook-xpost": "stranger",
		"Camus, Albert - The Stranger":                                     "stranger",
		"The stranger - Albert Camus":                                      "stranger",
		"Albert Camus - The Stranger (The Outsider) (retail) (epub)":       "stranger",
		"Albert.Camus.-.The.Fall.2012.RETAIL.EPUB.eBook-CTO-xpost":         "fall",
		"Albert Camus - The Fall (retail) (epub)":                          "fall",
		"Albert Camus - The Plague (retail) (epub)":                        "",
		"The Plague - Albert Camus":                                        "",
	} {
		t.Run(title, func(t *testing.T) {
			rel := rss.ProjectRelease(torznab.Release{
				Title: title, GUID: title, Categories: []newznab.CategoryID{newznab.CatBooks, newznab.CatBooksEBook},
			}, "nzb-life", "usenet")
			require.Equal(t, commonv1.MediaKindBook, rel.Kind)
			refs, err := matchWith(t.Context(), c, "ns", rel, nil)
			require.NoError(t, err)
			if want == "" {
				assert.Empty(t, refs)
				return
			}
			assert.Equal(t, []commonv1.MediaRef{{Kind: commonv1.MediaKindBook, Name: want}}, refs)
		})
	}
}
