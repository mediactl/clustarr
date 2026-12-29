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
//
// The shares add up to a raw measure that a library squeezes into its low
// end: on talos, 2026-12-29, two films a person would call alike with no
// second thought (two of one director's, two art-house horrors) read 0.11
// to 0.17, under every bar the design sets, and the likeliest neighbour of a
// film read 0.39. So the raw measure is read against the library's own
// pairs (calibrate): what the Index answers says how unusual a resemblance
// is among the titles it holds, the same for films and for series, and the
// design's bars (0.2 to count, 0.35 to join a pool) mean what they say.
package likeness

import (
	"math"
	"slices"
	"sort"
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

// Inside the people part: the same director or creator is the whole of it
// (two films of one director are alike in whatever else they differ), and
// failing that the shared leading cast, three of them counting PeopleCast.
const (
	PeopleDirector = 1.0
	PeopleCast     = 0.4
	CastFull       = 3
)

// KeywordFull is the keyword cosine at which the theme side counts in full.
// Two titles tagged by different hands seldom share more than a third of
// their weighted keywords however alike they are; read plainly, the theme
// side added 0.04 of its 0.35 to a film's likeliest neighbour.
const KeywordFull = 0.3

// GenreSmooth is added under the genres' part so that one common genre
// shared and nothing else ("both are dramas") is little, where two rare
// genres shared are much: the part is the idf of the genres in common over
// the idf of all of them plus this.
const GenreSmooth = 3.0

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

// How the raw measure is read against the library (calibrate). A raw value
// at each of CalQuantiles of the library's pairs of one kind becomes the
// CalValues beside it, straight lines between: half of all pairs are alike
// under 0.02, nine in ten under 0.1, one in a hundred reaches 0.3 and one
// in a thousand 0.5. Fewer than CalibrateMin titles of a kind are too few
// to read a scale from, and the raw measure stands.
var (
	CalQuantiles = [...]float64{0.5, 0.9, 0.99, 0.999}
	CalValues    = [...]float64{0.02, 0.10, 0.30, 0.50}
)

const (
	CalibrateMin   = 200
	CalibratePairs = 40_000
)

// The kinds of pair a scale is kept for.
const (
	pairOther = iota // a title of neither kind: the raw measure
	pairMovies
	pairSeries
	pairCross
	pairKinds
)

// scale is a rising line through points, from (0, 0) to (1, 1).
type scale struct{ xs, ys []float64 }

// at reads v on the scale; a nil scale is the raw measure.
func (s *scale) at(v float64) float64 {
	if s == nil || len(s.xs) < 2 {
		return v
	}
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	i := sort.SearchFloat64s(s.xs, v)
	if i <= 0 {
		return s.ys[0]
	}
	if i >= len(s.xs) {
		return s.ys[len(s.ys)-1]
	}
	x0, x1 := s.xs[i-1], s.xs[i]
	if x1 <= x0 {
		return s.ys[i]
	}
	return s.ys[i-1] + (s.ys[i]-s.ys[i-1])*(v-x0)/(x1-x0)
}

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
	kind      int8 // pairMovies, pairSeries or pairOther
}

type pair struct{ like, surface float64 }

// Index measures likeness between the titles it was built from.
type Index struct {
	docs []doc
	byID map[string]int32
	idf  []float64 // by keyword token
	gidf []float64 // by genre token

	// like and surface are the scales the raw measures are read on, by
	// kind of pair; nil is the raw measure.
	like, surface [pairKinds]*scale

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
		switch t.Kind {
		case recommend.KindMovie:
			d.kind = pairMovies
		case recommend.KindSeries:
			d.kind = pairSeries
		}
		if i, ok := ix.byID[t.ID]; ok {
			ix.docs[i] = d
			continue
		}
		ix.byID[t.ID] = int32(len(ix.docs))
		ix.docs = append(ix.docs, d)
	}
	gdf := map[int32]int{}
	for _, d := range ix.docs {
		for _, k := range d.kw {
			df[k]++
		}
		for _, g := range d.genres {
			gdf[g]++
		}
	}
	ix.idf = make([]float64, len(kw.m))
	n := float64(len(ix.docs))
	for k, c := range df {
		ix.idf[k] = math.Log(1 + n/float64(c))
	}
	ix.gidf = make([]float64, len(gen.m))
	for g, c := range gdf {
		ix.gidf[g] = math.Log(1 + n/float64(c))
	}
	for i := range ix.docs {
		var s float64
		for _, k := range ix.docs[i].kw {
			s += ix.idf[k] * ix.idf[k]
		}
		ix.docs[i].kwNorm = math.Sqrt(s)
	}
	ix.calibrate()
	return ix
}

