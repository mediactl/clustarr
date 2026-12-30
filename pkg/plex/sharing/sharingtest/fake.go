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

// Package sharingtest is a fake plex.tv and Plex server for the sharing
// package's callers: the server's identity and library tags, and plex.tv's
// sharing API, answered from what a test sets, with every plex.tv request
// recorded. It answers as plex.tv did on 2026-12-08: the v1 calls in
// python-plexapi's shapes (MyPlexUser, MyPlexInvite, Section), a share read
// and updated through GET and POST /api/v2/shared_servers/{id} in the v2
// JSON shape, a 404 for the PUT /api/v2/sharings/{userID} plexapi 4.18
// still sends, and no PUT at all. Like plex.tv, it keeps Live TV off for a
// friend outside the owner's Plex Home whatever an update asks.
package sharingtest

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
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
	// Token is the owner's plex.tv token: every request must carry it.
	Token = "owner-token"
	// OwnerID is the owner's plex.tv account id.
	OwnerID = 1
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
	// All shares every library (allLibraries).
	All bool
}

// User is a row of GET /api/users. Its settings are its share's: plex.tv
// lists them on the user and in the v2 share alike.
type User struct {
	ID                     int
	Username, Email, Title string
	Home                   bool
	Sync, Camera, Tuners   bool
	// TunerLevel is the share's allowTuners when Tuners is on and it is
	// more than 1: plex.tv keeps a level there, and a member of the
	// owner's Plex Home reads 2 (Live TV and the DVR).
	TunerLevel                    int
	Movies, Television, MusicTags string
	Shares                        []Share
	// SubtitleAdmin is a setting clustarr does not hold: an update must
	// send it back as it was.
	SubtitleAdmin bool
	// Thumb is the profile image's address; empty reads as DefaultThumb.
	Thumb string
	// RestrictionProfile is the profile a managed member was made under
	// (POST /api/v2/home/users/restricted); empty is none.
	RestrictionProfile string
}

// DefaultThumb is the profile image of a user that names none.
const DefaultThumb = "https://plex.tv/users/x/avatar"

func (u User) thumb() string {
	if u.Thumb == "" {
		return DefaultThumb
	}
	return u.Thumb
}

// Avatar is a profile image the fake was sent (PUT /api/v2/user).
type Avatar struct {
	// UserID is the managed Home member it is for; 0 is the owner's own.
	UserID      int
	ContentType string
	Image       []byte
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

// Request is a plex.tv request the fake saw.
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
	// Owner is GET /api/v2/user's username, OwnerTitle the name the
	// account shows (the username when empty) and OwnerThumb its profile
	// image.
	Owner, OwnerTitle, OwnerThumb string
	// Avatars are the profile images sent, in order.
	Avatars   []Avatar
	Libraries []Library
	// PlexDown makes the server answer 503.
	PlexDown bool
	// Fail makes "METHOD PATH" (plex.tv's path) answer with a status.
	Fail map[string]int
	// PostAddsInvite makes an invite POST show up as a pending invite.
	PostAddsInvite bool
	reqs           []Request
	// nextShare numbers the shares a create makes, from 9001.
	nextShare int

	tv, plex *httptest.Server
}

// New is a fake with three libraries -- Movies, TV and Music -- and no users.
func New(t testing.TB) *Fake {
	t.Helper()
	f := Detached()
	f.t = t
	f.tv = httptest.NewServer(f.TVHandler())
	t.Cleanup(f.tv.Close)
	f.plex = httptest.NewServer(f.PlexHandler())
	t.Cleanup(f.plex.Close)
	return f
}

// Detached is New's fake belonging to no test and listening nowhere: who
// makes it serves TVHandler and PlexHandler (test/fixtures/plexstub, the
// kind rig's plex.tv). A request without the owner's token is refused and
// reported to nobody.
func Detached() *Fake {
	return &Fake{
		Held: map[int][]int{}, Fail: map[string]int{}, Owner: "owner",
		Sections: []Section{{10, "1", "Movies", "movie"}, {11, "2", "TV", "show"}, {12, "3", "Music", "artist"}},
		Libraries: []Library{
			{Key: "1", Type: "movie", Title: "Movies", Ratings: []string{"G", "PG", "PG-13", "R"}, Labels: []string{"kids"}},
			{Key: "2", Type: "show", Title: "TV", Ratings: []string{"TV-14", "TV-MA", "TV-Y"}},
			{Key: "3", Type: "artist", Title: "Music", Labels: []string{"live"}},
		},
	}
}

