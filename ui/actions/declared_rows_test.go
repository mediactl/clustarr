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

package actions_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	libstore "github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/readwrite"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/test/librarytest"
	"github.com/mediactl/clustarr/ui/actions"
)

// TestTheUIWritesTheDeclaredKindsAsRows (ADR-0030, its plan's task 13):
// with Movie, Series, Artist, Author and Comic rows of the library store,
// what the ui asks of one -- an add, an edit, the monitor switch and a
// removal -- is a write of the row through the data service: the add
// writes spec alone, the edit and the switch change the spec, and the
// removal is the annotation the library-delete controller reads. The ui
// holds no client of its own; nothing reaches the apiserver. Until the
// flip the test makes the five rows itself, by adding their CRDs to the
// store's kinds.
func TestTheUIWritesTheDeclaredKindsAsRows(t *testing.T) {
	const ns = "media"
	scheme := runtime.NewScheme()
	require.NoError(t, catalogv1.AddToScheme(scheme))
	kube := fake.NewClientBuilder().WithScheme(scheme).Build()
	schemas, err := libstore.Embedded()
	require.NoError(t, err)
	for _, plural := range []string{"movies", "series", "artists", "authors", "comics"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "config", "crd", "bases", "catalog.clustarr.io_"+plural+".yaml"))
		require.NoError(t, err)
		sch, err := libstore.NewSchema(raw)
		require.NoError(t, err, plural)
		schemas[sch.GVK.GroupKind()] = sch
	}
	st := librarytest.Start(t).Store(t, schemas)
	c := readwrite.NewClient(kube, st, false, "clustarr")
	dc := datatest.Serve(t, c, datatest.Options{Namespace: ns, Origin: actions.OriginUI, Layer: func(o *data.Options) { o.Store = st }})
	a := (*actions.Actions)(nil).WithData(actions.DataOf(dc))
	ctx := t.Context()

	for _, tc := range []struct {
		kind string // the CRD's kind
		req  actions.AddRequest
	}{
		{"Movie", actions.AddRequest{Kind: mediakind.Movie, Title: "Heat", ProviderID: "949", Monitor: "movieOnly", MinimumAvailability: "released"}},
		{"Series", actions.AddRequest{Kind: mediakind.Series, Title: "Breaking Bad", ProviderID: "81189", Monitor: "future", SeriesType: "standard", MonitorNewItems: "all", SeasonFolder: true}},
		{"Artist", actions.AddRequest{Kind: mediakind.Artist, Title: "Radiohead", ProviderID: "a74b1b7f-71a5-4011-9441-d0b5e4122711", Monitor: "all", MonitorNewItems: "new"}},
		{"Author", actions.AddRequest{Kind: mediakind.Author, Title: "Jane Austen", ProviderID: "OL21594A", Monitor: "all", MonitorNewItems: "all"}},
		{"Comic", actions.AddRequest{Kind: mediakind.Comic, Title: "Saga", ProviderID: "49901", Source: "comicvine", MonitorNewItems: "all"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			gvk := catalogv1.GroupVersion.WithKind(tc.kind)
			req := tc.req
			req.Namespace, req.RootFolderRef, req.QualityProfileRef, req.Monitored = ns, "root", "profile", true
			name, existed, err := a.AddItem(ctx, req)
			require.NoError(t, err)
			require.False(t, existed)

			row := func() *unstructured.Unstructured {
				t.Helper()
				return getUnstructured(ctx, t, c, gvk, name, ns)
			}
			got := row()
			assert.Nil(t, got.Object["status"], "the add writes spec alone")
			requireNeverOnStatus(t, got)
			onKube := &unstructured.UnstructuredList{}
			onKube.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
			require.NoError(t, kube.List(ctx, onKube, client.InNamespace(ns)))
			assert.Empty(t, onKube.Items, "the item is a row: nothing reaches the apiserver")

			require.NoError(t, a.EditItem(ctx, req.Kind, name, actions.EditRequest{QualityProfileRef: "other"}))
			profile, _, _ := unstructured.NestedString(row().Object, "spec", "qualityProfileRef")
			assert.Equal(t, "other", profile, "the edit is a spec patch of the row")

			require.NoError(t, a.SetMonitored(ctx, string(req.Kind), name, false))
			monitored, found, _ := unstructured.NestedBool(row().Object, "spec", "monitored")
			assert.True(t, found)
			assert.False(t, monitored, "the switch is a spec patch of the row")

			require.NoError(t, a.RequestDelete(ctx, string(req.Kind), name, true, false))
			got = row()
			assert.Contains(t, got.GetAnnotations(), catalogv1.AnnotationDelete, "the removal is the annotation library-delete reads")
			assert.Nil(t, got.Object["status"], "no write of the ui's touched the status")
		})
	}
}
