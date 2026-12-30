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
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/cards"
	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/plexfilter"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Collections page's handlers
// (docs/superpowers/specs/2026-11-10-plex-collections-design.md): the list,
// the editor (a page; its buttons answer with the form redrawn), and the
// three writes through ui/actions. The spec is checked here, before a
// write (pkg/plexfilter.Validate); ui/actions may not import it.

const collectionsPath = "/library/collections"

// languageSuggestions are ISO 639-1 codes a language field offers.
var languageSuggestions = []string{"ar", "de", "en", "es", "fr", "hi", "it", "ja", "ko", "nl", "pl", "pt", "ru", "sv", "zh"}

// conditionSynced is a collection's condition that cluster-plex has it in
// Plex as its settings say.
const conditionSynced = "Synced"

func (s *Server) plexCollections(ctx context.Context) ([]*pb.PlexCollection, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.PlexCollection
	req := &pb.ListPlexCollectionsRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.PlexCollections.ListPlexCollections(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("list collections: %w", err)
		}
		out = append(out, page.GetPlexCollections()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

// conditionOf is the condition of conds of a type; nil for none.
func conditionOf(conds []*pb.Condition, kind string) *pb.Condition {
	for _, c := range conds {
		if c.GetType() == kind {
			return c
		}
	}
	return nil
}

func (s *Server) collectionsPage(ctx context.Context) views.CollectionsPage {
	items, err := s.plexCollections(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("list collections", "err", err)
	}
	layouts, err := s.plexHubLayouts(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("list hub layouts", "err", err)
	}
	hubs := hubLayouts(layouts)
	rowOf := func(pc *pb.PlexCollection) views.CollectionRow {
		row := views.CollectionRow{
			Namespace: s.opts.Namespace, Name: pc.GetId(), Title: collectionTitle(pc),
			Reading: plexfilter.Describe(pc), Items: pc.GetState().GetItemCount(),
			Hub: s.collectionHubFlags(pc, hubs[s.libraryTitle(pc.GetLibrary())]),
		}
		if u := pc.GetPoster().GetUrl(); u != "" {
			row.Poster = s.searchArt.URL(u)
		}
		if c := conditionOf(pc.GetState().GetConditions(), conditionSynced); c != nil {
			row.Reason, row.Message, row.Synced = c.GetReason(), c.GetMessage(), c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE
		}
		return row
	}
	// The recommender's collections of a library are one entry, as the Hubs
	// page folds them into one hub (owner, 2026-12-30: "Recommended
	// collections should appear like they do in Hubs").
	children := recommenderChildren(items)
	byLibrary := map[string][]views.CollectionRow{}
	recommended := map[string][]*pb.PlexCollection{}
	for _, pc := range items {
		lib := s.libraryTitle(pc.GetLibrary())
		if isRecommenderCollection(pc, children) {
			recommended[lib] = append(recommended[lib], pc)
			if _, ok := byLibrary[lib]; !ok {
				byLibrary[lib] = nil
			}
			continue
		}
		byLibrary[lib] = append(byLibrary[lib], rowOf(pc))
	}
	var p views.CollectionsPage
	for lib, rows := range byLibrary {
		slices.SortFunc(rows, func(a, b views.CollectionRow) int {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		})
		l := views.CollectionLibrary{Title: lib, Rows: rows}
		if recs := recommended[lib]; len(recs) > 0 {
			l.Recommended = recommendedGroup(s.recommendedHubTitle(lib, items), recs, rowOf)
		}
		p.Libraries = append(p.Libraries, l)
	}
	slices.SortFunc(p.Libraries, func(a, b views.CollectionLibrary) int { return strings.Compare(a.Title, b.Title) })
	return p
}

// recommenderChildren are the collections a recommender collection's state
// names: each person's collection and each row the manager made beside one.
func recommenderChildren(items []*pb.PlexCollection) map[string]bool {
	out := map[string]bool{}
	for _, pc := range items {
		for _, p := range pc.GetState().GetRecommended().GetPeople() {
			if p.GetCollection() != "" {
				out[p.GetCollection()] = true
			}
		}
		for _, r := range pc.GetState().GetRecommended().GetRows() {
			if r.GetCollection() != "" {
				out[r.GetCollection()] = true
			}
		}
	}
	return out
}

// isRecommenderCollection is whether pc is the recommender's: a recommended
// collection, one a recommended collection's state names, or one carrying a
// person's row label.
func isRecommenderCollection(pc *pb.PlexCollection, children map[string]bool) bool {
	return pc.GetRecommended() != nil || children[pc.GetId()] ||
		slices.ContainsFunc(slices.Concat(pc.GetLabels(), pc.GetState().GetLabels()), recommend.IsRowLabel)
}

// recommendedGroup is the one entry a library's recommender collections
// are: its declarations (a collection no other's state names), each with
// the people it is for, their collections and their rows; and what none
// names. rowOf is the list's row of a collection.
func recommendedGroup(title string, recs []*pb.PlexCollection, rowOf func(*pb.PlexCollection) views.CollectionRow) *views.RecommendedGroup {
	children := recommenderChildren(recs)
	byID := make(map[string]*pb.PlexCollection, len(recs))
	for _, pc := range recs {
		byID[pc.GetId()] = pc
	}
	g := &views.RecommendedGroup{Title: title}
	used := map[string]bool{}
	note := func(r views.CollectionRow) views.CollectionRow {
		used[r.Name] = true
		if r.Reason != "" && !r.Synced {
			g.Unsynced++
		}
		return r
	}
	rowsOf := func(pc *pb.PlexCollection) []views.RecommendedLine {
		var out []views.RecommendedLine
		for _, r := range pc.GetState().GetRecommended().GetRows() {
			line := views.RecommendedLine{Title: r.GetTitle(), Titles: r.GetTitles()}
			if c := byID[r.GetCollection()]; c != nil {
				row := note(rowOf(c))
				line.Collection = &row
				line.Title = cmp.Or(line.Title, row.Title)
			}
			if line.Title != "" {
				out = append(out, line)
			}
		}
		return out
	}
	var decls []*pb.PlexCollection
	for _, pc := range recs {
		if pc.GetRecommended() != nil && !children[pc.GetId()] {
			decls = append(decls, pc)
		}
	}
	slices.SortFunc(decls, func(a, b *pb.PlexCollection) int {
		if c := strings.Compare(strings.ToLower(collectionTitle(a)), strings.ToLower(collectionTitle(b))); c != 0 {
			return c
		}
		return strings.Compare(a.GetId(), b.GetId())
	})
	for _, d := range decls {
		r := d.GetRecommended()
		decl := views.RecommendedDeclaration{
			Row: note(rowOf(d)), Who: recommendedWho(r), Smart: r.GetSmart() != nil, Rows: rowsOf(d),
		}
		for _, p := range d.GetState().GetRecommended().GetPeople() {
			person := views.RecommendedPerson{Name: p.GetName(), Waiting: p.GetState() == personWaiting}
			person.Status = personStatus(p)
			if c := byID[p.GetCollection()]; c != nil {
				row := note(rowOf(c))
				person.Collection = &row
				person.Rows = rowsOf(c)
			}
			decl.People = append(decl.People, person)
			g.People++
			if person.Waiting {
				g.Waiting++
			}
		}
		slices.SortStableFunc(decl.People, func(a, b views.RecommendedPerson) int {
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		})
		g.Declarations = append(g.Declarations, decl)
	}
	for _, pc := range recs {
		if !used[pc.GetId()] {
			g.Others = append(g.Others, note(rowOf(pc)))
		}
	}
	slices.SortFunc(g.Others, func(a, b views.CollectionRow) int {
		return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
	})
	g.Collections = len(used)
	return g
}

// The states the manager's keeper gives a person a recommended collection
// is for (api PlexRecommendedPersonState).
const (
	personWaiting = "Waiting"
	personListed  = "Listed"
)

// personStatus is what the page says of a person a recommended collection
// is for: why they wait, or what their list holds. Nothing here is theirs
// to hide: a count, never a title or a profile value.
func personStatus(p *pb.PlexRecommendedPerson) string {
	switch p.GetState() {
	case personWaiting:
		return fmt.Sprintf("Waiting: %d of %d titles of evidence", p.GetEvidence(), recommend.MinEvidence)
	case personListed:
		if p.GetPicks() < recommend.MinRowPicks {
			return "Listed, too few titles that suit them"
		}
		return "Listed: " + countOf(int(p.GetPicks()), "title", "titles")
	}
	return ""
}

// countOf is "1 title", "2 titles".
func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// recommendedWho is who a declaration is for.
func recommendedWho(r *pb.PlexRecommended) string {
	switch {
	case r.GetEveryone():
		return "Everyone"
	case len(r.GetUsers()) > 0:
		return strings.Join(r.GetUsers(), ", ")
	}
	return "The server's owner"
}

// collectionTitle is the title the page lists a collection under: its
// own, or for a TMDB collection that takes TMDB's, the collection's id.
func collectionTitle(c *pb.PlexCollection) string {
	if c.GetTitle() == "" && c.GetTmdbCollection() != nil {
		return fmt.Sprintf("TMDB collection %d", c.GetTmdbCollection().GetId())
	}
	return c.GetTitle()
}

// newCollectionName is a new collection's resource name: from its title,
// or for a TMDB collection without one, from the collection's id.
func newCollectionName(c *pb.PlexCollection) string {
	if c.GetTitle() == "" && c.GetTmdbCollection() != nil {
		return fmt.Sprintf("tmdb-collection-%d", c.GetTmdbCollection().GetId())
	}
	return actions.PlexCollectionName(c.GetTitle())
}

func (s *Server) handleCollections(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Collections(s.collectionsPage(r.Context())).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Collections page", "err", err)
	}
}

func (s *Server) handleCollectionsList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.CollectionsList(s.collectionsPage(r.Context())).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Collections list", "err", err)
	}
}

