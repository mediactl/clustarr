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

package plex_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/importlist"
	"github.com/mediactl/clustarr/pkg/importlist/plex"
)

// A title on a member's watchlist, as Plex Discover lists it.
type listed struct {
	title string
	year  int32
	typ   string // movie or show
	tmdb  string
}

// member is one entry of a Plex Home, with the watchlist Plex keeps for it.
type member struct {
	uuid, title                       string
	admin, managed, guest, protected_ bool
	// pin is what a switch to a protected member must send.
	pin       string
	watchlist []listed
}

// plexCloud stands in for the two hosts a Home asks: plex.tv (the Home's
// members, a profile switch) and Plex Discover (a watchlist, by the token
// it is asked with). The answers have the shape plex.tv and Discover gave
// the owner's Home on 2026-12-30: /api/v2/home/users' users with uuid,
// title, admin, restricted, guest and protected; a switch answering 201
// with the member's uuid and authToken; a refusal as {"errors":[{code,
// message, status}]}.
type plexCloud struct {
	t       *testing.T
	home    []member
	homeErr int            // status the Home's list answers, 0 for the list
	fail    map[string]int // "switch:<uuid>" or "watchlist:<uuid>" -> status
	stale   string         // a uuid whose token is refused until it is switched to again
	// pins are the PINs the list is given, by member name.
	pins map[string]string

	mu       sync.Mutex
	switched []string // uuids, in the order asked
	sentPINs []string // "<uuid>=<pin>" of each switch that sent one
	readWith []string // tokens the watchlist was asked with
}

const adminToken = "admin-token"

func (c *plexCloud) serve() string {
	mux := http.NewServeMux()
	refuse := func(w http.ResponseWriter, status int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"code": 1001, "message": "refused", "status": status}}})
	}
	authed := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("X-Plex-Token") != adminToken {
			refuse(w, http.StatusUnauthorized)
			return false
		}
		if r.Header.Get("X-Plex-Client-Identifier") != plex.HomeClientID {
			refuse(w, http.StatusBadRequest)
			return false
		}
		return true
	}
	mux.HandleFunc("GET /api/v2/home/users", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		if c.homeErr != 0 {
			refuse(w, c.homeErr)
			return
		}
		users := make([]map[string]any, 0, len(c.home))
		for i, m := range c.home {
			users = append(users, map[string]any{
				"id": 900000000 + i, "uuid": m.uuid, "title": m.title, "friendlyName": m.title,
				"username": "", "email": "", "thumb": "https://plex.tv/users/" + m.uuid + "/avatar",
				"hasPassword": !m.managed, "restricted": m.managed, "restrictionProfile": nil,
				"admin": m.admin, "guest": m.guest, "protected": m.protected_,
			})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": 5400000, "name": "home", "guestEnabled": false, "subscription": true, "users": users})
	})
	mux.HandleFunc("POST /api/v2/home/users/{uuid}/switch", func(w http.ResponseWriter, r *http.Request) {
		if !authed(w, r) {
			return
		}
		uuid := r.PathValue("uuid")
		pin := r.URL.Query().Get("pin")
		c.mu.Lock()
		c.switched = append(c.switched, uuid)
		if c.stale == uuid {
			c.stale = ""
		}
		if r.URL.Query().Has("pin") {
			c.sentPINs = append(c.sentPINs, uuid+"="+pin)
		}
		c.mu.Unlock()
		if status := c.fail["switch:"+uuid]; status != 0 {
			refuse(w, status)
			return
		}
		for _, m := range c.home {
			if m.uuid != uuid {
				continue
			}
			if m.protected_ && pin != m.pin {
				// As other clients record plex.tv's answer to a wrong or
				// missing PIN (the design's §8).
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"code": 1041, "message": "Invalid PIN", "status": 403}}})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"uuid": uuid, "title": m.title, "authToken": "token-of-" + uuid, "home": true, "restricted": m.managed})
			return
		}
		refuse(w, http.StatusNotFound)
	})
	mux.HandleFunc("GET /library/sections/watchlist/all", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		token := q.Get("X-Plex-Token")
		c.mu.Lock()
		c.readWith = append(c.readWith, token)
		c.mu.Unlock()
		uuid, ok := strings.CutPrefix(token, "token-of-")
		if !ok {
			refuse(w, http.StatusUnauthorized)
			return
		}
		if uuid == c.stale {
			refuse(w, http.StatusUnauthorized)
			return
		}
		if status := c.fail["watchlist:"+uuid]; status != 0 {
			refuse(w, status)
			return
		}
		want := map[string]string{"1": "movie", "2": "show"}[q.Get("type")]
		md := []map[string]any{}
		for _, m := range c.home {
			if m.uuid != uuid {
				continue
			}
			for _, l := range m.watchlist {
				if l.typ == want {
					md = append(md, map[string]any{
						"title": l.title, "year": l.year, "type": l.typ, "guid": "plex://" + l.typ + "/" + l.tmdb,
						"Guid": []map[string]string{{"id": "tmdb://" + l.tmdb}},
					})
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{"size": len(md), "totalSize": len(md), "Metadata": md}})
	})
	srv := httptest.NewServer(mux)
	c.t.Cleanup(srv.Close)
	return srv.URL
}

