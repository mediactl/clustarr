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

package plexpush_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plexpush"
)

// page is a page as cluster-plex's activity route encodes it (its
// pkg/plex/activity/feed.Page), field for field.
const page = `{"cursor":"v1063.s29656955.4211","more":true,
"views":[{"id":1063,"account":1,"guid":"plex://episode/5d9c","type":"episode","show":"plex://show/5d9b","season":2,"episode":7,"viewedAt":1797400000},
         {"id":1062,"account":916759639,"guid":"plex://movie/5d77/edition/Theatrical","type":"movie","season":-1,"episode":-1,"viewedAt":1797300000,"marked":true}],
"settings":[{"account":916759639,"guid":"plex://movie/5d77","type":"movie","season":-1,"episode":-1,"rating":9,"ratedAt":1797300100,
             "viewOffset":600000,"duration":7200000,"viewCount":1,"lastViewedAt":1797300000,"changedAt":29656955}],
"shows":[{"guid":"plex://show/5d9b","seasons":[{"season":0,"episodes":2},{"season":1,"episodes":10,"addedAt":1790600000}]}]}`

func TestActivityAsksForThePageAfterACursorAndReadsIt(t *testing.T) {
	var asked []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r)
		_, _ = io.WriteString(w, page)
	}))
	defer srv.Close()
	c := &plexpush.Client{BaseURL: srv.URL + "/", Token: func(context.Context) (string, error) { return "secret", nil }}

	got, err := c.Activity(t.Context(), "v1.s2.3", 916759639, 250)
	require.NoError(t, err)
	require.Len(t, asked, 1)
	r := asked[0]
	assert.Equal(t, http.MethodGet, r.Method)
	assert.Equal(t, plexpush.ActivityPath, r.URL.Path)
	assert.Equal(t, "secret", r.Header.Get("X-Plex-Token"))
	assert.Equal(t, "v1.s2.3", r.URL.Query().Get("after"))
	assert.Equal(t, "916759639", r.URL.Query().Get("account"))
	assert.Equal(t, "250", r.URL.Query().Get("limit"))

	nine := 9.0
	assert.Equal(t, plexpush.ActivityPage{
		Cursor: "v1063.s29656955.4211", More: true,
		Views: []plexpush.ActivityView{
			{ID: 1063, Account: 1, GUID: "plex://episode/5d9c", Type: plexpush.ActivityTypeEpisode, Show: "plex://show/5d9b", Season: 2, Episode: 7, ViewedAt: 1797400000},
			{ID: 1062, Account: 916759639, GUID: "plex://movie/5d77/edition/Theatrical", Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1, ViewedAt: 1797300000, Marked: true},
		},
		Settings: []plexpush.ActivitySetting{{
			Account: 916759639, GUID: "plex://movie/5d77", Type: plexpush.ActivityTypeMovie, Season: -1, Episode: -1,
			Rating: &nine, RatedAt: 1797300100, ViewOffset: 600000, Duration: 7200000, ViewCount: 1, LastViewedAt: 1797300000, ChangedAt: 29656955,
		}},
		Shows: []plexpush.ActivityShow{{GUID: "plex://show/5d9b", Seasons: []plexpush.ActivitySeason{{Season: 0, Episodes: 2}, {Season: 1, Episodes: 10, AddedAt: 1790600000}}}},
	}, got)

	// The start, for everyone, at the route's own limit: nothing is sent.
	_, err = c.Activity(t.Context(), "", 0, 0)
	require.NoError(t, err)
	assert.Empty(t, asked[1].URL.RawQuery)

	// More than the route answers is asked for as the most it does.
	_, err = c.Activity(t.Context(), "", 0, 1_000_000)
	require.NoError(t, err)
	assert.Equal(t, "5000", asked[2].URL.Query().Get("limit"))
}

func TestActivityNamesWhatWentWrong(t *testing.T) {
	tests := []struct {
		name   string
		status int
		want   error
	}{
		{"a token the receiver refuses", http.StatusUnauthorized, plexpush.ErrUnauthorized},
		{"a cursor it cannot read", http.StatusBadRequest, plexpush.ErrRejected},
		{"no library database", http.StatusServiceUnavailable, plexpush.ErrUnavailable},
		{"a receiver from before the route", http.StatusNotFound, plexpush.ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "no", tt.status)
			}))
			defer srv.Close()
			c := &plexpush.Client{BaseURL: srv.URL, Token: func(context.Context) (string, error) { return "secret", nil }}
			_, err := c.Activity(t.Context(), "", 0, 0)
			require.ErrorIs(t, err, tt.want)
		})
	}
}