// editorModel is the editor for spec. Neither its page nor an answer to an
// editor op carries a value list: a box asks for its own
// (handleCollectionSuggest).
func (s *Server) editorModel(ctx context.Context, namespace, name string, generation int64, spec *pb.PlexCollection, why string) views.CollectionEditor {
	e := views.CollectionEditor{Namespace: namespace, Name: name, Generation: generation, Spec: spec, Error: why}
	if name == "" {
		e.Libraries = s.editorLibraries(ctx, spec.GetItemType())
	}
	if spec.GetMembers() != nil {
		// The members' cards, in one ask: the title, year and poster each
		// shows; a member the library no longer holds keeps its name.
		var refs []*pb.LibraryItemRef
		for _, m := range spec.GetMembers().GetItems() {
			if ref, ok := refOf(strings.ToLower(m.GetKind()), m.GetName()); ok {
				refs = append(refs, ref)
			}
		}
		held, _ := s.libraryItems(ctx, namespace, false, refs...)
		byRef := make(map[string]cards.LibraryItem, len(held))
		for _, it := range held {
			byRef[memberKind(it.Kind)+"/"+it.Ref.Name] = it
		}
		for _, m := range spec.GetMembers().GetItems() {
			c := views.CollectionMember{Kind: m.GetKind(), Name: m.GetName(), Title: m.GetName()}
			if it, ok := byRef[m.GetKind()+"/"+m.GetName()]; ok {
				c.Title, c.Year, c.Poster = it.Title, it.Year, it.Poster
			}
			e.Members = append(e.Members, c)
		}
	}
	if u := spec.GetPoster().GetUrl(); u != "" {
		e.PosterPreview = s.searchArt.URL(u)
	}
	if u := spec.GetBackground().GetUrl(); u != "" {
		e.BackgroundPreview = s.searchArt.URL(u)
	}
	return e
}

