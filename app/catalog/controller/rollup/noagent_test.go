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

package rollup_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/lookuphold"
	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// A lookup no agent answered or a busy one refused changes nothing on an
// item with a synced condition, whatever it says: synced, an answer that
// lists nothing (no accepted release), or an earlier failure. Only an item
// never synced writes it; a timeout or any other failure reports.
func TestAnAbsentAgentKeepsWhateverIsStored(t *testing.T) {
	cond := func(status metav1.ConditionStatus, reason string) []metav1.Condition {
		return []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}, {Type: "TracksSynced", Status: status, Reason: reason}}
	}
	noAgent := fmt.Errorf("no responder serves the lookup: %w", events.ErrNoResponders)
	busy := fmt.Errorf("lookup: %w", events.ErrResponderBusy)
	stored := map[string][]metav1.Condition{
		"synced":              cond(metav1.ConditionTrue, "Kept"),
		"no accepted release": cond(metav1.ConditionFalse, "NoAcceptedRelease"),
		"an earlier failure":  cond(metav1.ConditionFalse, "RPCTimeout"),
	}
	for name, conds := range stored {
		for errName, err := range map[string]error{"no agent": noAgent, "busy": busy} {
			assert.True(t, rollup.KeptOverFailure("Artist", conds, "TracksSynced", err), "%s through %s", name, errName)
		}
		assert.False(t, rollup.KeptOverFailure("Artist", conds, "TracksSynced", nil), "%s with no error", name)
		assert.False(t, rollup.KeptOverFailure("Artist", conds, "TracksSynced", fmt.Errorf("lookup: %w", context.DeadlineExceeded)), "%s through a timeout", name)
		assert.False(t, rollup.KeptOverFailure("Artist", conds, "TracksSynced", errors.New("metadata gateway: not found")), "%s through a refusal", name)
	}
	assert.False(t, rollup.KeptOverFailure("Artist", []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}, "TracksSynced", noAgent), "never synced")
	assert.False(t, rollup.KeptOverFailure("Artist", nil, "TracksSynced", busy), "never synced")
}

