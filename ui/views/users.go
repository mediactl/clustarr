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

package views

import (
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/a-h/templ"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/ui/components/badge"
)

// The Users page's models (docs/superpowers/specs/2026-12-02-plex-users-design.md).

// UsersPath is the Users page.
const UsersPath = "/plex/users"

// UsersPage is the Users page: the server's sharing state, its users,
// invites and the Plex users no PlexUser declares.
type UsersPage struct {
	// SharingMissing: no PlexSharing exists yet; the page offers Set up.
	SharingMissing bool
	Server         string
	Synced         bool
	SyncReason     string
	SyncMessage    string
	LastSynced     string
	// Owner is the server's owner once the manager has read who that is,
	// with the managed members of the owner's Plex Home under it; Users
	// and Unmanaged are then everyone else. nil before, and the members
	// are among Users and Unmanaged.
	Owner     *OwnerRow
	Users     []UserRow
	Invites   []InviteRow
	Unmanaged []UnmanagedRow
}

// OwnerRow is the Plex server's owner: the account whose token the manager
// holds, and the one the managed members of its Plex Home belong to (owner,
// 2026-12-30: "Managed users should be listed under the owner account").
type OwnerRow struct {
	// Display is the name the account shows, Account its username.
	Display, Account string
	// Thumb is the profile image, through /art/search; empty for none.
	Thumb string
	// Members are the managed members a PlexUser declares, Undeclared
	// those none does.
	Members    []UserRow
	Undeclared []UnmanagedRow
}

// UserRow is one PlexUser.
type UserRow struct {
	Namespace, Name string
	Display         string
	Account         string
	Email           string
	State           string
	Reason          string
	Message         string
	// Libraries are the share's: status's once the manager reported it,
	// each with the ratings the user sees; else the spec's titles.
	Libraries    []UserLibrary
	AllLibraries bool
	Features     []string
	Restrictions []string
	Expires      string
	LastSeen     string
	Invite       string
	// Thumb is the profile image, through /art/search; empty for none.
	Thumb string
	// Managed is a managed member of the owner's Plex Home, an account
	// with no sign-in of its own: its image is the owner's to change.
	// Nested is one drawn under the owner's row.
	Managed, Nested bool
}

// UserLibrary is a library a user is shared, with the ratings the user can
// see in it. RatingsKnown is false before the manager reported them.
type UserLibrary struct {
	Title        string
	Type         string
	Ratings      []string
	RatingsKnown bool
}

// InviteRow is one PlexInvite.
type InviteRow struct {
	Namespace, Name string
	Code            string
	Link            string
	Libraries       []string
	Features        []string
	Restrictions    []string
	Uses            int
	MaxUses         int32
	Expires         string
	AccessFor       string
	State           string
}

// UnmanagedRow is a Plex user or pending invite no PlexUser declares, or a
// member of the owner's Plex Home that holds no share of the server (State
// Unshared): the Plex apps show such a member no library.
type UnmanagedRow struct {
	Display string
	Account string
	Email   string
	State   string
	// Home is a member of the owner's Plex Home: Account is its title.
	Home      bool
	Libraries []string
	Features  []string
	// Thumb is the profile image, through /art/search; empty for none.
	Thumb string
	// Managed is a managed member of the owner's Plex Home; Nested one
	// drawn under the owner's row.
	Managed, Nested bool
}

// CatalogLibrary is one of the server's libraries as PlexSharing reports
// it.
type CatalogLibrary struct {
	Title   string
	Type    string
	Ratings []string
	Labels  []string
}

// ShareEditor is the share section of the user, invite and defaults
// editors: the catalog to choose from and the share chosen.
type ShareEditor struct {
	Catalog []CatalogLibrary
	Share   *pb.PlexShare
	// All shares every library; Share.Libraries is then empty.
	All bool
	// Modes are the rating rules as posted, by form prefix (movies,
	// television): "none", "allow" or "exclude". A rule chosen before
	// its ratings stays chosen; absent, the filter decides.
	Modes map[string]string
}

