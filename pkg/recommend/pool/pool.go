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

// Package pool groups the titles a person is for into pools (the
// recommender design, 2026-12-16, §5.3) and says how well a title fits one
// (§5.4). A pool is one person's, of one kind, in one Plex library section.
//
// Form is the grouping: forming at JoinAt, merging at MergeAt, the model's
// pins, and a weekly repair matched to the standing pools by shared members
// so a pool keeps its id. Finish is a group's weight, trend and floor. Both
// read likeness through a function, so the package needs no catalog.
package pool

import (
	"math"
	"slices"
	"sort"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/memory"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

// §5.3 and §5.4's numbers.
const (
	// JoinAt is the fit at which a title joins the pool it fits best.
	JoinAt = 0.35
	// MergeAt is the likeness at which two pools become one.
	MergeAt = 0.45
	// FloorMin is the least a pool's floor is.
	FloorMin = 0.30
	// FurtherSeedAt is the likeness at which a further seed adds to a fit,
	// FurtherSeedBonus what it adds, and FurtherSeedCap how many further
	// seeds count.
	FurtherSeedAt    = 0.4
	FurtherSeedBonus = 0.1
	FurtherSeedCap   = 5
	// DislikePenalty is the part of a dislike's likeness x strength taken
	// off a fit.
	DislikePenalty = 0.5
	// TrendGrowth is how much a pool's mood weight must have grown in
	// TrendWindow to be a trend: by a third, and by at least TrendMinGrowth
	// so a pool that was nothing is not a trend on a whisper.
	TrendGrowth    = 4.0 / 3.0
	TrendWindow    = 30 * 24 * time.Hour
	TrendMinGrowth = 0.5
	// RepairEvery is how often the grouping is done again from nothing.
	RepairEvery = 7 * 24 * time.Hour
)

// Like is §5.2's likeness between two titles by id.
type Like func(a, b string) float64

// Dislike is a title that pushes a fit down, with its strength 0 to 1.
type Dislike struct {
	ID       string
	Strength float64
}

// Item is one title a person is for, as the grouping sees it.
type Item struct {
	ID      string
	Section string
	Kind    recommend.Kind
	// Role and Share are what it counts for in a pool's profile. At
	// forming they are the role it has before any trend lifts it.
	Role  recommend.Role
	Share float64
	// Pull orders the grouping: the heaviest title anchors a pool.
	Pull float64
}

// Standing is a pool of the registry.
type Standing struct {
	ID      string
	Section string
	Kind    recommend.Kind
	Members []string
}

// Group is a pool as the grouping leaves it, before its measures.
type Group struct {
	// ID is the standing pool's id it was matched to; "" for a new pool.
	ID      string
	Section string
	Kind    recommend.Kind
	Members []string
}

// Fit is §5.4's fit of title c to a pool: the joint profile, a bonus for
// further seeds it is alike to, less the dislikes. A member that is c itself
// is left out.
func Fit(c string, members []recommend.Member, like Like, dislikes []Dislike) float64 {
	f, _ := fitParts(c, members, like)
	return f - penalty(c, like, dislikes)
}

// FitPlain is Fit with no dislikes.
func FitPlain(c string, members []recommend.Member, like Like) float64 {
	f, _ := fitParts(c, members, like)
	return f
}

func fitParts(c string, members []recommend.Member, like Like) (float64, int) {
	var num, den float64
	seeds := 0
	for _, m := range members {
		if m.ID == c || m.Share <= 0 {
			continue
		}
		l := like(c, m.ID)
		num += m.Share * l
		den += m.Share
		if m.Role == recommend.RoleSeed && l >= FurtherSeedAt {
			seeds++
		}
	}
	if den == 0 {
		return 0, 0
	}
	f := num / den
	if seeds > 1 {
		f += FurtherSeedBonus * float64(min(seeds-1, FurtherSeedCap))
	}
	return f, seeds
}

func penalty(c string, like Like, dislikes []Dislike) float64 {
	var worst float64
	for _, d := range dislikes {
		if d.ID == c {
			continue
		}
		worst = math.Max(worst, like(c, d.ID)*d.Strength)
	}
	return DislikePenalty * worst
}

type group struct {
	id      string
	section string
	kind    recommend.Kind
	members []recommend.Member
}

func (g *group) has(id string) bool {
	return slices.ContainsFunc(g.members, func(m recommend.Member) bool { return m.ID == id })
}

func (g *group) remove(id string) {
	g.members = slices.DeleteFunc(g.members, func(m recommend.Member) bool { return m.ID == id })
}

// Options are how Form is run.
type Options struct {
	// Repair groups from nothing and matches the result to Standing by
	// shared members; otherwise the standing pools take the new titles by
	// fit and the grouping stands.
	Repair bool
	// Standing is the registry's pools.
	Standing []Standing
	// Pins are the model's regroupings; PinsAfter, when not zero, applies
	// only those made after it (an incremental pass; a repair applies
	// every pin).
	Pins      []memory.Pin
	PinsAfter time.Time
}

type bucket struct {
	section string
	kind    recommend.Kind
}

// Form groups items into pools, per section and kind. The result is in a
// stable order: by section, kind, and the heaviest member's id.
func Form(items []Item, like Like, o Options) []Group {
	by := map[bucket][]Item{}
	for _, it := range items {
		k := bucket{it.Section, it.Kind}
		by[k] = append(by[k], it)
	}
	keys := make([]bucket, 0, len(by))
	for k := range by {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].section != keys[j].section {
			return keys[i].section < keys[j].section
		}
		return keys[i].kind < keys[j].kind
	})
	var out []Group
	for _, k := range keys {
		out = append(out, formBucket(k, by[k], like, o)...)
	}
	return out
}

