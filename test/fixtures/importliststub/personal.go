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

package importliststub

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/mediactl/clustarr/test/fixtures/tmdbstub"
)

// The personal Home is the recommender scenario's (test/e2e,
// personal_test.go): a Plex list of a Home's managed members whose Secret's
// token is PersonalToken is answered a Home of its own, in place of the
// recorded one, with one managed member, PersonalMember, whose watchlist
// holds PersonalWatchlist: films of tmdbstub's fixture family, which that
// scenario's library holds. The recorded Home's lists are not touched.
const (
	// PersonalToken is the plex.tv token that reads the personal Home.
	PersonalToken = "e2e-personal-token"
	// PersonalMember is the managed member's name, as the Plex Home gives
	// it (a name, and no username): the name an item of its watchlist is
	// asked for by.
	PersonalMember = "E2E Rec Teen"

	personalMemberUUID = "f6f6f6f6f6f6f6f6"
	personalOwnerUUID  = "a1a1a1a1a1a1a1a1"
)

// PersonalWatchlist are the TMDB ids on PersonalMember's watchlist: three
// of the fixture family's films.
var PersonalWatchlist = []int64{tmdbstub.FamilyFirst + 10, tmdbstub.FamilyFirst + 11, tmdbstub.FamilyFirst + 12}

// personalHome is plex.tv's Home for PersonalToken: the owner and the one
// managed member.
func personalHome() []map[string]any {
	return []map[string]any{{
		"id": 300000001, "uuid": personalOwnerUUID, "title": "Owner", "username": "owner", "email": "owner@example.com",
		"friendlyName": "Owner", "hasPassword": true, "restricted": false, "restrictionProfile": nil,
		"admin": true, "guest": false, "protected": false,
	}, {
		"id": 800000006, "uuid": personalMemberUUID, "title": PersonalMember, "username": "", "email": "",
		"friendlyName": PersonalMember, "hasPassword": false, "restricted": true, "restrictionProfile": nil,
		"admin": false, "guest": false, "protected": false,
	}}
}

// servePersonalHome answers GET /api/v2/home/users to PersonalToken.
func servePersonalHome(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": 5400001, "name": "Owner's home", "guestEnabled": false, "subscription": true, "users": personalHome(),
	})
}

// servePersonalWatchlist answers a watchlist read with PersonalMember's
// token: its films for type 1, none for shows.
func servePersonalWatchlist(w http.ResponseWriter, kind string) {
	meta := []map[string]any{}
	if kind != "2" {
		for _, id := range PersonalWatchlist {
			meta = append(meta, map[string]any{
				"ratingKey": fmt.Sprintf("%024x", id), "guid": fmt.Sprintf("plex://movie/%024x", id), "type": "movie",
				"title": tmdbstub.FamilyTitle(id), "year": tmdbstub.FamilyYear(id),
				"Guid": []map[string]string{{"id": fmt.Sprintf("tmdb://%d", id)}},
			})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"MediaContainer": map[string]any{
		"librarySectionID": "watchlist", "librarySectionTitle": "Watchlist", "offset": 0,
		"totalSize": len(meta), "size": len(meta), "Metadata": meta,
	}})
}

// handlePlexUser is sharing.TV.Owner's target, GET /api/v2/user: the
// account the token belongs to, as an own watchlist's list names it on
// every item (importlist/plex.WithOwnName). Every token is the recorded
// Home's owner's.
func (s *Server) handlePlexUser(w http.ResponseWriter, r *http.Request) {
	if !plexAsked(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": 300000001, "uuid": personalOwnerUUID, "username": "owner", "title": "Owner"})
}

// switchPersonal answers a switch to a member of the personal Home.
func (s *Server) switchPersonal(w http.ResponseWriter, uuid string) {
	for _, u := range personalHome() {
		if u["uuid"] != uuid {
			continue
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
