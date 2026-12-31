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
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/content"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// The public evaluation (ADR-0034, design sections 2 and 9): the tree's
// recommender on public ratings, people split by id, ranked over a library.
//
//	recommend-eval public -ratings movielens-32m.ratings -links links.csv \
//	    -library ids.txt -catalog catalog.jsonl [-votes v.txt] [-features f.txt]
//
// The ratings object is hack/recommend-ratings's. The library ids, the
// catalog and the votes are a household's: keep them out of the tree.
//
// Building it needs gonum (pkg/recommend/linear/ease).

// The universe of the design's tables.
const (
	defaultItems   = 3000
	defaultSupport = linear.MinLikes
)

// holeSeed hides the rows the design hid: each title of the library in five,
// drawn in popularity order.
const holeSeed = 11

// errCheck is a row off its published figure under -check.
var errCheck = errors.New("rows differ from the design's figures")

// errUnmeasured is a published row -check did not measure, without -partial.
var errUnmeasured = errors.New("published rows not measured")

type publicOptions struct {
	ratings, archive, links          string
	library, catalog, votes, feature string
	movies                           string
	items, support, workers          int
	factsSize                        int
	rows                             string
	check, partial, diagnose         bool
	experiment                       string
	trainLike                        float64
	people                           int
}

func parsePublic(args []string, errOut io.Writer) (publicOptions, error) {
	var o publicOptions
	fs := flag.NewFlagSet("recommend-eval public", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&o.ratings, "ratings", "", "the compact ratings object")
	fs.StringVar(&o.archive, "archive", "", "the dataset's archive, compacted first, instead of -ratings")
	fs.StringVar(&o.links, "links", "", "the dataset's links.csv, to break ties of popularity by movieId (-archive holds its own)")
	fs.StringVar(&o.library, "library", "", "the library's TMDB ids")
	fs.StringVar(&o.catalog, "catalog", "", "the catalog bucket's values, one title's JSON a line")
	fs.StringVar(&o.votes, "votes", "", "'tmdb votes ...' lines in place of the catalog's votes")
	fs.StringVar(&o.feature, "features", "", "'tmdb token ...' lines: adds the rows of the reference's token encoder")
	fs.IntVar(&o.items, "items", defaultItems, "the most liked N titles are the universe")
	fs.IntVar(&o.support, "support", defaultSupport, "the fewest training likes a library title outside them needs")
	fs.IntVar(&o.workers, "workers", 0, "CPUs used; 0 for all")
	fs.IntVar(&o.factsSize, "facts-size", 2200, "also time the facts table at this many titles (0: not)")
	fs.StringVar(&o.rows, "rows", "", "run only the rows whose name matches this expression")
	fs.BoolVar(&o.check, "check", false, "fail when a row is off the design's figures")
	fs.BoolVar(&o.partial, "partial", false, "with -check, pass though some published rows were not measured (no -features, or -rows)")
	fs.BoolVar(&o.diagnose, "diagnose", false, "add the controls that say where a hidden-row difference comes from")
	fs.StringVar(&o.experiment, "experiment", "", "run an experiment in place of the design's rows: "+
		"weights, like, measures, pooling, select, engine, leads or different")
	fs.StringVar(&o.movies, "movies", "", "with -experiment different, the dataset's directory (movies.csv, tags.csv): "+
		"a stand-in library and catalog made from it, in place of -library and -catalog")
	fs.IntVar(&o.people, "people", 0, "with -experiment leads or different, measure that many held-out people spread over all; 0 for all")
	fs.Float64Var(&o.trainLike, "train-like", 0, "with -experiment, the lowest rating the models are trained on as a like; "+
		"held-out people, the universe and popularity stay at 4 (0: 4)")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	standIn := o.movies != "" && o.experiment == experimentDifferent && o.library == "" && o.catalog == ""
	if (o.ratings == "") == (o.archive == "") || !standIn && (o.library == "" || o.catalog == "") {
		fs.Usage()
		return o, errors.New("need one of -ratings and -archive, and -library and -catalog")
	}
	switch {
	case o.movies != "" && !standIn:
		return o, errors.New("-movies is for -experiment different, in place of -library and -catalog")
	case o.experiment != "" && !slices.Contains(experimentNames, o.experiment):
		return o, fmt.Errorf("-experiment: one of %s", strings.Join(experimentNames, ", "))
	case o.experiment != "" && (o.check || o.rows != ""):
		return o, errors.New("-experiment takes neither -check nor -rows")
	case o.trainLike != 0 && o.experiment == "":
		return o, errors.New("-train-like needs -experiment")
	}
	return o, nil
}

