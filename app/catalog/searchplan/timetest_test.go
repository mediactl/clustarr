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

package searchplan_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
)

// The search's time test, an item's and a season's: a task in flight that
// the stream holds plans the same, publishing nothing, at every moment up
// to the tick it named (the resumable-reconcile design §5; the architect's
// ruling on set 16b's start).
func TestASearchInFlightPlansTheSameUntilItsTick(t *testing.T) {
	windows := []time.Duration{searchplan.RepublishEvery, searchplan.Timeout}
	t.Run("an item's", func(t *testing.T) {
		from := t0
		plan := func(at time.Time) (bool, time.Time) {
			v := itemView("s01e01", at)
			v.Dispatch = &catalogv1alpha1.Dispatch{Seq: 9, AnsweredSeq: 8, DispatchedAt: metav1.NewTime(from)}
			v.TaskStored = new(true)
			p := searchplan.Decide(v, admitAll, func() time.Time { return at })
			return p.Publish != nil, p.Due
		}
		n, err := remediationtest.HoldsAcross(from, []time.Time{from}, windows, plan)
		require.NoError(t, err)
		t.Logf("read %d times", n)
	})
	t.Run("a season's", func(t *testing.T) {
		v := seasonView(t0, request("s12", nil, t0))
		first := searchplan.DecideSeasons(v, admitAll, paceNow(t0))
		require.NotNil(t, first.Publish, "setup: the season dispatched")
		plan := func(at time.Time) (bool, time.Time) {
			nv := next(v, first, at)
			nv.TaskStored = new(true)
			p := searchplan.DecideSeasons(nv, admitAll, paceNow(at))
			return p.Publish != nil, p.Due
		}
		n, err := remediationtest.HoldsAcross(t0, []time.Time{t0}, windows, plan)
		require.NoError(t, err)
		t.Logf("read %d times", n)
	})
}
