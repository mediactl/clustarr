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
	"io"
	"slices"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// -experiment engine scores the held-out people through the engine's own path,
// with no arithmetic of the harness's: a person's likes go to
// source.Library.PersonFrom as the taste ledger's records, and the answer to
// merge.Scores (a library with a crowd model) or merge.Order (one with none,
// whose turns are an order of their own). It says whether what ships gives what
// -experiment select and pooling measured.

// The rows of the lists a library with no crowd model is shown: weighted,
// with the franchise cap, summed and in turns.
const (
	rowShippedSum   = "none sum weighted"
	rowShippedTurns = "none turns weighted"
)

// pairedOf writes the second row's nDCG@10 and recall@100 less the first's on
// one fold, over everyone and in each half of the people. The people are the
// same for both rows, so it is the paired difference.
func pairedOf(out io.Writer, r [3]measure.Report, fold measure.Fold, first, second string) {
	f := slices.Index(r[0].Folds, fold)
	printf(out, "\n%s less %s, %s (ndcg/recall: everyone, each half):", second, first, fold)
	for _, report := range r {
		row := func(name string) measure.Cell {
			n := slices.IndexFunc(report.Rows, func(row measure.Result) bool { return row.Name == name })
			return report.Rows[n].Test[f]
		}
		a, b := row(first), row(second)
		printf(out, " %+.4f/%+.4f", b.NDCG-a.NDCG, b.Recall-a.Recall)
	}
	printf(out, "\n")
}

// lovedRating is the public rating that stands for the ledger's loved.
const lovedRating = 5

// engineModel puts the engine under measure. weighed false takes PersonFrom's
// weights away. listed asks for the list (merge.Order: caps, reserved places
// and turns) and scores it by place; otherwise the join's scores are read.
func (w *world) engineModel(name string, lib *source.Library, o merge.Options, weighed, listed bool) measure.Model {
	m := merge.New(lib, o)
	ids := make([]string, len(w.ids))
	for p := range ids {
		ids[p] = lib.TitleID(p)
	}
	type room struct {
		watched []recommend.Weighted
		ok      []bool
		out     []float32
		order   []int32
		join    *merge.Scratch
	}
	pool := &sync.Pool{New: func() any {
		return &room{ok: make([]bool, len(ids)), out: make([]float32, len(ids)), join: m.NewScratch()}
	}}
	return measure.Model{Name: name, Score: func(past measure.Past, ok []bool, sc []float32) {
		r := pool.Get().(*room)
		defer pool.Put(r)
		r.watched = r.watched[:0]
		for _, e := range past.Liked {
			p := w.pos[e.Item]
			if p < 0 {
				continue
			}
			class := recommend.ClassLiked
			if e.Rating >= lovedRating {
				class = recommend.ClassLoved
			}
			r.watched = append(r.watched, recommend.Weighted{ID: ids[p], Class: class, LastAt: time.Unix(e.Time, 0)})
		}
		for p, i := range w.item {
			r.ok[p] = ok[i]
		}
		person, _ := lib.PersonFrom(r.watched, nil, nil)
		person.Candidates = r.ok
		if !weighed {
			person.Weights = nil
		}
		clear(r.out)
		if listed {
			r.order = m.Order(merge.Input{Person: person}, r.join, r.order)
			for at, p := range r.order {
				r.out[p] = float32(len(r.order) - at)
			}
		} else {
			m.Scores(merge.Input{Person: person}, r.join, r.out)
		}
		for p, i := range w.item {
			sc[i] = r.out[p]
		}
	}}
}

func engine(ctx context.Context, b *bench, cfg measure.Config, st *stages, out io.Writer) error {
	w := b.w
	x, note := b.extras()
	bare, _, err := written(w, w.likes, b.facts.top)
	if err != nil {
		return err
	}
	none := source.NewLibrary(bare, recommend.KindMovie, b.byVotes, time.Time{})
	o := merge.DefaultOptions()
	summed, uncapped := o, o
	summed.Turns = 0
	uncapped.FranchiseMax = 0
	uncappedSum := summed
	uncappedSum.FranchiseMax = 0

	models := []measure.Model{
		w.model("engine tree unweighted", joined(b.lib, o)),
		w.engineModel("engine unweighted", b.lib, o, false, false),
		w.engineModel("engine weighted", b.lib, o, true, false),
		w.weightedModel("engine r5=2 + place r=.5 (harness)", both(loved(2), placed(.5)),
			weightedJoin(b.lib, b.crowd, o, true)),
	}
	for _, v := range []struct {
		name    string
		o       merge.Options
		weighed bool
	}{
		{"none sum unweighted no cap", uncappedSum, false},
		{"none turns unweighted no cap", uncapped, false},
		{"none sum unweighted", summed, false},
		{"none turns unweighted", o, false},
		{rowShippedSum, summed, true},
		{rowShippedTurns, o, true},
	} {
		models = append(models, w.engineModel(v.name, none, v.o, v.weighed, true))
	}
	printf(out, "%s\n", note)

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
		pairedOf(out, r, fold, rowShippedSum, rowShippedTurns)
	}
	return nil
}
