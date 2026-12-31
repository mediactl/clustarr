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
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
)

const (
	// next is how many of the following likes a K fold ranks for, and the
	// depth nDCG and Cover look to.
	next = 10
	// depth is the depth of recall.
	depth = 100
	// long is the fewest likes of a history the 80% fold takes.
	long = 10
)

// Fold is one way of cutting a held-out person's history.
type Fold struct {
	// K is the number of likes before the cut. A person needs K+10 likes;
	// nDCG ranks for the ten after the cut and recall for all after it.
	// Zero is the 80% fold: a person needs 10 likes, the cut is after
	// n*8/10 of them, and both measures rank for all that follow.
	K int
	// Library ranks only the titles of Config.Library: the history is
	// reduced to them before it is cut, and so are the targets.
	Library bool
}

// String is the fold's column name.
func (f Fold) String() string {
	name := "80%"
	if f.K > 0 {
		name = fmt.Sprintf("k=%d", f.K)
	}
	if f.Library {
		return "lib " + name
	}
	return name
}

// DefaultFolds are the folds of the design's tables. The library's are
// included when there is one.
func DefaultFolds(library bool) []Fold {
	folds := []Fold{{K: 3}, {K: 5}, {K: 10}, {K: 20}, {}}
	if library {
		folds = append(folds, Fold{K: 3, Library: true}, Fold{K: 5, Library: true},
			Fold{K: 10, Library: true}, Fold{Library: true})
	}
	return folds
}

// Past is what a model is told of a person: what happened before the cut.
// Its slices are reused: a model must neither change nor keep them.
type Past struct {
	// Items are the liked items, oldest first.
	Items []int32
	// Liked are the same likes with their ratings and times.
	Liked []Event
	// Disliked are the dislikes made no later than the last like of Items.
	Disliked []Event
}

// Model is a recommender under test.
type Model struct {
	Name string
	// Score writes the model's score of every item into sc, which arrives
	// zeroed and has Config.Items entries. ok says which items may be
	// recommended; the scores of the others are ignored. It is called from
	// several goroutines at once and must give the same scores for the same
	// arguments.
	Score func(past Past, ok []bool, sc []float32)
}

// Popularity scores every item by the number of likes the training people
// gave it. It is the baseline of every report.
func Popularity(train []Person, items int) Model {
	count := make([]float32, items)
	for _, p := range train {
		for _, e := range p.Likes {
			if e.Item >= 0 && int(e.Item) < items {
				count[e.Item]++
			}
		}
	}
	return Model{Name: "popularity", Score: func(_ Past, _ []bool, sc []float32) { copy(sc, count) }}
}

// Config is what an evaluation ranks.
type Config struct {
	// Items is the size of the universe.
	Items int
	// Library marks the items of the library, one entry an item. Nil means
	// there is none.
	Library []bool
	// Folds are the columns. Nil is DefaultFolds.
	Folds []Fold
	// Workers is how many people are scored at once; zero or less is the
	// number of CPUs. It does not change the result.
	Workers int
	// Extra asks for measures beyond the two; nil for none.
	Extra *Extra
}

// Cell is a model's result on one fold.
type Cell struct {
	// NDCG is the mean nDCG@10 and Recall the mean recall@100, the latter
	// over at most 100 targets.
	NDCG, Recall float64
	// People is how many had a long enough history for the fold.
	People int
	// Cover is the number of distinct items in anyone's top ten.
	Cover int
	// MeanRank is the mean item index over everyone's top ten: how far down
	// the popularity order the model reaches.
	MeanRank float64
	// Extra holds what Config.Extra asked for; nil without it.
	Extra *ExtraCell
}

