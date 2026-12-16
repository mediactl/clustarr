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

package profile

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
)

var classOrder = map[recommend.Class]int{
	recommend.ClassLoved: 0, recommend.ClassLiked: 1, recommend.ClassWatched: 2,
	recommend.ClassSeen: 3, recommend.ClassDropped: 4, recommend.ClassDisliked: 5,
}

// Ledger is §4.5's text: every rated title and the LedgerLimit strongest
// others by lasting pull, each a line with its class, id, title, genres and
// the evidence. It is laid out by pool, as §4.5's last paragraph says: each
// pool's titles together under its name and ethos, then the titles alone,
// then the dislikes. Strongest class first, newest first within a class.
func (p *Profile) Ledger() string {
	keep := p.ledgerSet()
	line := func(w recommend.Weighted) string { return p.ledgerLine(w) }
	sorted := func(ids []string) []recommend.Weighted {
		var ws []recommend.Weighted
		for _, id := range ids {
			if w, ok := p.st[id]; ok {
				ws = append(ws, w.w)
			}
		}
		sort.SliceStable(ws, func(i, j int) bool {
			ci, cj := classOrder[ws[i].Class], classOrder[ws[j].Class]
			if ci != cj {
				return ci < cj
			}
			if !ws[i].LastAt.Equal(ws[j].LastAt) {
				return ws[i].LastAt.After(ws[j].LastAt)
			}
			return ws[i].ID < ws[j].ID
		})
		return ws
	}

	var b strings.Builder
	inPool := map[string]bool{}
	for _, pl := range p.pools {
		var ids []string
		for _, m := range pl.Members {
			inPool[m.ID] = true
			if keep[m.ID] {
				ids = append(ids, m.ID)
			}
		}
		head := fmt.Sprintf("pool %s (%s, %s", pl.ID, pl.Kind, pl.Section)
		if pl.Trend {
			head += ", a trend"
		}
		head += ")"
		if pl.Name != "" {
			head += " " + strconv.Quote(pl.Name)
		}
		if pl.Ethos != "" {
			head += ": " + pl.Ethos
		}
		fmt.Fprintf(&b, "%s\n", head)
		for _, w := range sorted(ids) {
			b.WriteString("  " + line(w) + "\n")
		}
		b.WriteString("\n")
	}
	var alone, dislikes []string
	for id := range keep {
		w := p.st[id].w
		switch {
		case w.Role == recommend.RoleDislike:
			dislikes = append(dislikes, id)
		case !inPool[id]:
			alone = append(alone, id)
		}
	}
	if len(alone) > 0 {
		b.WriteString("titles alone\n")
		for _, w := range sorted(alone) {
			b.WriteString("  " + line(w) + "\n")
		}
		b.WriteString("\n")
	}
	if len(dislikes) > 0 {
		b.WriteString("dislikes\n")
		for _, w := range sorted(dislikes) {
			b.WriteString("  " + line(w) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// ledgerSet is every rated title and the LedgerLimit strongest others by
// the size of their lasting pull; the dislikes stay in.
func (p *Profile) ledgerSet() map[string]bool {
	keep := map[string]bool{}
	var rest []recommend.Weighted
	for _, w := range p.order {
		if w.Rated {
			keep[w.ID] = true
		} else {
			rest = append(rest, w)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		a, b := abs(rest[i].Pull()), abs(rest[j].Pull())
		if a != b {
			return a > b
		}
		return rest[i].ID < rest[j].ID
	})
	for _, w := range rest {
		if len(keep) >= LedgerLimit+countRated(p.order) {
			break
		}
		keep[w.ID] = true
	}
	return keep
}

func countRated(ws []recommend.Weighted) int {
	n := 0
	for _, w := range ws {
		if w.Rated {
			n++
		}
	}
	return n
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func (p *Profile) ledgerLine(w recommend.Weighted) string {
	s := p.st[w.ID]
	name := s.entry.Title
	if name == "" {
		name = s.entry.Name
	}
	year := s.entry.Year
	var genres string
	if t, ok := p.title(w.ID); ok {
		if name == "" {
			name = t.Title
		}
		if year == 0 {
			year = t.Year
		}
		g := t.Genres
		if len(g) > 2 {
			g = g[:2]
		}
		genres = strings.ToLower(strings.Join(g, ", "))
	}
	if name == "" {
		name = "(a title)"
	}
	if year > 0 {
		name += " (" + strconv.Itoa(int(year)) + ")"
	}
	parts := []string{name}
	if genres != "" {
		parts = append(parts, genres)
	}
	if s.ev.Basis != "" {
		basis := s.ev.Basis
		if s.ev.Rated && s.entry.Plays > 0 {
			basis += ", " + strconv.Itoa(int(s.entry.Plays)) + " plays"
		}
		parts = append(parts, basis)
	}
	if !w.LastAt.IsZero() {
		parts = append(parts, w.LastAt.Format("2006-01-02"))
	}
	return fmt.Sprintf("%-9s %-8s %s", w.Class, w.ID, strings.Join(parts, " · "))
}
