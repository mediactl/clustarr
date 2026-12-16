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

package listenbrainz_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/mediactl/clustarr/pkg/metadata"
	"github.com/mediactl/clustarr/pkg/metadata/clients/listenbrainz"
)

const (
	fixture   = "../../../../test/data/metadata/listenbrainz/similar_radiohead.json"
	radiohead = "a74b1b7f-71a5-4011-9441-d0b5e4122711"
)

// serve answers like labs.api.listenbrainz.org, recorded for Radiohead on
// 2026-12-16, and keeps the last request it saw.
func serve(t *testing.T, status int, body []byte) (*listenbrainz.Client, *http.Request) {
	t.Helper()
	seen := &http.Request{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = *r.Clone(context.Background())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return listenbrainz.New(listenbrainz.Config{HTTPClient: srv.Client(), BaseURL: srv.URL, Limiter: rate.NewLimiter(rate.Inf, 1), UserAgent: "clustarr-test"}), seen
}

func TestSimilarArtistsMapsTheRecordedAnswer(t *testing.T) {
	body, err := os.ReadFile(fixture)
	require.NoError(t, err)
	c, req := serve(t, http.StatusOK, body)

	refs, err := c.SimilarArtists(context.Background(), radiohead)

	require.NoError(t, err)
	assert.Equal(t, "/similar-artists/json", req.URL.Path)
	assert.Equal(t, radiohead, req.URL.Query().Get("artist_mbids"))
	assert.Equal(t, listenbrainz.Algorithm, req.URL.Query().Get("algorithm"))
	assert.Equal(t, "clustarr-test", req.Header.Get("User-Agent"))
	require.Len(t, refs, listenbrainz.MaxResults, "the answer has 100; the client keeps the best 20")
	assert.Equal(t, metadata.SimilarRef{Title: "Nirvana", IDs: metadata.ExternalIDs{metadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}}, refs[0], "best first")
	for _, r := range refs {
		assert.NotEmpty(t, r.IDs[metadata.KeyMBArtist])
		assert.NotEqual(t, radiohead, r.IDs[metadata.KeyMBArtist])
	}
}

func TestSimilarArtistsSkipsWhatCannotBeRecommended(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []metadata.SimilarRef
	}{
		{"no mbid", `[{"artist_mbid":"","name":"Nobody"}]`, []metadata.SimilarRef{}},
		{"no name", `[{"artist_mbid":"5b11f4ce-a62d-471e-81fc-a69a8278c7da","name":" "}]`, []metadata.SimilarRef{}},
		{"the artist itself", `[{"artist_mbid":"A74B1B7F-71A5-4011-9441-D0B5E4122711","name":"Radiohead"}]`, []metadata.SimilarRef{}},
		{"unknown artist", `[]`, []metadata.SimilarRef{}},
		{"kept, mbid lower-cased", `[{"artist_mbid":"5B11F4CE-A62D-471E-81FC-A69A8278C7DA","name":" Nirvana "}]`, []metadata.SimilarRef{
			{Title: "Nirvana", IDs: metadata.ExternalIDs{metadata.KeyMBArtist: "5b11f4ce-a62d-471e-81fc-a69a8278c7da"}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := serve(t, http.StatusOK, []byte(tt.body))
			got, err := c.SimilarArtists(context.Background(), radiohead)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestSimilarArtistsMapsErrorsOntoTheSentinels(t *testing.T) {
	c, _ := serve(t, http.StatusNotFound, []byte(`{}`))
	_, err := c.SimilarArtists(context.Background(), radiohead)
	require.ErrorIs(t, err, metadata.ErrNotFound)

	c, _ = serve(t, http.StatusOK, []byte(`not json`))
	_, err = c.SimilarArtists(context.Background(), radiohead)
	require.ErrorIs(t, err, metadata.ErrDecode)

	c, _ = serve(t, http.StatusOK, []byte(`[]`))
	_, err = c.SimilarArtists(context.Background(), " ")
	require.ErrorIs(t, err, metadata.ErrNotFound, "no id, no request")
}