// UserEditor is the editor of a new or existing PlexUser.
type UserEditor struct {
	Namespace, Name string
	Generation      int64
	Account         string
	// Display is the name the list shows for an existing user; the page is
	// titled with it, the account when there is none.
	Display string
	Invite  string
	// Expires is the end date, yyyy-mm-dd; "" is none.
	Expires string
	// Admin lets the user sign in with the owner's rights (2026-12-15 Plex
	// sign-in design §2.2).
	Admin bool
	// Home is a member of the owner's Plex Home, named by the name the Home
	// gives it; it is carried, never edited.
	Home bool
	// Managed is Add Managed User: the member does not exist yet, and
	// saving makes it in the owner's Plex Home before it is declared.
	// Restriction is the restriction profile chosen for it, a key of
	// RestrictionProfileChoices.
	Managed     bool
	Restriction string
	Share       ShareEditor
	// Profile is what they declare about themselves for the recommender.
	Profile ProfileForm
	Error   string
}

// ManagedUserNewPath is Add Managed User's page, ManagedUserPath where it
// posts.
const (
	ManagedUserPath    = UsersPath + "/managed"
	ManagedUserNewPath = ManagedUserPath + "/new"
)

// RestrictionNone is the choice of no restriction profile: plex.tv is sent
// none for it, as Plex Web sends none for "unrestricted".
const RestrictionNone = "none"

// RestrictionProfileChoices are the restriction profiles a managed member
// of a Plex Home is made under, by plex.tv's own identifiers and Plex
// Web's own names (its 4.163.0 bundle, 2026-12-30), after none.
var RestrictionProfileChoices = []Choice{
	{Key: RestrictionNone, Label: "None"},
	{Key: "little_kid", Label: "Younger Kid"},
	{Key: "older_kid", Label: "Older Kid"},
	{Key: "teen", Label: "Teen"},
}

// addsManaged is the editor of a managed member that does not exist yet.
func (e UserEditor) addsManaged() bool { return e.Managed && e.Name == "" }

// managedRestriction is the restriction profile the select shows: the one
// chosen, None before any is.
func managedRestriction(e UserEditor) string {
	for _, c := range RestrictionProfileChoices {
		if c.Key == e.Restriction {
			return c.Key
		}
	}
	return RestrictionNone
}

// ProfileForm is the profile section's fields as the form holds them: text,
// so a value that is refused is drawn again as it was typed. Likes and
// Avoids hold one topic a line. It is a person's own: nothing that holds
// one is logged, or put in a URL.
type ProfileForm struct {
	BirthYear, Sex, Region, Politics, Likes, Avoids, Notes string
}

// OwnerProfileEditor is the editor of the server owner's profile
// (PlexSharing spec.ownerProfile): the profile section alone.
type OwnerProfileEditor struct {
	Namespace, Name string
	Generation      int64
	// Display is the owner's name as the Users list shows it.
	Display string
	Profile ProfileForm
	Error   string
}

// OwnerProfilePath is the owner's profile editor, and where it saves.
const OwnerProfilePath = UsersPath + "/owner/profile"

// InviteEditor is the editor of a new or existing PlexInvite.
type InviteEditor struct {
	Namespace, Name string
	Generation      int64
	Code            string
	Expires         string
	MaxUses         int32
	// AccessDays is the joined users' access in days; 0 is no end.
	AccessDays int
	Share      ShareEditor
	Error      string
}

// DefaultsEditor is the editor of PlexSharing's defaults.
type DefaultsEditor struct {
	Namespace, Name string
	Generation      int64
	Share           ShareEditor
	Error           string
}

// JoinPage is the public page an invite link opens.
type JoinPage struct {
	Code string
	// Found is false for a code no invite has.
	Found     bool
	State     string
	Server    string
	Libraries []string
	Features  []string
	Expires   string
	Account   string
	Joined    bool
	Error     string
}

// ShareFeatures are the share's enabled features, in words.
func ShareFeatures(s *pb.PlexShare) []string {
	var out []string
	if s.GetAllowDownloads() {
		out = append(out, "Downloads")
	}
	if s.GetAllowLiveTv() {
		out = append(out, "Live TV")
	}
	if s.GetAllowCameraUpload() {
		out = append(out, "Camera upload")
	}
	return out
}

