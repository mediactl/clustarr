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

package controller

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/workqueue"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/membus"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/inference/hold"
)

func TestDemand(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *metav1.Time { return &metav1.Time{Time: t0.Add(-d)} }
	one := []standing{{Model: "m", ID: "a", heard: t0.Add(-30 * time.Second)}}
	two := []standing{one[0], {Model: "m", ID: "b", heard: t0.Add(-80 * time.Second)}}
	const auto, awake, asleep = clustarrv1.ModelModeAuto, clustarrv1.ModelModeAwake, clustarrv1.ModelModeAsleep
	const down, waking, up, failed = clustarrv1.ModelPhaseAsleep, clustarrv1.ModelPhaseWaking, clustarrv1.ModelPhaseReady, clustarrv1.ModelPhaseFailed

	for _, tc := range []struct {
		name      string
		mode      clustarrv1.ModelMode
		phase     clustarrv1.ModelPhase
		counted   int32
		lastHeld  *metav1.Time
		after     *metav1.Duration
		holds     []standing
		named     []string
		want, new bool
		held      *metav1.Time
		lapses    time.Duration
		sleeps    time.Duration
	}{
		{name: "nothing has held a new model", mode: auto},
		{name: "a hold wakes it", mode: auto, phase: down, holds: one, want: true, new: true, lapses: time.Minute},
		{name: "a hold already named is no new one", mode: auto, phase: up, counted: 1, holds: one, named: []string{"a"}, want: true, lapses: time.Minute},
		{name: "the first of two to lapse is looked for", mode: auto, phase: up, counted: 1, holds: two, named: []string{"a"}, want: true, new: true, lapses: 10 * time.Second},
		{name: "the last hold ends: it stays up for sleepAfter", mode: auto, phase: up, counted: 1, want: true, held: ago(0), sleeps: 5 * time.Minute},
		{name: "it stays up from the hold's end, not from now", mode: auto, phase: up, lastHeld: ago(4 * time.Minute), want: true, held: ago(4 * time.Minute), sleeps: time.Minute},
		{name: "sleepAfter has passed", mode: auto, phase: up, lastHeld: ago(5 * time.Minute), held: ago(5 * time.Minute)},
		{name: "sleepAfter of its own", mode: auto, phase: up, lastHeld: ago(5 * time.Minute), after: &metav1.Duration{Duration: time.Hour}, want: true, held: ago(5 * time.Minute), sleeps: 55 * time.Minute},
		{name: "sleepAfter zero sleeps at once", mode: auto, phase: up, counted: 1, after: &metav1.Duration{}, held: ago(0)},
		{name: "a model still waking is put to sleep like a ready one", mode: auto, phase: waking, lastHeld: ago(time.Hour), held: ago(time.Hour)},
		{name: "so is a failed one", mode: auto, phase: failed, lastHeld: ago(time.Hour), held: ago(time.Hour)},
		{name: "a sleeping model held a moment ago is not woken by that", mode: auto, phase: down, lastHeld: ago(time.Minute), held: ago(time.Minute)},
		{name: "up and never held, as after a change from Awake", mode: auto, phase: up},
		{name: "Awake needs no hold", mode: awake, phase: down, want: true},
		{name: "Awake never sleeps", mode: awake, phase: up, lastHeld: ago(time.Hour), want: true, held: ago(time.Hour)},
		{name: "Asleep is not woken by a hold, which is counted", mode: asleep, phase: down, holds: one, new: true, lapses: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &clustarrv1.Model{Spec: clustarrv1.ModelSpec{Mode: tc.mode, SleepAfter: tc.after}}
			m.Status = clustarrv1.ModelStatus{Phase: tc.phase, Holds: tc.counted, LastHeld: tc.lastHeld}
			d := demandOf(m, tc.holds, tc.named, t0)
			assert.Equal(t, tc.want, d.want, "want")
			assert.Equal(t, tc.new, d.newHolder, "newHolder")
			assert.Equal(t, tc.held, d.lastHeld, "lastHeld")
			for what, v := range map[string]struct {
				got  time.Time
				want time.Duration
			}{"lapses": {d.lapses, tc.lapses}, "sleeps": {d.sleeps, tc.sleeps}} {
				if v.want == 0 {
					assert.True(t, v.got.IsZero(), what)
				} else {
					assert.Equal(t, t0.Add(v.want), v.got, what)
				}
			}
		})
	}
}