// calibrate reads the library's own pairs to find what the raw measure is
// worth: for each kind of pair it measures CalibratePairs of them, chosen
// the same way whatever order the titles came in, and keeps the raw values
// at CalQuantiles as the scale's points.
func (ix *Index) calibrate() {
	byKind := map[int8][]int32{}
	order := make([]int32, len(ix.docs))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortFunc(order, func(a, b int32) int { return strings.Compare(ix.docs[a].id, ix.docs[b].id) })
	for _, i := range order {
		if k := ix.docs[i].kind; k != pairOther {
			byKind[k] = append(byKind[k], i)
		}
	}
	movies, series := byKind[pairMovies], byKind[pairSeries]
	ix.scaleOf(pairMovies, movies, movies)
	ix.scaleOf(pairSeries, series, series)
	ix.scaleOf(pairCross, movies, series)
}

// scaleOf sets the scales of one kind of pair from pairs of as and bs.
func (ix *Index) scaleOf(kind int, as, bs []int32) {
	if len(as) < CalibrateMin || len(bs) < CalibrateMin {
		return
	}
	likes := make([]float64, 0, CalibratePairs)
	surfaces := make([]float64, 0, CalibratePairs)
	// A fixed linear congruential sequence: the same titles give the same
	// scale on every build.
	state := uint64(0x9E3779B97F4A7C15)
	next := func(n int) int {
		state = state*6364136223846793005 + 1442695040888963407
		return int((state >> 33) % uint64(n))
	}
	for len(likes) < CalibratePairs {
		a, b := as[next(len(as))], bs[next(len(bs))]
		if a == b {
			continue
		}
		l, s := ix.compute(&ix.docs[a], &ix.docs[b])
		likes = append(likes, l)
		surfaces = append(surfaces, s)
	}
	ix.like[kind] = scaleFrom(likes)
	ix.surface[kind] = scaleFrom(surfaces)
}

// scaleFrom is the scale whose points are the sorted values' CalQuantiles.
func scaleFrom(vs []float64) *scale {
	slices.Sort(vs)
	s := &scale{xs: []float64{0}, ys: []float64{0}}
	for i, q := range CalQuantiles {
		x := vs[min(len(vs)-1, int(q*float64(len(vs))))]
		// A value many pairs share (a library half of whose pairs read the
		// same) cannot be two points.
		if x <= s.xs[len(s.xs)-1] || x >= 1 {
			continue
		}
		s.xs = append(s.xs, x)
		s.ys = append(s.ys, CalValues[i])
	}
	s.xs = append(s.xs, 1)
	s.ys = append(s.ys, 1)
	return s
}

// pairKind is the kind of pair two documents make.
func pairKind(a, b *doc) int {
	switch {
	case a.kind == pairOther || b.kind == pairOther:
		return pairOther
	case a.kind != b.kind:
		return pairCross
	}
	return int(a.kind)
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
	k := pairKind(&ix.docs[ia], &ix.docs[ib])
	l, s = ix.like[k].at(l), ix.surface[k].at(s)
	ix.mu.Lock()
	if len(ix.cache) < PairCacheMax {
		ix.cache[key] = pair{l, s}
	}
	ix.mu.Unlock()
	return l, s
}

// compute is the raw measure of two documents, before the library's scale.
func (ix *Index) compute(a, b *doc) (like, surface float64) {
	kw := math.Min(1, ix.keywords(a, b)/KeywordFull)
	sum := ShareLists*lists(a, b) +
		ShareGenres*ix.genres(a, b) +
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

// genres is the idf of the genres two titles share over the idf of all
// their genres and GenreSmooth: a rare genre in common counts for more than
// a common one, and one common genre alone for little.
func (ix *Index) genres(a, b *doc) float64 {
	if len(a.genres) == 0 || len(b.genres) == 0 {
		return 0
	}
	var both, all float64
	i, j := 0, 0
	for i < len(a.genres) || j < len(b.genres) {
		switch {
		case j >= len(b.genres) || (i < len(a.genres) && a.genres[i] < b.genres[j]):
			all += ix.gidf[a.genres[i]]
			i++
		case i >= len(a.genres) || b.genres[j] < a.genres[i]:
			all += ix.gidf[b.genres[j]]
			j++
		default:
			w := ix.gidf[a.genres[i]]
			both += w
			all += w
			i++
			j++
		}
	}
	if both == 0 {
		return 0
	}
	return both / (all + GenreSmooth)
}

func people(a, b *doc) float64 {
	var p float64
	if intersect(a.directors, b.directors) > 0 {
		return PeopleDirector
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

func clamp(v float64) float64 { return math.Max(0, math.Min(1, v)) }

// Subset answers, for a title, which members of a fixed set share something
// with it that could make them alike: a keyword, a person, a franchise, a
// provider list entry or a mention of one by the other. A pair that shares
// none of these has only its genres and era in common. A score that looks
// at Related instead of the whole set therefore takes no evidence from
// such a pair, and that is meant: two films of one genre and decade are
// not evidence of each other, whatever the number says. The number can
// say 0.2 or more: GenreSmooth holds the raw measure of such a pair low,
// but in a library large enough to have a scale the measure is read by
// its place among all pairs (calibrate), and the best of the pairs that
// share only genres and era stand above the place that reads 0.2.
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
