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

package metrics

// Remediation loop telemetry (loop spec 2026-10-06 §3.19), manager only.
var (
	// RemediationPassesTotal counts loop passes by key kind, outcome
	// (applied, unchanged, conflict, stale, paced, error) and trigger: the
	// first thing that asked for the pass since the key's last one began,
	// a source's name as the loop registers it ("S1", "S16/clustarr-probes",
	// "own/Series"), with "@start" for an add made from the cache's initial
	// list, or timer, retry or error (app/remediation, wakes.go).
	RemediationPassesTotal = newCounterVec("clustarr_remediation_passes_total",
		"Remediation loop passes, by key kind, outcome and what woke the pass.", "kind", "outcome", "trigger")
	// RemediationWakesTotal counts every request for a pass, by key kind
	// and trigger: several are answered by one pass, so against the passes
	// counter it is how much a source's requests coalesce (ADR-0025, part 11).
	RemediationWakesTotal = newCounterVec("clustarr_remediation_wakes_total",
		"Requests for a remediation pass, by key kind and trigger; several are answered by one pass.", "kind", "trigger")
	// RemediationStartSettledSeconds is how long this process's loop took
	// from its first pass to the first five seconds with nothing queued
	// and no pass running: what a start costs, 0 until it has settled.
	RemediationStartSettledSeconds = newGaugeVec("clustarr_manager_start_settled_seconds",
		"Seconds from the remediation loop's first pass to its queue first standing empty with no pass running; 0 until then.")
	// RemediationStartSettledTimestamp is when that settling happened, in
	// Unix seconds: against the moment clustarr_manager_leader became 1 it
	// is the start from taking the lease, the cache's sync included, which
	// the seconds above leave out (the loop's first pass comes after it).
	RemediationStartSettledTimestamp = newGaugeVec("clustarr_manager_start_settled_timestamp_seconds",
		"Unix time at which the remediation loop's start settled; 0 until then.")
	// ItemAppliesTotal counts an item pass's status applies, the catalog
	// declaration and each other manager's set, by what became of each:
	// kept (the pass remembered this declaration left the item as it is,
	// so nothing was sent), unchanged (sent, and the answer left the item
	// at the version it was read at: the whole merge ran to change
	// nothing), written (the version moved) and conflict. The passes
	// counter's "applied" outcome is unchanged plus written; this is the
	// split (ADR-0025, part 11).
	ItemAppliesTotal = newCounterVec("clustarr_item_applies_total",
		"Item status applies, by item kind, field manager and result (kept, unchanged, written, conflict).", "kind", "manager", "result")
	// ItemApplyMemoryReadsTotal counts the questions put to the apply memory
	// kept in the library store (ADR-0025, part 5), by where the answer came
	// from: memory (held in this process), store (a row read by primary
	// key), none (the store holds no row: the item was never applied by a
	// manager with the memory) and error (the store could not say; the
	// apply is sent). ItemApplyMemoryReadSeconds is the time the store,
	// none and error answers took in all: a start asks once per item. Both
	// are by the name the memory is kept under: a field manager's (catalog)
	// for its applies, sync/children for the containers' fan-out memo,
	// which is kept in the same table.
	ItemApplyMemoryReadsTotal = newCounterVec("clustarr_item_apply_memory_reads_total",
		"Questions put to the persisted apply memory, by the name it is kept under and where the answer came from (memory, store, none, error).", "manager", "result")
	ItemApplyMemoryReadSeconds = newCounterVec("clustarr_item_apply_memory_read_seconds_total",
		"Seconds spent reading the persisted apply memory from the library store, by the name it is kept under.", "manager")
	// The shadow start (ADR-0025, part 1; the resumable-reconcile design
	// §9): beside the start-up pass, the loop reckons what a start that
	// passed only what changed would have woken. StartShadowKeys is the
	// reckoning's sizes (wake, owed, due, and unknown: the library rows no
	// pass was ever recorded for); StartShadowMissedTotal the keys
	// the start-up pass wrote for that the reckoning did not name and that
	// were not due, by key kind and what wrote; StartShadowOverwokenTotal
	// the keys it named whose pass wrote nothing; StartShadowUnknownTotal
	// would-be misses for keys no pass was ever recorded for.
	StartShadowKeys = newGaugeVec("clustarr_start_shadow_keys",
		"Keys in the shadow start's reckoning, by set (wake, owed, due, unknown, fanout, behind).", "set")
	// StartShadowBucketBehind is, for each record bucket, how many
	// revisions lay between its stored floor and its end when this
	// manager's waker opened: what was written while no manager ran. -1 is
	// a bucket with no cursor of its incarnation, whose start is not
	// compared.
	StartShadowBucketBehind = newGaugeVec("clustarr_start_shadow_bucket_behind",
		"Revisions between a record bucket's stored floor and its end when this manager's waker opened; -1 with no cursor.", "bucket")
	// FloorHeldKeys and FloorLag are how each ordered source's floor
	// stands (the resumable-reconcile design §3.3): the holds its keys
	// still have on it, and how far it is behind what the source has
	// delivered. Both read zero long after a start has settled; a held
	// count that stays up is a pinned floor.
	FloorHeldKeys = newGaugeVec("clustarr_floor_held_keys",
		"Holds that keys still have on an ordered source's floor, by source (a library kind, a record bucket).", "source")
	FloorLag = newGaugeVec("clustarr_floor_lag",
		"How far an ordered source's floor is behind what the source has delivered, in versions or revisions, by source.", "source")
	// StartShadowBucketCatchUp is what a bucket's waker caught up on from
	// its floor at this start: how many entries, and how long it took.
	StartShadowBucketCatchUp = newGaugeVec("clustarr_start_shadow_bucket_catchup",
		"What a record bucket's waker caught up on from its floor at this start, by bucket and measure (entries, seconds).", "bucket", "measure")
	// StartShadowBucketTrimmedTotal counts the starts at which a bucket's
	// oldest revision was past its stored floor: an entry written and gone
	// again while no manager ran would have been delivered by nothing.
	StartShadowBucketTrimmedTotal = newCounterVec("clustarr_start_shadow_bucket_trimmed_total",
		"Starts at which a record bucket's oldest revision was past its stored floor.", "bucket")
	// StartShadowUncompared is how many sources this start could not
	// answer for (a library kind or a bucket with no cursor, the custom
	// resources before a start has recorded them): with any, the start is
	// compared for the rest and does not count among those that show the
	// cursors miss nothing.
	StartShadowUncompared = newGaugeVec("clustarr_start_shadow_uncompared",
		"Sources this start's reckoning could not answer for; 0 is a start that counts.")
	StartShadowMissedTotal = newCounterVec("clustarr_start_shadow_missed_total",
		"Keys the start-up pass wrote for that a resumable start would not have woken, by key kind and what wrote.", "kind", "planner")
	// StartShadowPacedTotal counts the keys the start-up pass wrote for
	// that the reckoning did not name, where all it wrote was a request
	// through the record pacer: the pacer starts empty, so the start
	// brought forward what was waiting for its slot.
	StartShadowPacedTotal = newCounterVec("clustarr_start_shadow_paced_total",
		"Keys the start-up pass wrote only paced requests for, which a resumable start writes at their stored due time, by key kind and planner.", "kind", "planner")
	// StartShadowLiveTotal counts the start-up pass's writes a
	// leader-local ledger's own wake made too, before the start settled.
	StartShadowLiveTotal = newCounterVec("clustarr_start_shadow_live_total",
		"Keys the start-up pass wrote for first whose write a leader-local ledger's own wake also asked for before the start settled, by key kind and source.", "kind", "source")
	// RemediationAnswerChecksTotal counts the live record answers the loop
	// checked were taken in (app/remediation answercheck.go): taken within
	// the check's five minutes, stalled (first taken in by the check's own
	// pass or later; each is logged with the key's passes since), or idle
	// (nothing to take in).
	RemediationAnswerChecksTotal = newCounterVec("clustarr_remediation_answer_checks_total",
		"Live record answers checked for being taken in, by bucket and result (taken, stalled, idle).", "bucket", "result")
	StartShadowOverwokenTotal = newCounterVec("clustarr_start_shadow_overwoken_total",
		"Keys a resumable start would have woken whose pass wrote nothing, by key kind.", "kind")
	StartShadowUnknownTotal = newCounterVec("clustarr_start_shadow_unknown_total",
		"Would-be misses of the shadow start for keys no pass was ever recorded for, by key kind.", "kind")
	// ProgressFlushesTotal counts the flushes of the loop's progress writer
	// (pkg/library/readwrite.Progress: passes, owed keys, cursors), by
	// result (ok, error); ProgressFlushRowsTotal the rows they carried, by
	// what they are (progress, refs, owed, settled, forgotten, handled,
	// cursor); ProgressFlushSeconds the time the flushes took. A start
	// writes a row per pass until it passes only what changed.
	ProgressFlushesTotal = newCounterVec("clustarr_progress_flushes_total",
		"Flushes of the remediation loop's progress writer, by result (ok, error).", "result")
	ProgressFlushRowsTotal = newCounterVec("clustarr_progress_flush_rows_total",
		"Rows the progress writer's flushes carried, by what they are (progress, refs, owed, settled, forgotten, handled, cursor).", "rows")
	ProgressFlushSeconds = newCounterVec("clustarr_progress_flush_seconds_total",
		"Seconds the progress writer's flushes took.")
	// RemediationPlannerFailuresTotal counts planner gather, plan and effect
	// failures by planner and reason (transient, cas_miss, error, panic).
	RemediationPlannerFailuresTotal = newCounterVec("clustarr_remediation_planner_failures_total",
		"Remediation planner failures, by planner and reason.", "planner", "reason")
	// RemediationPlannerSeconds is how long a planner's phase takes.
	RemediationPlannerSeconds = newHistogramVec("clustarr_remediation_planner_seconds",
		"Duration of a remediation planner phase in seconds, by planner and phase.", durationBucketsShort, "planner", "phase")
	// RemediationEffectsTotal counts effects by planner, effect kind and
	// outcome (ok, cas_miss, transient, error, panic).
	RemediationEffectsTotal = newCounterVec("clustarr_remediation_effects_total",
		"Remediation effects run, by planner, effect and outcome.", "planner", "effect", "outcome")
	// RemediationPassSeconds is how long a loop pass takes, by key kind and
	// phase: total for every pass; an item pass also stages, item (the
	// kind's own pass and its status apply), sets and effects (owner,
	// 2026-10-28: about one pass in six took 6-10 s and nothing said where).
	// PacerPassesTotal counts the keys the pacer released, by lane:
	// version and audit (C3), ondemand (C9).
	PacerPassesTotal = newCounterVec("clustarr_pacer_passes_total",
		"Keys the remediation pacer released for a pass, by lane (version, audit, ondemand).", "lane")
	// AuditOldestSeconds is how long ago the longest-unaudited passed key
	// was audited: the audit-age line is under 1.5 audit periods.
	AuditOldestSeconds = newGaugeVec("clustarr_audit_oldest_seconds",
		"Seconds since the longest-unaudited passed key was last audited by the remediation pacer; 0 before any audit.")
	// AuditDriftTotal counts drift (C4): an audit pass that wrote what no
	// event woke, or a structural invariant broken (C4's invariants), by
	// kind, the planner it is counted against and the reason, which names
	// the event mapping to fix; since_start is "true" for an audit pass of
	// a key no pass reached since the latest start (one the start should
	// have woken), "false" for one passed since (an event mapping missed in
	// steady state), "" for an invariant.
	AuditDriftTotal = newCounterVec("clustarr_audit_drift_total",
		"Drift the remediation audit found: a write no event, due or version explains, or a broken invariant, by kind, planner, reason and whether the key had a pass since the latest start.", "kind", "planner", "reason", "since_start")
	// AuditInvariantSeconds times each structural invariant's run (C4):
	// each at most 250 ms at talos's size (the acceptance line).
	AuditInvariantSeconds = newHistogramVec("clustarr_audit_invariant_seconds",
		"Duration of one run of a library structural invariant (an anti-join over keys and index rows), by reason.", durationBucketsShort, "reason")
	// AuditStuckKeys is the keys the audit lane leaves alone for a period:
	// released three times within half a period without a stamp (a pass
	// that keeps failing, retried by its error path).
	AuditStuckKeys = newGaugeVec("clustarr_audit_stuck_keys",
		"Keys the remediation pacer's audit lane leaves for a period after three releases whose passes never stamped audited_at.")
	// AuditOnDemandMissesTotal counts the on-demand audit's misses (C9): a
	// pass the on-demand lane alone brought about, on a key not due, that
	// wrote -- what the requested start's passes left undone -- by kind and
	// the planner that wrote first. Each is also drift.
	AuditOnDemandMissesTotal = newCounterVec("clustarr_audit_ondemand_misses_total",
		"Writes the on-demand audit's passes made on keys not due: what a requested start left undone, by kind and planner.", "kind", "planner")
	// AuditOnDemandRemaining is the keys the on-demand audit has still to
	// release (C9): zero is done, or none requested.
	AuditOnDemandRemaining = newGaugeVec("clustarr_audit_ondemand_remaining",
		"Keys the remediation pacer's on-demand audit has still to release; 0 when it is done or none was requested.")
	// RemediationStartMode is 1 for the start mode this manager runs
	// (--remediation-start, the ADR-0025 batch, D1) and 0 for the other:
	// the counting starts prove which mode ran, not what the values say.
	RemediationStartMode = newGaugeVec("clustarr_remediation_start_mode",
		"1 for the remediation loop's start mode this manager runs (--remediation-start: full or resume), 0 for the other.", "mode")
	// StartPlannedKeys is the keys a resumed start's plan queued (D3): the
	// restart line holds it at 1% of the library's keys.
	StartPlannedKeys = newGaugeVec("clustarr_start_planned_keys",
		"Keys the last resumed start's plan queued for a pass (owed, in flight, changed or gone past a floor, a resource's, a fallback's).")
	// StartUnrecordedKeys is the keys the last start's plan queued because
	// no pass was ever recorded for them (reason unrecorded), apart from
	// StartPlannedKeys: a start counts only when it is 0.
	StartUnrecordedKeys = newGaugeVec("clustarr_start_unrecorded_keys",
		"Keys the last start's plan queued because no pass was ever recorded for them; such a start does not count.")
	// StartFallbackTotal counts the resumed starts that passed a kind, or
	// every key, whole (D5), by reason: such a start does not count.
	StartFallbackTotal = newCounterVec("clustarr_start_fallback_total",
		"Resumed starts that fell back to passing a kind or every key whole, by reason.", "reason")
	// AuditPeriodSeconds is the audit lane's period (--audit-period).
	AuditPeriodSeconds = newGaugeVec("clustarr_audit_period_seconds",
		"The remediation pacer's audit period in seconds: every key is audited once per period.")
	// RemediationFanOutKeysTotal counts the keys an event's fan-out named,
	// by the event's trigger (C3, A1-13), released at 25 a second.
	RemediationFanOutKeysTotal = newCounterVec("clustarr_fanout_keys_total",
		"Keys an event's fan-out named for a remediation pass, by the event's trigger; released at 25 a second.", "source")
	// RemediationDueReleasedTotal counts the keys the due loader released
	// (the ADR-0025 batch, C2): at most 25 a second.
	RemediationDueReleasedTotal = newCounterVec("clustarr_due_released_total",
		"Keys the remediation due loader released to the queue at their due time, at most 25 a second.")
	// RemediationDueLagSeconds is how far behind its due time the earliest
	// key the loader read is: 0 unless a backlog (an outage, a shared due
	// time) waits on the due rate.
	RemediationDueLagSeconds = newGaugeVec("clustarr_due_lag_seconds",
		"How far past its due time the earliest key the remediation due loader read is, in seconds; 0 when none is overdue.")
	RemediationPassSeconds = newHistogramVec("clustarr_remediation_pass_seconds",
		"Duration of a remediation loop pass in seconds, by key kind and phase.", durationBucketsShort, "kind", "phase")
	// RemediationEffectSeconds is how long one item effect takes, by planner
	// and effect kind: an RPC, a /data removal or a publish runs inside the
	// pass and holds its worker.
	RemediationEffectSeconds = newHistogramVec("clustarr_remediation_effect_seconds",
		"Duration of a remediation item effect in seconds, by planner and effect.", durationBucketsShort, "planner", "effect")
	// RemediationIOCallsTotal counts /data calls by op (stat, readdir) and
	// outcome (ok, timeout, saturated, breaker_open).
	RemediationIOCallsTotal = newCounterVec("clustarr_remediation_io_calls_total",
		"Remediation /data I/O calls, by op and outcome.", "op", "outcome")
	// RemediationPassReadsTotal counts a pass's Gets by the object's kind
	// and result: read (answered by the cache, a row decoded) or memo
	// (answered from an earlier Get of the same pass).
	RemediationPassReadsTotal = newCounterVec("clustarr_remediation_pass_reads_total",
		"Remediation pass Gets, by kind and result (read, memo).", "kind", "result")
)
