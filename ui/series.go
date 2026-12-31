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
	"net/http"
	"sort"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The series page and the season route (spec 2026-09-23-library-page-design,
// decision 3) read at request time from the data service (ADR-0028)
// rather than from an earlier snapshot:
// a season's episodes are fetched when it is first expanded, and after a
// toggle the component must show the value just written, not the one the
// last tick saw. Nothing here writes.

// isHTMX reports whether htmx made the request for a part of a page, in
// which case a route that also serves a full page serves the component
// alone. A boosted link's request (hx-boost on the shell's <body>,
// 2026-12-08, ui/assets/js/boost.js) is a navigation: it gets the page a
// browser's own would, and swaps its body in. So is htmx's history
// restore (HX-History-Restore-Request, a Back whose snapshot htmx does not
// hold): it puts the answer in place of the whole body, and a season's
// page that answered it with its episode list alone left no page body
// and no tab bar (R4-carried-review-726-10; boost.js used to drop the
// header from the request instead).
func isHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-Boosted") != "true" &&
		r.Header.Get("HX-History-Restore-Request") != "true"
}

// renderSeriesPage renders a Series' page for handleLibraryItem: the
// library card's header and one season component per season. With no
// reader (no cluster) it renders the header alone.
func (s *Server) renderSeriesPage(w http.ResponseWriter, r *http.Request, item cards.LibraryItem, nb around) {
	var seasons []views.SeasonRow
	if series, ok := s.getSeries(r.Context(), item.Ref.Name); ok {
		seasons = seasonRows(item.Ref.Namespace, series)
		// Each season's bar reads its episodes as their rows do: missing
		// (monitored, aired, no file) and in flight -- within the bound a
		// container's page reads its children to (maxContainerFiles);
		// over it the bars keep what is on disk, the counts say the rest.
		if st := series.GetState(); max(st.GetEpisodeCount(), st.GetEpisodeFileCount(), item.EpisodeFileCount) <= maxContainerFiles {
			if episodes, err := s.listEpisodes(r.Context(), series.GetId(), nil, false); err == nil {
				withSeasonCounts(seasons, episodes, time.Now())
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SeriesDetail(s.itemDetail(r.Context(), item, nb), seasons).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render series page", "err", err)
	}
}

// handleSeason serves GET /library/{namespace}/series/{name}/seasons/{n}:
// the episodes component to htmx, a full page to anyone else. A series the
// library does not list, a series the cache does not hold or a season
// that is not a number is not found.
func (s *Server) handleSeason(w http.ResponseWriter, r *http.Request) {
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
	// The season's episodes alone, each with its file: 12 to 26 a season,
	// where the series' every episode may be a thousand.
	season := int32(n)
	episodes, err := s.listEpisodes(r.Context(), name, &season, true)
	if err != nil {
		logging.FromContext(r.Context()).Error("list episodes for season page", "err", err)
		http.Error(w, "could not list episodes", http.StatusInternalServerError)
		return
	}
	rows := episodeRows(ns, episodes, name, season, episodeContainer(series, season), time.Now())

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if isHTMX(r) {
		if err := views.EpisodeRows(rows).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render episodes component", "err", err)
		}
		return
	}
	if err := views.SeasonPage(s.itemDetail(r.Context(), item, nb), seasonRow(ns, series, season), rows).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render season page", "err", err)
	}
}

// handleSetSeasonMonitored is the season toggle: POST
// /library/{namespace}/series/{name}/seasons/{n}/monitor with a "monitored"
// field. It calls Options.Actions.SetSeasonMonitored -- the one place a
// season's override is written -- and replies to htmx with the season's
// re-rendered header, from the Series the patch returned; to a form post it
// redirects like every other action. A failure from htmx is rendered inside
// the header, from the Series as it still stands.
func (s *Server) handleSetSeasonMonitored(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	n, perr := strconv.ParseInt(r.PathValue("n"), 10, 32)
	if perr != nil || n < 0 {
		notFound(w, r)
		return
	}
	monitored := r.FormValue("monitored") == "true"

	season, err := s.opts.Actions.SetSeasonMonitored(r.Context(), name, int32(n), monitored)
	if !isHTMX(r) {
		s.finishAction(w, r, err)
		return
	}
	// A failed toggle is a toast; the header stays as it was (an alert
	// drawn inside it broke the season's row).
	if err != nil {
		s.answerInPlace(w, r, err)
		return
	}
	// The header is drawn from the series as it now stands, with the
	// toggle as the service answered it.
	series, ok := s.getSeries(r.Context(), name)
	if !ok {
		series = &pb.Series{Id: name}
	}
	row := seasonRow(ns, series, int32(n))
	row.Monitored = season.GetMonitored()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.SeasonHeader(row).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render season header", "err", rerr)
	}
}

