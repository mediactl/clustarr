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

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mediactl/clustarr/app/catalog/controller/rollup"
	"github.com/mediactl/clustarr/pkg/events"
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
			assert.True(t, rollup.KeptWithoutAgent(conds, "TracksSynced", err), "%s through %s", name, errName)
		}
		assert.False(t, rollup.KeptWithoutAgent(conds, "TracksSynced", nil), "%s with no error", name)
		assert.False(t, rollup.KeptWithoutAgent(conds, "TracksSynced", fmt.Errorf("lookup: %w", context.DeadlineExceeded)), "%s through a timeout", name)
		assert.False(t, rollup.KeptWithoutAgent(conds, "TracksSynced", errors.New("metadata gateway: not found")), "%s through a refusal", name)
	}
	assert.False(t, rollup.KeptWithoutAgent([]metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}, "TracksSynced", noAgent), "never synced")
	assert.False(t, rollup.KeptWithoutAgent(nil, "TracksSynced", busy), "never synced")
}
