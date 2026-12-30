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

// Package sharing is the Plex side of sharing a server with people
// (docs/superpowers/specs/2026-12-02-plex-users-design.md, as amended
// 2026-12-03 and 2026-12-08): plex.tv's sharing API, called directly with
// the owner's account token -- the plex-token Secret the Plex watchlist
// import lists and the plex MetadataProvider read too; the server's
// libraries with their content ratings and labels, read from Plex; and the
// snapshot of both a pass judges every PlexUser against (World).
//
// A share is read and changed through plex.tv's v2 API (GET and POST
// /api/v2/shared_servers/{id}), as Plex Web does: plex.tv answers 404 to
// the PUT /api/v2/sharings/{userID} python-plexapi 4.18 still sends
// (owner's talos, 2026-12-03 to 2026-12-08), and the v1 PUT of a share's
// sections is the call that one replaced. The friends, invites, the server's
// sections, an invite and a removal stay on the v1 calls, which plex.tv
// still answers.
//
// A member of the owner's Plex Home is given its share by the v2 call too
// (POST /api/v2/shared_servers with the member's id, CreateShare), and the
// Home's members are read from GET /api/v2/home/users (ListHome): the v1
// list of users names only the people who hold a share of one of the
// owner's servers, so a member with none is in no other answer (owner's
// talos, 2026-12-29: two members made the day before were on no list
// clustarr read, and had no libraries).
//
// It holds no Kubernetes type and writes nothing but what a caller asks of
// plex.tv.
package sharing

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/obs/tracing"
)

// DefaultURL is plex.tv, a TV's BaseURL when it names none.
const DefaultURL = "https://plex.tv"

// DefaultClientID is the X-Plex-Client-Identifier a TV sends when it names
// none: plex.tv's v2 calls want one.
const DefaultClientID = "clustarr-manager"

// maxBody caps every answer: a friend list carries a row per user.
const maxBody = 8 << 20

var defaultHTTP = &http.Client{Timeout: 30 * time.Second}

// Sentinels of plex.tv's answers.
var (
	ErrUnauthorized = errors.New("plex.tv: unauthorized")
	ErrNotFound     = errors.New("plex.tv: not found")
	ErrRateLimited  = errors.New("plex.tv: rate limited")
)

// StatusError is a non-2xx answer. It unwraps to the sentinel of a 401, 404
// or 429.
type StatusError struct {
	Method, Path string
	Status       int
	Body         string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("plex.tv %s %s: %d: %s", e.Method, e.Path, e.Status, e.Body)
}

func (e *StatusError) Unwrap() error {
	switch e.Status {
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusTooManyRequests:
		return ErrRateLimited
	}
	return nil
}

