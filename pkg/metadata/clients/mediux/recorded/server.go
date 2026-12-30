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

// Package recorded serves MediUX's API as it answered on 2026-12-30, from
// the responses kept in test/data/metadata/mediux (its README says what
// each is), for the tests of the client and of what is built on it.
//
// A path is answered by the file of its name: /shows/105248/sets by
// shows_105248_sets.json, /show-set/41471 by show_set_41471.json. A lookup
// by a provider's id answers 302 to the title, as MediUX does, for the ids
// in Lookups; every other path answers MediUX's own 404.
package recorded

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Lookups are the provider ids the server knows, and the title each is.
var Lookups = map[string]string{
	"/shows/tvdb/384541":  "/shows/105248", // Cyberpunk: Edgerunners
	"/shows/tmdb/105248":  "/shows/105248",
	"/movies/tmdb/328387": "/movies/328387", // Nerve, in no collection
	"/movies/tmdb/603":    "/movies/603",    // The Matrix, in collection 2344
}

// Server is the recorded API.
type Server struct {
	*httptest.Server
	dir string

	mu    sync.Mutex
	paths []string
	// change, by path, rewrites what the path answers.
	change map[string]func([]byte) []byte
}

// New starts a Server over the fixtures in dir, closed with the test.
func New(tb testing.TB, dir string) *Server {
	tb.Helper()
	s := &Server{dir: dir, change: map[string]func([]byte) []byte{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		change := s.change[r.URL.Path]
		s.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
			// The public API takes a GET with no query string and no
			// credentials; a client that sends anything else is wrong.
			tb.Errorf("recorded: %s %s (query %q, authorization %q) is not a request the public API takes",
				r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if to, ok := Lookups[r.URL.Path]; ok {
			w.Header().Set("Location", to)
			w.WriteHeader(http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		b, err := os.ReadFile(filepath.Join(dir, File(r.URL.Path)))
		if err != nil {
			w.WriteHeader(http.StatusNotFound)
			if nf, err := os.ReadFile(filepath.Join(dir, "not_found.json")); err == nil {
				_, _ = w.Write(nf)
			}
			return
		}
		if change != nil {
			b = change(b)
		}
		_, _ = w.Write(b)
	}))
	tb.Cleanup(s.Close)
	return s
}

// File is the name of the file that answers path.
func File(path string) string {
	return strings.NewReplacer("/", "_", "-", "_").Replace(strings.Trim(path, "/")) + ".json"
}

// Change has path answer what f makes of its recorded answer.
func (s *Server) Change(path string, f func([]byte) []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.change[path] = f
}

// Paths are the paths asked for so far, in order, a lookup and the title
// it redirects to each counted.
func (s *Server) Paths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

// Reset forgets the paths asked for.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paths = nil
}
