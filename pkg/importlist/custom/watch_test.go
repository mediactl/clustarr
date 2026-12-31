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

package custom_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/custom"
)

func TestAWatchSeesAFeedChangeByWhateverTheFeedOffers(t *testing.T) {
	for _, header := range []string{"ETag", "Last-Modified", ""} {
		t.Run("validator "+header, func(t *testing.T) {
			feed, status, whole := "one", http.StatusOK, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				asked := map[string]string{"ETag": "If-None-Match", "Last-Modified": "If-Modified-Since"}[header]
				switch {
				case status != http.StatusOK:
					w.WriteHeader(status)
				case header != "" && r.Header.Get(asked) == feed:
					w.WriteHeader(http.StatusNotModified)
				default:
					whole++
					if header != "" {
						w.Header().Set(header, feed)
					}
					_, _ = w.Write([]byte("[" + feed + "]"))
				}
			}))
			t.Cleanup(srv.Close)
			w := custom.NewWatch(importlist.CustomConfig{URL: srv.URL})
			look := func() string {
				t.Helper()
				d, err := w.Look(t.Context())
				require.NoError(t, err)
				require.NotEmpty(t, d)
				return d
			}
			first := look()
			assert.Equal(t, first, look())
			assert.Equal(t, first, look())
			if header != "" {
				assert.Equal(t, 1, whole, "an unchanged feed is not sent again")
			}
			feed = "two"
			second := look()
			assert.NotEqual(t, first, second)

			status = http.StatusTooManyRequests
			d, err := w.Look(t.Context())
			require.Error(t, err)
			assert.Empty(t, d)
			status = http.StatusOK
			assert.Equal(t, second, look())
		})
	}
}

func TestIsPlexFeed(t *testing.T) {
	assert.True(t, custom.IsPlexFeed("https://rss.plex.tv/0b1c"))
	assert.False(t, custom.IsPlexFeed("https://mdblist.com/lists/a/b/json?x=rss.plex.tv"))
	assert.False(t, custom.IsPlexFeed("://"))
}
