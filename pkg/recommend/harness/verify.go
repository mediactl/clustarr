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

	"github.com/mediactl/clustarr/pkg/obs/metrics"
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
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
	for _, in := range a.Top {
		if len(picks) >= c.d.Limit {
			break
		}
		t, ok := c.verifyTitle(in.ID, allowed, seen)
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
	c.change.top, c.change.hasTop = picks, true

	c.applyCommon(a.commonAnswer, allowed)

	// What changed, for the journal: each addition with where the model
	// first saw it (§6.4), then each title that left.
	var changed []string
	for _, pk := range picks {
		if _, ok := standing[pk.ID]; !ok {
			src := c.shown.Source(pk.ID)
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

// cleanReason holds a reason to its length and blanks one that names a
// person no tool showed this turn for that title (§7.3 step 4). A person
// is known by the catalog's directors and cast; the pick stays.
func (c *Case) cleanReason(id, reason string) string {
	words := strings.Fields(reason)
	if len(words) > MaxReasonWords {
		words = words[:MaxReasonWords]
	}
	reason = strings.Join(words, " ")
	if reason == "" {
		return ""
	}
	shownPeople := map[string]bool{}
	if c.shown.WasRead(id) {
		if t, ok := c.p.Title(id); ok {
			for _, n := range slices.Concat(t.Directors, t.Cast) {
				shownPeople[strings.ToLower(n)] = true
			}
		}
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
	return reason
}

// cleanBasis keeps what a basis may hold: pool ids, note numbers and title
// ids.
func (c *Case) cleanBasis(basis []string) []string {
	var out []string
	for _, b := range basis {
		if _, ok := noteNumber(b); ok || isPoolID(b) {
			out = append(out, b)
			continue
		}
		if _, _, ok := recommend.ParseTitleID(b); ok {
			out = append(out, b)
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
