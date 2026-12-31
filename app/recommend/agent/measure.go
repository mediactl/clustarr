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

package agent

import (
	"cmp"
	"context"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
	"github.com/mediactl/clustarr/pkg/recommend/train"
)

// The models and the fold a training is judged by.
const (
	modelPopularity = "popularity"
	modelJoin       = "join"
	foldFive        = "5"
	// lovedRating is the public rating that stands for the ledger's loved.
	lovedRating = 5
)

// judge scores the held-out people on the model's rows as kept (section 6.2
// step 5): at 3, 5 and 10 titles and 80%, ranked over the library's titles
// that have a crowd row, the people reduced to them (as section 2 does), for
// popularity, each table, the crowd and the join.
//
// measure numbers items by popularity, the most liked first, and breaks ties
// by it; the model's positions ascend by TMDB id. item maps one to the other.
// The engine weighs a person's positives (section 5.1), so the check does too,
// through source.PersonFrom: a public rating of 5 is loved, any other like
// liked, and a like was last touched when it was rated.
//
// No training person is kept, so measure's own popularity row is all ties,
// broken by item: popularity's order.
func judge(ctx context.Context, m *linear.Model, tr *training, popular []uint32, held []measure.Person) (train.Quality, error) {
	n := m.Len()
	pos := make([]int32, n) // item to position
	for i := range pos {
		pos[i] = int32(i)
	}
	slices.SortFunc(pos, func(a, b int32) int { return cmp.Or(cmp.Compare(popular[b], popular[a]), cmp.Compare(a, b)) })
	item := make([]int32, n) // position to item
	for i, p := range pos {
		item[p] = int32(i)
	}
	for _, person := range held {
		for i := range person.Likes {
			person.Likes[i].Item = item[person.Likes[i].Item]
		}
	}

	lastDay := tr.ratings.Last()
	if tr.ratings.LastDay == 0 {
		lastDay = time.Time{}
	}
	lib := source.NewLibrary(m, tr.task.Kind, tr.library, lastDay)
	mask := make([]bool, n)
	for _, title := range tr.library {
		if p, ok := m.Index(int32(title.TmdbID)); ok {
			// A title with no crowd row can never be a hit in a dataset
			// that does not know it: as a candidate it only pushes hits out.
			mask[item[p]] = m.Likes(p) > 0
		}
	}

	merger := merge.New(lib, merge.DefaultOptions())
	ids := make([]string, n) // by position
	for p := range ids {
		ids[p] = lib.TitleID(p)
	}
	type buffers struct {
		watched []recommend.Weighted
		person  source.Person
		ok      []bool
		out     []float32
		sources *source.Scratch
		join    *merge.Scratch
	}
	pool := &sync.Pool{New: func() any {
		return &buffers{ok: make([]bool, n), out: make([]float32, n), sources: lib.NewScratch(), join: merger.NewScratch()}
	}}
	model := func(name string, score func(b *buffers)) measure.Model {
		return measure.Model{Name: name, Score: func(past measure.Past, ok []bool, sc []float32) {
			b := pool.Get().(*buffers)
			defer pool.Put(b)
			b.watched = b.watched[:0]
			for _, e := range past.Liked {
				class := recommend.ClassLiked
				if e.Rating >= lovedRating {
					class = recommend.ClassLoved
				}
				// Only the order of the times is read.
				b.watched = append(b.watched, recommend.Weighted{ID: ids[pos[e.Item]], Class: class, LastAt: time.Unix(0, e.Time)})
			}
			for i, p := range pos {
				b.ok[p] = ok[i]
			}
			b.person, _ = lib.PersonFrom(b.watched, nil, nil)
			b.person.Candidates = b.ok
			clear(b.out)
			score(b)
			for i, p := range pos {
				sc[i] = b.out[p]
			}
		}}
	}
	report, err := measure.Evaluate(ctx, measure.Config{
		Items: n, Library: mask, Workers: runtime.GOMAXPROCS(0),
		Folds: []measure.Fold{{K: 3, Library: true}, {K: 5, Library: true}, {K: 10, Library: true}, {Library: true}},
	}, measure.Sets{Test: held},
		model("ease", func(b *buffers) { m.Score(linear.EASE, b.person.Positives, b.person.Weights, b.out) }),
		model("walk", func(b *buffers) { m.Score(linear.Walk, b.person.Positives, b.person.Weights, b.out) }),
		model("crowd", func(b *buffers) {
			copy(b.out, lib.Gather(source.DefaultOptions(), b.person, b.sources).Crowd)
		}),
		model(modelJoin, func(b *buffers) {
			merger.Scores(merge.Input{Person: b.person}, b.join, b.out)
		}),
	)
	if err != nil {
		return nil, err
	}
	folds := []string{"3", foldFive, "10", "80pct"}
	out := train.Quality{}
	for _, row := range report.Rows {
		cells := map[string]train.Cell{}
		for f, c := range row.Test {
			cells[folds[f]] = train.Cell{NDCG: int(c.NDCG*1e4 + 0.5), Recall: int(c.Recall*1e4 + 0.5), People: c.People}
		}
		out[row.Name] = cells
	}
	return out, nil
}