// ShareRestrictions are the share's filters, one line per library type:
// "Movies: only G, PG", "TV: hides TV-MA; hides label private".
func ShareRestrictions(s *pb.PlexShare) []string {
	r := s.GetRestrictions()
	if r == nil {
		return nil
	}
	var out []string
	for _, t := range []struct {
		label string
		f     *pb.PlexContentFilter
	}{{"Movies", r.GetMovies()}, {"TV", r.GetTelevision()}, {"Music", r.GetMusic()}} {
		if t.f == nil {
			continue
		}
		var parts []string
		if len(t.f.GetAllowRatings()) > 0 {
			parts = append(parts, "only "+strings.Join(t.f.GetAllowRatings(), ", "))
		}
		if len(t.f.GetExcludeRatings()) > 0 {
			parts = append(parts, "hides "+strings.Join(t.f.GetExcludeRatings(), ", "))
		}
		if len(t.f.GetAllowLabels()) > 0 {
			parts = append(parts, "only labelled "+strings.Join(t.f.GetAllowLabels(), ", "))
		}
		if len(t.f.GetExcludeLabels()) > 0 {
			parts = append(parts, "hides labelled "+strings.Join(t.f.GetExcludeLabels(), ", "))
		}
		if len(parts) > 0 {
			out = append(out, t.label+": "+strings.Join(parts, "; "))
		}
	}
	return out
}

// FilterFor is the share's filter of a Plex library type: movie, show or
// artist; nil when it has none.
func FilterFor(s *pb.PlexShare, libraryType string) *pb.PlexContentFilter {
	if s.GetRestrictions() == nil {
		return nil
	}
	switch libraryType {
	case "movie":
		return s.GetRestrictions().GetMovies()
	case "show":
		return s.GetRestrictions().GetTelevision()
	case "artist":
		return s.GetRestrictions().GetMusic()
	}
	return nil
}

// VisibleRatings are the ratings of a library the filter lets through:
// only the allowed ones when it allows any, less the excluded ones.
func VisibleRatings(ratings []string, f *pb.PlexContentFilter) []string {
	if f == nil {
		return ratings
	}
	out := make([]string, 0, len(ratings))
	for _, r := range ratings {
		if len(f.GetAllowRatings()) > 0 && !slices.Contains(f.GetAllowRatings(), r) {
			continue
		}
		if slices.Contains(f.GetExcludeRatings(), r) {
			continue
		}
		out = append(out, r)
	}
	return out
}

// shareTypes are the library types a share filters, in the editor's
// order: the form prefix, its heading, Plex's library type, and whether
// it takes ratings (music takes labels only).
var shareTypes = []struct {
	Prefix, Label, Type string
	Ratings             bool
}{
	{"movies", "Movies", "movie", true},
	{"television", "TV shows", "show", true},
	{"music", "Music", "artist", false},
}

// ratingMode is a type's rating rule: none, allow (only these) or exclude
// (hide these).
func ratingMode(e ShareEditor, prefix string, f *pb.PlexContentFilter) string {
	if m := e.Modes[prefix]; m != "" {
		return m
	}
	switch {
	case f == nil:
		return "none"
	case len(f.GetAllowRatings()) > 0:
		return "allow"
	case len(f.GetExcludeRatings()) > 0:
		return "exclude"
	}
	return "none"
}

// ratingChosen reports whether r is one of the filter's ratings, allowed
// or excluded.
func ratingChosen(f *pb.PlexContentFilter, r string) bool {
	return f != nil && (slices.Contains(f.GetAllowRatings(), r) || slices.Contains(f.GetExcludeRatings(), r))
}

