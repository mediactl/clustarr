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
	"context"
	"fmt"
	"io"
	"math"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// -experiment pooling makes the content value of a candidate from the groups
// of a person's past (measure.Groups) in place of one sum over all of it.

const (
	// pooled is the fewest past likes that are grouped; a shorter past is
	// summed.
	pooled = 6
	// turned is how many of the first places take turns between the groups.
	turned = 50
)

type pool int

const (
	poolSum   pool = iota // one sum over the past: the tree's
	poolBest              // the best group's scaled sum
	poolTwo               // the mean of the two best groups' scaled sums
	poolTurns             // poolBest, its first places taking turns
)

var poolNames = map[pool]string{poolSum: "sum", poolBest: "best group", poolTwo: "two groups", poolTurns: "turns"}

// contentValue answers each candidate's content value, 0 to 1, from the past
// as positions, oldest first.
type contentValue func(hist []int, ok []bool) []float32

// pooler reads a model's content table by the groups of a past.
type pooler struct {
	w     *world
	m     *linear.Model
	alike func(i, j int32) float32 // by item
	depth int
}

// groups are each group's scaled sum over the candidates and its size, the
// group of the earliest like first.
func (p *pooler) groups(hist []int, ok []bool) ([][]float32, []int) {
	items := make([]int32, len(hist))
	for i, q := range hist {
		items[i] = p.w.item[q]
	}
	label := measure.Groups(items, p.alike)
	var values [][]float32
	var sizes []int
	for first := range hist {
		var in []int
		for i, l := range label {
			if l == first {
				in = append(in, hist[i])
			}
		}
		if len(in) == 0 {
			continue
		}
		slices.Sort(in)
		values, sizes = append(values, p.summed(in, ok)), append(sizes, len(in))
	}
	return values, sizes
}

// summed is the scaled sum of the table's rows of the positions.
func (p *pooler) summed(positions []int, ok []bool) []float32 {
	sums := make([]float32, len(ok))
	if len(positions) > 0 && p.m.Score(linear.Content, positions, nil, sums) {
		for i := range sums {
			if !ok[i] {
				sums[i] = 0
			}
		}
	}
	return topScaled(sums, ok, p.depth)
}

// pooledValues joins the groups' values: the greatest, or with two the mean of
// the two greatest.
func pooledValues(groups [][]float32, two bool) []float32 {
	out := make([]float32, len(groups[0]))
	for i := range out {
		var first, second float32
		for _, g := range groups {
			switch v := g[i]; {
			case v > first:
				first, second = v, first
			case v > second:
				second = v
			}
		}
		out[i] = first
		if two && len(groups) > 1 {
			out[i] = (first + second) / 2
		}
	}
	return out
}

func (p *pooler) value(how pool) contentValue {
	return func(hist []int, ok []bool) []float32 {
		if how == poolSum || len(hist) < pooled {
			sorted := slices.Clone(hist)
			slices.Sort(sorted)
			return p.summed(sorted, ok)
		}
		groups, _ := p.groups(hist, ok)
		return pooledValues(groups, how == poolTwo)
	}
}

// owners is, for each title of list, the group whose value for it is greatest,
// ties going to the larger group and then to the earlier; -1 where no group
// values it.
func owners(list []int, groups [][]float32, sizes []int) []int {
	out := make([]int, len(list))
	for k, i := range list {
		out[k] = -1
		for g := range groups {
			v := groups[g][i]
			if v <= 0 {
				continue
			}
			if b := out[k]; b < 0 || v > groups[b][i] || (v == groups[b][i] && sizes[g] > sizes[b]) {
				out[k] = g
			}
		}
	}
	return out
}

