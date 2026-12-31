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

package mdblist_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/mdblist"
)

func TestFetchFiltersByMediaType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "key123", r.URL.Query().Get("apikey"))
		b, err := os.ReadFile("../../../test/data/importlist/mdblist/items.json")
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	l, err := mdblist.New("mdblist-top", commonv1.MediaKindMovie,
		importlist.MdblistConfig{URL: srv.URL + "/lists/1/items"}, "key123")
	require.NoError(t, err)

	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "The Matrix", items[0].Title)
	assert.Equal(t, "tt0133093", items[0].ExternalIDs.IMDb)
	assert.Equal(t, "603", items[0].ExternalIDs.TMDB)
}

func TestFetchFiltersByMediaTypeSeries(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := os.ReadFile("../../../test/data/importlist/mdblist/items.json")
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	l, err := mdblist.New("mdblist-top-shows", commonv1.MediaKindSeries,
		importlist.MdblistConfig{URL: srv.URL + "/lists/1/items"}, "key123")
	require.NoError(t, err)

	items, err := l.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Breaking Bad", items[0].Title)
	assert.Equal(t, "tt0903747", items[0].ExternalIDs.IMDb)
	assert.Equal(t, "81189", items[0].ExternalIDs.TVDB)
}

// The ratings lookups spend the same key: with its day's quota out the list is
// asked for with the second, and only a 429 moves on to it.
func TestTheSecondKeyIsAskedWithOnceTheFirstIsOut(t *testing.T) {
	for name, tc := range map[string]struct {
		first, second int
		key2          string
		asked         []string
		err           string
	}{
		"the first is out":  {429, 200, "two", []string{"one", "two"}, ""},
		"both are out":      {429, 429, "two", []string{"one", "two"}, "429"},
		"no second":         {429, 200, "", []string{"one"}, "429"},
		"the first answers": {200, 200, "two", []string{"one"}, ""},
		"another failure":   {500, 200, "two", []string{"one"}, "500"},
	} {
		t.Run(name, func(t *testing.T) {
			var asked []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				key := r.URL.Query().Get("apikey")
				asked = append(asked, key)
				w.WriteHeader(map[string]int{"one": tc.first, "two": tc.second}[key])
				_, _ = w.Write([]byte("[]"))
			}))
			defer srv.Close()
			l, err := mdblist.New("l", commonv1.MediaKindSeries, importlist.MdblistConfig{URL: srv.URL}, "one", mdblist.WithSecondKey(tc.key2))
			require.NoError(t, err)
			_, err = l.Fetch(t.Context())
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
			assert.Equal(t, tc.asked, asked)
		})
	}
}

func TestFetchUnexpectedStatusReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	l, err := mdblist.New("mdblist-top", commonv1.MediaKindMovie,
		importlist.MdblistConfig{URL: srv.URL + "/lists/1/items"}, "key123")
	require.NoError(t, err)

	items, err := l.Fetch(t.Context())
	require.Error(t, err)
	assert.Nil(t, items)
	assert.Contains(t, err.Error(), "500")
}

// The API key travels as ?apikey=, and http.Client.Do's *url.Error quotes
// the whole URL; a transport failure reaches ImportList status and the
// logs, so it must not carry the key -- while a deadline still reads as one.
func TestFetchTransportErrorCarriesNoAPIKey(t *testing.T) {
	const key = "s3cret-mdblist-key"
	refused := httptest.NewServer(http.NotFoundHandler())
	refused.Close()
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hang.Close()

	for name, base := range map[string]string{"refused": refused.URL, "deadline": hang.URL} {
		t.Run(name, func(t *testing.T) {
			l, err := mdblist.New("mdblist-top", commonv1.MediaKindMovie,
				importlist.MdblistConfig{URL: base + "/lists/1/items"}, key)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			_, err = l.Fetch(ctx)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), key)
			assert.Contains(t, err.Error(), "/lists/1/items", "the list's path stays, for diagnosis")
			var ue *url.Error
			assert.ErrorAs(t, err, &ue)
			if name == "deadline" {
				assert.ErrorIs(t, err, context.DeadlineExceeded)
			}
		})
	}
}
