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
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	indexv1 "github.com/mediactl/clustarr/api/index/v1alpha1"
	"github.com/mediactl/clustarr/ui"
)

func bulkIndexer(name string) *indexv1.Indexer {
	return &indexv1.Indexer{
		ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: name},
		Spec:       indexv1.IndexerSpec{BaseURL: "https://" + name + ".invalid", Enabled: new(true), Priority: 25},
	}
}

func getSheet(t *testing.T, srv *ui.Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("HX-Request", "true")
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

// Select, then one Edit on a Settings category (style guide §4.5.3): every
// row carries its mark, the page its Select and bulk sheet; the sheet's
// Enabled starts at Leave As Is, Save writes only what changed and Delete N
// deletes them all.
func TestASettingsCategoryEditsItsSelectedRowsTogether(t *testing.T) {
	srv, c := settingsServer(t, bulkIndexer("nyaasi"), bulkIndexer("nzbgeek"), bulkIndexer("amenzb"))

	page := get(t, srv, "/settings/indexers").Body.String()
	requireTag(t, page, `data-select-scope`, `data-select-plural="Indexers"`, `data-select-bulk="/settings/bulk/indexers/edit"`)
	requireTag(t, page, `data-pick-toggle`)
	requireTag(t, page, `data-ref="media/nyaasi"`, `data-select-mark`, `data-edit-href="/settings/edit/indexers/media/nyaasi"`)

	sheet := getSheet(t, srv, "/settings/bulk/indexers/edit?item=media/nyaasi&item=media/nzbgeek")
	require.Equal(t, http.StatusOK, sheet.Code, sheet.Body.String())
	body := sheet.Body.String()
	requireTag(t, body, `data-bulk-sheet="2"`)
	assert.Contains(t, body, "Edit 2 Indexers")
	assert.Contains(t, body, "Delete 2 Indexers")
	requireTag(t, body, `data-bulk-toggle="enabled"`)

	// Leave As Is changes nothing.
	rec := postTo(t, srv, "/settings/bulk/indexers", "action-status", url.Values{"op": {"edit"}, "item": {"media/nyaasi", "media/nzbgeek"}, "enabled": {""}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.True(t, *getIndexer(t, c, "nyaasi").Spec.Enabled)

	rec = postTo(t, srv, "/settings/bulk/indexers", "action-status", url.Values{"op": {"edit"}, "item": {"media/nyaasi", "media/nzbgeek"}, "enabled": {"false"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Header().Get("HX-Trigger"), "modal-close", "the sheet closes")
	assert.Contains(t, rec.Body.String(), "2 indexers disabled")
	assert.False(t, *getIndexer(t, c, "nyaasi").Spec.Enabled)
	assert.False(t, *getIndexer(t, c, "nzbgeek").Spec.Enabled)
	assert.True(t, *getIndexer(t, c, "amenzb").Spec.Enabled, "the unselected row is untouched")

	rec = postTo(t, srv, "/settings/bulk/indexers", "action-status", url.Values{"op": {"delete"}, "item": {"media/nyaasi", "media/nzbgeek"}})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, name := range []string{"nyaasi", "nzbgeek"} {
		err := c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &indexv1.Indexer{})
		assert.True(t, apierrors.IsNotFound(err), "%s deleted: %v", name, err)
	}
	getIndexer(t, c, "amenzb")

	// A kind without enabled takes no Enabled.
	rec = postTo(t, srv, "/settings/bulk/rootfolders", "action-status", url.Values{"op": {"edit"}, "item": {"media/movies"}, "enabled": {"true"}})
	requireTag(t, rec.Body.String(), `data-action-error="invalid"`)
}

func getIndexer(t *testing.T, c client.Client, name string) *indexv1.Indexer {
	t.Helper()
	var idx indexv1.Indexer
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: "media", Name: name}, &idx))
	return &idx
}
