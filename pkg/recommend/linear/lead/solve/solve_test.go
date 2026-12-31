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

package solve_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"iter"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead/solve"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// The library is titles 10, 20 and 30, the leads 15, 40 and 50: the universe
// is 10, 20, 30, 15, 40, 50. Title 50 is liked once, under the floor of 3.
func setup(t *testing.T) (*linear.Model, *solve.Universe, solve.Params, solve.People, [][]int32) {
	t.Helper()
	m, err := linear.New(time.UnixMilli(5), []int32{10, 20, 30}, []uint32{9, 9, 9})
	require.NoError(t, err)
	// In any order, one twice, and one the model holds.
	u := solve.NewUniverse(m, []int32{50, 40, 20, 15, 40})
	require.Equal(t, 6, u.Len())
	for at, id := range []int32{10, 20, 30, 15, 40, 50} {
		p, ok := u.Position(id)
		require.True(t, ok)
		require.Equal(t, int32(at), p)
	}
	_, ok := u.Position(99)
	require.False(t, ok)

	var liked [][]int32
	add := func(times int, titles ...int32) {
		for range times {
			liked = append(liked, titles)
		}
	}
	add(9, 0, 3)
	add(3, 0, 1, 3, 4)
	add(7, 1, 2)
	add(2, 2, 3)
	add(5, 3, 4)
	add(1, 0, 5)
	p := solve.Defaults()
	// Beta apart from Alpha, or the walk is symmetric and no direction shows.
	p.MinLikes, p.Lambda, p.Beta = 3, 2, 0.4
	people := func(count func(iter.Seq[[]int32]) error) error {
		return count(slices.Values(liked))
	}
	return m, u, p, people, liked
}

func TestDefaultsAreTheModels(t *testing.T) {
	assert.Equal(t, solve.Params{
		Lambda: ease.Lambda, EaseK: ease.K, Alpha: walk.Alpha, Beta: walk.Beta,
		WalkK: walk.K, MinLikes: linear.MinLikes,
	}, solve.Defaults())
}

// TestBuild holds each lead's row against the model's own trainers over the
// same people: a lead's weight from a library title is that title's row at the
// lead, and nothing but a library title stands in it.
func TestBuild(t *testing.T) {
	m, u, p, people, liked := setup(t)
	got, err := solve.Build(u, p, people)
	require.NoError(t, err)
	require.Equal(t, 3, got.Len())
	assert.Equal(t, []int32{15, 40, 50}, []int32{got.ID(0), got.ID(1), got.ID(2)})
	assert.Equal(t, []uint32{19, 8, 0}, []uint32{got.Likes(0), got.Likes(1), got.Likes(2)})
	assert.Equal(t, m.Built(), got.Built())

	w, err := gram.Walk(u.Len(), p.Alpha, slices.Values(liked))
	require.NoError(t, err)
	g, err := gram.Count(u.Len(), slices.Values(liked))
	require.NoError(t, err)
	easeRows, err := ease.Rows(g, p.Lambda, 10, p.MinLikes)
	require.NoError(t, err)
	walkRows := walk.Rows(w, p.Beta, 10, p.MinLikes)
	at := func(rows [][]linear.Neighbor, i, j int) float32 {
		for _, e := range rows[i] {
			if int(e.Index) == j {
				return e.Weight
			}
		}
		return 0
	}
	require.NotEqual(t, at(easeRows, 0, 3), at(easeRows, 3, 0), "the fixture must tell the directions apart")
	require.NotEqual(t, at(walkRows, 0, 3), at(walkRows, 3, 0))

	// Each library title alone, and the two tables' values through Score: with
	// one positive EASE has 1/11 of the say.
	o := source.DefaultOptions()
	for i := range 3 {
		scored := got.Score(o, source.Person{Positives: []int{i}})
		spoken := map[int32]bool{}
		for _, x := range scored {
			spoken[x.ID] = true
		}
		for l, id := range []int32{15, 40, 50} {
			want := at(easeRows, i, 3+l) > 0 || at(walkRows, i, 3+l) > 0
			assert.Equal(t, want, spoken[id], "title %d, lead %d", i, id)
		}
	}
	var b bytes.Buffer
	require.NoError(t, got.Write(&b))
	// The weights themselves, read from the file: ease's table, then the
	// walk's, after three ids and likes.
	file := b.Bytes()
	off := 32 + 8*3
	for _, table := range []struct {
		k    int
		rows [][]linear.Neighbor
	}{{p.EaseK, easeRows}, {p.WalkK, walkRows}} {
		indices := file[off+24:]
		weights := indices[4*3*table.k:]
		for l := range 3 {
			var want []linear.Neighbor
			for i := range 3 {
				if v := at(table.rows, i, 3+l); v > 0 {
					want = append(want, linear.Neighbor{Index: uint32(i), Weight: v})
				}
			}
			slices.SortFunc(want, func(a, b linear.Neighbor) int {
				if a.Weight > b.Weight {
					return -1
				}
				return 1
			})
			var have []linear.Neighbor
			for q := range table.k {
				e := l*table.k + q
				if v := float32frombytes(weights[4*e:]); v > 0 {
					have = append(have, linear.Neighbor{Index: uint32frombytes(indices[4*e:]), Weight: v})
				}
			}
			assert.Equal(t, want, have, "lead row %d", l)
		}
		off += 24 + 8*3*table.k
	}
	require.Len(t, file, off)

	again, err := solve.Build(u, p, people)
	require.NoError(t, err)
	var c bytes.Buffer
	require.NoError(t, again.Write(&c))
	assert.Equal(t, file, c.Bytes())
}

func TestBuildCutsToK(t *testing.T) {
	_, u, p, people, _ := setup(t)
	p.EaseK, p.WalkK = 1, 1
	got, err := solve.Build(u, p, people)
	require.NoError(t, err)
	for _, x := range got.Score(source.DefaultOptions(), source.Person{Positives: []int{0, 1, 2}}) {
		assert.LessOrEqual(t, x.Evidence, 2, "one neighbour a table")
	}
}

func TestBuildAnswersTheReadersError(t *testing.T) {
	_, u, p, _, liked := setup(t)
	broken := errors.New("broken")
	for _, fail := range []int{1, 2} {
		calls := 0
		_, err := solve.Build(u, p, func(count func(iter.Seq[[]int32]) error) error {
			if calls++; calls == fail {
				return broken
			}
			return count(slices.Values(liked))
		})
		require.ErrorIs(t, err, broken)
	}
}

func uint32frombytes(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }

func float32frombytes(b []byte) float32 { return math.Float32frombits(uint32frombytes(b)) }
