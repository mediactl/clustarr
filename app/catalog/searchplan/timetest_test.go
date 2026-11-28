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
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// TestTheSearchPlanChangesOnlyAtTheDueTimeItNamed is the search planner's
// time test (the resumable-reconcile design §5): the same item, read at a
// later moment and nothing else changed, plans what it planned before --
// no search, and the same Due -- unless that moment is the Due it named,
// or past it. A plan that names no Due plans no search at any later
// moment. A manager that passes only what changed and what is due relies
// on it: a wait that only the clock ends, with no Due, is ended by nothing
// but an unrelated pass.
//
// Each item here waits for something. The ones that wait for the clock
// must name when; the ones that wait for an event (a season's answer, a
// donor budget with room) must not start searching by themselves.
func TestTheSearchPlanChangesOnlyAtTheDueTimeItNamed(t *testing.T) {
	longAgo := metav1.NewTime(t0.Add(-40 * 24 * time.Hour))
	recently := metav1.NewTime(t0.Add(-time.Hour))
	donor := &schema.DonorWant{Languages: []string{"en"}, Anchor: "ja"}
	cases := []struct {
		name string
		view func() searchplan.View
		// acts says a search is planned at the Due the plan names; false
		// for an item that must never search by the clock alone.
		acts bool
	}{
		{"a wanted item part-way through its backoff", func() searchplan.View {
			v := itemView("backoff", t0)
			v.Attempts = commonv1.Attempts{Count: 4, Initial: &longAgo, Latest: &recently}
			v.LastSearched = &recently
			return v
		}, true},
		{"one at the end of the ladder", func() searchplan.View {
			v := itemView("ladder-end", t0)
			v.Attempts = commonv1.Attempts{Count: 13, Initial: &longAgo, Latest: &recently}
			v.LastSearched = &recently
			return v
		}, true},
		{"one below its cutoff", func() searchplan.View {
			v := itemView("cutoff", t0)
			v.Reason, v.HasFile = schema.SearchReasonCutoffUnmet, true
			v.Attempts = commonv1.Attempts{Count: 2, Initial: &longAgo, Latest: &recently}
			v.LastSearched = &recently
			return v
		}, true},
		{"one whose dispatch asked no indexer, inside the floor", func() searchplan.View {
			// Its attempts are long past their backoff; only the six-hour
			// floor after the uncounted dispatch holds it.
			v := itemView("floor", t0)
			v.Attempts = commonv1.Attempts{Count: 1, Initial: &longAgo, Latest: &longAgo}
			v.LastSearched = &longAgo
			v.Dispatch = &catalogv1alpha1.Dispatch{Seq: 4, AnsweredSeq: 4, DispatchedAt: recently}
			return v
		}, true},
		{"one with its file, whose donor search is part-way through its backoff", func() searchplan.View {
			v := itemView("donor", t0)
			v.Wanted, v.HasFile = false, true
			v.Donor, v.DonorBudget = donor, true
			v.DonorAttempts = commonv1.Attempts{Count: 2, Initial: &longAgo, Latest: &recently}
			return v
		}, true},
		{"one waiting for its season's search", func() searchplan.View {
			v := itemView("season", t0)
			v.Attempts = commonv1.Attempts{Count: 4, Initial: &longAgo, Latest: &recently}
			v.LastSearched = &recently
			v.SeasonPending = true
			return v
		}, false},
		{"one whose first donor search waits for the budget", func() searchplan.View {
			v := itemView("donor-budget", t0)
			v.Wanted, v.HasFile = false, true
			v.Donor, v.DonorBudget = donor, false
			return v
		}, false},
		{"an unmonitored one", func() searchplan.View {
			v := itemView("unmonitored", t0)
			v.Monitored = false
			v.Attempts = commonv1.Attempts{Count: 4, Initial: &longAgo, Latest: &recently}
			return v
		}, false},
		{"one that wants nothing", func() searchplan.View {
			v := itemView("content", t0)
			v.Wanted, v.HasFile = false, true
			v.Attempts = commonv1.Attempts{Count: 4, Initial: &longAgo, Latest: &recently}
			return v
		}, false},
	}
	// The moments a later pass may come at: minutes, hours and days on,
	// past every backoff there is.
	var later []time.Duration
	for d := time.Minute; d < 9*24*time.Hour; d += d/3 + 7*time.Minute {
		later = append(later, d)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := tc.view()
			first := searchplan.Decide(v, admitAll, func() time.Time { return v.Now })
			require.Nil(t, first.Publish, "setup: the item searches at once, so it waits for nothing")
			if tc.acts {
				require.False(t, first.Due.IsZero(), "the item waits for the clock and names no moment: nothing but an unrelated pass ends the wait")
				require.True(t, first.Due.After(v.Now))
			} else {
				require.True(t, first.Due.IsZero(), "the item waits for an event and asks to be woken at %s", first.Due)
			}
			for _, d := range later {
				at := v.Now.Add(d)
				if !first.Due.IsZero() && !at.Before(first.Due) {
					break
				}
				w := v
				w.Now = at
				p := searchplan.Decide(w, admitAll, func() time.Time { return at })
				require.Nil(t, p.Publish, "a pass %s later searches, before the due time the plan named (%s after)", d, first.Due.Sub(v.Now))
				require.Equal(t, first.Due, p.Due, "a pass %s later names another due time", d)
			}
			if !tc.acts {
				return
			}
			w := v
			w.Now = first.Due
			p := searchplan.Decide(w, admitAll, func() time.Time { return w.Now })
			require.NotNil(t, p.Publish, "nothing is searched at the due time the plan named")
			// The due time is the wait's own end, spread by item: never
			// before the bare wait is over.
			require.LessOrEqual(t, first.Due.Sub(v.Now), wantedcron.MaximumGap+wantedcron.MaximumGap/16)
		})
	}
}
