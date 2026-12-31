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
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// With every weight 1 the harness's weighted join and fusion are the tree's,
// bit for bit, over made-up tables with titles that have no row.
func TestWeightedJoinIsTheTreesAtWeightOne(t *testing.T) {
	const n = 400
	rng := rand.New(rand.NewSource(5))
	ids, likes, titles := make([]int32, n), make([]uint32, n), make([]recommend.Title, n)
	for i := range n {
		ids[i] = int32(i + 1)
		likes[i] = uint32(rng.Intn(100)) // under linear.MinLikes, no row
		titles[i] = recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, int64(i+1)), Kind: recommend.KindMovie,
			TmdbID: int64(i + 1), Votes: int64(rng.Intn(1000)),
		}
	}
	var tables []*linear.Table
	for _, name := range []string{linear.EASE, linear.Walk, linear.Content} {
		rows := make([][]linear.Neighbor, n)
		for i := range rows {
			all := make([]float32, n)
			for j := range all {
				if j != i && rng.Intn(3) == 0 {
					all[j] = rng.Float32()
				}
			}
			rows[i] = linear.Largest(all, 50)
		}
		table, err := linear.NewTable(name, 50, rows)
		require.NoError(t, err)
		tables = append(tables, table)
	}
	m, err := linear.New(time.Now(), ids, likes, tables...)
	require.NoError(t, err)
	lib := source.NewLibrary(m, recommend.KindMovie, titles, time.Time{})

	o := merge.DefaultOptions()
	for round := range 50 {
		hist := rng.Perm(n)[:rng.Intn(30)]
		ok := make([]bool, n)
		for i := range ok {
			ok[i] = rng.Intn(10) > 0
		}
		ones := make([]float32, len(hist))
		for i := range ones {
			ones[i] = 1
			ok[hist[i]] = false
		}
		want, got := make([]float32, n), make([]float32, n)
		joined(lib, o)(hist, ok, want)
		weightedJoin(lib, m, o, true)(hist, ones, ok, got)
		require.Equal(t, want, got, "the join, round %d", round)

		clear(want)
		clear(got)
		gathered(lib)(hist, ok, want)
		weightedJoin(lib, m, o, false)(hist, ones, ok, got)
		require.Equal(t, want, got, "the fusion, round %d", round)
	}
}

func TestWeightings(t *testing.T) {
	const year = int64(365.25 * 24 * 3600)
	past := []measure.Event{{Item: 1, Rating: 5, Time: 0}, {Item: 2, Rating: 4.5, Time: 2 * year}, {Item: 3, Rating: 4, Time: 4 * year}}
	of := func(f func([]measure.Event, []float32)) []float32 {
		out := make([]float32, len(past))
		f(past, out)
		return out
	}

	assert.Equal(t, []float32{2, 1, 1}, of(loved(2)))
	// Oldest .5, newest 1, even steps.
	assert.Equal(t, []float32{.5, .75, 1}, of(placed(.5)))
	// Two years halve: four years old, two, none.
	assert.InDeltaSlice(t, []float32{.25, .5, 1}, of(aged(2)), 1e-6)
	assert.Equal(t, []float32{1, .75, 1}, of(both(loved(2), placed(.5))))
	one := []float32{0}
	placed(.25)(past[:1], one)
	assert.Equal(t, []float32{1}, one)
	assert.Len(t, weightings(), 1+3+5+15)
}

func TestHalves(t *testing.T) {
	half := halves(measure.Sets{Test: []measure.Person{{ID: 20}, {ID: 40}, {ID: 60}, {ID: 100}}})

	ids := func(s measure.Sets) (out []int64) {
		for _, p := range s.Test {
			out = append(out, p.ID)
		}
		return out
	}
	assert.Equal(t, []int64{40}, ids(half[0]))
	assert.Equal(t, []int64{20, 60, 100}, ids(half[1]))
}

// A model trained at another threshold keeps the universe and the measured
// people, and counts its own likes.
func TestTrainOn(t *testing.T) {
	w := mapping([]int32{30, 10}, map[int32]bool{10: true, 30: true})
	w.universe = []int32{30, 10}
	w.sets = measure.Sets{Train: []measure.Person{{ID: 2, Likes: []measure.Event{{Item: 0}}}}}
	w.likes = []uint32{0, 1}
	// TMDB ids; 99 is outside the universe and person 20 is held out.
	w.trainOn([]measure.Person{
		{ID: 2, Likes: []measure.Event{{Item: 30}, {Item: 10}, {Item: 99}}},
		{ID: 3, Likes: []measure.Event{{Item: 10}}},
		{ID: 20, Likes: []measure.Event{{Item: 10}}},
	})

	assert.Equal(t, []uint32{2, 1}, w.likes, "by position: 10, 30")
	assert.Len(t, w.train, 2)
	assert.Len(t, w.sets.Train, 1)
	var liked [][]int32
	for l := range w.liked {
		liked = append(liked, append([]int32(nil), l...))
	}
	assert.Equal(t, [][]int32{{1, 0}, {0}}, liked)
}
