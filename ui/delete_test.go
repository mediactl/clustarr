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
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/ui"
	"github.com/mediactl/clustarr/ui/views"
)

// deleteServer is a ui whose data service holds item.
func deleteServer(t *testing.T, item client.Object) *ui.Server {
	t.Helper()
	return ui.NewServer(t.Context(), libraryOpts(t, "default", item))
}

// Every container's page offers Delete, and the exclusion box wherever
// catalogv1.ExclusionKindFor names a kind: an Artist and an Author too since
// the root scan creates both from their folders (the 2026-11-10 non-video
// design's D16). The Album, whose box is withheld, is album_test.go's.
func TestEveryItemPageOffersDelete(t *testing.T) {
	for _, tc := range []struct {
		kind    mediakind.Kind
		item    client.Object
		exclude bool
	}{
		{mediakind.Movie, libMovie("default", "x", "X", 0, nil), true},
		{mediakind.Series, libSeries("default", "x", "X", 0, nil), true},
		{mediakind.Artist, libArtist("default", "x", "X", nil), true},
		{mediakind.Author, libAuthor("default", "x", "X", nil), true},
	} {
		item := tc.item
		body := detailPage(t, deleteServer(t, item), "/library/default/"+string(tc.kind)+"/x")
		requireTag(t, body, `data-action="delete"`)
		requireTag(t, body, `action="/library/default/`+string(tc.kind)+`/x/delete"`)
		requireTag(t, body, `name="files"`, `value="true"`)
		if tc.exclude {
			requireTag(t, body, `name="exclude"`, `value="true"`)
		} else {
			require.NotContains(t, body, `name="exclude"`, tc.kind)
		}
	}
}

func TestAPendingDeleteReadsDeletingAndAFailedOneOffersRetry(t *testing.T) {
	item := libMovie("default", "heat", "Heat", 0, nil)
	withDeleteRequest(item, catalogv1.DeleteFiles, "", false)
	body := detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	require.Contains(t, section(t, body, `data-fact="status"`), "Deleting")

	withDeleteRequest(item, catalogv1.DeleteFiles, "folder also holds media file ronin-file", true)
	body = detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	require.Contains(t, section(t, body, `data-fact="status"`), "Delete failed: folder also holds media file ronin-file")
	requireTag(t, body, `data-action="delete-retry"`)
}

// A scanned movie's files can sit in another folder than its resolved
// path; the dialog names that folder too, since import removes it.
func TestDeleteDialogNamesTheFilesFolderWhenItDiffers(t *testing.T) {
	d := views.Detail{Path: "/data/media/movies/Heat (1995)", Files: []views.FileRow{
		{Path: "/data/media/movies/Heat.1995.1080p/Heat.mkv"},
	}}
	require.Equal(t, "/data/media/movies/Heat.1995.1080p", views.FilesFolder(d))
	d.Files[0].Path = "/data/media/movies/Heat (1995)/Heat.mkv"
	require.Empty(t, views.FilesFolder(d), "the same folder is named once")
	d.Files = append(d.Files, views.FileRow{Path: "/data/media/movies/Other/x.mkv"})
	require.Empty(t, views.FilesFolder(d), "files in several folders name none")
}

// A page on another site cannot post the ui's actions -- a delete with
// files is permanent (final review, finding 3). Same-origin browser posts
// and non-browser clients still reach the handler.
func TestTheUIRefusesCrossSitePosts(t *testing.T) {
	srv := deleteServer(t, libMovie("default", "heat", "Heat", 0, nil))
	send := func(site string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/library/default/movie/heat/delete", strings.NewReader("files=true"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		srv.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	require.Equal(t, http.StatusForbidden, send("cross-site"))
	require.NotEqual(t, http.StatusForbidden, send("same-origin"))
	require.NotEqual(t, http.StatusForbidden, send(""))
}

// A pending or failed delete can be cancelled from the page.
func TestAPendingOrFailedDeleteCanBeCancelled(t *testing.T) {
	item := libMovie("default", "heat", "Heat", 0, nil)
	withDeleteRequest(item, catalogv1.DeleteFiles, "", false)
	body := detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	requireTag(t, body, `data-action="delete-cancel"`)
	requireTag(t, body, `action="/library/default/movie/heat/delete/cancel"`)
	withDeleteRequest(item, catalogv1.DeleteFiles, "refused", false)
	body = detailPage(t, deleteServer(t, item), "/library/default/movie/heat")
	requireTag(t, body, `data-action="delete-cancel"`)
}
