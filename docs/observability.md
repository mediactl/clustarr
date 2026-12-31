# Observability

This is an operator's guide to running Clustarr: what each process exposes, what the metrics
mean, how a single trace follows a movie from the manager through its agents, and what
`/healthz` and `/readyz` actually check before Kubernetes routes traffic or restarts a pod.

It documents the stack defined in the design amendment, §A2
(`docs/superpowers/specs/2026-09-18-clustarr-design-amendment-1.md`), as the manager/agent
split (ADR-0018), the MediaFile fold (ADR-0016), agents that never write Kubernetes (ADR-0019)
and NATS client resilience (ADR-0020) built it on the unify branch (2026-10-07). Where this
document and the code disagree, the code wins and this file is stale -- fix it in the same
change.

## Processes

Five binaries, one service name each for traces (`--tracing-*`), and one `/metrics` endpoint
per process that has one:

| Process | `service.name` | `/metrics` | `/healthz`, `/readyz` |
|---|---|---|---|
| `manager` (`cmd/manager`) | `manager` | `:8443`, https, behind controller-runtime's authn/authz filter | `:8081` |
| `agent --domain <d>` (`cmd/agent`), one Deployment per domain and the download engines | `agent-<domain>` (`agent-catalog`, ..., `agent-caption`); an engine `engine-<client>`, the DownloadClient it runs (`internal/cli/agent.agentServiceName`) | `:8443`, as the manager | `:8081` |
| `markers` (`cmd/markers`) | `markers` | `:8080`, plain http (`--metrics-bind-address`), with its probes on the same port | `:8080` |
| transcode pool and graft pods (`cmd/transcode`) | `transcode` | none: the manager records the transcode series from the records it incorporates | none (Jobs) |
| `ui` (`cmd/ui`) | `ui` | `:8081`, plain http (`--metrics-bind-address`), apart from its pages' address | on its pages' address, `:8080` |

The chart's (`metrics.serviceMonitor.enabled`) and `config/prometheus`'s ServiceMonitors
scrape the manager, the six agent Deployments, markers and the ui; nothing scrapes the download
engines' pods yet. A scrape of `:8443` needs a bearer token whose
subject may `get /metrics` (`clustarr-metrics-reader`, see `config/prometheus/README.md`).

## Status: what is wired today

