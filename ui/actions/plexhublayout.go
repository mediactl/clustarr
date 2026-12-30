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

package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/obs/logging"
)

// The Hubs page's writes
// (docs/superpowers/specs/2026-11-16-plex-hub-layouts-design.md): a
// PlexHubLayout's spec.hubs and its reset annotation, never its status,
// which cluster-plex alone writes. Every edit is worked out here, from the
// layout read through the apiserver at the write: [HubRows] is the order
// the page shows, [EditHubs] the spec.hubs an edit leaves.

// MaxLayoutHubs is the CRD's cap on spec.hubs.
const MaxLayoutHubs = 100

// PlexHubLayoutName is the resource name of a library's layout, from the
// library's title as [PlexCollectionName] names a collection: "tv-shows"
// for "TV Shows", hubs-<hash> for a title with no Latin letter or digit.
func PlexHubLayoutName(library string) string {
	return titleName(library, "hubs-")
}

// WithFormerLibraries has the actions know the Plex libraries' former
// titles, each to the title it became ("Clustarr Movies" to "Movies"): the
// chart's cluster-plex.plex.libraries[].formerNames, which cluster-plex
// reads too, so a resource still naming an old title finds the library.
// Titles are matched without case, as cluster-plex matches them. It returns
// a, or a new Actions when a is nil.
func (a *Actions) WithFormerLibraries(former map[string]string) *Actions {
	if a == nil {
		a = &Actions{}
	}
	a.formerLibraries = make(map[string]string, len(former))
	for old, now := range former {
		a.formerLibraries[strings.ToLower(strings.TrimSpace(old))] = strings.TrimSpace(now)
	}
	return a
}

// LibraryTitle is the library's title as Plex has it now: the title a
// former one became, with former true, else title itself.
func (a *Actions) LibraryTitle(title string) (current string, former bool) {
	if a != nil {
		if now, ok := a.formerLibraries[strings.ToLower(strings.TrimSpace(title))]; ok && now != "" {
			return now, true
		}
	}
	return title, false
}

// notFormerLibrary refuses a library's former title for a layout's write:
// cluster-plex finds the library by it, so a layout under it is a second
// layout of a library one already lays out (2026-12-03: one made by a
// switch on 2026-11-17, when Plex briefly held a library under its old
// title, outlived it as a section the page could not remove).
func (a *Actions) notFormerLibrary(library string) error {
	if now, former := a.LibraryTitle(library); former {
		return fmt.Errorf("%w: %q is the former title of the Plex library %q; lay out the hubs of %q", ErrInvalid, library, now, now)
	}
	return nil
}

// The Ready reasons cluster-plex gives a layout that changes nothing in
// Plex (cluster-plex pkg/plex/collections): another, older layout lays out
// the same library, or Plex has no library, or more than one, by its title.
// Every other reason is an entry an edit can mend.
const (
	HubLayoutConflict        = "Conflict"
	HubLayoutLibraryNotFound = "LibraryNotFound"
)

// LayoutInert is the Ready condition's reason when l changes nothing in
// Plex -- [HubLayoutConflict] or [HubLayoutLibraryNotFound] -- and so may
// be deleted from the Hubs page; "" for a layout that does or may.
func LayoutInert(l *pb.PlexHubLayout) string {
	for _, c := range l.GetState().GetConditions() {
		if c.GetType() != "Ready" || c.GetStatus() == pb.ConditionStatus_CONDITION_STATUS_TRUE {
			continue
		}
		if r := c.GetReason(); r == HubLayoutConflict || r == HubLayoutLibraryNotFound {
			return r
		}
	}
	return ""
}

// HubRef names one hub of a layout, as a spec entry does: exactly one of
// its fields is set.
type HubRef struct {
	Identifier, Collection, CollectionTitle string
	// Recommended is the library's one hub of recommended collections
	// (the entry's recommended): every collection of the recommender's,
	// laid out as one.
	Recommended bool
}

// recommendedKey is [HubRef.Key] of the recommended hub.
const recommendedKey = "group:recommended"

// Key is the ref as one string a form posts: "id:<identifier>",
// "col:<PlexCollection name>", "title:<collection title>" or
// "group:recommended".
func (r HubRef) Key() string {
	switch {
	case r.Identifier != "":
		return "id:" + r.Identifier
	case r.Collection != "":
		return "col:" + r.Collection
	case r.CollectionTitle != "":
		return "title:" + r.CollectionTitle
	case r.Recommended:
		return recommendedKey
	}
	return ""
}

