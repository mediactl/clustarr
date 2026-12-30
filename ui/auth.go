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
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/auth"
	plexauth "github.com/mediactl/clustarr/pkg/auth/plex"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// Signing in with Plex (docs/superpowers/specs/2026-12-15-plex-sign-in-and-opds-design.md
// §2): under --auth-mode=plex every request is classed by its path, and a
// class that is not open needs a session cookie, or, for /opds, an OPDS
// app password. Who may do what is the data service's Authorize; the ui
// keeps nothing but the signed cookie it hands the browser.

// pinTTL is how long a sign-in at plex.tv may take.
const pinTTL = 15 * time.Minute

// staleGrace is how long past its last check a session is still honoured
// while the data service cannot be asked.
const staleGrace = time.Hour

// pinPurpose is the sign-in cookie's signing purpose.
const pinPurpose = "pin"

// access is what a request needs.
type access int

const (
	// accessOpen: served to everyone (health, static files, invite links,
	// the Plex provider, artwork, the sign-in itself).
	accessOpen access = iota
	// accessOPDS: a reader or an admin, by session or app password.
	accessOPDS
	// accessSignedIn: anyone signed in (their account page, which is one of
	// Settings' pages).
	accessSignedIn
	// accessAdmin: an admin's session.
	accessAdmin
)

// openPrefixes are the paths served without a sign-in.
var openPrefixes = []string{
	"/static/", "/launch/", "/join/", "/art/", "/auth/",
}

// openPaths are the exact paths served without a sign-in.
var openPaths = map[string]bool{
	"/healthz": true, "/readyz": true, "/manifest.webmanifest": true, "/sw.js": true, "/offline": true,
}

// plexPages are the Users pages under /plex/, which are the ui's own; every
// other path under /plex/ is the Plex provider, which PMS calls without
// credentials.
var plexPages = []string{"/plex/users", "/plex/invites", "/plex/share"}

// accessFor classes a request path.
func accessFor(path string) access {
	switch {
	case openPaths[path]:
		return accessOpen
	case path == "/opds" || strings.HasPrefix(path, "/opds/"):
		return accessOPDS
	case path == views.AccountPath || strings.HasPrefix(path, views.AccountPath+"/"):
		return accessSignedIn
	}
	for _, p := range openPrefixes {
		if strings.HasPrefix(path, p) {
			return accessOpen
		}
	}
	if strings.HasPrefix(path, "/plex/") {
		for _, p := range plexPages {
			if path == p || strings.HasPrefix(path, p+"/") {
				return accessAdmin
			}
		}
		return accessOpen
	}
	return accessAdmin
}

// signIn is the plex mode's state: the cookie codec and plex.tv's client.
type signIn struct {
	codec    *auth.Codec
	opdsKey  []byte
	plex     *plexauth.Client
	insecure bool
}

// newSignIn is nil under the anonymous mode.
func newSignIn(o Options) *signIn {
	if o.AuthMode != AuthModePlex || o.Auth == nil {
		return nil
	}
	codec, err := auth.NewCodec(o.Auth.SessionKey)
	if err != nil {
		return nil // Validate refuses a short key before the server is built
	}
	return &signIn{codec: codec, opdsKey: o.Auth.OPDSKey, plex: o.Auth.Plex, insecure: o.Auth.Insecure}
}

type principalKey struct{}

// principal is who a request is from under the plex mode.
type principal struct {
	auth.Session
	// basic is whether it came with an app password rather than a session.
	basic bool
}

// principalOf is the request's principal; false under the anonymous mode
// and on an open path.
func principalOf(ctx context.Context) (principal, bool) {
	p, ok := ctx.Value(principalKey{}).(principal)
	return p, ok
}

// roleOf is the role a Principal grants.
func roleOf(p *pb.Principal) auth.Role {
	switch p.GetRole() {
	case pb.Role_ROLE_ADMIN:
		return auth.RoleAdmin
	case pb.Role_ROLE_READER:
		return auth.RoleReader
	}
	return ""
}

