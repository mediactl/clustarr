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
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// A season's two searches (Wave S, Sonarr's season searches): the
// magnifier creates a Search with grabBest and spec.season, which the
// Series plans -- one paced query for the season, the best release for
// each wanted episode grabbed, packs preferred on a tie -- and the person
// an interactive season search, whose results open in the season's modal
// with season packs listed first. Each season header shows the Series'
// season search state as a badge.

// handleSeasonSearch serves POST
// /library/{namespace}/series/{name}/seasons/{n}/search: the season's
// magnifier, answered into #action-status as an episode's search is.
func (s *Server) handleSeasonSearch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 32)
	if err != nil || n < 0 {
		notFound(w, r)
		return
	}
	aerr := s.opts.Actions.SearchSeason(r.Context(), name, int32(n))
	s.finishActionWith(w, r, aerr, seasonSearchDone(int32(n)))
}

// seasonSearchDone is the magnifier's status line.
func seasonSearchDone(season int32) string {
	if season == 0 {
		return "Searching the specials"
	}
	return fmt.Sprintf("Searching season %d", season)
}

// handleSeasonInteractiveSearch serves POST
// /library/{namespace}/series/{name}/seasons/{n}/search/interactive: it
// starts an interactive season search and answers htmx with the season's
// modal, its results panel polling, season packs listed by default; a form
// post is sent to the panel's page. A series the library or the cache
// does not hold is not found, and nothing is created for it.
func (s *Server) handleSeasonInteractiveSearch(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 32)
	if err != nil || n < 0 {
		notFound(w, r)
		return
	}
	item, nb, ok := s.libraryItemAround(r.Context(), ns, string(mediakind.Series), name)
	if !ok {
		notFound(w, r)
		return
	}
	series, ok := s.getSeries(r.Context(), item.Ref.Name)
	if !ok {
		notFound(w, r)
		return
	}
	search, aerr := s.opts.Actions.InteractiveSeasonSearch(r.Context(), name, int32(n))
	if !isHTMX(r) {
		if aerr != nil {
			s.finishAction(w, r, aerr)
			return
		}
		http.Redirect(w, r, searchPanelURL(ns, search)+"?filter=packs", http.StatusSeeOther)
		return
	}
	var p views.SearchPanel
	if aerr != nil {
		p = views.SearchPanel{Phase: searchFailed, Failed: "the search was not started", Error: failureOf(r, aerr), Season: true}
	} else {
		p = searchPanel(ns, search, time.Now())
		p = withFilter(p, "")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.SeasonSearchModal(s.itemDetail(r.Context(), item, nb), seasonRow(ns, series, int32(n)), p).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render season search modal", "err", rerr)
	}
}

// withFilter is p under a season search's filter: "packs" or "all", the
// default packs. Any other Search lists all.
func withFilter(p views.SearchPanel, filter string) views.SearchPanel {
	if !p.Season {
		p.Filter = ""
		return p
	}
	switch filter {
	case "all", "packs":
		p.Filter = filter
	default:
		p.Filter = "packs"
	}
	return p
}

// withView is p as a request asks to see it: under a season search's
// filter (withFilter), and with the band of releases for other titles open
// under ?others=open. The panel's poll, filter and grab URLs carry both
// (views.SearchPanel.PollURL), since each swaps the whole panel: a grab
// made inside the band answers with the band still open.
func withView(p views.SearchPanel, q url.Values) views.SearchPanel {
	p = withFilter(p, q.Get("filter"))
	p.Others = q.Get("others") == "open"
	return p
}

// viewQuery is the part of a query that is the panel's view: the filter
// and the open band. A grab without htmx redirects to the panel's page
// under it, so the page it lands on is the one the button was pressed in.
func viewQuery(q url.Values) string {
	v := url.Values{}
	if f := q.Get("filter"); f == "all" || f == "packs" {
		v.Set("filter", f)
	}
	if q.Get("others") == "open" {
		v.Set("others", "open")
	}
	return v.Encode()
}

// seasonSearchBadge is a season's search badge from the Series' season
// search: Queued, Searching, or "Searched: N approved" with its age; zero
// for a season the state does not name, or one skipped, failed or
// canceled.
func seasonSearchBadge(series *pb.Series, number int32, now time.Time) views.SeasonSearchBadge {
	for _, se := range series.GetState().GetSeasonSearch().GetSeasons() {
		if se.GetNumber() != number {
			continue
		}
		switch se.GetPhase() {
		case seasonSearchQueued:
			return views.SeasonSearchBadge{Phase: se.GetPhase(), Label: "Queued", Title: "The season waits its turn in the series' search"}
		case seasonSearchSearching:
			return views.SeasonSearchBadge{Phase: se.GetPhase(), Label: "Searching", Title: "The season is being searched"}
		case seasonSearchAnswered:
			b := views.SeasonSearchBadge{Phase: se.GetPhase(), Label: views.SearchedLabel(se.GetApproved()), Approved: se.GetApproved()}
			if answered, ok := at(se.GetAnsweredAt()); ok {
				b.Title = fmt.Sprintf("%d releases, %d approved, %s ago", se.GetCandidates(), se.GetApproved(), ageLabel(now.Sub(answered)))
			}
			return b
		}
	}
	return views.SeasonSearchBadge{}
}