// ParseHubRef reads a [HubRef.Key].
func ParseHubRef(key string) (HubRef, error) {
	if key == recommendedKey {
		return HubRef{Recommended: true}, nil
	}
	kind, value, ok := strings.Cut(key, ":")
	if ok && value != "" {
		switch kind {
		case "id":
			return HubRef{Identifier: value}, nil
		case "col":
			return HubRef{Collection: value}, nil
		case "title":
			return HubRef{CollectionTitle: value}, nil
		}
	}
	return HubRef{}, fmt.Errorf("%w: hub %q", ErrInvalid, key)
}

// HubRefOf is the ref of a spec entry.
func HubRefOf(e *pb.PlexHubEntry) HubRef {
	return HubRef{
		Identifier: e.GetIdentifier(), Collection: e.GetCollection(), CollectionTitle: e.GetCollectionTitle(),
		Recommended: e.GetRecommended(),
	}
}

// statusRef is the ref a hub Plex reports is listed under: a built-in hub
// by its identifier, a collection's by the PlexCollection that holds it,
// else by its title.
func statusRef(h *pb.PlexHubState) HubRef {
	switch {
	case h.GetKind() == pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION && h.GetCollection() != "":
		return HubRef{Collection: h.GetCollection()}
	case h.GetKind() == pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION && h.GetTitle() != "":
		return HubRef{CollectionTitle: h.GetTitle()}
	}
	return HubRef{Identifier: h.GetIdentifier()}
}

// entryNames says whether the spec entry e names the hub h Plex reports.
func entryNames(e *pb.PlexHubEntry, h *pb.PlexHubState) bool {
	switch {
	case e.GetIdentifier() != "":
		return e.GetIdentifier() == h.GetIdentifier()
	case e.GetCollection() != "":
		return e.GetCollection() == h.GetCollection()
	case e.GetCollectionTitle() != "":
		return h.GetKind() == pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION && e.GetCollectionTitle() == h.GetTitle()
	}
	return false
}

// HubRow is one hub of a library in the order a layout gives it.
type HubRow struct {
	Ref HubRef
	// Title is Plex's title of the hub, else what the entry names it by.
	Title string
	Kind  pb.PlexHubKind
	// Listed is true for a hub spec.hubs lists; such a row shows the
	// spec's flags, any other Plex's.
	Listed bool
	// InPlex is true for a hub status.hubs reports.
	InPlex bool

	LibraryRecommended, Home, FriendsHome bool

	// Members are, on the recommended hub (Ref.Recommended), the hubs it
	// stands for as Plex reports them, in Plex's order. Its own three
	// flags are false: each member is shown where its collection says.
	Members []HubMember
}

// HubMember is one of the hubs the recommended hub stands for: its
// PlexCollection, its title and where Plex shows it.
type HubMember struct {
	Collection, Title                     string
	LibraryRecommended, Home, FriendsHome bool
}

// RecommendedHubTitle is the recommended hub's title where nothing names
// it better; a page that knows the library gives it the library's.
const RecommendedHubTitle = "Recommended"

func (r HubRow) entry() *pb.PlexHubEntry {
	return &pb.PlexHubEntry{
		Identifier: r.Ref.Identifier, Collection: r.Ref.Collection, CollectionTitle: r.Ref.CollectionTitle,
		Recommended:        r.Ref.Recommended,
		LibraryRecommended: r.LibraryRecommended, Home: r.Home, FriendsHome: r.FriendsHome,
	}
}

