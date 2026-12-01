# Resumable reconciliation: the design for ADR-0025's wave 2

**Status: reviewed by the architect 2026-11-28; steps 2.0 and 2.1 approved to build, 2.2
onward as amended here (§3.3-§3.6 carry the review's five required changes). Nothing here
is built.** It amends ADR-0025's parts 1, 2 and 5 (§6).
Parts 1, 2, 3, 5 and 11 of [ADR-0025](../../adr/0025-manager-work-proportional-to-change.md).
The measurements and the cursor table this starts from are in
[the load design](2026-11-28-manager-load-design.md) (§1, §4). File and line references are
to the tree as read on 2026-11-28.

## 1. What a start costs today, and the target

A start with almost nothing changed, on 2 CPU (sha-28702aa, 12:46Z):

| | Measured | ADR-0025 acceptance |
| --- | --- | --- |
| Passes in the first 30 minutes | 62,960 (54,020 NAS stats) | at most 1% of keys in 10 minutes |
| Until the queue drained | about 15 minutes | settled within 60 seconds |
| Writes | about 200 rows changed; 26,240 applies sent and merged to no change | at most 50 writes |
| CPU, live heap, RSS | 0.54 cores average, 740 MiB, 1,121 MiB | peak RSS at most 1.25 times settled |
| Scheduler latency p99 | 55-65 ms | at most 5 ms, starts included |

Settled, the manager is already inside its garbage-collection and allocation lines
(0.014 cores, 1.5 cycles a minute, 1.8 MB/s). About 1,500 passes still run per settled half
hour against about 485 real changes, and nothing says what woke the other thousand.

## 2. What the code does today (the seams this design uses)

- **One queue.** The controller `mediafile` keys on `Key{Kind,Namespace,Name}`
  (`app/remediation/key.go:27`), 16 workers, controller-runtime's priority queue, no rate
  limiter. A wake carries no reason: the key is the whole payload.
- **The start-up pass is the file arm's `CreateFunc`** (`sources.go:88`), which enqueues
  every MediaFile in the initial list at low priority. Other code relies on it and says so:
  the QualityProfile source skips its own initial list because "the files' initial list
  already wakes every file at start" (`profilesource.go:84-89`); `recordsource` opens with
  `WatchUpdatesOnly` because what was written before "is read by the pass the informer's
  initial list enqueues" (`recordsource.go:166-169`); the naming and search sources the
  same (`naming/partwake.go:50`, `search/sources.go:118`).
- **Two sources fan a start out further**: a TranscodeProfile's or SubtitleProfile's
  initial-list create enqueues every video file (`transcode/sources.go:69`,
  `subtitles/sources.go:60`), and the first read of the MAL-Dubs list enqueues every anime
  item (`itemsources.go:284`).
- **A start is already partly suppressed for leaf items**: `rollup.Watch.SkipInitial` with
  `LeafIdleAtStart` and Episode's `idleAtStart` decide idleness from status
  (`rollup/leaf.go:72`, `episode/reconciler.go:160`). It is a heuristic over status, not a
  cursor.
- **Timers live in the queue.** Every due time a planner returns (the 24-hour file recheck,
  `plan_probe.go:290`; the next subtitle search; a search plan's due) is a `RequeueAfter`,
  so the queue holds one timer per key (21.6 MB plus 9 MB of metrics, settled) and a
  restart loses all of them. Only a pass can put one back.
- **No single place sees what a pass read.** Objects go through `passReader`
  (`passreader.go:34`), which memoises `Get` and passes `List` through, and which actuators,
  effects and `ownerGone` do not use. Records are read through a `records.Reader` each
  stage builds for itself (the common point is `records.store.get`, `pkg/records/records.go:194`).
  NAS calls go through `IOExecutor.run` (`io.go:104`). Nine leader-local books (the
  admission and dispatch ledgers, the delivery book, the inbox, the backlog book, the
  record pacer, the donor budget, the artwork index, the dubs and release-group indexes)
  are read directly and none has a generation counter. `records.Pacer.Reserve` takes a slot
  while gathering, so a pass is not read-only before it plans. Item stages read as they
  plan: there is no gather step to hash before planning.
- **The apply memo is in memory and partial.** `ApplyMemo` (`applymemo.go:34`) holds, per
  item uid, the resourceVersion and the digest of the catalog manager's declaration; it is
  consulted in `itemstatus.Apply` (`apply.go:76`). The other managers' sets (`ApplySet`) and
  the file's status apply have none. A restart empties it, which is the 26,240 applies.
- **Rows carry an ordered version.** A library row's `version` is its kind's sequence
  number, set by the `stamp` trigger, which also drops an update that changes nothing
  (`pkg/library/store.go:202`). `library.change` is the feed, trimmed to an hour. There is
  no migration version: the DDL is idempotent, and a new table is a statement in `baseDDL`
  with its grant.
- **NATS.** The candidate and scan consumers are durable and ack after the decision
  (`intake/candidates.go:81`, `scans.go:73`). Task events are acked after an in-memory
  `DeliveryBook` call, not after status (`advisory/intake.go:140`). A record bucket's watch
  remembers its last revision in memory and reopens from it after a disconnect
  (`recordsource.go:216`). `ResetConsumer` is used nowhere. Leader-only runnables start
  concurrently, in no order.

## 3. The design

### 3.1 Every wake has a trigger (part 11) — the first deliverable

A **wake table** beside the queue: `map[Key]wake`, where a wake is the set of triggers that
asked for the key since its last pass began, and (§3.3) the lowest sequence number per
source among them. Every enqueue goes through one function, `wake(q, key, trigger, opts)`,
and a source is registered wrapped (`tagged(src, trigger)`) so that the queue it is handed
records its trigger; a handler with several reasons (the file arm: its own spec, a user's
intent, a delete) names each. A pass takes and clears its key's entry when it begins, and a
`RequeueAfter` it returns records its own trigger (`due`, `again`, `backoff`) the same way.

The triggers are a closed list, a literal each, checked by a test as the logging subsystems
are: `initial`, `start`, `inflight`, `spec`, `user`, `delete`, `file` (an item woken by its
file), `parent` (naming), `own` (a kind's own watch), `profile`, `job`, `admission`,
`record-<bucket>`, `book-<name>`, `dubs`, `due`, `again`, `backoff`, `pacer`.

- `clustarr_remediation_wakes_total{kind,trigger}` counts every request, coalesced or not.
- `clustarr_remediation_passes_total{kind,outcome,trigger}` gains the label: the first
  trigger of the requests the pass answers.
- `clustarr_manager_start_settled_seconds`: from taking the lease to the first moment the
  start's work is drained (queue depth zero after the start sequence of §3.6 has finished).

This changes no behaviour and ships alone. It answers the thousand unexplained settled
passes and gives every later step its before and after.

### 3.2 An unchanged apply is decided before it is sent (part 5)

The memo becomes: for each `(object uid, field manager)`, the digest of the declaration
last applied (the schema's digest in it) and the resourceVersion that apply produced. The
same digest against the same resourceVersion is not sent. It is sound for the reason the
in-memory one is: at that version the object is exactly what the last apply of that
declaration left.

- It covers every status apply the loop makes: the item's catalog declaration, the other
  managers' sets, and the file's status. `pkg/k8s.PatchStatus` and `k8s.Apply` stay the only
  writers; the memo is consulted by their callers in the loop, as `itemstatus.Apply` does.
- It is persisted in `library.applied(uid, manager, version, digest)` and written by a
  batch writer that flushes about once a second, after the apply has landed. A crash loses a second of entries: those
  applies are sent once more and merge to nothing.
- For a row, "version" is the row's version; for a custom resource, its resourceVersion.
  Both stores are in the one table: the memo is the manager's, not the store's.

**Ruled (review, 2026-11-28): the manager's memo, checked before the store, is part 5.**
The ADR's wording was that *the store* keeps the hash and that custom resources keep theirs
in `library.progress`; one table the manager writes leaves `Store.mutate` untouched (its
equality check at `write.go:466` stays as the second line). The conditions:

- the digest includes the field manager and the schema's digest (the library kind's, or the
  CRD's);
- after a restore of either store, `library.applied` is truncated (the restore runbooks say
  so);
- a deleted uid's rows are removed, by the collector or at the pacer's visit;
- a lazy point read behind a bounded cache is preferred to loading every row at start (a
  start touches few keys, and 110,000 rows are about 13 MB held for the life of the
  process). Not blocking.

### 3.3 Each source of events has a floor (parts 1 and 3)

The ADR's cursor for a library row is per key (`passed_version`). That has a hole. A file's
pass writes its row and then its progress; the write's event would wake the file's item; the
manager dies before the item's pass. At the next start the file's row is not past its own
`passed_version`, the item's row has not changed, and the item is not woken until the audit.

A **floor per source** closes it and needs no per-key record:

- A source is anything with an ordered sequence: each library kind's version sequence, each
  record bucket's stream sequence, the MAL-Dubs and release-group buckets.
- When an event at sequence `s` of source `S` wakes keys, each key's wake-table entry keeps
  the lowest `s` per source, and `S` counts `s` as outstanding.
- A pass that began after the event and ended without asking to be run again releases what
  its entry held. A pass that fails, or returns `again`, keeps it.
- `floor(S)` is one less than the lowest outstanding sequence, or the last sequence seen
  when nothing is outstanding. Floors only move forward. They are written to
  `library.cursor(source, floor, created)` every few seconds and before the client drains.
- At a start, each source is replayed from its floor through the same handlers a live event
  goes through, with the trigger `start`:
  - a library kind: `SELECT namespace, name, version FROM library.<kind> WHERE version > $floor`,
    which the primary key's order does not serve; it needs an index on `version` (one per
    kind, in the same migration). It is exact however long the manager was down, because the
    row carries its version. Deletes come from `library.change` while the floor is inside
    the feed's hour; beyond it, from the keys in `library.progress` (§3.4) that have no row.
  - a record bucket: the watch opens with `ResumeFromRevision(floor + 1)` instead of
    `WatchUpdatesOnly`. A lost cursor is detected as the ADR says (the bucket's `Created`
    differs from the stored one, or the floor is below the stream's first sequence) and
    repaired by passing that domain's in-flight keys.
- A handler that today compares the old object with the new has no old object in a replay.
  It treats a replayed change as "anything may have changed": the key itself and every key
  its map functions name. The count is what changed while no manager ran, plus what was
  outstanding when the last one stopped.
- Custom resources (about 3,500) have no ordered sequence the manager may rely on. Each
  keeps `handled_rv` in `library.progress`, compared for equality with the cached object at
  start. A shared input (a profile, a root folder, a provider) that differs fans out
  through its existing map function into the pacer's first lane (§3.5), not the queue.

**The rule the review set: a cursor advances only past events whose wakes are durable** --
replayable from a floor, or written down as owed keys.

- **Owed keys.** `library.owed(kind, namespace, name, trigger, since)`: a key that has been
  asked for and whose wake could not be replayed. A custom resource has no floor, so the
  hole of this section exists for it too (a Series' status write wakes its Episodes; a
  crash before their passes loses the wake if the Series' `handled_rv` already names that
  write). So `handled_rv` is written when the informer delivers the event carrying it, in
  the same batch as owed rows for the keys that event woke, and never at the end of the
  pass. The leader-local books and channel sources whose wakes neither consumer redelivery
  nor the in-flight index covers (the backlog's grants, the dubs index) write owed rows the
  same way; the inbox and task events are covered and write none. At a start the owed keys
  are enqueued; a key's pass clears its own owed row.
- **A straggler does not pin a floor.** A key that keeps failing, or keeps returning
  `again`, would hold its source's floor back for days and make the next start replay them.
  An outstanding sequence is released when the key's pass completes **or** when its
  progress has a persisted `next_due` (a backoff, or an owed pass): the floor tracks only
  work not yet made durable.
- **Deletes and re-parenting.** A replay has no old object: a deleted MediaFile's feed
  entry and progress row hold only its key and cannot wake its item, and a file moved from
  item A to item B would wake only B. Progress carries `refs`, the keys this key's map
  functions named at its last pass; a replay wakes the union of the stored refs and the
  current object's, and a delete wakes the stored refs.
- **Flush order.** A floor or a `handled_rv` is persisted only after the progress and owed
  rows of the passes that released it: one transaction per flush. Otherwise a crash can
  lose a `next_due` behind an advanced floor.

### 3.4 Progress is small: due times and the audit's place (part 1)

`library.progress(kind, namespace, name, uid, next_due, audited_at, planners_version,
handled_rv, refs)`, one row per reconciled key, written by the same batch writer after the
pass's own writes and effects have landed (`handled_rv` excepted, §3.3). It has an index on
`next_due`.

- **`next_due`** is the earliest due time the pass returned. A **due loader** reads, once a
  minute, the keys due within the next two minutes and gives them to the queue with the
  trigger `due`, at the timed priority. The queue then holds timers for two minutes of the
  library, not all of it, and a restart loses none. A due time is no longer a
  `RequeueAfter` beyond that window. After a long outage the overdue keys come as one
  burst; that is accepted.
- **The 24-hour file recheck moves to the pacer.** It is the same visit: every key once a
  day. The probe planner stops returning `RecheckInterval` as a due time.
- **`planners_version`** is a hash of one version constant per planner; a row whose value
  differs is the pacer's second lane.
- **`audited_at`** is when the pacer last passed the key (§3.5).

**Ruled (review, 2026-11-28): no `inputs_digest`.** The ADR gave the digest two jobs: ending
a woken pass whose inputs have not changed, and detecting drift. This design does both
without it, and the inventory in §2 is why. It also removes the risk the review raised at
the ADR's sign-off, an incomplete digest skipping a pass that was needed.

- Drift is **a pass whose only trigger was the pacer, on a key whose `next_due` has not
  passed, and which wrote**. If every input has a floor or a due time, a change has already
  woken the key and the pass after it converged; a pacer pass that still writes names an
  input with no cursor or a planner that is not deterministic.
  `clustarr_audit_drift_total{kind,planner}` counts it, the planner being the one whose
  output moved, and each count is logged with the status fields that moved: a change whose
  event is still in flight (up to the feed's 15-second poll) can show as drift, so the
  acceptance line reads "zero unexplained drift for 7 days" and each count is triaged by
  its planner and fields. The wake table keeps the full set of triggers for this test; the
  metric's label is the first.
- A woken pass whose inputs have not changed is a spurious wake. §3.1 makes those visible
  by trigger, and the fix is the source's predicate. Such a pass plans and, with §3.2,
  sends nothing.
- The digest in production needs a recorder at four read points and in nine books, a
  generation counter on each book, the item stages split into gather and plan, and the
  record pacer's reservation moved out of gathering. That is most of the loop rewritten to
  save the planning of passes that §3.1 should remove at the source.
- `TestEveryPassInputHasACursor` stays, and is where the recorder lives: in the test's
  wiring, the pass reader, the records store, the IO executor and each book record what a
  pass read, and an input with no registered floor, due time or version fails the test.

### 3.5 One pacer (part 2)

A leader-only runnable with three lanes, taken in order, at the lowest priority. The first
drains at the live fan-out's rate (the existing bulk limiter, 25 a second): a profile
edited a second before a roll must not take hours where the same edit a second after takes
minutes. The second and third share the audit's rate, at most one key a second.

1. keys named by a shared input's change at start (§3.3);
2. keys whose `planners_version` differs, or that have no progress row;
3. the audit: `ORDER BY audited_at NULLS FIRST`, a page at a time. At 72,000 keys a full
   turn is about 24 hours at 0.83 keys a second.

A pacer pass is an ordinary pass with the trigger `pacer`: it gathers (the NAS stat that
was the 24-hour recheck), plans, and applies through the memo of §3.2. A container's pacer
pass bypasses its child fan-out memo (`childsync`, kept in the store since 2026-11-28 with
a 24-hour validity that stands in for this): one list asked of the gateway a container a
day, within the pacer's rate, repairs a child removed outside a fan-out, and the validity
is removed with it. Metrics:
`clustarr_pacer_passes_total{lane}`, `clustarr_audit_oldest_seconds`,
`clustarr_audit_drift_total{kind,planner}`. The informers' `SyncPeriod` is set to 0, and a
guard test holds the closed list of tickers (the inventory's list, with the admission
controller's one-minute backstop named on it).

### 3.6 A start, in order (parts 1 and 3)

Leader-only runnables start in no order today. One **start sequence** runs on taking the
lease, and everything that wakes a key waits for it: the controller's sources, the intake
consumers, the advisory intake and every record source.

1. Load `library.cursor`, `library.owed` and the custom resources' progress.
2. Reset the two intake consumers and the task-event consumer, so what the last leader held
   unacknowledged returns now and not after `AckWait`. This is used only if it passes a
   test against a work-queue stream on the server fork; otherwise the 30 seconds stand.
3. Rebuild the leader-local books from status: the dispatch ledger as it does today
   (`ledger.go:205`), the admission ledger from the indexed transcode phases (one list by a
   selectable field, instead of observing every file).
4. Enqueue, with the trigger `inflight`, the keys whose status says work is in flight (the
   indexed phases: searches, transfers, imports, transcodes, grafts, subtitles), because
   the inbox, the delivery book and the record pacer are empty.
5. Enqueue the owed keys; replay each source from its floor; compare the custom resources
   (§3.3).
6. Start the due loader and the pacer; release the consumers.

**Initial-list events wake nothing**: the file arm's `CreateFunc`, the two profile
fan-outs, every kind's own watch and the first read of the dubs list return at once for an
initial-list event. `SkipInitial`, `LeafIdleAtStart` and `idleAtStart` go; the start
sequence is the only source of a start's work.

A task event is acked after its delivery is in status: the handler parks the event, wakes
the key and waits for the pass to settle it, as the candidate consumer waits for the inbox
(`candidates.go:81`), with `Retry` on a timeout.

### 3.7 What the first start does

There are no progress rows and no floors. Floors are set to each source's head; every key
has no `planners_version` and enters the pacer's second lane, one turn of about a day;
in-flight keys are passed at once. This is the ADR's cutover, which the owner accepted with
the ADR. What changed while no manager ran during that one roll is seen when the pacer
reaches it.

## 4. Delivery: five rolls, each measured

Each is its own deploy branch and tag, reviewed against the base it deploys on.

| Step | What | Proves |
| --- | --- | --- |
| 2.0 | The wake table and the trigger label; the start-settled metric (§3.1). No behaviour changes. | What the settled thousand passes are; the make-up of a start by trigger. |
| 2.1 | The persisted apply memo, for every manager and the file's status (§3.2). | The 26,240 sent-and-unchanged applies of a start become kept; the merge CPU and its allocation go. |
| 2.2 | Floors and `library.cursor`; owed keys; `recordsource` resumes from its floor; `library.progress` (with `refs`) and the due loader, written but not yet relied on (§3.3, §3.4). The start-up pass still runs. **Shadow mode**: the start sequence computes what it would have woken, and every key the start-up pass writes that the start sequence did not name is counted (`clustarr_start_shadow_missed_total{kind,planner}`). | That the start query misses nothing, on real starts with real changes, before anything depends on it. |
| 2.3 | The pacer and the audit; the 24-hour recheck moves to it; `SyncPeriod` 0; the ticker guard (§3.5). | Drift is zero; the audit's age holds under 36 hours. |
| 2.4 | The flip: initial-list events wake nothing; the start sequence orders the start; task events ack after status; the consumer reset if its test passed (§3.6). Shadow mode is removed. | The restart line of the acceptance table. |

2.4 ships only after shadow mode has counted zero misses over at least three starts,
among them one after an outage of an hour or more during which agents wrote records and
downloads ran, and one after a `kill -9` during settled activity (the hole of §3.3 itself).
A key whose `next_due` had passed is not a miss. Shadow mode also reports the keys the
start sequence named that the start-up pass found unchanged, the measure of over-waking.

`transcodeprofile.overlap` (10% of settled CPU: every video file's labels per profile on a
5-minute TTL) and `transcodeprofile.writeStatus`'s uncached read on every reconcile are
their own small diff, shipped with the Live TV render change and not in 2.0, which stays
behaviour-neutral for a clean before and after.

## 5. Tests and guards

- `TestEveryPassInputHasACursor` (§3.4), built through the real loop, falsified by adding a
  read of a book with no registration.
- `TestAStartWithNothingChangedPassesNothing`: a store and an apiserver with files and
  items at rest, progress and floors written by a first manager; a second manager's start
  passes no key. Falsified by restoring the file arm's initial-list enqueue.
- `TestAWakeLostToACrashIsReplayed`: the hole of §3.3, by stopping the first manager
  between a file's write and its item's pass. Falsified by persisting the floor at the
  source's head instead of the lowest outstanding sequence.
- A lost cursor per kind of source: a bucket made again, a floor below the stream's first
  sequence, a floor beyond the feed's hour with a delete in between.
- The closed list of triggers and the closed list of tickers.
- A time test per planner: the same inputs at `t` and `t+Δ` plan the same unless `t+Δ` is
  past the due time it returned.
- The reset of a work-queue consumer on the server fork (an embedded server), before §3.6
  step 2 is relied on.
- Each step is proven on the kind cluster (`test/e2e`) before talos.

## 6. What this amends

ADR-0016 (the start-up pass and the 24-hour recheck go; the pacer is the backstop),
ADR-0019 (a dropped wake is bounded by a floor, then by the audit), ADR-0020 (floors are
written before the drain; limit markers on the record buckets), ADR-0024 §3.3 (two tables
and one index per kind beside the contract with cluster-plex, which reads none of them),
and ADR-0025 itself, by the review's ruling: part 1 loses `inputs_digest`,
`passed_version` and `passed_generation` in favour of floors per source and owed keys;
part 2's drift rule is the pacer-only pass that wrote, and its acceptance line "zero
unexplained drift"; part 5's memo is the manager's.

## 7. The review's rulings (2026-11-28)

1. The memo checked by the manager before the store: accepted, with §3.2's conditions.
2. Floors and the drift rule in place of `inputs_digest`: accepted, with the refinements in
   §3.4 and the five changes in §3.3 to §3.6.
3. The 24-hour recheck as the pacer's visit: accepted. The cycle lengthens as the library
   grows, which is already one of ADR-0025's revisit triggers.
4. A change mask in `library.change`: not in wave 2, where the live path still has
   informers and so the old objects. It is required in wave 5, when the feed consumer
   replaces them (generation, labels, annotations, status-only, writer).
5. Shadow mode's exit rule: strengthened as §4 now reads.
6. `transcodeprofile.overlap` and `writeStatus`: their own diff, in the render roll.

## 8. Step 2.2 as built, and what its review left for (c) and 2.4 (2026-11-28)

Parts (a) and (b) are built (`pkg/library/readwrite/progress.go`,
`app/remediation/watchmux.go`, `floors.go`); nothing reads what they write.

- **One watch a kind.** A floor needs a moment at which every source has dealt with an
  event, and ten handlers on ten goroutines have none, so the loop registers one handler a
  watched kind that runs the kind's sources in order. Its costs are to be measured at the
  first start that carries it: a slow map function delays the kind's other sources, and
  the workers start only once the one handler has run every source over the initial list.
- **Refs are an event's, not a pass's**: the keys an object's event woke, recorded only for
  an event that woke something and never from the initial list (a stale key costs a wake at
  a replay; a missing one loses it). None for a custom resource: in (c), one with a
  progress row and no object at a start was deleted while no manager ran, and its kind's
  map functions are run on a stub carrying its namespace and name; what cannot be found
  that way is the audit's, and is listed.
- **Owed before the add**, in the tagged queue itself; a failed or retrying pass is owed
  and frees its floor.
- **Every raw source declares its recovery** (`rawRecovery`): a floor, the in-flight
  phases, redelivery, or owed. `slots/wake` is owed until downloads Pending with the NoSlot
  reason are among the phases a start enqueues.

For (c), where the checks live:

1. **A relist must not advance a floor past what it has not delivered.** A relist's
   objects arrive in key order, not sequence order; the kind's floor holds at its
   pre-relist value until the relist has been delivered whole. Test: a relist out of
   sequence order, a crash halfway, the next start replays the rest.
2. **A store whose versions went backwards has lost its floors.** At a start, and at a
   relist caused by the sequence going backwards, a kind whose head is below its stored
   floor starts over: a new incarnation and one full replay of that kind. Whether
   `postgres.cluster.synchronous` is on for talos' Cluster decides how likely that is; it
   is to be checked and recorded.
3. **The record buckets' floors (b3) are valid only while the start-up pass runs**: the
   first open is still `UpdatesOnly`, so revisions written while no manager ran are never
   delivered, yet the floor moves past them. 2.4 ships opening from the floor and removing
   the start-up pass together, neither alone, and the shadow start counts a bucket floor
   below the revision this process's watch opened at as a miss.
4. The shadow start silences, when 2.4 flips: the ten fan-outs onto the file arm
   (RootFolder, the three profile kinds, SubtitleProvider, Episode, Series, Album, Artist,
   Movie), every `own/*`, S33/MetadataProvider and the dubs index's first read, which gets
   its own cursor. A guard test, written with (c) and expected to fail until 2.4: a start
   with nothing changed shows no wake whose trigger ends in `@start`.

## 9. The shadow start, as ruled before it is written (2026-11-28)

Two commits, each reviewed. The exit rule for 2.4 is read only on builds that have the
second, and only from their second start.

**(c1)**

- **A relist freezes a kind's `seen` until every key of the list has reached the loop.**
  The store's list-watcher tells the loop, before it hands a list to the informer (for
  `List` and for the watch-list's initial events alike), the kind, the list's version L,
  its keys and why it listed. The loop freezes the kind's `seen` and holds the key set; a
  key leaves it at the first event the kind's one watch receives for it, of any sort and
  at any version; when the set is empty `seen` follows the watch again from max(seen, L).
  Both informers (client-go's and the row cache's) notify a handler for every item of a
  `Replace`, unchanged ones included; a watch event merged onto a replaced key is still
  one delivery of it; a key deleted first arrives as a delete. A key the list lacks holds
  nothing: its delete is the start's anti-join with progress. The signal is the loop's
  own, for all six kinds, and needs nothing of the informer. (The initial list needs none:
  the workers start only once the watch's registration has synced, and at settle `seen`
  is lifted to the highest version the initial list carried.) Tests: a relist in key order
  with versions out of order and one event merged with a watch event; a relist one of
  whose keys never arrives stays frozen. `clustarr_library_relists_total{kind,cause}`.
- **Versions gone backwards**: at a start, a kind whose head is below its stored floor
  starts over under a new incarnation (the time of detection) and is replayed whole once.
  A relist whose cause is the feed going backwards does not freeze: the kind's cursor is
  written under a new incarnation with floor 0 and `seen` held at 0 for the rest of the
  process, since writes after a lossy failover reuse versions below the old floor.
- **W, the keys a resumable start would wake, is computed once** at leader start, after
  the caches have synced: the owed keys; for each library kind the rows past its floor,
  each run through the kind's sources in dry mode, with its stored refs; a progress row of
  a library kind with no row, with its stored refs. D is the keys whose `next_due` has
  passed. A kind with no stored cursor is unarmed: nothing is compared for it, and its
  floor is first written when the start has settled.
- **Dry mode is pure**: a source that does more than add keys (the file arm signals the
  subtitle profiles' wake; a book or a ledger may observe events) either gates that behind
  the dry flag or is declared impure, and an impure source's keys come from stored refs.
  Test: every book, ledger and wake wired as a fake that fails on any call in dry mode,
  and every registered source dry-run.
- **Replayed keys are held at their row versions** until the start-up pass has passed
  them; at settle each armed kind's `seen` is lifted to max(seen, the list's version),
  never lowered.
- **A miss** is a pass that wrote (a status apply that moved the object's version, or an
  effect executed), whose every trigger ends in `@start` or is `timer`, for a key in
  neither W nor D. A pass with any live trigger is explained by it. A key with no progress
  row is `unknown`, counted apart. `clustarr_start_shadow_missed_total{kind,planner}`,
  `clustarr_start_shadow_overwoken_total{kind}`,
  `clustarr_start_shadow_keys{set="wake|due|owed|unknown"}`; the first 100 misses of a
  start are logged with their keys, then a summary by kind and planner.

- **A kind's cursor opens only over what the start accounts for** (the architect's gate,
  2026-11-28, and what building it found). The rows written while no manager ran reach a
  start in the cache's first list, unheld, in the start-up pass's queue. Until then a live
  event raised the kind's `seen` at once, and a relist delivered whole did too: with no
  reckoning to hold those rows' keys (it failed, it came late, the kind had no cursor) the
  floor was told past them, and a manager killed before its start-up pass ended would have
  left the next start a floor above writes nothing had passed. Harmless while every start
  passes every key; a lost wake from 2.4. So each kind's source is closed at a start
  (`floorSource.open`) and opened by one of two things: the reckoning, in the same step
  that places its holds, or a settled start that passed every key (`wakeTable.passesAll`,
  true while the start-up pass exists). Closed, nothing raises `seen`; a relist delivered
  whole only raises what the settled start lifts to. A start that neither replayed a kind
  nor passed every key leaves it closed for the life of the process, and says so. A
  reckoning made after the first passes stopped waiting (one minute) holds nothing and
  opens nothing: a pass may already have run for a key it would hold, and nothing would
  release that hold. **2.4's fallback is the old start**: a reckoning that fails or comes
  late runs the full start-up pass, and sets `passesAll` for that start alone.
  `TestAKindsCursorStaysUntilTheStartAccountsForIt`. Two things the end-to-end test of a
  second start found in the gate's first form. Closed, a kind keeps the highest version
  its watch delivered and every source dealt with (`pending`), and opens at it: without
  that a settled start left its cursor at the first list's version, below the manager's
  own writes of that start, and the next start replayed every row the last one had
  written. And **the rows past a floor are read only after the kind's first list has
  ended** (`listedFirst`): a row written while no manager ran is then in that read, and a
  row written since reaches the watch; read before the list, a row written between the
  two is in neither, which is a lost wake once no start-up pass covers it.
  The ordering argument, as the architect confirmed it (F the stored floor, L the list's
  version): rows in (F, L] are in the read; rows above L reach the watch, which starts at
  L, and hold their versions; a row written between L and the read is in both, which is
  harmless; a row deleted between the list and the read is a delete event above L; a row
  deleted at or below L with a progress row is in `RowsGone`, and one with none was never
  passed and named nothing, so nothing is owed for it. Read before the list, a row
  written between the read and L is in neither.
  `TestASecondStartReckonsFromWhatTheFirstRecorded` runs two managers one after the
  other on one store, through the store's own writer and reader: a file changed, one
  created and one deleted while none ran are the second start's reckoning, exactly.
- **`pureHandler` certifies `Create` only**: a dry run calls nothing else. S1's `Update`
  tells the profile wake of a file's change, and the marker says nothing of it.
- **`keys{set="unknown"}`** is the library rows no pass was ever recorded for, counted by
  the reckoning (one anti-join a kind): the exit rule's count begins at the start that has
  it near zero. A custom resource's keys join it with (c2).
- **The over-woken count is an upper bound**: stored refs err towards too many keys.

- **talos' library cluster replicates synchronously, when it can** (read 2026-11-28:
  `clustarr-postgres`, three instances, `postgresql.synchronous` method `any`, number 1,
  `dataDurability: preferred`). A commit waits for one standby while one is there, so an
  ordinary failover loses nothing a cursor was told of; `preferred` lets commits go on
  alone when no standby is, so a failover after that can lose them, and the kind's
  sequence can come back behind its stored floor. The backwards handling (a relist's, and
  the reckoning's `head < floor`) is therefore needed and stays; it is not a path to
  remove on the strength of the cluster's settings.

- **The dry run's test has a limit, accepted with a review rule.** The books (wanted,
  backlog, dubs, the admission ledger) are built inside `register`, so the test on the
  manager cannot make them fail on a call; no declared-pure handler holds one. A source
  whose `Create` gains a reference to a book, a ledger or a wake loses its declaration,
  and the closed list (`TestEveryReplaySourceIsListed`) is where that is seen.
- **For 2.4: a reckoning that fails, or comes late, runs the full start-up pass** (the
  fallback, with `passesAll` set for that start). Leaving its kinds closed for the life
  of the process is shadow mode's behaviour only: once restarts are rare it would bring
  back the long replay rejected for the relist freeze. 2.4 ships the fallback with the
  flip, and its test is a start whose reckoning is made to fail: every key is passed, and
  the settled start lifts every kind.

**(c2), its replay rules as ruled (2026-11-28).** The 23 sources that were not declared
pure were read one by one. The rule: **every source of a watched kind, a library kind or a
custom resource, is declared pure or has a `Replay`** (`remediation.Source.Replay`), and
the manager's guard holds two closed lists with none left over
(`TestEveryReplaySourceIsListed`: 50 pure, 16 with a replay function).

- `Replay`, given the object as it stands, returns every key any of the source's handlers
  could name for it now. More than needed is allowed; a key that needs the object as it was
  comes from the stored refs. It reads the cache and does nothing else, runs in place of the
  handler and whatever its predicates say, and never for a live event: a real Create arm on
  an update-only handler would change what a created object wakes.
- **Own key** (`intent/<Kind>`, `S32/<Kind>`, twelve): `ReplaySelf`. Not a "covered by the
  kind's own watch" table, which would break silently when that watch's map changed.
- **A container's delta** (`S24/Series`, `S24/Comic`, `S33/Comic`): every child, through
  the child's index. A container changes while no manager runs only by a person's edit.
- **`S41/OverlayProfile`**: the namespace's Movies and Series; whether the compact template
  alone moved cannot be told without the profile as it was.
- **Declared pure**: `S31/Search`, `S33/MetadataProvider`, `S13/SubtitleProfile`,
  `S12/TranscodeProfile`, `S14/SubtitleProvider`, `S10'/QualityProfile`, `S12/MediaFile`
  (its stored refs cover the audiobook a part left). S13 and S12 name every video file:
  in shadow mode they land in the reckoning, from 2.4 in the pacer's first lane.
- **A start where a profile was edited while no manager ran is counted out of the exit
  rule**, and reported: the reckoning is the library, so it can show no miss and is no
  evidence of the cursors' precision.
- **A resource deleted while no manager ran**: refs are recorded for resource events by
  the rows' rule (an event whose sources added keys, never the initial list), capped at
  256 keys; a fan-out past the cap stores the marker `fan-out`. A replay of the deleted
  resource wakes its stored refs, or under the marker runs its kind's sources on a stub
  carrying its namespace and name. Tests: a deleted Search and a deleted SubtitleProvider
  named by their refs, a deleted SubtitleProfile by its marker; falsified by dropping the
  refs and by ignoring the marker.

**(c2), custom resources as built** (`app/remediation/resources.go`). The reckoning lists
each watched resource kind from the cache and reads the kind's handled versions. A
resource at another version than the one recorded, or with none, is run through its kind's
sources and wakes its stored refs with them; one recorded and gone wakes its refs, or
under the `fan-out` marker what the sources name for a stub of it, and its own key when
its kind is one. Three things the comparison needed that the design did not say:

- **A quiet resource has no handled version from the watch**: `Handled` is written by a
  live event, never the initial list, so an object nothing has touched since the manager
  started would read as new at every start. A settled start that passed every key writes
  the version it found each resource at -- unless a watch event has since written a later
  one -- and the cursor `resources`, which says they are recorded. Until one start has,
  resources are not compared, and the start is not armed.
- **A row made by an event alone is no pass**: refs and a handled version make a progress
  row with no uid. `Known`, the unknown count and the resources' passed set read only rows
  a pass wrote (`uid <> ''`).
- **What is gone is forgotten at the settle**: the rows and resources the reckoning found
  recorded and no longer there were named at every start until something forgot them; a
  settled start that passed every key does. From 2.4 their keys are owed and passed, and
  the pass that finds no object forgets them.

`clustarr_start_shadow_keys{set="fanout"}` counts the resources whose replay reached more
than 256 keys; the reckoning's log names them.

**(c2), record buckets as built** (`app/remediation/buckets.go`,
`recordsource.Resumer`). Counting a floor below the watch's opening revision as a miss
would have made every start with an agent at work a miss, so the shadow start does what
2.4 will, short of queueing: a waker asks the loop where its first watch opens, and with a
stored floor of the bucket's own incarnation below the bucket's end it opens there. The
entries up to the end are what was written while no manager ran; `Start` returns only once
they are dealt with, so before any worker runs. Each one's keys are named in the
reckoning, not queued, and hold the entry's revision until passed, so a manager killed
before its start-up pass ended leaves a floor below them. `clustarr_start_shadow_bucket_behind{bucket}`
is the revisions caught up on; a bucket with no cursor, or another incarnation's, opens at
its end and leaves the start uncompared (`-1`). 2.4's change here is one line: the
entries written behind go to the queue, at low priority.

**(c2), the MAL-Dubs list's cursor as built** (`app/remediation/buckets.go`,
`dubs.Index.Take`). The index's first read in a process moved every anime from "not
known": 16,937 passes of a start, though the list was the one the last manager's items
were planned under. Its cursor is the list's name -- a digest of its ids, kept as the
incarnation of the cursor `input/dubs` -- written after the adds a change caused, each
owed before it was made. A first read of a list of that name wakes only the anime this
process asked the index about before the read (they were answered "not known"); any other
list, or no cursor, wakes every anime as before. This one is not shadow-only: it takes
those passes off every start from the build that carries it, and is safe while the
start-up pass exists because that pass reaches every anime after the list is read.

**A key that holds a floor has a pass coming** (the architect, 2026-11-28, generalising
the owed keys' fix). The start-up pass does not pass every key: an item its kind's own
watch judges idle (`SkipInitial`: an unmonitored Episode, a transcoded one with nothing in
flight) is left to its watches. A key owed when the last manager stopped, a key a replayed
row or its refs named, a key a bucket's catch-up named -- each holds a floor or stands
owed until passed, and an idle one would hold it for the life of the process, so every
later start replayed more. A start queues them all: the owed keys under the trigger
`owed`, the reckoning's under `reckon`, at low priority. Misses are unaffected (they are
judged against the reckoning, which names these keys). The second-start test holds that
no key holds a floor once a start has settled.

**A kind nothing was ever written to is compared** (found at set 7's start, 2026-11-28:
`armed: false` with every cursor there but two). A settled start lifted a kind's cursor to
its first list's version, and wrote it only when that was above 0: talos has no audiobook
and no issue, so those two kinds never had a cursor and every start read as uncompared for
them. A kind with no cursor whose sequence is still at 0 has had no row written, so
nothing changed in it: the reckoning takes its floor as 0. A settled start now writes that
cursor too.

The same start showed two buckets with no cursor (image sets, NFO): a bucket's floor was
first told when a waker dealt with an entry, so a bucket nothing wrote to while a manager
ran never had one. A waker with no cursor to resume from opens at the bucket's end, and a
settled start that passed every key writes that revision as the bucket's first cursor; a
bucket nothing was ever written to (last revision 0) is not uncompared at all.

**The first armed start** (set 8, 2026-11-28 19:47Z; rows, resources and all buckets but
two compared; reckoning: wake 0, due 35, unknown 10,781) counted 10,082 misses, and 9,192
of them were the comparison's own: a pass "wrote" when any effect ran, and the artwork
stage tells the dispatch ledger "answered" on every pass of an item with nothing to
fetch. An effect that only tells a leader-local book or a metric (`DispatchAnswered`,
`LedgerConfirm`, `LedgerRelease`, `Observation`) is no longer a write
(`leavesProcess`): a start rebuilds those books from status. The rule, as the architect
tightened it: an effect is no write only if all it does is tell a metric or a
leader-local book a start rebuilds from status, and each such effect names its book
(`toldBook`, `rebuiltBooks`: the dispatch ledger, the admission ledger); the backlog's
grants and the indexers' grab counts are rebuilt by nothing, so `GrantSearch` and
`CountGrab` are writes. The 879 transcode misses were read from the logged sample: all
hundred are files with no transcode block, passed before, their next due time a day out
-- the planner took an admission grant and gave it back, a `LedgerRelease`. What is left
to read at the next start: Series/item 9, Movie/item 2.

**The first start that could count** (set 9, 20:18Z: armed, every source compared, no
fan-out) had four misses, so it does not: the rule is three starts with none.

- Two films not yet available: their `Available` condition was marked True and then False
  in every pass, so its transition time, and the object, moved every time. A pass that is
  not idempotent, fixed at the source. The per-planner time test, extended to every kind's
  own `ReconcileItem`, is what catches the class (a prerequisite for the flip).
- One file whose markers analysis was requested by the start-up pass. Read against the
  planner: the request goes through the record pacer, which hands out a slot and makes it
  the planner's due time while the slot is ahead. The pacer is the leader's and starts
  empty, so a start gives every waiting key a slot at once. Deferred work brought forward:
  a start that leaves the key alone writes the same request at the key's stored due time.
  A pass that wrote only paced requests (`RecordWrite.Pace`) is counted apart
  (`clustarr_start_shadow_paced_total`), not as a miss -- when the store holds a due time
  for the key (the architect's condition): a paced key with none would be stranded once
  no start passes it, and stays a miss. **For 2.4, known and accepted**: the pacer is not
  seeded from stored due times at a start (that would be a read across the paced backlog
  at every start), so for as long as the backlog's stored slots are spread, new requests
  take slots from now beside them and the pacer's rate is not strictly kept across a
  restart; the work queues' own limits bound it, and today every restart releases the
  whole backlog at once.
- One Series whose second pass, on a timer seventy seconds into the start, moved its
  status, with nothing in status to say which field. A miss now names the top-level
  status fields its apply moved, a condition by its type (names, never values).

**Set 10's start** (20:54Z, the first under live downloads: 23 misses, so it does not count
either) showed a hole in the writers, not in the reckoning: each of the loop's writers
made its last write when its own runnable ended, but a manager ends its runnables
together, so a pass still finishing or an event still being dealt with told the writer
afterwards -- a key owed, a due time, a floor -- and that went with the process. (The
start's eight Episode misses were first laid to this. Set 11's start showed the same
label to be the wanted backoff below; the hole is real in the code, and no miss has been
pinned on it.)

**The last write is made under the lease** (the architect's ruling on the first fix, which
flushed once more after `mgr.Start` had returned; 2026-11-28). controller-runtime 0.25.1
releases the lease inside its stop procedure: after every runnable has stopped and before
`Start` returns. A write after `Start` is therefore one the next leader may already be
writing beside. Floors (forward only within an incarnation), owed rows and handled
versions (each only adds a wake) survive that; a progress row does not -- an older
`next_due` replaces a newer, sooner one and that timer is lost, and older refs can lack a
key the new leader added. So:

- Each of the three writers (progress, the apply memory, the child fan-out memo) is a
  runnable under the lease, and the stop procedure waits for every such runnable, up to
  the 60 s graceful shutdown, before the lease goes. When its context ends a writer asks
  `LastWrite` (`remediationmanager.LoopEnd`) before its last flush. That stops the loop
  (`Reconciler.Stop`: no pass begins from then on -- its context has ended, it could write
  nothing -- and a key so refused keeps its floor and its owed row) and returns when the
  last pass running has ended, or after 40 s. The flush then holds what those passes told.
- Nothing is written after `Start` returns. There is no backstop.
- An event a handler deals with after that flush is safe because nothing durable has
  moved past it: a library kind's floor stands where it was written, so the next start
  replays the event; a resource's handled version stands, so it reads as changed; and a
  dropped add has no cursor ahead of its wake, since a flush puts owed rows before cursors.
- A process that lost the lease writes nothing more. `LastWrite` answers false, without
  waiting, when the manager's runnables end while the process's own context still runs
  (the lease lost, or a runnable failed: controller-runtime ends the runnables the same
  way), and false when the Lease, read from the apiserver after the passes have ended,
  does not name this host as holder for at least 15 s more (`k8s.HoldsLease`; the second
  check covers a lease lost during a stop that was asked for). Its last second of records
  is then a crash's, which the design already absorbs: progress behind, never ahead.
- Passes that outlast the 40 s are not waited for: the flush is made without what they
  record (set 10's condition, for those keys only), and the next start passes them again.

Proven by `TestWhatThePassesRecordAsTheManagerStopsIsWrittenUnderTheLease` (a manager
under a real lease, two passes held across the stop and an event arriving after it; the
test holds the stop procedure open with a lease runnable of its own and reads the store
there: the due time, the failed pass's owed row, the lease still held, the stored cursor
below the unanswered event) and `TestAManagerThatLostItsLeaseWritesNothingMore` (the
lease is taken by another holder while a pass runs).

**Set 11's start** (21:40Z; 6 misses, so it does not count; the manager that stopped was
still set 10's build, so the last write under the lease is first exercised by the start
after it). Both kinds of miss were a plan that changes with the clock and names no due
time for the change:

- Two Movies whose `MetadataReady`, `Ready` and phase moved, a day before the wake on
  record. Movie and Series read their document stale at the bare ttl and asked to be woken
  at ttl plus the spread (up to a sixteenth of the ttl), so any pass inside the spread
  refreshed it. Set 10's Series was the same. Both now read it due when the wake lands
  (`metadata.RefreshDue`), as Album did. Still open, for the time test: Artist, Author,
  Comic, Book and Audiobook read stale at the bare ttl and have no refresh wake at all
  (their refresh rides an unrelated wake, a start's most often); and Movie's and Series'
  refresh state is itself read from the clock, so a ttl can shorten at a moment no due
  time names.
- Four Episodes whose backoff search was dispatched. `searchplan.purposeDue` makes a
  wanted item eligible once its backoff has run out (6 h doubling to 7 d) and returns no
  due time for that moment: the twelve-hourly `wanted` sweep wakes every candidate, or any
  other wake does, a start's among them. **Ruled**: the plan returns the wait's end as
  its due time, and reads the item due at that same moment (`wantedcron.DueAt`: the
  backoff and a spread of up to a sixteenth of it, by item, so items searched in one sweep
  come due apart). The same holds for the donor search's backoff and for the six-hour
  floor after a dispatch that asked no indexer (`searchplan.backoffDue`). A search after a
  backoff now lands at the backoff's end and not at the next sweep, up to twelve hours
  sooner. wantedcron's sweep stays as a backstop until step 2.3's pacer exists and is
  removed then; its second job, refilling each namespace's budget of first-time live donor
  searches, then needs a rule of its own (a budget refilled over elapsed time, computed
  when read) -- on 2.3's list. An item waiting for an event (its season's answer, a donor
  budget with room) names no due time. `TestTheSearchPlanChangesOnlyAtTheDueTimeItNamed`
  is the planner's time test.

**Required before the flip** (ruled with the above): the documents of Artist, Author,
Comic, Book and Audiobook get a refresh wake and read due at it, as Movie, Series and
Album do; and Movie's and Series' plans return, with the refresh wake, the next moment a
clock window their refresh state reads ("released recently", "ended recently") changes.
The time test across the file planners, the item stages and every kind's `ReconcileItem`
names both. `season.go`'s count of cutoff-unmet candidates still reads the bare backoff.

The live heap's start peak (609 MiB at set 10, 598 at set 11, against 341 to 483 at the
same process age in sets 6 to 9) is one sample in the first minute; from the second
sample on every start reads 445 to 475 MiB. Not yet attributed: the next start takes heap
profiles at 40, 55, 70 and 90 s.

**Set 12's start** (22:10Z) did not count: the reckoning named a fan-out, four RootFolders
replayed to 35,510 keys. Nothing had changed while no manager ran. The manager's own
RootFolder controller rewrote each one's free space ten seconds into the start (their
versions, calibrated against objects of known time, were written about 22:10:10-13, after
the lease and before the reckoning), and the reckoning, which listed the resources again
when it was made, found them at the new version against the old one in the store. The
loop's handler had those writes as live events, queued behind its initial list: its
RootFolder source maps each folder to its files, which waits for the files' rows.

**What a start compares a resource with** (ruled 2026-11-28, "D-full"): the version its
kind's handler was handed in the informer's initial list, never one listed later. What
is written after that list is a live event, dealt with behind its sources' predicates,
and not the reckoning's to replay; a write that beats the loop's initial list still
reads as changed, the safe way. Three parts:

- The loop's watch of a kind is a source of its own (`kindWatch`, in place of the
  controller's `Kind` source, which keeps its handler's registration to itself): it asks
  the cache for the informer, hands it the kind's one handler, has the controller wait for
  the registration to have synced as the controller's own source does, and keeps the
  registration. Every watched kind goes through it, rows included.
- The reckoning waits, up to two minutes, until every resource kind's handler has dealt
  with its whole initial list (`resourcesListed`). A kind that has not leaves the
  resources uncompared, so the start does not count, and under 2.4 the full start-up pass
  is the fallback. There is no fallback to the version listed at reckoning time. After
  2.4 an initial list adds nothing and the wait is over at once.
- A live resource event dealt with before the reckoning has read the store keeps its
  handled version in memory, and the reckoning writes it once it has read (or cannot):
  written at once it would be what the reckoning compares against. Holding a handled
  version back is always safe (its owed rows are written first; behind, it costs a wake).

The larger rule is **deferred, not rejected**: a replay ignores predicates, so a
status-only change to a resource while no manager runs fans out through every source of
its kind. A source could declare what of an object it reads and the store keep the
generation beside the version. Today every watched resource's status is written only by
the manager, which the above covers; it is built only if 2.4's fan-out log shows replays
from status changes alone.

The same start's first real stop under the last-write change: the stopping manager's log
shows the passes ended (none ran), the lease read, the last write, then the release, in
30 ms. `owed` was 0 again at the next reckoning: owed rows are rare at any instant, and
their absence was never evidence of loss.

**A miss on a timer names the pass that asked for it** (for the Series with downloads
moving that set 12's start left unexplained): a pass of the start that asks to be run
again within the due horizon, for a key the reckoning neither named nor found due, is
kept with what the store held as the key's due time before it (`shortDue`). The timer's
pass it brings about is the start-up pass's doing, and its miss is logged with `askedBy`,
`askedFor` and `storedDue`. Required before any start counts: each such miss is either a
plan that depends on the clock (the time test's) or a change no source named (a fix to
that source's mapping).

**Set 13's start** (22:53Z; the backoff's due time, the season count, the resources
compared at their initial-list versions) had no miss: armed, every source compared, no
fan-out, 375 Episodes downloading at the roll, settled in 153 s. The RootFolder
controller made the same write it made at set 12's start, fourteen seconds before the
reckoning, and nothing read as changed. **It does not count** (ruled the same night): the
judge that measured it could not see a class of writes, below. What it proved stands --
the reckoning, the resource comparison, no held key after the settle under live work.

**The judge's blind spot, and the count restarted** (found by the item-level time test on
its first run, 2026-11-28). A kind awaiting its metadata publishes its refresh task on
every pass (the task's Msg-Id is absorbed inside the work stream's one-hour duplicate
window, and the retry is set just past it), and the judge's record of a pass said it
wrote nothing: the record is told of status applies that moved a version and of stage
and planner effects, and of nothing a kind's own code does. Ruled:

- **P1, a complete record.** Every handle the loop gives the kinds and stages -- the bus,
  a KV bucket, an object store, the client (create, apply, patch, delete: the child
  fan-out included), the event recorder -- notes each write in the record of the pass
  that made it, from the context it is called with. A noted write leaves the process;
  `leavesProcess` still says which effects only tell a rebuilt book. Events count: a pass
  that emits one at every start is making a transition or making noise, and either
  should show. The time test then reads the pass's record alone.
- **P2b, the ask is on record.** `status.metadataDispatch` (the existing `Dispatch`
  type) on the ten kinds: a kind asks for its document once and records when and with
  which inputs; until `RefreshRetry` has passed it publishes nothing and its due time is
  the retry. The dispatch ledger's rebuild from status covers metadata dispatches as it
  covers searches. An absent block reads as not asked, so each item asks once and
  settles; no migration. Rejected: answering from the ledger alone (the restart case is
  the one this work is about), and ruling an absorbed publish no work (the judge cannot
  tell it from one that lands). Every other per-pass publish P1 shows gets the same:
  the ask recorded in status, a due time, nothing published until it.
- **P3, the count.** It restarts with the first start judged under P1 that is clean,
  which in practice also needs P2b.

**As built** (2026-11-28/29):

- P1: the manager's `Items` hands every kind a client, a bus and an event recorder that
  note their writes in the pass's record (`remediation.NotedClient`, `NotedBus`,
  `EventNotes`): a create or delete; an update, patch or apply that left the object at
  another version (the version before taken from the call, else the cache); a publish; a
  bucket's or an object store's write. An Event has no context: it is laid to the pass by
  the item it is about, counted either side of the kind's own pass. `TestItemsRunEveryItemKind`
  fails if any kind is handed a plain handle.