// Refused reports an answer that says the request itself is wrong (a 4xx
// other than 401, 404, 408 and 429), which asking again will not change.
func Refused(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Status {
	case http.StatusUnauthorized, http.StatusNotFound, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return se.Status >= 400 && se.Status < 500
}

// TV is the server owner's plex.tv sharing API.
type TV struct {
	// BaseURL is plex.tv's address; empty is DefaultURL.
	BaseURL string
	// Token is the owner's plex.tv token, read per call.
	Token func(ctx context.Context) (string, error)
	// ClientID is the X-Plex-Client-Identifier sent; empty is
	// DefaultClientID.
	ClientID string
	// HTTP is nil for a client with a 30 s timeout.
	HTTP *http.Client
}

// User is a plex.tv user of the owner's: a friend or a Home member.
type User struct {
	ID                                          int64
	Title, Username, Email, Thumb               string
	Home                                        bool
	AllowSync, AllowCameraUpload, AllowTuners   bool
	FilterMovies, FilterTelevision, FilterMusic string
	Servers                                     []UserServer
}

// UserServer is a server shared with a user.
type UserServer struct {
	// ID is the share's id (serverShareId in the shared_servers calls).
	ID                int64
	Name              string
	MachineIdentifier string
	// LastSeenAt is epoch seconds, 0 for never.
	LastSeenAt   int64
	NumLibraries int
	AllLibraries bool
	Pending      bool
}

// Invite is a pending invite the owner sent.
type Invite struct {
	ID                            int64
	Email, Username, Title, Thumb string
	Friend, Home, Server          bool
	CreatedAt                     int64
	Servers                       []InviteServer
}

// InviteServer is a server an invite names.
type InviteServer struct{ Name, MachineIdentifier string }

// Section is one of a server's library sections as plex.tv knows it.
type Section struct {
	ID    int64
	Key   string
	Title string
	// Type is movie, show, artist or photo.
	Type string
	// Shared is set in a share's own list: the section is shared.
	Shared bool
}

// Settings are a share's features and filters, which plex.tv keeps per
// share. AllowTuners is Live TV and DVR: plex.tv's allowTuners, not the
// allowChannels of Plex's retired channel plugins.
type Settings struct {
	AllowSync, AllowCameraUpload, AllowTuners bool
	Movies, Television, Music                 Filter
}

// Equal reports whether two settings hold the same features and filters.
func (s Settings) Equal(o Settings) bool {
	return s.AllowSync == o.AllowSync && s.AllowCameraUpload == o.AllowCameraUpload && s.AllowTuners == o.AllowTuners &&
		s.Movies.Equal(&o.Movies) && s.Television.Equal(&o.Television) && s.Music.Equal(&o.Music)
}

// Differences names the features and filters in which s is not o, as a
// person reads them.
func (s Settings) Differences(o Settings) []string {
	var out []string
	for _, d := range []struct {
		name string
		same bool
	}{
		{"downloads", s.AllowSync == o.AllowSync},
		{"camera upload", s.AllowCameraUpload == o.AllowCameraUpload},
		{"Live TV", s.AllowTuners == o.AllowTuners},
		{"the movie restrictions", s.Movies.Equal(&o.Movies)},
		{"the TV restrictions", s.Television.Equal(&o.Television)},
		{"the music restrictions", s.Music.Equal(&o.Music)},
	} {
		if !d.same {
			out = append(out, d.name)
		}
	}
	return out
}

// SettingsOf are the settings a plex.tv user holds.
func SettingsOf(u User) Settings {
	return Settings{
		AllowSync: u.AllowSync, AllowCameraUpload: u.AllowCameraUpload, AllowTuners: u.AllowTuners,
		Movies: ParseFilter(u.FilterMovies), Television: ParseFilter(u.FilterTelevision), Music: ParseFilter(u.FilterMusic),
	}
}

// Share is a share of the server as plex.tv's v2 API holds it: GET
// /api/v2/shared_servers/{id}.
type Share struct {
	ID int64
	// AllLibraries shares every library of the server, those added later
	// too.
	AllLibraries bool
	// Sections are the sections it holds, by plex.tv's ids, each Shared.
	Sections []Section
	// Home is whether the person is a member of the owner's Plex Home.
	Home     bool
	Settings Settings
	// raw is sharingSettings as plex.tv answered it, every key, so that an
	// update keeps those Settings does not hold (allowSubtitleAdmin,
	// filterPhotos, ...).
	raw map[string]any
}

// SectionIDs are the plex.tv ids of the sections the share holds.
func (s *Share) SectionIDs() []int64 {
	ids := make([]int64, 0, len(s.Sections))
	for _, sec := range s.Sections {
		ids = append(ids, sec.ID)
	}
	return ids
}

// InviteRequest is an invite to send: the sections to share, the account
// as an email or username (UserID zero) or as a known friend (UserID).
type InviteRequest struct {
	SectionIDs []int64
	Email      string
	UserID     int64
	Settings   Settings
}

// node is any XML element: plex.tv wraps the same rows in different
// containers, so the decoder finds them by name wherever they sit.
type node struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Children []node     `xml:",any"`
}

func (n node) attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (n node) int(name string) int64 {
	v, _ := strconv.ParseInt(n.attr(name), 10, 64)
	return v
}

func (n node) flag(name string) bool {
	switch strings.ToLower(n.attr(name)) {
	case "1", "true":
		return true
	}
	return false
}

// find is every descendant element called name, not looking inside one.
func (n node) find(name string) []node {
	var out []node
	for _, c := range n.Children {
		if c.XMLName.Local == name {
			out = append(out, c)
			continue
		}
		out = append(out, c.find(name)...)
	}
	return out
}

func parseXML(b []byte) (node, error) {
	var n node
	if len(bytes.TrimSpace(b)) == 0 {
		return n, nil
	}
	if err := xml.Unmarshal(b, &n); err != nil {
		return n, fmt.Errorf("plex.tv: decode: %w", err)
	}
	return n, nil
}