// HubRows is a library's hubs in the order the layout l gives them: the
// hubs spec.hubs lists, in its order, then the hubs Plex reports
// (status.hubs) that it does not list, in Plex's order. The first
// len(spec.hubs) rows are the spec's entries, index for index. A nil
// layout has none.
//
// The recommender's hubs (a status hub's recommended) are one row, the
// recommended hub, whatever their number: where the layout's recommended
// entry is, or, unlisted, where Plex has the first of them. One that an
// entry of its own names is that entry's row and not among them.
func HubRows(l *pb.PlexHubLayout) []HubRow {
	if l == nil {
		return nil
	}
	status := l.GetState().GetHubs()
	rows := make([]HubRow, 0, len(l.GetHubs())+len(status))
	taken := make([]bool, len(status))
	group := -1
	for _, e := range l.GetHubs() {
		row := HubRow{
			Ref: HubRefOf(e), Listed: true, Kind: pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION,
			LibraryRecommended: e.GetLibraryRecommended(), Home: e.GetHome(), FriendsHome: e.GetFriendsHome(),
		}
		if row.Ref.Recommended && row.Ref.Key() == recommendedKey {
			// Its members are what no other entry takes: found once every
			// entry has taken its own.
			row.Title, row.LibraryRecommended, row.Home, row.FriendsHome = RecommendedHubTitle, false, false, false
			if group < 0 {
				group = len(rows)
			}
			rows = append(rows, row)
			continue
		}
		row.Title = cmpOr(e.GetIdentifier(), e.GetCollection(), e.GetCollectionTitle())
		if e.GetIdentifier() != "" {
			row.Kind = pb.PlexHubKind_PLEX_HUB_KIND_BUILTIN
		}
		for i, h := range status {
			if taken[i] || !entryNames(e, h) {
				continue
			}
			taken[i], row.InPlex, row.Kind = true, true, h.GetKind()
			if h.GetTitle() != "" {
				row.Title = h.GetTitle()
			}
			break
		}
		rows = append(rows, row)
	}
	// members takes every recommender's hub no row has taken yet.
	members := func() []HubMember {
		var out []HubMember
		for i, h := range status {
			if taken[i] || !h.GetRecommended() {
				continue
			}
			taken[i] = true
			out = append(out, HubMember{
				Collection: h.GetCollection(), Title: cmpOr(h.GetTitle(), h.GetCollection(), h.GetIdentifier()),
				LibraryRecommended: h.GetLibraryRecommended(), Home: h.GetHome(), FriendsHome: h.GetFriendsHome(),
			})
		}
		return out
	}
	if group >= 0 {
		rows[group].Members = members()
		rows[group].InPlex = len(rows[group].Members) > 0
	}
	for i, h := range status {
		if taken[i] {
			continue
		}
		if h.GetRecommended() {
			rows = append(rows, HubRow{
				Ref: HubRef{Recommended: true}, Title: RecommendedHubTitle, Kind: pb.PlexHubKind_PLEX_HUB_KIND_COLLECTION,
				InPlex: true, Members: members(),
			})
			continue
		}
		rows = append(rows, HubRow{
			Ref: statusRef(h), Title: cmpOr(h.GetTitle(), h.GetIdentifier()), Kind: h.GetKind(), InPlex: true,
			LibraryRecommended: h.GetLibraryRecommended(), Home: h.GetHome(), FriendsHome: h.GetFriendsHome(),
		})
	}
	return rows
}

func cmpOr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// HubOp is what a [HubEdit] does.
type HubOp string

const (
	// HubEnsure changes nothing: it only has the layout exist, so that
	// cluster-plex reports the library's hubs in its status.
	HubEnsure HubOp = "ensure"
	// HubSetFlag turns one of a hub's three flags on or off. A collection
	// (HubRef.Collection) Plex shows no hub for yet is added last, with
	// that flag alone; one the recommended hub stands for is added last
	// as an entry of its own, carrying where Plex shows it. The
	// recommended hub itself has no flag to set.
	HubSetFlag HubOp = "flag"
	// HubMove moves a hub to the position To of [HubRows].
	HubMove HubOp = "move"
	// HubAdd lists a PlexCollection as a hub: where Plex already shows
	// it, else last, on Library Recommended. It lists the recommended hub
	// too: where its row is, else last.
	HubAdd HubOp = "add"
	// HubRemove drops an entry from spec.hubs; the hub itself stays
	// Plex's, in Plex's order after the listed ones.
	HubRemove HubOp = "remove"
)

// The three flags of a hub, as [HubEdit.Flag] and the forms name them.
const (
	HubFlagLibraryRecommended = "libraryRecommended"
	HubFlagHome               = "home"
	HubFlagFriendsHome        = "friendsHome"
)

// HubEdit is one change to a layout's hubs.
type HubEdit struct {
	Op  HubOp
	Ref HubRef
	// Flag and On are HubSetFlag's.
	Flag string
	On   bool
	// To is HubMove's position among [HubRows], clamped to them.
	To int
}

func setFlag(e *pb.PlexHubEntry, flag string, on bool) error {
	switch flag {
	case HubFlagLibraryRecommended:
		e.LibraryRecommended = on
	case HubFlagHome:
		e.Home = on
	case HubFlagFriendsHome:
		e.FriendsHome = on
	default:
		return fmt.Errorf("%w: hub flag %q", ErrInvalid, flag)
	}
	return nil
}

