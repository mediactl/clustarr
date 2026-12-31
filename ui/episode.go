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
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/rankscore"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// An episode's details and its searches, Sonarr's episode details modal
// (2026-10-07): the episode's title opens the modal on its Details tab,
// the row's person icon on its Search tab with an interactive search
// running. An interactive search is a Search without grabBest
// (actions.InteractiveSearch) whose status.results the panel polls; its
// download button adds the release to spec.grab (actions.GrabRelease), the
// Search controller sends the pick to the item's owner as a manual
// Candidate (ADR-0019 §6.6), and status.grabbed names the grab entry the
// owner's grab planner made of it, or the owner's refusal. Every route
// serves htmx its component and anyone else a page. The /searches routes
// here serve every kind's interactive search (2026-11-10 design
// §9.2-§9.5): the panel carries the Search's kind, which picks its columns
// (views.SearchPanel.Columns), so an album's, an audiobook's, a book's or an
// issue's modal polls and grabs through the same two routes as an
// episode's and keeps its columns; nothing per kind exists beside them.

// handleEpisodeDetails serves GET /library/{namespace}/episode/{name}/details:
// the modal on its Details tab, or the Search tab with ?tab=search, to
// htmx, and the episode's page to anyone else.
func (s *Server) handleEpisodeDetails(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		s.renderEpisodePage(w, r, false)
		return
	}
	d, ok := s.episodeDetail(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if r.URL.Query().Get("tab") == "search" {
		d.Tab = "search"
	}
	s.renderEpisodeModal(w, r, d)
}

// handleInteractiveSearch serves POST
// /library/{namespace}/episode/{name}/search/interactive: it starts an
// interactive search for the episode and answers htmx with the episode's
// modal on its Search tab, the results panel polling; a form post is sent
// to the panel's page. An episode the cache does not hold is not found,
// and nothing is created for it.
func (s *Server) handleInteractiveSearch(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	d, ok := s.episodeDetail(r.Context(), ns, name)
	if !ok {
		notFound(w, r)
		return
	}
	panel, ok := s.startInteractiveSearch(w, r, ns, mediakind.Episode, name)
	if !ok {
		return
	}
	d.Tab, d.Search = "search", panel
	s.renderEpisodeModal(w, r, d)
}

// startInteractiveSearch starts an interactive search for the item
// kind/name, an episode's or a book's. For htmx it returns the results
// panel the item's modal shows on its Search tab, a failure to start
// rendered inside it. A form post it answers itself -- sent to the
// panel's page, or the failure -- and it returns false.
func (s *Server) startInteractiveSearch(
	w http.ResponseWriter, r *http.Request, ns string, kind mediakind.Kind, name string,
) (*views.SearchPanel, bool) {
	search, err := s.opts.Actions.InteractiveSearch(r.Context(), string(kind), name)
	if !isHTMX(r) {
		if err != nil {
			s.finishAction(w, r, err)
			return nil, false
		}
		http.Redirect(w, r, searchPanelURL(ns, search), http.StatusSeeOther)
		return nil, false
	}
	if err != nil {
		return &views.SearchPanel{Phase: searchFailed, Failed: "the search was not started", Error: failureOf(r, err)}, true
	}
	p := s.searchPanelFor(r.Context(), ns, search, time.Now())
	return &p, true
}

// handleSearchPanel serves GET /searches/{namespace}/{name}: an
// interactive search's results panel, which polls this route until it
// is settled, in the columns of the Search's kind. A Search that is gone
// (its TTL expired) answers a panel that says so and stops polling; one
// the data service did not answer for is asked for again.
func (s *Server) handleSearchPanel(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	search, found, away := s.getSearch(r.Context(), name)
	var p views.SearchPanel
	switch {
	case found:
		// A season search lists season packs unless ?filter=all (Wave S);
		// the band of other titles is open under ?others=open.
		p = withView(s.searchPanelFor(r.Context(), ns, search, time.Now()), r.URL.Query())
	case away:
		p = views.SearchPanel{Namespace: ns, Name: name, Poll: true}
	default:
		p = views.SearchPanel{Namespace: ns, Name: name, Gone: true}
	}
	s.renderSearchPanel(w, r, p, search.GetMedia().GetName())
}

