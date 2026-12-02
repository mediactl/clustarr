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

package remediation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// TestTheLoopRunsTheStartModeItIsGiven (the ADR-0025 batch, D1; the
// architect): the loop's start mode sets whether the start passes every
// key, and clustarr_remediation_start_mode says which mode runs -- the
// counting starts are judged by it, not by the values file. The zero mode
// is full.
func TestTheLoopRunsTheStartModeItIsGiven(t *testing.T) {
	for _, tc := range []struct {
		mode      StartMode
		running   string
		passesAll bool
	}{
		{"", "full", true},
		{StartFull, "full", true},
		{StartResume, "resume", false},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			r, err := NewReconciler(nil, &Env{StartMode: tc.mode}, nil, Config{}, nil)
			require.NoError(t, err)
			assert.Equal(t, tc.passesAll, r.wakes.passesAll)
			for _, m := range []string{"full", "resume"} {
				want := 0.0
				if m == tc.running {
					want = 1
				}
				assert.Equal(t, want, gaugeValue(t, metrics.RemediationStartMode.WithLabelValues(m)), "mode %s", m)
			}
		})
	}
	_, err := ParseStartMode("sometimes")
	assert.Error(t, err)
}