func (c *plexCloud) list(kind commonv1.MediaKind, members ...string) *plex.Home {
	c.t.Helper()
	url := c.serve()
	h, err := plex.NewHome("home-watchlists", kind, importlist.PlexConfig{Managed: true, Members: members, PINs: c.pins}, adminToken,
		plex.WithBaseURL(url), plex.WithTVBaseURL(url))
	require.NoError(c.t, err)
	return h
}

func titles(items []importlist.Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.Title)
	}
	return out
}

// aHome is an owner, two managed members who both want one film, a member
// with an account of their own, and the Home's guest profile.
func aHome() []member {
	return []member{
		{uuid: "a0", title: "Owner", admin: true, watchlist: []listed{{"The Owner's Film", 2001, "movie", "1"}}},
		{uuid: "b1", title: "Robin", managed: true, watchlist: []listed{
			{"Dune", 2021, "movie", "438631"}, {"Paddington 2", 2017, "movie", "346648"}, {"Bluey", 2018, "show", "82728"},
		}},
		{uuid: "c2", title: "Alex", watchlist: []listed{{"A Grown-up's Film", 1999, "movie", "2"}}},
		{uuid: "d3", title: "Sam", managed: true, watchlist: []listed{{"Dune", 2021, "movie", "438631"}, {"Coco", 2017, "movie", "354912"}}},
		{uuid: "e4", title: "Guest", managed: true, guest: true, watchlist: []listed{{"A Guest's Film", 2010, "movie", "3"}}},
	}
}

func TestEveryManagedMembersWatchlistIsReadWithItsOwnTokenAndMerged(t *testing.T) {
	cloud := &plexCloud{t: t, home: aHome()}
	items, err := cloud.list(commonv1.MediaKindMovie).Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Paddington 2", "Coco"}, titles(items),
		"each managed member's films in the Home's order, a film two of them want once")
	assert.Equal(t, importlist.ExternalIDs{TMDB: "438631"}, items[0].ExternalIDs)
	assert.Equal(t, []string{"b1", "d3"}, cloud.switched,
		"nobody but a managed member is switched to: not the owner, a member with an account, or the guest profile")
	assert.Equal(t, []string{"token-of-b1", "token-of-d3"}, cloud.readWith,
		"a watchlist is read with its member's token, never the administrator's")
}

func TestAHomeListOfSeriesAsksForShows(t *testing.T) {
	cloud := &plexCloud{t: t, home: aHome()}
	items, err := cloud.list(commonv1.MediaKindSeries).Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Bluey"}, titles(items))
}

func TestNamedMembersAreTheOnlyOnesRead(t *testing.T) {
	cloud := &plexCloud{t: t, home: aHome()}
	items, err := cloud.list(commonv1.MediaKindMovie, " sam ").Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Coco"}, titles(items), "a name is the Home's, whatever its case")
	assert.Equal(t, []string{"d3"}, cloud.switched)

	// The guest profile is read when it is named.
	cloud = &plexCloud{t: t, home: aHome()}
	items, err = cloud.list(commonv1.MediaKindMovie, "Guest").Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"A Guest's Film"}, titles(items))
}

func TestAHomeWithNoManagedMemberIsAnEmptyList(t *testing.T) {
	cloud := &plexCloud{t: t, home: aHome()[:1]}
	items, err := cloud.list(commonv1.MediaKindMovie).Fetch(t.Context())
	require.NoError(t, err)
	assert.Empty(t, items)
	assert.Empty(t, cloud.switched)
}

