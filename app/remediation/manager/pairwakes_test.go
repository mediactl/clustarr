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

package manager_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/watch"
	k8sevents "k8s.io/client-go/tools/events"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/artist"
	"github.com/mediactl/clustarr/app/catalog/controller/author"
	"github.com/mediactl/clustarr/app/catalog/controller/comic"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/manager"
	"github.com/mediactl/clustarr/pkg/k8s"
)

// mutated is o with one field of its JSON set: how a test moves a status or
// spec field of a typed object without naming its Go type.
func mutated(t *testing.T, o client.Object, path []string, value any) client.Object {
	t.Helper()
	raw, err := json.Marshal(o)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(raw, &m))
	at := m
	for _, p := range path[:len(path)-1] {
		next, ok := at[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			at[p] = next
		}
		at = next
	}
	at[path[len(path)-1]] = value
	raw, err = json.Marshal(m)
	require.NoError(t, err)
	out := o.DeepCopyObject().(client.Object)
	require.NoError(t, json.Unmarshal(raw, out))
	return out
}

// TestTheRollupWatchesBetweenTheFiveAndTheirChildrenRunOnTheFeed (ADR-0030,
// plan task 8): every watch an item reconciler declares across a parent
// and a child of the five (Series and Episode, Artist and Album, Author and
// Book or Audiobook, Comic and Issue, each way) wakes through the loop's
// feed what its informer handler woke -- a field moving in the watched
// object, one that does not, and the watched object's delete, once its body
// is gone -- and each pair wakes something, so the comparison is not empty.
func TestTheRollupWatchesBetweenTheFiveAndTheirChildrenRunOnTheFeed(t *testing.T) {
	const ns = "media"
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Namespace: ns, Name: name, Generation: 1}
	}
	objs := []client.Object{
		&catalogv1alpha1.Series{ObjectMeta: meta("wire")},
		&catalogv1alpha1.Episode{ObjectMeta: meta("wire-1"), Spec: catalogv1alpha1.EpisodeSpec{SeriesRef: "wire"}},
		&catalogv1alpha1.Artist{ObjectMeta: meta("boc")},
		&catalogv1alpha1.Album{ObjectMeta: meta("a1"), Spec: catalogv1alpha1.AlbumSpec{ArtistRef: "boc"}},
		&catalogv1alpha1.Author{ObjectMeta: meta("pratchett")},
		&catalogv1alpha1.Book{ObjectMeta: meta("b1"), Spec: catalogv1alpha1.BookSpec{AuthorRef: ptr.To("pratchett")}},
		&catalogv1alpha1.Audiobook{ObjectMeta: meta("ab1"), Spec: catalogv1alpha1.AudiobookSpec{AuthorRef: ptr.To("pratchett"), BookRef: ptr.To("b1")}},
		&catalogv1alpha1.Comic{ObjectMeta: meta("saga")},
		&catalogv1alpha1.Issue{ObjectMeta: meta("i1"), Spec: catalogv1alpha1.IssueSpec{ComicRef: "saga"}},
	}
	c := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(objs...).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).
		WithIndex(&catalogv1alpha1.Album{}, artist.AlbumByArtistRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Album).Spec.ArtistRef}
		}).
		WithIndex(&catalogv1alpha1.Book{}, author.BookByAuthorRefIndex, func(o client.Object) []string {
			return []string{ptr.Deref(o.(*catalogv1alpha1.Book).Spec.AuthorRef, "")}
		}).
		WithIndex(&catalogv1alpha1.Issue{}, comic.IssueByComicRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Issue).Spec.ComicRef}
		}).Build()
	items := manager.Items(c, c.Scheme(), func(string) k8sevents.EventRecorder { return nil }, nil, &remediation.Env{}, nil)

	byType := map[string]client.Object{}
	for _, o := range objs {
		byType[kindOf(typeName(o))] = o
	}
	five := map[string]bool{"Movie": true, "Series": true, "Artist": true, "Author": true, "Comic": true}
	library := map[string]bool{}
	for _, k := range remediation.LibraryKinds() {
		library[k] = true
	}

	// Each watched object moves one field at a time.
	moves := []struct {
		name  string
		path  []string
		value any
	}{
		{"a phase", []string{"status", "phase"}, "Imported"},
		{"a file", []string{"status", "hasFile"}, true},
		{"a download phase", []string{"status", "downloadPhase"}, "Downloading"},
		{"monitoring", []string{"spec", "monitored"}, false},
		{"the generation", []string{"metadata", "generation"}, 2},
		{"a count no rollup reads", []string{"status", "observedGeneration"}, 9},
	}
	watches := 0
	for kind, it := range items {
		for _, w := range it.Watches() {
			watched := kindOf(typeName(w.Object))
			if !library[watched] || (!five[watched] && !five[string(kind)]) {
				continue
			}
			base, ok := byType[watched]
			if !ok {
				continue
			}
			watches++
			name := string(kind) + " watches " + watched
			t.Run(name, func(t *testing.T) {
				informer, fed, err := remediation.WatchWakes(kind, w)
				require.NoError(t, err)
				woke := false
				for _, m := range moves {
					nw := mutated(t, base, m.path, m.value)
					want, got := informer(watch.Modified, base, nw, false), fed(watch.Modified, base, nw, false)
					assert.ElementsMatch(t, want, got, m.name)
					woke = woke || len(got) > 0
				}
				assert.True(t, woke, "no move wakes anything: the comparison is empty")
				assert.ElementsMatch(t, informer(watch.Deleted, base, nil, false), fed(watch.Deleted, base, nil, true),
					"a delete wakes, once its body is gone, what it woke with it")
			})
		}
	}
	require.GreaterOrEqual(t, watches, 9, "the test must reach the watches it is about")
}

func typeName(o client.Object) string { return fmt.Sprintf("%T", o) }
