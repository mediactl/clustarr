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

package transcode_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/remediation"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
	"github.com/mediactl/clustarr/app/transcode/task"
	"github.com/mediactl/clustarr/app/transcode/transcodeplan"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/records"
)

// The file path's time test (the resumable-reconcile design §5): a file at
// rest, read again at a later moment with nothing else changed, plans what
// it planned before until the due time it named -- every planner
// cmd/manager binds, on the transcode harness, the transcode planner's
// states first. The item path's is app/remediation/itemtest/timetest.

// transcodeWindows are the windows the transcode planner and admission
// read: an edge of each, from every moment the file holds, is a moment the
// file is read at.
var transcodeWindows = []time.Duration{
	time.Minute, // republishEvery, inflightRecheck, RequeueBackoff[0]
	transcodeplan.LeaseLostGrace, events.TranscodeLeaseTTL,
	2 * time.Minute,                                     // admission's grant ttl
	records.RepublishWindow,                             // an unclaimed dispatch's withdrawal
	5 * time.Minute, 15 * time.Minute, 30 * time.Minute, // RequeueBackoff
}

// pass runs one pass of mf, once the loop's cache holds mf as new as the
// apiserver does, and returns its result with the loop's own account of
// whether it wrote (remediation.PassReport).
func (h *harness) pass(t *testing.T, mf *catalogv1alpha1.MediaFile) (reconcile.Result, remediation.PassReport) {
	t.Helper()
	h.synced(t, mf)
	ctx, report := remediation.Reported(context.Background())
	res, err := h.r.Reconcile(ctx, remediation.Key{Kind: remediation.KindMediaFile, Namespace: mf.Namespace, Name: mf.Name})
	require.NoError(t, err)
	return res, report()
}

// synced waits until the loop's cache holds mf at the apiserver's version.
func (h *harness) synced(t *testing.T, mf *catalogv1alpha1.MediaFile) {
	t.Helper()
	var fresh catalogv1alpha1.MediaFile
	require.NoError(t, h.c.Get(context.Background(), client.ObjectKeyFromObject(mf), &fresh))
	require.Eventually(t, func() bool {
		var cached catalogv1alpha1.MediaFile
		return h.cache.Get(context.Background(), client.ObjectKeyFromObject(mf), &cached) == nil &&
			cached.ResourceVersion == fresh.ResourceVersion
	}, 10*time.Second, 10*time.Millisecond, "the cache never saw %s", mf.Name)
}

// settle passes mf until cond holds of it, leaving time between passes for
// what answers them off the loop (the probe agent, admission's pass).
func (h *harness) settle(t *testing.T, mf *catalogv1alpha1.MediaFile, what string, cond func(*catalogv1alpha1.MediaFile) bool) *catalogv1alpha1.MediaFile {
	t.Helper()
	var got catalogv1alpha1.MediaFile
	require.Eventually(t, func() bool {
		h.pass(t, mf)
		require.NoError(t, h.c.Get(context.Background(), client.ObjectKeyFromObject(mf), &got))
		return cond(&got)
	}, time.Minute, 200*time.Millisecond, "the file never got %s", what)
	return &got
}

// holds is the time test of one file at rest. It passes the file until two
// passes in a row have written nothing (with time between them for what
// answers off the loop), takes what the last asked for as its due time,
// and reads the file again at each later moment short of that: no pass may
// write, by the loop's own account of the pass, and the pass names the
// same due time, as a moment. A file that named none is read the same way,
// far on, and must name none. No file is read past quietUntil, when it is
// given: the moment a source other than the file's own timer may write it
// (admission, from a backoff's end).
func (h *harness) holds(t *testing.T, mf *catalogv1alpha1.MediaFile, quietUntil time.Time) {
	t.Helper()
	var (
		after time.Duration
		last  remediation.PassReport
	)
	quiet := 0
	for i := 0; i < 12 && quiet < 2; i++ {
		res, report := h.pass(t, mf)
		after, last = res.RequeueAfter, report
		if report.Wrote {
			quiet = 0
		} else {
			quiet++
		}
		time.Sleep(300 * time.Millisecond)
	}
	require.Equal(t, 2, quiet, "the file never comes to rest: every pass of it writes (the last: %s, fields %v)", last.By, last.Fields)

	from := h.clock.Now()
	until, due := from.Add(remediationtest.Far), time.Time{}
	if after > 0 {
		due = from.Add(after)
		until = due
	}
	if !quietUntil.IsZero() && quietUntil.Before(until) {
		until = quietUntil
	}
	movie := &catalogv1alpha1.Movie{}
	movie.Namespace, movie.Name = mf.Namespace, mf.Spec.MediaRef.Name
	written, err := remediationtest.Stamps(context.Background(), h.c, mf, movie)
	require.NoError(t, err)
	read := remediationtest.Moments(from, until, written, transcodeWindows)
	require.NotEmpty(t, read, "setup: there is no moment to read the file at again")
	for _, at := range read {
		h.clock.Advance(at.Sub(h.clock.Now()))
		res, report := h.pass(t, mf)
		on := at.Sub(from).Round(time.Second)
		if report.Wrote {
			t.Fatalf("read again %s on, the pass wrote (%s; fields %v) -- before the due time it had named (%s)", on, report.By, report.Fields, dueText(from, due))
		}
		switch {
		case due.IsZero() && res.RequeueAfter > 0:
			t.Fatalf("read again %s on, the pass names a due time (%s on) where it had named none: nothing wakes the file for it", on, (on + res.RequeueAfter).Round(time.Second))
		case !due.IsZero() && res.RequeueAfter <= 0:
			t.Fatalf("read again %s on, the pass names no due time; it had named %s", on, dueText(from, due))
		case !due.IsZero():
			if drift := at.Add(res.RequeueAfter).Sub(due); drift < -time.Second || drift > time.Second {
				t.Fatalf("read again %s on, the pass names another due time: %s, where it had named %s", on, dueText(from, at.Add(res.RequeueAfter)), dueText(from, due))
			}
		}
	}
	if due.IsZero() {
		t.Logf("%s: no due time; read %d times over %s", mf.Name, len(read), until.Sub(from).Round(time.Second))
		return
	}
	// The due time itself: what the file does then is its own business.
	h.clock.Advance(due.Add(time.Second).Sub(h.clock.Now()))
	_, report := h.pass(t, mf)
	t.Logf("%s: due %s on; read %d times before it; at the due time the pass wrote=%v (%s)", mf.Name, after.Round(time.Second), len(read), report.Wrote, report.By)
}

