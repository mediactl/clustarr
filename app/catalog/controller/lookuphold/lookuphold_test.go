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

package lookuphold_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mediactl/clustarr/app/catalog/controller/lookuphold"
	"github.com/mediactl/clustarr/pkg/events"
)

// A hold this process already keeps counts from its own first failure: the
// condition's older transition (an Artist False for three hours while its
// metadata was pending, then failing its listing) seeds only a first
// failure, as after a restart, never a second one (review of 1ac67d89,
// 2026-11-16).
func TestASecondFailureCountsFromTheFirstNotTheConditionsTransition(t *testing.T) {
	var h lookuphold.Holds[string]
	now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
	pending := []metav1.Condition{{Type: "AlbumsSynced", Status: metav1.ConditionFalse, Reason: "MetadataPending", LastTransitionTime: metav1.NewTime(now.Add(-3 * time.Hour))}}
	err := errors.New("rate: Wait(n=1) would exceed context deadline")

	first := h.Failed("cher", now, lookuphold.Since(pending, "AlbumsSynced", now, "MetadataPending"), err)
	assert.LessOrEqual(t, first.Until.Sub(now), lookuphold.Min, "a pending wait is no failed lookup")

	failing := []metav1.Condition{{Type: "AlbumsSynced", Status: metav1.ConditionFalse, Reason: "RPCError", LastTransitionTime: metav1.NewTime(now.Add(-3 * time.Hour))}}
	at := first.Until
	second := h.Failed("cher", at, lookuphold.Since(failing, "AlbumsSynced", at, "MetadataPending"), err)
	assert.LessOrEqual(t, second.Until.Sub(at), lookuphold.Min, "the second failure counts from the first, a minute ago")

	var restarted lookuphold.Holds[string]
	seeded := restarted.Failed("cher", at, lookuphold.Since(failing, "AlbumsSynced", at, "MetadataPending"), err)
	assert.GreaterOrEqual(t, seeded.Until.Sub(at), lookuphold.Max/2, "a restarted process seeds from the condition")
}

// A hold counts its lookup's failures in a row, and its error carries the
// count (Consecutive): the first, the second, the third. A lookup nobody
// answered -- no agent, a busy one -- is no failed lookup and leaves the
// count where it was; a lookup that succeeds ends it.
func TestAHoldCountsItsLookupsFailuresInARow(t *testing.T) {
	var holds lookuphold.Holds[string]
	now := time.Date(2026, 12, 2, 21, 0, 0, 0, time.UTC)
	timeout := fmt.Errorf("lookup: %w", context.DeadlineExceeded)
	busy := fmt.Errorf("lookup: %w", events.ErrResponderBusy)

	first := holds.Failed("a", now, now, timeout)
	assert.Equal(t, 1, lookuphold.Consecutive(first.Err))
	require.ErrorIs(t, first.Err, context.DeadlineExceeded, "the failure is still what it was")
	assert.Equal(t, timeout.Error(), first.Err.Error())
	held, ok := holds.Held("a", now.Add(time.Second))
	require.True(t, ok)
	assert.Equal(t, 1, lookuphold.Consecutive(held.Err), "a pass inside the hold is the same failure, not another")

	assert.Equal(t, 1, lookuphold.Consecutive(holds.Failed("a", now.Add(time.Minute), now, busy).Err), "unanswered: not counted")
	assert.Equal(t, 2, lookuphold.Consecutive(holds.Failed("a", now.Add(2*time.Minute), now, timeout).Err))
	assert.Equal(t, 3, lookuphold.Consecutive(holds.Failed("a", now.Add(3*time.Minute), now, timeout).Err))
	assert.Equal(t, 1, lookuphold.Consecutive(holds.Failed("b", now, now, timeout).Err), "another item's count is its own")

	holds.Clear("a")
	assert.Equal(t, 1, lookuphold.Consecutive(holds.Failed("a", now.Add(4*time.Minute), now, timeout).Err), "a lookup that succeeded ends the run")
	assert.Zero(t, lookuphold.Consecutive(timeout), "an error no hold counted")
	assert.Zero(t, lookuphold.Consecutive(nil))
}

// Streaks is the same count for a lookup with no hold of its own.
func TestStreaksCountALookupsFailuresInARow(t *testing.T) {
	var streaks lookuphold.Streaks[string]
	timeout := fmt.Errorf("lookup: %w", context.DeadlineExceeded)
	busy := fmt.Errorf("lookup: %w", events.ErrResponderBusy)

	require.NoError(t, streaks.Failed("a", nil))
	assert.Equal(t, 1, lookuphold.Consecutive(streaks.Failed("a", timeout)))
	err := streaks.Failed("a", busy)
	require.ErrorIs(t, err, events.ErrResponderBusy)
	assert.Equal(t, 2, lookuphold.Consecutive(streaks.Failed("a", timeout)))
	assert.Equal(t, 3, lookuphold.Consecutive(streaks.Failed("a", timeout)))
	streaks.Clear("a")
	assert.Equal(t, 1, lookuphold.Consecutive(streaks.Failed("a", timeout)))
}

// A library's worth of items failing at once keeps every hold, so each
// item's wait grows: a hold evicted while its item still fails sends it back
// to asking every Min (talos, 2026-12-03: 6,897 Albums through 4,096 holds
// asked MusicBrainz every 15-30 s, far past its one request a second).
func TestHoldsKeepALibraryOfFailures(t *testing.T) {
	var h lookuphold.Holds[int]
	now := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	failing := now.Add(-2 * time.Hour)
	const items = 10000
	for k := range items {
		h.Failed(k, now, failing, errors.New("unanswered"))
	}
	for _, k := range []int{0, items / 2, items - 1} {
		hold, held := h.Held(k, now.Add(time.Minute))
		require.True(t, held, "item %d's hold was evicted", k)
		assert.False(t, hold.Until.Before(now.Add(lookuphold.Max/2)), "item %d waits the longest, failing for hours", k)
	}
}