// A refresh that failed of a listing already synced keeps the listing: one
// timeout says the refresh hiccuped, not that the item fails (the
// architect, 2026-12-02, reversing "a timeout still reports" for a synced
// item: rev 345's audit had 32 Artists read not-Ready and Pending for
// minutes over albums they had synced). It reports once it persists -- the
// third failure in a row (lookuphold.Persistent) -- and at once for an item
// whose stored condition is not true, or whose failure nothing counted.
func TestAFailedRefreshOfASyncedListingKeepsItUntilItPersists(t *testing.T) {
	cond := func(status metav1.ConditionStatus, reason string) []metav1.Condition {
		return []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}, {Type: "AlbumsSynced", Status: status, Reason: reason}}
	}
	synced := cond(metav1.ConditionTrue, "Reconciled")
	var streaks lookuphold.Streaks[string]
	timeout := fmt.Errorf("lookup: %w", context.DeadlineExceeded)
	refused := errors.New("metadata gateway: HTTP 500")

	assert.True(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", streaks.Failed("a", timeout)), "the first failure")
	assert.True(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", streaks.Failed("a", refused)), "the second, of another kind")
	assert.False(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", streaks.Failed("a", timeout)), "the third in a row reports")
	assert.False(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", streaks.Failed("a", timeout)), "and so does every one after it")

	assert.False(t, rollup.KeptOverFailure("Artist", cond(metav1.ConditionFalse, "RPCTimeout"), "AlbumsSynced", streaks.Failed("b", timeout)), "a listing that was not synced has nothing to keep")
	assert.False(t, rollup.KeptOverFailure("Artist", cond(metav1.ConditionFalse, "MetadataPending"), "AlbumsSynced", streaks.Failed("c", timeout)))
	assert.False(t, rollup.KeptOverFailure("Artist", nil, "AlbumsSynced", streaks.Failed("d", timeout)), "never synced")
	assert.False(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", timeout), "a failure nothing counted reports")
}

// A kept failure writes nothing on its item, so it is counted: by the
// item's kind and the failure's class (the architect, 2026-12-02, in place
// of a status message a failed refresh would have written each time).
func TestAKeptFailureIsCounted(t *testing.T) {
	synced := []metav1.Condition{{Type: "BooksSynced", Status: metav1.ConditionTrue, Reason: "Reconciled"}}
	count := func(reason string) float64 {
		var m dto.Metric
		require.NoError(t, metrics.ListingRefreshKeptTotal.WithLabelValues("Author", reason).Write(&m))
		return m.GetCounter().GetValue()
	}
	var streaks lookuphold.Streaks[string]
	timeouts, busy := count("RPCTimeout"), count("AgentBusy")

	require.True(t, rollup.KeptOverFailure("Author", synced, "BooksSynced", streaks.Failed("a", fmt.Errorf("lookup: %w", context.DeadlineExceeded))))
	assert.Equal(t, timeouts+1, count("RPCTimeout"))
	require.True(t, rollup.KeptOverFailure("Author", synced, "BooksSynced", fmt.Errorf("lookup: %w", events.ErrResponderBusy)))
	assert.Equal(t, busy+1, count("AgentBusy"))

	require.False(t, rollup.KeptOverFailure("Author", synced, "BooksSynced", nil))
	require.False(t, rollup.KeptOverFailure("Author", nil, "BooksSynced", fmt.Errorf("lookup: %w", events.ErrResponderBusy)))
	assert.Equal(t, timeouts+1, count("RPCTimeout"), "a failure that is reported is not counted as kept")
	assert.Equal(t, busy+1, count("AgentBusy"))
}

// A container whose children were once listed stays listed: its phase is
// its lifecycle, and a refresh of the listing that fails is its health,
// which the synced condition and Ready carry (the architect, 2026-12-02:
// rev 345's audit moved 32 unmonitored Artists to Pending over a failed
// refresh). Only one that has not left Pending waits for its first listing.
func TestAContainerThatWasListedStaysListed(t *testing.T) {
	assert.True(t, rollup.Listed(true, catalogv1alpha1.ContainerPhasePending), "listed by this pass")
	assert.True(t, rollup.Listed(false, catalogv1alpha1.ContainerPhaseUnmonitored), "a failed refresh of an unmonitored container")
	assert.True(t, rollup.Listed(false, catalogv1alpha1.ContainerPhaseReady))
	assert.True(t, rollup.Listed(false, catalogv1alpha1.SeriesPhaseReady), "the Series' phases read the same")
	assert.False(t, rollup.Listed(false, catalogv1alpha1.ContainerPhasePending), "never listed")
	assert.False(t, rollup.Listed(false, catalogv1alpha1.SeriesPhasePending))
	assert.False(t, rollup.Listed(false, catalogv1alpha1.ContainerPhase("")), "a new container")
}

// The gateway's in-body failure: a lookup its own limiter turned away
// (Busy) reads as a busy agent, so the stored synced condition stands; any
// other failure reports; an answer is no error (A3, 2026-12-01).
func TestAGatewayLimiterRefusalIsABusyAgent(t *testing.T) {
	synced := []metav1.Condition{{Type: "AlbumsSynced", Status: metav1.ConditionTrue, Reason: "Reconciled"}}
	assert.NoError(t, rollup.GatewayError(schema.MetadataResponse{}))

	refused := rollup.GatewayError(schema.MetadataResponse{Error: "metadata: the rate limiter cannot admit the call before the deadline: rate: Wait(n=1) would exceed context deadline", Busy: true})
	assert.ErrorIs(t, refused, events.ErrResponderBusy)
	assert.Equal(t, events.RequestBusy, events.ClassifyRequestError(refused))
	assert.True(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", refused))
	assert.False(t, rollup.KeptOverFailure("Artist", nil, "AlbumsSynced", refused), "never synced: the failure is written")

	failed := rollup.GatewayError(schema.MetadataResponse{Error: "metadata: not found"})
	assert.Error(t, failed)
	assert.Equal(t, events.RequestOther, events.ClassifyRequestError(failed))
	assert.False(t, rollup.KeptOverFailure("Artist", synced, "AlbumsSynced", failed))
}
