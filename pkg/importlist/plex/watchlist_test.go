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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
)

func TestFetchPagesUntilAShortPage(t *testing.T) {
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		assert.Equal(t, "/library/sections/watchlist/all", r.URL.Path)
		assert.Equal(t, "tok", r.URL.Query().Get("X-Plex-Token"))
		assert.Equal(t, "1", r.URL.Query().Get("type"))
		start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
		fixture := "../../../test/data/importlist/plex/watchlist_page1.json"
		if start != 0 {
			fixture = "../../../test/data/importlist/plex/watchlist_page2.json"
		}
		b, err := os.ReadFile(fixture)
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	w, err := plex.New("plex-watchlist", commonv1.MediaKindMovie, "tok", "client-1", plex.WithBaseURL(srv.URL), plex.WithPageSize(2))
	require.NoError(t, err)

	items, err := w.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 3)
	assert.Equal(t, "Dune", items[0].Title)
	assert.Equal(t, "tt1160419", items[0].ExternalIDs.IMDb)
	assert.Equal(t, "438631", items[0].ExternalIDs.TMDB)
	assert.Equal(t, 2, requests) // stops once a page comes back shorter than the page size
}

func TestFetchSeriesUsesTypeFilter2(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "2", r.URL.Query().Get("type"))
		b, err := os.ReadFile("../../../test/data/importlist/plex/watchlist_series_page1.json")
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	w, err := plex.New("plex-watchlist-series", commonv1.MediaKindSeries, "tok", "client-1", plex.WithBaseURL(srv.URL))
	require.NoError(t, err)

	items, err := w.Fetch(t.Context())
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "Breaking Bad", items[0].Title)
	assert.Equal(t, "tt0903747", items[0].ExternalIDs.IMDb)
	assert.Equal(t, "81189", items[0].ExternalIDs.TVDB)
}

func TestFetchUnexpectedStatusReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	w, err := plex.New("plex-watchlist", commonv1.MediaKindMovie, "tok", "client-1", plex.WithBaseURL(srv.URL))
	require.NoError(t, err)

	items, err := w.Fetch(t.Context())
	require.Error(t, err)
	assert.Nil(t, items)
	assert.Contains(t, err.Error(), "500")
}

// The token travels as ?X-Plex-Token=, and http.Client.Do's *url.Error
// quotes the whole URL; a transport failure reaches ImportList status and
// the logs, so it must not carry the token -- while a deadline still reads
// as one.
func TestFetchTransportErrorCarriesNoToken(t *testing.T) {
	const token = "s3cret-plex-token"
	refused := httptest.NewServer(http.NotFoundHandler())
	refused.Close()
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer hang.Close()

	for name, base := range map[string]string{"refused": refused.URL, "deadline": hang.URL} {
		t.Run(name, func(t *testing.T) {
			w, err := plex.New("plex-watchlist", commonv1.MediaKindMovie, token, "client-1", plex.WithBaseURL(base))
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			_, err = w.Fetch(ctx)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), token)
			var ue *url.Error
			assert.ErrorAs(t, err, &ue)
			if name == "deadline" {
				assert.ErrorIs(t, err, context.DeadlineExceeded)
			}
		})
	}
}

// Plex Discover answers XML unless the request accepts JSON: without the
// header every sync failed with "decode: invalid character '<'"
// (kind-cluster-plex's watchlist lists, 2026-10-06; the live service sends
// <MediaContainer> to a bare request and the JSON fixture's shape to one
// carrying Accept: application/json).
func TestFetchAsksForJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><MediaContainer size="0"></MediaContainer>`))
			return
		}
		b, err := os.ReadFile("../../../test/data/importlist/plex/watchlist_series_page1.json")
		require.NoError(t, err)
		_, _ = w.Write(b)
	}))
	defer srv.Close()

	w, err := plex.New("plex-watchlist", commonv1.MediaKindSeries, "tok", "", plex.WithBaseURL(srv.URL))
	require.NoError(t, err)
	items, err := w.Fetch(t.Context())
	require.NoError(t, err)
	assert.NotEmpty(t, items)
}

func TestWithOwnNameNamesTheTokensAccountOnEveryItem(t *testing.T) {
	tests := []struct {
		name  string
		user  string
		who   []string
		other bool
	}{
		{name: "the username", user: `{"id":1,"username":"robin","title":"Robin R."}`, who: []string{"robin"}},
		{name: "the shown name when there is no username", user: `{"id":2,"username":"","title":" Jo "}`, who: []string{"Jo"}},
		{name: "without the option, nobody", user: `{"id":1,"username":"robin"}`, who: nil, other: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userAsked := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v2/user" {
					userAsked++
					assert.Equal(t, "tok", r.Header.Get("X-Plex-Token"))
					_, _ = w.Write([]byte(tt.user))
					return
				}
				start, _ := strconv.Atoi(r.URL.Query().Get("X-Plex-Container-Start"))
				fixture := "../../../test/data/importlist/plex/watchlist_page1.json"
				if start != 0 {
					fixture = "../../../test/data/importlist/plex/watchlist_page2.json"
				}
				b, err := os.ReadFile(fixture)
				assert.NoError(t, err)
				_, _ = w.Write(b)
			}))
			defer srv.Close()
			opts := []plex.Option{plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL), plex.WithPageSize(2)}
			if !tt.other {
				opts = append(opts, plex.WithOwnName())
			}
			w, err := plex.New("plex-watchlist", commonv1.MediaKindMovie, "tok", "client-1", opts...)
			require.NoError(t, err)
			items, err := w.Fetch(t.Context())
			require.NoError(t, err)
			require.Len(t, items, 3, "both pages")
			for _, it := range items {
				assert.Equal(t, tt.who, it.RequestedBy, it.Title)
			}
			if tt.other {
				assert.Zero(t, userAsked)
			} else {
				assert.Equal(t, 1, userAsked, "the account is asked once a Fetch, not a page")
			}
		})
	}
}

func TestWithOwnNameFailsTheFetchWhenTheAccountIsNotRead(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/user" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		t.Error("the watchlist was asked for although the account was not read")
	}))
	defer srv.Close()
	w, err := plex.New("plex-watchlist", commonv1.MediaKindMovie, "tok", "client-1", plex.WithBaseURL(srv.URL), plex.WithTVBaseURL(srv.URL), plex.WithOwnName())
	require.NoError(t, err)
	items, err := w.Fetch(t.Context())
	require.Error(t, err)
	assert.Nil(t, items)
	assert.NotContains(t, err.Error(), "tok")
}
