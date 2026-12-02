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

package libview_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/k8s"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/pkg/library/libview"
	"github.com/mediactl/clustarr/test/librarytest"
)

func episodeRow(name, group string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "Episode",
		"metadata": map[string]any{"name": name, "namespace": "media", "labels": map[string]any{"group": group}},
		"spec":     map[string]any{"seriesRef": "show", "seasonNumber": int64(1), "episodeNumber": int64(1)},
	}}
}

// TestARelistIsAppliedInPlace (the architect, 2026-12-02): a second
// snapshot of a kind -- the re-list after the feed's trim -- leaves every
// unchanged object the very one it held (never a second decoded copy of
// the kind alive at once), replaces a changed one, drops one the store no
// longer has and adds a new one, the index following each. Falsify by
// building the snapshot into a new map and swapping it in.
func TestARelistIsAppliedInPlace(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	ctx := t.Context()
	for i := range 5 {
		_, err := st.Create(ctx, episodeRow(fmt.Sprintf("e%d", i), "a"), "test")
		require.NoError(t, err)
	}
	v, err := libview.New(libview.Options{Store: st, Scheme: k8s.MustNewScheme(), Indexes: []libview.Index{{
		Object: &catalogv1.Episode{}, Field: "group",
		Extract: func(o client.Object) []string { return []string{o.GetLabels()["group"]} },
	}}})
	require.NoError(t, err)
	gvk := catalogv1.GroupVersion.WithKind("Episode")
	require.NoError(t, libview.SnapshotForTest(ctx, v, gvk))
	before := libview.HeldForTest(v, gvk)

	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("Episode"))
	_, err = st.Patch(ctx, sch, "media", "e1", []byte(`{"metadata":{"labels":{"group":"b"}}}`), "test", false)
	require.NoError(t, err)
	require.NoError(t, st.Delete(ctx, sch, "media", "e2", library.Preconditions{}))
	_, err = st.Create(ctx, episodeRow("e9", "a"), "test")
	require.NoError(t, err)

	require.NoError(t, libview.SnapshotForTest(ctx, v, gvk))
	after := libview.HeldForTest(v, gvk)
	key := func(n string) types.NamespacedName { return types.NamespacedName{Namespace: "media", Name: n} }
	for _, n := range []string{"e0", "e3", "e4"} {
		assert.Same(t, before[key(n)], after[key(n)], "%s was decoded again though it did not change", n)
	}
	assert.NotSame(t, before[key("e1")], after[key("e1")], "a changed row was not replaced")
	assert.Equal(t, "b", after[key("e1")].GetLabels()["group"])
	assert.NotContains(t, after, key("e2"), "a row the store no longer has is still held")
	assert.Contains(t, after, key("e9"), "a new row was not read")
	assert.Equal(t, 1, libview.IndexedForTest(v, gvk, "group", "b"))
	assert.Equal(t, 4, libview.IndexedForTest(v, gvk, "group", "a"), "e0, e3, e4 and e9")
}