// Evaluate scores popularity, learnt from train, and then each model, on the
// test people and, when there are any, the validation people. Every person's
// items must be indices into the universe.
func Evaluate(ctx context.Context, cfg Config, sets Sets, models ...Model) (Report, error) {
	if cfg.Folds == nil {
		cfg.Folds = DefaultFolds(cfg.Library != nil)
	}
	if cfg.Workers <= 0 {
		cfg.Workers = runtime.NumCPU()
	}
	if err := check(cfg, sets); err != nil {
		return Report{}, err
	}
	report := Report{Folds: cfg.Folds}
	for _, m := range append([]Model{Popularity(sets.Train, cfg.Items)}, models...) {
		row := Result{Name: m.Name}
		var err error
		if row.Test, err = evaluate(ctx, cfg, m, sets.Test); err != nil {
			return Report{}, err
		}
		if len(sets.Validation) > 0 {
			if row.Validation, err = evaluate(ctx, cfg, m, sets.Validation); err != nil {
				return Report{}, err
			}
		}
		report.Rows = append(report.Rows, row)
	}
	return report, nil
}

func check(cfg Config, sets Sets) error {
	if cfg.Items <= 0 {
		return errors.New("measure: the universe is empty")
	}
	if x := cfg.Extra; x != nil {
		masks := append([][]bool{x.Tail}, x.Sets...)
		for _, m := range masks {
			if m != nil && len(m) != cfg.Items {
				return fmt.Errorf("measure: an extra mask has %d entries for %d items", len(m), cfg.Items)
			}
		}
		if x.Bands > 0 && len(x.Band) != cfg.Items {
			return fmt.Errorf("measure: bands have %d entries for %d items", len(x.Band), cfg.Items)
		}
	}
	if cfg.Library != nil && len(cfg.Library) != cfg.Items {
		return fmt.Errorf("measure: library mask has %d entries for %d items", len(cfg.Library), cfg.Items)
	}
	for _, f := range cfg.Folds {
		if f.K < 0 {
			return fmt.Errorf("measure: fold has a negative K %d", f.K)
		}
		if f.Library && cfg.Library == nil {
			return fmt.Errorf("measure: fold %s needs a library", f)
		}
	}
	for _, people := range [][]Person{sets.Train, sets.Validation, sets.Test} {
		for _, p := range people {
			for _, events := range [][]Event{p.Likes, p.Disliked} {
				for _, e := range events {
					if e.Item < 0 || int(e.Item) >= cfg.Items {
						return fmt.Errorf("measure: person %d has item %d outside the universe of %d", p.ID, e.Item, cfg.Items)
					}
				}
			}
		}
	}
	return nil
}

// score is one person's result on one fold.
type score struct {
	ndcg, recall float64
	scored       bool
	extra        *extraScore
}

// tally is what one worker adds up. All of it is independent of the order
// people are scored in; the means are not, so they are summed afterwards in
// the order of the people.
type tally struct {
	cover         [][]bool
	ranks, ranked []int64
	extra         *extraTally
}