// typeRatings are the ratings the catalog's libraries of type carry, in
// the order the libraries list them, then any the filter names that none
// does.
func typeRatings(e ShareEditor, libraryType string) []string {
	var out []string
	add := func(r string) {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	for _, l := range e.Catalog {
		if l.Type == libraryType {
			for _, r := range l.Ratings {
				add(r)
			}
		}
	}
	if f := FilterFor(e.Share, libraryType); f != nil {
		for _, r := range append(slices.Clone(f.GetAllowRatings()), f.GetExcludeRatings()...) {
			add(r)
		}
	}
	return out
}

// usersCrumbs is a Users page's trail: the list alone, an editor under it
// (whose back button returns to the list).
func usersCrumbs(title string) []Crumb {
	if title == "Users" {
		return []Crumb{{Label: "Library", Href: "/library"}, {Label: title}}
	}
	return []Crumb{{Label: "Library", Href: "/library"}, {Label: "Users", Href: UsersPath}, {Label: title}}
}

// tabSection is the phone tab bar's lit item. A Library child (Collections,
// Hubs, Import Lists, Unmatched, Users: views.libraryChildren) sits under
// Library, so its tab is Library, while the sidebar still lights its own
// row (R5-collections-users-2). It is litSection, which the tablet's
// capsule reads too (R6-collections-users-2).
func (c Chrome) tabSection() string {
	return c.litSection()
}

// typeLibraries are the catalog's libraries of type.
func typeLibraries(e ShareEditor, libraryType string) []CatalogLibrary {
	var out []CatalogLibrary
	for _, l := range e.Catalog {
		if l.Type == libraryType {
			out = append(out, l)
		}
	}
	return out
}

// shareLibraryChosen reports whether the share holds the library: every
// library when it names none.
func shareLibraryChosen(e ShareEditor, title string) bool {
	if e.All {
		return true
	}
	return slices.ContainsFunc(e.Share.GetLibraries(), func(l string) bool { return strings.EqualFold(l, title) })
}

// unknownLibraries are the share's titles no catalog library has.
func unknownLibraries(e ShareEditor) []string {
	var out []string
	for _, t := range e.Share.GetLibraries() {
		if !slices.ContainsFunc(e.Catalog, func(l CatalogLibrary) bool { return strings.EqualFold(l.Title, t) }) {
			out = append(out, t)
		}
	}
	return out
}

func labelsValue(v []string) string { return strings.Join(v, ", ") }

func filterLabels(f *pb.PlexContentFilter, allow bool) string {
	if f == nil {
		return ""
	}
	if allow {
		return labelsValue(f.GetAllowLabels())
	}
	return labelsValue(f.GetExcludeLabels())
}

// subPart is one part of a row's secondary line and the attributes of the
// span that holds it.
type subPart struct {
	Text  string
	Attrs templ.Attributes
}

// userSub is a user's secondary line: the account, the email when it is
// another, until when, and when last seen, those that exist.
func userSub(u UserRow) []subPart {
	var out []subPart
	add := func(text string, attrs templ.Attributes) {
		if text != "" {
			out = append(out, subPart{Text: text, Attrs: attrs})
		}
	}
	// A managed member's account is the name the row already shows: the
	// line says what it is instead (the designer, 2026-12-30, "Fred ·
	// Fred"), which is also what tells it from an account of its own once
	// a phone's rows are not indented.
	if u.Managed {
		add("Managed", templ.Attributes{"data-user-managed": true})
	} else {
		add(u.Account, nil)
		if u.Email != u.Account {
			add(u.Email, nil)
		}
	}
	if u.Expires != "" {
		add("until "+u.Expires, templ.Attributes{"data-user-expires": true})
	}
	if u.LastSeen != "" {
		add("seen "+u.LastSeen, nil)
	}
	return out
}

// Unshared reports a member of the owner's Plex Home with no share of the
// server.
func (u UnmanagedRow) Unshared() bool { return u.State == stateUnshared }

// unmanagedStateLabel is an unmanaged row's badge: the state, and for a
// Home member with no share what that means to the person.
func unmanagedStateLabel(u UnmanagedRow) string {
	if u.Unshared() {
		return "No libraries"
	}
	return u.State
}

// adoptLabel is what an unmanaged row's button does: Manage declares the
// share Plex holds, and a Home member with none is given one.
func adoptLabel(u UnmanagedRow) string {
	if u.Unshared() {
		return "Give Access"
	}
	return "Manage"
}

// anyUnshared reports a Home member with no share among the rows.
func anyUnshared(rows []UnmanagedRow) bool {
	return slices.ContainsFunc(rows, UnmanagedRow.Unshared)
}

// unmanagedSub is a Plex user's secondary line: the account, the libraries
// shared, the features, those that exist. A Home member with no share has
// none of them: the line says where the member is and what it sees.
func unmanagedSub(u UnmanagedRow) []subPart {
	if u.Unshared() {
		return []subPart{{Text: "In your Plex Home"}, {Text: "sees no library in Plex"}}
	}
	var out []subPart
	if u.Account != "" {
		out = append(out, subPart{Text: u.Account})
	}
	if len(u.Libraries) > 0 {
		out = append(out, subPart{Text: strings.Join(u.Libraries, ", ")})
	}
	for _, f := range u.Features {
		if f != "" {
			out = append(out, subPart{Text: f})
		}
	}
	return out
}

// typeWords are the words a library's type goes by: its label's and its
// own name, in the singular.
var typeWords = map[string][]string{
	"movie":  {"movie", "film"},
	"show":   {"tv", "show", "series"},
	"artist": {"music", "artist"},
	"photo":  {"photo"},
}

// titleSaysType reports whether a library's title already contains a word
// of its type: "TV Shows" of type show, "Movies" of type movie, "Anime TV"
// of type show. A word, whole, in either case, in the singular or the
// plural; "Movies" of type show says nothing of it.
func titleSaysType(title, libType string) bool {
	words := typeWords[libType]
	for _, tok := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		tok = strings.TrimSuffix(tok, "s")
		for _, w := range words {
			if tok == w {
				return true
			}
		}
	}
	return false
}

