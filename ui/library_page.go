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
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/views"
)

// The Library page (amendment §A3.4, Task G3-3), one page per tab with
// every card the view keeps since 2026-11-10 (owner: "We should probably
// not paginate the libraries so we can mass select and scroll more
// smoothly"), its custom filter builder's routes, and its stream. Since the
// stateless ui design (2026-12-03) every one of them is a query of the data
// service (clustarr.v1.LibraryService): the service applies the view and
// answers the cards, the manifest, the A-Z bar and the filter's choices;
// the page maps each card's message to its markup and holds nothing.

// queryLibrary asks the data service for tab in view, with what more asks.
func (s *Server) queryLibrary(ctx context.Context, view libraryView, more func(*pb.QueryLibraryRequest)) (*pb.QueryLibraryResponse, error) {
	if s.opts.Data == nil {
		return nil, status.Error(codes.Unavailable, "no data service")
	}
	req := view.request()
	if more != nil {
		more(req)
	}
	return s.opts.Data.Library.QueryLibrary(ctx, req)
}

// handleLibrary renders a tab's Library page in the view its query names
// (libraryView): its leading cards, an empty root for each of the rest, the A-Z bar,
// plus the toolbar's single "Rescan", live when a root folder of the tab's
// kinds exists (rootFoldersOf, narrowed by rootFoldersFor).
func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
	view := parseLibraryView(tab, r.URL.Query())
	resp, err := s.queryLibrary(r.Context(), view, func(req *pb.QueryLibraryRequest) {
		req.PageSize, req.IncludeManifest, req.Facets = views.LibraryFirstCards, true, view.facets()
	})
	if err != nil {
		logging.FromContext(r.Context()).Error("query the library", "tab", tab, "err", err)
		http.Error(w, "The library could not be read; try again shortly.", http.StatusServiceUnavailable)
		return
	}
	ns := s.opts.Namespace
	page := views.LibraryPage{Namespace: ns, Cards: views.CardsOf(ns, resp.GetCards()), Kept: int(resp.GetKept())}
	if page.Kept > len(page.Cards) {
		page.Rest = views.Blanks(ns, resp.GetManifest(), page.Cards)
	}
	// The bar means nothing under any order but the title's, A to Z.
	var bar []views.Jump
	if view.Sort == cards.SortTitle && !view.Desc {
		bar = jumps(ns, resp.GetJumps(), page.Kept)
	}
	every := s.rootFoldersOf(r.Context(), pb.RootFolderKind_ROOT_FOLDER_KIND_UNSPECIFIED)
	rootFolders := rootFoldersFor(every, tab)
	// Not preloadable: only the sidebar opens a tab, and its rows are
	// fetched and kept by the page (ui/assets/js/navcache.js), not the HTTP
	// cache.
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	out, done := compressed(w, r)
	defer done()
	base := "/library/" + string(tab)
	tb := view.toolbar(base, facetsOf(resp), int(resp.GetTotal()), page.Kept)
	tb.Kinds = gridKinds(resp, page)
	if err := views.Library(tab, page, tb, rootFolders, bar, moveTargets(s.opts.Namespace, s.allRootFolders(r.Context()), tab)).Render(r.Context(), out); err != nil {
		logging.FromContext(r.Context()).Error("render library page", "err", err)
	}
}

// gridKinds counts the kinds of the cards the view keeps, for the count's
// nouns (views.countPhrase): the manifest's, or the cards' when it sent
// none.
func gridKinds(resp *pb.QueryLibraryResponse, page views.LibraryPage) map[mediakind.Kind]int {
	var kinds []mediakind.Kind
	if m := resp.GetManifest(); len(m) > 0 {
		kinds = make([]mediakind.Kind, 0, len(m))
		for _, e := range m {
			kinds = append(kinds, cards.KindOf(e.GetKind()))
		}
	} else {
		for _, c := range page.Cards {
			kinds = append(kinds, c.Kind)
		}
	}
	return views.KindsOf(kinds)
}

