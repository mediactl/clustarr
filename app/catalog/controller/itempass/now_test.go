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

package itempass_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/app/catalog/controller/itempass"
)

// A kind's pass plans at the pass's moment, the one reading of the loop's
// clock every stage of the pass plans at; outside a staged pass it is the
// process's clock.
func TestAPassPlansAtItsOwnMoment(t *testing.T) {
	moment := time.Date(2026, 11, 28, 23, 0, 0, 0, time.FixedZone("CST", -6*3600))
	ctx := itempass.With(context.Background(), &itempass.Pass{Now: moment})
	got := itempass.Now(ctx)
	assert.True(t, got.Equal(moment))
	assert.Equal(t, time.UTC, got.Location(), "the moment is not in UTC, as the kinds' passes read the clock before")
	assert.WithinDuration(t, time.Now(), itempass.Now(context.Background()), time.Minute, "outside a pass the moment is not the process's clock")
	assert.WithinDuration(t, time.Now(), itempass.Now(itempass.With(context.Background(), &itempass.Pass{})), time.Minute, "a pass with no moment set")
}
