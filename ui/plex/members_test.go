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


package plex_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type membersPage struct {
	MediaContainer struct {
		Size     int `json:"size"`
		Metadata []struct {
			Name, Type, GUID, Title string
		} `json:"Metadata"`
	} `json:"MediaContainer"`
}

// metadataGUID reads entries key by key: an entry carries both "guid"
// and "Guid", which encoding/json would match one field to.
type metadataGUID struct {
	MediaContainer struct {
		Metadata []map[string]json.RawMessage `json:"Metadata"`
	} `json:"MediaContainer"`
}

// guidOf is the guid the provider answers Plex with for an item: what a
// member must resolve to for cluster-plex to find it in Plex.
func guidOf(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	rec := getJSON(t, h, path)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var md metadataGUID
	require.NoError(t, decodeJSON(rec.Body.Bytes(), &md))
	require.Len(t, md.MediaContainer.Metadata, 1)
	var guid string
	require.NoError(t, json.Unmarshal(md.MediaContainer.Metadata[0]["guid"], &guid))
	return guid
}

func members(t *testing.T, h http.Handler, path string) membersPage {
	t.Helper()
	rec := getJSON(t, h, path)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var p membersPage
	require.NoError(t, decodeJSON(rec.Body.Bytes(), &p))
	return p
}

// A collection's member is answered with the very guid Plex holds the
// item under, by its object's name; a name the library lacks, or one of
// the other root's kind, is left out (the recommendations design: since
// the library store cluster-plex has no Movie object to read).
func TestAMemberIsAnsweredWithTheGUIDPlexHoldsItUnder(t *testing.T) {
	for _, plexGUIDs := range []bool{true, false} {
		series, _ := fixtureSeriesAndEpisodes()
		h := collectionHandler(t, plexGUIDs, fixtureMovie(), series)

		p := members(t, h, "/plex/movies/library/members?name=skyfall-protocol&name=no-such-film&name=harborview")
		require.Equal(t, 1, p.MediaContainer.Size)
		got := p.MediaContainer.Metadata[0]
		assert.Equal(t, "skyfall-protocol", got.Name)
		assert.Equal(t, "movie", got.Type)
		assert.Equal(t, guidOf(t, h, "/plex/movies/library/metadata/"+string(movieUID)), got.GUID)

		p = members(t, h, "/plex/tv/library/members?name=harborview&name=skyfall-protocol")
		require.Equal(t, 1, p.MediaContainer.Size)
		assert.Equal(t, guidOf(t, h, "/plex/tv/library/metadata/"+string(seriesUID)), p.MediaContainer.Metadata[0].GUID)
	}
}