- P2b: `status.metadataDispatch` on the eight kinds with a document of their own (Movie,
  Series, Album, Artist, Author, Book, Audiobook, Comic; Episode and Issue have none). The
  rule is one function, `metadatainputs.PlanAsk`: ask when there is no ask on record, its
  inputs moved, or `RefreshRetry` has passed since it; else publish nothing and name the
  retry. The block rides the pass's applies from the moment the pass reads it, so a pass
  whose publish failed keeps it and one whose document has landed releases it, early
  returns included. The ledger rebuilds the metadata durable from status
  (`metadata.LedgerSource`, through a marker index), and **its slots still lapse** after
  AckWait × MaxDeliver (8 minutes), counted from the ask (`dispatch.LapsingSource`): as a
  plain rebuildable durable a lost answer held one of its 32 slots until the item asked
  again at 65 minutes, which a refresh wave could fill the budget with.
- **A document's due moment is the item's own.** Movie's and Series' refresh state is read
  from the clock ("released recently", "ended recently"); read at the asking moment, a
  series that ended 29 days ago named a wake a day on and, once the window had closed, a
  month on. `metadata.DueAt` reads the state at the refresh and again wherever it changes
  before the ttl it implies has run, and the item is due at that one moment. The five kinds
  with no refresh wake (Artist, Author, Comic, Book, Audiobook) now read their document due
  when its wake lands and name that wake (`metadata.DocumentDue`, `RefreshIn`).