// editorLibraries are the Plex libraries a new collection of an item type
// may be made in (R3-overlay-B3: Library is a select of them, beside Holds):
// the sharing's catalogue of the server's libraries of that type -- movie
// libraries for movies, show libraries for shows, seasons and episodes --
// sorted by title. A server whose catalogue is not known yet falls back to
// the libraries the existing collections name, as the box's list did.
func (s *Server) editorLibraries(ctx context.Context, t pb.PlexItemType) []string {
	want := "show"
	if t == pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE {
		want = "movie"
	}
	libs := map[string]bool{}
	if ps, err := s.plexSharing(ctx); err == nil {
		for _, l := range ps.GetState().GetLibraries() {
			if l.GetType() == want && l.GetTitle() != "" {
				libs[l.GetTitle()] = true
			}
		}
	}
	if len(libs) == 0 {
		items, _ := s.plexCollections(ctx)
		for _, pc := range items {
			libs[s.libraryTitle(pc.GetLibrary())] = true
		}
	}
	out := make([]string, 0, len(libs))
	for l := range libs {
		out = append(out, l)
	}
	slices.Sort(out)
	return out
}

// memberKind is the PlexMember kind of a library item's media kind, or ""
// for one no collection holds.
func memberKind(k mediakind.Kind) string {
	switch k {
	case mediakind.Movie:
		return "Movie"
	case mediakind.Series:
		return "Series"
	}
	return ""
}