// turns reorders list, best first, so that its groups take turns in proportion
// to their sizes. A title of no group keeps its place. Each other place goes to
// the group, of those with a title left, whose (taken+0.5)/size is least, ties
// to the larger and then the earlier, and takes its best title left.
func turns(list, owner, sizes []int) []int {
	left := make([][]int, len(sizes))
	for k, i := range list {
		if g := owner[k]; g >= 0 {
			left[g] = append(left[g], i)
		}
	}
	taken := make([]int, len(sizes))
	out := slices.Clone(list)
	for k := range out {
		if owner[k] < 0 {
			continue
		}
		next, least := -1, math.Inf(1)
		for g := range sizes {
			if taken[g] == len(left[g]) {
				continue
			}
			key := (float64(taken[g]) + 0.5) / float64(sizes[g])
			if key < least || (key == least && sizes[g] > sizes[next]) {
				next, least = g, key
			}
		}
		out[k] = left[next][taken[next]]
		taken[next]++
	}
	return out
}

// turning is score with its first places taking turns between the groups of a
// past long enough to have them.
func (p *pooler) turning(score weightedScorer) weightedScorer {
	return func(hist []int, weights []float32, ok []bool, out []float32) {
		score(hist, weights, ok, out)
		if len(hist) < pooled {
			return
		}
		list := p.w.best(nil, out, turned, func(i int) bool { return ok[i] })
		groups, sizes := p.groups(hist, ok)
		// Above every joined score, in the new order.
		for k, i := range turns(list, owners(list, groups, sizes), sizes) {
			out[i] = 10 - float32(k)/100
		}
	}
}

func pooling(ctx context.Context, b *bench, cfg measure.Config, st *stages, out io.Writer) error {
	w := b.w
	x, note := b.extras()
	cfg.Extra = x
	bare, _, err := written(w, w.likes, b.facts.top)
	if err != nil {
		return err
	}
	none := source.NewLibrary(bare, recommend.KindMovie, b.byVotes, time.Time{})
	depth := merge.DefaultOptions().ScaleDepth
	of := func(m *linear.Model) *pooler { return &pooler{w: w, m: m, alike: x.Alike, depth: depth} }

	var models []measure.Model
	for _, c := range []float32{.15, .3, .5} {
		o := merge.DefaultOptions()
		o.PriorWeight, o.PriorContentWeight = 1-c, c
		p := of(bare)
		for _, how := range []pool{poolSum, poolBest, poolTwo, poolTurns} {
			// The turns are taken over the best group's join.
			value := how
			if how == poolTurns {
				value = poolBest
			}
			score := weightedJoin(none, bare, o, true, p.value(value))
			if how == poolTurns {
				score = p.turning(score)
			}
			models = append(models, w.weightedModel(fmt.Sprintf("none c=%.2f %s", c, poolNames[how]), nil, score))
		}
		// The tree's own join, which "sum" must give.
		models = append(models, w.model(fmt.Sprintf("none c=%.2f tree", c), joined(none, o)))
	}
	crowd := of(b.crowd)
	for _, how := range []pool{poolSum, poolBest} {
		models = append(models, w.weightedModel("engine "+poolNames[how], nil,
			weightedJoin(b.lib, b.crowd, merge.DefaultOptions(), true, crowd.value(how))))
	}
	models = append(models, w.model(rowEngine, joined(b.lib, merge.DefaultOptions())))
	printf(out, "%s\n", note)

	// The overlap of two people is of one fold at a time, and a past of 3 or
	// of 5 is not grouped: once on k=10 and once on 80%.
	for _, fold := range []measure.Fold{{K: 10, Library: true}, {Library: true}} {
		extra := *x
		extra.PairFold = fold
		cfg.Extra = &extra
		var r [3]measure.Report
		if err := st.run("evaluate, overlap on "+fold.String(), func() (err error) {
			r, err = thrice(ctx, cfg, w.sets, models)
			return err
		}); err != nil {
			return err
		}
		if fold.K == 10 {
			cellsOf(out, r)
		}
		poolingOf(out, r, fold)
	}
	return nil
}

