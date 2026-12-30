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
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/data/pb"
	"github.com/mediactl/clustarr/pkg/plexfilter"
)

// The Collections editor's form
// (docs/superpowers/specs/2026-11-10-plex-collections-design.md): general
// fields by name -- library, title, itemType, kind (smart | normal | tmdb |
// recommended),
// summary, sortTitle -- a TMDB collection's tmdb.id (the number, or its
// themoviedb.org address); a smart collection's match, sort.field,
// sort.descending and limit, its top-level rules as rule.<i>.field |
// operator | value | match, and a group's conditions as
// rule.<i>.<j>.field | operator | value; a normal collection's members as
// member.<i>.kind | name; a recommended collection's recommended.users (one
// per line), recommended.prompt, recommended.limit, recommended.url and
// recommended.model, and never members, which the manager writes; and the presentation: poster.url, background.url,
// settings.mode, settings.order, visibility.managed and
// visibility.libraryRecommended | home | friendsHome. Indexes are dense
// from 0 as the editor renders them; parsing orders them by number all the
// same.

var errEditorOp = errors.New("editor: no such rule")

// tmdbCollectionURL finds the id in a TMDB collection's address:
// themoviedb.org/collection/95051-the-up-collection.
var tmdbCollectionURL = regexp.MustCompile(`/collection/(\d+)`)

// parseTMDBCollectionID reads a TMDB collection's id as a person gives
// it: the number, or the collection's page address. Empty is 0 and no
// error, the editor's state before the id is typed; saving checks it.
func parseTMDBCollectionID(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	if m := tmdbCollectionURL.FindStringSubmatch(raw); m != nil {
		raw = m[1]
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("tmdbCollection.id: %q is neither a TMDB collection's number nor its themoviedb.org address", raw)
	}
	return id, nil
}

// enumOf is the value of E a form posts as its word, the unset value for
// a word that names none (which the check before a write refuses where a
// value is needed).
func enumOf[E interface {
	~int32
	plexfilter.Enum
}](word string) E {
	var zero E
	v, _ := plexfilter.Parse[E](zero.Descriptor(), word)
	return v
}

