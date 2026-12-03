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

// Package sharingtest is a fake cluster-plex for the sharing package's
// callers: the Plex server's identity and library tags, and plex.tv's
// sharing API under the relay's path, answered from what a test sets, with
// every request recorded. plex.tv's shapes are python-plexapi's (MyPlexUser,
// MyPlexInvite, Section), as cluster-plex's relay passes them through.
package sharingtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

const (
	// Machine and ServerName are the fake server's identity.
	Machine    = "mach1"
	ServerName = "talos"
	// Token is the server's token: every request must carry it.
	Token = "server-token"
)

// Section is a section plex.tv lists for the server.
type Section struct {
	ID         int
	Key, Title string
	Type       string
}

// Share is a user's share of a server.
type Share struct {
	ID       int
	Machine  string
	Pending  bool
	LastSeen int64
}

// User is a row of GET /api/users.
type User struct {
	ID                            int
	Username, Email, Title        string
	Home                          bool
	Sync, Camera, Channels        bool
	Movies, Television, MusicTags string
	Shares                        []Share
}

// Invite is a row of GET /api/invites/requested.
type Invite struct {
	ID                   int
	Email, Username      string
	Server               string // the <Server name>
	Friend, Home, OfSrvr bool
}

// Library is a section as the Plex server lists it, with its tags.
type Library struct {
	Key, Type, Title string
	Ratings, Labels  []string
}

// Request is what the fake saw: its path is plex.tv's, without the relay's
// prefix, or the server's.
type Request struct {
	Method, Path string
	Query        url.Values
	Body         string
}

// Fake is the fake cluster-plex. Its fields may be changed between passes;
// Lock guards them while a server goroutine reads them.
type Fake struct {
	t testing.TB

	sync.Mutex
	Users    []User
	Invites  []Invite
	Sections []Section
	// Held are the section ids a share holds, by share id.
	Held map[int][]int
	// Owner is GET /api/v2/user's username.
	Owner     string
	Libraries []Library
	// PlexDown makes the server answer 503.
	PlexDown bool
	// Fail makes "METHOD PATH" (plex.tv's path) answer with a status.
	Fail map[string]int
	// PostAddsInvite makes an invite POST show up as a pending invite.
	PostAddsInvite bool
	reqs           []Request

	srv *httptest.Server
}

