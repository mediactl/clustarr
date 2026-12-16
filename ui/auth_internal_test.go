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

package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"

	"github.com/mediactl/clustarr/pkg/auth"
	plexauth "github.com/mediactl/clustarr/pkg/auth/plex"
	"github.com/mediactl/clustarr/pkg/data/dataclient"
	"github.com/mediactl/clustarr/pkg/data/pb"
)

var (
	testSessionKey = []byte(strings.Repeat("s", 32))
	testOPDSKey    = []byte(strings.Repeat("o", 32))
)

// fakeAccess answers Authorize from a table of accounts.
type fakeAccess struct {
	byID    map[int64]*pb.Principal
	byLogin map[string]*pb.Principal
	asked   int
}

func (f *fakeAccess) Authorize(_ context.Context, in *pb.AuthorizeRequest, _ ...grpc.CallOption) (*pb.Principal, error) {
	f.asked++
	if p, ok := f.byID[in.GetPlexAccountId()]; ok && in.GetPlexAccountId() != 0 {
		return p, nil
	}
	if p, ok := f.byLogin[strings.ToLower(in.GetLogin())]; ok {
		return p, nil
	}
	return &pb.Principal{Reason: "a stranger"}, nil
}

func newAccess() *fakeAccess {
	admin := &pb.Principal{Role: pb.Role_ROLE_ADMIN, PlexAccountId: 1, Username: "boss", OpdsGeneration: 2}
	reader := &pb.Principal{Role: pb.Role_ROLE_READER, PlexAccountId: 2, Username: "bea", OpdsGeneration: 0, PlexUser: "ns/bea"}
	none := &pb.Principal{PlexAccountId: 3, Username: "cyd", Reason: "the user's share does not allow downloads"}
	return &fakeAccess{
		byID:    map[int64]*pb.Principal{1: admin, 2: reader, 3: none},
		byLogin: map[string]*pb.Principal{"boss": admin, "bea": reader, "cyd": none},
	}
}

func plexServer(t *testing.T, plexTV string, access *fakeAccess) *Server {
	t.Helper()
	s := NewServer(t.Context(), Options{
		AuthMode: AuthModePlex,
		Auth: &AuthOptions{
			SessionKey: testSessionKey, OPDSKey: testOPDSKey, Insecure: true,
			Plex: &plexauth.Client{BaseURL: plexTV, AppURL: "https://app.plex.example", ClientID: "test", Product: "clustarr"},
		},
		Data: &dataclient.Client{Access: access},
	})
	require.NotNil(t, s.signIn)
	return s
}

func TestAccessFor(t *testing.T) {
	for path, want := range map[string]access{
		"/healthz": accessOpen, "/static/app.css": accessOpen, "/join/abc": accessOpen, "/art/movie/u/poster": accessOpen,
		"/auth/login": accessOpen, "/plex/movies": accessOpen, "/plex/library/metadata/x": accessOpen, "/sw.js": accessOpen,
		"/plex/users": accessAdmin, "/plex/users/ns/a/edit": accessAdmin, "/plex/invites/new": accessAdmin, "/plex/share": accessAdmin,
		"/": accessAdmin, "/library/movies": accessAdmin, "/events/library/movies": accessAdmin, "/settings": accessAdmin,
		"/plex/usersx": accessOpen,
		"/opds":        accessOPDS, "/opds/comics": accessOPDS, "/opdsx": accessAdmin,
		"/settings/account": accessSignedIn, "/settings/account/password/reset": accessSignedIn,
		"/settings/accountx": accessAdmin, "/settings/rootfolders": accessAdmin, "/account": accessAdmin,
		"/recommended": accessSignedIn, "/recommended/dismiss": accessSignedIn, "/recommendedx": accessAdmin,
	} {
		assert.Equal(t, want, accessFor(path), path)
	}
}

func TestLocalNext(t *testing.T) {
	for in, want := range map[string]string{
		"": "/", "/library/movies?x=1": "/library/movies?x=1", "//evil.example/": "/", "/\\evil.example": "/",
		"https://evil.example": "/", "/auth/callback": "/", "library": "/",
	} {
		assert.Equal(t, want, localNext(in), in)
	}
}

