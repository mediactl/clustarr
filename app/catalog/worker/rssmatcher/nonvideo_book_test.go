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
		// Names no shape reads (2026-12-14): found by the title they hold.
		"Albert.Camus.The.Stranger.2012.Retail.EPUB": "stranger",
		"The.Stranger.Albert.Camus.epub":             "stranger",
		"Albert.Camus.The.Fall.RETAIL.EPUB-CTO":      "fall",
		"Albert.Camus.The.Plague.2012.Retail.EPUB":   "",
		"Albert.Camus.The.Stranger.Beside.Me.EPUB":   "", // the title goes on
		"Stranger.2012.Retail.EPUB":                  "", // a short title and no author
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

// TestAnAudiobookNoShapeReadsIsFoundByItsTitle: the names nzbgeek and
// nzb-life held on 2026-12-14 for the audiobooks wanted on talos, each
// built by the index's own projection (owner: "The name parser for
// audiobooks/books should be as robust as movies/tv"). None has the
// " - " or " by " a shape needs, so the release carries no author and title
// and matched nothing from the feed; it now keeps its kind and is found
// by the title its name holds, judged as a search's decision reads it.
func TestAnAudiobookNoShapeReadsIsFoundByItsTitle(t *testing.T) {
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1alpha1.AddToScheme(scheme))
	b := fake.NewClientBuilder().WithScheme(scheme)
	for _, ix := range FieldIndexes() {
		b = b.WithIndex(ix.Object, ix.Name, ix.Extract)
	}
	audiobook := func(name, title, author string, narrators ...string) *catalogv1alpha1.Audiobook {
		return &catalogv1alpha1.Audiobook{
			Namespace: "ns", Name: name,
			Status: catalogv1alpha1.AudiobookStatus{Metadata: &catalogv1alpha1.AudiobookMetadata{
				Title: title, Authors: []catalogv1alpha1.NamedRef{{Name: author}}, Narrators: narrators,
			}},
		}
	}
	unmonitored := audiobook("hallows", "Harry Potter and the Deathly Hallows (Full-Cast Edition)", "J.K. Rowling")
	unmonitored.Spec.Monitored = new(false)
	c := b.WithObjects(
		audiobook("goblet", "Harry Potter and the Goblet of Fire", "J.K. Rowling"),
		audiobook("goblet-full-cast", "Harry Potter and the Goblet of Fire (Full-Cast Edition)", "J.K. Rowling"),
		audiobook("phoenix", "Harry Potter and the Order of the Phoenix (Full-Cast Edition)", "J.K. Rowling"),
		audiobook("prince", "Harry Potter and the Half-Blood Prince (Full-Cast Edition)", "J.K. Rowling"),
		audiobook("sorcerers", "Harry Potter and the Sorcerer\u2019s Stone (Full-Cast Edition)", "J.K. Rowling"),
		audiobook("hobbit", "The Hobbit", "J.R.R. Tolkien", "Andy Serkis"),
		unmonitored,
	).Build()

	for title, want := range map[string]string{
		"Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]":                                       "goblet-full-cast", // both are it: the longer title
		"4 HARRY POTTER AND THE GOBLET OF FIRE":                                                                       "goblet",
		"Harry.Potter.and.the.Order.of.the.Phoenix.[Full-Cast.Edition]":                                               "phoenix",
		"J.K. Rowling-05-Harry Potter and the Order of the Phoenix [Full-Cast Edition] [Unabridged Audiobook] [2026]": "phoenix",
		"6 Harry Potter and the Half-Blood Prince [Full-Cast Edition] by J.K":                                         "prince",
		"Harry Potter and the Sorcerers Stone [Full-Cast Edition] EAC3-Atmos 6ch-J.K":                                 "sorcerers",
		"JRRTolkien.The.Hobbit":                                        "hobbit",
		"J.R.R.Tolkien-The.Hobbit.Unabr-FLAC.[2020]":                   "hobbit",
		"J.R.R.Tolkien-Lord.of.the.Rings.01-The.Hobbit.Rob.Inglis-PoF": "", // another reader's
		"J.R.RTolkien.Excerpts.From.The.Hobbit":                        "",
		"Harry.Potter.Audible.Full.Cast.Edition.M4B":                   "", // the series, no book
		"Harry.Potter.and.the.Deathly.Hallows.[Full-Cast.Edition]":     "", // not monitored
		"Harry.Potter.and.the.Chamber.of.Secrets.[Full-Cast.Edition]":  "", // not in the library
	} {
		t.Run(title, func(t *testing.T) {
			rel := rss.ProjectRelease(torznab.Release{
				Title: title, GUID: title, Categories: []newznab.CategoryID{newznab.CatAudio, newznab.CatAudioAudiobook},
			}, "nzbgeek", "usenet")
			require.Equal(t, commonv1.MediaKindAudiobook, rel.Kind)
			refs, err := matchWith(t.Context(), c, "ns", rel, nil)
			require.NoError(t, err)
			if want == "" {
				assert.Empty(t, refs)
				return
			}
			assert.Equal(t, []commonv1.MediaRef{{Kind: commonv1.MediaKindAudiobook, Name: want}}, refs)
		})
	}
}
