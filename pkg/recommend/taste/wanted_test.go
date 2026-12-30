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

package taste_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/taste"
)

// TestAWantedEntryWeighsAsAFilmFinishedOnceAndHasNoRole: only an entry that
// says nothing else is wanted; what they played or rated is weighed as it was.
func TestAWantedEntryWeighsAsAFilmFinishedOnceAndHasNoRole(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	at := now.Add(-48 * time.Hour)
	sc := taste.NewScale(nil)
	for _, kind := range []recommend.Kind{recommend.KindMovie, recommend.KindSeries} {
		e := signals.Entry{ID: "x1", Kind: kind, Wanted: true, WantedAt: at}
		ev := taste.Weigh(e, sc, now)
		assert.True(t, ev.Wanted)
		assert.InDelta(t, 7.0, ev.Weight, 1e-9)
		assert.InDelta(t, 0.4, ev.Confidence, 1e-9)
		assert.Equal(t, "on their watchlist", ev.Basis)
		w := taste.Settle(e, ev, 0, sc, now)
		assert.Equal(t, recommend.ClassWanted, w.Class)
		assert.Equal(t, recommend.RoleNone, w.Role)
		assert.Positive(t, w.Lasting)
	}
	// Played once and wanted: the play counts, the want does not.
	e := signals.Entry{ID: "x2", Kind: recommend.KindMovie, Wanted: true, WantedAt: at, Plays: 3, FirstAt: at, LastAt: at}
	ev := taste.Weigh(e, sc, now)
	assert.False(t, ev.Wanted)
	assert.InDelta(t, taste.WeightPlays3, ev.Weight, 1e-9)
	// Rated and wanted: the rating.
	e = signals.Entry{ID: "x3", Kind: recommend.KindMovie, Wanted: true, WantedAt: at, Rated: true, Rating: 9, RatedAt: at}
	assert.False(t, taste.Weigh(e, sc, now).Wanted)
	// Not wanted and not touched: nothing.
	assert.False(t, taste.Weigh(signals.Entry{ID: "x4", Kind: recommend.KindMovie}, sc, now).Has())
	assert.Equal(t, "2026-12-30.1", taste.TasteVersion)
}
