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

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/packet"
)

// The rows cut from a person's list (the recommendation engine design, section
// 5.7). Up next is formed as Make forms it; Something different is not formed
// here.

// listed is a list by title id, its head as the model's standing answer
// orders it.
type listed struct {
	entries []merge.Entry
	at      map[string]int
	marks   map[string]packet.Mark
	// off are the titles the standing answer dropped from the list.
	off map[string]bool
}

// mark gives a pick what the standing answer did to it: the model's reason
// where it wrote one, the places it moved, and the turn as its source.
func (l *listed) mark(picks []recommend.Pick) {
	for i := range picks {
		m, ok := l.marks[recommend.TitleID(picks[i].Kind, picks[i].TmdbID)]
		if !ok {
			continue
		}
		if m.Reason != "" {
			picks[i].Reason = m.Reason
		}
		picks[i].Moved, picks[i].Source = m.Moved, SourceTurn
	}
}

func listedOf(in Input, l list.Record) *listed {
	out := &listed{at: map[string]int{}}
	// Another library's list says nothing of this one.
	if l.Library != in.Declared.Section || l.Kind != in.Declared.Kind {
		return out
	}
	out.entries = l.Entries
	if in.Answer != nil {
		out.entries, out.marks = packet.Apply(l.Entries, in.Answer, func(id string) string {
			t, _ := in.Taste.Title(id)
			return t.Franchise
		})
		out.off = map[string]bool{}
		for _, e := range l.Entries {
			out.off[e.ID] = true
		}
		for _, e := range out.entries {
			delete(out.off, e.ID)
		}
	}
	for i, e := range out.entries {
		out.at[e.ID] = i
	}
	return out
}

// score gives a pick what the list kept of it.
func (l *listed) score(p *recommend.Pick) {
	if i, ok := l.at[recommend.TitleID(p.Kind, p.TmdbID)]; ok {
		parts := recommend.Parts(l.entries[i].Parts)
		p.Score, p.Parts = l.entries[i].Score, &parts
	}
}

// FromList is Make with the panels cut from the person's list: a seed's panel
// holds the titles whose largest because is the seed, filled where those are
// too few for a panel (seedTiers), and a pool's panel orders the pool's
// neighbours, both in the list's order. A pick the list
// holds carries its score and parts. in.Top is claimed as Make claims it; give
// it TopFromList's answer. in.Declared names the library the list is of.
func FromList(in Input, l list.Record) Result {
	listed := listedOf(in, l)
	res := form(in, listed)
	// Up next's reasons say what a title follows, and are no one's to change.
	for i := range res.Rows {
		if res.Rows[i].Key != NextKey {
			listed.mark(res.Rows[i].Picks)
		}
	}
	res.Source = l.Source
	return res
}

// TopFromList is Top picks: the head of the list, up to the declared limit.
// It leaves out what is no longer a candidate or was passed over, and a title
// with nothing of the person in it: every pick has a reason in the person (the
// personal collections design, section 4.1), which is a because or
// Taste.Reasoned. A pick's reason names the largest because.
func TopFromList(in Input, l list.Record) []recommend.Pick {
	b := newBuilder(in, listedOf(in, l))
	var out []recommend.Pick
	ok := map[string]bool{}
	for _, id := range b.candidates {
		ok[id] = true
	}
	for _, e := range b.listed.entries {
		if len(out) == b.limit {
			break
		}
		if !ok[e.ID] || len(e.Because) == 0 && !in.Taste.Reasoned(e.ID) {
			continue
		}
		var because []string
		if len(e.Because) > 0 {
			if t, known := in.Taste.Title(e.Because[0].ID); known {
				because = []string{t.Title}
			}
		}
		if p, known := b.pick(e.ID, packet.Template(because)); known {
			out = append(out, p)
		}
	}
	b.listed.mark(out)
	return ranked(out)
}

// listedUnits are a pool's places for a panel, filled from the list.
func (b *builder) listedUnits(p recommend.Pool, seeds []string) []*unit {
	free := map[string]bool{}
	for _, id := range b.free() {
		free[id] = true
	}
	if len(seeds) >= PoolPanelFrom {
		u := &unit{key: "pool-" + p.ID, pool: p}
		for _, s := range seeds {
			u.pull = max(u.pull, b.pull(s))
			if at := b.seenAt(s); at.After(u.at) {
				u.at = at
			}
		}
		for _, e := range b.listed.entries {
			if !free[e.ID] {
				continue
			}
			if fit := b.t().Fit(e.ID, p); fit >= p.Floor && fit > 0 {
				u.ids = append(u.ids, e.ID)
			}
		}
		return []*unit{u}
	}
	var out []*unit
	for _, s := range seeds {
		u := &unit{key: "seed-" + s, pool: p, seed: s, pull: b.pull(s), at: b.seenAt(s)}
		for _, e := range b.listed.entries {
			if free[e.ID] && len(e.Because) > 0 && e.Because[0].ID == s {
				u.ids = append(u.ids, e.ID)
			}
		}
		u.more = b.seedTiers(p, s, free)
		out = append(out, u)
	}
	return out
}

// seedTiers are what fills a seed's panel, in turn, when too few titles have
// the seed as their largest because: the seed's own neighbours in the
// library's model (in.Beside, PanelSize of them at most, in the list or not,
// less what the standing answer dropped), then those of the list that name it
// at all, then those of the list alike it as a panel formed with no list takes
// them. The last two are in the list's order.
func (b *builder) seedTiers(p recommend.Pool, seed string, free map[string]bool) [][]string {
	st, _ := b.t().Title(seed)
	var near, named, alike []string
	if b.in.Beside != nil {
		for _, id := range b.in.Beside(seed) {
			if len(near) == PanelSize {
				break
			}
			if free[id] && !b.listed.off[id] && !b.dropped("seed-"+seed, id) {
				near = append(near, id)
			}
		}
	}
	for _, e := range b.listed.entries {
		if !free[e.ID] {
			continue
		}
		if slices.ContainsFunc(e.Because, func(x merge.Because) bool { return x.ID == seed }) {
			named = append(named, e.ID)
		}
		if b.t().Fit(e.ID, p) >= p.Floor && (b.t().Likeness(e.ID, seed) >= Neighbour || slices.Contains(st.Similar, e.ID)) {
			alike = append(alike, e.ID)
		}
	}
	return [][]string{near, named, alike}
}