func formBucket(k bucket, items []Item, like Like, o Options) []Group {
	byID := make(map[string]Item, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	var groups []*group
	placed := map[string]bool{}
	member := func(it Item) recommend.Member {
		return recommend.Member{ID: it.ID, Role: it.Role, Share: it.Share}
	}
	if !o.Repair {
		for _, s := range o.Standing {
			if s.Section != k.section || s.Kind != k.kind {
				continue
			}
			g := &group{id: s.ID, section: k.section, kind: k.kind}
			for _, id := range s.Members {
				if it, ok := byID[id]; ok && !placed[id] {
					g.members = append(g.members, member(it))
					placed[id] = true
				}
			}
			if len(g.members) > 0 {
				groups = append(groups, g)
			}
		}
	}
	order := slices.Clone(items)
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Pull != order[j].Pull {
			return order[i].Pull > order[j].Pull
		}
		return order[i].ID < order[j].ID
	})
	for _, it := range order {
		if placed[it.ID] {
			continue
		}
		best, bestFit := -1, JoinAt
		for i, g := range groups {
			if f := FitPlain(it.ID, g.members, like); f >= bestFit {
				best, bestFit = i, f
			}
		}
		if best >= 0 {
			groups[best].members = append(groups[best].members, member(it))
		} else {
			groups = append(groups, &group{section: k.section, kind: k.kind, members: []recommend.Member{member(it)}})
		}
	}

	pins := pinsToApply(o)
	locked := map[string]bool{}
	for _, p := range pins {
		if p.Op == memory.PinSplit {
			locked[p.Title] = true
		}
	}
	groups = merge(groups, like, locked)
	groups = applyPins(groups, pins, like, byID)

	if o.Repair {
		match(groups, o.Standing, k)
	}
	out := make([]Group, 0, len(groups))
	for _, g := range groups {
		if len(g.members) == 0 {
			continue
		}
		ids := make([]string, len(g.members))
		for i, m := range g.members {
			ids[i] = m.ID
		}
		out = append(out, Group{ID: g.id, Section: g.section, Kind: g.kind, Members: ids})
	}
	sort.SliceStable(out, func(i, j int) bool { return heaviest(out[i], byID) < heaviest(out[j], byID) })
	return out
}

// heaviest is a stable sort key: the id of the group's heaviest member.
func heaviest(g Group, byID map[string]Item) string {
	best, bp := "", math.Inf(-1)
	for _, id := range g.Members {
		if p := byID[id].Pull; p > bp || (p == bp && id < best) {
			best, bp = id, p
		}
	}
	return best
}

