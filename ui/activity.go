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
	"strconv"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// activityPerPage is how many rows an Activity page's list shows a page.
const activityPerPage = 25

// activityTitles are the Activity pages (owner, 2026-11-10), by section.
var activityTitles = map[string]string{
	"downloads":  "Downloads",
	"transcodes": "Transcodes",
	"subtitles":  "Subtitles",
	"markers":    "Markers",
}

// handleActivityIndex sends the Activity entry to its first page.
func (s *Server) handleActivityIndex(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/activity/downloads", http.StatusFound)
}

// redirectTo answers with a redirect to target: the pages the Activity
// group replaced (GET /pipeline, GET /downloads) send old links there.
func redirectTo(target string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target, http.StatusFound)
	}
}

// handleActivity is an Activity page, on the tab and the page the URL
// names (?tab=&page=).
func (s *Server) handleActivity(w http.ResponseWriter, r *http.Request) {
	v, ok, err := s.activityView(r.Context(), r)
	if !ok {
		notFound(w, r)
		return
	}
	if err != nil {
		// The page still draws, its lists empty: a read that failed is not a
		// reason to fail the request, and the page's poller fills it in.
		activityLog(r.Context(), "the activity page", err)
	}
	if v.Section == "downloads" {
		v.Clients = s.listDownloadClients(r.Context())
	}
	// Not preloadable: the sub-menu's rows are fetched and kept by the page
	// (ui/assets/js/navcache.js), as the Library's are.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Activity(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render activity page", "section", v.Section, "err", err)
	}
}