// authenticate wraps the routes under the plex mode.
func (s *Server) authenticate(next http.Handler) http.Handler {
	if s.signIn == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		need := accessFor(r.URL.Path)
		if need == accessOpen {
			next.ServeHTTP(w, r)
			return
		}
		p, ok := s.sessionOf(w, r)
		if !ok && need == accessOPDS {
			p, ok = s.basicOf(r)
		}
		switch {
		case !ok && need == accessOPDS:
			w.Header().Set("WWW-Authenticate", `Basic realm="clustarr", charset="UTF-8"`)
			http.Error(w, "sign in with your Plex username and the app password your clustarr account page shows", http.StatusUnauthorized)
			return
		case !ok:
			s.askToSignIn(w, r)
			return
		case need == accessAdmin && !p.Role.Allows(auth.RoleAdmin):
			w.Header().Set("Cache-Control", "no-store")
			s.renderUsers(w, r, http.StatusForbidden, views.SignInPage(views.SignIn{
				Next: localNext(r.URL.RequestURI()), Account: true,
				Message: "Your Plex account may read books and comics over OPDS.",
			}))
			return
		case need == accessOPDS && !p.Role.Allows(auth.RoleReader):
			http.Error(w, "this account may not read over OPDS", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

// askToSignIn answers a request without a session: the sign-in page for a
// page, a redirect to it for htmx, 401 otherwise.
func (s *Server) askToSignIn(w http.ResponseWriter, r *http.Request) {
	login := "/auth/login?next=" + url.QueryEscape(localNext(r.URL.RequestURI()))
	switch {
	case r.Header.Get("Hx-Request") == "true":
		w.Header().Set("Hx-Redirect", login)
		w.WriteHeader(http.StatusUnauthorized)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		http.Redirect(w, r, login, http.StatusSeeOther)
	default:
		http.Error(w, "sign in first", http.StatusUnauthorized)
	}
}

// sessionOf reads and, when it is due, re-checks the session cookie. A
// session the data service no longer grants anything is cleared.
func (s *Server) sessionOf(w http.ResponseWriter, r *http.Request) (principal, bool) {
	c, err := r.Cookie(auth.SessionCookie)
	if err != nil {
		return principal{}, false
	}
	now := s.now()
	sess, err := s.signIn.codec.DecodeSession(c.Value, now)
	if err != nil {
		s.clearCookie(w, auth.SessionCookie, "/")
		return principal{}, false
	}
	if !sess.Stale(now, auth.RecheckEvery) {
		return principal{Session: sess}, true
	}
	p, err := s.opts.Data.Access.Authorize(r.Context(), &pb.AuthorizeRequest{PlexAccountId: sess.AccountID})
	if err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "re-check a session", "err", err)
		if now.Sub(sess.Checked) < staleGrace {
			return principal{Session: sess}, true
		}
		return principal{}, false
	}
	role := roleOf(p)
	if role == "" {
		s.clearCookie(w, auth.SessionCookie, "/")
		return principal{}, false
	}
	sess.Role, sess.Username, sess.Checked = role, p.GetUsername(), now
	s.setSession(w, sess)
	return principal{Session: sess}, true
}

// basicOf reads an OPDS reader's HTTP Basic credential: a Plex username or
// email and the account's app password.
func (s *Server) basicOf(r *http.Request) (principal, bool) {
	login, password, ok := r.BasicAuth()
	if !ok || login == "" || password == "" {
		return principal{}, false
	}
	p, err := s.opts.Data.Access.Authorize(r.Context(), &pb.AuthorizeRequest{Login: login})
	if err != nil {
		logging.FromContext(r.Context()).WarnContext(r.Context(), "authorize an OPDS reader", "err", err)
		return principal{}, false
	}
	role := roleOf(p)
	if role == "" || p.GetPlexAccountId() == 0 ||
		!auth.CheckAppPassword(s.signIn.opdsKey, p.GetPlexAccountId(), p.GetOpdsGeneration(), password) {
		return principal{}, false
	}
	now := s.now()
	return principal{AccountID: p.GetPlexAccountId(), Username: p.GetUsername(), Role: role, Issued: now, Checked: now, basic: true}, true
}

func (s *Server) setSession(w http.ResponseWriter, sess auth.Session) {
	http.SetCookie(w, &http.Cookie{
		Name: auth.SessionCookie, Value: s.signIn.codec.EncodeSession(sess, auth.SessionTTL), Path: "/",
		Expires: sess.Issued.Add(auth.SessionTTL), HttpOnly: true, Secure: !s.signIn.insecure, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter, name, path string) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: path, MaxAge: -1, HttpOnly: true, Secure: !s.signIn.insecure, SameSite: http.SameSiteLaxMode})
}