func pinsToApply(o Options) []memory.Pin {
	pins := slices.Clone(o.Pins)
	sort.SliceStable(pins, func(i, j int) bool { return pins[i].At.Before(pins[j].At) })
	if o.Repair || o.PinsAfter.IsZero() {
		return pins
	}
	return slices.DeleteFunc(pins, func(p memory.Pin) bool { return !p.At.After(o.PinsAfter) })
}

// groupLike is two groups' likeness: the mean likeness between their
// members, each counted by its share.
func groupLike(a, b *group, like Like) float64 {
	var num, den float64
	for _, x := range a.members {
		for _, y := range b.members {
			w := math.Max(x.Share, 0.05) * math.Max(y.Share, 0.05)
			num += w * like(x.ID, y.ID)
			den += w
		}
	}
	if den == 0 {
		return 0
	}
	return num / den
}

// merge joins the pairs of groups alike at MergeAt, the most alike first,
// until none are. A group holding a split title is never merged. The
// likeness of each pair is kept, and only a merged group's row is worked
// out again.
func merge(groups []*group, like Like, locked map[string]bool) []*group {
	n := len(groups)
	if n < 2 {
		return groups
	}
	alive := make([]bool, n)
	lock := make([]bool, n)
	for i, g := range groups {
		alive[i] = true
		for _, m := range g.members {
			if locked[m.ID] {
				lock[i] = true
			}
		}
	}
	sim := make([][]float64, n)
	for i := range sim {
		sim[i] = make([]float64, n)
	}
	for i := range n {
		if lock[i] {
			continue
		}
		for j := i + 1; j < n; j++ {
			if !lock[j] {
				l := groupLike(groups[i], groups[j], like)
				sim[i][j], sim[j][i] = l, l
			}
		}
	}
	for {
		bi, bj, bl := -1, -1, MergeAt
		for i := range n {
			if !alive[i] || lock[i] {
				continue
			}
			for j := i + 1; j < n; j++ {
				if alive[j] && !lock[j] && sim[i][j] >= bl {
					bi, bj, bl = i, j, sim[i][j]
				}
			}
		}
		if bi < 0 {
			break
		}
		a, b := bi, bj
		ga, gb := groups[a], groups[b]
		if len(gb.members) > len(ga.members) || (len(gb.members) == len(ga.members) && ga.id == "" && gb.id != "") {
			a, b = b, a
			ga, gb = gb, ga
		}
		ga.members = append(ga.members, gb.members...)
		alive[b] = false
		for k := range n {
			if k != a && alive[k] && !lock[k] {
				l := groupLike(ga, groups[k], like)
				sim[a][k], sim[k][a] = l, l
			}
		}
	}
	out := groups[:0:0]
	for i, g := range groups {
		if alive[i] {
			out = append(out, g)
		}
	}
	return out
}

// applyPins makes the model's regroupings (§5.3).
func applyPins(groups []*group, pins []memory.Pin, like Like, byID map[string]Item) []*group {
	find := func(id string) *group {
		for _, g := range groups {
			if g.has(id) {
				return g
			}
		}
		return nil
	}
	for _, p := range pins {
		src := find(p.Title)
		if src == nil {
			continue
		}
		switch p.Op {
		case memory.PinMove:
			var dst *group
			if g := find(p.To); g != nil {
				dst = g
			} else {
				for _, g := range groups {
					if g.id != "" && g.id == p.To {
						dst = g
					}
				}
			}
			if dst == nil || dst == src {
				continue
			}
			for _, m := range src.members {
				if m.ID == p.Title {
					dst.members = append(dst.members, m)
				}
			}
			src.remove(p.Title)
		case memory.PinSplit:
			if len(src.members) < 2 {
				continue
			}
			ng := &group{section: src.section, kind: src.kind}
			for _, m := range src.members {
				if m.ID == p.Title || like(m.ID, p.Title) >= MergeAt {
					ng.members = append(ng.members, m)
				}
			}
			if len(ng.members) == len(src.members) {
				continue
			}
			for _, m := range ng.members {
				src.remove(m.ID)
			}
			groups = append(groups, ng)
		case memory.PinMerge:
			dst := find(p.To)
			if dst == nil || dst == src {
				continue
			}
			if len(dst.members) > len(src.members) {
				src, dst = dst, src
			}
			src.members = append(src.members, dst.members...)
			dst.members = nil
		}
		groups = slices.DeleteFunc(groups, func(g *group) bool { return len(g.members) == 0 })
	}
	return groups
}

