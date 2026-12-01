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

package ownership_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/library/ownership"
	"github.com/mediactl/clustarr/test/librarytest"
)

func mediaFileApply(spec map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "catalog.clustarr.io/v1alpha1", "kind": "MediaFile",
		"metadata": map[string]any{"name": "heat", "namespace": "media"},
		"spec":     spec,
	}}
}

// TestHoldersFromManagedReadsTheSharedPaths reads the holders of a
// MediaFile's shared paths out of the ownership records today's store
// writes: import's first apply holds the path, catalog's swap takes it
// alone, and import's next rescan of the same value joins it.
func TestHoldersFromManagedReadsTheSharedPaths(t *testing.T) {
	st := librarytest.Start(t).Store(t, nil)
	sch := st.Schemas().For(catalogv1.GroupVersion.WithKind("MediaFile"))
	require.NotNil(t, sch)
	ctx := t.Context()
	ref := map[string]any{"kind": "movie", "name": "heat"}
	holders := func() ownership.Holders {
		t.Helper()
		u, err := st.Get(ctx, sch, "media", "heat", true)
		require.NoError(t, err)
		h, err := ownership.HoldersFromManaged(ownership.Default(), "MediaFile", u.GetManagedFields())
		require.NoError(t, err)
		return h
	}
	apply := func(manager string, spec map[string]any) {
		t.Helper()
		_, err := st.Apply(ctx, mediaFileApply(spec), manager, false, true)
		require.NoError(t, err)
	}

	apply("import-worker", map[string]any{"path": "/a.mkv", "sizeBytes": int64(10), "modTime": "2026-12-01T00:00:00Z", "mediaRef": ref})
	assert.Equal(t, []ownership.Share{importWorker}, holders()["spec.path"])

	apply("catalog", map[string]any{"path": "/a.mp4", "sizeBytes": int64(7), "modTime": "2026-12-01T01:00:00Z", "original": false})
	h := holders()
	assert.Equal(t, []ownership.Share{catalogMain}, h["spec.path"], "the swap takes the path alone")
	assert.Equal(t, []ownership.Share{catalogMain}, h["spec.original"])

	apply("import-worker", map[string]any{"path": "/a.mp4", "sizeBytes": int64(7), "modTime": "2026-12-01T01:00:00Z", "mediaRef": ref})
	assert.ElementsMatch(t, []ownership.Share{importWorker, catalogMain}, holders()["spec.path"], "the rescan of the same value joins")
}
