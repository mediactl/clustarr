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

package agent_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/recommend"
	rt "github.com/mediactl/clustarr/test/recommendtest"
)

// The settle task fills a seed's panel from the seed's neighbours in the
// library's model. The crime film adds far more to every science fiction film
// than the science fiction seed does, so none of them is the latter's own: the
// list holds them in the crime film's order, lowest number first, and the
// seed's row of the model holds them highest first.
func TestASettleFillsASeedsPanelFromItsNeighbours(t *testing.T) {
	crime, seed := rt.ID("crime", 0), rt.ID("scifi", 0)
	number := map[string]int{}
	for n := range 26 {
		number[rt.ID("scifi", n)] = n
	}
	model := clusterModel(t, func(from, to string) float32 {
		n, scifi := number[to]
		switch {
		case !scifi:
			return 0
		case from == crime:
			return 1 - float32(n)/100
		case from == seed:
			return float32(n) / 10000
		}
		return 0
	})
	r := settleOf(t, model, true, rt.Watch{ID: crime, DaysAgo: 30, Rating: 8}, rt.Watch{ID: seed, DaysAgo: 2, Rating: 10})
	require.NoError(t, r.settler.Settle(t.Context(), settleTask(6, rt.Account)))

	picks, ok := r.read(t, "uid-top")
	require.True(t, ok)
	i := slices.IndexFunc(picks.Rows, func(row recommend.Row) bool { return row.Key == "seed-"+seed })
	require.GreaterOrEqual(t, i, 0, "the seed has a panel: %v", picks.Rows)
	var got []int
	for _, id := range pickIDs(picks.Rows[i].Picks) {
		got = append(got, number[id])
	}
	require.GreaterOrEqual(t, len(got), recommend.MinRowPicks)
	assert.IsDecreasing(t, got, "nearest the seed first")
}