func libraryTypeLabel(t string) string {
	switch t {
	case "movie":
		return "Movies"
	case "show":
		return "TV"
	case "artist":
		return "Music"
	case "photo":
		return "Photos"
	}
	return t
}

// The states a user's share or an invite is in, as the service says them.
const (
	stateActive  = "Active"
	stateInvited = "Invited"
	stateFailed  = "Failed"
	// stateUnshared is PlexSharing's word for a member of the owner's Plex
	// Home with no share of the server.
	stateUnshared = "Unshared"
	// InviteActive, InviteExpired and InviteUsedUp are an invite's states:
	// computed from its settings and how many joined by it.
	InviteActive  = "Active"
	InviteExpired = "Expired"
	InviteUsedUp  = "UsedUp"
)

// stateVariant is a user or invite state's badge.
func stateVariant(state string) badge.Variant {
	switch state {
	case stateActive: // an invite's Active too
		return badge.VariantDefault
	case stateInvited, "Pending":
		return badge.VariantSecondary
	case stateFailed:
		return badge.VariantDestructive
	}
	return badge.VariantOutline
}

func inviteStateLabel(s string) string {
	if s == InviteUsedUp {
		return "Used up"
	}
	return string(s)
}

func usesLabel(r InviteRow) string {
	if r.MaxUses > 0 {
		return strconv.Itoa(r.Uses) + " of " + strconv.Itoa(int(r.MaxUses)) + " used"
	}
	return strconv.Itoa(r.Uses) + " used"
}

func userEditAction(e UserEditor) string {
	if e.addsManaged() {
		return ManagedUserPath
	}
	if e.Name == "" {
		return UsersPath
	}
	return UsersPath + "/" + e.Namespace + "/" + e.Name
}

func inviteEditAction(e InviteEditor) string {
	if e.Name == "" {
		return "/plex/invites"
	}
	return "/plex/invites/" + e.Namespace + "/" + e.Name
}

func maxUsesValue(n int32) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(int(n))
}