// facetsOf are a query's facets by field.
func facetsOf(resp *pb.QueryLibraryResponse) map[string][]string {
	out := map[string][]string{}
	for _, f := range resp.GetFacets() {
		out[f.GetField()] = f.GetValues()
	}
	return out
}

// compressed is w gzipped when the browser takes gzip: a tab's page is
// every card, about 5 KB of markup each and alike enough to shrink tens of
// times over. done flushes and closes the stream.
func compressed(w http.ResponseWriter, r *http.Request) (io.Writer, func()) {
	if !acceptsGzip(r) {
		return w, func() {}
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.Header().Add("Vary", "Accept-Encoding")
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		w.Header().Del("Content-Encoding")
		return w, func() {}
	}
	return gz, func() { _ = gz.Close() }
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc, q, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(enc), "gzip") {
			return strings.TrimSpace(q) != "q=0"
		}
	}
	return false
}

// handleLibraryFilter applies the custom filter dialog: the view its rows
// ask for (viewFromBuilder), as the page's own URL -- a redirect, so the
// address bar, the stream and a shared link all carry the filter as ?f.
func (s *Server) handleLibraryFilter(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
	view := viewFromBuilder(tab, r.URL.Query())
	http.Redirect(w, r, view.href("/library/"+string(tab)), http.StatusSeeOther)
}

