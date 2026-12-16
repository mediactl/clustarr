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


package plex

import (
	"net/http"
)

// MembersPath is the route, under a video root, that answers the guid
// each named Movie or Series is answered with: what cluster-plex resolves
// a normal PlexCollection's members to Plex items by (the recommendations
// design, 2026-12-16). It is clustarr's own route, no part of Plex's
// provider API: a member is named by its object's name, which Plex never
// sees, and since the library store (ADR-0024) there is no Kubernetes
// object for cluster-plex to read the name from.
const MembersPath = "/library/members"

// maxMembers caps the names one request may ask for: a collection's
// members (PlexMembers' 1000).
const maxMembers = 1000

// member is one answered name.
type member struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	GUID  string `json:"guid"`
	Title string `json:"title"`
	Year  int32  `json:"year,omitempty"`
}

// handleMembers answers GET {root}/library/members?name=a&name=b: each
// name of the root's kind (a Movie under the movies root, a Series under
// a TV root) with its guid. A name the library does not hold is left out.
func (h *handler) handleMembers(root rootDef) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		names := r.URL.Query()["name"]
		if len(names) > maxMembers {
			http.Error(w, "too many names", http.StatusRequestEntityTooLarge)
			return
		}
		idx, ok := h.index(w, r)
		if !ok {
			return
		}
		u := h.urlsFor(r, idx)
		ns := idx.Namespace()
		out := make([]member, 0, len(names))
		for _, name := range names {
			if root.tv {
				s, ok := idx.SeriesByName(ns, name)
				if !ok {
					continue
				}
				out = append(out, member{
					Name: name, Type: metadataTypeShow, Title: s.GetMetadata().GetTitle(), Year: s.GetMetadata().GetYear(),
					GUID: u.guid(root.identifier, metadataTypeShow, RatingKey(s.GetUid()), seriesPlexID(s)),
				})
				continue
			}
			m, ok := idx.MovieByName(ns, name)
			if !ok {
				continue
			}
			out = append(out, member{
				Name: name, Type: metadataTypeMovie, Title: m.GetMetadata().GetTitle(), Year: m.GetMetadata().GetYear(),
				GUID: u.guid(root.identifier, metadataTypeMovie, RatingKey(m.GetUid()), moviePlexID(m)),
			})
		}
		writeJSON(w, http.StatusOK, map[string]any{"MediaContainer": map[string]any{"size": len(out), "Metadata": out}})
	}
}
