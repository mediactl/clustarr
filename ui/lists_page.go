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
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/a-h/templ"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/paging"
	"github.com/mediactl/clustarr/ui/views"
)

// The Unmatched and Import Lists pages and their streams (the stateless ui
// design, 2026-12-03, phase 2) are queries of the data service
// (clustarr.v1.ActivityService.ListUnmatched, ImportListService): the
// service finds, orders and counts; a page maps each message to its row.
// A stream follows a Watch of the kinds its page reads and asks again,
// sending only when what its page shows changed.

// unmatchedKinds are the kinds whose changes move the Unmatched page: the
// scans that report the files, and the root folders that give a folder its
// kind.
var unmatchedKinds = []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_LIBRARY_SCAN, pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER}

// unmatchedPage asks the service for the window want names over the
// unmatched files: the page clamped to what there is, and its rows. With no
// data service there are none.
func (s *Server) unmatchedPage(ctx context.Context, want paging.Request) (paging.Page, []views.UnmatchedEntry, error) {
	if s.opts.Data == nil {
		return want.Page(0), nil, nil
	}
	ask := func(offset, size int) (*pb.ListUnmatchedResponse, error) {
		req := &pb.ListUnmatchedRequest{PageSize: int32(size), Offset: int32(offset)} //nolint:gosec // a page's size and start, at most paging.MaxPer times paging.MaxPages
		return s.opts.Data.Activity.ListUnmatched(ctx, req)
	}
	first := (want.Number - 1) * want.Per
	resp, err := ask(first, want.Per*want.Pages)
	if err != nil {
		return paging.Page{}, nil, err
	}
	p := want.Page(int(resp.GetTotal()))
	// A page past the last (the list shrank under a pager) is the last.
	if p.Offset != first {
		if resp, err = ask(p.Offset, p.Per*p.Pages); err != nil {
			return paging.Page{}, nil, err
		}
	}
	out := make([]views.UnmatchedEntry, 0, len(resp.GetEntries()))
	for _, e := range resp.GetEntries() {
		out = append(out, views.UnmatchedEntryOf(s.opts.Namespace, e))
	}
	return p, out, nil
}

// unmatchedCount is how many unmatched files there are, for the Library
// root's badge.
func (s *Server) unmatchedCount(ctx context.Context) int {
	if s.opts.Data == nil {
		return 0
	}
	resp, err := s.opts.Data.Activity.ListUnmatched(ctx, &pb.ListUnmatchedRequest{PageSize: 1})
	if err != nil {
		if status.Code(err) != codes.Canceled {
			logging.FromContext(ctx).Error("count the unmatched files", "err", err)
		}
		return 0
	}
	return int(resp.GetTotal())
}

// handleUnmatched renders the Unmatched page (amendment §A3.4, Task G3-3)
// from the data service's unmatched files, the page ?page and ?per name.
// Read-only: the manual-assign action is handleManualAssign.
func (s *Server) handleUnmatched(w http.ResponseWriter, r *http.Request) {
	p, entries, err := s.unmatchedPage(r.Context(), paging.Parse(r.URL.Query()))
	if err != nil {
		activityLog(r.Context(), "the unmatched files", err)
		http.Error(w, "The unmatched files could not be read; try again shortly.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Unmatched(p, entries).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render unmatched page", "err", err)
	}
}

// handleUnmatchedEvents streams the Unmatched page's list as Server-Sent
// Events: the same fragment views.UnmatchedList renders inside
// #unmatched-rows, sent when what the page shows changes.
func (s *Server) handleUnmatchedEvents(w http.ResponseWriter, r *http.Request) {
	want := paging.Parse(r.URL.Query())
	s.streamFragment(w, r, "unmatched", unmatchedKinds, func(ctx context.Context) (templ.Component, error) {
		p, entries, err := s.unmatchedPage(ctx, want)
		if err != nil {
			return nil, err
		}
		return views.UnmatchedList(p, entries), nil
	})
}

// importListKinds are the kinds whose changes move the Import Lists page.
var importListKinds = []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_IMPORT_LIST}

// importListPageSize is how many import lists one call reads; there are a
// handful, and the page shows them all.
const importListPageSize = 100

// maxImportListPages bounds the calls one read of the page makes.
const maxImportListPages = 50

// importLists asks the service for the import lists, in the order it
// answers them (by name), as rows.
func (s *Server) importLists(ctx context.Context) ([]views.ImportListEntry, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []views.ImportListEntry
	token := ""
	for range maxImportListPages {
		resp, err := s.opts.Data.ImportLists.ListImportLists(ctx, &pb.ListImportListsRequest{PageSize: importListPageSize, PageToken: token})
		if err != nil {
			return nil, err
		}
		for _, l := range resp.GetImportLists() {
			out = append(out, views.ImportListEntryOf(s.opts.Namespace, l))
		}
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	return out, nil
}

// handleImportLists renders the Import Lists page (amendment §A3.4, Task
// G3-4) from the data service's import lists. Read-only: no action handler
// here reaches Options.Actions.
func (s *Server) handleImportLists(w http.ResponseWriter, r *http.Request) {
	entries, err := s.importLists(r.Context())
	if err != nil {
		activityLog(r.Context(), "the import lists", err)
		http.Error(w, "The import lists could not be read; try again shortly.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.ImportLists(entries).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render import lists page", "err", err)
	}
}

// handleImportListsEvents streams the Import Lists page's rows as
// Server-Sent Events: the fragment views.ImportListRows renders inside
// #import-lists-rows, sent when what the page shows changes.
func (s *Server) handleImportListsEvents(w http.ResponseWriter, r *http.Request) {
	s.streamFragment(w, r, "import-lists", importListKinds, func(ctx context.Context) (templ.Component, error) {
		entries, err := s.importLists(ctx)
		if err != nil {
			return nil, err
		}
		return views.ImportListRows(entries), nil
	})
}

// streamFragment serves a page's stream of one named event: its fragment,
// asked of the service whenever a Watch of kinds reports a change (once the
// burst settles) and at libraryRecheck regardless, and written only when it
// differs from the last one sent. A read that fails is logged and tried
// again at the next change or recheck.
func (s *Server) streamFragment(w http.ResponseWriter, r *http.Request, event string, kinds []pb.ResourceKind, fragment func(context.Context) (templ.Component, error)) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	ctx := r.Context()
	changed := s.watchKinds(ctx, event, kinds)
	recheck := s.opts.LibraryRecheck
	if recheck <= 0 {
		recheck = libraryRecheck
	}
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()

	ka := newKeepalive()
	defer ka.Stop()
	var last string
	send := func() bool {
		c, err := fragment(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logging.FromContext(ctx).Warn("read a stream's fragment", "event", event, "err", err)
			}
			return true
		}
		var buf bytes.Buffer
		if err := c.Render(ctx, &buf); err != nil {
			logging.FromContext(ctx).Error("render a stream's fragment", "event", event, "err", err)
			return false
		}
		if buf.String() == last {
			return true
		}
		if !writeSSEEvent(w, event, buf.String()) {
			return false
		}
		last = buf.String()
		flusher.Flush()
		ka.Sent()
		return true
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ka.C():
			if !ka.Write(w, flusher) {
				return
			}
		case <-changed:
			if !send() {
				return
			}
		case <-ticker.C:
			if !send() {
				return
			}
		}
	}
}
