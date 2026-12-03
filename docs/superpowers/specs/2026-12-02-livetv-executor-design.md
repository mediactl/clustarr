# Live TV leaves the manager, and what a full start still costs

**Date:** 2026-12-02
**Status:** approved in direction by the architect (2026-12-02), with the
changes folded in below (§3.3, §3.5, §3.6, §4, §6); for the owner.
**Owner's ask (2026-12-02, answering "raise the manager to 1000m, or keep 500m
and slow its 25/s bulk lanes?"):** "We should avoid heavy work in the manager.
Evaluate *why* we need a full start and what processes within the full start
are heavy. The Live TV tuner and relay should likely be moved into either a
dedicated service, a shared api service, or the ui service. We should also
investigate how to minimize the footprint of the live tv setup - either by
moving the xmltv guide builder into a job or another method."

This is ADR-0025 part 8 ("the data plane leaves the control plane", Accepted
2026-11-28) made concrete, wave 3 of the manager-load design
(`2026-11-28-manager-load-design.md` §5), which the ADR-0025 batch deferred. It
amends nothing ADR-0025 did not already name: ADR-0018 (a sixth binary), the
placement design §5.4 and `docs/claude/invariants.md`.

## 1. Measurements (talos, rev 344, 2026-12-02; manager limit 500m, GOMAXPROCS 1)

| State | Manager CPU | Throttled CFS periods | Scheduler p99 | Notes |
| --- | --- | --- | --- | --- |
| Settled, nobody watching | 27-48m | 2.6% | 0.75 ms | Live TV absent from a 60 s CPU profile: no render, no stream |
| Start (first 60 s) | 500m (at the limit) | 27% over the first 12 min | -- | `cardigann.Load` 8.5 s (28.6%), remediation 7.2 s, GC 5.2 s, Live TV render 2.1 s |
| Start, rev 343 | 500m | -- | -- | Cardigann 24%, Live TV tuner cache decode + render ~20% |
| On-demand audit, 25 keys/s, 48 min | 210-311m | 41% | 88 ms | the Live TV relay shares this quota with the loop |

Live TV's cost in the manager is therefore its **renders** (at every start and
after any fetch, config change or grid landing; 54 s of render CPU in the first
two minutes of rev 344; on 2026-11-28 a first render took 32 of 40 s sampled
CPU, 27 s of it in the enricher, and read 170 MB of heap back from the store),
its **streams** while someone watches (a 64 MiB off-heap ring each, paced
relaying), and **~30 MB** of resident tuner cache. At rest it costs nothing --
but a start, an audit and a stream all draw on the one 500m quota at once.

## 2. Why a full start, and what in it is heavy

**When the manager still passes every key.** The binary's and the chart's
default is still `full` (`internal/cli/manager/options.go:223`,
`charts/clustarr/values.yaml:676`); the flip to `resume` is ADR-0025's F4 step
3, after three clean counting starts. talos runs `resume` (owner, 2026-12-02).
Under `resume` a start passes every key only when its reckoning cannot be
trusted, each counted in `clustarr_start_fallback_total{reason}`:

| Reason | When | Why every key |
| --- | --- | --- |
| `no_cursor` | a fresh install, or a kind never recorded | nothing to compare against |
| `versions_backwards` | the store's sequence behind its stored floor: a failover that lost commits, a restore | writes may be missing on either side |
| `catchup_budget` | a floor the change feed was trimmed past, with more than 50,000 changes since | cheaper than replaying them |
| `reckon_failed` / `reckon_late` | the progress tables could not be read, or only after the first passes stopped waiting | no plan |

