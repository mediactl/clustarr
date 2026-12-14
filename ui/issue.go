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
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// A comic's issues are Mylar's issues table (2026-11-10 design §9.4; plan
// W4b.3): each row has the monitor bookmark, the number, the title opening
// the issue's page, the cover and store dates, the status cell and the
// automatic and interactive searches, the episode's own routes and actions
// for kind issue. The interactive search is the episode's
// (startInteractiveSearch), its results drawn in comic columns by the
// shared panel, which picks them for an issue's Search
// (views.SearchPanel.Columns) and polls and grabs through the shared
// /searches routes (handleSearchPanel, handleGrabRelease), so a poll keeps
// the columns without routes of the issue's own.

// handleIssueDetails serves GET /library/{namespace}/issue/{name}/details:
// the modal on its Details tab, or the Search tab with ?tab=search, to
// htmx, and the issue's page to anyone else.
func (s *Server) handleIssueDetails(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		s.renderIssuePage(w, r, false)
		return
	}
	d, ok := s.issueDetail(r.Context(), r.PathValue("namespace"), r.PathValue("name"))
	if !ok {
		notFound(w, r)
		return
	}
	if r.URL.Query().Get("tab") == "search" {
		d.Tab = "search"
	}
	s.renderIssueModal(w, r, d)
}

// handleIssueInteractiveSearch serves POST
// /library/{namespace}/issue/{name}/search/interactive: it starts an
// interactive search for the issue (startInteractiveSearch) and answers
// htmx with the issue's modal on its Search tab, the results panel
// polling; a form post is sent to the panel's page. An issue the cache
// does not hold is not found, and nothing is created for it.
func (s *Server) handleIssueInteractiveSearch(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	d, ok := s.issueDetail(r.Context(), ns, name)
	if !ok {
		notFound(w, r)
		return
	}
	panel, ok := s.startInteractiveSearch(w, r, ns, mediakind.Issue, name)
	if !ok {
		return
	}
	d.Tab, d.Search = "search", panel
	s.renderIssueModal(w, r, d)
}

// renderIssueModal answers htmx with the issue's details modal.
func (s *Server) renderIssueModal(w http.ResponseWriter, r *http.Request, d views.IssueDetail) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.IssueModal(d).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render issue details", "err", err)
	}
}

// issueDetail reads an issue, its comic and its file and builds the
// modal's view on its Details tab. False when the issue, its comic's card
// or the reader is missing.
func (s *Server) issueDetail(ctx context.Context, ns, name string) (views.IssueDetail, bool) {
	iss, ok := s.getIssue(ctx, name)
	if !ok {
		return views.IssueDetail{}, false
	}
	item, ok := s.libraryItem(ctx, ns, string(mediakind.Comic), iss.GetComic())
	if !ok {
		return views.IssueDetail{}, false
	}
	d := views.IssueDetail{
		Row:        issueRow(ns, iss, time.Now()),
		ComicTitle: item.Title,
		ComicURL:   views.DetailPath(item),
		Overview:   providerText(iss.GetOverview()),
		Credits:    issueCredits(iss.GetCredits()),
		Tab:        "details",
	}
	if f := issueFile(iss); f != nil {
		folder := ""
		if co, ok := s.getComic(ctx, item.Ref.Name); ok {
			folder = co.GetState().GetPath()
		}
		row, _ := fileRowOf(folder, f)
		d.File = &row
	}
	return d, true
}

// getIssue reads an issue from the data service; false when it is not
// there, the service is away or none is configured.
func (s *Server) getIssue(ctx context.Context, name string) (*pb.Issue, bool) {
	if s.opts.Data == nil {
		return nil, false
	}
	got, err := s.opts.Data.Issues.GetIssue(ctx, &pb.GetIssueRequest{Id: name})
	if err != nil {
		if status.Code(err) != codes.NotFound {
			logging.FromContext(ctx).Error("read an issue for its page", "issue", name, "err", err)
		}
		return nil, false
	}
	return got, true
}

