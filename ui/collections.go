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
	"slices"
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
	byLibrary := map[string][]views.CollectionRow{}
	for _, pc := range items {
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
		lib := s.libraryTitle(pc.GetLibrary())
		byLibrary[lib] = append(byLibrary[lib], row)
	}
	var p views.CollectionsPage
	for lib, rows := range byLibrary {
		slices.SortFunc(rows, func(a, b views.CollectionRow) int {
			return strings.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title))
		})
		p.Libraries = append(p.Libraries, views.CollectionLibrary{Title: lib, Rows: rows})
	}
	slices.SortFunc(p.Libraries, func(a, b views.CollectionLibrary) int { return strings.Compare(a.Title, b.Title) })
	return p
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
