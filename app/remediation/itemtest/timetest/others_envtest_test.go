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

package timetest_test

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/childsync"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/metadata"
)

// otherWindows are the windows the other kinds' rules read the clock
// against.
var otherWindows = []time.Duration{
	searchplan.PostReleaseDelay, searchplan.PostReleaseWindow, searchplan.Timeout, searchplan.RepublishEvery,
	wantedcron.MinimumGap, wantedcron.MaximumGap, metadata.RefreshRetry,
	24 * time.Hour, 7 * 24 * time.Hour, 30 * 24 * time.Hour,
	childsync.StoreValidity, // a container's fan-out stands a day (childsync.In)
}

// TestTheOtherKindsPlanTheSameUntilTheirDueTime is the time test of the
// kinds that ask for a document of their own beside Movie and Series:
// each with no document yet, and with one just refreshed.
func TestTheOtherKindsPlanTheSameUntilTheirDueTime(t *testing.T) {
	const ns = "time-others"
	l := start(t, ns)
	g := &gateway{episodes: map[string][]metadata.Episode{}}
	l.Bus.Answer = g.answer
	kinds := []struct {
		kind remediation.KeyKind
		make func(name string) client.Object
		doc  map[string]any
	}{
		{remediation.KindBook, func(name string) client.Object {
			return &catalogv1alpha1.Book{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec:       catalogv1alpha1.BookSpec{WorkID: "OL1W", QualityProfileRef: new(profile), RootFolderRef: new("books")},
			}
		}, map[string]any{"title": "The Hobbit", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindBook)}},
		{remediation.KindAudiobook, func(name string) client.Object {
			return &catalogv1alpha1.Audiobook{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec:       catalogv1alpha1.AudiobookSpec{ASIN: "B000000001", QualityProfileRef: profile, RootFolderRef: "audiobooks"},
			}
		}, map[string]any{"title": "Guards! Guards!", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindAudiobook)}},
		{remediation.KindComic, func(name string) client.Object {
			return &catalogv1alpha1.Comic{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec:       catalogv1alpha1.ComicSpec{Source: catalogv1alpha1.ComicSourceComicVine, SourceID: "4050-1", QualityProfileRef: profile, RootFolderRef: "comics"},
			}
		}, map[string]any{"title": "Saga", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindComic)}},
		{remediation.KindArtist, func(name string) client.Object {
			return &catalogv1alpha1.Artist{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec:       catalogv1alpha1.ArtistSpec{MusicBrainzID: "a74b1b7f-71a5-4011-9441-d0b5e4122711", QualityProfileRef: profile, RootFolderRef: "music"},
			}
		}, map[string]any{"name": "Radiohead", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindArtist)}},
		{remediation.KindAuthor, func(name string) client.Object {
			return &catalogv1alpha1.Author{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
				Spec:       catalogv1alpha1.AuthorSpec{OpenLibraryID: "OL26320A", QualityProfileRef: profile, RootFolderRef: "books"},
			}
		}, map[string]any{"name": "J. R. R. Tolkien", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindAuthor)}},
	}
	for _, k := range kinds {
		for _, withDoc := range []bool{false, true} {
			name := string(k.kind)
			if withDoc {
				name += " with its document"
			} else {
				name += " with no document yet"
			}
			t.Run(name, func(t *testing.T) {
				obj := k.make(fmtName(k.kind, withDoc))
				require.NoError(t, l.API.Create(l.Ctx, obj))
				l.Synced(t, obj)
				if withDoc {
					doc := map[string]any{"refreshedAt": stamp(l.Clock.Now())}
					for key, v := range k.doc {
						doc[key] = v
					}
					seed(t, l, obj, k8s.ManagerCatalogMetadata, map[string]any{"metadata": doc})
				}
				holds(t, l, k.kind, obj, otherWindows)
			})
		}
	}

	// A Book, Album or Audiobook not yet released reads Unavailable until
	// its date and Wanted from it, and names the date as its due time, as
	// an Episode names its air date: no pass before it writes, and the one
	// at it turns the item Wanted (the stranded-due audit's I2, 2026-12-01:
	// the date was named by nothing, so a new release went unsearched until
	// something else woke the item).
	t.Run("Book released in three days", func(t *testing.T) {
		b := &catalogv1alpha1.Book{
			ObjectMeta: metav1.ObjectMeta{Name: "book-unreleased", Namespace: ns},
			Spec:       catalogv1alpha1.BookSpec{WorkID: "OL2W", QualityProfileRef: new(profile), RootFolderRef: new("books")},
		}
		require.NoError(t, l.API.Create(l.Ctx, b))
		l.Synced(t, b)
		release := l.Clock.Now().Add(3 * 24 * time.Hour)
		seed(t, l, b, k8s.ManagerCatalogMetadata, map[string]any{"metadata": map[string]any{
			"title": "The Silmarillion", "schemaVersion": metadata.SchemaVersion(commonv1.MediaKindBook),
			"refreshedAt": stamp(l.Clock.Now()), "releaseDate": stamp(release),
		}})
		holds(t, l, remediation.KindBook, b, append(slices.Clone(otherWindows), 3*24*time.Hour))
		var got catalogv1alpha1.Book
		require.NoError(t, l.API.Get(l.Ctx, client.ObjectKeyFromObject(b), &got))
		assert.Equal(t, catalogv1alpha1.BookPhaseWanted, got.Status.Phase, "released: wanted")
	})
}

func fmtName(kind remediation.KeyKind, withDoc bool) string {
	n := "no-doc"
	if withDoc {
		n = "doc"
	}
	return lower(string(kind)) + "-" + n
}

func lower(s string) string {
	out := []rune(s)
	for i, r := range out {
		if r >= 'A' && r <= 'Z' {
			out[i] = r + 'a' - 'A'
		}
	}
	return string(out)
}
