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
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// recent is a title the person finished or rated lately (§5.6): what Up
// next is "for" (liking above 0) or turned away from (a dislike).
type recent struct {
	id string
	at time.Time
	// recency is 1 for a title from the last NextFresh and a half after.
	recency float64
	liking  float64
}

func recencyOf(age time.Duration) float64 {
	if age <= NextFresh {
		return 1
	}
	return 0.5
}

func lastTouch(w recommend.Weighted) time.Time {
	if w.Rated && w.RatedAt.After(w.LastAt) {
		return w.RatedAt
	}
	return w.LastAt
}

func isDislike(w recommend.Weighted) bool {
	return w.Role == recommend.RoleDislike || w.Class == recommend.ClassDisliked || w.Class == recommend.ClassDropped
}

// recents reads the finishes and ratings of the last NextWindow, and never
// fewer than NextAtLeast finishes, up to NextReach old (§5.6). off are the
// films turned off in the last TurnedOffFor.
func (b *builder) recents() (pos, dis []recent, off []string) {
	now := b.in.Now
	var older []recent
	finishes := 0
	for _, w := range b.t().Watched() {
		at := lastTouch(w)
		if at.IsZero() {
			continue
		}
		age := max(now.Sub(at), 0)
		if isDislike(w) {
			if age <= NextWindow {
				dis = append(dis, recent{id: w.ID, at: at, recency: recencyOf(age)})
			}
			if w.Class == recommend.ClassDropped && age <= TurnedOffFor {
				off = append(off, w.ID)
			}
			continue
		}
		r := recent{id: w.ID, at: at, recency: recencyOf(age), liking: NextLiking}
		if w.Role == recommend.RoleSeed {
			r.liking = 1
		}
		switch {
		case age <= NextWindow && (w.Finished || w.Rated):
			pos = append(pos, r)
			if w.Finished {
				finishes++
			}
		case w.Finished && age <= NextReach:
			r.recency = 0.5
			older = append(older, r)
		}
	}
	slices.SortFunc(older, func(a, c recent) int { return c.at.Compare(a.at) })
	for _, r := range older {
		if finishes >= NextAtLeast {
			break
		}
		pos = append(pos, r)
		finishes++
	}
	slices.SortFunc(pos, func(a, c recent) int { return cmp.Or(c.at.Compare(a.at), cmp.Compare(a.id, c.id)) })
	return pos, dis, off
}

type near struct {
	id    string
	score float64
	// from is the recent title it is for, an index into pos.
	from   int
	reason string
}

// upNext forms Up next: what follows, then what is nearest, at most
// NextPerTitle from one recent title, up to the limit (§5.6). It claims the
// titles it holds; nil when it has fewer than MinRowPicks.
func (b *builder) upNext() *recommend.Row {
	now := b.in.Now
	// A title that has stood NextStay unwatched leaves, and stays off for
	// NextRest. It may stand on another row afterwards.
	for id, at := range b.in.Was[NextKey] {
		if now.Sub(at) >= NextStay && slices.Contains(b.candidates, id) {
			b.left[id] = now
		}
	}
	cands := slices.DeleteFunc(b.free(), func(id string) bool { _, rest := b.left[id]; return rest || b.dropped(NextKey, id) })

	pos, dis, off := b.recents()
	for _, r := range pos {
		b.recent = append(b.recent, r.id)
	}
	var out []near
	taken := map[string]bool{}
	per := make([]int, len(pos))

	// What follows: the next film of a franchise whose earlier film they
	// finished and did not dislike, one for each recent title.
	for i, r := range pos {
		rt, ok := b.t().Title(r.id)
		if !ok || rt.Franchise == "" {
			continue
		}
		var best string
		var bestYear int32
		for _, c := range cands {
			ct, ok := b.t().Title(c)
			if !ok || ct.Franchise != rt.Franchise || ct.Year <= rt.Year || taken[c] {
				continue
			}
			if best == "" || ct.Year < bestYear {
				best, bestYear = c, ct.Year
			}
		}
		if best != "" {
			taken[best] = true
			per[i]++
			out = append(out, near{id: best, from: i, reason: "Next after " + b.name(r.id)})
		}
	}
	nfollow := len(out)
	var seasons []near
	if b.kind == recommend.KindSeries {
		seasons = b.newSeasons()
	}

	// What is nearest.
	var nearest []near
	for _, c := range cands {
		if taken[c] {
			continue
		}
		sum, from, top := 0.0, -1, 0.0
		for i, r := range pos {
			term := r.recency * r.liking * b.t().Likeness(c, r.id)
			sum += term
			if term > top {
				from, top = i, term
			}
		}
		if from < 0 {
			continue
		}
		for _, d := range dis {
			sum -= d.recency * b.t().Likeness(c, d.id)
		}
		if sum <= 0 || b.turnedOff(c, off) {
			continue
		}
		nearest = append(nearest, near{id: c, score: sum, from: from, reason: "After " + b.name(pos[from].id)})
	}
	slices.SortFunc(nearest, func(a, c near) int { return cmp.Or(cmp.Compare(c.score, a.score), cmp.Compare(a.id, c.id)) })

	var picks []recommend.Pick
	add := func(n near, capped bool) {
		if len(picks) >= b.limit || b.claimed[n.id] || (capped && n.from >= 0 && per[n.from] >= NextPerTitle) {
			return
		}
		p, ok := b.pick(n.id, n.reason)
		if !ok {
			return
		}
		if capped && n.from >= 0 {
			per[n.from]++
		}
		b.claimed[n.id] = true
		picks = append(picks, p)
	}
	for _, n := range out[:nfollow] {
		add(n, false)
	}
	for _, n := range seasons {
		add(n, false)
	}
	for _, n := range nearest {
		add(n, true)
	}
	if len(picks) < recommend.MinRowPicks {
		for _, p := range picks {
			delete(b.claimed, recommend.TitleID(p.Kind, p.TmdbID))
		}
		return nil
	}
	return &recommend.Row{
		Kind: recommend.RowNext, Key: NextKey, Title: "Up next",
		Summary: "What to watch now, from what you watched lately.",
		Picks:   ranked(picks),
	}
}

// turnedOff says c is of the kind of a film turned off lately.
func (b *builder) turnedOff(c string, off []string) bool {
	for _, d := range off {
		if b.t().Likeness(c, d) >= TurnedOffLikeness {
			return true
		}
	}
	return false
}

// newSeasons are the series the person watched to their last held episode
// that a new season has arrived of since (§5.6, in a series library). The
// signals say so (Entry.NewSeasonAt): every held episode watched up to the
// season that arrived after their latest play. It is news for
// NewSeasonWithin.
func (b *builder) newSeasons() []near {
	now := b.in.Now
	var out []near
	for _, w := range b.t().Watched() {
		if w.NewSeasonAt.IsZero() || now.Sub(w.NewSeasonAt) > NewSeasonWithin || isDislike(w) {
			continue
		}
		ti, ok := b.t().Title(w.ID)
		if !ok || ti.Kind != recommend.KindSeries || !ti.OnServer || ti.Section != b.in.Declared.Section {
			continue
		}
		if !b.claimed[w.ID] {
			out = append(out, near{id: w.ID, from: -1, reason: "A new season of " + ti.Title})
		}
	}
	slices.SortFunc(out, func(a, c near) int { return cmp.Compare(a.id, c.id) })
	return out
}
