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

// Package window is a row's opening candidates (the recommender design,
// 2026-12-16, §5.5, §5.10): the titles the model is shown before it asks
// for anything, each as one line carrying the facts a reason may be built
// from. It reads only a recommend.Taste, so it is a pure function of what
// the person has done and what the library holds.
package window

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// Top picks' window sizes (§5.5, §7.4): 60 lines on an update turn, 120 on a
// rebuild.
const (
	UpdateSize  = 60
	RebuildSize = 120
)

// The quotas of Top picks' window (§5.5), shares of its size: the greatest
// steadied score, the titles most alike to what the person is for, titles
// that fit two pools, new arrivals and the next title of a franchise.
// Whatever a source cannot fill, the score fills.
//
// The alike share is the window's own hold on the person's record: the
// score starts from everyone's rating, and with a thin record the best of
// it are the library's best rated, which resemble nothing the person
// watched. On talos, 2026-12-29, a fifth of the model's picks were titles
// it had to search the library for, and those were the alike ones.
const (
	ShareScore     = 0.35
	ShareAlike     = 0.25
	ShareBetween   = 0.15
	ShareArrival   = 0.15
	ShareFranchise = 0.10
)

// The thresholds §5.5 names.
const (
	// ArrivalDays is how recent a title must be to be an arrival, and the
	// lift it gains in the ordering.
	ArrivalDays = 30
	ArrivalLift = 0.2
	// ArrivalMin is the steadied score an arrival needs for its quota.
	ArrivalMin = 7.0
	// BetweenFit is the fit a title needs to two pools for its quota.
	BetweenFit = 0.30
	// ThinTitles is how few weighted titles leave a person with no pools to
	// read: below it the window is the library's best-rated and newest.
	ThinTitles = 5
)

// Where a window's entry came from; a pick's journal records the first
// source the model saw it in (§6.4).
const (
	SourceScore     = "score"
	SourceAlike     = "alike"
	SourceBetween   = "between"
	SourceArrival   = "arrival"
	SourceFranchise = "franchise"
	SourceThin      = "library"
)

// Entry is one candidate of a window.
type Entry struct {
	ID     string
	Source string
	recommend.Scored
	// Pool is the pool the title fits best, "" for none, at Fit; Second is
	// the next pool, which a between-two-pools title also fits.
	Pool   string
	Fit    float64
	Second string
	// Nearest are the heaviest members of the best pool the title most
	// resembles, by title.
	Nearest []string
}

// Window is a row's opening candidates in the order they are shown.
type Window struct {
	Entries []Entry
	// Thin says the person has too little evidence for pools (§5.5): the
	// prompt is told to favour breadth.
	Thin bool
}

// IDs are the window's titles in order.
func (w Window) IDs() []string {
	out := make([]string, len(w.Entries))
	for i, e := range w.Entries {
		out[i] = e.ID
	}
	return out
}