func sectionOf(n node) Section {
	t := n.attr("type")
	if t == "tvshow" {
		t = "show"
	}
	return Section{ID: n.int("id"), Key: n.attr("key"), Title: n.attr("title"), Type: t, Shared: n.flag("shared")}
}

// ListUsers is GET /api/users.
func (c *TV) ListUsers(ctx context.Context) ([]User, error) {
	body, err := c.do(ctx, http.MethodGet, "/api/users", nil, nil, "application/xml")
	if err != nil {
		return nil, err
	}
	root, err := parseXML(body)
	if err != nil {
		return nil, err
	}
	var out []User
	for _, e := range root.find("User") {
		u := User{
			ID: e.int("id"), Title: e.attr("title"), Username: e.attr("username"), Email: e.attr("email"),
			Thumb: e.attr("thumb"), Home: e.flag("home"),
			AllowSync: e.flag("allowSync"), AllowCameraUpload: e.flag("allowCameraUpload"), AllowTuners: e.int("allowTuners") > 0,
			FilterMovies: e.attr("filterMovies"), FilterTelevision: e.attr("filterTelevision"), FilterMusic: e.attr("filterMusic"),
		}
		for _, s := range e.find("Server") {
			u.Servers = append(u.Servers, UserServer{
				ID: s.int("id"), Name: s.attr("name"), MachineIdentifier: s.attr("machineIdentifier"),
				LastSeenAt: s.int("lastSeenAt"), NumLibraries: int(s.int("numLibraries")),
				AllLibraries: s.flag("allLibraries"), Pending: s.flag("pending"),
			})
		}
		out = append(out, u)
	}
	return out, nil
}

// HomeMember is a member of the owner's Plex Home, as the Home lists it.
type HomeMember struct {
	ID int64
	// UUID is the member's other id at plex.tv, the one a profile switch
	// is asked by (SwitchHome).
	UUID string
	// Title is the name the Home gives the member; a managed member has
	// no Username and no Email.
	Title, Username, Email, Thumb string
	// Admin is the Home's owner.
	Admin bool
	// Managed is a member the Home's owner made, with no sign-in of its
	// own (plex.tv's "restricted"). Guest is the Home's guest profile,
	// which is managed and is no person.
	Managed, Guest bool
	// Protected is a member behind a PIN: a profile switch to it needs the
	// PIN.
	Protected bool
}

