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

package transcodeplan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// The swap's probe is the first the loop takes in at or after it took in the
// worker's success, both by the manager's clock (swappingSince); the
// worker's finishedAt, by another clock, decides nothing -- a node running
// a minute ahead held the swap in Swapping (the architect's ruling,
// 2026-12-01). A block from before swappingSince is read by finishedAt.
func TestTheSwapIsTimedByTheManagersClock(t *testing.T) {
	took := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) // the manager took the success in
	at := func(d time.Duration) *metav1.Time { m := metav1.NewTime(took.Add(d)); return &m }
	tag := Tag("hevc", "h1")
	block := func(since, finished *metav1.Time) *catalogv1alpha1.TranscodeState {
		return &catalogv1alpha1.TranscodeState{
			Phase: catalogv1alpha1.TranscodePhaseSwapping, Profile: "hevc", ProfileHash: "h1",
			SwappingSince: since, FinishedAt: finished,
		}
	}
	probed := func(d time.Duration, profile string) *catalogv1alpha1.MediaFileStatus {
		return &catalogv1alpha1.MediaFileStatus{ProbedAt: at(d), MediaInfo: &commonv1.MediaInfo{TranscodeProfile: profile}}
	}
	cases := []struct {
		name           string
		block          *catalogv1alpha1.TranscodeState
		draft          *catalogv1alpha1.MediaFileStatus
		done, mismatch bool
	}{
		{"the worker a minute ahead: its swap's probe, taken in a second on", block(at(0), at(time.Minute)), probed(time.Second, tag), true, false},
		{"taken in on the same second", block(at(0), at(time.Minute)), probed(0, tag), true, false},
		{"the source's own probe, before the swap", block(at(0), at(-time.Hour)), probed(-2*time.Hour, ""), false, false},
		{"another tag swapped in", block(at(0), at(time.Minute)), probed(time.Second, "hevc@other"), true, true},
		{"from before swappingSince: by finishedAt", block(nil, at(0)), probed(time.Second, tag), true, false},
		{"from before swappingSince, the worker ahead", block(nil, at(time.Minute)), probed(time.Second, tag), false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done, mismatch := SwapIncorporated(tc.block, tc.draft)
			assert.Equal(t, tc.done, done)
			assert.Equal(t, tc.mismatch, mismatch)
		})
	}
}