// Top is Top picks' window for t in section, of kind: size entries, filled
// by quota (§5.5). skip says titles the window leaves out (those another
// row holds, the passed-over titles).
func Top(t recommend.Taste, section string, kind recommend.Kind, size int, skip func(id string) bool) Window {
	if size <= 0 {
		size = UpdateSize
	}
	var cands []string
	for _, id := range t.Candidates(section, kind) {
		// A title is on Top picks only for a reason in the person (the
		// personal collections design, 2026-12-30, §4.1): their record
		// speaks for it or one of their likes does. The library's best
		// rated is no reason.
		if !t.Reasoned(id) {
			continue
		}
		if skip == nil || !skip(id) {
			cands = append(cands, id)
		}
	}
	w := Window{}
	if Thin(t) {
		w.Thin = true
		w.Entries = thin(t, cands, size)
		return w
	}
	pools := t.Pools(section, kind)
	type ranked struct {
		Entry
		ordered float64
		title   recommend.Title
	}
	all := make([]ranked, 0, len(cands))
	now := t.Now()
	for _, id := range cands {
		title, ok := t.Title(id)
		if !ok {
			continue
		}
		e := EntryOf(t, pools, id)
		r := ranked{Entry: e, ordered: e.Steadied, title: title}
		if arrived(title, now) {
			r.ordered += ArrivalLift
		}
		all = append(all, r)
	}
	slices.SortStableFunc(all, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.ordered, a.ordered), strings.Compare(a.ID, b.ID))
	})
	taken := map[string]bool{}
	add := func(r ranked, source string) {
		taken[r.ID] = true
		r.Source = source
		w.Entries = append(w.Entries, r.Entry)
	}
	quota := func(share float64) int { return int(float64(size)*share + 0.5) }

	// The next title of a franchise whose earlier titles they liked.
	liked := likedFranchises(t)
	next := map[string]ranked{}
	for _, r := range all {
		f := r.title.Franchise
		if f == "" || !liked[f] {
			continue
		}
		if cur, ok := next[f]; !ok || r.title.Year < cur.title.Year || (r.title.Year == cur.title.Year && r.ID < cur.ID) {
			next[f] = r
		}
	}
	var fr []ranked
	for _, r := range next {
		fr = append(fr, r)
	}
	slices.SortStableFunc(fr, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.ordered, a.ordered), strings.Compare(a.ID, b.ID))
	})
	for _, r := range fr {
		if n := quota(ShareFranchise); countOf(w, SourceFranchise) >= n {
			break
		}
		add(r, SourceFranchise)
	}
	// Titles that fit two pools at BetweenFit or more.
	for _, r := range all {
		if countOf(w, SourceBetween) >= quota(ShareBetween) {
			break
		}
		if !taken[r.ID] && r.Second != "" && r.Fit >= BetweenFit && secondFit(t, pools, r.ID, r.Second) >= BetweenFit {
			add(r, SourceBetween)
		}
	}
	// New arrivals with a steadied score of 7 or more.
	for _, r := range all {
		if countOf(w, SourceArrival) >= quota(ShareArrival) {
			break
		}
		if !taken[r.ID] && arrived(r.title, now) && r.Steadied >= ArrivalMin {
			add(r, SourceArrival)
		}
	}
	// The titles the person's record speaks for most: the greatest
	// affinity, which is none for a title nothing they watched resembles.
	alike := slices.Clone(all)
	slices.SortStableFunc(alike, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.Affinity, a.Affinity), strings.Compare(a.ID, b.ID))
	})
	for _, r := range alike {
		if countOf(w, SourceAlike) >= quota(ShareAlike) || r.Affinity <= 0 {
			break
		}
		if !taken[r.ID] {
			add(r, SourceAlike)
		}
	}
	// The greatest steadied score fills the rest, so a source that came up
	// short does not leave the window short.
	for _, r := range all {
		if len(w.Entries) >= size {
			break
		}
		if !taken[r.ID] {
			add(r, SourceScore)
		}
	}
	// Score order for the whole window: the reader sees the best first.
	slices.SortStableFunc(w.Entries, func(a, b Entry) int {
		return cmp.Or(cmp.Compare(b.Steadied, a.Steadied), strings.Compare(a.ID, b.ID))
	})
	return w
}

func countOf(w Window, source string) int {
	n := 0
	for _, e := range w.Entries {
		if e.Source == source {
			n++
		}
	}
	return n
}

// arrived says the title was added in the last ArrivalDays.
func arrived(title recommend.Title, now time.Time) bool {
	return !title.AddedAt.IsZero() && now.Sub(title.AddedAt) <= ArrivalDays*24*time.Hour
}

// likedFranchises are the franchises with a loved or liked title watched.
func likedFranchises(t recommend.Taste) map[string]bool {
	out := map[string]bool{}
	for _, w := range t.Watched() {
		if w.Class != recommend.ClassLoved && w.Class != recommend.ClassLiked {
			continue
		}
		if title, ok := t.Title(w.ID); ok && title.Franchise != "" {
			out[title.Franchise] = true
		}
	}
	return out
}

// Thin says the person has too little evidence for pools (§5.5): fewer
// than ThinTitles of the titles they watched tell anything (a weight with a
// confidence). A title only sampled, or a series with a few episodes marked
// as watched, is watched and tells nothing, and a title on their watchlist
// is wanted, not watched: it moves scores but makes no pool.
func Thin(t recommend.Taste) bool {
	n := 0
	for _, w := range t.Watched() {
		if w.Confidence > 0 && w.Class != recommend.ClassWanted {
			n++
		}
	}
	return n < ThinTitles
}

// thin is the window of someone with too little evidence: only titles with
// a reason in the person (cands are those), the ones their record speaks for
// first, taking the alike share, then the rest by steadied score (so by
// everyone's rating steadied by its votes, moved by what evidence there is
// and by the person's declared likes). It was the library's best rated and
// newest, half each: a person with nothing in their record was handed the
// library's top, which is no reason (talos, 2026-12-29).
func thin(t recommend.Taste, cands []string, size int) []Entry {
	type item struct {
		id string
		sc recommend.Scored
	}
	var items []item
	for _, id := range cands {
		if _, ok := t.Title(id); ok {
			items = append(items, item{id, t.Score(id)})
		}
	}
	byAlike := slices.Clone(items)
	slices.SortStableFunc(byAlike, func(a, b item) int {
		return cmp.Or(cmp.Compare(b.sc.Affinity, a.sc.Affinity), strings.Compare(a.id, b.id))
	})
	byScore := slices.Clone(items)
	slices.SortStableFunc(byScore, func(a, b item) int {
		return cmp.Or(cmp.Compare(b.sc.Steadied, a.sc.Steadied), strings.Compare(a.id, b.id))
	})
	var out []Entry
	seen := map[string]bool{}
	add := func(it item) {
		seen[it.id] = true
		out = append(out, Entry{ID: it.id, Source: SourceThin, Scored: it.sc})
	}
	for _, it := range byAlike {
		if len(out) >= int(float64(size)*ShareAlike+0.5) || it.sc.Affinity <= 0 {
			break
		}
		add(it)
	}
	for _, it := range byScore {
		if len(out) >= size {
			break
		}
		if !seen[it.id] {
			add(it)
		}
	}
	return out
}