// handleCollectionMembers answers the member search of a normal
// collection's editor: up to 10 of the library's movies (a movie
// collection) or series (a show collection) whose title matches q.
func (s *Server) handleCollectionMembers(w http.ResponseWriter, r *http.Request) {
	want := "Movie"
	if enumOf[pb.PlexItemType](r.URL.Query().Get("itemType")) == pb.PlexItemType_PLEX_ITEM_TYPE_SHOW {
		want = "Series"
	}
	// A collection holds unmonitored items too, which the find box alone
	// leaves out unless asked.
	var hits []views.CollectionMember
	for _, it := range s.findIn(r.Context(), &pb.FindLibraryRequest{
		Query: r.URL.Query().Get("q"), Kinds: []pb.MediaKind{cards.KindEnum(mediakind.Kind(strings.ToLower(want)))}, Unmonitored: true, Limit: 10,
	}) {
		hits = append(hits, views.CollectionMember{Kind: want, Name: it.Ref.Name, Title: it.Title, Year: it.Year, Poster: it.Poster})
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.CollectionMemberHits(r.URL.Query().Get("q"), hits).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the member search", "err", err)
	}
}

// valueSuggestions are the values clustarr's own metadata offers for one
// field of an item type -- where Plex got them, clustarr being its metadata
// provider, and cluster-plex writing a TMDB keyword as a Plex label --
// asked of the data service (the values the library's tabs carry, only the
// facets that feed the field), or the language codes for a language field.
// Sorted, each once.
func (s *Server) valueSuggestions(ctx context.Context, t pb.PlexItemType, field string) []string {
	if f, ok := plexfilter.Lookup(t, field); ok && (f.Type == plexfilter.TypeAudioLanguage || f.Type == plexfilter.TypeSubtitleLanguage) {
		return slices.Clone(languageSuggestions)
	}
	tabs := []string{"tv", "anime"}
	// The facet each value box's field is fed by; Plex lists a series'
	// sub-genres as further genres.
	feeds := map[string][]string{"show.genre": {"genres", "subGenres"}, "show.network": {"network"}, "show.studio": {"studio"}, "show.label": {"keywords"}}
	if t == pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE {
		tabs = []string{"movies"}
		feeds = map[string][]string{"genre": {"genres"}, "studio": {"studio"}, "label": {"keywords"}}
	}
	facets, ok := feeds[field]
	if !ok {
		return nil
	}
	set := map[string]bool{}
	for _, f := range s.facetValues(ctx, tabs, facets...) {
		if !slices.Contains(facets, f.GetField()) {
			continue
		}
		for _, v := range f.GetValues() {
			if v = strings.TrimSpace(v); v != "" {
				set[v] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// handleCollectionSuggest answers a value box's first focus
// (R4-collections-users-2): its field's value list, one datalist, which the
// box appends into the page's #collection-suggest-lists. A field with no
// list is not found.
func (s *Server) handleCollectionSuggest(w http.ResponseWriter, r *http.Request) {
	t := enumOf[pb.PlexItemType](r.URL.Query().Get("itemType"))
	field := r.URL.Query().Get("field")
	if t == pb.PlexItemType_PLEX_ITEM_TYPE_UNSPECIFIED || !views.SuggestsField(t, field) {
		notFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.SuggestionList(field, s.valueSuggestions(r.Context(), t, field)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a value list", "err", err)
	}
}

func (s *Server) renderEditorPage(w http.ResponseWriter, r *http.Request, status int, e views.CollectionEditor) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := views.CollectionEditorPage(e).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the collection editor", "err", err)
	}
}

func (s *Server) handleCollectionNew(w http.ResponseWriter, r *http.Request) {
	t := enumOf[pb.PlexItemType](r.URL.Query().Get("itemType"))
	if t == pb.PlexItemType_PLEX_ITEM_TYPE_UNSPECIFIED {
		t = pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE
	}
	c := blankCondition(t)
	spec := &pb.PlexCollection{ItemType: t, Filter: &pb.PlexFilter{
		Match: pb.PlexMatch_PLEX_MATCH_ALL, Rules: []*pb.PlexFilterRule{{Field: c.GetField(), Operator: c.GetOperator()}},
	}}
	s.renderEditorPage(w, r, http.StatusOK, s.editorModel(r.Context(), s.opts.Namespace, "", 0, spec, ""))
}

func (s *Server) handleCollectionEdit(w http.ResponseWriter, r *http.Request) {
	if s.opts.Data == nil || r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return
	}
	pc, err := s.opts.Data.PlexCollections.GetPlexCollection(r.Context(), &pb.GetPlexCollectionRequest{Id: r.PathValue("name")})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			notFound(w, r)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	e := s.editorModel(r.Context(), s.opts.Namespace, pc.GetId(), pc.GetGeneration(), pc, "")
	e.Why = pc.GetRecommended() != nil || slices.ContainsFunc(pc.GetLabels(), recommend.IsRowLabel)
	s.renderEditorPage(w, r, http.StatusOK, e)
}

// handleCollectionWhy is GET /library/collections/{namespace}/{name}/why:
// why a recommended collection, or one of the rows made beside it, holds
// what it holds, for each person it is for (clustarr.v1.RecommendService).
func (s *Server) handleCollectionWhy(w http.ResponseWriter, r *http.Request) {
	if s.opts.Data == nil || s.opts.Data.Recommend == nil || r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return
	}
	ans, err := s.opts.Data.Recommend.Why(r.Context(), &pb.WhyRequest{Id: r.PathValue("name")})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			notFound(w, r)
			return
		}
		logging.FromContext(r.Context()).Error("why a collection holds its titles", "err", err)
		http.Error(w, "the recommender's records are not available", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.CollectionWhyPage(views.CollectionWhy{Namespace: r.PathValue("namespace"), Name: r.PathValue("name"), Answer: ans}).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the why page", "err", err)
	}
}

