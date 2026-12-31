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
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// unit is one place a panel may take: a seed's panel or a pool's own.
type unit struct {
	key  string
	pool recommend.Pool
	// seed is a seed panel's seed; "" for a pool's own.
	seed string
	// pull orders the units for the budget (the heaviest seed first); at is
	// the most recent watch of its seed or seeds, which orders the display.
	pull float64
	at   time.Time
	// ids are its titles in order, before the claims of other panels; more
	// is what fills a seed's panel cut from a list where ids are too few
	// (seedTiers).
	ids  []string
	more [][]string
}

// panels forms up to places panels: the heaviest seeds' "Because you liked
// X", a pool's own panel in place of its seeds' when it has PoolPanelFrom
// seeds, shown from the most recently watched down (§5.7, §5.10). A seed
// without enough neighbours, or one whose panel went unused, passes its
// place to the next.
func (b *builder) panels(places int) []recommend.Row {
	if places <= 0 {
		return nil
	}
	units := b.units()
	slices.SortFunc(units, func(a, c *unit) int { return cmp.Or(cmp.Compare(c.pull, a.pull), cmp.Compare(a.key, c.key)) })

	// The titles that are some unit's own: a panel being filled takes one of
	// another's only when nothing else is left.
	own := map[string]bool{}
	for _, u := range units {
		for _, id := range u.ids {
			own[id] = true
		}
	}

	type made struct {
		u   *unit
		row recommend.Row
	}
	var got []made
	for _, u := range units {
		if len(got) == places {
			break
		}
		if _, rest := b.left[u.key]; rest {
			continue
		}
		stood := b.in.Was[u.key] != nil
		if stood && b.unused(u.key) {
			b.left[u.key] = b.in.Now
			continue
		}
		need := PanelMinNew
		if stood {
			need = recommend.MinRowPicks
		}
		var ids []string
		for _, id := range u.ids {
			if !b.claimed[id] && !b.dropped(u.key, id) {
				ids = append(ids, id)
			}
		}
		ids = b.filled(u, ids, own, need)
		if len(ids) < need {
			continue
		}
		var picks []recommend.Pick
		for _, id := range ids {
			if len(picks) == min(PanelSize, b.limit) {
				break
			}
			if p, ok := b.pick(id, b.panelReason(u)); ok {
				b.claimed[id] = true
				picks = append(picks, p)
			}
		}
		if len(picks) < recommend.MinRowPicks {
			for _, p := range picks {
				delete(b.claimed, recommend.TitleID(p.Kind, p.TmdbID))
			}
			continue
		}
		got = append(got, made{u, b.panelRow(u, ranked(picks))})
	}
	slices.SortFunc(got, func(a, c made) int {
		return cmp.Or(c.u.at.Compare(a.u.at), cmp.Compare(c.u.pull, a.u.pull), cmp.Compare(a.u.key, c.u.key))
	})
	out := make([]recommend.Row, len(got))
	for i, m := range got {
		out[i] = m.row
	}
	return out
}