// A list read short of a member would read as that member's titles having
// left it, so whatever stops one member stops the fetch.
func TestWhatStopsOneMemberFailsTheWholeFetch(t *testing.T) {
	protected := func() []member {
		h := aHome()
		h[3].protected_, h[3].pin = true, "0420" // Sam
		return h
	}
	twins := append(aHome(), member{uuid: "f5", title: "ROBIN", managed: true})
	cases := []struct {
		name     string
		cloud    *plexCloud
		members  []string
		is       error
		says     string
		switched []string
	}{
		{name: "a name the Home has no member of", cloud: &plexCloud{home: aHome()}, members: []string{"Robin", "Nobody"}, is: plex.ErrNoSuchMember, says: `"Nobody"`},
		{name: "a named member with an account of their own", cloud: &plexCloud{home: aHome()}, members: []string{"Alex"}, is: plex.ErrNotManaged, says: `"Alex"`},
		{name: "the owner named", cloud: &plexCloud{home: aHome()}, members: []string{"Owner"}, is: plex.ErrNotManaged, says: `"Owner"`},
		{name: "a name two managed members share", cloud: &plexCloud{home: twins}, members: []string{"robin"}, is: plex.ErrAmbiguousMember, says: `"robin"`},
		{name: "a member behind a PIN, nobody named", cloud: &plexCloud{home: protected()}, is: plex.ErrProtected, says: `"Sam"`},
		{name: "a member behind a PIN, named", cloud: &plexCloud{home: protected()}, members: []string{"Sam"}, is: plex.ErrProtected, says: `"Sam"`},
		{
			name: "a member behind a PIN, a PIN held for another member only", cloud: &plexCloud{home: protected(), pins: map[string]string{"Robin": "0420"}},
			is: plex.ErrProtected, says: `"Sam"`,
		},
		{
			name: "a member behind a PIN, the PIN held not the member's", cloud: &plexCloud{home: protected(), pins: map[string]string{"sam": "9173"}},
			is: plex.ErrPIN, says: `"Sam"`, switched: []string{"b1", "d3"},
		},
		{name: "plex.tv not answering for the Home", cloud: &plexCloud{home: aHome(), homeErr: http.StatusBadGateway}, says: "read the Plex Home"},
		{name: "plex.tv refusing the token for the Home", cloud: &plexCloud{home: aHome(), homeErr: http.StatusForbidden}, says: "read the Plex Home"},
		{name: "a switch plex.tv refuses", cloud: &plexCloud{home: aHome(), fail: map[string]int{"switch:d3": http.StatusForbidden}}, says: `"Sam"`, switched: []string{"b1", "d3"}},
		{name: "a watchlist Discover does not answer", cloud: &plexCloud{home: aHome(), fail: map[string]int{"watchlist:d3": http.StatusBadGateway}}, says: `"Sam"`, switched: []string{"b1", "d3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cloud.t = t
			items, err := tc.cloud.list(commonv1.MediaKindMovie, tc.members...).Fetch(t.Context())
			require.Error(t, err)
			assert.Empty(t, items, "no part of the list is answered")
			if tc.is != nil {
				require.ErrorIs(t, err, tc.is)
			}
			assert.Contains(t, err.Error(), tc.says)
			assert.NotContains(t, err.Error(), "token-of-", "no member's token is in an error")
			for _, pin := range tc.cloud.pins {
				assert.NotContains(t, err.Error(), pin, "no PIN is in an error")
			}
			assert.Equal(t, tc.switched, tc.cloud.switched, "nobody is switched to before the members are known to be readable")
		})
	}
}

// A member behind a PIN is switched to with the PIN the list holds for it,
// by the Home's name whatever its case, and nobody else is sent one: not a
// member with no PIN that the list holds one for all the same.
func TestAMemberBehindAPINIsReadWithThePINTheListHolds(t *testing.T) {
	h := aHome()
	h[3].protected_, h[3].pin = true, "0420" // Sam
	cloud := &plexCloud{t: t, home: h, pins: map[string]string{"SAM": "0420", "Robin": "1111", "Nobody": "2222"}}
	items, err := cloud.list(commonv1.MediaKindMovie).Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Paddington 2", "Coco"}, titles(items))
	assert.Equal(t, []string{"b1", "d3"}, cloud.switched)
	assert.Equal(t, []string{"d3=0420"}, cloud.sentPINs,
		"the PIN goes with its member's switch alone; one held for a member with none, or for nobody of the Home, is not sent")
}

// A merged title says whose watchlists hold it, in the Home's order, so
// what the list adds can say who asked.
func TestAMergedTitleNamesTheMembersWhoseWatchlistsHoldIt(t *testing.T) {
	cloud := &plexCloud{t: t, home: aHome()}
	items, err := cloud.list(commonv1.MediaKindMovie).Fetch(t.Context())
	require.NoError(t, err)
	require.Equal(t, []string{"Dune", "Paddington 2", "Coco"}, titles(items))
	assert.Equal(t, []string{"Robin", "Sam"}, items[0].RequestedBy, "a film two members want names both")
	assert.Equal(t, []string{"Robin"}, items[1].RequestedBy)
	assert.Equal(t, []string{"Sam"}, items[2].RequestedBy)

	// Who asked is no part of what makes two entries one title.
	alone := items[0]
	alone.RequestedBy = nil
	assert.Equal(t, alone.Key(), items[0].Key())
}

