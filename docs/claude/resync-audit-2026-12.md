# Resync audit (ADR-0025 batch, C7, 2026-12-02)

The manager's cache has `SyncPeriod: 0` since C7 (`pkg/k8s/manager.go`,
`TestTheManagerCacheNeverResyncs`). controller-runtime's default
re-delivered every cached object as an Update about every ten hours, so any
timed work a reconciler forgot to answer a due for came back anyway. This
table records, for every reconciler the manager registers outside the
remediation loop, its timed work and what brings that work back now.

**Columns:**
- **reads per run** (A1-16): the keys due, a bounded page (an index or a
  selector), or a whole kind, with its size on talos.
- **verdict:**
  - **ok:** every path that compares a time returns its due.
  - **fix:** a comparison with no due, or a timed whole-kind read of a
    library kind.
  - **source-scan:** external state read at its source on a timer. C8
    lists these.

**Two reasons a controller cannot depend on the resync:**
- **Filtered.** A resync is an Update whose object did not change, and
  `GenerationChanged`, `StatusFieldChanged` and annotation predicates drop
  it. Such a controller never received a resync.
- **Library kinds.** Their resync was a re-pass of the whole library. The
  remediation loop's own wakes replace it: dues, the pacer, events.

**What brings it back, the abbreviations:**
- **RA:** `RequeueAfter`, the due.
- **ev:** an event: a watch, a raw source, a KV record.