// filterRowIndex is what a builder row's index may be: it names the row's
// fields and sits inside the row's hx-trigger expression, so nothing but
// letters and digits.
var filterRowIndex = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// handleLibraryFilterRow renders one builder row: a new one, its index
// made here, for "Add condition"; or a row redrawn because its field or
// predicate changed (?row=<i> with the row's own fields), which keeps the
// predicate and values only while the field is the one it was drawn for
// (prev.<i>). An enum's or a list's choices are the values the tab's items
// carry, which the service answers.
func (s *Server) handleLibraryFilterRow(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
	q := r.URL.Query()
	index := q.Get("row")
	if !filterRowIndex.MatchString(index) {
		index = strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	key := q.Get("field." + index)
	var op cards.Op
	var values []string
	if key != "" && key == q.Get("prev."+index) {
		op, values = cards.Op(q.Get("op."+index)), q["value."+index]
	}
	var choices []string
	if f := rowField(tab, key); hasChoices(f) {
		resp, err := s.queryLibrary(r.Context(), libraryView{Tab: tab, Sort: cards.SortTitle, Filter: cards.FilterAll}, func(req *pb.QueryLibraryRequest) {
			req.Facets = []string{f.Key}
		})
		if err != nil {
			logging.FromContext(r.Context()).Error("query the library's choices", "tab", tab, "field", f.Key, "err", err)
		}
		choices = facetsOf(resp)[f.Key]
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.FilterRowView(string(tab), filterRow(tab, choices, index, key, op, values)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render library filter row", "err", err)
	}
}

// maxCardsPerRequest bounds POST /library/{tab}/cards: more than any tab
// holds, so a cold page asking for every card still gets them.
const maxCardsPerRequest = 20000

// handleLibraryCards answers the stream's new and changed cards: the
// tab's cards named by the repeated "id" field (views.CardID), in that
// order, any the tab no longer holds left out. A read, posted only
// because a list of ids can outgrow a URL.
func (s *Server) handleLibraryCards(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ids := r.PostForm["id"]
	if len(ids) > maxCardsPerRequest {
		ids = ids[:maxCardsPerRequest]
	}
	ns := s.opts.Namespace
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		if name, ok := cardName(id, ns); ok {
			names = append(names, name)
		}
	}
	var items []views.Card
	if len(names) > 0 {
		resp, err := s.queryLibrary(r.Context(), libraryView{Tab: tab, Sort: cards.SortTitle, Filter: cards.FilterAll}, func(req *pb.QueryLibraryRequest) {
			req.Names = names
		})
		if err != nil {
			logging.FromContext(r.Context()).Error("query library cards", "tab", tab, "err", err)
			http.Error(w, "The library could not be read; try again shortly.", http.StatusServiceUnavailable)
			return
		}
		items = views.CardsOf(ns, resp.GetCards())
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	out, done := compressed(w, r)
	defer done()
	if err := views.LibraryCards(items).Render(r.Context(), out); err != nil {
		logging.FromContext(r.Context()).Error("render library cards", "err", err)
	}
}

// cardName is the item name a CardID in namespace ns names.
func cardName(id, ns string) (string, bool) {
	for _, k := range []mediakind.Kind{
		mediakind.Movie, mediakind.Series, mediakind.Artist, mediakind.Author, mediakind.Book, mediakind.Audiobook, mediakind.Comic,
	} {
		if name, ok := strings.CutPrefix(id, views.CardID(k, ns, "")); ok && name != "" {
			return name, true
		}
	}
	return "", false
}

// libraryRecheck is how often a tab's stream asks for its manifest though
// no change was seen: a date condition ("added in the last 7 days") moves
// with the clock, and a change a broken watch missed is caught up.
const libraryRecheck = 30 * time.Second

// librarySettle is how long a tab's stream waits after a change for the
// changes that come with it (a pass writes many items at once), so a burst
// asks for one manifest.
const librarySettle = 500 * time.Millisecond

// handleLibraryEvents streams a tab's Library page in the page's view. It
// sends no markup: whenever the cards the view keeps, their order or their
// fingerprints change, a library-manifest event lists them, and
// ui/assets/js/library.js fetches the new and changed ones from
// handleLibraryCards. The stream follows a Watch of the tab's kinds
// (libraryWatch) and asks the service for the manifest after a change, and
// at libraryRecheck regardless; the ui computes nothing.
func (s *Server) handleLibraryEvents(w http.ResponseWriter, r *http.Request) {
	tab, ok := cards.ParseTab(r.PathValue("tab"))
	if !ok {
		notFound(w, r)
		return
	}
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
	// The SSE art event (artwork design §B.8 as amended 2026-10-07): a
	// changed cover of an item on the page.
	// The stream's own watch of the artwork store, for the tab's kinds.
	art := s.watchArt(ctx, func(key string) bool { return artOnTab(key, tab) })
	changed := s.libraryWatch(ctx, tab)
	recheck := s.opts.LibraryRecheck
	if recheck <= 0 {
		recheck = libraryRecheck
	}
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()

	view := parseLibraryView(tab, r.URL.Query())
	ns := s.opts.Namespace
	ka := newKeepalive()
	defer ka.Stop()
	var last string
	send := func() bool {
		resp, err := s.queryLibrary(ctx, view, func(req *pb.QueryLibraryRequest) { req.IncludeManifest = true })
		if err != nil {
			if ctx.Err() == nil {
				logging.FromContext(ctx).Warn("query the library's manifest", "tab", tab, "err", err)
			}
			return true
		}
		m := views.LibraryManifest(ns, resp.GetManifest(), int(resp.GetTotal()))
		if m == last {
			return true
		}
		if !writeSSEEvent(w, "library-manifest", m) {
			return false
		}
		last = m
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
		case e := <-art:
			if !writeArtEvent(w, e) {
				return
			}
			flusher.Flush()
			ka.Sent()
		}
	}
}

// artOnTab reports whether an image key's item is of one of tab's kinds.
func artOnTab(key string, tab cards.Tab) bool {
	kind, _, _ := strings.Cut(key, "/")
	switch mediakind.Kind(kind) {
	case mediakind.Movie:
		return tab == cards.TabMovies
	case mediakind.Series:
		return tab == cards.TabTV || tab == cards.TabAnime
	case mediakind.Artist:
		return tab == cards.TabMusic
	case mediakind.Author:
		// An author is carded with the books or, under an audiobook
		// root, with the audiobooks: which is the data service's to say.
		return tab == cards.TabBooks || tab == cards.TabAudiobooks
	case mediakind.Book:
		return tab == cards.TabBooks
	case mediakind.Comic:
		return tab == cards.TabComics
	case mediakind.Audiobook:
		return tab == cards.TabAudiobooks
	}
	return false
}

// libraryKinds are the kinds whose changes move a tab's cards: its items'
// kinds, and the root folders where they decide the tab -- which of TV and
// Anime a series is carded on, and which of Books and Audiobooks an author.
func libraryKinds(tab cards.Tab) []pb.ResourceKind {
	switch tab {
	case cards.TabMovies:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_MOVIE}
	case cards.TabTV, cards.TabAnime:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_SERIES, pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER}
	case cards.TabMusic:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_ARTIST}
	case cards.TabBooks:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_AUTHOR, pb.ResourceKind_RESOURCE_KIND_BOOK, pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER}
	case cards.TabComics:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_COMIC}
	case cards.TabAudiobooks:
		return []pb.ResourceKind{pb.ResourceKind_RESOURCE_KIND_AUDIOBOOK, pb.ResourceKind_RESOURCE_KIND_AUTHOR, pb.ResourceKind_RESOURCE_KIND_ROOT_FOLDER}
	}
	return nil
}

