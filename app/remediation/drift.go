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
	"context"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/mediactl/clustarr/pkg/obs/logging"
	"github.com/mediactl/clustarr/pkg/obs/metrics"
)

// Drift (the ADR-0025 batch, C4; R§3.4, A1-12): a pass the audit lane
// alone brought about, on a key that was not due, that wrote. Every input
// has an event, a due or a version, so such a write names an input whose
// event never woke the key -- or a planner that is not deterministic. Each
// count carries a reason from driftReasons, which names the event mapping
// whose fix would have prevented it; labels never carry a title, path or
// release name.
const (
	// driftAuditWrote is an audit-lane pass that wrote.
	driftAuditWrote = "audit_wrote"
	// driftOnDemandWrote is an on-demand audit's pass that wrote (C9;
	// A1-12): its own reason, so drift per reason keeps an operator's
	// request apart from the daily audit.
	driftOnDemandWrote = "ondemand_wrote"
)

// driftReasons is every reason the loop counts drift under, with the event
// mapping to fix. TestEveryDriftReasonNamesItsEventMapping holds every
// countDrift call to a row here.
var driftReasons = map[string]string{
	driftAuditWrote:       "the wake-table rows (wakes.go) whose events feed the planner the count names: one of them should have woken the key before the audit came",
	driftOnDemandWrote:    "the same wake-table rows, found by an on-demand audit after a deliberate start: one of them should have woken the key, or the start's reckoning should have named it",
	driftIndexOrphan:      "a kind's delete reaching the leader's indexer through the change feed (libindex.Indexer): it left the deleted object's index rows",
	driftProgressOrphan:   "a kind's delete waking its key, whose pass finds the object gone and forgets it (floors.go, ended: Forget)",
	driftOwedOrphan:       "the same delete: an owed key's pass of a gone object forgets it",
	driftMediaRefDangling: "an item's delete waking its files (the item kinds' file maps, E2's parentRef projections)",
	driftDuplicatePath:    "import's path claim (scanapply): one file on disk is one MediaFile",
	driftProviderAhead:    "none to fix: a container's daily fan-out (A1-18) applies a provider's change to its children within a day; the audit's forced fan-out got there first. Counted, never alerted (the architect, 2026-12-02)",
	driftIndexStale:       "a kind's update reaching the leader's indexer through the change feed: the indexer is past the object's version and its rows are older",
	driftProgressMissing:  "a pass recording its key's progress (floors.go, ended: Passed) after the kind's create woke the key (its own-kind source); a start cut short before every key passed leaves them too, and a resumed start plans them (reason unrecorded)",
}

// driftOf reports whether a pass drifted, and the planner it is counted
// against: its only trigger was an audit's -- the audit lane's or the
// on-demand lane's (a version-lane pass writes by design) -- its key was
// not due (dueBefore zero or after now: a due pass writes by design too),
// and it wrote.
func driftOf(triggers []string, dueBefore, now time.Time, info *passInfo) (planner string, drifted bool) {
	if !auditOnly(triggers) || info == nil || !info.wrote {
		return "", false
	}
	if !dueBefore.IsZero() && !dueBefore.After(now) {
		return "", false
	}
	return info.by, true
}

// countDrift counts one drifted key and logs it with the fields that moved
// (names only) and the mapping to fix. An invariant's drift is no pass and
// says nothing of the start (since_start "").
func countDrift(ctx context.Context, k Key, planner, reason string, fields []string) {
	metrics.AuditDriftTotal.WithLabelValues(string(k.Kind), planner, reason, "").Inc()
	logging.FromContext(ctx).Info("remediation: drift: an audit wrote what no event woke", "kind", k.Kind, "namespace", k.Namespace, "name", k.Name,
		"planner", planner, "reason", reason, "fields", fields, "fix", driftReasons[reason])
}

// driftAt is when an audit pass's drift happened against the latest start:
// the start (when this manager came to hold the lease), the key's last
// pass before the audit's, and the audit pass's end; and whether it was a
// provider's change ahead of a container's due (providerAheadOfDue).
type driftAt struct {
	started, lastPass, now time.Time
	providerAhead          bool
}

