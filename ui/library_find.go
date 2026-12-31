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
	"slices"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// findLimit is how many matches the typeahead's dropdown lists.
const findLimit = 10

// handleLibraryFind answers the tab's typeahead (2026-10-01, after
// Sonarr's and Radarr's header search): the dropdown of the tab's
// monitored items matching ?q, asked of the data service. A blank query answers
// nothing, which empties and so hides the dropdown.
func (s *Server) handleLibraryFind(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return
	}
	items := s.findLibrary(r.Context(), string(tab), q)
	if err := views.LibraryFindResults(tab, q, items).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render library find", "err", err)
	}
}

// handleFind answers the top bar's search on a page that is no library tab
// (2026-10-06): the same dropdown over every tab's monitored items.
func (s *Server) handleFind(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		return
	}
	items := s.findLibrary(r.Context(), "", q)
	if err := views.LibraryFindResults("", q, items).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render library find", "err", err)
	}
}

// describeLimit is how many titles a description lists.
const describeLimit = 8

// handleDescribed answers the dropdown's second ask (the library search
// design, 2026-12-31): ?q as a description of a film or series, on ?tab or
// every tab. A title the dropdown already lists, close to ?q, is left out, and
// nothing is answered when nothing else is found or no agent answers.
func (s *Server) handleDescribed(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	query := r.URL.Query()
	q := strings.TrimSpace(query.Get("q"))
	if q == "" || s.opts.Data == nil || s.opts.Data.Library == nil {
		return
	}
	resp, err := s.opts.Data.Library.DescribeLibrary(r.Context(), &pb.DescribeLibraryRequest{Tab: query.Get("tab"), Description: q, Limit: describeLimit})
	if err != nil {
		// Unavailable is an install without it, or an agent that is slow.
		if status.Code(err) != codes.Unavailable && r.Context().Err() == nil {
			logging.FromContext(r.Context()).Error("find by a description", "err", err)
		}
		return
	}
	listed := s.findLibrary(r.Context(), query.Get("tab"), q)
	items := make([]cards.LibraryItem, 0, len(resp.GetItems()))
	for _, m := range resp.GetItems() {
		li := cards.ItemOf(s.opts.Namespace, m)
		if !slices.ContainsFunc(listed, func(l cards.LibraryItem) bool { return l.Kind == li.Kind && l.Ref == li.Ref }) {
			items = append(items, li)
		}
	}
	if err := views.LibraryDescribedResults(len(listed), items).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render what a description found", "err", err)
	}
}