// EntryOf is a title's score and its best two pools among pools.
func EntryOf(t recommend.Taste, pools []recommend.Pool, id string) Entry {
	e := Entry{ID: id, Scored: t.Score(id)}
	type fit struct {
		pool recommend.Pool
		fit  float64
	}
	var fits []fit
	for _, p := range pools {
		fits = append(fits, fit{p, t.Fit(id, p)})
	}
	slices.SortStableFunc(fits, func(a, b fit) int { return cmp.Compare(b.fit, a.fit) })
	if len(fits) > 0 {
		e.Pool, e.Fit = fits[0].pool.ID, fits[0].fit
		e.Nearest = nearest(t, id, fits[0].pool, 2)
	}
	if len(fits) > 1 {
		e.Second = fits[1].pool.ID
	}
	return e
}

func secondFit(t recommend.Taste, pools []recommend.Pool, id, pool string) float64 {
	for _, p := range pools {
		if p.ID == pool {
			return t.Fit(id, p)
		}
	}
	return 0
}

// nearest are the titles of the pool the title most resembles, seeds
// first, by name and role: "The Matrix (seed)".
func nearest(t recommend.Taste, id string, p recommend.Pool, n int) []string {
	type near struct {
		m recommend.Member
		l float64
	}
	var ms []near
	for _, m := range p.Members {
		if m.Role == recommend.RoleSeed || m.Role == recommend.RoleEdge {
			ms = append(ms, near{m, t.Likeness(id, m.ID)})
		}
	}
	slices.SortStableFunc(ms, func(a, b near) int {
		return cmp.Or(cmp.Compare(b.l, a.l), strings.Compare(a.m.ID, b.m.ID))
	})
	var out []string
	for _, x := range ms {
		if len(out) == n {
			break
		}
		title, ok := t.Title(x.m.ID)
		if !ok {
			continue
		}
		out = append(out, fmt.Sprintf("%s (%s)", title.Title, x.m.Role))
	}
	return out
}

// Line is a candidate's line (§5.10): the facts a reason may be built from.
// note is the last field, which says why the title is here ("new arrival",
// "neighbour"); empty leaves it out.
//
//	m680 · Pulp Fiction (1994) · crime, thriller · 154 min · R · 8.5 · nonlinear, dark comedy, hitman
//	       score 8.4, confidence 0.6 · fits p3 at 0.52, nearest The Matrix (seed), Heat (seed) · neighbour
func Line(title recommend.Title, e Entry, note string) string {
	var b strings.Builder
	b.WriteString(Head(title))
	var facts []string
	if e.Confidence > 0 {
		facts = append(facts, fmt.Sprintf("score %.1f, confidence %.1f", e.Steadied, e.Confidence))
	}
	if e.Pool != "" {
		fit := fmt.Sprintf("fits %s at %.2f", e.Pool, e.Fit)
		if len(e.Nearest) > 0 {
			fit += ", nearest " + strings.Join(e.Nearest, ", ")
		}
		facts = append(facts, fit)
	}
	if note != "" {
		facts = append(facts, note)
	}
	if len(facts) > 0 {
		b.WriteString("\n       " + strings.Join(facts, " · "))
	}
	return b.String()
}

// Head is a candidate line's first line: id, title and year, genres,
// runtime, certification, community rating and a few keywords.
func Head(title recommend.Title) string {
	parts := []string{title.ID, titleYear(title)}
	if len(title.Genres) > 0 {
		parts = append(parts, strings.Join(title.Genres, ", "))
	}
	if title.Runtime > 0 {
		parts = append(parts, fmt.Sprintf("%d min", title.Runtime))
	}
	if title.Certification != "" {
		parts = append(parts, title.Certification)
	}
	if title.Rating > 0 {
		parts = append(parts, fmt.Sprintf("%.1f", title.Rating))
	}
	if kw := title.Keywords; len(kw) > 0 {
		parts = append(parts, strings.Join(kw[:min(len(kw), 4)], ", "))
	}
	return strings.Join(parts, " · ")
}

func titleYear(t recommend.Title) string {
	if t.Year > 0 {
		return fmt.Sprintf("%s (%d)", t.Title, t.Year)
	}
	return t.Title
}

// Note names why an entry is in the window, for Line.
func Note(e Entry) string {
	switch e.Source {
	case SourceBetween:
		return "fits " + e.Pool + " and " + e.Second
	case SourceArrival:
		return "new arrival"
	case SourceFranchise:
		return "next in its franchise"
	}
	return ""
}
