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

// Package likeness is how alike two titles are, from 0 to 1 (the
// recommender design, 2026-12-16, §5.2), worked out from what the catalog
// holds with no model.
//
// An Index interns every keyword, genre and person to an integer once and
// keeps each title's terms as sorted slices, so a pair is a few merges.
// Pairs are cached up to a bound, and a Subset answers "which of these
// titles can be alike to this one" through inverted lists, so a score need
// not compare a candidate with everything the person watched.
package likeness

import (
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// The shares of §5.2, in one place. The keywords are the theme side; the
// rest are the surface.
const (
	ShareKeywords  = 0.35
	ShareLists     = 0.20
	ShareGenres    = 0.15
	SharePeople    = 0.15
	ShareFranchise = 0.10
	ShareEra       = 0.05
	// ShareSurface is what the surface measure's parts add to.
	ShareSurface = ShareLists + ShareGenres + SharePeople + ShareFranchise + ShareEra
)

// Inside the people part: the same director or creator counts most, then
// shared leading cast, three of them counting in full.
const (
	PeopleDirector = 0.6
	PeopleCast     = 0.4
	CastFull       = 3
)

// Inside the era, language and length part.
const (
	EraPart      = 0.4
	LanguagePart = 0.3
	RuntimePart  = 0.3
	// EraSpan is the years at which two titles stop being alike in era,
	// and RuntimeSpan the minutes at which they stop in length.
	EraSpan     = 50.0
	RuntimeSpan = 90.0
)

// ListOverlapCap keeps the overlap of two provider lists under a direct
// mention: where neither lists the other, their lists' overlap counts for
// at most this much of the lists' share.
const ListOverlapCap = 0.8

// PairCacheMax bounds the pairs an Index remembers.
const PairCacheMax = 400_000

type doc struct {
	id        string
	kw        []int32 // sorted keyword tokens
	kwNorm    float64
	genres    []int32
	directors []int32
	cast      []int32
	similar   []int32 // sorted title tokens
	self      int32
	franchise int32 // -1 for none
	lang      int32 // -1 for none
	year      int32
	runtime   int32
}

type pair struct{ like, surface float64 }

// Index measures likeness between the titles it was built from.
type Index struct {
	docs []doc
	byID map[string]int32
	idf  []float64 // by keyword token

	mu    sync.Mutex
	cache map[uint64]pair
}

type interner struct{ m map[string]int32 }

func newInterner() *interner { return &interner{m: map[string]int32{}} }

func (n *interner) id(s string) int32 {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return -1
	}
	if v, ok := n.m[s]; ok {
		return v
	}
	v := int32(len(n.m))
	n.m[s] = v
	return v
}