// handleGrabRelease serves POST /searches/{namespace}/{name}/grab with a
// "guid" field: the interactive search's download button, every kind's. A
// release with a permanent rejection is grabbed with the override -- the
// button asked the person first. htmx gets the panel back, from the search
// as the grab left it, in the same columns; a failure is rendered in the
// panel.
func (s *Server) handleGrabRelease(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ns, name, guid := r.PathValue("namespace"), r.PathValue("name"), r.FormValue("guid")
	search, found, _ := s.getSearch(r.Context(), name)
	if !found {
		if !isHTMX(r) {
			notFound(w, r)
			return
		}
		s.renderSearchPanel(w, r, views.SearchPanel{Namespace: ns, Name: name, Gone: true}, "")
		return
	}

	var err error
	release, ok := resultByGUID(search.GetState().GetResults(), guid)
	if !ok {
		err = fmt.Errorf("%w: release %q is not in the search's results", actions.ErrInvalid, guid)
	} else {
		var grabbed *pb.Search
		if grabbed, err = s.opts.Actions.GrabRelease(r.Context(), name, guid, permanentlyRejected(release)); err == nil {
			search = grabbed
		}
	}
	if !isHTMX(r) {
		if err != nil {
			s.finishAction(w, r, err)
			return
		}
		target := searchPanelURL(ns, search)
		if q := viewQuery(r.URL.Query()); q != "" {
			target += "?" + q
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	p := withView(s.searchPanelFor(r.Context(), ns, search, time.Now()), r.URL.Query())
	if err != nil {
		p.Error = failureOf(r, err)
	}
	s.renderSearchPanel(w, r, p, search.GetMedia().GetName())
}

// renderEpisodeModal answers htmx with the episode's details modal.
func (s *Server) renderEpisodeModal(w http.ResponseWriter, r *http.Request, d views.EpisodeDetail) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.EpisodeModal(d).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render episode details", "err", err)
	}
}

// renderSearchPanel answers a results panel: the panel to htmx, a page
// titled by what was searched for otherwise.
func (s *Server) renderSearchPanel(w http.ResponseWriter, r *http.Request, p views.SearchPanel, item string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	view := views.SearchPanelView(p)
	if !isHTMX(r) {
		title := "Interactive search"
		if item != "" {
			title += ": " + item
		}
		view = views.SearchPage(p, title)
	}
	if err := view.Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render search panel", "err", err)
	}
}

// episodeDetail reads an episode and its series and builds the modal's
// view on its Details tab. False when the episode, its series' card or the
// reader is missing.
func (s *Server) episodeDetail(ctx context.Context, ns, name string) (views.EpisodeDetail, bool) {
	ep, ok := s.getEpisode(ctx, name)
	if !ok {
		return views.EpisodeDetail{}, false
	}
	item, ok := s.libraryItem(ctx, ns, string(mediakind.Series), ep.GetSeries())
	if !ok {
		return views.EpisodeDetail{}, false
	}
	series, haveSeries := s.getSeries(ctx, item.Ref.Name)
	container := "Series" // the one that keeps it unmonitored (episodeRowIn)
	if haveSeries {
		container = episodeContainer(series, ep.GetSeasonNumber())
	}
	d := views.EpisodeDetail{
		Row:         episodeRowIn(ns, ep, container, time.Now()),
		SeriesTitle: item.Title,
		SeriesURL:   views.DetailPath(item),
		Overview:    ep.GetOverview(),
		Runtime:     runtimeLabel(ep.GetRuntimeMinutes()),
		Tab:         "details",
	}
	if mf := episodeFile(ep); mf != nil {
		folder := ""
		if haveSeries {
			folder = series.GetState().GetPath()
		}
		row, _ := fileRowOf(folder, mf)
		d.File = &row
	}
	return d, true
}

// searchPanelFor is searchPanel with the facts of the item's kind the
// search's own state does not carry: an audiobook's runtime, read from the
// Audiobook, which its columns estimate each release's bitrate from
// (audiobookRuntimeMinutes), and the authors of a book or an audiobook,
// which its rows read a release's name by (views.SearchPanel.Creators).
// The authors are read only for a search with a result to name. Every
// other kind is searchPanel alone.
func (s *Server) searchPanelFor(ctx context.Context, ns string, search *pb.Search, now time.Time) views.SearchPanel {
	p := searchPanel(ns, search, now)
	switch ref := search.GetMedia(); ref.GetKind() {
	case pb.MediaKind_MEDIA_KIND_AUDIOBOOK:
		p.RuntimeMinutes = s.audiobookRuntimeMinutes(ctx, ns, ref.GetName())
		if len(p.Results) > 0 {
			p.Creators = s.audiobookCreators(ctx, ref.GetName())
		}
	case pb.MediaKind_MEDIA_KIND_BOOK:
		if len(p.Results) > 0 {
			p.Creators = s.bookCreators(ctx, ref.GetName())
		}
	}
	return p
}

