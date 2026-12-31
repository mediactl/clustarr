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

// Package importliststub serves three of pkg/importlist's providers from
// one process: Trakt's OAuth device-code flow plus watchlist (pkg/importlist/
// trakt), the Plex Discover watchlist and the Plex Home a list of its
// managed members asks plex.tv for (pkg/importlist/plex) and an
// mdblist.com list export (pkg/importlist/mdblist). Every route and JSON
// shape below is read straight off those packages' own request-building code
// and their existing recorded fixtures under test/data/importlist/ -- see
// each provider's doc comment for the exact source read.
//
// # How a deployed import reaches it
//
// Trakt and Plex are reached through import's --trakt-base-url and
// --plex-base-url (cmd/clustarr; $CLUSTARR_TRAKT_BASE_URL and
// $CLUSTARR_PLEX_BASE_URL), which config/e2e/import-e2e-patch.yaml
// points at this Service on both import Deployments: the controller
// drives the Trakt device-code flow (Reconciler.TraktBaseURL) and the worker
// runs the syncs and the token refresh (BuildProvider's ProviderOptions), so
// both name the same host. Until task X14 neither flag existed, and
// test/e2e's scenario 9 could only create the Trakt and Plex CRs and skip.
// This fixture's own unit tests drive it with the real pkg/importlist/trakt
// and pkg/importlist/plex clients, proving the wire shapes.
//
// mdblist never needed an override: MdbList.URL (api/catalog/v1alpha1/importlist_types.go)
// is a required, fully operator-supplied URL -- pkg/importlist/mdblist.List
// GETs it verbatim -- so config/e2e can point it at this fixture directly and
// scenario 9 exercises mdblist for real, end to end.
//
// It never talks to the Internet; the e2e cluster has no egress.
package importliststub

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// pendingPollsBeforeAuthorized is how many POST /oauth/device/token calls
// for the SAME device_code answer "authorization_pending" before this stub
// answers authorized. Trakt's own interval (device_code.json: 5s) times
// this is comfortably inside a controller's requeue cadence, and a caller
// that polls at all proves the retry path -- an immediate "authorized"
// would prove nothing about DeviceAuthStatePending ever being observed.
const pendingPollsBeforeAuthorized = 2

// Server holds the recorded fixture directory every route reads from, plus
// the small amount of state the device-code flow needs across requests
// (poll counts) and the two recorded values (device_code, the authorized
// access token) parsed once at construction so the poll/watchlist handlers
// below never restate them.
type Server struct {
	recordedDir string
	logger      *slog.Logger

	deviceCodeJSON  []byte
	deviceCode      string
	authorizedJSON  []byte
	authorizedToken string

	mu    sync.Mutex
	polls map[string]int // device_code -> POST /oauth/device/token count
}

// NewHandler builds the stub. recordedDir holds test/data/importlist's three
// subdirectories (trakt, plex, mdblist), copied verbatim by
// images/Dockerfile.e2e-fixtures at image-build time; local `go run`
// callers point --recorded-dir at ../../testdata/importlist instead.
func NewHandler(recordedDir string, logger *slog.Logger) http.Handler {
	s := &Server{recordedDir: recordedDir, logger: logger, polls: map[string]int{}}
	s.loadDeviceCode()
	s.loadAuthorizedToken()

	mux := http.NewServeMux()

	// Trakt.
	mux.HandleFunc("POST /oauth/device/code", s.handleDeviceCode)
	mux.HandleFunc("POST /oauth/device/token", s.handleDeviceToken)
	mux.HandleFunc("POST /oauth/token", s.handleTokenRefresh)
	mux.HandleFunc("GET /users/{username}/watchlist/movies", s.handleTraktWatchlist("watchlist_movies.json"))
	mux.HandleFunc("GET /users/{username}/watchlist/shows", s.handleTraktWatchlist("watchlist_shows.json"))

	// Plex: Discover's watchlist, and plex.tv's Home for a list of its
	// managed members (pkg/importlist/plex.Home).
	mux.HandleFunc("GET /library/sections/watchlist/all", s.handlePlexWatchlist)
	mux.HandleFunc("GET /api/v2/user", s.handlePlexUser)
	mux.HandleFunc("GET /api/v2/home/users", s.handlePlexHome)
	mux.HandleFunc("POST /api/v2/home/users/{uuid}/switch", s.handlePlexHomeSwitch)

	// mdblist.
	mux.HandleFunc("GET /mdblist/list.json", s.handleMdblist)

	mux.HandleFunc("/", s.notFound)
	return mux
}