// ListHome is GET /api/v2/home/users: every member of the owner's Plex
// Home, the owner among them. An account with no Home is no member: a 4xx
// that says the request is not one plex.tv answers reads as none.
func (c *TV) ListHome(ctx context.Context) ([]HomeMember, error) {
	out, err := c.Home(ctx)
	if err != nil {
		if Refused(err) || errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return out, nil
}

// Home is ListHome that keeps plex.tv's refusal: a caller for whom "no
// Home" and "not answered" must not read alike (a watchlist that reads as
// empty is one every title fell off).
func (c *TV) Home(ctx context.Context) ([]HomeMember, error) {
	body, err := c.do(ctx, http.MethodGet, "/api/v2/home/users", nil, nil, "application/json")
	if err != nil {
		return nil, err
	}
	var in struct {
		Users []struct {
			ID         int64  `json:"id"`
			UUID       string `json:"uuid"`
			Title      string `json:"title"`
			Username   string `json:"username"`
			Email      string `json:"email"`
			Thumb      string `json:"thumb"`
			Admin      bool   `json:"admin"`
			Restricted bool   `json:"restricted"`
			Guest      bool   `json:"guest"`
			Protected  bool   `json:"protected"`
		} `json:"users"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("plex.tv: decode the Home's members: %w", err)
	}
	out := make([]HomeMember, 0, len(in.Users))
	for _, u := range in.Users {
		out = append(out, HomeMember{
			ID: u.ID, UUID: u.UUID, Title: u.Title, Username: u.Username, Email: u.Email, Thumb: u.Thumb,
			Admin: u.Admin, Managed: u.Restricted, Guest: u.Guest, Protected: u.Protected,
		})
	}
	return out, nil
}

// ErrPIN is a profile switch plex.tv refused for the member's PIN: none was
// sent for a member behind one, or the one sent is not the member's.
var ErrPIN = errors.New("plex.tv: the member's PIN was refused")

// SwitchHome is POST /api/v2/home/users/<uuid>/switch: the token plex.tv
// gives one member of a Home for another, the call a Plex app's profile
// picker makes. The token is the member's on this TV's ClientID: asked
// again from the same ClientID, plex.tv answers the same one, and the
// asking token stays good (plex.tv, 2026-12-30). A managed member has no
// other token, and nothing else reads what Plex keeps for it alone (its
// watchlist). The member's PIN is the one gate: plex.tv answers any member
// of the Home, managed ones too, and not only its administrator. It
// answers 404 for a uuid the Home has none of, 400 with no
// X-Plex-Client-Identifier and 401 for a token it does not know.
//
// pin is the PIN of a member behind one (HomeMember.Protected), empty for
// any other. It goes where a Plex app puts it, the query's pin, which is
// the only place plex.tv is known to read it (python-plexapi's
// switchHomeUser). plex.tv answers a switch without the PIN it needs, or
// with another, 403 (code 1041, as other clients record it; no member of
// the Home this was probed on had a PIN): ErrPIN, for any 403. No error of
// a switch carries the query or the answer's text.
func (c *TV) SwitchHome(ctx context.Context, uuid, pin string) (string, error) {
	if uuid == "" {
		return "", errors.New("plex.tv: a profile switch needs the member's uuid")
	}
	var q url.Values
	if pin != "" {
		q = url.Values{"pin": {pin}}
	}
	body, err := c.do(ctx, http.MethodPost, "/api/v2/home/users/"+url.PathEscape(uuid)+"/switch", q, nil, "application/json")
	if err != nil {
		var se *StatusError
		if errors.As(err, &se) && se.Status == http.StatusForbidden {
			// The answer's own words are left out: nothing says plex.tv
			// never repeats what it was sent.
			return "", fmt.Errorf("%w (plex.tv answered %d, code %d)", ErrPIN, se.Status, errorCode(se.Body))
		}
		return "", err
	}
	var out struct {
		UUID      string `json:"uuid"`
		AuthToken string `json:"authToken"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("plex.tv: decode the profile switch: %w", err)
	}
	if out.AuthToken == "" || out.UUID != uuid {
		return "", errors.New("plex.tv: the profile switch answered no token for the member asked")
	}
	return out.AuthToken, nil
}

// errorCode is the code of the first error a plex.tv v2 answer names
// ({"errors":[{"code":1041,...}]}), 0 when it names none.
func errorCode(body string) int {
	var out struct {
		Errors []struct {
			Code int `json:"code"`
		} `json:"errors"`
	}
	if json.Unmarshal([]byte(body), &out) != nil || len(out.Errors) == 0 {
		return 0
	}
	return out.Errors[0].Code
}

// ListPendingInvites is GET /api/invites/requested: the invites the owner
// sent, to every server of theirs.
func (c *TV) ListPendingInvites(ctx context.Context) ([]Invite, error) {
	body, err := c.do(ctx, http.MethodGet, "/api/invites/requested", nil, nil, "application/xml")
	if err != nil {
		return nil, err
	}
	root, err := parseXML(body)
	if err != nil {
		return nil, err
	}
	var out []Invite
	for _, e := range root.find("Invite") {
		inv := Invite{
			ID: e.int("id"), Email: e.attr("email"), Username: e.attr("username"), Title: e.attr("friendlyName"),
			Thumb: e.attr("thumb"), Friend: e.flag("friend"), Home: e.flag("home"), Server: e.flag("server"),
			CreatedAt: e.int("createdAt"),
		}
		if inv.Title == "" {
			inv.Title = e.attr("title")
		}
		for _, s := range e.find("Server") {
			inv.Servers = append(inv.Servers, InviteServer{Name: s.attr("name"), MachineIdentifier: s.attr("machineIdentifier")})
		}
		out = append(out, inv)
	}
	return out, nil
}

// ServerSections is GET /api/servers/{machineId}: the sections a share can
// name, each with the id plex.tv gives it.
func (c *TV) ServerSections(ctx context.Context, machineID string) ([]Section, error) {
	body, err := c.do(ctx, http.MethodGet, "/api/servers/"+url.PathEscape(machineID), nil, nil, "application/xml")
	if err != nil {
		return nil, err
	}
	return sectionsIn(body)
}

func sectionsIn(body []byte) ([]Section, error) {
	root, err := parseXML(body)
	if err != nil {
		return nil, err
	}
	var out []Section
	for _, s := range root.find("Section") {
		out = append(out, sectionOf(s))
	}
	return out, nil
}

func sharePath(machineID string, shareID int64) string {
	return "/api/servers/" + url.PathEscape(machineID) + "/shared_servers/" + strconv.FormatInt(shareID, 10)
}

func flagStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// Invite is POST /api/servers/{machineId}/shared_servers, as python-plexapi's
// inviteFriend sends it (QFlix still invited by it, 2026-10).
func (c *TV) Invite(ctx context.Context, machineID string, req InviteRequest) error {
	shared := map[string]any{"library_section_ids": nonNil(req.SectionIDs)}
	if req.UserID != 0 {
		shared["invited_id"] = req.UserID
	} else {
		shared["invited_email"] = req.Email
	}
	body := map[string]any{
		"server_id":     machineID,
		"shared_server": shared,
		"sharing_settings": map[string]any{
			"allowSync":         flagStr(req.Settings.AllowSync),
			"allowCameraUpload": flagStr(req.Settings.AllowCameraUpload),
			// The retired channel plugins'. Live TV (allowTuners) is not
			// one of the v1 invite's settings: the first pass over the
			// accepted share sets it.
			"allowChannels":    "0",
			"filterMovies":     req.Settings.Movies.Encode(),
			"filterTelevision": req.Settings.Television.Encode(),
			"filterMusic":      req.Settings.Music.Encode(),
		},
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/servers/"+url.PathEscape(machineID)+"/shared_servers", body, "application/xml")
	return err
}

// shareJSON is a share in plex.tv's v2 JSON.
type shareJSON struct {
	ID           int64 `json:"id"`
	AllLibraries bool  `json:"allLibraries"`
	Invited      struct {
		Home bool `json:"home"`
	} `json:"invited"`
	SharingSettings map[string]any `json:"sharingSettings"`
	Libraries       []struct {
		ID    int64           `json:"id"`
		Key   json.RawMessage `json:"key"`
		Title string          `json:"title"`
		Type  string          `json:"type"`
	} `json:"libraries"`
}

// truthy is a sharingSettings value as a flag: plex.tv sends booleans, and
// allowTuners as a number.
func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x == "1" || strings.EqualFold(x, "true")
	}
	return false
}

