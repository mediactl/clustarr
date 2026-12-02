# Live TV Executor (E1) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move the Live TV tuner, relay and render out of `cmd/manager` into a sixth binary, `cmd/livetv`, leaving the three IPTV controllers in the manager as the only writers of IPTV status.

**Architecture:** The executor reads IPTVProvider/IPTVChannel through a read-only cache and each provider's Secrets by name, builds the tuner's `Config` with a package both binaries link, runs the tuner as today, and publishes each provider's snapshot as a record in a KV bucket of its own (written on digest change). The manager's controllers read that record instead of the in-process tuner, wake on a watch of the bucket, read lineup candidates from the `playlist/` object, and set `ExecutorReporting` from the executor's EndpointSlice. The `livetv` Service keeps its name and port and gains a selector.

**Tech Stack:** Go, controller-runtime (manager side only), NATS KV through `pkg/records`, Helm chart `charts/clustarr`, kind e2e (`test/e2e`).

**Spec:** `docs/superpowers/specs/2026-12-02-livetv-executor-design.md` (§3, §5 wave E1); ADR-0025 part 8.

## Global Constraints

- GPL-3.0 header (`hack/boilerplate.go.txt`) on every new Go file.
- The manager is the only writer of every CR and Secret; the executor writes no Kubernetes object (CLAUDE.md, "Invariants").
- Every entry point names its subsystem first with a literal listed in `logging.Subsystems`: `livetv.executor` for the new binary.
- Metrics keep their `clustarr_livetv_*` names; new ones use the `clustarr_` prefix and get a row in `docs/observability.md`.
- Every binary imports `automemlimit`; no `automaxprocs`.
- `cmd/livetv` is built into the static `clustarr` image (`CGO_ENABLED=0`); it links no ffgo, purego or ONNX.
- Executor access: IPTVProvider and IPTVChannel get/list/watch; Secrets `get` only, namespace-scoped, read by name, uncached (no `list`, no `watch`).
- One replica, `Recreate`. Service name `<release>-livetv` and port 80 unchanged; `status.address`, `blocks[].uri`, `dvr.guideURI` unchanged.
- The status record: bucket `clustarr-livetv-status`, one key per provider UID, written only when the snapshot's digest changes, at most 256 KiB a value.
- `ExecutorReporting` goes `False` after 2 minutes with zero ready executor endpoints; one-shot `RequeueAfter`, no ticker, no heartbeat.
- The executor has its own image tag value `image.livetv` and no `helm.sh/chart` label in its pod template.
- Commits by pathspec (`git add` new files first); never `go mod tidy` in the shared checkout; `make manifests` after RBAC markers; `make brand-gate` passes.

## Review Focus

1. **A provider swapped to another account** (`spec.credentialsRef` changed): the executor reads the new Secret at once and reconnects; it never serves the old account's streams. Pinned in Task 2.
2. **An executor roll shorter than the grace:** `ExecutorReporting` never flaps to `False`; an outage longer than 2 minutes sets it once and clears it when endpoints return. Pinned in Task 4.
3. **A provider with thousands of channels:** the record stays under 256 KiB (channels capped, the cap counted), and a write is never refused for size. Pinned in Task 1.
4. **The executor restarting with no network to the provider:** Plex still gets the last lineup and guide within 10 s from the persisted render. Pinned in Task 5 and proven in Task 8.
5. **The manager restarting while the executor runs:** provider status after the restart reads the latest record, not an empty one, with no wake lost. Pinned in Task 3.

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

### Task 2: The tuner's config from the CR, in a package both binaries link

**Files:**
- Create: `app/livetv/tunerconfig/build.go`, `app/livetv/tunerconfig/build_test.go`
- Modify: `app/livetv/controller/iptvprovider/config.go` (its `resolve`, `resolveAccount`, `plexToken`, `buildConfig` call into `tunerconfig`), `app/livetv/controller/iptvprovider/blocks.go` (`tunerBlocks` moves)

