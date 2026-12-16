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

package stub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/metadata"
	plexclient "github.com/mediactl/clustarr/pkg/metadata/clients/plex"
	"github.com/mediactl/clustarr/pkg/plex/sharing"
	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
	"github.com/mediactl/clustarr/test/fixtures/plex/stub"
)

func tok(context.Context) (string, error) { return sharingtest.Token, nil }

func newStub(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(stub.NewHandler(slog.New(slog.DiscardHandler)))
	t.Cleanup(srv.Close)
	return srv
}

func put(t *testing.T, url string, body any) {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, url, bytes.NewReader(b))
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNoContent, resp.StatusCode)
}

type state struct {
	Cursor        string `json:"cursor"`
	ActivityReads int    `json:"activityReads"`
	Posts         struct{ Files, Deletes, Items, Syncs int }
	Writes        []struct{ Method, Path, Body string }
}

func getState(t *testing.T, srv *httptest.Server) state {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/_stub/state", nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var s state
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&s))
	return s
}

func TestHealthz(t *testing.T) {
	srv := newStub(t)
	resp, err := http.Get(srv.URL + "/healthz")
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	assert.Equal(t, "ok", string(b))
}

func TestServerRole(t *testing.T) {
	srv := newStub(t)
	s := &sharing.Server{BaseURL: srv.URL, Token: tok}
	ctx := t.Context()

	id, err := s.Identity(ctx)
	require.NoError(t, err)
	assert.Equal(t, sharingtest.Machine, id.MachineID)

	libs, err := s.Catalog(ctx)
	require.NoError(t, err)
	assert.Len(t, libs, 3)

	for _, c := range []struct{ name, guid, want string }{
		{"movie", stub.MovieGUID(603), "Movies"},
		{"show", "plex://show/5d9c086c46115600200aa2fe", "TV"},
		{"unknown", "plex://artist/5d9c086c46115600200aa2fe", ""},
		{"not a guid", "tmdb://603", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := s.Section(ctx, c.guid)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	views, err := s.History(ctx, time.Time{}, 10)
	require.NoError(t, err)
	assert.Empty(t, views)
	watched, err := s.Watched(ctx, time.Time{}, 10)
	require.NoError(t, err)
	assert.Empty(t, watched)
	items, err := s.Items(ctx, []string{"1", "2"})
	require.NoError(t, err)
	assert.Empty(t, items)
}

func TestTVRoleListsAndRecordsWrites(t *testing.T) {
	srv := newStub(t)
	put(t, srv.URL+"/_stub/users", []sharingtest.User{{
		ID: 42, Username: "friend", Email: "f@example.com", Title: "friend",
		Shares: []sharingtest.Share{{ID: 7, Machine: sharingtest.Machine}},
	}})
	tv := &sharing.TV{BaseURL: srv.URL, Token: tok}
	users, err := tv.ListUsers(t.Context())
	require.NoError(t, err)
	require.Len(t, users, 1)
	assert.Equal(t, "friend", users[0].Username)

	sh, err := tv.Share(t.Context(), 7)
	require.NoError(t, err)
	require.NoError(t, tv.UpdateShare(t.Context(), sh, nil, true, sharing.Settings{AllowSync: true}))

	st := getState(t, srv)
	require.Len(t, st.Writes, 1)
	assert.Equal(t, http.MethodPost, st.Writes[0].Method)
	assert.Equal(t, "/api/v2/shared_servers/7", st.Writes[0].Path)
}

func TestMetadataRole(t *testing.T) {
	srv := newStub(t)
	c, err := plexclient.New(plexclient.Config{
		HTTPClient: srv.Client(), BaseURL: srv.URL, Token: "x", Limiter: rate.NewLimiter(rate.Inf, 1),
	})
	require.NoError(t, err)
	ctx := t.Context()

	got, err := c.Resolve(ctx, commonv1.MediaKindMovie, metadata.ExternalIDs{metadata.KeyTMDB: "603"})
	require.NoError(t, err)
	assert.Equal(t, "000000000000000000000"+"25b", got[metadata.KeyPlex])

	_, err = c.Resolve(ctx, commonv1.MediaKindSeries, metadata.ExternalIDs{metadata.KeyTVDB: "81189"})
	require.ErrorIs(t, err, metadata.ErrNotFound)

	require.NoError(t, c.Ping(ctx))
}

func TestActivityRole(t *testing.T) {
	srv := newStub(t)
	pc := &plexpush.Client{BaseURL: srv.URL, Token: tok}
	ctx := t.Context()
	first := getState(t, srv).Cursor

	put(t, srv.URL+"/_stub/activity", map[string]any{
		"views": []plexpush.ActivityView{
			{ID: 1, Account: 1, GUID: stub.MovieGUID(603), Type: "movie", ViewedAt: 100},
			{ID: 2, Account: 42, GUID: stub.MovieGUID(604), Type: "movie", ViewedAt: 200},
		},
		"settings": []plexpush.ActivitySetting{{Account: 42, GUID: stub.MovieGUID(604), Type: "movie"}},
		"shows":    []plexpush.ActivityShow{{GUID: "plex://show/5d9c086c46115600200aa2fe"}},
	})

	page, err := pc.Activity(ctx, "", 0, 0)
	require.NoError(t, err)
	assert.Len(t, page.Views, 2)
	assert.Len(t, page.Settings, 1)
	assert.Len(t, page.Shows, 1)
	assert.NotEmpty(t, page.Cursor)
	assert.NotEqual(t, first, page.Cursor)
	assert.False(t, page.More)

	again, err := pc.Activity(ctx, page.Cursor, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, again.Views)
	assert.Empty(t, again.Settings)
	assert.Empty(t, again.Shows)
	assert.Equal(t, page.Cursor, again.Cursor)

	mine, err := pc.Activity(ctx, "", 42, 0)
	require.NoError(t, err)
	require.Len(t, mine.Views, 1)
	assert.EqualValues(t, 42, mine.Views[0].Account)
	assert.Len(t, mine.Settings, 1)

	put(t, srv.URL+"/_stub/activity", map[string]any{})
	changed, err := pc.Activity(ctx, page.Cursor, 0, 0)
	require.NoError(t, err)
	assert.NotEqual(t, page.Cursor, changed.Cursor)

	assert.Equal(t, 4, getState(t, srv).ActivityReads)
}

func TestPostsAreCounted(t *testing.T) {
	srv := newStub(t)
	ctx := t.Context()
	pc := &plexpush.Client{BaseURL: srv.URL, Token: tok}

	_, err := pc.PutFile(ctx, "f1", plexpush.File{Path: "/x"})
	require.NoError(t, err)
	_, _, err = pc.DeleteFile(ctx, "f1")
	require.NoError(t, err)
	_, err = pc.PutItems(ctx, []plexpush.Item{{Type: plexpush.TypeMovie}})
	require.NoError(t, err)
	res, err := pc.Sync(ctx, []plexpush.SyncFile{{ID: "a"}, {ID: "b"}}, false)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Current)
	assert.Empty(t, res.Needed)

	dry := &plexpush.Client{BaseURL: srv.URL, Token: tok, DryRun: true}
	_, err = dry.PutFile(ctx, "f2", plexpush.File{Path: "/y"})
	require.NoError(t, err)
	_, err = dry.PutItems(ctx, nil)
	require.NoError(t, err)
	_, err = dry.Sync(ctx, nil, false)
	require.NoError(t, err)

	st := getState(t, srv)
	assert.Equal(t, 2, st.Posts.Files)
	assert.Equal(t, 1, st.Posts.Deletes)
	assert.Equal(t, 2, st.Posts.Items)
	assert.Equal(t, 2, st.Posts.Syncs)
}

func TestWrongTokenIsRefused(t *testing.T) {
	srv := newStub(t)
	for _, p := range []string{"/api/v1/activity", "/library/all?guid=x", "/api/v1/library/sync", "/"} {
		t.Run(p, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+p, nil)
			require.NoError(t, err)
			req.Header.Set("X-Plex-Token", "wrong")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		})
	}
}