// issueFile reads the MediaFile behind iss by name (status.fileRef), one
// cached Get, never a List: nil when the issue has no file, names none, or
// the reader cannot find it.
func issueFile(iss *pb.Issue) *pb.MediaFile {
	if !iss.GetState().GetHasFile() || len(iss.GetFiles()) == 0 {
		return nil
	}
	return iss.GetFiles()[0]
}

// listIssues lists one comic's Issues through the reader, selected by
// spec.comicRef: the ui cache's index (IssueComicRefField), or Issue's
// selectable field on a raw client; never every Issue in the namespace.
func (s *Server) listIssues(ctx context.Context, comic string) ([]*pb.Issue, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.Issue
	req := &pb.ListIssuesRequest{Comic: comic, PageSize: listPage}
	for {
		page, err := s.opts.Data.Issues.ListIssues(ctx, req)
		if err != nil {
			return nil, err
		}
		out = append(out, page.GetIssues()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

// sortIssues orders issues as Mylar's table does: by their calculated
// number, then by the number as printed, so "12" comes before "12.HU" and
// annuals sort where the provider numbers them.
func sortIssues(issues []*pb.Issue) {
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.GetCalculatedNumberCentis() != b.GetCalculatedNumberCentis() {
			return a.GetCalculatedNumberCentis() < b.GetCalculatedNumberCentis()
		}
		return a.GetNumber() < b.GetNumber()
	})
}

// issueRows is a comic's issues table, in number order.
func (s *Server) issueRows(ctx context.Context, namespace, comic string) ([]views.IssueRow, error) {
	issues, err := s.listIssues(ctx, comic)
	if err != nil {
		return nil, err
	}
	sortIssues(issues)
	now := time.Now()
	rows := make([]views.IssueRow, 0, len(issues))
	for _, iss := range issues {
		rows = append(rows, issueRow(namespace, iss, now))
	}
	return rows, nil
}

// issueRow is one issue's row in Mylar's issues table.
func issueRow(ns string, iss *pb.Issue, now time.Time) views.IssueRow {
	st := iss.GetState()
	row := views.IssueRow{
		Namespace: ns, Name: iss.GetId(), Comic: iss.GetComic(),
		Number: iss.GetNumber(), NumberCentis: iss.GetCalculatedNumberCentis(),
		Title: iss.GetTitle(), Monitored: monitoredOrDefault(iss.Monitored),
		HasFile: st.GetHasFile(), Format: issueFormat(iss), Phase: word(st.GetPhase()),
	}
	if cover, ok := at(iss.GetDate()); ok {
		row.CoverDate = cover.Format(time.DateOnly)
		row.CoverDateLabel = relativeDate(cover, now)
	}
	if store, ok := at(iss.GetStoreDate()); ok {
		row.StoreDate = store.Format(time.DateOnly)
		row.StoreDateLabel = relativeDate(store, now)
	}
	row.Status = issueStatus(iss, row.Monitored, now)
	return row
}

// issueFormat is the file's format as the status cell shows it: the comic
// ladder's name (status.fileFormat, CBZ), else the frozen quality's name,
// else "" without a file.
func issueFormat(iss *pb.Issue) string {
	st := iss.GetState()
	switch {
	case !st.GetHasFile():
		return ""
	case st.GetFileFormat() != "":
		return st.GetFileFormat()
	}
	return st.GetFileQuality().GetName()
}

// issueReleaseDate is the day an issue is out: its store date when the
// provider has one, else its cover date; nil for an undated issue.
func issueReleaseDate(iss *pb.Issue) *time.Time {
	if t, ok := at(iss.GetStoreDate()); ok {
		return &t
	}
	if t, ok := at(iss.GetDate()); ok {
		return &t
	}
	return nil
}

// issueStatus is the episode's status cell for an issue (design §9.4,
// "the episode's cases"), the first that applies: a grab in flight, a grab
// waiting out its delay, the file's format (warned below the cutoff or
// with no profile to judge it), no date yet (TBA), not out yet (the phase
// Unavailable, or a release date still to come), unmonitored, else
// missing. Every input is the Issue's own status (2026-11-10 design D4),
// which the catalog derives from its Comic's grab entries and its
// MediaFile.
func issueStatus(iss *pb.Issue, monitored bool, now time.Time) views.RowStatus {
	st := iss.GetState()
	released := issueReleaseDate(iss)
	switch {
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DOWNLOADING || st.GetActiveDownload() != "":
		return views.RowStatus{Kind: "downloading", Label: "Downloading", Title: "Issue is downloading"}
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_DELAYED || st.GetGrabPending():
		return views.RowStatus{Kind: "pending", Label: "Pending", Title: "A release waits out its delay profile"}
	case st.GetHasFile():
		s := views.RowStatus{Kind: "file", Label: "Unknown", Title: "Issue on disk"}
		if f := issueFormat(iss); f != "" {
			s.Label = f
		}
		switch st.GetPhase() {
		case pb.LeafPhase_LEAF_PHASE_CUTOFF_UNMET:
			s.Warn, s.Title = true, "Quality cutoff has not been met"
		case pb.LeafPhase_LEAF_PHASE_CUTOFF_UNEVALUATED:
			s.Warn, s.Title = true, "Quality profile could not be resolved"
		}
		return s
	case released == nil:
		return views.RowStatus{Kind: "tba", Label: "TBA", Title: "Release date to be announced"}
	case st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNAVAILABLE || released.After(now):
		return views.RowStatus{Kind: "unreleased", Label: "Unreleased", Title: "Issue is not out yet"}
	case monitored && st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		return containerUnmonitored("Volume", "issue")
	case !monitored || st.GetPhase() == pb.LeafPhase_LEAF_PHASE_UNMONITORED:
		// Its own flag, or its container's (itemread.Monitored), which
		// the phase carries: never searched, so never missing.
		return views.RowStatus{Kind: "unmonitored", Label: "Unmonitored", Title: "Issue is not monitored"}
	default:
		return views.RowStatus{Kind: "missing", Label: "Missing", Title: "Issue missing from disk"}
	}
}

// issueCredits are the issue's status.credits as the page prints them.
func issueCredits(credits []*pb.Credit) []views.IssueCredit {
	if len(credits) == 0 {
		return nil
	}
	out := make([]views.IssueCredit, 0, len(credits))
	for _, c := range credits {
		out = append(out, views.IssueCredit{Name: c.GetName(), Role: c.GetRole()})
	}
	return out
}

// replyIssueRow answers an htmx issue toggle with the row re-rendered,
// replyEpisodeRow's counterpart (design §9.6: handleSetMonitored answers
// row replies for Issue as for Episode and Book; the dispatch is
// routes.go's): from the Issue the patch returned on success, or from the
// Issue as it still stands with the failure inside it.
func (s *Server) replyIssueRow(w http.ResponseWriter, r *http.Request, ns, name string, monitored bool, err error) {
	// A failed toggle is a toast; the row stays as it was.
	if err != nil {
		s.answerInPlace(w, r, err)
		return
	}
	// The row is drawn from the reader's copy with the toggle as it was
	// just set: the copy may not have seen the write yet.
	iss, ok := s.getIssue(r.Context(), name)
	if !ok {
		iss = &pb.Issue{Id: name}
	}
	// The toggle is what was just asked, whatever a read racing it says.
	iss.Monitored = &monitored
	row := issueRow(ns, iss, time.Now())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if rerr := views.IssueRowView(row).Render(r.Context(), w); rerr != nil {
		logging.FromContext(r.Context()).Error("render issue row", "err", rerr)
	}
}