// EditHubs is the spec.hubs the edit e leaves the layout l with; l is not
// changed. A hub spec.hubs does not list yet is first materialised: every
// row of [HubRows] up to it (and up to the position a move reaches)
// becomes an entry carrying Plex's flags, so the order shown and the other
// hubs' visibility survive the write. The hubs after it stay unlisted,
// which keeps them in Plex's order behind the listed ones.
func EditHubs(l *pb.PlexHubLayout, e HubEdit) ([]*pb.PlexHubEntry, error) {
	rows := HubRows(l)
	var hubs []*pb.PlexHubEntry
	for _, h := range l.GetHubs() {
		hubs = append(hubs, proto.Clone(h).(*pb.PlexHubEntry))
	}
	// through lists every row up to and including index i.
	through := func(i int) {
		for n := len(hubs); n <= i && n < len(rows); n++ {
			hubs = append(hubs, rows[n].entry())
		}
	}
	at := slices.IndexFunc(rows, func(r HubRow) bool { return r.Ref == e.Ref })
	if e.Op != HubEnsure && e.Ref.Key() == "" {
		return nil, fmt.Errorf("%w: no hub named", ErrInvalid)
	}
	// own is an entry of its own for the collection e names, which no row
	// is: one the recommended hub stands for keeps where Plex shows it.
	own := func(fresh *pb.PlexHubEntry) *pb.PlexHubEntry {
		for _, r := range rows {
			for _, m := range r.Members {
				if m.Collection == e.Ref.Collection {
					return &pb.PlexHubEntry{
						Collection:         m.Collection,
						LibraryRecommended: m.LibraryRecommended, Home: m.Home, FriendsHome: m.FriendsHome,
					}
				}
			}
		}
		return fresh
	}

	switch e.Op {
	case HubEnsure:
	case HubSetFlag:
		if e.Ref.Recommended {
			return nil, fmt.Errorf("%w: the recommended hub has a place only: each of its collections is shown where its own visibility says", ErrInvalid)
		}
		if at < 0 {
			if e.Ref.Collection == "" {
				return nil, fmt.Errorf("%w: the library has no hub %q", ErrInvalid, e.Ref.Key())
			}
			through(len(rows) - 1)
			hubs = append(hubs, own(&pb.PlexHubEntry{Collection: e.Ref.Collection}))
			at = len(hubs) - 1
		}
		through(at)
		if err := setFlag(hubs[at], e.Flag, e.On); err != nil {
			return nil, err
		}
	case HubMove:
		if at < 0 {
			return nil, fmt.Errorf("%w: the library has no hub %q", ErrInvalid, e.Ref.Key())
		}
		to := min(max(e.To, 0), len(rows)-1)
		through(max(at, to))
		moved := hubs[at]
		hubs = append(hubs[:at:at], hubs[at+1:]...)
		hubs = slices.Insert(hubs, to, moved)
	case HubAdd:
		if e.Ref.Collection == "" && !e.Ref.Recommended {
			return nil, fmt.Errorf("%w: only a collection or the recommended hub is added as a hub", ErrInvalid)
		}
		if at >= 0 {
			through(at)
			break
		}
		through(len(rows) - 1)
		if e.Ref.Recommended {
			hubs = append(hubs, &pb.PlexHubEntry{Recommended: true})
			break
		}
		hubs = append(hubs, own(&pb.PlexHubEntry{Collection: e.Ref.Collection, LibraryRecommended: true}))
	case HubRemove:
		if at < 0 || at >= len(hubs) {
			return nil, fmt.Errorf("%w: the layout does not list %q", ErrInvalid, e.Ref.Key())
		}
		hubs = append(hubs[:at:at], hubs[at+1:]...)
	default:
		return nil, fmt.Errorf("%w: hub edit %q", ErrInvalid, e.Op)
	}
	if len(hubs) > MaxLayoutHubs {
		return nil, fmt.Errorf("%w: a layout lists at most %d hubs, and this edit needs %d", ErrInvalid, MaxLayoutHubs, len(hubs))
	}
	return hubs, nil
}

func plexHubLayoutService(d Data) pb.PlexHubLayoutServiceClient { return d.PlexHubLayouts }

