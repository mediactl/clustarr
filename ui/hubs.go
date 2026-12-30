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
	"net/url"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/ui/actions"
	"github.com/mediactl/clustarr/ui/views"
)

// The Hubs page's handlers
// (docs/superpowers/specs/2026-11-16-plex-hub-layouts-design.md): the page,
// a library's section, and the two writes through ui/actions -- one hub
// edit, and the reset. The Collections page's three switches post the same
// edit.

// conditionReady is a layout's condition that cluster-plex has Plex's hubs
// as it says.
const conditionReady = "Ready"

func (s *Server) plexHubLayouts(ctx context.Context) ([]*pb.PlexHubLayout, error) {
	if s.opts.Data == nil {
		return nil, nil
	}
	var out []*pb.PlexHubLayout
	req := &pb.ListPlexHubLayoutsRequest{PageSize: listPage}
	for {
		page, err := s.opts.Data.PlexHubLayouts.ListPlexHubLayouts(ctx, req)
		if err != nil {
			return nil, fmt.Errorf("list hub layouts: %w", err)
		}
		out = append(out, page.GetPlexHubLayouts()...)
		if req.PageToken = page.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

// getPlexHubLayout reads one layout; false when there is none, and
// answered when the read failed otherwise.
func (s *Server) getPlexHubLayout(w http.ResponseWriter, r *http.Request) (*pb.PlexHubLayout, bool) {
	if s.opts.Data == nil || r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return nil, false
	}
	l, err := s.opts.Data.PlexHubLayouts.GetPlexHubLayout(r.Context(), &pb.GetPlexHubLayoutRequest{Id: r.PathValue("name")})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			notFound(w, r)
			return nil, false
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil, false
	}
	return l, true
}

// hubLayouts are the layouts by library. Two layouts of one library are
// one too many; the first by name stands.
func hubLayouts(layouts []*pb.PlexHubLayout) map[string]*pb.PlexHubLayout {
	out := map[string]*pb.PlexHubLayout{}
	for _, l := range layouts {
		k := l.GetLibrary()
		if have, ok := out[k]; !ok || l.GetId() < have.GetId() {
			out[k] = l
		}
	}
	return out
}

// hubLibrary is a library's section in namespace: l is its layout, or nil
// for a library none holds yet, which name and title then describe.
func (s *Server) hubLibrary(l *pb.PlexHubLayout, name, title string, collections []*pb.PlexCollection) views.HubLibrary {
	v := views.HubLibrary{Namespace: s.opts.Namespace, Name: name, Title: title}
	if l == nil {
		return v
	}
	st := l.GetState()
	v.Name, v.Title, v.Exists = l.GetId(), l.GetLibrary(), true
	v.Deletable = actions.LayoutInert(l) != ""
	ready := conditionOf(st.GetConditions(), conditionReady)
	v.Reported = ready != nil || len(st.GetHubs()) > 0 || st.GetSectionKey() != "" || st.GetResetHandled() != ""
	if ready != nil && ready.GetStatus() != pb.ConditionStatus_CONDITION_STATUS_TRUE {
		v.NotReady = ready.GetMessage()
		if v.NotReady == "" {
			v.NotReady = ready.GetReason()
		}
	}
	if at := st.GetResetRequested(); at != "" {
		v.ResetPending = at != st.GetResetHandled()
	}
	titles := map[string]string{}
	for _, pc := range collections {
		titles[pc.GetId()] = collectionTitle(pc)
	}
	shown := map[string]bool{}
	grouped := false
	for _, r := range actions.HubRows(l) {
		row := views.HubRow{
			Key: r.Ref.Key(), Title: r.Title, Collection: r.Kind == pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION,
			Listed: r.Listed, InPlex: r.InPlex,
			LibraryRecommended: r.LibraryRecommended, Home: r.Home, FriendsHome: r.FriendsHome,
		}
		if r.Ref == (actions.HubRef{Recommended: true}) {
			grouped = true
			row.Group, row.Title = true, s.recommendedHubTitle(l.GetLibrary(), collections)
			for _, m := range r.Members {
				shown[m.Collection] = true
				row.Members = append(row.Members, views.HubMember{
					Title: m.Title, LibraryRecommended: m.LibraryRecommended, Home: m.Home, FriendsHome: m.FriendsHome,
				})
			}
		}
		if r.Ref.Collection != "" {
			shown[r.Ref.Collection] = true
			// A collection Plex shows no hub for yet has no title in the
			// status: the resource's own.
			if t := titles[r.Ref.Collection]; t != "" && !r.InPlex {
				row.Title = t
			}
		}
		v.Rows = append(v.Rows, row)
	}
	// A recommended collection is the recommended hub's, and is offered as
	// that hub, once, while no row is it yet.
	recommended := false
	for _, pc := range collections {
		switch {
		case s.libraryTitle(pc.GetLibrary()) != l.GetLibrary():
		case pc.GetRecommended() != nil:
			recommended = true
		case !shown[pc.GetId()]:
			v.Addable = append(v.Addable, views.Choice{Key: pc.GetId(), Label: collectionTitle(pc)})
		}
	}
	if recommended && !grouped {
		v.Addable = append(v.Addable, views.Choice{
			Key: actions.HubRef{Recommended: true}.Key(), Label: s.recommendedHubTitle(l.GetLibrary(), collections),
		})
	}
	slices.SortFunc(v.Addable, func(a, b views.Choice) int {
		return strings.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label))
	})
	return v
}

