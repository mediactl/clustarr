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
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// The experiments (-experiment) run rows of their own over the design's
// models and judge nothing. Each is evaluated three times: over every held-out
// person, and over each of two halves of them, whose difference says how much
// of a cell is the draw of people.

const (
	experimentWeights   = "weights"
	experimentLike      = "like"
	experimentMeasures  = "measures"
	experimentPooling   = "pooling"
	experimentSelect    = "select"
	experimentEngine    = "engine"
	experimentLeads     = "leads"
	experimentDifferent = "different"
)

var experimentNames = []string{experimentWeights, experimentLike, experimentMeasures, experimentPooling, experimentSelect, experimentEngine, experimentLeads, experimentDifferent}

// The numbers of -experiment measures.
const (
	samenessPairs = 2000
	samenessSeed  = 1
	bandNames     = 3
)

// experimentFolds are the design's library folds.
func experimentFolds() []measure.Fold {
	return []measure.Fold{{K: 3, Library: true}, {K: 5, Library: true}, {K: 10, Library: true}, {Library: true}}
}

// weighting is a multiplier for each title of a person's past, oldest first;
// nil weights them all 1.
type weighting struct {
	name   string
	weight func(past []measure.Event, out []float32)
}

// loved weights a title rated 5 stars w5, any other 1.
func loved(w5 float32) func([]measure.Event, []float32) {
	return func(past []measure.Event, out []float32) {
		for i, e := range past {
			out[i] = 1
			if e.Rating >= 5 {
				out[i] = w5
			}
		}
	}
}

// placed falls linearly by place from 1 for the newest to r for the oldest. A
// past of one title is the newest.
func placed(r float32) func([]measure.Event, []float32) {
	return func(past []measure.Event, out []float32) {
		for i := range past {
			out[i] = 1
			if len(past) > 1 {
				out[i] = r + (1-r)*float32(i)/float32(len(past)-1)
			}
		}
	}
}

// aged halves a weight every years, counted back from the past's last like.
// The cut itself is later, which multiplies every weight by one number and
// changes no order.
func aged(years float64) func([]measure.Event, []float32) {
	half := years * 365.25 * float64(24*time.Hour/time.Second)
	return func(past []measure.Event, out []float32) {
		last := past[len(past)-1].Time
		for i, e := range past {
			out[i] = float32(math.Exp2(-float64(last-e.Time) / half))
		}
	}
}

func both(a, b func([]measure.Event, []float32)) func([]measure.Event, []float32) {
	return func(past []measure.Event, out []float32) {
		a(past, out)
		other := make([]float32, len(out))
		b(past, other)
		for i := range out {
			out[i] *= other[i]
		}
	}
}

// recencies are the weightings that read no rating.
func recencies() []weighting {
	return []weighting{
		{"place r=.75", placed(.75)},
		{"place r=.5", placed(.5)},
		{"place r=.25", placed(.25)},
		{"half 2y", aged(2)},
		{"half 3y", aged(3)},
	}
}

// weightings are unweighted first, then the rating weights, the recencies and
// every pair of the two.
func weightings() []weighting {
	ratings := []weighting{{"r5=1.25", loved(1.25)}, {"r5=1.5", loved(1.5)}, {"r5=2", loved(2)}}
	recency := recencies()
	out := []weighting{{name: "unweighted"}}
	out = append(out, ratings...)
	out = append(out, recency...)
	for _, a := range ratings {
		for _, b := range recency {
			out = append(out, weighting{a.name + " + " + b.name, both(a.weight, b.weight)})
		}
	}
	return out
}

// weightedScorer is a scorer that also takes a multiplier for each title of
// the history.
type weightedScorer func(hist []int, weights []float32, ok []bool, out []float32)

