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

// Only a lookup no agent answered or a busy one refused, on an item whose
// listing an earlier pass synced, changes nothing: a timeout or a refusal
// reports (the item may really fail), and an item never synced has no
// listing to keep.
func TestOnlyAnAbsentAgentOverASyncedListingIsKept(t *testing.T) {
	synced := []metav1.Condition{{Type: "TracksSynced", Status: metav1.ConditionTrue}}
	failing := []metav1.Condition{{Type: "TracksSynced", Status: metav1.ConditionFalse}}
	noAgent := fmt.Errorf("no responder serves the lookup: %w", events.ErrNoResponders)
	for _, c := range []struct {
		name  string
		conds []metav1.Condition
		err   error
		want  bool
	}{
		{"no agent over a synced listing", synced, noAgent, true},
		{"no error", synced, nil, false},
		{"a timeout", synced, fmt.Errorf("lookup: %w", context.DeadlineExceeded), false},
		{"a busy agent over a synced listing", synced, fmt.Errorf("lookup: %w", events.ErrResponderBusy), true},
		{"a gateway's refusal", synced, errors.New("metadata gateway: not found"), false},
		{"no agent, never synced", nil, noAgent, false},
		{"no agent, already failing", failing, noAgent, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, rollup.KeptWithoutAgent(c.conds, "TracksSynced", c.err))
		})
	}
}
