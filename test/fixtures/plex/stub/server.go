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

// Package stub is the kind end-to-end rig's stand-in for everything
// Plex-shaped the manager and the metadata agent call when recommendations
// are on. One handler on one port plays four roles, told apart by path:
//
//   - plex.tv's sharing API (/api/...): sharingtest's fake, so the users
//     controller reads and updates shares as it does against plex.tv;
//   - the Plex server (/, /library/...): sharingtest's fake of the server
//     with the reads the recommender's feed makes added in front of it
//     (the section holding a guid, the watch history, a section's watched
//     items, an item's provider ids), which answer what the stub holds: no
//     history and no items, and a section by the guid's type;
//   - Plex's metadata service (/library/metadata/matches and a show's
//     children): a movie is known by any TMDB id and answers a Plex id
//     made of it (MovieGUID); a show is unknown to the stub and so is any
//     other guid scheme, which answer no match with 200;
//   - the Plex deployment's own API (/api/v1/...): the activity feed the
//     test sets, and the library posts, which are counted and answered as
//     cluster-plex answers them.
//
// The test steers it through /_stub/ (no token): the users, the activity
// and, read back, the cursor, the counts and the plex.tv writes.
package stub

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/mediactl/clustarr/pkg/plex/sharing/sharingtest"
	"github.com/mediactl/clustarr/pkg/plexpush"
)

// maxBody caps every request body read.
const maxBody = 8 << 20

// MovieGUID is the Plex guid the stub's metadata role answers for the movie
// with the TMDB id tmdb.
func MovieGUID(tmdb int64) string { return fmt.Sprintf("plex://movie/%024x", tmdb) }

var (
	showGUID  = regexp.MustCompile(`^plex://show/[0-9a-f]{24}$`)
	movieGUID = regexp.MustCompile(`^plex://movie/[0-9a-f]{24}$`)
)

// Roles, as logged.
const (
	roleControl  = "control"
	roleDeploy   = "plex-api"
	rolePlexTV   = "plex.tv"
	roleMetadata = "metadata"
	rolePlex     = "plex"
)

type posts struct {
	Files   int `json:"files"`
	Deletes int `json:"deletes"`
	Items   int `json:"items"`
	Syncs   int `json:"syncs"`
}

type activity struct {
	Views    []plexpush.ActivityView    `json:"views"`
	Settings []plexpush.ActivitySetting `json:"settings"`
	Shows    []plexpush.ActivityShow    `json:"shows"`
}

type server struct {
	logger *slog.Logger
	fake   *sharingtest.Fake
	tv     http.Handler
	plex   http.Handler

	mu            sync.Mutex
	act           activity
	n             int
	activityReads int
	posts         posts
}

// NewHandler builds the stub.
func NewHandler(logger *slog.Logger) http.Handler {
	f := sharingtest.Detached()
	return &server{logger: logger, fake: f, tv: f.TVHandler(), plex: f.PlexHandler(), n: 1}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	}
	p := r.URL.Path
	var role string
	var h http.HandlerFunc
	switch {
	case strings.HasPrefix(p, "/_stub/") || p == "/healthz":
		role, h = roleControl, s.control
	case strings.HasPrefix(p, "/api/v1/"):
		role, h = roleDeploy, s.deployment
	case strings.HasPrefix(p, "/api/"):
		role, h = rolePlexTV, s.tv.ServeHTTP
	case p == "/library/metadata/matches" || isChildren(p):
		role, h = roleMetadata, s.metadata
	default:
		role, h = rolePlex, s.server
	}
	s.logger.InfoContext(r.Context(), "plexstub: request", "method", r.Method, "path", p, "role", role)
	h(w, r)
}

func isChildren(p string) bool {
	rest, ok := strings.CutPrefix(p, "/library/metadata/")
	if !ok {
		return false
	}
	id, tail, ok := strings.Cut(rest, "/")
	return ok && id != "" && (tail == "children" || tail == "grandchildren")
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("X-Plex-Token") == sharingtest.Token {
		return true
	}
	http.Error(w, "unauthorized", http.StatusUnauthorized)
	return false
}

// emptyContainer is the answer of a listing that holds nothing.
func emptyContainer(w http.ResponseWriter) {
	writeJSON(w, map[string]any{"MediaContainer": map[string]any{"size": 0, "totalSize": 0, "Metadata": []any{}}})
}

// server is the Plex server's role: the stub's reads, then sharingtest's.
func (s *server) server(w http.ResponseWriter, r *http.Request) {
	if !authorized(w, r) {
		return
	}
	p := r.URL.Path
	switch {
	case p == "/library/all":
		s.sectionOf(w, r.URL.Query().Get("guid"))
	case p == "/status/sessions/history/all":
		emptyContainer(w)
	case strings.HasPrefix(p, "/library/sections/") && strings.HasSuffix(p, "/all"):
		emptyContainer(w)
	case strings.HasPrefix(p, "/library/metadata/"):
		emptyContainer(w)
	default:
		s.plex.ServeHTTP(w, r)
	}
}

// sectionOf answers the one item holding guid, in the section of its type.
func (s *server) sectionOf(w http.ResponseWriter, guid string) {
	rows := []any{}
	switch {
	case movieGUID.MatchString(guid):
		rows = append(rows, map[string]any{"guid": guid, "type": "movie", "librarySectionTitle": "Movies"})
	case showGUID.MatchString(guid):
		rows = append(rows, map[string]any{"guid": guid, "type": "show", "librarySectionTitle": "TV"})
	}
	writeJSON(w, map[string]any{"MediaContainer": map[string]any{"size": len(rows), "Metadata": rows}})
}