Each of those is rare and correct. The heavy lanes that remain routine are
**the on-demand audit** (an operator's, after a deliberate start) and the
fallback drain, both paced at 25 keys a second through the fan-out.

**What makes a pass heavy** (rev 341's full start, rev 343's and rev 344's
profiles, the settled allocation profile):

| Cost | Share | Status |
| --- | --- | --- |
| `release.Parse` re-reading the same release titles (naming planner, grab decision) | 45% of a full start's CPU | ADR-0025 part 6 (wave 4): agents return parsed facts with a parser version, so a pass reads facts, not titles. The title cache (d2821618) answered 0.14% of an audit's parses: one-off titles. |
| One series' Episodes listed and decoded ~5 times a pass | 41% of settled allocation | built: the pass's list memo (5d287507), not rolled |
| Cardigann bundle parse and validate at every start | 24-29% of a start's first minute | built: skipped when the objects hold the bundle (56bc4d30), not rolled |
| IndexerDefinition reconcile of all 750 at every start | 5.5 s of rev 344's first minute | built: skipped when summarised (68cb2046), not rolled |
| Live TV render at a start | ~20% of a start | §3 |
| GC | 15-20% | follows the allocation above |

**Recommendation.** No full start is needed in normal operation once `resume`
is the default (F4); what remains heavy inside a pass is parsing (part 6,
wave 4) and Live TV (part 8, below). The 500m limit stands.

## 3. The Live TV executor

### 3.1 Where it runs: a sixth binary, `cmd/livetv`

| Option | Verdict |
| --- | --- |
| **A dedicated service, `cmd/livetv`** | **Chosen**, as ADR-0025 part 8 decided. |
| A shared "api" service | None exists. It would bind Live TV's lifecycle to whatever else it served, the coupling part 10 removes. |
| The ui | Cannot hold it: the ui never writes (`TestUINeverWrites` bans `Put*`, `Request`, `Serve`), and the tuner is the sole writer of `clustarr-livetv` and a bus requester (art lookups). The ui is also autoscaled; the tuner must be exactly one process, since it holds each provider's upstream connections. |
| An agent domain | ADR-0025's rejected alternative: every agent domain is one binary and one image, so any agent change would roll Live TV; agents scale from zero; the agent binary is built on the `native` image, which Live TV does not need. |

`cmd/livetv` runs on the static `clustarr` image: nothing under `app/livetv` or
`pkg/iptv` links ffgo, purego or ONNX (`go list -deps`), and `pkg/offheap` mmaps
through `x/sys/unix`. One replica, `Recreate`, its own ServiceAccount, metrics
endpoint and resources.

### 3.2 What moves and what stays

| Moves to `cmd/livetv` | Stays in the manager |
| --- | --- |
| The tuner: fetches (playlist, guide, Plex lineup, grids, art), the render and the guide builder, the HTTP surface Plex calls (`/hdhr/<id>/*`, `/livetv/<ns>/<name>/*`), the relay and its rings | The IPTVProvider, IPTVChannel and lineup controllers: the only writers of IPTV status and of IPTVChannels (ADR-0019 gains no exception) |
| Sole writer of the `clustarr-livetv` store, as today | The leader-endpoint publisher retires: the `livetv` Service gets a selector on the executor's pods |

### 3.3 The coupling points cut (the code map, 2026-12-02)

| Today (in-process) | After |
| --- | --- |
| `Tuner.Apply(Config)` from the provider controller (`iptvprovider/reconciler.go:114`), with resolved credentials in memory | A **plan record** per provider in a KV bucket of its own, `clustarr-livetv-plans`, through `pkg/records`, its one writer the provider controller: the whole tuner `Config` the controller built, credentials left out, with a schema version, its digest and the names of the Secrets its credentials are in. It is written only when the digest changes, and a provider deleted or disabled has its plan withdrawn. The executor follows the bucket, reads the named Secrets by name, uncached, under a namespace Role with `get` alone (no `list`, no `watch`), and applies the plan whole: it holds no IPTV custom-resource cache and builds no Config of its own. It reads a Secret again when a new plan arrives or an upstream answers with an authentication failure -- never on a timer. A plan of a version it does not know, or whose Secret it cannot read, is not applied: it keeps serving what it had and says why in its status record. *(Revised 2026-12-02, the architect: the first draft had the executor read IPTVProvider and IPTVChannel and build the Config itself. That cannot take the blocks from `status.blocks` -- the controller publishes a planned block only once the tuner serves it, the 2026-11-04 hold-back, and a block's numbers are in no status -- and two builds of one Config would need a digest to prove they agree. The Config is the manager's decision; the executor executes it.)* |
| `Tuner.Snapshot()` (`blocks.go:366`) drives all of provider status | A **record** per provider in a KV bucket of its own, `clustarr-livetv-status`, through `pkg/records` (one writer, the executor), written only when the snapshot's digest changes, never per render. It holds what the three controllers read and nothing else: fetch states, lineup counts, per-block `LineupHash`/`GuideHash`, tuners in use, and a compact per-channel state map (~25 KB for 469 channels); a size-budget test holds a capped snapshot under 256 KB. It also carries the digest of the plan its last render was built from, which the provider controller's hold-back is keyed to: a planned block is published only when the executor has rendered this plan and serves every planned device. The manager follows it as a record source with a floor in `library.cursor`, so a resumed start replays what the executor wrote while it was down (`TestEveryRawSourceSaysHowARestartRecoversItsWakes` lists it). The object store stays for the large objects (playlist, guides): a small, frequently rewritten status there would churn chunks. |
| `Tuner.Channel(key, obj)` (`iptvchannel/reconciler.go:120`) | From the same record. |
| `Tuner.Entries(key)` (`lineup/reconciler.go:163`) | The lineup controller reads the credential-free `playlist/` object and filters it with the pure `pkg/iptv/filter`. |
| `Notify` / `NotifyTuners` channels into the controllers (`register.go:93-102,182-195`) | The record source raises the same `GenericEvent`s. |
| The lineup plan's wake | The plan already crosses through the store; its wake becomes the record source's. |
| The tuner's metrics in the manager's registry | The executor's own endpoint and scrape target; the names do not change. |
| `NeedLeaderElection` for "one process holds a provider's upstream connections" | One replica, `Recreate`. |

### 3.4 What Plex and cluster-plex see

Nothing changes: `status.address` stays `<release>-livetv.<ns>.svc:80`, and
`blocks[].uri`, `dvr.guideURI`, the ETags and the channel-range routes are
unchanged. Only the Service's endpoints move from the leader-published
EndpointSlice to a selector. The NetworkPolicy and `clustarr.managerPorts`
move with the pod (`test/guards/livetv` holds them together).

### 3.5 What it buys

The manager's quota is the loop's alone, a manager roll no longer cuts every
active stream, and Live TV no longer waits for the manager's start. For an
executor roll to happen only when Live TV changes -- it still cuts every
stream, being one replica -- two things are needed, or this claim is false:
the executor has its **own image tag value**, which the shared build moves only
when `app/livetv`, `pkg/iptv` or their dependencies change (as `image.trailers`
once did), and the **chart-version label stays out of its pod template** (it is
in every pod template today, so every chart bump rolls every pod).

### 3.6 When the executor is down, and the first seconds of a start

- **Down.** The manager watches the executor's EndpointSlice; zero ready
  endpoints for longer than a ~2 minute grace (so a `Recreate` roll does not
  flap it) sets `ExecutorReporting=False` on each IPTVProvider -- one-shot due
  work, a `RequeueAfter` at the grace's end, no heartbeat and no ticker. Status
  keeps the last record's values with their `observedAt`. A stuck executor is
  the readiness probe's: its readiness checks its own loops.
- **Serving within 10 s of a start** (ADR-0025's acceptance line). The executor
  serves the persisted lineup and guide (the render record, rendermemo's) while
  its first render runs, so Plex never sees the device go dark across a roll --
  PMS can mark a dead device, which then needs `discover?uri=` to revive it.
- **Link guards, both ways:** `cmd/manager` links no tuner, relay or render;
  `cmd/livetv` links no manager code (no reconcilers, no `remediation`), each
  pinned by `go list -deps` as the ui's guard is.

## 4. The guide builder: not a Job, yet

The guide build is a pure function of its inputs and already memoised on their
digest (`rendermemo.go:87-110`): an unchanged input set builds nothing. As a
Kubernetes Job it would:

- reload what a render reads from the store (the ~170 MB of grids and
  programmes) in every Job, and renders are frequent (every fetch, grid or art
  lookup landing, debounced to 2-10 s);
- need the enricher's art lookups -- which re-trigger renders as titles resolve
  (`artwork.go:201-246`) -- redesigned as a step of their own;
- need `render()` split: lineup and channel states, `streams` and the guide are
  one function today (`render.go:94-480`), and `mergeGrids` also produces the
  per-channel states the status reads.

**Recommendation.** Move the render with the tuner into `cmd/livetv` first
(§3): that alone takes it out of the manager. Then measure it there, and reduce
the footprint in place, in this order: the art enricher's re-render loop (27 of
32 s of a first render), the guide-source parse made a streaming decode with
bounded memory (the ~92 MiB decoder over a ~500 MB XMLTV, part 8's named debt),
the `PlexPrev` echo, the 170 MB read back per render and the 800 MB of grid
churn per render at 200 stations. The executor's CPU and memory limits are set
from those measurements -- a first render and a stream under it -- not guessed.
A Job (or a CronJob for the guide-source fetch and parse) is the next step only
if the executor's own limit cannot hold a render.

## 5. Waves

1. **E1 -- the executor binary**: `cmd/livetv`, the chart workload (its own
   image tag value, no chart label in its pod template), its Role and Service
   selector, the status record and the manager's record source, the
   `ExecutorReporting` condition, the lineup controller on `playlist/`, the
   leader-endpoint publisher retired, the NetworkPolicy and guards moved, the
   link guards both ways. Proven on kind with a provider fixture: cluster-plex
   reads the same URLs, and a restarted executor answers the HDHR endpoints
   within 10 s with the previous lineup.
2. **E2 -- the footprint**: the render measured in the executor; the enricher
   and grid churn reduced; the guide-source parse bounded.
3. **F4 (ADR-0025)**: `resume` becomes the default after three clean counting
   starts.
4. **Wave 4 (ADR-0025 part 6)**: parsed facts from the agents; `release.Parse`
   leaves the pass (and the title cache goes if a settled hour shows it does not
   pay).

## 6. Open questions

- The record's latency against today's ~2 s notify: a KV watch is push, so it
  should be close; E1 measures it.
- Whether the executor needs network privileges of its own (egress); the
  per-stream WireGuard egress is gone since 2026-11-28 (User-Agent pool), so
  none is expected.