// filled is ids with u's further titles while they are fewer than need: tier
// by tier, first those no panel has as its own, then, up to need, the others.
func (b *builder) filled(u *unit, ids []string, own map[string]bool, need int) []string {
	for _, tier := range u.more {
		if len(ids) >= need {
			break
		}
		free := func(id string) bool {
			return !b.claimed[id] && !b.dropped(u.key, id) && !slices.Contains(ids, id)
		}
		for _, id := range tier {
			if !own[id] && free(id) {
				ids = append(ids, id)
			}
		}
		for _, id := range tier {
			if len(ids) < need && free(id) {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (b *builder) panelReason(u *unit) string {
	if u.seed != "" {
		return "Like " + b.name(u.seed)
	}
	return "Like " + b.poolSeeds(u.pool, 3)
}

// poolSeeds names a pool's most recently watched n seeds: "A, B and C".
func (b *builder) poolSeeds(p recommend.Pool, n int) string {
	seeds := p.Seeds()
	slices.SortStableFunc(seeds, func(a, c string) int { return b.seenAt(c).Compare(b.seenAt(a)) })
	if len(seeds) > n {
		seeds = seeds[:n]
	}
	names := make([]string, len(seeds))
	for i, s := range seeds {
		names[i] = b.name(s)
	}
	switch len(names) {
	case 0:
		return p.ID
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// seenAt is when the person last watched title id.
func (b *builder) seenAt(id string) time.Time {
	if w, ok := b.t().Weight(id); ok {
		return lastTouch(w)
	}
	return time.Time{}
}

func (b *builder) panelRow(u *unit, picks []recommend.Pick) recommend.Row {
	if u.seed != "" {
		n := b.name(u.seed)
		return recommend.Row{
			Kind: recommend.RowSeed, Key: u.key, Seed: u.seed, Pool: u.pool.ID,
			Title: "Because you liked " + n, Summary: "Titles like " + n + ".", Picks: picks,
		}
	}
	title := "More like " + b.poolSeeds(u.pool, 3)
	if len(u.pool.Seeds()) >= PoolNameFrom && u.pool.Name != "" {
		title = u.pool.Name
	}
	return recommend.Row{
		Kind: recommend.RowPool, Key: u.key, Pool: u.pool.ID, Title: title,
		Summary: "Titles like " + b.poolSeeds(u.pool, 3) + ".", Picks: picks,
	}
}

// unused says the standing panel key has stood PanelStale with none of its
// titles watched.
func (b *builder) unused(key string) bool {
	var since time.Time
	for _, at := range b.in.Was[key] {
		if since.IsZero() || at.Before(since) {
			since = at
		}
	}
	cut := b.in.Now.Add(-PanelStale)
	if since.IsZero() || since.After(cut) {
		return false
	}
	for id := range b.in.Was[key] {
		if b.seenAt(id).After(cut) {
			return false
		}
	}
	return true
}

// units are every place a panel could take, with the titles each would
// hold.
func (b *builder) units() []*unit {
	var out []*unit
	for _, p := range b.t().Pools(b.in.Declared.Section, b.kind) {
		seeds := p.Seeds()
		if len(seeds) == 0 {
			continue
		}
		if b.listed != nil {
			out = append(out, b.listedUnits(p, seeds)...)
			continue
		}
		if len(seeds) >= PoolPanelFrom {
			out = append(out, b.poolUnit(p, seeds))
			continue
		}
		out = append(out, b.seedUnits(p, seeds)...)
	}
	return out
}

// poolUnit is a pool's own panel: the neighbours that clear its floor,
// ordered by fit x steadied score.
func (b *builder) poolUnit(p recommend.Pool, seeds []string) *unit {
	u := &unit{key: "pool-" + p.ID, pool: p}
	for _, s := range seeds {
		u.pull = max(u.pull, b.pull(s))
		if at := b.seenAt(s); at.After(u.at) {
			u.at = at
		}
	}
	type scored struct {
		id string
		by float64
	}
	var ns []scored
	for _, c := range b.free() {
		if fit := b.t().Fit(c, p); fit >= p.Floor && fit > 0 {
			ns = append(ns, scored{c, fit * b.t().Score(c).Steadied})
		}
	}
	slices.SortFunc(ns, func(a, c scored) int { return cmp.Or(cmp.Compare(c.by, a.by), cmp.Compare(a.id, c.id)) })
	for _, n := range ns {
		u.ids = append(u.ids, n.id)
	}
	return u
}

func (b *builder) pull(id string) float64 {
	if w, ok := b.t().Weight(id); ok {
		return w.Pull()
	}
	return 0
}

// seedUnits are the panels of a pool's seeds. A title goes to the seed of
// the pool it is most alike, and a seed left with too few neighbours gives
// its titles to the others.
func (b *builder) seedUnits(p recommend.Pool, seeds []string) []*unit {
	type nb struct {
		id   string
		like float64
	}
	free := b.free()
	nbs := map[string][]nb{}
	for _, s := range seeds {
		st, _ := b.t().Title(s)
		for _, c := range free {
			if b.t().Fit(c, p) < p.Floor {
				continue
			}
			like := b.t().Likeness(c, s)
			if like >= Neighbour || slices.Contains(st.Similar, c) {
				nbs[s] = append(nbs[s], nb{c, like})
			}
		}
	}
	active := slices.Clone(seeds)
	mine := map[string][]nb{}
	for {
		mine = map[string][]nb{}
		best := map[string]string{}
		bestLike := map[string]float64{}
		for _, s := range active {
			for _, n := range nbs[s] {
				if cur, ok := best[n.id]; !ok || n.like > bestLike[n.id] || n.like == bestLike[n.id] && b.pull(s) > b.pull(cur) {
					best[n.id], bestLike[n.id] = s, n.like
				}
			}
		}
		for _, s := range active {
			for _, n := range nbs[s] {
				if best[n.id] == s {
					mine[s] = append(mine[s], n)
				}
			}
		}
		keep := slices.DeleteFunc(slices.Clone(active), func(s string) bool {
			need := PanelMinNew
			if b.in.Was["seed-"+s] != nil {
				need = recommend.MinRowPicks
			}
			return len(mine[s]) < need
		})
		if len(keep) == len(active) {
			break
		}
		active = keep
	}
	var out []*unit
	for _, s := range active {
		u := &unit{key: "seed-" + s, pool: p, seed: s, pull: b.pull(s), at: b.seenAt(s)}
		ns := mine[s]
		by := map[string]float64{}
		for _, n := range ns {
			by[n.id] = n.like * b.t().Score(n.id).Steadied
		}
		slices.SortFunc(ns, func(a, c nb) int { return cmp.Or(cmp.Compare(by[c.id], by[a.id]), cmp.Compare(a.id, c.id)) })
		for _, n := range ns {
			u.ids = append(u.ids, n.id)
		}
		out = append(out, u)
	}
	return out
}