// level is a sharingSettings value as a number: plex.tv sends allowTuners
// as one, and a flag reads 0 or 1.
func level(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	if truthy(v) {
		return 1
	}
	return 0
}

func text(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// Share is GET /api/v2/shared_servers/{shareID}: the share's sections and
// settings.
func (c *TV) Share(ctx context.Context, shareID int64) (*Share, error) {
	body, err := c.do(ctx, http.MethodGet, sharePathV2(shareID), nil, nil, "application/json")
	if err != nil {
		return nil, err
	}
	var in shareJSON
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, fmt.Errorf("plex.tv: decode share %d: %w", shareID, err)
	}
	return in.share(shareID), nil
}

// share is the answer as a Share; id is the share asked for, which names
// it when the answer does not.
func (in shareJSON) share(id int64) *Share {
	set := in.SharingSettings
	if set == nil {
		set = map[string]any{}
	}
	sh := &Share{
		ID: cmpID(in.ID, id), AllLibraries: in.AllLibraries, Home: in.Invited.Home, raw: set,
		Settings: Settings{
			AllowSync: truthy(set["allowSync"]), AllowCameraUpload: truthy(set["allowCameraUpload"]), AllowTuners: truthy(set["allowTuners"]),
			Movies: ParseFilter(text(set["filterMovies"])), Television: ParseFilter(text(set["filterTelevision"])), Music: ParseFilter(text(set["filterMusic"])),
		},
	}
	for _, l := range in.Libraries {
		t := l.Type
		if t == "tvshow" {
			t = "show"
		}
		sh.Sections = append(sh.Sections, Section{ID: l.ID, Key: strings.Trim(string(l.Key), `"`), Title: l.Title, Type: t, Shared: true})
	}
	return sh
}