// weightedModel puts a weighted scorer under measure. The history is the
// past's titles of the library in time order, each with its weight.
func (w *world) weightedModel(name string, weight func([]measure.Event, []float32), score weightedScorer) measure.Model {
	return measure.Model{Name: name, Score: func(past measure.Past, ok []bool, sc []float32) {
		all := make([]float32, len(past.Liked))
		for i := range all {
			all[i] = 1
		}
		if weight != nil && len(all) > 0 {
			weight(past.Liked, all)
		}
		var hist []int
		var weights []float32
		for i, e := range past.Liked {
			if p := w.pos[e.Item]; p >= 0 {
				hist, weights = append(hist, int(p)), append(weights, all[i])
			}
		}
		okAt, out := make([]bool, len(w.ids)), make([]float32, len(w.ids))
		for p, i := range w.item {
			okAt[p] = ok[i]
		}
		score(hist, weights, okAt, out)
		for p, i := range w.item {
			sc[i] = out[p]
		}
	}}
}

func weightedSums(m *linear.Model, table string) weightedScorer {
	return func(hist []int, weights []float32, _ []bool, out []float32) { m.Score(table, hist, weights, out) }
}

// weightedJoin is the crowd source (join false) or merge.Scores (join true)
// with a multiplier for each positive, which neither takes. It repeats their
// arithmetic; with every weight 1 it gives their values, which a test holds
// and the unweighted rows show beside the tree's. EASE's share of the fusion
// is by the count of positives with a row, weights apart. The content sum is
// weighted as the crowd's are. content, when not nil, answers each title's
// scaled content value in place of the sum. No declared likes.
func weightedJoin(lib *source.Library, m *linear.Model, o merge.Options, join bool, contentOf ...contentValue) weightedScorer {
	return func(hist []int, weights []float32, ok []bool, out []float32) {
		n := len(out)
		order := make([]int, len(hist))
		for i := range order {
			order[i] = i
		}
		slices.SortFunc(order, func(a, b int) int { return cmp.Compare(hist[a], hist[b]) })
		var all, rowed []int
		var allW, rowedW []float32
		for _, k := range order {
			all, allW = append(all, hist[k]), append(allW, weights[k])
			if lib.HasRow(hist[k]) {
				rowed, rowedW = append(rowed, hist[k]), append(rowedW, weights[k])
			}
		}
		fused, sums := make([]float32, n), make([]float32, n)
		hasCrowd := false
		if h := len(rowed); h > 0 {
			share := float32(float64(h) / (float64(h) + o.Source.Kappa))
			for t, table := range []string{linear.Walk, linear.EASE} {
				part := 1 - share
				if t == 1 {
					part = share
				}
				clear(sums)
				if !m.Score(table, rowed, rowedW, sums) {
					continue
				}
				hasCrowd = true
				for i := range sums {
					if !lib.HasRow(i) {
						sums[i] = 0
					}
				}
				for r, k := range source.Top(sums, ok, o.Source.Depth, nil, true) {
					rank := 1 / float32(o.Source.RankOffset+r+1)
					fused[source.Position(k)] += float32(part * rank)
				}
			}
		}
		if !join {
			copy(out, fused)
			return
		}
		crowd := topScaled(fused, ok, o.ScaleDepth)
		var content []float32
		if len(contentOf) > 0 {
			// The history as it came, oldest first.
			content = contentOf[0](hist, ok)
		} else {
			contents := make([]float32, n)
			if len(all) > 0 && m.Score(linear.Content, all, allW, contents) {
				for i := range contents {
					if !ok[i] {
						contents[i] = 0
					}
				}
			}
			content = topScaled(contents, ok, o.ScaleDepth)
		}
		for i := range n {
			if !ok[i] {
				continue
			}
			if hasCrowd && lib.HasRow(i) {
				out[i] = float32(o.CrowdWeight*crowd[i]) + float32(o.ContentWeight*content[i])
				continue
			}
			score := float32(o.PriorContentWeight*content[i]) + float32(o.PriorWeight*lib.PriorValue(i))
			if hasCrowd {
				score *= o.ColdScale
			}
			out[i] = score
		}
	}
}

