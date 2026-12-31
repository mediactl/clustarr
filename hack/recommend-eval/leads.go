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

package main

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"iter"
	"math"
	"math/rand"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead/solve"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// -experiment leads (the recommendation engine, phase 4, section 1): a tenth
// of the library's titles that have a row is hidden, as if the library lacked
// them; the library is what is left and the hidden titles are leads, scored by
// the tree's own second solve and lead.Score. For each held-out person it asks
// how many of the hidden titles they went on to like stand in the first of
// their leads, beside the most liked leads. In the second setup the hidden
// titles compete with the best-liked titles the library really lacks.
//
// A person's history is their likes of the library's titles, hidden ones left
// out, cut after the first k (or four fifths); their targets are the hidden
// titles they liked after the cut. A hidden title liked before it is neither:
// the library could not know of it, so it stays a lead.

const (
	// hideSeed shuffles the titles whose tenths are hidden.
	hideSeed = 17
	tenths   = 3
	// realLeads is the second setup's and the design's number of leads.
	realLeads = 1000
	// leadPlaces is how many leads are looked up for a person.
	leadPlaces = 40
	// pairsSeed draws the pairs of people whose first leads are compared.
	pairsSeed, pairsOf = 1, 2000
)

var leadDepths = [4]int{5, 10, 20, leadPlaces}

var leadStatNames = [...]string{"@5", "@10", "@20", "@40", "ndcg@10"}

// The numbers kept of a person on a fold: the share at each depth, nDCG@10 and
// whether the list was empty.
const (
	atNDCG = len(leadDepths)
	atNone = atNDCG + 1
	nStats = atNone + 1
)

type leadStats [nStats]float64

// The rows of the report.
const (
	leadPopular = iota
	leadCrowd
	leadGated
	nLeadRows
)

var leadRows = [nLeadRows]string{"popularity", "leads", "leads, two positives"}

var leadFolds = []measure.Fold{{K: 3}, {K: 5}, {K: 10}, {}}

// leadCell is one row on one fold in one tenth: the means over everyone and
// over each half of the people.
type leadCell struct {
	mean   [3]leadStats
	people [3]int
}

type leadFold struct {
	rows [nLeadRows]leadCell
	// overlap is the mean share of the first 40 two people have in common.
	overlap [nLeadRows]float64
}

// leadSetup is what one tenth and setup is scored with.
type leadSetup struct {
	leads   *lead.Leads
	lib     *source.Library
	titles  []string // the library model's title ids
	at      []int32  // world item to library model position, -1 outside
	hidden  []bool   // by world item
	popular []int32  // the leads' TMDB ids, the most liked first
}

// leadCase is one person on one fold.
type leadCase struct {
	stats [nLeadRows]leadStats
	first [nLeadRows][]int32
	half  int
	ok    bool
}

func (s *leadSetup) score(w *world, fold measure.Fold, p measure.Person) leadCase {
	var c leadCase
	var past []measure.Event
	var later []int32 // hidden likes, with how many of the history came first
	var after []int
	for _, e := range p.Likes {
		switch {
		case !w.library[e.Item]:
		case s.hidden[e.Item]:
			later, after = append(later, w.universe[e.Item]), append(after, len(past))
		default:
			past = append(past, e)
		}
	}
	cut := fold.K
	if cut == 0 {
		if len(past) < 10 {
			return c
		}
		cut = len(past) * 8 / 10
	}
	if len(past) < cut {
		return c
	}
	targets := map[int32]bool{}
	for i, id := range later {
		if after[i] >= cut {
			targets[id] = true
		}
	}
	if len(targets) == 0 {
		return c
	}
	watched := make([]recommend.Weighted, 0, cut)
	for _, e := range past[:cut] {
		class := recommend.ClassLiked
		if e.Rating >= lovedRating {
			class = recommend.ClassLoved
		}
		watched = append(watched, recommend.Weighted{ID: s.titles[s.at[e.Item]], Class: class, LastAt: time.Unix(e.Time, 0)})
	}
	person, _ := s.lib.PersonFrom(watched, nil, nil)
	scored := s.leads.Score(source.DefaultOptions(), person)
	var all, gated []int32
	for _, x := range scored {
		all = append(all, x.ID)
		if x.Evidence >= 2 {
			gated = append(gated, x.ID)
		}
	}
	for r, list := range [nLeadRows][]int32{s.popular, all, gated} {
		list = list[:min(len(list), leadPlaces)]
		c.first[r] = list
		c.stats[r] = judged(list, targets)
	}
	c.half, c.ok = int((p.ID/measure.DefaultMod)%2), true
	return c
}

