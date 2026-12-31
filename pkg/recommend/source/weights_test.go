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

package source

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// Section 5.1: a positive weighs 2 if loved, else 1, times its place among the
// positives by last touch, 1 for the newest falling in a line to .5.
func TestPersonFromWeighsThePositives(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, 1, n, 0, 0, 0, 0, time.UTC) }
	liked := func(id string, at int) recommend.Weighted {
		return recommend.Weighted{ID: id, Class: recommend.ClassLiked, LastAt: day(at)}
	}
	loved := func(id string, at int) recommend.Weighted {
		return recommend.Weighted{ID: id, Class: recommend.ClassLoved, LastAt: day(at)}
	}
	untimed := func(id string, c recommend.Class) recommend.Weighted {
		return recommend.Weighted{ID: id, Class: c, Finished: true}
	}
	l := NewLibrary(model(t, 6, nil), recommend.KindMovie, films(6), time.Time{})
	for name, tc := range map[string]struct {
		watched []recommend.Weighted
		at      []int
		weights []float32
	}{
		"one positive is the newest": {[]recommend.Weighted{liked("m2", 1)}, []int{1}, []float32{1}},
		"one loved":                  {[]recommend.Weighted{loved("m2", 1)}, []int{1}, []float32{2}},
		"places fall in a line": {
			[]recommend.Weighted{liked("m1", 9), liked("m2", 1), liked("m3", 5)},
			[]int{0, 1, 2},
			[]float32{1, .5, .75},
		},
		"loved doubles its place": {
			[]recommend.Weighted{loved("m1", 1), liked("m2", 5), loved("m3", 9)},
			[]int{0, 1, 2},
			[]float32{1, .75, 2},
		},
		"a rating is a touch": {
			[]recommend.Weighted{
				{ID: "m1", Class: recommend.ClassLiked, LastAt: day(1), Rated: true, RatedAt: day(9)},
				liked("m2", 5),
			},
			[]int{0, 1},
			[]float32{1, .5},
		},
		"no time takes the oldest place": {
			[]recommend.Weighted{
				liked("m1", 9), liked("m2", 5), untimed("m3", recommend.ClassSeen), untimed("m4", recommend.ClassWanted),
			},
			[]int{0, 1, 2, 3},
			[]float32{1, .5 + .5*2/3, .5, .5},
		},
		"the same moment places by id": {
			[]recommend.Weighted{liked("m3", 1), liked("m2", 1)},
			[]int{1, 2},
			[]float32{.5, 1},
		},
		"a title named twice counts once": {
			[]recommend.Weighted{liked("m1", 1), loved("m1", 9), liked("m2", 5)},
			[]int{0, 1},
			[]float32{2, .5},
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, h := l.PersonFrom(tc.watched, nil, nil)
			assert.Equal(t, tc.at, p.Positives)
			assert.InDeltaSlice(t, tc.weights, p.Weights, 1e-6)
			assert.Equal(t, len(tc.at), h.Positive)
		})
	}
}

// The weight multiplies the title's row in each of the three tables, whatever
// order the positives are given in.
func TestGatherWeighsEveryTable(t *testing.T) {
	r := rows{0: {{Index: 2, Weight: 1}}, 1: {{Index: 3, Weight: 1}}}
	l := NewLibrary(model(t, 4, nil,
		table(t, linear.EASE, 4, r), table(t, linear.Walk, 4, r), table(t, linear.Content, 4, r),
	), recommend.KindMovie, films(4), time.Time{})
	p := Person{Positives: []int{1, 0}, Weights: []float32{.5, 2}, Candidates: mask(4, 2, 3)}

	v := l.Gather(DefaultOptions(), p, l.NewScratch())

	assert.Equal(t, []float32{2, .5}, v.Weights)
	assert.Equal(t, []float32{2, .5}, v.RowWeights)
	assert.Equal(t, []float32{0, 0, 2, .5}, v.Content)
	assert.Equal(t, []int32{0, 0, 1, 2}, v.EaseRank)
	assert.Equal(t, []int32{0, 0, 1, 2}, v.WalkRank)

	p.Weights = []float32{2, .5}
	v = l.Gather(DefaultOptions(), p, l.NewScratch())
	assert.Equal(t, []int32{0, 0, 2, 1}, v.EaseRank)

	p.Weights = []float32{1}
	assert.PanicsWithValue(t, "source: one weight for each positive", func() { l.Gather(DefaultOptions(), p, l.NewScratch()) })
}