- `metadata.RefreshTTL` read the process's clock for its 180-day hard cap (ttl 0 past it).
  The cap is now a cap on the ttl: the same decisions, from the record alone; and the
  gateway no longer caches its fresh answer for a long-unrefreshed item with no ttl. The
  clock guard covers `pkg/metadata/refresh.go` and `app/catalog/metadatainputs`.
- The item-level time test holds every Movie and Series case, the ask on record included;
  the five other kinds are next.

**The item-level time test** (`app/remediation/itemtest/timetest`, on `looptest`): an
item is passed at the clock's moment until two passes in a row write nothing; the last
pass's requeue is its due time; it is then read again at moments spread from a second on
and at every edge -- each moment stored in the item and its parents, shifted by each
window the kind's rules use, a second either side -- up to the due time, or 400 days on
when it named none. At each, by the judge's own record (`remediation.PassReport`): no
write, and the same due time as a moment (within a second: the stages plan at the pass's
moment cut to the second). At the due time it passes once more and reports, without
asserting, whether that pass wrote. One clock moves it all: a pass plans at one moment
(`itempass.Now`), and `test/guards` `TestThePassesReadOneClock` lists every other read
of the process's clock in the loop and the kinds, with its reason. First findings, open:
a kind with no document publishes each pass (P2b); a Series that ended a day short of
the recent window's end names another due time once the window has passed (its ttl is
read from the clock: the plan must return the next moment a window it reads changes);
the five kinds with no refresh wake.