// TVHandler answers as plex.tv, PlexHandler as the Plex server.
func (f *Fake) TVHandler() http.Handler   { return http.HandlerFunc(f.serve) }
func (f *Fake) PlexHandler() http.Handler { return http.HandlerFunc(f.servePlexLocked) }

// errorf fails the fake's test, when it has one.
func (f *Fake) errorf(format string, args ...any) {
	if f.t != nil {
		f.t.Errorf(format, args...)
	}
}

// TVURL is the fake plex.tv's address, PlexURL the fake Plex server's.
func (f *Fake) TVURL() string   { return f.tv.URL }
func (f *Fake) PlexURL() string { return f.plex.URL }

// Server is a sharing.Server of the fake.
func (f *Fake) Server() *sharing.Server {
	return &sharing.Server{BaseURL: f.plex.URL, Token: token}
}

// TV is a sharing.TV of the fake plex.tv.
func (f *Fake) TV() *sharing.TV {
	return &sharing.TV{BaseURL: f.tv.URL, Token: token}
}

// share is the user and share of a share id, or nils.
func (f *Fake) share(id int) (*User, *Share) {
	for i := range f.Users {
		for j := range f.Users[i].Shares {
			if f.Users[i].Shares[j].ID == id {
				return &f.Users[i], &f.Users[i].Shares[j]
			}
		}
	}
	return nil, nil
}

// keep is a share's sections and settings as plex.tv keeps them of what a
// create or an update asks. The caller holds the lock.
func (f *Fake) keep(u *User, sh *Share, ids []int, settings map[string]any) {
	// plex.tv: no section named is every library, and a list is a list
	// whatever "allLibraries" the body carries.
	sh.All, f.Held[sh.ID] = len(ids) == 0, ids
	u.Sync, u.Camera = flag(settings["allowSync"]), flag(settings["allowCameraUpload"])
	// plex.tv gives Live TV to Plex Home members alone.
	u.Tuners = u.Home && flag(settings["allowTuners"])
	u.TunerLevel = 0
	if n, ok := settings["allowTuners"].(float64); ok && u.Tuners {
		u.TunerLevel = int(n)
	}
	u.SubtitleAdmin = flag(settings["allowSubtitleAdmin"])
	u.Movies, _ = settings["filterMovies"].(string)
	u.Television, _ = settings["filterTelevision"].(string)
	u.MusicTags, _ = settings["filterMusic"].(string)
}

// shareJSON is a share as plex.tv's v2 API answers it. The caller holds
// the lock.
func (f *Fake) shareJSON(u *User, sh *Share) map[string]any {
	type lib struct {
		ID    int    `json:"id"`
		Key   int    `json:"key"`
		Title string `json:"title"`
		Type  string `json:"type"`
	}
	libs := []lib{}
	for _, sec := range f.Sections {
		held := sh.All
		for _, h := range f.Held[sh.ID] {
			held = held || h == sec.ID
		}
		if held {
			key, _ := strconv.Atoi(sec.Key)
			libs = append(libs, lib{sec.ID, key, sec.Title, sec.Type})
		}
	}
	tuners := 0
	if u.Tuners {
		tuners = max(1, u.TunerLevel)
	}
	return map[string]any{
		"id": sh.ID, "invitedId": u.ID, "machineIdentifier": sh.Machine, "accepted": !sh.Pending, "allLibraries": sh.All,
		"invited": map[string]any{"id": u.ID, "username": u.Username, "home": u.Home},
		"sharingSettings": map[string]any{
			"allowChannels": false, "allowSync": u.Sync, "allowCameraUpload": u.Camera, "allowSubtitleAdmin": u.SubtitleAdmin,
			"allowTuners": tuners, "filterMovies": u.Movies, "filterTelevision": u.Television, "filterMusic": u.MusicTags,
			"filterPhotos": nil, "filterAll": nil,
		},
		"libraries": libs,
	}
}

func flag(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x == "1" || x == "true"
	}
	return false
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

