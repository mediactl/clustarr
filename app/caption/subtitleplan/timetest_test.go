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

package subtitleplan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/records"
)

// The subtitle planner's time test over the whole wait (the
// resumable-reconcile design §5; the ADR-0025 batch, A2): a request the
// store holds unanswered plans the same -- dispatching nothing -- at every
// moment up to the due time it named, the window edges included. F4 and
// F5 have their own cases (TestAnOwedRequestNamesItsWindowsEnd,
// TestAnUpgradableSubtitleNamesItsLookbacksEnd).
func TestAnOutstandingSubtitleRequestPlansTheSameUntilItsDueTime(t *testing.T) {
	in, rec := answeredDownload(t)
	rec.State, rec.AnsweredAt, rec.Verdict, rec.SubtitleID, rec.Name = records.StateRequested, nil, "", "", ""
	entry := in.Records["en"]
	entry.Record = rec
	in.Records["en"] = entry
	in.Listing, in.Queued = nil, map[string]bool{"en": true} // the fetch subject holds the task
	dispatched := in.File.Status.Subtitles.Items[0].Dispatch.DispatchedAt.Time
	// Every wake is floored at minWake from the pass, so a pass in the
	// last minWake before the due time names the floor instead: the one
	// drift allowed, and never earlier than the due time it had named.
	var named time.Time
	plan := func(at time.Time) (bool, time.Time) {
		in := in
		in.Now = at
		d := Plan(in, func(int64) int64 { return 8 })
		wake := d.Wake
		if named.IsZero() {
			named = wake
		} else if floor := at.Add(minWake); wake.Equal(floor) && floor.After(named) {
			wake = named
		}
		return len(d.Dispatches) > 0, wake
	}
	windows := []time.Duration{RequestTimeout, records.RepublishWindow, diskRetry, backlogRetry, 6 * time.Hour}
	n, err := remediationtest.HoldsAcross(in.Now, []time.Time{dispatched, dispatched.Add(6 * time.Hour)}, windows, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
}