// driftProviderAhead is an audit pass of a container whose daily fan-out
// was still due, that wrote only its children's provider fields: a change
// at the provider the fan-out would have applied within a day.
const driftProviderAhead = "provider_ahead_of_due"

// providerAheadOfDue reports an audit pass of a container kind whose due
// on record (dueBefore) was still ahead, and every write of which was its
// children's provider fields.
func providerAheadOfDue(kind KeyKind, dueBefore, now time.Time, writers []string) bool {
	if !kind.Container() || dueBefore.IsZero() || !dueBefore.After(now) || len(writers) == 0 {
		return false
	}
	for _, w := range writers {
		if w != writerChildProvider {
			return false
		}
	}
	return true
}

// sinceStart is the since_start label (the architect's condition B,
// 2026-12-02): "true" when the key had no pass since the latest start -- a
// key the start should have woken -- "false" when it had one, so an event
// mapping missed in steady state, and "" when no start is known.
func sinceStart(started, lastPass time.Time) string {
	switch {
	case started.IsZero():
		return ""
	case lastPass.Before(started):
		return "true"
	}
	return "false"
}

// countAuditDrift counts a drifted audit pass under its lane's reason: an
// on-demand audit's as ondemand_wrote and as that audit's miss, the audit
// lane's as audit_wrote.
func countAuditDrift(ctx context.Context, k Key, triggers []string, planner string, fields []string, at driftAt) {
	reason := driftAuditWrote
	switch {
	case at.providerAhead:
		reason = driftProviderAhead
	case onDemandMiss(triggers):
		reason = driftOnDemandWrote
		metrics.AuditOnDemandMissesTotal.WithLabelValues(string(k.Kind), planner).Inc()
	}
	since := sinceStart(at.started, at.lastPass)
	metrics.AuditDriftTotal.WithLabelValues(string(k.Kind), planner, reason, since).Inc()
	args := []any{
		"kind", k.Kind, "namespace", k.Namespace, "name", k.Name, "planner", planner, "reason", reason, "fields", fields,
		"triggers", triggers, "sinceStart", since, "fix", driftReasons[reason],
	}
	if !at.started.IsZero() {
		// The miss's cost: how long the key waited after the start for the
		// audit to reach it.
		args = append(args, "start", at.started.UTC().Format(time.RFC3339), "delay", at.now.Sub(at.started).Round(time.Second).String())
	}
	if !at.lastPass.IsZero() {
		args = append(args, "lastPass", at.lastPass.UTC().Format(time.RFC3339))
	}
	logging.FromContext(ctx).Info("remediation: drift: an audit wrote what no event woke", args...)
}

// auditOnly reports a pass an audit alone asked for -- the audit lane
// (TriggerPacer) or the on-demand lane (TriggerAudit, C9): the only kind
// whose due before the pass the drift line needs.
func auditOnly(triggers []string) bool {
	return len(triggers) == 1 && (triggers[0] == TriggerPacer || triggers[0] == TriggerAudit)
}

// onDemandMiss reports an audit-only pass's drift as the on-demand audit's
// miss (clustarr_audit_ondemand_misses_total): what a requested start left
// undone.
func onDemandMiss(triggers []string) bool {
	return len(triggers) == 1 && triggers[0] == TriggerAudit
}

// IndexChecker holds an object an audit pass read to its index rows: each
// index whose stored values differ from what its extractor answers for the
// object is counted (clustarr_library_index_drift_total{kind,ix}) and
// logged with the kind, the index and the key, never the values.
type IndexChecker interface {
	CheckIndex(ctx context.Context, obj client.Object)
}

// auditIndex checks the index rows of the object an audit-lane pass read.
func (r *Reconciler) auditIndex(ctx context.Context, info *passInfo) {
	if r.IndexCheck == nil || info == nil || info.obj == nil || !auditOnly(Triggers(ctx)) {
		return
	}
	r.IndexCheck.CheckIndex(ctx, info.obj)
}
