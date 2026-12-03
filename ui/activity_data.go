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
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The dashboard and the Activity pages are queries of the data service
// (clustarr.v1.ActivityService; the stateless ui design, 2026-12-03, phase
// 2): the service orders, counts and pages each list, and a page asks only
// for the rows it shows.

// activityAsk is one list a page shows: the list, the name its page number
// goes by in the URL (page-<key>) and how many rows a page of it holds
// (none for a total alone).
type activityAsk struct {
	list pb.ActivityList
	key  string
	per  int
}

// activityAnswer is what the service answered: each list's total and page.
type activityAnswer struct {
	lists map[pb.ActivityList]*pb.ActivityPage
	// paged is the page each paged list shows, by key.
	paged map[string]views.ListPage
	resp  *pb.ListActivityResponse
}

// page is the answer for list, empty when it was not asked.
func (a activityAnswer) page(list pb.ActivityList) *pb.ActivityPage {
	if p := a.lists[list]; p != nil {
		return p
	}
	return &pb.ActivityPage{}
}

// maxActivityPageNumber keeps a page's offset within the service's int32.
const maxActivityPageNumber = 100000

// askActivity asks the service for asks, each its page of the URL's naming
// (page, from 1); a page past a list's last is asked again as the last, so
// a list that shrank under a pager still shows rows. With no data service
// every list is empty.
func (s *Server) askActivity(ctx context.Context, page func(key string) int, asks []activityAsk) (activityAnswer, error) {
	out := activityAnswer{lists: map[pb.ActivityList]*pb.ActivityPage{}, paged: map[string]views.ListPage{}}
	// Every paged list is page 1 of 1 until the service says otherwise, so
	// a page rendered without an answer still draws its pagers.
	for _, a := range asks {
		if a.per > 0 {
			out.paged[a.key] = views.ListPage{Page: 1, Pages: 1}
		}
	}
	if s.opts.Data == nil {
		return out, nil
	}
	n := make([]int, len(asks))
	for i, a := range asks {
		n[i] = min(max(page(a.key), 1), maxActivityPageNumber)
	}
	for round := 0; ; round++ {
		req := &pb.ListActivityRequest{}
		for i, a := range asks {
			req.Lists = append(req.Lists, &pb.ActivityPageRequest{
				List: a.list, Offset: int32((n[i] - 1) * a.per), Limit: int32(a.per), //nolint:gosec // bounded by maxActivityPageNumber and a page's size
			})
		}
		resp, err := s.opts.Data.Activity.ListActivity(ctx, req)
		if err != nil {
			return out, err
		}
		out.resp = resp
		again := false
		for i, a := range asks {
			if i >= len(resp.GetLists()) {
				break
			}
			p := resp.GetLists()[i]
			out.lists[a.list] = p
			if a.per == 0 {
				continue
			}
			pages := max(1, (int(p.GetTotal())+a.per-1)/a.per)
			if n[i] > pages {
				n[i], again = pages, true
			}
			out.paged[a.key] = views.ListPage{Page: n[i], Pages: pages}
		}
		if !again || round > 0 {
			return out, nil
		}
	}
}

// withTranscodeProgress gives each running transcode its percent, read
// through Options.TranscodeProgress; a row whose read fails or finds
// nothing renders without a bar.
func (s *Server) withTranscodeProgress(ctx context.Context, rows []views.TranscodeRow) {
	if s.opts.TranscodeProgress == nil {
		return
	}
	for i := range rows {
		r := &rows[i]
		pctx, cancel := context.WithTimeout(ctx, progressTimeout)
		if pct, ok, err := s.opts.TranscodeProgress(pctx, r.FileUID); err == nil && ok {
			r.Percent = pct
		}
		cancel()
	}
}

// progressTimeout bounds one transcode-progress read.
const progressTimeout = 2 * time.Second

// activityLog logs a failed read of the service.
func activityLog(ctx context.Context, what string, err error) {
	logging.FromContext(ctx).Error("read "+what, "err", err)
}

// downloadRowsOf are a page of downloads as rows.
func (s *Server) downloadRowsOf(p *pb.ActivityPage) views.DownloadList {
	return views.DownloadListOf(s.opts.Namespace, p)
}

// downloadActivity is the grab the path names, asked of the service; false
// for none (a NotFound, or a path no item could hold).
func (s *Server) downloadActivity(ctx context.Context, kind, owner, entry string) (views.DownloadRow, bool) {
	if s.opts.Data == nil || strings.TrimSpace(kind) == "" {
		return views.DownloadRow{}, false
	}
	m, err := s.opts.Data.Activity.GetDownload(ctx, &pb.GetDownloadRequest{
		Download: &pb.DownloadRef{OwnerKind: actions.MediaKind(kind), Owner: owner, Download: entry},
	})
	if err != nil {
		if status.Code(err) != codes.NotFound && status.Code(err) != codes.InvalidArgument {
			activityLog(ctx, "a download", err)
		}
		return views.DownloadRow{}, false
	}
	return views.DownloadRowOf(s.opts.Namespace, m), true
}
