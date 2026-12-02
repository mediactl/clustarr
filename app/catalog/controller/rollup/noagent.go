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

package rollup

import (
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
)

// KeptWithoutAgent reports a listing lookup that failed for want of an
// agent -- nothing served the verb (NoAgent), or the agent refused it as
// busy (AgentBusy), its own rate limiter's refusal included (GatewayError)
// -- on an item that has a synced condition at all. Such a
// failure changes nothing on the item (the architect's rulings on sets 15,
// 16 and 16b, 2026-11-29): an unavailable agent is not an answer, and
// status moves only on one -- a listing that changed, or one that is
// missing. The item keeps the synced condition as stored, whatever its
// status or reason -- an answer (synced, no accepted release) or an earlier
// failure, which one failure's reason rewritten as another's would only
// churn -- with Ready and its rollups read from it, writes nothing, and
// asks again at its retry. Only an item with no synced condition yet writes
// the failure. A timeout still reports: it can be an item that really
// fails. Set 15's roll left the metadata agent pulling its image for 6.5
// minutes; every Album the start passed read NoAgent and showed not-Ready
// until it came back, and set 16b's turned 200 Albums' "no accepted
// release" into NoAgent.
func KeptWithoutAgent(conds []metav1.Condition, synced string, err error) bool {
	switch events.ClassifyRequestError(err) {
	case events.RequestNoResponders, events.RequestBusy:
	default:
		return false
	}
	for i := range conds {
		if conds[i].Type == synced {
			return true
		}
	}
	return false
}

// GatewayError is a metadata lookup's in-body failure as an error, nil when
// the gateway answered. A lookup its own rate limiter turned away, or a
// provider throttled (resp.Busy), reads as a busy agent,
// events.ErrResponderBusy: unanswered,
// not failed, so KeptWithoutAgent keeps the synced condition an item
// stores (the architect's A3 on set 17's kill start, 2026-12-01, where
// MusicBrainz's one request a second turned 121 Artists' listings away and
// each stored RPCError over albums it had synced).
func GatewayError(resp schema.MetadataResponse) error {
	switch {
	case resp.Error == "":
		return nil
	case resp.Busy:
		return fmt.Errorf("metadata gateway: %s: %w", resp.Error, events.ErrResponderBusy)
	}
	return fmt.Errorf("metadata gateway: %s", resp.Error)
}