func accessDaysValue(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// ratingModeChoices are a type's rating rules.
var ratingModeChoices = []Choice{
	{Key: "none", Label: "Every rating"},
	{Key: "allow", Label: "Only these ratings"},
	{Key: "exclude", Label: "Hide these ratings"},
}

// typeLabels are the labels the catalog's libraries of type carry, sorted.
func typeLabels(e ShareEditor, libraryType string) []string {
	seen := map[string]bool{}
	for _, l := range e.Catalog {
		if l.Type == libraryType {
			for _, v := range l.Labels {
				seen[v] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

func labelSuggestions(e ShareEditor, libraryType, prefix string) templ.Attributes {
	if len(typeLabels(e, libraryType)) == 0 {
		return nil
	}
	return templ.Attributes{"list": "share-labels-" + prefix}
}

func ratingsWord(r []string) string {
	if len(r) == 0 {
		return "no rated items"
	}
	return strings.Join(r, ", ")
}

func libraryCount(n int) string { return countOf(n, "library", "libraries") }

// countOf is a count and its noun in the right number: "1 language", "2
// languages" (R3-content-B5, settings-7), the number with its thousands
// separators as Apple's apps write it ("1,295 movies").
func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return thousands(n) + " " + many
}

// userEditHref is a user's editor, inviteEditHref an invite link's.
func userEditHref(u UserRow) string {
	return UsersPath + "/" + u.Namespace + "/" + u.Name + "/edit"
}

func inviteEditHref(r InviteRow) string {
	return "/plex/invites/" + r.Namespace + "/" + r.Name + "/edit"
}

// userShareLine is a user's share in words, the line a phone's row shows
// where a wider one has the feature badges and the libraries' disclosure
// (the designer, 2026-12-30: one badge a row there, the state): "3
// libraries · Downloads · Live TV".
func userShareLine(u UserRow) string {
	parts := []string{"All libraries"}
	if !u.AllLibraries {
		parts[0] = libraryCount(len(u.Libraries))
	}
	return strings.Join(append(parts, u.Features...), " · ")
}

// restrictionListed is how many ratings or labels a restriction's line
// names before it counts the rest.
const restrictionListed = 3

// restrictionLine is one line of a share's restrictions as a row shows
// it: Short on the row, Full in its title for a pointer and in the editor.
type restrictionLine struct{ Short, Full string }

// restrictionLines are ShareRestrictions' lines as a row shows them (the
// designer, 2026-12-30): the library types under one rule share a line
// ("Movies, TV: only G, TV-G, TV-Y and 37 more"), and a list longer than
// restrictionListed and one more names its first restrictionListed and
// counts the rest. A younger kid's profile lists some forty ratings twice;
// the editor has every one of them.
func restrictionLines(lines []string) []restrictionLine {
	type rule struct {
		labels []string
		text   string
	}
	var rules []rule
	for _, l := range lines {
		label, text, ok := strings.Cut(l, ": ")
		if !ok {
			rules = append(rules, rule{text: l})
			continue
		}
		at := slices.IndexFunc(rules, func(r rule) bool { return len(r.labels) > 0 && r.text == text })
		if at < 0 {
			rules = append(rules, rule{labels: []string{label}, text: text})
			continue
		}
		rules[at].labels = append(rules[at].labels, label)
	}
	out := make([]restrictionLine, 0, len(rules))
	for _, r := range rules {
		prefix := ""
		if len(r.labels) > 0 {
			prefix = strings.Join(r.labels, ", ") + ": "
		}
		parts := strings.Split(r.text, "; ")
		short := make([]string, len(parts))
		for i, part := range parts {
			short[i] = shortList(part)
		}
		out = append(out, restrictionLine{Short: prefix + strings.Join(short, "; "), Full: prefix + r.text})
	}
	return out
}

// shortList is a clause of a restriction ("only G, PG, R") with a long
// list cut to its first restrictionListed and a count.
func shortList(clause string) string {
	items := strings.Split(clause, ", ")
	if len(items) <= restrictionListed+1 {
		return clause
	}
	return strings.Join(items[:restrictionListed], ", ") + " and " + strconv.Itoa(len(items)-restrictionListed) + " more"
}

// initial is a name's first letter, upper-cased, for an avatar tile.
func initial(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

func urlQuery(s string) string { return url.QueryEscape(s) }

// UserAvatarPath is where the Users page posts a profile image.
const UserAvatarPath = UsersPath + "/avatar"

// ownerSub is the owner's secondary line: the username when the name shown
// is another, and what the account is.
func ownerSub(o OwnerRow) []subPart {
	var out []subPart
	if o.Account != "" && o.Account != o.Display {
		out = append(out, subPart{Text: o.Account})
	}
	return append(out, subPart{Text: "Owns the Plex server"})
}

// usersEmptyNote is what the Users list says with no row: with the owner
// above it, nobody else.
func usersEmptyNote(p UsersPage) string {
	if p.Owner != nil {
		return "No other users yet. Invite one by their Plex account, or send an invite link."
	}
	return "No users yet. Invite one by their Plex account, or send an invite link."
}

// changeImageLabel names a row's image control for who it changes.
func changeImageLabel(name string) string {
	return "Change " + name + "’s profile image"
}

// slug is s as an element id's part: letters and digits, the rest dashes.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return b.String()
}

func joinServer(p JoinPage) string {
	if p.Server != "" {
		return p.Server
	}
	return "Plex"
}

// adoptHref is the new-user editor prefilled with an unmanaged row's
// accountLabel is the account field's label: a member of the owner's Plex
// Home is named as the Home names it, anyone else by username or email.
func accountLabel(home bool) string {
	if home {
		return "Plex Home member"
	}
	return "Plex username or email"
}

// account; a Home member's carries home=1.
func adoptHref(u UnmanagedRow) string {
	href := "/plex/users/new?adopt=" + urlQuery(u.Account)
	if u.Home {
		href += "&home=1"
	}
	return href
}