func cmpID(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

// UpdateShare is POST /api/v2/shared_servers/{shareID}: the sections the
// share holds and its settings, the two keys plex.tv's web client sends.
// Every library, those added later too, is no section named: plex.tv keeps
// a share as allLibraries when librarySectionIds is empty and as a list
// when it is not, whatever else the body says (talos, 2026-12-16: a share
// sent every section id beside "allLibraries": true read allLibraries
// false, a list of the four). So all sends none of sectionIDs. The
// settings plex.tv sent for the share are sent back with Settings' laid
// over them, so a key Settings does not hold is kept; and a filter, or the
// part of one, that Settings leaves as the share has it is sent back as
// plex.tv wrote it (Filter.EncodeOver).
// allowTuners is a level at plex.tv and on or off in Settings: on keeps
// the level the share has (a member of the owner's Plex Home reads 2,
// Live TV and the DVR), and is 1 for a share that has none.
func (c *TV) UpdateShare(ctx context.Context, sh *Share, sectionIDs []int64, all bool, s Settings) error {
	set := make(map[string]any, len(sh.raw)+6)
	maps.Copy(set, sh.raw)
	tuners := 0
	if s.AllowTuners {
		tuners = max(1, level(sh.raw["allowTuners"]))
	}
	set["allowSync"] = s.AllowSync
	set["allowCameraUpload"] = s.AllowCameraUpload
	set["allowTuners"] = tuners
	for key, f := range map[string]*Filter{"filterMovies": &s.Movies, "filterTelevision": &s.Television, "filterMusic": &s.Music} {
		// A filter the update leaves as it is goes back as plex.tv sent
		// it, a null one as null.
		if held, isText := sh.raw[key].(string); isText || !f.Empty() {
			set[key] = f.EncodeOver(held)
		}
	}
	if all {
		sectionIDs = nil
	}
	body := map[string]any{
		"librarySectionIds": nonNil(sectionIDs),
		"settings":          set,
	}
	_, err := c.doJSON(ctx, http.MethodPost, sharePathV2(sh.ID), body, "application/json")
	return err
}

func sharePathV2(shareID int64) string {
	return "/api/v2/shared_servers/" + strconv.FormatInt(shareID, 10)
}

// CreateShare is POST /api/v2/shared_servers: a share of the server for a
// person plex.tv knows by id, as Plex Web makes one for a member of the
// owner's Plex Home (its bundle, 4.163.0: machineIdentifier, invitedId,
// librarySectionIds and settings, the settings every key a new share
// starts with). Such a share is held at once: a Home member accepts
// nothing. Every library is no section named, as in UpdateShare. Live TV
// asked for is level 1, as UpdateShare gives a share that has none. The
// answer is the share as plex.tv made it; a caller reads it again before
// judging it, since plex.tv can keep less than it is asked.
func (c *TV) CreateShare(ctx context.Context, machineID string, invitedID int64, sectionIDs []int64, all bool, s Settings) (*Share, error) {
	tuners := 0
	if s.AllowTuners {
		tuners = 1
	}
	if all {
		sectionIDs = nil
	}
	body := map[string]any{
		"machineIdentifier": machineID,
		"invitedId":         invitedID,
		"librarySectionIds": nonNil(sectionIDs),
		"settings": map[string]any{
			"allowSync":          s.AllowSync,
			"allowCameraUpload":  s.AllowCameraUpload,
			"allowChannels":      false,
			"allowSubtitleAdmin": false,
			"allowTuners":        tuners,
			"filterMovies":       s.Movies.Encode(),
			"filterTelevision":   s.Television.Encode(),
			"filterMusic":        s.Music.Encode(),
			"filterPhotos":       "",
		},
	}
	answer, err := c.doJSON(ctx, http.MethodPost, "/api/v2/shared_servers", body, "application/json")
	if err != nil {
		return nil, err
	}
	var in shareJSON
	if err := json.Unmarshal(answer, &in); err != nil {
		return nil, fmt.Errorf("plex.tv: decode the share made for %d: %w", invitedID, err)
	}
	if in.ID == 0 {
		return nil, fmt.Errorf("plex.tv: the share made for %d has no id", invitedID)
	}
	return in.share(in.ID), nil
}

func nonNil(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// RemoveShare is DELETE .../shared_servers/{shareID}.
func (c *TV) RemoveShare(ctx context.Context, machineID string, shareID int64) error {
	_, err := c.do(ctx, http.MethodDelete, sharePath(machineID, shareID), nil, nil, "application/xml")
	return err
}

// CancelInvite is DELETE /api/invites/requested/{id}?friend=&server=&home=,
// the flags as the invite carries them.
func (c *TV) CancelInvite(ctx context.Context, inv Invite) error {
	q := url.Values{
		"friend": {flagStr(inv.Friend)}, "server": {flagStr(inv.Server)}, "home": {flagStr(inv.Home)},
	}
	_, err := c.do(ctx, http.MethodDelete, "/api/invites/requested/"+strconv.FormatInt(inv.ID, 10), q, nil, "application/xml")
	return err
}

// OwnerAccount is the account a TV's token belongs to: the server's owner.
type OwnerAccount struct {
	ID       int64
	Username string
	// Title is the name the account shows, and Thumb its profile image's
	// address at plex.tv.
	Title, Thumb string
}

// Owner is the token's account: its id, its username, the name it shows
// and its profile image (GET /api/v2/user).
func (c *TV) Owner(ctx context.Context) (OwnerAccount, error) {
	body, err := c.do(ctx, http.MethodGet, "/api/v2/user", nil, nil, "application/json")
	if err != nil {
		return OwnerAccount{}, err
	}
	var out struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Title    string `json:"title"`
		Thumb    string `json:"thumb"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return OwnerAccount{}, fmt.Errorf("plex.tv: decode owner: %w", err)
	}
	return OwnerAccount{ID: out.ID, Username: out.Username, Title: out.Title, Thumb: out.Thumb}, nil
}

// MaxAvatarBytes is the largest profile image SetAvatar sends: Plex Web
// sends a PNG of at most 1024 pixels a side, which this holds several
// times over.
const MaxAvatarBytes = 4 << 20

// ErrAvatar is an image SetAvatar does not send: empty, larger than
// MaxAvatarBytes, or neither a PNG nor a JPEG.
var ErrAvatar = errors.New("plex.tv: not a profile image")

// SetAvatar sets a profile image as Plex Web does (seen in its 4.163.0
// bundle, 2026-12-30): PUT /api/v2/user as multipart/form-data, the image
// in the part "avatar". member is the id of a managed member of the
// owner's Plex Home, sent as "userId"; 0 sets the image of the token's own
// account. An account with a sign-in of its own that is not the token's
// has no image anyone else can set. image is a PNG or a JPEG of at most
// MaxAvatarBytes; plex.tv answers the image's new address only in the
// account's next read (Owner, ListHome), as Plex Web reads it.
func (c *TV) SetAvatar(ctx context.Context, member int64, image []byte) error {
	if len(image) == 0 || len(image) > MaxAvatarBytes {
		return fmt.Errorf("%w: %d bytes", ErrAvatar, len(image))
	}
	name, kind := "avatar.png", http.DetectContentType(image)
	switch kind {
	case "image/png":
	case "image/jpeg":
		name = "avatar.jpg"
	default:
		return fmt.Errorf("%w: it is %s, neither a PNG nor a JPEG", ErrAvatar, kind)
	}
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	head := textproto.MIMEHeader{}
	head.Set("Content-Disposition", `form-data; name="avatar"; filename="`+name+`"`)
	head.Set("Content-Type", kind)
	part, err := form.CreatePart(head)
	if err == nil {
		_, err = part.Write(image)
	}
	if err == nil && member != 0 {
		err = form.WriteField("userId", strconv.FormatInt(member, 10))
	}
	if err == nil {
		err = form.Close()
	}
	if err != nil {
		return fmt.Errorf("plex.tv: write a profile image's form: %w", err)
	}
	_, err = c.send(ctx, http.MethodPut, "/api/v2/user", nil, &b, form.FormDataContentType(), "application/json")
	return err
}

// The restriction profiles plex.tv gives a managed member of a Home
// ("Younger Kid", "Older Kid" and "Teen" in Plex Web); a member with none
// is unrestricted.
const (
	ProfileYoungerKid = "little_kid"
	ProfileOlderKid   = "older_kid"
	ProfileTeen       = "teen"
)

// ValidRestrictionProfile reports whether p is no profile (empty) or one
// of the three plex.tv has.
func ValidRestrictionProfile(p string) bool {
	switch p {
	case "", ProfileYoungerKid, ProfileOlderKid, ProfileTeen:
		return true
	}
	return false
}

// ErrMemberExists is a managed member CreateManaged's caller refused to
// make because the Home has a member of that name. plex.tv's own answer
// for a name its Home already has was not seen.
var ErrMemberExists = errors.New("plex.tv: the Plex Home has a member of that name")

// CreateManaged makes a managed member of the owner's Plex Home: a profile
// with no Plex account of its own. Wire shape read from Plex Web 4.163.0's
// own bundle (2026-12-30): POST /api/v2/home/users/restricted with the
// parameters in the query string and an empty body, friendlyName and,
// only when a restriction profile is chosen, restrictionProfile (Plex Web
// sends none for "unrestricted"). Plex Web reads the new member's id from
// the answer. profile is empty or one of the Profile constants.
//
// A 2xx answer whose body does not decode, or names no id, is still a
// success and answers a member with the name alone: the call is not
// idempotent, so a caller that retried would make a second member, and the
// Home's next read has this one.
func (c *TV) CreateManaged(ctx context.Context, name, profile string) (HomeMember, error) {
	if name == "" {
		return HomeMember{}, errors.New("plex.tv: a managed member needs a name")
	}
	if !ValidRestrictionProfile(profile) {
		return HomeMember{}, errors.New("plex.tv: not a restriction profile")
	}
	q := url.Values{"friendlyName": {name}}
	if profile != "" {
		q.Set("restrictionProfile", profile)
	}
	body, err := c.do(ctx, http.MethodPost, "/api/v2/home/users/restricted", q, nil, "application/json")
	if err != nil {
		return HomeMember{}, err
	}
	var in struct {
		ID           int64  `json:"id"`
		UUID         string `json:"uuid"`
		Title        string `json:"title"`
		FriendlyName string `json:"friendlyName"`
		Thumb        string `json:"thumb"`
		Protected    bool   `json:"protected"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.ID == 0 {
		return HomeMember{Title: name, Managed: true}, nil //nolint:nilerr // made, whatever the answer says
	}
	return HomeMember{
		ID: in.ID, UUID: in.UUID, Title: cmp.Or(in.Title, in.FriendlyName, name),
		Thumb: in.Thumb, Managed: true, Protected: in.Protected,
	}, nil
}

func (c *TV) doJSON(ctx context.Context, method, path string, body any, accept string) ([]byte, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return c.do(ctx, method, path, nil, bytes.NewReader(b), accept)
}

// do makes one request of plex.tv, its body JSON when it has one, and
// returns the body of a 2xx answer.
func (c *TV) do(ctx context.Context, method, path string, q url.Values, body io.Reader, accept string) ([]byte, error) {
	return c.send(ctx, method, path, q, body, "application/json", accept)
}

// send is do for a body of any content type.
func (c *TV) send(ctx context.Context, method, path string, q url.Values, body io.Reader, contentType, accept string) (_ []byte, err error) {
	ctx, span := tracing.Start(ctx, "plextv."+method)
	defer func() {
		if err != nil {
			tracing.RecordError(span, err)
		}
		span.End()
	}()
	base := c.BaseURL
	if base == "" {
		base = DefaultURL
	}
	u := strings.TrimRight(base, "/") + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("X-Plex-Product", "clustarr")
	clientID := c.ClientID
	if clientID == "" {
		clientID = DefaultClientID
	}
	req.Header.Set("X-Plex-Client-Identifier", clientID)
	if c.Token != nil {
		t, err := c.Token(ctx)
		if err != nil {
			return nil, fmt.Errorf("plex.tv %s %s: %w", method, path, err)
		}
		req.Header.Set("X-Plex-Token", t)
	}
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	hc := c.HTTP
	if hc == nil {
		hc = defaultHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		// A client's error names the whole address, query and all, and a
		// query may hold a secret (a profile switch's PIN): the method and
		// path say which request it was.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return nil, fmt.Errorf("plex.tv %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("plex.tv %s %s: read: %w", method, path, err)
	}
	if len(answer) > maxBody {
		return nil, fmt.Errorf("plex.tv %s %s: response too large", method, path)
	}
	if resp.StatusCode >= 300 {
		snippet := strings.TrimSpace(string(answer))
		if len(snippet) > 256 {
			snippet = snippet[:256] + "…"
		}
		return nil, &StatusError{Method: method, Path: path, Status: resp.StatusCode, Body: snippet}
	}
	return answer, nil
}
