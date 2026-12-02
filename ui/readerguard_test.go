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

package ui_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/cacheguard"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/ui"
)

// TestTheUIsCacheHoldsNoLibraryKind (the architect's guard 2, for the ui):
// the cache behind the ui's reader refuses an informer of every library
// kind -- the kinds its view holds -- so a page or the projection that asks
// the cache for one (GetInformer, as the projection hangs its handlers)
// fails at once rather than hold the whole kind in memory a second time.
// No API server and no database: nothing is dialled. Falsify by building
// the cache without cacheguard.Guarded: the informer is then built, and fails
// on the unreachable apiserver, not with ErrLibraryInformer.
func TestTheUIsCacheHoldsNoLibraryKind(t *testing.T) {
	store, err := library.Open(t.Context(), "postgres://clustarr@127.0.0.1:1/none?sslmode=disable", library.Options{Lazy: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	scheme, err := ui.NewReaderScheme()
	require.NoError(t, err)
	view, err := libview.New(libview.Options{Store: store, Scheme: scheme, Indexes: ui.ReaderIndexes()})
	require.NoError(t, err)
	reader, _, err := ui.NewClusterReader(t.Context(), &rest.Config{Host: "http://127.0.0.1:1"}, scheme, view)
	require.NoError(t, err)
	informers, ok := reader.(interface {
		GetInformer(ctx context.Context, obj client.Object, opts ...cache.InformerGetOption) (cache.Informer, error)
	})
	require.True(t, ok, "the projection finds the cache's informers behind the reader")
	for _, sch := range store.Schemas().Sorted() {
		obj, err := scheme.New(sch.GVK)
		require.NoError(t, err)
		_, err = informers.GetInformer(t.Context(), obj.(client.Object))
		assert.ErrorIs(t, err, cacheguard.ErrLibraryInformer, "the ui's cache built an informer of %s", sch.GVK.Kind)
	}
	assert.True(t, view.Holds(&catalogv1alpha1.Episode{}), "the view holds what the cache refuses")
}