// metadata is Plex's metadata service. A show, like any guid that is not
// a movie's tmdb one, is unknown: 200 with no Metadata.
func (s *server) metadata(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/library/metadata/matches" {
		emptyContainer(w)
		return
	}
	q := r.URL.Query()
	rows := []any{}
	if n, ok := tmdbOf(q.Get("guid")); ok && q.Get("type") == "1" {
		rows = append(rows, map[string]any{
			"guid": MovieGUID(n), "type": "movie",
			"Guid": []map[string]string{{"id": "tmdb://" + strconv.FormatInt(n, 10)}},
		})
	}
	writeJSON(w, map[string]any{"MediaContainer": map[string]any{"size": len(rows), "totalSize": len(rows), "Metadata": rows}})
}

func tmdbOf(guid string) (int64, bool) {
	v, ok := strings.CutPrefix(guid, "tmdb://")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(v, 10, 64)
	return n, err == nil && n >= 0
}

// deployment is the Plex deployment's own API.
func (s *server) deployment(w http.ResponseWriter, r *http.Request) {
	if !authorized(w, r) {
		return
	}
	p, q := r.URL.Path, r.URL.Query()
	dry := q.Get("dryRun") == "true"
	with := func(m map[string]any) map[string]any {
		if dry {
			m["dryRun"] = true
		}
		return m
	}
	switch {
	case r.Method == http.MethodGet && p == plexpush.ActivityPath:
		s.activity(w, q.Get("after"), q.Get("account"))
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/api/v1/library/files/"):
		s.count(func(c *posts) { c.Files++ })
		out := with(map[string]any{"section": "", "applied": 0, "removed": 0, "syncWanted": false})
		if dry {
			// plexpush.Client.PutFile wants a plan object in a dry run's answer.
			out["plan"] = map[string]any{}
		}
		writeJSON(w, out)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/v1/library/files/"):
		s.count(func(c *posts) { c.Deletes++ })
		writeJSON(w, with(map[string]any{"removed": 0, "syncWanted": false}))
	case r.Method == http.MethodPut && p == "/api/v1/library/items":
		s.count(func(c *posts) { c.Items++ })
		writeJSON(w, with(map[string]any{"ratingRows": 0, "refreshes": 0, "syncWanted": false}))
	case r.Method == http.MethodPost && p == "/api/v1/library/sync":
		var in struct {
			Files []json.RawMessage `json:"files"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		s.count(func(c *posts) { c.Syncs++ })
		writeJSON(w, with(map[string]any{"needed": []string{}, "deleted": 0, "current": len(in.Files), "syncWanted": false}))
	default:
		_, _ = io.Copy(io.Discard, r.Body)
		writeJSON(w, map[string]any{})
	}
}

func (s *server) count(f func(*posts)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.posts)
}

func (s *server) cursor() string { return "e2e-" + strconv.Itoa(s.n) }

// activity answers what the test set: nothing new when the reader holds
// the cursor, else every row of the account asked (all when none).
func (s *server) activity(w http.ResponseWriter, after, account string) {
	acct, _ := strconv.ParseInt(account, 10, 64)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activityReads++
	page := plexpush.ActivityPage{
		Cursor: s.cursor(), Views: []plexpush.ActivityView{}, Settings: []plexpush.ActivitySetting{}, Shows: []plexpush.ActivityShow{},
	}
	if after != page.Cursor {
		for _, v := range s.act.Views {
			if acct == 0 || v.Account == acct {
				page.Views = append(page.Views, v)
			}
		}
		for _, v := range s.act.Settings {
			if acct == 0 || v.Account == acct {
				page.Settings = append(page.Settings, v)
			}
		}
		page.Shows = append(page.Shows, s.act.Shows...)
	}
	writeJSON(w, page)
}

type writeOut struct {
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Query  map[string]string `json:"query"`
	Body   string            `json:"body"`
}

// control is the test's surface; it takes no token.
func (s *server) control(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz":
		_, _ = io.WriteString(w, "ok")
	case r.Method == http.MethodPut && r.URL.Path == "/_stub/users":
		var users []sharingtest.User
		if err := json.NewDecoder(r.Body).Decode(&users); err != nil {
			http.Error(w, "bad body: "+err.Error(), http.StatusBadRequest)
			return
		}
		s.fake.Lock()
		s.fake.Users = users
		s.fake.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && r.URL.Path == "/_stub/activity":
		var a activity
		if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
			http.Error(w, "bad body: "+err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.act = a
		s.n++
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/_stub/state":
		writes := []writeOut{}
		for _, q := range s.fake.Writes() {
			flat := map[string]string{}
			for k, v := range q.Query {
				if len(v) > 0 {
					flat[k] = v[0]
				}
			}
			writes = append(writes, writeOut{q.Method, q.Path, flat, q.Body})
		}
		s.mu.Lock()
		out := map[string]any{"cursor": s.cursor(), "activityReads": s.activityReads, "posts": s.posts, "writes": writes}
		s.mu.Unlock()
		writeJSON(w, out)
	default:
		http.NotFound(w, r)
	}
}
