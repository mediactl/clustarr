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

	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	"github.com/mediactl/clustarr/app/catalog/controller/lookuphold"
	"github.com/mediactl/clustarr/pkg/events"
	"github.com/mediactl/clustarr/pkg/events/schema"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// KeptOverFailure reports a listing lookup's failure that changes nothing
// on its item: the synced condition stays as stored, Ready and the rollups
// read it, nothing is written, and the item asks again at its retry.
//
// A lookup that failed for want of an agent -- nothing served the verb
// (NoAgent), or the agent refused it as busy (AgentBusy), its own rate
// limiter's refusal and a provider's throttle included (GatewayError) -- is
// kept on an item that has a synced condition at all, whatever its status
// or reason (the architect's rulings on sets 15, 16 and 16b, 2026-11-29):
// an unavailable agent is not an answer, and status moves only on one -- a
// listing that changed, or one that is missing. That keeps an answer
// (synced, no accepted release) and an earlier failure alike, which one
// failure's reason rewritten as another's would only churn. Set 15's roll
// left the metadata agent pulling its image for 6.5 minutes; every Album
// the start passed read NoAgent and showed not-Ready until it came back,
// and set 16b's turned 200 Albums' "no accepted release" into NoAgent.
//
// Any other failure -- a timeout, the gateway's error -- is kept only as a
// refresh that failed of a listing already synced (the condition stored is
// True), and only until it persists: the lookup's caller counts its
// failures in a row (lookuphold.Holds or Streaks), and the third
// (lookuphold.Persistent) reports, as does a failure nothing counted. The
// architect, 2026-12-02, reversing "a timeout still reports: it can be an
// item that really fails" for a synced item: rev 345's on-demand audit
// forced 387 Artists' listings, 32 timed out behind MusicBrainz's throttle,
// and each read not-Ready and Pending for minutes over albums it had
// synced. An item that really fails still says so, three lookups later. An
// item whose condition is not True has nothing to keep, and writes the
// failure as before.
//
// A kept failure is written nowhere on the item, so each pass that keeps
// one is counted, by kind (the item's: "Artist", "Album", ...) and the
// failure's class (clustarr_listing_refresh_kept_total); a pass inside a
// hold repeats its failure and is counted again.
func KeptOverFailure(kind string, conds []metav1.Condition, synced string, err error) bool {
	if err == nil {
		return false
	}
	var stored *metav1.Condition
	for i := range conds {
		if conds[i].Type == synced {
			stored = &conds[i]
		}
	}
	if stored == nil {
		return false
	}
	class := events.ClassifyRequestError(err)
	kept := class.NotRun()
	if !kept {
		n := lookuphold.Consecutive(err)
		kept = stored.Status == metav1.ConditionTrue && n > 0 && n < lookuphold.Persistent
	}
	if kept {
		metrics.ListingRefreshKeptTotal.WithLabelValues(kind, class.Reason()).Inc()
	}
	return kept
}

// Listed reports a container whose children have been listed: by this pass
// (synced), or before it -- its stored phase has left Pending. A phase is
// the item's lifecycle and a failed refresh of the listing its health,
// which the synced condition and Ready carry: a container that was listed
// does not wait for its first listing again because a later one failed
// (the architect, 2026-12-02: rev 345's audit moved 32 unmonitored Artists
// to Pending over a refresh MusicBrainz throttled). P is a container's
// phase, the Series' included; each names its first one Pending.
func Listed[P ~string](synced bool, stored P) bool {
	return synced || (stored != "" && stored != P(catalogv1alpha1.ContainerPhasePending))
}

// GatewayError is a metadata lookup's in-body failure as an error, nil when
// the gateway answered. A lookup its own rate limiter turned away, or a
// provider throttled (resp.Busy), reads as a busy agent,
// events.ErrResponderBusy: unanswered,
// not failed, so KeptOverFailure keeps the synced condition an item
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
