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
	assert.Equal(t, sharing.HomeMember{ID: 300000001, Title: "Owner", Username: "owner", Email: "owner@example.com", Thumb: "https://plex.tv/users/aaaaaaaaaaaaaaaa/avatar?c=1", Admin: true}, got[0])
	assert.Equal(t, sharing.HomeMember{ID: 900000003, Title: "Guest", Thumb: "https://plex.tv/users/cccccccccccccccc/avatar?c=3"}, got[2],
		"a managed member has a name and neither a username nor an email")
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
