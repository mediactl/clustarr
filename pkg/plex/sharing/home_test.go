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

package sharing_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/plex/sharing"
)

// homeWire is GET /api/v2/home/users as plex.tv answered it for a Home of
// its owner, a managed member under a restriction profile and a managed
// member made the day before from a Plex app (talos, 2026-12-29; the ids
// and names are changed).
const homeWire = `{"id":5400000,"name":"Owner's home","guestUserID":null,"guestUserUUID":null,"guestEnabled":false,"subscription":true,"users":[` +
	`{"id":300000001,"uuid":"aaaaaaaaaaaaaaaa","title":"Owner","username":"owner","email":"owner@example.com","friendlyName":null,"thumb":"https://plex.tv/users/aaaaaaaaaaaaaaaa/avatar?c=1","hasPassword":true,"restricted":false,"updatedAt":1700000000,"restrictionProfile":null,"admin":true,"guest":false,"protected":false},` +
	`{"id":800000002,"uuid":"bbbbbbbbbbbbbbbb","title":"Kid","username":null,"email":null,"friendlyName":"Kid","thumb":"https://plex.tv/users/bbbbbbbbbbbbbbbb/avatar?c=2","hasPassword":false,"restricted":true,"updatedAt":1795732281,"restrictionProfile":"little_kid","admin":false,"guest":false,"protected":false},` +
	`{"id":900000003,"uuid":"cccccccccccccccc","title":"Guest","username":null,"email":null,"friendlyName":"Guest","thumb":"https://plex.tv/users/cccccccccccccccc/avatar?c=3","hasPassword":false,"restricted":true,"updatedAt":1798429602,"restrictionProfile":null,"admin":false,"guest":false,"protected":false}]}`

func tvOf(t *testing.T, h http.HandlerFunc) *sharing.TV {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &sharing.TV{BaseURL: srv.URL, Token: func(context.Context) (string, error) { return "t", nil }}
}

func TestTheHomesMembersAreReadFromItsOwnList(t *testing.T) {
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v2/home/users" {
			http.NotFound(w, r)
			return
		}
		assert.NotEmpty(t, r.Header.Get("X-Plex-Client-Identifier"), "plex.tv's v2 calls want one")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, homeWire)
	})
	got, err := tv.ListHome(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.Equal(t, sharing.HomeMember{ID: 300000001, UUID: "aaaaaaaaaaaaaaaa", Title: "Owner", Username: "owner", Email: "owner@example.com", Thumb: "https://plex.tv/users/aaaaaaaaaaaaaaaa/avatar?c=1", Admin: true}, got[0])
	assert.Equal(t, sharing.HomeMember{ID: 900000003, UUID: "cccccccccccccccc", Title: "Guest", Thumb: "https://plex.tv/users/cccccccccccccccc/avatar?c=3", Managed: true}, got[2],
		"a managed member has a name and neither a username nor an email")
}

// Home is the same list for a caller that must tell "no Home" from "not
// answered": every refusal is its error, where ListHome reads some as none.
func TestHomeKeepsEveryRefusalThatListHomeReadsAsNoMembers(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusBadRequest, http.StatusForbidden, http.StatusUnauthorized, http.StatusBadGateway} {
		tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, `{"errors":[]}`, code) })
		_, err := tv.Home(t.Context())
		require.Error(t, err, "%d", code)
	}
}

// switchWire is POST /api/v2/home/users/<uuid>/switch as plex.tv answered
// the Home's administrator for a managed member (talos, 2026-12-30: 201,
// the member's whole account; the ids, names and token are changed and the
// fields nothing reads left out).
const switchWire = `{"id":800000002,"uuid":"bbbbbbbbbbbbbbbb","username":"","title":"Kid","email":"","friendlyName":"Kid","hasPassword":false,` +
	`"authToken":"member-token-0000001","home":true,"homeAdmin":false,"homeSize":3,"restricted":true,"restrictionProfile":"little_kid","protected":false,"guest":false}`

func TestAProfileSwitchAnswersTheMembersTokenAsTheAdministratorAsks(t *testing.T) {
	var asked []string
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Plex-Token")+" "+r.Header.Get("X-Plex-Client-Identifier"))
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/home/users/bbbbbbbbbbbbbbbb/switch" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, switchWire)
	})
	tv.ClientID = "a-device"
	token, err := tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "")
	require.NoError(t, err)
	assert.Equal(t, "member-token-0000001", token)
	assert.Equal(t, []string{"POST /api/v2/home/users/bbbbbbbbbbbbbbbb/switch t a-device"}, asked,
		"asked on the administrator's token, under the identifier the member's token is then kept by")

	// An answer for another member, or one with no token, is no token.
	_, err = tv.SwitchHome(t.Context(), "cccccccccccccccc", "")
	require.Error(t, err)
	_, err = tv.SwitchHome(t.Context(), "", "")
	require.Error(t, err, "no member asked for")
}

