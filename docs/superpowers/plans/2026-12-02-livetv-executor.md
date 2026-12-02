# Live TV Executor (E1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the Live TV tuner, relay and render out of `cmd/manager` into a sixth binary, `cmd/livetv`, leaving the three IPTV controllers in the manager as the only writers of IPTV status.

**Architecture:** The manager's provider controller still plans and builds the tuner's `Config`; it writes it, credentials left out, as a plan record in a KV bucket of its own. The executor follows that bucket, reads the Secrets a plan names, runs the tuner as today, and publishes each provider's snapshot as a status record in a second bucket (written on digest change). The manager's controllers read the status record instead of the in-process tuner, wake on a watch of its bucket, read lineup candidates from the `playlist/` object, and set `ExecutorReporting` from the executor's EndpointSlice. The `livetv` Service keeps its name and port and gains a selector.

**Tech Stack:** Go, controller-runtime (manager side only), NATS KV through `pkg/records`, Helm chart `charts/clustarr`, kind e2e (`test/e2e`).

**Spec:** `docs/superpowers/specs/2026-12-02-livetv-executor-design.md` (§3, §5 wave E1); ADR-0025 part 8.

## Global Constraints

- GPL-3.0 header (`hack/boilerplate.go.txt`) on every new Go file.
- The manager is the only writer of every CR and Secret; the executor writes no Kubernetes object (CLAUDE.md, "Invariants").
- Every entry point names its subsystem first with a literal listed in `logging.Subsystems`: `livetv.executor` for the new binary.
- Metrics keep their `clustarr_livetv_*` names; new ones use the `clustarr_` prefix and get a row in `docs/observability.md`.
- Every binary imports `automemlimit`; no `automaxprocs`.
- `cmd/livetv` is built into the static `clustarr` image (`CGO_ENABLED=0`); it links no ffgo, purego or ONNX.
- Executor access: Secrets `get` only, namespace-scoped, read by the names its plan records carry (no `list`, no `watch`); it reads no custom resource.
- One replica, `Recreate`. Service name `<release>-livetv` and port 80 unchanged; `status.address`, `blocks[].uri`, `dvr.guideURI` unchanged.
- The status record: bucket `clustarr-livetv-status`, one key per provider UID, written only when the snapshot's digest changes, at most 256 KiB a value. The plan record: bucket `clustarr-livetv-plans`, one key per provider namespace and name, written only when the Config's digest changes, at most 512 KiB a value, credentials never in it. Neither bucket has a TTL, and neither record is rewritten on a timer.
- `ExecutorReporting` goes `False` after 2 minutes with zero ready executor endpoints; one-shot `RequeueAfter`, no ticker, no heartbeat.
- The executor has its own image tag value `image.livetv` and no `helm.sh/chart` label in its pod template.
- Commits by pathspec (`git add` new files first); never `go mod tidy` in the shared checkout; `make manifests` after RBAC markers; `make brand-gate` passes.

## Review Focus

1. **A provider swapped to another account** (`spec.credentialsRef` changed): the executor reads the new Secret at once and reconnects; it never serves the old account's streams. Pinned in Task 3.
2. **An executor roll shorter than the grace:** `ExecutorReporting` never flaps to `False`; an outage longer than 2 minutes sets it once and clears it when endpoints return. Pinned in Task 5.
3. **A provider with thousands of channels:** the status record stays under 256 KiB (channels capped, the cap counted) and its write is never refused for size; the plan record holds 5,000 channels under 512 KiB, and one that cannot fit is refused whole and said so in the provider's status, never cut. Pinned in Tasks 1 and 2.
4. **The executor restarting with no network to the provider:** Plex still gets the last lineup and guide within 10 s from the persisted render. Pinned in Task 6 and proven in Task 9.
5. **The manager restarting while the executor runs:** provider status after the restart reads the latest record, not an empty one, with no wake lost. Pinned in Task 4.

---

### Task 1: The status record

