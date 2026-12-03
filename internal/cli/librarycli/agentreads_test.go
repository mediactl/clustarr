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

package librarycli

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/runtime/serializer"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/worker/rssmatcher"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libindex"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/test/librarytest"
)

type noIndexer struct{}

func (noIndexer) IndexField(context.Context, client.Object, string, client.IndexerFunc) error {
	return nil
}

// TestAnAgentReadsTheFiveKindsFromTheStore (ADR-0030, plan task 14): a
// Movie, Series, Artist, Author and Comic the manager's client wrote are
// read back, by a Get and by a List on the indexes the catalog and import
// agents register (rssmatcher.FieldIndexes), through the read-only client
// WireReadOnly builds -- library.NewReadClient over an inner client that
// knows no such resource, so a read that went to the apiserver would find no
// CRD -- and every write through it is refused. The agents' code needs no
// other change for the five: it reads through the manager's client, which
// WireReadOnly points at the store for every kind the registry holds.
// Falsify: build the read client with a store that lacks the five (a
// registry without them) and every Get fails.
func TestAnAgentReadsTheFiveKindsFromTheStore(t *testing.T) {
	scheme := k8s.MustNewScheme()
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	reg := &libindex.Registry{}
	idx := libindex.Registering(noIndexer{}, scheme, func(gvk schema.GroupVersionKind) bool { return st.Schemas().For(gvk) != nil }, reg)
	for _, fi := range rssmatcher.FieldIndexes() {
		require.NoError(t, idx.IndexField(ctx, fi.Object, fi.Name, fi.Extract))
	}

	// The manager's side: write the golden fixtures as a controller does.
	w := readwrite.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), st, false, "clustarr")
	five := map[string]bool{"Movie": true, "Series": true, "Artist": true, "Author": true, "Comic": true}
	stored := map[string][]client.Object{}
	for kind, objs := range fixtures(t, scheme) {
		if !five[kind] {
			continue
		}
		for _, f := range objs {
			o := f.DeepCopyObject().(client.Object)
			o.SetResourceVersion("")
			require.NoError(t, w.Create(ctx, o))
			status := f.DeepCopyObject().(client.Object)
			status.SetResourceVersion(o.GetResourceVersion())
			status.SetUID(o.GetUID())
			require.NoError(t, w.Status().Update(ctx, status))
			stored[kind] = append(stored[kind], f)
		}
	}
	require.Len(t, stored, 5, "a fixture of each of the five")
	ix := &libindex.Indexer{Store: st, Scheme: scheme, Registry: reg, Poll: 50 * time.Millisecond}
	go func() { _ = ix.Start(ctx) }()

	// The agent's side, as WireReadOnly builds it.
	query := &library.Query{
		Index: func(gvk schema.GroupVersionKind, name string) (func(client.Object) []string, bool) {
			fn, ok := reg.Registered(gvk)[name]
			return fn, ok
		},
		Ready: ix.Ready,
		Indexed: func(ctx context.Context, gvk schema.GroupVersionKind, seq int64) bool {
			return ix.WaitThrough(ctx, gvk, seq, 30*time.Second)
		},
	}
	// The inner client holds none of the five: it stands for the apiserver.
	inner := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := library.NewReadClient(inner, st, false).WithQuery(query)

	lists := map[string]client.ObjectList{
		"Movie": &catalogv1alpha1.MovieList{}, "Series": &catalogv1alpha1.SeriesList{},
		"Artist": &catalogv1alpha1.ArtistList{}, "Author": &catalogv1alpha1.AuthorList{},
		"Comic": &catalogv1alpha1.ComicList{},
	}
	for kind, objs := range stored {
		for _, o := range objs {
			got := o.DeepCopyObject().(client.Object)
			got.SetResourceVersion("")
			require.NoError(t, r.Get(ctx, client.ObjectKeyFromObject(o), got), "%s %s", kind, o.GetName())
			assert.Equal(t, o.GetName(), got.GetName())
		}
		l := lists[kind].DeepCopyObject().(client.ObjectList)
		require.NoError(t, r.List(ctx, l, client.InNamespace(objs[0].GetNamespace())), kind)
		items, _ := listItems(l)
		assert.Len(t, items, len(objs), "a List of %s", kind)
	}

	// A List by an agent's index finds the Movie by its TMDB id.
	m := stored["Movie"][0].(*catalogv1alpha1.Movie)
	keys := rssmatcher.FieldIndexes()[0].Extract(m)
	require.NotEmpty(t, keys, "the fixture Movie is indexed by tmdb id")
	var ml catalogv1alpha1.MovieList
	require.NoError(t, r.List(ctx, &ml, client.MatchingFields{rssmatcher.IndexMovieTmdbID: keys[0]}))
	require.NotEmpty(t, ml.Items)
	assert.Equal(t, m.Name, ml.Items[0].Name)

	// And it writes nothing.
	assert.ErrorIs(t, r.Delete(ctx, m.DeepCopy()), library.ErrReadOnly)
	assert.ErrorIs(t, r.Create(ctx, &catalogv1alpha1.Movie{}), library.ErrReadOnly)
}

func listItems(l client.ObjectList) ([]runtime.Object, error) {
	var out []runtime.Object
	switch v := l.(type) {
	case *catalogv1alpha1.MovieList:
		for i := range v.Items {
			out = append(out, &v.Items[i])
		}
	case *catalogv1alpha1.SeriesList:
		for i := range v.Items {
			out = append(out, &v.Items[i])
		}
	case *catalogv1alpha1.ArtistList:
		for i := range v.Items {
			out = append(out, &v.Items[i])
		}
	case *catalogv1alpha1.AuthorList:
		for i := range v.Items {
			out = append(out, &v.Items[i])
		}
	case *catalogv1alpha1.ComicList:
		for i := range v.Items {
			out = append(out, &v.Items[i])
		}
	}
	return out, nil
}

func fixtures(t *testing.T, scheme *runtime.Scheme) map[string][]client.Object {
	t.Helper()
	decode := serializer.NewCodecFactory(scheme).UniversalDeserializer()
	files, err := filepath.Glob(filepath.Join("..", "..", "..", "test", "data", "libindex", "*.yaml"))
	require.NoError(t, err)
	sort.Strings(files)
	out := map[string][]client.Object{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		docs := utilyaml.NewYAMLReader(bufio.NewReader(bytes.NewReader(raw)))
		for {
			doc, err := docs.Read()
			if err != nil {
				break
			}
			if strings.TrimSpace(string(doc)) == "" {
				continue
			}
			obj, gvk, err := decode.Decode(doc, nil, nil)
			require.NoError(t, err, f)
			out[gvk.Kind] = append(out[gvk.Kind], obj.(client.Object))
		}
	}
	return out
}