// localNext is a path to return to after signing in: a local path, never
// another site ("//host", "/\host") nor the sign-in itself.
func localNext(next string) string {
	if next == "" || next[0] != '/' || strings.HasPrefix(next, "//") || strings.HasPrefix(next, "/\\") || strings.HasPrefix(next, "/auth/") {
		return "/"
	}
	return next
}

// externalBase is the scheme and host the browser reached the ui on.
func externalBase(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// pinState is the sign-in cookie's payload.
type pinState struct {
	ID   int64  `json:"i"`
	Next string `json:"n"`
}

func (s *Server) handleSignInPage(w http.ResponseWriter, r *http.Request) {
	if s.signIn == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderUsers(w, r, http.StatusOK, views.SignInPage(views.SignIn{Next: localNext(r.URL.Query().Get("next"))}))
}

// handleSignIn starts plex.tv's sign-in: a PIN, remembered in a signed
// cookie, and the browser sent to app.plex.tv, which returns it to
// /auth/callback.
func (s *Server) handleSignIn(w http.ResponseWriter, r *http.Request) {
	if s.signIn == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	next := localNext(r.PostFormValue("next"))
	pin, err := s.signIn.plex.CreatePIN(ctx)
	if err != nil {
		logging.FromContext(ctx).ErrorContext(ctx, "start a Plex sign-in", "err", err)
		s.renderUsers(w, r, http.StatusBadGateway, views.SignInPage(views.SignIn{Next: next, Message: "plex.tv could not be reached; try again."}))
		return
	}
	b, _ := json.Marshal(pinState{ID: pin.ID, Next: next})
	http.SetCookie(w, &http.Cookie{
		Name: auth.PINCookie, Value: s.signIn.codec.Sign(pinPurpose, b, s.now().Add(pinTTL)), Path: "/auth/",
		MaxAge: int(pinTTL / time.Second), HttpOnly: true, Secure: !s.signIn.insecure, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, s.signIn.plex.AuthURL(pin, externalBase(r)+"/auth/callback"), http.StatusSeeOther)
}

// handleSignInCallback finishes it: the PIN's token gives the account, the
// data service its role, and a session cookie is set. The Plex token is
// not kept.
func (s *Server) handleSignInCallback(w http.ResponseWriter, r *http.Request) {
	if s.signIn == nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	c, err := r.Cookie(auth.PINCookie)
	var st pinState
	if err == nil {
		var b []byte
		if b, err = s.signIn.codec.Verify(pinPurpose, c.Value, s.now()); err == nil {
			err = json.Unmarshal(b, &st)
		}
	}
	if err != nil || st.ID == 0 {
		s.renderUsers(w, r, http.StatusBadRequest, views.SignInPage(views.SignIn{Message: "The sign-in took too long or was not started here; sign in again."}))
		return
	}
	token, err := s.pinToken(ctx, st.ID)
	switch {
	case errors.Is(err, plexauth.ErrPending):
		s.renderUsers(w, r, http.StatusAccepted, views.SignInPage(views.SignIn{Next: st.Next, Retry: true, Message: "Plex has not yet said you signed in."}))
		return
	case err != nil:
		logging.FromContext(ctx).WarnContext(ctx, "finish a Plex sign-in", "err", err)
		s.clearCookie(w, auth.PINCookie, "/auth/")
		s.renderUsers(w, r, http.StatusBadGateway, views.SignInPage(views.SignIn{Next: st.Next, Message: "plex.tv did not finish the sign-in; sign in again."}))
		return
	}
	acct, err := s.signIn.plex.User(ctx, token)
	if err != nil {
		logging.FromContext(ctx).WarnContext(ctx, "read a Plex account", "err", err)
		s.renderUsers(w, r, http.StatusBadGateway, views.SignInPage(views.SignIn{Next: st.Next, Message: "plex.tv did not say who you are; sign in again."}))
		return
	}
	p, err := s.opts.Data.Access.Authorize(ctx, &pb.AuthorizeRequest{PlexAccountId: acct.ID})
	if err != nil {
		logging.FromContext(ctx).ErrorContext(ctx, "authorize a Plex account", "err", err)
		s.renderUsers(w, r, http.StatusServiceUnavailable, views.SignInPage(views.SignIn{Next: st.Next, Message: "clustarr could not check the account; try again."}))
		return
	}
	s.clearCookie(w, auth.PINCookie, "/auth/")
	role := roleOf(p)
	if role == "" {
		logging.FromContext(ctx).InfoContext(ctx, "a Plex sign-in refused", "account", acct.ID, "reason", p.GetReason())
		s.renderUsers(w, r, http.StatusForbidden, views.SignInPage(views.SignIn{Next: st.Next, Refused: p.GetReason()}))
		return
	}
	now := s.now()
	s.setSession(w, auth.Session{AccountID: acct.ID, Username: acct.Username, Role: role, Issued: now, Checked: now})
	logging.FromContext(ctx).InfoContext(ctx, "signed in with Plex", "account", acct.ID, "role", string(role))
	next := st.Next
	if role != auth.RoleAdmin {
		next = views.AccountPath
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// pinToken asks plex.tv for the PIN's token a few times: the browser can
// come back a moment before plex.tv records the sign-in.
func (s *Server) pinToken(ctx context.Context, id int64) (string, error) {
	var err error
	for i := range 3 {
		var token string
		if token, err = s.signIn.plex.CheckPIN(ctx, id); !errors.Is(err, plexauth.ErrPending) {
			return token, err
		}
		if i < 2 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return "", err
}

func (s *Server) handleSignOut(w http.ResponseWriter, r *http.Request) {
	if s.signIn != nil {
		s.clearCookie(w, auth.SessionCookie, "/")
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderUsers(w, r, http.StatusOK, views.SignInPage(views.SignIn{Message: "Signed out."}))
}

// handleAccount is the account page, one of Settings' pages
// (views.SettingsAccount): who is signed in, the OPDS address and app
// password, and signing out.
func (s *Server) handleAccount(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.renderAccount(w, r, http.StatusOK, accountNote{Reset: q.Get("reset") == "1", Image: q.Get("image") == "1"})
}

// accountNote is what the account page says of the action that led to it:
// the app password was reset, the profile image was changed, or what
// failed.
type accountNote struct {
	Reset, Image bool
	Error        string
}

func (s *Server) renderAccount(w http.ResponseWriter, r *http.Request, status int, note accountNote) {
	w.Header().Set("Cache-Control", "no-store")
	who, ok := principalOf(r.Context())
	if !ok || s.signIn == nil {
		// Under anonymous nobody is signed in and Settings has no Account
		// row: this is no page, as any other path under Settings no
		// category has.
		notFound(w, r)
		return
	}
	p, err := s.opts.Data.Access.Authorize(r.Context(), &pb.AuthorizeRequest{PlexAccountId: who.AccountID})
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "read an account", "err", err)
		http.Error(w, "the account could not be read; try again", http.StatusServiceUnavailable)
		return
	}
	role := roleOf(p)
	a := views.Account{
		Username: p.GetUsername(), Title: p.GetTitle(), Admin: role == auth.RoleAdmin, Reader: role.Allows(auth.RoleReader),
		Thumb: s.searchArt.URL(p.GetThumb()), Owner: isOwner(p),
		OPDSURL: externalBase(r) + "/opds", Login: p.GetUsername(),
		Password: auth.AppPassword(s.signIn.opdsKey, p.GetPlexAccountId(), p.GetOpdsGeneration()),
		Reset:    note.Reset, ImageChanged: note.Image, Error: note.Error,
	}
	s.renderUsers(w, r, status, views.SettingsAccount(a))
}

// handleAccountReset raises the account's app password generation: every
// password handed out before stops working.
func (s *Server) handleAccountReset(w http.ResponseWriter, r *http.Request) {
	who, ok := principalOf(r.Context())
	if !ok || s.signIn == nil || who.basic {
		http.Error(w, "sign in with Plex to reset the app password", http.StatusForbidden)
		return
	}
	p, err := s.opts.Data.Access.Authorize(r.Context(), &pb.AuthorizeRequest{PlexAccountId: who.AccountID})
	if err == nil {
		err = s.opts.Actions.ResetAppPassword(r.Context(), p.GetPlexUser())
	}
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "reset an app password", "err", err)
		s.renderAccount(w, r, http.StatusServiceUnavailable, accountNote{Error: "The app password could not be reset; try again."})
		return
	}
	http.Redirect(w, r, views.AccountPath+"?reset=1", http.StatusSeeOther)
}