**Interfaces:**
- Produces:
  - `func tunerconfig.Resolve(ctx context.Context, secrets client.Reader, p *clustarrv1.IPTVProvider) (Resolved, metav1.Condition)` — today's `resolve`, exported; `Resolved` today's `resolved`.
  - `func tunerconfig.Build(p *clustarrv1.IPTVProvider, res Resolved, channels []clustarrv1.IPTVChannel) (tuner.Config, bool)` — blocks taken from `p.Status.Blocks` (`BlocksFromStatus`), `false` when the provider is disabled, invalid, or has no blocks yet.
  - `func tunerconfig.BlocksFromStatus(bs []clustarrv1.BlockStatus) []tuner.BlockConfig`.
  - `func tunerconfig.CredentialsChanged(old, cur *clustarrv1.IPTVProvider) bool` — `credentialsRef` or generation moved.

- [ ] **Step 1: Write the failing tests**: `TestTheExecutorsConfigIsTheManagersConfig` — for the controller's existing fixtures, the manager's `buildConfig(p, tunerBlocks(pl), res, channels)` equals `tunerconfig.Build(p', res, channels)` where `p'` is `p` after `writeStatus` (its `status.blocks` written from `pl`); `TestASwappedAccountIsReadAgain` (`CredentialsChanged` true for a `credentialsRef` change and a generation change, false for a status-only change).
- [ ] **Step 2: Run** `go test ./app/livetv/tunerconfig/ -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement**; the manager's controller keeps the same behaviour through the moved functions.
- [ ] **Step 4: Run** `go test ./app/livetv/... -count=1` — Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 3: The manager reads the record

**Files:**
- Create: `app/livetv/statussource/source.go` (a `source.TypedSource` over the bucket's KV watch raising `GenericEvent`s), `app/livetv/statussource/source_test.go`
- Modify: `app/livetv/controller/iptvprovider/{reconciler.go,blocks.go,status.go}`, `app/livetv/controller/iptvchannel/reconciler.go`, `app/livetv/controller/lineup/reconciler.go`, `app/livetv/manager/register.go`, `internal/cli/manager/` raw-source recovery list (`TestEveryRawSourceSaysHowARestartRecoversItsWakes`)

**Interfaces:**
- Consumes: Task 1's `livetvstatus.Read`, `records.NewReader`; Task 2's `tunerconfig.Resolve`.
- Produces:
  - `iptvprovider.Reconciler` loses `Tuner`; gains `Status func(ctx context.Context, uid string) (livetvstatus.Record, bool, error)`. `iptvchannel.Snapshots` is satisfied by a `statusChannels` adapter reading the same record (`Channel(key, object) (tuner.ChannelView, bool)` derived from `Record.Snapshot.Channels`).
  - `lineup.Reconciler.Entries` becomes `func(ctx context.Context, key types.NamespacedName) ([]m3u.Entry, bool, error)`, implemented by reading `livetvstore.PlaylistObject(key)` and `filter.Candidates(entries, filters)` with the provider's filters.
  - `statussource.New(bus events.Bus, toKey func(uid string) (types.NamespacedName, bool)) source.Source` — the recovery note: "the IPTV controllers' informers list every provider at a start and each reconcile reads the latest record".

- [ ] **Step 1: Write the failing tests**: `TestProviderStatusComesFromTheRecord` (a record in a membus bucket → the provider's status blocks carry its `LineupHash`/`GuideHash`, as today's snapshot test asserts), `TestAWrittenRecordWakesTheProvider` (a write to the bucket raises one `GenericEvent` for the provider), `TestTheLineupReadsThePlaylistObject` (a `playlist/` object with entries → the candidates the filters admit), `TestARestartedManagerReadsTheLatestRecord` (two records written before the controller starts → status from the later one).
- [ ] **Step 2: Run** `go test ./app/livetv/... -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement**; in this task the tuner still runs in the manager, publishing through Task 1's `Publisher` (a `tuner.Options.Publish` hook called where `Notify` was), so the manager is whole after the task.
- [ ] **Step 4: Run** `go test ./app/livetv/... ./internal/cli/manager/... -count=1` — Expected: PASS.
- [ ] **Step 5: Commit.**

### Task 4: `ExecutorReporting`