// TestPlexModeGuardsEachClassOfPath (2026-12-15 design §2.5): every class
// of path against every kind of credential.
func TestPlexModeGuardsEachClassOfPath(t *testing.T) {
	s := plexServer(t, "http://unused.invalid", newAccess())
	now := time.Now()
	s.now = func() time.Time { return now }
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, _ := principalOf(r.Context())
		_, _ = w.Write([]byte("ok " + p.Username))
	})
	h := s.authenticate(ok)
	cookie := func(id int64, name string, role auth.Role) *http.Cookie {
		return &http.Cookie{Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(
			auth.Session{AccountID: id, Username: name, Role: role, Issued: now, Checked: now}, auth.SessionTTL)}
	}
	type cred func(r *http.Request)
	var (
		none        cred = func(*http.Request) {}
		adminCookie cred = func(r *http.Request) { r.AddCookie(cookie(1, "boss", auth.RoleAdmin)) }
		readCookie  cred = func(r *http.Request) { r.AddCookie(cookie(2, "bea", auth.RoleReader)) }
		forged      cred = func(r *http.Request) {
			c := cookie(2, "bea", auth.RoleReader)
			c.Value = strings.Replace(c.Value, "v1.", "v1.x", 1)
			r.AddCookie(c)
		}
		basicReader cred = func(r *http.Request) { r.SetBasicAuth("Bea", auth.AppPassword(testOPDSKey, 2, 0)) }
		basicAdmin  cred = func(r *http.Request) { r.SetBasicAuth("boss", auth.AppPassword(testOPDSKey, 1, 2)) }
		basicStale  cred = func(r *http.Request) { r.SetBasicAuth("boss", auth.AppPassword(testOPDSKey, 1, 1)) }
		basicOther  cred = func(r *http.Request) { r.SetBasicAuth("boss", auth.AppPassword(testOPDSKey, 2, 0)) }
		basicNone   cred = func(r *http.Request) { r.SetBasicAuth("cyd", auth.AppPassword(testOPDSKey, 3, 0)) }
	)
	for _, tc := range []struct {
		name string
		path string
		cred cred
		want int
	}{
		{"open, no credential", "/plex/movies", none, http.StatusOK},
		{"open health", "/healthz", none, http.StatusOK},
		{"a page, no credential", "/library/movies", none, http.StatusSeeOther},
		{"a page, a forged cookie", "/library/movies", forged, http.StatusSeeOther},
		{"a page, an admin", "/library/movies", adminCookie, http.StatusOK},
		{"a page, a reader", "/library/movies", readCookie, http.StatusForbidden},
		{"a Users page, a reader", "/plex/users", readCookie, http.StatusForbidden},
		{"a page, an app password is no session", "/library/movies", basicAdmin, http.StatusSeeOther},
		{"opds, no credential", "/opds", none, http.StatusUnauthorized},
		{"opds, a reader's cookie", "/opds", readCookie, http.StatusOK},
		{"opds, a reader's app password", "/opds/comics", basicReader, http.StatusOK},
		{"opds, an admin's app password", "/opds", basicAdmin, http.StatusOK},
		{"opds, a reset app password", "/opds", basicStale, http.StatusUnauthorized},
		{"opds, another account's app password", "/opds", basicOther, http.StatusUnauthorized},
		{"opds, an account without a role", "/opds", basicNone, http.StatusUnauthorized},
		{"the account page, a reader", "/settings/account", readCookie, http.StatusOK},
		{"the account page, an admin", "/settings/account", adminCookie, http.StatusOK},
		{"the account page, no credential", "/settings/account", none, http.StatusSeeOther},
		{"a Settings category, a reader", "/settings/rootfolders", readCookie, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.path, nil)
			tc.cred(r)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			assert.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want == http.StatusUnauthorized {
				assert.Contains(t, w.Header().Get("WWW-Authenticate"), "Basic")
			}
			if tc.want == http.StatusSeeOther {
				assert.Equal(t, "/auth/login?next="+url.QueryEscape(tc.path), w.Header().Get("Location"))
			}
		})
	}

	t.Run("htmx is told where to sign in", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/library/movies/list", nil)
		r.Header.Set("Hx-Request", "true")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.Equal(t, "/auth/login?next=%2Flibrary%2Fmovies%2Flist", w.Header().Get("Hx-Redirect"))
	})
}

