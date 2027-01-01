# Clustarr record: Status and history

Moved verbatim out of CLAUDE.md on 2026-11-17 (owner: keep CLAUDE.md to the rules most tasks need). CLAUDE.md is the
short core and says when to read this file; new decisions, dated owner rulings and incident notes for this area are
recorded here.

## Status

Pre-alpha, and it reconciles. Since the manager/agent split (2026-10-06/07,
below) the services run as one `cmd/manager`, one `cmd/agent` per domain,
`cmd/ui`, `cmd/markers` and `cmd/transcode`. Until then every service --
`catalog`, `import`, `index`, `grab`, `transcode`, `caption` and `ui` --
registered every controller, worker and server behind its role flags of one
`clustarr` binary, and `clustarr all` stood every service up in one process
(controller roles only for `grab` and `transcode`, so it never downloaded or
transcoded). The paragraphs below are history in the order it happened, and
keep the names of their time.

M0 (done): the 29 CRDs across five groups, `pkg/events` (NATS and in-memory
behind one contract suite), `pkg/k8s`, the binary, manifests, chart and images.

Phase A (done): `pkg/obs` (`logging`, `tracing`, `metrics`, `obs.Bootstrap`),
`docs/observability.md`, the `LibraryScan` kind and `import` skeleton,
`pkg/pipeline` and the `ui` skeleton; all services wired into the binary.

Phase B (done): the library layer, thirteen pure-Go packages (only
`api/common/v1alpha1` shared types; `pkg/quality` alone reads catalog CRD
types). `release` (rls-based parser for every kind, batch ranges, id tokens,
130-title corpus); `quality` (vendored TRaSH corpus, all 2,791 regexes compile
under regexp2, 66 embedded formats proven byte-identical, 13 built-in profiles,
Match/Score, FromCRD, upgrade decision); `naming` (four dialects); `mediainfo`
(two-call ffprobe, HDR/DV, ProbeHash, MovieHash); `transcode` (argv goldens,
runner, cleanup, verify); `torznab`/`newznab`; `cardigann` (v11, 25 filters,
five logins, HTML/JSON/XML); `subtitles` (Bazarr scoring, cue-aware
post-processing, OpenSubtitles, Gestdown, embedded); `metadata` (six clients);
`importlist` (five lists, Dedupe, ApplySyncLevel); `fsops`/`ratelimit`.
Fixtures under `test/data/<pkg>/`, no network in tests, ffmpeg tests skip
without it.

Phase C (done): M1 catalog core and library rescan — the first phase that
reconciles. `catalog` controllers for Movie, Series, Episode, MediaFile,
RootFolder, QualityProfile (a `Bootstrap` runnable seeds the 13 TRaSH
built-ins), DelayProfile, MetadataProvider and Search; the metadata gateway
(registry over Phase B's clients, RPC plus work queue, L1 memory + L2 NATS KV);
`pkg/decision` (`Evaluate`/`Rank`) over `quality.Profile`; the search, grab (KV
lease, delay profiles) and RSS-matcher workers and the wanted cron. `import`
controllers for LibraryScan, the RootFolder schedule and ImportExclusion, plus
the rescan worker under the never-guess rule. Traces now cross the bus in
production (`pkg/events` hooks; every `run.go` passes
`k8s.WithBusHooks(obs.BusHooks())` to `k8s.ConnectBus`, AST-guarded); RBAC
generates from controller markers, with a byte-for-byte test holding the
chart's copy to it; readiness is per-service and runs on every replica, not
only the leader; `test/e2e`, `config/e2e`, the fixture image and `hack/e2e.sh`
land scenarios 5, 7 and 8 on kind.

Phase D1 (done): M2 indexers — `index` controllers for `Indexer`,
`IndexerDefinition` and `IndexerProxy`; the caps probe with its 12-hour
refresh (`capsTTL`, `app/indexer/controller/indexer/controller.go`); the
health/backoff escalation ladder in `app/indexer/status/health.go` (Prowlarr's
ten-rung `EscalationBackOff` periods, 0s to 24h, with a 15-minute startup
grace); the SQLite FTS5 release index (`pkg/relindex`, external-content FTS5,
pure-Go `modernc.org/sqlite`, no cgo); the federated search
(`app/indexer/search`) with its dedupe (infohash, then per-indexer
`(indexer, guid)`) and the KV-backed query-limit window
(`clustarr-indexer-limits`); the RSS poll worker and release firehose
(`app/indexer/worker/rss`); the three RPC verbs `rpc.index.search|download|query`
that make `app/catalog/worker/search`'s calls reach a real server for the first
time; `app/indexer/status` as the single declaration of each field manager's
owned set (`ControllerFields`/`WorkerFields`). E2E scenario 17
(`test/e2e/indexer_test.go`, against the Torznab fixture under
`test/fixtures/torznabstub/`) is written — Indexer health and caps, ranked
federated search, the release firehose, failure backoff — but has **never
been executed against a kind cluster**; that and `make e2e` generally are
deferred by explicit user instruction — first until D1–D3 were in, then
through E–G to Phase H — not by oversight. Reconciles against envtest; not
proven end to end.

Phase D2 (done): M3 downloads and import — `grab` and `import`'s
file-import worker. `pkg/download/torrent` over `anacrolix/torrent`
(idempotent `Add` on the infohash, `Resume`/`SetSeedCriteria` no-ops on an
already-satisfied state, anacrolix state mapped onto `download.Status`);
`pkg/download/usenet` over `Tensai75/nntp` plus pure-Go `javi11/rapidyenc` —
`javi11/nntppool` was ruled out as cgo-only (R9), so this package writes its
own bounded connection pool, 430-failover across configured servers,
pipelining and quota accounting, then PAR2-verifies/repairs (shelling out to
`par2cmdline-turbo`, no Go module -- since 2026-10-06 ADR-0017 makes it par2go
as a library, built once a par2go release can be required) and unpacks with
`github.com/nwaples/rardecode/v2`. `app/grab/status` declares the two disjoint
field-manager sets on `Download.status` — `ControllerFields`
(`k8s.ManagerGrab`, nine fields) and `EngineFields`
(`k8s.ManagerGrabEngine`, twenty-three then, twenty-five since gap fix
Y2 added `engineFailureReason` and `seedGoalReached`, twenty-six since Z1
added `healthPaused`) — and `Patch` refuses any other
manager. `app/grab/controller/downloadclient` reconciles `DownloadClient` into
its engine workload (a `StatefulSet` per torrent client, a `Deployment` for
usenet), `DiskSpaceOK` and the blocklist sweep.
`app/grab/controller/download` picks a `ClientRef`, waits for `EngineReady`,
pins the choice into `status.engine` once and never recomputes it, and runs
the `removeDataOnDelete` finalizer. `app/grab/engine/torrent` and
`app/grab/engine/usenet` gate readiness on re-attach completing first (R4) and
write only `EngineFields` telemetry; each carries a level-driven `Reaper`
(`torrent.Reaper`, `usenet.Reaper`) that lists client transfers against
owned Downloads and removes orphans past a grace period, proved by deleting a
`Download` with the engine's watch deliberately not firing.
`app/import/worker/fileimport` consumes `ConsumerImportFile`
(`"import-fileimport"`) and creates `MediaFile`, writing only
`MediaFileSpec` per the spec/status split; it also settled the
`Download.status.import` ownership question three comments disagreed on,
onto `k8s.ManagerImport`. D2-4, D2-5 and D2-6 could not advance
`status.phase` past `Assigned` — it is `ControllerFields`, not something an
engine can write — so `grep -rn WorkFileImportSubject` found the subject
builder and the consumer but no publisher, and the phase→import handoff that
is D2's own gate could not complete until D2-8a
(`app/grab/controller/download`) added phase derivation from engine telemetry
(`Assigned`→`Queued`→`Downloading`→`Completed`→`Seeding`→`Imported`, plus
`Paused`/`Failed`/`Blocklisted`/`Removing`) and published exactly one
`schema.ImportTask` per completion. Separately, D2-8 found the grab
reconcilers, both engines, both reapers and the file-import worker
registered nowhere and wired them into `app/grab/run.go` and
`cmd/clustarr`, added `grab` to the registration guard's
`runnableServices`, and regenerated RBAC. A CEL defect found along the way
was Critical: the `Download` release-identity rule
(`api/download/v1alpha1/download_types.go`) compared five `+optional` fields
unguarded, so an absent one raised "no such key" and the apiserver rejected
the write outright — fatal for usenet, which never carries `infoHash` — for
every write after creation, including the status-only applies that are
grab's only way to report progress; fixed in `c5e86d5` by guarding every
comparison with `has()`, with `pkg/crdcheck/download_cel_test.go` as the
regression guard using a dynamic client so an absent `infoHash` stays absent
on the wire. E2E scenarios (`test/e2e/download_test.go`,
`test/e2e/import_test.go`: 1 through import, 2, 3, 4, 6) are **written and
never executed**, deferred by user instruction to Phase H.
Reconciles against envtest; not proven end to end.

Phase D3 (done): the first UI slice — the pipeline and downloads pages over
real cluster state, streamed. `ui/reader.go`'s `NewClusterReader` builds a
standalone controller-runtime `cache.Cache` (no manager, no metrics or
leader-election port); `Options.Reader` staying nil is still legal and renders
empty pages. `/readyz` now gates on cache sync while `/healthz` stays
unconditional, and `config/rbac/ui_role.yaml` is a hand-written
`get,list,watch`-only role (no `*/status`) bound to the previously-unbound
`ServiceAccount ui` (at D3; Phase G adds exactly `ui/actions`' grants).
`ui/projection`'s `Projection` replaces the old per-connection 5s poll with
one process-wide tick that lists `Download`, `TranscodeJob`,
`SubtitleRequest`, `Search` and `MediaFile`, indexes them by owner through
`metav1.OwnerReference` UID, projects `pipeline.Entry` and
`downloadv1.Download` rows, and fans both out through `Subscribe`/
`SubscribeDownloads` to every open SSE connection. `ui/views/downloads.templ`
renders all eleven `DownloadPhase` values plus a `DownloadClient` section
without panicking on a zero-value status; `GET /downloads` and
`GET /events/downloads` join the existing pipeline page and stream. The
never-writes invariant (CLAUDE.md) is now two enforced guards rather than an
accident of no RBAC grant existing (D3-4, `6597877`): `ui/guard_test.go`'s
`TestUINeverWrites` is an AST guard over every non-test file in `ui/`
rejecting a `client.Writer` selector (`Create`, `Update`, `Patch`, `Delete`,
`DeleteAllOf`, `Status`) by method name on any receiver -- it is syntactic,
not type-checked, so it over-matches rather than tracing types back to
controller-runtime's `client` package -- plus any import of `pkg/k8s`;
`cmd/clustarr/ui_rbac_test.go`'s (now `test/guards/ui_rbac_test.go`'s) `TestUIRoleGrantsOnlyReadsAndActionWrites`
(named `TestUIRoleGrantsOnlyReadVerbs` until Phase G ruling R2 narrowed both
guards to admit `ui/actions`' writes) and `TestUIRoleChartMatchesConfig`
asserted `ui_role.yaml`'s verbs were a subset of `{get,list,watch}` with no
`/status` resource, and hold the chart's copy byte-identical to it (Phase G
below narrows both). E2E scenario 14 (`test/e2e/ui_test.go`: the pipeline and
downloads pages) is **written and never executed**, deferred the same way.
Reconciles against envtest; not proven end to end.

Phase E (done): M4 transcode — `transcode`. `app/transcode/status` declares the
disjoint sets on `TranscodeJob.status` — `ControllerFields`
(`k8s.ManagerTranscode`) and a worker-owned field set for `progress`,
`result` and `stderrTail` — plus `ProfileFields`/`PatchProfile`, and `Patch`
refuses any other manager (the transcode-worker-pools plan later retired the
worker manager; see below). `app/transcode/controller/transcodeprofile`
computes `status.hash` through `app/transcode/worker.ProfileSpec`, the same
conversion the worker renders from
(`TestStatusHashChangesWithEveryRenderField` fails if a render field stops
moving it), marks the loser of two overlapping selectors with an `Overlap`
condition, and creates one TranscodeJob per selected MediaFile not already
tagged `CLUSTARR_PROFILE=<profile>@<hash>`, named `<mediafile>-<hash[:8]>` so
a re-run creates nothing. `app/transcode/controller/transcodejob` plans from the
MediaFile's stored probe (a Dolby Vision `reject` or a container change lands
as `Skipped` with a reason, rulings R1 and R8), creates a suspended `batch/v1`
Job whose `podFailurePolicy` fails on exit codes 3 and 4 and ignores
`DisruptionTarget`, unsuspends through the pure `Admit` slot scheduler, and
owns the transcode metrics, observed once per terminal transition (R9).
`app/transcode/worker` runs in the Job pod: re-probe and refuse a changed source
(exit 3), encode, verify (exit 4), then hard-link the original into the
recycle bin (`fsops.RecycleLink`) and rename the output over the source, so
the library path is never empty; a retry after a crash past the swap finds the
`CLUSTARR_PROFILE` tag and exits 0.
`TestTranscodeWorkerExitCodeReachesTheProcess` runs the real `main` to prove
the exit codes survive; at Phase E the Job ran as its own `transcode-worker`
ServiceAccount with a generated role
(`config/rbac/transcode_worker_role.yaml`); `--worker-image`,
`--worker-image-cuda` (removed 2026-10-01, ADR-0015) and `--data-claim` are
threaded through config and chart. (The gap fixes reversed two of Phase E's rulings: a container change
and `replaceSource: false` are transcoded now, ruling R-11, below. The
transcode-worker-pools plan, 2026-09-23/24, replaced this per-TranscodeJob
Job with one long-lived pool Job per (TranscodeProfile, hardware class): see
`docs/superpowers/plans/2026-09-23-transcode-worker-pools.md` and design spec
§6.4/ADR-0009. The `transcode-worker` ServiceAccount and role above are gone;
the worker became a separate, credential-less binary, `cmd/transcode` since the
split.) Defects a
future reader must know: `maxOutputToSourcePercent` was an
`int32` defaulted to `1.0`, so **every real transcode would have exited 4**;
`policy.replaceSource`/`recycleBin` could not be set false from Go and
`activeDeadline`/`resources`/`scratch` never got their defaults from a Go
client (the typed-client gotcha above); `replaceSource: false` is now rejected
by CEL rather than silently ignored. E2E scenario 12
(`test/e2e/transcode_test.go`, against an HDR10 clip generated in the fixture
image; Dolby Vision skips with a named reason, since ffmpeg alone cannot
synthesise an RPU) and scenario 1's transcode leg (skipped on the `.bin`
fixture gap) are **written and never executed**, deferred by user instruction.
Reconciles against envtest, real libx265 encodes included; not proven end to
end.

Phase F (done): M5 subtitles — `caption`. `app/caption/status` declares each
manager's set: `RequestControllerFields`/`RequestWorkerFields` behind
`PatchRequest`, `ProfileFields`, and `ProviderFields` behind a `PatchProvider`
that refuses the worker's manager — the SubtitleProvider controller is the
only writer of provider status (ruling R2), and workers record throttle, quota
and auth into the `clustarr-provider-throttle` KV bucket instead
(`app/caption/throttle`: a per-provider token bucket shared by every replica,
keys through `events.KVKeyToken`, contract-tested against a real embedded NATS
server). `SubtitleRequest.status.items` is split per leaf between the two
managers (R4), and the split needed a liveness protocol to work at all: an
item is live exactly when the controller has given it a `nextSearchAt`
(`status.IsLive`, `LiveItemKeys`); the controller creates and withdraws items,
the worker re-sends leaves only for live items and never creates one, and
`items[].state` became optional. Before that the worker re-sent every item, so
a withdrawn language could never be removed, and only `managedFields` caught
the controller claiming the worker's `state`. `pkg/subtitles` gained the
missing-subtitle `Plan` and right-to-left `SidecarName`/`ParseSidecar`;
`pkg/lang.Normalize` maps ffprobe's ISO 639-2 onto the profiles' BCP-47 — the
third instance of the language-vocabulary class, and it also fixed TVDB's
original language. The three controllers
(`app/caption/controller/subtitleprofile`, `subtitleprovider`,
`subtitlerequest`) and the fetch worker (`app/caption/worker/fetch` over
`app/caption/providerset`, never leader-elected) are registered behind
`caption`'s role flags; one `providerset.Validate` now serves controller
and worker (the two copies had drifted — a Gestdown provider with a missing
Secret reported Ready), and `app/caption/datapath` gives both one `/data`
mapping. Fixed along the way: the embedded provider claimed
hash-verifiability, so embedded tracks scored 0-1 and were never taken;
OpenSubtitles.com defaulted a private 5 req/s limiter and read JSON uncapped
(R3); a forced search was absorbed by the JetStream dedup window for up to an
hour until `events.MsgIDForForcedSubtitle` gave it an ID of its own — so fetch
MsgIDs now extend spec §6.5's `<uid>/<langKey>/<probeHash>` as a prefix, a
recorded deviation; and the `caption-worker` KEDA `ScaledObject` counted a
consumer that does not exist, so it never scaled
(`TestCaptionScaledObjectCountsTheRealFetchConsumers`; KEDA and the guard left
with the split, 2026-10-06, for the HPAs the manager owns). E2E scenario 13
(`test/e2e/subtitle_test.go`, against `test/fixtures/opensubtitlesstub` and
`gestdownstub`, both round-tripped through the real clients) and scenario 1's
subtitle leg (skipped on the `.bin` gap) are **written and never executed**,
deferred by user instruction. Reconciles against envtest; not proven end to
end.

Phase G (done): M6 parity, import lists, non-video inventory and the rest of
the UI. **Indexers.** A Cardigann definition is one more `Client` behind
`app/indexer/controller/indexer`'s `ClientCache.For` (ruling R5), so it inherits
the fan-out's dedupe, query-limit window and backoff; a `SearchBlock.Error`
match is now a `*cardigann.SearchError` (`ErrSearchFailed`) that escalates the
indexer instead of reading as "no results" (R6); sessions live in the
`clustarr-indexer-sessions` KV bucket (`SessionKey`, real-NATS contract test)
plus an owned `<indexer>-session` Secret; `IndexerProxy` http/socks5 is
applied; `cardigann.Engine` takes an injected limiter. `app/indexer/facade`
serves the Torznab facade (`/{indexer}/api`, `/{indexer}/download`,
`/search/api`) on `--facade-bind-address` (`:9696` under `clustarr all`) and
**fails closed** without a key from `--facade-api-key-secret` (created with
one random key if absent); a Search with `spec.query` runs through
`rpc.index.query`. Automatic search falls back to a title query:
`BuildSearchRequest` fills `SearchRequest.Text` from the resolved title and
`app/indexer/search` uses it only for an indexer that supports none of the
request's ids (`SearchOutcome.QueryMode` records which). That made live the
absence of any release-identity check — a text fallback could approve the
wrong film — so `pkg/decision/identity.go` now rejects `WrongItem` (ids decide
when both sides carry one; otherwise titles plus year ±1, or
season/episode/absolute/air-date) and `UnknownItem` when unevaluable, fed by
`search.MovieIdentity`/`EpisodeIdentity` at both construction sites. **Lists
and history.** `import` gains the ImportList controller and sync worker
(Trakt device flow with a `SecretTokenStore`, `status.auth` for the UI,
ImportExclusion respected); `catalog`'s `RoleHistory` starts the history
`Sink` and the `DLQProjector`, which per R1 applies a
`clustarr.io/dead-lettered` annotation under `clustarr-dlq-projector` and
emits an Event rather than writing anyone's status. **Non-video catalog.** The
metadata gateway is the sole writer of `status.metadata` on Artist, Album,
Author, Book, Audiobook and Comic; the Artist→Album, Author→Book (standalone
Book too), Comic→Issue and Audiobook controllers follow Series→Episode, and
only Comic→Issue uses `ManagerCatalogFanout`, since Issue, like Episode,
has no `status.metadata`. Rescan attributes non-video files to existing items
only; manual import is the `catalog.clustarr.io/import-target` and
`import-override` annotations on a Download (re-queued by
`fileimport.Retrigger`) or on a LibraryScan whose `spec.subpath` names the
file (manual assignment). **UI.** Every write lives in `ui/actions` — search
now, rescan, monitor, manual assign and eight Settings patches — as merge
patches of spec under `clustarr-ui`; `TestUINeverWrites` allows Create/Patch
there and nowhere else and bans every status write everywhere, and the role
guard holds `ui_role.yaml` to reads plus exactly `actions.Grants()`. The
library, unmatched, import-lists and settings pages ride the one projection
with no new ticker; Tailwind is a pinned standalone binary behind `make css`,
with `ui/assets/css/app.css` committed and htmx vendored.
`TestBothUICommandsWireEveryUIOption` runs both ui commands and fails on any
unset option — the text guard it replaced missed that `/library`, `/unmatched`
and `/import-lists` rendered no rows in production. **G4-0** swept `api/` for
the typed-client defaulting trap and uncapped status lists and left two guards
behind (gotcha above). Defects found and fixed along the way: the non-video
built-in profiles listed tiers worst-first, so PDF was the best ebook and
every comic met cutoff; `pkg/fsops` knew only `.mkv` as video, so **every
`.mp4` movie was skipped**, and applied the 50 MiB sample floor to every kind
— classification is now per kind (`fsops.Classifier`), the floor is video-only
and set by `--sample-max-bytes`, and a size-suspected sample goes to
`status.unmatched` as `suspected_sample` instead of vanishing; every naming
preset left dangling separators for an empty optional token
(`"The Matrix (1999) - -RlsGrp"`, shipped in Phase C); ComicVine wants the
`4050-N` guid for a volume but a bare `N` in the issues filter, which every
fake accepted either way; Audiobook's region was hard-coded `us`; and a
re-scan erased a MediaFile's frozen import fields by re-applying
`MediaFileSpec` under the same manager. E2E scenarios 9, 10 and 11
(`test/e2e/importlist_test.go`, `cardigann_test.go`, `nonvideo_test.go`,
against `cardigannstub`, `httpproxystub`, `importliststub` and `nonvideostub`)
and the rest of 14 (`TestUILibraryImportListsSettingsAndUnmatchedPages`) are
**written and never executed**, deferred by user instruction; scenario 9 only
checked that the Trakt and Plex CRs are accepted, since neither client took a
base-URL override (the gap fixes added `--trakt-base-url`/`--plex-base-url`
and un-skipped both). Reconciles against envtest; not proven end to end.