// EditPlexHubLayout applies the edit e to the layout name, asked of the
// data service: the layout is read, the edit applied to its hubs, and the
// hubs alone written back held to the generation read, so an edit made
// meanwhile is [ErrConflict], never overwritten. A layout that does not
// exist yet is created for library with the edit applied to an empty one;
// library is needed only then. It answers the layout as the write left it.
func (a *Actions) EditPlexHubLayout(ctx context.Context, name, library string, e HubEdit) (*pb.PlexHubLayout, error) {
	if err := validName(name); err != nil {
		return nil, err
	}
	if err := a.notFormerLibrary(library); err != nil {
		return nil, err
	}
	l, err := ask(ctx, a, "EditPlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.PlexHubLayout, error) {
		return s.GetPlexHubLayout(ctx, &pb.GetPlexHubLayoutRequest{Id: name})
	})
	if errors.Is(err, ErrNotFound) {
		hubs, err := EditHubs(nil, e)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(library) == "" {
			return nil, fmt.Errorf("%w: a new hub layout needs its library", ErrInvalid)
		}
		return ask(ctx, a, "EditPlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.PlexHubLayout, error) {
			return s.CreatePlexHubLayout(ctx, &pb.CreatePlexHubLayoutRequest{PlexHubLayout: &pb.PlexHubLayout{Id: name, Library: library, Hubs: hubs}})
		})
	}
	if err != nil || e.Op == HubEnsure {
		return l, err
	}
	hubs, err := EditHubs(l, e)
	if err != nil {
		return nil, err
	}
	got, err := ask(ctx, a, "EditPlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.PlexHubLayout, error) {
		return s.UpdatePlexHubLayout(ctx, &pb.UpdatePlexHubLayoutRequest{
			PlexHubLayout: &pb.PlexHubLayout{Id: name, Hubs: hubs, Generation: l.GetGeneration()}, UpdateMask: only("hubs"),
		})
	})
	if err != nil {
		return nil, err
	}
	logging.FromContext(ctx).Info("ui action: hub layout edited", "name", name, "op", string(e.Op))
	return got, nil
}

// ResetPlexHubLayout asks cluster-plex to reset the library's hub
// customization, which also clears the layout's hubs so it does not put
// back what the reset undoes. A layout that does not exist yet is made for
// library carrying the request.
func (a *Actions) ResetPlexHubLayout(ctx context.Context, name, library string) error {
	if err := validName(name); err != nil {
		return err
	}
	if err := a.notFormerLibrary(library); err != nil {
		return err
	}
	_, err := ask(ctx, a, "ResetPlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.PlexHubLayout, error) {
		return s.ResetPlexHubLayout(ctx, &pb.ResetPlexHubLayoutRequest{Id: name, Library: library})
	})
	if err == nil {
		logging.FromContext(ctx).Info("ui action: hub reset requested", "name", name)
	}
	return err
}

// DeletePlexHubLayout deletes a layout that changes nothing in Plex
// ([LayoutInert]: in conflict with an older layout of its library, or for
// a library Plex does not hold by its title); any other is refused, since
// deleting it would leave its library's hubs unmanaged. It has no
// finalizer: Plex keeps the hubs as they are. The read and the delete are
// two calls (the service's delete takes no precondition): an inert layout
// turns live between them only if the older one is deleted meanwhile.
func (a *Actions) DeletePlexHubLayout(ctx context.Context, name string) error {
	if err := validName(name); err != nil {
		return err
	}
	l, err := ask(ctx, a, "DeletePlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.PlexHubLayout, error) {
		return s.GetPlexHubLayout(ctx, &pb.GetPlexHubLayoutRequest{Id: name})
	})
	if err != nil {
		return err
	}
	reason := LayoutInert(l)
	if reason == "" {
		return fmt.Errorf("%w: the hub layout %q lays out %q in Plex; only a layout that changes nothing there is deleted", ErrInvalid, name, l.GetLibrary())
	}
	if _, err = ask(ctx, a, "DeletePlexHubLayout", plexHubLayoutService, func(ctx context.Context, s pb.PlexHubLayoutServiceClient) (*pb.DeletePlexHubLayoutResponse, error) {
		return s.DeletePlexHubLayout(ctx, &pb.DeletePlexHubLayoutRequest{Id: name})
	}); err != nil {
		return err
	}
	logging.FromContext(ctx).InfoContext(ctx, "ui action: hub layout deleted", "name", name, "library", l.GetLibrary(), "reason", reason)
	return nil
}