**Files:**
- Create: `pkg/iptv/livetvstatus/status.go`, `pkg/iptv/livetvstatus/status_test.go`
- Modify: `app/livetv/tuner/config.go` (move `Snapshot`, `PlaylistState`, `GuideState`, `AccountState`, `LineupState`, `BlockState`, `ChannelState`, `PlexState`, `GuideSourcesState` to `livetvstatus`; leave type aliases), `pkg/events/subjects.go`, `pkg/events/topology.go`, `docs/observability.md` (if a metric is added)

**Interfaces:**
- Produces:
  - `const events.BucketLiveTVStatus = "clustarr-livetv-status"`; topology entry `records(durable(b(BucketLiveTVStatus, 0, "Each IPTVProvider's snapshot, written by the Live TV executor.")), LiveTVStatusMaxBytes, livetvstatus.MaxValue)` with `LiveTVStatusMaxBytes int64 = 64 << 20`.
  - `type livetvstatus.Snapshot` (and the state types), JSON-tagged, identical fields to today's `tuner.Snapshot`.
  - `type livetvstatus.Record struct { schema.RecordHeader; Provider types.NamespacedName; ObservedAt metav1.Time; Digest string; Snapshot Snapshot; ChannelsDropped int }`
  - `func livetvstatus.Spec() records.Spec[*Record]` (Remediation `"livetv-status"`, Schema `"livetv-status/v1"`, `MaxValue = 256 << 10`, `KeyOf` the provider UID).
  - `type livetvstatus.Publisher struct { W *records.Writer[*Record]; Now func() time.Time }` with `func (p *Publisher) Publish(ctx context.Context, uid string, provider types.NamespacedName, s Snapshot) (written bool, err error)`: digest of the JSON of `s`; skip when equal to the last digest published for `uid`; cap `s.Channels` to fit `MaxValue` (drop by sorted key from the end, count in `ChannelsDropped`).
  - `func livetvstatus.Read(ctx context.Context, r *records.Reader[*Record], uid string) (Record, bool, error)`.

- [ ] **Step 1: Write the failing tests** in `status_test.go`: `TestASnapshotIsPublishedOnlyWhenItChanges` (publish twice the same snapshot → second `written == false`; change `TunersInUse` → `true`), `TestARecordFitsItsBudget` (a snapshot with 5,000 channels of 64-byte names → stored value ≤ `256<<10`, `ChannelsDropped > 0`; 469 channels → `ChannelsDropped == 0`), `TestARecordRoundTrips` (publish then `Read` gives back the snapshot), on a `membus` KV.
- [ ] **Step 2: Run** `go test ./pkg/iptv/livetvstatus/ -run 'TestASnapshot|TestARecord' -count=1` — Expected: FAIL (package does not exist).
- [ ] **Step 3: Implement** the package, the move with aliases in `tuner` (`type Snapshot = livetvstatus.Snapshot`, …), the bucket constant and topology entry.
- [ ] **Step 4: Run** the tests, then `go test ./app/livetv/... ./pkg/events/... ./pkg/iptv/... -count=1` — Expected: PASS (the aliases keep every caller compiling).
- [ ] **Step 5: Commit** by pathspec.

> **Revised 2026-12-02 (the architect's ruling, after Task 1):** the executor
> cannot take its blocks from `status.blocks` -- the controller publishes a
> planned block only once the tuner serves it (the 2026-11-04 hold-back), and
> a block's numbers are not in status. The manager now writes each provider's
> **whole tuner Config, credentials left out, as a plan record**; the executor
> reads that record and the Secret it names, and nothing else: no IPTV
> custom-resource cache, no `Build` of its own. Tasks 2 to 7 below replace the
> first draft's 2 to 6; Task 1 is amended in Task 2 (no TTL, no refresh, the
> applied plan and a plan error in the record).

### Task 2: The Config and the plan record, where both binaries link them

**Files:**
- Create: `app/livetv/tunerconfig/{config.go,plan.go,plan_test.go}`
- Modify: `app/livetv/tuner/config.go` and its callers (the Config types and their pure methods move; `tuner` keeps aliases), `app/livetv/tuner/render.go` (`Snapshot.Plan`), `pkg/iptv/livetvstatus/status.go` (+ test), `pkg/events/records.go` (+ the two topology pin tests)