// poolingOf writes one fold's lists: reach, the most voted, overlap, variety
// and groups, and how far the halves stand apart in the last four.
func poolingOf(out io.Writer, r [3]measure.Report, fold measure.Fold) {
	f := slices.Index(r[0].Folds, fold)
	printf(out, "\n== %s\n%-28s %-11s %-8s %-9s %-9s %-7s %-6s %s\n", fold, "row",
		"reach10/20", "share50", "overlap20", "distance", "groups", "two+", "halves apart: overlap distance groups two+")
	for n, row := range r[0].Rows {
		x := row.Test[f].Extra
		a, c := r[1].Rows[n].Test[f].Extra, r[2].Rows[n].Test[f].Extra
		printf(out, "%-28s %4d/%-5d  %.3f    %.4f    %.4f    %.2f    %.3f   %.4f %.4f %.3f %.3f\n",
			row.Name, x.Reach10, x.Reach20, x.SetShare[1], x.Overlap, x.Distance, x.Touched, x.Two,
			math.Abs(a.Overlap-c.Overlap), math.Abs(a.Distance-c.Distance), math.Abs(a.Touched-c.Touched), math.Abs(a.Two-c.Two))
	}
}

// -experiment select chooses a weighting on the validation people and reports
// it on the test people.

// lost is the most a chosen weighting may lose at 3 titles, and the margin of
// experiment A.
const lost = 0.003

// chosen is the row of cells, not the first, with the best mean nDCG over the
// folds among those that lose no more than lost on the first fold against the
// first row; 0 when there is none.
func chosen(cells [][]measure.Cell) int {
	best, most := 0, math.Inf(-1)
	for n := 1; n < len(cells); n++ {
		if cells[n][0].NDCG-cells[0][0].NDCG < -lost {
			continue
		}
		var sum float64
		for _, c := range cells[n] {
			sum += c.NDCG
		}
		if mean := sum / float64(len(cells[n])); mean > most {
			best, most = n, mean
		}
	}
	return best
}

func selection(ctx context.Context, b *bench, cfg measure.Config, st *stages, out io.Writer) error {
	w := b.w
	bases := b.weightedBases()
	engine := bases[len(bases)-1]
	held := measure.Sets{Train: w.sets.Train, Test: w.validation}
	pick := func(settings []weighting) (weighting, error) {
		all := append([]weighting{{name: "unweighted"}}, settings...)
		var models []measure.Model
		for _, g := range all {
			models = append(models, w.weightedModel(engine.name+" | "+g.name, g.weight, engine.score))
		}
		report, err := measure.Evaluate(ctx, cfg, held, models...)
		if err != nil {
			return weighting{}, err
		}
		printf(out, "\nvalidation people\n%s", report)
		var cells [][]measure.Cell
		for _, row := range report.Rows[1:] { // the first is popularity
			cells = append(cells, row.Test)
		}
		return all[chosen(cells)], nil
	}
	var every, recent weighting
	if err := st.run("choose on validation", func() (err error) {
		if every, err = pick(weightings()[1:]); err != nil {
			return err
		}
		recent, err = pick(recencies())
		return err
	}); err != nil {
		return err
	}
	printf(out, "\nchosen on %d validation people: %q of every setting, %q of recency alone\n",
		len(w.validation), every.name, recent.name)

	var models []measure.Model
	for _, base := range bases {
		models = append(models, w.weightedModel(base.name+" | unweighted", nil, base.score))
		for _, g := range []weighting{every, recent} {
			models = append(models, w.weightedModel(base.name+" | "+g.name, g.weight, base.score))
		}
	}
	var r [3]measure.Report
	if err := st.run("evaluate on test", func() (err error) {
		r, err = thrice(ctx, cfg, w.sets, models)
		return err
	}); err != nil {
		return err
	}
	printf(out, "\ntest people")
	cellsOf(out, r)
	deltasOf(out, r)
	return nil
}
