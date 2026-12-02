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

package library_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/types"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library"
	"github.com/mediactl/clustarr/test/librarytest"
)

// TestKeysSelectsNoBody: Store.Keys answers the keys a selector picks from
// the database alone -- no body or status is read -- and refuses a selector
// the database cannot apply in full, rather than read and filter (the
// ADR-0025 batch, B1: the keys a start enqueues are read this way).
func TestKeysSelectsNoBody(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("MediaFile"))
	require.NotNil(t, sch)
	ctx := t.Context()
	for _, f := range []struct{ name, phase, label string }{
		{"c-file", "Queued", "a"}, {"a-file", "Queued", "b"}, {"b-file", "Succeeded", "a"},
	} {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
			"metadata": map[string]any{"name": f.name, "namespace": "media", "labels": map[string]any{"tier": f.label}},
			"spec": map[string]any{
				"path": "/data/media/movies/" + f.name + ".mkv", "sizeBytes": int64(1), "modTime": "2026-12-01T00:00:00Z",
				"mediaRef": map[string]any{"kind": "movie", "name": f.name},
			},
		}}
		created, err := st.Create(ctx, u, "test")
		require.NoError(t, err)
		require.NoError(t, unstructured.SetNestedField(created.Object, f.phase, "status", "transcode", "phase"))
		_, err = st.Update(ctx, created, "test", true)
		require.NoError(t, err)
	}

	got, err := st.Keys(ctx, sch, "media", fields.OneTermEqualSelector("status.transcode.phase", "Queued"), labels.Everything())
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "a-file"}, {Namespace: "media", Name: "c-file"}}, got, "by a selectable field, in key order")

	got, err = st.Keys(ctx, sch, "", fields.Everything(), labels.SelectorFromSet(labels.Set{"tier": "a"}))
	require.NoError(t, err)
	assert.Equal(t, []types.NamespacedName{{Namespace: "media", Name: "b-file"}, {Namespace: "media", Name: "c-file"}}, got, "by a label")

	_, err = st.Keys(ctx, sch, "", fields.OneTermEqualSelector("spec.path", "/x"), labels.Everything())
	require.ErrorIs(t, err, library.ErrNotIndexed, "a field the database cannot apply is refused, not filtered after a read")

	notTier, err := labels.Parse("tier!=a")
	require.NoError(t, err)
	_, err = st.Keys(ctx, sch, "", fields.Everything(), notTier)
	require.ErrorIs(t, err, library.ErrNotIndexed, "a negated label is refused")

	sql := library.KeysSQL(sch, "media", fields.OneTermEqualSelector("status.transcode.phase", "Queued"), labels.Everything())
	assert.NotContains(t, sql, "body,", "no body is selected")
	assert.NotRegexp(t, `SELECT[^F]*status`, sql, "no status is selected")
}