// avatarOf reads a profile image's form: the image and whom it is for.
func avatarOf(contentType string, body []byte) (Avatar, error) {
	kind, params, err := mime.ParseMediaType(contentType)
	if err != nil || kind != "multipart/form-data" {
		return Avatar{}, fmt.Errorf("the body is %q, not multipart/form-data", contentType)
	}
	form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(8 << 20)
	if err != nil {
		return Avatar{}, err
	}
	files := form.File["avatar"]
	if len(files) != 1 {
		return Avatar{}, fmt.Errorf("the form carries %d avatar parts, not one", len(files))
	}
	in, err := files[0].Open()
	if err != nil {
		return Avatar{}, err
	}
	defer func() { _ = in.Close() }()
	image, err := io.ReadAll(in)
	if err != nil {
		return Avatar{}, err
	}
	a := Avatar{ContentType: files[0].Header.Get("Content-Type"), Image: image}
	if ids := form.Value["userId"]; len(ids) > 0 {
		if a.UserID, err = strconv.Atoi(ids[0]); err != nil {
			return Avatar{}, fmt.Errorf("userId %q: %w", ids[0], err)
		}
	}
	return a, nil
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
		f.errorf("%s %s carried token %q, not the owner's", r.Method, r.URL.Path, got)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Header.Get("X-Plex-Client-Identifier") == "" {
		f.errorf("%s %s carried no X-Plex-Client-Identifier", r.Method, r.URL.Path)
	}
	p := r.URL.Path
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
			if u.Home && len(u.Shares) == 0 {
				// plex.tv: the list is of the people who hold a share of
				// one of the owner's servers, and a member of the Home
				// with none is on the Home's own list alone (talos,
				// 2026-12-29: two such members were in no row of it).
				continue
			}
			fmt.Fprintf(&b, `<User id="%d" title="%s" username="%s" email="%s" thumb="%s" protected="0" home="%s" allowTuners="%s" allowSync="%s" allowCameraUpload="%s" allowChannels="0" allowSubtitleAdmin="%s" filterAll="" filterMovies="%s" filterMusic="%s" filterPhotos="" filterTelevision="%s" restricted="0">`,
				u.ID, u.Title, u.Username, u.Email, strings.ReplaceAll(u.thumb(), "&", "&amp;"), b01(u.Home), b01(u.Tuners), b01(u.Sync), b01(u.Camera), b01(u.SubtitleAdmin), u.Movies, u.MusicTags, u.Television)
			for _, s := range u.Shares {
				fmt.Fprintf(&b, `<Server id="%d" serverId="99" machineIdentifier="%s" name="x" lastSeenAt="%d" numLibraries="2" allLibraries="%s" owned="1" pending="%s"/>`, s.ID, s.Machine, s.LastSeen, b01(s.All), b01(s.Pending))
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
	case r.Method == http.MethodGet && p == "/api/v2/home/users":
		// The owner's Plex Home: the owner, then every member, those with
		// no share of a server too.
		type member struct {
			ID       int     `json:"id"`
			Title    string  `json:"title"`
			Username *string `json:"username"`
			Thumb    string  `json:"thumb"`
			Admin    bool    `json:"admin"`
			Guest    bool    `json:"guest"`
			// Restricted is a managed member: one with no account of its own.
			Restricted bool `json:"restricted"`
		}
		members := []member{{ID: OwnerID, Title: cmp.Or(f.OwnerTitle, f.Owner), Username: &f.Owner, Thumb: f.OwnerThumb, Admin: true}}
		for _, u := range f.Users {
			if !u.Home {
				continue
			}
			m := member{ID: u.ID, Title: u.Title, Thumb: u.thumb(), Restricted: u.Username == ""}
			if u.Username != "" {
				name := u.Username
				m.Username = &name
			}
			members = append(members, m)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 1, "name": f.Owner + "'s home", "guestEnabled": false, "subscription": true, "users": members})
	case r.Method == http.MethodPost && p == "/api/v2/home/users/restricted":
		// A managed member made as Plex Web makes one: the parameters in
		// the query. A name the Home already has is not refused (plex.tv
		// is not known to), so a caller's own guard is what a test proves.
		name := r.URL.Query().Get("friendlyName")
		if name == "" {
			http.Error(w, `{"errors":[{"code":1000,"message":"friendlyName is required","status":400}]}`, http.StatusBadRequest)
			return
		}
		profile := r.URL.Query().Get("restrictionProfile")
		id := 800000100
		for _, u := range f.Users {
			id = max(id, u.ID+1)
		}
		f.Users = append(f.Users, User{ID: id, Title: name, Home: true, RestrictionProfile: profile})
		var prof any
		if profile != "" {
			prof = profile
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "uuid": fmt.Sprintf("%016x", id), "title": name, "friendlyName": name,
			"username": nil, "email": nil, "thumb": DefaultThumb, "restricted": true,
			"restrictionProfile": prof, "home": true, "protected": false,
		})
	case r.Method == http.MethodPost && p == "/api/v2/shared_servers":
		// A share made for a person by id, as Plex Web makes a Home
		// member's: held at once by a member of the Home, pending for
		// anyone else.
		var in struct {
			Machine  string         `json:"machineIdentifier"`
			Invited  int            `json:"invitedId"`
			IDs      []int          `json:"librarySectionIds"`
			Settings map[string]any `json:"settings"`
		}
		if err := json.Unmarshal(body, &in); err != nil || in.Settings == nil || in.IDs == nil {
			http.Error(w, `{"status":400,"error":"Bad Request"}`, http.StatusBadRequest)
			return
		}
		var u *User
		for i := range f.Users {
			if f.Users[i].ID == in.Invited {
				u = &f.Users[i]
			}
		}
		if u == nil || in.Machine != Machine {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"status":404,"error":"Not Found"}`)
			return
		}
		for _, s := range u.Shares {
			if s.Machine == Machine {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, `{"errors":[{"code":1016,"message":"The server is shared with this user already","status":422}]}`)
				return
			}
		}
		f.nextShare++
		id := 9000 + f.nextShare
		u.Shares = append(u.Shares, Share{ID: id, Machine: Machine, Pending: !u.Home})
		sh := &u.Shares[len(u.Shares)-1]
		f.keep(u, sh, in.IDs, in.Settings)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.shareJSON(u, sh))
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && strings.HasPrefix(p, "/api/v2/shared_servers/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(p, "/api/v2/shared_servers/"))
		u, sh := f.share(id)
		if u == nil || sh.Pending {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"status":404,"error":"Not Found"}`)
			return
		}
		if r.Method == http.MethodPost {
			var in struct {
				IDs      []int          `json:"librarySectionIds"`
				Settings map[string]any `json:"settings"`
			}
			if err := json.Unmarshal(body, &in); err != nil || in.Settings == nil {
				http.Error(w, `{"status":400,"error":"Bad Request"}`, http.StatusBadRequest)
				return
			}
			f.keep(u, sh, in.IDs, in.Settings)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(f.shareJSON(u, sh))
	case r.Method == http.MethodPut && strings.HasPrefix(p, "/api/v2/sharings/"):
		// plex.tv no longer takes python-plexapi's update of a friend.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"status":404,"error":"Not Found"}`)
	case r.Method == http.MethodGet && p == "/api/v2/user":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": f.Owner, "id": OwnerID, "title": cmp.Or(f.OwnerTitle, f.Owner), "thumb": f.OwnerThumb})
	case r.Method == http.MethodPut && p == "/api/v2/user":
		// A profile image, as Plex Web sends one: the part "avatar", and
		// "userId" for a managed member of the Home. The image's new
		// address is the account's next read's.
		a, err := avatarOf(r.Header.Get("Content-Type"), body)
		if err != nil {
			f.errorf("PUT /api/v2/user: %v", err)
			http.Error(w, `{"status":400,"error":"Bad Request"}`, http.StatusBadRequest)
			return
		}
		at := fmt.Sprintf("?c=%d", len(f.Avatars)+1)
		if a.UserID == 0 {
			f.OwnerThumb = fmt.Sprintf("https://plex.tv/users/%d/avatar%s", OwnerID, at)
		} else {
			var u *User
			for i := range f.Users {
				if f.Users[i].ID == a.UserID && f.Users[i].Home && f.Users[i].Username == "" {
					u = &f.Users[i]
				}
			}
			if u == nil {
				// Only a managed member's image is the owner's to set.
				// What plex.tv answers anyone else's id with was not
				// seen: the fake refuses it.
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnprocessableEntity)
				_, _ = io.WriteString(w, `{"errors":[{"code":1000,"message":"Invalid user","status":422}]}`)
				return
			}
			u.Thumb = fmt.Sprintf("https://plex.tv/users/%d/avatar%s", u.ID, at)
		}
		f.Avatars = append(f.Avatars, a)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"username": f.Owner, "id": OwnerID, "thumb": f.OwnerThumb})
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
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) servePlexLocked(w http.ResponseWriter, r *http.Request) {
	f.Lock()
	defer f.Unlock()
	if got := r.Header.Get("X-Plex-Token"); got != Token {
		f.errorf("%s %s carried token %q to Plex, not the owner's", r.Method, r.URL.Path, got)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	f.servePlex(w, r)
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
					f.errorf("music has no content ratings to ask: %s", p)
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