func TestAProfileSwitchPlexRefusesIsAnError(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusBadGateway} {
		tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"errors":[{"code":1041,"message":"x"}]}`, code)
		})
		token, err := tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "")
		require.Error(t, err, "%d", code)
		assert.Empty(t, token)
	}
	tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":800000002,"uuid":"bbbbbbbbbbbbbbbb"}`)
	})
	_, err := tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "")
	require.Error(t, err, "an answer with no token")
}

// A member behind a PIN is switched to with the PIN in the query, where a
// Plex app puts it (python-plexapi's switchHomeUser), and with none when
// the member has none.
func TestAProfileSwitchSendsAMembersPINInTheQueryAndNoneWithoutOne(t *testing.T) {
	var queries []string
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		body, _ := io.ReadAll(r.Body)
		assert.Empty(t, body, "the PIN is the query's, not a body's")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, switchWire)
	})
	token, err := tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "0420")
	require.NoError(t, err)
	assert.Equal(t, "member-token-0000001", token)
	_, err = tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "")
	require.NoError(t, err)
	assert.Equal(t, []string{"pin=0420", ""}, queries)
}

// plex.tv's 403 to a switch is the PIN's refusal, and neither that error
// nor one of a request that never arrived repeats the PIN or what plex.tv
// wrote back: an error goes to a log and to the list's status.
func TestARefusedPINIsErrPINAndNoErrorOfASwitchRepeatsThePIN(t *testing.T) {
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"errors":[{"code":1041,"message":"Invalid PIN `+r.URL.Query().Get("pin")+`","status":403}]}`)
	})
	_, err := tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "7391")
	require.ErrorIs(t, err, sharing.ErrPIN)
	assert.NotContains(t, err.Error(), "7391")
	assert.Contains(t, err.Error(), "1041", "the code plex.tv named is kept")

	_, err = tv.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "")
	require.ErrorIs(t, err, sharing.ErrPIN, "a member behind a PIN asked for with none")

	// A server that is gone: the client's own error names the address
	// asked, query and all.
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	down := &sharing.TV{BaseURL: gone.URL, Token: func(context.Context) (string, error) { return "t", nil }}
	_, err = down.SwitchHome(t.Context(), "bbbbbbbbbbbbbbbb", "7391")
	require.Error(t, err)
	require.NotErrorIs(t, err, sharing.ErrPIN)
	assert.NotContains(t, err.Error(), "7391")
	assert.NotContains(t, err.Error(), "pin=")
	assert.Contains(t, err.Error(), "/api/v2/home/users/bbbbbbbbbbbbbbbb/switch", "which request it was")
}

func TestAnAccountWithNoHomeHasNoMembersAndPlexNotAnsweringIsAnError(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusBadRequest, http.StatusForbidden} {
		tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, `{"errors":[]}`, code) })
		got, err := tv.ListHome(t.Context())
		require.NoError(t, err, "%d", code)
		assert.Empty(t, got)
	}
	for _, code := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway} {
		tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", code) })
		_, err := tv.ListHome(t.Context())
		require.Error(t, err, "%d: a pass that could not read the Home judges nobody as outside it", code)
	}
}

func TestAShareIsMadeForAPersonByIDAsPlexWebMakesOne(t *testing.T) {
	var sent map[string]any
	answer := `{"id":44500001,"machineIdentifier":"mach","accepted":true,"allLibraries":true,"invited":{"id":900000003,"home":true},` +
		`"libraries":[{"id":10,"key":3,"title":"Movies","type":"movie"}],` +
		`"sharingSettings":{"allowSync":true,"allowTuners":1,"allowSubtitleAdmin":false,"filterAll":null,"filterMovies":"label!=grown-ups","filterTelevision":"","filterMusic":""}}`
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v2/shared_servers" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &sent); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, answer)
	})
	want := sharing.Settings{AllowSync: true, AllowTuners: true}
	want.Movies, _ = want.Movies.WithExcluded(0, "grown-ups")

	sh, err := tv.CreateShare(t.Context(), "mach", 900000003, []int64{10, 11}, true, want)
	require.NoError(t, err)
	assert.EqualValues(t, 44500001, sh.ID)
	assert.True(t, sh.AllLibraries)
	assert.True(t, sh.Home)
	assert.True(t, sh.Settings.AllowTuners)

	assert.Equal(t, "mach", sent["machineIdentifier"])
	assert.EqualValues(t, 900000003, sent["invitedId"])
	assert.Equal(t, []any{}, sent["librarySectionIds"], "every library is no section named, and the key is sent")
	set, ok := sent["settings"].(map[string]any)
	require.True(t, ok, "%v", sent)
	assert.Equal(t, true, set["allowSync"])
	assert.Equal(t, false, set["allowCameraUpload"])
	assert.EqualValues(t, 1, set["allowTuners"])
	assert.Equal(t, "label!=grown-ups", set["filterMovies"])
	assert.Empty(t, set["filterTelevision"])
	_, invites := sent["invitedEmail"]
	assert.False(t, invites, "nobody is invited by a name")

	// Named libraries are sent as plex.tv's ids of them.
	_, err = tv.CreateShare(t.Context(), "mach", 900000003, []int64{10, 11}, false, want)
	require.NoError(t, err)
	assert.Equal(t, []any{float64(10), float64(11)}, sent["librarySectionIds"])

	// An answer that names no share is not one to read back.
	answer = `{"accepted":true}`
	_, err = tv.CreateShare(t.Context(), "mach", 900000003, nil, true, want)
	require.Error(t, err)
}

// createdWire is POST /api/v2/home/users/restricted's answer as the fields
// Plex Web reads are shaped (its 4.163.0 bundle; the values are made up).
const createdWire = `{"id":800000200,"uuid":"dddddddddddddddd","title":"Ava","friendlyName":"Ava","username":null,"email":null,` +
	`"thumb":"https://plex.tv/users/dddddddddddddddd/avatar?c=4","restricted":true,"restrictionProfile":"teen","home":true,"protected":false}`

func TestAManagedMemberIsMadeAsPlexWebMakesOne(t *testing.T) {
	type seen struct {
		method, path, body, client string
		query                      map[string][]string
	}
	var got []seen
	tv := tvOf(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = append(got, seen{r.Method, r.URL.Path, string(b), r.Header.Get("X-Plex-Client-Identifier"), r.URL.Query()})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, createdWire)
	})
	m, err := tv.CreateManaged(t.Context(), "Ava", sharing.ProfileTeen)
	require.NoError(t, err)
	assert.Equal(t, sharing.HomeMember{ID: 800000200, UUID: "dddddddddddddddd", Title: "Ava", Thumb: "https://plex.tv/users/dddddddddddddddd/avatar?c=4", Managed: true}, m)
	require.Len(t, got, 1)
	assert.Equal(t, http.MethodPost, got[0].method)
	assert.Equal(t, "/api/v2/home/users/restricted", got[0].path)
	assert.Equal(t, []string{"Ava"}, got[0].query["friendlyName"], "the parameters are in the query")
	assert.Equal(t, []string{"teen"}, got[0].query["restrictionProfile"])
	assert.Empty(t, got[0].body)
	assert.NotEmpty(t, got[0].client)

	// Unrestricted sends no profile at all.
	_, err = tv.CreateManaged(t.Context(), "Ben", "")
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.NotContains(t, got[1].query, "restrictionProfile")
	assert.Equal(t, []string{"Ben"}, got[1].query["friendlyName"])
}

func TestAManagedMemberIsNotAskedForWithNoNameOrAnUnknownProfile(t *testing.T) {
	calls := 0
	tv := tvOf(t, func(http.ResponseWriter, *http.Request) { calls++ })
	_, err := tv.CreateManaged(t.Context(), "", "")
	require.Error(t, err)
	_, err = tv.CreateManaged(t.Context(), "Ava", "toddler")
	require.Error(t, err)
	assert.Zero(t, calls)
	assert.True(t, sharing.ValidRestrictionProfile(""))
	assert.True(t, sharing.ValidRestrictionProfile(sharing.ProfileYoungerKid))
	assert.True(t, sharing.ValidRestrictionProfile(sharing.ProfileOlderKid))
	assert.False(t, sharing.ValidRestrictionProfile("Teen"))
}

// The call is not idempotent: an answer that is a success but unreadable is
// one, so a caller never retries into a second member.
func TestAManagedMemberMadeIsMadeWhateverTheAnswerSays(t *testing.T) {
	for _, body := range []string{"", "not json", `{"title":"x"}`} {
		tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
		m, err := tv.CreateManaged(t.Context(), "Ava", "")
		require.NoError(t, err, body)
		assert.Equal(t, sharing.HomeMember{Title: "Ava", Managed: true}, m, body)
	}
	tv := tvOf(t, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusUnprocessableEntity) })
	_, err := tv.CreateManaged(t.Context(), "Ava", "")
	require.Error(t, err)
}
