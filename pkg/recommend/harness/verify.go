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

package harness

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// applyTop is the top ask's Apply: §7.3 step 4 for each pick, then the
// whole row, then the notes and the passed-over titles.
func applyTop(c *Case, raw json.RawMessage) ([]string, error) {
	var a topAnswer
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, fmt.Errorf("recommend: the top answer: %w", err)
	}
	allowed := map[string]bool{}
	for _, id := range c.allowed() {
		allowed[id] = true
	}
	standing := map[string]memory.Pick{}
	for _, pk := range c.kept {
		standing[pk.ID] = pk
	}

	var picks []memory.Pick
	seen := map[string]bool{}
	franchise := map[string]int{}
	c.change.named = map[string]bool{}
	for _, in := range a.Top {
		c.change.named[in.ID] = true
	}
	for _, in := range a.Top {
		if len(picks) >= c.d.Limit {
			break
		}
		t, ok := c.verifyTop(in.ID, allowed, seen)
		if !ok {
			continue
		}
		if t.Franchise != "" {
			if franchise[t.Franchise] >= MaxPerFranchise {
				continue
			}
			franchise[t.Franchise]++
		}
		seen[in.ID] = true
		pk := memory.Pick{ID: in.ID, Reason: c.cleanReason(in.ID, in.Reason), Basis: c.cleanBasis(in.Basis), AddedAt: c.now}
		if pk.Reason != "" {
			if c.change.answers == nil {
				c.change.answers = map[string]answered{}
			}
			c.change.answers[in.ID] = answered{reason: pk.Reason, basis: pk.Basis}
		}
		if old, ok := standing[in.ID]; ok {
			pk.AddedAt = old.AddedAt
			if pk.Reason == "" {
				pk.Reason = old.Reason
			}
			if len(pk.Basis) == 0 {
				pk.Basis = old.Basis
			}
		}
		picks = append(picks, pk)
	}
	if c.turn.Kind == recommend.TurnUpdate {
		picks = c.steady(picks)
	}
	c.applyCommon(a.commonAnswer, allowed)
	c.change.top, c.change.hasTop, c.change.chose = c.fill(picks), true, true
	picks = c.change.top

	// What changed, for the journal: each addition with where the model
	// first saw it (§6.4), then each title that left.
	var changed []string
	for _, pk := range picks {
		if _, ok := standing[pk.ID]; !ok {
			src := c.shown.Source(pk.ID)
			if !seen[pk.ID] {
				src = SourceFill
			}
			changed = append(changed, "+"+pk.ID+" via "+src)
			metrics.RecommendPicksTotal.WithLabelValues(src).Inc()
		}
	}
	for _, pk := range c.kept {
		if !slices.ContainsFunc(picks, func(p memory.Pick) bool { return p.ID == pk.ID }) {
			changed = append(changed, "-"+pk.ID)
		}
	}
	return changed, nil
}

// SourceFill is where a pick came from that no model named: the row's own
// window, to fill a place the answer left open.
const SourceFill = "fill"

// fill is Top picks with the places the model left open filled from the
// row's window in score order, with no reasons (§5.5): the row is the best
// of what is known about the person, the window is that in order, and a
// place left open is an empty place on their screen. What the model named
// stays first and in its order. The window holds only what may go on the
// row (nothing they watched, nothing their share does not let them play);
// a title passed over before or in this answer and a fourth of a franchise
// are not put in either.
//
// talos, 2026-12-16: asked for "up to 20", the model named one film for a
// person who had played nothing, and two shows and one anime for the
// owner, of windows of 120.
func (c *Case) fill(picks []memory.Pick) []memory.Pick {
	if len(picks) >= c.d.Limit {
		return picks
	}
	out := slices.Clone(picks)
	have := map[string]bool{}
	franchise := map[string]int{}
	for _, pk := range out {
		have[pk.ID] = true
		if t, ok := c.p.Title(pk.ID); ok && t.Franchise != "" {
			franchise[t.Franchise]++
		}
	}
	passed := map[string]bool{}
	for _, ps := range c.change.passed {
		passed[ps.ID] = true
	}
	w := window.Top(c.p, c.d.Section, c.d.Kind, window.RebuildSize, func(id string) bool {
		return c.mem.IsPassed(id) || c.others[id] || passed[id]
	})
	for _, e := range w.Entries {
		if len(out) >= c.d.Limit {
			break
		}
		if have[e.ID] {
			continue
		}
		if t, ok := c.p.Title(e.ID); ok && t.Franchise != "" {
			if franchise[t.Franchise] >= MaxPerFranchise {
				continue
			}
			franchise[t.Franchise]++
		}
		have[e.ID] = true
		out = append(out, memory.Pick{ID: e.ID, AddedAt: c.now})
	}
	return out
}

// verifyTitle is the pick's title if it may still go on the shelf: shown
// this turn, on the server, in the shelf's library and of its kind, not
// watched or marked by the person, not passed over, not ruled out, and
// named once.
func (c *Case) verifyTitle(id string, allowed, seen map[string]bool) (recommend.Title, bool) {
	if !allowed[id] || seen[id] || !c.candidates[id] || c.mem.IsPassed(id) || c.p.RuledOut(id) || c.p.Seen(id) {
		return recommend.Title{}, false
	}
	t, ok := c.p.Title(id)
	if !ok || !t.OnServer || t.Section != c.d.Section || t.Kind != c.d.Kind {
		return recommend.Title{}, false
	}
	return t, true
}

// verifyTop is verifyTitle for Top picks, which also refuses a title with no
// reason in the person: their record does not speak for it and none of their
// declared likes matches it (the personal collections design, 2026-12-30,
// §4.1). Up next and the panels are reasoned by construction and Something
// different is far from the person by definition, so they use verifyTitle.
func (c *Case) verifyTop(id string, allowed, seen map[string]bool) (recommend.Title, bool) {
	if !c.p.Reasoned(id) {
		return recommend.Title{}, false
	}
	return c.verifyTitle(id, allowed, seen)
}