// topScaled is merge's scale: the best depth values above 0 run from 1 to 0,
// everything after is 0.
func topScaled(v []float32, ok []bool, depth int) []float32 {
	out := make([]float32, len(v))
	keys := source.Top(v, ok, depth, nil, false)
	if len(keys) == 0 {
		return out
	}
	hi, lo := v[source.Position(slices.Min(keys))], v[source.Position(slices.Max(keys))]
	for _, k := range keys {
		i := source.Position(k)
		out[i] = 1
		if hi > lo {
			out[i] = (v[i] - lo) / (hi - lo)
		}
	}
	return out
}

// bench is what the experiments score with.
type bench struct {
	w             *world
	facts         contentTables
	encoder       content.Encoder
	byVotes       []recommend.Title
	crowd         *linear.Model // ease, walk, content at 100
	ease          *linear.Table
	walkTable     *linear.Table
	lib           *source.Library
	walk, easeTop scorer
}

func newBench(ctx context.Context, in inputs, st *stages) (*bench, error) {
	w := in.world
	n := len(w.ids)
	t, err := train(w, st)
	if err != nil {
		return nil, err
	}
	b := &bench{w: w, ease: t.ease, walkTable: t.walk, encoder: content.NewFacts(recommend.KindMovie, w.ids, in.catalog)}
	if b.facts, err = encode(ctx, "facts", "facts", n, func() content.Encoder { return b.encoder }, st); err != nil {
		return nil, err
	}
	b.byVotes = libraryTitles(in.catalog, w.ids, in.votes)
	if b.crowd, _, err = written(w, w.likes, t.ease, t.walk, b.facts.top); err != nil {
		return nil, err
	}
	b.lib = source.NewLibrary(b.crowd, recommend.KindMovie, b.byVotes, time.Time{})
	b.walk, b.easeTop = sums(b.crowd, linear.Walk), sums(b.crowd, linear.EASE)
	return b, nil
}

// The tree's rows the experiments share.
const (
	rowEngine = "engine facts"
	rowWalk   = "walk b0.6 K200"
)

func (b *bench) treeRows() []measure.Model {
	return []measure.Model{
		b.w.model(rowWalk, b.walk), b.w.model(rowEASEThin, b.easeTop),
		b.w.model(rowCrowd, gathered(b.lib)), b.w.model(rowEngine, joined(b.lib, merge.DefaultOptions())),
	}
}

// weightedBases are the four rows of -experiment weights.
func (b *bench) weightedBases() []struct {
	name  string
	score weightedScorer
} {
	o := merge.DefaultOptions()
	return []struct {
		name  string
		score weightedScorer
	}{
		{"walk", weightedSums(b.crowd, linear.Walk)},
		{"ease+", weightedSums(b.crowd, linear.EASE)},
		{"crowd", weightedJoin(b.lib, b.crowd, o, false)},
		{"engine", weightedJoin(b.lib, b.crowd, o, true)},
	}
}

// noneRows are a library with no crowd model, the facts table of every title
// (as the design's figures were made) and of 100 (as the file holds it), and
// the join for titles with no row.
func (b *bench) noneRows() ([]measure.Model, error) {
	w := b.w
	full, _, err := written(w, w.likes, b.facts.full)
	if err != nil {
		return nil, err
	}
	top, _, err := written(w, w.likes, b.facts.top)
	if err != nil {
		return nil, err
	}
	lib := func(m *linear.Model) *source.Library {
		return source.NewLibrary(m, recommend.KindMovie, b.byVotes, time.Time{})
	}
	var out []measure.Model
	add := func(name string, s scorer) { out = append(out, w.model(name, s)) }
	join := func(name string, m *linear.Model, share float32) {
		o := merge.DefaultOptions()
		o.PriorWeight, o.PriorContentWeight = 1-share, share
		add(name, joined(lib(m), o))
	}
	join("none: votes +0", full, 0)
	for _, t := range []struct {
		suffix string
		m      *linear.Model
	}{{" full", full}, {" k100", top}} {
		for _, s := range []float32{.15, .3, .5, 1} {
			join(fmt.Sprintf("none: votes c=%.2f%s", s, t.suffix), t.m, s)
		}
		add("content alone"+t.suffix, sums(t.m, linear.Content))
	}

	warm := slices.Clone(w.likes)
	for p, cold := range hidden(w) {
		if cold {
			warm[p] = 0
		}
	}
	// The tables are trained on every row; the holed model's likes leave the
	// hidden titles with none.
	holed, _, err := written(w, warm, b.ease, b.walkTable, b.facts.full)
	if err != nil {
		return nil, err
	}
	add("hid: 0.5 mix votes full", joined(lib(holed), merge.DefaultOptions()))
	return out, nil
}