// replyEpisodeRow answers an htmx episode toggle with the row re-rendered:
// from the Episode the patch returned on success, or from the Episode as it
// still stands with the failure inside it.
func (s *Server) replyEpisodeRow(w http.ResponseWriter, r *http.Request, ns, name string, monitored bool, err error) {
	// A failed toggle is a toast; the row stays as it was (an alert drawn
	// inside the title cell broke the row and the season's header).
	if err != nil {
		s.answerInPlace(w, r, err)
		return
	}
	// The row is drawn from the episode as it now stands, with the toggle
	// as it was just set.
	ep, ok := s.getEpisode(r.Context(), name)
	if !ok {
		ep = &pb.Episode{Id: name}
	}
	ep.Monitored = &monitored
	container := "Series"
	if series, ok := s.getSeries(r.Context(), ep.GetSeries()); ok {
		container = episodeContainer(series, ep.GetSeasonNumber())
	}
	row := episodeRowIn(ns, ep, container, time.Now())
	if err != nil {
		row.Error = failureOf(r, err)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.EpisodeRowView(row).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render episode row", "err", rerr)
	}
}

// failureOf is an action's error as the component renders it, logged the
// way finishAction logs one.
func failureOf(r *http.Request, err error) views.ActionFailure {
	code, _ := actionErrorCode(err)
	logging.FromContext(r.Context()).Error("ui action failed", "err", err, "code", code)
	return views.ActionFailure{Code: code, Message: err.Error()}
}

// getSeries reads one Series of the data service; false when there is no
// service or no such series.
func (s *Server) getSeries(ctx context.Context, name string) (*pb.Series, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	got, err := s.opts.Data.Series.GetSeries(ctx, &pb.GetSeriesRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read a series for its page", "series", name, "err", err)
		}
		return nil, false
	}
	return got, true
}

// getEpisode reads one Episode with its file; false when there is no
// service or no such episode.
func (s *Server) getEpisode(ctx context.Context, name string) (*pb.Episode, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	got, err := s.opts.Data.Series.GetEpisode(ctx, &pb.GetEpisodeRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an episode for its page", "episode", name, "err", err)
		}
		return nil, false
	}
	return got, true
}

