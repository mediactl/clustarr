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
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
)

// ModelBasis marks a memory pick whose place and reason the model gave
// (the near ask): a settling with no model keeps its order and reason for as
// long as the title stays on the row, and fills only what left.
const ModelBasis = "model"

// StandingOf is the memory's picks of one declared collection as Make reads
// them: each row's titles with when they came on it.
func StandingOf(kept map[string][]memory.Pick) Standing {
	out := Standing{}
	for key, ps := range kept {
		m := make(map[string]time.Time, len(ps))
		for _, p := range ps {
			m[p.ID] = p.AddedAt
		}
		out[key] = m
	}
	return out
}

// Modelled says which picks of which rows the model ordered: "<row key>/<title id>".
type Modelled map[string]bool

func modelKey(row, id string) string { return row + "/" + id }

// Order gives freshly formed rows back the model's order and reasons from
// kept: a title that is still on a row, and that the model placed there,
// keeps its place among the model's titles and its reason; the titles that
// are new follow in the order they were formed. A row the model never
// ordered is as it was formed.
func Order(formed []recommend.Row, kept map[string][]memory.Pick) ([]recommend.Row, Modelled) {
	modelled := Modelled{}
	out := make([]recommend.Row, len(formed))
	for i, row := range formed {
		out[i] = row
		var theirs []memory.Pick
		for _, p := range kept[row.Key] {
			if slices.Contains(p.Basis, ModelBasis) {
				theirs = append(theirs, p)
			}
		}
		if len(theirs) == 0 {
			continue
		}
		by := map[string]recommend.Pick{}
		for _, p := range row.Picks {
			by[recommend.TitleID(p.Kind, p.TmdbID)] = p
		}
		var picks []recommend.Pick
		used := map[string]bool{}
		for _, m := range theirs {
			p, ok := by[m.ID]
			if !ok {
				continue
			}
			if m.Reason != "" {
				p.Reason = m.Reason
			}
			used[m.ID] = true
			modelled[modelKey(row.Key, m.ID)] = true
			picks = append(picks, p)
		}
		for _, p := range row.Picks {
			if !used[recommend.TitleID(p.Kind, p.TmdbID)] {
				picks = append(picks, p)
			}
		}
		out[i].Picks = ranked(picks)
	}
	return out, modelled
}

// Mark notes that the model placed title id on row key.
func (m Modelled) Mark(key, id string) { m[modelKey(key, id)] = true }

// ownsRow says key is a row the settler keeps; Top picks and Something
// different are the model's turn's.
func ownsRow(key string) bool {
	return key == NextKey || key == LeftKey || strings.HasPrefix(key, "seed-") || strings.HasPrefix(key, "pool-")
}

// Remember keeps each row's titles, a title already on the row keeping the
// time it came, and what has left, under the declared collection's uid. A
// row that is gone is forgotten.
func Remember(r *memory.Record, uid string, res Result, modelled Modelled, now time.Time) {
	was := StandingOf(r.Rows[uid])
	wasSource := map[string]string{}
	for _, ps := range r.Rows[uid] {
		for _, p := range ps {
			if p.Source != "" {
				wasSource[p.ID] = p.Source
			}
		}
	}
	have := map[string]bool{}
	for _, row := range res.Rows {
		have[row.Key] = true
		ps := make([]memory.Pick, len(row.Picks))
		for i, p := range row.Picks {
			id := recommend.TitleID(p.Kind, p.TmdbID)
			at, ok := was[row.Key][id]
			if !ok || at.IsZero() {
				at = now
			}
			// A pick the list holds carries its parts, and is of the list's
			// source, and rows the turn chose are the turn's; one brought
			// into a list's row by a turn keeps what it had.
			source := wasSource[id]
			if res.Source == SourceTurn || p.Parts != nil && res.Source != "" {
				source = res.Source
			}
			// A seed's panel brought a title its list does not hold, from
			// the model the list was made with: it is of the list's source.
			if source == "" && row.Kind == recommend.RowSeed {
				source = res.Source
			}
			// One the standing answer moved or gave its reason is the turn's.
			if p.Source == SourceTurn {
				source = SourceTurn
			}
			ps[i] = memory.Pick{ID: id, Reason: p.Reason, AddedAt: at, Source: source}
			if row.Pool != "" {
				ps[i].Basis = []string{row.Pool}
			}
			if modelled[modelKey(row.Key, id)] {
				ps[i].Basis = append(ps[i].Basis, ModelBasis)
			}
		}
		r.SetRow(uid, row.Key, ps)
	}
	var gone []string
	for key := range r.Rows[uid] {
		if ownsRow(key) && key != LeftKey && !have[key] {
			gone = append(gone, key)
		}
	}
	slices.Sort(gone)
	for _, key := range gone {
		r.SetRow(uid, key, nil)
	}
	left := make([]memory.Pick, 0, len(res.Left))
	for id, at := range res.Left {
		left = append(left, memory.Pick{ID: id, AddedAt: at})
	}
	slices.SortFunc(left, func(a, b memory.Pick) int { return strings.Compare(a.ID, b.ID) })
	r.SetRow(uid, LeftKey, left)
}