// extras are the sets and bands of -experiment measures, by the provider's
// vote count.
func (b *bench) extras() (*measure.Extra, string) {
	w, n := b.w, len(b.w.ids)
	byVotes := make([]int, n)
	for p := range byVotes {
		byVotes[p] = p
	}
	// Most voted first, ties by TMDB id.
	slices.SortStableFunc(byVotes, func(x, y int) int { return cmp.Compare(b.byVotes[y].Votes, b.byVotes[x].Votes) })

	mask := func(positions []int) []bool {
		m := make([]bool, w.items)
		for _, p := range positions {
			m[w.item[p]] = true
		}
		return m
	}
	band := make([]int8, w.items)
	for i := range band {
		band[i] = -1
	}
	fifth := n / 5
	for r, p := range byVotes {
		switch {
		case r < fifth:
			band[w.item[p]] = 0
		case r < n-fifth:
			band[w.item[p]] = 1
		default:
			band[w.item[p]] = 2
		}
	}

	sim := make([]float32, n*n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			for j := i + 1; j < n; j++ {
				v := b.encoder.Measure(i, j)
				sim[i*n+j], sim[j*n+i] = v, v
			}
		})
	}
	wg.Wait()

	note := fmt.Sprintf("tail: the %d less voted of %d titles; bands by votes: top %d, middle %d, bottom %d",
		n-n/2, n, fifth, n-2*fifth, fifth)
	return &measure.Extra{
		Tail: mask(byVotes[n/2:]), Band: band, Bands: bandNames,
		Sets: [][]bool{mask(byVotes[:min(20, n)]), mask(byVotes[:min(50, n)])},
		Alike: func(i, j int32) float32 {
			p, q := w.pos[i], w.pos[j]
			if p < 0 || q < 0 {
				return 0
			}
			return sim[int(p)*n+int(q)]
		},
		Pairs: samenessPairs, Seed: samenessSeed, PairFold: measure.Fold{K: 5, Library: true},
	}, note
}

// halves splits the held-out people, whose ids are all multiples of
// measure.DefaultMod, into two by that multiple.
func halves(sets measure.Sets) [2]measure.Sets {
	var out [2]measure.Sets
	for _, p := range sets.Test {
		h := (p.ID / measure.DefaultMod) % 2
		out[h].Test = append(out[h].Test, p)
	}
	for h := range out {
		out[h].Train = sets.Train
	}
	return out
}

// thrice is the models over every held-out person and over each half.
func thrice(ctx context.Context, cfg measure.Config, sets measure.Sets, models []measure.Model) ([3]measure.Report, error) {
	var out [3]measure.Report
	half := halves(sets)
	for i, s := range []measure.Sets{sets, half[0], half[1]} {
		var err error
		if out[i], err = measure.Evaluate(ctx, cfg, s, models...); err != nil {
			return out, err
		}
	}
	return out, nil
}

