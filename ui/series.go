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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	catalogv1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/mediakind"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// The series page and the season route (spec 2026-09-23-library-page-design,
// decision 3) read at request time through Options.Reader -- the same cache
// the projection lists from -- rather than from the projection's snapshot:
// a season's episodes are fetched when it is first expanded, and after a
// toggle the component must show the value just written, not the one the
// last tick saw. Nothing here writes.

// isHTMX reports whether htmx made the request, in which case a route that
// also serves a full page serves the component alone.
func isHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// renderSeriesPage renders a Series' page for handleLibraryItem: the
// library card's header and one season component per season. With no
// reader (no cluster) it renders the header alone.
func (s *Server) renderSeriesPage(w http.ResponseWriter, r *http.Request, item projection.LibraryItem) {
	var seasons []views.SeasonRow
	if series, ok := s.getSeries(r.Context(), item.Ref); ok {
		seasons = seasonRows(series)
		// Each season's bar reads its episodes as their rows do: missing
		// (monitored, aired, no file) and in flight -- within the bound a
		// container's page reads its children to (maxContainerFiles);
		// over it the bars keep what is on disk, the counts say the rest.
		if max(series.Status.EpisodeCount, series.Status.EpisodeFileCount, item.EpisodeFileCount) <= maxContainerFiles {
			if episodes, err := s.listEpisodes(r.Context(), series.Namespace, series.Name); err == nil {
				withSeasonCounts(seasons, episodes, time.Now())
			}
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SeriesDetail(s.itemDetail(r.Context(), item), seasons).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render series page", "err", err)
	}
}

// handleSeason serves GET /library/{namespace}/series/{name}/seasons/{n}:
// the episodes component to htmx, a full page to anyone else. A series the
// projection does not list, a series the cache does not hold or a season
// that is not a number is not found.
func (s *Server) handleSeason(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	n, err := strconv.ParseInt(r.PathValue("n"), 10, 32)
	if err != nil || n < 0 {
		notFound(w, r)
		return
	}
	item, ok := findLibraryItem(s.opts.Library(r.Context()), ns, string(mediakind.Series), name)
	if !ok {
		notFound(w, r)
		return
	}
	series, ok := s.getSeries(r.Context(), item.Ref)
	if !ok {
		notFound(w, r)
		return
	}
	episodes, err := s.listEpisodes(r.Context(), ns, name)
	if err != nil {
		logging.FromContext(r.Context()).Error("list episodes for season page", "err", err)
		http.Error(w, "could not list episodes", http.StatusInternalServerError)
		return
	}
	files := s.episodeFiles(r.Context(), episodes, name, int32(n))
	rows := episodeRows(episodes, files, name, int32(n), time.Now())

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if isHTMX(r) {
		if err := views.EpisodeRows(rows).Render(r.Context(), w); err != nil {
			logging.FromContext(r.Context()).Error("render episodes component", "err", err)
		}
		return
	}
	if err := views.SeasonPage(s.itemDetail(r.Context(), item), seasonRow(series, int32(n)), rows).Render(r.Context(), w); err != nil {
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
	// The header is drawn from the reader's copy of the series with the
	// toggle as the service answered it: the copy may not have seen the
	// write yet.
	series, ok := s.getSeries(r.Context(), types.NamespacedName{Namespace: ns, Name: name})
	if !ok {
		series = &catalogv1.Series{}
		series.Namespace, series.Name = ns, name
	}
	row := seasonRow(series, int32(n))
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
	// The row is drawn from the reader's copy with the toggle as it was
	// just set: the copy may not have seen the write yet.
	ep := &catalogv1.Episode{}
	if !s.getObject(r.Context(), types.NamespacedName{Namespace: ns, Name: name}, ep) {
		ep = &catalogv1.Episode{}
		ep.Namespace, ep.Name = ns, name
	}
	ep.Spec.Monitored = &monitored
	row := episodeRow(ep, s.episodeFile(r.Context(), ep), time.Now())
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

// getSeries reads one Series through the reader; false when there is no
// reader or no such series.
func (s *Server) getSeries(ctx context.Context, ref types.NamespacedName) (*catalogv1.Series, bool) {
	if s.opts.Reader == nil {
		return nil, false
	}
	var series catalogv1.Series
	if err := s.opts.Reader.Get(ctx, ref, &series); err != nil {
		if !apierrors.IsNotFound(err) {
			logging.FromContext(ctx).Error("get series", "series", ref.String(), "err", err)
		}
		return nil, false
	}
	return &series, true
}

// listEpisodes lists one series' Episodes through the reader, selected by
// spec.seriesRef: the ui cache's index (NewClusterReader), or Episode's
// selectable field on a raw client. Every Episode in the namespace was
// listed and deep-copied per season expand -- 15,630 on the owner's
// library. The season filter stays in memory (episodeRows).
func (s *Server) listEpisodes(ctx context.Context, namespace, series string) ([]catalogv1.Episode, error) {
	if s.opts.Reader == nil {
		return nil, nil
	}
	var list catalogv1.EpisodeList
	if err := s.opts.Reader.List(ctx, &list, client.InNamespace(namespace),
		client.MatchingFields{EpisodeSeriesRefField: series}); err != nil {
		return nil, err
	}
	return list.Items, nil
}

// seasonRows projects a Series' seasons, from the status rollup, in season
// order. The effective monitored flag is the spec override when there is
// one: it is what a toggle just wrote, and the rollup catches up on the
// next reconcile.
func seasonRows(series *catalogv1.Series) []views.SeasonRow {
	rows := make([]views.SeasonRow, 0, len(series.Status.Seasons))
	for _, st := range series.Status.Seasons {
		rows = append(rows, seasonRow(series, st.Number))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	return rows
}

// withSeasonCounts fills each season's missing and in-flight episodes
// from the series' episodes, read by episodeStatus as their rows are, and
// marks every season Counted.
func withSeasonCounts(seasons []views.SeasonRow, episodes []catalogv1.Episode, now time.Time) {
	at := map[int32]int{}
	for i, s := range seasons {
		at[s.Number] = i
		seasons[i].Counted = true
	}
	for i := range episodes {
		ep := &episodes[i]
		j, ok := at[ep.Spec.SeasonNumber]
		if !ok {
			continue
		}
		switch episodeStatus(ep, monitoredOrDefault(ep.Spec.Monitored), now).Kind {
		case "missing":
			seasons[j].Missing++
		case "downloading", "pending":
			seasons[j].Downloading++
		}
	}
}

// seasonRow is one season of series, by number; a season the rollup does
// not know yet still renders, with no counts.
func seasonRow(series *catalogv1.Series, number int32) views.SeasonRow {
	row := views.SeasonRow{Series: series.Name, Namespace: series.Namespace, Number: number, Monitored: true, Title: seasonName(series, number)}
	for _, st := range series.Status.Seasons {
		if st.Number == number {
			row.Monitored, row.Episodes, row.Files, row.SizeBytes = st.Monitored, st.EpisodeCount, st.EpisodeFileCount, st.SizeBytes
			if st.NextAiring != nil {
				row.NextAiring = st.NextAiring.UTC().Format("Jan 2, 2006")
			}
		}
	}
	for _, sp := range series.Spec.Seasons {
		if sp.Number == number && sp.Monitored != nil {
			row.Monitored = *sp.Monitored
		}
	}
	row.Search = seasonSearchBadge(series, number, time.Now())
	return row
}

// episodeRows keeps the episodes of one season of one series, in episode
// order, each with its file from files (by episode name) when read.
func episodeRows(episodes []catalogv1.Episode, files map[string]*catalogv1.MediaFile, series string, season int32, now time.Time) []views.EpisodeRow {
	var rows []views.EpisodeRow
	for i := range episodes {
		ep := &episodes[i]
		if ep.Spec.SeriesRef != series || ep.Spec.SeasonNumber != season {
			continue
		}
		rows = append(rows, episodeRow(ep, files[ep.Name], now))
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Number < rows[j].Number })
	return rows
}

// episodeRow is one episode's row in Sonarr's season table; file is its
// MediaFile when the caller read one (episodeFile), nil otherwise, which
// leaves the file columns empty.
func episodeRow(ep *catalogv1.Episode, file *catalogv1.MediaFile, now time.Time) views.EpisodeRow {
	row := views.EpisodeRow{
		Namespace: ep.Namespace, Name: ep.Name, Series: ep.Spec.SeriesRef,
		Season: ep.Spec.SeasonNumber, Number: ep.Spec.EpisodeNumber,
		Title: ep.Status.Title, FinaleType: ep.Status.FinaleType, Monitored: monitoredOrDefault(ep.Spec.Monitored),
		HasFile: ep.Status.HasFile, Phase: string(ep.Status.Phase),
	}
	if ep.Status.AirDate != nil {
		row.AirDate = ep.Status.AirDate.UTC().Format(time.DateOnly)
		row.AirDateLabel = relativeDate(ep.Status.AirDate.UTC(), now)
	}
	if ep.Status.FileQuality != nil {
		row.Quality = ep.Status.FileQuality.Name
	}
	row.Audio = audioNote(ep.Status.Audio)
	row.File = episodeFileCells(file)
	row.Status = episodeStatus(ep, row.Monitored, now)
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
func episodeStatus(ep *catalogv1.Episode, monitored bool, now time.Time) views.RowStatus {
	st := ep.Status
	switch {
	case st.Phase == catalogv1.EpisodePhaseDownloading || st.ActiveDownloadRef != nil:
		return views.RowStatus{Kind: "downloading", Label: "Downloading", Title: "Episode is downloading"}
	case st.Phase == catalogv1.EpisodePhaseDelayed || st.PendingGrab != nil:
		return views.RowStatus{Kind: "pending", Label: "Pending", Title: "A release waits out its delay profile"}
	case st.HasFile:
		s := views.RowStatus{Kind: "file", Label: "Unknown", Title: "Episode on disk"}
		if st.FileQuality != nil && st.FileQuality.Name != "" {
			s.Label = st.FileQuality.Name
		}
		switch st.Phase {
		case catalogv1.EpisodePhaseCutoffUnmet:
			s.Warn, s.Title = true, "Quality cutoff has not been met"
		case catalogv1.EpisodePhaseCutoffUnevaluated:
			s.Warn, s.Title = true, "Quality profile could not be resolved"
		case catalogv1.EpisodePhaseTranscoded:
			s.Title = "Transcoded: final"
		}
		return s
	case st.AirDate == nil:
		return views.RowStatus{Kind: "tba", Label: "TBA", Title: "Air date to be announced"}
	case st.Phase == catalogv1.EpisodePhaseUnaired || st.AirDate.After(now):
		return views.RowStatus{Kind: "unaired", Label: "Unaired", Title: "Episode has not aired"}
	case !monitored || st.Phase == catalogv1.EpisodePhaseUnmonitored:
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

// seasonName is a season's own name from status.metadata.seasonTitles --
// the series' own order's, else the aired order's, as the Plex provider
// chooses -- or "" when the provider has none.
func seasonName(series *catalogv1.Series, number int32) string {
	if series.Status.Metadata == nil {
		return ""
	}
	order := string(series.Spec.EpisodeOrder)
	if order == "" {
		order = string(catalogv1.EpisodeOrderOfficial)
	}
	var aired string
	for _, st := range series.Status.Metadata.SeasonTitles {
		if st.Season != number || st.Title == "" {
			continue
		}
		o := st.Order
		if o == "" {
			o = string(catalogv1.EpisodeOrderOfficial)
		}
		if o == order {
			return st.Title
		}
		if o == string(catalogv1.EpisodeOrderOfficial) && aired == "" {
			aired = st.Title
		}
	}
	return aired
}