// serveRecorded reads relPath under s.recordedDir/provider and writes it as
// JSON, or 404s (loudly logged) when the image was built without it --
// mirroring tmdbstub.serveFile's own contract.
func (s *Server) serveRecorded(w http.ResponseWriter, provider, relPath string) {
	b, err := os.ReadFile(filepath.Join(s.recordedDir, provider, relPath))
	if err != nil {
		s.logger.Error("importliststub: recorded fixture missing", "provider", provider, "path", relPath, "error", err)
		http.Error(w, "fixture not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// loadDeviceCode reads test/data/importlist/trakt/device_code.json once at
// construction, so the poll handler below knows which device_code the
// GET .../oauth/device/code response actually promised, without restating
// it by hand and risking drift from the recorded fixture.
func (s *Server) loadDeviceCode() {
	b, err := os.ReadFile(filepath.Join(s.recordedDir, "trakt", "device_code.json"))
	if err != nil {
		s.logger.Error("importliststub: recorded device_code.json missing", "error", err)
		return
	}
	s.deviceCodeJSON = b
	var out struct {
		DeviceCode string `json:"device_code"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		s.logger.Error("importliststub: parse device_code.json", "error", err)
		return
	}
	s.deviceCode = out.DeviceCode
}

func (s *Server) loadAuthorizedToken() {
	b, err := os.ReadFile(filepath.Join(s.recordedDir, "trakt", "device_token_authorized.json"))
	if err != nil {
		s.logger.Error("importliststub: recorded device_token_authorized.json missing", "error", err)
		return
	}
	s.authorizedJSON = b
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		s.logger.Error("importliststub: parse device_token_authorized.json", "error", err)
		return
	}
	s.authorizedToken = out.AccessToken
}

// handleDeviceCode is trakt.DeviceFlow.Start's target: POST
// /oauth/device/code with {"client_id": ...}.
func (s *Server) handleDeviceCode(w http.ResponseWriter, r *http.Request) {
	if s.deviceCodeJSON == nil {
		http.Error(w, "fixture not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.deviceCodeJSON)
}

// handleDeviceToken is trakt.DeviceFlow.Poll's target: POST
// /oauth/device/token with {"code": ..., "client_id": ..., "client_secret": ...}.
// The first pendingPollsBeforeAuthorized calls for a given code answer
// HTTP 400 (authorization_pending, per Trakt's own contract -- trakt.go's
// PollStatusPending case); every later call for that same code answers 200
// with the authorized token, so a caller's retry loop is genuinely
// exercised rather than skipped by an immediate success.
func (s *Server) handleDeviceToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)

	s.mu.Lock()
	s.polls[body.Code]++
	n := s.polls[body.Code]
	s.mu.Unlock()

	if s.deviceCode == "" || body.Code != s.deviceCode {
		s.logger.Warn("importliststub: device token poll for an unknown code", "code", body.Code)
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusNotFound)
		return
	}
	if n <= pendingPollsBeforeAuthorized {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"authorization_pending","error_description":"user has not yet approved this request"}`))
		return
	}
	if s.authorizedJSON == nil {
		http.Error(w, "fixture not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(s.authorizedJSON)
}

// handleTokenRefresh is trakt.DeviceFlow.Refresh's target: POST /oauth/token,
// grant_type=refresh_token. Always succeeds with the recorded refreshed
// token -- this fixture never forces a 401 on the watchlist route, so
// nothing in this stub's own flow exercises Refresh, but it is served for
// completeness and for any caller (a unit test, a future scenario) that
// wants to drive it directly.
func (s *Server) handleTokenRefresh(w http.ResponseWriter, r *http.Request) {
	s.serveRecorded(w, "trakt", "token_refresh.json")
}

// handleTraktWatchlist requires the Authorization header carry the
// authorized access token before answering recordedFile -- an unauthorized
// or stale-token request 401s, the same shape trakt.List.Fetch's own retry
// logic (list.go: "refreshes ... and retries exactly once when the first
// request comes back 401") is built to react to.
func (s *Server) handleTraktWatchlist(recordedFile string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if s.authorizedToken == "" || got != s.authorizedToken {
			s.logger.Info("importliststub: trakt watchlist request with no valid bearer token")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		s.serveRecorded(w, "trakt", recordedFile)
	}
}

// handlePlexWatchlist is plex.Watchlist.fetchPage's target:
// GET /library/sections/watchlist/all?type=1|2&X-Plex-Token=...
// &X-Plex-Container-Start=...&X-Plex-Container-Size=.... Only "type" and
// the start offset matter here: this stub answers its whole (small) fixture
// list on the first page (start=0) and an empty MediaContainer on any later
// page, which is enough for plex.Watchlist.Fetch's own "stop once a page
// comes back shorter than requested" loop to terminate after one request.
//
// A token handlePlexHomeSwitch gave is its member's: that member's own
// recorded watchlist is answered (home_<uuid>_movies.json or _series.json),
// and an empty one for a member with no recording of the kind, as Discover
// answers a member who has watchlisted nothing.
func (s *Server) handlePlexWatchlist(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	empty := func() {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"MediaContainer":{"size":0,"totalSize":0,"Metadata":[]}}`))
	}
	if q.Get("X-Plex-Container-Start") != "" && q.Get("X-Plex-Container-Start") != "0" {
		empty()
		return
	}
	// The token is in the address or, as plex.Watch sends it, in a header.
	token := cmp.Or(q.Get("X-Plex-Token"), r.Header.Get("X-Plex-Token"))
	if uuid, ok := strings.CutPrefix(token, homeMemberTokenPrefix); ok {
		if !plexUUID.MatchString(uuid) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if uuid == personalMemberUUID {
			servePersonalWatchlist(w, q.Get("type"))
			return
		}
		file := "home_" + uuid + "_movies.json"
		if q.Get("type") == "2" {
			file = "home_" + uuid + "_series.json"
		}
		if _, err := os.Stat(filepath.Join(s.recordedDir, "plex", file)); err != nil {
			empty()
			return
		}
		s.serveRecorded(w, "plex", file)
		return
	}
	file := "watchlist_page1.json" // type=1, movie
	if q.Get("type") == "2" {
		file = "watchlist_series_page1.json"
	}
	s.serveRecorded(w, "plex", file)
}

// homeMemberTokenPrefix starts the token handlePlexHomeSwitch answers for a
// member: the rest is the member's uuid, which is how handlePlexWatchlist
// knows whose watchlist a request is for.
const homeMemberTokenPrefix = "home-member-"

// HomeMemberPIN is the PIN of every member home_users.json marks protected:
// a switch to one answers only the request whose query's pin is this.
const HomeMemberPIN = "4321"

// plexUUID is a plex.tv account uuid: sixteen hex digits.
var plexUUID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// plexRefusal answers as plex.tv refuses a v2 call (recorded 2026-12-30):
// {"errors":[{"code","message","status"}]}.
func plexRefusal(w http.ResponseWriter, status, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"code": code, "message": message, "status": status}}})
}

// plexAsked is plex.tv's own two demands of a v2 call: a client identifier
// (400, code 1000) and a token (401, code 1001). Any token is taken.
func plexAsked(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Plex-Client-Identifier") == "" {
		plexRefusal(w, http.StatusBadRequest, 1000, "X-Plex-Client-Identifier is missing")
		return false
	}
	if r.Header.Get("X-Plex-Token") == "" {
		plexRefusal(w, http.StatusUnauthorized, 1001, "User could not be authenticated")
		return false
	}
	return true
}

// handlePlexHome is sharing.TV.Home's target, GET /api/v2/home/users: the
// recorded Home of an owner, two managed members, a member with an account
// of their own and a managed member behind a PIN (home_users.json).
func (s *Server) handlePlexHome(w http.ResponseWriter, r *http.Request) {
	if !plexAsked(w, r) {
		return
	}
	if r.Header.Get("X-Plex-Token") == PersonalToken {
		servePersonalHome(w)
		return
	}
	s.serveRecorded(w, "plex", "home_users.json")
}

// handlePlexHomeSwitch is sharing.TV.SwitchHome's target,
// POST /api/v2/home/users/<uuid>/switch: 201 with the member's account and
// a token for it, 404 (code 1002) for a uuid home_users.json has no member
// of, as plex.tv answers. A member the recording marks protected is
// answered only with HomeMemberPIN in the query's pin, where a Plex app
// puts it; without it, 403 (code 1041), as other clients record plex.tv's
// answer to a missing or wrong PIN (no member of the Home this was recorded
// from had one).
func (s *Server) handlePlexHomeSwitch(w http.ResponseWriter, r *http.Request) {
	if !plexAsked(w, r) {
		return
	}
	if r.Header.Get("X-Plex-Token") == PersonalToken {
		s.switchPersonal(w, r.PathValue("uuid"))
		return
	}
	b, err := os.ReadFile(filepath.Join(s.recordedDir, "plex", "home_users.json"))
	if err != nil {
		s.logger.ErrorContext(r.Context(), "importliststub: recorded fixture missing", "provider", "plex", "path", "home_users.json", "err", err)
		http.Error(w, "fixture not found", http.StatusNotFound)
		return
	}
	var home struct {
		Users []map[string]any `json:"users"`
	}
	if err := json.Unmarshal(b, &home); err != nil {
		http.Error(w, "fixture unreadable", http.StatusInternalServerError)
		return
	}
	uuid := r.PathValue("uuid")
	for _, u := range home.Users {
		if u["uuid"] != uuid {
			continue
		}
		if u["protected"] == true && r.URL.Query().Get("pin") != HomeMemberPIN {
			plexRefusal(w, http.StatusForbidden, 1041, "Invalid PIN")
			return
		}
		u["authToken"] = homeMemberTokenPrefix + uuid
		u["home"], u["homeAdmin"] = true, u["admin"]
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(u)
		return
	}
	plexRefusal(w, http.StatusNotFound, 1002, "The requested resource or endpoint could not be found")
}

// handleMdblist is the one endpoint MdbList.URL (a required, fully
// operator-supplied spec field) can point straight at -- pkg/importlist/
// mdblist.List.Fetch GETs cfg.URL verbatim with ?apikey=...&limit=1000
// appended, and this stub ignores both, answering the same recorded list of
// mixed movie/show rows regardless.
func (s *Server) handleMdblist(w http.ResponseWriter, r *http.Request) {
	s.serveRecorded(w, "mdblist", "items.json")
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	s.logger.Warn("importliststub: unrecognised route", "method", r.Method, "path", r.URL.Path)
	http.Error(w, "no fixture for this route", http.StatusNotFound)
}