// libraryWatch follows a Watch of tab's kinds until ctx ends and signals on
// the channel it answers once the changes of a burst have settled
// (librarySettle); its first signal is when the watch is in place, so the
// stream's first manifest is read after it. A watch that ends is opened
// again after a pause, with a signal, since changes may have been missed.
// Each event's object is dropped as it is read: nothing is kept.
func (s *Server) libraryWatch(ctx context.Context, tab cards.Tab) <-chan struct{} {
	return s.watchKinds(ctx, string(tab), libraryKinds(tab))
}

// watchKinds follows a Watch of kinds until ctx ends and signals on the
// channel it answers once the changes of a burst have settled
// (librarySettle); its first signal is when the watch is in place, so the
// stream's first read comes after it. A watch that ends is opened again
// after a pause, with a signal, since changes may have been missed. what
// names the stream in the log. Each event's object is dropped as it is
// read: nothing is kept.
func (s *Server) watchKinds(ctx context.Context, what string, kinds []pb.ResourceKind) <-chan struct{} {
	out := make(chan struct{}, 1)
	signal := func() {
		select {
		case out <- struct{}{}:
		default:
		}
	}
	if s.opts.Data == nil {
		signal()
		return out
	}
	req := &pb.WatchRequest{}
	for _, k := range kinds {
		req.Selectors = append(req.Selectors, &pb.WatchSelector{Kind: k})
	}
	go func() {
		pause := time.Second
		for ctx.Err() == nil {
			stream, err := s.opts.Data.Events.Watch(ctx, req)
			if err == nil {
				_, err = stream.Header()
			}
			if err == nil {
				pause = time.Second
				signal()
				err = followLibrary(ctx, stream, signal)
			}
			if ctx.Err() != nil {
				return
			}
			logging.FromContext(ctx).Debug("a watch ended; watching again", "stream", what, "err", err)
			signal()
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
			pause = min(2*pause, time.Minute)
		}
	}()
	return out
}

// followLibrary reads stream's events until it ends, signalling once each
// burst has settled.
func followLibrary(ctx context.Context, stream pb.EventService_WatchClient, signal func()) error {
	events := make(chan error, 1)
	go func() {
		for {
			if _, err := stream.Recv(); err != nil {
				events <- err
				return
			}
			events <- nil
		}
	}()
	var settle <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-events:
			if err != nil {
				return err
			}
			if settle == nil {
				settle = time.After(librarySettle)
			}
		case <-settle:
			settle = nil
			signal()
		}
	}
}

// writeSSEEvent writes one named event, its data a line per line of data.
func writeSSEEvent(w io.Writer, name, data string) bool {
	var buf bytes.Buffer
	buf.WriteString("event: ")
	buf.WriteString(name)
	buf.WriteByte('\n')
	for line := range strings.SplitSeq(data, "\n") {
		buf.WriteString("data: ")
		buf.WriteString(line)
		buf.WriteByte('\n')
	}
	buf.WriteByte('\n')
	_, err := w.Write(buf.Bytes())
	return err == nil
}
