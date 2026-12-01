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

package nfo_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/app/remediation/nfo"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/records"
)

// The NFO planner's time test (the resumable-reconcile design §5; the
// ADR-0025 batch, A2): a write outstanding, and a write that failed, each
// plan the same -- publishing nothing -- at every moment up to the due
// time they named.
func TestAnNFOWritePlansTheSameUntilItsDueTime(t *testing.T) {
	windows := []time.Duration{nfo.RequestTimeout}
	t.Run("outstanding", func(t *testing.T) {
		in := base()
		req := nfo.Plan(in).Request
		require.NotNil(t, req, "setup: a fresh item is asked")
		in.Record, in.RecordOK = nfo.Record(req, now), true
		plan := func(at time.Time) (bool, time.Time) {
			in := in
			in.Now = at
			d := nfo.Plan(in)
			return d.Request != nil, d.Due
		}
		n, err := remediationtest.HoldsAcross(now.Add(time.Second), []time.Time{now}, windows, plan)
		require.NoError(t, err)
		t.Logf("read %d times", n)
	})
	t.Run("failed", func(t *testing.T) {
		in := base()
		req := nfo.Plan(in).Request
		require.NotNil(t, req, "setup: a fresh item is asked")
		rec := nfo.Record(req, now)
		rec.State = records.StateFailed
		failedAt := now.Add(time.Minute)
		rec.AnsweredAt = &failedAt
		in.Record, in.RecordOK = rec, true
		plan := func(at time.Time) (bool, time.Time) {
			in := in
			in.Now = at
			d := nfo.Plan(in)
			return d.Request != nil, d.Due
		}
		n, err := remediationtest.HoldsAcross(failedAt.Add(time.Second), []time.Time{now, failedAt}, windows, plan)
		require.NoError(t, err)
		t.Logf("read %d times", n)
	})
}