// namePlaceholder is what a recommended collection for everyone writes
// where a person's name goes (app/recommend/controller).
const namePlaceholder = "{name}"

// recommendedHubTitle is what the library's one hub of recommended
// collections is called (owner, 2026-12-29: "Recommended Movies",
// "Recommended Shows"): the title of the library's declaration for
// everyone up to its "{name}", without the "for" that leads to it
// ("Recommended Shows for {name}" is "Recommended Shows"); a declaration
// whose title has no {name} is the title itself (the personal collections
// design, 2026-12-30: one title for everyone's smart collections); else
// "Recommended" and the library's title.
func (s *Server) recommendedHubTitle(library string, collections []*pb.PlexCollection) string {
	var declared *pb.PlexCollection
	for _, pc := range collections {
		if pc.GetRecommended().GetEveryone() && s.libraryTitle(pc.GetLibrary()) == library &&
			(declared == nil || pc.GetId() < declared.GetId()) {
			declared = pc
		}
	}
	title := declared.GetTitle()
	if head, _, ok := strings.Cut(title, namePlaceholder); ok {
		if head = hubHead(head); head != "" {
			return head
		}
	} else if t := strings.TrimSpace(title); t != "" {
		return t
	}
	return actions.RecommendedHubTitle + " " + library
}

// hubHead is the part of a declaration's title before its {name}, trimmed,
// without the "for" that leads to the name.
func hubHead(head string) string {
	head = strings.TrimSpace(head)
	if len(head) > 4 && strings.EqualFold(head[len(head)-4:], " for") {
		head = strings.TrimSpace(head[:len(head)-4])
	}
	return head
}

func (s *Server) hubsPage(ctx context.Context) views.HubsPage {
	layouts, err := s.plexHubLayouts(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("list hub layouts", "err", err)
	}
	collections, err := s.plexCollections(ctx)
	if err != nil {
		logging.FromContext(ctx).Error("list collections", "err", err)
	}
	byLibrary := hubLayouts(layouts)
	var p views.HubsPage
	for _, l := range byLibrary {
		p.Libraries = append(p.Libraries, s.hubLibrary(l, "", "", collections))
	}
	// The libraries the Collections page knows, which no layout holds yet,
	// each by its title in Plex now: a collection naming a former title is
	// of the library it became, and never offers a section of its own.
	seen := map[string]bool{}
	for _, pc := range collections {
		lib := s.libraryTitle(pc.GetLibrary())
		if byLibrary[lib] != nil || seen[lib] {
			continue
		}
		seen[lib] = true
		p.Libraries = append(p.Libraries, s.hubLibrary(nil, actions.PlexHubLayoutName(lib), lib, nil))
	}
	slices.SortFunc(p.Libraries, func(a, b views.HubLibrary) int {
		if c := strings.Compare(a.Title, b.Title); c != 0 {
			return c
		}
		return strings.Compare(a.Namespace, b.Namespace)
	})
	return p
}

