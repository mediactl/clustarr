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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/mediactl/clustarr/pkg/events"
)

// KeptWithoutAgent reports a listing lookup that failed for want of an
// agent -- nothing served the verb (NoAgent), or the agent refused it as
// busy (AgentBusy) -- on an item whose listing an earlier pass synced: its
// synced condition stands True. Such a failure changes nothing on the item
// (the architect's rulings on sets 15 and 16, 2026-11-29): an unavailable
// agent is not an answer, and status moves only on one -- a listing that
// changed, or one that is missing. The item keeps the synced condition and
// its Ready as they were, writes nothing, and asks again at its retry. A
// timeout still reports: it can be an item that really fails. Set 15's roll
// left the metadata agent pulling its image for 6.5 minutes; every Album
// the start passed read NoAgent and showed not-Ready until it came back.
func KeptWithoutAgent(conds []metav1.Condition, synced string, err error) bool {
	switch events.ClassifyRequestError(err) {
	case events.RequestNoResponders, events.RequestBusy:
	default:
		return false
	}
	for i := range conds {
		if conds[i].Type == synced {
			return conds[i].Status == metav1.ConditionTrue
		}
	}
	return false
}
