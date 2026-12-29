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
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/data/datatest"
	"github.com/mediactl/clustarr/ui"
)

// whyServer is the ui over the data service with the recommended world
// (datatest.RecommendedWorld), made by the recommender's own producers.
func whyServer(t *testing.T) *ui.Server {
	t.Helper()
	buckets, objs := datatest.RecommendedWorld(t, time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC))
	c := fake.NewClientBuilder().WithScheme(ui.FixtureScheme()).WithObjects(objs...).
		WithStatusSubresource(&catalogv1.PlexCollection{}).Build()
	ns := datatest.WorldNamespace
	return ui.NewServer(t.Context(), ui.Options{
		Actions: acts(t, c, ns), Namespace: ns,
		Data: datatest.Serve(t, c, datatest.Options{Namespace: ns, Origin: "ui", Recommend: buckets}),
	})
}

// The page says, for each person, why each title is on each row: the reason
// first, then the basis in words, and never the account id.
func TestTheWhyPageExplainsEachPick(t *testing.T) {
	srv := whyServer(t)
	rec := get(t, srv, "/library/collections/media/"+datatest.WorldTop+"/why")
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	for _, want := range []string{
		"alice", "Top picks", "Up next", "Something different",
		"Collateral (2004)",
		"A night-time Los Angeles thriller in Heat&#39;s mould.",
		"Because: Heat (rated 9) · pool: neo-noir · note: prefers slow burns",
		"pool: Heat, Alien",
		"Shares: the slow build of dread", "Differs: a woman at its centre, and a desert",
		"on the row since 17 Dec 2026 · chosen from the titles laid out for the model",
		"on the row since 17 Dec 2026 · chosen from the row&#39;s candidates",
		"prefers slow burns", "firm, 3 hits",
		"Recent turns", "update", "+2 -1", "3400",
		"Wants", "12 titles the server lacks", "Wanted 00 (2020)", "Heat, Alien",
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, "Wanted 10", "the first ten wants")
	assert.NotContains(t, body, strconv.FormatInt(datatest.WorldAccount, 10), "an account id is never on the page")
	assert.Contains(t, body, `href="/library/collections/media/`+datatest.WorldTop+`/edit"`, "back to the editor")

	// The page of a row is its Top picks'.
	row := get(t, srv, "/library/collections/media/"+datatest.WorldNext+"/why")
	require.Equal(t, http.StatusOK, row.Code)
	assert.Contains(t, row.Body.String(), "Collateral (2004)")
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/media/nope/why").Code)
	assert.Equal(t, http.StatusNotFound, get(t, srv, "/library/collections/elsewhere/"+datatest.WorldTop+"/why").Code)
}

// A collection nobody recommends has a page that says so.
func TestTheWhyPageOfAPlainCollectionSaysThereIsNothingToExplain(t *testing.T) {
	rec := get(t, whyServer(t), "/library/collections/media/"+datatest.WorldPlain+"/why")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "not chosen by the recommender")
}

// The editor of a recommended collection, and of each row made beside it,
// links to the page; a plain collection's does not.
func TestTheEditorLinksToWhyOnlyForARecommendedCollection(t *testing.T) {
	srv := whyServer(t)
	for _, name := range []string{datatest.WorldTop, datatest.WorldNext} {
		body := get(t, srv, "/library/collections/media/"+name+"/edit").Body.String()
		assert.Contains(t, body, `href="/library/collections/media/`+name+`/why"`, name)
		assert.Contains(t, body, "Why these titles", name)
	}
	assert.NotContains(t, get(t, srv, "/library/collections/media/"+datatest.WorldPlain+"/edit").Body.String(), "/why")
}

// WHY_PAGE_DIR, when set, is where the page is written for a look in a
// browser, beside the built stylesheet.
func TestTheWhyPageIsWrittenForTheBrowserCheck(t *testing.T) {
	dir := os.Getenv("WHY_PAGE_DIR")
	if dir == "" {
		t.Skip("WHY_PAGE_DIR is not set")
	}
	rec := get(t, whyServer(t), "/library/collections/media/"+datatest.WorldTop+"/why")
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "why.html"), rec.Body.Bytes(), 0o644))
}