**Set 14's start** (01:53Z; P1, P2b, `DueAt`; the five CRDs applied first) did not count:
35 misses, every one a MediaFile whose `transcode` block alone moved. The roll changed the
agents' image, so the Intel pool was drained and recreated (01:53:38-40); the admission
ledger, rebuilt at the start, reworded the waiting files' block, and the start-up pass
wrote that ahead of the ledger's own wake (S22), which followed. P1 saw no other writer;
no item was awaiting its document, so P2b was not exercised. Ruled (2026-11-29):

- **R1, woken live, narrowly.** A start-up pass's write confined to the block a
  leader-local ledger owns -- S22/admission: `transcode`; the dispatch ledger: the
  dispatch blocks -- is held until the start settles, and counted apart
  (`clustarr_start_shadow_live_total`) if that ledger's own source names the key in the
  start; otherwise it is a miss at the settle. No other source excuses: a record bucket's
  or the transfers' wake can follow from the start-up pass's own writes. **Only a
  rewording inside a wait that already existed** (tightened the same night): the block's
  phase or state did not move and was the ledger's waiting one (`transcode` Planned; a
  dispatch whose delivery is `waiting`), and only a reason moved. A file the start-up pass
  newly planned is observed by the ledger through that pass and woken by it; excused,
  the new plan would hide behind its own consequence. `MovedFields` names a moved
  block's unchanged phase or state as context (`transcode{phase:Planned,reason:A>B}`) so
  the judge can tell. The rule stands
  on the in-flight proof `TestAPlannedFileIsWokenAfterARestartWithNoPassOfItsOwn`: a
  ledger rebuilt from the apiserver wakes every waiting file on its first pass, with no
  pass of any file.
