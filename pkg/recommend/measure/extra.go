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

package measure

import (
	"math/rand"
	"slices"
)

// Measures beyond the protocol's two, asked for with Config.Extra: what the
// less popular titles get, how much of the universe anyone is shown, how
// alike two people's lists are and how varied one list is. They are read
// from the same ranking as the cells and change none of them.

const (
	// shown is the second depth of a list the extra measures look at.
	shown = 20
	// tastes is the most groups a person's past is cut into.
	tastes = 3
	// tasteful is the fewest past likes for which it is.
	tasteful = 10
)

// Extra asks Evaluate for further measures. A nil or empty field asks for
// none of what reads it.
type Extra struct {
	// Tail marks, by item, the titles tail recall counts.
	Tail []bool
	// Band is, by item, which of Bands bands a title is in; -1 for none.
	Band  []int8
	Bands int
	// Sets are sets of items, each a mask by item: the share of everyone's
	// first twenty places that each takes.
	Sets [][]bool
	// Alike is how alike two items are, 0 to 1, symmetric. It gives the
	// distance inside a list, 1-Alike, and the groups of a person's past.
	// It is called from several goroutines at once.
	Alike func(i, j int32) float32
	// Pairs is how many pairs of people are compared on PairFold, drawn with
	// Seed.
	Pairs    int
	Seed     int64
	PairFold Fold
}

// ExtraCell is what Extra asked for, of one model on one fold.
type ExtraCell struct {
	// Tail20 and Tail100 are recall at 20 and 100 of the later likes in the
	// tail, over at most that many of them; TailPeople have one.
	Tail20, Tail100 float64
	TailPeople      int
	// BandNDCG is nDCG@10 where only the next likes in a band gain and the
	// ideal is the band's; BandPeople have such a like.
	BandNDCG   []float64
	BandPeople []int
	// Reach10 and Reach20 count the items in anyone's first ten and twenty.
	Reach10, Reach20 int
	// SetShare is each set's share of the first twenty places.
	SetShare []float64
	// Overlap is the mean Jaccard overlap of two people's first twenty.
	Overlap float64
	Pairs   int
	// Distance is the mean, over people, of the mean distance between two
	// titles of their first ten.
	Distance float64
	// Touched is the mean number of groups of the past a first ten touches,
	// Two the share of people whose first ten touches at least two, Largest
	// the mean share of a past in its largest group and Grouped how many
	// people had a past long enough to be grouped.
	Touched, Two, Largest float64
	Grouped               int
}

// extraScore is one person's part of an ExtraCell.
type extraScore struct {
	tail20, tail100 float64
	tail            bool
	band            []float64
	banded          []bool
	distance        float64
	spread          bool
	touched         int
	largest         float64
	grouped         bool
	first           []int32
}

// extra reads the ranking just made. r.near and r.later still mark the
// targets.
func (r *ranker) extra(fold Fold, ranked int, past, targets, soon []Event) *extraScore {
	x := r.cfg.Extra
	s := &extraScore{}
	top := r.top[:ranked]
	if x.Tail != nil {
		later, at20, at100 := 0, 0, 0
		for _, e := range targets {
			if x.Tail[e.Item] {
				later++
			}
		}
		for at, item := range top {
			if r.later[item] && x.Tail[item] {
				at100++
				if at < shown {
					at20++
				}
			}
		}
		if later > 0 {
			s.tail = true
			s.tail20 = float64(at20) / float64(min(later, shown))
			s.tail100 = float64(at100) / float64(min(later, depth))
		}
	}
	if x.Bands > 0 {
		s.band, s.banded = make([]float64, x.Bands), make([]bool, x.Bands)
		for b := range x.Bands {
			in := 0
			for _, e := range soon {
				if int(x.Band[e.Item]) == b {
					in++
				}
			}
			if in == 0 {
				continue
			}
			var dcg, ideal float64
			for at, item := range top[:min(next, ranked)] {
				if r.near[item] && int(x.Band[item]) == b {
					dcg += discount(at)
				}
			}
			for at := range min(in, next) {
				ideal += discount(at)
			}
			s.band[b], s.banded[b] = dcg/ideal, true
		}
	}
	first := top[:min(next, ranked)]
	if x.Alike != nil {
		if d, ok := distance(first, x.Alike); ok {
			s.distance, s.spread = d, true
		}
		if len(past) >= tasteful {
			s.touched, s.largest = r.groups.touched(first, past, x.Alike)
			s.grouped = true
		}
	}
	if x.Pairs > 0 && fold == x.PairFold {
		s.first = slices.Clone(top[:min(shown, ranked)])
	}
	return s
}