// bookCreators are the names a book's author goes by, the Author's own
// first; nil for a book added alone, or one the store does not hold.
func (s *Server) bookCreators(ctx context.Context, name string) []string {
	b, ok := s.getBook(ctx, name)
	if !ok {
		return nil
	}
	return s.authorCreators(ctx, b.GetAuthor())
}

// audiobookCreators are an audiobook's authors as its metadata names
// them, else its Author's name.
func (s *Server) audiobookCreators(ctx context.Context, name string) []string {
	a, ok := s.getAudiobook(ctx, name)
	if !ok {
		return nil
	}
	var out []string
	for _, author := range a.GetMetadata().GetAuthors() {
		if n := author.GetName(); n != "" {
			out = append(out, n)
		}
	}
	if len(out) > 0 {
		return out
	}
	return s.authorCreators(ctx, a.GetAuthor())
}

// authorCreators is the name of the Author ref names, as its metadata
// gives it; nil for no ref, and for an author not read yet.
func (s *Server) authorCreators(ctx context.Context, ref string) []string {
	if ref == "" {
		return nil
	}
	a, ok := s.getAuthor(ctx, ref)
	if !ok {
		return nil
	}
	if n := a.GetMetadata().GetName(); n != "" {
		return []string{n}
	}
	return nil
}

// The words the search controller says a search's state in, as the panel
// names them (the Failed phase and the two conditions, which
// TestThePanelNamesASearchAsItsControllerDoes holds these to).
const (
	searchFailed          = "Failed"
	searchConditionFailed = "Failed"
	searchConditionReady  = "Ready"
)

// searchPanel is a search's results panel: its phase, the indexers' tally,
// the results in their ranked order -- approved, rejected, then the
// releases for other titles, collapsed (Wave S) -- and each one's grab. Its
// Kind is the item's, which picks the panel's columns. A season search's
// panel lists season packs by default (withFilter). It polls while the
// search has not answered, or a requested grab has no outcome yet. The ui
// sorts nothing beyond the controller's rank.
func searchPanel(ns string, search *pb.Search, now time.Time) views.SearchPanel {
	st := search.GetState()
	p := views.SearchPanel{
		Namespace: ns, Name: search.GetId(),
		Phase: word(st.GetPhase()), Indexers: len(st.GetIndexerOutcomes()),
		OtherTitles: int(st.GetOtherTitles()), Season: search.Season != nil,
	}
	if ref := search.GetMedia(); ref != nil {
		p.Kind = mediakind.Kind(lower(ref.GetKind()))
	}
	if p.Season {
		p.Filter = "packs"
	}
	if st.GetPhase() == pb.SearchPhase_SEARCH_PHASE_FAILED {
		p.Failed = "no reason given"
		for _, t := range []string{searchConditionFailed, searchConditionReady} {
			i := slices.IndexFunc(st.GetConditions(), func(c *pb.Condition) bool { return c.GetType() == t })
			if i >= 0 && st.GetConditions()[i].GetMessage() != "" {
				p.Failed = st.GetConditions()[i].GetMessage()
				break
			}
		}
	}
	for _, o := range st.GetIndexerOutcomes() {
		if o.GetState() == pb.IndexerOutcomeState_INDEXER_OUTCOME_STATE_TIMEOUT || o.GetState() == pb.IndexerOutcomeState_INDEXER_OUTCOME_STATE_ERROR {
			p.IndexerErrors++
		}
	}
	results := slices.Clone(st.GetResults())
	slices.SortStableFunc(results, func(a, b *pb.Release) int { return int(a.GetRank()) - int(b.GetRank()) })
	outstanding := false
	firstOther := len(results) - min(p.OtherTitles, len(results))
	for i, rd := range results {
		row := releaseRow(rd, now)
		row.Grab, row.GrabError = grabState(search, rd.GetGuid())
		row.OtherTitle = i >= firstOther
		outstanding = outstanding || row.Grab == "requested"
		if row.CoversSeason && !row.OtherTitle {
			p.Packs++
		}
		p.Results = append(p.Results, row)
	}
	p.Poll = p.Pending() || outstanding
	return p
}

