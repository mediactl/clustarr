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

package indexer

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	indexv1alpha1 "github.com/mediactl/clustarr/api/index/v1alpha1"
)

// TestAPollAnsweredBeforeItsSlotIsFollowedByAnother is the stall found by the
// e2e suite on kind, 2026-12-31: the broker fires a poll on its slot's whole
// second, an indexer that answered within the slot's fraction was reported
// while the slot still read as pending, and that pass asked for no other look,
// so the indexer was not polled again until the 15-minute tick.
func TestAPollAnsweredBeforeItsSlotIsFollowedByAnother(t *testing.T) {
	slot := time.Date(2026, 12, 31, 19, 46, 56, 600_000_000, time.UTC)
	fired := slot.Truncate(time.Second)
	interval := time.Minute

	for name, answer := range map[string]func(*indexv1alpha1.IndexerStatus){
		"failed": func(st *indexv1alpha1.IndexerStatus) { st.LastFailureAt = &metav1.Time{Time: fired} },
		"read":   func(st *indexv1alpha1.IndexerStatus) { st.LastRssAt = &metav1.Time{Time: fired} },
	} {
		t.Run(name, func(t *testing.T) {
			idx := &indexv1alpha1.Indexer{}
			idx.Spec.RssInterval.Duration = interval
			last := rssSlot{at: slot}
			answer(&idx.Status)

			_, recheck, publish := nextRSSSlot(idx, last, true, time.Time{}, fired.Add(20*time.Millisecond))
			require.False(t, publish, "the slot is still ahead: nothing replaces it")
			require.False(t, recheck.IsZero(), "nothing would wake this indexer before the tick")
			require.True(t, recheck.After(slot))
			require.Less(t, recheck.Sub(slot), interval, "looked at again before the next poll is due")

			at, _, publish := nextRSSSlot(idx, last, true, time.Time{}, recheck)
			require.True(t, publish, "the poll's outcome is in the status, so the next one is scheduled")
			require.WithinDuration(t, slot.Add(interval), at, time.Second, "on the same cadence")
		})
	}
}

// TestAPendingSlotAsksForNoLook holds the ordinary pass: no outcome near the
// slot, so no extra pass, which would probe a server before its Retry-After.
func TestAPendingSlotAsksForNoLook(t *testing.T) {
	slot := time.Date(2026, 12, 31, 19, 46, 56, 0, time.UTC)
	idx := &indexv1alpha1.Indexer{}
	idx.Status.LastRssAt = &metav1.Time{Time: slot.Add(-time.Minute)}
	_, recheck, publish := nextRSSSlot(idx, rssSlot{at: slot}, true, time.Time{}, slot.Add(-50*time.Second))
	require.False(t, publish)
	require.True(t, recheck.IsZero())
}

// TestAPollWithNoOutcomeIsLookedForAgain holds the path after a slot is
// reached in silence: a look at the end of the grace, then the cadence.
func TestAPollWithNoOutcomeIsLookedForAgain(t *testing.T) {
	slot := time.Date(2026, 12, 31, 19, 46, 56, 0, time.UTC)
	idx := &indexv1alpha1.Indexer{}
	idx.Spec.RssInterval.Duration = 15 * time.Minute
	last := rssSlot{at: slot}

	_, recheck, publish := nextRSSSlot(idx, last, true, time.Time{}, slot.Add(rssClockSkew))
	require.False(t, publish)
	require.Equal(t, slot.Add(rssPollGrace), recheck)

	at, _, publish := nextRSSSlot(idx, last, true, time.Time{}, recheck)
	require.True(t, publish)
	require.Equal(t, slot.Add(15*time.Minute), at)
}
