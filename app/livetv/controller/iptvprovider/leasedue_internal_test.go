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
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	clustarrv1 "github.com/mediactl/clustarr/api/clustarr/v1alpha1"
)

// TestABlocksOwnerIsReadAgainWhenItsLeaseRunsOut (the ADR-0025 batch, C7;
// A2's time rule): a Lease nobody renews changes no more, so no event says
// it expired -- the informer's resync was what came back for it. The pass
// answers the first live Lease's end as its due, the same instant at every
// pass before it, and names each block's owner until then; a pass at that
// instant reads that block unowned and answers the next Lease's end.
func TestABlocksOwnerIsReadAgainWhenItsLeaseRunsOut(t *testing.T) {
	// A Lease's MicroTime reads back in local time: instants are compared
	// with Equal.
	renewed := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	lease := func(device, holder string, seconds int32) *coordinationv1.Lease {
		return &coordinationv1.Lease{
			ObjectMeta: metav1.ObjectMeta{Namespace: "media", Name: LeaseName(device)},
			Spec: coordinationv1.LeaseSpec{
				HolderIdentity: ptr.To(holder), RenewTime: &metav1.MicroTime{Time: renewed},
				LeaseDurationSeconds: ptr.To(seconds),
			},
		}
	}
	s := runtime.NewScheme()
	require.NoError(t, clustarrv1.AddToScheme(s))
	require.NoError(t, coordinationv1.AddToScheme(s))
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(
		lease("AAA", "plex-0", 30), lease("BBB", "plex-1", 90), lease("CCC", "plex-2", 5),
	).Build()
	r := &Reconciler{Client: c}
	blocks := func() []clustarrv1.BlockStatus {
		return []clustarrv1.BlockStatus{{DeviceID: "AAA"}, {DeviceID: "BBB"}, {DeviceID: "CCC"}, {DeviceID: "DDD"}}
	}
	owners := func(at time.Time) ([]string, time.Time) {
		t.Helper()
		bs := blocks()
		next, err := r.owners(t.Context(), "media", bs, at)
		require.NoError(t, err)
		out := make([]string, 0, len(bs))
		for _, b := range bs {
			out = append(out, b.Owner)
		}
		return out, next
	}

	first := renewed.Add(30 * time.Second)
	for _, at := range []time.Duration{6 * time.Second, 20 * time.Second, 30*time.Second - time.Nanosecond} {
		got, next := owners(renewed.Add(at))
		assert.Equal(t, []string{"plex-0", "plex-1", "", ""}, got, "%s after the renewal", at)
		assert.True(t, first.Equal(next), "%s after the renewal, the first live Lease's end is the due (got %s)", at, next)
		assert.Equal(t, first.Sub(renewed.Add(at)), leaseRequeue(next, renewed.Add(at)).RequeueAfter)
	}
	got, next := owners(first)
	assert.Equal(t, []string{"", "plex-1", "", ""}, got, "at its end the block is unowned")
	assert.True(t, renewed.Add(90*time.Second).Equal(next), "and the next Lease's end is the due (got %s)", next)

	got, next = owners(renewed.Add(90 * time.Second))
	assert.Equal(t, []string{"", "", "", ""}, got)
	assert.True(t, next.IsZero(), "no live Lease: no due")
	assert.Zero(t, leaseRequeue(next, renewed.Add(90*time.Second)).RequeueAfter)
}
