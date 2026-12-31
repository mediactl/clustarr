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

package content

import (
	"cmp"
	"context"
	"math"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

type matrix struct {
	n int
	v []float32
}

func (m matrix) Name() string             { return "matrix" }
func (m matrix) Measure(i, j int) float32 { return m.v[i*m.n+j] }

func TestTableMatchesBruteForce(t *testing.T) {
	const n, k = 60, 7
	rng := rand.New(rand.NewPCG(1, 2))
	m := matrix{n: n, v: make([]float32, n*n)}
	for i := range n {
		for j := i + 1; j < n; j++ {
			// A few levels, so that ties happen, and some zeros.
			v := float32(rng.IntN(20)) / 20
			m.v[i*n+j], m.v[j*n+i] = v, v
		}
		m.v[i*n+i] = 5 // a self-measure that must never be a neighbour
	}
	table, err := Table(context.Background(), n, m, k)
	require.NoError(t, err)
	assert.Equal(t, linear.Content, table.Name())
	assert.Equal(t, k, table.K())
	for i := range n {
		var want []int
		for j := range n {
			if j != i && m.v[i*n+j] > 0 {
				want = append(want, j)
			}
		}
		slices.SortFunc(want, func(a, b int) int {
			return cmp.Or(cmp.Compare(m.v[i*n+b], m.v[i*n+a]), cmp.Compare(a, b))
		})
		want = want[:min(k, len(want))]
		idx, val := table.Row(i)
		for q := range k {
			if q >= len(want) {
				assert.Zero(t, val[q], "row %d place %d", i, q)
				continue
			}
			assert.Equal(t, want[q], int(idx[q]), "row %d place %d", i, q)
			assert.InDelta(t, m.v[i*n+want[q]], val[q], 0, "row %d place %d", i, q)
		}
	}
}

func TestTableHonoursContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Table(ctx, 4, matrix{n: 4, v: make([]float32, 16)}, 2)
	require.ErrorIs(t, err, context.Canceled)
}

func TestDense(t *testing.T) {
	// The mean of the four vectors present is (2, 2): centred they are
	// (1, 0), (0, 1), (-1, -1) and (0, 0).
	vectors := [][]float32{{3, 2}, {2, 3}, {1, 1}, nil, {2, 2}}
	e, err := NewDense("cards-test", vectors)
	require.NoError(t, err)
	assert.Equal(t, "cards-test", e.Name())
	assert.Equal(t, []float32{3, 2}, vectors[0], "the input is not changed")

	// With the mean left in, (3,2) and (2,3) would have a cosine of 12/13.
	assert.Zero(t, e.Measure(0, 1))
	assert.Zero(t, e.Measure(0, 2), "a negative cosine is no likeness")
	assert.Zero(t, e.Measure(0, 3), "a missing vector")
	assert.Zero(t, e.Measure(0, 4), "a vector at the mean has no direction")

	// Mean (0, 0): the cosine of (1,0) and (1,1) is 1/sqrt 2.
	e, err = NewDense("x", [][]float32{{1, 0}, {1, 1}, {-2, -1}})
	require.NoError(t, err)
	assert.InDelta(t, 1/math.Sqrt2, e.Measure(0, 1), 1e-6)
	assert.InDelta(t, 1/math.Sqrt2, e.Measure(1, 0), 1e-6)

	_, err = NewDense("x", [][]float32{{1, 0}, {1}})
	require.ErrorIs(t, err, ErrDimension)
}

func TestFacts(t *testing.T) {
	film := func(id int64, name, director string, genres, keywords []string) recommend.Title {
		return recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, id), Kind: recommend.KindMovie, TmdbID: id, Title: name,
			Directors: []string{director}, Genres: genres, Keywords: keywords,
		}
	}
	catalog := []recommend.Title{
		film(1, "Film A", "Director One", []string{"Horror"}, []string{"lighthouse", "sea"}),
		film(2, "Film B", "Director One", []string{"Horror"}, []string{"lighthouse", "sea"}),
		film(3, "Film C", "Director Two", []string{"Comedy"}, []string{"wedding"}),
	}
	// 4 is in the model and not in the catalog.
	f := NewFacts(recommend.KindMovie, []int32{1, 2, 3, 4}, catalog)
	assert.Equal(t, "facts", f.Name())
	alike, unlike := f.Measure(0, 1), f.Measure(0, 2)
	assert.Greater(t, alike, float32(0.5))
	assert.Less(t, unlike, float32(0.05))
	assert.InDelta(t, alike, f.Measure(1, 0), 0)
	assert.Zero(t, f.Measure(0, 3))

	table, err := Table(context.Background(), 4, f, DefaultNeighbours)
	require.NoError(t, err)
	idx, val := table.Row(0)
	assert.Equal(t, uint32(1), idx[0])
	assert.InDelta(t, alike, val[0], 0)
}

func TestDenseTakesAVectorThatIsNotFiniteAsMissing(t *testing.T) {
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	// The mean of the three good vectors is (0, 0): the cosine of (1, 0) and
	// (1, 1) is 1/sqrt 2.
	good := [][]float32{{1, 0}, {1, 1}, {-2, -1}}
	for _, tc := range []struct {
		name string
		bad  []float32
	}{
		{"NaN", []float32{nan, 0}},
		{"+Inf", []float32{inf, 0}},
		{"-Inf", []float32{0, -inf}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, err := NewDense("x", append(slices.Clone(good), tc.bad))
			require.NoError(t, err)
			assert.InDelta(t, 1/math.Sqrt2, e.Measure(0, 1), 1e-6)
			for i := range 4 {
				assert.Zero(t, e.Measure(i, 3))
				assert.Zero(t, e.Measure(3, i))
			}
		})
	}
}