// listEpisodes lists one series' Episodes -- of one season when season is
// set, each with its file when files is -- a page at a time: the service
// selects them by their series, never a list of every episode there is.
func (s *Server) listEpisodes(ctx context.Context, series string, season *int32, files bool) ([]*pb.Episode, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.Episode
	req := &pb.ListEpisodesRequest{Series: series, SeasonNumber: season, IncludeFiles: files, PageSize: listPage}
	for {
		page, err := s.opts.Data.Series.ListEpisodes(ctx, req)
		if err != nil {
			return nil, err
		}
		out = append(out, page.GetEpisodes()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

// seasonRows projects a Series' seasons, from its rollup, in season
// order. The effective monitored flag is the setting when there is one:
// it is what a toggle just wrote, and the rollup catches up on the next
// reconcile.
func seasonRows(ns string, series *pb.Series) []views.SeasonRow {
	counted := series.GetState().GetSeasons()
	rows := make([]views.SeasonRow, 0, len(counted))
	for _, st := range counted {
		rows = append(rows, seasonRow(ns, series, st.GetNumber()))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	return rows
}

// withSeasonCounts fills each season's missing and in-flight episodes
// from the series' episodes, read by episodeStatus as their rows are, and
// marks every season Counted.
func withSeasonCounts(seasons []views.SeasonRow, episodes []*pb.Episode, now time.Time) {
	at := map[int32]int{}
	for i, s := range seasons {
		at[s.Number] = i
		seasons[i].Counted = true
	}
	for _, ep := range episodes {
		j, ok := at[ep.GetSeasonNumber()]
		if !ok {
			continue
		}
		switch episodeStatus(ep, monitoredOrDefault(ep.Monitored), now).Kind {
		case "missing":
			seasons[j].Missing++
		case "downloading", "pending":
			seasons[j].Downloading++
		}
	}
}

// seasonRow is one season of series, by number; a season the rollup does
// not know yet still renders, with no counts.
func seasonRow(ns string, series *pb.Series, number int32) views.SeasonRow {
	row := views.SeasonRow{Series: series.GetId(), Namespace: ns, Number: number, Monitored: true, Title: seasonName(series, number)}
	for _, st := range series.GetState().GetSeasons() {
		if st.GetNumber() == number {
			row.Monitored, row.Episodes, row.Files, row.SizeBytes = st.GetMonitored(), st.GetEpisodeCount(), st.GetEpisodeFileCount(), st.GetSizeBytes()
			if next, ok := at(st.GetNextAiring()); ok {
				row.NextAiring = next.Format("Jan 2, 2006")
			}
		}
	}
	for _, sp := range series.GetSeasons() {
		if sp.GetNumber() == number && sp.Monitored != nil {
			row.Monitored = sp.GetMonitored()
		}
	}
	row.Search = seasonSearchBadge(series, number, time.Now())
	return row
}

// episodeRows keeps the episodes of one season of one series, in episode
// order, each with the file the service answered it with.
func episodeRows(ns string, episodes []*pb.Episode, series string, season int32, container string, now time.Time) []views.EpisodeRow {
	var rows []views.EpisodeRow
	for _, ep := range episodes {
		if ep.GetSeries() != series || ep.GetSeasonNumber() != season {
			continue
		}
		rows = append(rows, episodeRowIn(ns, ep, container, now))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	return rows
}

// episodeContainer is which of an episode's containers keeps it from
// being searched while its own flag is on: "Series" when the series is
// off, else "Season" when its season is, else "Series" (R4-content-B3:
// Series when it is not known).
func episodeContainer(series *pb.Series, season int32) string {
	if monitoredOrDefault(series.Monitored) && !seasonMonitored(series, season) {
		return "Season"
	}
	return "Series"
}

// seasonMonitored is a season's flag as its row reads it (seasonRow): the
// spec's override, else the status', else on.
func seasonMonitored(series *pb.Series, number int32) bool {
	on := true
	for _, st := range series.GetState().GetSeasons() {
		if st.GetNumber() == number {
			on = st.GetMonitored()
		}
	}
	for _, sp := range series.GetSeasons() {
		if sp.GetNumber() == number && sp.Monitored != nil {
			on = sp.GetMonitored()
		}
	}
	return on
}

// episodeRow is one episode's row in Sonarr's season table; its file
// columns are its file's when the episode was read with one, and empty
// otherwise. Its container is not known here: an episode its container
// keeps unmonitored reads "Series Unmonitored" (episodeRowIn).
func episodeRow(ns string, ep *pb.Episode, now time.Time) views.EpisodeRow {
	return episodeRowIn(ns, ep, "Series", now)
}

// episodeRowIn is episodeRow with the container that keeps the episode
// unmonitored when its own flag is on ("Season" or "Series",
// episodeContainer).
func episodeRowIn(ns string, ep *pb.Episode, container string, now time.Time) views.EpisodeRow {
	st := ep.GetState()
	row := views.EpisodeRow{
		Namespace: ns, Name: ep.GetId(), Series: ep.GetSeries(),
		Season: ep.GetSeasonNumber(), Number: ep.GetEpisodeNumber(),
		Title: ep.GetTitle(), FinaleType: ep.GetFinaleType(), Monitored: monitoredOrDefault(ep.Monitored),
		HasFile: st.GetHasFile(), Phase: word(st.GetPhase()),
	}
	if aired, ok := at(ep.GetAirDate()); ok {
		row.AirDate = aired.Format(time.DateOnly)
		row.AirDateLabel = relativeDate(aired, now)
	}
	row.Quality = st.GetFileQuality().GetName()
	row.Audio = audioNote(st.GetAudio())
	row.File = episodeFileCells(episodeFile(ep))
	row.Status = episodeStatusIn(ep, row.Monitored, container, now)
	return row
}

// episodeStatus is Sonarr's status cell (EpisodeStatus.tsx), the first
// case that applies: a grab in flight, a grab waiting out its delay, the
// file's quality (warned below the cutoff), no air date yet, not aired,
// unmonitored, else missing. Every input is the Episode's own status,
// which the catalog derives from the grab entries and the MediaFile
// (ADR-0019 §6.2): activeDownloadRef and the Downloading phase are its
// Series' non-terminal entry covering it, pendingGrab the Series' pending
// grab naming it, and hasFile, fileQuality and the cutoff and Transcoded
// phases its MediaFile's status.
func episodeStatus(ep *pb.Episode, monitored bool, now time.Time) views.RowStatus {
	return episodeStatusIn(ep, monitored, "Series", now)
}

// episodeStatusIn is episodeStatus naming the container ("Season" or
// "Series") that keeps an episode whose own flag is on unmonitored.
func episodeStatusIn(ep *pb.Episode, monitored bool, container string, now time.Time) views.RowStatus {
	st := ep.GetState()
	aired, dated := at(ep.GetAirDate())
	switch {
	case st.GetPhase() == pb.EpisodePhase_EPISODE_PHASE_DOWNLOADING || st.GetActiveDownload() != "":
		return views.RowStatus{Kind: "downloading", Label: "Downloading", Title: "Episode is downloading"}
	case st.GetPhase() == pb.EpisodePhase_EPISODE_PHASE_DELAYED || st.GetGrabPending():
		return views.RowStatus{Kind: "pending", Label: "Pending", Title: "A release waits out its delay profile"}
	case st.GetHasFile():
		s := views.RowStatus{Kind: "file", Label: "Unknown", Title: "Episode on disk"}
		if name := st.GetFileQuality().GetName(); name != "" {
			s.Label = name
		}
		switch st.GetPhase() {
		case pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNMET:
			s.Warn, s.Title = true, "Quality cutoff has not been met"
		case pb.EpisodePhase_EPISODE_PHASE_CUTOFF_UNEVALUATED:
			s.Warn, s.Title = true, "Quality profile could not be resolved"
		case pb.EpisodePhase_EPISODE_PHASE_TRANSCODED:
			s.Title = "Transcoded: final"
		}
		return s
	case !dated:
		return views.RowStatus{Kind: "tba", Label: "TBA", Title: "Air date to be announced"}
	case st.GetPhase() == pb.EpisodePhase_EPISODE_PHASE_UNAIRED || aired.After(now):
		return views.RowStatus{Kind: "unaired", Label: "Unaired", Title: "Episode has not aired"}
	case monitored && st.GetPhase() == pb.EpisodePhase_EPISODE_PHASE_UNMONITORED:
		return containerUnmonitored(container, "episode")
	case !monitored || st.GetPhase() == pb.EpisodePhase_EPISODE_PHASE_UNMONITORED:
		// Its own flag, or its series' (itemread.Monitored), which the
		// phase carries: an unmonitored series' episodes are never searched.
		return views.RowStatus{Kind: "unmonitored", Label: "Unmonitored", Title: "Episode is not monitored"}
	default:
		return views.RowStatus{Kind: "missing", Label: "Missing", Title: "Episode missing from disk"}
	}
}

// relativeDate is Sonarr's relative air date: Today, Yesterday or
// Tomorrow, else its short date ("Sep 21, 2022"). Both are UTC calendar
// days, as air dates are.
func relativeDate(t, now time.Time) string {
	day := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	switch day(t).Sub(day(now.UTC())) / (24 * time.Hour) {
	case 0:
		return "Today"
	case -1:
		return "Yesterday"
	case 1:
		return "Tomorrow"
	}
	return t.Format("Jan 2, 2006")
}

// releaseDateLabel is a release's date at its precision (2026-11-28, the
// designer's round 3): a provider that knows only the year (Open Library,
// often MusicBrainz) files it as January 1, which reads "1922", never
// "Jan 1 1922"; any other date is relativeDate's.
func releaseDateLabel(t, now time.Time) string {
	if t.Month() == time.January && t.Day() == 1 {
		return t.Format("2006")
	}
	return relativeDate(t, now)
}

// monitoredOrDefault reads a spec.monitored pointer as the CRD default
// would: nil is true.
func monitoredOrDefault(m *bool) bool { return m == nil || *m }

// seasonName is a season's own name from the series' season titles --
// the series' own order's, else the aired order's, as the Plex provider
// chooses -- or "" when the provider has none.
func seasonName(series *pb.Series, number int32) string {
	order := lower(series.GetEpisodeOrder())
	if order == "" {
		order = orderOfficial
	}
	var aired string
	for _, st := range series.GetMetadata().GetSeasonTitles() {
		if st.GetSeason() != number || st.GetTitle() == "" {
			continue
		}
		o := st.GetOrder()
		if o == "" {
			o = orderOfficial
		}
		if o == order {
			return st.GetTitle()
		}
		if o == orderOfficial && aired == "" {
			aired = st.GetTitle()
		}
	}
	return aired
}
