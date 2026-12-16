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

package ui

import (
	"net/http"

	"github.com/mediactl/clustarr/pkg/auth"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// RecommendedPath is the signed-in person's recommendations (the
// recommendations design, 2026-12-16).
const RecommendedPath = views.RecommendedPath

// handleRecommended is the page of the signed-in person's
// recommendations: anyone signed in sees their own; an admin may also add.
func (s *Server) handleRecommended(w http.ResponseWriter, r *http.Request) {
	s.renderRecommended(w, r, http.StatusOK, "")
}

func (s *Server) renderRecommended(w http.ResponseWriter, r *http.Request, status int, failed string) {
	w.Header().Set("Cache-Control", "no-store")
	who, ok := principalOf(r.Context())
	if !ok || who.AccountID == 0 || s.opts.Data == nil || s.opts.Data.Recommendations == nil {
		http.Error(w, "recommendations need --auth-mode=plex", http.StatusNotFound)
		return
	}
	v := views.Recommended{Admin: who.Role.Allows(auth.RoleAdmin), Error: failed}
	list, err := s.opts.Data.Recommendations.List(r.Context(), &pb.ListRecommendationsRequest{PlexAccountId: who.AccountID})
	if err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "read recommendations", "err", err)
		v.Error = "Your recommendations could not be read; try again."
		status = http.StatusServiceUnavailable
	} else {
		v.Built, v.Model = list.GetBuilt(), list.GetModel()
		if list.GetBuiltAt() != nil {
			v.BuiltAt = list.GetBuiltAt().AsTime()
		}
		for _, it := range list.GetItems() {
			t := views.RecommendedTitle{
				Key: it.GetKey(), Kind: it.GetKind(), Title: it.GetTitle(), Year: it.GetYear(),
				Reason: it.GetReason(), Because: it.GetBecause(), Poster: s.searchArt.URL(it.GetPoster()),
			}
			switch {
			case it.GetInLibrary():
				v.InLibrary = append(v.InLibrary, t)
			case t.Kind == "series":
				v.Series = append(v.Series, t)
			default:
				v.Movies = append(v.Movies, t)
			}
		}
	}
	s.renderUsers(w, r, status, views.RecommendedPage(v))
}

// handleDismissRecommendation keeps one title out of the signed-in
// person's recommendations, then shows the page again.
func (s *Server) handleDismissRecommendation(w http.ResponseWriter, r *http.Request) {
	who, ok := principalOf(r.Context())
	if !ok || who.AccountID == 0 || who.basic {
		http.Error(w, "sign in with Plex to dismiss a recommendation", http.StatusForbidden)
		return
	}
	if err := s.opts.Actions.DismissRecommendation(r.Context(), who.AccountID, r.PostFormValue("key")); err != nil {
		logging.FromContext(r.Context()).ErrorContext(r.Context(), "dismiss a recommendation", "err", err)
		s.renderRecommended(w, r, http.StatusServiceUnavailable, "That title could not be dismissed; try again.")
		return
	}
	http.Redirect(w, r, RecommendedPath, http.StatusSeeOther)
}
