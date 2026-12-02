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

package iptvprovider

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/iptv/livetvstatus"
)

// recordTuner answers one status record.
type recordTuner struct {
	rec livetvstatus.Record
	ok  bool
}

func (r *recordTuner) Snapshot(types.NamespacedName) (livetvstatus.Snapshot, bool) {
	return r.rec.Snapshot, r.ok
}
func (r *recordTuner) Record(types.NamespacedName) (livetvstatus.Record, bool) { return r.rec, r.ok }

// TestTheExecutorIsReportedDownOnlyAfterItsGrace (the plan's review focus
// 2): the Live TV executor is one replica rolled by Recreate, so its
// endpoint is away for the length of every roll; ExecutorReporting goes
// False only once it has had none for two minutes, comes back for exactly
// the end of that grace (a requeue, no ticker), and is True again when an
// endpoint returns. Falsify by reporting it down at the first pass that
// finds no endpoint, or by never coming back to look.
func TestTheExecutorIsReportedDownOnlyAfterItsGrace(t *testing.T) {
	ready := true
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	r := &Reconciler{Tuner: &recordTuner{}, Executor: func(context.Context) (bool, error) { return ready, nil }}
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	at := func(d time.Duration) (metav1.Condition, time.Duration) {
		c, again, err := r.executorCondition(context.Background(), p, now.Add(d))
		require.NoError(t, err)
		return c, again
	}

	c, again := at(0)
	assert.Equal(t, metav1.ConditionTrue, c.Status)
	assert.Equal(t, clustarrv1.ConditionExecutorReporting, c.Type)
	assert.Zero(t, again)

	ready = false
	c, again = at(time.Second)
	assert.Empty(t, c.Type, "the first pass without an endpoint says nothing: the condition on record stands")
	assert.Equal(t, executorGrace, again, "it comes back at the grace's end")

	c, again = at(91 * time.Second)
	assert.Empty(t, c.Type, "a roll shorter than the grace changes nothing")
	assert.Equal(t, 30*time.Second, again)

	c, again = at(122 * time.Second)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Equal(t, clustarrv1.ReasonNoReadyEndpoints, c.Reason)
	assert.Zero(t, again, "the next endpoint event wakes it; nothing polls")

	ready = true
	c, _ = at(300 * time.Second)
	assert.Equal(t, metav1.ConditionTrue, c.Status)

	// Down again: the grace is counted from this outage, not the last.
	ready = false
	c, again = at(301 * time.Second)
	assert.Empty(t, c.Type)
	assert.Equal(t, executorGrace, again)
}

// TestAPlanTheExecutorRefusedIsReported: an executor that runs but did not
// apply the provider's plan -- a Secret it cannot read, a plan newer than it
// reads -- is not reporting on what the manager decided, and the condition
// carries its reason.
func TestAPlanTheExecutorRefusedIsReported(t *testing.T) {
	tn := &recordTuner{ok: true, rec: livetvstatus.Record{PlanError: "Secret media/account does not exist"}}
	r := &Reconciler{Tuner: tn, Executor: func(context.Context) (bool, error) { return true, nil }}
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	c, _, err := r.executorCondition(context.Background(), p, time.Now())
	require.NoError(t, err)
	assert.Equal(t, metav1.ConditionFalse, c.Status)
	assert.Equal(t, clustarrv1.ReasonPlanNotApplied, c.Reason)
	assert.Contains(t, c.Message, "Secret media/account does not exist")

	tn.rec.PlanError = ""
	c, _, err = r.executorCondition(context.Background(), p, time.Now())
	require.NoError(t, err)
	assert.Equal(t, metav1.ConditionTrue, c.Status)

	// A reconciler given no way to ask sets no condition.
	c, _, err = (&Reconciler{Tuner: tn}).executorCondition(context.Background(), p, time.Now())
	require.NoError(t, err)
	assert.Empty(t, c.Type)
}

// TestExecutorReportingStandsWhileNothingIsSaidOfIt: a pass inside the
// grace sends the condition the status already has, so it is neither
// released nor flipped, and every other status value is the record's still.
func TestExecutorReportingStandsWhileNothingIsSaidOfIt(t *testing.T) {
	p := &clustarrv1.IPTVProvider{ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: "news"}}
	p.Status.Conditions = []metav1.Condition{{Type: clustarrv1.ConditionExecutorReporting, Status: metav1.ConditionTrue, Reason: "Reporting", Message: "x"}}
	st := render(p, testAddress, plan{}, &snapTuner{ok: false}, validCondition, resolved{}, false, time.Now()).Status
	c := condition(st, clustarrv1.ConditionExecutorReporting)
	require.NotNil(t, c, "the condition was released")
	assert.Equal(t, metav1.ConditionTrue, *c.Status)

	down := metav1.Condition{Type: clustarrv1.ConditionExecutorReporting, Status: metav1.ConditionFalse, Reason: clustarrv1.ReasonNoReadyEndpoints, Message: "none"}
	st = render(p, testAddress, plan{executor: down}, &snapTuner{ok: false}, validCondition, resolved{}, false, time.Now()).Status
	assert.Equal(t, metav1.ConditionFalse, *condition(st, clustarrv1.ConditionExecutorReporting).Status)
}
