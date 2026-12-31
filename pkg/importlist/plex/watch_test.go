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

package plex

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/importlist"
)

// watchCloud is plex.tv and Discover to a Watch: a Home of managed members
// by uuid, a new token at each switch, and a watchlist head by token with a
// weak ETag, as Discover answered on 2026-12-31.
type watchCloud struct {
	t        *testing.T
	members  []string
	tokens   map[string]string // token -> uuid, "" for the owner
	newest   map[string]string // uuid -> newest title's key
	down     string            // a uuid whose head answers 500
	homes    int
	switches int
	full     int // heads answered 200
	same     int // heads answered 304
}

func (c *watchCloud) serve() []Option {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/home/users", func(w http.ResponseWriter, _ *http.Request) {
		c.homes++
		users := []map[string]any{{"id": 1, "uuid": "owner", "title": "Owner", "admin": true}}
		for i, m := range c.members {
			users = append(users, map[string]any{"id": i + 2, "uuid": m, "title": strings.ToUpper(m), "restricted": true})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"users": users})
	})
	mux.HandleFunc("POST /api/v2/home/users/{uuid}/switch", func(w http.ResponseWriter, r *http.Request) {
		c.switches++
		token := fmt.Sprintf("token-%d", c.switches)
		c.tokens[token] = r.PathValue("uuid")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"uuid": r.PathValue("uuid"), "authToken": token})
	})
	mux.HandleFunc("GET /library/sections/watchlist/all", func(w http.ResponseWriter, r *http.Request) {
		assert.Empty(c.t, r.URL.Query().Get("X-Plex-Token"), "the token is in no address")
		assert.Equal(c.t, "1", r.URL.Query().Get("X-Plex-Container-Size"))
		who, ok := c.tokens[r.Header.Get("X-Plex-Token")]
		switch etag := `W/"` + who + c.newest[who] + `"`; {
		case !ok:
			w.WriteHeader(http.StatusUnauthorized)
		case c.down != "" && who == c.down:
			w.WriteHeader(http.StatusInternalServerError)
		case r.Header.Get("If-None-Match") == etag:
			c.same++
			w.WriteHeader(http.StatusNotModified)
		default:
			c.full++
			w.Header().Set("ETag", etag)
			_, _ = fmt.Fprintf(w, `{"MediaContainer":{"totalSize":1,"Metadata":[{"ratingKey":%q}]}}`, c.newest[who])
		}
	})
	srv := httptest.NewServer(mux)
	c.t.Cleanup(srv.Close)
	return []Option{WithBaseURL(srv.URL), WithTVBaseURL(srv.URL)}
}

func newWatchCloud(t *testing.T, members ...string) *watchCloud {
	t.Helper()
	return &watchCloud{t: t, members: members, tokens: map[string]string{"owner-token": ""}, newest: map[string]string{}}
}

func look(t *testing.T, w *Watch) string {
	t.Helper()
	d, err := w.Look(t.Context())
	require.NoError(t, err)
	require.NotEmpty(t, d)
	return d
}

func TestAWatchKeepsEachMembersTokenAndSeesAnyOnesChange(t *testing.T) {
	c := newWatchCloud(t, "sam", "robin")
	w := NewWatch(importlist.PlexConfig{Managed: true}, "owner-token", "", c.serve()...)

	first := look(t, w)
	assert.Equal(t, first, look(t, w))
	assert.Equal(t, first, look(t, w))
	assert.Equal(t, []int{1, 2, 2, 4}, []int{c.homes, c.switches, c.full, c.same},
		"the Home and a token for each member once; an unchanged watchlist is a 304")

	c.newest["robin"] = "a-film"
	second := look(t, w)
	assert.NotEqual(t, first, second)
	assert.Equal(t, second, look(t, w))
	assert.Equal(t, 2, c.switches)
}

func TestAWatchAsksForATokenAgainWhenDiscoverRefusesIt(t *testing.T) {
	c := newWatchCloud(t, "sam", "robin")
	w := NewWatch(importlist.PlexConfig{Managed: true}, "owner-token", "", c.serve()...)
	first := look(t, w)
	delete(c.tokens, "token-1")
	assert.Equal(t, first, look(t, w), "a new token is no change")
	assert.Equal(t, 3, c.switches, "the refused one alone is asked for again")
}

func TestAWatchFollowsTheHomesMembers(t *testing.T) {
	c := newWatchCloud(t, "sam")
	w := NewWatch(importlist.PlexConfig{Managed: true}, "owner-token", "", c.serve()...)
	now := time.Now()
	w.now = func() time.Time { return now }
	first := look(t, w)
	c.members = append(c.members, "robin")
	assert.Equal(t, first, look(t, w))
	now = now.Add(rosterEvery)
	assert.NotEqual(t, first, look(t, w))
	assert.Equal(t, 2, c.switches, "the member it had keeps its token")
}

func TestAWatchThatCannotAskAfterOneMemberGivesNoDigest(t *testing.T) {
	c := newWatchCloud(t, "sam", "robin")
	w := NewWatch(importlist.PlexConfig{Managed: true}, "owner-token", "", c.serve()...)
	first := look(t, w)
	c.down = "robin"
	d, err := w.Look(t.Context())
	require.ErrorContains(t, err, "ROBIN")
	assert.Empty(t, d)
	assert.NotContains(t, err.Error(), "token-")
	c.down = ""
	assert.Equal(t, first, look(t, w))
}

func TestAWatchOfTheTokensOwnWatchlistAsksPlexTVNothing(t *testing.T) {
	c := newWatchCloud(t, "sam")
	w := NewWatch(importlist.PlexConfig{}, "owner-token", "the-lists-client", c.serve()...)
	first := look(t, w)
	assert.Equal(t, first, look(t, w))
	c.newest[""] = "a-film"
	assert.NotEqual(t, first, look(t, w))
	assert.Zero(t, c.homes+c.switches)

	refused := NewWatch(importlist.PlexConfig{}, "another", "", w.opts.asOptions()...)
	_, err := refused.Look(t.Context())
	require.ErrorIs(t, err, errTokenRefused)
}

func (o options) asOptions() []Option { return []Option{func(to *options) { *to = o }} }