**Interfaces:**
- Produces:
  - `tunerconfig.Config`, `PlexConfig`, `BlockConfig`, `ChannelConfig`, `GuideSourcesConfig`, `DeviceEndpoint`, `GuideName` (moved); `Config.Plan string`, the digest of the plan record a Config came from ("" in process).
  - `const events.BucketLiveTVPlans = "clustarr-livetv-plans"`, 64 MiB, 512 KiB a value, **no TTL**; `BucketLiveTVStatus` loses its TTL too and `livetvstatus.Refresh` goes.
  - `type tunerconfig.SecretRefs struct { Namespace, Account string; PlexGuide, GuideSources *KeyRef }`, `type KeyRef struct { Name, Key string }`.
  - `type tunerconfig.Plan struct { schema.RecordHeader; Version int; Digest string; Secrets SecretRefs; Removed bool; Config []byte }` (`Config` is the gzip of the Config's JSON, its four credential fields blank); `const PlanVersion = 1`; `var ErrUnknownVersion`.
  - `func tunerconfig.Encode(provider schema.Ref, c Config, refs SecretRefs) (*Plan, error)`, `func (p *Plan) Decode() (Config, error)` (sets `Config.Plan = p.Digest`), `type Credentials struct { Username, Password, PlexToken, PlexTokenError, GuideToken, GuideTokenError string }`, `func (c Config) WithCredentials(Credentials) Config`.
  - `func tunerconfig.PlanSpec() records.Spec[*Plan]`, `func PlanKey(types.NamespacedName) string` (keyed by namespace and name: a reconcile of a deleted provider has no UID).
  - `type tunerconfig.Planner struct { W *records.Writer[*Plan]; Now func() time.Time }`: `Publish(ctx, provider schema.Ref, c Config, refs SecretRefs) (digest string, written bool, err error)` (written only when the digest differs from the record's), `Withdraw(ctx, key types.NamespacedName) error` (a record with `Removed`, written once).
  - `livetvstatus.Snapshot.Plan string` (the Plan of the Config the last render was built from); `livetvstatus.Record.PlanError string`; `Publisher.Publish(ctx, provider, Report{Snapshot, PlanError})`.

- [ ] **Step 1: Write the failing tests**: `TestAPlanCarriesTheWholeConfigAndNoCredential` (a Config with every field set by reflection survives Encode/Decode/WithCredentials unchanged; the record's inflated bytes hold none of the credential values; a string field whose name says Username, Password or Token is blank on the wire), `TestAPlanIsWrittenOnlyWhenItChanges` (also across a restarted Planner), `TestAPlanFitsItsBudget` (749 channels as talos holds them under 64 KiB; 5,000 under 512 KiB; one that cannot fit is `records.ErrTooLarge`, never a cut Config), `TestAnUnknownPlanVersionIsRefused`, `TestAWithdrawnPlanIsWrittenOnce`; in `livetvstatus`: the quiet-rewrite test goes, `TestAPlanErrorIsAChange`.
- [ ] **Step 2: Run** `go test ./app/livetv/tunerconfig/ ./pkg/iptv/livetvstatus/ -count=1` -- Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./app/livetv/... ./pkg/events/ ./pkg/iptv/... -count=1` -- Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 3: The executor's core

**Files:**
- Create: `app/livetv/executor/{executor.go,executor_test.go}`
- Modify: `app/livetv/tuner/tuner.go` (`Options.OnAuthFailure`), `pkg/obs/logging/subsystems.go` (`livetv.executor`), `pkg/obs/metrics`, `docs/observability.md`

**Interfaces:**
- Consumes: Task 2's `Plan`, `PlanSpec`, `Credentials`; Task 1's `Publisher`.
- Produces:
  - `type executor.Tuner interface { Apply(tunerconfig.Config); Remove(types.NamespacedName); Snapshot(types.NamespacedName) (livetvstatus.Snapshot, bool) }`.
  - `type executor.Runner struct { Plans events.KV; Secrets SecretGetter; Tuner Tuner; Status *livetvstatus.Publisher }`, `type SecretGetter func(ctx context.Context, namespace, name string) (map[string][]byte, error)`.
  - `func (r *Runner) Start(ctx context.Context) error`: one watch of the plans bucket; a plan → read its Secrets → `Tuner.Apply`; `Removed` → `Tuner.Remove`; an unknown version or an unreadable Secret → nothing applied, the reason in the status record's `PlanError`, logged once per plan digest, counted in `clustarr_livetv_plans_refused_total{reason}`.
  - `func (r *Runner) Changed(key types.NamespacedName)` (the tuner's `Notify` and `NotifyTuners`): publishes the provider's status record. `func (r *Runner) AuthFailed(key types.NamespacedName)`: reads the plan's Secrets again and applies.

- [ ] **Step 1: Write the failing tests** on a `membus` KV with a recording tuner: `TestAPlanIsAppliedWithItsCredentials`, `TestAWithdrawnPlanRemovesTheProvider`, `TestASwappedAccountIsReadAtOnce` (review focus 1: a plan naming another Secret applies the new credentials, never the old), `TestAnUnreadableSecretKeepsWhatIsServed` (no Apply; `PlanError` published; the next plan with a readable Secret applies), `TestAPlanOfAnotherVersionIsRefusedOnce`, `TestARestartedExecutorAppliesEveryPlanOnRecord`, `TestATunersChangeIsPublished`, `TestAnAuthFailureReadsTheSecretAgain`.
- [ ] **Step 2: Run** `go test ./app/livetv/executor/ -count=1` -- Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./app/livetv/... -count=1` -- Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 4: The manager's controllers on the records

**Files:**
- Create: `app/livetv/statussource/{source.go,source_test.go}`
- Modify: `app/livetv/controller/iptvprovider/{reconciler.go,config.go,blocks.go,status.go}`, `app/livetv/controller/iptvchannel/reconciler.go`, `app/livetv/controller/lineup/reconciler.go`, `app/livetv/manager/register.go`, the raw-source recovery list in `internal/cli/manager` (`TestEveryRawSourceSaysHowARestartRecoversItsWakes`)

**Interfaces:**
- Consumes: Task 2's `Planner`; Task 3's `Runner` (run in the manager's process for this task, over the tuner the manager still holds, so the manager is whole after it).
- Produces:
  - `type statussource.Source struct`: one watch of the status bucket; holds each provider's latest record; `Snapshot(types.NamespacedName) (livetvstatus.Snapshot, bool)`, `Record(key) (livetvstatus.Record, bool)`, `Channel(key, object) (ChannelView, bool)`; it is a `source.Source` raising a `GenericEvent` per written record, whose `Start` returns once the bucket's current records are held, so no controller reads an empty source at a start.
  - `iptvprovider.Reconciler`: `Tuner` becomes `Plans interface { Publish(...); Withdraw(...) }` and `Status interface { Snapshot(...) }`; the hold-back publishes the planned blocks only when the record's `Snapshot.Plan` is the digest just published and every planned device is served.
  - `lineup.Reconciler.Entries func(ctx, key) ([]m3u.Entry, bool, error)` over `livetvstore.PlaylistObject(key)` and `filter.Candidates`.

- [ ] **Step 1: Write the failing tests**: `TestProviderStatusComesFromTheRecord`, `TestAWrittenRecordWakesTheProvider`, `TestAPlanIsPublishedOnlyOnceItsDigestIsServed` (planned devices served under an older plan digest -> the published blocks stay; under this digest -> they are published), `TestADisabledOrDeletedProviderWithdrawsItsPlan`, `TestTheLineupReadsThePlaylistObject`, `TestARestartedManagerReadsTheLatestRecord` (review focus 5).
- [ ] **Step 2: Run** `go test ./app/livetv/... -count=1` -- Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./app/livetv/... ./internal/cli/manager/... -count=1` -- Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 5: `ExecutorReporting`

**Files:**
- Modify: `api/clustarr/v1alpha1/iptvprovider_types.go` (condition type `ExecutorReporting`), `app/livetv/controller/iptvprovider/{reconciler.go,status.go}`; Create `app/livetv/controller/iptvprovider/executor_test.go`

**Interfaces:**
- Produces: `iptvprovider.Reconciler.Executor func(ctx context.Context) (ready bool, since time.Time, err error)`, reading the EndpointSlices labelled `kubernetes.io/service-name=<release>-livetv` through the cache (a watch on them raises the providers); `const executorGrace = 2 * time.Minute`. The condition is also `False`, reason `PlanNotApplied`, while the record carries a `PlanError`.

- [ ] **Step 1: Write the failing test** `TestTheExecutorIsReportedDownOnlyAfterItsGrace` (review focus 2): endpoints ready -> `True`; zero ready for 90 s -> still `True` and `RequeueAfter == 30s`; for 121 s -> `False`, reason `NoReadyEndpoints`, every other status value kept; ready again -> `True`; and `TestAPlanTheExecutorRefusedIsReported`.
- [ ] **Step 2: Run** -- Expected: FAIL.
- [ ] **Step 3: Implement** (a one-shot `RequeueAfter` to the grace's end; no ticker).
- [ ] **Step 4: Run** `go test ./app/livetv/... -count=1`, `make generate manifests` -- Expected: PASS, the CRD regenerated.
- [ ] **Step 5: Commit** (with the regenerated CRD and apply configurations).

### Task 6: `cmd/livetv`

**Files:**
- Create: `cmd/livetv/main.go`, `internal/cli/livetv/{command.go,run.go,options.go,run_test.go}`
- Modify: `app/livetv/tuner/tuner.go` (serve the persisted render at a start), `Makefile` (`build`)

**Interfaces:**
- Consumes: Task 3's `Runner`.
- Produces: flags `--livetv-bind-address` (default `:5004`), `--metrics-bind-address` (`:8080`), `--health-probe-bind-address` (`:8081`); readiness = the tuner listening and the plans watch caught up. The binary holds a bus connection, the livetv object store and a client-go clientset for `secrets` `get`: no controller-runtime manager, no informer, no lease. `tuner.(*Tuner).Start` serves each provider's persisted render before its first render completes.

- [ ] **Step 1: Write the failing tests**: `TestAStartServesThePersistedLineup` (review focus 4: a store holding a render record and its lineup -> `GET /hdhr/<id>/lineup.json` answers it before any fetch, within 10 s), `TestTheExecutorLinksNoManagerCode` (`go list -deps ./cmd/livetv` holds no `app/remediation`, no `app/catalog`, no `controller-runtime/pkg/manager`, no `pkg/library/readwrite`, no ffgo or purego), `TestTheExecutorStartsAsItsCommandBuildsIt` (the wiring `run` builds, over membus and a fake clientset: a plan on record is served).
- [ ] **Step 2: Run** -- Expected: FAIL.
- [ ] **Step 3: Implement** the binary, the subsystem literal's entry point, `automemlimit`.
- [ ] **Step 4: Run** the tests and `make build` -- Expected: PASS, `bin/livetv` built.
- [ ] **Step 5: Commit.**

### Task 7: The manager lets go of the tuner

**Files:**
- Modify: `app/livetv/manager/register.go` (no `tuner.New`, no in-process `Runner`, no `leaderendpoint.Publisher`), `internal/cli/manager/options.go` (drop `--livetv-bind-address`); Delete: `app/livetv/leaderendpoint/`; Create `test/guards/livetvsplit_test.go`

- [ ] **Step 1: Write the failing test** `TestTheManagerLinksNoTuner`: `go list -deps ./cmd/manager` holds no `app/livetv/tuner`, `app/livetv/relay`, `app/livetv/executor` or `pkg/offheap`.
- [ ] **Step 2: Run** `go test ./test/guards/ -run TestTheManagerLinksNoTuner -count=1` -- Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./app/livetv/... ./internal/cli/manager/... ./test/guards/... -count=1` -- Expected: PASS (bar the waived `TestForbidigoRejectsStatusWrites`).
- [ ] **Step 5: Commit.**

### Task 8: The chart, the image and the role

**Files:**
- Modify: `images/Dockerfile.clustarr` (build `/out/livetv` from `./cmd/livetv`), `Makefile` (`build` target, `RBAC_ROLES += livetv`, `RBAC_PATHS_livetv := ./internal/cli/livetv/...`), `charts/clustarr/templates/deployments.yaml` (a `livetv` workload: `image.livetv`, one replica, `Recreate`, its ports, no chart label), `charts/clustarr/templates/_helpers.tpl` (`clustarr.managerPorts` loses the tuner port; `clustarr.livetvPorts`), `charts/clustarr/templates/livetv-service.yaml` (a selector on the executor's pods), `livetv-networkpolicy.yaml` (selects the executor), `rbac.yaml` (the executor's ServiceAccount and a namespace Role for Secrets `get`, nothing else), the ServiceMonitor template (a scrape target for the executor's metrics port, the `clustarr_livetv_*` series' new home), `values.yaml`, `values.schema.json`, `test/guards/livetv/*`

**Interfaces:** values `image.livetv.{repository,tag}` (tag defaults to `image.clustarr.tag`), `livetv.resources` (left empty: E2 sets them from measurements).

- [ ] **Step 1: Write the failing test** in `test/guards/livetv`: the NetworkPolicy, the Service selector and the workload's ports name the executor's pods and port; the executor's pod template carries no `helm.sh/chart` label; its Role grants `secrets` `get` only.
- [ ] **Step 2: Run** `go test ./test/guards/livetv/ -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement**; `make manifests`; `helm template` renders one `clustarr-livetv` Deployment and the Service with a selector.
- [ ] **Step 4: Run** the guards, `helm lint --strict charts/clustarr`, `make brand-gate` — Expected: PASS.
- [ ] **Step 5: Commit** (with `config/` regenerated).

### Task 9: Proven on kind

**Files:**
- Create: `test/e2e/livetv_executor_test.go`; Modify: `hack/e2e.sh` if the executor image needs loading

**Interfaces:** none.

- [ ] **Step 1: Write the e2e test** `TestTheExecutorServesWhatPlexReads`: an IPTVProvider against the e2e IPTV fixture → provider status `blocks[].uri` and `dvr.guideURI` unchanged in form; `GET` each from inside the cluster answers; cluster-plex's watch reads the same `lineupHash`/`guideHash`; `kubectl delete pod` the executor → `GET /hdhr/<id>/lineup.json` answers the previous lineup within 10 s of the new pod's start; `ExecutorReporting` stays `True` across that roll.
- [ ] **Step 2: Run** `make e2e` — Expected: PASS.
- [ ] **Step 3: Commit.**

> **As built, 2026-12-02 (tasks 1 to 8 and 10):** 8aae04cc (1), 74285a12 (2),
> 5d1f6771 (3), 49720ab9 (4), e615dffc (5), 0fc0395b (the architect's
> follow-ups: a plan that changes nothing served is named at once; the plan's
> size, a cut status record and an unstorable playlist are said), 6d2b7008
> (6 to 8, one commit: the manager without the tuner is only deployable with
> the chart's executor). The binary is one `cmd/livetv/main.go`, as
> `cmd/markers` is, not `internal/cli/livetv`; "serve the persisted render at
> a start" needed no code (`TestAProviderStartsFromItsCache` already pins
> it); the executor's Role is hand-written in `config/rbac` and the chart,
> not generated. Task 9 (kind) is not done.

### Task 10: The records

**Files:**
- Modify: `CLAUDE.md` (Services: six binaries, `cmd/livetv`), `docs/claude/overview.md`, `docs/claude/invariants.md` (the executor writes no Kubernetes object; its Secret access), `docs/claude/livetv.md`, `docs/adr/0018-*.md` (a sixth binary, as ADR-0025 part 8 amends), `docs/claude/status.md`.

- [ ] **Step 1: Update** each record; keep CLAUDE.md under 300 lines.
- [ ] **Step 2: Run** `make brand-gate` — Expected: PASS.
- [ ] **Step 3: Commit.**