// Groups cuts a past into the groups Extra's measures read: at most three,
// by average linkage over alike. It answers each item's group, named by the
// position of the group's earliest item.
func Groups(items []int32, alike func(i, j int32) float32) []int {
	var g grouper
	return g.group(items, alike)
}

// distance is the mean of 1-alike over the pairs of a list; false for a list
// with no pair.
func distance(list []int32, alike func(i, j int32) float32) (float64, bool) {
	var sum float64
	n := 0
	for a, i := range list {
		for _, j := range list[a+1:] {
			sum += 1 - float64(alike(i, j))
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// grouper is one worker's room to group a past in.
type grouper struct {
	sim         []float64
	best        []int
	size, label []int
	items       []int32
}

// group cuts items into at most tastes groups by average linkage: each item
// starts alone, and the two groups whose items are on average most alike are
// joined, ties going to the earliest, until tastes are left. The answer is
// each item's group, named by the position of its earliest item.
func (g *grouper) group(items []int32, alike func(i, j int32) float32) []int {
	n := len(items)
	g.sim = append(g.sim[:0], make([]float64, n*n)...)
	g.best, g.size, g.label = g.best[:0], g.size[:0], g.label[:0]
	for i := range n {
		g.best, g.size, g.label = append(g.best, -1), append(g.size, 1), append(g.label, i)
		for j := range i {
			v := float64(alike(items[i], items[j]))
			g.sim[i*n+j], g.sim[j*n+i] = v, v
		}
	}
	// nearest is the live group most alike to i among those after it.
	nearest := func(i int) {
		g.best[i] = -1
		for j := i + 1; j < n; j++ {
			if g.size[j] > 0 && (g.best[i] < 0 || g.sim[i*n+j] > g.sim[i*n+g.best[i]]) {
				g.best[i] = j
			}
		}
	}
	for i := range n {
		nearest(i)
	}
	for left := n; left > tastes; left-- {
		a := -1
		for i := range n {
			if g.size[i] > 0 && g.best[i] >= 0 && (a < 0 || g.sim[i*n+g.best[i]] > g.sim[a*n+g.best[a]]) {
				a = i
			}
		}
		b := g.best[a]
		na, nb := float64(g.size[a]), float64(g.size[b])
		for k := range n {
			if k != a && k != b && g.size[k] > 0 {
				v := (na*g.sim[a*n+k] + nb*g.sim[b*n+k]) / (na + nb)
				g.sim[a*n+k], g.sim[k*n+a] = v, v
			}
		}
		g.size[a] += g.size[b]
		g.size[b] = 0
		for i := range n {
			if g.label[i] == b {
				g.label[i] = a
			}
		}
		for i := range n {
			switch {
			case g.size[i] == 0:
			case i == a || g.best[i] == a || g.best[i] == b:
				nearest(i)
			case i < a && (g.sim[i*n+a] > g.sim[i*n+g.best[i]] ||
				(g.sim[i*n+a] == g.sim[i*n+g.best[i]] && a < g.best[i])):
				g.best[i] = a
			}
		}
	}
	return g.label
}

// touched counts the groups of past that hold the nearest past like of a
// title of list, and gives the share of past in its largest group. A title
// like nothing in the past touches none; of equally near likes the oldest is
// the nearest.
func (g *grouper) touched(list []int32, past []Event, alike func(i, j int32) float32) (int, float64) {
	g.items = g.items[:0]
	for _, e := range past {
		g.items = append(g.items, e.Item)
	}
	label := g.group(g.items, alike)
	var hit []int
	for _, i := range list {
		at, most := -1, float32(0)
		for p, j := range g.items {
			if v := alike(i, j); v > most {
				at, most = p, v
			}
		}
		if at >= 0 && !slices.Contains(hit, label[at]) {
			hit = append(hit, label[at])
		}
	}
	largest := 0
	for _, n := range g.size {
		largest = max(largest, n)
	}
	return len(hit), float64(largest) / float64(len(past))
}

// overlap is the Jaccard overlap of two lists of distinct items.
func overlap(a, b []int32) float64 {
	both := 0
	for _, i := range a {
		if slices.Contains(b, i) {
			both++
		}
	}
	if either := len(a) + len(b) - both; either > 0 {
		return float64(both) / float64(either)
	}
	return 0
}

// extraTally is what one worker adds up for Extra, by fold.
type extraTally struct {
	reach10, reach20 [][]bool
	sets             [][]int64
	places           []int64
}

func newExtraTally(cfg Config) *extraTally {
	n := len(cfg.Folds)
	t := &extraTally{
		reach10: make([][]bool, n), reach20: make([][]bool, n),
		sets: make([][]int64, n), places: make([]int64, n),
	}
	for f := range n {
		t.reach10[f], t.reach20[f] = make([]bool, cfg.Items), make([]bool, cfg.Items)
		t.sets[f] = make([]int64, len(cfg.Extra.Sets))
	}
	return t
}

func (t *extraTally) add(f int, sets [][]bool, top []int32) {
	for at, item := range top[:min(shown, len(top))] {
		if at < next {
			t.reach10[f][item] = true
		}
		t.reach20[f][item] = true
		t.places[f]++
		for k, in := range sets {
			if in[item] {
				t.sets[f][k]++
			}
		}
	}
}

// extraCell sums one fold's extra measures in the order of the people.
func extraCell(cfg Config, f int, scores []score, tallies []tally) *ExtraCell {
	x, n := cfg.Extra, len(cfg.Folds)
	c := &ExtraCell{BandNDCG: make([]float64, x.Bands), BandPeople: make([]int, x.Bands), SetShare: make([]float64, len(x.Sets))}
	var firsts [][]int32
	spread := 0
	for u := f; u < len(scores); u += n {
		s := scores[u].extra
		if s == nil {
			continue
		}
		if s.tail {
			c.Tail20 += s.tail20
			c.Tail100 += s.tail100
			c.TailPeople++
		}
		for b := range s.band {
			if s.banded[b] {
				c.BandNDCG[b] += s.band[b]
				c.BandPeople[b]++
			}
		}
		if s.spread {
			c.Distance += s.distance
			spread++
		}
		if s.grouped {
			c.Touched += float64(s.touched)
			c.Largest += s.largest
			if s.touched >= 2 {
				c.Two++
			}
			c.Grouped++
		}
		if s.first != nil {
			firsts = append(firsts, s.first)
		}
	}
	over := func(v *float64, n int) {
		if n > 0 {
			*v /= float64(n)
		}
	}
	over(&c.Tail20, c.TailPeople)
	over(&c.Tail100, c.TailPeople)
	for b := range c.BandNDCG {
		over(&c.BandNDCG[b], c.BandPeople[b])
	}
	over(&c.Distance, spread)
	over(&c.Touched, c.Grouped)
	over(&c.Two, c.Grouped)
	over(&c.Largest, c.Grouped)

	if len(firsts) > 1 {
		rng := rand.New(rand.NewSource(x.Seed))
		for range x.Pairs {
			a, b := rng.Intn(len(firsts)), rng.Intn(len(firsts)-1)
			if b >= a {
				b++
			}
			c.Overlap += overlap(firsts[a], firsts[b])
			c.Pairs++
		}
		over(&c.Overlap, c.Pairs)
	}

	places := int64(0)
	held := make([]int64, len(x.Sets))
	for _, t := range tallies {
		if t.extra == nil {
			continue
		}
		places += t.extra.places[f]
		for k := range held {
			held[k] += t.extra.sets[f][k]
		}
	}
	for k := range held {
		if places > 0 {
			c.SetShare[k] = float64(held[k]) / float64(places)
		}
	}
	for i := range cfg.Items {
		var in10, in20 bool
		for _, t := range tallies {
			if t.extra != nil {
				in10 = in10 || t.extra.reach10[f][i]
				in20 = in20 || t.extra.reach20[f][i]
			}
		}
		if in10 {
			c.Reach10++
		}
		if in20 {
			c.Reach20++
		}
	}
	return c
}