// handleActivityList answers an Activity page's poller and pagers: its
// card, out of band, on the tab and pages ui/assets/js/dashboard.js reports.
func (s *Server) handleActivityList(w http.ResponseWriter, r *http.Request) {
	v, ok, err := s.activityView(r.Context(), r)
	if !ok {
		notFound(w, r)
		return
	}
	if err != nil {
		activityLog(r.Context(), "the activity list", err)
		http.Error(w, "The activity could not be read; try again shortly.", http.StatusServiceUnavailable)
		return
	}
	if unchanged(r.URL.Query(), v.Pages, "") {
		notModified(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.ActivityList(v).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render activity list", "section", v.Section, "err", err)
	}
}

// activityView is the section's four lists, each the page r asks for, asked
// of the data service, and the running downloads' page joined with their
// transfer telemetry; false for no such section.
func (s *Server) activityView(ctx context.Context, r *http.Request) (views.ActivityView, bool, error) {
	section := r.PathValue("section")
	title, ok := activityTitles[section]
	if !ok {
		return views.ActivityView{}, false, nil
	}
	q := r.URL.Query()
	// The page's own URL names the open tab and its page (?tab=&page=,
	// owner 2026-11-27: "saved on page refresh and reflected in the url");
	// the poller names the tab and every list's page as the dashboard's
	// does (tab-<section>, page-<list>), and its word is the newer.
	tab := q.Get("tab-" + section)
	if tab == "" {
		tab = q.Get("tab")
	}
	v := views.ActivityView{Section: section, Title: title, Tab: tab}
	page := func(list string) int {
		asked := q.Get("page-" + list)
		if asked == "" && list == section+"-"+tab {
			asked = q.Get("page")
		}
		n, _ := strconv.Atoi(asked)
		return n
	}
	ask := func(list pb.ActivityList, key string) activityAsk { return activityAsk{list, key, activityPerPage} }
	ns := s.opts.Namespace
	d := &v.Summary
	switch section {
	case "downloads":
		got, err := s.askActivity(ctx, page, []activityAsk{
			ask(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE, "downloads-running"),
			ask(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_PENDING, "downloads-queued"),
			ask(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED, "downloads-completed"),
			ask(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED, "downloads-failed"),
		})
		v.Pages = got.paged
		if err != nil {
			return v, true, err
		}
		d.Downloads.Active = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_ACTIVE))
		d.Downloads.Pending = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_PENDING))
		d.Downloads.Completed = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_COMPLETED))
		d.Downloads.Failed = s.downloadRowsOf(got.page(pb.ActivityList_ACTIVITY_LIST_DOWNLOADS_FAILED))
		v.Active = s.downloadViews(ctx, d.Downloads.Active.Rows)
		stamp(v.Pages, "downloads-running", v.Active, d.Downloads.Active.Total)
		stamp(v.Pages, "downloads-queued", d.Downloads.Pending.Rows, d.Downloads.Pending.Total)
		stamp(v.Pages, "downloads-completed", d.Downloads.Completed.Rows, d.Downloads.Completed.Total)
		stamp(v.Pages, "downloads-failed", d.Downloads.Failed.Rows, d.Downloads.Failed.Total)
	case "transcodes":
		got, err := s.askActivity(ctx, page, []activityAsk{
			ask(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING, "transcodes-running"),
			ask(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING, "transcodes-pending"),
			ask(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED, "transcodes-failed"),
			ask(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED, "transcodes-skipped"),
		})
		v.Pages = got.paged
		if err != nil {
			return v, true, err
		}
		d.Transcodes.Running = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_RUNNING))
		d.Transcodes.Pending = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_PENDING))
		d.Transcodes.Failed = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_FAILED))
		d.Transcodes.Skipped = views.TranscodeListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_TRANSCODES_SKIPPED))
		s.withTranscodeProgress(ctx, d.Transcodes.Running.Rows)
		stamp(v.Pages, "transcodes-running", d.Transcodes.Running.Rows, d.Transcodes.Running.Total)
		stamp(v.Pages, "transcodes-pending", d.Transcodes.Pending.Rows, d.Transcodes.Pending.Total)
		stamp(v.Pages, "transcodes-failed", d.Transcodes.Failed.Rows, d.Transcodes.Failed.Total)
		stamp(v.Pages, "transcodes-skipped", d.Transcodes.Skipped.Rows, d.Transcodes.Skipped.Total)
	case "subtitles":
		got, err := s.askActivity(ctx, page, []activityAsk{
			ask(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING, "subtitles-searching"),
			ask(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED, "subtitles-wanted"),
			ask(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED, "subtitles-failed"),
			ask(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED, "subtitles-done"),
		})
		v.Pages = got.paged
		if err != nil {
			return v, true, err
		}
		d.Subtitles.Searching = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SEARCHING))
		d.Subtitles.Wanted = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_WANTED))
		d.Subtitles.Failed = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_FAILED))
		d.Subtitles.Satisfied = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_SUBTITLES_SATISFIED))
		stamp(v.Pages, "subtitles-searching", d.Subtitles.Searching.Rows, d.Subtitles.Searching.Total)
		stamp(v.Pages, "subtitles-wanted", d.Subtitles.Wanted.Rows, d.Subtitles.Wanted.Total)
		stamp(v.Pages, "subtitles-failed", d.Subtitles.Failed.Rows, d.Subtitles.Failed.Total)
		stamp(v.Pages, "subtitles-done", d.Subtitles.Satisfied.Rows, d.Subtitles.Satisfied.Total)
	case "markers":
		got, err := s.askActivity(ctx, page, []activityAsk{
			ask(pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING, "markers-pending"),
			ask(pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND, "markers-found"),
			ask(pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND, "markers-none"),
			ask(pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR, "markers-error"),
		})
		v.Pages = got.paged
		if err != nil {
			return v, true, err
		}
		d.Markers.Pending = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_PENDING))
		d.Markers.Found = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_FOUND))
		d.Markers.NotFound = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_NOT_FOUND))
		d.Markers.Error = views.ActivityFileListOf(ns, got.page(pb.ActivityList_ACTIVITY_LIST_MARKERS_ERROR))
		stamp(v.Pages, "markers-pending", d.Markers.Pending.Rows, d.Markers.Pending.Total)
		stamp(v.Pages, "markers-found", d.Markers.Found.Rows, d.Markers.Found.Total)
		stamp(v.Pages, "markers-none", d.Markers.NotFound.Rows, d.Markers.NotFound.Total)
		stamp(v.Pages, "markers-error", d.Markers.Error.Rows, d.Markers.Error.Total)
	}
	return v, true, nil
}