// judged is a list's share of the targets at each depth and its nDCG@10 over
// every target.
func judged(list []int32, targets map[int32]bool) leadStats {
	var s leadStats
	hits, dcg, ideal := 0, 0.0, 0.0
	gain := func(at int) float64 { return 1 / math.Log2(float64(at)+2) }
	for at := range min(len(targets), 10) {
		ideal += gain(at)
	}
	d := 0
	for at := range leadPlaces {
		if at < len(list) && targets[list[at]] {
			hits++
			if at < 10 {
				dcg += gain(at)
			}
		}
		if at+1 == leadDepths[d] {
			s[d] = float64(hits) / float64(len(targets))
			d++
		}
	}
	s[atNDCG] = dcg / ideal
	if len(list) == 0 {
		s[atNone] = 1
	}
	return s
}

func (s *leadSetup) evaluate(ctx context.Context, w *world, fold measure.Fold, people []measure.Person, workers int) (leadFold, error) {
	cases := make([]leadCase, len(people))
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	var wg sync.WaitGroup
	for first := range workers {
		wg.Go(func() {
			for i := first; i < len(people) && ctx.Err() == nil; i += workers {
				cases[i] = s.score(w, fold, people[i])
			}
		})
	}
	wg.Wait()
	var out leadFold
	if err := ctx.Err(); err != nil {
		return out, err
	}
	cases = slices.DeleteFunc(cases, func(c leadCase) bool { return !c.ok })
	for r := range nLeadRows {
		cell := &out.rows[r]
		for _, c := range cases {
			for _, h := range []int{0, 1 + c.half} {
				cell.people[h]++
				for i, v := range c.stats[r] {
					cell.mean[h][i] += v
				}
			}
		}
		for h := range cell.mean {
			for i := range cell.mean[h] {
				cell.mean[h][i] /= float64(max(cell.people[h], 1))
			}
		}
		rng := rand.New(rand.NewSource(pairsSeed))
		n := 0
		for range pairsOf {
			if len(cases) < 2 {
				break
			}
			a, b := rng.Intn(len(cases)), rng.Intn(len(cases))
			x, y := cases[a].first[r], cases[b].first[r]
			if a == b || len(x) == 0 || len(y) == 0 {
				continue
			}
			common := 0
			for _, id := range x {
				if slices.Contains(y, id) {
					common++
				}
			}
			out.overlap[r] += float64(common) / float64(max(len(x), len(y)))
			n++
		}
		out.overlap[r] /= float64(max(n, 1))
	}
	return out, nil
}

// secondSolve is solve.Build over the training people of the world.
func secondSolve(w *world, u *solve.Universe) (*lead.Leads, error) {
	at := make([]int32, w.items)
	for i, t := range w.universe {
		at[i] = -1
		if p, ok := u.Position(t); ok {
			at[i] = p
		}
	}
	train := w.train
	if train == nil {
		train = w.sets.Train
	}
	var seq iter.Seq[[]int32] = func(yield func([]int32) bool) {
		var own []int32
		for _, p := range train {
			own = own[:0]
			for _, e := range p.Likes {
				if q := at[e.Item]; q >= 0 {
					own = append(own, q)
				}
			}
			if len(own) > 0 && !yield(own) {
				return
			}
		}
	}
	return solve.Build(u, solve.Defaults(), func(count func(iter.Seq[[]int32]) error) error { return count(seq) })
}