// match gives each group the id of the standing pool it shares most members
// with, a standing pool going to one group only.
func match(groups []*group, standing []Standing, k bucket) {
	type cand struct {
		g      int
		s      int
		shared int
	}
	var cs []cand
	for gi, g := range groups {
		for si, s := range standing {
			if s.Section != k.section || s.Kind != k.kind {
				continue
			}
			n := 0
			for _, m := range g.members {
				if slices.Contains(s.Members, m.ID) {
					n++
				}
			}
			if n > 0 {
				cs = append(cs, cand{gi, si, n})
			}
		}
	}
	sort.SliceStable(cs, func(i, j int) bool {
		if cs[i].shared != cs[j].shared {
			return cs[i].shared > cs[j].shared
		}
		return standing[cs[i].s].ID < standing[cs[j].s].ID
	})
	usedG, usedS := map[int]bool{}, map[int]bool{}
	for _, c := range cs {
		if usedG[c.g] || usedS[c.s] {
			continue
		}
		usedG[c.g], usedS[c.s] = true, true
		groups[c.g].id = standing[c.s].ID
	}
}

// Inputs are what Finish needs of the weighted titles.
type Inputs struct {
	// Weight is a title's final weighted record.
	Weight func(id string) (recommend.Weighted, bool)
	// ThenMoodPull is the title's mood pull TrendWindow ago: the signals
	// worked out with the clock set back; 0 for a title not yet watched.
	ThenMoodPull func(id string) float64
	Like         Like
}

// Finish measures a group: each member's role, share and likeness to the
// others, the pool's weight on both clocks, its trend and its floor.
func Finish(g Group, id string, in Inputs) recommend.Pool {
	p := recommend.Pool{ID: id, Section: g.Section, Kind: g.Kind}
	type row struct {
		m recommend.Member
		w recommend.Weighted
	}
	var rows []row
	for _, mid := range g.Members {
		w, ok := in.Weight(mid)
		if !ok {
			continue
		}
		share := taste.Share(w)
		rows = append(rows, row{m: recommend.Member{ID: mid, Role: w.Role, Share: share}, w: w})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].w.Pull() != rows[j].w.Pull() {
			return rows[i].w.Pull() > rows[j].w.Pull()
		}
		return rows[i].m.ID < rows[j].m.ID
	})
	var moodThen float64
	n := len(rows)
	for i := range rows {
		var sum float64
		for j := range rows {
			if i != j {
				sum += in.Like(rows[i].m.ID, rows[j].m.ID)
			}
		}
		mean := 0.0
		if n > 1 {
			mean = sum / float64(n-1)
		}
		rows[i].m.Likeness = mean
		f := 0.5 + 0.5*mean
		p.Weight += rows[i].w.Pull() * f
		p.MoodWeight += rows[i].w.MoodPull() * f
		if in.ThenMoodPull != nil {
			moodThen += in.ThenMoodPull(rows[i].m.ID) * f
		}
		p.Members = append(p.Members, rows[i].m)
	}
	p.Trend = p.MoodWeight-moodThen >= TrendMinGrowth && p.MoodWeight >= moodThen*TrendGrowth
	p.Floor = Floor(p, in.Like)
	return p
}

// Floor is the fit a neighbour must reach: the mean fit of the pool's edge
// titles, at least FloorMin.
func Floor(p recommend.Pool, like Like) float64 {
	var sum float64
	var n int
	for _, m := range p.Members {
		if m.Role != recommend.RoleEdge {
			continue
		}
		sum += FitPlain(m.ID, p.Members, like)
		n++
	}
	if n == 0 {
		return FloorMin
	}
	return math.Max(FloorMin, sum/float64(n))
}
