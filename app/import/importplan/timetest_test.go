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

package importplan_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/grab/lifecycle"
	"github.com/mediactl/clustarr/app/import/importplan"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/records"
)

// The import's time test, inspect and execute: a task in flight that the
// stream holds plans the same, publishing nothing, at every moment up to
// the tick it named (the resumable-reconcile design §5; the architect's
// ruling on set 16b's start).
func TestAnImportInFlightPlansTheSameUntilItsTick(t *testing.T) {
	wd := newWorld(t)
	root := wd.payload(map[string]int64{"Heat.1995.1080p.BluRay.x264-GRP.mkv": big})
	g := wd.grab(commonv1.MediaKindMovie, "heat", "Heat.1995.1080p.BluRay.x264-GRP", root)
	held := func(in *importplan.Input) { in.TaskStored = new(true) }
	holds := func(phase string, first lifecycle.ImportDecision) {
		t.Helper()
		require.NotNil(t, first.Dispatch, "setup: the %s dispatched", phase)
		require.Equal(t, phase, first.Dispatch.Phase)
		from := wd.now
		plan := func(at time.Time) (bool, time.Time) {
			wd.now = at
			dec := g.decide(held)
			return dec.Dispatch != nil, dec.Due
		}
		n, err := remediationtest.HoldsAcross(from, []time.Time{from}, []time.Duration{importplan.RepublishEvery, records.RepublishWindow}, plan)
		require.NoError(t, err, phase)
		t.Logf("%s: read %d times", phase, n)
		wd.now, g.dec = from, first // the dispatching decision is what is owed
	}
	holds(schema.ImportSubInspect, g.decide())
	g.deliver()
	holds(schema.ImportSubExecute, g.decide())
}