// collectionHubFlags are a collection's three switches on the Collections
// page: its entry's in the library's layout when one lists it, else what
// Plex reports for its hub, else its own spec.visibility, which holds
// until a layout lists it.
// The library is the collection's by its title in Plex now, so a
// collection naming a former title writes the layout of the library it
// became.
func (s *Server) collectionHubFlags(pc *pb.PlexCollection, l *pb.PlexHubLayout) views.HubFlags {
	lib := s.libraryTitle(pc.GetLibrary())
	f := views.HubFlags{
		Namespace: s.opts.Namespace, Layout: actions.PlexHubLayoutName(lib),
		Library: lib, Collection: pc.GetId(), Title: collectionTitle(pc),
	}
	if v := pc.GetVisibility(); v != nil {
		f.LibraryRecommended, f.Home, f.FriendsHome = v.GetLibraryRecommended(), v.GetHome(), v.GetFriendsHome()
	}
	if l == nil {
		return f
	}
	f.Layout = l.GetId()
	for _, r := range actions.HubRows(l) {
		if r.Ref.Collection == pc.GetId() {
			f.LibraryRecommended, f.Home, f.FriendsHome = r.LibraryRecommended, r.Home, r.FriendsHome
			break
		}
	}
	return f
}

func (s *Server) handleHubs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.Hubs(s.hubsPage(r.Context())).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render the Hubs page", "err", err)
	}
}

// handleHubSection answers one library's section, which asks for itself
// while it waits on cluster-plex.
func (s *Server) handleHubSection(w http.ResponseWriter, r *http.Request) {
	l, ok := s.getPlexHubLayout(w, r)
	if !ok {
		return
	}
	collections, _ := s.plexCollections(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := views.HubLibrarySection(s.hubLibrary(l, "", "", collections)).Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a hub library", "err", err)
	}
}

// parseHubEdit reads a hub edit's form: op (ensure, flag, move, add,
// remove), hub (an actions.HubRef key; add takes collection, a
// PlexCollection's name, instead), flag and on for a flag, to for a move.
func parseHubEdit(v url.Values) (actions.HubEdit, error) {
	e := actions.HubEdit{Op: actions.HubOp(v.Get("op")), Flag: v.Get("flag")}
	switch e.Op {
	case actions.HubEnsure:
		return e, nil
	case actions.HubAdd:
		if v.Get("hub") == "" {
			if v.Get("collection") == "" {
				return e, fmt.Errorf("%w: choose a collection to add", actions.ErrInvalid)
			}
			// The picker's choice is a PlexCollection's name, or the
			// recommended hub's key, which no name is.
			if ref, err := actions.ParseHubRef(v.Get("collection")); err == nil && ref.Recommended {
				e.Ref = ref
				return e, nil
			}
			e.Ref = actions.HubRef{Collection: v.Get("collection")}
			return e, nil
		}
	case actions.HubSetFlag:
		on, err := strconv.ParseBool(v.Get("on"))
		if err != nil {
			return e, fmt.Errorf("%w: on %q", actions.ErrInvalid, v.Get("on"))
		}
		e.On = on
	case actions.HubMove:
		to, err := strconv.Atoi(v.Get("to"))
		if err != nil {
			return e, fmt.Errorf("%w: position %q", actions.ErrInvalid, v.Get("to"))
		}
		e.To = to
	case actions.HubRemove:
	default:
		return e, fmt.Errorf("%w: hub edit %q", actions.ErrInvalid, v.Get("op"))
	}
	ref, err := actions.ParseHubRef(v.Get("hub"))
	if err != nil {
		return e, err
	}
	e.Ref = ref
	return e, nil
}

func hubEditDone(e actions.HubEdit) string {
	switch e.Op {
	case actions.HubEnsure:
		return "Hubs managed"
	case actions.HubMove:
		return "Hub moved"
	case actions.HubAdd:
		if e.Ref.Recommended {
			return "Recommended hub listed"
		}
		return "Collection added as a hub"
	case actions.HubRemove:
		return "Hub no longer listed"
	}
	return "Hub updated"
}

