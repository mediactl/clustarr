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

package daily_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/daily"
)

// TestDailyDuesSpreadAcrossTheDay (the ADR-0025 batch, C5; the architect's
// condition on A1-18): 2,000 keys whose work was done at one instant (a
// start) come due spread across the day -- no hour above 1.5x the mean --
// each between half a period and a period and a half on, and from then on
// a period apart at the same time of day.
func TestDailyDuesSpreadAcrossTheDay(t *testing.T) {
	start := time.Date(2026, 12, 2, 9, 13, 7, 0, time.UTC)
	perHour := map[int]int{}
	for i := range 2000 {
		key := fmt.Sprintf("uid-%04d", i)
		next := daily.After(key, start)
		assert.GreaterOrEqual(t, next.Sub(start), daily.Period/2)
		assert.Less(t, next.Sub(start), daily.Period*3/2)
		assert.Equal(t, daily.Period, daily.After(key, next).Sub(next), "at its phase, a period on")
		perHour[next.Hour()]++
	}
	mean := 2000.0 / 24
	for h := range 24 {
		assert.LessOrEqual(t, float64(perHour[h]), 1.5*mean, "hour %d holds %d of 2,000", h, perHour[h])
	}
}