| Controller (package) | Timed work | What brings it back | Reads per run | Verdict |
| --- | --- | --- | --- | --- |
| `app/autoscale/controller` | none | ev: Node, HPA and Deployment watches | by key; whole Node (6) | ok |
| `caption/controller/subtitleprofile` | none (wake.go's ticker only debounces) | ev: profile (GenerationChanged) and the wake channel | by key; SubtitleProfile (1); MediaFile metadata by index, only when a selector is set, on a profile event | ok |
| `caption/controller/subtitleprovider` | throttle `ThrottledUntil` (controller.go:170) | RA `nextRequeue` (:231): the throttle's end or 15 min | by key | ok. A disabled, throttled provider's Throttled condition is stale until its next event. It is filtered (GenerationChanged), so the resync never reached it. Read by: the UI only. The caption fetch skips a throttled provider by reading its KV throttle record with its own clock (`fetch/search.go:255`), never the condition. |
| `catalog/controller/backlogsearch` | `LastCycleAt + interval` (controller.go:120) | RA to the next cycle (:130); RA interval after a cycle (:144) | by key; Indexers in the namespace; wanted items through `itemread.BacklogIndex` | ok (class pace) |
| `catalog/controller/delayprofile` | none | ev | by key | ok |
| `catalog/controller/metadataprovider` | re-probe | RA `reprobeInterval`, or `RetryAfter` (:82, :115) | by key | source-scan (a provider's health; no push) |
| `catalog/controller/metadatarefresh` | none | ev: annotation; RA 1 min when the queue is full | by key | ok |
| `catalog/controller/overlayprofile` | none | ev: profile, Movie and Series label changes | OverlayProfile (1), Movie and Series in the namespace, on an event | ok (no timer) |
| `catalog/controller/qualityprofile` | none | ev | by key | ok |
| `catalog/controller/rootfolder` | the disk and path probe | RA `recheckInterval` 5 min (:139) | by key | source-scan (the NAS mount's health; NFS gives no change notification) |
| `catalog/controller/search` | TTL, stuck, stall and release checks (reconciler.go:814, :838; series.go:143, :173) | RA on every fall-through: `ttlRequeue`, `SearchRunningTimeout`, `plannedRequeueMax`, `pickRequeue` | by key; children by label, items by index | ok |
| `catalog/history/replay` | none | ev: annotation; RA 1 min when the queue is full | by key | ok |
| `grab/controller/downloadclient` | engine freshness, unidentified grace, fleet drain (engines.go:124, :274; fleet.go:401) | RA on every path: 1 min, 30 s, `fs.due`, 5 min; ev: engine records | by key; dlindex pages; Node (6), usenet fleet only | ok |
| `transcode/admission` (Reconcile) | resync, sweep, throttle and backstop moments (controller.go:151-180) | RA `max(min(backstop, nextResync, nextSweep, videoRecheck), 1 s)` on every path | TranscodeProfile (1), Node (6); MediaFile keys by `rowcache.Keys` per video kind every `ledgerResync` (1 h) | **wave 1** (C8): the hourly ledger resync is a timed whole-kind MediaFile read, already listed for removal |
| `import/controller/importexclusion` | none | RA 1 h self-requeue (its own, not the informer's) | by key, KV | ok |
| `import/controller/importlist` | `nextSyncAt`, token expiry (controller.go:422; auth.go) | RA on every path (controller.go:296; auth.go:172-289); idle recheck when disabled | by key; on a new snapshot only: Movie or Series and ImportList in the namespace; MediaFile and Episode for removeAndDelete | source-scan (the list's provider: Trakt, MAL, RSS; no push) |
| `import/controller/librarydelete` | none | ev: the delete annotation | on request: indexed children; whole library kinds when DeleteFiles is set | ok (no timer: a person's request) |
| `import/controller/libraryscan` | no-progress timeout, TTL (:331, :358, :486) | RA `pollInterval` and `ttl` on every path | by key; KV progress | ok |
| `import/controller/missingfile` | `since + MissingGrace` (:121) | RA `wait` (:122); RA `HoldRecheck` (:135) | by key; a bounded page (`MarkedIndex`, `MassLimit+1`); RootFolder (6) | ok. The one scan it asks for has a fixed name. The resync used to re-create it after its TTL deletion, but the predicate passes a resync. The root's daily `scanSchedule` (C5, F4 step 0) now sees a still-missing file at its source. |
| `import/controller/rootfolderschedule` | `sched.Next(last)` and the catch-up bound (:147-164) | RA to the next tick, capped at 12 h (:165), and others | by key; LibraryScan in the namespace (0-6) when a tick is due | source-scan (the NAS walk; NFS gives no change notification) |
| `indexer/controller/indexer` | caps TTL, session expiry, `DisabledUntil`, windows (controller.go:199, :566; health.go:375) | RA on every `finish` (`reprobeInterval` 15 min, or sooner); ev: KV limits, sessions, health | by key; IndexerDefinition (750) for an Indexer named by id, now listed without deep copies with only the match copied (`definitionByID`) | source-scan (an indexer's caps and health; no push). A disabled indexer's window counts are stale until its next event; it is filtered (GenerationChanged), so the resync never reached it. Read by: `rateLimited`, for the RateLimited condition, which only the UI shows. The index agent's limiters read the KV rings, and nothing queries a disabled indexer. |
| `indexer/controller/indexerdefinition` | none | ev (GenerationChanged) | by key | ok |
| `indexer/controller/indexerproxy` | the proxy's check | RA `recheckInterval` (:125, :153) | by key | source-scan (the proxy's reachability) |
| `livetv/controller/iptvchannel` | none | ev: provider watch, tuner events | by key | ok |
| `livetv/controller/iptvprovider` | a block Lease's end (blocks.go `owners`) | **fixed in C7**: RA to the first live Lease's end (`leaseRequeue`). Before, every return was `Result{}` and an unrenewed Lease sends no event, so the resync was the only wake. `TestABlocksOwnerIsReadAgainWhenItsLeaseRunsOut` | by key; channels by provider index; IPTVProvider (1) | ok (was fix) |
| `livetv/controller/lineup` | `DeleteAbsentAfter` (plan.go:206) | RA `nextDeletion` (reconciler.go:240); `entriesRetry` | by key; channels by index | ok |
| `transcode/controller/transcodeprofile` | the overlap verdict's TTL (controller.go:220) | none needed. The TTL is a cache's validity, not owed work: the verdict's inputs are the profiles (watched) and the files' labels (not watched, deliberately: 2026-11-03, 4% of the manager's CPU). Pools: RA backoff and recheck. | TranscodeProfile (1); MediaFile metadata by `MediaKind` index at most once per TTL, on an event | ok. Filtered (GenerationChanged, StatusFieldChanged), so the resync never reached it. A file's label change shows at the next profile pass after the TTL; ProfileWake brings one at every dispatched-count change. Read by: the profile's Overlap condition, which only the UI shows. Each file's profile is chosen from its own labels (`transcodeplan.WinningProfile` in `select.go` and `eligible.go`), never from this verdict. |

**C8 closes the lists** (`test/guards/tickers_test.go`):
- **`constRequeues`:** every constant-period `RequeueAfter` this table names, with its class.
- **`tickers`:** every ticker.
- **`passTimeDues`:** every planner due built from the pass time plus a constant period.
- **`timedSweeps`:** the computed-period sweeps, among them admission's hourly resync, which goes in E5.

A new one fails the guard until it has a row.

**Outside this table:**
- **The remediation loop** (`app/remediation`) never relied on the resync since C1-C5. Its keys come back by a due, the pacer's version and audit lanes, fan-out and events.
- **The agents** (`cmd/agent`): `AgentManagerOptions` starts from `ManagerOptions`, so every domain's cache has had `SyncPeriod: 0` since C7 (`TestAnAgentCacheNeverResyncs`, built as an agent's Run builds it, library wiring included).
  - No agent builds a controller or registers an event handler: no `NewControllerManagedBy`, `AddEventHandler` or `GetInformer` under the agents' trees. An agent reads Kubernetes and the library only by Get and List from its cache.
  - A resync therefore replayed every object into no handler, and none of the following rows needed it:

| Agent domain | Reads the library | Event handlers on informers | Needed the resync |
| --- | --- | --- | --- |
| catalog | yes (read-only wiring) | none | no |
| events | yes | none | no |
| metadata | yes | none | no |
| import | yes | none | no |
| index | no | none (its records come over KV watches) | no |
| caption | no | none | no |
| torrent-engine | no | none (the engine reconciles over the bus) | no |
| usenet-engine | no | none | no |
| trailers | no | none | no |
