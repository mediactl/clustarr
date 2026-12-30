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

package naming

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/util/workqueue"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/series"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/mfindex"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library/libfeed"
)

// clientManager is the one method of a manager Sources reads.
type clientManager struct {
	ctrl.Manager
	c client.Client
}

func (m clientManager) GetClient() client.Client { return m.c }

type addedQueue struct {
	workqueue.TypedRateLimitingInterface[remediation.Key]
	keys []remediation.Key
}

func (q *addedQueue) Add(k remediation.Key) { q.keys = append(q.keys, k) }

// TestNamingSourcesOnTheFiveKindsWakeWhatTheirWatchesDid (ADR-0030, plan
// task 7): S2'/Movie, S4'/Series, S12/Artist, S12/Author and S12/Comic,
// built as the adapter builds them, answer a change feed with the files
// the informer's watch (its predicates, then its map) woke -- a spec
// change, a change of what a render reads, and one it does not read.
func TestNamingSourcesOnTheFiveKindsWakeWhatTheirWatchesDid(t *testing.T) {
	c := nonVideoFixture(t)
	// A series with one episode and its file, beside the fixture.
	sc := fake.NewClientBuilder().WithScheme(k8s.MustNewScheme()).WithObjects(
		&catalogv1alpha1.Episode{ObjectMeta: nvMeta("wire-s01e01"), Spec: catalogv1alpha1.EpisodeSpec{SeriesRef: "wire"}},
		&catalogv1alpha1.MediaFile{ObjectMeta: nvMeta("wire-file"), Spec: catalogv1alpha1.MediaFileSpec{
			MediaRef: commonv1.MediaRef{Kind: commonv1.MediaKindEpisode, Name: "wire-s01e01"}, Path: "/data/wire",
		}},
	).WithIndex(&catalogv1alpha1.MediaFile{}, mfindex.Item, mfindex.Extract).
		WithIndex(&catalogv1alpha1.Episode{}, series.EpisodeBySeriesRefIndex, func(o client.Object) []string {
			return []string{o.(*catalogv1alpha1.Episode).Spec.SeriesRef}
		}).Build()

	byName := func(cl client.Client) map[string]remediation.Source {
		srcs, err := (*Adapter)(nil).Sources(clientManager{c: cl})
		require.NoError(t, err)
		out := map[string]remediation.Source{}
		for _, s := range srcs {
			out[s.Name] = s
		}
		return out
	}
	fixture, wire := byName(c), byName(sc)

	type row struct {
		name   string
		old, n client.Object
		wakes  bool
	}
	rowsOf := func(base client.Object, spec, naming, other func(client.Object)) []row {
		mk := func(f func(client.Object)) client.Object {
			o := base.DeepCopyObject().(client.Object)
			f(o)
			return o
		}
		return []row{
			{"a spec change", base, mk(spec), true},
			{"what a render reads", base, mk(naming), true},
			{"what no render reads", base, mk(other), false},
		}
	}
	gen := func(o client.Object) { o.SetGeneration(o.GetGeneration() + 1) }

	for _, tc := range []struct {
		source string
		srcs   map[string]remediation.Source
		rows   []row
	}{
		{"S2'/Movie", fixture, rowsOf(&catalogv1alpha1.Movie{ObjectMeta: nvMeta("heat")}, gen,
			func(o client.Object) {
				o.(*catalogv1alpha1.Movie).Status.Metadata = &catalogv1alpha1.MovieMetadata{Title: "Heat"}
			},
			func(o client.Object) { o.(*catalogv1alpha1.Movie).Status.ObservedGeneration = 9 })},
		{"S4'/Series", wire, rowsOf(&catalogv1alpha1.Series{ObjectMeta: nvMeta("wire")}, gen,
			func(o client.Object) { o.(*catalogv1alpha1.Series).Status.Path = "/data/tv/The Wire" },
			func(o client.Object) { o.(*catalogv1alpha1.Series).Status.ObservedGeneration = 9 })},
		{"S12/Artist", fixture, rowsOf(&catalogv1alpha1.Artist{ObjectMeta: nvMeta("boc")}, gen,
			func(o client.Object) {
				o.(*catalogv1alpha1.Artist).Status.Metadata = &catalogv1alpha1.ArtistMetadata{Name: "Boards of Canada"}
			},
			func(o client.Object) { o.(*catalogv1alpha1.Artist).Status.ObservedGeneration = 9 })},
		{"S12/Author", fixture, rowsOf(&catalogv1alpha1.Author{ObjectMeta: nvMeta("pratchett")}, gen,
			func(o client.Object) {
				o.(*catalogv1alpha1.Author).Status.Metadata = &catalogv1alpha1.AuthorMetadata{Name: "Terry Pratchett"}
			},
			func(o client.Object) { o.(*catalogv1alpha1.Author).Status.ObservedGeneration = 9 })},
		{"S12/Comic", fixture, rowsOf(&catalogv1alpha1.Comic{ObjectMeta: nvMeta("saga")}, gen,
			func(o client.Object) {
				o.(*catalogv1alpha1.Comic).Status.Metadata = &catalogv1alpha1.ComicMetadata{Title: "Saga"}
			},
			func(o client.Object) { o.(*catalogv1alpha1.Comic).Status.ObservedGeneration = 9 })},
	} {
		src, ok := tc.srcs[tc.source]
		require.True(t, ok, "the adapter has no source %s", tc.source)
		projs, feed, err := remediation.SourceFeed(src)
		require.NoError(t, err, tc.source)
		for _, r := range tc.rows {
			t.Run(tc.source+"/"+r.name, func(t *testing.T) {
				ctx := context.Background()
				iq, fq := &addedQueue{}, &addedQueue{}
				pass := true
				for _, p := range src.Predicates {
					pass = pass && p.Update(event.UpdateEvent{ObjectOld: r.old, ObjectNew: r.n})
				}
				if pass {
					src.Handler.Update(ctx, event.TypedUpdateEvent[client.Object]{ObjectOld: r.old, ObjectNew: r.n}, iq)
				}
				e := libfeed.Event{
					Type: watch.Modified, Key: types.NamespacedName{Namespace: r.n.GetNamespace(), Name: r.n.GetName()},
					Object: r.n, Changed: map[string]bool{}, Previous: map[string]string{},
				}
				for _, p := range projs {
					if p.Of(r.old) != p.Of(r.n) {
						e.Changed[p.Name] = true
						if p.Keep {
							e.Previous[p.Name] = p.Of(r.old)
						}
					}
				}
				feed(ctx, e, fq)
				assert.ElementsMatch(t, iq.keys, fq.keys)
				assert.Equal(t, r.wakes, len(fq.keys) > 0, "the row's wake is not vacuous")
			})
		}
	}
}
