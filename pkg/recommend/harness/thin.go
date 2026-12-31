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
	"context"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/profile"
	"github.com/mediactl/clustarr/pkg/recommend/window"
)

// Thin says the person has too little to be asked about: fewer than
// window.ThinTitles of the titles they watched carry evidence (a weight with
// a confidence above zero). The model has nothing to read in them, and what
// it writes for them is invented: talos, 2026-12-29, three people with 0, 1
// and 4 entries of history had weekly turns that cost minutes of GPU each
// and notes and reasons such as "Your most-liked film stays the anchor".
func Thin(p *profile.Profile) bool { return window.Thin(p) }

// runThin is a collection's turn for a thin person: no request is made to
// the model. The shelf is the row's own window in its order (reasoned titles only), cut to the limit, with no reason and no basis;
// every title is verified as a model's pick is. The notes the person has
// are dropped, having been written from nothing, and none is added.
func (c *Case) runThin(ctx context.Context) error {
	w := window.Top(c.p, c.d.Section, c.d.Kind, window.RebuildSize, func(id string) bool {
		return c.mem.IsPassed(id) || c.others[id]
	})
	allowed := map[string]bool{}
	for _, id := range w.IDs() {
		allowed[id] = true
	}
	standing := map[string]memory.Pick{}
	for _, pk := range c.kept {
		standing[pk.ID] = pk
	}
	var picks []memory.Pick
	seen := map[string]bool{}
	franchise := map[string]int{}
	for _, e := range w.Entries {
		if len(picks) >= c.d.Limit {
			break
		}
		t, ok := c.verifyTop(e.ID, allowed, seen)
		if !ok {
			continue
		}
		if t.Franchise != "" {
			if franchise[t.Franchise] >= MaxPerFranchise {
				continue
			}
			franchise[t.Franchise]++
		}
		seen[e.ID] = true
		pk := memory.Pick{ID: e.ID, AddedAt: c.now}
		if old, ok := standing[e.ID]; ok {
			pk.AddedAt = old.AddedAt
		}
		picks = append(picks, pk)
	}
	c.change.top, c.change.hasTop, c.change.chose = picks, true, true
	c.change.notes, c.change.dropNotes = nil, true
	var changed []string
	for _, pk := range picks {
		if _, ok := standing[pk.ID]; !ok {
			changed = append(changed, "+"+pk.ID+" via "+window.SourceThin)
		}
	}
	for _, pk := range c.kept {
		if !slices.ContainsFunc(picks, func(p memory.Pick) bool { return p.ID == pk.ID }) {
			changed = append(changed, "-"+pk.ID)
		}
	}
	return c.store(ctx, changed...)
}