// TestASessionIsCheckedAgain: past RecheckEvery the role is asked again; a
// role taken away ends the session, a role kept re-signs it.
func TestASessionIsCheckedAgain(t *testing.T) {
	access := newAccess()
	s := plexServer(t, "http://unused.invalid", access)
	start := time.Now()
	h := s.authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
	issue := func(id int64, role auth.Role) *http.Cookie {
		return &http.Cookie{Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(
			auth.Session{AccountID: id, Role: role, Issued: start, Checked: start}, auth.SessionTTL)}
	}
	serve := func(c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/library/movies", nil)
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	s.now = func() time.Time { return start.Add(time.Minute) }
	assert.Equal(t, http.StatusOK, serve(issue(1, auth.RoleAdmin)).Code)
	assert.Zero(t, access.asked, "a fresh session is not asked about")

	s.now = func() time.Time { return start.Add(auth.RecheckEvery + time.Minute) }
	w := serve(issue(1, auth.RoleAdmin))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, 1, access.asked)
	require.Len(t, w.Result().Cookies(), 1, "the session is re-signed")
	again, err := s.signIn.codec.DecodeSession(w.Result().Cookies()[0].Value, s.now())
	require.NoError(t, err)
	assert.Equal(t, s.now().Unix(), again.Checked.Unix())

	access.byID[1] = &pb.Principal{PlexAccountId: 1, Reason: "no longer shared"}
	w = serve(issue(1, auth.RoleAdmin))
	assert.Equal(t, http.StatusSeeOther, w.Code, "a role taken away ends the session")
	require.Len(t, w.Result().Cookies(), 1)
	assert.Negative(t, w.Result().Cookies()[0].MaxAge, "and clears its cookie")
}

// TestSignInWithPlex: the round trip, from the button to a session, with
// plex.tv faked.
func TestSignInWithPlex(t *testing.T) {
	var tokenReady bool
	plexTV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/pins":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "code": "abcd"})
		case r.URL.Path == "/api/v2/pins/77":
			var tok any
			if tokenReady {
				tok = "secret-token"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 77, "authToken": tok})
		case r.URL.Path == "/api/v2/user" && r.Header.Get("X-Plex-Token") == "secret-token":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 2, "username": "bea", "uuid": "u"})
		default:
			http.Error(w, "no", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(plexTV.Close)
	s := plexServer(t, plexTV.URL, newAccess())

	form := url.Values{"next": {"/library/books"}}
	r := httptest.NewRequest(http.MethodPost, "/auth/login", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.handleSignIn(w, r)
	require.Equal(t, http.StatusSeeOther, w.Code)
	loc, err := url.Parse(w.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "app.plex.example", loc.Host)
	assert.Contains(t, loc.EscapedFragment(), "code=abcd")
	assert.Contains(t, loc.EscapedFragment(), url.QueryEscape("http://example.com/auth/callback"))
	pin := w.Result().Cookies()[0]
	require.Equal(t, auth.PINCookie, pin.Name)

	callback := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/auth/callback", nil)
		r.AddCookie(pin)
		w := httptest.NewRecorder()
		s.handleSignInCallback(w, r)
		return w
	}
	w = callback()
	assert.Equal(t, http.StatusAccepted, w.Code, "plex.tv has not yet recorded the sign-in")
	assert.Contains(t, w.Body.String(), "Check again")

	tokenReady = true
	w = callback()
	require.Equal(t, http.StatusSeeOther, w.Code, w.Body.String())
	assert.Equal(t, "/settings/account", w.Header().Get("Location"), "a reader lands on their account")
	var sess *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == auth.SessionCookie {
			sess = c
		}
	}
	require.NotNil(t, sess)
	assert.True(t, sess.HttpOnly)
	got, err := s.signIn.codec.DecodeSession(sess.Value, time.Now())
	require.NoError(t, err)
	assert.Equal(t, auth.Session{AccountID: 2, Username: "bea", Role: auth.RoleReader, Issued: got.Issued, Checked: got.Checked}, got)
	assert.NotContains(t, sess.Value, "secret-token", "the Plex token is not kept")

	r = httptest.NewRequest(http.MethodGet, "/auth/callback", nil)
	w = httptest.NewRecorder()
	s.handleSignInCallback(w, r)
	assert.Equal(t, http.StatusBadRequest, w.Code, "no sign-in was started here")
}