- **R2, the miss names what moved.** `MovedFields` carries each moved block's enumerated
  values before and after (`transcode{reason:WaitingForSlot>PoolDraining}`,
  `conditions[Ready]{status:True>False}`): phases, reasons, states, causes and condition
  statuses, and only bare identifiers, so no message, title or path. The miss log's cap
  is 200 a writer (it was 20; set 14's 15 unlogged misses could not be read).
- **R3.** A counting start is judged live, under R1 and R2. Set 14's does not count. The
  kill -9 and the outage keep the image, so no pool drains: the cleanest candidates.
- The metadata durable's long lapse is backed by a release: every task a stream gives up
  on lands in the dead-letter stream, and the dead-letter projector frees a metadata
  ask's slot there. Applying `StreamHoldsFor` to every lapsing durable waits for the
  same release for each of them.

The time test now holds every kind with a document of its own (Movie, Series, Book,
Audiobook, Comic, Artist, Author). Its first run on the last five found the NFO stage
asking again on every pass: its request record carried no request time.

**Set 15's start** (02:46Z, 2026-11-29; R1 tightened, R2) was judged complete -- armed,
every source compared, no fan-out -- and does not count: 13,643 Album applies, 55
MediaFile and 1 Series miss; 28 transcode rewordings were excused as woken live by
admission (S22). The Albums: the metadata agent's Deployment is `Recreate` at one
replica, and its new pod pulled the native image for 6m36s, so no metadata agent
answered from 02:44:30 to 02:51:18. The start-up pass passed every Album (6,891), and
the release cache is leader-local and empty at a start, so every Album asked the
gateway, read NoAgent (TracksSynced Kept>NoAgent, Ready True>False), and at 02:51:19
read back -- two applies each. The first apply also moved `hasFile`, `trackFileCount`,
`cutoffMet`, `fileFormatScore`, `tracks` and `metadata`, whose direction the judge did
not name; with the same files and profile a failed lookup moves only the two conditions
(`TestAlbumReconcilerSelectsAReleaseAndAttributesTracks`, now holding the whole status),
and the store reads consistent after (1,189 Albums with files, all `hasFile`; none
without). `MovedFields` now names a top-level flag or count with its direction
(`hasFile{true>-}`; false and 0 are omitted and read `-`). Of the MediaFiles, the
`markers` ones are analyses requested before the start (probed 02:26) and answered
during it (02:47), taken in by the start-up pass ahead of the segments bucket's wake;
the `transcode{phase:->Planned}` ones are newly planned, a miss under the tightened R1.
The tuner rendered once at this start (`Channels`), against three at set 14's.

Ruled on set 15 (the architect, 2026-11-29):

- **A start during which a dependency was down is not representative**, and no judge rule
  exempts its writes: the judge cannot tell lost work from harmful work. The kill and the
  outage keep every image, so no agent restarts: they are the clean candidates.
- **No agent is no answer.** A listing lookup that fails because nothing serves it
  (NoAgent) leaves an item whose listing an earlier pass synced as it was: the synced
  condition and Ready stand, nothing is written, the pass asks again at its retry. Status
  moves only on an answer. Built for every kind that keeps a listing -- Album
  (TracksSynced), Artist (AlbumsSynced), Series (EpisodesSynced), Author (BooksSynced),
  Comic (IssuesSynced) -- as `rollup.KeptWithoutAgent`; tested on the Album (a lookup no
  agent answered leaves its version; falsified by flipping on NoAgent). The test found a
  write on every kept pass besides: the kept listing (`TracksFromStatus`, and its copy in
  `reassertKnownStatus`) claimed `explicit: false` on each track where a synced listing
  claims nothing, which moved the catalog manager's fields; both now claim it only when
  set (falsified by claiming it again). The empty release cache at a start (about 6,900
  lookups a start-up pass) is recorded, not persisted: 2.4 removes the burst.
- **R1b, a worker's answer to a request made before the start.** A record bucket's live
  wake excuses a start-up pass's write when the request predates the lease, by the
  record's own stamp; the entry was delivered live, above the reckoning's floor; and every
  moved field is in the block that bucket feeds (probes: the probe fields and the Probed
  condition; transcodes: `transcode`; grafts: `graft`; subtitles: `subtitles`, `sidecars`;
  markers and segments: `markers`). A bucket whose records carry no stamp excuses nothing.
  As built: the record source hands a live entry's stamp (`requestedAt`, the header's) to
  the loop's queue with the entry's adds (`recordsource.Stamped`), never a catch-up's; the
  shadow notes when the lease was held. A segments record had no stamp: the plan's publish
  time now rides the analysis task (`AnalyzeTask.RequestedAt`) into every record the
  worker writes. Tested in the shadow (stamped before and after the lease, none, a
  catch-up's, another bucket, beyond the block; falsified four ways), the source (a live
  entry's stamp, a catch-up's none), the planner and the worker.
