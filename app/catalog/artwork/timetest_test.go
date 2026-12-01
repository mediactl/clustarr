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

package artwork_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/artwork"
	"github.com/mediactl/clustarr/app/remediation/remediationtest"
)

// The fetch plan's time test over the whole wait (the resumable-reconcile
// design §5; the ADR-0025 batch, A2): a stored original, and a fetch that
// failed, each plan the same -- fetching nothing -- at every moment up to
// the due time they named, the window edges included.
func TestAFetchPlanPlansTheSameUntilItsDueTime(t *testing.T) {
	windows := []time.Duration{artwork.RefetchAge, artwork.FailureRetry}
	sources := artwork.ResolveSources(nil, posterImages())
	cases := map[string]struct {
		objects  map[catalogv1alpha1.ImageType]artwork.Object
		failures map[catalogv1alpha1.ImageType]artwork.Failure
		written  []time.Time
	}{
		"a stored original": {
			objects: map[catalogv1alpha1.ImageType]artwork.Object{catalogv1alpha1.ImageTypePoster: stored(providerURL, catalogv1alpha1.ArtworkSourceProvider)},
			written: []time.Time{planNow},
		},
		"a fetch that failed": {
			failures: map[catalogv1alpha1.ImageType]artwork.Failure{catalogv1alpha1.ImageTypePoster: {URL: providerURL, At: planNow}},
			written:  []time.Time{planNow},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			plan := func(at time.Time) (bool, time.Time) {
				p := artwork.PlanFetch(sources, tc.objects, tc.failures, at)
				return len(p.Fetch) > 0, p.Due
			}
			n, err := remediationtest.HoldsAcross(planNow.Add(time.Second), tc.written, windows, plan)
			require.NoError(t, err)
			t.Logf("read %d times", n)
		})
	}
}