// TestSettingsLeadsToTheAccount: under the plex mode Settings opens with the
// signed-in account's row, which opens the account's page under Settings as
// a category's row opens its own (a boosted link, the page swapped in
// place: until 2026-12-16 the page stood outside the shell and the row
// loaded it whole); with nobody signed in, as under anonymous, it has none.
func TestSettingsLeadsToTheAccount(t *testing.T) {
	s := NewServer(t.Context(), Options{})
	get := func(ctx context.Context) string {
		r := httptest.NewRequest(http.MethodGet, "/settings", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		s.handleSettings(w, r)
		require.Equal(t, http.StatusOK, w.Code)
		return w.Body.String()
	}

	signedIn := context.WithValue(t.Context(), principalKey{}, principal{auth.Session{AccountID: 1, Username: "boss", Role: auth.RoleAdmin}, false})
	body := get(signedIn)
	_, row, found := strings.Cut(body, "data-settings-account")
	require.True(t, found, "no account row")
	row, _, _ = strings.Cut(row, "</a>")
	assert.Contains(t, body, `data-settings-group="Account"`)
	assert.Contains(t, body, `href="/settings/account"`)
	assert.NotContains(t, row, "hx-boost", "the row is boosted as every row of Settings is")
	assert.Contains(t, row, "boss")
	assert.Less(t, strings.Index(body, "data-settings-account"), strings.Index(body, `data-settings-kind="rootfolders"`), "the account comes first")

	assert.NotContains(t, get(t.Context()), "data-settings-account")
}

// TestTheAccountPageIsASettingsPage (owner, 2026-12-16: "Move the account
// page into a settings page that mirrors other existing settings pages"):
// through the whole handler, /settings/account is an admin's page in the
// app's shell, Settings lit and one step back, its groups the platters
// Settings draws; a reader, who may open no other page, gets the same
// groups standing alone. Both show what an OPDS reader is given and post
// the reset and the sign-out as plain forms.
func TestTheAccountPageIsASettingsPage(t *testing.T) {
	s := plexServer(t, "http://unused.invalid", newAccess())
	now := time.Now()
	s.now = func() time.Time { return now }
	h := s.Handler()
	cookie := func(id int64, name string, role auth.Role) *http.Cookie {
		return &http.Cookie{Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(
			auth.Session{AccountID: id, Username: name, Role: role, Issued: now, Checked: now}, auth.SessionTTL)}
	}
	serve := func(method, path string, c *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.AddCookie(c)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	admin, reader := cookie(1, "boss", auth.RoleAdmin), cookie(2, "bea", auth.RoleReader)

	w := serve(http.MethodGet, "/settings/account", admin)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"), "a page that shows a password is never kept")
	body := w.Body.String()
	assert.Contains(t, body, `id="page-body"`, "an admin's is in the app's shell")
	assert.Contains(t, body, "<title>Account · Clustarr</title>")
	assert.Contains(t, body, `aria-label="Back to Settings"`, "one step back is Settings")
	assert.Contains(t, body, `data-account-role="admin"`)
	assert.NotContains(t, body, "data-account-recommended", "an admin's recommendations are a row of the sidebar")
	for _, want := range []string{
		`data-settings-group="Plex account"`, `data-settings-group="Reader app"`, `data-account-user="boss"`,
		"http://example.com/opds", auth.AppPassword(testOPDSKey, 1, 2),
		`action="/settings/account/password/reset"`, `data-action="reset-app-password"`,
		`action="/auth/logout"`, `data-action="sign-out"`,
	} {
		assert.Contains(t, body, want)
	}
	assert.Equal(t, 3, strings.Count(body, "data-account-value="), "the address, the username and the app password")

	w = serve(http.MethodGet, "/settings/account", reader)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	body = w.Body.String()
	assert.NotContains(t, body, `id="page-body"`, "a reader's stands alone")
	assert.NotContains(t, body, `href="/settings"`, "and leads to no page they may not open")
	assert.Contains(t, body, "data-auth")
	assert.Contains(t, body, `data-account-role="reader"`)
	assert.Contains(t, body, `data-account-recommended`)
	assert.Contains(t, body, `href="/recommended"`)
	assert.Contains(t, body, `data-settings-group="Reader app"`)
	assert.Contains(t, body, auth.AppPassword(testOPDSKey, 2, 0))
	assert.Contains(t, body, `action="/settings/account/password/reset"`)

	t.Run("a reset is posted under Settings, and a failed one is said on the page", func(t *testing.T) {
		// No data service to write through here: the reset fails, and the
		// page comes back saying so, its password the one that still works.
		w := serve(http.MethodPost, "/settings/account/password/reset", reader)
		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
		assert.Contains(t, w.Body.String(), "data-account-error")
		assert.Contains(t, w.Body.String(), auth.AppPassword(testOPDSKey, 2, 0))
		assert.NotContains(t, w.Body.String(), "data-account-reset")

		w = serve(http.MethodGet, "/settings/account?reset=1", reader)
		assert.Contains(t, w.Body.String(), "data-account-reset", "a reset one says the password is new")
	})

	t.Run("the old address is no page", func(t *testing.T) {
		assert.Equal(t, http.StatusNotFound, serve(http.MethodGet, "/account", admin).Code)
	})

	t.Run("under anonymous there is no account page", func(t *testing.T) {
		anon := NewServer(t.Context(), Options{}).Handler()
		w := httptest.NewRecorder()
		anon.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/settings/account", nil))
		assert.Equal(t, http.StatusNotFound, w.Code)
	})
}
