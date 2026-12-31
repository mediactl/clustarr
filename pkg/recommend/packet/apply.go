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

package packet

import (
	"cmp"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend/merge"
)

// Change is what an answer says of one title.
type Change struct {
	Nudge  string `json:"nudge"`
	Why    string `json:"why,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Mark is what an answer did to a title that stays: the places it moved, up
// being positive, and the model's reason, "" for none.
type Mark struct {
	Moved  int
	Reason string
}

var steps = map[string]int{Up2: 2, Up1: 1, Down1: -1, Down2: -2}

// Apply moves the titles of the head of entries (its first Head) as changes
// say, from the places they have now, and returns the list so ordered with the
// titles after the head as they were. A change of a title that is not in the
// head is ignored.
//
// A title's new place is its place less MaxMove/2 for each step of its nudge,
// ties by place; the lowest-ranked MaxDrop of the drops are left out; and no
// title ends more than MaxMove places from where it stood, whatever the reply
// says. marks holds the titles the answer moved or gave a reason.
//
// The list's own rules hold where the limit of MaxMove lets them: no more than
// merge.DefaultFranchiseMax titles of a franchise (franchise names a title's,
// "" for none; nil knows of none) in any merge.DefaultFranchiseWindow places,
// and the last place of each of the first merge.DefaultReservedWindows runs of
// merge.DefaultReservedWindow places going to a title newer than the dataset
// where the run holds none.
func Apply(entries []merge.Entry, changes map[string]Change, franchise func(id string) string) (out []merge.Entry, marks map[string]Mark) {
	marks = map[string]Mark{}
	if len(changes) == 0 {
		return entries, marks
	}
	n := min(len(entries), Head)
	dropped := map[int]bool{}
	for i := n - 1; i >= 0 && len(dropped) < MaxDrop; i-- {
		if changes[entries[i].ID].Nudge == Drop {
			dropped[i] = true
		}
	}
	type title struct{ was, want int }
	var left []title
	for i := range n {
		if !dropped[i] {
			left = append(left, title{was: i + 1, want: i + 1 - steps[changes[entries[i].ID].Nudge]*MaxMove/2})
		}
	}
	slices.SortFunc(left, func(a, b title) int { return cmp.Or(cmp.Compare(a.want, b.want), cmp.Compare(a.was, b.was)) })
	out = make([]merge.Entry, 0, len(entries)-len(dropped))
	of := func(e merge.Entry) string {
		if franchise == nil {
			return ""
		}
		return franchise(e.ID)
	}
	fits := func(t title) bool {
		f := of(entries[t.was-1])
		if f == "" {
			return true
		}
		held := 0
		for _, e := range out[max(0, len(out)-merge.DefaultFranchiseWindow+1):] {
			if of(e) == f {
				held++
			}
		}
		return held < merge.DefaultFranchiseMax
	}
	newer := func(t title) bool { return entries[t.was-1].Newer }
	for place := 1; len(left) > 0; place++ {
		// The title that may stand no lower than here, if there is one;
		// else, of those that may stand this high, the first wanted that
		// keeps the list's rules; else the first wanted of them.
		at := slices.IndexFunc(left, func(t title) bool { return t.was+MaxMove <= place })
		if at < 0 {
			may := func(t title) bool { return t.was-MaxMove <= place }
			if reserved(out) {
				at = slices.IndexFunc(left, func(t title) bool { return may(t) && newer(t) && fits(t) })
			}
			if at < 0 {
				at = slices.IndexFunc(left, func(t title) bool { return may(t) && fits(t) })
			}
			if at < 0 {
				at = slices.IndexFunc(left, may)
			}
		}
		t := left[max(at, 0)]
		left = slices.Delete(left, max(at, 0), max(at, 0)+1)
		e := entries[t.was-1]
		out = append(out, e)
		if m := (Mark{Moved: t.was - place, Reason: changes[e.ID].Reason}); m != (Mark{}) {
			marks[e.ID] = m
		}
	}
	return append(out, entries[n:]...), marks
}

// reserved says the place after out is kept for a newer title: it ends one of
// the first runs, and its run holds none.
func reserved(out []merge.Entry) bool {
	at, w := len(out), merge.DefaultReservedWindow
	return at < w*merge.DefaultReservedWindows && at%w == w-1 &&
		!slices.ContainsFunc(out[at-at%w:], func(e merge.Entry) bool { return e.Newer })
}

// oneLine is s on one line, at most limit characters.
func oneLine(s string, limit int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}