func evaluate(ctx context.Context, cfg Config, m Model, people []Person) ([]Cell, error) {
	n := len(cfg.Folds)
	scores := make([]score, len(people)*n)
	tallies := make([]tally, cfg.Workers)
	var at atomic.Int64
	var wg sync.WaitGroup
	for w := range tallies {
		wg.Go(func() {
			r := newRanker(cfg, m)
			for ctx.Err() == nil {
				u := int(at.Add(1)) - 1
				if u >= len(people) {
					break
				}
				for f, fold := range cfg.Folds {
					scores[u*n+f] = r.fold(f, fold, people[u])
				}
			}
			tallies[w] = r.tally
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cells := make([]Cell, n)
	for f := range cells {
		c := &cells[f]
		if cfg.Extra != nil {
			c.Extra = extraCell(cfg, f, scores, tallies)
		}
		for u := range people {
			if s := scores[u*n+f]; s.scored {
				c.NDCG += s.ndcg
				c.Recall += s.recall
				c.People++
			}
		}
		if c.People > 0 {
			c.NDCG /= float64(c.People)
			c.Recall /= float64(c.People)
		}
		var ranks, ranked int64
		for _, t := range tallies {
			ranks += t.ranks[f]
			ranked += t.ranked[f]
		}
		if ranked > 0 {
			c.MeanRank = float64(ranks) / float64(ranked)
		}
		for i := range cfg.Items {
			for _, t := range tallies {
				if t.cover[f][i] {
					c.Cover++
					break
				}
			}
		}
	}
	return cells, nil
}

// ranker is one worker's buffers.
type ranker struct {
	cfg   Config
	model Model
	tally tally

	sc          []float32
	ok          []bool
	near, later []bool

	likes, disliked []Event
	items           []int32
	top             []int32
	topScore        []float32

	groups grouper
}

func newRanker(cfg Config, m Model) *ranker {
	n := len(cfg.Folds)
	r := &ranker{
		cfg: cfg, model: m,
		tally: tally{cover: make([][]bool, n), ranks: make([]int64, n), ranked: make([]int64, n)},
		sc:    make([]float32, cfg.Items),
		ok:    make([]bool, cfg.Items),
		near:  make([]bool, cfg.Items),
		later: make([]bool, cfg.Items),
		top:   make([]int32, depth), topScore: make([]float32, depth),
	}
	if cfg.Extra != nil {
		r.tally.extra = newExtraTally(cfg)
	}
	for f := range r.tally.cover {
		r.tally.cover[f] = make([]bool, cfg.Items)
	}
	return r
}

func (r *ranker) fold(f int, fold Fold, p Person) score {
	inUniverse := func(item int32) bool { return !fold.Library || r.cfg.Library[item] }
	r.likes = r.likes[:0]
	for _, e := range p.Likes {
		if inUniverse(e.Item) {
			r.likes = append(r.likes, e)
		}
	}

	var cut, end int
	if fold.K == 0 {
		if len(r.likes) < long {
			return score{}
		}
		cut, end = len(r.likes)*8/10, len(r.likes)
	} else {
		if len(r.likes) < fold.K+next {
			return score{}
		}
		cut, end = fold.K, fold.K+next
	}
	past, targets := r.likes[:cut], r.likes[cut:]
	soon := r.likes[cut:end]

	for i := range r.sc {
		r.sc[i] = 0
		r.ok[i] = inUniverse(int32(i))
	}
	r.items = r.items[:0]
	for _, e := range past {
		r.ok[e.Item] = false
		r.items = append(r.items, e.Item)
	}
	r.disliked = r.disliked[:0]
	for _, e := range p.Disliked {
		if e.Time <= past[cut-1].Time && inUniverse(e.Item) {
			r.disliked = append(r.disliked, e)
		}
	}
	r.model.Score(Past{Items: r.items, Liked: past, Disliked: r.disliked}, r.ok, r.sc)
	ranked := r.rank()

	for _, e := range targets {
		r.later[e.Item] = true
	}
	for _, e := range soon {
		r.near[e.Item] = true
	}
	var extra *extraScore
	if r.cfg.Extra != nil {
		extra = r.extra(fold, ranked, past, targets, soon)
		r.tally.extra.add(f, r.cfg.Extra.Sets, r.top[:ranked])
	}
	var dcg, ideal float64
	hits := 0
	for at, item := range r.top[:ranked] {
		if r.later[item] {
			hits++
		}
		if at >= next {
			continue
		}
		if r.near[item] {
			dcg += discount(at)
		}
		r.tally.cover[f][item] = true
		r.tally.ranks[f] += int64(item)
		r.tally.ranked[f]++
	}
	for _, e := range targets {
		r.later[e.Item], r.near[e.Item] = false, false
	}
	for at := range min(len(soon), next) {
		ideal += discount(at)
	}
	return score{ndcg: dcg / ideal, recall: float64(hits) / float64(min(len(targets), depth)), scored: true, extra: extra}
}

// discount is the gain of a hit at a position counted from zero.
func discount(at int) float64 { return 1 / math.Log2(float64(at)+2) }

// rank fills top with the best allowed items, best first and ties by the
// lower index, and returns how many there are. A score that is not a number
// ranks last.
func (r *ranker) rank() int {
	n := 0
	for i, v := range r.sc {
		if !r.ok[i] {
			continue
		}
		if v != v {
			v = float32(math.Inf(-1))
		}
		if n == depth && v <= r.topScore[depth-1] {
			continue
		}
		at := min(n, depth-1)
		n = min(n+1, depth)
		for at > 0 && r.topScore[at-1] < v {
			r.topScore[at], r.top[at] = r.topScore[at-1], r.top[at-1]
			at--
		}
		r.topScore[at], r.top[at] = v, int32(i)
	}
	return n
}