// cleanReason holds a reason to its length and blanks one that names a
// person no tool showed this turn for that title (§7.3 step 4). A person
// is known by the catalog's directors and cast; the pick stays.
func (c *Case) cleanReason(id, reason string) string {
	shownPeople := map[string]bool{}
	if c.shown.WasRead(id) {
		if t, ok := c.p.Title(id); ok {
			for _, n := range slices.Concat(t.Directors, t.Cast) {
				shownPeople[strings.ToLower(n)] = true
			}
		}
	}
	return c.checkReason(id, reason, shownPeople, nil)
}

// checkReason is cleanReason with what was shown given: shownPeople, lower
// cased, and shownTitles, names a reason may say besides those of titles the
// person has signals for.
func (c *Case) checkReason(id, reason string, shownPeople map[string]bool, shownTitles []string) string {
	words := strings.Fields(reason)
	if len(words) > MaxReasonWords {
		words = words[:MaxReasonWords]
	}
	reason = strings.Join(words, " ")
	if reason == "" {
		return ""
	}
	lower := strings.ToLower(reason)
	for _, t := range c.p.Titles(c.d.Section, c.d.Kind) {
		for _, n := range slices.Concat(t.Directors, t.Cast) {
			ln := strings.ToLower(n)
			if len(ln) >= 5 && strings.Contains(lower, ln) && !shownPeople[ln] {
				return ""
			}
		}
	}
	// A reason may not say they like what the record does not show them
	// near: it names no other title of the library that they have no
	// signals for, unless it is of the pick's own franchise. A title is
	// named when it stands as the catalog writes it, capitals and all:
	// "about time" in a sentence is not the film About Time.
	var franchise string
	if t, ok := c.p.Title(id); ok {
		franchise = t.Franchise
	}
	for _, n := range c.unknownTitles() {
		if n.id == id || (franchise != "" && n.franchise == franchise) || slices.Contains(shownTitles, n.name) {
			continue
		}
		if namesWhole(reason, n.name) {
			return ""
		}
	}
	return reason
}

// namedTitle is a title of the shelf's library the person has no signals
// entry for, which a reason may not name.
type namedTitle struct {
	id, name, franchise string
}

// unknownTitles are the catalog titles of the shelf's library that the
// person has no signals entry for and whose names are long enough to be
// found in a sentence without a false hit: more than one word, or one of
// eight letters or more. It is made once for the case.
func (c *Case) unknownTitles() []namedTitle {
	if c.unknown != nil {
		return c.unknown
	}
	rec := c.p.Record()
	out := []namedTitle{}
	for _, t := range c.p.Titles(c.d.Section, c.d.Kind) {
		name := strings.TrimSpace(t.Title)
		if name == "" {
			continue
		}
		if len(strings.Fields(name)) < 2 {
			letters := 0
			for _, r := range name {
				if unicode.IsLetter(r) {
					letters++
				}
			}
			if letters < 8 {
				continue
			}
		}
		id := recommend.TitleID(t.Kind, t.TmdbID)
		if _, ok := rec.Entry(id); ok {
			continue
		}
		out = append(out, namedTitle{id: id, name: name, franchise: t.Franchise})
	}
	c.unknown = out
	return out
}

// namesWhole says text holds name as whole words.
func namesWhole(text, name string) bool {
	for from := 0; ; {
		i := strings.Index(text[from:], name)
		if i < 0 {
			return false
		}
		i += from
		end := i + len(name)
		before, _ := utf8.DecodeLastRuneInString(text[:i])
		after, _ := utf8.DecodeRuneInString(text[end:])
		if (i == 0 || !isWordRune(before)) && (end == len(text) || !isWordRune(after)) {
			return true
		}
		from = i + 1
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// cleanBasis keeps what a basis may hold: pool ids, note numbers and the ids
// of titles the person has evidence for (a weight with confidence): a basis
// that names a title they never watched claims a liking the record does not
// show.
func (c *Case) cleanBasis(basis []string) []string {
	var out []string
	for _, b := range basis {
		if _, ok := noteNumber(b); ok || isPoolID(b) {
			out = append(out, b)
			continue
		}
		if _, _, ok := recommend.ParseTitleID(b); ok {
			if w, has := c.p.Weight(b); has && w.Confidence > 0 {
				out = append(out, b)
			}
		}
	}
	return out
}

func isPoolID(s string) bool {
	if len(s) < 2 || s[0] != 'p' {
		return false
	}
	for _, r := range s[1:] {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// steady holds an update turn to what §7.4 allows: Top picks changes by
// what was watched or ignored, which has left already, plus a fifth of it.
// Titles the model left out that stood stay, and surplus new ones fall away,
// the lowest first.
func (c *Case) steady(picks []memory.Pick) []memory.Pick {
	if len(c.kept) == 0 {
		return picks
	}
	standing := map[string]bool{}
	for _, pk := range c.kept {
		standing[pk.ID] = true
	}
	allowedNew := (c.d.Limit - len(c.kept)) + (c.d.Limit+4)/5
	var out []memory.Pick
	fresh := 0
	for _, pk := range picks {
		if standing[pk.ID] {
			out = append(out, pk)
			continue
		}
		if fresh < allowedNew {
			fresh++
			out = append(out, pk)
		}
	}
	for _, pk := range c.kept {
		if len(out) >= c.d.Limit {
			break
		}
		if !slices.ContainsFunc(out, func(p memory.Pick) bool { return p.ID == pk.ID }) {
			out = append(out, pk)
		}
	}
	return out
}
