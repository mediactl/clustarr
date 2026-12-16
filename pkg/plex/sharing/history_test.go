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

package sharing_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

func TestSectionIsTheTitleOfTheSectionHoldingAGUID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/library/all", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("guid") {
		case "plex://show/5d9c086c46115600200aa2fe":
			_, _ = w.Write([]byte(`{"MediaContainer":{"size":1,"Metadata":[{"ratingKey":"7","librarySectionTitle":"Anime"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"MediaContainer":{"size":0}}`))
		}
	}))
	defer srv.Close()
	s := &sharing.Server{BaseURL: srv.URL}

	got, err := s.Section(t.Context(), "plex://show/5d9c086c46115600200aa2fe")
	require.NoError(t, err)
	assert.Equal(t, "Anime", got)

	got, err = s.Section(t.Context(), "plex://movie/000000000000000000000000")
	require.NoError(t, err)
	assert.Empty(t, got, "no section holds it")
}