// New is a fake with three libraries -- Movies, TV and Music -- and no users.
func New(t testing.TB) *Fake {
	t.Helper()
	f := &Fake{
		t: t, Held: map[int][]int{}, Fail: map[string]int{}, Owner: "owner",
		Sections: []Section{{10, "1", "Movies", "movie"}, {11, "2", "TV", "show"}, {12, "3", "Music", "artist"}},
		Libraries: []Library{
			{Key: "1", Type: "movie", Title: "Movies", Ratings: []string{"G", "PG", "PG-13", "R"}, Labels: []string{"kids"}},
			{Key: "2", Type: "show", Title: "TV", Ratings: []string{"TV-14", "TV-MA", "TV-Y"}},
			{Key: "3", Type: "artist", Title: "Music", Labels: []string{"live"}},
		},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// URL is the fake's address: the server's, and cluster-plex's API's.
func (f *Fake) URL() string { return f.srv.URL }

// Server is a sharing.Server of the fake.
func (f *Fake) Server() *sharing.Server {
	return &sharing.Server{BaseURL: f.srv.URL, Token: token}
}

// TV is a sharing.TV through the fake's relay.
func (f *Fake) TV() *sharing.TV {
	return &sharing.TV{BaseURL: f.srv.URL + sharing.RelayPath, Token: token}
}

// Writes are the plex.tv requests that were not reads.
func (f *Fake) Writes() []Request {
	f.Lock()
	defer f.Unlock()
	var out []Request
	for _, r := range f.reqs {
		if r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// Count is how many requests of method and path came.
func (f *Fake) Count(method, path string) int {
	f.Lock()
	defer f.Unlock()
	n := 0
	for _, r := range f.reqs {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

// Reset forgets the requests seen.
func (f *Fake) Reset() {
	f.Lock()
	defer f.Unlock()
	f.reqs = nil
}

func b01(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.Lock()
	defer f.Unlock()
	if got := r.Header.Get("X-Plex-Token"); got != Token {
		f.t.Errorf("%s %s carried token %q, not the server's", r.Method, r.URL.Path, got)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	p, relayed := strings.CutPrefix(r.URL.Path, sharing.RelayPath)
	if !relayed {
		f.servePlex(w, r)
		return
	}
	f.reqs = append(f.reqs, Request{r.Method, p, r.URL.Query(), string(body)})
	if code := f.Fail[r.Method+" "+p]; code != 0 {
		http.Error(w, "refused", code)
		return
	}
	share := "/api/servers/" + Machine + "/shared_servers/"
	switch {
	case r.Method == http.MethodGet && p == "/api/users":
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><MediaContainer friendlyName="myPlex" identifier="com.plexapp.plugins.myplex" size="1">`)
		for _, u := range f.Users {
			fmt.Fprintf(&b, `<User id="%d" title="%s" username="%s" email="%s" thumb="https://plex.tv/users/x/avatar" protected="0" home="%s" allowSync="%s" allowCameraUpload="%s" allowChannels="%s" allowSubtitleAdmin="0" filterAll="" filterMovies="%s" filterMusic="%s" filterPhotos="" filterTelevision="%s" restricted="0">`,
				u.ID, u.Title, u.Username, u.Email, b01(u.Home), b01(u.Sync), b01(u.Camera), b01(u.Channels), u.Movies, u.MusicTags, u.Television)
			for _, s := range u.Shares {
				fmt.Fprintf(&b, `<Server id="%d" serverId="99" machineIdentifier="%s" name="x" lastSeenAt="%d" numLibraries="2" allLibraries="0" owned="1" pending="%s"/>`, s.ID, s.Machine, s.LastSeen, b01(s.Pending))
			}
			b.WriteString(`</User>`)
		}
		b.WriteString(`</MediaContainer>`)
		_, _ = io.WriteString(w, b.String())
	case r.Method == http.MethodGet && p == "/api/invites/requested":
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><MediaContainer friendlyName="myPlex" size="1">`)
		for _, i := range f.Invites {
			fmt.Fprintf(&b, `<Invite id="%d" createdAt="1764676800" friend="%s" home="%s" server="%s" username="%s" email="%s" thumb="" friendlyName="">`, i.ID, b01(i.Friend), b01(i.Home), b01(i.OfSrvr), i.Username, i.Email)
			if i.Server != "" {
				fmt.Fprintf(&b, `<Server name="%s" numLibraries="2"/>`, i.Server)
			}
			b.WriteString(`</Invite>`)
		}
		b.WriteString(`</MediaContainer>`)
		_, _ = io.WriteString(w, b.String())
	case r.Method == http.MethodGet && p == "/api/servers/"+Machine:
		var b strings.Builder
		fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><MediaContainer size="1"><Server name="%s" machineIdentifier="%s">`, ServerName, Machine)
		for _, s := range f.Sections {
			fmt.Fprintf(&b, `<Section id="%d" key="%s" type="%s" title="%s"/>`, s.ID, s.Key, s.Type, s.Title)
		}
		b.WriteString(`</Server></MediaContainer>`)
		_, _ = io.WriteString(w, b.String())
	case r.Method == http.MethodGet && strings.HasPrefix(p, share):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, share))
		var b strings.Builder
		fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?><MediaContainer size="1"><SharedServer id="%d" name="%s" machineIdentifier="%s">`, id, ServerName, Machine)
		for _, s := range f.Sections {
			shared := false
			for _, h := range f.Held[id] {
				shared = shared || h == s.ID
			}
			fmt.Fprintf(&b, `<Section id="%d" key="%s" type="%s" title="%s" shared="%s"/>`, s.ID, s.Key, s.Type, s.Title, b01(shared))
		}
		b.WriteString(`</SharedServer></MediaContainer>`)
		_, _ = io.WriteString(w, b.String())
	case r.Method == http.MethodGet && p == "/api/v2/user":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": f.Owner, "id": 1})
	case r.Method == http.MethodPost && p == "/api/servers/"+Machine+"/shared_servers":
		if f.PostAddsInvite {
			var in struct {
				Shared struct {
					Email string `json:"invited_email"`
				} `json:"shared_server"`
			}
			_ = json.Unmarshal(body, &in)
			f.Invites = append(f.Invites, Invite{ID: 500 + len(f.Invites), Email: in.Shared.Email, Server: ServerName, Friend: true, OfSrvr: true})
		}
		w.WriteHeader(http.StatusCreated)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, share):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, share))
		for i := range f.Users {
			var keep []Share
			for _, s := range f.Users[i].Shares {
				if s.ID != id {
					keep = append(keep, s)
				}
			}
			f.Users[i].Shares = keep
		}
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodDelete && strings.HasPrefix(p, "/api/invites/requested/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/api/invites/requested/"))
		var keep []Invite
		for _, i := range f.Invites {
			if i.ID != id {
				keep = append(keep, i)
			}
		}
		f.Invites = keep
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodPut:
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

// servePlex answers as the Plex server. The caller holds the lock.
func (f *Fake) servePlex(w http.ResponseWriter, r *http.Request) {
	if f.PlexDown {
		http.Error(w, "down", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	type dir struct {
		Key   string `json:"key"`
		Type  string `json:"type,omitempty"`
		Title string `json:"title"`
	}
	answer := func(d []dir) {
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"Directory": d}})
	}
	titles := func(ts []string) {
		d := make([]dir, 0, len(ts))
		for i, t := range ts {
			d = append(d, dir{Key: strconv.Itoa(i), Title: t})
		}
		answer(d)
	}
	p := r.URL.Path
	switch {
	case p == "/":
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"machineIdentifier": Machine, "friendlyName": ServerName}})
	case p == "/library/sections":
		d := make([]dir, 0, len(f.Libraries))
		for _, l := range f.Libraries {
			d = append(d, dir{Key: l.Key, Type: l.Type, Title: l.Title})
		}
		answer(d)
	case strings.HasPrefix(p, "/library/sections/") && strings.HasSuffix(p, "/contentRating"):
		key := strings.Split(p, "/")[3]
		for _, l := range f.Libraries {
			if l.Key == key {
				if l.Type == "artist" {
					f.t.Errorf("music has no content ratings to ask: %s", p)
				}
				titles(l.Ratings)
				return
			}
		}
		http.NotFound(w, r)
	case strings.HasPrefix(p, "/library/sections/") && strings.HasSuffix(p, "/label"):
		key := strings.Split(p, "/")[3]
		for _, l := range f.Libraries {
			if l.Key == key {
				titles(l.Labels)
				return
			}
		}
		http.NotFound(w, r)
	default:
		http.NotFound(w, r)
	}
}

func token(context.Context) (string, error) { return Token, nil }