// grabState is how a release's grab stands: "" when none was asked for,
// "requested" until the search's state settles it, then "grabbed" once it
// names the download the release became on the item's owner or "failed"
// with its error. An entry with neither is a pick the search controller
// has sent to the owner as a candidate and whose download or refusal is
// still to come (ADR-0019 §6.6), so it stays "requested" and the panel
// keeps polling.
func grabState(search *pb.Search, guid string) (state, reason string) {
	for _, g := range search.GetState().GetGrabbed() {
		if g.GetGuid() != guid {
			continue
		}
		switch {
		case g.GetError() != "":
			return "failed", g.GetError()
		case g.GetDownload() != "":
			return "grabbed", ""
		}
		return "requested", ""
	}
	if slices.Contains(search.GetGrab(), guid) {
		return "requested", ""
	}
	return "", ""
}

// releaseRow is one result in Sonarr's columns.
func releaseRow(rd *pb.Release, now time.Time) views.ReleaseRow {
	row := views.ReleaseRow{
		GUID: rd.GetGuid(), Protocol: lower(rd.GetProtocol()), Title: rd.GetTitle(), InfoURL: rd.GetInfoUrl(),
		Indexer: rd.GetIndexerName(), Size: rd.GetSizeBytes(), Languages: rd.GetLanguages(),
		Quality: qualityLabel(rd.GetQuality(), rd.GetRevision()), Group: rd.GetReleaseGroup(), Score: rd.GetFormatScore(), Formats: rd.GetMatchedFormats(),
		RankScore: rd.GetScore(),
		Approved:  rd.GetApproved(), Override: permanentlyRejected(rd),
		CoversSeason: rd.GetCoversSeason() || rd.GetReleaseType() == pb.ReleaseType_RELEASE_TYPE_SEASON_PACK,
		Parts:        len(rd.GetParts()),
	}
	if rd.GetScore() != 0 {
		row.ScoreParts = rankscore.Parts(rd.GetScore(), int(rd.GetFormatScore()))
	}
	if row.Indexer == "" {
		row.Indexer = rd.GetIndexer()
	}
	if at := rd.GetPublishedAt(); at != nil {
		row.Age = ageLabel(now.Sub(at.AsTime()))
	}
	if rd.GetProtocol() == pb.Protocol_PROTOCOL_TORRENT && (rd.Seeders != nil || rd.Leechers != nil) {
		row.Peers = fmt.Sprintf("%d/%d", rd.GetSeeders(), rd.GetLeechers())
	}
	for _, rej := range rd.GetRejections() {
		reason := rej.GetReason()
		if rej.GetType() == pb.RejectionType_REJECTION_TYPE_TEMPORARY {
			reason += " (temporary)"
		}
		row.Rejections = append(row.Rejections, reason)
	}
	return row
}

// permanentlyRejected is whether grabbing rd needs the override: the
// search controller grabs an approved or temporarily rejected release
// freely and asks for the override on any permanent rejection
// (search.resolveGrab).
func permanentlyRejected(rd *pb.Release) bool {
	if rd.GetApproved() {
		return false
	}
	return slices.ContainsFunc(rd.GetRejections(), func(r *pb.Rejection) bool {
		return r.GetType() == pb.RejectionType_REJECTION_TYPE_PERMANENT
	})
}

// resultByGUID finds a release in a search's results.
func resultByGUID(results []*pb.Release, guid string) (*pb.Release, bool) {
	i := slices.IndexFunc(results, func(r *pb.Release) bool { return r.GetGuid() == guid })
	if guid == "" || i < 0 {
		return nil, false
	}
	return results[i], true
}

// qualityLabel is the quality as Sonarr shows it, with a repack or a
// later version named: "WEBDL-1080p Proper", "Bluray-1080p v2".
func qualityLabel(q *pb.Quality, rev *pb.Revision) string {
	switch {
	case q.GetName() == "":
		return ""
	case rev.GetVersion() > 1 && rev.GetRepack():
		return q.GetName() + " Repack"
	case rev.GetVersion() > 1:
		return q.GetName() + " Proper"
	}
	return q.GetName()
}

// ageLabel is a release's age as Sonarr gives it: minutes under an hour,
// hours under a day, else days.
func ageLabel(d time.Duration) string {
	switch {
	case d < 0:
		return ""
	case d < time.Hour:
		return plural(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return plural(int(d.Hours()), "hour")
	default:
		return plural(int(d.Hours()/24), "day")
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// searchPanelURL is the Search's results page.
func searchPanelURL(ns string, search *pb.Search) string {
	return views.SearchPanel{Namespace: ns, Name: search.GetId()}.URL()
}