// cellsOf writes, for each row, its cells over everyone and how far the two
// halves of the people stand apart in them.
func cellsOf(out io.Writer, r [3]measure.Report) {
	printf(out, "\n%-40s %-52s %s\n", "row", "ndcg/recall: lib k=3, k=5, k=10, 80%", "halves apart")
	for n, row := range r[0].Rows {
		printf(out, "%-40s", row.Name)
		for _, c := range row.Test {
			printf(out, " %.4f/%.4f", c.NDCG, c.Recall)
		}
		printf(out, "  |")
		for f := range row.Test {
			a, b := r[1].Rows[n].Test[f], r[2].Rows[n].Test[f]
			printf(out, " %.4f/%.4f", math.Abs(a.NDCG-b.NDCG), math.Abs(a.Recall-b.Recall))
		}
		printf(out, "\n")
		if n == 0 {
			printf(out, "%-40s", "  people")
			for _, c := range row.Test {
				printf(out, " %13d", c.People)
			}
			printf(out, "\n")
		}
	}
}

// deltasOf writes each weighting's nDCG and recall less the unweighted row's
// of its base, over everyone and in each half, and whether it is ahead by more
// than 0.003 in nDCG at 80% while behind by no more than 0.003 at 3 titles.
func deltasOf(out io.Writer, r [3]measure.Report) {
	const margin = 0.003
	at := map[string]int{}
	for n, row := range r[0].Rows {
		at[row.Name] = n
	}
	printf(out, "\ndifference from the base's unweighted row (nDCG@10/recall@100: lib k=3, k=5, k=10, 80%%); "+
		"then nDCG k=3 and 80%% in each half\n")
	for n, row := range r[0].Rows {
		base, rest, ok := strings.Cut(row.Name, " | ")
		if !ok || rest == "unweighted" {
			continue
		}
		u := at[base+" | unweighted"]
		printf(out, "%-40s", row.Name)
		for f, c := range row.Test {
			b := r[0].Rows[u].Test[f]
			printf(out, " %+.4f/%+.4f", c.NDCG-b.NDCG, c.Recall-b.Recall)
		}
		printf(out, "  |")
		for _, h := range []int{1, 2} {
			for _, f := range []int{0, len(row.Test) - 1} {
				printf(out, " %+.4f", r[h].Rows[n].Test[f].NDCG-r[h].Rows[u].Test[f].NDCG)
			}
		}
		short, long := row.Test[0].NDCG-r[0].Rows[u].Test[0].NDCG,
			row.Test[len(row.Test)-1].NDCG-r[0].Rows[u].Test[len(row.Test)-1].NDCG
		if long > margin && short >= -margin {
			printf(out, "  PASSES")
		}
		printf(out, "\n")
	}
}

// extrasOf writes the extra measures of each row over everyone, and the
// halves' difference of the tail, the bands, sameness, distance and groups.
func extrasOf(out io.Writer, r [3]measure.Report) {
	folds := r[0].Folds
	for f, fold := range folds {
		printf(out, "\n== %s\n%-30s %-13s %-20s %-11s %-13s %-8s %-6s %s\n", fold, "row",
			"tail@20/@100", "nDCG@10 top/mid/low", "reach10/20", "share20/50", "distance", "groups", "two+  largest")
		for _, row := range r[0].Rows {
			x := row.Test[f].Extra
			printf(out, "%-30s %.3f/%.3f   %.3f/%.3f/%.3f  %4d/%-4d  %.3f/%.3f  %.4f ", row.Name,
				x.Tail20, x.Tail100, x.BandNDCG[0], x.BandNDCG[1], x.BandNDCG[2],
				x.Reach10, x.Reach20, x.SetShare[0], x.SetShare[1], x.Distance)
			if x.Grouped > 0 {
				printf(out, "  %.2f  %.3f  %.3f", x.Touched, x.Two, x.Largest)
			}
			if x.Pairs > 0 {
				printf(out, "  overlap20 %.4f", x.Overlap)
			}
			printf(out, "\n")
		}
		x := r[0].Rows[0].Test[f].Extra
		printf(out, "people: tail %d, bands %d/%d/%d, grouped %d, pairs %d\n",
			x.TailPeople, x.BandPeople[0], x.BandPeople[1], x.BandPeople[2], x.Grouped, x.Pairs)
		printf(out, "halves apart (tail@20 tail@100 bands distance groups two+ overlap), largest over the rows:\n")
		var worst [9]float64
		for n := range r[0].Rows {
			a, b := r[1].Rows[n].Test[f].Extra, r[2].Rows[n].Test[f].Extra
			for i, d := range []float64{
				a.Tail20 - b.Tail20, a.Tail100 - b.Tail100,
				a.BandNDCG[0] - b.BandNDCG[0], a.BandNDCG[1] - b.BandNDCG[1], a.BandNDCG[2] - b.BandNDCG[2],
				a.Distance - b.Distance, a.Touched - b.Touched, a.Two - b.Two, a.Overlap - b.Overlap,
			} {
				worst[i] = max(worst[i], math.Abs(d))
			}
		}
		printf(out, "  %.4f %.4f  %.4f/%.4f/%.4f  %.4f  %.3f  %.3f  %.4f\n", worst[0], worst[1], worst[2], worst[3],
			worst[4], worst[5], worst[6], worst[7], worst[8])
	}
}