Gap fixes (done, 2026-09-23): plan `docs/superpowers/plans/2026-09-23-gap-fixes.md`,
tasks X1-X16 in four waves — W0 every API change serially, W1a/W1b code under
strict file ownership, W2 wiring and RBAC, W3 docs — closing the carried list
except what the spec defers. **API** (X1, X15): `CutoffUnevaluated` on Movie
and Episode (an unresolved profile no longer reads `CutoffUnmet`);
`IndexerProxy.spec.port` required; `ReleaseDecision` moved to
`api/common/v1alpha1` so controller-gen generates Search's apply configuration
and the hand-written one is gone; `fieldRecording`; all nine image types;
`IssueStatus.cutoffMet`, `pendingGrab` and state `delayed`; `MediaRef.track`;
`TranscodeProfileSpec.maxConcurrent`; `hdrOffset`/`minimumSeeders`/
`cleanupDays` as pointers with `*OrDefault` accessors; `ReleaseInfo.alsoOn`;
`MovieMetadata.secondaryYear`; `replaceSource=false` admitted;
`k8s.MarkDeadLettered`/`DeadLetteredAnnotationChanged`, folded into the
`DeadLettered` condition of all sixteen annotatable kinds; ImportList CEL
admitting only the kinds its provider can yield;
`IndexerDefinition.status.replaces`. **Catalog and search:**
`status.activeDownloadRef` has one writer, the item's reconciler, derived from
its owned non-terminal Downloads (`rollup.ActiveDownload`,
`rollup.DownloadNonTerminal`) on all six grabbable kinds, and
`rollup.DownloadOverlay` reads every Download phase before Imported as
Downloading; the grab path has one source resolver shared with Search-CR grabs
(`app/catalog/worker/grab/downloads.ResolveSource`), a double-grab guard that
lists Downloads through the uncached APIReader, reclaimable and re-enterable
leases, CAS status writes, and grabs albums, books, audiobooks and issues,
which automatic search now covers too (text queries after Lidarr, Readarr and
Mylar); `decision.Identity` gains `SecondaryYear`, `FullSeason` on a
single-episode search, TheXEM scene mappings (`pkg/metadata/scenemap`) and
non-video rules; ReleaseTitle custom formats read the release or file name;
the RSS matcher keys series as Sonarr does; Series airings get a writer;
`history.Replayer` serves `clustarr.io/replay`; item, media-file, indexer,
download and transcode events all have producers. **Metadata:** eight new
clients (coverart, fanart, hardcover, metron, mangadex, anilist, kitsu,
animelists) that reach Ready, every client read through `metadata.ReadBody`/
`CappedTransport`, the real `tmdb.SearchMovies`/`musicbrainz.SearchArtists`,
`Album.Releases`, Open Library editions, ComicVine status, artwork and
resolver enrichment of `status.metadata`, Lidarr's album release selection
(`selectedReleaseID` is the Album reconciler's leaf), Kapowarr issue numbers
and injective Issue names. **Release and quality:** `release.TitleNorm` on
both sides of the release index (non-Latin search works), Radarr's
ReleaseGroupParser, MULTi is not a language, an untagged release takes the
item's original language, non-video qualities on Lidarr's music ladder,
multi-episode names per Sonarr. **Indexers:** every field the Cardigann schema
decodes, XML queried with CSS, cookie and form logins that work,
session-expiry re-login, `app/indexer/proxy` (selector, FlareSolverr, SOCKS4;
an empty selector matches nothing and ambiguity fails closed),
`minimumSeeders`, RSS pages and direct grabs counted into their windows,
`alsoOn`. **Downloads:** torrent file selection by `spec.target.keys`, usenet
priority classes, `Item.AddedAt`, and an engine finalizer so the controller
removes files only after the engine lets go. **Import:** best file first per
single-file item, episode and series-root imports, honest rescan counters,
redelivery resume, `fileimport.RecycleSweeper`, `removeAndDelete` through the
recycle bin, `automaticAdd=false`. **Transcode:** one output rule
(`app/transcode/worker.OutputPath`), `status.plan` equal to the worker's argv,
per-profile `maxConcurrent`, Job pods with the Deployments' securityContext,
`--intel-render-groups`, the Intel QSV/VAAPI runtime in the media image.
**Subtitles:** SubDL and SubSource clients, Bazarr pooling, an effective
`embedded.extract`, one shared OpenSubtitles login, sidecar mode from the
RootFolder. **Wiring** (X14, X16): one generated ClusterRole per identity
(`RBAC_ROLES`), proven by a start envtest that runs every service as its own
ServiceAccount under only its role; a registration guard that derives the
services and catches bare-`Start` runnables, unadded `EveryReplica`s and
duplicate controller names; UMASK applied by the binary; engine pods with a
ServiceAccount (`--engine-service-account`), namespace, NATS URL, UMASK,
`GOMEMLIMIT` and the Deployments' securityContext; `--trakt-base-url`,
`--plex-base-url`, `--ui-bind-address`; ui `/readyz` after the first
projection round. **The Cardigann corpus** (`7b6fc4a`): the project owner
added Prowlarr's Cardigann definitions on 2026-09-23 — 752 files packed by
`hack/pack-cardigann` into `app/indexer/bundle/embedded/definitions.zip`
(`go:embed`, read through `archive/zip` as an `fs.FS`), 749 of which load;
index applies them at startup (`--cardigann-bundled`, default true), and
`--cardigann-definitions-dir` (chart: the index service's `cardigann.*` values) replaces them.
**Found and fixed beyond the list:** engine pods had no ServiceAccount,
namespace or NATS address and could not have started on any cluster; grab
leases were never released, so every item could be grabbed exactly once; the
RSS title fallback had never matched a series without an id; the generic
`.torrent` fetch bypassed the Indexer's proxy, passkey included; TMDB and
ComicVine API keys leaked into error strings; every HDR10 remux with non-AAC
audio failed (`-vf` beside stream copy, exit 234) and every 8-bit QSV encode
failed (exit 218); `fsops.IsPart` missed a transcode's `<stem>.part.<ext>`;
a multi-file download gave one item several MediaFiles; `removeDataOnDelete`
was a no-op for every torrent; HTML `case` keys, XML definitions (a panic)
and cookie logins were all broken for the whole corpus; MusicBrainz release
statuses never matched; an album listing one recording twice made a status the
apiserver would have rejected; ImportList `Synced` reset once its checkpoint expired.
**Rulings:** R-1 subtitle sync, Whisper and chunked transcoding stay
spec-deferred and CEL-forced off; R-2 usenet dedupe stays per indexer; R-3 an
automatic single-episode search rejects a full-season pack (Sonarr); R-4
subtitles pool every provider, Bazarr-style; R-5 one writer of
`activeDownloadRef`, the reconciler; R-6 each engine's finalizer gates the
controller's file removal, with a 10-minute timeout for a gone engine; R-7
`SecondaryYear` exact or ±1 of `Year`; R-8 only three `omitempty` scalars
become pointers; R-9 `IndexerProxy.spec.port` required; R-10 an unyieldable
import-list kind is refused at admission; R-11 `replaceSource=false` and the
container change are implemented; R-12 confirmation-only items closed with
evidence, or fixed where the evidence said so; R-13 vendor the Cardigann corpus only under a compatible licence —
superseded by the owner's addition of the corpus above. E2E: X12c made the
download fixtures serve real media, deployed the seeder and NNTP stubs, and
wrote scenarios 15 and 16 (16's Helm and `clustarr all` legs skip); every
scenario is still **written and never executed**. Reconciles against envtest
(W2 gate green at `732c4a1`); not proven end to end.

Gap fixes Y1-Y3 (done, 2026-09-23): the four failure-handling behaviours the
spec named and nothing built (spec §4.4, §5, §8.3 now say "as built").
**Hung-handler DLQ** (Y1, `bd6227e`): natsbus watches JetStream's
`MAX_DELIVERIES` advisory per subscription, in the queue group
`clustarr-dlq-watch-<durable>`, and copies a message whose final delivery
lapsed on AckWait under the in-process path's Msg-Id, deleting a work-queue
original afterwards; membus sweeps the same case. A non-work consumer's dead
letter is named by its durable (`clustarr.dlq.catalog.redownload.<id>`);
before, two event consumers shared one DLQ subject. `events.KV.DeleteRevision`
(`1ab8ce2`) is a revision-checked delete (`ErrRevisionMismatch`; refuses
revision 0, which JetStream reads as unconditional). **Failure reasons, seed
goal, blocklisting** (Y2, `813145b`, `56c10c1`, `0b607c0`): engines report
through `status.engineFailureReason` (torrent `stalled` after
`spec.torrent.stallTimeout`, default 24h; `diskFull`; `writeError`; usenet
`missingArticles`, `encrypted`, `diskFull`, `writeError`, and `timeout` after
the opt-in `downloadTimeout`) and `status.seedGoalReached`; the controller
records a terminal `failureReason`, labels a release fault blocklisted before
publishing `failed`, leaves a local fault (`diskFull`, `writeError`) Failed
and unlabelled, and fires `seedGoalMet`; engines remove a Failed or
Blocklisted transfer. A server that could not be asked (bad credentials,
refused connection) is `ErrProvidersUnavailable` and retries, not
`missingArticles`. `importRejected` is read off `status.import` through
`downloadv1alpha1.ImportMessageEveryFileRejected`, one constant both services
name. **Redownload** (Y3, `dd1ea96`): the `catalog-redownload` durable on
`failed` and `blocklisted` frees the grab lease (`grab.FreeLeases`,
revision-checked) and publishes one `redownload` search per monitored target
under a per-Download Msg-Id, none for a local fault (Radarr raises no
DownloadFailedEvent for one) or a failure older than 24h; the grab records
`grabbedBy=redownload`. The carried items, including the owner's policy call
on `importRejected` blocklisting at once, are under *Downloads and events* in
the remaining-work plan.

Z-wave (done, 2026-09-23; Z1-Z6 plus a final pass, reports in
`.superpowers/sdd/2026-09-23-gap-fixes/`): every fixable item left open after
the gap fixes. Downloads read `healthAction` (`pause` holds a job with
`status.healthPaused` until `spec.paused` is toggled) and `removeCompleted`,
persist seed counters, blocklist `payloadMismatch`, reach a live transfer
through `download.Client.SetPriority`, and roll the engine when a start-time
setting or a usenet provider Secret's data changes (Secrets read by name with
`get` alone, no watch, so within 5 minutes). natsbus runs `MaxInFlight`
handlers, `CLUSTARR_ADVISORIES` captures MAX_DELIVERIES advisories durably,
retries wait exactly their backoff, and the never-used consumers, subjects and
search-cache bucket are pruned. Engines and the transcode worker write 1 Hz
telemetry into `clustarr-progress`. RSS matches non-video releases and
alternate titles; searches send scene numbering. The open list is the
unchecked items under "Still open after the gap fixes" in the remaining-work
plan.

M7 (done, 2026-09-24): index/artwork/ratings/Plex
(`docs/superpowers/specs/2026-09-24-index-artwork-ratings-plex-design.md`).
**A** `pkg/relindex` gains `OpenPostgres` behind the same `Store` contract
(`storetest.Run` runs both engines), selected by `--index-dsn`
(`CLUSTARR_INDEX_DSN`, ADR-0010); a DSN turns on leader election for every
index controller and the retention sweep, since more than one replica may
now run; the chart and kustomize gained an optional CloudNativePG `Cluster`
(`postgres.enabled`/`config/postgres`) as a kept normal resource, never a
hook (a ruling reversing this design's own hook sentence and the plan's R2,
gotchas above), and `nack` left the chart. **B** a JetStream object store
bucket, `clustarr-artwork` (5Gi, file storage — `ForSingleNode` had to learn
every object store belongs there, not only KV and streams, gotchas above),
holds provider-fetched `original` artwork and `spec.artwork` overrides, one
writer per variant (the metadata gateway; the renderer, `catalog --role
artwork`); `ui` gained a read-only NATS connection and serves it at `/art`,
dropping every provider hotlink (ADR-0011); both installers give the ui
`NATS_URL` (the first cut did not, so every image request hung — the
`TestEveryNATSDialingDeploymentCarriesNATSURL` guard). **C**
`status.metadata.ratings` from TMDB for **movies only** — series carry no
ratings in M7: TMDB declares its source for movies only, TVDB (the series
provider) supplies none, and MDBList and OMDb, declared as fallthrough, were
not built (ruling R5: no API keys at hand). MDBList has since landed
(2026-09-24, `pkg/metadata/clients/mdblist`, built against responses
recorded from the live API): every source for movies and series, with an
optional second key spent once the first's daily quota is out; OMDb still
reports `Ready=False, InvalidSpec`;
`OverlayProfile` and `pkg/overlay` composite Kometa-style rating badges
onto posters, rendered by the same `--role artwork` worker for Movie and
Series only, bounded to 2 concurrent renders by default and drawn at most
2000px wide (`MaxRenderWidth`). **D** `ui/plex` serves Plex's Custom
Metadata Provider protocol at `/plex/movies` and `/plex/tv` (`--plex-provider`,
`--external-url`/`CLUSTARR_EXTERNAL_URL`; ADR-0012), read-only over the
existing projection cache (one index build per 5 s, `projection.IndexTTL`),
gated 503 with no external URL configured.
Reconciles against envtest, with real Postgres (`make pg-assets`) and real
NATS object-store round trips included; e2e scenario 18
(`test/e2e/plex_test.go`) is written and, like every scenario since Phase C,
has never run on kind — its thumb-fetch leg skips by name rather than
asserting, since `config/e2e` has no egress and no in-cluster fixture serves
image bytes yet. Every deferred item the build surfaced is under "M7 carried
items" in `docs/superpowers/plans/2026-09-18-remaining-work.md`.

Live TV phase 1 (done on branch `livetv`, 2026-10-07): the two CRDs,
`pkg/iptv`, the controllers, the tuner and relay in the manager, blocks and
ports, the installers and scenario 19 (written, not run); see **Live TV**
above. Reconciles against envtest; not proven end to end.

Manager/agent split (2026-10-06/07, as built;
`docs/superpowers/specs/2026-10-06-manager-agent-split-design.md`, ADR-0018,
ADR-0017): `cmd/clustarr` and `clustarr all` are gone. `cmd/manager` runs every
reconciler under one lease (`manager.clustarr.io`) and one cache, registered by
`app/<svc>/manager`; `cmd/agent --domain <d>` runs one worker domain per process,
registered by `app/<svc>/agent`; `cmd/ui`, `cmd/markers` and `cmd/transcode`
stand alone (`internal/cli` holds the command trees, `make run-dev` the local
processes). Two images replace the controller, media and transcoder images:
`clustarr` (distroless static: manager, ui) and `native` (FROM scratch: agent,
markers, transcode), every Go binary UPX-packed (owner, 2026-10-07). Agents
scale on HPAs the manager owns, driven by `clustarr_consumer_lag` from its own
External Metrics API (`app/autoscale`, `docs/autoscaling.md`), and KEDA is
gone. The manager alone ensures the NATS topology; subscriptions bind, never
create, and fetch only for free slots (Waves 4c, 4f). Probing, segment
decoding and embedded subtitle extraction run in-process on ffgo
(`pkg/mediainfo/native`, `pkg/segments/decode`, `embedded/native`, behind
`pkg/ffruntime`); no image ships ffmpeg, ffprobe or par2. Not yet: par2 as a
library (Wave 9 waits on a par2go release Go's module tooling accepts, so the
usenet engine still execs `par2` and a set that needs repair fails as a local
fault in the native image); tests that run no ffmpeg (Wave 6b's
`internal/testmedia` and goldens and W10.9's guard are in the test batch).
`go.mod` replaced ffgo with the `../ffgo-unify` worktree until 2026-10-27
(OD18), when its branch was rebased onto the fork's master and the replace
moved to the published `v0.0.0-clustarr.14` tag.

MediaFile remediation loop (ADR-0016, 2026-10-06/07;
`docs/superpowers/specs/2026-10-06-mediafile-remediation-loop-design.md`):
SubtitleRequest, TranscodeJob and AudioGraft fold into MediaFile
`status.subtitles`, `status.transcode` and `status.graft`, planned and written
by one remediation loop in the manager (`app/remediation`, controller
`mediafile`, file and item keys) that replaces the MediaFile, Movie, Episode,
Album, Book, Audiobook, Issue, Series, Comic, rename, TranscodeJob, AudioGraft
and SubtitleRequest controllers; workers answer through records (`pkg/records`,
Durable KV); transcode and graft admission is one ledger
(`transcode-admission`); the `transcode-results` and `catalog-segments-result`
durables and the `catalog-markers` and caption-worker field managers are gone.

Agents never write Kubernetes (ADR-0019, waves A1-A7, 2026-10-07;
`docs/superpowers/specs/2026-10-07-agents-report-over-nats-design.md`): the
manager is the control plane -- admission and routing (`app/dispatch`, agent
presence in `pkg/presence`), the intake of candidates, scan observations and
task advisories (`app/intake`) -- and the only writer of every CR and Secret.
The Download kind is deleted: a grab is an entry in its owner's
`status.downloads[]`, run by the item key's grab and downloads stages
(`app/catalog/grabplan`, `app/grab/lifecycle`), carried out by seq-fenced
engine commands (`CLUSTARR_WORK_ENGINE`) and reported in transfer and engine
records; imports are two-phase (inspect, execute) with the manager
materialising MediaFiles (`app/import/importplan`); the blocklist is a table in
the release index (`clustarr.rpc.index.blocklist`); the grab leases, the pending
KV and the redownload consumer are gone. Scans report observations the
manager's scan applier writes; import lists report snapshots the ImportList
controller applies; the index agent reports health outcomes and KV sessions the
Indexer controller turns into status and Secrets; the metadata gateway answers
in `clustarr-item-metadata`, and `status.artwork` and `status.overlay` are
rendered from the artwork objects' metadata.

Wave U (2026-10-07; `docs/superpowers/specs/2026-10-07-unbranded-names-design.md`):
every internal *arr name became its domain name, cold turkey (the transcode
service's packages moved to `app/transcode`), and `make brand-gate` holds it; the apply
configurations moved to `api/applyconfiguration/<group>/<version>`
(`hack/flatten-applyconfiguration.sh`, run by `make generate`). Wave N
(ADR-0020, ADR-0021): `busconn.Shutdown` drains every binary's bus last,
pending limits on every core subscription, `clustarr_nats_dropped_messages`
and the `ClustarrNATSSlowConsumer` PrometheusRule, `ClassifyRequestError` at
every RPC caller (no responders reads as the domain's `NoAgent`), a chunk size
per object store and the manager's orphan purge over every store, reconnect
backoff with jitter, a `NATS_URL` pool and a named reconnect buffer, and
fingerprint metadata. Wave S (2026-10-07): series and season search, banded
interactive results and pack preference (the UI section above).

Cold turkey (owner, 2026-10-07): one release and no migration code -- no
adoption of the four removed kinds, no legacy names, no rollback tooling; 27
CRDs remain. A running 0.4.x install moves over once, by hand
(`docs/runbooks/unify-cold-cutover.md`), with the owner's OK. Everything since
the split is **built, not deployed**, and was built implementation-first: the
tests and guards each wave named are written by the test batch
(`.superpowers/unify/progress.md` lists them), and until then `go vet ./...`
fails on the test packages the waves broke.

Next: the unified topology ADR-0013 deferred is built (ADR-0018 supersedes
ADR-0013; the 2026-09-24 unified-manager design is superseded by the split
design): land reconcilers in their service's `app/<svc>/manager` package and
workers in its `app/<svc>/agent` domain, never in a per-service Deployment.
The **test batch** comes first: it writes every deferred test and guard, then
runs `make test` and `make lint` green. Then Wave 9 (par2go in a re-exec'd child
of the agent) once a par2go release can be required, and the cold cutover of
kind-cluster-plex with the owner's OK. Then **Phase H: end-to-end proof on
kind**. Only Phase C's scenarios (5, 7 and 8) have ever run on kind; every
scenario written since — 1-4, 6, 9-18 — never has. Phase H runs them, builds the
Helm deploy path scenario 16 needs, extends scenario 1's trace check across the
manager and its agents, and owns the open items left under "Carried defects" in
`docs/superpowers/plans/2026-09-18-remaining-work.md`. Milestone detail is in
the spec's §16 and amendment §A4.

**The library store (ADR-0024), live on talos since 2026-11-26 11:06Z; not
proven on kind.** MediaFile, Episode, Album, Book, Audiobook and Issue are
rows in Postgres (`pkg/library`; design
`docs/superpowers/specs/2026-11-26-library-store-design.md`, §9 for what was
built and what was not). talos was cut over on the owner's word ("deploy to
the talos cluster ... Ensure the migations are properly run", then "Do it" for
the delete): 33,814 MediaFiles, 27,693 Episodes, 6,890 Albums and 148 Books
copied, chart 0.6.18 with clustarr and native `sha-710ef86` and cluster-plex
`7148cac` (chart 0.6.12), Helm rev 273, and the six CRDs deleted at 12:01Z.
What was done and what differed from the plan is the last section of
`docs/runbooks/library-store-cutover.md`. The kind run before it was stopped
at 31 of 41 scenarios on the owner's word (13 passed; commit b7625e55 lists
the failures and which of them were read); no scenario has run since with
the fixes, so the suite is still owed.

**On talos as one engine since 2026-12-03 20:19Z (owner: "Move talos now, one
engine"; the kind proof is still owed).** Talos's usenet engine was the
pre-fleet Deployment on sha-06e0792, stranded because charts 0.6.24-0.6.30
kept a manager role without `delete` on Deployments. A pod of that image
waits for the NATS object stores ADR-0029 removed, so when clustarr-18's
filer-store window scaled it 1->0->1 (14:40-15:02Z) it crash-looped, and usenet
grabs were down 15:02-19:48Z. Stopgap at 19:48Z: the Deployment's image set
to native sha-16c607a by hand (the binary still takes its arguments). Then a
one-time `delete` on Deployments added to ClusterRole clustarr-manager by
kubectl, and the Deployment nudged by an annotation: the controller retired
it (foreground) and applied the StatefulSet `usenet-engine` of one
(`usenet-engine-0`, identity usenet-0, claim usenet-scratch, talos-88) in
about 10 s, which re-attached its transfers. The hand grant goes at the next
Helm run, which is harmless now. **The next chart cut ships main's own
deployments rule**; 0.6.24's rule is no longer needed.

**The usenet engine fleet (2026-11-28), built, deployed on talos as one engine
(above), not proven on kind.** Design and as-built record:
`docs/superpowers/specs/2026-11-27-usenet-engine-fleet-design.md` (§13 is what
was built and what was not). Connection pools across an account's hosts with
quotas counted in the ledger, the usenet engine as a StatefulSet, per-node
bandwidth budgets, late binding and controller-set replicas. A usenet client
that sets none of `usenet.bandwidth`, `usenet.autoscale` and `replicas` above
one keeps one engine that is told every download at once, as before; what
changes for it at the next roll is that its Deployment is replaced by a
StatefulSet of one (the controller stops the Deployment first), that a
transfer's connection grant grows into what its server has free, and that
quota counts survive restarts. No e2e scenario exists for it yet, and the
architect's review (the spec's §15) makes a kind proof the condition of its
deploy: two engines with one killed mid-transfer, and a waiter woken when a
slot frees. A talos roll that carries it needs the DownloadClient CRD
applied first and the chart's manager role of that commit (`delete` on
Deployments); on 2026-11-28 a roll of main's head was stopped for lacking
both. Keeping each .nzb from selection (the spec's §14) is decided and not
built.

**Compact posters, the clustarr half: live on talos since 2026-11-28
14:50Z** (owner: "roll", "Just do it now"): image sha-4c32b44, branch
`deploy/compact-posters` = `deploy/adr25-set4` (be1771d3) + the 13
compact-poster commits, tag `deployed/2026-11-28-compact-posters`, Helm rev
322, chart 0.6.19, image tags only. No restart, no error in the manager or
the agents; 1,752 compact twins listed by 15:18Z; of the listed posters
Plex had downloaded, every one is the file Plex already held (no regular
poster changed). `make test` on that tree is red in 13 packages, each red
the same way on be1771d3 alone (the deploy lineage's own state: fixtures and
expectations main has since fixed); kind e2e was not run. What Plex for iOS
asks for, and the owner's "By size alone", are the design's §5.4.1.
**Not proven on kind.**
**`serve` is live on talos since 2026-11-28 15:24Z** (cluster-plex ed3f8ca,
Helm rev 323 for its tag; plan
`../cluster-plex/docs/superpowers/plans/2026-11-28-compact-posters-serve.md`):
the Plex pod's proxy answers a poster request whose box is no wider than
450 px with the compact rendition, scaled and headed as Plex answers it,
and leaves every doubt to Plex (`clusterplex_poster_answers_total`). Proven
before the restart against talos's Plex and clustarr from outside (14
posters: every answer the size Plex gives; unpaired and season posters
declined; an unknown token refused), and after it through the pod's own
port. It needed `plex.clustarr.uiURL`, which talos had never set (now the
UI's Service URL, in the proxy's values). The mode and its rule are again
hand-set lines in ConfigMap `plex-config` (chart 0.6.19 does not render
them; cluster-plex chart 0.6.14 does and waits for a roll that restarts
every pod anyway): **any Helm run removes them, and Plex then starts with
the mode off** -- re-add with the scratch `serve-lines.py` recipe (the
lines are `plex.compactPosters.mode: "serve"`, `rules: [{maxWidth: 450}]`).
A client keeps a poster for three days (`max-age=259200`), so a phone shows
the change when its image cache is cleared. Not proven with a shared user's
token. **What the first roll cost, as measured:** the sweep's fetches (a
titled poster's full-size source decoded, two posters drawn) pegged the
metadata agent at its 500m CPU limit, probes timing out, the queue
draining at 7.5 items a minute while each waiting item was re-passed about
once a second (20 passes/s, a third of a manager core); the pod was resized
in place to 2 CPU / 2Gi at 15:41Z. A sweep of this kind wants the agent's
limits raised first. Design: `docs/superpowers/specs/2026-11-27-compact-posters-design.md`;
plan: `docs/superpowers/plans/2026-11-28-compact-posters-clustarr.md`. Two
more artwork variants (`compact`, `overlay-compact`), `OverlayProfile`'s
`spec.compactGeometry`, `/art?size=compact`, `/plex/compact-posters`,
`hack/compactmock`. The compact sizes are the starting ones (badge 28/31,
title 90 x 32, a small logo scaled up to the box at most 4x) until the
owner settles them by comparing before and after on the clients (owner,
2026-11-28: a mock sheet cannot settle them; first learn which image each
client asks for where). What the first
roll costs: every titled poster is fetched once more (the fetch plan's hash
changed, and the fetch now draws the twin) and every item with an overlay
gets one render task for its compact overlay; no regular poster changes
digest, so Plex refreshes nothing; the OverlayProfile CRD is applied by hand
on talos before the roll. The other half is cluster-plex's: `observe` is
built there (`plex.compactPosters.mode`, chart 0.6.13), `serve` is not.
**`observe` is live on talos since 2026-11-28 10:52Z** (cluster-plex image
058c060 with shim .62 and the stuck-thumb pass, Helm rev 317): the proxy
keeps chart 0.6.19, because a chart version change rolls the manager and
every agent (`helm.sh/chart` is in their pod templates), so the mode is two
hand-set lines in the `plex-config` ConfigMap that every Helm run removes
(the value is in the proxy's valuesTemplate and takes over with chart
0.6.20, published, at the next shared roll). 6966b73, the first image
rolled, panicked on its first ratings pass (a nil clock in the poster pass)
and was rolled back after one crash. The clustarr half is not deployed, so
every poster request counts as `unpaired`.
`make test` and `make e2e` have not been run on it; the e2e cluster fetches
no artwork, so its scenario (`plex_test.go`, step 3b) proves the two routes
answer, not a drawn poster. Known red beside it:
`TestProfilesAreReadUncached` (`app/catalog/worker/artwork`) fails on the
commit before this work too.

**The library store is JSON only (2026-12-02).** The native-columns storage
(native tables, static ownership, the `library_v1` contract, `hack/libraryconvert`)
was built on 2026-12-01, shelved the same day when native Gets measured 5-10x
slower than JSON's, and deleted on the owner's word ("remove support for the
native sql ... and only support the json"): clustarr 88c14eb7, cluster-plex
19c5f86. Kept from it: the ownership table (`pkg/library/ownership`) and its
strict observer, which fails `make test` on any finding (`hack/ownership-gate.sh`),
and the stamp-trigger check at Open. There is no storage setting.

**The ADR-0025 batch (`docs/superpowers/plans/2026-12-01-adr25-batch.md`)** is
being built on main, not deployed: phases A and B (index tables, the indexer)
and C1 to C4 (planners versions, the due loader, the pacer, drift and the
invariants) are committed; C5 on, D and E follow, then one envtest suite
(the owner: no envtest until A to E are done), then the deploys (F). Its
ledger is `.superpowers/sdd/2026-12-01-adr25-batch/progress.md`.

**Trailers are fetched in process (ADR-0026, 2026-12-02), built, not
deployed, not proven on kind.** `pkg/ytfetch` (upstream kkdai/youtube asking
as yt-dlp's `visionos` client) replaced `pkg/ytdlp` and its exec; the
trailers agent runs on the native image, and the `trailers` image,
`--ytdlp-path` and `image.trailers` are gone. Proven live from a workstation
(`CLUSTARR_YTFETCH_LIVE=1`: 1080p H.264 and AAC fetched, joined, read and
placed). Deploying needs `image.trailers` deleted from talos's values first:
the chart's schema refuses it.

**The data service (ADR-0028), phase 1: built on branch `feat/data-service`
(2026-12-02), not merged, not deployed, not proven on kind.** `pkg/data` is
the byte face of the manager's own client (the store, byte cache and index
tables unchanged; `ReadClient.GetBytes`, `ListBytes` and `CountRows` are the
new reads), `pkg/data/dataserver` serves it on every manager replica
(`--data-bind-address`, 9090; `$CLUSTARR_DATA_TOKEN`) as typed services of
`clustarr.v1` (`proto/clustarr/v1`; a message is the thing, not its
manifest, mapped by `pkg/data/mapping`): 33 services and 189 calls over
every kind -- the library's items with their files, the settings kinds, the
searches, the downloads and files and what is asked of them, and
`EventService.Watch` for typed change events -- and `pkg/data/dataclient`
holds their clients. Movie and Series are mapped by hand; every other kind
by name (`mapping/convert.go`), each held to its message by
`TestEverySettingsKindIsItsMessage`, so a field added to a kind without its
message field fails. The first wire, a generic service of manifests, was
replaced on the owner's word the same day. The services have run against a
fake apiserver and an embedded Postgres, never a cluster. Nothing calls
them yet: the ui moves in phase 3. **Phase 2 is begun on the same branch**: the trailers agent reads no
custom resource. The remediation loop's `trailers` stage (`--trailers`,
set by the chart with `agents.trailers.enabled`) decides which Movie or
Series is owed a look and publishes a task carrying what the look reads of
it; the agent is that consumer's handler (`trailers-look`), answers in the
item's record in `clustarr-trailers` and acks; the leader asks hourly for
the removal of gone items' trailers. A first slice that mirrored custom
resources to a bucket was deleted on the owner's word. Deploying it passes
every item key once (a new stage raises the planners version). **Phase 3
is done (2026-12-02)** on the owner's ruling (the ui "only uses the grpc
client and never k8s clients/crds"; restated the same day: no Kubernetes or
manifest type in the ui at all, plain Go types that map to the gRPC
client): every page reads the service's messages and every action is a call
of it; the library, activity and dashboard are computed in the ui from
`ui/mirror`, a list-and-watch of the service (the manager's CPU stays for
reconciling); the Plex provider's index is built from the mirror;
`cmd/ui` builds no cluster reader and no library store and is given no DSN,
and the ui's role grants reads alone. `TestTheUIMovesOffKubernetes` refuses
a Kubernetes client, an API type, `pkg/k8s` or the store under `ui/`,
`internal/cli/ui` and `cmd/ui`, and `TestUIHoldsNoClientOfTheClusterOrTheDatabase`
holds `cmd/ui`'s graph. Owed: the ui's database role (still granted by the
manager's migration) and an envtest of the service's writes on a real
apiserver. Nothing of it has run against a cluster. The design's §6 has
what moved and what was found on the way; §7.3 and §9 the rest.

**The library can be posted to cluster-plex instead of read by it (ADR-0027,
2026-12-02): built in both repositories, off by default, never run together,
not deployed.** cluster-plex has the four `/api/v1/library` routes and
`plex.clustarr.source: push` (its aea2aa6; `watch` stays its default, so
talos is unchanged). Here: `pkg/plexpush` (the client and the documents) and
`app/catalog/controller/plexlibrary` (a MediaFile and its Movie, or Series
and Episodes, as a document with the provider's guid rules; and the
`Poster`, which the loop tells of each pass that ended well over a MediaFile,
Movie, Series or Episode, through `Reconciler.OnPassed`, and which posts what
moved). `--plex-library-url`; chart `manager.plexLibrary.enabled`, which the
chart refuses without `cluster-plex.plex.clustarr.source: push` and the
reverse. **Run against a real cluster-plex and a stock PMS on a kind rig,
2026-12-02** (`TestALivePlexTakesTheLibrary`, the client and the document
builder as the poster uses them; cluster-plex's design, "As built"): a
posted file's rows and streams, a transcode's new tracks on the same media
row, a sync, ratings and a refresh, "Scan library" asking for a sync, a
delete. Not run: the poster inside a running manager against the library
store (its wiring is held by `TestTheLoopsPassesReachThePlexPoster` and its
reads by fakes), which waits for `test/e2e` or the cutover's rehearsal.
Next, in order: a clustarr chart cut whose cluster-plex dependency carries
`source` (the repo's `Chart.yaml` stays at 0.4.1, as it does between
releases), the poster in `test/e2e` with a stand-in receiver, the cutover
on talos, then the deletion of cluster-plex's watch, `CLUSTARR_LIBRARY_DSN`
and its read-only role.
`manager plex preview` (2026-12-07) is the cutover's dry run: it sends the
sync, each needed file and each item with `?dryRun=true`, built by the poster's
own `List`, `File` and `FirstItems`, and prints a JSON summary of ids and plans
(`docs/runbooks/plex-push-preview.md`); built, not yet run on talos.

**The Live TV executor (ADR-0025 part 8, E1; 2026-12-02): live on talos
since 20:21:45Z (Helm rev 345, chart 0.6.24, images `sha-3b15561`), proven
on kind first (`TestLiveTVExecutorServesWhatPlexReadsAcrossItsRestart`); the
run is recorded in `docs/runbooks/livetv-executor-cutover.md`. What follows
is the build's record; "left" below is now the five timing tests to explain
and E2.** Owner, asked whether to raise the manager's
CPU limit: "avoid heavy work in the manager ... the Live TV tuner and relay
should likely be moved". `cmd/livetv` is a sixth binary on the clustarr image
holding the tuner, its relay and its renders; the manager keeps the three
IPTV controllers and links none of them. Between the two are two record
buckets: the provider controller writes each provider's whole tuner Config,
credentials left out, as a plan (`clustarr-livetv-plans`), and the executor
publishes each provider's status (`clustarr-livetv-status`); the executor
reads no custom resource and gets only the Secrets a plan names. Design
`docs/superpowers/specs/2026-12-02-livetv-executor-design.md`, plan
`docs/superpowers/plans/2026-12-02-livetv-executor.md` (tasks 1 to 8 and 10
done; its ledger is `.superpowers/sdd/2026-12-02-livetv-executor/`), record
`docs/claude/livetv.md`. Proven by unit tests, the three controllers'
envtests, an envtest of the manager's step beside an executor with only the
bus between them, and the command's own wiring test. The architect's
whole-change review (2026-12-02) is folded in: the hold-back publishes only
on evidence, only the selector's EndpointSlices count as the executor, no
wake of the status source is dropped, a Secret read is bounded, and the
chart refuses an executor that follows the manager's image unasked; the
cutover is `docs/runbooks/livetv-executor-cutover.md`. **Left:** the kind
proof (`test/e2e`: cluster-plex reads the same URLs; a restarted executor
serves the previous lineup within 10 s), the timing tests that failed under
a fully parallel run (two in `app/livetv/relay`, two in `app/livetv/tuner`,
one lease envtest: to reproduce and explain before a counting start), and
the roll. **The roll is one step:** a chart cut from main (the
executor's Deployment, ServiceAccount and Role, the Service's selector, the
manager's role without the endpoint publisher's verbs and with watch on
endpointslices) with the manager's and the executor's images of one build;
a manager of this build under an older chart serves no Live TV. talos runs
chart 0.6.19's RBAC on purpose (the usenet fleet), so that roll also means
deciding the fleet. E2 (the executor's footprint: the enricher, a streaming
XMLTV parse, measured resources) follows it.

**Counting start #1 is rev 345's (the architect, 2026-12-02).** The manager
started in resume mode at 20:22:14Z (planned_keys inflight 4, unrecorded 0,
no index rebuilt); the on-demand audit asked for at 20:31:26Z released its
last of 73,158 keys at 21:30:32Z: no invariant drift, no index drift, no
stuck key, one `provider_ahead_of_due` (a Series, counted and allowed), and
32 misses, all `Artist/apply/ondemand_wrote`. The 32 are not keys the start
left undone: the audit forces every Artist's album listing whatever the
child-sync memo holds, 387 of them in about 15 s at the lane's 25 keys a
second, MusicBrainz answered 503 to 32, musicbrainzws2 retried each throttle
until the request's 30 s ran out, and each Artist stored the failure
(AlbumsSynced False, Ready False, phase Pending) over albums it had synced
until its retry a few minutes later. The audit found a defect a person could
see, fixed before the next counting start: a provider's throttle is Busy and
the gateway answers before its caller stops waiting (f75a505a), a failed
refresh of a synced listing is kept until the third in a row and a listed
container's phase does not wait again (8a2151c6), an on-demand audit
releases one container a second (2d680d40), and the gateway's answers and
the kept failures are counted, with `ClustarrMetadataLookupsUnanswered` for
a provider that answers nothing for six hours (0dad0e51). The manager over
the audit: 0.26 cores of its 500m, 415 Mi of 1536Mi. **The executor-only
roll** (20:59:28Z, `image.livetv.tag` `sha-8ea79fc` alone, nobody watching):
"serving every plan that was on record" 4.7 s after the process began and
9.5 s after the pod was created, a 3.2 s image pull included, which is
ADR-0025's ten-second line; Live TV was away about 11 s (one replica,
Recreate); blocks and conditions unchanged; idle at 24 minutes it holds
54 MiB of heap and 90 MB resident. One error on the manager 9 s after the
executor was ready -- the provider controller's read of the lineup-plan
object timed out at its 10 s and was retried -- is unexplained and is to be
explained before the next executor roll. Of the five timing tests one was a
test race (5de731ac); the other four pass alone and the final `make test`
is their check. **Next:** the fixes' roll (manager and agents, on the
owner's word), the kill -9 start and its audit, the outage start and its
audit, the executor measured under a watched stream, the final `make test`.

**ADR-0029, the object stores in SeaweedFS (2026-12-02, owner: "Migrate all
object storage using Nats.io for files, images, etc to SeaweedFS").** Built,
not proven on kind, not rolled to talos. An object store's bytes are blobs in
S3 and its records a NATS KV bucket (`<store>-index`), one implementation
over both buses (`pkg/events/objects`), the S3 adapter on minio-go v7.4.1
(`pkg/events/s3blobs`); the JetStream object store, its metadata index
streams, the hollow-record check and the chunk sizes are gone. The chart
depends on the seaweedfs chart 4.55.0: three masters, volume servers and
filers (S3 embedded), one of each per control-plane node, replication 001,
generated keys; `config/seaweedfs` is one anonymous server for kind. The
blob contract passed against SeaweedFS 4.55 in docker, with and without
keys. The talos cut-over is `docs/runbooks/objects-to-seaweedfs.md` with
`hack/objects-to-s3`. **Amended the same day** (f7e8346f, 43238ffd): every
artwork size is its own S3 object named `<W>x<H>-<digest>.<ext>`, with
responsive widths, WebP stored converted, and the URLs in
`status.artwork[].renditions` / `status.overlay.renditions` under
`CLUSTARR_S3_PUBLIC_URL`; a GET/HEAD-only public route and anonymous read on
the artwork bucket; `/art` kept as the fallback; the copy tool writes the
final layout. **On kind** (a fresh cluster, `KIND_CLUSTER_NAME=clustarr-s3`,
2026-12-03): 25 of 42 scenarios pass, among them
`TestArtworkIsStoredAtEverySizeInS3` (new: every size in S3, its URL in
status, served with its size), the three Live TV scenarios (their plans and
renders in the `clustarr-livetv` store), the Plex provider and every download
scenario; the 17 that fail do so on library import, scans, subtitles, the ui
pages, stale names (`svc/grab`, the `index` Deployment) and the egress probe,
with no object-store error in any workload's log. The runs needed three
harness fixes: the suite's context follows `KIND_CLUSTER_NAME`, the library
store's port-forward restarts, and the CRD gate counts the tree. **Next:** the
cut-over on the owner's word (its public host first: runbook, before the
day, step 4).

**The Plex users' reconciler is the manager's (2026-12-03, owner: "Only
clustarr should manage CRDs", and "1": plex.tv through cluster-plex).** The
kinds, the data service's services and the Users page went live on talos in
rev 352 with nothing writing their status, cluster-plex's half (d28bf78)
reverted. Now `app/catalog/controller/plex/users` runs one pass per namespace
against Plex's own API and cluster-plex's `/api/v1/plextv` relay
(cluster-plex 6664b5b, pushed), both on the server's token; chart
`manager.plexUsers`, flags `--plex-api-url` and `--plex-server-url`. Proven by
unit tests over a fake cluster-plex (`pkg/plex/sharing/sharingtest`), an
envtest of the pass and the relay's tests; **not yet** on kind or against
plex.tv. **Next:** a cluster-plex image with the relay and a clustarr image
with the reconciler, rolled together; the first pass only reads unless a
PlexUser exists (design, "Reconciling (the manager)").

**plex.tv called directly (2026-12-08, owner: "Direct, shared plex-token").**
On talos the first PlexUser read `PlexUnavailable: plex.tv PUT
/api/v2/sharings/{id}: 404`: plex.tv no longer has that write, the fake
answered any PUT 200, Live TV was sent as the retired `allowChannels`, and a
failed write kept the whole previous status, so "seen" stayed at the last
success. Now `pkg/plex/sharing` calls plex.tv itself (`--plex-tv-url`,
default https://plex.tv; `--plex-api-url` deprecated and unread) and reads and
writes a share as plex.tv's web client does (`GET`/`POST
/api/v2/shared_servers/{share}`: libraries, downloads, camera upload, Live TV
as `allowTuners`, the three filters, one write for all of them); a write
plex.tv does not keep (Live TV for a friend outside the owner's Plex Home)
reads `NotKept` and is not resent until the spec or the share changes; a
failed write keeps the share as last read and a fresh `lastSeenAt`. Chart
`manager.plexUsers` needs only `serverURL` (or the subchart); `url` is gone,
`tvURL` added. The fake answers as plex.tv does (the sharings PUT 404s, a
non-Home friend's tuners are clamped). Design: "as built 2026-12-08".

**Import list libraries (2026-12-08, owner: per-library root folder and
quality profile, any list type).** `ImportList spec.libraries` (Movies, TV
Shows, Anime: a switch, a root folder, a profile) sorts what a list adds;
an anime series is sorted by its metadata before it is added when that
decides something, and created straight under the Anime root folder. The
settings form shows the group first. Record: `docs/claude/ui.md`, "An
import list's libraries". Not rolled; talos's lists use none of it until
edited (its paired movie/series lists can become one each).

**Direct downloads and Library Genesis (2026-12-08, ADR-0031, owner: "Add
complete support for library genesis - using a client that includes all
known mirrors and domains").** A third protocol `direct`, an agent domain
`direct-engine`, `DownloadClient.spec.direct`, `Indexer.spec.libgen`, the
Settings forms for both. Unit and envtest suites pass and the forms were
checked in a browser. **Not on kind, not rolled**: owed are the kind proof
(search, grab, download, import of one book against a stub mirror), the
CRDs (`indexers`, `downloadclients`, `searches`, `indexerdefinitions`, and
the library schemas' protocol enum) applied on talos, the shared image
roll, and the two objects. It widens e-books and comics; it does nothing
for audiobooks. Record: `docs/claude/music-books.md`, "Library Genesis".
**Amended 2026-12-29 (owner: "we should follow option A - but we should
also attempt to retrieve mirrors from https://${baseurl}/mirrors or other
known urls when none are provided").** The tree names no mirror any more:
`libgen.DefaultMirrors` and the form's preset base URL are gone, and an
Indexer that names no mirrors asks the alternative domains its base URL's
home page lists, kept in a new `status.mirrors` (ADR-0031's amendment; the
site's `/mirrors` page lists download links, not domains, and is not
read). Unit and envtest suites pass. Still not on kind and not rolled; the
`indexers` CRD owed above now carries the new status field too.

**Recommendations from llama-swap (2026-12-16, owner: "Can we create an
automatic media recommendation engine that connects to our llama-swap
instance?"; suggest-and-approve, each Plex user, movies/TV/music/books).**
Phase 1 is built: movies and TV. Each day the manager's pass
(`--recommend-every`) reads Plex's watch history and gathers what TMDB
recommends beside each watched title that the library lacks. The `recommend`
agent domain then has `qwen4-35b-a3b` on llama-swap rank and explain them,
choosing only from those candidates. Each person sees theirs at
`/recommended`, where they can add or dismiss. Unit suites pass, and the
page was checked in a browser. The same day: in-library picks (unwatched
titles the library holds) and, with `agents.recommend.collections`, a
"Recommended for <name>" PlexCollection per person per section (§11). Also an
ImportList source `spec.recommendations` (each person's top picks the
library lacks) and an optional `spec.collection` on any movie or series
list, kept as Plex collections by the manager (§12; the ImportList CRD
changed).
Rolled to talos the same day (chart 0.6.36).
**Replaced the same day (§14, owner: "Recommendations fall under two
pre-existing categories: Collections and Import Lists").** The page, Add and
Dismiss, the per-person ranking and `spec.recommendations` are gone, cold
turkey. The pass now writes each person's history and candidates to
`clustarr-recommend-history`. An ImportList `spec.llm` (prompt, users,
grounded or freeform, limit, url/model, `secretRef` apiKey) is synced by
the import agent. A PlexCollection `spec.recommended` (users, prompt, limit,
url/model) has its `spec.members` chosen by the recommend agent and applied
by the manager under `catalog-recommend`. Similar artists (ListenBrainz) and
authors (Audnexus) are on the extended documents for music and book lists
later. **LIVE on talos** 2026-12-16 12:07Z (chart 0.6.37, Helm rev 869, sha-23b8da1;
the first history pass wrote two people at 12:09Z); **not on kind**. Record:
`docs/superpowers/specs/2026-12-16-recommendations-design.md`, §14.

**Plex's configuration as clustarr resources (ADR-0032, 2026-12-16, owner:
"Yes" to Phase 1): on talos paused, not on kind.** `PlexServer` (one,
named `plex`) and `PlexLibrary` (one per library, naming RootFolders) in
`catalog.clustarr.io`; `app/catalog/controller/plex/server` derives the
providers, puts one whole declaration to cluster-plex's `/api/v1/config`
(`pkg/plexpush/config.go`; a paused PlexServer asks for the plan only) and
writes both kinds' status from the answer; deleting the PlexServer releases
the server to the chart's values. The old `PlexLibrary` struct of PlexSharing
is `PlexSharedLibrary` (JSON unchanged). The cluster-plex half (the route, the
stored declaration, every pod holding the declared preferences, the
provisioner's plan and refused providers) is in cluster-plex. The ui reads
both kinds through the data service (`PlexServerService`, `PlexLibraryService`,
read only) and shows them at `/settings/plex`, Settings' first group.
**On talos paused since 2026-12-16 13:56Z** (owner: "Yes, push"): Helm rev
877, chart 0.6.38 (0.6.37 plus the manager's flag and rights), manager and ui
sha-3ea41a6, cluster-plex 710348d; the three CRDs applied by hand; PlexServer
`plex` (paused) and PlexLibraries movies, tv, anime and audio-books by kubectl
and in cluster-bootstrap's resources.yaml (658758c, local). cluster-plex's
plan: adopt Movies (section 3), TV Shows (4), Anime (36) and Audio Books (69),
nothing else. Owed: unpause (the owner's word), then drop `plex.preferences`
and `plex.libraries` from talos's values; the kind proof. Record:
`docs/superpowers/specs/2026-12-16-plex-configuration-resources-design.md`.

**The recommender service, phases 1 to 3 (2026-12-16, owner: "Begin phase 1
and run implementer agents for phase 2 and phase 3 - skip tests until all 3
phases are complete then test all of them together"; then "Commit, push and
roll - check live deploy - afterwards, do the kind e2e proof"): live on
talos since 2026-12-16, proven on kind the same day.** It replaces how a recommended
PlexCollection is filled; the `llm` import lists are as they were.
Phase 1, the feed: cluster-plex answers `GET /api/v1/activity` (what each
account played, marked and rated after a cursor, out of Plex's own tables,
with what Plex holds of each show a page names and when each season first
arrived); the manager's `app/recommend/controller.Feed` reads it every 30 s
through `pkg/plexpush`, rebuilds the whole signals record of each person a
page names (`pkg/recommend/signals`, bucket `clustarr-recommend-signals`),
and tells the due pass what changed; a repair rebuilds everyone at start and
every six hours, and is what finds a new season of a series someone had
watched through (`arrived`). The history pass reads the signals records, not
Plex.
Phase 2, taste and Top picks: the agent works a person's signals into
weights, pools and scores with no model (`pkg/recommend/{taste,likeness,
pool,score,profile,memory}`), and a turn (`pkg/recommend/harness`, tasks on
`recommend-build`) asks the model, which explores through the in-process
MCP server `clustarr-media` (`pkg/mcp/media`: resources, six tools, one
prompt) inside a budget of calls and a window cut to `--llm-context`; every
pick is checked against what the model was shown. The manager keeps the
catalog the agent reads (`Catalog`, bucket `clustarr-recommend-catalog`),
publishes a person's turn once they are quiet (`Due`: 10 minutes quiet, 60
at most, weekly, and a rebuild when a declaration changes) and applies the
picks as members (`Collections`).
Phase 3, rows and who sees them: `spec.recommended.rows` (1 to 10, one user
when above 1) gives a person Up next and "Because you liked" panels beside
Top picks, formed with no model on every change (`pkg/recommend/rows`, the
`recommend-settle` consumer) and ordered by the model in a turn's near ask;
the keeper makes a PlexCollection for each row, owned by the declared one,
and writes `status.recommended`, all under `catalog-recommend-rows`. A row
is its person's alone: each of their collections carries the label
`Clustarr-rec-<account>` (`spec.labels`, which cluster-plex puts on the
Plex collection), and the users controller excludes every other person's
label on each Active share (`status.excludedLabels`). Only the owner and
Active PlexUsers are given collections.
The data service carries the new fields (`plex.proto`), and the ui's save of
a collection names only what its form shows, so it keeps `rows` and
`labels`. `pkg/recommend/rank` holds the import lists' model calls, so the
task schema links no tracing again.
Tested together on 2026-12-16: every touched package under the race
detector, the cluster-plex route on Plex's schema in a real Postgres, and
one envtest pass over the CRD rules and the touched controllers; the rules
were falsified one by one.
On talos (chart 0.6.39): cluster-plex `b8e7b76` first, the two CRDs by hand,
then Helm rev 882 on `sha-a6df63d` and the manager alone on `sha-8046b56` at
rev 884. The first roll showed three things, fixed in `8046b56da`. A share
plex.tv holds other than its spec (`NotKept`: Live TV for a friend outside
the Home) was never told of a row label, because the hold that stops such a
share being asked every pass held the label too: the hold is now of the ask
this process last sent, so a new label, and a new process, ask once. Plex
keeps a label with a capital first letter, so it is written
`Clustarr-rec-<account>` and known in either case. And the first turn was
chosen from the 435 of 1,490 movies the catalog's first pass had written:
no turn is published until a pass of this process has been through the
library (`Catalog.Ready`), and every shelf was built again once
(`rebuildVersion`).
Read on the live server: the feed wrote five accounts' signals at its first
repair; the catalog holds 1,490 movies and 974 series; a rebuild turn on
qwen4-35b-a3b through llama-swap took two and a half to three and a half
minutes, made 4 and 6 tool calls that all answered (llama.cpp's tool
calling, and the schema-bound answer with tools off, both work) and wrote
19 and 20 picks; cluster-plex put the label on the Plex collection; and,
signed in as the one person with an Active share, the collection and its
row are not there (42 collections against the owner's 43) while all 1,457
movies still are: **a share's label exclusion hides a labelled
collection**. The agent holds 26 to 64 MiB (limit 512Mi, to be sized from
Goldilocks), the manager 300 MiB.
**Not covered on talos:** a member of the owner's Plex Home with no PlexUser
has no share clustarr keeps, so the three there still see the owner's rows;
the near ask and the rows themselves (the one collection declares
`rows: 1`).
**On kind (2026-12-16):** `TestRecommendedRowsAreChosenForTheirPersonAlone`
(`test/e2e/recommend_test.go`) passes in 408 s on the real manager,
recommend agent, NATS and library store, with `plex-stub`
(`test/fixtures/plex/stub`: the Plex deployment's API, plex.tv, the Plex
server and Plex's metadata service), `llm-stub` (`test/fixtures/llm/stub`: a
model that calls `search_library` once and answers a schema from its enums)
and two families of films in `tmdbstub` that are alike to one another. It
shows the whole path: 21 films scanned, the owner's two plays and ratings
read by the feed, the catalog written, a turn in which the model calls a
tool of the agent's MCP server and then answers `shelf_top`, the picks as
members, the label `Clustarr-rec-1`, Up next and a model-filled "Because
you liked ..." row as child collections owned by the declared one and
labelled the same, and plex.tv told to exclude that label on the one other
person's share. It cannot show Plex hiding the collection (read on talos,
above). The rig runs the recommend agent and gives the manager
`--recommend-catalog-every=20s`, a flag this added (0: every ten minutes).
What the rig itself taught: a kind cluster from before ADR-0030 still
serves the five declared kinds as CRDs and the manager's start guard
refuses to start (`make install` removes no CRD; they were deleted from the
rig, and `hack/e2e.sh` now prints why a workload is not ready); six
MetadataProviders made by hand on 2026-11-26 with no stub behind them made
every metadata task wait out a 30 s timeout (deleted from the rig); and a
scenario whose films have fixed TMDB ids deletes what an earlier failed run
of itself left before it starts.
**With a member of the Home (the same day, 287 s, images built from
15efa1799):** the plex.tv fixture holds a member with a name, no username
and Live TV at level 2; a PlexUser with `home: true` reads Active by that
name, the member's one play is its signals under that name, a second
collection naming it is filled from a turn of its own (the owner's Top
picks were three films the owner had not played, the member's three films
the member had not, two of them the owner's plays) and labelled
`Clustarr-rec-5151`; the friend's share excludes both labels, the member's
the owner's alone, with `"allowTuners":2` in the update, no invite and no
removal. **The whole suite on that rig is not green** (one run, 2026-12-16,
43 minutes: 25 passed, 17 failed, 3 skipped). Read: the rig's pods reach
the Internet (`TestTheClusterReachesNoInternet`); `TestIndexerFailureBackoff`
names a Deployment that no longer exists; `TestLibraryRescan` found its
film owned by a Movie an earlier failed run left; this scenario asserted
`status.filesMatched` when the scan was Completed, which is when the walk
is done and not when the manager has recorded it (2 of 21; the scenario now
asks for what the walk saw, and passes alone). The other thirteen were not
diagnosed.
Phase 4 (wants and Something different) is not built. Record:
`docs/superpowers/specs/2026-12-16-recommender-service-design.md`.

**A member of the owner's Plex Home is managed when a PlexUser says it is
one (2026-12-16, owner: "until you have evidence both the Nick managed user
and the appkins user have separate recommendations with proper tagged
filtering").** A managed member has a name and no username, and a share of
the server shaped as a friend's. `PlexUser.spec.home` names the member as
the Home does; the users controller brings its share to the spec with every
other person's row label excluded, and that is all it does: a member is
never invited (no member of the name, or two, sends nothing), its share is
never removed (`spec.expires` is refused; deleting the PlexUser leaves the
share), and a PlexUser without `spec.home` whose account is a member's name
is refused where it used to invite whoever holds that username at plex.tv.
An update keeps the Live TV level a share has (a member reads 2, Live TV
and the DVR). The recommender names a person by `recommend.PersonName`
(the username, or the Home's name for a member with none), so a member with
an Active PlexUser is given rows and a label as anyone managed is. The
owner's account cannot be restricted and sees every person's collections;
`spec.visibility` can keep them off the owner's Home. The ui's Manage on a
member's row carries the name and `home`. Record: the design's §18.
**On talos the same day** (Helm rev 886, manager and ui `sha-7a588d6`; the
PlexUser CRD applied by hand; then rev 888, the manager on `sha-15efa17`):
one member declared with `home: true` and a share as plex.tv held it, and a
recommended collection naming the member, on the Home of shared users only
(`visibility: {friendsHome: true}`). The member's PlexUser read Active by
its Home name within seconds and plex.tv held the owner's row label
excluded on its movie and TV filters, Live TV still at level 2. The feed
rebuilt the member's signals as managed inside 30 s, a turn was published
once the catalog pass had run, and within eight minutes of being declared
the collection held 18 films and the member's own label; the friend's
share excluded both labels before it was filled. Read on the Plex server with each person's
token: the owner sees both collections (44 in Movies), the member its own
and not the owner's (43; the owner's answers 404), the friend neither (42;
both answer 404); the two collections share 2 of their 20 and 18 films.
**What the roll showed: a share of every library names no section to
plex.tv.** `UpdateShare` sent every section id beside `"allLibraries":
true`, plex.tv kept a list, and the member's share went from all libraries
to the same four listed (the friend's had read so since 2026-12-08, as "the
libraries" in its `NotKept`). plex.tv's web client sends `settings` and
`librarySectionIds`, an empty list for "All Libraries" (read in its
bundle, 4.163.0); `UpdateShare` sends that now (15efa1799), the fake
plex.tv keeps what plex.tv keeps, and at rev 888 both shares read all
libraries again. Not done: the two other members of the Home have no
PlexUser and see everyone's rows.

**Everyone is given recommendations with nobody declared by hand
(2026-12-16, owner: "Ensure *all* users have personal recommendations
automatically").** A read-only review of talos found two lists, both of
films with `rows: 1`, for two of five people: no show library was
recommended from, the friend had a PlexUser and no collection, and two
members of the Home had no PlexUser. Two fields answer it, and no person is
written anywhere. `PlexCollection.spec.recommended.everyone` makes a
collection a declaration for each person: the keeper
(`app/recommend/controller/people.go`) keeps one like it, named
`<declaration>-<account>` and owned by it, for the owner and for every
managed person, with `{name}` in its title, sortTitle and summary read as
the person's name, under the field manager `catalog-recommend-people`; one
that is not the owner's shows on the Home of the people shared with and
nowhere else; a collection of the same library and item type declared by
hand for one person stands in place of theirs; the declaration itself
holds nothing. `PlexSharing.spec.adopt` has the users controller
(`app/catalog/controller/plex/users/adopt.go`) create a PlexUser, labelled
`clustarr.io/origin: adopted`, for every accepted share none declares,
stating the share as plex.tv holds it (every library as none named, the
features, the filters less the recommender's own labels, `home` for a
member of the Home), so that the person is managed and their share can be
told to exclude everybody else's rows; a share whose filters a PlexUser
cannot state whole, a pending invite and a name two people answer to are
left, and the PlexSharing's Synced message says which.
**What reading the live shares first showed:** one member's share holds a
Plex restriction profile, 34 content ratings form-encoded
(`UK%3A+Uc`, `0%2B`), and `sharing.ParseFilter` and `Encode` did not read
and write that shape: the first sync of that share would have rewritten
that list (`0+` as what Plex reads as "0 "). The codec is Plex's now,
and an update sends back whatever part of a filter it does not change byte
for byte (`Filter.EncodeOver`), a `null` filter as `null`. Record: the
design's §19.
**On talos the same night** (the design's §20): the two CRDs by hand, the
manager and the ui on `sha-fcb5b24` at Helm rev 889, `adopt: true` on the
PlexSharing and three collections that say everyone (Movies, TV Shows,
Anime; `limit: 20`, `rows: 3`). Two PlexUsers were adopted inside 10 s and
13 collections made inside two minutes, one for each of five people in
each library less the two a hand-declared collection stands for. Four
things the roll showed, each fixed and pushed:
- **A session sized by the model's own count** (`d3a325926`). Show
  libraries' asks ended `cut short at the token limit`: the session was
  sized at four characters a token and Qwen counts 2.4, so a commit's
  prompt was 32,298 of the server's 32,768 tokens. The session is held to
  what the server's `/tokenize` counts, each request leaves its own answer
  limit, and one cut short is asked again with low effort. Read in
  llama.cpp's log, which llama-swap serves at `/logs/stream/upstream`.
- **Top picks is whole** (`f2e6de145`, manager at rev 891). Asked for up
  to 20, the model named one or two; the places it leaves open are filled
  from the row's window in score order, and `rebuildVersion` 3 had
  everyone's rows chosen again.
- **A title on Top picks is not passed over** (`d77f38348`). Answers
  listed under `passed` the titles they had just placed, and a passed-over
  title is refused for 180 days: a restricted member's row of six was
  refused whole. The record is healed as it is read, and each ask says
  what `passed` is for.
- **A person held to content ratings saw none of their rows**
  (`1f87578ed`, cluster-plex `e27faf4`). Plex reads a share's rating list
  against the collection's own `contentRating`, and a collection has none.
  `PlexCollection.spec.contentRating` is stated by the keeper for such a
  person (the first of the collection's titles every list holds) and
  written to Plex by cluster-plex, which records it in
  `status.contentRating` and takes off only what it put on.
The recommend agent ran each fix from an image set on its Deployment by
kubectl (`native:sha-d77f383` since 01:54Z; the chart's native tag was not
moved, so a Helm revision puts it back on `sha-a6df63d`).
**On kind:** `TestRecommendedRowsAreChosenForTheirPersonAlone` passes in
763 s on images built from `d77f38348`. The content-rating change is not
on that rig: its Plex stub knows no share's rating filter.
**Read on talos at 03:05Z, signed in to Plex as each of the five people**
(the table of each person's rows was not kept with this record). Each of
the four with an ordinary share has the other four's labels
excluded and is shown their own rows on Home and nobody else's anywhere;
the owner's are on each library's Recommended tab, and the owner, whose
account cannot be restricted, finds the others' in the Collections list
only. The member under a restriction profile is shown their three rows on
Home and no other collection.
**Not rolled, and what stands in its place:** the keeper's half of the
content rating (the manager is `sha-f2e6de1`) and cluster-plex's (the Plex
pods are `b8e7b76`; a roll of them is the owner's to call). The CRD is
applied (03:01Z), so a manager from main starts clean. Until both run,
the restricted member's three collections carry a rating set by hand
through the Plex API (`G` on Movies, `TV-G` on the two of shows), which a
collection Plex makes afresh will not have.
**Open:** on rows chosen again the model named few of the 20 and the fill
supplied the rest, and whether that is the
trimmed session or its judgement was not separated; a turn that fails
redoes all of that person's collections; two people under restriction
profiles would see each other's rated rows where their lists meet (their
shares take no label exclusion); titles passed over before the fix as
"not in the window" stay refused until they lapse; the model's server
answers 500 to two requests at once (seen at each agent pod switch).

**The recommender read again and seven things changed (2026-12-29, built,
proven on kind for its rows and its wants, on talos since that night).**
Owner: "Identify methods to improve the recommendation
engine", then "Do 1 then the rest together". What was read on talos first
(the design's §21.1): the agent had been put back on `sha-a6df63d` by Helm
rev 892, so the token, fill and passed-over fixes above were not running;
the score ordered a library by its community rating whatever the person
had watched; most pools were of one title; three of five people had too
little history for a turn to mean anything and were given one weekly; and
nothing counted whether a pick was ever watched.
- **1, rolled:** the chart's native tag moved to main's (`sha-23140d1`,
  Helm rev 893), so the recommend agent keeps those fixes across a
  revision.
- **2 to 7, built** (the design's §21.2): the score starts at the
  community rating and is moved by what the person made of the title's
  neighbours; a mark and a film stopped part way count for a little;
  likeness is read on the library's own scale; a quarter of the window is
  held for what the record speaks for; a thin person's shelf asks no
  model, and a week with nothing learned asks none either;
  `hack/recommend-eval` replays the model-free half on dumps, and picks
  watched and ignored are counted by row; Something different, each
  person's wants (bucket `clustarr-recommend-wants`, ImportList source
  `spec.recommended`) and the why page
  (`/library/collections/{namespace}/{name}/why`) are phase 4.
- **A review of the whole change** found nine things, each fixed with a
  test that fails without it (§21.7). The one that mattered: a wanted
  title leaves its list by being downloaded, so a list that removes what
  left it would have deleted what it fetched; admission now refuses an llm
  or recommended list any sync level but `disabled` and `logOnly`.
**What the replay says** (§21.6): on five people's dumps the new order
places a hidden title no better than the community rating does, within
the error; with this much history it can guard against harm and cannot
show a gain. What is shown is that the head of each person's window reads
as their taste.
**The owner's to decide:** no ImportList names `spec.recommended` yet (the
counts on talos are below); whether a want needs evidence
(`wants.MinConfidence`) or the score alone as §10 says; and an embedding
model on llama-swap. The roll of cluster-plex `e27faf4` was among them and
is done: it went to talos with the cloud catalogue's roll of 2026-12-30
(below), and after it the three collections of the member held to content
ratings read `status.contentRating` as their specs state (G, TV-G and TV-Y,
each on that share's list), the shows row's rating, set by hand on
2026-12-17, put back from TV-G to the spec's TV-Y. That is read from the
resources; nobody signed in as that account to look.
**On kind** (2026-12-29; manager, ui and the recommend agent on images
built from a clean export of `d12ed49fd`, the test run from that export):
`TestRecommendedRowsAreChosenForTheirPersonAlone` passes in 677 s with the
owner's five plays asked about with the model and the member's one play
and the two people with none given the window with no request. Two runs
before it failed for reasons of the rig and not of the change: an
ImportList CRD applied from its raw base lost the `part-of` label the
suite's gate counts CRDs by, and after a manager restart the metadata
agent sat silent for six minutes behind two audnexus author lookups that
another scenario's Authors left behind, so the films' metadata timed out.
**On kind, the wants** (2026-12-30; the manager and the recommend and
import agents on the images of `d12ed49fd`, the test from the tree): the
same scenario has a wants leg and passes with it in 767 s. tmdb-stub lists
the Orbit family's last two films beside its first, which the owner played
and the library stops short of; the settle published with the owner's
rebuild looked both up through the metadata agent and kept them in
`clustarr-recommend-wants` (confidence 0.68) with no model asked; and an
ImportList naming the owner under `spec.recommended`, in the other case and
at a bar of 7.0, had the import agent read that record and the manager make
a Movie for each on the list's defaults, and for no other film. Against the
tmdb-stub of before it fails on the owner's wants being empty. A rig kept
from an earlier run holds the films' documents in `clustarr-metadata-cache`
and in the metadata agent's memory: the keys `movie.v10.tmdb=9002*` were
deleted and the agent restarted before the stub's new answer was read. And
the run straight after that restart failed where one did on 2026-12-29, at
"every film has a file and a Plex id" with 14 of 21 done: for some minutes
after it starts the rig's metadata agent works through marker lookups to
`api.theintrodb.org`, which the rig's `e2e-no-internet` policy leaves to
time out one at a time (45 in the first minute). That, and not the audnexus
lookups named above, is the likelier cause of the earlier failure too. Ten
minutes after a restart the scenario passes.
**Not proven on kind:** Something different has no kind leg. The model stub
answers no far ask, and the band needs titles that share an ethos with what
a person watched and little of its surface: a third fixture family, which
the scenario's library does not have.
**On talos since 2026-12-29** (Helm rev 894 on `sha-b9732a9`, one roll
shared with the Plex Home member's fix below, the recommend agent's memory
limit 77Mi to 128Mi in it): the manager made `clustarr-recommend-wants` and
at 23:43:55Z published a rebuild and a settle for each of seven people.
Five whose records are thin were given their shelves with no request to the
model, each person's three libraries inside a second (outcome `thin`). The
two with a record took 26 and 35 minutes for three libraries each, an ask
four to eight minutes; one ask's exploring was ended at its token budget and
it answered all the same, and none was cut short. The round was over in 61
minutes and about 0.93 million tokens (the weekly rebuild of five people on
2026-12-24 took 100 minutes). The agent was not restarted; its working set
peaked at about 80Mi (its Go heap under 65 MiB), which the old limit would
not have held. No row of Something different was formed, because no collection
on talos has the five rows it starts at (`rows.FarFromRows`).
**The wants on talos, read 2026-12-30 00:30Z.** Two people have any. At 8.0
the owner has 24 (18 films no list has asked for, 6 series that are library
rows already waiting for their files; the first settle, with 30 of the 40
leads answered inside its 20 s, had 11) and one other person 36 (17 films,
19 series already waiting); nobody else has one. So two lists at 8.0 would
add about 35 films and no series, and the count moves with each settle. The
highest score is 9.7. The steadied score is an order and is not held to 10:
on kind, where five films are rated 10 and are much alike, the two wants
stand at 13.0.
**Found on talos after the roll, fixed in the tree and not rolled:**
- **No series outside the library could be looked up.** A provider's list
  names a show by its TMDB id; a series is keyed by its TheTVDB id; and no
  resolver answered one from the other (TMDB's resolved films only,
  TheTVDB's resolves from an IMDb id). `rpc.catalog.metadata.resolve` for a
  series by TMDB id answered its Plex id and nothing else, so the
  recommender's gateway refused every such series: the tools since phase 1,
  and now the leads, which is why every series wanted is a row already
  waiting. The TMDB client's resolver now answers a series' TheTVDB and
  IMDb ids from `/tv/{id}/external_ids` (the test's answer is TMDB's own,
  recorded). It serves import lists too: an item that names a show by its
  TMDB id alone, which resolved to nothing, may now be added. On talos two
  list items fail for want of a TheTVDB id at every sync (34 warnings in
  the seven days before).
- **"a season in 1 days"** on the why page and in the prompt is "a season
  in a day".
The why page was read in a browser against the live data service for the
owner's shows (rows, bases, sources in words, notes, recent turns, wants);
the season wording was its one fault.
**The owner's rows were off the owner's Home, and are on it (2026-12-30).**
Owner: "Determine why recommendations are turned off for the owner user's
Plex account", then "Patch the four as well as update the terraform code
(but do not plan/apply)". Nothing in the recommender was off: the owner's
turn of 00:10Z had written its picks and their six collections read Synced.
What was off was Plex's Home switch, the one for the owner's own Home
(`visibility.home`), on each of the six, because the declarations said
`home: false`: `recommended-for-appkins` (Movies, declared by hand on
2026-12-16 for the library's Recommended tab alone) and the three that say
everyone (2026-12-17, "on the library's Recommended tab for the owner and
on Home for everyone else"). Neither was the owner's word, and the design's
§5.10 has the owner's rows on the owner's Home. The keeper gives the
owner's collection its declaration's visibility whole and anybody else's
`friendsHome` alone (`personSpec`), and a row takes its collection's, so
one field on four resources decided it. The four were patched to
`visibility.home: true` by kubectl at 02:48Z. The keeper carried it to the
owner's five collections of the two declarations inside four minutes,
cluster-plex wrote it ("put back what Plex held differently: visibility"),
and Plex's own `/hubs/sections/<n>/manage`, read with the owner's token at
02:54Z, has Home on for the six (Movies one, TV Shows two, Anime three) and
for no other person's recommended row. Not read: the owner's Home in a Plex
client. The six stand at the end of each library's hub order, after the
rows its PlexHubLayout declares, since no layout names them.
**In Terraform, not planned and not applied:** cluster-bootstrap `bbb9d02`
(local) gives the module the kind `plexcollections` and declares the four
in `clustarr/resources.yaml` as talos holds them. A reconciling
ClusterResourceSet patches from the live object to the declared one
(`client.MergeFrom(current)`, cluster-api 1.15,
`clusterresourceset_scope.go`), so **what a declaration leaves out is
removed at every re-apply of the set**. The hand-declared collection
therefore declares the label the manager gives it (`Clustarr-rec-<account>`;
`labelDeclared` leaves a label that is there alone); its members are not
declared and are removed until the keeper's next pass, and Plex keeps its
items meanwhile (cluster-plex's `syncMembers` never empties a collection);
and each of the four loses cluster-plex's finalizer until cluster-plex's
next apply. A server dry run of that patch was admitted for the four and
changed no declared field; `terraform validate` passes.

**A library's recommended collections are one hub in its layout
(2026-12-30, built, proven on kind for clustarr's half, and live on talos
at Helm revision 897).** Owner: "Can we manage the
position on home for *all* recommended and apply to each collection instead
of adding entries for each generated recommended collection?", then "Go
ahead with the new field as well as the recommended placement for
recommended. The result should be a combined \"Hub\" for each library i.e
\"Recommended Movies\", \"Recommended Shows\", etc". A PlexHubLayout
entry `recommended: true` stands for every recommender collection of the
library and gives them their place; each keeps its own visibility. Plex has
no hub of hubs, so the combined hub is one entry and one row on the Hubs
page ("Recommended Movies", "Recommended Shows", "Recommended Anime"); a
collection's title in Plex is unchanged. Records: the hub-layouts design's
§6, cluster-plex's hub-layout design §8, `docs/claude/ui.md`. Commits:
clustarr "PlexHubLayout: the entry `recommended: true`", cluster-plex
`3f6094d`, both pushed at 03:51Z. Proven: the three CEL rules on an envtest API server
(`TestPlexHubLayoutEntryCEL`), the Hubs page in headless Chromium on the
preview rig (one row a library, the sheet, a move writing one entry),
cluster-plex's placement against its fake PMS. **Not proven: a write to a
real Plex.** The kind rig runs no cluster-plex and hub writes need a claimed
server, so the first real moves are talos's. The nearest thing, read-only:
`3f6094d`'s hub sync run against talos's own layouts, collections and Plex's
hub lists with every write kept in memory (03:55Z). With the layouts as
they are it writes nothing in sections 3, 4 and 36 and marks 8, 7 and 8
hubs in status, so the image alone moves nothing; with the entry second it
makes 8, 7 and 8 moves, order only, no visibility write, and the
recommender's hubs stand at places 1 to 8 (1 to 7 for TV Shows) in one
block after Recently Added. **On kind (04:25Z), clustarr's half:** the
kind rig's manager and ui on the CI image `sha-db7a746`, the CRD as
kustomize renders it, a layout whose status marks two hubs as cluster-plex
would (the rig runs none, so that status was written by hand): the Hubs
page read one row, "Recommended Movies"; a move of it through the ui's own
route wrote one `{recommended: true}` entry second through the data service
and the page then listed it there. The objects were deleted and the rig put
back on its own image. **On talos:** the PlexHubLayout CRD was applied
by hand at 03:50Z (raw base, `clustarr-deploy`, `--force-conflicts` for
`.spec.versions`; generation 2, the three layouts still Synced), and a
server dry run admits the entry second in each layout and refuses one with
`home: true`. **Rolled (owner, 2026-12-30, asked what the two rolls carry: "Deploy
all now").** Indexer and IPTVProvider CRDs by hand at 04:29Z (the head's
manager is built against them; both changes are a status list and
descriptions). `kubectl set image sts/plex` to cluster-plex `3f6094d` at
04:29:35Z while `plex.discoverSearch` stood in `plex-config`; the three
pods Ready by 04:32:54Z, each logging the search line once with mode add,
and the layouts' status marking 8, 8 and 7 hubs with nothing moved, as the
read-only run said. Then one HelmChartProxy patch (04:34:47Z; revision 897
deployed 04:35:30Z): cluster-plex tag `3f6094d`, `image.ui` and
`image.clustarr` `sha-db7a746`, and the managed-accounts session's edit of
the discoverSearch comment (the `restrictionProfiles` line gone); the
values differ from revision 896's in those four keys alone. That image of
cluster-plex also carries that session's content-rating filter of the cloud
search (`d9a1110`, `b46bdbb`), which the owner's answer covered; it put its
section back in `plex-config` after the Helm run. What the revision
restarted: the manager, the ui, plex-proxy, and the eight agent Deployments
on their own image (`native:sha-b9732a9`), since the pod templates'
`app.kubernetes.io/version` label follows `image.clustarr.tag`; not the
Plex pods (set already), the engines, the Live TV executor or markers.
Manager and ui came up with no error logged. **The layouts:** `movies`,
`tv-shows` and `anime` took `{recommended: true}` at `/spec/hubs/1` at
04:36:17Z (a JSON patch that tests entry 0 is Recently Added); all three
read "applied to Plex: order" within six seconds. Plex's own
`/hubs/sections/{3,4,36}/manage`, read with the owner's token: Recently
Added first, the recommender's hubs at places 1 to 7, 1 to 7 and 1 to 8 in
one block (a person's own, then its rows), the next built-in hub after
them, and no hub's visibility differing from its collection's
`spec.visibility`. Not seen: a Plex client, and the Hubs page on talos (it
is behind the sign-in; the same image showed the row on kind).
cluster-bootstrap `410757a` (local) has the three tags. The three layouts
are kubectl-made and not in Terraform. **`recommended-for-nick` is gone**
(owner: "Remove it"; the managed profile it named no longer exists):
deleted at 04:36:06Z, and cluster-plex deleted Plex's collection (ratingKey
72080). **Not done: the titles.** Asked how "a combined Hub" was read, the
owner chose "Also retitle in Plex" (each person's own collection to read
"Recommended Movies", "Recommended Shows", "Recommended Anime"). The
declarations' titles were left as they are, because cluster-plex keeps one
PlexCollection of a title in a library (`firstHolder` in
`pkg/plex/collections/controller.go`; `find` adopts by title): with one
title for everyone, every person's collection but the oldest of a library
would read Conflict and change nothing in Plex, which is what `rowTitle`
puts a row's owner in its title to avoid (talos, 2026-12-17). Put to the
owner, who said "Check Plex first, then build". **Checked, and it cannot be
done with the collections as they are: the rule is Plex's.** On the shared
rig's unclaimed PMS 1.43.5.11079, in a throwaway library of four matched
films, two normal collections made under one title came back as two rating
keys over one list of members (each listed the other's films), and a rename
to a title another holds was a 409. One title for everyone would make every
person's picks one list. Nothing was built for it, the three `everyone`
declarations keep `{name}` in their titles, and they must (never patch it
out). cluster-plex `d516c1c` keeps the check as a live test
(`TestLiveANormalCollectionIsItsTitle`, run only with
`CLUSTERPLEX_TEST_PMS_URL`) and says so beside its one-holder rule. What
does stay apart: two smart collections of one title, and a smart filter
may name films by a comma list of guids; Plex shows those in its own sort
order, not the recommender's ranking. A recommended collection as a filter
and not as members is a different design; the owner's to decide, not built.
The rig was left as found (the library deleted, its files removed).

**A Plex watchlist that changed is synced at the next poll (2026-12-31,
on talos since revision 917, sha-20ed892).** Owner: "Can we create a
reconciler/service loop that keeps tokens for all managed users and
periodically calls the watchlist endpoint (every couple of minutes maybe)".
Plex announces a watchlist change nowhere (not on the server's event stream,
not in its database), so the import agent asks: every `spec.refreshInterval`
(2 min unset, 15 s at the least and refused below; owner: "The CRD should let
us control the polling interval *and* respect it - minimum poll should be
15s"), for each list with `spec.plex`, the newest title and the length of each account's
watchlist with the last ETag (304 and no body when unchanged), on tokens kept
in memory; a different answer syncs that list at once
(`pkg/importlist/plex.Watch`, `app/import/worker/importlist/watch.go`).
Design: §9 of `docs/superpowers/specs/2026-12-30-plex-home-watchlists-design.md`.
At the roll plex.tv answered the Home list's first sync 429: a sync switched to
every member again for each kind. The syncs and the watch now share one store
of members' tokens (`plex.Tokens`), so a member is switched to once and again
only when Discover refuses the token. On talos since revision 918, sha-fd52fcc,
built from the branch `fix/plex-home-tokens` (sha-20ed892 and that fix alone,
because main held work not ready for talos): the first sync after it read every
member for both kinds with no 429.
The import agent runs up to three replicas when downloads wait, and each
watched on tokens of its own (429 again, 15:22Z): since revision 920,
sha-f82c810 of the same branch, one watches at a time
(`importlist.Worker.claimWatch`, a claim in `clustarr-importlist`).
A film put on a managed member's watchlist was in the list's synced status 17 s
later (talos, 16:06:54Z to 16:07:11Z). The same day the import agent was
OOM-killed at 390Mi five times: a 4K probe holds ~115 MiB of C heap and nothing
capped how many ran. sha-0335903 (same branch) probes one video and two audio
files at a time (`pkg/mediainfo/native`, `enter`); four at once went from 500 to
170 MiB, measured on a workstation.
**Proven:** unit tests (seven faults each failing one), the worker's and the
agent's envtest suites, and the built `Watch` against the real Plex: the owner
and four managed members, one profile switch each, then 304s only. **Not
seen:** a title added on a device arriving through the built loop. Friends'
feed and any `custom` list with an interval are watched the same way
(`pkg/importlist/custom.Watch`); every other list is synced whole at the
interval it sets, the old minimums being what an unset one waits (owner, asked
whether those are kept to too: "Yes").

**A Plex Home list reads a member behind a PIN and says who asked
(2026-12-30, built, proven on the kind rig, and on talos since Helm
revision 900 at 15:54Z, the roll its own entry below records).** Owner, on
the two things the Home watchlists change left unbuilt: "Build it". Design: §8 of
`docs/superpowers/specs/2026-12-30-plex-home-watchlists-design.md`.
**The PIN** is in the list's own Secret under `pins` (`Robin: 1234`, one
entry a member, on lines or with commas between, or a JSON object;
`plex.ParsePINs`), sent in the query of the profile switch for a member the
Home lists as protected and for nobody else (`sharing.TV.SwitchHome(ctx,
uuid, pin)`); none held stops the fetch before any switch
(`ErrProtected`), a switch plex.tv answers 403 is the PIN's refusal
(`ErrPIN`), and no error, log line or status carries a PIN
(`sharing.TV.do` drops the address a client's own error names; a refused
switch's error leaves plex.tv's words out). **Who asked** is
`spec.source.requestedBy` on what the list adds (`commonv1.AddSource`, a
set of at most 16 names): the Home reader names the members on each merged
title, the snapshot carries it (`schema.ListedItem.requestedBy`), the
controller declares it at every sync (`addSource`), so it follows the
watchlists, and the item's page lists it under Requested By. No CRD of a
settings kind changed (the six library schemas under `pkg/library/schemas`
did, and the data service's `AddSource`). **Proven:** the unit suites,
seventeen faults each failing one; `TestAHomeListsFilmsSayWhoAskedAtEverySync`
on envtest (worker and controller against the stub: four films naming
their members, the names released when the list read one member, a wrong
PIN failing with the member named and nothing changed); the built reader
against the real plex.tv, read-only (two films and a show, each naming its
one member); the page and the form in a browser; and the kind rig
(`TestImportListPlexHomeMembersWatchlists`, three legs: every managed
member read with the Secret's PIN, four Movies added each naming its
members in `spec.source.requestedBy`, and the list failing with the
member's name when the Secret holds no PIN; manager, import agent and stub
on images built from a clean copy of the change, the rig put back after).
**Found by the kind run and fixed with it:** a list made 1 ms before its
task reached the agent was read as gone from the agent's cache and its task
discarded, leaving it without a sync until the next interval; the list
worker asks the apiserver before it discards
(`TestAListTheCacheHasNotSeenIsReadFromTheAPIServer`; the note is in
`docs/claude/gotchas.md`, with the scan worker's same read, left as it
is). **Not seen:** plex.tv's
answer to a real protected profile: no member of the owner's Home has a
PIN, so the 403 (code 1041) is other clients' record, and the reader reads
any 403 to a switch as the PIN's. A Movie and a Series at every cap grow
2,131 bytes (`TestMediaFileAtEveryCapFitsTheBudget` failed for both
before, on their status). **On talos** (Helm revision 900): the list's
scheduled sync of 2026-12-30 20:23Z read three items, two films and a
series, each saying which member asked.

**A Plex list may follow its Home's managed members (2026-12-30, built,
proven on kind and live on talos).** Owner: "Investigate, design and
implement a method to properly retrieve managed plex user watchlists for
importing in clustarr". Design and the probe's results:
`docs/superpowers/specs/2026-12-30-plex-home-watchlists-design.md`. What
was found on the owner's token, read-only: a managed member's watchlist
answers nothing but the member's own token (the community API that reads a
friend's says `User not found`; the friends RSS feed leaves it out), and
plex.tv gives that token by the profile switch
(`POST /api/v2/home/users/<uuid>/switch`), the same one each time from one
client identifier, the owner's token untouched, the member's PIN the only
gate. Built: `ImportList.spec.plex.{accounts: own|managed, members}`;
`pkg/importlist/plex.Home` (the Home listed, a token asked for each managed
member under `clustarr-watchlists`, each watchlist read, the titles merged;
anything that stops one member fails the fetch, and a member behind a PIN
is refused by name); `sharing.TV.Home` and `SwitchHome`; the agent's
`--plex-tv-base-url`; the proto and the form. **Proven:** the built reader
against the real plex.tv returned the one film a managed member of the four
holds; the unit suites (seven faults put in the reader each failed them);
the CRD's rules on envtest (falsified); `TestImportListPlexHomeMembersWatchlists`
on kind with the import agent and the stub on images built from the commit's
tree alone (the two members read, three titles counted), the rig put back
after; the form in a browser, where a list turned back to its own account
was refused until `shapeImportListProvider` dropped the hidden names.
**Live on talos (2026-12-30; owner: "Push and deploy all", then "One list,
everyone"):** pushed; the ImportList CRD by hand; Helm revision 899
(13:38Z) by the HelmChartProxy's `image.clustarr`, `image.ui` and
`image.native` tags on `sha-026214d`, chart 0.6.39 unchanged. It restarted
the manager, the ui, the eight agents and the two engines (markers is at
no replicas); the three Plex pods kept their start times; the manager
logged no error after. `plex.discoverSearch` was put back in `plex-config`
after the run (revision 898, 13:16Z and not this work's, had removed it
and nothing had put it back). The native image brings the agents two
things for the first time: the series TMDB-to-TheTVDB resolver (c55795a2f)
and the Library Genesis mirror lookup (4ccb91a6f; no Indexer on talos
declares `spec.libgen`, so nothing asks). The list: `plex-home-watchlist`,
movie and series, `plex: {accounts: managed}` on the `plex-token` Secret,
no member named so a member made later is covered, automatic add, the
folders and profiles of `plex-watchlist`; applied by kubectl under
`clustarr-deploy` once the import agent was on the image, and declared in
cluster-bootstrap's `clustarr/resources.yaml` with the three tags (5775d09,
local, unapplied). Its first sync (13:40:05Z) read one title and added one
Movie, `lastError` empty; that film's file was already under the movies
root, so the row took the file 86 s later and nothing was grabbed. It
syncs every 6 h. **Owed:** a managed member adding a title on a device and
the next sync requesting it. The kind rig's importlists CRD already
follows this change. Not built: a PIN, and which member a
title of a merged list came from. Not this change's:
`TestMediaFileAtEveryCapFitsTheBudget` (Movie, Series, Album over budget)
and three guard tests fail on the tree as it stood.

**A member of the owner's Plex Home with no share (2026-12-29, built,
proven on kind and live on talos).** Owner: "Determine why new managed user
accounts have no libraries in the Plex app" and "Why are those users not
listed in https://clustarr.k8s.appkins.io/plex/users?". Two managed members
made in Plex Web on 2026-12-28 held no share of the server: Plex Web makes
a member in two requests, the account and then one share for each server
ticked, and with none ticked there is no share. plex.tv's `/api/users`,
which was the pass's whole world, lists only the people who hold a share
of one of the owner's servers, so neither was a PlexUser, a row of
`status.unmanaged` or anything adoption could declare, and a hand-made
`home: true` PlexUser would have read "the owner's Plex Home has no member
named ...". The pass now reads the Home's own list too
(`GET /api/v2/home/users`, `sharing.TV.ListHome`; an account with no Home
answers none, plex.tv not answering fails the pass). A member with no
share that no PlexUser declares is a row of `PlexSharing.status.unmanaged`
in the new state `Unshared`; the Users page lists it under Other Plex
users as "No libraries" with **Give Access**, which opens the new-user
form for that member on the sharing's defaults. A `home: true` PlexUser
for such a member is given a share (`POST /api/v2/shared_servers` by
member id, as Plex Web sends it, `sharing.TV.CreateShare`), once a
generation: a share later taken away in Plex Web reads `Removed` and is
not made again until the spec changes, and a refusal is not asked again
within the generation. **Adoption gives nobody libraries**: `adopt: true`
still declares only accepted shares, so under it alone a new member waits
for the click. **`PlexSharing.spec.shareHome`** (owner, the same day,
"Approve ... 2") is the switch that does not wait: the pass declares a
`home: true` PlexUser (origin `home`) on the sharing's defaults for every
member with no share that nobody declares, and that PlexUser's own sync
makes the share; one whose share is taken away afterwards keeps its
PlexUser (`Removed`) and is given none again, and deleting that PlexUser
has the member shared with again. Not on the Users page, as `adopt` is
not.
The `Unshared` value is in the PlexUser and PlexSharing CRDs: both are
applied by hand before the manager that writes it. Record: the Plex users
design, "A Home member with no share, as built 2026-12-29".
**On kind** (2026-12-29; manager, ui and plex-stub on images built from a
clean export of the commit, after the PlexUser and PlexSharing CRDs and
the PlexCollection one the rig held without `contentRating`):
`TestAHomeMemberWithNoShareIsListedThenGivenOne` (`test/e2e/plexhome_test.go`)
passes and, against the manager of before, fails on the member never being
listed; and by hand in a browser on the rig's ui, **Give Access** and Save
declared the PlexUser, the stub was sent one `POST /api/v2/shared_servers`
for the member's id (all libraries, the recommender's label exclusions in
its filters), the PlexUser read `Active` and the row left the list.
`TestSharingWithTheHomeGivesAMemberWithNoShareOne` (the same file; the
manager on an image built from a clean export of the `shareHome` commit,
the PlexSharing CRD applied as kustomize renders it) passes too: a
PlexSharing with `shareHome` and defaults of one library had the member
declared (origin `home`) and `Active` with one `POST` for that library;
against the manager of the first commit it fails on the member never
being declared.
**On talos since 2026-12-29** (owner: "Approve 1, 2 and 3"; one roll
shared with the recommender's d12ed49fd): the PlexUser, PlexSharing and
ImportList CRDs by hand, then Helm revision 894 at 23:41Z, the manager,
the ui and every agent on `sha-b9732a9`, chart 0.6.39 unchanged; then
`shareHome: true` on PlexSharing `plex` by `kubectl patch`, as `adopt`
was (its defaults are `{}`: a new member is given every library and no
extra). No member lacked a share by then, so the live pass has declared
nobody yet: the two members of 2026-12-28 had been given a share of
every library the same day ("Approve ... 3": `sharing.TV.CreateShare`
run once for each on the owner's token), the manager of before adopted
both, and the owner then set each to three libraries with Live TV.

**The cloud catalogue in a managed account's search (cluster-plex,
2026-12-30).** Plex gives a managed account of a Plex Home no Discover
source and no cloud search, by its own design, so such a person cannot
find a title the library lacks to put on their Watchlist. cluster-plex's
in-pod proxy (`pkg/plex/search`; `plex.discoverSearch`: `mode`
off|observe|add, `accounts` managed|everyone, `restrictionProfiles`)
answers a managed account's `GET /library/search` asked in JSON with
Plex's own answer and the titles of Plex's cloud catalogue, asked with no
token, that the caller's library lacks; such a title opens Plex's own
Discover page, which offers Add to Watchlist. Whose a token is comes from
plex.tv's list of the tokens with access to the server and the Home's
members, read by the plex.tv lease holder through the relay
(`pkg/plex/accounts`). The owner on every device, a friend and a managed
account under a restriction profile are left to Plex;
`restrictionProfiles: true` takes the last in (the cloud's titles carry
no content rating; leaving them out is the building session's reading of
"Only managed accounts", not the owner's word). Once a manager started
with a mode other than off it follows the three lines in its config file
with no restart. Record: cluster-plex `docs/configuration.md`, "The cloud
catalogue in a search".
**On talos since 2026-12-30** (owner: "1. Yes", "Only managed accounts",
"Deploy now"): cluster-plex `1f40df2` on the three Plex pods (by kubectl,
one at a time, 02:07-02:10Z) and on plex-proxy (Helm revision 896,
02:12:56Z; chart 0.6.39 unchanged), and with it a collection's own
content rating (cluster-plex e27faf4). **`plex.discoverSearch` (add,
managed) is in the `plex-config` ConfigMap by hand**: chart 0.6.39
carries cluster-plex chart 0.6.16, which does not render it. cluster-plex
chart 0.6.17 is published and talos's values already hold the key, so the
next clustarr chart takes 0.6.17. Until then every Helm run takes the
three lines out, and every search is left to Plex again within seconds:
put them back after one (no restart); a Plex pod that starts without them
stays off until it next restarts. Shown on each pod after the roll, by
the token plex.tv lists for each kind of caller: a managed account with
no restriction profile was answered the library's titles and the cloud's;
the owner's token, another of the owner's devices, a friend and the
account under a restriction profile were answered what Plex answers. Not
proven: the Apple TV, iOS and Android apps (whether they ask
`/library/search` in JSON; `clusterplex_search_requests_total` by
platform, route and result says), and the account gate on kind (the Plex
rig is unclaimed; the add itself was shown there). **clustarr reads no
managed member's Watchlist**: the owner's and the friends' are the two
read, so a title a member adds is not asked for yet.

**A managed account is shown of the cloud what its share allows
(cluster-plex d9a1110 and b46bdbb, 2026-12-30; on talos since 04:32Z
that day in cluster-plex 3f6094d, Helm revision 897).**
Owner, 2026-12-30: "We should filter the results based on the content
rating settings for a managed user". plex.tv's list of the tokens with
access holds each share's filters (`settings.filterAll`, `filterMovies`,
`filterTelevision`), and writes a restriction profile there as the
content ratings it allows (the Younger Kid profile: `contentRating=G,
TV-G,TV-Y,...` and their equivalents abroad, 34 values). The cloud's
search says no title's rating; its page of one title does, with no token,
for the titles it has a public page of. So for an account whose share
names ratings the proxy reads each title's rating there (kept a day) and
adds a title only when the share allows it, by the rule Plex holds the
library's own titles to (under a list of allowed ratings a title with
none is not shown: on talos Plex showed that account 75 of 1470 films,
exactly those rated on its list). A title whose rating the cloud does not
give is not added (`clusterplex_search_titles_withheld_total`: rating,
unrated, unread, label). `plex.discoverSearch.restrictionProfiles` is
gone with it (chart 0.6.18, published): the account under a profile
gains what its profile allows, and an account plex.tv does not list gains
nothing under `everyone` either. **Shown read-only against talos before
any roll**, the committed code run on the workstation with the live
server's answers, plex.tv's lists and the cloud: of ten searches the
account under the Younger Kid profile gained 18 titles, every one rated
G, TV-G or TV-Y; 47 were withheld for their rating, 10 for having none
and 20 because the cloud gives their page to an account alone.
**On talos since 2026-12-30 04:32Z** (owner, to the hub-layout session:
"Deploy all now", one restart of the three Plex pods for both changes):
cluster-plex 3f6094d on the Plex pods (by kubectl, 04:30-04:32Z) and on
plex-proxy (Helm revision 897, 04:35:28Z). The Helm run took the
`discoverSearch` lines out of `plex-config` as every one does; they were
put back one second after the revision read deployed, without
`restrictionProfiles`, and talos's values say the same. Shown on each
pod afterwards, by the token plex.tv lists for each caller: the owner and
a friend were answered what Plex answers, a managed account with no
profile the library's titles and the cloud's, and the account under the
Younger Kid profile only titles rated G, TV-G or TV-Y (nothing for a
search whose cloud titles are PG-13 and TV-MA). **A manager reads the
config file again only when a search arrives**: after a Helm run a pod's
log can read `plex.discoverSearch changed` to off for minutes after the
lines are back, and the first search switches it and is itself answered
in add. Until a clustarr chart carries cluster-plex 0.6.17 or later the
lines are by hand; the next one takes 0.6.18.
**Friends gain nothing from the rule, so `accounts` stays `managed`**
(owner, 2026-12-30: "Determine whether there's value in supporting cloud
search results for friend accounts"): a full account's app asks the cloud
itself, and with the cloud's titles also put into the server's answer
Plex Web showed the same results, since it merges the two by guid; a
friend's own Watchlist is one clustarr already reads.
**Plex for iOS gains the titles too, as the rule's own, with nothing set
by hand (cluster-plex 3ec0ca1; talos Helm revision 911, 2026-12-31 05:05Z;
owner, 2026-12-30: "I searched, tapped, got to the page and added to
watchlist - so this looks perfect. Lock this in we need to ensure the
solution is never lost").** A managed member's search in that app found
nothing outside the library and, once the rule added the cloud's titles,
drew nothing at all. Three things were wrong, each found on the owner's
phone (Plex for iOS 2026.24.1) with a trial on one account
(`plex.discoverSearch.trial`, written into `plex-config` by hand and read
with no restart):
(1) the app takes every row of `/library/search` for an item of the
server's and throws its whole screen away on one that names the Discover
provider as its `source`; the same row with that one field gone it draws.
(2) It opens the row as an item of the server's, `GET
/library/metadata/{24 hex}` and `/children`, which Plex answers 404; the
in-pod proxy answers both from the cloud's own page and list (asked with no
token, and with the server's own when the cloud refuses that, the owner's
watch state taken out; an account's share holds by the page's content
rating).
(3) On that page the app shows its own Watchlist button, and the press goes
from the app to Plex's cloud as the member; a member's Watchlist is read by
the `plex-home-watchlist` import list (`spec.plex.accounts: managed`).
All of it is built in for the accounts the rule takes (`mode: add`,
`accounts: managed`, which the chart renders): rows with no source for the
apps named in `asOwnPlatforms` (`iOS` alone; an app is added after a trial
has shown it draws the row, opens it and draws the page), pages for any
app. Plex Web is as it was (the row keeps its `source` and opens Plex's own
page); an app that names another platform and does not ask for media
outside the library is left to Plex. What holds it: cluster-plex
`pkg/plex/search/own_test.go` (each part with no trial set; 16 mutations
seen failing) and `docs/configuration.md`, "Plex for iOS: the titles as
rows of the server's own". What to run when it is doubted:
`python3 -I ~/.cache/clustarr-plexhome/ios-search/iosprobe.py <a managed
member's Home uuid> <a word>` (read-only, each pod: cloud rows with no
source, the film's and the show's page 200, seasons and episodes, the
owner's 404), and the counters `clusterplex_search_requests_total{platform="iOS",result="added"}`
and `clusterplex_search_title_requests_total{result="served"}`. Shown on
each of the three pods after revision 911 with no trial in `plex-config`.
Never roll cluster-plex back past `3ec0ca1` without writing the trial by
hand again (`681440d` holds the page for a trial's accounts alone; before
`7afe478` a managed member's iOS search gains nothing). The same roll day
put the database shim `.65` on the Plex pods (cluster-plex 2a5bf98,
revision 910).
**The last hop, seen 2026-12-31 05:45Z** (owner: "Check again and
thoroughly - managed user watchlist syncing was working previously"): the
show the member listed on the phone at 04:49Z was on that member's Plex
Watchlist (clustarr's own reader, `pkg/importlist/plex.Home`, run from the
workstation: four titles where the list's last sync had read three) and
not in the library, because `plex-home-watchlist` had last synced at
02:23Z and was next due at 08:23Z. Nothing was broken. One sync asked for
by a spec change (`refreshInterval: 6h` set, and taken out again after)
added it two seconds later: a Series in the `tv` root with the list as its
source and the member as `requestedBy`, 30 episodes, the first season
downloading within a minute. **A member's press waits for the list's next
sync, up to six hours**: a Plex list's interval has a floor of 6 h in code
(`providerMinRefresh`, `app/import/controller/importlist/schedule.go`), so
`refreshInterval` cannot shorten it; a list syncs at once when its spec
changes (`isDue`), which is why the titles of 2026-12-30 arrived at once:
the list was made and edited that day. The import agent sleeps at zero
replicas and is woken by the list's task (the autoscaler, on the
`import-list` consumer's lag). The ui has no "sync now" for a list.

**Nothing is finished until it is proven end to end on a kind cluster.** Every
phase from C onward lands its milestone's scenarios in `test/e2e` (real CRs,
real controllers, real NATS, real files under `/data`, in-cluster fixture
services, no Internet) and keeps `hack/e2e.sh` green; Phase H audits that every
scenario in the plan exists and passes. Unit, envtest and build-tagged
integration suites do not substitute for it.

**The stateless ui (2026-12-03, owner: the ui "should not modify the data it
retrieves, and it should not be caching").** Built and pushed on main in five
phases (`docs/superpowers/specs/2026-12-03-stateless-ui-design.md`, its "As built"
sections): the library page on `LibraryService.QueryLibrary` (a Movie's file facts in
its status), the dashboard and Activity on `ActivityService`, the item pages on
`GetLibraryItems`/`FindLibrary`/`CountLibrary`/`InLibrary`, the Plex provider on
`LookupService` (indexes in `pkg/data/lookup`, registered by `app/dataservice`),
artwork from `s3.appkins.io` (`/art` a redirect or a per-request read), Live TV on
rows the executor writes (`pkg/iptv/tables`, `LiveTVGuideService`). `ui/mirror`,
`ui/projection`, the artwork index and cache and `liveTVStore` are deleted; guards in
`test/guards/ui_data_test.go` and `ui_stateless_test.go`; an e2e memory budget (100
MiB) written, not yet run on kind. Deployed on talos: revs 359-362 (chart 0.6.29),
the dashboard's SQL activity lists at rev 364 (chart 0.6.30), and artwork from
s3.appkins.io at revs 365-366, after the owner deleted the host's Cloudflare R2
mapping (the stateless ui design, phase 5's rulings).

**The declared kinds into Postgres (2026-12-03, ADR-0030 Accepted, owner: "Approve, push to
main").** Movie, Series, Artist, Author and Comic are library kinds in the code, on branch
`feat/library-typed-columns` (plan `docs/superpowers/plans/2026-12-03-declared-kinds-into-postgres.md`,
tasks 1-18, 21, 22 done): no informer of them in the manager, the ui or the agents, their
tables with typed columns (44) and event triggers, the chart carrying no RBAC for them, a copy
tool taking the five (`hack/librarycopy`: `--kind` list, refuses while the manager's lease is
held, drops the events its inserts wrote) and the cutover runbook
(`docs/runbooks/declared-kinds-into-postgres.md`, rehearsed three times on kind,
2026-12-03/04). The typed-columns phases 1-3b (columns, queries, events with the notifier,
the activity columns) are deployed on talos (rev 364, chart 0.6.30). The write bar is raised
for MediaFile (about +120-140 µs under load, the subtitles activity columns kept) and the
Movie/Series download-phase writes (+105 and +115 µs) are accepted, both by the owner. The
gate is met: cluster-plex runs in push mode on talos since rev 369 (2026-12-07 22:21Z, chart
0.6.31; its first sync posted 18,456 files and removed none) and 3b85c99 at rev 370 (a file's
own row is its fallback only while no other item's file hangs off it). The branch was merged
to main on 2026-12-07 (owner: "Move on to step 3"). **Cut over on talos on 2026-12-08**
(the runbook's "As run on talos"): the five copied at 01:06Z (2,447 objects, every row equal
to the dump in uid, finalizers, spec, labels and annotations), chart 0.6.32 with images
sha-d995044 at Helm rev 371 (01:08:55Z, cluster-bootstrap 301cc44), and the five CRDs
deleted at 01:43Z the same night (owner: "Tonight, end of window", then "Run step 10 now"),
not after the week's confidence period: the way back is now the reparent one. Open from the
night: the manager sat at its 500m CPU limit through the start's whole passes (Album, and
Episode by `reckon_late`), so the Plex poster's queue reached thousands at seconds a post
and the on-demand audit could not begin (it waits for a queue under 250); cluster-plex's
collections resolver (`pkg/plex/collections/resolver.go`) still reads Movie and Series
custom resources and takes the now-unserved resource's NotFound as an absent member (no
talos collection names members yet: 59 smart, 1 TMDB).

**The documentation book (2026-12-30; owner: "add comprehensive clustarr
docs as well as pages actions", after kubernetes-sigs/cluster-api-operator's
site, then "Use the github cli to enable pages, then commit + push").** `docs/book` is an mdBook: the
concepts, installation, a page for each feature, operations, the developer
pages and a reference, 55 hand-written pages listed in `src/SUMMARY.md`
(mdBook builds only what that file names; `check.sh` fails the build on a page
it leaves out and on a relative link or heading anchor that leads nowhere).
What would drift is generated and not committed (`generate.sh`): the API
reference from `api/` by crd-ref-docs, and `docs/autoscaling.md`,
`docs/gpu-nodes.md`, `docs/observability.md` and the ADR index copied in with
their links rewritten; `charts/clustarr/values.yaml` and `config/samples/` are
included in place. The tools are pinned in `hack/book-tools.sh` (mdBook and
mdbook-mermaid as checksummed release binaries, crd-ref-docs by `go install`)
and land in `$(go env GOPATH)/bin/book-tools`. `make book` builds and checks,
`make book-serve` previews. `.github/workflows/docs.yml` builds on a pull
request and deploys a push to `main` to GitHub Pages
(`https://mediactl.github.io/clustarr/`); the repository's Pages source must
be "GitHub Actions" for its deploy job to pass, and was set so on 2026-12-30
(`gh api -X POST repos/mediactl/clustarr/pages -f build_type=workflow`). Every manifest in the pages was validated once
against the CRDs with kubectl-validate (by hand, not a standing check). The
book names no site for Library Genesis (ADR-0031). The workflow's first run
on GitHub is the one the push of this entry's commit starts.

**Databases declared to CloudNativePG (ADR-0033, 2026-12-30; owner: "Design
and implement a clean method to deploy the Postgresql dbs for clustarr and
cluster-plex via cloudnative pg CRDs. The work should *not* be done in helm,
but rather toggled to enabled in helm", "if the DB or DB role was created
without cnpg CRDs - we should manage those with CRDs *without* data loss",
"ensure that we move from running postgresql for the db schema directly from
the go startup code").** Built, proven on a throwaway kind cluster with
CloudNativePG 1.30.1, and on on talos since Helm revision 902 (2026-12-30
17:15Z; the entry of that name below). `postgres.cnpg.enabled` and `cluster-plex.postgres.cnpg.enabled`
(both off by default) take the two `Cluster`s and the filers' `Database` out
of the chart: it renders one ConfigMap (`<fullname>-postgres-declaration`),
and two init containers of the manager's pod run `manager postgres declare`
over it (`pkg/postgres/cnpg`; design
`docs/superpowers/specs/2026-12-30-postgres-declared-to-cnpg-design.md`). A
declare applies the Cluster, a `DatabaseRole` per role and a `Database` per
database, with its schemas and extensions in its spec, and waits for them. A
database the Cluster creates is created with its schema in it: the manager's
migrations written down (`pkg/postgres/script`, ConfigMap
`<cluster>-<database>-init-sql`) and cluster-plex's six scripts (its chart
from 0.6.19) are the Cluster's
`bootstrap.initdb.postInitApplicationSQLRefs`, each schema's revision is its
comment, and a start that finds its own revision sends no schema
(`--postgres-init-sql`; cluster-plex's `--postgres-cnpg`). Over a Cluster that
is there nothing is created: a role or database Postgres holds is adopted
with the attributes it has (a second field manager,
`clustarr-postgres-adopted`), no init SQL is added, and the migration in Go
stays the upgrade path.

The kind run: one node, this tree's chart with cluster-plex 0.6.19 in place
of the vendored 0.4.1, `cluster-plex.plex.replicas=1`, NATS as one server,
`log_statement=ddl` on both servers.

- **A first install, one `helm install` with the operator as the chart's
  dependency.** The `postgres` init container made the filers' password, was
  refused while the operator was not up ("CloudNativePG does not take the
  declaration yet") and was taken 61 s later; both Clusters healthy, three
  `Database`s applied. The manager logged "the library store's schema came
  with the database; nothing is migrated" and the server logged no statement
  of the manager's role at all. `library` and `livetv` read the revisions
  talos's migrated schemas do (`af569349...`, `8d88bc70...`), 44 and 5 tables,
  all the role's. Plex's Cluster ran the six scripts in initdb, with the two
  warnings the loader itself logs; its catalog, owners and seed rows are
  those of a database cluster-plex's own load made on the same server (967
  lines alike), the `clusterplex` schema the `Database` adds beside, and a
  declared start sent it nothing. Three declares left both Clusters at
  generation 1.
- **Adoption, in talos's shape.** The operator on its own, the chart with both
  switches off (Helm's Clusters and `Database`, each `helm.sh/resource-policy:
  keep`), the manager's own migration, Plex's schema loaded by an undeclared
  start. Then by hand: a role with a password, a connection limit, an expiry
  and a membership; a database of that role's with 1000 rows and `bloom`;
  `pg_trgm` in `public`; 500 rows beside the 228 the manager had written; a
  role and 351 rows on Plex's server; and `livetv`'s revision cleared, as an
  older build leaves it. One `helm upgrade` with both switches on, the two
  hand-made roles and the database named in the values by name alone. After
  it both Clusters were the same object (UID, generation, the spec byte for
  byte), on the same pods (no restart, the same postmaster start time and
  system identifier) and volumes, and the filers' Secret was not written;
  every role had its attributes, password verifier and memberships; every
  table of the five databases held its rows as before (one,
  `library.ix_state`, rewritten by the running manager at the same count);
  and `pg_dumpall --schema-only` differed by the `livetv` comment and an
  empty `clusterplex` schema. All the two servers logged in the switch: an
  `ALTER ROLE` restating what each adopted role had (no `PASSWORD`), `ALTER
  DATABASE ... OWNER TO` the owner each had, `CREATE SCHEMA "clusterplex"
  AUTHORIZATION "plex"`, and the manager's `livetv` migration (`IF NOT
  EXISTS`) with its comment. A declared cluster-plex start over the adopted
  database changed no row and wrote the revision; the next sent nothing. A
  second declare of both adopted nothing, and neither server logged a
  statement.
- **Off again.** `helm upgrade` with both switches off is refused by Helm 4
  (`conflict with "clustarr-postgres": .spec.managed.roles`: the declarer
  owns that list), after it has already rolled the manager back to the pod
  that migrates, which ran as before. With `--force-conflicts` it goes
  through and nothing differs; the `DatabaseRole` and `Database` objects a
  declare made stay, since nothing deletes them.

Worth knowing before the next run: a one-step first install wants a `helm
--timeout` over the default 5 min (the bucket hook waits for the filer, which
waits for its database; the release read "failed" and the Job completed
after); the chart ships no CRD, so a bare cluster needs `kustomize build
config/crd | kubectl apply --server-side -f -` before the manager starts; one
node needs `nats.config.cluster.enabled=false`. Not proven: a Plex pod itself
on a declared database (kind has no Plex image: `InitDeclaredSchema` was run
by hand over the same database), more than one instance, talos (all three
since, at revision 902). Not done: the
subchart pin. This chart vendors cluster-plex 0.4.1, which ships no init SQL,
so until a chart from 0.6.19 is vendored Plex's first pod loads the schema as
it does today; the newer chart refuses this chart's `cluster-plex` defaults
(three Plex pods with Live TV), so the bump is its own change. Commits, by
subject: "postgres: the manager may declare its databases to CloudNativePG
itself", "postgres: a database the manager declares is created with its
schema in it", "postgres: a revision the server refuses does not fail a
migration", "postgres: Plex's database is created with its tables"; in
cluster-plex "postgres: the library database may be declared to CloudNativePG"
(chart 0.6.19, not pushed).

**Passwords of a declared database made by External Secrets (2026-12-30;
owner: "Add support for external secrets for generating the postgres database
role passwords", "an optional dependency that can be toggled on and defaults
to off", "we should also manage these manifests from an init container
similar to the cnpg manifests").** Built on the declared database (ADR-0033,
`pkg/postgres/cnpg`), proven on a throwaway kind cluster with both operators,
not rolled to talos. A declaration may say `externalSecrets`
(`postgres.cnpg.externalSecrets.enabled`, and `plexDatabase.cnpg`'s): each of
its `secrets` is then an `ExternalSecret` of the Secret's name drawing from a
`Password` generator, both applied by `manager postgres declare` with the
Cluster and waited on with it, shaped as CloudNativePG's page has them
(cloudnative-pg.io/docs/1.31/cncf-projects/external-secrets). The chart
renders neither, so an install that brings External Secrets itself
(`external-secrets.enabled`, chart 2.15.0, off by default) is one step. Three
rules worth knowing before touching `pkg/postgres/cnpg/external.go`:

- **A Secret that is there with no ExternalSecret of its name is kept, and
  gets none.** External Secrets writes a generated password over whatever a
  Secret holds on its first sync, even with `refreshPolicy: CreatedOnce` (its
  controller refreshes while `status.syncedResourceVersion` is empty; read at
  v2.15.0). Turning the key on for a live install therefore changes nothing
  until a Secret is deleted, and then what reads it must be restarted.
- **A password is made once unless the values say otherwise**
  (`refreshPolicy: CreatedOnce`, `creationPolicy: CreateOrMerge`, so the
  Secret has no owner and outlives its ExternalSecret). `spec.refreshInterval`
  rotates it and CloudNativePG follows by the `cnpg.io/reload` label (checked
  on kind at 30 s), but the filers read a password from their environment at
  start and nothing restarts them. clustarr's own processes follow one since
  the record "A rotated password is followed with no restart", below; the
  one `spec` is still every ExternalSecret's, the filers' among them.
- **The template is built from `Password.data`**, the function that fills a
  Secret made without External Secrets, so the two cannot drift
  (`TestAnExternalSecretsTemplateIsTheSecretMadeHere`); the password in `uri`
  is percent-encoded in the template, so a generator may have symbols.

The kind check, 2026-12-30: `manager postgres declare` started against a
cluster with neither operator, was refused by a resource not served and then
by a webhook not answering, and went on by itself once both were installed
from the vendored charts; `clustarr_ro` (a DatabaseRole) and `seaweedfs` (a
role of the Cluster's own list) each logged in through the generated `uri`,
with `/` and `@` in the password. Not yet done: the chart's own install on the
e2e rig with `external-secrets.enabled`.

**A declared Cluster's certificates issued by cert-manager (2026-12-30;
owner: "Allow a helm chart toggle for cert manager in the cnpg section with
the ability to specify existing cluster issuer or issuer. The init container
should then be responsible for either creating both the issuer and/or the
certificate - certificate is required in this mode").** Built and committed,
not rolled to talos. A declaration may say `certManager`
(`postgres.cnpg.certManager.enabled`, and `plexDatabase.cnpg`'s):
`manager postgres declare` then applies a `Certificate` for the Cluster's
server, waits until cert-manager has issued it, and only then applies the
Cluster, in whose `spec.certificates` it has written the Secret as both
`serverTLSSecret` and `serverCASecret`
(cloudnative-pg.io/docs/1.31/certificates, "User-provided certificates
mode"). The chart renders none of it and does not install cert-manager.
`pkg/postgres/cnpg/certificates.go`; guards in
`test/guards/postgres_cert_manager_test.go`; cert-manager's CRDs for the
envtests are in `test/data/certmanager` (v1.21.3, gzipped, since there is no
vendored chart to read them from).

- **The issuer is named or made.** `certManager.issuerRef` names an `Issuer`
  or a `ClusterIssuer` that is there, and nothing but the certificate is
  declared. With no name the binary declares the chain of CloudNativePG's own
  sample: a self-signed `Issuer` (`<cluster>-selfsigned`), an authority
  (`<cluster>-server-ca`, ECDSA P-384, ten years: cert-manager's default of 90
  days would have every verifying client re-trust it each season) and the
  `Issuer` that signs with it. A ClusterIssuer is never made: the declaring
  Role is namespaced.
- **The certificate is always declared in this mode**, named
  `<cluster>-server-cert`, with the names of the Cluster's three Services
  (bare, with the namespace, with `.svc`), `usages: [server auth]` and the
  `cnpg.io/reload` label on its Secret through `secretTemplate`, without which
  CloudNativePG does not reload a renewed certificate. `server.spec` is laid
  under those: its `dnsNames` are added (the name with the cluster's domain
  is not known to the binary and goes there), its `issuerRef` and
  `secretName` are not taken.
- **The replicas' certificate is opt-in** (`certManager.client.enabled`):
  `<cluster>-client-cert`, common name `streaming_replica`, written as
  `replicationTLSSecret` and `clientCASecret`. With no issuer named it has an
  authority of its own (`<cluster>-client-ca`). With one named, that issuer's
  authority becomes the one PostgreSQL trusts for every client certificate,
  so whoever it issues to can log in as the role a certificate's common name
  says: the values say to name only an issuer that is the Cluster's own.
- **The issuer must give `ca.crt`.** CloudNativePG verifies by the authority
  in the Secret, and an ACME issuer puts none there: the pod waits and says
  so (`its Secret has no ca.crt ... an ACME issuer gives none`).
- **Why a certificate is not issued is read from its request.** cert-manager
  says "Issuing certificate as Secret does not exist" on the Certificate and
  the reason (an issuer not found, a refusal) on the `CertificateRequest`, so
  the line the pod logs carries both; the Role may `list` certificaterequests
  for that and nothing else.
- **A Cluster that was there is given the certificate too**, without waiting
  for a first issue it already had, and the log says once what its clients
  then need: one that verifies the server (`sslmode=verify-ca` or
  `verify-full`) must trust the new Secret's `ca.crt`. This chart's own pods
  do not verify. The file may not also set the keys under
  `cluster.spec.certificates` (refused, since server-side apply with Force
  would co-own them silently); `serverAltDNSNames` there is kept.

The kind check, 2026-12-30, on a throwaway cluster with the declare run as a
Job under the chart's own ServiceAccount, ClusterRole and Role: started with
neither operator installed, it waited ("cert-manager does not take the
declaration yet"), declared three Issuers and four Certificates once
cert-manager v1.21.3 was there, and applied the Cluster only after "issued";
the second instance streamed as `/CN=streaming_replica` issued by
`clustarr-postgres-client-ca` (`pg_stat_ssl`), and `openssl s_client
-starttls postgres -verify_hostname clustarr-postgres-rw.proof.svc` verified
against the Secret's `ca.crt`. Plex's Cluster, made first with CloudNativePG's
own certificates, was then handed to a `ClusterIssuer` that did not exist yet:
the Job waited, went on when the issuer was made, and the server presented
the new certificate with no restart of its pod. A misspelt Issuer read
`Issuing certificate as Secret does not exist (Referenced "Issuer" not found:
issuer.cert-manager.io "mispelt-ca" not found)`. A second run over both
changed nothing. Not yet done: the chart's own install on the e2e rig with the
key on, and a renewal watched through (cert-manager's default leaf is 90 days,
renewed at 60).

**Helm revision 900 (2026-12-30 15:54Z): the manager, the ui and native on
sha-782242b** (owner: "Push and deploy", then, told that the Postgres
declaration commits were not yet proven on kind and that an earlier answer to
another session had been "Hold until Postgres is proven": "Roll everything
now"). Chart 0.6.39 unchanged, no CRD (`config/crd/bases` does not differ from
026214dab), every `postgres.cnpg` switch off. It carries the artwork fetcher's
narrower rendition (ea1fd5601, `docs/claude/music-books.md`), an import list's
Plex Home member PINs and `spec.source.requestedBy` (7ab80ecb5) and the
Postgres declaration commits (1146f2727, 4651b95d6, 44503e5ec, c75032d88),
whose one act on an install like this is the manager's at start: `COMMENT ON
SCHEMA` with the schema's revision, inside the migration's transaction. The
manager's role (`clustarr`) owns both schemas, read before the roll; the new
manager logged "the library store is migrated" at 15:54:15Z, took the lease
at 15:54:26Z with no warning or error, and `library` and `livetv` now read
`clustarr.io/schema-revision=af569349...` and `...=8d88bc70...`. No pod in
`clustarr-system` was left on sha-026214d; `clustarr-livetv` (sha-ab0182f) and
the Plex pods were not touched; `plex.discoverSearch` was put back with
`readd_search.py apply`. **The new valuesTemplate was built from the live
one, with the three tag lines alone changed**, not from cluster-bootstrap's
file: that file (HEAD 705c3f9) no longer lists `clustarr.k8s.appkins.io`
under `ui.httpRoute.hostnames`, which is live, so the file as it stands would
take the internal name off the ui's route; cluster-bootstrap b6c4279 (local)
moves the three tags and says so. **A push that should have asked first:**
this session's push of ea1fd5601 at 15:28Z published four commits of other
sessions beneath it (the three Postgres ones and 7ab80ecb5) that the owner had
told another session to hold; `git log origin/main..HEAD` is read before
every push now, and a commit there that is another session's is asked about.
The Postgres session's kind proof, owed when this was written, is the entry
"Databases declared to CloudNativePG" above. **The three items have their
art (17:00Z), none of them by the retry:** Foundation's poster came at
16:06Z from MediUX image set 29964, applied in the ui (a poster of its own,
so no logo is drawn on it), and the failure entries that held the rest back
were taken out of the three metadata records by hand on the owner's word
("Force the logo refresh", then "do the same for Dickinson and Night Is
Short"): Foundation's logo at 16:57Z (1277x122), Dickinson's and Night Is
Short, Walk On Girl's poster and logo at 16:59Z (logos 1280x458 and
1279x219, each drawn on its poster). How, and what it does not license:
`docs/claude/music-books.md`, "An image over 8000 pixels on a side".

**Helm revision 902 (2026-12-30 17:15Z): the databases are declared to
CloudNativePG on talos, on chart 0.6.40** (owner, told what the switch does
and that the Plex pods restart: "Yes, push and deploy"). Both switches on
(`postgres.cnpg.enabled`, `cluster-plex.postgres.cnpg.enabled`),
`cluster-plex.image.tag` `"49230e1"` (3f6094d plus the declared database; a
test file and docs are all else between them); manager and ui stay on
sha-782242b, native on sha-5614f11, livetv on sha-ab0182f. Nothing in either
database was altered but one comment, and no Postgres instance restarted.

- **The charts.** cluster-plex 0.6.19 is its main at 49230e1. clustarr 0.6.40
  is the published 0.6.39 with only what the six Postgres commits changed
  under `charts/clustarr` (three-way merged where the published chart is not
  the repository's) and the cluster-plex dependency at 0.6.19, external-secrets
  2.15.0 vendored and off. **The published chart is not the repository's
  chart**, and a chart cut from `charts/clustarr` as it stands would do two
  things nobody has asked for: its `postgres.cluster.parameters` defaults
  (`shared_buffers` and the rest, 2026-12-08, built and never rolled) restart
  every instance of the library's Cluster, and its `manager.plexUsers` keys
  drop `--plex-api-url`. Cut the next one the same way: the published chart
  untarred, plus the commits' own changes.
- **Read before anything was written.** The package rendered with the live
  valuesTemplate against revision 901's stored manifest: the two Clusters, the
  filers' Database and Secret leave the release (each `resource-policy: keep`,
  on the live object and in the stored manifest), the declaration, the init
  SQL ConfigMap and the declaring Role join, the manager gets its two init
  containers, Plex its switch and image, `plex-config` its `discoverSearch`,
  and every object the chart label. Then `manager postgres declare` itself
  was run from the workstation against talos with every apply a server-side
  dry run (a hand-run test over the command's own code, the catalogs read
  through a port-forward): both Clusters no-ops (generation 6 and 9, spec,
  labels and annotations as they were), one label on the filers' Database, and
  two new Databases, `clustarr-postgres-clustarr` (schemas `library`, `livetv`)
  and `clustarr-plex-db-plex` (three schemas, three extensions, each where it
  is). The harness and the capture scripts are in `~/.cache/clustarr-cnpg/`.
- **The run.** The proxy patched at 17:15:23Z (version and values in one
  patch). The declares were through in 11 s, 17:15:32 to 17:15:43Z ("the
  declaration is made", `adopted: 0`, each database "exists with no Database
  of its own" and is adopted). The manager logged "the library store's schema
  came with the database; nothing is migrated" at 17:15:44Z and held the lease
  at 17:16:03Z. plex-2 was Ready 40 s after its start: over a schema with no
  revision it prepared as it always did (63 tables, the functions file) and
  wrote `clusterplex/schema-revision=87d1500a...`; plex-1 and plex-0 logged
  "PostgreSQL schema came with the database; nothing is loaded". The three
  were on the new image by 17:18:40Z. Helm read "Upgrade complete" on the
  first try, every workload full.
- **After, against a capture taken before.** Both Clusters the same objects
  (UID, generation, spec), the same nine pods at the same restart counts, the
  same postmaster start times and system identifiers, the same volumes; every
  role's attributes and password verifier, every membership and database
  owner as before; `pg_dumpall --schema-only` of the library's server byte
  for byte the same, and of Plex's the same but for the comment on schema
  `plex`. The Secrets of the two databases and the filers' were not written.
  The cloud search rule answers on the new pods (a managed account the
  library and the cloud, a restricted one nothing outside its list, the owner
  and a friend Plex's own answer).
- **`plex.discoverSearch` is the chart's now.** cluster-plex 0.6.19 renders it
  from the values, which held it since revision 897; it had been missing
  from `plex-config` since revision 901, whose Helm run nobody followed with
  the re-add. `~/.cache/clustarr-plexhome/readd_search.py` is no longer to be
  run after a Helm run (as it was written it would have added a second
  section, a duplicate key; it now says there is nothing to do).
- **Back.** Both switches off again in the valuesTemplate has Helm render
  the Clusters again. The proxy's Helm applies server side
  (`helm:Apply` on the Clusters) with `upgrade.force: false`: if it is
  refused on `.spec.managed.roles` as kind's was, the proxy needs conflicts
  forced, or the declarer's ownership released first. Not tried on talos.
- cluster-bootstrap 9e5e2a5 (local, `feat/tinkerbell-v1alpha2`): the 22 lines
  and `chart_version`, on HEAD by a temporary index; its file still differs
  from live where 705c3f9 left it and in revision 901's native tag.

**The declaring manager's address is an optional reference, and the declare
waits for it (2026-12-30; owner: "Do this for the postgresql credentials
provided to clustarr's manager - this way the init container can populate
the external secret and wait for the secret before the container runs. For
other deployments that need the postgresql password, we should not set the
ref as optional - in order to block them running until they can connect").**
Built, and proven on a throwaway kind cluster; not deployed.

- **The chart.** `CLUSTARR_LIBRARY_DSN` on the manager is `optional: true`
  where the manager's own pod declares the database (`postgres.cnpg.enabled`),
  and required as before where the chart renders the Cluster or only Plex's
  database is declared: there no init container waits for it, so the kubelet
  still does. Every other reference to a database's Secret is required: the
  agents', the index agent's, the filers', Plex's, and now the Live TV
  executor's `CLUSTARR_LIVETV_DSN`, which was optional since 2026-12-03 "so
  an install with no database runs the executor without rows". No install
  is without that Secret (the manager cannot start without it), and an
  executor started before it was written ran without rows until its next
  restart.
- **The declare.** `manager postgres declare` ends only when the key
  `--address-secret` and `--address-key` name holds an address
  (`cnpg.Client.Address`, a line in what `Wait` waits for: "Secret x: not
  found (the address is read from its key uri)", "Secret x: no key uri
  yet"). The chart gives it the Secret and key
  the manager reads, so with the reference optional the init container is
  what holds the manager. Before, the wait covered the primary, the roles,
  the databases and the ExternalSecrets, and the kubelet covered the
  manager's own Secret.
- **What it changes in practice.** A required reference on the main container
  never held the init containers (`docs/claude/gotchas.md`), so nothing that
  ran before runs differently. What differs is who reports a missing Secret:
  the init container's log line and `Init:0/1`, where it was
  `CreateContainerConfigError` on the manager. A Secret deleted under a
  running pod shows at the manager's next start as an exit with "the library
  store has no address", restarted with back-off.
- **Guards.** `TestOnlyTheDeclaringManagerMayStartBeforeItsDatabasesSecret`
  (every reference to a database's Secret in a render of every consumer,
  the three modes, and that the declare's flags name what the manager reads
  under a Secret and key of the installer's own);
  `TestWaitHoldsUntilTheAddressIsInItsSecret` (envtest);
  `TestPostgresDeclareEndsOnlyWhenTheAddressIsInTheSecretItsFlagsName` (the
  command itself through a first install against an API server, the test in
  the operator's place). Each fails with its change taken out.
- **Kind** (a private cluster of its own kubeconfig, deleted after; the
  manager's binary HEAD with this change in the image of the PINs build,
  native of the same build; a first install in one `helm install` with the
  operator, `postgres.cnpg.enabled`, and the manager's address in a Secret
  and key of the installer's own that nobody had written,
  `library.existingSecret: pg-manager`, `secretKey: dsn`). The init
  container declared the Cluster and both databases, and once the operator
  had made them went on waiting for "Secret pg-manager: not found"; the
  manager's container was not started (`Init:0/1`), and the four library
  agents and the Live TV executor waited in `CreateContainerConfigError`
  (`secret "pg-manager" not found`). A Secret of the name without the key:
  "no key dsn yet", nothing started. The key written at 18:06:02Z (the
  address the operator's own Secret holds): the declaration made at
  18:06:07Z, the manager started at 18:06:09Z with no restart ("the library
  store's schema came with the database; nothing is migrated", the lease a
  second later), the agents and the executor between 18:06:05Z and
  18:06:08Z, none restarted. A second run over the Cluster that was there,
  the key taken out and the manager's pod deleted: `Init:0/1`, "waiting to
  read what PostgreSQL holds ... the address in Secret pg-manager: it has
  no key dsn"; the key back, the manager up four seconds later, no restart.
  Not ready on that cluster for its own reason: the import and caption
  agents' `data` check (a root-owned hostPath for `/data`). Helm's
  post-install bucket hook ran out of its five minutes while the install
  was held on purpose.
- **On talos** it arrives with the next chart cut from these commits: the
  manager's and the executor's pod templates change, which a chart version
  does to every pod anyway. The image must be from this commit or later
  before the chart is, or the reference is optional with nothing waiting
  for a Secret that is not the Cluster's own.

**A rotated password is followed with no restart (2026-12-30; owner: "How
would I set up clustarr to properly reload on changes to a generated external
secrets password?", then of the three ways offered, "Implement this option:
Read the password at each connection (no restart)").** Built, and on talos
since Helm revision 906 (2026-12-31 00:51Z; "Rolled", next). The processes
are proven against a real Postgres and the cluster's half on kind, each
alone (below): no clustarr process has been through a rotation in a cluster.

- **Rolled (Helm revision 906; owner, 2026-12-30: "Commit + push then
  deploy").** One roll of both mains, after the five sessions sharing talos
  answered that they held nothing. Chart 0.6.41 is the published 0.6.40 with
  what 208cd3603 and this change altered under `charts/clustarr`, merged
  three ways, on cluster-plex chart 0.6.20; the `postgres.cluster.parameters`
  defaults, the 768Mi request and the newer `manager.plexUsers` shape stay
  out of it as before. `image.clustarr`, `ui`, `native` and `livetv` are
  `sha-e899a42` and cluster-plex is `95a7e7d`; no CRD differed. The render
  against 0.6.40 on the live values changed the images, the address file's
  variable, volume and mount on the manager, the catalog, events, import,
  metadata and index agents and the executor, the password file on the Plex
  pods, the executor's reference (required) and the declaring manager's
  (optional), which is 208cd3603's half the chart had not carried, and the
  version labels; the declaration is the same, so no Cluster was touched.
  Every pod of the release restarted once, in under five minutes; the
  databases, NATS, SeaweedFS and the transcode pools did not. After it: no
  ERROR from the manager, library sessions opened after the roll by the
  manager, the catalog, events, metadata and index agents and the executor
  (the import agent stood at no replicas), and three Plex pods with no
  refused connection, no health check missed and no error from the shim.
  **Not seen on talos: a rotation.** No Secret there is rotated, and a
  `refreshInterval` on the declaration's ExternalSecrets, the owner's to
  set, would lock the filers out ("What does not follow", below).

- **What was wrong.** Every process read its database's address once, from a
  variable a `secretKeyRef` filled when the container started, and a pool
  closes a connection after 30 minutes (`pkg/postgres`): a role whose
  password changed locked each process out within the half hour, for good.
- **The address is asked for every connection.** `postgres.Address` is where a
  database is as that stands now: `Fixed` (a flag, the environment), `File`
  (a mounted Secret's key, with the variable standing while the file holds
  nothing) and `From(dsn, file)`, which is what a binary calls.
  `postgres.OpenAt` is a pool whose every connection a `postgres.Dialer`
  makes, and the library feed's `LISTEN` connection is the same Dialer's
  (`pkg/library/store.go`, `feed.go`). An open session is never touched:
  Postgres asks for a password when a session starts and not again.
- **Who has it.** The manager and the agents catalog, events, import and
  metadata (`CLUSTARR_LIBRARY_DSN_FILE`, `--library-dsn-file`), the index agent
  (`CLUSTARR_INDEX_DSN_FILE`, `--index-dsn-file`) and the Live TV executor
  (`CLUSTARR_LIVETV_DSN_FILE`). The chart and kustomize mount the Secret each
  already read, its one key as `address` under
  `/var/run/secrets/clustarr/<library|index|livetv>/`, the whole directory
  (a `subPath` mount is never rewritten), optional exactly where the
  variable's reference is: the declaring manager's. The variable stays: an
  optional volume is mounted empty when its Secret is made after the pod, and
  the variable is read when the container starts, after the init container
  has the Secret made.
- **The order is the server first, by a minute and a half.** Measured on the
  kind rig in a namespace of its own (CloudNativePG, a managed role and a pod
  with the chart's volume, two rotations): the role took its new password
  within 1 s of the Secret changing and the kubelet rewrote the file 86 s and
  89 s later (sync period 1 m). The optional volume, mounted before its
  Secret was made, was filled 45 s after. The Cluster's own application
  Secret (`<cluster>-app`) is followed the same: it carries `cnpg.io/reload`,
  and the role had a changed `password` at once.
- **So a refused connection waits for the file.** When the server refuses the
  address (SQLSTATE 28P01 or 28000) and the address can change, the
  connection re-reads it each second and is made with what it holds once it
  differs, for at most two minutes from the first refusal or until its
  caller's deadline, then fails as refused. A Secret that holds a password
  the server never takes costs that wait once; every connection after it
  fails at once, until the address changes or one is made. A fixed address
  is never waited for. Should the file change first, the connection is made
  with the settings of the last one that worked. No log line or error of
  any of it quotes an address. The loop is a row of the ticker guard.
- **What does not follow.** The SeaweedFS filers (`WEED_POSTGRES2_PASSWORD`)
  read the environment once, and so does cluster-plex for its
  `CLUSTARR_LIBRARY_DSN`. Plex's own password is followed since cluster-plex
  `95a7e7d` (below). `postgres.cnpg.externalSecrets.spec` is one spec
  for every ExternalSecret of a declaration, the filers' among them, so a
  `refreshInterval` there locks the filers out; the chart's values and README
  say so. Open, the owner's: a way to rotate some of a declaration's Secrets
  and not others. Plex following its own password was the owner's next ask
  (2026-12-30: "Do this", of the shim reading the password's file): built in
  cluster-plex (1cca649) and plex-postgresql (v1.3.17-clusterplex.64), no
  part of this change and rolled with it. What a late file costs a Plex pod
  that is opening connections is in cluster-plex's `docs/configuration.md`,
  "A rotated password": past 30 s Plex is restarted in place, past 90 s the
  container.
- **Guards.** `TestAPoolFollowsARotatedPasswordWithNoRestart` and
  `TestAnAddressRefusedForGoodCostsTheWaitOnce` (`pkg/postgres`, a real
  server, both orders, a fixed pool as the control),
  `TestAStoreFollowsItsSecretThroughARotation` (`internal/cli/librarycli`:
  the store as a binary opens it, its sessions killed after the rotation, the
  pool and the feed's listener back), `TestEveryDatabaseAddressIsAlsoAFile`
  (`test/guards`: every `*_DSN` from a Secret has its file, mount and volume,
  in the chart's three shapes and in kustomize). Each was watched failing
  with its rule taken out.
- **Not done.** No clustarr process has been through a rotation in a
  cluster: the rig was a peer's that day, so the processes and the cluster's
  half were proven apart. The proof owed is the rig's: change the role's
  password in its Secret, end the role's sessions, and see all seven back
  with no restart.

**Personal collections (2026-12-30; owner: "I need you to greatly enhance the
quality of suggestions, collections and hubs"; design
`docs/superpowers/specs/2026-12-30-personal-collections-design.md`, §8 for what
was built and where it differs).** Built, on main in both repos (clustarr
d44ea2d40 to d3eb0e759, cluster-plex 4dc6407 to 3a87795), and **live on talos
since 2026-12-30 21:12Z** (Helm rev 903: cluster-plex 3a87795; manager, ui and
native sha-d3eb0e7; chart 0.6.40 unchanged), the four declarations smart
since 21:18Z and 21:22Z ("The roll" below). In short: no recommended collection for a person
with too little evidence (three titles played, rated, marked or on a Plex
watchlist, or a declared like that four titles match), every pick has a reason
in the person, a person has a declared profile (likes and avoids act; sex,
region and politics are context the model reads and move no score), a
collection of members may be a smart collection in Plex so every person's can
share one title, a collection's topics are labels a person's avoids exclude,
and the Collections page shows a library's recommender collections as one
entry. Learned tailoring (design §7) is not built. Proven on kind against the
images talos runs ("Proof" below); what was fixed after the roll is live
since Helm rev 906, 2026-12-31 00:46Z ("After the roll" below).
- **Deploy order.** The CRDs by hand first (`kubectl apply --server-side`:
  PlexCollection, PlexUser, PlexSharing). Then cluster-plex 4dc6407 or later
  (it must know `members.smart` before any spec carries it). Then the
  manager, ui and agents together. Only then the three declarations for
  everyone lose `{name}` from their titles and gain `recommended.smart` with
  `sort: random` (`unwatched: true`).
- **No rollback once smart.** From the moment a declaration is smart with no
  `{name}`, neither repo is rolled back before `{name}` is put back and every
  child is normal again: an older cluster-plex or manager makes normal
  collections of one title, and Plex joins their members (everyone's picks in
  everyone's list). The CRD's `status.labels` cap (now 24) is not lowered
  while any status holds more than 8.
- **What the manager's roll does by itself**, before any declaration
  changes: a person below the evidence loses their recommended collection
  (deleted, its Plex collection with it by the finalizer), once the catalog's
  first pass has been through the library (until then nothing is made or
  deleted); everyone is chosen again once (rebuild version 5, a turn of the
  model for each listed person); an own-account Plex watchlist list now also
  reads plex.tv's account once a sync, so its items say who asked (a title the
  list adds then shows "Requested by" the owner) once the import agent has
  rolled.
- **The roll (rev 903, 2026-12-30; owner: "Commit, push, deploy", "deploy to
  talos").** Four CRDs by hand first, the bases that differed from talos:
  PlexCollection, PlexUser, PlexSharing, MetadataProvider. The
  HelmChartProxy's values by kubectl at 21:08:57Z, four tag lines; the
  manager had its lease at 21:09:22Z, the Plex pods went one at a time and
  rev 903 was deployed at 21:12:40Z. What it did, in order:
  - The keeper waited ("people's collections wait for a complete catalog
    pass", seven people) until the first pass at 21:13:34Z (1493 films, 979
    series). That pass failed on one title's section read, the Plex pods
    just back; the index was kept with the title unplaced, and the gate
    (7fc1f1a29) decided for nobody it could have counted for.
  - At 21:15:22Z it deleted the 14 collections of the four people below the
    evidence, in the three libraries, and cluster-plex deleted their Plex
    collections (15, one row with them). The counts were checked against
    the signals records: 0 to 2 titles a library each. What stood: the
    owner's Shows and Anime, one friend's Movies (evidence 4) and the
    owner's hand-declared Movies. Two listed people were chosen again
    (rebuild version 5), picks written within ten minutes.
  - At 21:18:03Z the three declarations for everyone went smart by kubectl
    (title with no `{name}`, `recommended.smart.unwatched`, `sort: random`);
    every child and row was smart and Synced within three and a half
    minutes, each a new collection in Plex. At 21:22:42Z
    `recommended-for-appkins` took the same title and shape.
  - **Seen in Plex, and not provable before talos: a smart collection is
    promoted like any other.** Movies holds two smart collections titled
    "Recommended Movies", the owner's and a friend's, each with its own
    twenty members (39 distinct, as declared) and its own label; each
    library's Recommended tab has its family at positions 1 to 3 after
    Recently Added, and the owner's Home has them too.
  - Left as it is: the owner's Home has two rows titled "Up next" (Shows and
    Anime), since a smart row's title names nobody and no library. A person
    who is not the owner has theirs on shared Homes only, as before.
  - cluster-bootstrap carries both in local commits (4b31837 the values,
    2ef646c the declarations; no plan or apply). Its values file still
    lacks the ui hostname `clustarr.k8s.appkins.io` the live values hold.
  - The roll also carried other sessions' commits to the same images
    (MediUX's REST API, libgen's pages, the apply text guard, Home members
    on the users page). Seen once after it: "catalog-imageset is
    unattended: 16 pending" twice in the dispatch ledger while the metadata
    agent composed 165 image sets in twenty minutes; not followed further.
- **A verification pass before any roll found five defects, none seen
  live.** Three in the keeper (403eaeca5), fixed in 7fc1f1a29: a manager
  start whose first catalog pass ended while the keeper kept had every
  collection that names people applied with no members ("not read" was read
  as "no evidence"); a signals record that could not be read made its person
  "gone" and their collection was deleted; a title the first pass after a
  start could not place counted as not on the server, so a person whose
  evidence it was fell below the bar. With them, a catalog pass that finds
  the server empty or half gone no longer replaces the index, and (1fa5bff89,
  found by the kind run) a person whose signals changed has their evidence
  read again at once, not five minutes on. The fourth is the users
  controller's (c7f272e15), fixed in 3f0f73bf2: a pass plex.tv did not
  answer recorded the generation as observed and kept the new spec's share
  digest beside the old generation, so the next pass took a share edit for a
  profile edit (a share edited while plex.tv was down and then gone was
  never offered again). The fifth is cluster-plex's (4dc6407: every normal
  members collection read twice a sync), fixed there in 3a87795. d3eb0e759
  ("a turn that ends settles the person's rows") rolled with them and fixed
  nothing: its premise was wrong, and a14d33373 takes it back ("After the
  roll" below).
  **No manager built from c7f272e15 up to and not including 3f0f73bf2 is
  rolled.** The rule the fix makes is in
  `docs/claude/invariants.md` ("The keeper never reads 'not read' as 'no
  evidence'").
- **Proof.** cluster-plex's live test against a real Plex on the rig (two
  smart collections of one title stay apart, a film and a show library); hub
  promotion is not testable there. The kind rig, on a build from before the
  fixes: a person with no plays waits with their evidence and has no
  collection, and three films on a Home watchlist list a managed member
  while a friend still waits. Then the whole scenario
  (`TestRecommendedRowsAreChosenForTheirPersonAlone` with the personal
  steps of `test/e2e/personal_test.go`, 707250a10) on the images talos runs,
  manager and agents sha-d3eb0e7: passed, 1608 s, after two faults of the
  scenario's own were fixed in it (it declared two rows and waited for Up
  next, which is given from three; a rig that had run it before still held
  the friend's plays of that run, since the feed reads a person again only
  when a row names them). talos (above): the evidence rule on real
  people, smart families of one title in three libraries, two people's in
  one library, and their hubs.
- **After the roll (2026-12-30 and 31; live since Helm rev 906).** Running the
  scenario once more with the recommend agent from before d3eb0e759, to see
  it fail, showed the first two of these; the third was seen on talos.
  - d3eb0e759 was not needed. A turn that writes Top picks forms the rows in
    the same write, model or none (`pkg/recommend/harness/store.go`); the
    old agent gave the teen their Up next. What had looked like "no rows for
    a person with little history" was the scenario's two-row declaration.
    Taken back in a14d33373.
  - **The keeper deleted the first answer of a collection it had just made**
    (7c2d7d7cf). A full pass reads the collections once, makes a collection
    for each person a declaration lists, then deleted every answer whose UID
    that reading did not hold. A collection made after the reading is
    declared to the agent from the due loop's own reading, and a turn that
    asks no model answers in milliseconds: on the rig the friend's answer
    was written in the second their collection was made, deleted by the same
    pass, and their collection stood empty for the fifteen minutes the step
    waited. An answer with no collection is now deleted only when it has
    stood so for `ForgetAfter` (five minutes) by the keeper's clock. talos
    ran the keeper without this from rev 903 to rev 906; the one person
    listed there meanwhile was asked 28 s after their collections were made,
    outside the window.
  - **A library that is not shared with a person lists them nowhere in it**
    (f8d760380). Seen live: at 21:29Z a managed member was given a profile
    through the ui and listed by a like in three libraries; Movies and Shows
    were filled (20 each, smart, Synced) and Anime stood with an answer of
    no picks, twice. Their share holds three libraries and not Anime: the
    gate never asked. The keeper now passes over a person for a declaration
    of a library their access does not hold.
  - talos since: Helm rev 904 at 23:58Z (another session: cluster-plex
    843868b, which is 3a87795 and one proxy fix) and rev 905 on 12-31
    (another session: manager and ui `sha-a7ebe6d`, which is d3eb0e759 and
    the two Users commits; the agents stay on native sha-d3eb0e7). Neither
    is below the rollback rule above.
  - **Rolled in Helm rev 906, 2026-12-31** (patched 00:46Z, deployed
    00:51Z; another session's roll
    of both mains on the owner's word to it, and the owner's "Roll the
    fixes" to this one: manager, ui, agents and the Live TV executor
    sha-e899a42, chart 0.6.41, cluster-plex 95a7e7d). No CRD changed. As at
    rev 903 the keeper waited for a complete catalog pass, and the first
    failed on one title's section while the Plex pods came back; at 00:52:53Z
    it deleted that member's empty Anime collection and nothing else. After
    it: six people's collections smart, Synced and under the rating keys
    they had; the member Listed in Movies and Shows and no longer named by
    the Anime declaration; no WARN or ERROR from the recommender but that
    one pass. The deleted collection's answer stood in `clustarr-recommend`
    at 00:53Z and was gone by 00:59Z, the wait seen once live: the answers
    kept were then exactly the six live collections'.

**The model host, phase 1 (2026-12-31; owner: "Start phase 1"; ADR-0035;
design `docs/superpowers/specs/2026-12-30-model-host-design.md`, §12 for
what was built and where it differs, §13 for the engine).** Built and proven
on kind; **not on talos, not pushed**. A served language model is a `Model`
in `clustarr.io`, declared in the ui's Settings (Language models, Models)
or with `kubectl`; the manager (`app/inference/controller`, field manager
`clustarr-model`, only with `--model-image`, the chart's `models.enabled`)
runs each as a StatefulSet of one pod or none with a claim for its
weights, behind the chart's one headless Service, and writes its phase
(`Asleep`, `Waking`, `Ready`, `Failed`) to its status and to
`clustarr-models`. `mode` is `Awake` or `Asleep`: waking is by hand until
the holds.

- **Proven**: `test/e2e/model_test.go` on kind with the fixtures image's
  `engine-stub` as the engine (woken, asked from another pod, put to
  sleep with its claim kept, woken on it, deleted); the controller's
  envtest suite; the page in Chromium against the rig.
- **The engine is `llama-server` in phase 1 and will not stay it.** Owner,
  2026-12-31: llama.cpp is called through `github.com/hybridgroup/yzma`
  (Go, purego, no cgo), and "we build the server with go". The design's
  §13 is the brief: one goroutine owning the context, slots with prefix
  reuse, schema answers by grammar, tools for the families served (Qwen
  first) and no others. Nothing of yzma has been run yet; a spike opens
  that phase.
- **To put it on talos** (a deploy: the owner's word first): apply
  `config/crd/bases/clustarr.io_models.yaml` by hand, set `models.enabled`,
  `models.image` to the image llama-swap runs and `models.command` to
  `["llama-server"]`, and declare a Model `Awake` beside llama-swap with
  the arguments of §1. What is to be measured there: the pod's start, and
  a wake on a cold page cache.
- **The rig**: `.data/` was in every image's build context (20 GB after
  the suite has run; it is out, `.dockerignore`). `make install` asks the
  kubeconfig's current context, which this machine's does not set: after
  `hack/e2e.sh` has built and loaded, install with `kustomize build
  config/crd | kubectl --context kind-clustarr apply --server-side -f -`
  and rerun with `E2E_SKIP_BUILD=1`.
- **Two guards fail that this did not touch**, both on committed code:
  `TestUILinksNoAppOrManagerCode` (`ui/opds.go` imports
  `pkg/mediainfo/pages`, which links the archive readers into `cmd/ui`)
  and `TestEveryTickerIsListed` (`ui/auth.go` `pinToken`, the import
  list worker's `keepAlive`).

**The model host's engine (2026-12-31; owner: "implement the go based
llama-cpp server as specified"; ADR-0036; design §14, which is its as-built
record and the list of what is not verified).** Built and proven on kind;
**on talos since 2026-12-31, asleep** (owner: "Roll now"; Helm revision
916, chart 0.6.42, `sha-aa90db0`): the Model `qwen4-35b-a3b`, made with
`kubectl` and not in cluster-bootstrap, whose re-apply would reset the mode
set in the ui. Its weights (29.8 GiB) are on its claim. **Woken once on the
T4, 14:32 to 14:50Z, and measured against llama-swap** on the same requests,
one run each: 38 tokens a second (llama-swap 40.6), a 6,203-token prompt with
a tool call in 12.8 s (13.1) with the same call, 14.3 GB of the card (14.4,
so the two never fit together). **Found: the first
request after every wake took 131 s.** The NVIDIA driver (580.178.04 there)
compiles the kernels the first time they run and had nowhere to keep them:
the engine's user has no home. With `CUDA_CACHE_PATH` on the weights' claim
the next wake's first request took 0.85 s, 23 s after the wake was asked for.
The controller now sets it (`TestCompiledKernelsAreKeptOnTheClaim`) and the
engine runs a batch and a token before it is Ready (`llama.Model.Warm`), so a
first wake, or one after a driver change, is Ready late instead of slow. Both
are in the tree and not rolled; on talos the variable is set **by hand** on
the StatefulSet (`kubectl set env`), and the cache is filled. The slowness is
not seen on the workstation's RTX 2070 (driver 620.85). `lazyLoad: Off` also
loads with the file not mapped since `sha-76c96bc`, the engine's image on
talos (Helm revision 919): right by the field's word, and not the cause, as
the commit that made it says. A model from a `pvc://` source keeps no
kernels, its claim being read-only.
The recommender still asks llama-swap. A streamed answer is
one event by design. The Live TV executor stayed at `sha-e899a42`. A Model's pod runs
`cmd/model`, the seventh binary: clustarr's own server over llama.cpp,
called through `github.com/hybridgroup/yzma` with no cgo
(`pkg/inference/{engine,embed,llama,chat,grammar,hub,server}`), in an image of
its own (`images/Dockerfile.model`; `model` carries the CUDA runtime on
amd64, `model-cpu` does not). `spec.args` and `--model-command` are gone;
the kind has `slots`, `threads`, `gpuLayers`, `cpuExpertLayers`,
`cpuTensors` and `lazyLoad`, and the manager `--model-hub-endpoint`.
- **Moving llama.cpp**: `LLAMA_BUILD` in the Dockerfile and yzma in
  `go.mod` move together, each asset re-pinned by SHA-256.
- **A hand run against real weights**: `CLUSTARR_LLAMA_LIB` (a directory of
  llama.cpp's libraries, also on `LD_LIBRARY_PATH`) and
  `CLUSTARR_LLAMA_TEST_MODEL` (a GGUF) turn on the tests that skip without
  them; libffi 8 must be installed.
- **Embeddings (owner, 2026-12-31: "Do both"; design §15)**: a model whose
  weights name a pooling is an embedding model and answers
  `POST /v1/embeddings`; any other answers chat; the other route is a 501.
  The kind has no role field. nomic-embed-text v1.5's vectors are upstream
  `llama-server --embedding`'s (cosine 1.000000). Proven on kind
  (`TestAnEmbeddingModelGivesVectors`, a 17.6 MB bge-micro-v2 from
  `hub-stub`'s second repository); no embedding Model on talos.
  `CLUSTARR_LLAMA_TEST_EMBED_MODEL` turns on its real-weights tests.
- **Next, on the owner's word**: a recommender turn against the Model
  beside llama-swap; an embedding Model for ADR-0034's phase 2b; then the
  holds (§5.4).

**A Model wakes and sleeps by itself (2026-12-31; model host design §16).**
`mode: Auto`, now the default, follows holds that callers take with
`pkg/inference/hold`: a hold wakes the model, and it sleeps `sleepAfter`
(5 min) after the last ended. The llm import lists take one when their model
has no URL (`pkg/inference/ask`), and so does the recommend agent for a turn
when `agents.recommend.llm.url` is empty. The due pass wakes the model
`wakeAhead` (2 min) before a turn is due and publishes the turn once it
answers (`app/inference/ahead`, `--recommend-model`). Proven on kind
(2026-12-31, `test/e2e/model_holds_test.go`, 8576e055b's code): a hold has the
engine answering in 6 to 10 s, a held model outlasts `sleepAfter`, and a
play's turn came 10 min 27 s after it to a model woken 6 min 57 s before that
(`wakeAhead` 7 m). That turn's model is the llm stub behind `cmd/model`'s
command line, since no weights small enough for the rig write a
recommendation. The same file proves the library search by description on a
real bge-micro Model. Run the model scenarios one at a time: they count
`hub-stub`'s downloads and forward to the models Service, which every Model
shares. On talos since 2026-12-31 (Helm revision 930, chart 0.6.44: the
published 0.6.43 plus an empty `llm.url` and `content.search`): the
recommender asks the Model `qwen4-35b-a3b`, in `Auto`; llama-swap still
stands as the way back. The first real turn there woke the Model in 40 s (13
of them pulling the image), had its answer 7 s later, and the Model slept
5 min after its last hold; that turn was a packet, so the agent's own hold
woke it and not the due pass. The CRD is
applied by hand before the manager that reads it, and the
recommend agent rolls with the manager or before it.


**The recommendation engine: phases 0 to 4 built (2026-12-31; owner:
"a system that produces highly accurate and predictive media
recommendations without AI - but in a higher quantity", then "Continue and
do all phases"; ADR-0034, design
`docs/superpowers/specs/2026-12-30-recommendation-engine-design.md`, vector
record `2026-12-30-recommendation-engine-vectors.md`, phase 4's note
`2026-12-31-recommendation-engine-phase4.md`; each has its "as built").**

- **What runs where**: the manager asks for the ratings and for a training
  (`app/recommend/controller`), the recommend agent downloads MovieLens 32M,
  trains, holds the models and settles people's lists
  (`app/recommend/agent`); `pkg/recommend/{linear,list,serve,packet}` are the
  model, the list, the neighbours and the language model's short ask.
- **On talos since 2026-12-31** (`sha-296dae9`, Helm revision 926): phases
  0 to 4 with the final review's corrections; 2b's encoder is off. The first
  pass wrote every person's lists and picks with no error, a packet moved 13
  titles of one list, and the two people with no liked film were given picks
  by their own turn in place of the most-voted. The crowd's wants start with
  the next training (24 h apart at least).
- **On kind** (2026-12-31): the scenarios for phases 1, 2, 3, 4 and the rows
  pass on 7a0124ca8's code, and phase 2b's (cards) on a9ac11a6f's.
- **Films only take the crowd** (owner, 2026-12-31: "let's start with movies
  and move on to series and anime later"): `list.Orders` asks for an entry
  the crowd places for that person. Do not widen it without the owner.
- **Measured and left out**: an engine-made Something different (nDCG .054
  against most-voted's .176); `hack/recommend-eval -experiment different`.
- **Limits that hold a library from walking**: at most five new films a
  person a week from the crowd (`MaxNewCrowd`; the owner has been asked and
  has not answered), and the wants' own bars.
- **Rolling it**: the recommend agent with or before the manager, which asks
  again for a model whose leads file it lacks. The training with its leads
  takes 190 MB of the agent's 1 GiB.
- **Open with the owner**: TMDB's terms on a model reading its text, before
  the cards encoder is turned on; pgvector; the old exploring turn's code;
  phase 5's list (the table at the end of phase 4's note).