// inputs is what the flags name, read.
type inputs struct {
	world    *world
	catalog  []recommend.Title
	votes    map[int32]int64 // nil: the catalog's
	features [][]string      // nil: no tokens encoder
}

func load(ctx context.Context, o publicOptions, st *stages) (inputs, error) {
	var in inputs
	var library map[int32]bool
	var err error
	if o.movies == "" {
		if library, err = readIDs(o.library); err != nil {
			return in, err
		}
		if in.catalog, err = readCatalog(o.catalog); err != nil {
			return in, err
		}
	}
	if o.votes != "" {
		if in.votes, err = readVotes(o.votes); err != nil {
			return in, err
		}
	}
	if o.feature != "" {
		if in.features, err = readFields(o.feature); err != nil {
			return in, err
		}
	}
	path := o.ratings
	if o.archive != "" {
		dir, err := os.MkdirTemp("", "recommend-eval-*")
		if err != nil {
			return in, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if err := st.run("compact archive", func() (err error) {
			path, err = compactArchive(ctx, o.archive, dir)
			return err
		}); err != nil {
			return in, err
		}
	}
	movie, err := readOrder(o.links, o.archive)
	if err != nil {
		return in, err
	}
	order := func(tmdb int32) int64 {
		if m, ok := movie[tmdb]; ok {
			return m
		}
		return int64(tmdb)
	}
	err = st.run("ratings and universe", func() error {
		people, err := readPeople(path)
		if err != nil {
			return err
		}
		if o.movies != "" {
			library = standInLibrary(people, order, o.items)
		}
		in.world, err = newWorld(people, library, order, o.items, o.support)
		if err != nil {
			return err
		}
		if o.movies != "" {
			votes := map[int32]int64{}
			for p, id := range in.world.ids {
				votes[id] = int64(in.world.likes[p])
			}
			if in.catalog, err = standInCatalog(o.movies, movie, votes); err != nil {
				return err
			}
		}
		if o.trainLike == 0 {
			return err
		}
		again, err := readPeopleAt(path, o.trainLike)
		if err != nil {
			return err
		}
		in.world.trainOn(again)
		return nil
	})
	return in, err
}

// tables are what the trainers make of the library.
type tables struct {
	ease, walk, walk4 *linear.Table
	full              []float32 // EASE's every weight, for the harness
}

func train(w *world, st *stages) (tables, error) {
	var t tables
	n := len(w.ids)
	var m *gram.Matrix
	if err := st.run("gram count", func() (err error) {
		m, err = gram.Count(n, w.liked)
		return err
	}); err != nil {
		return t, err
	}
	whole := &gram.Matrix{N: m.N, G: slices.Clone(m.G), Likes: m.Likes}
	if err := st.run("EASE solve and rows", func() error {
		rows, err := ease.Rows(m, ease.Lambda, ease.K, 0)
		if err != nil {
			return err
		}
		t.ease, err = linear.NewTable(linear.EASE, ease.K, rows)
		return err
	}); err != nil {
		return t, err
	}
	b, err := ease.Solve(whole, ease.Lambda)
	if err != nil {
		return t, err
	}
	t.full = make([]float32, len(b))
	for i, v := range b {
		t.full[i] = float32(v)
	}
	err = st.run("walk count and rows", func() error {
		cooc, err := gram.Walk(n, walk.Alpha, w.liked)
		if err != nil {
			return err
		}
		if t.walk, err = linear.NewTable(linear.Walk, walk.K, walk.Rows(cooc, walk.Beta, walk.K, 0)); err != nil {
			return err
		}
		t.walk4, err = linear.NewTable(linear.Walk, walk.K, walk.Rows(cooc, 0.4, walk.K, 0))
		return err
	})
	return t, err
}

// contentTables is one encoder's two tables: the file's 100 neighbours, and
// every title, which the design's content rows were measured with.
type contentTables struct {
	name      string // the rows' suffix
	top, full *linear.Table
}

func encode(ctx context.Context, name, short string, n int, encoder func() content.Encoder, st *stages) (contentTables, error) {
	c := contentTables{name: short}
	var e content.Encoder
	if err := st.run(name+" table, k=100", func() (err error) {
		e = encoder()
		c.top, err = content.Table(ctx, n, e, content.DefaultNeighbours)
		return err
	}); err != nil {
		return c, err
	}
	err := st.run(name+" table, every title", func() (err error) {
		c.full, err = content.Table(ctx, n, e, max(1, min(n-1, linear.MaxK)))
		return err
	})
	return c, err
}

// timeFacts times the facts table at size titles, the catalog's films copied
// under ids of their own until there are enough.
func timeFacts(ctx context.Context, catalog []recommend.Title, size int, st *stages) error {
	var films []recommend.Title
	for _, t := range catalog {
		if t.Kind == recommend.KindMovie {
			films = append(films, t)
		}
	}
	if size <= 0 || len(films) == 0 {
		return nil
	}
	all := slices.Clone(catalog)
	ids := make([]int32, 0, size)
	for i := 0; len(ids) < size; i++ {
		t := films[i%len(films)]
		if i >= len(films) {
			t.TmdbID += int64(i/len(films)) * 100_000_000
			t.ID = recommend.TitleID(recommend.KindMovie, t.TmdbID)
			all = append(all, t)
		}
		ids = append(ids, int32(t.TmdbID))
	}
	return st.run(fmt.Sprintf("facts table at %d, k=100", size), func() error {
		_, err := content.Table(ctx, size, content.NewFacts(recommend.KindMovie, ids, all), content.DefaultNeighbours)
		return err
	})
}

// written is a model made, written as a file and loaded back: every row that
// reads a model reads the loaded one.
func written(w *world, likes []uint32, ts ...*linear.Table) (*linear.Model, int, error) {
	m, err := linear.New(time.Now(), w.ids, likes, ts...)
	if err != nil {
		return nil, 0, err
	}
	var b bytes.Buffer
	if err := m.Write(&b); err != nil {
		return nil, 0, err
	}
	size := b.Len()
	m, err = linear.Load(&b, int64(size))
	return m, size, err
}

// row is one line of the report.
type row struct {
	name    string
	score   scorer
	control bool // a diagnostic that -check does not judge
}

// controls names a diagnostic row after the row it repeats.
const (
	suffixFull   = " [full]"
	suffixThin   = " [thin]"
	suffixLeft   = " [left]"
	suffixSummed = " [left+0]"
)

func controlled(name string) string {
	name, _, _ = strings.Cut(name, " [")
	return name
}

// scaledLog is log(1+v) of each position, the least 0 and the greatest 1.
func scaledLog(v []float64) []float32 {
	out := make([]float32, len(v))
	lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
	for p, x := range v {
		out[p] = float32(math.Log(1 + x))
		lo, hi = min(lo, out[p]), max(hi, out[p])
	}
	for p := range out {
		if hi > lo {
			out[p] = (out[p] - lo) / (hi - lo)
		} else {
			out[p] = 0
		}
	}
	return out
}

// hidden draws the positions whose rows are hidden, in popularity order.
func hidden(w *world) []bool {
	cold := make([]bool, len(w.ids))
	rng := rand.New(rand.NewSource(holeSeed))
	for _, p := range w.pos {
		if p >= 0 && rng.Intn(5) == 0 {
			cold[p] = true
		}
	}
	return cold
}

// build makes every row, in the order of the design's section 2.
func build(ctx context.Context, o publicOptions, in inputs, st *stages, out io.Writer) ([]row, error) {
	w := in.world
	n := len(w.ids)
	t, err := train(w, st)
	if err != nil {
		return nil, err
	}

	var encoders []contentTables
	if in.features != nil {
		c, err := encode(ctx, "tokens", "tok", n, func() content.Encoder { return newTokens(in.features, w.ids) }, st)
		if err != nil {
			return nil, err
		}
		encoders = append(encoders, c)
	}
	facts, err := encode(ctx, "facts", "facts", n, func() content.Encoder {
		return content.NewFacts(recommend.KindMovie, w.ids, in.catalog)
	}, st)
	if err != nil {
		return nil, err
	}
	encoders = append(encoders, facts)
	if err := timeFacts(ctx, in.catalog, o.factsSize, st); err != nil {
		return nil, err
	}

	likeVotes := make(map[int32]int64, n)
	for p, id := range w.ids {
		likeVotes[id] = int64(w.likes[p])
	}
	byVotes := libraryTitles(in.catalog, w.ids, in.votes)
	byLikes := libraryTitles(in.catalog, w.ids, likeVotes)
	votes := make([]float64, n)
	for p := range byVotes {
		votes[p] = float64(max(byVotes[p].Votes, 0))
	}
	prior := scaledLog(votes)

	cold := hidden(w)
	warmLikes := slices.Clone(w.likes)
	nCold := 0
	for p := range cold {
		if cold[p] {
			warmLikes[p] = 0
			nCold++
		}
	}
	printf(out, "hidden rows: %d of %d library titles\n", nCold, n)

	var fail error
	model := func(likes []uint32, ts ...*linear.Table) *linear.Model {
		m, _, err := written(w, likes, ts...)
		fail = errors.Join(fail, err)
		return m
	}
	lib := func(m *linear.Model, titles []recommend.Title) *source.Library {
		return source.NewLibrary(m, recommend.KindMovie, titles, time.Time{})
	}
	var crowdModel *linear.Model
	if err := st.run("file write and load", func() error {
		var size int
		var err error
		crowdModel, size, err = written(w, w.likes, t.ease, t.walk, facts.top)
		printf(out, "model file, facts at 100: %.2f MiB\n", float64(size)/(1<<20))
		return err
	}); err != nil {
		return nil, err
	}
	walk4 := model(w.likes, t.walk4)

	full := dense(n, t.full)
	walk6 := sums(crowdModel, linear.Walk)
	thinEASE := sums(crowdModel, linear.EASE)
	share := byLength(source.DefaultKappa)
	crowdFull := w.fused(walk6, full, share, candidates)
	crowdThin := w.fused(walk6, thinEASE, share, candidates)

	rows := []row{
		{name: rowWalk4, score: sums(walk4, linear.Walk)},
		{name: rowWalk6, score: walk6},
		{name: rowEASE, score: full},
		{name: rowEASETop, score: dense(n, largest(n, t.full, ease.K))},
		{name: rowEASEThin, score: thinEASE},
		{name: rowEqual, score: w.fused(full, sums(walk4, linear.Walk), equalShares, candidates)},
		{name: rowFull10, score: crowdFull},
		{name: rowFull20, score: w.fused(walk6, full, byLength(20), candidates)},
		{name: rowCrowd, score: gathered(lib(crowdModel, byVotes))},
	}
	add := func(name string, s scorer) { rows = append(rows, row{name: name, score: s}) }

	// Content alone, the join's weights and the engine in file form.
	for _, c := range encoders {
		centroid := model(w.likes, t.ease, t.walk, c.full)
		engine := model(w.likes, t.ease, t.walk, c.top)
		if fail != nil {
			return nil, fail
		}
		name := c.name
		if name == "tok" {
			name = "tokens"
		}
		add(name+" alone", sums(centroid, linear.Content))
		add(name+" alone top100", sums(engine, linear.Content))
		if c.name == "tok" {
			for _, j := range []struct {
				name  string
				alpha float32
			}{{rowJoin90, .9}, {rowJoin80, .8}, {rowJoin65, .65}, {rowJoin50, .5}} {
				add(j.name, w.weighted(j.alpha, 0, 0, nil, nil, crowdFull, sums(centroid, linear.Content)))
			}
		}
		add("engine "+name, joined(lib(engine, byVotes), merge.DefaultOptions()))
	}

	// The controls of the hidden-row rows, from the reference's arithmetic
	// to the tree's one difference at a time: every weight of EASE; its 100
	// largest; hidden titles left out of the fusion, not ranked in it and
	// zeroed after; and no place in it for a title of no sum.
	warm := func(ok []bool, p int, _ float32) bool { return ok[p] && !cold[p] }
	summed := func(ok []bool, p int, v float32) bool { return ok[p] && !cold[p] && v > 0 }
	controls := []struct {
		suffix string
		crowd  scorer
	}{
		{suffixFull, without(cold, crowdFull)},
		{suffixThin, without(cold, crowdThin)},
		{suffixLeft, without(cold, w.fused(walk6, thinEASE, share, warm))},
		{suffixSummed, without(cold, w.fused(walk6, thinEASE, share, summed))},
	}

	// Titles with no row.
	with := func(set func(*merge.Options)) merge.Options {
		opts := merge.DefaultOptions()
		set(&opts)
		return opts
	}
	for e, c := range encoders {
		holed := model(warmLikes, t.ease, t.walk, c.full)
		centroid := model(w.likes, c.full)
		if fail != nil {
			return nil, fail
		}
		contents := sums(centroid, linear.Content)
		// alpha, beta and wc are opts as the controls take them.
		type hole struct {
			name            string
			titles          []recommend.Title
			opts            merge.Options
			alpha, beta, wc float32
		}
		votesAt := func(name string, beta float32) hole {
			return hole{name + c.name, byVotes, with(func(o *merge.Options) {
				o.PriorWeight, o.PriorContentWeight, o.ColdScale = 1, 0, beta
			}), .9, beta, 0}
		}
		// The design's "0.75 x content" was measured with the crowd at 0.8,
		// not 0.9, on a title with a row.
		holes := []hole{
			{rowContent75 + c.name, byVotes, with(func(o *merge.Options) {
				o.CrowdWeight, o.ContentWeight = .8, .2
				o.PriorWeight, o.PriorContentWeight, o.ColdScale = 0, 1, .75
			}), .8, .75, 1},
			votesAt(rowVotes35, .35), votesAt(rowVotes50, .5), votesAt(rowVotes75, .75),
			{rowMixVotes + c.name, byVotes, merge.DefaultOptions(), .9, .5, .15},
			{rowMixLikes + c.name, byLikes, merge.DefaultOptions(), .9, .5, .15},
		}
		if e == 0 {
			nothing := with(func(o *merge.Options) {
				o.CrowdWeight, o.ContentWeight, o.PriorWeight, o.PriorContentWeight = 1, 0, 0, 0
			})
			add(rowNothing, joined(lib(holed, byVotes), nothing))
			if o.diagnose {
				for _, k := range controls {
					rows = append(rows, row{rowNothing + k.suffix, k.crowd, true})
				}
			}
		}
		for _, h := range holes {
			add(h.name, joined(lib(holed, h.titles), h.opts))
			if !o.diagnose || e > 0 {
				continue
			}
			p := prior
			if strings.HasPrefix(h.name, rowMixLikes) {
				likes := make([]float64, n)
				for q := range likes {
					likes[q] = float64(w.likes[q])
				}
				p = scaledLog(likes)
			}
			for _, k := range controls {
				rows = append(rows, row{h.name + k.suffix, w.weighted(h.alpha, h.beta, h.wc, cold, p, k.crowd, contents), true})
			}
		}
	}

	// A library with no crowd model: the prior and a share of content.
	for e, c := range encoders {
		m := model(w.likes, c.full)
		if fail != nil {
			return nil, fail
		}
		for _, prior := range []struct {
			name   string
			titles []recommend.Title
		}{{rowNoneLikes, byLikes}, {rowNoneVotes, byVotes}} {
			for _, share := range []struct {
				name string
				v    float32
			}{{"+0", 0}, {"+.15 ", .15}, {"+.3 ", .3}} {
				name := prior.name + share.name
				if share.v > 0 {
					name += c.name
				} else if e > 0 {
					continue
				}
				add(name, joined(lib(m, prior.titles), with(func(o *merge.Options) {
					o.PriorWeight, o.PriorContentWeight = 1-share.v, share.v
				})))
			}
		}
	}
	return rows, fail
}

func public(ctx context.Context, args []string, out, errOut io.Writer) error {
	o, err := parsePublic(args, errOut)
	if err != nil {
		return err
	}
	var only *regexp.Regexp
	if o.rows != "" {
		if only, err = regexp.Compile(o.rows); err != nil {
			return fmt.Errorf("-rows: %w", err)
		}
	}
	if o.workers > 0 {
		defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(o.workers))
	}
	st := &stages{}
	in, err := load(ctx, o, st)
	if err != nil {
		return err
	}
	w := in.world
	printf(out, "universe %d, library %d; train %d, test %d people\n",
		w.items, len(w.ids), len(w.sets.Train), len(w.sets.Test))
	if o.experiment != "" {
		return experiment(ctx, o, in, st, out)
	}
	rows, err := build(ctx, o, in, st, out)
	if err != nil {
		return err
	}
	var models []measure.Model
	control := map[string]bool{}
	for _, r := range rows {
		if only != nil && !only.MatchString(r.name) {
			continue
		}
		models = append(models, w.model(r.name, r.score))
		control[r.name] = r.control
	}
	// The design's cells are the library's folds; its "distinct titles in
	// everyone's top ten" was counted on the fold of five over every title,
	// which measure reports when it is there.
	folds := []measure.Fold{{K: 3, Library: true}, {K: 5, Library: true}, {K: 10, Library: true}, {Library: true}, {K: 5}}
	var report measure.Report
	if err := st.run(fmt.Sprintf("evaluate %d rows", len(models)+1), func() (err error) {
		report, err = measure.Evaluate(ctx, measure.Config{
			Items: w.items, Library: w.library, Folds: folds, Workers: o.workers,
		}, w.sets, models...)
		return err
	}); err != nil {
		return err
	}
	printf(out, "\ntest people; nDCG@10 of the next ten (of the last fifth for 80%%) / recall@100 of everything later\n"+
		"(h) is the harness's arithmetic, every other row the tree's; \"tok\" is the reference's token encoder,\n"+
		"\"facts\" the tree's likeness (experiment 1)\n%s", report)
	failed := compare(out, report, published, control, tolerance)
	distinct(out, report)
	st.write(out)
	if !o.check {
		return nil
	}
	missing := unmeasured(report, published, control)
	if len(missing) > 0 {
		printf(out, "\nnot measured: %s\n", strings.Join(missing, "; "))
	}
	return verdict(failed, missing, o.partial)
}

func runPublic(args []string) {
	err := public(context.Background(), args, os.Stdout, os.Stderr)
	switch {
	case errors.Is(err, flag.ErrHelp):
	case err != nil:
		fail(err)
	}
}
