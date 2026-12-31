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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/measure"
)

// The check judges a model with the weights a list gives a history (section
// 5.1): the oldest like leads to a film the person never liked and the newest
// to the one they liked next, the older by the heavier row. Unweighted, the
// wrong one is first.
func TestJudgeWeighsAPublicPersonsLikes(t *testing.T) {
	const n = 12
	ids, likes := make([]int32, n), make([]uint32, n)
	titles := make([]recommend.Title, n)
	for i := range n {
		ids[i], likes[i] = int32(i+1), 100
		titles[i] = recommend.Title{
			ID: recommend.TitleID(recommend.KindMovie, int64(i+1)), Kind: recommend.KindMovie, TmdbID: int64(i + 1),
		}
	}
	rows := make([][]linear.Neighbor, n)
	rows[0] = []linear.Neighbor{{Index: 10, Weight: .6}}
	rows[7] = []linear.Neighbor{{Index: 8, Weight: .5}, {Index: 9, Weight: .4}}
	table, err := linear.NewTable(linear.EASE, 2, rows)
	require.NoError(t, err)
	m, err := linear.New(time.Unix(1, 0), ids, likes, table)
	require.NoError(t, err)

	// Ten likes in order: the 80% fold reads eight and looks for the last two.
	person := measure.Person{ID: 1}
	for i := range 10 {
		person.Likes = append(person.Likes, measure.Event{Item: int32(i), Rating: 4, Time: int64(i + 1)})
	}
	tr := &training{library: titles}
	tr.task.Kind = recommend.KindMovie

	quality, err := judge(t.Context(), m, tr, likes, []measure.Person{person})

	require.NoError(t, err)
	assert.Equal(t, 10000, quality["ease"]["80pct"].NDCG)
}
