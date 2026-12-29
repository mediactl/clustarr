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
	"math"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// Something different (§5.8), the band with no model. The numbers are
// defaults to tune against what talos's people watch of it.
const (
	// FarSize is the most titles on the row; FarSources the most sources
	// (pools, or lone seeds) a library's row answers; FarPerSource the most
	// candidates handed to the ask for one.
	FarSize      = 12
	FarSources   = 3
	FarPerSource = 30
	// FarMaxSurface is the most surface likeness to any seed of the source
	// a complement may have (§5.8's 0.25): the surface is provider lists,
	// genres, people, franchise and era, the library's own scale, 0 to 1.
	// The harness enforces it; the model cannot waive it.
	FarMaxSurface = 0.25
	// FarMinLikeness is the least whole likeness to the source's nearest
	// seed a complement needs, so it shares something. §5.8 reads this as
	// "ethos likeness 0.3", an overlap of the pool's ethos keywords, but no
	// pool has an ethos until the far ask first names one, and Taste does
	// not give the keyword part alone: the whole likeness, with its surface
	// held at FarMaxSurface, is what is left of it to read.
	FarMinLikeness = 0.12
)

// FarInput is what a library's Something different is formed from.
type FarInput struct {
	Taste   recommend.Taste
	Section string
	Kind    recommend.Kind
	// Taken says a title is on another row of the person's: Top picks, Up
	// next, a panel. Nil for none.
	Taken func(id string) bool
	// Passed says a title is on the person's passed-over list. Nil for none.
	Passed func(id string) bool
}

// Far are the sources Something different is asked about, the heaviest
// first: for each of the person's heaviest pools in the library by the
// lasting pull of its seeds (a pool of one seed, a lone seed, is a source;
// a pool with none is not), at most FarSources that have a complement, and
// for each the FarPerSource titles of the band: candidates the person may be
// recommended, on no other row and not passed over, that are no seed's
// neighbour, whose surface likeness to every seed is at most FarMaxSurface
// and whose likeness to the nearest seed is at least FarMinLikeness. They
// are ordered by that likeness to two places, then the steadied score. A
// title is the candidate of the heaviest source it qualifies for only.
func Far(in FarInput) []recommend.FarSource {
	t := in.Taste
	type heavy struct {
		pool recommend.Pool
		pull float64
	}
	var pools []heavy
	for _, p := range t.Pools(in.Section, in.Kind) {
		seeds := p.Seeds()
		if len(seeds) == 0 {
			continue
		}
		var pull float64
		for _, s := range seeds {
			if w, ok := t.Weight(s); ok {
				pull += max(w.Pull(), 0)
			}
		}
		pools = append(pools, heavy{p, pull})
	}
	slices.SortStableFunc(pools, func(a, b heavy) int {
		return cmp.Or(cmp.Compare(b.pull, a.pull), strings.Compare(a.pool.ID, b.pool.ID))
	})

	cands := t.Candidates(in.Section, in.Kind)
	claimed := map[string]bool{}
	var out []recommend.FarSource
	for _, h := range pools {
		if len(out) == FarSources {
			break
		}
		seeds := h.pool.Seeds()
		type scored struct {
			id   string
			like float64
			by   float64
		}
		var got []scored
		for _, id := range cands {
			if claimed[id] || in.Taken != nil && in.Taken(id) || in.Passed != nil && in.Passed(id) {
				continue
			}
			like, ok := farBand(t, id, h.pool, seeds)
			if !ok {
				continue
			}
			got = append(got, scored{id, math.Round(like*100) / 100, t.Score(id).Steadied})
		}
		slices.SortFunc(got, func(a, b scored) int {
			return cmp.Or(cmp.Compare(b.like, a.like), cmp.Compare(b.by, a.by), strings.Compare(a.id, b.id))
		})
		if len(got) == 0 {
			continue
		}
		src := recommend.FarSource{Key: h.pool.ID, Pool: h.pool.ID, Seeds: seeds}
		for _, g := range got[:min(len(got), FarPerSource)] {
			src.Candidates = append(src.Candidates, g.id)
			claimed[g.id] = true
		}
		out = append(out, src)
	}
	return out
}

// farBand says title id is in the complement band of a pool's seeds and
// gives its likeness to the nearest seed.
func farBand(t recommend.Taste, id string, p recommend.Pool, seeds []string) (float64, bool) {
	if t.RuledOut(id) {
		return 0, false
	}
	if fit := t.Fit(id, p); fit > 0 && fit >= p.Floor {
		return 0, false
	}
	ti, ok := t.Title(id)
	if !ok {
		return 0, false
	}
	var best float64
	for _, s := range seeds {
		if t.Surface(id, s) > FarMaxSurface {
			return 0, false
		}
		if st, ok := t.Title(s); ok && farNeighbour(ti, st) {
			return 0, false
		}
		best = max(best, t.Likeness(id, s))
	}
	return best, best >= FarMinLikeness
}

// farNeighbour is §5.8's second and third tests of a neighbour: a seed's
// similar list holds the title, or they share a franchise or a director.
func farNeighbour(t, seed recommend.Title) bool {
	if slices.Contains(seed.Similar, t.ID) || slices.Contains(t.Similar, seed.ID) {
		return true
	}
	if t.Franchise != "" && t.Franchise == seed.Franchise {
		return true
	}
	for _, d := range t.Directors {
		if slices.ContainsFunc(seed.Directors, func(x string) bool { return strings.EqualFold(x, d) }) {
			return true
		}
	}
	return false
}