**Files:**
- Modify: `api/clustarr/v1alpha1/iptvprovider_types.go` (condition type constant `IPTVProviderConditionExecutorReporting = "ExecutorReporting"`), `app/livetv/controller/iptvprovider/{reconciler.go,status.go}`; Create `app/livetv/controller/iptvprovider/executor_test.go`

**Interfaces:**
- Produces: `iptvprovider.Reconciler.Executor func(ctx context.Context) (readySince, downSince time.Time, err error)`, reading the EndpointSlices labelled `kubernetes.io/service-name=<release>-livetv` through the cache (a watch on EndpointSlices raises the providers); `const executorGrace = 2 * time.Minute`.

- [ ] **Step 1: Write the failing test** `TestTheExecutorIsReportedDownOnlyAfterItsGrace`: endpoints ready → condition `True`; zero ready for 90 s → still `True` and `RequeueAfter == 30s`; for 121 s → `False` with reason `NoReadyEndpoints`, status values kept with their `observedAt`; ready again → `True`.
- [ ] **Step 2: Run** — Expected: FAIL.
- [ ] **Step 3: Implement** (one-shot `RequeueAfter` to the grace's end; no ticker).
- [ ] **Step 4: Run** `go test ./app/livetv/... -count=1`, `make generate manifests` — Expected: PASS, CRD regenerated.
- [ ] **Step 5: Commit** (with the regenerated CRD and apply configurations).

### Task 5: `cmd/livetv`

**Files:**
- Create: `cmd/livetv/main.go`, `internal/cli/livetv/{command.go,run.go,options.go,run_test.go}`, `app/livetv/executor/{executor.go,executor_test.go}` (the read-only reconciler that applies each provider to the tuner)
- Modify: `pkg/obs/logging/subsystems.go` (`livetv.executor`), `app/livetv/tuner/tuner.go` (serve the persisted render at start)

**Interfaces:**
- Consumes: Task 1's `Publisher`, Task 2's `tunerconfig`.
- Produces:
  - `executor.Reconciler{Reader client.Reader; Secrets client.Reader; Tuner *tuner.Tuner}` reconciling IPTVProvider (read-only): `Resolve` + `Build` → `Tuner.Apply` or `Tuner.Remove`; re-reads the Secret when `CredentialsChanged` or the tuner reports an authentication failure (`tuner.Options.OnAuthFailure func(types.NamespacedName)`).
  - Flags: `--livetv-bind-address` (default `:5004`), `--metrics-bind-address` (`:8080`), `--health-probe-bind-address` (`:8081`); readiness = the tuner listening and each provider's loop alive.
  - `tuner.(*Tuner).Start` loads each provider's persisted render record (`render/<ns>/<name>`) and serves its lineup and guide before the first render completes.

- [ ] **Step 1: Write the failing tests**: `TestTheExecutorAppliesEveryEnabledProvider` (fake client with two providers, one disabled → `Apply` once, `Remove` once), `TestASwappedSecretIsReadAgain` (credentialsRef change → the new password in the next `Config`), `TestAStartServesThePersistedLineup` (a store holding a render record and its lineup → `GET /hdhr/<id>/lineup.json` answers it before any fetch, within 10 s), `TestTheExecutorLinksNoManagerCode` (`go list -deps ./cmd/livetv` contains no `app/remediation`, no `app/catalog/controller`, no `ffgo`/`purego`).
- [ ] **Step 2: Run** `go test ./app/livetv/executor/ ./internal/cli/livetv/ ./app/livetv/tuner/ -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement** the binary (controller-runtime manager without leader election, cache limited to IPTVProvider/IPTVChannel, a client for Secrets with `cache.Options.ByObject` excluding them), the persisted-render serve, the subsystem literal, `automemlimit`.
- [ ] **Step 4: Run** the tests and `make build` — Expected: PASS, `bin/livetv` built.
- [ ] **Step 5: Commit.**

### Task 6: The manager lets go of the tuner

**Files:**
- Modify: `app/livetv/manager/register.go` (no `tuner.New`, no `leaderendpoint.Publisher`; the controllers wired to Task 3's reader and source), `internal/cli/manager/options.go` (drop `--livetv-bind-address`), Delete: `app/livetv/leaderendpoint/`; Create `test/guards/livetvsplit_test.go`

**Interfaces:** none new.

- [ ] **Step 1: Write the failing test** `TestTheManagerLinksNoTuner`: `go list -deps ./cmd/manager` contains no `app/livetv/tuner`, `app/livetv/relay` or `pkg/offheap`.
- [ ] **Step 2: Run** `go test ./test/guards/ -run TestTheManagerLinksNoTuner -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test ./app/livetv/... ./internal/cli/manager/... ./test/guards/... -count=1` — Expected: PASS (bar the waived `TestForbidigoRejectsStatusWrites`).
- [ ] **Step 5: Commit.**

### Task 7: The chart, the image and the role

**Files:**
- Modify: `images/Dockerfile.clustarr` (build `/out/livetv` from `./cmd/livetv`), `Makefile` (`build` target, `RBAC_ROLES += livetv`, `RBAC_PATHS_livetv := ./app/livetv/executor/...`), `charts/clustarr/templates/deployments.yaml` (a `livetv` workload: `image.livetv`, one replica, `Recreate`, its ports, no chart label), `charts/clustarr/templates/_helpers.tpl` (`clustarr.managerPorts` loses the tuner port; `clustarr.livetvPorts`), `charts/clustarr/templates/livetv-service.yaml` (a selector on the executor's pods), `livetv-networkpolicy.yaml` (selects the executor), `rbac.yaml` (the executor's ServiceAccount, ClusterRole for IPTV CRs, namespace Role for Secrets `get`), the ServiceMonitor template (a scrape target for the executor's metrics port, the `clustarr_livetv_*` series' new home), `values.yaml`, `values.schema.json`, `test/guards/livetv/*`

**Interfaces:** values `image.livetv.{repository,tag}` (tag defaults to `image.clustarr.tag`), `livetv.resources` (left empty: E2 sets them from measurements).

- [ ] **Step 1: Write the failing test** in `test/guards/livetv`: the NetworkPolicy, the Service selector and the workload's ports name the executor's pods and port; the executor's pod template carries no `helm.sh/chart` label; its Role grants `secrets` `get` only.
- [ ] **Step 2: Run** `go test ./test/guards/livetv/ -count=1` — Expected: FAIL.
- [ ] **Step 3: Implement**; `make manifests`; `helm template` renders one `clustarr-livetv` Deployment and the Service with a selector.
- [ ] **Step 4: Run** the guards, `helm lint --strict charts/clustarr`, `make brand-gate` — Expected: PASS.
- [ ] **Step 5: Commit** (with `config/` regenerated).

### Task 8: Proven on kind

**Files:**
- Create: `test/e2e/livetv_executor_test.go`; Modify: `hack/e2e.sh` if the executor image needs loading

**Interfaces:** none.

- [ ] **Step 1: Write the e2e test** `TestTheExecutorServesWhatPlexReads`: an IPTVProvider against the e2e IPTV fixture → provider status `blocks[].uri` and `dvr.guideURI` unchanged in form; `GET` each from inside the cluster answers; cluster-plex's watch reads the same `lineupHash`/`guideHash`; `kubectl delete pod` the executor → `GET /hdhr/<id>/lineup.json` answers the previous lineup within 10 s of the new pod's start; `ExecutorReporting` stays `True` across that roll.
- [ ] **Step 2: Run** `make e2e` — Expected: PASS.
- [ ] **Step 3: Commit.**

### Task 9: The records

**Files:**
- Modify: `CLAUDE.md` (Services: six binaries, `cmd/livetv`), `docs/claude/overview.md`, `docs/claude/invariants.md` (the executor writes no Kubernetes object; its Secret access), `docs/claude/livetv.md`, `docs/adr/0018-*.md` (a sixth binary, as ADR-0025 part 8 amends), `docs/claude/status.md`.

- [ ] **Step 1: Update** each record; keep CLAUDE.md under 300 lines.
- [ ] **Step 2: Run** `make brand-gate` — Expected: PASS.
- [ ] **Step 3: Commit.**
