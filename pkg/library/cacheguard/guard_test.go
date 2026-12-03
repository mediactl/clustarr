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

package cacheguard_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache/informertest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
)

// TestTheManagerCacheRefusesALibraryInformer (the ADR-0025 batch, E5): the
// manager's cache, guarded, refuses every informer of each of the six
// library kinds -- asked for by object or by kind, an index registered, a
// Get or a List served from it -- and serves a custom resource as before.
func TestTheManagerCacheRefusesALibraryInformer(t *testing.T) {
	scheme, err := k8s.NewScheme()
	require.NoError(t, err)
	schemas, err := library.Embedded()
	require.NoError(t, err)
	inner := &informertest.FakeInformers{Scheme: scheme}
	c, err := cacheguard.Guarded(func(*rest.Config, cache.Options) (cache.Cache, error) { return inner, nil }, schemas, scheme)(nil, cache.Options{})
	require.NoError(t, err)
	ctx := t.Context()
	noIndex := func(client.Object) []string { return nil }
	key := types.NamespacedName{Namespace: "media", Name: "x"}

	for _, tc := range []struct {
		obj  client.Object
		list client.ObjectList
	}{
		{&catalogv1.Album{}, &catalogv1.AlbumList{}},
		{&catalogv1.Audiobook{}, &catalogv1.AudiobookList{}},
		{&catalogv1.Book{}, &catalogv1.BookList{}},
		{&catalogv1.Episode{}, &catalogv1.EpisodeList{}},
		{&catalogv1.Issue{}, &catalogv1.IssueList{}},
		{&catalogv1.MediaFile{}, &catalogv1.MediaFileList{}},
		{&catalogv1.Movie{}, &catalogv1.MovieList{}},
		{&catalogv1.Series{}, &catalogv1.SeriesList{}},
		{&catalogv1.Artist{}, &catalogv1.ArtistList{}},
		{&catalogv1.Author{}, &catalogv1.AuthorList{}},
		{&catalogv1.Comic{}, &catalogv1.ComicList{}},
	} {
		gvks, _, err := scheme.ObjectKinds(tc.obj)
		require.NoError(t, err)
		kind := gvks[0].Kind
		refused := func(what string, err error) {
			assert.True(t, errors.Is(err, cacheguard.ErrLibraryInformer), "%s %s: %v", what, kind, err)
		}
		_, err = c.GetInformer(ctx, tc.obj)
		refused("GetInformer", err)
		_, err = c.GetInformerForKind(ctx, gvks[0])
		refused("GetInformerForKind", err)
		refused("IndexField", c.IndexField(ctx, tc.obj, "spec.x", noIndex))
		refused("Get", c.Get(ctx, key, tc.obj))
		refused("List", c.List(ctx, tc.list))
	}

	_, err = c.GetInformer(ctx, &catalogv1.RootFolder{})
	assert.NoError(t, err, "a custom resource's informer is the cache's")
	assert.NoError(t, c.IndexField(ctx, &catalogv1.QualityProfile{}, "spec.x", noIndex))
}