func (n *interner) ids(in []string) []int32 {
	out := make([]int32, 0, len(in))
	for _, s := range in {
		if v := n.id(s); v >= 0 {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// New builds an Index over titles. A title with no ID is skipped; where an
// ID repeats the last one wins.
func New(titles []recommend.Title) *Index {
	ix := &Index{byID: make(map[string]int32, len(titles)), cache: map[uint64]pair{}}
	kw, gen, ppl, tit, fr, lang := newInterner(), newInterner(), newInterner(), newInterner(), newInterner(), newInterner()
	df := map[int32]int{}
	for _, t := range titles {
		if t.ID == "" {
			continue
		}
		d := doc{
			id:        t.ID,
			kw:        kw.ids(t.Keywords),
			genres:    gen.ids(t.Genres),
			directors: ppl.ids(t.Directors),
			cast:      ppl.ids(t.Cast),
			similar:   tit.ids(t.Similar),
			self:      tit.id(t.ID),
			franchise: fr.id(t.Franchise),
			lang:      lang.id(t.Language),
			year:      t.Year,
			runtime:   t.Runtime,
		}
		if i, ok := ix.byID[t.ID]; ok {
			ix.docs[i] = d
			continue
		}
		ix.byID[t.ID] = int32(len(ix.docs))
		ix.docs = append(ix.docs, d)
	}
	for _, d := range ix.docs {
		for _, k := range d.kw {
			df[k]++
		}
	}
	ix.idf = make([]float64, len(kw.m))
	n := float64(len(ix.docs))
	for k, c := range df {
		ix.idf[k] = math.Log(1 + n/float64(c))
	}
	for i := range ix.docs {
		var s float64
		for _, k := range ix.docs[i].kw {
			s += ix.idf[k] * ix.idf[k]
		}
		ix.docs[i].kwNorm = math.Sqrt(s)
	}
	return ix
}

// Len is how many titles the index holds.
func (ix *Index) Len() int { return len(ix.docs) }

// Known says the index holds the title.
func (ix *Index) Known(id string) bool { _, ok := ix.byID[id]; return ok }

// Likeness is §5.2's measure, 0 to 1; 0 where either title is unknown, 1
// for a title and itself.
func (ix *Index) Likeness(a, b string) float64 {
	l, _ := ix.measure(a, b)
	return l
}

// Surface is the measure without the keywords, renormalised to 0 to 1: a
// nearest neighbour is alike on the surface, a complement is not.
func (ix *Index) Surface(a, b string) float64 {
	_, s := ix.measure(a, b)
	return s
}

func (ix *Index) measure(a, b string) (float64, float64) {
	if a == b {
		if _, ok := ix.byID[a]; ok {
			return 1, 1
		}
		return 0, 0
	}
	ia, oka := ix.byID[a]
	ib, okb := ix.byID[b]
	if !oka || !okb {
		return 0, 0
	}
	return ix.pair(ia, ib)
}

func (ix *Index) pair(ia, ib int32) (float64, float64) {
	if ia > ib {
		ia, ib = ib, ia
	}
	key := uint64(ia)<<32 | uint64(ib)
	ix.mu.Lock()
	p, ok := ix.cache[key]
	ix.mu.Unlock()
	if ok {
		return p.like, p.surface
	}
	l, s := ix.compute(&ix.docs[ia], &ix.docs[ib])
	ix.mu.Lock()
	if len(ix.cache) < PairCacheMax {
		ix.cache[key] = pair{l, s}
	}
	ix.mu.Unlock()
	return l, s
}

func (ix *Index) compute(a, b *doc) (like, surface float64) {
	kw := ix.keywords(a, b)
	sum := ShareLists*lists(a, b) +
		ShareGenres*jaccard(a.genres, b.genres) +
		SharePeople*people(a, b) +
		ShareEra*era(a, b)
	if a.franchise >= 0 && a.franchise == b.franchise {
		sum += ShareFranchise
	}
	return clamp(ShareKeywords*kw + sum), clamp(sum / ShareSurface)
}

// keywords is the idf-weighted cosine of the two keyword sets: a rare
// keyword in common counts for more than a common one.
func (ix *Index) keywords(a, b *doc) float64 {
	if a.kwNorm == 0 || b.kwNorm == 0 {
		return 0
	}
	var dot float64
	i, j := 0, 0
	for i < len(a.kw) && j < len(b.kw) {
		switch {
		case a.kw[i] == b.kw[j]:
			w := ix.idf[a.kw[i]]
			dot += w * w
			i++
			j++
		case a.kw[i] < b.kw[j]:
			i++
		default:
			j++
		}
	}
	return dot / (a.kwNorm * b.kwNorm)
}

// lists is 1 where one title lists the other as similar; failing that, how
// far their lists overlap, under ListOverlapCap.
func lists(a, b *doc) float64 {
	if _, ok := slices.BinarySearch(a.similar, b.self); ok {
		return 1
	}
	if _, ok := slices.BinarySearch(b.similar, a.self); ok {
		return 1
	}
	if len(a.similar) == 0 || len(b.similar) == 0 {
		return 0
	}
	n := intersect(a.similar, b.similar)
	if n == 0 {
		return 0
	}
	return ListOverlapCap * float64(n) / math.Sqrt(float64(len(a.similar))*float64(len(b.similar)))
}

func people(a, b *doc) float64 {
	var p float64
	if intersect(a.directors, b.directors) > 0 {
		p += PeopleDirector
	}
	// A director who is also in the other's leading cast counts as cast.
	shared := intersect(a.cast, b.cast) + intersect(a.directors, b.cast) + intersect(a.cast, b.directors)
	p += PeopleCast * math.Min(1, float64(shared)/CastFull)
	return math.Min(1, p)
}

func era(a, b *doc) float64 {
	var e float64
	if a.year > 0 && b.year > 0 {
		e += EraPart * math.Max(0, 1-math.Abs(float64(a.year-b.year))/EraSpan)
	}
	if a.lang >= 0 && a.lang == b.lang {
		e += LanguagePart
	}
	if a.runtime > 0 && b.runtime > 0 {
		e += RuntimePart * math.Max(0, 1-math.Abs(float64(a.runtime-b.runtime))/RuntimeSpan)
	}
	return e
}

func intersect(a, b []int32) int {
	n, i, j := 0, 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			n++
			i++
			j++
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return n
}

func jaccard(a, b []int32) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	n := intersect(a, b)
	return float64(n) / float64(len(a)+len(b)-n)
}

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// Subset answers, for a title, which members of a fixed set share something
// with it that could make them alike: a keyword, a person, a franchise, a
// provider list entry or a mention of one by the other. A pair that shares
// none of these scores under §5.2's 0.2 bar on genre and era alone, so a
// score that reads only likenesses of 0.2 or more can look at Related
// instead of the whole set.
type Subset struct {
	ix      *Index
	members []string
	pos     []int32 // doc index of each member
	kw      map[int32][]int32
	ppl     map[int32][]int32
	fr      map[int32][]int32
	simPost map[int32][]int32 // list entry -> positions that list it
	selfPos map[int32]int32   // title token -> position
}

// Subset indexes ids, which must be known to the index; unknown ids are
// skipped.
func (ix *Index) Subset(ids []string) *Subset {
	s := &Subset{
		ix: ix, kw: map[int32][]int32{}, ppl: map[int32][]int32{}, fr: map[int32][]int32{},
		simPost: map[int32][]int32{}, selfPos: map[int32]int32{},
	}
	for _, id := range ids {
		di, ok := ix.byID[id]
		if !ok {
			continue
		}
		p := int32(len(s.members))
		s.members = append(s.members, id)
		s.pos = append(s.pos, di)
		d := &ix.docs[di]
		for _, k := range d.kw {
			s.kw[k] = append(s.kw[k], p)
		}
		for _, k := range d.directors {
			s.ppl[k] = append(s.ppl[k], p)
		}
		for _, k := range d.cast {
			s.ppl[k] = append(s.ppl[k], p)
		}
		if d.franchise >= 0 {
			s.fr[d.franchise] = append(s.fr[d.franchise], p)
		}
		for _, e := range d.similar {
			s.simPost[e] = append(s.simPost[e], p)
		}
		s.selfPos[d.self] = p
	}
	return s
}

// Related are the members that share a term with id, itself left out, each
// once, in the set's order.
func (s *Subset) Related(id string) []string {
	di, ok := s.ix.byID[id]
	if !ok {
		return nil
	}
	d := &s.ix.docs[di]
	seen := make(map[int32]struct{}, 64)
	add := func(ps []int32) {
		for _, p := range ps {
			seen[p] = struct{}{}
		}
	}
	for _, k := range d.kw {
		add(s.kw[k])
	}
	for _, k := range d.directors {
		add(s.ppl[k])
	}
	for _, k := range d.cast {
		add(s.ppl[k])
	}
	if d.franchise >= 0 {
		add(s.fr[d.franchise])
	}
	for _, e := range d.similar {
		add(s.simPost[e])
		if p, ok := s.selfPos[e]; ok {
			seen[p] = struct{}{}
		}
	}
	add(s.simPost[d.self])
	out := make([]int32, 0, len(seen))
	for p := range seen {
		if s.members[p] != id {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	ids := make([]string, len(out))
	for i, p := range out {
		ids[i] = s.members[p]
	}
	return ids
}