- **The newly planned transcodes** were not a probe answered after the lease: the six
  (One Piece s13e19-24) were probed at 02:26 and planned at 02:54:47, on admission's
  window grants once four transcodes finished between 02:52:51 and 02:54:59 and freed the
  window. A grant wakes its file through S22.
- **R1c, a plan on admission's own window grant** (ruled on set 16's review): talos
  transcodes all the time, so completions inside a start are likely, and a start would be
  lost to them. A write whose only moved field is the transcode block, moved from none into
  Planned and no further, is excused when admission granted that file a window place after
  the lease: a resumable start rebuilds admission from status and profiles, so the same
  completions free the same places and the same grants and plans follow. Planned to
  Running, or anything beside the block, stays a miss. As built: admission wakes a window
  grant's file through a marked queue the loop hands it (`admission.WindowGranted`), and
  the shadow notes the grant only once the lease is held. Tested (a grant before and after
  the write, none, one before the lease, Planned to Running, another field beside; the
  mark on admission's side), falsified (any admission wake as a grant, no lease check, a
  move past Planned, the grant's wake unmarked).
- **AgentBusy is no answer either** (the same review): a busy agent's refusal leaves a
  synced listing as NoAgent does. A timeout still reports.
- **Republish on evidence, not on a timer.** No leader-local tick memory: it is empty at
  every start, so the start-up pass would republish a tick for every requested, unclaimed
  task. The plan records the task's stream sequence in the request record it writes
  anyway; the due time is a tick from what is on record (RequestedAt + k x
  republishEvery); at each tick a pass reads the stream for that sequence (a read) and
  republishes only when the task is gone and the request unclaimed. A Resume publishes once
  per recorded reset. The segment plan gets an ask on record in `status.markers` (when,
  for which probe hash and analyzer version), published when none stands for this hash and
  version, due at the ask plus a timeout and the same evidence rule after. The file time
  test stays out of the tree until these land.

**Set 16b's start** (04:00Z; R1b, R1c, AgentBusy; not counting, the agents restarted)
was judged complete: Album 502, MediaFile 99, Series 2 misses; 28 rewordings and 2
segments answers excused live. With directions named it showed: the Albums'
`hasFile{->false}` was a comparison artifact (set 15's too); 200 Albums' stored answer
"no accepted release" turned into NoAgent; and every request in flight was published
again by its start-up pass or by a timer that pass began -- transcode, markers, the
segment plan, a probe, the downloads commands.

**Set 17, as built** (the architect's rulings on set 16b, 2026-11-29; manager only):

- **A1.** A start's miss compares what the apply answered decoded into the item's own
  type (`itemstatus.typedLike`).
- **A2.** An absent or busy agent keeps whatever synced condition an item has, an answer
  or an earlier failure; only an item never synced writes the failure
  (`rollup.KeptWithoutAgent`).
- **C.** `conditions[Ready]`, and only it, rides beside a record bucket's fed fields.
- **Republish on evidence, everywhere.** A request in flight is published again only when
  the work stream holds its task no more and no dead letter stands for its Msg-Id
  (`remediation.TaskHeld`: the stream's subjects, then `CLUSTARR_DLQ`'s); a dead letter
  is held, so the planner's own timeout or retry takes it. Its due time is a tick from
  what is on record, never now plus an interval. Transcode (`owe`, every in-flight row:
  `recheck`, DispatchedAt + k minutes; a lost lease's grace end), markers (Republish and
  Resume), the probe (pending request; and a settled file's recheck, ProbedAt + k days,
  was now plus a day), import (inspect and execute), item and season search, image sets
  (Republish and Resume), the downloads commands. Subtitles already read its stored tasks.
- **The segment plan's ask is on record**, `status.markers.planAsk{at, forProbeHash,
  version}`: published once for a probe and analyzer version, due an hour on; past that
  only if neither its plan nor its analysis task is stored, looked at again hourly from
  the ask.
- **The downloads command book is read from status** after a start:
  `status.downloads[].commandHash` (beside the shared dispatch block, which every
  dispatch carries) records what was commanded at the entry's seq. Nothing changed is
  reissued nothing; a desired state changed while no manager ran is reissued once; a
  command the stream lost is republished at the same seq; a dead letter waits and past
  the window takes the retry path. A command issued before the hash was recorded and
  answered by the engine is taken as the current desired state's, without a write, until
  its next issue records the hash (accepted by the architect: a backfill could only make
  the same assumption, and reissuing every live entry costs a start for a risk that needs
  a person's edit inside a roll). Each adoption is counted
  (`clustarr_engine_command_adoptions_total`, a log line an entry) and the live entries
  still without a hash are a gauge (`clustarr_engine_commands_unhashed`), logged when it
  empties: the path is marked TRANSITIONAL, out once it holds at zero at every start.
  CRDs: Movie, Series, Comic (applied before the roll); the library kinds' schemas ship
  in the image.
- **The segment plan's dead letters are read too** (the architect's condition): its
  Msg-Id is the ask's own (the season's five-minute bucket of the ask's time, or the
  file's probe and analyzer version), so past the ask's hour a plan the stream gave up on
  is held, never published again every hour for good.
- **The time tests hold one in-flight case per request type**: the file time test
  (transcode waiting, queued, running, backing off, transcoded; the segment ask in each),
  and a planner time test each for the probe, markers, image sets, item and season search,
  import inspect and execute, and the downloads command (`remediationtest.HoldsAcross`:
  plan the in-flight view at every moment up to the due time it named; nothing published,
  the same due time).

**Owed, from the review of the tightening** (the architect, 2026-11-29):

- A waiting block whose message moved and whose reason did not is a miss: the judge never
  names a message, so it cannot see that only the message moved. That is the strict side
  and stands. If a counting start shows `transcode{phase:Planned}` with no reason change,
  `MovedFields` names which keys moved inside a block (names only: `moved:[message]`) and
  a move of reason and message inside the waiting position is excused. Not before.
- The start's peak against the settled line (part 8): set 14's RSS was 1,106 MiB against
  about 790 MiB settled, 1.4x, over the 1.25x line. The tuner is not a pass of the loop,
  so it makes no miss and does not hold the counting starts; its two causes are part 8
  debt owned by the Live TV work. (a) Three guide renders at one start: a channel's
  `status.plex` moved when the tuner first notified, and fed back into the provider's
  `PlexPrev` (01:53:19, 01:56:47, 01:56:48). `PlexPrev` keeps pairings stable and is a
  fair input, but nothing changed: the IPTVChannel controller writes nothing unchanged,
  proved by `clustarr_livetv_render_requests_total{reason}` over a start and a quiet hour
  (one render, or none where the guide is kept). (b) 92 MiB held by `encoding/xml`'s
  decoder under `xmltv` `repeats.count` -> `splitElements`: no XMLTV element is that
  large, so the decoder is held across the document. Count with a decoder scoped to each
  element, or in the build's streamed pass; proved by the heap at the build.
- The status size budget guard, before 2.4: `pkg/crdcheck/budget.go` names
  `TestMediaFileAtEveryCapFitsTheBudget`, which was never written. Fill every capped list
  on a Series and a MediaFile to its cap, every string at its maximum length
  (`commandHash` and `planAsk` included), marshal it, and hold it under the object
  budget.
- `make test` is a clean signal before 2.4: `app/transcode/admission`
  `TestSweepWithdrawsADeletedFilesTaskAfterRestart` fails on its embedded JetStream's
  storage (`err_code=10047`, on set 13's tree too; give the test server a storage limit
  that fits the topology, or smaller object-store maximums in a test topology), and the
  kinds' `TransientFailures` tests and `TestSeedBuiltins` flake under the full parallel
  run.

**Work in flight recovers through what already exists** (read against the code and ruled
2026-11-28): the three raw sources classed in-flight need no predicate of their own.

- A waiter the dispatch ledger refused is registered in memory only, and a first-time
  waiter writes nothing to status; but every refused pass returns a `Due` (a minute or
  two), which a pass persists as `next_due`, and the ledger's slots are rebuilt at a start
  from the indexed dispatches in flight. A waiter is a due key.
- A file waiting for transcode admission (`status.transcode.phase` Planned) has no timer.
  The admission ledger rebuilds at a start from lists by that selectable field, grants
  nothing until it has, and a grant or a changed wait reason queues the file through S22.
- The graft Jobs' watch drops creates, so its first list wakes nothing even today; a graft
  in flight rechecks every minute, again a `next_due`.
- A lost answer is acted on in a pass: a search unanswered for 15 minutes is withdrawn and
  asked again, a missing probe record is requested at once, a queued transcode re-writes
  its request every minute.

**Required before the flip**: four proofs -- a ledger waiter's pass leaves a `next_due`
and the due loader wakes it after a restart; a graft in flight likewise; a Planned file is
granted and woken after a restart with no pass of its own; a search answer written and
expired while no manager ran is dispatched again after the timeout -- and the structural
guard that makes a fifth unnecessary: the per-planner time test, extended to the item
stages (the same inputs at t and t+Δ plan the same unless t+Δ is past the due time the
planner returned), which an in-flight branch that times out with no `Due` fails. Idle
(`SkipInitial`) must stay a class with no timed work: an idle item has no `next_due`
until the pacer has visited it.

**The reckoning's due set has a horizon** (`DueHorizon`, 15 minutes): a key due within it
counts as due, since a resumable start passes it then and what the start-up pass writes
for it now is only earlier. A test holds the horizon to the longest in-flight retry or
timeout (the search timeout sets it). The **unknown count** stays high in shadow mode
(10,781 at set 7's start): items idle at a start have never been passed since progress
was recorded; they cannot be misses, and the pacer's second lane (2.3) passes them once.

**The comparison is armed per source** (the architect, 2026-11-28). A start that cannot
answer for a source -- a bucket with no cursor of its incarnation, the custom resources
before a start has recorded them -- is compared for the rest and says which it could not
(`clustarr_start_shadow_uncompared`, named in the log); only a library kind with no cursor
disarms it, since what a kind's rows wake is every kind's keys. A start counts toward the
exit rule only with none uncompared and no fan-out. The manager is not restarted only to
measure: the exit rule's deliberate restarts (an hour's outage, a kill -9) are announced
events, and the first fully armed start is the next real or planned roll.

**A catch-up ends on the watch's own mark**, not at a revision: a bucket's last revision
may be of an entry that has since expired and is never delivered. A KV watch opened with
`events.WatchMarkSynced` delivers one `KVSynced` entry after what the bucket held when it
opened (the buses' contract test holds both to it). `clustarr_start_shadow_bucket_catchup`
is each bucket's entries and seconds. **"A floor below the stream's first sequence" is not
a lost cursor for a KV bucket**: with one revision a key, a floor below the oldest
revision means every entry held then was written again (delivered at its new revision) or
is gone; what nothing delivers is an entry written and gone again while no manager ran,
which `clustarr_start_shadow_bucket_trimmed_total` counts the chance of. The records
buckets' limit markers stand at five minutes today (`pkg/events/records.go`): an expiry
during a longer outage leaves no marker by the time a manager is back, and a marker
carries no value to name the record's key from in any case -- to be settled with the
architect before 2.4.

**For 2.4's checklist**, from the review of (c2): what the reckoning finds recorded and
gone is forgotten only after the passes of the keys its replay named (in shadow mode the
settle does it, the start-up pass having passed everything); a bucket catch-up has a time
budget (60 s), and one that exceeds it, like a lost cursor, falls back to the full
start-up pass, never to the bucket's end; no cap on how far behind a floor may be falls
back to the end either, which would lose the wakes between.

**(c2)**: custom resources (the stored `handled_rv` against the cache; a stub for one
deleted while no manager ran); the in-flight phases, downloads Pending with the NoSlot
reason among them; a bucket's floor below the revision its waker's watch opened at, counted
as a miss when the waker opens; the dubs index's cursor; the guard test that a start with
nothing changed shows no `@start` wake, expected to fail until 2.4.


## 10. The time inputs, a closed list (2026-12-01)

A resumable start wakes only what is due or changed, so **every moment at which a key's
plan would change with nothing else moving must be a due time some planner returns**. Set
17's kill start found three copies where none was (donor searches, image sets, a failed
analysis's retry), and the architect ruled the rest found by an audit: every comparison of
the pass's moment with a stored time, in the planners, stages and kinds, with the due time
it feeds or why it needs none (an event wakes the key). New planners and stages are
reviewed against this list; the time tests and 2.3's drift line (an audit-only pass that
writes) keep it honest after.

**Fixed (set 18), each with a time-test case falsified by naming nothing:**

| | What | Due time now named | Commit |
| --- | --- | --- | --- |
| c | donor search's next moment, dropped while the donor budget was spent | the donor attempts refreshed before due-ness (searchplan) | 9e425bc5 |
| d | an image set that moved the artwork, read by artwork's stage from the stored block | `Again` from the image-set stage | 7736b4bb |
| — | a failed segment analysis's 24 h retry | `segmentplan.DueAt` (markers) | 1b62fa3e |
| — | a container's fan-out validity (24 h) | `childsync.Memo.In` (Series, Artist, Author, Comic) | 714c9540 |
| F1 | a withdrawn transcode's kept fact | `DispatchedAt + FactWindow` (transcodeplan, as graftplan) | e726ec51 |
| F2 | TheIntroDB's TTL on the pass that takes its answer in | DueAt over the block written | 697bb7c4 |
| F4 | a subtitle request owed while its record is missing | `DispatchedAt + RepublishWindow` | c6e6072e |
| F5 | an upgradable subtitle's lookback end | `DownloadedAt + lookback` | c6e6072e |
| I2 | an Album's, Book's, Audiobook's release | `itemread.ReleaseIn` | a383cc0c |
| I3 | the moment two episodes come due to replace as a pack | `SeasonFacts.ReplaceAt` on the Series | aaa80f21 |
| I4 | an artwork original's refetch | `UpdatedAt + RefetchAge` | 80582d8b |
| I5 | a finished import's landing grace | `ImportedAt + LandingGrace` | 1663436b |
| — | the swap's probe timed by the worker's clock | `transcode.swappingSince`, the manager's | d5efc45d |

**Covered, by area** (the audit's OK rows, file:line as of 2026-12-01):

- *Probe*: every probed file's recheck at the next 24 h tick from `probedAt`
  (`plan_probe.go recheckAt`), so a file's due time is never more than a day out; the swap's
  unseen stat (15 s), FileMissing (1 min), skew and failure retries, the request timeout and
  the pacer slot each name their moment.
- *Transcode and graft*: in flight, a one-minute recheck counted from `dispatchedAt`;
  the lease grace from `MissingSince`; admission's grants, backoffs and marks are the
  admission controller's own timers (`nextWakeLocked`, a one-minute backstop); graft's fact
  window, failure backoff, job grace and join wait.
- *Subtitles*: `schedule()` feeds the check and the wake from one computation; the request
  timeout, backlog retry, pacer slot, provider throttle and disk retries.
- *Markers*: the TTL while not due, the request timeout, deferral and pacer, the plan ask's
  hour; actuators' waits (rename's scan and changed-file rechecks, replay) are actuator wakes,
  which feed the pass's due time.
- *Search and grab*: the backoff ladder with its spread, the dispatch timeout, the
  post-release delay, redownload retries, pace and admission retries, the season cooldown;
  the grab delay, limits and capacity retry; the downloads lifecycle's settle, republish,
  stall, timeout, slow-check, holds and windows; import's retention, attempts, republish and
  materialise rechecks.
- *Kinds*: an Episode's air date, an Issue's cover date, a Movie's availability; the
  containers' next airing or release, document refresh and fan-out day; lookup holds.
- *Image sets, artwork, NFO*: refresh, request timeouts, deferral, failure retries, ledger
  waits.

**Known and accepted:**

- **F3, a rename's collision hold**: in memory, deliberately without a pass of its own
  (a permanent collision would cost a pass a minute for good). Its clearing wakes the
  waiting file only for audiobook parts (`naming/partwake.go`); two unrelated files have
  no such wake, and the waiting rename retries at its next wake (in practice the probe's
  daily recheck). Owed: a wake, not a timer -- the actuator's waiting files indexed by
  target path, woken when the file holding it moves or goes. Not before the kill unless the
  judge shows it.
- **I6, `downloads/slots.go` `slotBook.recent`**: a one-minute leader-local pin of an
  engine's slot; the engines' records wake the waiters at the queue's head, and late
  binding is not active on talos's single engine.
- **The donor budget** (`DonorBudget`, first-time live donor searches): refilled at the
  12-hourly sweep, an event input (`wantedcron` sweep wake).