// parseCollectionForm reads the editor's form into a collection's
// settings. An empty summary or sort title leaves the field out (Plex
// keeps its own).
func parseCollectionForm(v url.Values) (*pb.PlexCollection, error) {
	spec := &pb.PlexCollection{
		Library:  strings.TrimSpace(v.Get("library")),
		Title:    strings.TrimSpace(v.Get("title")),
		ItemType: enumOf[pb.PlexItemType](v.Get("itemType")),
	}
	if v.Get("itemType") == "" {
		spec.ItemType = pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE
	}
	if s := strings.TrimSpace(v.Get("summary")); s != "" {
		spec.Summary = &s
	}
	if s := strings.TrimSpace(v.Get("sortTitle")); s != "" {
		spec.SortTitle = &s
	}
	if u := strings.TrimSpace(v.Get("poster.url")); u != "" {
		spec.Poster = &pb.PlexImage{Url: u}
	}
	if u := strings.TrimSpace(v.Get("background.url")); u != "" {
		spec.Background = &pb.PlexImage{Url: u}
	}
	// The selects' "Keep Plex's" posts "keep", which names no mode and no
	// order: neither is sent.
	mode, order := enumOf[pb.PlexCollectionMode](v.Get("settings.mode")), pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_UNSPECIFIED
	kind := v.Get("kind")
	// A smart collection of members is ordered by its sort, never by an
	// order (the CRD refuses both).
	smartMembers := (kind == "normal" && formBool(v.Get("members.smart"))) || (kind == "recommended" && formBool(v.Get("recommended.smart")))
	if (kind == "normal" || kind == "tmdb" || kind == "recommended") && !smartMembers {
		order = enumOf[pb.PlexCollectionOrder](v.Get("settings.order"))
	}
	if kind != "recommended" {
		spec.Topics = formTopics(v.Get("topics"))
	}
	if mode != pb.PlexCollectionMode_PLEX_COLLECTION_MODE_UNSPECIFIED || order != pb.PlexCollectionOrder_PLEX_COLLECTION_ORDER_UNSPECIFIED {
		spec.Settings = &pb.PlexCollectionSettings{Mode: mode, Order: order}
	}
	if formBool(v.Get("visibility.managed")) {
		spec.Visibility = &pb.PlexVisibility{
			LibraryRecommended: formBool(v.Get("visibility.libraryRecommended")),
			Home:               formBool(v.Get("visibility.home")),
			FriendsHome:        formBool(v.Get("visibility.friendsHome")),
		}
	}
	if kind == "tmdb" {
		id, err := parseTMDBCollectionID(v.Get("tmdb.id"))
		spec.TmdbCollection = &pb.PlexTmdbCollection{Id: id}
		return spec, err
	}
	if kind == "recommended" {
		// Never members: the manager owns them, and an update that left
		// them out leaves what it wrote.
		r := &pb.PlexRecommended{
			// Everyone is never written from the form (the update's mask
			// leaves it): the editor carries it so a redraw still knows whom
			// the declaration is for.
			Everyone: formBool(v.Get("recommended.everyone")),
			Prompt:   strings.TrimSpace(v.Get("recommended.prompt")),
			Url:    strings.TrimSpace(v.Get("recommended.url")),
			Model:  strings.TrimSpace(v.Get("recommended.model")),
		}
		for u := range strings.SplitSeq(v.Get("recommended.users"), "\n") {
			if u = strings.TrimSpace(u); u != "" {
				r.Users = append(r.Users, u)
			}
		}
		if t := spec.GetItemType(); t != pb.PlexItemType_PLEX_ITEM_TYPE_MOVIE && t != pb.PlexItemType_PLEX_ITEM_TYPE_SHOW {
			return spec, errors.New("itemType: a recommended collection holds movies or shows")
		}
		spec.Recommended = r
		if smartMembers {
			r.Smart = &pb.PlexSmart{Unwatched: formBool(v.Get("recommended.smart.unwatched"))}
			if err := parseSort(v, spec); err != nil {
				return spec, err
			}
		}
		if s := strings.TrimSpace(v.Get("recommended.limit")); s != "" {
			n, err := strconv.ParseInt(s, 10, 32)
			if err != nil || n < 1 || n > 100 {
				return spec, fmt.Errorf("recommended.limit: %q is not a whole number from 1 to 100", s)
			}
			r.Limit = int32(n)
		}
		return spec, nil
	}
	if kind == "normal" {
		spec.Members = &pb.PlexMembers{}
		for _, i := range formIndexes(v, "member.") {
			p := fmt.Sprintf("member.%d.", i)
			if name := strings.TrimSpace(v.Get(p + "name")); name != "" {
				spec.Members.Items = append(spec.Members.Items, &pb.PlexMember{Kind: v.Get(p + "kind"), Name: name})
			}
		}
		if smartMembers {
			spec.Members.Smart = &pb.PlexSmart{Unwatched: formBool(v.Get("members.smart.unwatched"))}
			if err := parseSort(v, spec); err != nil {
				return spec, err
			}
		}
		return spec, nil
	}

	f := &pb.PlexFilter{Match: enumOf[pb.PlexMatch](v.Get("match"))}
	if f.Match == pb.PlexMatch_PLEX_MATCH_UNSPECIFIED {
		f.Match = pb.PlexMatch_PLEX_MATCH_ALL
	}
	for _, i := range formIndexes(v, "rule.") {
		p := fmt.Sprintf("rule.%d.", i)
		if m := v.Get(p + "match"); m != "" {
			g := &pb.PlexFilterRule{Match: enumOf[pb.PlexMatch](m)}
			for _, j := range formIndexes(v, p) {
				q := fmt.Sprintf("%s%d.", p, j)
				g.Rules = append(g.Rules, &pb.PlexCondition{
					Field: v.Get(q + "field"), Operator: enumOf[pb.PlexOperator](v.Get(q + "operator")), Value: strings.TrimSpace(v.Get(q + "value")),
				})
			}
			f.Rules = append(f.Rules, g)
			continue
		}
		f.Rules = append(f.Rules, &pb.PlexFilterRule{
			Field: v.Get(p + "field"), Operator: enumOf[pb.PlexOperator](v.Get(p + "operator")), Value: strings.TrimSpace(v.Get(p + "value")),
		})
	}
	spec.Filter = f
	if err := parseSort(v, spec); err != nil {
		return spec, err
	}
	if s := strings.TrimSpace(v.Get("limit")); s != "" {
		n, err := strconv.ParseInt(s, 10, 32)
		if err != nil || n < 1 {
			return spec, fmt.Errorf("limit: %q is not a whole number of at least 1", s)
		}
		l := int32(n)
		spec.Limit = &l
	}
	return spec, nil
}

// parseSort reads sort.field and sort.descending into spec.Sort: "keep"
// or none leaves Plex's own, direction included.
func parseSort(v url.Values, spec *pb.PlexCollection) error {
	switch field := strings.TrimSpace(v.Get("sort.field")); {
	case field != "" && field != "keep":
		spec.Sort = &pb.PlexSort{Field: field, Descending: formBool(v.Get("sort.descending"))}
	case formBool(v.Get("sort.descending")):
		return errors.New("sort.descending: choose a sort to sort descending, or leave the sort to Plex")
	}
	return nil
}