| Piece | Today |
|---|---|
| Structured logging, `--log-*` flags, logger in context | **Wired** in every binary (the [Logging](#logging) section): one JSON record shape, a subsystem on every line, levels from the mounted `logging.yaml` without a restart; controller-runtime, client-go, nats.go, anacrolix, FFmpeg and ONNX Runtime are bridged onto the same stream. |
| `/metrics` and the catalogue below | **Wired.** `pkg/obs/metrics.Register` runs once per process. A few series are registered and never recorded yet; the catalogue says which. |
| `TracerProvider`, OTLP exporter, `--tracing-*` flags | **Wired** in every binary, one provider and one `service.name` per process. |
| Spans | **Wired.** 241 production `tracing.Start` call sites: every reconciler (the remediation loop's file and item keys as `remediation.Reconcile`, each planner's gather and plan as `remediation.<planner>.<phase>`), every work handler, every outbound provider and indexer call. FFmpeg runs in-process (ADR-0017), inside its handler's span. |
| Trace propagation across the bus (`Clustarr-Trace`) | **Wired.** Every binary builds its bus with `obs.BusHooks()` (`busconn.Connect(..., busconn.WithHooks(obs.BusHooks()))`; markers and transcode with the same `tracing.Inject`/`Extract` pair), so a trace crosses every publish, receive and both RPC legs. |
| `/healthz`, `/readyz` | **Wired** per process (below). |
| Alerts | **Shipped** (`config/prometheus/prometheusrule.yaml`, chart `metrics.prometheusRule.enabled`): `ClustarrNATSSlowConsumer` (ADR-0020 §3), `ClustarrLibraryCacheFollowerBehind` (ADR-0025 batch, H2), `ClustarrLibraryRelayBehind` and `ClustarrLibraryNotifyQueueBacklog` (the library relay, 2026-12-03). Every other query below is a suggestion. |

## Metric catalogue

Every series below except the eleven marked otherwise is registered by
`pkg/obs/metrics.Register`, called once per process against controller-runtime's registry --
one place the catalogue is defined, one place a cardinality regression is caught
(`pkg/obs/metrics/metrics_test.go` fails the build if a label named `title`, `path`, `file`,
`release`, `name`, `url` or `query` is ever added: those are unbounded by library size or by
request content, and a series per movie title is how a `/metrics` endpoint takes down its own
pod). The tables below are the catalogue's record, held to the collectors by the same file's
`TestCatalogueMatchesTheObservabilityDoc` (2026-11-10): a registered series without a row, a
row without a series, or a row listing other labels than the collector declares fails the
build. Each process exposes the whole catalogue; the "Recorded by" column says which process
moves a series.

Every name carries the `clustarr_` prefix and Prometheus's base units (bytes, seconds);
counters end in `_total`.

### Downloads, imports, indexers and search

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_download_bytes_total` | counter | `protocol`, `client` | usenet and direct engines (with each engine record) | Rate collapsing toward zero while transfers stay active means they stalled without failing. | `sum by (protocol) (rate(clustarr_download_bytes_total[5m]))` |
| `clustarr_download_speed_bytes_per_second` | gauge | `protocol`, `client` | usenet and direct engines (with each engine record) | A sustained drop below a client's usual speed points at throttling or a saturated engine pod. | `avg by (client) (clustarr_download_speed_bytes_per_second)` |
| `clustarr_downloads_active` | gauge | `protocol`, `client` | every engine (with each engine record) | Approaching ~500 torrents per pod means the torrent engine needs another replica. | `sum by (protocol) (clustarr_downloads_active)` |
| `clustarr_download_duration_seconds` | histogram | `protocol`, `outcome` | registered, not recorded yet | A rising p95 usually means grabs are stuck, not slow. | `histogram_quantile(0.95, sum by (le, protocol) (rate(clustarr_download_duration_seconds_bucket[15m])))` |
| `clustarr_downloads_completed_total` | counter | `protocol`, `outcome` | registered, not recorded yet | A rising `failed` share signals a bad indexer, a blocked client or a release that never had seeders. | `sum(rate(clustarr_downloads_completed_total{outcome="failed"}[15m])) / sum(rate(clustarr_downloads_completed_total[15m]))` |
| `clustarr_usenet_connections_held` | gauge | `client`, `engine` | usenet engine (with each engine record) | The provider connections an engine's transfers hold in the shared ledger. Their sum across a pool's engines staying under the pool's `connections` while downloads wait means the engines are bound by bandwidth or disk, not by the provider. | `sum by (client) (clustarr_usenet_connections_held)` |
| `clustarr_usenet_engine_budget_bits_per_second` | gauge | `client`, `engine` | usenet engine (when its budget changes) | The rate an engine holds itself to under `spec.usenet.bandwidth`; 0 means it has no budget. Speed far under the budget on a busy engine means something else is the limit. | `clustarr_download_speed_bytes_per_second * 8 / on (client) group_left sum by (client) (clustarr_usenet_engine_budget_bits_per_second)` |
| `clustarr_engine_commands_total` | counter | `desired` (`present`, `absent`, `resync`), `outcome` (`published`, `republished`, `error`) | manager (downloads stage, ADR-0019) | `error` rising means engine commands are not reaching `CLUSTARR_WORK_ENGINE`; `republished` rising means an engine is not answering its commands. | `sum by (desired, outcome) (rate(clustarr_engine_commands_total[15m]))` |
| `clustarr_engine_command_adoptions_total` | counter | (none) | manager (downloads stage) | Download entries commanded before their command hash was recorded (set 17), taken as issued with their current desired state, each once a process. TRANSITIONAL: it stops rising once no such entry is live. | `increase(clustarr_engine_command_adoptions_total[1d])` |
| `clustarr_engine_commands_unhashed` | gauge | (none) | manager (downloads stage) | Live entries adopted without a recorded command hash that still carry none; at zero at every start, the adoption path in the lifecycle can come out. | `max(clustarr_engine_commands_unhashed)` |
| `clustarr_blocklist_calls_total` | counter | `op` (`block`, `unblock`), `outcome` (`applied`, `stale`, `error`) | manager | The release index's blocklist (ADR-0019): `error` means `clustarr.rpc.index.blocklist` failed and the block is retried; `stale` is a superseded call. | `sum by (op, outcome) (increase(clustarr_blocklist_calls_total[1d]))` |
| `clustarr_import_files_total` | counter | `kind`, `mode`, `outcome` | agent `import` | A shift from `mode="hardlink"` to `mode="copy"` means a RootFolder now lives on another filesystem than the download directory: every import got slower and doubled disk use. | `sum by (mode) (rate(clustarr_import_files_total[1h]))` |
| `clustarr_import_unmatched_total` | counter | `kind`, `reason` | manager (scan applier), agent `import` (rescan) | Any sustained rate is the manual-work signal: the scanner refuses to guess, so someone has to look at `LibraryScan.status.unmatched`. | `sum by (reason) (increase(clustarr_import_unmatched_total[1d]))` |
| `clustarr_intake_scan_total` | counter | `kind` (`present`, `missing`, `unmatched`, `orphanPart`), `outcome` (`applied`, `retried`, `discarded`, `unapplied`) | manager (scan intake) | What library scans observed and what the manager wrote of it; `discarded` rising means scan observations are malformed or stale. | `sum by (kind, outcome) (increase(clustarr_intake_scan_total[1d]))` |
| `clustarr_intake_candidates_total` | counter | `outcome` (`incorporated`, `pended`, `refused`, `timedOut`) | manager (candidate intake) | Grab candidates from the RSS matcher and interactive picks, by what their owner decided; `timedOut` means no owner pass settled one inside the 60 s budget. | `sum by (outcome) (rate(clustarr_intake_candidates_total[1h]))` |
| `clustarr_indexer_query_duration_seconds` | histogram | `indexer`, `function` | agent `index`; the manager's Indexer controller for caps probes and logins | An indexer's p95 climbing toward its `spec.timeout` means its queries are about to time out. A search's and an RSS page's time starts when the query is sent: its wait for its turn is the next row (since 2026-11-10; before, the two were one number). | `histogram_quantile(0.95, sum by (le, indexer) (rate(clustarr_indexer_query_duration_seconds_bucket[15m])))` |
| `clustarr_indexer_query_wait_seconds` | histogram | `indexer`, `function` | agent `index` | How long a search's query or an RSS page waited before it was sent: for its client, its place in the query window and its turn on the indexer's `spec.requestDelay`. A wait climbing toward the 43 s search budget while the duration stays flat is searches queueing in clustarr (the catalog agent's `--live-searches`), not a slow indexer; a query whose turn never came is a `paced` skip, observed at the time it gave up. | `histogram_quantile(0.95, sum by (le, indexer) (rate(clustarr_indexer_query_wait_seconds_bucket[15m])))` |
| `clustarr_indexer_queries_total` | counter | `indexer`, `outcome` | agent `index`; the manager's Indexer controller for caps probes and logins | A spike in `error` or `rate_limited` for one indexer usually means an expired session cookie or a ban. | `sum by (outcome) (rate(clustarr_indexer_queries_total{indexer="myindexer"}[15m]))` |
| `clustarr_indexer_releases_returned` | histogram | `indexer` | agent `index` | A drop toward zero for one indexer while others stay normal means it is dead, mis-categorised or logged out. | `histogram_quantile(0.5, sum by (le, indexer) (rate(clustarr_indexer_releases_returned_bucket[1h])))` |
| `clustarr_indexer_releases_dropped_total` | counter | `indexer` | agent `index` | An RSS poll drops rows the release index would refuse rather than losing the page: a sustained rate means a feed sends titles that normalise to nothing or items with no GUID. | `sum by (indexer) (rate(clustarr_indexer_releases_dropped_total[1h]))` |
| `clustarr_search_decisions_total` | counter | `kind`, `decision`, `reason` | manager (grab stage), agents `catalog` (search) and `events` (RSS matcher) | The top support question: break `decision="reject"` down by `reason` to see why nothing grabs. Under `reason="grabplan"` the grab planner's verdicts include `overlapsLive` (a release covering an episode a live grab already covers), `seasonNotAired` and `tooManyEpisodes` (Wave S). | `topk(5, sum by (reason) (increase(clustarr_search_decisions_total{decision="reject"}[1d])))` |
| `clustarr_release_parses_total` | counter | `result` | every process that parses release titles (manager, agents `catalog`, `events`, `index`, `import`) | Each `release.Parse` by how it was answered: `cached` (the parse cache, owner 2026-12-02), `parsed`, `parsed_after_timeout` (a read retried after regexp2's 50 ms wall-clock budget ran out) or `timeout` (every try ran out; not cached). `cached` over the whole is the cache's hit ratio; the timeouts are what a CPU limit costs a process. | `sum by (pod, result) (rate(clustarr_release_parses_total[5m]))` |
| `clustarr_season_searches_total` | counter | `trigger` (`series`, `season`, `interactive`), `outcome` (`answered`, `skipped`, `failed`, `timedOut`, `paced`, `canceled`) | manager | A person's series and season searches (Wave S), once per season reaching a final phase. A rising `timedOut` or `failed` share means season tasks are not answered; `paced` means every indexer was at its pace both times. | `sum by (trigger, outcome) (increase(clustarr_season_searches_total[1d]))` |
| `clustarr_search_results_total` | counter | `band` (`approved`, `rejected`, `otherTitles`) | manager (Search controller) | Interactive answers' results by band (Wave S). An `otherTitles` share near one means text queries reach mostly noise. | `sum by (band) (increase(clustarr_search_results_total[1d]))` |
| `clustarr_metadata_cache_hits_total` | counter | `tier`, `outcome` | agent `metadata` | Whether the gateway spares the upstream providers; a hit ratio falling toward zero means the TTL or refresh heuristic is wrong. | `sum by (tier) (rate(clustarr_metadata_cache_hits_total{outcome="hit"}[1h])) / sum by (tier) (rate(clustarr_metadata_cache_hits_total[1h]))` |
| `clustarr_metadata_lookups_total` | counter | `verb` (`lookup`, `search`, `resolve`), `kind`, `outcome` (`answered`, `cached`, `unanswered`, `failed`) | agent `metadata` | Every request the gateway answers, by how it ended: a provider answered, the gateway's cache did (`cached`), nobody did -- its own limiter refused the call or a provider throttled it, Busy to the caller (`unanswered`) -- or it failed. An unanswered lookup changes nothing its caller stores and is not counted toward an item's failures in a row, so a provider that throttles for days leaves listings quietly stale and shows only here: `ClustarrMetadataLookupsUnanswered` fires when a kind's lookups have been unanswered for six hours with none answered by a provider (the architect, 2026-12-02). | `sum by (kind, outcome) (increase(clustarr_metadata_lookups_total{verb="lookup"}[6h]))` |
| `clustarr_metadata_artist_batches_total` | counter | `outcome` (`complete`, `partial`, `failed`) | agent `metadata` | The gateway's artist batches: one browse of every release an artist is credited on, which fills the track listing of each of its Albums (`app/catalog/metadata` Listings, 2026-12-03). An Album lookup that names its artist and finds no listing queues the artist's batch and is answered Busy until it has run. `complete`: the listings were cached. `partial`: the browse was cut short at its page bound, nothing was cached, and the artist's Albums are fetched one release group at a time. `failed`: the artist is batched again after 15 minutes, its Albums fetched alone meanwhile. | `sum by (outcome) (increase(clustarr_metadata_artist_batches_total[1d]))` |
| `clustarr_listing_refresh_kept_total` | counter | `kind` (`Artist`, `Author`, `Series`, `Comic`, `Album`), `reason` (`NoAgent`, `AgentBusy`, `RPCTimeout`, `RPCError`) | manager (leader) | Passes that kept an item's synced listing over a lookup that did not succeed (`rollup.KeptOverFailure`): nobody answered, or a refresh of a listing already synced failed for the first or second time in a row. Nothing is written on the item for one, so this is where a failing refresh shows before its third failure reports; a pass inside a hold repeats its failure and counts again. | `sum by (kind, reason) (increase(clustarr_listing_refresh_kept_total[1h]))` |
| `clustarr_backlog_searches_total` | counter | `reason` (`missing`, `cutoffUnmet`), `unit` (`item`, `season`) | manager's leader (BacklogSearch) | Backlog searches granted, by queue and unit (`docs/superpowers/specs/2026-11-10-backlog-search-design.md`): a rate at the queues' `hourlyLimit` means the backlog is still being worked through; zero while `clustarr_backlog_items{state="due"}` is above zero means the cycle is not running. | `sum by (reason, unit) (increase(clustarr_backlog_searches_total[1d]))` |
| `clustarr_backlog_items` | gauge | `reason` (`missing`, `cutoffUnmet`), `state` (`candidate`, `due`) | manager's leader | The backlog as the last cycle found it: `candidate` is wanted and searched before, `due` past the queue's cooldown. Not by namespace (unbounded); with several BacklogSearches it is the last one to cycle, and each one's status is the per-namespace view. | `max by (reason, state) (clustarr_backlog_items)` |
| `clustarr_donor_budget_total` | counter | `outcome` (`taken`, `refused`) | manager's leader (the search stage) | The first-time live donor budget (ADR-0025 batch, C6: a token bucket, 20 a 12 h a namespace): `taken` counts the first live donor searches it let go, `refused` the passes it turned away for want of a token. A refused search is due at the next token, so the waiting pool re-plans at each one: `refused` per `taken` is that pool's size. Above about 10 a token, the bucket would keep the waiting keys and wake one a token (the architect, on C6). Not by namespace (unbounded). | `sum by (outcome) (increase(clustarr_donor_budget_total[1d]))` |
| `clustarr_plex_library_queue_depth` | gauge | none | manager's leader (the Plex poster) | Refs waiting for the Plex poster's one worker. It replaces `workqueue_depth{controller="plexlibrary"}` (2026-12-08): the poster's queue is unnamed so client-go keeps no per-ref timing maps, which grew with the deepest backlog and were never released. A pass whose objects are unchanged since the last good post is not queued, so a start's flood of passes shows only the first sight of each key. |
| `clustarr_plex_library_posts_total` | counter | `scope` (`file`, `delete`, `item`, `sync`), `outcome` (`ok`, `rejected`, `notTaken`, `unauthorized`, `error`) | manager's leader (the Plex poster) | Posts to cluster-plex's library routes (ADR-0027), made as the loop's passes over a MediaFile, Movie, Series or Episode end and what Plex is told of it moved. `rejected` is a document Plex will never apply as it is, most often a file no Plex library covers; `notTaken` is cluster-plex not on `source: push`, or a sync refused as removing too much; `error` is cluster-plex not answering, after which posting pauses (5 s to 5 min). `file` far above the files that changed means a document that is not stable; `sync` counts whole-library comparisons, asked for by a Plex library scan. |

### The remediation loop, records and probes (ADR-0016)

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_remediation_passes_total` | counter | `kind`, `outcome`, `trigger` | manager | The loop's passes. `applied` is a pass that changed something -- a file's status apply, or an item pass whose apply, set or effect wrote; `noop` an item pass whose catalog apply was sent and that changed nothing (the store wrote none of it: a key whose apply memo was empty, as the 5,300 never-passed Episodes of talos rev 344's start were; the architect, 2026-12-02); `unchanged` should dominate a quiet library (a file pass that renders what is stored, or an item pass whose catalog apply was kept back because the item is as that same apply left it); `conflict` or `stale` rising means another writer or a lagging cache; `paced` rising after a profile or ProbeVersion change is the bulk-write limiter doing its job; `error` is a transient fault that wrote nothing. | `sum by (outcome) (rate(clustarr_remediation_passes_total[5m]))` `trigger` is the first thing that asked for the pass since the key's last one began: a source's name as the loop registers it (`S1` a file's own change, `S1/items` an item woken by its file, `own/<Kind>` an item kind's own watch of that kind, `S16/clustarr-probes` and the other records wakers, the books' channels), with `@start` for an add made from the cache's initial list; `owed` for a key a start queued because something that cannot be replayed had asked for it and the last manager stopped before its pass; `reckon` for a key a start queued because its reckoning named it for a row or a bucket entry written while no manager ran; or `timer` (the queue fired a delayed add: a planner's due time, an idle item's wake), `retry` (the pass before asked to run again soon) or `error`. `sum by (trigger)` over a settled window is what the loop spends its passes on; `unchanged` under a source that is not `timer` is a wake that had nothing to do. |
| `clustarr_remediation_wakes_total` | counter | `kind`, `trigger` | manager | Every request for a pass, by the same triggers. Several are answered by one pass, so over `clustarr_remediation_passes_total` it is how much a source's requests coalesce; a delayed add is counted here under its source and passes as `timer`. |
| `clustarr_remediation_answer_checks_total` | counter | `bucket`, `result` | manager | Live answers from a file record bucket the loop checked were taken in: `taken` within five minutes, `stalled` (first taken in by the check's own pass or later; each is logged with the key's passes since the answer, "a record answer was taken in only after it waited its check"), `idle` (nothing to take in). Any `stalled` is a lost or held wake (the stall detector of ADR-0025 set 18). Not armed while a start's shadow is open. |
| `clustarr_manager_start_settled_seconds` | gauge | none | manager | Seconds from the remediation loop's first pass in this process to the first five seconds with nothing queued and no pass running; 0 until then. What a start costs (ADR-0025's acceptance: within 60 s). Delayed wakes a start leaves behind are not part of it. |
| `clustarr_manager_start_settled_timestamp_seconds` | gauge | none | manager | When that settling happened, in Unix seconds; 0 until then. Less the time `clustarr_manager_leader` became 1 it is the start measured from taking the lease, the cache's sync included. |
| `clustarr_floor_held_keys` | gauge | `source` | manager | Holds that keys still have on an ordered source's floor (a library kind's versions, a record bucket's revisions): a key woken by an event holds the event's sequence until its pass ends. Near zero long after a start has settled; a value that stays up is a floor some key pins, so the next start replays from further back than what changed. |
| `clustarr_floor_lag` | gauge | `source` | manager | How far the source's floor is behind what the source has delivered, in versions or revisions. It follows the held keys back to zero. |
| `clustarr_start_shadow_keys` | gauge | `set` | manager | The shadow start's reckoning: how many keys a start that passed only what changed would have woken (`wake`), how many of them were owed (`owed`), and how many were due (`due`). `wake` over the library's keys is the fraction ADR-0025's restart line bounds at 1%. `unknown` is the library rows, and the custom resources that are keys, no pass was ever recorded for when the start began: the misses of a start are counted from the start that has it near zero. `fanout` is the custom resources changed or deleted while no manager ran whose replay reached more than 256 keys (a profile edited): with any, `wake` is the library and the start is counted out of those that show the cursors miss nothing. `behind` is the keys named by record buckets' wakers catching up from their floors, which join `wake` after it is first set. `inflight` is the keys with work in flight (ADR-0025 batch, D2: a transcode, subtitle fetch, graft, download, search or slot wait), part of `wake`. |
| `clustarr_start_shadow_paced_total` | counter | `kind`, `planner` | manager | Keys the start-up pass wrote for that the reckoning did not name, where all it wrote was a request through the record pacer (a probe's low lane, a markers request): the pacer is the leader's and starts empty, so a start hands every waiting key a slot at once. A start that left the key alone writes the same request at the key's stored due time. Not a miss. |
| `clustarr_start_shadow_live_total` | counter | `kind`, `source` | manager | Keys the start-up pass wrote for first, where all it moved was the block a leader-local ledger owns (S22/admission: `transcode`; ledger: the dispatch blocks), and that ledger's own wake named the key before the start settled. The ledger is rebuilt from status at every start and rewords that block itself. Not a miss; a miss of that shape no such wake followed is counted at the settle. |
| `clustarr_start_shadow_bucket_behind` | gauge | `bucket` | manager | Revisions between a record bucket's stored floor and its end when this manager's waker first opened its watch: what agents wrote to it while no manager ran, which the waker catches up on from the floor before any worker runs. `-1` is a bucket with no cursor of its own incarnation: the start is then not compared. |
| `clustarr_start_shadow_bucket_catchup` | gauge | `bucket`, `measure` | manager | What a record bucket's waker caught up on from its floor at this start: `entries` delivered and `seconds` taken, before any worker ran. A bucket keeps one revision a key, so the entries are at most the keys written since the floor. |
| `clustarr_start_shadow_bucket_trimmed_total` | counter | `bucket` | manager | Starts at which a bucket's oldest revision was past its stored floor: every entry it held then has been written again (and is delivered at its new revision) or is gone. An entry written and gone again while no manager ran is delivered by nothing; this counts the starts where that could have happened. |
| `clustarr_start_shadow_uncompared` | gauge | none | manager | Sources this start's reckoning could not answer for: a record bucket with no cursor of its incarnation or whose catch-up was cut short, the custom resources before a start has recorded them, a library kind with no cursor. The start is compared for the rest; only a start with 0 here, and no fan-out, counts among those that show the cursors miss nothing. The log line "the shadow start is over" names them. |
| `clustarr_start_shadow_missed_total` | counter | `kind`, `planner` | manager | Keys the start-up pass wrote for (a status apply that moved the version, or an effect) whose every trigger was the start's, that the reckoning did not name and that were not due: wakes a resumable start would lose. `planner` is what wrote (`status`, `item`, a field manager, a stage or planner). Must be zero over the starts the flip waits on; the first hundred of a start are logged with their keys. |
| `clustarr_start_shadow_overwoken_total` | counter | `kind` | manager | Keys the reckoning named whose first pass wrote nothing: what a resumable start would pass for nothing. |
| `clustarr_start_shadow_unknown_total` | counter | `kind` | manager | Would-be misses for keys no pass was ever recorded for: the first start of a build that records passes cannot tell a due key from a missed one. |
| `clustarr_progress_flushes_total` | counter | `result` | manager | Flushes of the remediation loop's progress writer (`library.progress`, `library.owed`, `library.cursor`), by result (`ok`, `error`). A flush is one transaction, at most one a second, and only when there is something to write. |
| `clustarr_progress_flush_rows_total` | counter | `rows` | manager | The rows those flushes carried, by what they are: `progress` (a pass's due time), `refs` (the keys an object's event woke), `owed`, `settled`, `forgotten`, `handled` (a custom resource's resourceVersion), `cursor` (a source's floor). `rows="progress"` over a start is one per pass. |
| `clustarr_progress_flush_seconds_total` | counter | none | manager | Seconds those flushes took; over `clustarr_progress_flushes_total` it is the mean flush. |
| `clustarr_item_applies_total` | counter | `kind`, `manager`, `result` | manager | An item pass's status applies, the catalog declaration and each other manager's set, by what became of each: `kept` (the pass remembered this declaration left the item as it is, nothing sent; catalog only), `unchanged` (sent, and the item stayed at the version it was applied on: the whole in-process or apiserver merge ran to change nothing), `written` (the version moved), `conflict`. After a manager start `unchanged` is the waste ADR-0025 removes: on talos 27,000 applies in a start changed about 170 library rows (2026-11-28). | `sum by (kind, result) (increase(clustarr_item_applies_total[30m]))` |
| `clustarr_item_apply_memory_reads_total` | counter | `manager`, `result` | manager | Questions put to the apply memory kept in the library store (`library.applied`), by where the answer came from: `memory` (held in this process), `store` (a row read by primary key), `none` (no row: never applied by a manager with the memory) and `error` (the store could not say; the apply is sent). A start asks the store once per item; `none` on every item is the first start after the memory was introduced or forgotten (the schemas, the store's write code or the apiserver's version moved). |
| `clustarr_item_apply_memory_read_seconds_total` | counter | `manager` | manager | Seconds spent on those reads of the store; over the `store`, `none` and `error` answers it is the mean read. The `manager` label of both is the name the memory is kept under: a field manager's (`catalog`) for its applies, `sync/children` for the containers' child fan-out memo, kept in the same table. |
| `go_sql_in_use_connections`, `go_sql_idle_connections`, `go_sql_open_connections`, `go_sql_max_open_connections`, `go_sql_wait_count_total`, `go_sql_wait_duration_seconds_total` (and the `closed_*` counters) | gauge / counter | `db_name="library"` | manager | The library store's connection pool as `database/sql` counts it (client_golang's DBStats collector, so not `clustarr_`-prefixed). `rate(go_sql_wait_duration_seconds_total)` above zero is callers queueing for a connection: the pool (`library.ManagerMaxConns`) is shared by the pass workers, the kinds' feeds, the collector and the apply memory, and a pass that waits for one reads as a slow store. |
| `clustarr_remediation_planner_failures_total` | counter | `planner`, `reason` | manager | `error` or `panic` for one planner sets its `<Planner>PlannerError` condition on the files it failed for; `transient` rising for every planner at once points at NATS, the apiserver or `/data`. | `sum by (planner, reason) (rate(clustarr_remediation_planner_failures_total[1h]))` |
| `clustarr_remediation_planner_seconds` | histogram | `planner`, `phase` | manager | A planner's `gather` p99 near its deadline (15 s probe, 30 s subtitles, 10 s the rest) means its reads are about to fail transiently. | `histogram_quantile(0.99, sum by (le, planner, phase) (rate(clustarr_remediation_planner_seconds_bucket[5m])))` |
| `clustarr_remediation_effects_total` | counter | `planner`, `effect`, `outcome` | manager | The records and tasks the loop owes after its status lands: `cas_miss` is another writer winning a record (the next pass decides again); `transient` a bus or KV fault; `error` or `panic` sets the planner's condition on the next pass. | `sum by (planner, effect, outcome) (rate(clustarr_remediation_effects_total[1h]))` |
| `clustarr_remediation_io_calls_total` | counter | `op`, `outcome` | manager | `/data` health seen from the manager: `timeout` is a slow or hung mount, `saturated` every I/O worker busy, `breaker_open` five timeouts in 30 s, after which `/data` calls fail fast for a minute. | `sum by (op, outcome) (rate(clustarr_remediation_io_calls_total[5m]))` |
| `clustarr_remediation_pass_seconds` | histogram | `kind`, `phase` (`total`, `stages`, `item`, `sets`, `effects`) | manager | Where a key kind's pass spends its time: `stages` is the planners, `item` the item stages, `sets` the status applies, `effects` the records and tasks after them. A Series `total` p99 near the workers' budget means the fan-out is the bottleneck (2026-11-03: it was, until `episodeSyncMemo`). | `histogram_quantile(0.99, sum by (le, kind, phase) (rate(clustarr_remediation_pass_seconds_bucket[15m])))` |
| `clustarr_remediation_effect_seconds` | histogram | `planner`, `effect` | manager | How long one item effect takes: an RPC, a `/data` removal or a publish runs inside the pass, so a slow effect holds a worker. | `histogram_quantile(0.95, sum by (le, planner, effect) (rate(clustarr_remediation_effect_seconds_bucket[15m])))` |
| `clustarr_remediation_pass_reads_total` | counter | `kind`, `result` (`read`, `memo`) | manager | A pass's Gets, by whether the row cache decoded the object or the pass's own memo answered a repeat read of it (`passReader`, 2026-11-03). A low `memo` share on a kind the planners read several times means the memo is not covering the pass. | `sum by (kind, result) (rate(clustarr_remediation_pass_reads_total[15m]))` |
| `clustarr_record_requests_total` | counter | `remediation`, `lane` | manager | What the loop asks its workers for. `remediation="probe",lane="high"` well above the import rate means files change under the library or renames are not recognised; `lane="low"` spikes once after a `mediainfo.ProbeVersion` raise. Requests far above incorporations for one remediation mean its workers are not answering. | `sum by (remediation, lane) (rate(clustarr_record_requests_total[1h]))` |
| `clustarr_record_incorporations_total` | counter | `remediation`, `state` | manager | A rising `state="failed"` share for one remediation names a worker that cannot do its job. | `sum by (remediation, state) (rate(clustarr_record_incorporations_total[1h]))` |
| `clustarr_record_timeouts_total` | counter | `remediation` | manager | Any sustained rate means that remediation's workers are missing or wedged: requests outlive their timeout and are asked again. | `sum by (remediation) (increase(clustarr_record_timeouts_total[1h])) > 0` |
| `clustarr_record_errors_total` | counter | `remediation`, `op` | manager | `op="decode"` means something other than the records protocol wrote a records bucket; `get` and `request` rising together point at NATS. | `sum by (remediation, op) (rate(clustarr_record_errors_total[15m])) > 0` |
| `clustarr_probe_duration_seconds` | histogram | `lane`, `outcome` (`probed`, `failed`, `transient`, `abandoned`, `superseded`) | agent `import` | `abandoned` above zero means a file wedges the in-process prober; `transient` rising with a stable library points at the mount. | `sum by (outcome) (rate(clustarr_probe_duration_seconds_count[15m]))` |
| `clustarr_ffgo_abandoned_calls` | gauge | -- | agents `import`, `caption`; markers | In-process FFmpeg calls that outlived their context and still run (`pkg/ffruntime`, registered by `pkg/ffruntime/ffmetrics`). At 4 (`ffruntime.MaxAbandoned`) the process reports itself wedged and its `ffgo` liveness check restarts it. | `max by (pod) (clustarr_ffgo_abandoned_calls) > 0` |
| `clustarr_ffgo_panics_total` | counter | -- | agents `import`, `caption`; markers | In-process FFmpeg calls that panicked (`ffruntime.Panics`, registered by `pkg/ffruntime/ffmetrics`). `ffruntime.Do` recovers each one and returns it as the call's error (`ffruntime.ErrPanicked`, a `*PanicError` naming the panicking function), so the file fails that one probe or extraction and the process carries on. Any increase is a bug in a binding: on 2026-11-11, before the recover existed, ffgo's 4 KiB tag-string bug killed the import agent at every delivery of the music scan. | `sum by (pod) (increase(clustarr_ffgo_panics_total[1h])) > 0` |

### Transcode and subtitles

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_transcode_jobs_active` | gauge | `tier` | manager (admission) | Files transcoding per class; sustained equality with the `--slots` budget means the queue needs more CPU or GPU slots, not patience. | `sum by (tier) (clustarr_transcode_jobs_active)` |
| `clustarr_transcode_duration_seconds` | histogram | `tier`, `resolution`, `outcome` | manager (the loop, from the worker's record) | A jump for a GPU class usually means encodes fell back to software -- check the speed ratio. | `histogram_quantile(0.95, sum by (le, tier, resolution) (rate(clustarr_transcode_duration_seconds_bucket[1h])))` |
| `clustarr_transcode_speed_ratio` | gauge | `tier` | manager | Below 1.0 on a GPU class means slower than real time: contention, thermal throttling or an unintended software path. | `avg by (tier) (clustarr_transcode_speed_ratio)` |
| `clustarr_transcode_size_ratio` | histogram | `tier`, `resolution` | manager | The point of the service: drift toward 1.0 means sources already HEVC or a quality set too conservatively. | `histogram_quantile(0.5, sum by (le, resolution) (rate(clustarr_transcode_size_ratio_bucket[1d])))` |
| `clustarr_transcode_backlog_files` | gauge | `profile` | manager (admission) | Eligible files beyond a profile's `--job-window` that admission holds in memory (`TranscodeProfile.status.waitingFiles`): a profile edit or a `standard.Version` raise makes it jump, and it should drain at the pace the slots allow. | `sum by (profile) (clustarr_transcode_backlog_files)` |
| `clustarr_transcode_ledger_corrections_total` | counter | -- | manager | A resync's quorum read corrected an admission ledger entry: an observation the ledger missed. Any sustained rate is a bug to report. | `increase(clustarr_transcode_ledger_corrections_total[1h])` |
| `clustarr_transcode_dispatches_total` | counter | `class`, `outcome` (`published`, `republished`, `unclaimed`, `withdrawn`, `lost`) | manager | `unclaimed` or `lost` rising means a pool is not pulling or its workers are dying. | `sum by (class, outcome) (rate(clustarr_transcode_dispatches_total[1h]))` |
| `clustarr_subtitle_fetches_total` | counter | `provider`, `language`, `outcome` | agent `caption` | A spike in `error` or `throttled` for one provider means its daily quota is gone or its API changed shape. | `sum by (provider, outcome) (rate(clustarr_subtitle_fetches_total[1h]))` |
| `clustarr_provider_quota_remaining` | gauge | `provider` | manager (SubtitleProvider controller) | The useful alert fires here, before fetches start failing. | `min by (provider) (clustarr_provider_quota_remaining)` |
| `clustarr_model_requests_total` | counter | `outcome` (`ok`, `refused`, `busy`, `gone`, `failed`) | model (a Model's engine pod) | The requests the engine answered: chat completions, or for an embedding model requests for vectors. `refused` is a request it could not answer as asked (a 400: no messages, a tool it was not given, a prompt longer than a slot's context; for vectors, tokens in place of text, or a text longer than the model's context), `busy` more waiting than it holds or the pod stopping (a 503 with `Retry-After`), `gone` a caller that left before its answer, `failed` the engine itself (a 500: a decode llama.cpp refused, a template that raised). A run of `failed` is the pod to look at; a run of `refused` is the caller. | `sum by (outcome) (rate(clustarr_model_requests_total[1h]))` |
| `clustarr_model_tokens_total` | counter | `kind` (`prompt`, `cached`, `completion`) | model | The tokens of answered requests: `prompt` decoded for the request, `cached` the part of its prompt a slot already held from an earlier request and did not decode again, `completion` written. An embedding model's are all `prompt`. `cached` near zero under a caller that repeats its system prompt and tools is a slot that is not being reused: more callers than `spec.slots`, or a prompt whose start changes each time. | `sum(rate(clustarr_model_tokens_total{kind="cached"}[1h])) / sum(rate(clustarr_model_tokens_total{kind=~"prompt\|cached"}[1h]))` |
| `clustarr_model_request_seconds` | histogram | `phase` (`queued`, `prompt`, `answer`) | model | Where an answered request's time went: `queued` waiting for a slot, `prompt` decoding what of the prompt no slot held, `answer` writing it. An embedding model's request is `queued` and `prompt` only. Long `queued` is too few slots for the callers; long `prompt` with little `cached` is the line above. | `histogram_quantile(0.9, sum by (le, phase) (rate(clustarr_model_request_seconds_bucket[1h])))` |
| `clustarr_model_phase` | gauge | `model`, `phase` (`Asleep`, `Waking`, `Ready`, `Failed`) | manager | 1 for the phase a served Model is in, 0 for the others. How long one was awake is `sum_over_time` of the `Ready` series. |
| `clustarr_model_holds` | gauge | `model` | manager | Callers that need the Model now (`pkg/inference/hold`). |
| `clustarr_model_wakes_total` | counter | `model`, `reason` (`hold`, `foreseen`, `mode`) | manager | Times a sleeping Model was woken: `hold` for a caller, `foreseen` ahead of one, `mode` because it was set to stay awake. |
| `clustarr_model_wake_seconds` | histogram | `model` | manager | Seconds from a wake to a Model that answers. |
| `clustarr_recommend_feed_reads_total` | counter | `outcome` (`quiet`, `changed`, `repaired`, `failed`) | manager (recommender feed) | The feed's reads of Plex's activity from cluster-plex, every 30 s: `quiet` is nothing past the cursor, `changed` rebuilt the signals record of each person the page named, `repaired` rebuilt everyone's (at start and every six hours). A run of `failed` is cluster-plex unreachable or refusing the token; the cursor holds and nothing is lost. | `sum by (outcome) (rate(clustarr_recommend_feed_reads_total[1h]))` |
| `clustarr_recommend_signal_events_total` | counter | `what` (`played`, `finished`, `rated`, `unrated`, `marked`, `stopped`, `cleared`, `arrived`, `wanted`) | manager (recommender feed) | What the feed found people did, as the difference between a person's signals record and its rebuild, and `arrived`: a new season of a series they had watched through, which only the six-hourly repair finds. `wanted` is a title newly on a person's Plex watchlist (the import lists' stored items). Each one is a note to the due pass, so this is the rate that makes turns. | `sum by (what) (increase(clustarr_recommend_signal_events_total[1d]))` |
| `clustarr_recommend_passes_total` | counter | `outcome` | manager (recommendation pass) | The passes (every `agents.recommend.every`) that write each managed person's history, for the `llm` import lists, from the signals records; `ok` or `failed`. | `increase(clustarr_recommend_passes_total{outcome="failed"}[1d]) > 0` |
| `clustarr_recommend_catalog_titles` | gauge | `kind` (`movie`, `series`) | manager (recommender catalog) | The titles the catalog pass last wrote to the recommend catalog: the library's and the lists' candidates the agent scores. A drop to zero is a pass that read an empty library. | `sum by (kind) (clustarr_recommend_catalog_titles)` |
| `clustarr_recommend_due_total` | counter | `kind` (`update`, `rebuild`, `settle`, `packet`, `skipped`) | manager (recommender due pass) | The tasks the manager published for people: a turn with the model (`update` after what someone did, or a week on when only titles arrived; `rebuild` when a shelf is new, its declaration changed, the person's declared profile changed, or a week on when the person's signals changed) and `settle`, the near rows and the wants made without the model (after what someone did, at each week's look and with each rebuild). `skipped` is a weekly mark at which no turn was published: neither the person's signals nor the server's titles had changed. | `sum by (kind) (increase(clustarr_recommend_due_total[1d]))` |
| `clustarr_recommend_turns_total` | counter | `kind` (`update`, `rebuild`), `outcome` (`done`, `fallback`, `thin`, `partial`, `failed`) | agent `recommend` | A person's turns: `done` is every shelf answered by the model, `thin` a person with fewer than five titles of evidence (a title only on their watchlist is not one), whose shelves are the window in its order, holding only titles with a reason in the person, with no request made to the model, `fallback` a shelf topped up in score order because the model could not answer on the last delivery, `partial` some shelves made and some not, `failed` none (retried). Rising `fallback` or `failed` is the model server down or refusing. | `sum by (outcome) (rate(clustarr_recommend_turns_total[1d]))` |
| `clustarr_recommend_ask_seconds` | histogram | `ask` (`near`, `top`, `far`, `packet`) | agent `recommend` | How long one ask of a turn took, the model's tool calls and a model load included. | `histogram_quantile(0.9, sum by (le, ask) (rate(clustarr_recommend_ask_seconds_bucket[1d])))` |
| `clustarr_recommend_tool_calls_total` | counter | `tool`, `outcome` (`ok`, `cached`, `refused`, `error`) | agent `recommend` | The model's calls of the media server's tools: `cached` is a repeat answered from the turn's memory, `refused` a call past the ask's budget. A tool that is mostly `error` is broken; mostly `refused` is a model that loops. | `sum by (tool, outcome) (rate(clustarr_recommend_tool_calls_total[1d]))` |
| `clustarr_recommend_tokens_total` | counter | `direction` (`prompt`, `completion`) | agent `recommend` | Tokens the model read and wrote, as the server counted them. | `sum by (direction) (increase(clustarr_recommend_tokens_total[1d]))` |
| `clustarr_recommend_picks_total` | counter | `source` | agent `recommend` | The picks a turn kept after verification, by where the model first saw the title: `window` (the candidates it was handed) or the tool that showed it; `far` is a complement the far ask chose from the candidates it was shown; `fill` is a place the model left open, filled from the window with no model. All `window` means the tools add nothing; mostly `fill` means the model names too few. | `sum by (source) (increase(clustarr_recommend_picks_total[7d]))` |
| `clustarr_recommend_picks_watched_total` | counter | `row` (`top`, `next`, `panel`, `far`), `source` (`join`, `declared`, `arrivals`, `popular`, `turn`, `none`) | agent `recommend` (turns and the settler) | Titles that stood on a person's row and were found watched (played, finished or marked) and taken off it. With `clustarr_recommend_picks_ignored_total` it says whether picks get watched: the share watched of what left. `source` is who chose the pick: the person's list, ordered by the trained model's `join`, their `declared` likes, new `arrivals` or the `popular`; `turn` the language model's turn, with no list ordering it (a collection with a prompt, a library whose list was made with no model, a row for several people, `far`); `none` a pick written before there were lists. | `sum by (row, source) (increase(clustarr_recommend_picks_watched_total[7d]))` |
| `clustarr_recommend_picks_ignored_total` | counter | `row` (`top`, `next`, `panel`, `far`), `source` (`join`, `declared`, `arrivals`, `popular`, `turn`, `none`) | agent `recommend` | Picks that stood on a row for six weeks while the person finished eight other things and left it as ignored (passed over). `source` as on the watched counter. | `sum by (row, source) (increase(clustarr_recommend_picks_ignored_total[7d]))` |
| `clustarr_recommend_trains_total` | counter | `outcome` (`done`, `refused`, `failed`) | agent `recommend` | Trainings of a library's recommendation model. `refused` is a model whose join was not above popularity's nDCG@10 at five titles on held-out public people, or one nobody could be measured on: the model that stood stays. `failed` is retried, then dead-lettered. | `sum by (outcome) (increase(clustarr_recommend_trains_total[7d]))` |
| `clustarr_recommend_train_seconds` | histogram | `stage` (`catalog`, `walk`, `ease`, `content`, `measure`, `write`, `leads`) | agent `recommend` | How long each stage of a training took; `catalog` includes the pass over the ratings that finds the best-liked titles the server lacks, and a library with no dataset has `catalog`, `content` and `write` alone. `leads` is a film library's second solve, after its model is published. | `histogram_quantile(0.9, sum by (le, stage) (rate(clustarr_recommend_train_seconds_bucket[7d])))` |
| `clustarr_recommend_model_titles` | gauge | `kind` (`movie`, `series`) | agent `recommend` | Titles in the last model published of a kind. | `clustarr_recommend_model_titles` |
| `clustarr_recommend_leads` | gauge | `kind` (`movie`) | agent `recommend` | Titles in the last leads file published: the best-liked films the library lacks, from which wants are found by what the household's likes resemble in public taste. A series or anime library has none. | `clustarr_recommend_leads` |
| `clustarr_recommend_lead_failures_total` | counter | `kind` (`movie`) | agent `recommend` | Trainings that published a model and no leads file. The manager trains the library again after its floor of a day; until then wants come from the lists alone. | `increase(clustarr_recommend_lead_failures_total[7d]) > 0` |
| `clustarr_recommend_wants_total` | counter | `source` (`crowd`, `lists`) | agent `recommend` (the list task) | Titles newly put on a person's wants, by what found them: `crowd` a film of the leads file, `lists` a catalog title with no file or one the provider lists beside what they watched. | `sum by (source) (increase(clustarr_recommend_wants_total[7d]))` |
| `clustarr_recommend_model_quality` | gauge | `model` (`popularity`, `ease`, `walk`, `crowd`, `join`), `fold` (`3`, `5`, `10`, `80pct`), `measure` (`ndcg`, `recall`) | agent `recommend` | The last training's numbers on held-out public people, published or refused. | `clustarr_recommend_model_quality{fold="5",measure="ndcg"}` |
| `clustarr_recommend_embeds_total` | counter | `outcome` (`done`, `failed`, `facts`) | agent `recommend` | The `cards` content encoder. `done` and `failed` count cards asked of the embeddings endpoint that got a vector or none (the endpoint down, or a card its context does not take after three cuts); `facts` counts trainings whose content table was made by the `facts` encoder instead. `facts` rising is the endpoint down or not set on the agent; the next due training tries again. | `sum by (outcome) (increase(clustarr_recommend_embeds_total[7d]))` |
| `clustarr_recommend_searches_total` | counter | `by` (`both`, `words`, `failed`) | agent `recommend` | The library search's descriptions (`--content-search`). `both` was answered by shared words and the embedding model together, `words` by words alone: the search was under three words, the model is not set, or it did not answer in time. `failed` had no index yet. No text of a search is recorded anywhere. | `sum by (by) (increase(clustarr_recommend_searches_total[1d]))` |
| `clustarr_recommend_embed_seconds` | histogram | | agent `recommend` | How long one request to the embeddings endpoint took, sixteen cards or fewer; the waits for a loading model are between requests and not in it. | `histogram_quantile(0.9, sum by (le) (rate(clustarr_recommend_embed_seconds_bucket[7d])))` |
| `clustarr_recommend_list_seconds` | histogram | | agent `recommend` (the list task) | How long one person's list for one library took to build and put: what a play costs before their collections can change. The first one after a model swap or a catalog change includes reading the library's titles. | `histogram_quantile(0.9, sum by (le) (rate(clustarr_recommend_list_seconds_bucket[1d])))` |
| `clustarr_recommend_packet_moves` | histogram | | agent `recommend` (the packet's turn) | How many places each title of a packet's head stood from where the engine had it, in each answer of the model's: 0 for one left where it was, at most 8; a dropped title is not counted. | `sum by (le) (rate(clustarr_recommend_packet_moves_bucket[7d]))` |
| `clustarr_segments_analyzed_total` | counter | `result`, `source` | markers (its own registry) | Files analyzed, by result and the source of their strongest segment. | `sum by (result) (increase(clustarr_segments_analyzed_total[1d]))` |
| `clustarr_segments_stage_seconds` | histogram | `stage` | markers | Which analysis stage is slow. | `histogram_quantile(0.95, sum by (le, stage) (rate(clustarr_segments_stage_seconds_bucket[1h])))` |
| `clustarr_segments_dnn_available` | gauge | -- | markers | 0 means the text detector did not load on ONNX Runtime, so weak segments get no OCR pass. | `min(clustarr_segments_dnn_available) == 0` |

### Work queues, the bus and autoscaling

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_work_queue_pending` | gauge | `stream`, `consumer` | manager's leader, every 30 s | A durable's lag (`NumPending + NumAckPending`). It is produced by the manager, and `clustarr_consumer_lag` (the same reading, served to the HPAs by the External Metrics API, `docs/autoscaling.md`) is the autoscaling input. Sustained growth means consumers fall behind producers. | `sum by (consumer) (clustarr_work_queue_pending)` |
| `clustarr_consumer_pending` | gauge | `stream`, `consumer` | manager's leader | Messages matching a durable's filters not yet delivered. | `clustarr_consumer_pending{consumer="import-fileimport"}` |
| `clustarr_consumer_ack_pending` | gauge | `stream`, `consumer` | manager's leader | Delivered and unsettled: in a handler, waiting out a delayed nak, or lapsed. Equal to `clustarr_consumer_max_ack_pending` with waiting pulls means the durable is stalled behind long delayed naks. | `clustarr_consumer_ack_pending >= clustarr_consumer_max_ack_pending` |
| `clustarr_consumer_waiting` | gauge | `stream`, `consumer` | manager's leader | Open pull requests: idle capacity, never part of the lag. | `sum by (consumer) (clustarr_consumer_waiting)` |
| `clustarr_consumer_max_ack_pending` | gauge | `stream`, `consumer` | manager's leader | A durable's cap on unsettled deliveries across every process (the topology's, which only the manager writes). | `clustarr_consumer_max_ack_pending` |
| `clustarr_stream_fill_ratio` | gauge | `stream` | manager's leader, from `STREAM.INFO` | Stored bytes over `MaxBytes`. A single-node memory stream is discard-old, so at 1 it drops its oldest messages, which lag cannot show. Alert at 0.8. | `max by (stream) (clustarr_stream_fill_ratio) > 0.8` |
| `clustarr_work_handled_total` | counter | `consumer`, `outcome` | agent `catalog`, for `catalog-artwork-render` only | A rising `outcome="discard"` rate is the dead-letter signal for overlay renders. For dispatched tasks the signal is `clustarr_task_events_total{kind="term"}` and the DLQ projector's `clustarr.io/dead-lettered` annotation. | `sum by (consumer) (rate(clustarr_work_handled_total{outcome="discard"}[15m]))` |
| `clustarr_work_duration_seconds` | histogram | `consumer` | agent `catalog`, for `catalog-artwork-render` only | A rising p99 for one consumer often correlates with AckWait redeliveries -- check `outcome="retry"`. | `histogram_quantile(0.99, sum by (le, consumer) (rate(clustarr_work_duration_seconds_bucket[15m])))` |
| `clustarr_bus_lapsed_handlers` | gauge | `durable` | the consuming process | Handlers past their delivery's deadline that still run, at most the subscription's slots. | `max by (pod, durable) (clustarr_bus_lapsed_handlers) > 0` |
| `clustarr_bus_saturated` | gauge | `durable` | the consuming process | 1 while lapsed handlers hold every slot: the subscription fetches nothing, and the `bus` liveness check fails once that outlasts the handler budget. | `max by (pod, durable) (clustarr_bus_saturated) == 1` |
| `clustarr_bus_muted_total` | counter | `durable`, `op` (`in_progress`, `nak`) | the consuming process | Settlements a lapsed delivery attempted and the bus muted, because the broker keys them by stream sequence and they would reach the redelivered copy. | `sum by (durable, op) (rate(clustarr_bus_muted_total[1h]))` |
| `clustarr_nats_async_errors_total` | counter | `kind` | every process with a bus | A NATS connection's asynchronous errors: `slow_consumer` (a responder, a KV watch or a fetch inbox dropped messages), permissions, disconnects. Any `slow_consumer` increase fires `ClustarrNATSSlowConsumer`. | `sum by (namespace, pod) (increase(clustarr_nats_async_errors_total{kind="slow_consumer"}[5m])) > 0` |
| `clustarr_nats_dropped_messages` | gauge | `subscription` | every process with a bus | Messages nats.go dropped from one core subscription's buffer, by its bounded name (an RPC verb or a subscribed pattern, never a message subject; ADR-0020 §3). Non-zero in steady state means the pending limits are too small or a callback does work it should hand off. | `max by (pod, subscription) (clustarr_nats_dropped_messages) > 0` |
| `clustarr_nats_leaders` | gauge | `server`, `kind` | manager (leader) | Replicated JetStream streams and durables each NATS server leads, as the leader balancer last sampled them every 5 minutes (`natsbus.Bus.BalanceLeaders`). | `sum by (server) (clustarr_nats_leaders)` |
| `clustarr_nats_leader_load_ratio` | gauge | `server` | manager (leader) | Each server's share of the measured JetStream work it leads: traffic (appends or deliveries per second, an hourly EWMA), stored bytes and assets, a third each. Even is 1/servers; the balancer stops moving within 0.05. | `max(clustarr_nats_leader_load_ratio) - min(clustarr_nats_leader_load_ratio) > 0.15` |
| `clustarr_nats_leader_moves_total` | counter | `kind`, `result` | manager (leader) | Leadership moves the balancer made, by kind (stream, consumer) and result: `moved`, `elsewhere` (another follower took it), `unconfirmed`, `refused`, `failed`. A pass runs at the manager's start and once a NATS restart's leader elections settle. | `increase(clustarr_nats_leader_moves_total{result!="moved"}[1h]) > 0` |
| `clustarr_dispatch_waiting` | gauge | `consumer` | manager's leader | Dispatches the manager has not admitted to a durable (`Budget`, `Paced`, `NoAgent`, `NoCapableAgent`, `EngineNotReady`, `Rebuilding`; ADR-0019). A dashboard and alert series, never an HPA metric (`docs/autoscaling.md`). | `sum by (consumer) (clustarr_dispatch_waiting)` |
| `clustarr_dispatch_unattended` | gauge | `consumer` | manager's leader | 1 while a dispatched durable has work and no agent taking it: no pull open and no progress for two minutes, or no agent of its domain present (`pkg/presence`). Recorded with a `DispatchUnattended` Event. | `max by (consumer) (clustarr_dispatch_unattended) == 1` |
| `clustarr_task_events_total` | counter | `consumer`, `kind` (`nak`, `term`), `outcome` (`recorded`, `stale`, `unresolved`, `metricsOnly`, `awaiting`) | manager's leader (advisory intake) | JetStream's nak and term advisories of dispatched tasks. `unresolved` rising means advisories for objects that no longer exist. `awaiting` is a redelivered nak the book recorded and no pass has rendered yet: it waits for that pass again (ADR-0025 batch, M1). | `sum by (consumer, kind, outcome) (rate(clustarr_task_events_total[1h]))` |
| `clustarr_task_ack_delay_seconds` | histogram | `consumer` | manager's leader | Sampled delivery-to-ack time of dispatched tasks (10% of a dispatched durable's acks, every engine's). | `histogram_quantile(0.95, sum by (le, consumer) (rate(clustarr_task_ack_delay_seconds_bucket[1h])))` |
| `clustarr_task_deliveries` | histogram | `consumer` | manager's leader | Sampled deliveries an acked task took; a high median means handlers are failing and retrying. | `histogram_quantile(0.5, sum by (le, consumer) (rate(clustarr_task_deliveries_bucket[1h])))` |
| `clustarr_agent_write_refused_total` | counter | `verb` | agents | Kubernetes writes an agent attempted and its read-only client refused (`k8s.ReadOnly`, ADR-0019). Any value above zero is a bug. | `sum by (pod, verb) (increase(clustarr_agent_write_refused_total[1h])) > 0` |
| `clustarr_reconcile_errors_total` | counter | `controller` | registered, not recorded yet; use controller-runtime's `controller_runtime_reconcile_errors_total` | -- | `sum by (controller) (rate(controller_runtime_reconcile_errors_total[15m])) > 0` |
| `clustarr_manager_leader` | gauge | -- | every manager replica | 1 on the replica holding `manager.clustarr.io`, 0 on a standby (control-plane placement design §5.4): the leader-only gauges appear on the leader's `/metrics` alone, and this one says which replica that is. | `max by (pod) (clustarr_manager_leader) == 1` |

### Object stores and artwork (ADR-0011, ADR-0021)

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_object_orphan_blobs_purged_total` | counter | `bucket` | manager (object-store maintenance) | Blobs no record names, past the grace, deleted by the orphan purge (ADR-0029): a `Put` whose record write and own clean-up both failed, or a replaced blob whose delete failed. A steady rate means the blob store or the index is failing writes. | `sum by (bucket) (increase(clustarr_object_orphan_blobs_purged_total[1d]))` |
| `clustarr_object_orphan_bytes_purged_total` | counter | `bucket` | manager | The bytes those purges freed. | `sum by (bucket) (increase(clustarr_object_orphan_bytes_purged_total[1d]))` |
| `clustarr_object_hollow_records_removed_total` | counter | `bucket` | manager (object-store maintenance) | Records removed because the blob store neither listed nor read the blob they named (ADR-0029): each object is written again by its writer. A purge that would remove at least 100 records and more than a quarter of them removes none and logs it (a filer still learning its peers' metadata lists less than it holds). | `sum by (bucket) (increase(clustarr_object_hollow_records_removed_total[1d]))` |
| `clustarr_object_blob_waits_total` | counter | `bucket`, `outcome` (`found`, `missing`) | every reader of an object store | Reads that found the blob their record names missing at first: `found` once a later read found it (a SeaweedFS filer that had not yet learned of a blob another filer wrote), `missing` when the 3 s wait ran out. `missing` is a record whose blob is gone, which the orphan purge removes. | `sum by (bucket, outcome) (increase(clustarr_object_blob_waits_total[1d]))` |
| `clustarr_object_store_bytes` | gauge | `bucket` | manager (object-store maintenance, every 10 min) | The bytes each object store's live objects hold, summed from its index. Beside `clustarr_object_store_max_bytes`: at 85% of its budget a cache store (fingerprints, payloads) is evicted and any other is logged as nearly full. Nothing refuses a write past the budget (ADR-0029); SeaweedFS's disks bound it. | `clustarr_object_store_bytes / (clustarr_object_store_max_bytes > 0)` |
| `clustarr_object_store_max_bytes` | gauge | `bucket` | manager | Each object store's budget (`ObjectStoreSpec.MaxBytes`); 0 is none. | `clustarr_object_store_max_bytes` |
| `clustarr_objects_evicted_total` | counter | `bucket`, `reason` (`capacity`, `unreferenced`) | manager | Objects the maintenance loop deleted: `unreferenced` is a fingerprint no file's probe hash names any more (expected after renames, moves and transcodes); `capacity` is a cache store nearly full giving up its oldest, and a steady rate of it means the store's limit is too small for the library. | `sum by (bucket, reason) (increase(clustarr_objects_evicted_total[1d]))` |
| `clustarr_object_put_errors_total` | counter | `bucket`, `reason` (`timeout`, `blob`, `index`) | every writer of an object store | Failed object writes: `blob` is the S3 write of the bytes, `index` the record's write to the store's NATS KV index, `timeout` the caller's context ending first. Any steady rate for artwork or Live TV means images or guides are not being stored. | `sum by (bucket, reason) (increase(clustarr_object_put_errors_total[1h]))` |
| `clustarr_artwork_objects` | gauge | `variant`, `meta_version` | manager (artwork reaper) | Artwork objects at the last sweep, by variant (`original`, `overlay`, their compact twins `compact`, `overlay-compact`, and their responsive widths `original-w185` and the like, ADR-0029 as amended 2026-12-02) and metadata version (`none` for an object stored before metadata existed): a metadata backfill's progress. | `sum by (variant, meta_version) (clustarr_artwork_objects)` |
| `clustarr_artwork_audit_tasks_total` | counter | `variant`, `reason` | registered, not recorded: the reaper's status audit retired with ADR-0019 (A5), the item keys plan fetches and renders themselves | -- | -- |

controller-runtime's own metrics (`controller_runtime_reconcile_errors_total`,
`workqueue_depth`, `rest_client_requests_total`, ...) are served on the same endpoint by the
manager and every agent, and are worth alerting on too.

### The library store's reads (ADR-0024, the ADR-0025 batch)

The manager holds no library kind in memory (E5): its reads go to the
store, a Get through the byte cache the kinds' change feeds keep, a list by
an index through the kind's index table, and its watches follow the change
feeds. The compressed row cache of 2026-11-03 (`pkg/k8s/rowcache`) and its
`clustarr_rowcache_*` metrics were removed in E6.

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_library_ownership_violations_total` | counter | `kind`, `manager`, `subresource` | manager, ui | Library writes outside their writer's declared share in the ownership table (`pkg/library/ownership`), seen by the strict observer the test suites run (production runs none since 2026-12-01). Nothing is refused: server-side apply judges the write. | `sum by (kind,manager,subresource) (increase(clustarr_library_ownership_violations_total[7d]))` |
| `clustarr_library_ownership_divergences_total` | counter | `kind`, `manager`, `subresource` | manager, ui | Library writes whose result under static ownership differs from server-side apply's. Each count logs the differing paths (`library.ownership`, never values). Zero for a week, apart from releases the spec lists, before the cutover. | `sum by (kind,manager,subresource) (increase(clustarr_library_ownership_divergences_total[7d]))` |
| `clustarr_library_ownership_checked_total` | counter | `kind`, `manager`, `subresource` | manager, ui | Library writes the ownership observer checked: coverage, so a share that never wrote during the week is seen and needs a named test instead. | `sum by (kind,manager,subresource) (increase(clustarr_library_ownership_checked_total[7d]))` |
| `clustarr_library_ownership_errors_total` | counter | `kind` | manager, ui | Library writes the ownership observer could not check (an unreadable ownership record, a panic it recovered). Never affects the write. Should be zero. | `sum by (kind) (increase(clustarr_library_ownership_errors_total[1h]))` |
| `clustarr_library_index_lag_seconds` | gauge | `kind` | manager (leader) | How long the leader's indexer (ADR-0025 batch, B2) has been behind the kind's change feed; 0 at the head. A read by index answers from rows this far behind. Alert above 300 s: a change that never decodes or writes holds the kind, and the manager's log names it (kind, key, version). | `max by (kind) (clustarr_library_index_lag_seconds)` |
| `clustarr_library_index_rows_written_total` | counter | `kind` | manager (leader) | Objects whose index rows the indexer wrote, each object's rows replaced whole: its catch-ups and the feed it follows. | `sum by (kind) (rate(clustarr_library_index_rows_written_total[5m]))` |
| `clustarr_library_index_drift_total` | counter | `kind`, `ix` | manager (leader) | An object the audit lane passed whose stored index rows, computed from the same version, differ from what the index's extractor answers for it (ADR-0025 batch, C4): the indexer missed a change. Logged with the kind, the index and the key, never the values. | `sum by (kind, ix) (increase(clustarr_library_index_drift_total[1d]))` |
| `clustarr_library_index_rebuild_seconds` | gauge | `kind` | manager (leader) | How long the last rebuild of the kind's changed field indexes took (B2b): an index whose extractor's version changed is emptied and rebuilt alone at the indexer's start. Reported on its own so a rebuild cannot hide inside a start. | `max by (kind) (clustarr_library_index_rebuild_seconds)` |
| `clustarr_library_feed_catchups_total` | counter | `kind`, `consumer`, `cause` | manager (leader) | Catch-ups of a kind's change feed by version (ADR-0025 batch, A1-2): `start` for a consumer's start, `expired` for a cursor found behind the feed's trim. A cursor is never skipped silently; `expired` above zero says a consumer fell an hour behind. | `sum by (kind, consumer) (increase(clustarr_library_feed_catchups_total{cause="expired"}[1h]))` |
| `clustarr_library_projection_bytes` | gauge | `kind`, `consumer` | manager (leader) | What a library feed source holds of its kind's objects (ADR-0025 batch, E1): 8 bytes per projection hash per object, plus the kept projections' values (a parent reference, a rollup key). In place of an informer's whole objects. | `sum by (kind) (clustarr_library_projection_bytes)` |
| `clustarr_library_cache_bytes` | gauge | — | manager (leader) | What the manager's byte cache of library objects counts against `--library-cache-bytes` (32 MiB; ADR-0025 batch, E4): each object's stored JSON as a zstd frame compressed with its kind's dictionary, its key, and each entry's own cost (352 bytes), least recently read evicted first. In place of informers holding every object decoded. | `clustarr_library_cache_bytes` |
| `clustarr_library_cache_raw_bytes` | gauge | — | manager (leader) | The stored JSON the byte cache holds, counted before compression: against `clustarr_library_cache_bytes`, what the dictionaries save (about 5x on MediaFiles and Albums, 4x on Episodes). | `clustarr_library_cache_raw_bytes / clustarr_library_cache_bytes` |
| `clustarr_library_cache_entries` | gauge | — | manager (leader) | How many library objects the byte cache holds (the library is about 70,000 on talos). | `clustarr_library_cache_entries` |
| `clustarr_library_cache_limit_bytes` | gauge | — | manager | The byte cache's bound as the manager was given it: `--library-cache-bytes` (the chart sets none; the default is 32 MiB). F5 holds the manager's heap against it. | `clustarr_library_cache_limit_bytes` |
| `clustarr_library_informer_refusals_total` | counter | `kind` | manager | The manager's cache refusing an informer, an index or a cache read of a library kind (ADR-0025 batch, E5): each is a reader the queried wiring missed, and its error names the kind. Zero always. | `sum by (kind) (increase(clustarr_library_informer_refusals_total[1h])) > 0` |
| `clustarr_data_requests_total` | counter | `method`, `code` | manager | Calls of the data service (ADR-0028: the manager's data layer on gRPC), by method (`GetMovie`, `ListMovies`, `UpdateMovie`, ...) and gRPC status code. | `sum by (method, code) (rate(clustarr_data_requests_total[5m]))` |
| `clustarr_data_request_duration_seconds` | histogram | `method` | manager | How long a call of the data service took; a stream that follows changes is not timed. | `histogram_quantile(0.99, sum by (le, method) (rate(clustarr_data_request_duration_seconds_bucket[5m])))` |
| `clustarr_data_watchers` | gauge | `kind` | manager | Subscriptions to a kind's changes on the data layer (one counts once per kind it selects). A kind's feed is followed for them only while this is above zero. | `sum by (kind) (clustarr_data_watchers)` |
| `clustarr_data_events_total` | counter | `kind` | manager | Changes the data layer sent to subscribers, each with the object's new value. | `sum by (kind) (rate(clustarr_data_events_total[5m]))` |
| `clustarr_data_watch_drops_total` | counter | `kind` | manager | Subscriptions ended because the subscriber fell 256 events behind (`RESOURCE_EXHAUSTED`; it reconnects and reads again). Steady drops are a reader too slow for the kind's change rate. | `sum by (kind) (increase(clustarr_data_watch_drops_total[1h]))` |
| `clustarr_library_cache_hits_total` | counter | `kind` | manager | Gets of a library object the byte cache answered with no read of the store (E4). | `sum by (kind) (rate(clustarr_library_cache_hits_total[5m])) / (sum by (kind) (rate(clustarr_library_cache_hits_total[5m])) + sum by (kind) (rate(clustarr_library_cache_misses_total[5m])))` |
| `clustarr_library_cache_misses_total` | counter | `kind` | manager | Gets of a library object the byte cache did not hold, read from the store and kept when no write overtook the read (E4). A replica that is not the leader follows no feed and misses every Get. | `sum by (kind) (rate(clustarr_library_cache_misses_total[5m]))` |
| `clustarr_library_feed_lag_seconds` | gauge | `kind`, `consumer` | manager (leader) | Seconds since a feed follower last read a library kind's feed to its head (ADR-0025 batch, H2): 0 at the head, growing while it is behind or its reads fail. `consumer="bytecache"` is alerted (`ClustarrLibraryCacheFollowerBehind`, above 60 s for 5 min): past 30 s the kind fails closed and every Get reads the store. `consumer="relay"` is the library relay (`ClustarrLibraryRelayBehind`, above 5 min for 10 min). | `max by (kind, consumer) (clustarr_library_feed_lag_seconds)` |
| `clustarr_library_relayed_total` | counter | `kind`, `outcome` (`published`, `duplicate`) | manager (leader) | Library changes the leader relayed from the store's feed to the `CLUSTARR_LIBRARY` stream (`clustarr.library.<kind>`; `--library-relay`). `duplicate`: the stream already held the change's Msg-Id (`library/<kind>/<seq>`), a republish after a restart or a handover, absorbed. | `sum by (kind, outcome) (rate(clustarr_library_relayed_total[5m]))` |
| `clustarr_library_relay_relists_total` | counter | `kind` | manager (leader) | Relist markers the relay published: the kind's feed was trimmed past the relay's recorded position (the manager away longer than the feed's retention), so consumers list the kind again. | `increase(clustarr_library_relay_relists_total[1d])` |
| `clustarr_library_events_relayed_total` | counter | `kind`, `event`, `outcome` (`published`, `duplicate`) | manager (leader) | Library events the leader relayed from the store's event outbox (`library.event`, the typed columns that name an event) to `CLUSTARR_LIBRARY` as `clustarr.library.<kind>.<event>`. `duplicate`: the stream held the Msg-Id (`library/<kind>/event/<seq>`). Its lag is `clustarr_library_feed_lag_seconds{consumer="relay-events"}`. | `sum by (kind, event) (rate(clustarr_library_events_relayed_total[5m]))` |
| `clustarr_notify_sent_total` | counter | `kind`, `event` | manager (leader) | Notifications the webhook accepted (`manager.notifications`, `app/notify`). | `sum by (kind, event) (increase(clustarr_notify_sent_total[1d]))` |
| `clustarr_notify_failed_total` | counter | `kind`, `event`, `outcome` (`retry`, `discarded`) | manager (leader) | Notification posts that failed: `retry` (5xx, 429 or no answer; redelivered on the notifier's backoff, six deliveries over about 80 minutes) or `discarded` (a 4xx other than 429; dead-lettered, logged). | `sum by (kind, event, outcome) (increase(clustarr_notify_failed_total[1h]))` |
| `clustarr_library_notify_queue_usage_ratio` | gauge | — | manager (leader) | Share of the library database's LISTEN/NOTIFY queue in use (`pg_notification_queue_usage()`, every 30 s). Above zero only while a listening session is behind; every library write notifies, so a backlog slows each commit and a full queue fails them all (`ClustarrLibraryNotifyQueueBacklog`, above 1% for 10 min). | `clustarr_library_notify_queue_usage_ratio` |
| `clustarr_library_feed_index_wait_timeouts_total` | counter | `kind` | manager (leader) | Feed windows a source handed on after waiting its bound (5 s) for the leader's indexer to index through them (H1): a pass woken then could miss the change in a list by index. Rare at a start, never steady. | `sum by (kind) (increase(clustarr_library_feed_index_wait_timeouts_total[1h]))` |
| `clustarr_pacer_passes_total` | counter | `lane` | manager (leader) | Keys the remediation pacer released for a pass (ADR-0025 batch, C3), by lane: `version` (keys whose last pass ran other code than their kind's current planners version, at min(1/s, keys/24 h), once per process), `audit` (every key once per audit period, the longest unaudited first), `ondemand` (C9). Both lanes together at most a key a second. | `sum by (lane) (rate(clustarr_pacer_passes_total[10m]))` |
| `clustarr_audit_oldest_seconds` | gauge | (none) | manager (leader) | Seconds since the longest-unaudited passed key was last audited: the audit-age line is under 1.5 audit periods (36 h at the default). | `clustarr_audit_oldest_seconds / 3600` |
| `clustarr_audit_drift_total` | counter | `kind`, `planner`, `reason`, `since_start` | manager (leader) | Drift (ADR-0025 batch, C4): a pass the audit lane alone brought about, on a key not due, that wrote (`reason="audit_wrote"`, `planner` what wrote first), or the on-demand audit's pass that wrote (`reason="ondemand_wrote"`, C9: kept apart from the daily audit), or a broken structural invariant (one reason each). Every reason names the event mapping whose fix would have prevented it (`driftReasons`, logged with the moved fields' names); each count is explained at each report. `since_start` (the architect's condition B, 2026-12-02) is `"true"` for an audit pass of a key no pass reached since the latest start -- one the start should have woken, the live detector under `resume` -- `"false"` for one passed since (an event mapping missed in steady state), and empty for an invariant; the progress row's `passed_at` answers it. `reason="provider_ahead_of_due"` is an audit pass of a container (Series, Comic, ...) whose daily fan-out was still due and that wrote only its children's provider fields (`catalog-series`, `catalog-fanout`): a change at the provider the daily fan-out (A1-18) would have applied within a day -- counted, never alerted, and no on-demand miss (the architect, 2026-12-02). Every other reason is alerted on at any increase (`ClustarrAuditDrift`). | `sum by (kind, planner, reason, since_start) (increase(clustarr_audit_drift_total[1d]))` |
| `clustarr_audit_invariant_seconds` | histogram | `reason` | manager (leader) | One run of a structural invariant (ADR-0025 batch, C4; A1-11): an anti-join over keys, index rows and the manager's rows, never a body or status, each once an hour at its own minute. The acceptance line is at most 250 ms each at talos's size; these are the one timer-driven scans F5 allows. | `histogram_quantile(0.99, sum by (reason, le) (rate(clustarr_audit_invariant_seconds_bucket[1d])))` |
| `clustarr_audit_stuck_keys` | gauge | (none) | manager (leader) | Keys the audit lane leaves alone for a period: released three times within half a period with no `audited_at` stamped (a pass that keeps failing, which its error path retries). Above zero for long names a key the loop cannot pass. | `clustarr_audit_stuck_keys` |
| `clustarr_audit_ondemand_misses_total` | counter | `kind`, `planner` | manager (leader) | The on-demand audit's misses (ADR-0025 batch, C9): a pass the on-demand lane alone brought about (trigger `audit`), on a key that was not due, that wrote. After a requested start (`manager library audit`), each is what that start left undone; each is also counted as drift. | `sum by (kind, planner) (increase(clustarr_audit_ondemand_misses_total[1h]))` |
| `clustarr_audit_ondemand_remaining` | gauge | (none) | manager (leader) | Keys the on-demand audit has still to release, at 25 a second: zero when it is done or none was requested (about 50 minutes at talos's size). | `max(clustarr_audit_ondemand_remaining)` |
| `clustarr_remediation_start_mode` | gauge | `mode` (`full`, `resume`) | manager | 1 for the start mode this manager runs (`--remediation-start`, ADR-0025 batch D1), 0 for the other. A counting start is judged by this, not by the values file: F4's flip is read off the running pod. | `max by (mode) (clustarr_remediation_start_mode)` |
| `clustarr_start_planned_keys` | gauge | `reason` | manager (leader) | The keys the last start's plan queued (ADR-0025 batch, D2b/D3), by the reason each is passed under: owed, in flight, changed or gone past a floor, caught up past a trim, a custom resource changed or deleted while no manager ran (`resource`), a fallback's, a full start's start-up pass (`start`), and `unrecorded` -- keys no pass was ever recorded for (the architect's condition A, 2026-12-02), which a full start cut short leaves and nothing else reaches. Every reason but `unrecorded` over the library's keys is the restart line's fraction (at most 1%); a start counts only when `unrecorded` is 0. | `sum(clustarr_start_planned_keys{reason!="unrecorded"})`, `max(clustarr_start_planned_keys{reason="unrecorded"})` |
| `clustarr_start_fallback_total` | counter | `reason` (`no_cursor`, `versions_backwards`, `catchup_budget`, `reckon_failed`, `reckon_late`) | manager (leader) | Resumed starts that passed a kind, or every key, whole (D5). A start with any does not count toward the restart line. | `sum by (reason) (increase(clustarr_start_fallback_total[7d]))` |
| `clustarr_audit_period_seconds` | gauge | (none) | manager (leader) | The audit lane's period (`--audit-period`, the chart's `manager.remediation.auditPeriod`): lengthened only by the owner's rule. | `clustarr_audit_period_seconds` |
| `clustarr_fanout_keys_total` | counter | `source` | manager (leader) | Keys an event's fan-out named (a profile edit, a shared input's change), by the event's trigger, released at 25 a second with the pacer yielding meanwhile (A1-13). | `sum by (source) (increase(clustarr_fanout_keys_total[1h]))` |
| `clustarr_due_released_total` | counter | (none) | manager (leader) | Keys the remediation due loader released to the queue at their due time (ADR-0025 batch, C2): read once a minute from the progress rows' `next_due`, within two minutes ahead, at most 25 a second in due order. | `rate(clustarr_due_released_total[5m])` |
| `clustarr_due_lag_seconds` | gauge | (none) | manager (leader) | How far past its due time the earliest key the due loader read is: 0 unless a backlog (an outage, many keys given one due time) waits on the 25-a-second due rate; it falls as the backlog drains. | `clustarr_due_lag_seconds` |
| `clustarr_library_list_rows_total` | counter | `kind` | manager, ui, agents | Rows the library database (ADR-0024) returned to lists of a kind and to a watch's initial events: what a reader of the store pulled, whatever it kept. At a start each process reads each kind once; after that a kind's rate should be a handful of rows per list. A rate that is a multiple of the kind's row count means a caller lists the whole kind on a timer (the transcode ledger did until 2026-11-26: seven whole reads of the MediaFiles every five minutes). | `sum by (kind) (increase(clustarr_library_list_rows_total[10m]))` |
| `clustarr_library_list_memo_total` | counter | `kind`, `result` | manager (leader) | The lists of a library kind a remediation pass made (the architect, 2026-12-02: 41% of the settled manager's allocation was one pass listing a series' Episodes again in each stage and in the Episode's own pass): `result="read"` read the store, `result="memo"` was answered from the pass's first read of the same list (`library.WithListMemo`). A write through the store in the pass forgets what it read. | `sum by (kind, result) (rate(clustarr_library_list_memo_total[5m]))` |
| `clustarr_library_relists_total` | counter | `kind`, `cause` | manager | A start that found a library kind's sequence behind its stored cursor (`backwards-at-start`: a failover that lost commits, or a restore) and replayed the kind whole. Any value is worth a look. Until 2026-12-02 it counted the library informers' relists; there are no library informers now, and a feed follower's catch-up is `clustarr_library_feed_catchups_total`. |
| `clustarr_library_collect_runs_total` | counter | `trigger` | manager (leader only) | Runs of the library collector (the stand-in for the apiserver's garbage collector over library rows): `sweep` once at each start, `event` for each batch of owner deletes its informers reported. A `sweep` outside a start means a delete arrived without its object. | `increase(clustarr_library_collect_runs_total[1h])` |
| `clustarr_library_collect_checks_total` | counter | `source` | manager (leader only) | How the collector learned whether an owner is there: `cache` (the manager's own cache, free), `apiserver` (a GET: only for an owner the cache cannot vouch for, or one reported deleted), `store` (an owner that is a library row). Before 2026-11-28 every check was an apiserver GET, 24 a second. | `sum by (source) (rate(clustarr_library_collect_checks_total[5m]))` |
| `clustarr_library_collect_deleted_total` | counter | `kind` | manager (leader only) | Library objects deleted because every owner was gone. A burst with no parent deleted is a defect. | `increase(clustarr_library_collect_deleted_total[1h])` |

### Live TV guide sources (2026-11-10)

The tuner's Plex grid fetch loop (`app/livetv/tuner/grids.go`,
`docs/superpowers/specs/2026-11-10-livetv-custom-guides-design.md` §5.3): one
`/grid/bulk` request per paired station a day, paced at `guideSources.plex.rate`, held after a
429. Both are registered by the tuner itself on controller-runtime's registry (not by
`pkg/obs/metrics.Register`), so only the leader's `/metrics` carries them.

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_livetv_grid_calls_total` | counter | `provider`, `result` (`ok`, `held`, `error`, `empty`) | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Grid requests to Plex's guide service by outcome: `ok` stored a grid, `empty` (or a 404) left the channel on its next source, `held` was a 429 that held the provider's grids, `error` a failed request or store. About one `ok` per paired station a day; a steady `error` or `held` rate means channels are falling back to XMLTV. | `sum by (provider, result) (increase(clustarr_livetv_grid_calls_total[1d]))` |
| `clustarr_livetv_grid_hold_seconds` | gauge | `provider` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Seconds left of the hold the guide service's last 429 set (max of its Retry-After and a minute); 0 when none holds. | `max by (provider) (clustarr_livetv_grid_hold_seconds) > 0` |
| `clustarr_livetv_plan_bytes` | gauge | `provider` | manager | Bytes of the provider's plan record as last written (its whole tuner Config, gzipped), of the 768 KiB a record may be. A plan over the limit is refused whole and the provider reads `Ready=False TooManyChannels`; the manager warns at three quarters. talos: about 62 KiB for 749 channels. | `max by (provider) (clustarr_livetv_plan_bytes) > 589824` |
| `clustarr_livetv_status_channels_unreported` | gauge | `provider` | the Live TV executor | Channels the executor left out of the provider's status record to fit its 256 KiB value, the last by name; their IPTVChannel status stays as it was. 0 at any real lineup's size (about 25 KiB for 469 channels), so anything else means the record grew. | `max by (provider) (clustarr_livetv_status_channels_unreported) > 0` |
| `clustarr_livetv_plans_refused_total` | counter | `reason` (`secret`, `version`, `decode`) | the Live TV executor | Provider plans the executor did not apply, counted once per plan: the account's Secret could not be read, the plan is of a version this build does not read (a manager rolled ahead of the executor), or it does not decode. The executor keeps serving what it had and the provider's status says why. | `sum by (reason) (increase(clustarr_livetv_plans_refused_total[1h])) > 0` |
| `clustarr_livetv_renders_total` | counter | `provider`, `reason` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Lineup and guide renders, under the first reason asked (`config`, `playlist`, `guide`, `account`, `grid`, `plexLineup`, `logos`, or `again` for one asked for while a render ran). Each builds the whole lineup and guide again in the manager's heap (about 100 MB live, minutes at a 750m limit); more than a few an hour means something re-triggers them. | `sum by (reason) (increase(clustarr_livetv_renders_total[1h]))` |
| `clustarr_livetv_render_requests_total` | counter | `provider`, `reason` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Requests for a render, by what asked. Several requests inside the debounce are answered by one render, so this over `clustarr_livetv_renders_total` is how much was coalesced, and its `reason` split is what keeps asking. | `sum by (reason) (increase(clustarr_livetv_render_requests_total[1h]))` |
| `clustarr_livetv_render_seconds_total` | counter | `provider` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Seconds spent in those renders; over `clustarr_livetv_renders_total` it is the mean render time. | `rate(clustarr_livetv_render_seconds_total[1h]) / rate(clustarr_livetv_renders_total[1h])` |
| `clustarr_livetv_guide_builds_total` | counter | `provider`, `result` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | Renders by what became of their guides: `built`, or `kept` because nothing the guides are built from (the lineup, the blocks, the guide fetch, each station's stored grid, the day, the programme artwork, the build's version) had changed since the last build, whose answer is the store's `render/<namespace>/<name>` object. A start's first render is `kept` when nothing changed while no manager ran. `built` on every render of a settled provider is an input that moves without cause. |

### Live TV stream pacing (2026-11-27)

The relay (`app/livetv/relay/pace.go`) holds each stream `relay.DefaultHold` (30 s) behind its
upstream and releases it to Plex in real time by the stream's PCR, so the gaps between the
provider's segment bursts never reach PMS. Registered by the tuner like the grid metrics, so
only the leader's `/metrics` carries it.

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_livetv_streams_dry_total` | counter | `provider` | the Live TV executor (`cmd/livetv`; the manager's until ADR-0025 part 8) | A watched stream's held-back cushion ran out before its upstream sent more, so its viewers waited: the sputter the hold exists to hide. Counted once per drought, never at a stream's start. A steady rate means the provider's silences outlast the hold. | `sum by (provider) (increase(clustarr_livetv_streams_dry_total[1d]))` |

### The ui's requests (2026-11-26)

The ui's request series (`ui/httpmetrics.go`), on the ui's own default registry beside the Go
runtime's and the process's (`go_*`, `process_*`), served on `--metrics-bind-address` and
never on the pages' address, which sits behind a Gateway. They are registered by the ui itself
(not by `pkg/obs/metrics.Register`), so only a ui pod's `/metrics` carries them. `route` is the
pattern a request matched, never its path: `/library/{tab}`,
`/plex/tv/library/metadata/{ratingKey}` (the Plex provider's mux names its own routes), `/`
for the styled 404, `unmatched` for a method no pattern takes. Until this the ui exposed
nothing and logs no request, so a pod holding 250m beside two idle ones could not be asked
what it served (talos, 2026-11-26, the night its autoscaler went from one pod to three).

| Metric | Type | Labels | Recorded by | What it signals | Example query |
|---|---|---|---|---|---|
| `clustarr_ui_http_requests_total` | counter | `route`, `method`, `code` | ui | Requests answered, by matched route pattern, method (`other` for one no route is written for) and status code. Which routes a busy pod is serving, and whose. | `topk(10, sum by (route) (rate(clustarr_ui_http_requests_total[5m])))` |
| `clustarr_ui_http_request_duration_seconds` | histogram | `route`, `method` | ui | Time from a request's arrival to its handler's return. A stream (`/events/...`) is one long request and lands in `+Inf`; `_sum` over a route is the handler time it cost. | `topk(10, sum by (route) (rate(clustarr_ui_http_request_duration_seconds_sum[5m])))` |
| `clustarr_ui_http_response_bytes_total` | counter | `route` | ui | Response body bytes sent, after compression. A provider route sending megabytes a second is a Plex refresh pass. | `topk(10, sum by (route) (rate(clustarr_ui_http_response_bytes_total[5m])))` |
| `clustarr_ui_http_requests_in_flight` | gauge | `route` | ui | Requests being served now, by the ui's own mux's pattern (every provider route reads `/plex/`). An open stream counts while it is open: the browsers a pod holds. | `sum by (pod, route) (clustarr_ui_http_requests_in_flight)` |

### Adding a metric

A new series is one `newCounterVec` / `newGaugeVec` / `newHistogramVec` call in
`pkg/obs/metrics/domain.go` -- it is registered and guarded automatically because `Register`
and the cardinality tests both walk the same `all` slice. Add its row to the tables above in
the same change; an undocumented metric is not discoverable by an operator who only reads this
file.

### The dashboard

`charts/clustarr/dashboards/clustarr.json` is a Grafana dashboard of these series (uid
`clustarr`), which the chart ships as a ConfigMap for Grafana's dashboard sidecar when
`metrics.grafanaDashboard.enabled` is set (the chart README's values table). It picks its
Prometheus data source in a variable and filters every query by `$namespace`, and the
Resources row's `process_*` and `go_*` series by `$pod`, so it works however the pods are
scraped. Its rows follow the work: the overview, work queues and dispatch, search and
indexers, downloads and imports, transcode, markers and subtitles, Live TV, then, collapsed,
the remediation loop, NATS and the bus, the manager's row cache and each pod's resources.
cluster-plex ships its own (`Cluster Plex`, uid `cluster-plex`); both carry the tag `media`
and link to each other. A new metric worth watching gets a panel in the same change. Check
a changed query with `promtool check rules` on a rule file holding it, with the dashboard's
variables filled in: VictoriaMetrics accepts some MetricsQL that Prometheus does not.

## Logging

Every process writes one JSON object per line to stderr, built by
`pkg/obs/logging` (`docs/superpowers/specs/2026-11-10-structured-logging-design.md`;
cluster-plex writes the same shape under `service.namespace: cluster-plex`). The
logger travels in the `context` (`logging.FromContext`); nothing holds a package-level
logger, and `slog.Default()` is only a drain for third-party `log` output, under the
`stdlog` subsystem.

### The record

| Key | Value |
|---|---|
| `time` | RFC 3339 with nanoseconds, UTC |
| `level` | `TRACE`, `DEBUG`, `INFO`, `WARN`, `ERROR`, `FATAL` (slog's numbers named: below DEBUG is TRACE, above ERROR is FATAL) |
| `msg` | a short sentence without values in it |
| `service.namespace` | `clustarr` |
| `service.name` | the process: `manager`, `agent-<domain>`, `engine-<client>`, `ui`, `markers`, `transcode`; the same string its traces carry as `service.name` |
| `service.version` | the build, `pkg/version.Version`; the same string the pod's `app.kubernetes.io/version` label carries |
| `service.instance.id` | the pod name, else the hostname |
| `subsystem` | the unit that wrote the line, dotted and lowercase: `remediation.transcode`, `livetv.tuner`, `index.indexer`, `events.nats`, `controller-runtime`, `client-go`, `ffmpeg`, `onnx`, `stdlog`. The full list is `pkg/obs/logging.Subsystems` (89 names); `TestEverySubsystemIsInTheTable` holds every call site to it. A name is the package's path below `app/` with `/` as `.`, dropping `controller`, `worker`, `agent` and `manager` segments (`app/indexer` is `index`). |
| `err` | an error's text; the one error key (`TestNoErrorAttributeKey` refuses `error`) |
| `trace_id`, `span_id` | the active span's, hex, added by `tracing.Start` |
| `namespace`, `name`, `controller`, `reconcileID` | controller-runtime's reconcile attributes, as its bridge emits them |
| `source` | `file:line`, only with `addSource` on |

Third-party writers are mapped onto the same stream at their own level: controller-runtime
(`logr`) and client-go (`klog`) under their names, nats.go's connection handlers under
`events.nats` (a lost connection is WARN, an async error ERROR), anacrolix's logger under
`grab.torrent.anacrolix`, FFmpeg's log callback under `ffmpeg` (FFmpeg's errors stay WARN,
since a decoder's complaint is rarely a failure of the job; `fatal` and `panic` are FATAL; its
verbose lines appear only when the `ffmpeg` subsystem is at DEBUG, through `logging.Watch`; a
line from a probe, an end-to-end read, a markers decode or a subtitle extraction carries `file`,
the path that call reads, and a message repeats within its own file -- a line from a thread
FFmpeg started itself, and every line of the transcode engine, carries none) and
ONNX Runtime under `onnx` (through the `mediactl/onnxruntime-purego` fork's custom logger).

### Levels and the knob

A process has a floor and per-subsystem overrides, each override covering every subsystem below
it by dotted prefix (`livetv: warn` covers `livetv.tuner`). Precedence, highest first: the
config file, a `--log-*` flag that was set, `LOG_LEVEL`/`LOG_FORMAT` in the environment, then
the defaults (`info`, `json`).

The file is `/etc/clustarr/logging.yaml` (`--log-config`), the installers' ConfigMap
(`<release>-logging` in the chart from `global.logging` and `logging`, `clustarr-logging`
in kustomize), mounted read-only as a directory in every pod the installers render and,
optionally, in every pod the manager builds (the download engines, the transcode pools and the
graft Jobs; the manager's `--logging-configmap`). Every process polls it every 10 s, so an
edit reaches a running pod without a restart; a file that does not parse is reported once and
the last good levels stand. Its shape:

```yaml
logging:
  level: info          # trace | debug | info | warn | error | fatal
  format: json         # json | text (text is for a terminal, never a pod)
  addSource: false
  subsystems:
    livetv: warn
    livetv.tuner: trace
```

The flags are the same knobs for a local run: `--log-level`, `--log-format`,
`--log-add-source`, `--log-subsystem-level name=level` (repeatable) and `--log-config`.

### Reading the logs

In VictoriaLogs (LogsQL; Loki's LogQL reads the same fields as labels or JSON):

```
subsystem:livetv.tuner level:ERROR            # one unit's errors
service.version:"v0.6.13"                     # every line a build wrote
trace_id:4bf92f3577b34da6a3ce929d0e0e4736     # every line of one trace, across processes
```

The pod labels a log collector attaches (`app.kubernetes.io/name: clustarr`,
`app.kubernetes.io/component`, `app.kubernetes.io/version`) match the record's
`service.*` fields, on the pods the manager builds as well as the chart's.

## Traces

Every binary installs an OpenTelemetry `TracerProvider` at startup, exporting over OTLP when
`--tracing-enabled` is set, with its own `service.name`: `manager`, `agent-<domain>`,
`engine-<client>`, `markers`, `transcode` or `ui` (OD5), under `service.namespace`
`clustarr` and the build's `service.version`, the same three its log records carry. Spans wrap every reconcile, every work handler, every
outbound HTTP call to an indexer or a metadata provider, and every import. `tracing.Start`
enriches the logger carried by the context with `trace_id` and `span_id`, so a trace ID from a
dashboard is also a `grep` key against the structured logs.

### Propagation across processes

`pkg/events` carries a W3C `traceparent` in the `Clustarr-Trace` header, and
`pkg/obs/tracing.Inject`/`Extract` read and write it. Every binary builds its bus with
`events.Hooks{BeforePublish: tracing.Inject, AfterReceive: tracing.Extract}` (`obs.BusHooks()`
through `busconn.WithHooks`), so a span started in one process becomes the parent of the span
the consuming process starts -- one trace across the manager and its agents, with no
correlation IDs threaded by hand. `pkg/obs/bootstrap_test.go` proves a trace crosses a publish
and a consume over an in-memory bus.

Sampling defaults to parent-based with a configurable ratio. That "an error is always sampled"
is the collector's job, not this SDK's: `tracing.Setup` installs a head sampler
(`ParentBased(TraceIDRatioBased(...))`) that decides at span start, before the span has an
outcome, so the collector must run a tail-sampling policy that keeps every trace containing an
error for the promise to hold end to end.

### One trace, want to subtitles

This is the flow the tracing stack is built to make legible. Reading it top to bottom is reading
one `traceparent` end to end, across the manager and four agent domains.

1. **Want.** A Movie or Episode becomes wanted. The manager's item key (`remediation.Reconcile`)
   runs its search stage, which admits and publishes a search task to `catalog-search-high` or
   `-normal`, carrying the trace.
2. **Search.** The `catalog` agent's search worker takes the task (its handler span is a child of
   the publish), calls `clustarr.rpc.index.search` (the `index` agent's query span is a child of
   that RPC) and answers in `clustarr-searches`.
3. **Decide and grab.** The record wakes the item key; its grab stage runs the decision engine,
   the delay profile and the keep-best pending grab, and writes a grab entry. The downloads stage
   publishes an engine command to `CLUSTARR_WORK_ENGINE`.
4. **Download.** The engine (`agent --domain torrent-engine|usenet-engine|direct-engine`) executes the command
   and reports in `clustarr-transfers`; the multi-day transfer itself is not one long span.
5. **Import.** The downloads stage dispatches an inspect and then an execute task to the `import`
   agent (`clustarr.work.import.fileimport.*`); the manager creates the MediaFile.
6. **Probe, transcode and subtitles.** The remediation loop's file key plans a probe
   (`CLUSTARR_WORK_PROBE`, answered by the `import` agent in `clustarr-probes`), then a transcode
   (dispatched to a pool, answered in `clustarr-transcodes`) and subtitle fetches (answered by
   the `caption` agent in `clustarr-subtitles`). A record wakes the loop through a KV watch, not a
   message header, so the loop's pass after a record starts a new trace.

A trace that stops early is as informative as one that completes: one with no span past step 2
means nothing matched; one that stops at step 4 means the transfer never finished.

## Readiness and liveness

`/healthz` and `/readyz` are wired by `pkg/k8s.AddProbes` in the manager and the agents, which
always adds a `ping` check to both -- liveness never depends on anything external, because a
JetStream blip must not restart every pod at once. Readiness adds what the process genuinely
needs; liveness adds only what a restart cures.

| Process | `/readyz` checks | `/healthz` checks |
|---|---|---|
| manager | `ping`, `jetstream` (connected and JetStream answering), `cache` (informer caches synced) | `ping`, `bus` |
| every agent | `ping`, `jetstream`, `cache` | `ping`, `bus` |
| agent `import` | plus `import.data`: `/data` present and writable | plus `ffgo` |
| agent `caption` | plus `caption.data` | plus `ffgo` |
| agent `index` | plus `index.releaseindex`: the release index open | |
| agent `torrent-engine` | plus `torrent-engine.reattach`: every persisted transfer re-attached | |
| agent `usenet-engine` | plus `usenet-engine.reattach` | |
| agent `direct-engine` | plus `direct-engine.reattach` | |
| markers | green once NATS is connected and its subscription bound | fails only on a bus wedged by handlers that ignore their context |
| ui | cache sync and the first completed projection round | always |
| transcode pods | none (Jobs) | none |

- **`bus`** (ADR-0020, split §3.3 as amended): handlers that ignore their context have held a
  subscription's every slot past its handler budget, which only a restart cures.
- **`ffgo`**: four in-process FFmpeg calls (`ffruntime.MaxAbandoned`) outlived their context and
  still run; the process is wedged.
- **`/data` writability** runs in the background (`k8s.DataReadyChecker`): `/readyz` answers
  from the last finished write, re-probes once it is 30 s old (at once after a failure), and
  fails on a write error or a write still running after 60 s -- a write inline in the 1 s probe
  failed readiness whenever NFS was slow (2026-10-05). An RWX volume gone read-only stops new
  work without crash-looping the pod.

Every readiness check runs on every replica, not only the leader, so a non-leader manager can
reach Ready and a rollout does not deadlock. A pod that is unready but alive keeps its existing
work going (an engine keeps seeding) while Kubernetes stops routing new traffic and a rollout
waits.

## Exposure

Every endpoint above sits behind the authentication/authorization filter (`/metrics` on
`:8443`), is plain http on a pod port (markers' `:8080`), or is meant to be reached only by
Kubernetes itself (`/healthz`, `/readyz`). `ui` is the one process designed to answer real user
traffic, and it carries two different exposure postures on the same process:

- The web UI itself (every page, `/events/*`) ships with no login of its own --
  `--auth-mode=anonymous` is the only mode -- and **must sit behind ingress authentication**
  (design amendment §A3.5); nothing in the binary or the installers adds that for you.
- The Plex Custom Metadata Provider (`/plex/movies`, `/plex/tv`, `docs/research/plex-metadata-provider.md`),
  mounted on the same `ui` process, is **unauthenticated by the Plex protocol itself** -- there
  is no token, header or query parameter it will ever accept -- and it answers the *entire*
  catalog, images included, to anyone who can reach it. It is strictly more sensitive than the
  UI's own pages and must **never** sit behind a public ingress, whether or not that ingress has
  its own authentication in front of the rest of `ui`. See `charts/clustarr/README.md`'s "Plex
  provider" section for how to point it at PMS from inside a private network only.

The External Metrics API the manager serves on `:6443` accepts only front-proxied requests from
the kube-apiserver (`docs/autoscaling.md`).