// everyNth is at most n people spread evenly over them; 0 is everyone.
func everyNth(people []measure.Person, n int) []measure.Person {
	if n <= 0 || n >= len(people) {
		return people
	}
	out := make([]measure.Person, n)
	for i := range out {
		out[i] = people[i*len(people)/n]
	}
	return out
}

func leadsExperiment(ctx context.Context, o publicOptions, in inputs, st *stages, out io.Writer) error {
	w := in.world
	// The titles the library really lacks, the most liked first: the universe
	// is numbered so.
	var lacked []int32
	liked := make([]uint32, w.items)
	for _, p := range w.sets.Train {
		for _, e := range p.Likes {
			liked[e.Item]++
		}
	}
	for i, t := range w.universe {
		if !w.library[i] && liked[i] >= linear.MinLikes && len(lacked) < realLeads {
			lacked = append(lacked, t)
		}
	}
	var rowed []int
	for p, c := range w.likes {
		if c >= linear.MinLikes {
			rowed = append(rowed, p)
		}
	}
	rand.New(rand.NewSource(hideSeed)).Shuffle(len(rowed), func(i, j int) { rowed[i], rowed[j] = rowed[j], rowed[i] })
	people := everyNth(w.sets.Test, o.people)
	printf(out, "experiment leads; %d held-out people; %d real leads; %d of %d library titles with a row, %d hidden at a time\n",
		len(people), len(lacked), len(rowed), len(w.ids), len(rowed)/10)

	whole, err := linear.New(time.Now(), w.ids, linear.Floor(w.likes, linear.MinLikes))
	if err != nil {
		return err
	}
	if err := st.run(fmt.Sprintf("second solve %d+%d", len(w.ids), len(lacked)), func() error {
		l, err := secondSolve(w, solve.NewUniverse(whole, lacked))
		if err != nil {
			return err
		}
		var size counter
		err = l.Write(&size)
		printf(out, "leads file of the whole library and %d leads: %.2f MiB\n", l.Len(), float64(size)/(1<<20))
		return err
	}); err != nil {
		return err
	}

	setups := []string{"the hidden titles alone", "the hidden titles among the real leads"}
	results := make([][tenths][]leadFold, len(setups))
	for t := range tenths {
		hide := rowed[t*len(rowed)/10 : (t+1)*len(rowed)/10]
		hiddenItem := make([]bool, w.items)
		var hiddenIDs, ids []int32
		var likes []uint32
		for _, p := range hide {
			hiddenItem[w.item[p]] = true
			hiddenIDs = append(hiddenIDs, w.ids[p])
		}
		for p, id := range w.ids {
			if !hiddenItem[w.item[p]] {
				ids, likes = append(ids, id), append(likes, w.likes[p])
			}
		}
		model, err := linear.New(time.Now(), ids, linear.Floor(likes, linear.MinLikes))
		if err != nil {
			return err
		}
		lib := source.NewLibrary(model, recommend.KindMovie, libraryTitles(in.catalog, ids, in.votes), time.Time{})
		titles := make([]string, len(ids))
		for p := range titles {
			titles[p] = lib.TitleID(p)
		}
		at := make([]int32, w.items)
		for i, tmdb := range w.universe {
			at[i] = -1
			if p, ok := model.Index(tmdb); ok {
				at[i] = int32(p)
			}
		}
		for n := range setups {
			candidates := hiddenIDs
			if n == 1 {
				candidates = slices.Concat(hiddenIDs, lacked)
			}
			s := &leadSetup{lib: lib, titles: titles, at: at, hidden: hiddenItem}
			if err := st.run(fmt.Sprintf("second solve, tenth %d, %d", t+1, len(candidates)), func() (err error) {
				s.leads, err = secondSolve(w, solve.NewUniverse(model, candidates))
				return err
			}); err != nil {
				return err
			}
			order := make([]int, s.leads.Len())
			for i := range order {
				order[i] = i
			}
			slices.SortFunc(order, func(a, b int) int {
				return cmp.Or(cmp.Compare(s.leads.Likes(b), s.leads.Likes(a)), cmp.Compare(a, b))
			})
			for _, i := range order {
				s.popular = append(s.popular, s.leads.ID(i))
			}
			if err := st.run(fmt.Sprintf("score, tenth %d, setup %d", t+1, n+1), func() error {
				for _, fold := range leadFolds {
					f, err := s.evaluate(ctx, w, fold, people, o.workers)
					if err != nil {
						return err
					}
					results[n][t] = append(results[n][t], f)
				}
				return nil
			}); err != nil {
				return err
			}
		}
	}
	for n, name := range setups {
		writeLeads(out, name, results[n])
	}
	st.write(out)
	return nil
}

