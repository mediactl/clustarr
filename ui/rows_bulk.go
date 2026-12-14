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
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/a-h/templ"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

func init() {
	addRoutes(func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("POST /library/{namespace}/{kind}/{name}/rows/bulk", s.handleRowsBulk)
	})
}

// maxBulkSearches caps the single searches one bulk request starts: each
// is a live search behind the namespace's pace. A whole season, or a whole
// comic, is one search and does not count.
const maxBulkSearches = 25

// rowChild is the child kind of a container whose page lists its children
// in a selectable table.
var rowChild = map[mediakind.Kind]mediakind.Kind{
	mediakind.Series: mediakind.Episode,
	mediakind.Artist: mediakind.Album,
	mediakind.Author: mediakind.Book,
	mediakind.Comic:  mediakind.Issue,
}

// bulkRow is one selected child: the object as read, replaced by the
// object a write returned.
type bulkRow struct {
	name string
	obj  any
}

// handleRowsBulk is the bulk edit of a container's child rows (owner,
// 2026-11-17: inner tables are selectable and editable): POST
// /library/{namespace}/{kind}/{name}/rows/bulk, {kind}/{name} the
// container -- a series (its episodes), an artist (albums), an author
// (books) or a comic (issues) -- with an "action" of monitor, unmonitor or
// search and the selected children as repeated "item" fields, each
// namespace/kind/name. Every item must be a child of the container, checked
// before any write, so the form reaches only what the page showed. Each
// write is the row's own action (setMonitored, Actions.SearchNow), never a
// write of its own; a search of every episode of a season is one season
// search, of every issue of a comic one volume search, and at most
// maxBulkSearches single searches start in one request. Every item is
// attempted and the failures are reported together.
//
// The answer is a toast, then for monitor and unmonitor each written row
// out of band, drawn from the object its write returned (never the cache,
// which lags the write), and the rows-bulk-done event when nothing failed,
// at which the page's selection clears; a failure keeps it.
func (s *Server) handleRowsBulk(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ns, container := r.PathValue("namespace"), r.PathValue("name")
	containerKind := mediakind.Kind(r.PathValue("kind"))
	childKind, ok := rowChild[containerKind]
	if !ok {
		notFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		badRequest(w, r, "invalid form")
		return
	}
	action := r.FormValue("action")
	refs := r.Form["item"]
	switch {
	case action != "monitor" && action != "unmonitor" && action != "search":
		s.finishActionWith(w, r, fmt.Errorf("%w: unknown bulk action %q", actions.ErrInvalid, action), "")
		return
	case len(refs) == 0:
		s.finishActionWith(w, r, fmt.Errorf("%w: nothing is selected", actions.ErrInvalid), "")
		return
	case len(refs) > maxBulkItems:
		s.finishActionWith(w, r, fmt.Errorf("%w: %d rows selected, at most %d at once", actions.ErrInvalid, len(refs), maxBulkItems), "")
		return
	case s.opts.Data == nil:
		s.finishActionWith(w, r, actions.ErrNoWriter, "")
		return
	}

	rows := make([]bulkRow, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		rns, kind, name, ok := splitItemRef(ref)
		if !ok || rns != ns || mediakind.Kind(kind) != childKind {
			s.finishActionWith(w, r, fmt.Errorf("%w: %q is not %s %s of this %s", actions.ErrInvalid, ref, article(childKind), childKind, containerKind), "")
			return
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		obj, parent, err := s.childOf(ctx, ns, childKind, name)
		if err != nil || parent != container {
			s.finishActionWith(w, r, fmt.Errorf("%w: %q is not %s %s of this %s", actions.ErrInvalid, ref, article(childKind), childKind, containerKind), "")
			return
		}
		rows = append(rows, bulkRow{name: name, obj: obj})
	}

	var (
		errs []error
		done string
	)
	if action == "search" {
		done, errs = s.bulkSearch(ctx, ns, containerKind, container, childKind, rows)
	} else {
		errs = s.bulkMonitor(ctx, ns, childKind, rows, action == "monitor")
		done = fmt.Sprintf("%s %s", countNoun(len(rows)-len(errs), childKind), map[bool]string{true: "monitored", false: "unmonitored"}[action == "monitor"])
	}

	if !cardAction(r) {
		// A plain post, or htmx aimed elsewhere: the shared tail.
		s.finishAction(w, r, errors.Join(errs...))
		return
	}
	if len(errs) == 0 {
		w.Header().Set("HX-Trigger-After-Settle", "rows-bulk-done")
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var toast templ.Component
	if len(errs) > 0 {
		code, _ := actionErrorCode(errs[0])
		logging.FromContext(ctx).Error("ui bulk action failed", "err", errors.Join(errs...), "failed", len(errs), "of", len(rows))
		toast = views.ActionErrorToast(code, fmt.Sprintf("%d of %d failed: %v", len(errs), len(rows), errs[0]))
	} else {
		toast = views.ActionStatus(done)
	}
	if err := toast.Render(ctx, w); err != nil {
		logging.FromContext(ctx).Error("render bulk status", "err", err)
		return
	}
	if action == "search" {
		return
	}
	now := time.Now()
	// An episode's row names the container that keeps it unmonitored, read
	// from its series once (episodeRowIn; R5-carried-content-B3-copies).
	var series *pb.Series
	if childKind == mediakind.Episode {
		series, _ = s.getSeries(ctx, container)
	}
	for _, row := range rows {
		if view := s.rowView(ns, row.obj, series, now); view != nil {
			if err := views.OOBRow(view).Render(ctx, w); err != nil {
				logging.FromContext(ctx).Error("render bulk row", "err", err)
				return
			}
		}
	}
}

// childOf reads the child ns/name and the name of the container it
// belongs to.
func (s *Server) childOf(ctx context.Context, ns string, kind mediakind.Kind, name string) (any, string, error) {
	switch kind {
	case mediakind.Episode:
		o, ok := s.getEpisode(ctx, name)
		if !ok {
			return nil, "", fmt.Errorf("%w: episode %s", actions.ErrNotFound, name)
		}
		return o, o.GetSeries(), nil
	case mediakind.Album:
		// An album is read of the data service, as its pages read it.
		o, ok := s.getAlbum(ctx, name)
		if !ok {
			return nil, "", fmt.Errorf("%w: album %s", actions.ErrNotFound, name)
		}
		return o, o.GetArtist(), nil
	case mediakind.Book:
		o, ok := s.getBook(ctx, name)
		if !ok {
			return nil, "", fmt.Errorf("%w: book %s", actions.ErrNotFound, name)
		}
		return o, o.GetAuthor(), nil
	case mediakind.Issue:
		o, ok := s.getIssue(ctx, name)
		if !ok {
			return nil, "", fmt.Errorf("%w: issue %s", actions.ErrNotFound, name)
		}
		return o, o.GetComic(), nil
	}
	return nil, "", fmt.Errorf("%w: %s rows are not selectable", actions.ErrInvalid, kind)
}

// bulkMonitor sets every row's monitored flag, eight writes in flight,
// and each row's object, as it was read, to what was asked of it: the
// reader's copy may not have seen the write when the rows are redrawn.
func (s *Server) bulkMonitor(ctx context.Context, ns string, kind mediakind.Kind, rows []bulkRow, monitored bool) []error {
	var (
		mu   sync.Mutex
		errs []error
		wg   sync.WaitGroup
		slot = make(chan struct{}, 8)
	)
	for i := range rows {
		wg.Add(1)
		slot <- struct{}{}
		go func(row *bulkRow) {
			defer wg.Done()
			defer func() { <-slot }()
			err := s.opts.Actions.SetMonitored(ctx, string(kind), row.name, monitored)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s %s: %w", kind, row.name, err))
				return
			}
			setRowMonitored(row.obj, monitored)
		}(&rows[i])
	}
	wg.Wait()
	return errs
}

// setRowMonitored sets a row's object, a copy read for the request, to
// monitored or not.
func setRowMonitored(obj any, monitored bool) {
	switch o := obj.(type) {
	case *pb.Episode:
		o.Monitored = &monitored
	case *pb.Album:
		o.Monitored = &monitored
	case *pb.Book:
		o.Monitored = &monitored
	case *pb.Issue:
		o.Monitored = &monitored
	}
}

// bulkSearch searches the selected rows: a season whose every episode is
// selected as one season search, a comic whose every issue is selected as
// one volume search, the rest one search each, refused above
// maxBulkSearches.
func (s *Server) bulkSearch(ctx context.Context, ns string, containerKind mediakind.Kind, container string, kind mediakind.Kind, rows []bulkRow) (string, []error) {
	singles := make([]string, 0, len(rows))
	var seasons []int32
	volume := false
	switch containerKind {
	case mediakind.Series:
		all, err := s.listEpisodes(ctx, container, nil, false)
		if err != nil {
			return "", []error{err}
		}
		total := map[int32]int{}
		for _, ep := range all {
			total[ep.GetSeasonNumber()]++
		}
		picked := map[int32][]string{}
		for _, row := range rows {
			ep := row.obj.(*pb.Episode)
			picked[ep.GetSeasonNumber()] = append(picked[ep.GetSeasonNumber()], row.name)
		}
		for n, names := range picked {
			if len(names) > 1 && len(names) == total[n] {
				seasons = append(seasons, n)
			} else {
				singles = append(singles, names...)
			}
		}
	case mediakind.Comic:
		all, err := s.listIssues(ctx, container)
		if err != nil {
			return "", []error{err}
		}
		if len(rows) > 1 && len(rows) == len(all) {
			volume = true
			break
		}
		fallthrough
	default:
		for _, row := range rows {
			singles = append(singles, row.name)
		}
	}
	if len(singles) > maxBulkSearches {
		whole := "fewer rows"
		if containerKind == mediakind.Series {
			whole = "whole seasons"
		}
		return "", []error{fmt.Errorf("%w: %d single searches at once; select %s, or at most %d", actions.ErrInvalid, len(singles), whole, maxBulkSearches)}
	}
	var errs []error
	for _, n := range seasons {
		if err := s.opts.Actions.SearchSeason(ctx, container, n); err != nil {
			errs = append(errs, fmt.Errorf("season %d: %w", n, err))
		}
	}
	if volume {
		if err := s.opts.Actions.SearchVolume(ctx, container); err != nil {
			errs = append(errs, fmt.Errorf("comic %s: %w", container, err))
		}
	}
	for _, name := range singles {
		if err := s.opts.Actions.SearchNow(ctx, string(kind), name); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", kind, name, err))
		}
	}
	return "Search queued for " + countNoun(len(rows), kind), errs
}

// rowView is a child's row as its container's page draws it; an
// episode's reads its series (nil when it could not be read) for the
// container that keeps it unmonitored.
func (s *Server) rowView(ns string, obj any, series *pb.Series, now time.Time) templ.Component {
	switch o := obj.(type) {
	case *pb.Episode:
		if series != nil {
			return views.EpisodeRowView(episodeRowIn(ns, o, episodeContainer(series, o.GetSeasonNumber()), now))
		}
		return views.EpisodeRowView(episodeRow(ns, o, now))
	case *pb.Album:
		return views.AlbumRowView(albumTableRow(ns, o, now))
	case *pb.Book:
		return views.BookRowView(bookRow(ns, o, now))
	case *pb.Issue:
		return views.IssueRowView(issueRow(ns, o, now))
	}
	return nil
}

// countNoun is "1 episode", "12 episodes".
func countNoun(n int, kind mediakind.Kind) string {
	if n == 1 {
		return "1 " + string(kind)
	}
	return fmt.Sprintf("%d %ss", n, kind)
}

// article is the indefinite article of a child kind's name.
func article(kind mediakind.Kind) string {
	switch kind {
	case mediakind.Episode, mediakind.Album, mediakind.Issue:
		return "an"
	}
	return "a"
}
