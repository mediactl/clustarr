/*
Copyright (C) 2026 The Clustarr Authors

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

package sharing_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// plex.tv answers a share whose movie filter is a restriction profile's,
// whose TV filter is empty and whose music filter is null, and keeps what
// an update sends.
func shareServer(t *testing.T) (*sharing.TV, *map[string]any) {
	t.Helper()
	sent := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v2/shared_servers/7" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPost {
			body, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(body, &sent); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":7,"allLibraries":true,"invited":{"home":true},"libraries":[],"sharingSettings":{`+
			`"allowSync":true,"allowTuners":2,"allowSubtitleAdmin":false,"filterAll":null,`+
			`"filterMovies":"`+profileWire+`","filterTelevision":"","filterMusic":null}}`)
	}))
	t.Cleanup(srv.Close)
	return &sharing.TV{BaseURL: srv.URL, Token: func(context.Context) (string, error) { return "t", nil }}, &sent
}

func TestAnUpdateThatAddsALabelLeavesARestrictionProfileAsPlexWroteIt(t *testing.T) {
	tv, sent := shareServer(t)
	sh, err := tv.Share(t.Context(), 7)
	require.NoError(t, err)
	require.Contains(t, sh.Settings.Movies.AllowRatings, "UK: Uc")
	require.Contains(t, sh.Settings.Movies.AllowRatings, "0+")

	want := sh.Settings
	want.Movies, _ = want.Movies.WithExcluded(0, "Clustarr-rec-1")
	want.Television, _ = want.Television.WithExcluded(0, "Clustarr-rec-1")
	require.NoError(t, tv.UpdateShare(t.Context(), sh, nil, true, want))

	set, ok := (*sent)["settings"].(map[string]any)
	require.True(t, ok, "%v", *sent)
	assert.Equal(t, profileWire+"|label!=Clustarr-rec-1", set["filterMovies"], "the ratings as they were, and the label beside them")
	assert.Equal(t, "label!=Clustarr-rec-1", set["filterTelevision"])
	music, has := set["filterMusic"]
	assert.True(t, has)
	assert.Nil(t, music, "a filter plex.tv holds as null, with nothing to put in it, goes back null")
	assert.Nil(t, set["filterAll"], "and so does a key clustarr does not hold")
	assert.EqualValues(t, 2, set["allowTuners"])
}
