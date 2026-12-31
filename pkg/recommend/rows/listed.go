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
	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
)

// The rows cut from a person's list (the recommendation engine design, section
// 5.7). Up next is formed as Make forms it; Something different is not formed
// here.

// listed is a list by title id.
type listed struct {
	entries []merge.Entry
	at      map[string]int
}

func listedOf(in Input, l list.Record) *listed {
	out := &listed{at: map[string]int{}}
	// Another library's list says nothing of this one.
	if l.Library != in.Declared.Section || l.Kind != in.Declared.Kind {
		return out
	}
	out.entries = l.Entries
	for i, e := range l.Entries {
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
// holds the titles whose largest because is the seed, and a pool's panel
// orders the pool's neighbours, both in the list's order. A pick the list
// holds carries its score and parts. in.Top is claimed as Make claims it; give
// it TopFromList's answer. in.Declared names the library the list is of.
func FromList(in Input, l list.Record) Result { return form(in, listedOf(in, l)) }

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
		reason := ""
		if len(e.Because) > 0 {
			if t, known := in.Taste.Title(e.Because[0].ID); known && t.Title != "" {
				reason = "Like " + t.Title
			}
		}
		if p, known := b.pick(e.ID, reason); known {
			out = append(out, p)
		}
	}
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
		out = append(out, u)
	}
	return out
}