// counter counts what is written to it.
type counter int

func (c *counter) Write(b []byte) (int, error) {
	*c += counter(len(b))
	return len(b), nil
}

// writeLeads writes one setup: the mean of the tenths, what each row gains on
// popularity (paired: the same people) over everyone and in each half, then
// each tenth's gain and whether leads lead on every one.
func writeLeads(out io.Writer, setup string, r [tenths][]leadFold) {
	printf(out, "\n== %s (mean of %d tenths)\n%-6s %-22s %7s %7s %7s %7s %8s %7s %7s %s\n", setup, tenths,
		"fold", "row", "@5", "@10", "@20", "@40", "ndcg@10", "none", "differ", "people by tenth")
	name := func(f measure.Fold) string { return f.String() }
	mean := func(f, row, half int) leadStats {
		var m leadStats
		for t := range tenths {
			for i, v := range r[t][f].rows[row].mean[half] {
				m[i] += v / tenths
			}
		}
		return m
	}
	for f, fold := range leadFolds {
		for row := range nLeadRows {
			m := mean(f, row, 0)
			differ := 0.0
			var people []int
			for t := range tenths {
				differ += (1 - r[t][f].overlap[row]) / tenths
				people = append(people, r[t][f].rows[row].people[0])
			}
			printf(out, "%-6s %-22s %7.4f %7.4f %7.4f %7.4f %8.4f %7.4f %7.3f %v\n", name(fold), leadRows[row],
				m[0], m[1], m[2], m[3], m[atNDCG], m[atNone], differ, people)
		}
	}
	printf(out, "\nrow less popularity: everyone / half one / half two\n")
	for f, fold := range leadFolds {
		for row := leadCrowd; row < nLeadRows; row++ {
			printf(out, "%-6s %-22s", name(fold), leadRows[row])
			for _, i := range []int{0, 1, 2, 3, atNDCG} {
				printf(out, " ")
				for h := range 3 {
					sep := "/"
					if h == 0 {
						sep = " "
					}
					printf(out, "%s%+.4f", sep, mean(f, row, h)[i]-mean(f, leadPopular, h)[i])
				}
			}
			printf(out, "\n")
		}
	}
	printf(out, "\neach tenth, leads less popularity (@40, ndcg@10; then the two-positive row):\n")
	behind := [nLeadRows]int{}
	cells := [nLeadRows]int{}
	var under [nLeadRows][]string
	for f, fold := range leadFolds {
		printf(out, "%-6s", name(fold))
		for t := range tenths {
			base := r[t][f].rows[leadPopular].mean[0]
			for row := leadCrowd; row < nLeadRows; row++ {
				m := r[t][f].rows[row].mean[0]
				printf(out, " %+.4f,%+.4f", m[3]-base[3], m[atNDCG]-base[atNDCG])
				for _, i := range []int{0, 1, 2, 3, atNDCG} {
					cells[row]++
					if m[i] <= base[i] {
						behind[row]++
						under[row] = append(under[row], fmt.Sprintf("%s t%d %s %+.4f", fold, t+1, leadStatNames[i], m[i]-base[i]))
					}
				}
			}
			printf(out, " |")
		}
		printf(out, "\n")
	}
	for row := leadCrowd; row < nLeadRows; row++ {
		printf(out, "%s: at or under popularity in %d of %d cells (fold, tenth, measure)\n",
			leadRows[row], behind[row], cells[row])
		if behind[row] > 0 {
			printf(out, "  %s\n", strings.Join(under[row], "; "))
		}
	}
}
