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

package manager

import (
	"context"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/dataservice"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/bytecache"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestTheFiveKindsIndexesAreTableIndexes (ADR-0030, plan task 9): for a
// library seeded with the golden fixtures' Movies, Series, Artists, Authors
// and Comics through the manager's client, every index the manager's
// registrations make on one of the five answers, once the leader's indexer
// has run, what its extractor answers for the object the store holds: the
// rows of the kind's index table are exactly the values the extractor
// gives, and a List by MatchingFields on the queried client returns the
// objects the extractor puts under that value. The golden file holds each
// extractor's version.
func TestTheFiveKindsIndexesAreTableIndexes(t *testing.T) {
	scheme := k8s.MustNewScheme()
	reg, schemas := libraryIndexes(t, scheme)
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	// The data service's lookup indexes, which Run registers apart from
	// register: the Plex provider reads the five by them.
	require.NoError(t, dataservice.RegisterIndexes(ctx, libindex.Registering(noIndexer{}, scheme,
		func(gvk schema.GroupVersionKind) bool { return schemas.For(gvk) != nil }, reg)))

	five := []string{"Movie", "Series", "Artist", "Author", "Comic"}
	gvkOf := func(kind string) schema.GroupVersionKind { return catalogv1alpha1.GroupVersion.WithKind(kind) }

	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	query := &library.Query{
		Bytes: bytecache.New(1 << 20),
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: ix.Ready, Indexed: func(ctx context.Context, gvk schema.GroupVersionKind, seq int64) bool {
			return ix.WaitThrough(ctx, gvk, seq, 10*time.Second)
		},
	}
	c := readwrite.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), st, false, "clustarr")
	c.WithQuery(query)

	// The golden fixtures, through the client as a controller writes them:
	// the spec and metadata at a create, the status after.
	fixtures := extractorFixtures(t, scheme)
	var stored []client.Object
	for _, kind := range five {
		for _, f := range fixtures[kind] {
			o := f.DeepCopyObject().(client.Object)
			o.SetResourceVersion("")
			require.NoError(t, c.Create(ctx, o), "%s %s", kind, f.GetName())
			// Create keeps no status; write the fixture's.
			status := f.DeepCopyObject().(client.Object)
			status.SetResourceVersion(o.GetResourceVersion())
			status.SetUID(o.GetUID())
			require.NoError(t, c.Status().Update(ctx, status), "%s %s", kind, f.GetName())
			got := f.DeepCopyObject().(client.Object)
			require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(f), got))
			stored = append(stored, got)
		}
	}
	require.NotEmpty(t, stored)

	done := make(chan error, 1)
	go func() { done <- ix.Start(ctx) }()
	for _, kind := range five {
		select {
		case <-ix.Ready(gvkOf(kind)):
		case <-time.After(60 * time.Second):
			t.Fatalf("the indexer was never Ready for %s", kind)
		}
	}

	checked := 0
	for _, kind := range five {
		gvk := gvkOf(kind)
		sch := st.Schemas().For(gvk)
		require.NotNil(t, sch)
		for name, fn := range reg.Registered(gvk) {
			t.Run(kind+"/"+name, func(t *testing.T) {
				want := map[string][]string{} // value -> object names
				for _, o := range stored {
					if o.GetObjectKind().GroupVersionKind().Kind != kind {
						continue
					}
					for _, v := range fn(o) {
						want[v] = append(want[v], o.GetName())
					}
				}
				assert.NotEmpty(t, want, "no fixture is indexed: the comparison is empty")
				rows := 0
				for v, names := range want {
					sort.Strings(names)
					keys, err := st.IndexKeys(ctx, sch, "", name, v)
					require.NoError(t, err)
					var got []string
					for _, k := range keys {
						got = append(got, k.Name)
					}
					sort.Strings(got)
					assert.Equal(t, names, got, "the index table's rows for %q", v)
					rows += len(names)

					// And a List by the index, on the queried client.
					list, err := listOf(kind)
					require.NoError(t, err)
					require.NoError(t, c.List(ctx, list, client.MatchingFields{name: v}))
					assert.Equal(t, names, namesOf(list), "a List by MatchingFields %s=%q", name, v)
				}
				var total int
				require.NoError(t, st.DB().QueryRowContext(ctx,
					`SELECT count(*) FROM library.`+sch.Table+`_ix WHERE ix = $1`, name).Scan(&total))
				assert.Equal(t, rows, total, "the table holds no row the extractor does not give")
				checked++
			})
		}
	}
	assert.GreaterOrEqual(t, checked, 21, "the test must reach the indexes it is about")
}

func listOf(kind string) (client.ObjectList, error) {
	switch kind {
	case "Movie":
		return &catalogv1alpha1.MovieList{}, nil
	case "Series":
		return &catalogv1alpha1.SeriesList{}, nil
	case "Artist":
		return &catalogv1alpha1.ArtistList{}, nil
	case "Author":
		return &catalogv1alpha1.AuthorList{}, nil
	case "Comic":
		return &catalogv1alpha1.ComicList{}, nil
	}
	return nil, fmt.Errorf("no list of %s", kind)
}

func namesOf(l client.ObjectList) []string {
	items, _ := meta.ExtractList(l)
	var out []string
	for _, it := range items {
		out = append(out, it.(client.Object).GetName())
	}
	sort.Strings(out)
	return out
}