// handleHubEdit writes one hub edit. An htmx control is answered into
// #action-status with the toast and, out of band, what it changed, drawn
// from the layout as written: the library's rows, or for the Collections
// page (view=collection) the collection's switches. A form is redirected
// to its return.
func (s *Server) handleHubEdit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := r.PathValue("name")
	e, err := parseHubEdit(r.PostForm)
	var l *pb.PlexHubLayout
	if err == nil {
		l, err = s.opts.Actions.EditPlexHubLayout(r.Context(), name, r.PostForm.Get("library"), e)
		if errors.Is(err, actions.ErrConflict) {
			err = errors.New("the layout was made or edited meanwhile: try again")
		}
	}
	done := hubEditDone(e)
	if err != nil || !cardAction(r) {
		s.finishActionWith(w, r, err, done)
		return
	}
	collections, _ := s.plexCollections(r.Context())
	lib := s.hubLibrary(l, "", "", collections)
	// A switch in a hub's sheet is answered with the sheet's switches too.
	var sheet *views.HubRow
	if r.PostForm.Get("sheet") == "1" {
		sheet = hubRowByKey(lib, e.Ref.Key())
	}
	view := views.HubEditAnswer(done, lib, sheet)
	if r.PostForm.Get("view") == "collection" && e.Ref.Collection != "" {
		pc := &pb.PlexCollection{Id: e.Ref.Collection, Library: l.GetLibrary()}
		view = views.CollectionFlagsAnswer(done, s.collectionHubFlags(pc, l))
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := view.Render(r.Context(), w); err != nil {
		logging.FromContext(r.Context()).Error("render a hub edit's answer", "err", err)
	}
}

// hubRowByKey is the library's row for the hub key, nil without one.
func hubRowByKey(l views.HubLibrary, key string) *views.HubRow {
	for i := range l.Rows {
		if l.Rows[i].Key == key {
			return &l.Rows[i]
		}
	}
	return nil
}

// handleHubSheet answers a hub's sheet (2026-11-28, the Liquid Glass
// redesign): where it shows, which a phone's row opens. A navigation to it
// goes to the Hubs page, which opens it from the hash.
func (s *Server) handleHubSheet(w http.ResponseWriter, r *http.Request) {
	if !isHTMX(r) {
		redirectToModal(w, r, "/library/hubs")
		return
	}
	l, ok := s.getPlexHubLayout(w, r)
	if !ok {
		return
	}
	collections, _ := s.plexCollections(r.Context())
	lib := s.hubLibrary(l, "", "", collections)
	row := hubRowByKey(lib, r.URL.Query().Get("hub"))
	if row == nil {
		notFound(w, r)
		return
	}
	s.renderModal(w, r, views.HubSheet(lib, *row))
}

// handleHubReset asks for Plex's "Reset Customization" of the library.
func (s *Server) handleHubReset(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	err := s.opts.Actions.ResetPlexHubLayout(r.Context(), r.PathValue("name"), r.PostForm.Get("library"))
	s.finishActionWith(w, r, err, "Reset requested")
}

// handleHubDelete deletes a layout that changes nothing in Plex (the
// action refuses any other): the Delete button of a section in conflict
// with an older layout of its library, or naming a title Plex does not
// hold. It is redrawn away with the page.
func (s *Server) handleHubDelete(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if r.PathValue("namespace") != s.opts.Namespace {
		notFound(w, r)
		return
	}
	err := s.opts.Actions.DeletePlexHubLayout(r.Context(), r.PathValue("name"))
	// Redrawn: the section has nothing left to poll for, so the page
	// (page-changed) takes it away.
	s.finish(w, r, err, "Layout deleted", true)
}

// libraryTitle is a library's title as Plex has it now: a former title
// (the chart's formerNames, [actions.Actions.LibraryTitle]) is the title
// it became.
func (s *Server) libraryTitle(title string) string {
	now, _ := s.opts.Actions.LibraryTitle(title)
	return now
}