func experiment(ctx context.Context, o publicOptions, in inputs, st *stages, out io.Writer) error {
	// The leads experiment trains its own.
	if o.experiment == experimentLeads {
		return leadsExperiment(ctx, o, in, st, out)
	}
	if o.experiment == experimentDifferent {
		return differentExperiment(ctx, o, in, st, out)
	}
	b, err := newBench(ctx, in, st)
	if err != nil {
		return err
	}
	w := b.w
	rowed, liked := 0, 0
	for _, l := range w.likes {
		liked += int(l)
		if l >= linear.MinLikes {
			rowed++
		}
	}
	at := o.trainLike
	if at == 0 {
		at = measure.DefaultLike
	}
	printf(out, "experiment %s; trained on likes of %.1f stars and up: %d likes of library titles, %d of %d titles with a row\n",
		o.experiment, at, liked, rowed, len(w.ids))

	cfg := measure.Config{Items: w.items, Library: w.library, Folds: experimentFolds(), Workers: o.workers}
	switch o.experiment {
	case experimentEngine:
		err := engine(ctx, b, cfg, st, out)
		st.write(out)
		return err
	case experimentPooling:
		err := pooling(ctx, b, cfg, st, out)
		st.write(out)
		return err
	case experimentSelect:
		err := selection(ctx, b, cfg, st, out)
		st.write(out)
		return err
	}
	var models []measure.Model
	switch o.experiment {
	case experimentLike:
		models = b.treeRows()
	case experimentWeights:
		models = b.treeRows()
		for _, base := range b.weightedBases() {
			for _, g := range weightings() {
				models = append(models, w.weightedModel(base.name+" | "+g.name, g.weight, base.score))
			}
		}
	case experimentMeasures:
		none, err := b.noneRows()
		if err != nil {
			return err
		}
		models = append([]measure.Model{
			w.model(rowCrowd, gathered(b.lib)), w.model(rowEngine, joined(b.lib, merge.DefaultOptions())),
			w.model("taste", joined(b.lib, merge.TasteOptions())),
			w.model("walk alone", b.walk), w.model("EASE alone", b.easeTop),
		}, none...)
		var note string
		cfg.Extra, note = b.extras()
		printf(out, "%s\n", note)
	}
	var reports [3]measure.Report
	if err := st.run(fmt.Sprintf("evaluate %d rows thrice", len(models)+1), func() (err error) {
		reports, err = thrice(ctx, cfg, w.sets, models)
		return err
	}); err != nil {
		return err
	}
	cellsOf(out, reports)
	switch o.experiment {
	case experimentLike:
		// The halves' own cells: a run at another threshold is compared
		// with this one half by half, over the same people.
		for h, r := range reports[1:] {
			printf(out, "\nhalf %d\n%s", h+1, r)
		}
	case experimentWeights:
		deltasOf(out, reports)
	case experimentMeasures:
		extrasOf(out, reports)
	}
	st.write(out)
	return nil
}