// handleCollectionEditor answers an editor button: the form as posted,
// changed by the op, redrawn. Nothing is written.
func (s *Server) handleCollectionEditor(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	spec, perr := parseCollectionForm(r.PostForm)
	op := r.URL.Query().Get("op")
	at := r.URL.Query().Get("at")
	focus := editorFocusBefore(spec, op, at)
	if err := editorOp(spec, op, at); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if op == "refresh" && spec.GetFilter() != nil && len(spec.Filter.Rules) == 0 {
		c := blankCondition(spec.GetItemType())
		spec.Filter.Rules = []*pb.PlexFilterRule{{Field: c.GetField(), Operator: c.GetOperator()}}
	}
	if op == "refresh" {
		smartJustOn(spec, r.PostForm.Get("focus"))
	}
	why := ""
	if perr != nil {
		why = perr.Error()
	}
	e := s.editorModel(r.Context(), r.PostForm.Get("namespace"), r.PostForm.Get("name"), formGeneration(r.PostForm), spec, why)
	e.FocusName = editorFocusAfter(spec, op, at, focus, r.PostForm.Get("focus"))
	if op == "refresh" && e.FocusName == "itemType" {
		e.NewType = true
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.CollectionEditorForm(e).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the collection editor", "err", err)
	}
}

// savedSpec parses and checks the posted spec; the error is what the
// editor shows. An image must be one PMS will fetch: https on a public
// host, or under the ui's own /art/ when the ui knows its external URL.
func (s *Server) savedSpec(r *http.Request) (*pb.PlexCollection, error) {
	if err := r.ParseForm(); err != nil {
		return &pb.PlexCollection{}, err
	}
	spec, err := parseCollectionForm(r.PostForm)
	if err != nil {
		return spec, err
	}
	artBase := ""
	if s.opts.Plex != nil && s.opts.Plex.ExternalURL != "" {
		artBase = strings.TrimSuffix(s.opts.Plex.ExternalURL, "/") + "/art/"
	}
	for _, img := range []struct {
		name string
		v    *pb.PlexImage
	}{{"poster", spec.GetPoster()}, {"background", spec.GetBackground()}} {
		if img.v == nil {
			continue
		}
		if err := plexfilter.ImageURLAllowed(img.v.GetUrl(), artBase); err != nil {
			return spec, fmt.Errorf("%s: %w", img.name, err)
		}
	}
	return spec, plexfilter.Validate(spec)
}