// A hold counts until hold.Stands after it was last heard of, and one that
// lapsed and is heard of again is a hold newly taken.
func TestBoard(t *testing.T) {
	t0 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	var b board
	h := schema.ModelHold{Model: "m", ID: "a", Who: "w", Why: "y"}
	assert.True(t, b.put("k", h, t0))
	assert.False(t, b.put("k", h, t0.Add(time.Minute)), "a rewrite is not a new hold")
	assert.Empty(t, b.standing("other", t0))
	assert.Len(t, b.standing("m", t0.Add(time.Minute+hold.Stands-time.Second)), 1)
	assert.Empty(t, b.standing("m", t0.Add(time.Minute+hold.Stands)))
	assert.True(t, b.put("k", h, t0.Add(time.Hour)))
	model, had := b.drop("k")
	assert.True(t, had)
	assert.Equal(t, "m", model)
	_, had = b.drop("k")
	assert.False(t, had)
}

func TestHeldBy(t *testing.T) {
	var hs []standing
	assert.Empty(t, heldBy(hs))
	add := func(who, why string) {
		hs = append(hs, standing{Who: who, Why: why})
	}
	add("recommend agent", "a turn")
	add("recommend agent", "a turn")
	add("import agent", "a list")
	assert.Equal(t, "recommend agent (a turn), import agent (a list)", heldBy(hs))
	for i := range 9 {
		add("x", string(rune('a'+i)))
	}
	assert.Contains(t, heldBy(hs), ", 3 more")
}

// The next look at a model is the soonest of its reasons for one.
func TestAgain(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	ready := decision{phase: clustarrv1.ModelPhaseReady}
	assert.Zero(t, again(ready, demand{}, now))
	assert.Equal(t, 40*time.Second, again(ready, demand{lapses: now.Add(40 * time.Second)}, now))
	assert.Equal(t, 5*time.Minute, again(ready, demand{sleeps: now.Add(5 * time.Minute)}, now))
	assert.Equal(t, time.Minute, again(ready, demand{lapses: now.Add(time.Hour), sleeps: now.Add(time.Minute)}, now))
	assert.Equal(t, time.Second, again(decision{phase: clustarrv1.ModelPhaseWaking, deadline: now}, demand{}, now), "a time that has passed is soon, not never")
}

// At a manager's start the holds that stand are counted before any Model is
// reconciled, and one its caller stopped rewriting, which the bucket keeps
// for ten minutes, wakes nothing.
func TestAStartReadsTheHoldsThatStand(t *testing.T) {
	for _, tc := range []struct {
		name  string
		late  time.Duration
		holds int
	}{
		{"written a moment ago", 0, 1},
		{"last written before it would lapse", hold.Stands - 5*time.Second, 1},
		{"left by a caller that died", hold.Stands + time.Second, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := membus.New(clockwork.NewRealClock())
			require.NoError(t, bus.Ensure(t.Context(), events.Default()))
			t.Cleanup(func() { _ = bus.Close() })
			kv := bus.KV(events.BucketProgress)
			b, err := json.Marshal(schema.ModelHold{Model: "m", ID: "a"})
			require.NoError(t, err)
			_, err = kv.Put(t.Context(), events.HoldKey("m", "a"), b)
			require.NoError(t, err)

			now := time.Now().Add(tc.late)
			r := &Reconciler{Holds: kv, Now: func() time.Time { return now }, Namespace: "ns"}
			q := workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[reconcile.Request]())
			defer q.ShutDown()
			require.NoError(t, r.holdsSource().Start(t.Context(), q))
			assert.Len(t, r.board.standing("m", now), tc.holds)
			assert.Equal(t, tc.holds, q.Len())
		})
	}
}
