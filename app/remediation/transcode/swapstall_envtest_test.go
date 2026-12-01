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
	"os"
	"strings"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/transcode/task"
	"github.com/mediactl/clustarr/app/transcode/worker"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A swap whose probe the agent answers some seconds after the request --
// as talos's did, 21 s on (2026-11-29 04:51, One Piece s21e08, left in
// Swapping for 34 minutes until a new manager's first pass took the answer
// in) -- is incorporated, by the record source's wake alone.
func TestASwapWhoseProbeIsAnsweredLaterIsIncorporated(t *testing.T) {
	var mf *catalogv1alpha1.MediaFile
	h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 0}, probeDelay: 3 * time.Second, seed: func(h *harness) {
		h.swapTag.Store("hevc@d1spatched")
		mf = h.seeded(t, "heat-1995", "", 0)
		out := strings.TrimSuffix(mf.Spec.Path, ".mkv") + ".mp4"
		require.NoError(t, os.WriteFile(h.local(out), []byte("encoded"), 0o644))
		finished := metav1.NewTime(time.Now().UTC().Truncate(time.Second).Add(-time.Minute))
		st := mf.Status.DeepCopy()
		st.ProbedAt = new(metav1.NewTime(finished.Add(-2 * time.Hour)))
		st.LastSeq = 7
		st.Transcode = &catalogv1alpha1.TranscodeState{
			Phase: catalogv1alpha1.TranscodePhaseSwapping, Profile: "hevc", ProfileHash: "d1spatched", ProfileTag: "hevc@d1spatched",
			ProbeHash: st.ProbeHash, FinishedAt: &finished, Class: "cpu", Hardware: "auto", Attempts: 1,
			Dispatch: &catalogv1alpha1.Dispatch{Seq: 7, AnsweredSeq: 7, DispatchedAt: metav1.NewTime(finished.Add(-time.Hour))},
			Result:   &catalogv1alpha1.TranscodeOutput{OutputPath: out, OutputSizeBytes: 7},
		}
		seedStatus(t, h.c, mf, *st)
	}})
	waitFile(t, h.c, mf, "the swap is incorporated after a late probe answer", phase(catalogv1alpha1.TranscodePhaseSucceeded))
}

// The same with what a live process holds: the file is planned, dispatched,
// transcoded and swapped in this manager, each step leaving its timers,
// wakes and ledger entries, before its swap's probe is answered late -- and
// with the worker's clock ahead of the manager's, which held the swap in
// Swapping for good while finishedAt, the worker's stamp, was compared with
// probedAt, the manager's (the architect's ruling, 2026-12-01).
func TestATranscodeRunHereWhoseSwapProbeIsAnsweredLaterIsIncorporated(t *testing.T) {
	delay := 3 * time.Second
	if d, err := time.ParseDuration(os.Getenv("SWAPSTALL_DELAY")); err == nil {
		delay = d
	}
	h := newHarness(t, harnessOptions{slots: map[string]int32{"cpu": 1}, probeDelay: delay})
	h.worker(t, "cpu", func(_ context.Context, tk task.Task, _ worker.Options) worker.Outcome {
		// The worker stamps finishedAt from the wall clock, seconds ahead of
		// the loop's (the harness's clock started at its creation): a
		// worker's node running ahead of the manager's. The loop's clock
		// moves on a second, past the source's own probe, and stays behind
		// the worker's.
		h.clock.Advance(time.Second)
		if err := os.WriteFile(h.local(tk.OutputPath), []byte("encoded"), 0o644); err != nil {
			return worker.Outcome{Code: worker.ExitRetriable, Err: err}
		}
		return worker.Outcome{Code: worker.ExitOK, Result: &task.Result{OutputPath: tk.OutputPath, OutputSizeBytes: int64(len("encoded"))}}
	})
	taken, stalled := answerChecks("clustarr-probes", "taken"), answerChecks("clustarr-probes", "stalled")
	mf := h.file(t, "heat-1995")
	swapping := waitFile(t, h.c, mf, "Swapping", phase(catalogv1alpha1.TranscodePhaseSwapping))
	require.True(t, swapping.Status.Transcode.FinishedAt.After(h.clock.Now()), "setup: the worker's clock runs ahead of the loop's")
	require.NotNil(t, swapping.Status.Transcode.SwappingSince, "the swap is timed by the loop's own clock")
	got := waitFile(t, h.c, mf, "the swap is incorporated after a late probe answer", phase(catalogv1alpha1.TranscodePhaseSucceeded))
	require.True(t, strings.HasSuffix(got.Spec.Path, ".mp4"), "the path takeover")
	// The stall detector saw the probe answers taken in by their own wakes.
	assert.Greater(t, answerChecks("clustarr-probes", "taken"), taken, "no probe answer was checked: the detector is not wired")
	assert.Equal(t, stalled, answerChecks("clustarr-probes", "stalled"))
}

// answerChecks reads clustarr_remediation_answer_checks_total.
func answerChecks(bucket, result string) float64 {
	var m dto.Metric
	if err := metrics.RemediationAnswerChecksTotal.WithLabelValues(bucket, result).Write(&m); err != nil {
		return -1
	}
	return m.GetCounter().GetValue()
}