// smartJustOn gives a collection whose Smart switch was the control just
// changed, and is now on, what the personal collections design starts one
// with (2026-12-30): shuffled, and a recommended one showing only what
// whoever looks has not watched. Both stay the form's to change: a sort
// already chosen is left, and so is every later redraw.
func smartJustOn(spec *pb.PlexCollection, changed string) {
	if spec.GetSort() != nil {
		return
	}
	switch {
	case changed == "recommended.smart" && spec.GetRecommended().GetSmart() != nil:
		spec.Recommended.Smart.Unwatched = true
		spec.Sort = &pb.PlexSort{Field: "random"}
	case changed == "members.smart" && spec.GetMembers().GetSmart() != nil:
		spec.Sort = &pb.PlexSort{Field: "random"}
	}
}

func (s *Server) handleCollectionCreate(w http.ResponseWriter, r *http.Request) {
	spec, err := s.savedSpec(r)
	ns := s.opts.Namespace
	name := newCollectionName(spec)
	if err == nil {
		_, err = s.opts.Actions.CreatePlexCollection(r.Context(), name, spec)
	}
	if err != nil {
		if errors.Is(err, actions.ErrConflict) {
			err = fmt.Errorf("a collection named %q exists already: choose another title", name)
		}
		s.renderEditorPage(w, r, http.StatusBadRequest, s.editorModel(r.Context(), ns, "", 0, spec, err.Error()))
		return
	}
	http.Redirect(w, r, collectionsPath, http.StatusSeeOther)
}

func (s *Server) handleCollectionUpdate(w http.ResponseWriter, r *http.Request) {
	ns, name := r.PathValue("namespace"), r.PathValue("name")
	spec, err := s.savedSpec(r)
	gen := formGeneration(r.PostForm)
	if err == nil {
		err = s.opts.Actions.UpdatePlexCollection(r.Context(), name, gen, spec)
		if errors.Is(err, actions.ErrConflict) {
			err = errors.New("the collection was edited since this editor opened it: reload it and edit again")
		}
	}
	if err != nil {
		s.renderEditorPage(w, r, http.StatusBadRequest, s.editorModel(r.Context(), ns, name, gen, spec, err.Error()))
		return
	}
	http.Redirect(w, r, collectionsPath, http.StatusSeeOther)
}

func (s *Server) handleCollectionDelete(w http.ResponseWriter, r *http.Request) {
	err := s.opts.Actions.DeletePlexCollection(r.Context(), r.PathValue("name"))
	if err == nil {
		w.Header().Set("HX-Trigger", "collections-changed")
	}
	// From the editor (return set) the page goes back to the list; from a
	// row's menu the list redraws itself (collections-changed).
	s.finish(w, r, err, "Collection deleted", r.FormValue("return") != "")
}
