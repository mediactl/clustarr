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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/wantedcron"
	"github.com/mediactl/clustarr/app/catalog/searchplan"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/pkg/events/schema"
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

// A donor search's answer names the next donor search as its due time,
// though the leader's donor budget is spent (talos, 2026-12-01: eight
// episodes' second donor searches, due 18:04-18:20, ran only when a
// restart passed them). The pass that took the first answer in judged the
// donor search from the attempts it had read -- never searched, so a first
// one -- and with the sweep's budget spent minutes after the 12:00 refill,
// dropped the moment: no due time, and nothing else wakes an Episode for
// its own donorSearchAttempts. Read at every moment up to the due time.
func TestADonorSearchsAnswerNamesTheNextOne(t *testing.T) {
	v := itemView("s01e08", t0)
	v.Wanted = false // the video is had; its audio is not
	v.Donor = &schema.DonorWant{Languages: []string{"en"}, Anchor: "ja"}
	v.DonorBudget = true
	first := searchplan.Decide(v, admitAll, func() time.Time { return t0 })
	require.NotNil(t, first.Publish)
	require.True(t, first.Publish.FirstLiveDonor, "setup: the first donor search, on the sweep's budget")

	from := t0.Add(time.Minute)
	answered := carry(v, first, from)
	answered.Record = answer(first, t0.Add(30*time.Second), false)
	answered.Record.Purpose = schema.SearchPurposeAudioDonor
	answered.DonorBudget = false // the sweep's twenty spent
	took := searchplan.Decide(answered, admitAll, func() time.Time { return from })
	require.True(t, took.Answered)
	require.EqualValues(t, 1, took.DonorAttempts.Count)

	plan := func(at time.Time) (bool, time.Time) {
		if at.Equal(from) {
			p := searchplan.Decide(answered, admitAll, func() time.Time { return at })
			return p.Publish != nil, p.Due
		}
		p := searchplan.Decide(carry(answered, took, at), admitAll, func() time.Time { return at })
		return p.Publish != nil, p.Due
	}
	_, due := plan(from)
	assert.Equal(t, wantedcron.DueAt(took.DonorAttempts, "uid-s01e08/donor"), due, "the taking-in pass names the next donor search")
	n, err := remediationtest.HoldsAcross(from, []time.Time{t0, from}, []time.Duration{wantedcron.MinimumGap, searchplan.Timeout, searchplan.RepublishEvery}, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
	next := searchplan.Decide(carry(answered, took, due), admitAll, func() time.Time { return due })
	require.NotNil(t, next.Publish, "at its due time the second donor search goes")
	assert.Equal(t, schema.SearchPurposeAudioDonor, next.Publish.Payload.Purpose)
	assert.False(t, next.Publish.FirstLiveDonor, "a second donor search spends no budget")
}

// TestARefusedDonorHoldsUntilTheNextToken (the ADR-0025 batch, C6; A2's
// rule): a first donor search the budget refused plans the same at every
// moment until the next token's due it named, and at that due -- the
// budget refilled, as the stage reads it at each pass -- it goes.
func TestARefusedDonorHoldsUntilTheNextToken(t *testing.T) {
	v := itemView("s01e09", t0)
	v.Wanted = false
	v.Donor = &schema.DonorWant{Languages: []string{"en"}, Anchor: "ja"}
	v.DonorNextAt = t0.Add(20 * time.Minute)
	at := func(when time.Time) searchplan.View {
		w := v
		w.Now = when
		w.DonorBudget = !when.Before(v.DonorNextAt) // the bucket as the stage reads it
		return w
	}
	plan := func(when time.Time) (bool, time.Time) {
		p := searchplan.Decide(at(when), admitAll, func() time.Time { return when })
		return p.Publish != nil, p.Due
	}
	acts, due := plan(t0)
	require.False(t, acts, "setup: refused for budget")
	n, err := remediationtest.HoldsAcross(t0.Add(time.Second), []time.Time{t0}, []time.Duration{searchplan.DonorPeriod / time.Duration(searchplan.DonorSearchesPerSweep)}, plan)
	require.NoError(t, err)
	t.Logf("read %d times", n)
	acts, _ = plan(due)
	assert.True(t, acts, "at the next token the first donor search goes")
}
