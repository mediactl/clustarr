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
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const secretToken = "tok-SECRET-123"

func newClient(h http.HandlerFunc) (*Client, *httptest.Server) {
	srv := httptest.NewServer(h)
	return &Client{BaseURL: srv.URL, AppURL: "https://app.example", HTTP: srv.Client(), ClientID: "cid-1", Product: "clustarr"}, srv
}

func TestCreatePIN(t *testing.T) {
	var got *http.Request
	c, srv := newClient(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":99,"code":"ABCD"}`))
	})
	defer srv.Close()
	pin, err := c.CreatePIN(context.Background())
	require.NoError(t, err)
	require.Equal(t, PIN{ID: 99, Code: "ABCD"}, pin)
	require.Equal(t, http.MethodPost, got.Method)
	require.Equal(t, "/api/v2/pins", got.URL.Path)
	require.Equal(t, "true", got.URL.Query().Get("strong"))
	require.Equal(t, "application/json", got.Header.Get("Accept"))
	require.Equal(t, "clustarr", got.Header.Get("X-Plex-Product"))
	require.Equal(t, "cid-1", got.Header.Get("X-Plex-Client-Identifier"))
	require.Equal(t, "1", got.Header.Get("X-Plex-Version"))
	require.Empty(t, got.Header.Get("X-Plex-Token"))
}

func TestCreatePINErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"status":   {http.StatusInternalServerError, `{}`},
		"no code":  {http.StatusCreated, `{"id":1}`},
		"bad json": {http.StatusCreated, `<xml/>`},
	} {
		c, srv := newClient(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		_, err := c.CreatePIN(context.Background())
		require.Error(t, err, name)
		if tc.status != http.StatusCreated {
			require.ErrorIs(t, err, ErrStatus, name)
			require.Contains(t, err.Error(), "500")
		}
		srv.Close()
	}
}

func TestAuthURL(t *testing.T) {
	c := &Client{ClientID: "cid 1", Product: "clus tarr&co"}
	raw := c.AuthURL(PIN{ID: 7, Code: "AB+CD"}, "https://ui.example/auth/callback?pin=7&x=1")
	require.True(t, strings.HasPrefix(raw, "https://app.plex.tv/auth#?"), raw)
	u, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, "/auth", u.Path)
	require.True(t, strings.HasPrefix(u.Fragment, "?"))
	q, err := url.ParseQuery(strings.TrimPrefix(u.EscapedFragment(), "?"))
	require.NoError(t, err)
	require.Equal(t, "cid 1", q.Get("clientID"))
	require.Equal(t, "AB+CD", q.Get("code"))
	require.Equal(t, "https://ui.example/auth/callback?pin=7&x=1", q.Get("forwardUrl"))
	require.Equal(t, "clus tarr&co", q.Get("context[device][product]"))
}

func TestCheckPIN(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		token  string
		err    error
	}{
		"token":   {200, `{"id":5,"authToken":"` + secretToken + `"}`, secretToken, nil},
		"null":    {200, `{"id":5,"authToken":null}`, "", ErrPending},
		"missing": {200, `{"id":5}`, "", ErrPending},
		"empty":   {200, `{"authToken":""}`, "", ErrPending},
		"gone":    {404, `{"errors":[]}`, "", ErrPINNotFound},
		"boom":    {502, ``, "", ErrStatus},
	} {
		var path, method, accept string
		c, srv := newClient(func(w http.ResponseWriter, r *http.Request) {
			path, method, accept = r.URL.Path, r.Method, r.Header.Get("Accept")
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		tok, err := c.CheckPIN(context.Background(), 5)
		srv.Close()
		require.Equal(t, "/api/v2/pins/5", path, name)
		require.Equal(t, http.MethodGet, method, name)
		require.Equal(t, "application/json", accept, name)
		require.Equal(t, tc.token, tok, name)
		if tc.err == nil {
			require.NoError(t, err, name)
		} else {
			require.ErrorIs(t, err, tc.err, name)
		}
	}
}

func TestUser(t *testing.T) {
	var got *http.Request
	c, srv := newClient(func(w http.ResponseWriter, r *http.Request) {
		got = r
		_, _ = w.Write([]byte(`{"id":12,"uuid":"u-1","username":"ann","email":"a@x.io","title":"Ann"}`))
	})
	defer srv.Close()
	acc, err := c.User(context.Background(), secretToken)
	require.NoError(t, err)
	require.Equal(t, Account{ID: 12, UUID: "u-1", Username: "ann", Email: "a@x.io", Title: "Ann"}, acc)
	require.Equal(t, "/api/v2/user", got.URL.Path)
	require.Equal(t, secretToken, got.Header.Get("X-Plex-Token"))
	require.Equal(t, "cid-1", got.Header.Get("X-Plex-Client-Identifier"))
	require.Equal(t, "1", got.Header.Get("X-Plex-Version"))
}

func TestUserErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
		is     error
	}{
		"401":     {401, `{"errors":[{"message":"token ` + secretToken + `"}]}`, ErrUnauthorized},
		"500":     {500, `x`, ErrStatus},
		"zero id": {200, `{"id":0,"username":"x"}`, nil},
		"junk":    {200, `nope`, nil},
	} {
		c, srv := newClient(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		})
		_, err := c.User(context.Background(), secretToken)
		srv.Close()
		require.Error(t, err, name)
		if tc.is != nil {
			require.ErrorIs(t, err, tc.is, name)
		}
		require.NotContains(t, err.Error(), secretToken, name)
	}
}

func TestBodyCap(t *testing.T) {
	c, srv := newClient(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"id":1,"username":"` + strings.Repeat("a", maxBody) + `"}`))
	})
	defer srv.Close()
	_, err := c.User(context.Background(), secretToken)
	require.ErrorContains(t, err, "too large")
}

func TestTransportErrorHasNoToken(t *testing.T) {
	c, srv := newClient(func(http.ResponseWriter, *http.Request) {})
	srv.Close()
	_, err := c.User(context.Background(), secretToken)
	require.Error(t, err)
	require.NotContains(t, err.Error(), secretToken)
}