func dueText(from, due time.Time) string {
	if due.IsZero() {
		return "none"
	}
	return due.Sub(from).Round(time.Second).String() + " on"
}

// TestTheFilePlanChangesOnlyAtTheDueTimeItNamed is the time test over the
// file planners, in the transcode planner's states: waiting for a slot,
// dispatched and unclaimed, running on a worker whose lease is gone, in
// backoff after the worker was lost, and a file the profile has already
// transcoded.
func TestTheFilePlanChangesOnlyAtTheDueTimeItNamed(t *testing.T) {
	t.Run("waiting for a slot", func(t *testing.T) {
		h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 0}, direct: true})
		mf := h.create(t, "heat-1995")
		h.settle(t, mf, "Planned", phase(catalogv1alpha1.TranscodePhasePlanned))
		h.holds(t, mf, time.Time{})
	})
	t.Run("queued and unclaimed", func(t *testing.T) {
		h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 1}, direct: true})
		mf := h.create(t, "heat-1995")
		h.settle(t, mf, "Queued", phase(catalogv1alpha1.TranscodePhaseQueued))
		h.holds(t, mf, time.Time{})
	})
	t.Run("running, its lease gone", func(t *testing.T) {
		h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 1}, direct: true})
		mf := h.create(t, "heat-1995")
		h.ghostRunning(t, mf)
		h.holds(t, mf, time.Time{})
	})
	t.Run("backing off after its worker was lost", func(t *testing.T) {
		h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 1}, direct: true})
		mf := h.create(t, "heat-1995")
		h.ghostRunning(t, mf)
		// No slot from here on: the file's next dispatch is admission's to
		// grant, at the backoff's end, and the test reads it up to that.
		h.ledger.SetSlots(map[string]int32{"cpu": 0})
		h.clock.Advance(transcodeplan.LeaseLostGrace + time.Second)
		lost := h.settle(t, mf, "WorkerLost", func(m *catalogv1alpha1.MediaFile) bool {
			return m.Status.Transcode != nil && m.Status.Transcode.Phase == catalogv1alpha1.TranscodePhasePlanned &&
				m.Status.Transcode.NextAttemptAt != nil
		})
		h.holds(t, mf, lost.Status.Transcode.NextAttemptAt.Time)
	})
	t.Run("already transcoded", func(t *testing.T) {
		h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 1}, direct: true})
		mf := h.createAs(t, "heat-1995", ".mp4")
		h.settle(t, mf, "probed", func(m *catalogv1alpha1.MediaFile) bool { return m.ProbeCurrent() })
		h.holds(t, mf, time.Time{})
	})
}

// ghostRunning dispatches mf and has a worker that left no lease claim it:
// the file is Running, its lease gone from the first pass on.
func (h *harness) ghostRunning(t *testing.T, mf *catalogv1alpha1.MediaFile) {
	t.Helper()
	q := h.settle(t, mf, "Queued", phase(catalogv1alpha1.TranscodePhaseQueued))
	seq := q.Status.Transcode.Dispatch.Seq
	require.Eventually(t, func() bool { return h.storedTasks(t, q.UID) == 1 }, 10*time.Second, 50*time.Millisecond)
	ghost := task.Answers(h.raw.KV(events.BucketTranscodes), "ghost-pod")
	v, err := ghost.Claim(context.Background(), events.RecordKey(string(q.UID)), seq, false)
	require.NoError(t, err)
	require.Equal(t, records.Wrote, v)
	require.NoError(t, h.raw.PurgeSubject(context.Background(), events.StreamWorkTranscode, events.WorkTranscodeTaskSubjectAnyPool(string(q.UID))))
	h.settle(t, mf, "Running on the ghost", phase(catalogv1alpha1.TranscodePhaseRunning))
	h.pass(t, mf) // the first pass to read it Running notes the lease missing
}