// formTopics reads a topics field: one per line, a comma also parting two
// (the CRD allows none in a topic), blanks dropped, each once.
func formTopics(raw string) []string {
	var out []string
	for line := range strings.SplitSeq(raw, "\n") {
		for t := range strings.SplitSeq(line, ",") {
			if t = strings.TrimSpace(t); t != "" && !slices.Contains(out, t) {
				out = append(out, t)
			}
		}
	}
	return out
}

// dropName is a declaration's title without its {name}: "Recommended
// Movies for {name}" is "Recommended Movies". It reports whether the title
// had one; a title that is no more than the placeholder is left as it is.
func dropName(title string) (string, bool) {
	if !strings.Contains(title, namePlaceholder) {
		return title, false
	}
	if head, _, _ := strings.Cut(title, namePlaceholder); strings.TrimSpace(head) != "" {
		return hubHead(head), true
	}
	rest := strings.Join(strings.Fields(strings.ReplaceAll(title, namePlaceholder, "")), " ")
	if rest == "" {
		return title, false
	}
	return rest, true
}

// formIndexes are the distinct numbers k in keys prefix+"<k>.", in order.
func formIndexes(v url.Values, prefix string) []int {
	seen := map[int]bool{}
	for key := range v {
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		num, _, ok := strings.Cut(rest, ".")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(num); err == nil && n >= 0 {
			seen[n] = true
		}
	}
	out := make([]int, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func formBool(s string) bool { return s == "on" || s == "true" || s == "1" }

// blankCondition is a new row: the item type's first field and the first
// operator its type takes.
func blankCondition(t pb.PlexItemType) *pb.PlexCondition {
	fields := plexfilter.Fields(t)
	if len(fields) == 0 {
		return &pb.PlexCondition{}
	}
	return &pb.PlexCondition{Field: fields[0].Key, Operator: plexfilter.Operators(fields[0].Type)[0]}
}

// editorOp changes the collection as one of the editor's buttons asks:
// add-rule (at "" for the top level, "<i>" for group i), add-group, remove
// (at "<i>" or "<i>.<j>"), add-member (at "<Kind>/<name>", once),
// remove-member (at "<i>"), clear-image (at poster or background), drop-name
// (the title without its {name}), or
// refresh, which only settles each condition's operator on one its field
// takes after a field changed.
func editorOp(spec *pb.PlexCollection, op, at string) error {
	switch op {
	case "add-member", "remove-member":
		return memberOp(spec, op, at)
	case "drop-name":
		title, ok := dropName(spec.GetTitle())
		if !ok {
			return fmt.Errorf("%w: no {name} in the title", errEditorOp)
		}
		spec.Title = title
		return nil
	case "clear-image":
		switch at {
		case "poster":
			spec.Poster = nil
		case "background":
			spec.Background = nil
		default:
			return fmt.Errorf("%w: no image %q", errEditorOp, at)
		}
		return nil
	}
	if spec.GetFilter() == nil && op != "refresh" {
		return fmt.Errorf("%w: a normal collection has no filter", errEditorOp)
	}
	switch op {
	case "add-rule":
		c := blankCondition(spec.GetItemType())
		if at == "" {
			spec.Filter.Rules = append(spec.Filter.Rules, &pb.PlexFilterRule{Field: c.GetField(), Operator: c.GetOperator()})
			return nil
		}
		i, err := ruleIndex(spec, at)
		if err != nil {
			return err
		}
		if spec.Filter.Rules[i].GetMatch() == pb.PlexMatch_PLEX_MATCH_UNSPECIFIED {
			return fmt.Errorf("%w: rule %d is no group", errEditorOp, i)
		}
		spec.Filter.Rules[i].Rules = append(spec.Filter.Rules[i].Rules, c)
	case "add-group":
		spec.Filter.Rules = append(spec.Filter.Rules, &pb.PlexFilterRule{
			Match: pb.PlexMatch_PLEX_MATCH_ALL, Rules: []*pb.PlexCondition{blankCondition(spec.GetItemType())},
		})
	case "remove":
		outer, inner, nested := strings.Cut(at, ".")
		i, err := ruleIndex(spec, outer)
		if err != nil {
			return err
		}
		if !nested {
			spec.Filter.Rules = removeAt(spec.Filter.Rules, i)
			return nil
		}
		j, err := strconv.Atoi(inner)
		if err != nil || j < 0 || j >= len(spec.Filter.Rules[i].Rules) {
			return fmt.Errorf("%w: %q", errEditorOp, at)
		}
		g := spec.Filter.Rules[i]
		g.Rules = removeAt(g.Rules, j)
		if len(g.Rules) == 0 {
			spec.Filter.Rules = removeAt(spec.Filter.Rules, i)
		}
	case "refresh":
	default:
		return fmt.Errorf("%w: op %q", errEditorOp, op)
	}
	settleOperators(spec)
	return nil
}

// editorFocusBefore is, before the op is applied, the control an answer to
// a remove puts the focus on: the Add a condition button of the group the
// condition was in ("add-rule@<group>"), or of the filter ("add-rule@")
// when it was a top-level one, a group, or the last of its group (which
// goes with it).
func editorFocusBefore(spec *pb.PlexCollection, op, at string) string {
	if op != "remove" {
		return ""
	}
	outer, inner, nested := strings.Cut(at, ".")
	i, err := ruleIndex(spec, outer)
	if err != nil || !nested {
		return "add-rule@"
	}
	if _, err := strconv.Atoi(inner); err != nil || len(spec.Filter.Rules[i].Rules) <= 1 {
		return "add-rule@"
	}
	return "add-rule@" + outer
}

// editorFocusAfter is the control the answer to op puts the focus on,
// once the op is applied (CollectionEditor.FocusName): the first field of
// the condition an add made, what editorFocusBefore said for a remove, and
// for a redraw the control whose change asked for it (named, by the form,
// in asked).
func editorFocusAfter(spec *pb.PlexCollection, op, at, before, asked string) string {
	rules := spec.GetFilter().GetRules()
	switch op {
	case "add-rule":
		if at == "" {
			return fmt.Sprintf("rule.%d.field", len(rules)-1)
		}
		if i, err := ruleIndex(spec, at); err == nil {
			return fmt.Sprintf("rule.%d.%d.field", i, len(rules[i].Rules)-1)
		}
	case "add-group":
		return fmt.Sprintf("rule.%d.0.field", len(rules)-1)
	case "remove":
		return before
	case "refresh":
		return asked
	}
	return ""
}

// removeAt is s without its element i. (Not slices.Delete: TestUINeverWrites
// refuses any call named Delete outside ui/actions.)
func removeAt[T any](s []T, i int) []T {
	return append(s[:i:i], s[i+1:]...)
}

func ruleIndex(spec *pb.PlexCollection, at string) (int, error) {
	i, err := strconv.Atoi(at)
	if err != nil || i < 0 || i >= len(spec.GetFilter().GetRules()) {
		return 0, fmt.Errorf("%w: %q", errEditorOp, at)
	}
	return i, nil
}

// settleOperators gives every condition whose field is unknown to the item
// type the type's first field, and every operator its field's type does
// not take the type's first.
func settleOperators(spec *pb.PlexCollection) {
	if spec.GetFilter() == nil {
		return
	}
	t := spec.GetItemType()
	fix := func(field *string, op *pb.PlexOperator) {
		f, ok := plexfilter.Lookup(t, *field)
		if !ok {
			b := blankCondition(t)
			*field, *op = b.GetField(), b.GetOperator()
			return
		}
		if !slices.Contains(plexfilter.Operators(f.Type), *op) {
			*op = plexfilter.Operators(f.Type)[0]
		}
	}
	for _, r := range spec.Filter.Rules {
		if r.GetMatch() != pb.PlexMatch_PLEX_MATCH_UNSPECIFIED {
			for _, c := range r.Rules {
				fix(&c.Field, &c.Operator)
			}
			continue
		}
		fix(&r.Field, &r.Operator)
	}
}

func memberOp(spec *pb.PlexCollection, op, at string) error {
	if spec.GetMembers() == nil {
		return fmt.Errorf("%w: a smart collection has no members", errEditorOp)
	}
	if op == "remove-member" {
		i, err := strconv.Atoi(at)
		if err != nil || i < 0 || i >= len(spec.Members.Items) {
			return fmt.Errorf("%w: member %q", errEditorOp, at)
		}
		spec.Members.Items = removeAt(spec.Members.Items, i)
		return nil
	}
	kind, name, ok := strings.Cut(at, "/")
	if !ok || name == "" || (kind != "Movie" && kind != "Series") {
		return fmt.Errorf("%w: member %q", errEditorOp, at)
	}
	if !slices.ContainsFunc(spec.Members.Items, func(m *pb.PlexMember) bool { return m.GetKind() == kind && m.GetName() == name }) {
		spec.Members.Items = append(spec.Members.Items, &pb.PlexMember{Kind: kind, Name: name})
	}
	return nil
}

// formGeneration is the generation the editor read, posted back with the
// form; 0 when absent or not a number.
func formGeneration(v url.Values) int64 {
	n, err := strconv.ParseInt(v.Get("generation"), 10, 64)
	if err != nil {
		return 0
	}
	return n
}
