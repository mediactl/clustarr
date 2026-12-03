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

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/projection"
	"github.com/mediactl/clustarr/ui/views"
)

// The ui holds no copy of the library (the stateless ui design, 2026-12-03):
// every page asks the data service's LibraryService for the items it
// shows, and nothing here sorts, filters or counts over a collection.

// around is the page paths of the items either side of an item on its tab;
// "" at either end.
type around struct{ prev, next string }

// refOf is the service's name for an item of a kind, and false for a kind
// the library does not know (the URL's kind is untyped input).
func refOf(kind, name string) (*pb.LibraryItemRef, bool) {
	k := cards.KindEnum(mediakind.Kind(kind))
	if k == pb.MediaKind_MEDIA_KIND_UNSPECIFIED {
		return nil, false
	}
	return &pb.LibraryItemRef{Kind: k, Name: name}, true
}

// libraryItems asks the data service for the items named, in that order;
// one the library does not hold, or of a namespace other than this
// process's, is left out. With no service the library is empty. An error is
// logged and answers nothing, as an empty library does.
func (s *Server) libraryItems(ctx context.Context, ns string, neighbours bool, refs ...*pb.LibraryItemRef) ([]projection.LibraryItem, around) {
	if s.opts.Data == nil || s.opts.Data.Library == nil || len(refs) == 0 {
		return nil, around{}
	}
	if s.opts.Namespace != "" && ns != s.opts.Namespace {
		return nil, around{}
	}
	resp, err := s.opts.Data.Library.GetLibraryItems(ctx, &pb.GetLibraryItemsRequest{Items: refs, Neighbours: neighbours})
	if err != nil {
		logging.FromContext(ctx).Error("get library items", "err", err)
		return nil, around{}
	}
	items := make([]projection.LibraryItem, 0, len(resp.GetItems()))
	for _, m := range resp.GetItems() {
		items = append(items, cards.ItemOf(ns, m))
	}
	var nb around
	if p := resp.GetPrevious(); p != nil {
		nb.prev = views.DetailPath(projection.LibraryItem{Ref: projection.Ref{Namespace: ns, Name: p.GetName()}, Kind: cards.KindOf(p.GetKind())})
	}
	if n := resp.GetNext(); n != nil {
		nb.next = views.DetailPath(projection.LibraryItem{Ref: projection.Ref{Namespace: ns, Name: n.GetName()}, Kind: cards.KindOf(n.GetKind())})
	}
	return items, nb
}

// libraryItem is the item of namespace, kind and name: its card, as the
// data service gives it.
func (s *Server) libraryItem(ctx context.Context, ns, kind, name string) (projection.LibraryItem, bool) {
	item, _, ok := s.libraryItemAround(ctx, ns, kind, name)
	return item, ok
}

// libraryItemAround is libraryItem and the items either side of it on its
// tab, in one ask.
func (s *Server) libraryItemAround(ctx context.Context, ns, kind, name string) (projection.LibraryItem, around, bool) {
	ref, ok := refOf(kind, name)
	if !ok {
		return projection.LibraryItem{}, around{}, false
	}
	items, nb := s.libraryItems(ctx, ns, true, ref)
	if len(items) != 1 {
		return projection.LibraryItem{}, around{}, false
	}
	return items[0], nb, true
}

// libraryCounts is how many items each tab holds.
func (s *Server) libraryCounts(ctx context.Context) map[projection.Tab]int {
	counts := map[projection.Tab]int{}
	if s.opts.Data == nil || s.opts.Data.Library == nil {
		return counts
	}
	resp, err := s.opts.Data.Library.CountLibrary(ctx, &pb.CountLibraryRequest{})
	if err != nil {
		logging.FromContext(ctx).Error("count the library", "err", err)
		return counts
	}
	for tab, n := range resp.GetTabs() {
		counts[projection.Tab(tab)] = int(n)
	}
	return counts
}

// findLibrary is the find box's: the monitored items of tab ("" for every
// tab) matching q, the best first, as the data service ranks them.
func (s *Server) findLibrary(ctx context.Context, tab, q string) []projection.LibraryItem {
	return s.findIn(ctx, &pb.FindLibraryRequest{Tab: tab, Query: q, Limit: findLimit})
}

// findIn asks the data service's find box with req.
func (s *Server) findIn(ctx context.Context, req *pb.FindLibraryRequest) []projection.LibraryItem {
	if s.opts.Data == nil || s.opts.Data.Library == nil {
		return nil
	}
	resp, err := s.opts.Data.Library.FindLibrary(ctx, req)
	if err != nil {
		logging.FromContext(ctx).Error("find in the library", "err", err)
		return nil
	}
	items := make([]projection.LibraryItem, 0, len(resp.GetItems()))
	for _, m := range resp.GetItems() {
		items = append(items, cards.ItemOf(s.opts.Namespace, m))
	}
	return items
}

// facetValues are the values the tabs' items carry for fields, one facet
// per field and tab asked, in the service's order.
func (s *Server) facetValues(ctx context.Context, tabs []string, fields ...string) []*pb.LibraryFacet {
	if s.opts.Data == nil || s.opts.Data.Library == nil {
		return nil
	}
	var out []*pb.LibraryFacet
	for _, tab := range tabs {
		resp, err := s.opts.Data.Library.QueryLibrary(ctx, &pb.QueryLibraryRequest{Tab: tab, Facets: fields})
		if err != nil {
			logging.FromContext(ctx).Error("ask the library for its values", "tab", tab, "err", err)
			continue
		}
		out = append(out, resp.GetFacets()...)
	}
	return out
}
