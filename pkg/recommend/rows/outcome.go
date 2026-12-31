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
package rows

import (
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
)

// Label is the metric label of a row key: top, next, panel or far; "" for a
// key that is no row (the left pseudo-row).
func Label(key string) string {
	switch {
	case key == "top":
		return "top"
	case key == NextKey:
		return "next"
	case key == recommend.FarKey:
		return "far"
	case strings.HasPrefix(key, "seed-"), strings.HasPrefix(key, "pool-"):
		return "panel"
	}
	return ""
}

// Tally is what a picks counter counts by: the row a pick stood on (Label)
// and the source of the list it was taken from (SourceLabel).
type Tally struct{ Row, Source string }

// SourceTurn is the source of a pick the model's turn chose, no list having
// ordered it.
const SourceTurn = "turn"

// SourceLabel is the source label of a pick: its list's source, SourceTurn,
// or "none" for a pick written before there were lists.
func SourceLabel(source string) string {
	if source == "" {
		return "none"
	}
	return source
}

// Watched finds the titles the collection uid's rows of r held that the
// person has since watched (touched says so), before the rows are formed
// again and they are gone, and counts them by Tally. Top picks is left to the
// harness, which reads its feedback with the class of each watch. Each note
// number a watched pick's basis names gets a hit, and a note with FirmHits
// is firm. The rows the caller forms again after this are not changed;
// Something different is formed by its own ask alone, so what was watched
// on it is taken off it here, or every settle until that ask would count
// the watch again.
func Watched(r *memory.Record, uid string, touched func(id string) bool) map[Tally]int {
	var out map[Tally]int
	for key, picks := range r.Rows[uid] {
		label := Label(key)
		if label == "" || label == "top" {
			continue
		}
		var left []memory.Pick
		for _, p := range picks {
			if !touched(p.ID) {
				left = append(left, p)
				continue
			}
			if out == nil {
				out = map[Tally]int{}
			}
			out[Tally{Row: label, Source: SourceLabel(p.Source)}]++
			for _, b := range p.Basis {
				if n, ok := noteNumber(b); ok {
					r.NoteHit(n, 1)
				}
			}
		}
		if key == recommend.FarKey && len(left) != len(picks) {
			r.SetRow(uid, key, left)
		}
	}
	return out
}

// KeepFar holds the memory's Something different to the titles far, the
// picks record's row after TrimFar, still has; nil is no row.
func KeepFar(r *memory.Record, uid string, far *recommend.Row) {
	on := map[string]bool{}
	if far != nil {
		for _, pk := range far.Picks {
			on[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	var keep []memory.Pick
	for _, p := range r.Rows[uid][recommend.FarKey] {
		if on[p.ID] {
			keep = append(keep, p)
		}
	}
	r.SetRow(uid, recommend.FarKey, keep)
}

// TrimFar holds the picks record's Something different to what is still its
// own after the rows beside it were formed again: a title now on Top picks
// or another row, or one gone says the person touched, leaves it, and a row
// left under recommend.MinRowPicks is no row. The far ask's own write does
// the same (harness); this is for a writer that forms the other rows and
// was not told of this one.
func TrimFar(p *recommend.Picks, gone func(id string) bool) {
	if p.Far == nil {
		return
	}
	taken := map[string]bool{}
	for _, pk := range p.Picks {
		taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
	}
	for _, row := range p.Rows {
		for _, pk := range row.Picks {
			taken[recommend.TitleID(pk.Kind, pk.TmdbID)] = true
		}
	}
	var keep []recommend.Pick
	for _, pk := range p.Far.Picks {
		id := recommend.TitleID(pk.Kind, pk.TmdbID)
		if taken[id] || (gone != nil && gone(id)) {
			continue
		}
		pk.Rank = len(keep) + 1
		keep = append(keep, pk)
	}
	if len(keep) < recommend.MinRowPicks {
		p.Far = nil
		return
	}
	far := *p.Far
	far.Picks = keep
	p.Far = &far
}

// noteNumber reads "n4" as 4.
func noteNumber(s string) (int, bool) {
	if len(s) < 2 || s[0] != 'n' {
		return 0, false
	}
	n := 0
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0
}