func TestAListsPINsAreReadFromItsSecretsText(t *testing.T) {
	good := []struct {
		name, text string
		want       map[string]string
	}{
		{name: "nothing", text: "  \n ", want: nil},
		{name: "a line a member", text: "Robin: 1234\nSam: 0420\n", want: map[string]string{"Robin": "1234", "Sam": "0420"}},
		{name: "one line, commas", text: "Robin: 1234, Sam=0420", want: map[string]string{"Robin": "1234", "Sam": "0420"}},
		{name: "semicolons, quotes and a comment", text: "# the kids\n\"Robin\": '1234'; Sam = \"0420\"", want: map[string]string{"Robin": "1234", "Sam": "0420"}},
		{name: "a name with a colon in it", text: "Kid: the younger: 0007", want: map[string]string{"Kid: the younger": "0007"}},
		{name: "a JSON object", text: `{"Robin": "1234", "Sam": "0420"}`, want: map[string]string{"Robin": "1234", "Sam": "0420"}},
	}
	for _, tc := range good {
		t.Run(tc.name, func(t *testing.T) {
			got, err := plex.ParsePINs(tc.text)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
	bad := []struct{ name, text, says string }{
		{name: "a PIN with no member", text: "8431", says: "entry 1"},
		{name: "a member with no name", text: "Robin: 1234\n: 8431", says: "entry 2"},
		{name: "a PIN of five digits", text: "Robin: 84315", says: `"Robin"`},
		{name: "a PIN that is not digits", text: "Robin: 84a1", says: `"Robin"`},
		{name: "a member named twice", text: "Robin: 1234, robin: 8431", says: `"robin"`},
		{name: "a JSON PIN written as a number", text: `{"Robin": 8431}`, says: "each PIN a string"},
		{name: "a JSON list", text: `{"Robin": ["8431"]}`, says: "each PIN a string"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			got, err := plex.ParsePINs(tc.text)
			require.ErrorIs(t, err, plex.ErrPINs)
			assert.Nil(t, got)
			assert.Contains(t, err.Error(), tc.says)
			for _, digits := range []string{"8431", "84315", "84a1"} {
				assert.NotContains(t, err.Error(), digits, "what stood for a PIN is never repeated")
			}
		})
	}
}

// A member behind a PIN that the list does not name is not in its way.
func TestAProtectedMemberTheListDoesNotNameIsNotRead(t *testing.T) {
	h := aHome()
	h[3].protected_ = true // Sam
	cloud := &plexCloud{t: t, home: h}
	items, err := cloud.list(commonv1.MediaKindMovie, "Robin").Fetch(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []string{"Dune", "Paddington 2"}, titles(items))
	assert.Equal(t, []string{"b1"}, cloud.switched)
}

func TestAHomeListIsOfMoviesOrSeries(t *testing.T) {
	_, err := plex.NewHome("x", commonv1.MediaKindAlbum, importlist.PlexConfig{Managed: true}, adminToken)
	require.ErrorIs(t, err, plex.ErrUnsupportedKind)
}

// plex.tv answers a run of switches 429: the fetch of each kind, and every
// later one, reads on the tokens the first was given.
func TestHomesThatShareTokensSwitchToAMemberOnce(t *testing.T) {
	c := &plexCloud{t: t, home: aHome()}
	url := c.serve()
	var tokens plex.Tokens
	fetch := func(kind commonv1.MediaKind) []importlist.Item {
		h, err := plex.NewHome("home-watchlists", kind, importlist.PlexConfig{Managed: true}, adminToken,
			plex.WithBaseURL(url), plex.WithTVBaseURL(url), plex.WithTokens(&tokens))
		require.NoError(t, err)
		items, err := h.Fetch(t.Context())
		require.NoError(t, err)
		return items
	}
	films := fetch(commonv1.MediaKindMovie)
	fetch(commonv1.MediaKindSeries)
	assert.Equal(t, []string{"b1", "d3"}, c.switched)

	c.stale = "d3"
	assert.Equal(t, films, fetch(commonv1.MediaKindMovie), "a token refused is asked for again and the list read whole")
	assert.Equal(t, []string{"b1", "d3", "d3"}, c.switched)
}
