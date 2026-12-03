# Clustarr — Final Design (v1alpha1)

> **Amended.** `2026-09-18-clustarr-design-amendment-1.md` adds the `importarr`
> service, the `pkg/obs` observability stack (slog through context, OpenTelemetry
> spans, a documented Prometheus catalogue) and the `ui` service, and reverses
> this document's "Web UI" non-goal. Read it alongside this one; where they
> disagree, the amendment wins.

> **Revised 2026-09-23 (gap fixes).** The gap-fix plan
> (`docs/superpowers/plans/2026-09-23-gap-fixes.md`, rulings R-1..R-13;
> R-13 was later superseded by the project owner, §4.3) changed behaviour
> this document specified. The passages it touched say so inline with "(gap
> fix …)" and describe what the code does now: §2's field managers and
> images, §4's new fields and phase values, §5's streams, consumers, KV and
> DLQ, §6's services, §7's struck API, §8's grab, download, import,
> transcode and list flows, §10, §11, §12, §16 and §17. Where a passage here
> and the code disagree and the passage has no such note, treat it as a
> defect in one of them, not as permission.

> **As built on the unify branch (2026-10-07).** Six decisions since 2026-10-06 change what
> this document describes. Each section they make false carries a dated "as built on the unify
> branch" note, and the text around the note stays as the record of what was designed first.
>
> - **ADR-0018, one manager and domain agents** (supersedes ADR-0013): `cmd/manager` runs every
>   reconciler under one lease; `cmd/agent --domain <d>` runs each worker domain; `cmd/ui`,
>   `cmd/markers` and `cmd/transcode` stand alone; two images, `clustarr` and `native`; agents
>   scale on HPAs the manager drives from its own External Metrics API, and KEDA is gone
>   (`2026-10-06-manager-agent-split-design.md`).
> - **ADR-0017, no external media programs:** probing, segment decoding and embedded subtitle
>   extraction run on ffgo in-process; par2 follows once par2go can be required.
> - **ADR-0016, per-file work is MediaFile status:** SubtitleRequest, TranscodeJob and AudioGraft
>   are gone; a file's work is MediaFile `status.subtitles`, `status.transcode` and
>   `status.graft`, written by one remediation loop in the manager
>   (`2026-10-06-mediafile-remediation-loop-design.md`).
> - **ADR-0019, agents never write Kubernetes:** the manager is the control plane and the only
>   writer of every CR and Secret; agents execute tasks and report over NATS (records, intake,
>   advisories); the Download kind is gone, a grab is an entry in its owner's
>   `status.downloads[]`, and the blocklist lives in the release index
>   (`2026-10-07-agents-report-over-nats-design.md`).
> - **Wave U, unbranded names:** every internal *arr name is now its domain name -- `catalog`,
>   `import`, `index`, `grab`, `transcode`, `caption`, `markers` -- and `app/squash` is
>   `app/transcode`. This document keeps the names it was written with; read them through
>   `2026-10-07-unbranded-names-design.md` §6. The dated notes use the current names.
> - **Cold turkey** (owner, 2026-10-07): one release and no migration code. The four removed
>   kinds are deleted (27 CRDs remain), and a live cluster moves over once, by hand
>   (`docs/runbooks/unify-cold-cutover.md`). ADR-0020 and ADR-0021 (NATS client resilience,
>   self-describing object stores) were built in Wave N the same day.

Synthesis of the three candidate architectures and three judge verdicts. Base: **Clustarr (CRD-first)** (aggregate winner, 119). Grafted from the streaming edition: KV grab lease, delay profiles via scheduled messages + pending KV, `CLUSTARR_RELEASES` firehose with server-side dedup, `rpc.indexarr.download`, `Clustarr-Schema`/`Clustarr-Trace` headers, `QueueFull` backpressure condition, "transcoding never rewrites release quality", RootFolder naming/permissions/recycle-bin block, `Attempts` backoff, `unmonitoredIssues`. Grafted from the pragmatic edition: SQLite-FTS5 release index, milestone-ordered MVP (Torznab/Newznab first, Cardigann second), typed ImportList union, full Sonarr/Lidarr/Readarr/Mylar add-time fields, GPL-3.0 as a deliberate ADR, `status.import` on Download. Every judge `must_fix` is resolved and cross-referenced in §16.

Where judges disagreed, the decision and the one-line reason:

| Disagreement | Decision | Why |
|---|---|---|
| Transcodes as JetStream work vs batch/v1 Jobs | **batch/v1 Jobs** | Jobs give GPU scheduling, podFailurePolicy, logs and kubectl visibility for free; a 24 h encode under AckWait is a redelivery hazard. |
| Per-file state as `MediaFile` CR vs `status.file` with cross-service SSA | **MediaFile CR, single controller-writer per CR** | All three judges found multi-manager SSA under-specified; one writer per object is provable in envtest, and ~3 small objects per episode is well within etcd for a homelab. |
| Release index: KV+bleve vs per-pod bleve vs SQLite-FTS5 | **SQLite-FTS5 on an RWO PVC, single writer** | Rebuildable cache, cgo-free, Postgres-portable Store interface; both bleve variants were unbounded in RAM. |
| Cardigann engine in MVP vs phase 2 | **In MVP, but milestone M6 after end-to-end via Torznab/Newznab (M3)** | "Indexers borrowed from Prowlarr" is a hard constraint; ordering keeps the first pass shippable. |
| DelayProfile in MVP | **In MVP** | TRaSH assumes usenet-preferred + torrent delay; it costs one scheduled message and one KV record. |
| Chunked transcoding in MVP | **Deferred, shape documented** | Whole-file Jobs plus the NVENC tier cover the homelab; chunking needs RWX scratch and seam verification. |
| Licence | **GPL-3.0** | Verbatim ports of *arr/Bazarr regexes, decision tables and Bazarr scoring are legal only under GPL; recorded as ADR-0002. |

---

## 1. Goals / Non-goals

**Goals.** A Kubernetes-native, event-driven media stack in one Go module that manages a collection end to end: indexers (Prowlarr-compatible Cardigann v11 + Torznab/Newznab), downloads (embedded anacrolix torrent engine + embedded usenet pipeline), inventory for movies, TV, music, books/comics/manga and audiobooks with *arr semantics (releases, quality, monitored, minimum availability, root folders, metadata), import lists, an opinionated TRaSH-only quality model, distributed HEVC 10-bit + AAC transcoding on scheduled workers, and a distributed Bazarr-like subtitle service. Everything a user configures or watches is a CR; `kubectl get movies,downloads,transcodejobs,subtitlerequests -A` is the UI (as built on the unify branch, 2026-10-07: `kubectl get movies,series,mediafiles -A`, with `--field-selector status.downloadPhase!=` for the download queue; ADR-0016, ADR-0019).

**Non-goals (v1).** Postgres/Redis/Kafka; external download clients; admission webhooks (CEL only); multi-tenancy across NATS accounts; Radarr/Sonarr v3 REST facade; HDR10+ preservation; Whisper generation; per-service repos.

## 2. Naming

| Thing | Name |
|---|---|
| Project / domain | `clustarr` / `clustarr.io` (register clustarr.io; .com is taken) |
| Go module | `github.com/mediactl/clustarr` (Go 1.27) |
| API groups | `catalog.clustarr.io`, `index.clustarr.io`, `download.clustarr.io`, `transcode.clustarr.io`, `subtitle.clustarr.io`, all `v1alpha1`; `api/common/v1alpha1` = shared Go types, no CRDs |
| Services (dirs = binaries' subcommands) | `app/catalog/` (inventory + metadata + release decisions), `app/import/` (library rescan + import lists + completed-download import), `app/indexer/`, `app/grab/`, `app/squash/`, `app/caption/`, `ui/` (server-rendered web UI) |
| Binary | one cobra binary `clustarr`: `clustarr <service> --role <role>`; `clustarr all` for kind/dev. *As built on the unify branch (2026-10-07, ADR-0018):* five binaries -- `cmd/manager`, `cmd/agent --domain <d>`, `cmd/ui`, `cmd/markers`, `cmd/transcode` (command trees in `internal/cli`); `cmd/clustarr` and `clustarr all` are gone, and `make run-dev` starts the processes `clustarr all` was |
| Images | `ghcr.io/mediactl/clustarr` (distroless static; indexarr), `ghcr.io/mediactl/clustarr-media` (debian-slim: ffmpeg 9 + libx265 + nvenc headers, ffprobe, par2cmdline-turbo v1.5.0, CGO build for anacrolix's uTP and sqlite piece store -- the usenet path is pure Go since D2 ruling R9 -- and, on amd64, the Intel iHD VA driver and oneVPL/Media SDK runtimes for QSV/VAAPI (gap fix X10); catalogarr, grabarr, squasharr, captionarr), `ghcr.io/mediactl/clustarr/transcoder`/`ghcr.io/mediactl/clustarr/transcoder-cuda` (the credential-less `squasharr-worker` binary squasharr's pool Jobs run, cpu/intel and nvidia respectively -- ADR-0009, §6.4; `clustarr-media-cuda` is gone). `importarr` uses the media image (it hardlinks, probes and moves files); `ui` uses the distroless static image. *As built on the unify branch (2026-10-07, ADR-0018, ADR-0017):* two images -- `ghcr.io/mediactl/clustarr` (distroless static: `manager`, `ui`) and `ghcr.io/mediactl/clustarr/native` (FROM scratch: `agent`, `markers`, `transcode` on FFmpeg 9's shared libraries, the ffgo shim and ONNX Runtime; `native-debug` adds a static busybox), every Go binary UPX-packed; no image ships ffmpeg, ffprobe or par2, and the media and transcoder images are gone. *2026-12-01:* no Go binary is UPX-packed any more (the manager since 2026-11-04, the ui since 2026-11-16, the `native` image's three since 2026-12-01): a packed binary is wholly resident, unevictable memory in every pod. |
| LeaderElectionID | `<service>.clustarr.io`. *As built on the unify branch (ADR-0018):* one, `manager.clustarr.io`; agents are never leader-elected |
| Field managers (SSA) | `catalogarr`, `catalogarr-series`, `catalogarr-worker`, `catalogarr-metadata`, `catalogarr-grab`, `catalogarr-fanout`, `importarr`, `importarr-worker`, `indexarr`, `indexarr-worker`, `grabarr`, `grabarr-engine`, `squasharr`, `squasharr-pool`, `captionarr`, `captionarr-worker`, `clustarr-dlq-projector`, `clustarr-ui` — exactly `pkg/k8s.FieldManagers()`, which refuses any other name. (`squasharr-pool` applies each pool's owned `batch/v1` Job, `app/squash/controller/pool.Render`; it replaced `squasharr-worker`, which owned `TranscodeJob.status`'s worker leaves before ADR-0009 gave `TranscodeJob.status` to `squasharr` alone, §6.4.) `ui` never writes status; its spec edits are `clustarr-ui`'s (below). Three of these were added in Phase C, all for the same reason -- server-side apply replaces a manager's whole ownership set per apply rather than merging it, so two writers sharing one name silently release each other's fields. `catalogarr-series`: the Series reconciler writes provider-derived fields onto the Episodes it owns, and sharing `catalogarr` with the Episode reconciler made each release the other's. `catalogarr-metadata` (gateway; owns `status.metadata` on Movie and Series) and `catalogarr-grab` (grab worker, RSS matcher and search sink; own `status.pendingGrab`, `status.lastSearchedAt`, `status.searchAttempts` on every grabbable item -- Movie, Episode, Album, Book, Audiobook and Issue since the gap fixes -- never `status.phase`, and since gap-fix ruling R-5 never `status.activeDownloadRef` either; see below) were split out of `catalogarr-worker`, where each one's apply deleted the other's fields in BOTH directions: a grab dropped a movie's cached metadata to `Phase=Pending` and forced a provider refetch, and a metadata refresh dropped `activeDownloadRef`/`pendingGrab`, taking a delayed item out of `Delayed` back to `Wanted` where the wanted cron re-searched an item that already had a grab scheduled. `catalogarr-worker` keeps the one consumer with no such overlap: the search worker's `Search.status` results (`finishedAt`, `indexerOutcomes`, `results`). The import and import-list consumers it also named moved to `importarr` (amendment §A1), and the import-list half was pruned from `pkg/events` at gap fix X1. `indexarr-worker` was added in Phase D1 for the same reason, found in planning rather than in review: `Indexer.status` has **three** writer paths where this table assumed one -- the reconciler (conditions, protocol, privacy, caps, observedGeneration, sessionSecretRef), the RSS poll and the search fan-out (lastRssAt, lastRssNewCount, indexedReleases, queriesInWindow, grabsInWindow, and the escalation fields). The reconciler is `indexarr`; both worker paths are `indexarr-worker` and declare an identical owned set through one function, `app/indexer/status.WorkerFields`, so that sharing a manager name between them cannot repeat the failure splitting `catalogarr-worker` fixed. Phase G (task G1-0) added the last three: `catalogarr-fanout` is the Comic reconciler writing an Issue's provider fields (`sourceID`, `title`, `date`), the role `catalogarr-series` plays for Episodes (Artist and Author create their Albums and Books with spec only and never write to them again); `clustarr-dlq-projector` applies exactly two annotations, `clustarr.io/dead-lettered` and `clustarr.io/dead-letter-seq`, and never any status (ruling R1, §5); `clustarr-ui` is `ui/actions`' creates and spec merge patches, never status (ruling R2, amendment §A3.2). **Gap-fix ruling R-5:** `status.activeDownloadRef` has one writer, the item's own reconciler under `catalogarr`, which derives it level-style from the oldest non-terminal `Download` the item owns (`app/catalog/controller/rollup.ActiveDownload`; terminal is Imported, Failed, Blocklisted, Removing or deleting); the grab path's double-grab guard lists the target's Downloads instead of reading the ref. Before R-5 the grab path applied it too, both managers co-owned it under forced ownership, and the reconciler's omit-to-clear only worked while it happened to hold the field. One more leaf is shared by struct rather than by object: `Album.status.metadata.selectedReleaseID` is the Album reconciler's (`catalogarr`, it alone knows the files), the rest of `status.metadata` the gateway's. *As built on the unify branch (2026-10-07):* Wave U renamed every name in this cell to its domain name (unbranded-names design §6); ADR-0016's fold deleted `captionarr-worker` and the markers status manager, and ADR-0019 deleted `grabarr-engine` with the Download kind. The split added `clustarr-autoscale` (the manager's HPA reconciler and the APIService's `spec.caBundle`, ADR-0018) and pins the default field owner of a write that names none to `clustarr` (also the item finalizer's owner). Every manager but `clustarr-ui` is written only from `cmd/manager` (ADR-0019): agents write no Kubernetes object, so the session Secrets the Indexer controller mirrors from the KV sessions and the Torznab facade's key Secret are the manager's, under `index`. `pkg/k8s.FieldManagers()` is still the list. |
| Finalizers | `<group>/<kind-lowercase>` e.g. `download.clustarr.io/download`. *As built on the unify branch (ADR-0019):* the Download finalizers went with the kind; an item that owns grab entries carries `download.clustarr.io/transfers` |
| Helm chart | `charts/clustarr` (umbrella: nats 2.14.6, nack 0.35.0 optional, keda optional). *As built on the unify branch:* nack left in M7 and keda with the split (ADR-0018); chart 0.5.0 renders the manager, six agents, markers and the ui, with optional CloudNativePG |
| NATS streams | `CLUSTARR_EVENTS`, `CLUSTARR_RELEASES`, `CLUSTARR_WORK_CATALOGARR`, `CLUSTARR_WORK_IMPORTARR`, `CLUSTARR_WORK_INDEXARR`, `CLUSTARR_WORK_CAPTIONARR`, `CLUSTARR_DLQ`. *As built on the unify branch (2026-10-07):* the work streams are named by domain (`CLUSTARR_WORK_CATALOG`, `_IMPORT`, `_INDEX`, `_CAPTION`, `_TRANSCODE`, `_MARKERS`), and the split, the fold and ADR-0019 added `CLUSTARR_WORK_PROBE`, `CLUSTARR_WORK_ENGINE`, `CLUSTARR_INTAKE` and `CLUSTARR_TASK_EVENTS`; `pkg/events.Default()` is the topology (§5) |

## 3. Architecture

One controller-runtime manager, `cmd/manager`, runs every service's reconcilers under one lease and one cache; workers run as `cmd/agent`, one Deployment per domain; the ui, markers and transcode are their own binaries (ADR-0018; as built on the unify branch, 2026-10-07 -- until 2026-10-06 each of the five services ran its own controller-runtime v0.25.1 manager in its own Deployment, with its own RBAC and lease, ADR-0013). Two coupling mechanisms, in priority order:

1. **Kubernetes watches (default).** `MediaFile` is the pivot: catalogarr creates it on import; squasharr's `TranscodeProfile` reconciler and captionarr's `SubtitleProfile` reconciler watch MediaFiles and create `TranscodeJob` / `SubtitleRequest`; catalogarr's importer watches `Download` (phase `Completed`); catalogarr's MediaFile reconciler watches `TranscodeJob` (Succeeded → path/size follow-up) and `SubtitleRequest` (sidecar rescan). Cross-service watches use a predicate on `metadata.generation` or `status.probeHash` only (§10) and RBAC is get/list/watch on other groups' kinds; the only cross-group status write is catalogarr → `Download.status.import` (SSA, manager `catalogarr`).
2. **NATS JetStream (exception).** Rate-limited or long-running worker dispatch (search, grab, import, metadata refresh, import-list sync, RSS polls, subtitle fetch), scatter/gather RPC (indexer search, indexer download resolution, metadata lookup), the release firehose, the history log, and KV for leases/pending grabs/throttles/caches/progress.

> *As built on the unify branch (2026-10-07, ADR-0016, ADR-0019):* the coupling is split by
> process. The manager couples through watches, and reads the agents only through NATS:
> compare-and-swap records in Durable KV buckets (`pkg/records`), the intake streams and the
> task advisories (`app/intake`). Agents couple through NATS only: they hold read-only caches
> (`k8s.ReadOnly`) and never write the Kubernetes API. MediaFile is still the pivot, but one
> remediation loop in the manager (`app/remediation`, controller `mediafile`) is the only thing
> that watches it, and the TranscodeJob, SubtitleRequest and Download watches above went with
> their kinds.

**Single-writer rule.** Every CR has exactly one controller owner (its service) that writes `status.phase` and `status.conditions`; a worker/engine of the same service may SSA a disjoint, enumerated set of status fields under `<service>-worker`/`grabarr-engine` (§5 per CRD). `Status().Update()` is forbidden by lint (`forbidigo`) outside `pkg/k8s`; all status writes go through `k8s.PatchStatus` (SSA apply configurations, `+kubebuilder:ac:generate=true`, `SchemeGroupVersion` defined in every group).

> *As built on the unify branch (ADR-0019):* every writer is in the manager. Agents write no
> status and no spec; a worker answers its task in a record, and the manager incorporates it
> under its own field manager.

**Process topology** (as built on the unify branch, 2026-10-07; ADR-0018, ADR-0019):

| Deployment | Runs | Replicas |
| --- | --- | --- |
| `manager` | every reconciler and leader-only runnable of the six services; the MediaFile remediation loop with its item keys and transcode admission (ADR-0016); the dispatch, intake and advisory planes, the history sink and the DLQ projector (ADR-0019); history replay, the artwork reaper and index, the Cardigann bundle loader, the recycle-sweep scheduler and the object-store maintenance loop; the NATS topology; `external.metrics.k8s.io` and the agents' HPAs | 1, leader-elected (`manager.clustarr.io`) |
| `agent-catalog` | search-high, search-normal (answers in `clustarr-searches`), artwork render | HPA 0..1 |
| `agent-events` | RSS matcher (grab candidates to the manager's intake) | HPA 1..N |
| `agent-metadata` | metadata gateway (RPC, provider clients, limiters, L1/L2; answers in `clustarr-item-metadata`), TheIntroDB markers, artwork fetch | **exactly 1**, `Recreate` |
| `agent-import` | rescan (observations), file import (inspect and execute), import lists (snapshots), recycle sweep, probe tasks | HPA 0..N |
| `agent-index` | release index (SQLite or Postgres) and its blocklist, search/download/query/blocklist RPC, RSS poll, Torznab facade | **exactly 1**, `Recreate`, RWO PVC under SQLite |
| `agent-caption` | subtitle fetch, embedded extraction | HPA 0..1 |
| `<downloadclient>-engine` | `agent --domain torrent-engine` or `usenet-engine`, rendered by the manager's DownloadClient controller: engine commands in, transfer and engine records out | `DownloadClient.spec.replicas` |
| `markers` | segment detection (`cmd/markers`) | HPA 0..N |
| transcode pool and graft Jobs | `/usr/bin/transcode` on the `native` image, rendered by the manager | on demand |
| `ui` | the web UI and the Plex provider (`cmd/ui`) | 1+ |
| `nats` | JetStream | 3 (1 on kind) |

The per-service topology this replaced (ADR-0013), kept as the record:

| Deployment | Roles | Replicas |
|---|---|---|
| `catalogarr` | controllers (leader-elected) + queue workers search/grab/rss-matcher (every replica; import and import lists are `importarr`'s, amendment §A1) + history sink, DLQ projector and `clustarr.io/replay` handler (leader) | 1 (scale-out allowed; workers scale, controllers leader-only) |
| `catalogarr-metadata` | metadata gateway: consumes `work.catalogarr.metadata.>`, serves `rpc.catalogarr.metadata.*`, owns all outbound metadata clients, rate limiters, otter L1 + KV L2 | **exactly 1** (chart-enforced; limiter windows are in-process) |
| `indexarr` | Indexer/IndexerDefinition/IndexerProxy controllers, search RPC, RSS worker, SQLite release index, Torznab facade | **exactly 1**, strategy `Recreate`, RWO PVC `clustarr-index` |
| `grabarr` | DownloadClient/Download controllers | 1 |
| `<downloadclient>-engine` | StatefulSet owned by each `DownloadClient` (torrent) or Deployment (usenet); runs as ServiceAccount `grabarr-engine` (`--engine-service-account`), bound to its own generated role (gap fix X14) | `DownloadClient.spec.replicas` (default 1) |
| `squasharr` | TranscodeProfile/TranscodeJob controllers + slot scheduler | 1 |
| batch/v1 Jobs | `clustarr squasharr worker` per TranscodeJob | on demand |
| `captionarr` | controllers + cron republishers | 1 |
| `captionarr-worker` | fetch consumers | 2 fixed (KEDA optional) |
| `nats` | JetStream R3 (R1 on kind), file store 20Gi | 3 |

## 4. API groups & CRDs

Legend for the field listings: `req` = `+required`; `opt` = `+optional`; `imm` = `+kubebuilder:validation:XValidation:rule="self == oldSelf"`; `=v` default; `enum{...}` = `+kubebuilder:validation:Enum`; `map[key]` = `+listType=map,+listMapKey=key`; `≤N` = `+kubebuilder:validation:MaxItems=N`. All kinds have `metadata`, `status.observedGeneration int64`, `status.conditions []metav1.Condition` (`map[type]`), printer columns for phase/ready. Status budget: **no object > 256 KiB, no status list > 200 entries** unless stated.

### 4.1 `api/common/v1alpha1` (Go only)

```go
type MediaKind string // movie series episode artist album author book audiobook comic issue
type MediaRef struct {
    Kind MediaKind `json:"kind"` // req
    Name string    `json:"name"` // req, same namespace
    Keys []string  `json:"keys,omitempty"` // Episode/Issue names for packs, ≤200; a multi-episode file's covered Episodes
    Track string   `json:"track,omitempty"` // gap fix X1: an album track, the MusicBrainz recording MBID keying Album.status.tracks; CEL: only with kind album
}
type Source string   // enum unknown cam telesync telecine workprint dvd tv webdl webrip bluray
type Modifier string // enum none regional screener rawhd brdisk remux
type Quality struct {
    Name       string   `json:"name"`                 // canonical definition name (video: derived from tuple; music/book/audiobook/comic: table name e.g. FLAC, MP3-320, EPUB, M4B, CBZ)
    Source     Source   `json:"source,omitempty"`     // video only
    Resolution int32    `json:"resolution,omitempty"` // enum 0 360 480 540 576 720 1080 2160
    Modifier   Modifier `json:"modifier,omitempty"`
}
type Revision struct { Version int32 `json:"version"`; Real int32 `json:"real"`; Repack bool `json:"repack"` } // =1,=0,=false
type ReleaseType string // single multi seasonPack album book issue
type ReleaseInfo struct { // snapshot stored on Download.spec.release and Search results
    GUID, IndexerRef, IndexerName, Title string
    Protocol     string  // enum torrent usenet
    SizeBytes    int64
    PublishedAt  metav1.Time
    DownloadURL, MagnetURL, InfoHash, InfoURL string
    Seeders, Leechers *int32
    IndexerFlags []string // freeleech halfleech neutralleech doubleupload internal exclusive scene
    Categories   []int32
    Quality      Quality; Revision Revision; ReleaseGroup, Edition string; Languages []string
    ReleaseType  ReleaseType; FormatScore int32; MatchedFormats []string
    IDs          map[string]string // tmdb imdb tvdb ...
    AlsoOn       []string // gap fix X1/X8b: the other Indexers (object names) a merged release was also found on, sorted, never IndexerRef, ≤20 (commonv1.MaxAlsoOn); reaches the RPC as schema.Release.Info.AlsoOn
}
type ReleaseDecision struct { ReleaseInfo; Approved, TemporarilyRejected bool; Rejections []Rejection; Rank int32 } // lives here beside ReleaseInfo (gap fix X1) so controller-gen v0.22.0 generates Search's apply configuration; the hand-written one is gone
type HdrFormat string // none pq10 hdr10 hdr10plus hlg10 dolbyVision dolbyVisionHdr10 dolbyVisionSdr dolbyVisionHlg dolbyVisionHdr10Plus
type AudioStream struct { Index int32; Codec, Profile, Language, Title string; Channels int32; BitrateKbps int32; Default, Commentary bool }
type SubtitleStream struct { Index int32; Codec, Language, Title string; Forced, HearingImpaired, Bitmap bool }
type MediaInfo struct { // *arr MediaInfoModel vocabulary
    Container, VideoCodec, VideoProfile, PixelFormat string; VideoBitDepth, Width, Height int32; Fps float64 `json:"fps"`
    VideoBitrateKbps int32; Hdr HdrFormat; DoviProfile, DoviBLCompatID *int32; RuntimeSeconds float64
    Audio []AudioStream `json:"audio"` /* ≤64 */; Subtitles []SubtitleStream /* ≤64 */; Attachments int32; Chapters int32
    TranscodeProfile string // ≤320; the file's CLUSTARR_PROFILE container tag "<profile>@<hash>", read case-insensitively by pkg/mediainfo (gap fix T1)
}
type SeedCriteria struct { Ratio *float64; SeedTime, PackSeedTime, InactiveTime *metav1.Duration }
type RejectionType string // Permanent Temporary
type Rejection struct { Reason string; Type RejectionType }
type Attempts struct { Initial, Latest *metav1.Time; Count int32 }
type AddSource struct { ImportListRef string }
```

### 4.2 `catalog.clustarr.io` (owner: catalogarr)

**RootFolder** (Namespaced)
```go
type RootFolderSpec struct {
    Path string      // req, imm, CEL rule="self.startsWith('/data/media/')"
    Kind string      // req, enum movie series music book audiobook comic
    Defaults RootDefaults // opt
    Naming   NamingSpec    // opt
    RecycleBin RecycleBin  // {Path string ="/data/.recycle"; CleanupDays *int32 =7 (0 disables the sweep, as Sonarr's RecycleBinProvider.Cleanup; gap fix X1/X7a: importarr's worker RecycleSweeper empties the bin)}
    MinFreeBytes int64     // =0
    Permissions  Perms     // {FileMode string ="0664"; DirMode string ="0775"; Group *int64}
}
type RootDefaults struct { QualityProfileRef, TranscodeProfileRef, SubtitleProfileRef, DelayProfileRef string; Monitored bool =true; MonitorNewItems string enum{all,none,new} ="all"; SearchOnAdd bool =true; MinimumAvailability string ="released"; SeriesType string ="standard"; SeasonFolder bool =true; Tags []string }
type NamingSpec struct { Dialect string enum{jellyfin,plex,emby,kodi} ="jellyfin"; ColonReplacement string enum{delete,dash,spaceDash,spaceDashSpace,smart} ="smart"; MultiEpisodeStyle string enum{extend,duplicate,repeat,scene,range,prefixedRange} ="prefixedRange"; Overrides map[string]string /* token keys: movieFolder movieFile seriesFolder seasonFolder episodeFile animeFile dailyFile artistFolder albumFolder trackFile authorFolder bookFile audiobookFolder audiobookFile comicFolder issueFile */ }
type RootFolderStatus struct { Accessible bool; FreeBytes, TotalBytes int64; UnmappedFolders []string /* ≤200 */; ItemCount int32; LastScannedAt *metav1.Time } // conditions Ready, DiskSpaceOK
```
`multiEpisodeStyle` reaches the episode presets since gap fix X3: `pkg/naming` expands the whole `S{season}E{episode}` or `{absolute}` pattern per style as Sonarr's FileNameBuilder does (`S01E01-E03` under the default), where the presets used to name a multi-episode file after its first episode; the zero value means prefixedRange. `permissions.fileMode` also sets a subtitle sidecar's mode (§6.5).

**QualityProfile** (Cluster)
```go
type QualityProfileSpec struct {
    MediaKind string       // req, imm, enum video music book audiobook comic
    BuiltIn bool           // imm; type-level CEL: rule="!oldSelf.builtIn || self == oldSelf" (built-ins immutable; users copy)
    Tiers []Tier           // req, ≤40, best first (TRaSH order). Tier{Name string; Qualities []string /* canonical names or aliases, ≤8 */}
    Cutoff string          // req; CEL: must equal a tier name
    UpgradeAllowed bool =true
    MinFormatScore int32 =0; CutoffFormatScore int32 =10000; MinUpgradeFormatScore int32 =1
    ScoreSet string enum{default,anime-radarr,anime-sonarr} ="default"
    EnabledFormatGroups []string // optional TRaSH families: audio movieVersions streamingBoost seasonPack unwantedOptional
    FormatScores []FormatScore   // map[format]; overrides: {Format string (catalogue slug); Score int32}; unknown slug → Invalid condition
    Language string ="original"  // original | any | BCP-47
    ProperPolicy string enum{preferAndUpgrade,doNotUpgrade,doNotPrefer} ="preferAndUpgrade"
    SizeTable string enum{movie,series,anime,none} ="movie"
    SizeLimits []SizeLimit       // map[quality]; {Quality string; MinMBPerMinute, PreferredMBPerMinute, MaxMBPerMinute float64}; overrides the table
    PreferredProtocol string enum{usenet,torrent,any} ="any" // ranking key only; delays live in DelayProfile
}
type QualityProfileStatus struct { CatalogueVersion string; ResolvedFormats int32; QualityOrder []string; Hash string } // conditions Ready, Invalid
```

**DelayProfile** (Namespaced) — Radarr shape.
```go
type DelayProfileSpec struct {
    EnableUsenet bool =true; EnableTorrent bool =true
    PreferredProtocol string enum{usenet,torrent} ="usenet"
    UsenetDelayMinutes, TorrentDelayMinutes int32 =0
    BypassIfHighestQuality bool =true
    BypassIfAboveFormatScore bool =false; MinimumFormatScore int32 =0
    Order int32 =100          // lowest wins; the chart installs `default` with order 1000 and no tags
    Tags []string             // matches item spec.tags; empty = catch-all
}
type DelayProfileStatus struct{ PendingCount int32 }
```

**Movie** (Namespaced)
```go
type MovieSpec struct {
    TmdbID int64            // req, imm, +kubebuilder:selectablefield
    Monitored bool =true
    MinimumAvailability string enum{tba,announced,inCinemas,released} ="released"
    AvailabilityDelayDays int32 =0
    QualityProfileRef, RootFolderRef string // req
    DelayProfileRef, TranscodeProfileRef, SubtitleProfileRef *string // nil → tags/RootFolder defaults/selectors
    Folder *string
    Region string ="US"     // release-date region
    AddOptions MovieAddOptions // {Monitor string enum{movieOnly,movieAndCollection,none} ="movieOnly"; SearchForMovie bool =true; AddMethod enum{manual,list,collection} ="manual"} applied once (status.addOptionsApplied)
    Collection *CollectionOpts // {Monitor bool; QualityProfileRef, RootFolderRef string; MinimumAvailability string; SearchOnAdd bool} defaults for movies added from the collection
    Tags []string; Source *common.AddSource
}
type MovieStatus struct {
    Phase string enum{Pending,Unavailable,Wanted,Delayed,Downloading,Imported,Transcoded,CutoffUnmet,CutoffUnevaluated,Unmonitored}
    Metadata *MovieMetadata // {Title, OriginalTitle, SortTitle, OriginalLanguage, Overview, Certification string; Year, SecondaryYear, RuntimeMinutes int32; Genres []string; Status enum{tba,announced,inCinemas,released}; InCinemas, DigitalRelease, PhysicalRelease *metav1.Time; ReleaseDates []ReleaseDate{Country string; Type int32 /*1-6*/; Date metav1.Time} ≤60; Collection *{TmdbID int64; Name string}; ExternalIDs map[string]string; Images []Image{Type enum{poster,fanart,banner,logo,clearart,thumb,screenshot,disc,headshot} /* = pkg/metadata.ImageType, gap fix X1 */; URL string}; AlternateTitles []string ≤50; RefreshedAt metav1.Time}
    AddOptionsApplied bool; Available bool; AvailableAt *metav1.Time; Path string
    HasFile bool; FileRef *string; FileQuality *common.Quality; FileFormatScore int32; CutoffMet bool
    ActiveDownloadRef *string; PendingGrab *PendingGrab // {ReleaseTitle string; Protocol string; GrabAt metav1.Time}
    LastSearchedAt *metav1.Time; SearchAttempts common.Attempts
    Labels mirrored by controller: catalog.clustarr.io/resolution, /source, /modifier, /video-codec, /hdr (from the MediaFile)
} // conditions Ready, MetadataReady, Available, HasFile, CutoffMet, QueueFull
```

**Item phases (gap fixes).** `CutoffUnevaluated` (Movie and Episode, gap fix X1) replaces `CutoffUnmet` when the item has a file but its QualityProfile cannot be resolved, so `kubectl get` no longer calls an unjudged file below cutoff; it ranks where `CutoffUnmet` does and the wanted sweeps skip it. **A transcoded file is final** (Movie and Episode, gap fix T1; the owner's rule): a file is transcoded when `spec.original` is false (a swap was incorporated, §8.5) or its probe found squasharr's `CLUSTARR_PROFILE` tag (`status.mediaInfo.transcodeProfile`, which is how a rescan recognises a file an earlier install transcoded) -- one predicate, `app/catalog/controller/rollup.Transcoded`; `status.transcode.profileTag` does not count, because a `replaceSource=false` job records it on a source it left untouched. Such an item reads `Transcoded` wherever it would otherwise read `Imported`, `CutoffUnmet` or `CutoffUnevaluated`; its `cutoffMet` is true and its `CutoffMet` condition True with reason `Transcoded`, whatever the profile says of the release quality frozen on the file. Precedence, highest first: Downloading (the Download overlay), Unmonitored, Pending (Movie), Transcoded, Imported, Delayed, CutoffUnevaluated, CutoffUnmet, Unavailable or Unaired, Wanted. The wanted sweep never selects it, and `pkg/decision` rejects every candidate against it as `TranscodedFinal` (Permanent) -- the RSS matcher's, an automatic search's, a user-invoked search's, and a season pack's keys, which skip a transcoded episode -- because a user-invoked "Search now" grabs its best approved release as `grabbedBy: search`, which the importer holds to the transcoded rule (2026-10-07). A person's own pick of a release (Search `spec.grab`) is exempt from that one rejection at grab time, as Radarr and Sonarr allow a manual grab. An import refused because the file it would replace is transcoded writes `ImportMessageExistingFileFinal`: not a release fault, so grabarr neither blocklists nor fails the Download, which keeps its files for a manual import and no longer counts as the item's active download. The Movie and Episode watches wake on the file's transcoded verdict as well as its generation, because the probe records the tag in a status write. A Transcoded episode counts toward the Series' file totals as an Imported one does. `activeDownloadRef` is derived, never grabbed (R-5, §2). One rule overlays a Download on every grabbable kind (`app/catalog/controller/rollup.DownloadOverlay`, gap fix X5a): while the item owns a non-terminal Download -- phase `""` (just created), Pending, Assigned, Queued, Downloading, Paused, Completed or Seeding -- the item reads Downloading (an Issue's state `snatched`) and `activeDownloadRef` names it; Imported, Failed, Blocklisted, Removing or a deletion timestamp give no opinion, so the file decides (Imported, CutoffUnmet, or Wanted again). Completed and Seeding count because the content still waits for import (Radarr's QueueSpecification treats ImportPending the same), and Pending is not Delayed: Delayed is §8.2's delay-profile hold, which ends when the grab creates the Download. `metadata.secondaryYear` is the earliest premiere year when it differs from `year` (Radarr's SkyHookProxy.MapMovie; TMDB fills it), and identity accepts a release year equal to it or within ±1 of `year` (R-7). Movie, Series and Episode emit Kubernetes Events on phase edges and publish their item and media-file events (§5).

**Series** (Namespaced)
```go
type SeriesSpec struct {
    TvdbID int64 // req, imm, selectable
    SeriesType string enum{standard,daily,anime} ="standard"
    Monitored bool =true; MonitorNewItems string enum{all,none} ="all"
    Seasons []SeasonSpec // map[number]; {Number int32; Monitored bool}
    SeasonFolder bool =true; EpisodeOrder string enum{official,dvd,absolute} ="official" // anime no longer forces absolute (2026-10-06 anime dual-audio spec §3)
    QualityProfileRef, RootFolderRef string // req
    DelayProfileRef, TranscodeProfileRef, SubtitleProfileRef *string; Folder *string
    AddOptions SeriesAddOptions // {Monitor enum{all,future,missing,existing,firstSeason,lastSeason,pilot,recent,monitorSpecials,unmonitorSpecials,none,skip} ="all"; IgnoreEpisodesWithFiles, IgnoreEpisodesWithoutFiles bool; SearchForMissing bool =true; SearchForCutoffUnmet bool =false} applied once
    Tags []string; Source *common.AddSource
}
type SeriesStatus struct {
    Phase string enum{Pending,Ready,Unmonitored}
    Metadata *SeriesMetadata // {Title, SortTitle, Network, AirTime, Overview, Certification, OriginalLanguage string; Year, RuntimeMinutes int32; Status enum{continuing,ended,upcoming}; Genres []string; ExternalIDs map[string]string (tvdb tmdb imdb tvmaze anidb anilist mal kitsu); Images []Image; AlternateTitles []AltTitle{Title string; SceneSeason *int32} ≤100; RefreshedAt}
    AddOptionsApplied bool; Path string
    Seasons []SeasonStatus // map[number]; {Number int32; Monitored bool; EpisodeCount, EpisodeFileCount int32; SizeBytes int64; NextAiring *metav1.Time}
    EpisodeCount, EpisodeFileCount int32; NextAiring, PreviousAiring *metav1.Time; LastSearchedAt *metav1.Time
} // conditions Ready, MetadataReady, EpisodesSynced
```
`nextAiring`/`previousAiring` (series and per season) follow Sonarr's SeriesStatisticsRepository: monitored Episodes only, next the earliest air date at or after now, previous the latest before now; the rollup is computed from the Episodes as they stand after the fan-out (gap fix X5a).

**Episode** (Namespaced; created/owned by Series; name `<series>-s<NN>e<NN>`, daily `<series>-<yyyy-mm-dd>`)
```go
type EpisodeSpec struct { SeriesRef string /* req imm */; SeasonNumber, EpisodeNumber int32 /* imm */; Monitored bool /* user-editable; Series controller sets it only at creation and per MonitorNewItems */ }
type EpisodeStatus struct {
    TvdbID int64; Title, Overview string; AirDate *metav1.Time; RuntimeMinutes int32; AbsoluteNumber *int32
    SceneNumbering *SceneNumbering // {Season, Episode, Absolute *int32; Unverified bool}
    FinaleType string; Phase string enum{Unaired,Wanted,Delayed,Downloading,Imported,Transcoded,CutoffUnmet,CutoffUnevaluated,Unmonitored}
    HasFile bool; FileRef *string; FileQuality *common.Quality; FileFormatScore int32; CutoffMet bool
    ActiveDownloadRef *string; PendingGrab *PendingGrab; LastSearchedAt *metav1.Time; SearchAttempts common.Attempts
} // conditions Aired, HasFile, CutoffMet
```

**Artist** (Namespaced)
```go
type ArtistSpec struct {
    MusicBrainzID string // req imm
    Monitored bool =true; MonitorNewItems string enum{all,none,new} ="all"
    MetadataProfile MusicMetadataProfile // {PrimaryTypes []string enum{album,ep,single,broadcast,other} =[album,ep]; SecondaryTypes []string enum{studio,compilation,soundtrack,spokenword,interview,audiobook,live,remix,djMix,mixtape,demo,audioDrama,fieldRecording} =[studio]; ReleaseStatuses []string enum{official,promotion,bootleg,pseudoRelease} =[official]}
    AddOptions ArtistAddOptions // {Monitor enum{all,future,missing,existing,latest,first,none} ="all"; SearchForMissing bool}
    QualityProfileRef, RootFolderRef string; DelayProfileRef *string; Folder *string; Tags []string; Source *common.AddSource
}
type ArtistStatus struct { Metadata *ArtistMetadata /* Name, SortName, Disambiguation, Type, Overview string; Status enum{continuing,ended}; Genres; ExternalIDs; Images; RefreshedAt */; Path string; AlbumCount, AlbumFileCount int32; AddOptionsApplied bool } // conditions Ready, MetadataReady, AlbumsSynced
```
The fan-out accepts an album when any of its secondary types is allowed, or when it has none and `studio` is allowed -- Lidarr's SkyHookProxy.FilterAlbums (da7b4dfb, gap fix X5b); MusicBrainz's "Field recording" is `fieldRecording`, and release statuses are matched case-folded ("Official", "Pseudo-Release").

**Album** (Namespaced; owned by Artist, name `<artist>-<releasegroup-uid8>`)
```go
type AlbumSpec struct { ArtistRef string /* req imm */; ReleaseGroupID string /* req imm (MB release-group) */; Monitored bool; AnyReleaseOk bool =true; ReleaseID *string /* pinned MB release */; QualityProfileRef *string /* inherits Artist */ }
type AlbumStatus struct {
    Metadata *AlbumMetadata // {Title, Disambiguation, Overview string; AlbumType string; SecondaryTypes []string; ReleaseDate *metav1.Time; Releases []ReleaseSummary{ID, Status, Country, Label string; ReleaseDate *metav1.Time /* MusicBrainz's date for this release, gap fixes Z4 */; TrackCount int32; Media []Medium{Number int32; Format string}} ≤50; SelectedReleaseID string; Images}
    Tracks []Track // map[recordingID]; ≤200 (double albums fit; >200 → Invalid condition); {RecordingID string; Medium, Number, AbsoluteNumber int32; Title string; DurationMs int32; Explicit bool; FileRef *string}
    Phase string enum{Wanted,Delayed,Downloading,Imported,CutoffUnmet,Unmonitored}; Path string; TrackFileCount int32
    Quality *common.Quality /* min over tracks */; FormatScore int32; CutoffMet bool; ActiveDownloadRef *string; PendingGrab *PendingGrab; LastSearchedAt *metav1.Time; SearchAttempts common.Attempts
}
```
`metadata.selectedReleaseID` is the Album reconciler's leaf (§2), chosen as Lidarr's RefreshAlbumService.MonitorSingleRelease does (da7b4dfb, gap fix X5b): a pinned `spec.releaseID` wins; otherwise, among releases with at least one track whose status the Artist's profile accepts, the previous selection is kept (under `anyReleaseOk` a release holding strictly more files takes over), else the most files, then the most tracks, then provider order; none accepted selects nothing. `TracksSynced` names the outcome: `Pinned`, `Kept`, `Best`, `NoReleases`, `PinnedReleaseMissing`, `NoAcceptedRelease`. One recorded deviation: statuses narrow the candidate releases, where Lidarr filters whole albums. `tracks` come from the selected release, and `tracks[].fileRef` from the MediaFile whose `spec.mediaRef.track` names that recording. `quality`, `cutoffMet` and the phase come from every MediaFile of the album (gap fixes Z4, Lidarr's CutoffSpecification): the cutoff is met only when every file meets it (a transcoded file always does), and `quality` and `formatScore` are the lowest-ranked file's. One deviation: Lidarr also counts the cutoff unmet while any track has no file, which needs a file attributed to its track, and the importer attributes only a one-track album's.

**Author** (Namespaced)
```go
type AuthorSpec struct {
    OpenLibraryID string // req imm ("OL…A"); HardcoverID *string
    Monitored bool =true; MonitorNewItems string enum{all,none} ="all"
    MetadataProfile BookMetadataProfile // {MinPopularity float64; SkipMissingDate, SkipMissingISBN, SkipPartsAndSets, SkipSeriesSecondary bool; AllowedLanguages []string; MinPages int32}
    AddOptions AuthorAddOptions // {Monitor enum{all,future,missing,existing,none}; SearchForMissing bool}
    QualityProfileRef, RootFolderRef string; DelayProfileRef *string; Folder *string; Tags []string; Source *common.AddSource
}
type AuthorStatus struct { Metadata *AuthorMetadata; Path string; BookCount, BookFileCount int32; AddOptionsApplied bool }
```

**Book** (Namespaced; owned by Author or standalone)
```go
type BookSpec struct {
    AuthorRef *string; WorkID string // req imm (Open Library work "OL…W")
    Monitored bool =true; AnyEditionOk bool =true; EditionID *string // pinned edition (OL edition id)
    Editions []EditionSpec // map[id]; ≤100; {ID string; Monitored bool} overrides
    QualityProfileRef, RootFolderRef *string // inherit Author
}
type BookStatus struct {
    Metadata *BookMetadata // {Title, Subtitle, Overview string; SeriesLinks []SeriesLink{Series string; Position string; Primary bool} ≤10; ReleaseDate *metav1.Time; Genres; Editions []Edition{ID, ISBN13, ASIN, Title, Language, Format, Publisher string; IsEbook bool; PageCount int32; ReleaseDate *metav1.Time} ≤100; ExternalIDs; Images}
    Phase string; Path string; HasFile bool; FileRef *string; FileFormat string; CutoffMet bool; ActiveDownloadRef *string; PendingGrab *PendingGrab; LastSearchedAt *metav1.Time; SearchAttempts common.Attempts
}
```

**Audiobook** (Namespaced)
```go
type AudiobookSpec struct { ASIN string /* req imm */; Region string enum{us,uk,ca,au,de,fr,es,in,it,jp} ="us"; BookRef *string; Monitored bool =true; QualityProfileRef, RootFolderRef string /* req; profile mediaKind audiobook */; DelayProfileRef *string; Folder *string; Tags []string; Source *common.AddSource }
type AudiobookStatus struct {
    Metadata *AudiobookMetadata // {Title, Subtitle string; Authors []NamedRef{Name, ASIN string}; Narrators []string; Series *SeriesLink; Publisher string; ReleaseDate *metav1.Time; RuntimeMinutes int32; Abridged bool; Language, ISBN string; Overview; Genres; Chapters []Chapter{Title string; StartMs int64} ≤200; ExternalIDs; Images}
    Phase string; Path string; HasFile bool; FileRefs []string /* ≤200 audio parts */; Quality *common.Quality; CutoffMet bool; ActiveDownloadRef *string; PendingGrab *PendingGrab; LastSearchedAt *metav1.Time; SearchAttempts common.Attempts
}
```

**Comic** (Namespaced) and **Issue** (owned by Comic, name `<comic>-<calculatedNumber padded 5.1>` plus a suffix for a non-plain number, below)
```go
type ComicSpec struct {
    Source string enum{comicvine,mangadex} // req imm
    SourceID string // req imm (ComicVine volume id / MangaDex manga uuid)
    Kind string enum{comic,manga} ="comic"
    Monitored bool =true; MonitorNewIssues bool =true
    SpecialVersion string enum{normal,tpb,oneShot,hardCover,omnibus,volumeAsIssue} ="normal"
    UnmonitoredIssues []string // issue numbers the user unmonitored (kept even if Issue objects are recreated)
    QualityProfileRef, RootFolderRef string /* req; profile mediaKind comic */; DelayProfileRef *string; Folder *string; Tags []string; Source *common.AddSource
}
type ComicStatus struct { Metadata *ComicMetadata /* Title, Publisher, Overview string; Year, VolumeNumber, IssueCount int32; Manga enum{unknown,no,yes,yesAndRightToLeft}; AgeRating string; ExternalIDs (comicvine metron mangadex anilist mal); Images */; Path string; IssueFileCount int32; NextPullDate *metav1.Time } // conditions Ready, MetadataReady, IssuesSynced
type IssueSpec struct { ComicRef string /* req imm */; Number string /* imm */; CalculatedNumberCentis int32 /* imm; hundredths, no floats in api/ */; Monitored bool }
type IssueStatus struct { SourceID string; Title string; Date *metav1.Time; State string enum{wanted,delayed,skipped,snatched,downloaded,archived,ignored,failed}; HasFile bool; FileRef *string; FileQuality *common.Quality; CutoffMet bool; ActiveDownloadRef *string; PendingGrab *PendingGrab; LastSearchedAt *metav1.Time; SearchAttempts common.Attempts } // conditions include CutoffMet
```
`calculatedNumberCentis` is Kapowarr's calculated issue number (GPL-3.0, b51f7abb), ported rule for rule and rounded to hundredths (gap fix X5b). Issue names (gap-fix ruling on X5b): a plain number keeps `<comic>-<%05.1f>` (`saga-012.5`); an integer plus lower-case letters appends the letters (`12a` → `saga-012.0-a`); any other number appends a DNS-safe readable part and a 10-character digest of the number (`12.HU` → `saga-012.1-hu-<digest>`); past the name limit the readable part goes, then `k8s.ChildName`. The plain form alone was not injective (`12a` and `12b` both rendered `-012.0`). `cutoffMet` judges the file against the Comic's QualityProfile. `delayed` and `pendingGrab` (gap fix X15) are the one state Mylar's list lacks: a chosen release waiting out a DelayProfile delay, written by the grab path under `catalogarr-grab` as on every other grabbable kind, so an Issue whose grab is scheduled no longer reads `wanted`.

**MediaFile** (Namespaced; ownerReference to the media CR; written only by catalogarr)
```go
type MediaFileSpec struct {
    MediaRef common.MediaRef // req imm
    Path string              // req; importarr sets it at import (amendment §A1.3); catalogarr takes it over when a transcode lands under a new name (gap-fix R-11: container change or spec.outputPath), together with sizeBytes/modTime/original
    SizeBytes int64; ModTime metav1.Time
    Quality common.Quality; Revision common.Revision // frozen at import; NEVER rewritten by transcoding
    ReleaseType common.ReleaseType; ReleaseGroup, Edition string; Languages []string
    FormatScore int32; MatchedFormats []string /* slugs */; ProfileHash string /* QualityProfile.status.hash at import */
    ImportedFrom *ImportSource // {DownloadRef, ReleaseTitle, IndexerName, Protocol string; ImportedAt metav1.Time; Manual bool}
    Original bool =true        // false once replaced by a transcode
}
type MediaFileStatus struct {
    ProbeHash string          // sha1(path|size|mtime); bumped ⇒ downstream services replan
    ProbedAt *metav1.Time; MediaInfo *common.MediaInfo // mediaInfo.transcodeProfile: the CLUSTARR_PROFILE tag; with it, or spec.original false, the file is transcoded and final (T1)
    Sidecars []Sidecar        // map[path]; ≤50; {Path, Language string; Forced, HI bool}
    Transcode *TranscodeState // {Compliant bool; ProfileTag string; JobRef *string; LastResult enum{none,succeeded,failed,skipped}}
    // controller-mirrored labels: catalog.clustarr.io/kind, /resolution, /source, /modifier, /video-codec, /hdr, /original
} // conditions Probed, Ready
```

**MediaFile as built (ADR-0016; unify branch, 2026-10-07).** The `catalog` field manager writes all
of MediaFile status through the manager's remediation loop (`app/remediation`, controller
`mediafile`, file and item keys), and workers answer through compare-and-swap records in Durable
KV buckets (`pkg/records`: `clustarr-probes`, `clustarr-transcodes`, `clustarr-grafts`,
`clustarr-subtitles`, `clustarr-markers`). Status gains three blocks: `status.subtitles` (phase
NotWanted, Wanted, Searching, Satisfied or Blocked, and per language the search backoff),
`status.transcode` (Pending, Planned, Queued, Running and Swapping inside the window; Succeeded,
Failed and Skipped as verdicts for one profile hash and probe hash; the plan, class, pool and
result, and `joinedGraft` when a graft rides along) and `status.graft` (Waiting, Queued, Running,
Swapping, Succeeded, Failed). `jobRef` and `lastResult` are gone, `status.sidecars` is atomic and
carries each sidecar's `name` rather than a path (`Sidecar.PathBeside`), and the transcode and
subtitle phases are selectable fields. The item gains `status.audio.donor` and
`status.audio.rejectedReleases`. Probing is queued work (`CLUSTARR_WORK_PROBE`, a high and a low
lane) the import agent answers in-process (`pkg/mediainfo/native`, ADR-0017). MediaFile spec is
written by the manager too, under `import-worker`: the scan applier (`app/import/manager/scanapply`)
and the downloads stage's import materialisation.

**MetadataProvider** (Namespaced)
```go
type MetadataProviderSpec struct { Type string enum{tmdb,tvdb,musicbrainz,coverart,fanart,openlibrary,hardcover,audnexus,comicvine,metron,mangadex,anilist,kitsu,animelists} /* req imm */; Enabled bool =true; Priority int32 =50; SecretRef *corev1.LocalObjectReference /* keys apiKey pin bearer */; BaseURL *string; Region string ="US"; Language string ="en"; RateLimit *RateLimit /* {RequestsPerSecond float64; Burst int32; PerDay *int32} */; ContactUserAgent string /* req for musicbrainz/openlibrary/anidb */; CacheTTL *CacheTTL /* {Announced, Released, Ended, Search, Crosswalk metav1.Duration} */ }
type MetadataProviderStatus struct { QuotaRemaining *int32; QuotaResetAt, TokenExpiresAt, ThrottledUntil, LastSuccessAt *metav1.Time; LastError string } // conditions Ready, Authenticated, Throttled
```
Since gap fix X6b every one of the fourteen types has a client under `pkg/metadata/clients` and a prober, so none reports `ProviderNotImplemented`. Artwork providers (coverart, fanart) and id resolvers (anilist, kitsu, animelists, metron, mangadex) enrich a fresh fetch's `status.metadata.images` and `externalIDs` best-effort; the primary provider's ids win, and ids already known are carried forward so one resolver failure cannot release them. A Comic's id is keyed by its `spec.source` (`comicvine` or `mangadex`).

**ImportList** (Namespaced)
```go
type ImportListSpec struct {
    Kinds []string enum{movie,series,album,book,audiobook,comic} // req
    Enabled bool =true; AutomaticAdd bool =true
    RefreshInterval metav1.Duration // clamped up to provider minimum: trakt/tmdb/mdblist 12h, plex 6h, arr 15m, stevenlu 24h, custom 6h
    SecretRef *corev1.LocalObjectReference
    // ExactlyOneOf(trakt,plex,tmdb,mdblist,stevenlu,imdbCSV,custom,arr)
    Trakt *TraktList   // {ListType enum{watchlist,list,collection,popular,trending}; Username, ListSlug string; Limit int32}
    Plex *PlexWatchlist // {}
    Tmdb *TmdbList     // {ListID *string; Discover map[string]string}
    Mdblist *MdbList   // {URL string}
    StevenLu *StevenLu // {}
    ImdbCSV *CSVList   // {ConfigMapRef corev1.LocalObjectReference}
    Custom *CustomList // {URL string; Format enum{json,rss}}
    Arr *ArrList       // {BaseURL string; Kind enum{radarr,sonarr,lidarr,readarr,clustarr}}
    Defaults ListDefaults // {QualityProfileRef, RootFolderRef string (req); DelayProfileRef *string; Monitored bool; MonitorNewItems, MinimumAvailability, SeriesType string; SeasonFolder, SearchOnAdd bool; Tags []string}
    SyncLevel string enum{disabled,logOnly,keepAndUnmonitor,removeAndKeep,removeAndDelete} ="logOnly"
}
type ImportListStatus struct { LastSyncAt, NextSyncAt *metav1.Time; ItemCount, AddedCount, ExcludedCount, RemovedCount int32; Auth *DeviceAuth /* {State enum{none,pending,authorized,expired}; UserCode, VerificationURL string; ExpiresAt, TokenExpiresAt *metav1.Time} */; LastError string } // items live in KV clustarr-importlist, not status
```
Gap fixes (X7b, X14): three CEL rules refuse a kind the provider cannot yield (R-10) -- trakt, plex, tmdb, mdblist and imdbCSV yield movie and series, stevenLu movie, an arr list its instance's kinds (radarr movie, sonarr series, lidarr album, readarr book or audiobook, clustarr any), custom any. `automaticAdd=false` fetches, resolves and records each entry in the list's KV snapshot as listed-only and creates nothing (Radarr's `EnableAuto`). `removeAndDelete` recycles the item's files and sidecars through its RootFolder's recycle bin (never a bare unlink) before deleting the MediaFiles and the item; `removeAndKeep` deletes only the item, keeping its files and MediaFile records and writing no ImportExclusion, so a later rescan re-observes the records rather than re-creating the item (Radarr `DeleteMovie(id, false)`). Both act only on an item no other enabled list in the namespace still has (§8.7). A finished sync reaches status at once: the worker stamps `catalog.clustarr.io/importlist-synced-at` under `importarr-worker`, and the controller's predicate wakes on it.

**ImportExclusion** (Namespaced): `spec{Kind string enum; ExternalIDs map[string]string (≥1 of tmdb tvdb imdb musicbrainz openlibrary asin comicvine mangadex, CEL size(self.externalIDs)>0); Title string; Year int32; Reason string}`.

**Search** (Namespaced; interactive search, TTL-deleted)
```go
type SearchSpec struct {
    Query *string; MediaRef *common.MediaRef // ExactlyOneOf
    Kinds []string; IndexerRefs []string; Categories []int32; Limit int32 =100 (≤200)
    Grab []string   // GUIDs the user wants grabbed; controller creates Downloads
    Override bool   // allow grabbing Permanently rejected results (= *arr shouldOverride)
    TTL metav1.Duration ="1h"
}
type SearchStatus struct {
    Phase string enum{Pending,Running,Completed,Failed}; StartedAt, FinishedAt *metav1.Time
    IndexerOutcomes []IndexerOutcome // map[name]; {Name string; State enum{ok,timeout,error,skipped}; Count int32; DurationMs int32; Error string}
    Results []ReleaseDecision       // ≤200; {common.ReleaseInfo; Approved, TemporarilyRejected bool; Rejections []common.Rejection; Rank int32}
    Grabbed []GrabResult            // {GUID, DownloadRef, Error string}
}
```
An indexer outcome the RPC returned without a name is kept as `app/catalog/unnamed-indexer-<n>`, and a truncated reply adds a `app/catalog/truncated` marker that keeps its slot at the cap (gap fix X4b). An interactive grab maps a release to `spec.source` through the same resolver as the automatic grab (§8.2).

**Grabs and searches as built (ADR-0019; unify branch, 2026-10-07).** A grab is an entry in its
owning item's `status.downloads[]` -- the Movie, Episode, Album, Book, Audiobook or Issue, or the
Series or Comic for a pack -- written by the manager's grab and downloads stages; the item's
`status.downloadPhase` mirrors its live entry and is a selectable field and print column
(`kubectl get movies --field-selector status.downloadPhase!=` is the queue). A Search's
`spec.grab` picks go to the item's owner as manual candidates, `status.grabbed[]` names the
entry each became (`downloadRef`), and search answers are records (`clustarr-searches`) the Search
controller incorporates. Wave S (2026-10-07) adds `spec.season`, `status.seasons`,
`status.otherTitles` and `Series.status.seasonSearch`
(`2026-10-07-series-search-design.md`).

### 4.3 `index.clustarr.io` (owner: indexarr)

**IndexerDefinition** (Cluster; every Cardigann definition in use, bundled or operator-supplied)
`spec{YAML string (req, ≤1 MiB, validated against bundled schema.json v11); Replaces *string}` · `status{ID, Name, Language string; Type enum{public,semiPrivate,private}; Protocol enum{torrent,usenet}; Sha256 string; Caps CapsSummary{Modes map[string][]string; Categories []int32}; Replaces []string ≤32}` conditions Valid.

**The definition corpus.** The project owner added Prowlarr's Cardigann definitions to the project on 2026-09-23 (752 files, `7b6fc4a`). `hack/pack-cardigann` (`make cardigann-bundle`) packs them deterministically into a deflated zip, `app/indexer/bundle/embedded/definitions.zip` (6.2 MB of YAML, 1.5 MB packed), compiled in with `go:embed` and read through `archive/zip`'s `*zip.Reader` as an `fs.FS`, so nothing is unpacked to disk. At startup indexarr's bundle loader (`app/indexer/bundle`) runs it through `cardigann.LoadBundle` (749 of 752 load; the three refused use features the engine does not parse) and applies each accepted definition as a labelled IndexerDefinition under `indexarr`, never overwriting an unlabelled one of the same name. `--cardigann-bundled` (`$CLUSTARR_CARDIGANN_BUNDLED`, default true) switches the embedded corpus off; `--cardigann-definitions-dir` (`$CLUSTARR_CARDIGANN_DEFINITIONS_DIR`) loads an operator's directory instead of it; the chart reaches both through `indexarr.cardigann.bundled` and `indexarr.cardigann.definitions.{configMap,existingClaim,subPath}`, a read-only mount at `/etc/clustarr/cardigann` (gap fix X16; `/etc/clustarr-cardigann` since 2026-11-10, when `/etc/clustarr` became the logging ConfigMap's directory). This supersedes gap-fix ruling R-13, under which nothing was vendored; `hack/sync-cardigann`, which fetches a pinned upstream commit into such a directory, keeps the upstream licensing record R-13 was decided on. `status.replaces` (gap fix X15) is the definition's own Cardigann `replaces` list: an Indexer's `spec.definition` id resolves through the IndexerDefinitions by `spec.replaces`, then `status.id`, then `status.replaces`, so an Indexer written against a tracker's retired id keeps working (Jackett's `MigrateRenamedIndexers`; Prowlarr does not read the key).

**Indexer** (Namespaced)
```go
type IndexerSpec struct {
    // ExactlyOneOf(definition, definitionRef, generic)
    Definition *string            // Cardigann id, e.g. "1337x", resolved through the IndexerDefinitions (above)
    DefinitionRef *string         // IndexerDefinition name
    Generic *GenericNewznab       // {Protocol enum{torrent,usenet}; APIPath string ="/api"} for Newznab/Torznab upstreams incl. Prowlarr/Jackett
    BaseURL string                // req
    Enabled bool =true; Priority int32 =25 (1..50)
    Settings map[string]string    // non-secret Cardigann settings
    SecretRef *corev1.LocalObjectReference // keys apikey username password cookie passkey rss_key
    EnableRss, EnableAutomaticSearch, EnableInteractiveSearch bool =true
    RssInterval metav1.Duration ="15m"
    Limits *Limits                // {QueryLimit, GrabLimit *int32; Unit enum{day,hour} ="day"}
    RequestDelay metav1.Duration  // ≥ definition requestDelay, default 2s
    Timeout metav1.Duration ="30s"
    ProxyRef *string; Categories []int32; AnimeCategories []int32; AnimeStandardFormatSearch bool
    MinimumSeeders *int32 =1 /* 0 admits unseeded; enforced on search and RSS for torrents reporting a count, as Sonarr's TorrentSeedingSpecification (gap fix X8b) */; SeedCriteria *common.SeedCriteria; DownloadClientRef *string; Tags []string
}
type IndexerStatus struct {
    Protocol, Privacy string; Caps *Caps // {Modes map[string][]string; Categories []Category{ID int32; Name string; Sub []Category}; LimitsMax, LimitsDefault int32; SupportsRawSearch bool}
    EscalationLevel int32; DisabledUntil, InitialFailureAt, LastFailureAt *metav1.Time; LastFailure string
    QueriesInWindow, GrabsInWindow int32; LastRssAt *metav1.Time; LastRssNewCount int32; IndexedReleases int64; SessionSecretRef string
} // conditions Ready, Authenticated, Healthy, RateLimited
```

**IndexerProxy** (Namespaced): `spec{Type enum{flaresolverr,http,socks4,socks5} (req); Host string (req); Port int32 (req, 1..65535; R-9); SecretRef *LocalObjectReference; RequestTimeout metav1.Duration ="60s"; Selector metav1.LabelSelector (Indexer labels)}`. Routing (`app/indexer/proxy`, gap fix X8b): an Indexer's `proxyRef` wins, then selectors; an **empty selector matches no Indexer** (a Go client always sends `{}`, and "`{}` matches all" would route a whole namespace); at most one http/socks4/socks5 route and at most one FlareSolverr, which is applied last and solves through the route; two routes, two FlareSolverrs, a bad selector, a missing proxy, or a FlareSolverr beside a credentialled route (its `proxy` parameter cannot carry credentials) all **fail closed**. socks4 includes 4a, so the proxy resolves hostnames. The generic `.torrent` fetch goes through the same route, so a passkey never leaves directly. · `status{LastCheckedAt *metav1.Time; Version string}` conditions Ready.

### 4.4 `download.clustarr.io` (owner: grabarr)

**DownloadClient** (Namespaced)
```go
type DownloadClientSpec struct {
    Protocol string enum{torrent,usenet} // req imm
    Enabled bool =true; Priority int32 =1
    Replicas int32 =1            // torrent engine shards (StatefulSet); CEL: protocol=='usenet' ⇒ replicas==1 in v1alpha1
    Categories map[string]string // mediaKind → subdir; default "<kind>"
    Torrent *TorrentSpec  // req iff protocol==torrent (CEL). {ListenPort int32 =42069; PublicIP *string; EnableDHT, EnablePEX bool =true; MaxActive int32 =200; DownloadLimitBps, UploadLimitBps int64; MaxUnverifiedBytes int64 =134217728; Seed common.SeedCriteria ={Ratio 1.0, SeedTime 168h, PackSeedTime 336h, InactiveTime 24h}; StallTimeout *metav1.Duration ="24h" /* "0s" off; gap fix Y2 */; RemoveCompleted bool =true}
    Usenet *UsenetSpec    // req iff protocol==usenet. {Providers []NNTPProvider{Name, Host string; Port int32 =563; TLS bool =true; Connections int32; SecretRef corev1.LocalObjectReference; Backup bool; Priority int32; QuotaBytes *int64} (≥1); PostProcess{Par2 bool =true; Unpack bool =true; DeleteArchives bool =true; CleanupPatterns []string}; PropagationDelay metav1.Duration; PreCheck bool; AbortHealthPercent int32 =90; HealthAction enum{pause,delete} ="pause"; Scratch{SizeLimit resource.Quantity ="50Gi"; StorageClassName *string; VolumeName string; AccessModes []PersistentVolumeAccessMode; ExistingClaim string; Path string /* one placement: path on the data mount > existingClaim > a claim the controller makes (storageClassName or volumeName) > emptyDir; CEL keeps them exclusive; 2026-09-24 */}; PublishDir string /* "" = the data mount; <publishDir>/<category>/<name>; 2026-09-24 */; DownloadTimeout *metav1.Duration /* unset = no deadline; gap fix Y2 */}
    Resources corev1.ResourceRequirements; NodeSelector map[string]string; Tolerations []corev1.Toleration
}
type DownloadClientStatus struct { Engine *EngineStatus /* {WorkloadRef string; Replicas, ReadyReplicas int32} */; Active, Queued, Seeding int32; DownloadRateBps, UploadRateBps int64; FreeBytes int64 } // conditions Ready, EngineReady, DiskSpaceOK
```
The engine workload (gap fix X14) runs as `--engine-service-account` (default `grabarr-engine`, created and bound to its own generated role by both installers) and is given `POD_NAMESPACE`, the controller's NATS address and single-node flag, `UMASK`, and `GOMEMLIMIT` = 80% of `resources.limits.memory` (§12; *as built, smoke finding O9:* a `DownloadClient` whose `spec.resources` sets no memory limit gets the manager's `--engine-memory-limit-usenet` 8Gi or `--engine-memory-limit-torrent` 2Gi with a 512Mi request, since an engine with no limit had no `GOMEMLIMIT` and a usenet engine's garbage reached 20.7 GiB). Before X14 an engine pod ran as the namespace's `default` account with none of these and could not have started on a real cluster. Since gap fix X16 it also runs with the Deployments' security settings: non-root 1000:1000, `fsGroup` 1000 with `OnRootMismatch`, seccomp `RuntimeDefault`, no privilege escalation, every capability dropped, and a read-only root filesystem; the writable set is `/data`, the usenet engine's `/scratch`, and a `/tmp` emptyDir (anacrolix keeps piece completion beside the data). A `listenPort` below 1024 binds only where the runtime allows unprivileged low ports. Engines work only in the release namespace, where their ServiceAccount, data claim and NATS live.

**Download** was removed (ADR-0019; unify branch, cold turkey 2026-10-07; its field listing is
in git history, `git show 0d27e2ab:docs/superpowers/specs/2026-09-18-clustarr-design.md`). A grab
is an entry in its owning item's `status.downloads[]` (§4.2's note: the release, its source -- the
old `DownloadSource`, now in `api/common` -- the client, phase, failure reason, import summary and
seed state), planned by the item key's grab and downloads stages in the manager
(`app/catalog/grabplan`, `app/grab/lifecycle`), carried out by engine commands on
`CLUSTARR_WORK_ENGINE` (one durable per engine, `grab-engine-<client>-<ordinal>`) and reported in
transfer and engine records (`clustarr-transfers`, `clustarr-engines`). Imports are two-phase
(inspect, then execute; records in `clustarr-imports`), and the manager materialises the
MediaFiles. An owner that holds entries carries the finalizer `download.clustarr.io/transfers`; an
engine removes a transfer no entry claims after `UnidentifiedGrace` (10 minutes), keeping its
bytes. The paragraphs below describe the Download-era rules: their failure classes, seed goal and
import classes carry over to the entries (agents design §6), and the blocklist is no longer
labelled Downloads but a table in the release index (90 days, keyed by info hash and by indexer
plus GUID, item-scoped, a payload fault global), written by the index agent only on the manager's
`clustarr.rpc.index.blocklist` call; every index answer carries a release's block state.
`priority` (gap fix X9, R-12): usenet runs strict classes, a lower class starting only when no higher one waits; torrent approximates with a share of the peer-connection budget, reasoned in `pkg/download/torrent/client.go`. A change after the Add reaches the live transfer through `download.Client.SetPriority` (gap fixes Z1, §6.3). **Teardown (R-6):** each engine puts its own finalizer, `download.clustarr.io/engine`, on a Download before adding the transfer, and on deletion removes the transfer and its re-attach state before dropping it; grabarr's `removeDataOnDelete` finalizer removes files only once the engine's finalizer is gone, or after `DefaultEngineTeardownTimeout` (10m) when the engine is gone (its DownloadClient deleted, `EngineReady` not True, or its ordinal ≥ `spec.replicas`), with an `EngineGone` Warning. A torrent's `outputPath` is its content root, so that removal covers torrents too (it was a no-op for every torrent before). **File selection (gap fix X9):** a season pack downloads only the files naming an episode in `spec.target.keys` (official, scene or absolute number, or air date ±1 day, from the targeted Episodes read once at the first Add); anything unparseable is kept, a selection matching nothing downloads everything, and the rest are listed with `skipped`. Orphan reaping ages a transfer by its persisted `AddedAt`, not by first sight in memory.
Blocklist = Downloads with label `download.clustarr.io/blocklisted=true` and `status.blocklistedUntil` (default now+90d), swept by grabarr. The decision engine reads them as one labelled List per decision (`search.LoadBlocklist`, keyed by infohash and `release.TitleNorm`, gap fix X4b; the two field indexes that once served it were pruned in the Z-wave). There is no other blocklist.

**Failures, the blocklist and the seed goal (gap fix Y2).** The engine reports and the controller decides: an engine writes only `engineFailureReason` and `seedGoalReached` (its field set is twenty-six fields, `app/grab/status.EngineFields`, since gap fixes Z1 added `healthPaused`), and the Download controller turns them into `failureReason`, the phase, `seedGoalMetAt` and the conditions under its own manager. It looks for a failure, in order, in its own recorded `failureReason`, then `engineFailureReason`, then the older `isEncrypted`, then `importRejected`, then `manual`. The recorded reason comes first, so a failure is terminal: a torrent engine's restart forgets its report, and a Download that came back to life would be a second grab beside the redownload (§8.3). `importRejected` is importarr's `status.import` read, never written: blocked, nothing imported, at least one rejection, and the message `downloadv1alpha1.ImportMessageEveryFileRejected`, one constant both services name (a walk error on importarr's final attempt, such as a full library disk, is otherwise the same shape). `manual` is the blocklist label set by hand; the UI has no fail action. The torrent engine reports `stalled` when an unfinished, unpaused torrent receives no byte for `stallTimeout`. That is qBittorrent's `stalledDL` held for the whole window, and it covers a magnet whose metadata never arrives; the clock restarts on re-attach and on resume. It also reports `diskFull` (ENOSPC, EDQUOT), `writeError`, and `payloadMismatch` when the resolved torrent's infohash is not `spec.source.expectedInfoHash` (gap fixes Z1; it was a retried error). The usenet engine reports `missingArticles` (the health floor or the pre-check under `healthAction: delete` -- `pause`, the default, holds the job instead, §6.3 -- or an unrepairable PAR2 set), `encrypted`, `diskFull`, `writeError`, and `timeout` once the opt-in `downloadTimeout`, counted from `AddedAt`, passes. A server that could not be asked at all (refused connection, bad credentials, a penalty, a spent quota) is not `missingArticles`: the job waits `ProviderRetryDelay` and retries, or one wrong password would blocklist every release grabbed while it stood. **Release faults** (`DownloadFailureReason.IsReleaseFault`: `missingArticles`, `encrypted`, `stalled`, `timeout`, `importRejected`, `manual`, `payloadMismatch`) are blocklisted in the same reconcile. The label goes on first, through the one complete-set main-resource apply; then `failed` and `blocklisted` are published; then `failureReason`, `blocklistedUntil` = now + `DefaultBlocklistTTL` (90d), phase `Blocklisted` and `Failed=True` are recorded. **Local faults** (`diskFull`, `writeError`) end `Failed`, unlabelled, and still publish `failed`. The release is not to blame, and Sonarr agrees: its SABnzbd client reports "write error or disk is full" as a warning, not a failure, and NZBGet's `UnpackStatus=SPACE` likewise. Un-blocklisting is removing the label. grabarr labels only while `blocklistedUntil` is unset, so a lifted label leaves the Download `Failed` and stays off. Once the phase is `Failed` or `Blocklisted`, the engine removes the transfer and, per `removeDataOnDelete`, its data, and never adds it again (Sonarr's "Remove Failed"). The Download stays as the record and, blocklisted, as the blocklist entry. **Seed goal:** any one of ratio, seed time (pack seed time for a pack) or `inactiveTime` meets it (qBittorrent's share limits, the three Sonarr checks); `inactiveTime` runs from the later of completion and the last upload. Once met, the torrent stops uploading for good. The first `seedGoalReached` becomes `seedGoalMetAt`, `SeedGoalMet=True` and the `seedGoalMet` event, and all three stay recorded if an engine restart forgets the goal. Since gap fixes Z1 the seed counters and the met goal are persisted beside the re-attach descriptor, so a restarted engine resumes them (§6.3). Usenet has no seed goal and no `SeedGoalMet`. **Open:** `importRejected` blocklists at once, which leaves no manual force-import for a rejected download (Sonarr holds such downloads for the user instead); the policy is the owner's decision. The other four items this list carried are built (gap fixes Z1, §6.3): a change to a setting read at engine start rolls the engine; `healthAction` and `removeCompleted` are read; and an infohash mismatch is `payloadMismatch`.

**Import remediation (as built 2026-10-07).** An import that imports nothing is no longer a release fault by default: refusing every file used to blocklist the release at once, and the engine deleted a good 20 GB download the item merely would not take. importarr gives every refused file a class, and the outcome takes the first of `transient`, `needsPerson`, `itemState`, `releaseFault` that any decisive file was refused for (a promo clip beside the release, or a second file for an item the download already filled, decides nothing; a download with no media at all is the release's fault). It records `status.import.class`, `attempts`, `nextAttemptAt` and `heldSince`. A **transient** outcome (a file unreadable, a probe or a placement failing, the content root missing) is retried on the import consumer's backoff -- `MaxDeliver` 4, 1m, 10m, 45m, the owner's three tries over about an hour -- with the import `pending` meanwhile, and held after the last. A **release fault** (only samples or junk, a quality the profile does not allow, a file of a worse tier than the release advertised, a donor without the language it promised) is walked once more on the first backoff step and blocked as such only if the second walk agrees; grabarr reads the class and blocklists (`importRejected`). An **item-state** outcome (the item's file is transcoded and final, already as good, or one of several; the item gone) and a **needs-a-person** one (a name that does not parse, an ambiguous episode, an invalid annotation, a placement outside the root folder) are held at once. A held import keeps its files for `ImportHoldRetention` (24 hours) for a person's manual import (`spec.manual` or `catalog.clustarr.io/import-override`, re-queued by `Retrigger`), is not the item's active download, and then fails as `importExpired`: the engine removes the files, nothing is blocklisted and no redownload is searched. An import written before classes existed is read as before: blocked with `ImportMessageEveryFileRejected` is a release fault.

### 4.5 `transcode.clustarr.io` (owner: squasharr)

**TranscodeProfile** (Cluster)
```go
type TranscodeProfileSpec struct {
    Default bool                 // exactly one default (controller sets Invalid on the newer one)
    Selector *metav1.LabelSelector // over MediaFile labels; video kinds only (kind ∈ movie,episode enforced by controller)
    Container string enum{mkv,mp4} ="mkv"
    Hardware string enum{cpu,nvidia,intel} ="cpu"
    Video VideoSpec   // {Codec ="hevc"; PixelFormat ="yuv420p10le"; Profile ="main10"; CRF CRFTable{SD int32 =21; HD int32 =22; UHD int32 =23; HDROffset *int32 =-1 /* pointer so 0 can be sent (R-8) */}; Preset string ="slow"; Tune *string; KeyintFactor int32 =10; BFrames int32 =8; Refs int32 =4; RCLookahead int32 =40; AQMode int32 =3; MaxRateKbps, BufSizeKbps *int32 (required for DV; validated by planner); ExtraX265Params map[string]string; NVENC{Preset ="p6"; Tune ="hq"; CQ int32 =24; Multipass ="fullres"; BRefMode ="middle"}; QSV{GlobalQuality int32 =22; Preset ="veryslow"; LookAheadDepth int32 =40}}
    Audio AudioSpec   // {Codec ="aac"; BitratePerChannelKbps int32 =64; KeepOriginal enum{never,lossless,atmos,always} ="atmos"; Languages []string; DropCommentary bool =true; StereoCompatTrack bool =false}
    Subtitles SubSpec // {CopyText bool =true; CopyBitmap bool =true; CopyAttachments bool =true}
    HDR HDRSpec       // {HDR10Plus enum{drop} ="drop"; DolbyVision enum{passthrough,downgradeToHDR10,reject} ="passthrough"}
    Policy PolicySpec // {SkipIfCompliant bool =true; RemuxOnlyWhenVideoCompliant bool =true; NeverTranscodeModifiers []string =[remux,brdisk]; MinDuration metav1.Duration ="1m"; MaxOutputToSourceRatio float64 =1.0; ReplaceSource bool =true; RecycleBin bool =true}
    Verify VerifySpec // {PacketCount bool =true; FullDecode bool =false; VMAFMin *float64}
    Resources corev1.ResourceRequirements // default limits cpu 8, memory 4Gi (1080p) — CPU limit fed to x265 pools
    GPU *GPUSpec      // {Count int32 =1; RuntimeClassName string ="nvidia"; NodeSelector map[string]string; Tolerations []corev1.Toleration}
    Scratch resource.Quantity ="20Gi" // emptyDir sizeLimit
    Priority int32 =50; ActiveDeadline metav1.Duration ="48h"; TTLSecondsAfterFinished int32 =86400
    MaxConcurrent int32 // gap fix X1/X10: running Jobs of this profile at once, fed to the slot scheduler's per-profile limits; 0 = no cap; scheduling only, never in status.hash
    Chunking *ChunkSpec // deferred; accepted but Enabled must be false in v1alpha1 (CEL)
}
type TranscodeProfileStatus struct { Hash string /* sha256 of render-relevant spec → CLUSTARR_PROFILE=<name>@<hash> */; MatchingFiles, PendingJobs, RunningJobs int32 } // conditions Ready, Invalid
```
*As built (ADR-0016; unify branch):* `pendingJobs` and `runningJobs` count the profile's files in the window (`status.transcode` Pending, Planned or Queued; Running or Swapping), and `status.waitingFiles` counts the eligible files beyond `--job-window` that admission holds in memory (`clustarr_transcode_backlog_files`). The slim TranscodeProfile reconciler only hashes, counts and sizes the pools; it never watches MediaFile.

**TranscodeJob and AudioGraft** were removed (ADR-0016; unify branch, cold turkey 2026-10-07;
their field listings are in git history): a file's transcode is MediaFile `status.transcode` and
its graft `status.graft`, with the item's donor in `status.audio.donor` (§4.2); the remediation
loop's planners (`app/transcode/transcodeplan`, `app/transcode/graftplan`) and the
`transcode-admission` ledger (`app/transcode/admission`) replace their controllers (loop design §5).
**Output location (gap-fix ruling R-11, X10).** `policy.replaceSource: false` and a container change are implemented, no longer refused or `Skipped`. One function, `app/squash/worker.OutputPath`, decides the location for both the controller's plan and the worker: `spec.outputPath` wins (absolute, carrying the profile's container extension, under a RootFolder, and not the source itself when the source is kept); otherwise `replaceSource=true` writes `<stem>.<container>` beside the source -- the source path itself when the extension matches (the in-place swap), a new name when it does not (a container change); otherwise `replaceSource=false` writes `"<stem> - <profile>.<container>"` beside the kept source, Jellyfin's multiple-version form (`docs/research/naming.md` §A3). A new-name output is written as `<outstem>.part.<ext>` and renamed into place, and only then is the source retired (recycled, or unlinked when `recycleBin=false`); a kept source is never touched, and an untagged file already at the output name is never overwritten (exit 3). `status.result.outputPath` names the final path (§8.5; as built, ADR-0016: `MediaFile.status.transcode.result.outputPath`). `status.plan` is the argv the worker renders: both sides plan from the MediaFile's probe summary through `transcode.FromSummary`, colour is rendered from the HDR classification rather than the stream's own tags, and master-display/max-cll are not rendered at all because libx265 carries them from the source's side data (FFmpeg `libx265.c` `handle_side_data`, proven by a re-encode). An HDR remux-only plan carries no `-vf` (ffmpeg refuses filtering beside stream copy).

### 4.6 `subtitle.clustarr.io` (owner: captionarr)

**SubtitleProfile** (Cluster)
```go
type SubtitleProfileSpec struct {
    Default bool; Selector *metav1.LabelSelector // MediaFile labels
    Languages []LanguageItem // req ≤20; map[key]; {Key string /* "en", "en:forced", "pt-BR:hi" computed by controller if empty */; Language string (BCP-47); Forced bool; HI enum{required,prefer,excluded} ="prefer"; AudioExclude, AudioOnlyInclude bool}
    Cutoff *string          // langKey; nil = any
    MustContain, MustNotContain []string // regex on release_info
    OriginalFormat bool =false; HIExtension enum{sdh,hi,cc} ="sdh"; LanguageEquals []string // "pt-BR:pt"
    MinScorePercent ScorePct // {Episode int32 =90; Movie int32 =70}
    Embedded EmbeddedSpec    // {Extract bool =true; IgnorePGS, IgnoreVobSub, IgnoreASS bool; SkipCommentary bool =true}; Extract semantics: §6.5
    Search SearchSpec        // {Interval metav1.Duration ="6h"; AdaptiveDelay ="504h"; AdaptiveDelta ="168h"}
    Upgrade UpgradeSpec      // {Enabled bool =true; Interval ="12h"; LookbackDays int32 =7; MinDeltaPoints int32 =3}
    Sync *SyncSpec           // deferred; {Enabled bool =false; Tool enum{ffsubsync,alass}; ThresholdPercent ScorePct; MaxOffsetSeconds int32 =60; GSS bool =true; NoFixFramerate bool =true}
    Whisper *WhisperSpec     // deferred; {Enabled bool =false; ProviderRef string}
    Mods []string enum{removeHI,removeTags,ocrFixes,common,fixUppercase,reverseRTL,color}
    Providers []string       // ordered SubtitleProvider names; empty = all enabled by priority
}
type SubtitleProfileStatus struct { WantedKeys []string; MatchingFiles int32 } // conditions Ready, Invalid
```

**SubtitleProvider** (Namespaced): `spec{Type enum{opensubtitlescom,gestdown,subdl,subsource,embedded,whisper} (req imm); Enabled bool =true; Priority int32 =50; SecretRef *LocalObjectReference (apiKey username password); Endpoint *string; Options map[string]string (aiTranslated=exclude, trustedSources, vip=true); Languages []string; RequestsPerSecond float64 =5}` · `status{ThrottledUntil *metav1.Time; ThrottleReason string; Quota *{Remaining int32; ResetAt metav1.Time}; TokenExpiresAt, LastSuccessAt *metav1.Time; ErrorsLast120s int32; HIVerifiable bool}` conditions Ready, Authenticated, Throttled. `subdl` and `subsource` have clients since gap fix X11a (Bazarr's providers ported; SubDL is sent `hi=1` and no Bazarr integration flag); `whisper` has none and stays CEL-forced off with Whisper and sync (R-1: spec-deferred, §17). `hiVerifiable` comes from `app/caption/providerset`, the table the worker uses. A file whose Movie or Episode is gone (an ImportList `removeAndKeep`) reads `status.subtitles.phase` `Blocked` with reason `ItemNotFound` and publishes nothing until the item returns (ADR-0016; before the fold this was the SubtitleRequest's phase).

**SubtitleRequest** was removed (ADR-0016; unify branch, cold turkey 2026-10-07; its field listing
is in git history): a file's subtitles are MediaFile `status.subtitles` (§4.2), planned by the
remediation loop's subtitles planner (`app/caption/subtitleplan`) and answered by the caption
agent in `clustarr-subtitles`; a forced search is the `subtitle.clustarr.io/search` nonce
annotation on the MediaFile.

### 4.7 Artwork, ratings and OverlayProfile (M7, 2026-09-24)

`catalog.clustarr.io` gains `Artwork []ArtworkOverride` (spec) and
`Artwork []ArtworkEntry`/`Overlay *OverlayEntry` (status) on Movie, Series,
Artist, Album, Author, Book, Audiobook and Comic (`Overlay` on Movie and
Series only); `MovieMetadata` and `SeriesMetadata` gain `Ratings []Rating`,
and `SeriesMetadata` gains `FirstAired *metav1.Time`; `MetadataProviderType`
gains `mdblist` and `omdb`; and a new namespaced kind, `OverlayProfile`,
selects Movie and Series by label and drives the rating-badge renderer.
Field shapes, CEL and status budgets live in the M7 design
(`docs/superpowers/specs/2026-09-24-index-artwork-ratings-plex-design.md`
§B.6, §C.1, §C.4) rather than being restated here.

## 5. Events & work queue

> *As built on the unify branch (2026-10-07).* Wave U renamed every stream, subject, durable and
> RPC subject in this section to its domain name (`CLUSTARR_WORK_CATALOG`,
> `clustarr.work.catalog.>`, `catalog-search-high`, `clustarr.rpc.index.search`, ...). The
> split, the fold and ADR-0019 changed the topology: `CLUSTARR_WORK_PROBE` (probe tasks, two
> lanes), `CLUSTARR_WORK_TRANSCODE` and `CLUSTARR_WORK_MARKERS` (both file-backed),
> `CLUSTARR_WORK_ENGINE` (engine commands), `CLUSTARR_INTAKE` (grab candidates and scan
> observations to the manager) and `CLUSTARR_TASK_EVENTS` (nak and term advisories of dispatched
> tasks); Durable KV records buckets for every worker answer (`clustarr-probes`,
> `-transcodes`, `-grafts`, `-subtitles`, `-markers`, `-searches`, `-item-metadata`,
> `-imports`, `-transfers`, `-engines`, `-indexer-health`); and the grab lease and pending
> buckets (`clustarr-leases`, `clustarr-pending`), the grab and redownload durables and the
> transcode results durable are gone. `pkg/events.Default()` is the topology of record. Only the
> manager ensures it (`busconn.EnsureTopology`, and `busconn.KeepTopology` after a NATS restart);
> an agent's subscription binds its durable and never creates it.

**Choice: NATS JetStream** (nats-server v2.15.0, nats.go v1.53.1, nats Helm chart 2.14.6; NACK v0.24.0 optional with `--control-loop`). ADR-0001 (§17) compares alternatives.

**Message headers (every message):** `Nats-Msg-Id` (CR-driven: `<uid>:<generation>:<task>`; RSS: `sha1(<indexerName>:<guid>)`; subtitle: `<request-uid>/<langKey>/<probeHash>/<attempt>`, or `…/force-<generation>` for a user-forced search -- a recorded deviation from the three-part id, which absorbed a forced search in the dedup window for up to an hour (Phase F, `events.MsgIDForSubtitle`/`MsgIDForForcedSubtitle`); a DLQ replay: `replay:<seq>:<uid>`), `Clustarr-Type`, `Clustarr-Schema` (e.g. `catalog.SearchTask.v1`), `Clustarr-Source` (`<service>@<version>`), `Clustarr-Key`, `Clustarr-Time` (RFC 3339), `Clustarr-Trace` (W3C traceparent), `Content-Type: application/json`. Payload schemas are Go structs in `pkg/events/schema` versioned by the header, never by subject.

**Streams**

| Stream | Subjects | Retention | MaxAge | MaxBytes | Duplicates | Extras |
|---|---|---|---|---|---|---|
| `CLUSTARR_EVENTS` | `clustarr.evt.>` | Limits | 168h | 2 GiB | 10m | File, R3, DenyDelete, S2 compression |
| `CLUSTARR_RELEASES` | `clustarr.rel.>` | Limits | 72h | 4 GiB | 2h | File, R3 |
| `CLUSTARR_WORK_CATALOGARR` | `clustarr.work.catalogarr.>` | WorkQueue | – | 1 GiB | 1h | DiscardOld, **AllowMsgSchedules** |
| `CLUSTARR_WORK_IMPORTARR` | `clustarr.work.importarr.>` | WorkQueue | – | 512 MiB | 1h | DiscardOld, **AllowMsgSchedules** (amendment §A1.6) |
| `CLUSTARR_WORK_INDEXARR` | `clustarr.work.indexarr.>` | WorkQueue | – | 256 MiB | 1h | DiscardOld, **AllowMsgSchedules** |
| `CLUSTARR_WORK_CAPTIONARR` | `clustarr.work.captionarr.>` | WorkQueue | – | 256 MiB | 1h | DiscardOld, **AllowMsgSchedules** |
| `CLUSTARR_WORK_SQUASHARR` (transcode-worker-pools plan, spec 2026-09-23 §5) | `clustarr.work.transcode.>` | WorkQueue | – | 64 MiB | 1h | File, R3, DiscardNew (no `AllowMsgSchedules`: a task's Msg-Id already carries the dispatch attempt, so nothing needs a scheduled delay); the per-(profile, hardware class) pool consumer that reads it is created and deleted by the pool reconciler, one per running pool, and is **not** in `Default()` |
| `CLUSTARR_DLQ` | `clustarr.dlq.>` | Limits | 720h | 1 GiB | 10m | File, R3 |
| `CLUSTARR_ADVISORIES` | `$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.>` | WorkQueue | 720h | 64 MiB | – | File, R3, DiscardOld; the durable capture of JetStream's MAX_DELIVERIES advisories the DLQ watchers read (gap fixes Z2, DLQ path below) |

WorkQueue retention is immutable: `natsbus.Ensure` refuses to start if an existing stream's retention differs (operator must migrate). grabarr has no work stream. The four catalogarr/importarr/indexarr/captionarr work streams are **DiscardOld**, not the DiscardNew this table first asked for: nats-server refuses DiscardNew beside message schedules ("message scheduling cannot use discard new"), so those streams are sized with headroom that makes the limit an alarm, and publishers still handle `ErrQueueFull`. `CLUSTARR_WORK_SQUASHARR` carries no scheduled messages, so it keeps DiscardNew: a full stream hands the dispatcher `ErrQueueFull` rather than silently discarding the oldest undelivered task. This table matches `pkg/events.Default()` (gap-fix X13 brought it up to date, gap fix Y3 added `catalogarr-redownload`, gap fixes Z2 added `CLUSTARR_ADVISORIES` and pruned the `catalogarr-import` and `indexarr-definitions` consumers, their subjects and `index.DefinitionsSync`, and the `clustarr-search-cache` bucket, none of which anything produced, subscribed or read, and the transcode-worker-pools plan added `CLUSTARR_WORK_SQUASHARR`, its `squasharr-transcode-results` consumer and the `clustarr-transcode-leases` bucket: nine streams, fifteen consumers, eleven buckets in `Default()`, plus one pool consumer per running (profile, hardware class) outside it). `natsbus.Ensure` never deletes, so a broker created earlier keeps the two orphan consumers and the bucket, idle, until an operator removes them.

**Subjects**

| Subject | Payload schema | Producer → consumer |
|---|---|---|
| `clustarr.evt.catalog.<kind>.added\|updated\|deleted.<uid>` | `catalog.ItemEvent.v1` | catalogarr (every item reconciler, gap fixes X5a/X5b) → history |
| `clustarr.evt.catalog.release.grabbed\|rejected.<target-uid>` | `catalog.ReleaseEvent.v1` (guid, indexer, releaseGroup, downloadRef, rejections) | catalogarr → history, indexarr (grab accounting) |
| `clustarr.evt.catalog.mediafile.imported\|replaced\|deleted.<uid>` | `catalog.MediaFileEvent.v1` (droppedPath, importedPath, reason manual\|missingFromDisk\|upgrade) | catalogarr (Movie and Episode reconcilers as `fileRef` changes; `<uid>` is the item's, gap fix X5a; since gap fixes Z4 also Book and Issue on `fileRef`, Audiobook on `fileRefs` -- imported and deleted only, as Readarr -- and Album on `tracks[].fileRef`, so an album file not attributed to a track announces nothing) → history |
| `clustarr.evt.catalog.importlist.synced.<uid>` | `catalog.ImportListSynced.v1` | importarr list worker → history |
| `clustarr.rel.<protocol>.<indexerName>.<newznabTop>` | `index.Release.v1` (common.ReleaseInfo + parsed) | indexarr → catalogarr-rss-matcher |
| `clustarr.evt.index.indexer.disabled\|recovered\|limited.<uid>` | `index.IndexerEvent.v1` | indexarr fan-out, RSS poll and grab accounting (gap fix X8b: `disabled` = a failure opened a backoff window, `recovered` = the first success that clears one, once per episode, `limited` = a query or grab window reached `spec.limits`) → history |
| `clustarr.evt.download.download.queued\|started\|completed\|seedGoalMet\|imported\|failed\|blocklisted\|removed.<uid>` | `download.DownloadEvent.v1` | grabarr Download controller on phase edges (gap fix X9). `failed` fires once per failure, blocklisted or not; `seedGoalMet` fires on the first engine report of the seed goal (gap fix Y2, §4.4) → history; `failed` and `blocklisted` → `catalogarr-redownload` (gap fix Y3, §8.3) |
| `clustarr.evt.transcode.job.queued\|started\|succeeded\|failed\|skipped.<uid>` | `transcode.JobEvent.v1` | squasharr TranscodeJob controller (gap fix X10) → history |
| `clustarr.work.transcode.task.<profileUID>.<class>.<jobUID>` (transcode-worker-pools plan, spec 2026-09-23 §5-§7) | `transcode.TranscodeTask.v1` | squasharr TranscodeJob controller, on admission, one durable pull consumer per (profile, hardware class) pool → the pool's `squasharr-worker` pods (`CLUSTARR_WORK_SQUASHARR`) |
| `clustarr.work.transcode.result.<jobUID>` (transcode-worker-pools plan, spec 2026-09-23 §5, §18.1-§18.2) | `transcode.TranscodeResult.v1` (`claimed`\|`progress`\|`finished`) | `squasharr-worker` → `squasharr-transcode-results` (squasharr TranscodeJob controller, the sole `TranscodeJob.status` writer, one compare-and-swap path) |
| `clustarr.evt.subtitle.subtitle.downloaded\|upgraded\|failed.<request-uid>` | `subtitle.SubtitleEvent.v1` | captionarr → history |
| `clustarr.work.catalogarr.search.<high\|normal\|low>.<mediaKey>` | `catalog.SearchTask.v1` {mediaRef, keys, reason add\|missing\|cutoffUnmet\|interactive\|redownload, searchRef, userInvoked} | catalogarr ctrl; `redownload` from the `catalogarr-redownload` worker on the normal lane (gap fix Y3) → search workers |
| `clustarr.work.catalogarr.grab.normal.<mediaKey>` (scheduled) | `catalog.GrabTask.v1` {mediaRef, keys} | search worker/matcher → grab worker |
| `clustarr.work.catalogarr.metadata.<high\|normal>.<mediaKey>` | `catalog.MetadataTask.v1` {mediaRef, refreshEpoch} | ctrl → metadata gateway |
| `clustarr.work.importarr.scan.<rootfolder>` | `importarr.ScanTask.v1` (the directory chunk rides in the payload) | importarr LibraryScan ctrl → scan workers |
| `clustarr.work.importarr.list.<importlist>` | `importarr.ListTask.v1` | importarr ImportList ctrl → list workers (replaces `catalog.ImportListTask`, pruned at gap fix X1) |
| `clustarr.work.importarr.fileimport.<download-uid>` | `catalog.ImportTask.v1` {downloadRef} | grabarr Download ctrl, once per completion (D2-8a), and `fileimport.Retrigger` for a manual import → fileimport workers |
| `clustarr.work.catalogarr.wantedscan.low.<namespace>` | `catalog.WantedScan.v1` | cron → search workers |
| `clustarr.work.indexarr.rss.normal.<indexer-uid>` (scheduled) | `index.RssTask.v1` | indexarr ctrl → rss worker |
| `clustarr.work.captionarr.fetch.<high\|normal\|low>.<request-uid>.<langKey>` | `subtitle.FetchTask.v1` {requestRef, langKey, minScore, upgrade bool, probeHash} | captionarr ctrl → fetch workers |
| `clustarr.work.captionarr.sync\|generate.normal.<request-uid>.<langKey>` | deferred | |
| `clustarr.rpc.indexarr.search` | `index.SearchRequest.v1` → `index.SearchResponse.v1` {releases ≤500, outcomes[]} | catalogarr → indexarr (micro, queue group `indexarr`, **single reply** at min(deadline, 45s); still-running indexers reported `timeout`; the caller also bounds its own wait with `context.WithTimeout(DeadlineMillis)`, gap fix X4b) |
| `clustarr.rpc.indexarr.download` | {indexerRef, guid, url} → {bytes\|magnetURL\|redirectURL, contentType} | grabarr → indexarr (uses session cookies/passkeys, counts GrabLimit) |
| `clustarr.rpc.indexarr.query` | {text, filters} → releases | Search CR (query mode), Torznab facade → indexarr SQLite index |
| `clustarr.rpc.catalogarr.metadata.lookup\|search\|resolve` | metadata request/response | catalogarr workers, import lists → metadata gateway |
| `clustarr.progress.download.<uid>`, `clustarr.progress.transcode.<uid>` | core NATS, 1 Hz, not persisted | **never published**: `events.Bus` has no core-NATS publish, so the 1 Hz telemetry goes to the `clustarr-progress` KV bucket instead (below; gap fixes Z1, Z5). The subject builders remain |
| `clustarr.dlq.<service>.<task>.<id>` | original payload + headers `Clustarr-DLQ-Reason`, `-Attempts`, `-Consumer`, `-Subject` | pkg/events → DLQ projector. A `clustarr.work.*` message takes `<service>.<task>` from its own subject; any other (EVENTS, RELEASES) takes it from the consumer durable `<service>-<task>`, so `catalogarr-redownload` dead-letters to `clustarr.dlq.catalogarr.redownload.<id>`. Before gap fix Y1 an event was named by its subject tokens, so `catalogarr-redownload` and `catalogarr-history` dead-lettering the same `download.download.failed` event shared one DLQ subject |

**Durable pull consumers** (AckExplicit; every entry satisfies MaxDeliver > len(BackOff); BackOff covers AckWait expiry only, so `pkg/events` translates handler errors into `NakWithDelay(backoff[attempt])`):

| Consumer | Stream | FilterSubjects | AckWait | MaxDeliver | BackOff | MaxAckPending | Heartbeat |
|---|---|---|---|---|---|---|---|
| `catalogarr-rss-matcher` | RELEASES | `clustarr.rel.>` | 30s | 6 | 1s,5s,30s,2m,10m | 256 | – |
| `catalogarr-search-high` | WORK_CATALOGARR | `…search.high.>` | 120s | 5 | 30s,2m,10m | 8 | – |
| `catalogarr-search-normal` | WORK_CATALOGARR | `…search.normal.>`, `…search.low.>`, `…wantedscan.>` | 120s | 5 | 30s,2m,10m,1h | 8 | – |
| `catalogarr-grab` | WORK_CATALOGARR | `…grab.>` | 60s | 5 | 10s,1m,5m | 16 | – |
| `catalogarr-metadata` | WORK_CATALOGARR | `…metadata.>` | 60s | 8 | 30s,2m,10m,1h,6h | 32 | – |
| `catalogarr-history` | EVENTS | `clustarr.evt.>` | 30s | 3 | 5s,30s | 512 | – |
| `catalogarr-redownload` (gap fix Y3) | EVENTS | `clustarr.evt.download.download.failed.>`, `….blocklisted.>` | 30s | 6 | 5s,30s,2m,10m | 16 | – |
| `importarr-scan` | WORK_IMPORTARR | `…scan.>` | 60s | 4 | 30s,2m,10m | 4 | 30s |
| `importarr-list` | WORK_IMPORTARR | `…list.>` | 60s | 4 | 5m,30m,2h | 2 | 30s |
| `importarr-fileimport` | WORK_IMPORTARR | `…fileimport.>` | 60s | 5 | 30s,2m,10m,1h | 4 | 30s |
| `indexarr-rss` | WORK_INDEXARR | `…rss.>` | 60s | 4 | 1m,5m,15m | 4 | 30s |
| `captionarr-fetch-high` | WORK_CAPTIONARR | `…fetch.high.>` | 90s | 8 | 30s,2m,10m,1h,6h | 16 | – |
| `captionarr-fetch-normal` | WORK_CAPTIONARR | `…fetch.normal.>`, `…fetch.low.>` | 90s | 8 | 30s,2m,10m,1h,6h | 16 | – |
| `clustarr-dlq-projector` | DLQ | `clustarr.dlq.>` | 30s | 3 | 5s,30s | 64 | – |

**Delivery (gap fixes Z2).** Each subscription runs up to `MaxInFlight` handlers at once on both buses (an unset `MaxInFlight` is 1). natsbus's JetStream callback never blocks: a delivery that finds every slot busy is parked, a later delivery of the same stream sequence replaces the parked one, and a finishing handler starts the oldest; stopping a subscription cancels its handlers' context and waits for them. The callback must not block because JetStream fires a pull consumer's MAX_DELIVERIES advisory only when it next tries to deliver, which needs a waiting pull request -- a blocked callback issues none, so one hung handler used to stall a replica's consumer and starve its own dead-lettering. A retry waits exactly the backoff asked for: on a consumer with BackOff, nats-server adds `BackOff[n-1] - BackOff[0]` to every delayed nak (it stamps the entry `now - AckWait + d` and redelivers when the entry is `BackOff[n-1]` old, with AckWait overridden by `BackOff[0]`), which nearly doubled every step past the first -- `catalogarr-search-normal` waited about two hours, not one, after its fourth attempt -- so natsbus naks for `d - (BackOff[n-1] - BackOff[0])`, floored at the smallest delayed nak. membus times delivery n's ack deadline on `BackOff[n-1]` (the last entry past the end) when BackOff is set, as JetStream does, else on AckWait.

DLQ path: handler returns `events.Discard` → copy to `clustarr.dlq.*` → `TermWithReason`; a handler still failing on its final delivery (attempt = MaxDeliver) is copied and terminated the same way, in process (`events.Settle`, shared by natsbus and membus). **A hung handler (gap fix Y1):** a message whose last delivery expires on AckWait never returns to `Settle`, so natsbus watches JetStream's advisory `$JS.EVENT.ADVISORY.CONSUMER.MAX_DELIVERIES.<stream>.<durable>`, which the `CLUSTARR_ADVISORIES` stream captures as it is published (gap fixes Z2; it was a core-NATS queue subscription, and an advisory fired while no replica listened was lost). Each `Subscribe` creates, before it starts consuming, a durable consumer on that stream filtered to its own advisory subject, `clustarr-dlq-watch-<stream>-<durable>`; every replica of the consumer shares it, so one replica handles each advisory, and an advisory fired while none was subscribed -- a pull request a stopping replica leaves behind is enough for JetStream to fire one -- waits for the next replica. A copy that fails is naked and retried on a 1s-10m schedule with no delivery limit, never dropped. That replica reads the message back by stream sequence and publishes the DLQ copy with the same `Clustarr-DLQ-*` headers and the same Msg-Id, `dlq:<durable>:<original id>`, as the in-process path, so a copy made twice is one copy. The reason is `events.AckWaitExhaustedReason` ("max deliveries exceeded (n): acknowledgement timed out"). On a WorkQueue stream it then deletes the original, as a Term would; JetStream keeps a WorkQueue message after the advisory indefinitely. EVENTS and RELEASES keep theirs. membus gets the same behaviour from an ack-deadline sweep that dead-letters a lapsed final delivery even while every handler slot is held. The watcher runs in every process that owns the consumer, not in a leader: the DLQ path stays in process, and a watcher in catalogarr's history role would make every service's DLQ depend on that role being deployed. **Open:** a hung handler that errors more than 10 minutes after the advisory (`CLUSTARR_DLQ`'s duplicate window) adds a second copy, which the projector's idempotent annotation absorbs. The three other items this list carried were built in gap fixes Z2: the durable capture above, concurrent handlers, and membus's BackOff timing (*Delivery*, above). A watcher consumer outlives a durable nobody consumes any more, and advisories for it stay in `CLUSTARR_ADVISORIES` until 30 days or 64 MiB. **Projection (Phase G ruling R1, gap fixes X1/X5a):** the DLQ projector does not write status. It applies the annotation `clustarr.io/dead-lettered: <subject>@<RFC3339>` (and, when it can read the stream, `clustarr.io/dead-letter-seq: <seq>`) under `clustarr-dlq-projector` to the one object the payload resolves to -- sixteen kinds, listed in `pkg/k8s/deadletter.go` -- and emits a Warning Event there; a dead letter that names only a namespace gets its Event in that namespace. Each owning controller folds the annotation into its own `DeadLettered` condition (`k8s.MarkDeadLettered`, present only while the annotation is). `kubectl annotate <cr> clustarr.io/replay=<dlq-seq>` is served by `app/catalog/history.Replayer` (history role, NATS only): it reads that sequence from `CLUSTARR_DLQ`, refuses it unless it resolves to this exact object, republishes it to its original subject without the DLQ headers under Msg-Id `replay:<seq>:<uid>`, and removes the replay annotation -- and the dead-lettered pair when the sequence matches -- with a value-tested JSON patch; a refusal is a `ReplayRefused` Warning.

**KV buckets** (names cannot contain dots)

| Bucket | Keys | TTL | Use |
|---|---|---|---|
| `clustarr-leases` | `grab.<mediaKey>` → Download name | none. Since gap fix Y3 the `catalogarr-redownload` worker frees a failed or blocklisted Download's leases (`grab.FreeLeases`: every key it held, a pack's per episode, and only a key still naming that Download, by a revision-checked `KV.DeleteRevision`, gap fix Y1, so a grab that reclaimed the key in between keeps it). grabarr's Download controller still never touches a lease, and the 10-min sweeper first written here does not exist. Since gap fix X4a the grab path also reclaims a lease whose holder Download is terminal, being deleted, or missing for more than 10 minutes (a revision-checked `Update`), and re-enters one held under its own Download name, so a redelivered grab finishes; that reclaim is the fallback when the failed event is lost | double-grab guard (Create-fails-if-exists) |
| `clustarr-pending` | `grab.<mediaKey>` → best candidate ReleaseInfo (CAS keep-best) | 7d | delay profiles |
| `clustarr-import-exclusions` | `<source>.<id>` (both `KVKeyToken`-escaped) | none | ImportExclusions the list and search paths consult without listing CRs |
| `clustarr-indexer-sessions` | `<indexer-uid>` cookies/JWT | 30d | Cardigann logins (mirrored into owned Secret) |
| `clustarr-indexer-limits` | `<indexer-uid>.query`, `.grab` timestamp rings (CAS) | 2d | QueryLimit/GrabLimit windows |
| `clustarr-provider-throttle` | `<provider-uid>` {until, reason, quota} | 24h | Bazarr throttle table |
| `clustarr-metadata-cache` | `<provider>.<kind>.<id>` JSON with `expiresAt` | 30d bucket, per-entry expiry checked by gateway | L2 metadata cache |
| `clustarr-progress` | `scan.<scan-uid>` (rescan checkpoint), `importlist.<list-uid>` (sync result), `download.<uid>` (`schema.DownloadProgress`, gap fixes Z1), `transcode.<uid>` (`schema.TranscodeProgress`, gap fixes Z5); every `<uid>` through `KVKeyToken` | 10m | importarr's checkpoints, read by its controllers; 1 Hz live telemetry for a UI that wants motion between status writes (the UI reads status today). The grabarr engines write a sample only when it changed, at most once a second, and delete the key when the transfer leaves the client; the `squasharr-worker` pool pod writes at most once a second, one Put in flight with a 2 s timeout, and lets the key expire. `NATS_URL` is no longer optional for this write: the transcode-worker-pools plan's worker has no Kubernetes access at all, so every pool pod carries it to reach the task queue in the first place, not only for telemetry. Neither write can fail or slow the transfer |
| `clustarr-transcode-leases` (transcode-worker-pools plan, spec 2026-09-23 §5-§6, new) | `<jobUID>` (`KVKeyToken`) → `{state: held\|cancelled, attempt, pod, node, since}` | 90s, history 1, server-expired | the fencing lease a worker creates on claiming a task and renews while it encodes; `state=cancelled` marks a withdrawn attempt (and earlier ones only, so a re-dispatched attempt inside the TTL is never cancelled by its own predecessor's marker). Not status: leases are ephemeral, `TranscodeJob.status` carries none of it |
| `clustarr-importlist` | `<namespace>.<list>.<kind>` item snapshot (added or listed-only) | 7d | keeps items out of status; the §8.7 "absent from every enabled list" check reads the other lists' snapshots |
| `clustarr-dedup` | one completed Download's import (keyed by its UID) | 24h | a redelivered import task is a no-op |

## 6. Services

### 6.1 catalogarr (`app/catalog/`; as built on the unify branch: reconcilers in the manager, agent domains `catalog`, `events`, `metadata`)
Owns catalog.clustarr.io. **Controllers:** `movie`, `series` (creates/owns Episodes), `episode`, `artist` (owns Albums), `album`, `author` (owns Books), `book`, `audiobook`, `comic` (owns Issues), `issue`, `mediafile` (probe, labels, sidecar scan, transcode follow-up), `rootfolder`, `qualityprofile` (installs 13 built-ins, validates slugs/conflicts), `delayprofile`, `metadataprovider`, `importlist`, `importexclusion`, `search`, `importer` (Watches Downloads: `Completed` → import task; `Failed` → redownload search), `wantedcron` (12h missing/cutoff-unmet scan with per-item ≥6h gap and `Attempts` backoff 6h·2^n capped 7d). **Workers (every replica):** search (RPC + decide + lease + pending/grab), grab (scheduled), rss-matcher (informer-backed in-memory map tmdb/tvdb/imdb/mbid/normalizedTitle+year → monitored items), import (CompletedDownloadService port), importlist (trakt, plex, tmdb, mdblist, stevenlu, imdbCSV, custom, arr). **Metadata gateway (1 replica):** `pkg/metadata` registry with all clients, `rate.Limiter` per provider, otter L1 + KV L2, TTL by entity state (Radarr/Sonarr refresh heuristics), serves `rpc.catalogarr.metadata.*`. **History:** EVENTS → events.k8s.io Events on the owning CR; DLQ projector and replay handler (§5).

**Since the amendment and the gap fixes.** `importlist`, `importexclusion`, the `importer` and the import and import-list workers above are `importarr`'s (amendment §A1). The importer's `Failed` → redownload search is instead catalogarr's `catalogarr-redownload` queue worker (gap fix Y3, §8.3). **Automatic search covers every grabbable kind** (gap fixes X4a/X4b): Movie, Episode, Album, Book, Audiobook and Issue are searched, decided and grabbed; Artist, Author and Comic are containers and are refused. Non-video searches are text only -- `<artist> <album>` (Newznab 3000/3010/3040), `<author> <title>` (7020/8010), audiobooks 3030, `<series> <issue>` (7030), following Lidarr, Readarr and Mylar -- and are decided by the non-video identity rules (§9). The wanted sweep and the wanted cron share one candidate rule (`wantedcron.ListCandidates`: Wanted and CutoffUnmet, never CutoffUnevaluated or Downloading; an Issue when monitored, wanted and out, or when its CutoffMet condition is False). An automatic single-episode search rejects a full-season pack (`FullSeason`, R-3, Sonarr's SingleEpisodeSearchMatchSpecification); a season search and RSS still accept packs, narrowed to the episodes the decision wants (§8.2). The blocklist is one labelled List per decision, keyed by `release.TitleNorm`, and a read error fails the decision instead of reading as nothing blocklisted. The RSS matcher keys a series by its clean title and by title plus first-aired year, as Sonarr's FindByTitle does (the old title+year key never matched: the TV parser keeps a year inside the title), an ambiguous title matches none, and it matches absolute-only anime and reads scene numbering through the series' whole TheXEM table (`pkg/metadata/scenemap`, gap fix X6b; one per-process cached source shared with the search worker). Every queue worker is subscribed from the topology its process installed and runs on every replica (`k8s.EveryReplica`). *Gap fixes Z3:* a scene-mapped episode is searched by its scene season, episode and absolute number, each falling back to TVDB's where TheXEM's row sets none (Sonarr's ReleaseSearchService), while the identity check keeps TVDB numbering; the RSS matcher also keys a series and a movie by every alternate title the metadata carries (Sonarr's SceneMappingService, Radarr's FindByTitles; TVDB `aliases` and TMDB `alternative_titles` fill them since Z4), matches albums, books, audiobooks and comic issues (§8.7), and reads the current file from the item's MediaFile (`search.CurrentFile`: revision, format score and the importing Download's source hash), as the search worker does. Every one of the matcher's thirteen field indexes and the queue's Download index is asserted at startup (`assertWorkerIndexes`).

**Since M7 (2026-09-24).** `catalogarr` gains a fifth role, `artwork`
(spec §C.6): `clustarr catalogarr --role artwork` runs the durable
`catalogarr-artwork-render` consumer alone, is not leader-elected and
scales by consumer; the chart and kustomize run it on the same catalogarr
Deployment/pod as the other roles. The metadata gateway (`--role metadata`)
gains the sole write of `original` artwork objects and `status.artwork`,
plus ratings enrichment (TMDB; MDBList and OMDb declared but not built,
ruling R5, §9); a new `overlayprofile` controller (`--role controller`)
computes each `OverlayProfile`'s hash and selection and publishes render
tasks. `ui` gains a read-only NATS connection (flags `--plex-provider`,
`--external-url`/`CLUSTARR_EXTERNAL_URL`) and now serves
`GET /art/{kind}/{uid}/{type}` (spec §B.8) and the Plex Metadata Provider
roots `/plex/movies` and `/plex/tv` (spec §D) alongside its existing pages
— still never writing status and never importing `pkg/k8s`.

> *As built on the unify branch (2026-10-07, ADR-0018, ADR-0019, ADR-0016):* the reconcilers,
> the history replay controllers, the DLQ projector and the history sink run in the manager
> (`app/catalog/manager`); the Movie, Episode, Album, Book, Audiobook, Issue, Series and Comic
> reconcilers and the MediaFile reconciler became the remediation loop's item and file keys,
> whose stages plan metadata, artwork, overlays, searches and grabs. The agent domains execute:
> `catalog` answers searches (`clustarr-searches`) and renders overlays; `events` runs the RSS
> matcher, which proposes grab candidates; `metadata` runs the gateway (answers in
> `clustarr-item-metadata`, RPC for lookups), TheIntroDB markers and artwork fetch. The grab
> worker, its leases and pending records, and the redownload consumer retired; the wanted
> cron only wakes items. The renderer and the gateway write objects only: `status.artwork` and
> `status.overlay` are rendered by the item keys from the objects' metadata.

### 6.2 indexarr (`app/indexer/`; as built on the unify branch: controllers in the manager, agent domain `index`, exactly one replica)
**Controllers:** `indexer` (validate definition/generic, probe caps, login test, owned session Secret, schedule RSS via `WithScheduleAt` on `work.indexarr.rss`) -- note the escalation fields are **read** here, not written: Prowlarr's table `[0,60,300,900,1800,3600,10800,21600,43200,86400]s` + 15-min startup grace is applied by `RecordSuccess`/`RecordFailure` in the search fan-out and the RSS poll, under the `indexarr-worker` field manager, because the escalation is computed where the failure is observed rather than in a reconcile that cannot know a query just failed (Phase D1; this sentence previously assigned it to the controller and contradicted the search-service clause below), `indexerdefinition` (schema validation, sha256), `indexerproxy`. **Search service:** NATS micro on `rpc.indexarr.search`: select Indexers (enabled, `EnableAutomaticSearch` or interactive per request, caps support the mode/categories, not `DisabledUntil`, under QueryLimit), errgroup with per-indexer `context.WithTimeout(spec.timeout)`, Cardigann engine or generic Torznab/Newznab client (id params gated by caps; fallback `t=search&q=`), parse titles with `pkg/release`, upsert every hit into SQLite, dedup by infohash then (indexer, guid) keeping best (priority, seeders) with `alsoOn` provenance, cap 500, record outcomes and `RecordSuccess/RecordFailure`. `rpc.indexarr.download` resolves links with the indexer session. **RSS worker:** `t=search` empty q per Indexer, insert new rows (UNIQUE(indexer, guid)), publish each new row to `CLUSTARR_RELEASES`. **Release index:** `pkg/relindex.Store` interface; SQLite (modernc.org/sqlite, WAL, FTS5 on `title_norm, grp`) on PVC `clustarr-index` (RWO, 5Gi), columns from `pkg/release` (source, resolution, modifier, codec, hdr, audio, languages, group, year, season, episode, ids), `expires_at` sweep every 10 min (72h), readiness tied to the DB open; Postgres FTS is a Store swap. **Facade:** `/{indexer}/api`, `/{indexer}/download`, `/search/api` (aggregate Torznab, Jackett filter grammar deferred).

**Since the gap fixes (X8a, X8b, X14, X15).** The release index and every query go through `release.TitleNorm`, which keeps letters and digits in every script, both sides in one change, so a non-Latin release is found by its own title and a non-Latin query no longer degrades to its year. The merge fills `alsoOn` (§4.1); a usenet release offered by two indexers stays two, because the second dedupe key is per indexer by design and a looser key would lose releases (ruling R-2). Torznab volume factors map onto `IndexerFlags` as Sonarr's `TorznabRssParser.GetFlags` does (0 freeleech, 0.5 halfleech, upload 2 doubleupload; 0.25/0.75 have no member and are dropped). `spec.minimumSeeders` drops a torrent reporting fewer seeders on search and RSS alike. Every RSS page counts into the query window, and a direct `torrentURL`/`magnetURL`/`nzbURL` grab counts into the grab window (`download.DirectGrabReconciler` watches Download creation). A Cardigann search redirected to the login page is `cardigann.ErrSessionExpired`: the cached client logs in again once and retries, as Prowlarr's `HttpIndexerBase` does, and only a failed re-login escalates; the pacing bucket is keyed on the definition's `SiteLink`. Redirects and non-2xx search responses are errors, never "no results". The Indexer controller watches IndexerDefinition and IndexerProxy, and the `.torrent` fetcher routes through the Indexer's proxy (§4.3). The engine now implements every field the v11 schema decodes (preprocessing filters, `noResultsMessage`, `encoding`, `followredirect`, pinned `certificates`, `testlinktorrent`, legacy links, `rows.multiple`/`after`/`dateheaders`, `|append`), queries XML with CSS as Prowlarr does, and treats HTML `case` keys as selectors tried in order. *Gap fixes Z6:* `login.test` runs after every login method, not only cookie (Jackett's TestLogin, Prowlarr's CheckIfLoginIsNeeded); a download block with both `infohash` and `selectors` tries the infohash first and honours `infohash.usebeforeresponse`, and `download.before` does not follow redirects (Prowlarr's DownloadRequest); every search-path substitution is URL-encoded and `$raw` is split into encoded pairs, as Prowlarr and Jackett do, double encoding included -- and a GET no longer replaces a query already in its path, which had sent 47 bundled definitions' searches with no query at all; 750 of the 752 bundled definitions load, the other two being stale duplicates reported as such. **Captchas are never solved.** A login page serving its declared captcha fails the login with `Authenticated=False`, reason `CaptchaRequired`, and a message naming the captcha and the workaround: sign in with a browser and put its Cookie header under the `cookie` key of the Secret the Indexer's `spec.secretRef` names; the engine then takes that cookie as the session whenever the captcha appears, `login.test` checks it on every renewal, and an expired one fails as `CredentialsRejected` until it is replaced. That fallback is Clustarr's own; Prowlarr solves captchas interactively in its UI.

> *As built on the unify branch (2026-10-07):* the Indexer, IndexerDefinition and IndexerProxy
> controllers, the bundle loader (leader-only) and the indexer health ladder run in the manager;
> the index agent holds the release index and its blocklist, answers the search, download, query
> and blocklist RPCs, polls RSS when the Indexer controller schedules it, serves the Torznab
> facade, and reports health outcomes (`clustarr-indexer-health`) and KV sessions the
> controller mirrors into Secrets (ADR-0019). It keeps its own client cache and limiter.

### 6.3 grabarr (`app/grab/`; as built on the unify branch: controllers in the manager, `agent --domain torrent-engine|usenet-engine` engines)
**Controllers:** `downloadclient` → owned StatefulSet (torrent; `spec.replicas` ordinals, `/data` mounted, hostPort/Service for ListenPort) or Deployment (usenet; scratch volume); `DiskSpaceOK` via statfs; blocklist sweeper. `download`: pick `ClientRef` (enabled, protocol, lowest priority number) once; wait `EngineReady`; **engine = `<client>-<hash(infoHash|guid) mod spec.replicas>`** computed from spec.replicas (not ready count), written once to `status.engine` + label; reassign only when the ordinal ≥ current `spec.replicas` and the old pod is gone; `Phase=Assigned`, then phase derived from engine telemetry (D2-8a); download events on phase edges (§5); one `work.importarr.fileimport` task per completion; finalizer (`fsops.SafeRemove` of `status.outputPath` when `RemoveDataOnDelete`, only after the engine's own finalizer is gone, R-6, §4.4). It does not touch grab leases (§5 KV). **Torrent engine pod:** informer filtered by its engine label; on start re-attaches every labelled Download from persisted metainfo (`/data/torrents/.state/<infohash>.torrent`) and `.part` files **before** accepting new adds (readiness gate); `AddTorrentOpt` with `storage.NewFileOpts{ClientBaseDir: /data/torrents/<category>/<download>}`; `Seed=true`, `NoDefaultPortForwarding`, non-nil rate limiters, `SetOnWriteChunkError` → `writeError`; polls `Stats()` every 5 s, SSA telemetry every ≤10 s; `Complete()` → `Completed` (`CanMoveFiles=false`); seed criteria on persisted cumulative counters → `DisallowDataUpload()`, `CanBeRemoved=true`, `SeedGoalMet`. **Usenet engine pod:** `nzbparser` → `/scratch/<download>/` sparse `.part` files written at yEnc offsets via its own bounded connection pool (one per provider, `Backup` fills, 430-failover; `nntppool/v4` is cgo-only, D2 ruling R9), PAR2 16k-hash renames, crc32_combine quick-check, `par2` exec repair only when needed, `rardecode/v2` + `sevenzip` extract, cleanup, copy into `/data/usenet/<category>/_UNPACK_<download>` then atomic rename → `Completed` (`CanMoveFiles=true`); NZBGet-style health; `missingArticles`/`encrypted`/`diskFull` failures. *As built (2026-09-24, after the first real grabs):* missing-article handling follows SABnzbd -- a connection that dies mid-batch is retried on the same server up to `max_art_tries` (3) before failing over; up to `MAX_BAD_ARTICLES` (5) missing articles are tolerated outright; past that the job is abandoned only by `check_availability_ratio` (missing non-par2 bytes against par2 bytes with the 0.2% margin of `req_completion_rate`, `usenet.hopeless`) or the operator's `abortHealthPercent`; and every job gets one retry pass over its missing articles across every server (`ArticleRetryDelay`, default NZBGet's 10 s), run before an imminent breach or at the end of the transfer. One rule SABnzbd lacks: bare content still missing articles with no par2 and no archive to verify it is held for the operator rather than published with holes. *Also as built (2026-09-24, after reading jokull/udl):* post-processing first restores the names the par2 set records (FileDesc hash16k, the MD5 of a file's first 16 KiB) and gives a bare name an extension from its magic bytes, persisting the renames in the manifest; par2 is skipped outright when every article arrived, since each pcrc32 was verified on receipt; a repair that fails while no missing article sits inside an archive volume hands the verdict to the archive's own checksums; every job runs a disk pre-flight (twice the release plus 1 GiB on the working area, once plus 1 GiB on the publish dir, failing as `diskFull`, never blocklisted); `spec.usenet.stallTimeout` fails a transfer that completes no article for that long as `stalled`; and one par2 run is bounded by 30 minutes plus a minute per GB, its process group killed on expiry (`ErrPar2Timeout`, a local fault). *As built (gap fix Y2, §4.4):* the torrent engine also fails a transfer as `stalled` or `diskFull`, and the usenet engine as `writeError` or `timeout`. Both write only the report (`status.engineFailureReason`); the controller records the verdict. Both remove a transfer once the controller's phase is `Failed` or `Blocklisted`. A resume does not re-enable upload once the goal is met.

*Built since (gap fixes Z1):* **Health action.** `UsenetSpec.healthAction` is read. `pause`, the default, holds a job whose health falls below `abortHealthPercent`, or that fails the pre-check, paused for the operator, as NZBGet's `HealthCheck=pause` does: the engine reports `status.healthPaused` with a message saying what to do, and the controller derives phase `Paused` (a failure still wins). The engine's own level-driven resume cannot undo it. The operator acknowledges it by setting `spec.paused` true and then false, which kubectl can do: that clears the pause and turns the health check off for the rest of the job, as NZBGet does once `HealthPaused` is set. Deleting or blocklisting the Download also ends it, and both flags survive a restart in the job's manifest. `delete` fails the job as `missingArticles`, which blocklists (§4.4). **Remove completed.** The torrent engine removes an imported torrent past its seed goal only when `TorrentSpec.removeCompleted` and the Download's `removeOnImport` are both true (Sonarr's "Remove Completed"; ANDed because `removeOnImport` defaults to true and cannot say "unset"); it is read on every reconcile. **Persisted seed counters.** The torrent engine's re-attach descriptor carries `seed{uploadedBytes, seedTimeSeconds, goalMet, savedAt}`, written at most once a minute per transfer, at once when the goal is first met, and never backwards. Re-attach hands it back as `AddRequest.SeedHistory`, the client adds its own counters to it, and a restored met goal disallows upload at once; the inactive-time clock restarts at re-attach, which errs towards seeding longer. **Priority.** `download.Client.SetPriority` takes a `spec.priority` change to a live transfer, level-driven from both engines: torrent moves its share of the connection budget (normal restores anacrolix's `EstablishedConnsPerTorrent`), and usenet changes the job's class at the next batch boundary and persists it in the manifest. **Engine rollout.** The engine pod template carries `download.clustarr.io/engine-config-hash`, a hash of every setting an engine reads at start -- for torrent `spec.torrent` less `seed` and `removeCompleted`, which are read live; for usenet `spec.usenet` plus `spec.categories` -- so changing `stallTimeout`, `downloadTimeout`, `listenPort` or the like rolls the engine. For usenet it also folds in a digest of each provider Secret's data (keys sorted, length-prefixed), read by name with `get` alone through the uncached API reader: grabarr's role holds no Secret list or watch, because RBAC cannot narrow those to a label, and no grabarr manager cache holds Secrets (`Cache.DisableFor`). A rotated credential therefore rolls the engine at the next reconcile, within the 5-minute recheck; a missing Secret digests as absent, so creating it rolls the engine; any other read error aborts the apply rather than restarting the engine on an apiserver blip; and no credential reaches the annotation. The usenet Deployment uses the `Recreate` strategy -- a surge pod would be a second engine under one identity, and an RWO scratch claim would stall the rollout -- and a Deployment created before this moves over once by a JSON merge patch, since SSA cannot null its defaulted `rollingUpdate` block. **Telemetry.** Each engine writes 1 Hz `DownloadProgress` into `clustarr-progress` (§5).

> *As built on the unify branch (2026-10-07, ADR-0019):* the Download controller, the blocklist
> sweeper, the engines' reapers and finalizers and `directgrab` are gone. The DownloadClient
> controller renders the engines (`agent --domain torrent-engine|usenet-engine`, ServiceAccount
> `<release>-grab-engine`, role get/list/watch only), creates each engine's durable and reads
> their transfer and engine records; the engines execute seq-fenced commands from the manager's
> downloads stage and journal what they hold. Usenet repair still execs `par2` until par2go can
> be required (ADR-0017); the native image ships none.

### 6.4 squasharr (`app/squash/`, now `app/transcode/`; as built on the unify branch: controllers in the manager, `cmd/transcode` pools and graft Jobs)

> *As built on the unify branch (2026-10-07, ADR-0016, ADR-0018):* everything below that names a
> TranscodeJob or an AudioGraft is the record of the pool design before the fold. The remediation
> loop's transcode planner (`app/transcode/transcodeplan`) plans `MediaFile.status.transcode`,
> `transcode-admission` (`app/transcode/admission`) grants pool slots and graft slots from one
> ledger, the loop dispatches v2 tasks status-first and the worker answers in
> `clustarr-transcodes` (a graft in `clustarr-grafts`); the slim TranscodeProfile reconciler
> hashes, counts and sizes the pools, and `transcode-results` is gone. The worker binary is
> `cmd/transcode` on the `native` image (`--native-image`), reading the source in-process on
> ffgo; `cmd/squasharr-worker` and the `transcoder` images below are its earlier names.

**As built by the transcode-worker-pools plan** (ADR-0009; supersedes the
per-TranscodeJob `batch/v1` Job this section described through Phase E; full
detail, including the NATS topology and the platform facts it rests on, is
`docs/superpowers/specs/2026-09-23-transcode-worker-design.md` §1-§18, cited
below by section). `--role worker` is gone: transcoding runs in a separate,
Kubernetes-credential-less binary, `cmd/squasharr-worker`, never inside the
`squasharr` process.

`transcodeprofile`: `Watches(&MediaFile{})` mapped to profiles whose selector matches labels (default when none), predicate = `status.probeHash` changed; compliance = hevc + main10 + yuv420p10le + AAC-only audio + container + `CLUSTARR_PROFILE=<name>@<hash>` tag; creates `TranscodeJob` (create-if-absent by deterministic name `<mediafile>-<hash[:8]>`). `transcodejob`'s phases are unchanged in name -- Pending → Planned (`pkg/transcode.Planner`; a Dolby Vision `reject` or a container change lands as `Skipped` with a reason) → Queued → Running → Succeeded/Failed/Skipped -- but Queued now means the job's task is published on the queue, not that a per-job Job was unsuspended, and nothing here mirrors Job conditions any more (design §8). **`Verifying` is legacy** (final fix round, kind finding D5): it stays in the enum, so an object the pre-pool controller wrote still validates, but nothing sets it under pools -- the worker verifies inside Running and reports one `finished` event -- and a reader that meets it treats it as Running.

**Dispatch.** In one pass (`MaxConcurrentReconciles` stays 1, so slot accounting and pool sizing can never disagree), admission publishes the highest-priority, oldest Planned jobs into free slots against `--slots cpu=2,nvidia=1,intel=1` and each profile's `maxConcurrent`, and sizes every pool from what it just dispatched. A pinned `Hardware` (`cpu`, `nvidia`, `intel`) never falls back. For the profile default, `hardware: auto`, the class is chosen nvidia, then intel, then cpu: a GPU class needs a GPU node of that class, a free slot counting this pass's own dispatches, no `fallbackReason` on the job, and its (profile, class) pool not marked unschedulable; a GPU pool with a pod stuck `PodScheduled=False,Unschedulable` for over 10 minutes is marked unschedulable for 30 minutes, and its Queued-but-unclaimed jobs are withdrawn and redispatched, which sends them to CPU (design §18.5). **`hardware: gpu`** (2026-10-01) is auto without the CPU overflow: the class is chosen nvidia, then intel, under the same conditions, but when a GPU class could take the job and none has a free slot the job stays Planned, `waiting for a free GPU slot (hardware: gpu)`, rather than take a cpu slot. It goes to cpu only when no GPU class is usable at all (no GPU node, every GPU pool marked unschedulable or reported unusable) or a GPU already refused it (`fallbackReason`); a remux takes a cpu slot as under auto; and a gpu job withdrawn from an unschedulable or unusable GPU pool returns to Planned with no `fallbackReason`, so it goes to the other GPU class, or waits for one. Dispatch plans for the chosen class and writes `status.plan` and `status.hardware` in the same write, and publishes `schema.TranscodeTask` (jobRef, the profile's render spec, source/output paths, root folder, `argsHash`, deadline) to `clustarr.work.transcode.task.<profileUID>.<class>.<jobUID>`, Msg-Id `<jobUID>/<status.attempts>` (design §5-§6).

**The pool.** One `batch/v1` Job per (TranscodeProfile, hardware class), `squasharr-pool-<profile>`, owned by the TranscodeProfile, running `squasharr-worker` pods from `--worker-image` (cpu, intel) or `--worker-image-cuda` (nvidia) -- the `transcoder`/`transcoder-cuda` images (design §10), never `media`/`media-cuda` -- with no ServiceAccount at all (`automountServiceAccountToken: false`). A GPU pool is **created** with `.spec.scheduling.schedulingConstraints.topology: [{key: <the class's GPU node label>}]` (default `nvidia.com/gpu.present`/`intel.feature.node.kubernetes.io/gpu`, overridable with `--gpu-node-label-nvidia`/`--gpu-node-label-intel`); that constraint and `spec.scheduling.schedulingPolicy.gang.minCount = parallelism` are each immutable once set and re-sent on every apply, and nothing else lives under `.spec.scheduling`. A pool with no dispatched work is `suspend: true` (a gang policy can never reach `parallelism: 0`); otherwise `parallelism = min(dispatched, profile.maxConcurrent, the class's remaining --slots)`, floored at 1. A mutable change (resources, nodeSelector, tolerations) drains the pool and re-templates it once idle; an immutable change (image, runtime class, the GPU constraint) drains, then deletes and recreates it. Each pool's durable pull consumer, `squasharr-transcode-<profileUID>-<class>`, is created by its workers' first `Pull` and kept while the TranscodeProfile with that UID exists, idle or not; once no profile has that UID, the five-minute sweep (below) deletes it, with its dead-letter watcher on `CLUSTARR_ADVISORIES` (`StreamAdmin.Subscriptions` lists a stream's durables, `DeleteSubscription` removes both; final-review M1, kind finding D1 -- until then nothing deleted either, so every deleted or recreated profile leaked them). It is **not** in `pkg/events.Default()` (design §5, §7). The pool's `podFailurePolicy` ignores a `DisruptionTarget` pod and the exits `WorkerExitDrained` (10) and 137 (an OOM-killed container), and fails the Job on `WorkerExitMisconfigured` (3): a pool never finishes, so its `backoffLimit` of 6 is spent over its whole life, and a Failed pool takes its healthy pods' encodes with it (final-review I1). A task that OOMs on every delivery is still bounded, by its consumer's MaxDeliver 16, then the dead letter, then Blocked. A Job's `podFailurePolicy` is immutable, so a pool created before a policy change refuses every apply; that refusal, like a refused gang `minCount`, reads as immutable drift -- an idle pool is recreated at once, a busy one drains first (`pool.IsRecreateOnly`).

**Finding a pool, and holding one.** A pool is found by the name its profile's UID and class derive (`pool.Name`), never by reading its labels back -- the profile label is only label-safe display, not identity (ruling R19) -- and by its controller owner reference, which must name this exact TranscodeProfile. Admission holds a `Planned` job, with a message saying why, for a pool that is: draining (its template has drifted and its pods may still be running the old one); `Failed` and inside its recreation backoff (1m, doubling on each failure that follows the last wait closely, capped at 30m, ruling R20); or whose name is taken by a Job owned by something else, which only an operator's edit of `ownerReferences` produces, since the name already hashes the profile's UID (ruling R22 -- squasharr neither adopts nor deletes a Job it does not own; deleting it by hand lets the pool be recreated). A held job's already-dispatched tasks stay queued; a drain lasts as long as the pool's slowest dispatched job (`app/squash/controller/transcodejob/pools.go`'s `holding`).

**The lease protocol and withdrawal.** A worker claims a task with a compare-and-swap create in `clustarr-transcode-leases` (bucket TTL 90s, server-expired, so worker clock skew cannot matter), renews it while it encodes, and stops itself at least 30s before the lease could expire. Immediately before the swap it re-asserts the lease once more with a revision-checked update rather than trusting the last periodic renewal, which can be stale by nearly the renewal interval (final-review I2c): a failure aborts without swapping, removes this attempt's own part file, and settles exactly as a renewal-time fence or cancel would -- otherwise a withdrawn attempt (it learns of cancellation only at its next renewal) or a second worker that already took the lease could still see its output swapped into the library. Withdrawing a job that stays (suspend, reroute, an orphan) writes a `cancelled` marker first, scoped to that attempt and earlier ones only, so a job withdrawn and re-dispatched inside the lease TTL is never cancelled by its own predecessor's marker; it then purges the still-queued task from the work stream by `clustarr.work.transcode.task.*.<class>.<jobUID>` -- the profile token is wildcarded (ruling R23), so withdrawal needs no TranscodeProfile and still works once the profile is gone. **Deleting** a job withdraws every attempt instead (final-review M6): its marker names attempt `MaxInt32` -- a job recreated under the name has a new UID, so a new lease key -- and it purges `clustarr.work.transcode.task.*.*.<jobUID>` whatever `status.hardware` says, because a dispatch whose `Queued` write was lost has published `attempts+1`, possibly under a class `status.hardware` never recorded, and that task would otherwise replace an attempt-scoped marker at its claim and run for a job that is gone. A five-minute backstop sweep purges any task subject left with no live TranscodeJob behind it at all (a delete that raced a NATS outage, or a lost `Queued` write); the stream is DiscardNew with no MaxAge, so an unswept leak would otherwise only grow toward its cap. The same sweep deletes the pool durables of every TranscodeProfile that no longer exists (above), comparing each durable against the names built from the existing profiles' UIDs and the pool classes, never parsing a UID back out, and never touching `squasharr-transcode-results` (design §8; `app/squash/controller/transcodejob/withdraw.go`).

**Orphans (final-review C1).** A TranscodeJob carries no owner reference to its profile, but its pools do, so deleting a profile -- or deleting and recreating it under the same name, which gives it a new UID and new pools -- leaves its `Queued` and `Running` jobs dispatched to pools that are gone, on a subject nothing pulls. A dispatched job is orphaned when its profile is gone or its `status.jobRef` is not `pool.Name` of the current profile for its `status.hardware` (every dispatch and adoption records exactly that name). Its reconcile withdraws it (the attempt-scoped withdrawal above) and then fails it `ProfileDeleted` -- `Failed=True`, **not** Blocked, so recreating the profile and deleting the job retries it -- when the profile is gone, or returns it to Planned (`JobCreated=False`, reason `Orphaned`) when the profile exists again, so its next dispatch is a new attempt to the current profile's pool. Admission does not wait for that reconcile: an orphan takes no slot of its class and counts toward no pool, so a recreated profile's pool never runs idle for a task it will never see (`app/squash/controller/transcodejob/controller.go`'s `recoverOrphan`, `dispatch.go`'s `orphaned`).

**Results and the one CAS status writer.** The worker publishes `transcode.StatusEvent.v1` (`claimed`, `progress` at most every 10s, `finished`, each carrying its `class`) to `clustarr.work.transcode.result.<jobUID>`, acking its task only once JetStream has durably stored `finished`. squasharr's static `squasharr-transcode-results` consumer (AckWait 30s, MaxDeliver 10, BackOff 5s/30s/2m, MaxAckPending 1) is the only other writer of `TranscodeJob.status` besides the reconciler, and both go through one function: read the object fresh through the uncached reader, change a copy of its status, apply it with the read `resourceVersion` as a precondition. A write that races the other path fails Conflict and is redone from a fresh read -- never silently rolled back. `claimed`/`progress` move a job to Running and set `workerPod`/`startedAt`/`progress`; an event whose `attempt` matches neither `status.attempts` nor an adoptable one (next), or that reaches a terminal job, is acked and changes nothing (design §18.1-§18.2).

**Adoption (ruling R16).** An event for `status.attempts+1` on a `Planned` job is proof a task was published and dispatch's own `Queued` write was lost: the consumer adopts it in the same CAS write, marking the job `Queued` for that attempt and applying the event itself, rather than dropping the worker's report and leaving a dispatched job with no recorded task behind it. A `claimed`/`progress` event for the job's current attempt whose `class` differs from `status.hardware` corrects `status.hardware` and `status.jobRef` in that write too -- the case where a re-dispatch to another class was absorbed as a duplicate of the attempt's first publish, and the task ran where the worker actually took it from (`app/squash/controller/transcodejob/results.go`). Adoption is also routine without any lost write: an idle pool pod claims within milliseconds of the publish, so its `claimed` can land before dispatch's own `Queued` write. When dispatch then finds the job already dispatched at its attempt and class, it records the re-plan it published (a GPU plan admission chose, or a cpu one after a fallback) -- `status.plan` and the Planned condition, nothing else -- instead of dropping it, so they, and every later history event's `encoder`, name the plan the task carries. The adopting write's own `queued` and `started` history events were published before that and name the earlier plan.

**The next-step table** (keyed on `finished.outcome`/`reason`, design §18.3): succeeded/skipped → Succeeded/Skipped; cancelled → nothing (withdrawal already acted); a GPU-only reason (`GPUUnavailable`, `GPUEncodeFailed`) on an `auto` job → `status.fallbackReason` set, back to Planned, the next dispatch is CPU; `Retriable`, or a GPU reason on a pinned-GPU job → Planned with `status.nextAttemptAt` at 1m/5m/15m/30m for up to 5 attempts, then blocked `RetriesExhausted`; `SourceChanged` → Failed, **not** blocked (the TranscodeProfile controller deletes and recreates a job whose `spec.sourceProbeHash` no longer matches its MediaFile's current probe hash); `InvalidSource`, `VerifyFailed`, `DeadlineExceeded`, or a dead-lettered task → blocked. **Blocked is not a new phase:** it is `phase: Failed` plus a `Blocked=True` condition (seven condition types now, `MaxItems=8`) carrying the reason and message; the job's fixed name stops the profile controller creating it again, so the supported retry is `kubectl delete transcodejob` (design §18.4).

**The worker and its two images.** `cmd/squasharr-worker` never exits 0: `WorkerExitRetriable=2` (NATS unreachable, ffmpeg missing -- retried), `WorkerExitMisconfigured=3` (bad or missing environment; the pool's `podFailurePolicy` fails the Job on it), `WorkerExitDrained=10` (SIGTERM mid-task; `podFailurePolicy` ignores it, so scaling a pool down never fails the Job); an OOM-killed worker (exit 137) is ignored too (final-review I1, above). `Serve`'s own pull -- the one call every idle worker makes against its pool's durable consumer, including its very first, at startup -- retries a transient error (a JetStream consumer-leader move, a 503 during a node restart) with backoff up to 30s, giving up and exiting only once the failure has persisted for five minutes with no successful pull in between (final-review I1, R29 fix 1/2), so a brief leader election does not spend the pool Job's `backoffLimit` and kill every other healthy encode sharing it. It probes (reuse MediaFile info + its own ffprobe for DOVI/frame side data), runs `ffmpeg -progress pipe:1 -stats_period 1 -nostats -loglevel error` with `pools=<cpu limit>`, writes `<stem>.part-<uid8>-<attempt>.mkv` -- unique per job and attempt (final-review I2a), so a withdrawn attempt's cleanup or an old- and new-hash job for the same file can never collide on, or delete, a different attempt's in-progress file -- verifies (`-count_packets` equality, ±1 frame video / ±100 ms audio, optional full decode / libvmaf), tags `CLUSTARR_PROFILE`, and atomically renames the output over the source path (source → recycle bin), or to a new name per R-11 (§4.5) -- all unchanged from Phase E (design §9) except that it reads its `TranscodeTask` off NATS instead of the apiserver, and holds no Kubernetes credentials at all: no ServiceAccount token, no RBAC. The `transcoder`/`transcoder-cuda` images (`images/Dockerfile.transcoder`, design §10) are the only ones that ever run an encode, and the only ones carrying the Intel QSV/VAAPI and NVIDIA runtimes; `media`'s ffmpeg is the same BtbN build and links libx265 too, but nothing in the project asks it to encode -- it only probes and, for captionarr's embedded provider, extracts. A TranscodeProfile skips a MediaFile whose Movie or Episode is gone (an ImportList `removeAndKeep`); the TranscodeJob controller emits Kubernetes Events and publishes job events (§5). Transcoding replaces the library hardlink only; a seeding copy in `/data/torrents` is untouched. (Amended 2026-10-01, ADR-0015: there is no CUDA image; every pool, nvidia's included, runs `transcoder`, the NVIDIA container runtime injecting the driver's libraries, and `transcoder-cuda` and `--worker-image-cuda` are removed.)

`TranscodeJob.status` has exactly one writer, `k8s.ManagerSquasharr`; the `squasharr-worker` ServiceAccount and its RBAC role are gone, and so is the KEDA transcode example (`config/keda`, §12 below).

**Upgrade note.** A TranscodeJob left `Queued` or `Running` by the pre-pool controller (the `batch/v1`-per-TranscodeJob design this section described through Phase E) carries a stale `squasharr-worker` `managedFields` entry from the field manager that no longer exists. Its `status.jobRef` names its own `batch/v1` Job, not a pool, so since the final fix round the orphan rule (above) withdraws it and returns it to Planned, and it is dispatched to its pool as a new attempt; until then nothing ever advanced it and it counted toward `maxConcurrent`. Deleting it is still the way to drop the stale entry; the TranscodeProfile controller recreates it under the new design. Pre-alpha, no deployed users, so no migration path was built (Task 10, parked deviation 6).

*Built since (gap fixes Z5; the NATS dependency below is superseded by the transcode-worker-pools plan).* **Telemetry.** The worker writes `schema.TranscodeProgress` into `clustarr-progress` under `transcode.<uid>` (§5), at most once a second and only when a new sample arrived, one Put in flight with a 2 s timeout, a failed Put dropped and logged once, so telemetry can never fail or slow an encode. `NATS_URL` is no longer optional the way Phase E's ruling R6 ("the worker needs no bus") had it: the transcode-worker-pools worker has no Kubernetes access at all, so every pool pod carries `NATS_URL` to receive its task in the first place, not only to report progress. `status.progress` remains what the UI reads. **CPU default.** A profile with no CPU limit gets a literal `CLUSTARR_CPU_LIMIT` on the pool pod -- the CPU request rounded up, else 8 -- and the planner uses the same number, so `status.plan`'s `pools=` is the worker's argv. **Stream cap.** `transcode.Plan` rejects, as its first check, a source with 64 or more audio or subtitle streams (`transcode.MaxStreamsPerKind`, the stored summary's cap), with one reason whichever path plans it, so the controller and the worker always decide alike. **Already transcoded.** The planner and the TranscodeProfile controller share one check, `worker.HasProfileTag`: a match in either `status.transcode.profileTag` or the probe's `status.mediaInfo.transcodeProfile` counts, so a kept source whose own probe tag differs is not planned again.

### 6.5 captionarr (`app/caption/`; as built on the unify branch: controllers in the manager, agent domain `caption`)
`subtitleprofile` watches MediaFiles (video kinds) → ensures one `SubtitleRequest` per file. `subtitlerequest`: replan when `status.profileGeneration`/`status.probeHash` stale: existing = embedded text streams (skip bitmap per profile and commentary) + sidecars parsed right-to-left -- **except** (gap fix X11b) that with `embedded.extract` on and an enabled `embedded` SubtitleProvider the worker would use (honouring `spec.providers` and `spec.languages`), an extractable text track is *wanted* instead, so the embedded provider extracts it to a sidecar; with no such provider the track still counts as existing, or every library without one would download remote subtitles for tracks it already has; wanted = Bazarr planner; for items `nextSearchAt ≤ now` publish fetch task (Msg-Id `<uid>/<langKey>/<probeHash>/<attempt>`, or `/force-<generation>` for a forced search, §5), state `searching`; adaptive gate (`initial+3w > now` full cadence, else `latest+1w ≤ now`), 12h upgrade pass (`score < outOf−3`, `minScore=score+1`). `subtitleprovider` mirrors KV throttle/quota into status. **Workers:** load MediaFile + owner metadata (ids, title, year, season/episode), verify path/size/mtime == probeHash (else `Retry(5m)`), moviehash if ≥128 KiB, local tier first (an extractable embedded track is written without asking any remote provider), then **Bazarr's pooling** (R-4, gap fix X11b): search every eligible SubtitleProvider object -- two accounts of one type are both searched -- skipping throttled ones, rank all candidates together (score, score without hash, provider priority, downloads, id); each provider is a gateway-less in-process client with a **shared KV token bucket** (`clustarr-provider-throttle` holds JWT + `remaining/reset`) so N workers never exceed 5 req/s, and which also holds OpenSubtitles.com's shared JWT (`throttle.SetAuth`: one login for every replica, a 401 re-logs in once; episodes are searched by `parent_imdb`/`parent_tmdb`, gap fix X11a); score with Bazarr weights; filter must/mustNot; download only the pool's best, falling through on failure (a provider-level download error benches that provider for the rest of the pool and in the shared throttle); post-process (BOM → language encodings → chardet → UTF-8; mods via regexp2; go-astisub → SRT unless originalFormat); write `<stem>.<lang>[.forced|.sdh].srt` via temp+rename with the file mode of the deepest RootFolder containing the video (`spec.permissions.fileMode`, falling back to 0664); SSA `items[langKey]`; publish `subtitle.downloaded`. Errors map to Bazarr durations (TooManyRequests 1h [OS.com 1m], DownloadLimitExceeded 3h [OS.com 6h], ServiceUnavailable 20m, APIThrottled 10m, Parse 6h, Timeout 1h, Auth/Config 12h) + 5-errors-in-120s.

> *As built on the unify branch (2026-10-07, ADR-0016, ADR-0019):* the `subtitleprofile` and
> `subtitlerequest` controllers above are replaced by the remediation loop's subtitles planner
> (`app/caption/subtitleplan`) and a slim SubtitleProfile reconciler that the loop signals and
> that never watches MediaFile; the fetch worker runs in the caption agent, extracts embedded
> text subtitles in-process (`embedded/native`, ADR-0017) and answers in `clustarr-subtitles`.

## 7. Shared packages (`pkg/`)

```go
// pkg/events
type Envelope struct { ID, Type, Schema, Source, Key string; Time time.Time; Headers map[string]string; Data []byte }
type Message interface { Envelope() *Envelope; Subject() string; Attempt() uint64; Ack(ctx) error; Nak(ctx, delay time.Duration) error; Term(ctx, reason string) error; Heartbeat(ctx) error }
type Handler func(ctx context.Context, m Message) error
func Retry(after time.Duration, err error) error; func Discard(reason string, err error) error
type PublishOption func(*publishOpts) // WithMsgID, WithScheduleAt(t), WithExpectStream(s)
type Publisher interface { Publish(ctx, subject string, e *Envelope, opts ...PublishOption) (Receipt, error) } // Receipt{Stream string; Seq uint64; Duplicate bool}; ErrQueueFull on DiscardNew
type Subscription struct { Stream, Durable string; Filters []string; AckWait time.Duration; MaxDeliver int; Backoff []time.Duration; MaxInFlight int; Heartbeat time.Duration }
type Subscriber interface { Subscribe(ctx, Subscription, Handler) (Stop func(), err error) }
type Requester interface { Request(ctx, subject string, in, out any) error; Serve(subject, queue string, h func(ctx, []byte) ([]byte, error)) error }
type KV interface { Get(ctx, key) (Entry, error); Create(ctx, key, val []byte, opts ...KVOption) (uint64, error); Update(ctx, key, val []byte, rev uint64) (uint64, error); Put(ctx, key, val) (uint64, error); Delete(ctx, key) error; Watch(ctx, pattern string) (<-chan Entry, error) }
type Bus interface { Publisher; Subscriber; Requester; KV(bucket string) KV; Ensure(ctx, Topology) error; Close() error }
// natsbus.New(nc *nats.Conn, opts) Bus; membus.New(clock clockwork.Clock) Bus; contracttest.Run(t, func() Bus)
// k8sbridge: STRUCK (gap fix X13). Neither Source nor PublishFromReconcile was built and nothing wants them: reconcilers
// publish through Bus.Publish with the events.MsgID*/Work*Subject helpers, and a queue worker is a k8s.EveryReplica runnable.

// pkg/quality
type Definition struct { Quality common.Quality; Name string; Aliases []string; Weight int; MinMBPerMin, PrefMBPerMin, MaxMBPerMin float64 }
func Lookup(kind, name string) (Definition, bool)               // accepts Radarr and Sonarr names
type Profile struct { Tiers [][]Definition; CutoffIndex int; UpgradeAllowed bool; MinFormatScore, CutoffFormatScore, MinUpgradeFormatScore int; Scores map[string]int; Language string; ProperPolicy string; Sizes map[string]SizeLimit; Hash string }
func FromCRD(p *catalogv1alpha1.QualityProfile, cat *catalogue.Catalogue) (Profile, []error)
func (p Profile) Index(q common.Quality) (idx int, ok bool)
func SizeLimits(p Profile, q common.Quality, runtimeMin int) (min, max int64)
// pkg/quality/catalogue (generated by hack/gen-catalogue from test/data/trash)
type CondKind string // ReleaseTitle ReleaseGroup Source Resolution Modifier Language IndexerFlag ReleaseType (Edition Size Year = no-op)
type Condition struct { Kind CondKind; Name string; Negate, Required bool; Pattern *regexp2.Regexp; Source common.Source; Resolution int32; Modifier common.Modifier; Language string; ExceptLanguage bool; Flag string; ReleaseType common.ReleaseType }
type Format struct { Slug, Name string; TrashIDs map[string]string; Scores map[string]int /* default anime-radarr anime-sonarr */; Group string; Conditions []Condition }
type Catalogue struct { Version string; Formats map[string]*Format; Conflicts [][2]string }
type ItemContext struct { OriginalLanguage string; IndexerFlags []string; ReleaseType common.ReleaseType; ReleaseTitle, Filename string } // gap fix X3: ReleaseTitle conditions read ReleaseTitle || Filename (Radarr ReleaseTitleSpecification), never the parsed item title
func (c *Catalogue) Match(r *release.ParsedRelease, ic ItemContext) []string // exact *arr group semantics
func (c *Catalogue) Score(p *Profile, r *release.ParsedRelease, ic ItemContext) (score int, matched []string)

// pkg/release
type ParsedRelease struct { Title string; Titles []string; Year int; Quality common.Quality; Revision common.Revision; Languages []string; Group, Hash, Edition string; Seasons, Episodes, Absolute []int; AirDate *time.Time; FullSeason, Partial, MultiSeason, Special bool; ReleaseType common.ReleaseType; Music *MusicInfo; Book *BookInfo; Comic *ComicInfo; Hints Hints /* Codec, HDR, Audio, Channels, Streaming, Container []string */; IDs map[string]string }
type Options struct { Kind common.MediaKind; SeriesType string }
func Parse(title string, o Options) (*ParsedRelease, error); func ParsePath(path string, o Options) (*ParsedRelease, error)
func ClassifyKind(title string) common.MediaKind
func MatchTitle(p *ParsedRelease, cands []TitleCandidate) (best int, score float64) // fuzzysearch + year
func TitleNorm(s string) string // gap fix X2: the relindex/blocklist normaliser, letters and digits in every script; CleanTitle stays ASCII
func (p *ParsedRelease) LanguagesFor(original string) []string // gap fix X2: an untagged release takes the item's original language (Radarr AggregateLanguages)

// pkg/decision
type Target struct { Kind common.MediaKind; Key string; Monitored, Available bool; RuntimeMinutes int; EpisodeRuntimes []int; OriginalLanguage string; Current *Current; Queue []Queued; Blocklist func(infohash, title string) bool; Identity Identity } // FreeBytes STRUCK (gap fix X13): deliberately not a decision input -- free space is judged at import against RootFolder.minFreeBytes (§8.4) and by DiskSpaceOK; the Go field was pruned in gap fixes Z6
type Identity struct { Titles []string; Year, SecondaryYear int; IDs map[string]string; Season int; Episodes, Absolute []int; AirDate *time.Time; SceneMappings []SceneMapping; IDQueryIndexers map[string]bool; SingleEpisodeSearch bool; Creators []string; Issue string } // checked first: WrongItem/UnknownItem/FullSeason (Phase G, gap fixes X3/X4b)
type Current struct { Quality common.Quality; Revision common.Revision; FormatScore int; Formats []string }
type Options struct { UserInvoked bool; ProtocolsEnabled map[string]bool; IndexerPriority map[string]int; PreferredProtocol string }
type Decision struct { Release common.ReleaseInfo; Parsed *release.ParsedRelease; Approved, TemporarilyRejected bool; Rejections []common.Rejection; Score int; Matched []string; Rank RankKey }
func Evaluate(ctx, t Target, p quality.Profile, cat *catalogue.Catalogue, rels []common.ReleaseInfo, o Options) []Decision
func Rank(ds []Decision, o Options) []Decision // quality idx+revision → CF score → protocol pref → episode count → indexer priority → flags → seeders/age → |size−preferred|
// Upgradable: STRUCK (gap fix X13). The UpgradableSpecification table is quality.Profile.UpgradeDecision, which Evaluate calls.

// pkg/download
type Status string // Queued Paused Downloading Completed Failed Warning
type Item struct { ID string; Status Status; Stage, FailureReason string; Progress float64; TotalBytes, RemainingBytes, UploadedBytes, DownloadedBytes int64; DownRate, UpRate int64; ETA *time.Duration; Ratio float64; SeedTime time.Duration; Seeders, Peers int; Health *int; OutputPath, ContentRoot string; Files []File; CanMoveFiles, CanBeRemoved, IsEncrypted bool; Message string }
// AddRequest carries WantFile (a per-file predicate applied once the file list is known; a selection matching nothing downloads all) and AddedAt; Item carries AddedAt (gap fix X9)
type Client interface { Info(ctx) (Info, error); Add(ctx, AddRequest) (string, error); Get(ctx, id string) (Item, error); List(ctx) ([]Item, error); Pause(ctx, id) error; Resume(ctx, id) error; SetSeedCriteria(ctx, id, common.SeedCriteria) error; MarkImported(ctx, id) error; Remove(ctx, id string, deleteData bool) error; Close() error }
func ApplyStatus(item Item) *downloadac.DownloadStatusApplyConfiguration // grabarr-engine fields only

// pkg/mediainfo
func Probe(ctx, path string) (*common.MediaInfo, *Raw, error) // 2 ffprobe calls; Raw keeps DOVI record + MDCV/CLL
func ClassifyHDR(raw *Raw) common.HdrFormat; func ProbeHash(path string, size int64, mtime time.Time) string; func MovieHash(path string) (string, error)

// pkg/transcode
type Plan struct { Mode string; SkipReason string; Encoder string; Input, Output string; VideoArgs, Filters, Maps []string; Audio []AudioPlan; Subtitles []int; Attachments bool; HDR HDRParams; Verify VerifySpec }
type Planner struct { Profile transcodev1alpha1.TranscodeProfileSpec }
func (p Planner) Plan(mi *common.MediaInfo, raw *mediainfo.Raw, hw string) (Plan, error)
type Runner struct { FFmpeg string }; func (r Runner) Run(ctx, Plan, progress func(Progress)) error
type Verifier struct { FFprobe, FFmpeg string }; func (v Verifier) Verify(ctx, src, out string, spec VerifySpec) (Report, error)
func X265Params(p Plan, cpuLimit int) string // golden-tested
func ProfileHash(spec transcodev1alpha1.TranscodeProfileSpec) string

// pkg/subtitles
type LangKey string // "en" "en:forced" "en:hi"
func Plan(profile subtitlev1alpha1.SubtitleProfileSpec, audioLangs []string, existing []Existing) (wanted []LangKey, cutoffMet bool)
type Query struct { Kind common.MediaKind; Title string; Year int; IDs map[string]string; Season, Episode int; Hash string; SizeBytes int64; Release *release.ParsedRelease; Languages []LangKey }
type Candidate struct { Provider, ID, Language string; HI, Forced bool; ReleaseInfo string; Matches map[string]bool; Score, ScoreWithoutHash int }
type Provider interface { Name() string; Search(ctx, Query) ([]Candidate, error); Download(ctx, Candidate) ([]byte, string, error); HIVerifiable() bool }
type ProviderError struct { Kind string; RetryAfter time.Duration } // TooManyRequests DownloadLimit ServiceUnavailable APIThrottled Parse Timeout Auth Config
func Score(kind common.MediaKind, matches map[string]bool) (score, without int); var MaxScore = map[common.MediaKind]int{"episode": 360, "movie": 180}
func PostProcess(raw []byte, lang string, mods []string, toSRT bool) ([]byte, error)
func SidecarName(videoPath string, key LangKey, hiExt string) string; func ParseSidecar(videoStem, name string) (LangKey, bool)
func ThrottleFor(provider string, err error) (reason string, d time.Duration)

// pkg/metadata
type ExternalIDs map[string]string; func (e ExternalIDs) Merge(o ExternalIDs) ExternalIDs
type MovieProvider interface { Movie(ctx, tmdbID string, region string) (*Movie, error); FindMovie(ctx, ExternalIDs) (*Movie, error); SearchMovies(ctx, q string, year int) ([]MovieHit, error) }
type SeriesProvider interface { Series(ctx, tvdbID string) (*Series, error); Episodes(ctx, tvdbID, order string) ([]Episode, error); Updates(ctx, since time.Time) ([]string, error) }
// 2026-09-23: the TVDB client asks /series/{id}/extended?meta=translations and takes the primary "eng" name and overview as Series.Title and Overview -- the record's own name is the original-language one, which had 147 series reading 유부녀 킬러 or Machos Alfa -- and keeps that original name as the first AlternateTitle so identity matching still recognises it. Episodes likewise: Episodes walks the translated list, /series/{id}/episodes/{order}/eng (same paging; TheTVDB substitutes its own "Episode N" placeholder where it has no English name, which stands), and fills a null name from the untranslated list by episode id, walked once and only then. English is fixed (tvdb.titleLanguage); a per-provider language setting is a separate change. TMDB already asks for en-US.
type ArtistProvider, BookProvider, AudiobookProvider, ComicProvider, ArtworkProvider, IDResolver interface{ /* per note */ }
type Registry struct{ /* providers by kind+priority, first-wins merge */ }; func (r *Registry) Lookup(ctx, kind common.MediaKind, ids ExternalIDs) (any, error)
type Cache interface { Get(ctx, key string, out any) (bool, error); Set(ctx, key string, v any, ttl time.Duration) error }
func RefreshTTL(kind common.MediaKind, state string, lastRefreshed time.Time) time.Duration // ported *arr heuristics

// pkg/naming
type Engine struct { Dialect string; Colon string; MultiEpisode string; Overrides map[string]string }
func (e Engine) Render(template string, ctx Context) (string, error) // {Movie CleanTitle} {season:00} {absolute:000} {[Quality Full]} {-Release Group} {MediaInfo VideoDynamicRangeType} ...
func (e Engine) MovieFolder/MovieFile/SeriesFolder/SeasonFolder/EpisodeFile/TrackFile/BookFile/AudiobookFile/IssueFile(ctx Context) (string, error)

// pkg/fsops
func HardlinkOrCopy(src, dst string) (linked bool, err error); func MoveAtomic(src, dst string) error; func AtomicWrite(path string, r io.Reader, mode os.FileMode) error
func Recycle(root, path string) (string, error); func FreeBytes(path string) (int64, error); func IsPart/IsSample/IsExtra(...) bool
// gap fixes X7a: Classifier.Walk takes an UnreadableFunc and carries on past one unreadable entry; SweepRecycleBin empties day folders past retention; IsSample needs a sample marker, not the word; IsPart covers a transcode's <stem>.part.<ext>

// pkg/k8s
func PatchStatus(ctx, c client.Client, obj client.Object, apply any, manager string) error // SSA, force=true, subresource status
func SetCondition(conds *[]metav1.Condition, t string, s metav1.ConditionStatus, reason, msg string, gen int64)
func EnsureFinalizer(ctx, c, obj, name) (added bool, err error) // caller must not return early after add
func TTL(finishedAt *metav1.Time, ttl time.Duration) (expired bool, requeue ctrl.Result)
func MapRef(kind schema.GroupVersionKind, field string) handler.MapFunc; func ProbeHashChanged() predicate.Predicate; func GenerationOrFinalizer() predicate.Predicate
func MarkDeadLettered(obj client.Object, conds *[]metav1.Condition) bool; func DeadLetteredAnnotationChanged() predicate.Predicate // gap fix X1, §5
type EveryReplica func(ctx) error // a manager.Runnable with NeedLeaderElection false: every queue worker runs on every replica
```
Also: `pkg/cardigann` (Definition, Load, Validate, Engine{Caps, Login, Search, Download}, 25 filters, .NET→Go date translator, GetBytes), `pkg/torznab` (Query, Caps, Item, Client, WriteCaps/WriteResults/WriteError, codes 100–910/410/429), `pkg/newznab` (category table, `Expand`, `Parent`, `Custom(trackerID)`, `ByKind`: movie 2000*, tv 5000*, anime 5070, music 3000*, audiobook 3030, book 7020, comic/manga 7030), `pkg/importlist` (List, Item, DeviceAuth, Dedupe tmdb→imdb→tvdb→title+year, ApplySyncLevel), `pkg/ratelimit` (per-provider limiter table + KV token bucket). Added by the gap fixes: `cardigann.LoadBundle(fs.FS)` (a definition directory or the embedded corpus, §4.3); `pkg/metadata/scenemap` (TheXEM scene-to-TVDB rows behind a cache, Sonarr's XemProxy/XemService, fed into `decision.Identity.SceneMappings`); `pkg/metadata` `ReadBody`/`DecodeJSON`/`CappedTransport` and `ErrResponseTooLarge`, the one body cap every metadata client reads through; `pkg/subtitles.Registry`, with no production caller since pooling (§6.5), was pruned in gap fixes Z6.

## 8. Data flows

**8.1 Want.** Movie created (user/GitOps/ImportList). Movie reconciler: finalizer (no early return) → apply `addOptions` once (`status.addOptionsApplied`) → if metadata missing/stale per `RefreshTTL` publish `work.catalogarr.metadata.normal.<mediaKey>` (Msg-Id `<uid>:<refreshEpoch>:metadata`), `MetadataReady=False`; gateway patches `status.metadata` (SSA `catalogarr-metadata`, only `status.metadata`) → reconcile computes `Available` with Radarr `IsAvailable(minimumAvailability, delay)`, `Path` via `pkg/naming`; `Phase=Unavailable` + `RequeueAfter(availableAt)` or `Wanted`. Series additionally creates/owns Episodes from `/series/{id}/episodes/{order}` (absolute for anime) and applies the monitor mode once. Publish failure with `ErrQueueFull` → condition `QueueFull=True`, requeue 1m.

**8.2 Search → decide → delay → grab.** Trigger: `searchOnAdd`, Available transition, annotation `catalog.clustarr.io/search=now`, wanted cron, redownload, or a `Search` CR. Controller publishes `work.catalogarr.search.<tier>.<mediaKey>` (high = interactive, normal = add/redownload, low = cron). Search worker: snapshot item + profile + current MediaFile + Downloads (queue + blocklist informers) → `rpc.indexarr.search` (ids tmdb/imdb or tvdb+season+ep/absolute; categories by kind; deadline 45 s) → `decision.Evaluate` (protocol enabled, availability unless `UserInvoked`, size MB/min×runtime with 110/45-min fallbacks and summed episode runtimes for packs, quality in profile, MinFormatScore, language, sample, blocklist, already imported by hash/name, queue higher/equal preference, the UpgradableSpecification table via `quality.Profile.UpgradeDecision`) → `Rank`. The identity check runs first (§7 `decision.Identity`): ids, then title and year (a movie's `secondaryYear` or ±1, R-7), season/episode read through the series' TheXEM table, and the non-video rules of §9 -- `WrongItem`, `UnknownItem`, and `FullSeason` for a season pack on an automatic single-episode search (R-3). Search CR: write ≤200 results, `Completed`. Automatic: best approved → **DelayProfile** resolution (item ref → tag match → lowest order): if `delay(protocol) > 0` and no bypass (`BypassIfHighestQuality` and quality index == top tier; or `BypassIfAboveFormatScore` and score ≥ min): CAS keep-best into `clustarr-pending grab.<mediaKey>`, publish `work.catalogarr.grab.normal.<mediaKey>` with `WithScheduleAt(firstSeen+delay)` (Msg-Id `<mediaKey>:<firstSeen>`), set `PendingGrab`, `Phase=Delayed`; else grab now. **Grab (worker or scheduled consumer):** take lease `Create("grab.<mediaKey>" → downloadName)` for every key (episodes of a pack; all-or-nothing, release taken ones on failure); on exists → ack and stop; re-read item `status.activeDownloadRef` under optimistic lock; create `Download{name <target>-<sha1(guid)[:10]>, source (indexerDownload when the indexer is authenticated), release, target, qualityProfileRef, seedCriteria from Indexer, grabbedBy}` with ownerRef; set `activeDownloadRef`; publish `release.grabbed`. Search-CR grabs: user sets `spec.grab=[guid]`; controller creates Downloads (`Override` required for Permanent rejections), fills `status.grabbed`.

**The grab as built (gap fixes X4a, X4b, X15; ruling R-5).** Four clauses above changed. (1) *Leases:* an existing lease is not always a stop -- the grab path re-enters one held under its own Download name, so a redelivered grab finishes and publishes `release.grabbed`, and reclaims one whose holder Download is terminal, being deleted or missing for more than 10 minutes, by a revision-checked `Update` (§5 KV); before this every item could be grabbed exactly once. (2) *Double-grab guard:* the grab does not read `activeDownloadRef`; it lists the target's Downloads live through an uncached reader (`grab.Deps.Reader`, the manager's APIReader) and refuses another non-terminal Download covering the item, or a same-named one another path already applied. (3) *Source:* one pure resolver, `app/catalog/worker/grab/downloads.ResolveSource`, used by this path and the Search-CR grab alike: a magnet first, else `indexerDownload` whenever the release names an Indexer and a GUID (authenticated or not, so proxy routing and grab accounting stay in the path), else a direct URL only when no Indexer stands behind the release; `expectedInfoHash` is normalised to lower-case hex. The two paths used to build different sources for the same deterministic name, and the CEL "source is immutable" rule then stranded the item in `Delayed`. (4) *`activeDownloadRef`:* never set here -- the item's reconciler derives it (R-5, §2). Every status write of this path (`pendingGrab`, `lastSearchedAt`, `searchAttempts`) is a read-mutate-declare with the read's resourceVersion and a retry on Conflict, so a concurrent grab on another replica is never rolled back. The path grabs every grabbable kind: Movie, Episode, Album, Book, Audiobook and Issue (Album and Book inherit the Artist's or Author's profile and delay profile, Issue the Comic's); an approved release it cannot grab is logged, never silently dropped. A season pack approved on the RSS path narrows `spec.target.keys` to the episodes the decision wants (no file, or a file the release upgrades), so torrent file selection (§4.4) downloads only those.

*As built on the unify branch (2026-10-07, ADR-0019; Wave S):* the search worker answers in
`clustarr-searches` and decides nothing; the item key's search stage plans searches (due,
`IndexOnly`, the donor cap, a namespace's live-search pace) and its grab stage applies the
decision engine, the delay profile and the keep-best pending grab (`status.pendingGrab`) to the
candidates, writing a grab entry; leases and the pending KV are gone, because one reconcile per
owner serialises grabs. A Series plans one season search at a time (`Series.status.seasonSearch`).

**8.3 Download.** As §6.3. `grabarr` records the grab against `clustarr-indexer-limits` via `evt.catalog.release.grabbed` consumed by indexarr. `Failed` → `Blocklisted` (label + `blocklistedUntil`), `evt.download.failed`; catalogarr importer watch clears `activeDownloadRef`, deletes the lease, publishes a `redownload` search.

*As built (gap fixes Y2, Y3):* grabarr publishes `evt.download.download.failed` once per failure, blocklisted or not. For a release fault it labels the Download blocklisted and records `blocklistedUntil` in the same reconcile. The label goes on before `failed` is published, so the search that event triggers already finds the release blocklisted. §4.4 has the ruling: `diskFull` and `writeError` are local faults and are not blocklisted. The item's reconciler stops naming the Download in `activeDownloadRef`, because a Failed or Blocklisted Download is terminal (R-5). No redownload code writes `activeDownloadRef`. The "importer watch" is catalogarr's `catalogarr-redownload` worker, which runs on every replica and is a durable on `failed` and `blocklisted` (§5). For each Download it:
- frees the lease (`grab.FreeLeases`, revision-checked, §5 KV);
- publishes no search for a local fault. Radarr never raises `DownloadFailedEvent` for SABnzbd's "write error or disk is full" or for qBittorrent's error state, so it neither blocklists nor redownloads them; here the wanted sweep takes the item on its next pass;
- publishes no search for a failure older than 24h (`MaxEventAge`), because a new durable replays the week-long EVENTS stream. It still frees that failure's lease;
- for a release fault, waits for the blocklist label with 5s redeliveries, and searches anyway from the third delivery;
- publishes one `redownload` `SearchTask` for each targeted item that still exists and is monitored (Radarr's `MoviesSearchCommand`), on the normal lane, with Msg-Id `<download-uid>:redownload:<kind>/<name>`. A redelivery, or the `blocklisted` event that follows `failed`, therefore makes one search, not two.

A failed pack is searched episode by episode: Sonarr's multi-episode branch, since there is no season search. The search worker maps the reason to `grabbedBy=redownload`, and a DelayProfile hold keeps it. grabarr still does not touch leases. The grab path's reclaim (§8.2) remains the fallback when an event is lost. Direct-URL grabs count into the grab window from indexarr's own Download watch (§6.2).

*As built on the unify branch (2026-10-07, ADR-0019):* failures, blocklisting and redownloads are
the owner's downloads stage acting on its entries and the engines' records: a release fault
blocklists in the release index through `clustarr.rpc.index.blocklist`, and the next search
pass finds the item wanted again; `catalogarr-redownload` retired.

**8.4 Import.** *(Amendment §A1 moved this flow to `app/import/worker/fileimport`, fed by grabarr's one `work.importarr.fileimport` task per completion, §5; `Download.status.import` is `importarr`'s. The paragraph below is the original; the notes after it are what the gap fixes changed.)* Importer controller watches Downloads (`Completed|Seeding`, `status.import.state != imported`) → publishes `work.catalogarr.import.normal.<uid>`. Import worker: lease `clustarr-dedup import.<uid>`; verify `ContentRoot` exists; enumerate ignoring `*.part`/samples/extras; `release.ParsePath` per file (fallback release title), map to Movie/Episodes (scene numbering honoured); import specs (target match, not sample, free space ≥ RootFolder.minFreeBytes, `Upgradable` vs current unless `Manual`); `pkg/mediainfo.Probe`; destination via naming preset; `HardlinkOrCopy` when `!CanMoveFiles` else `MoveAtomic`; old file → recycle bin, old MediaFile deleted; create `MediaFile` (quality/revision/formatScore/matchedFormats/releaseType frozen); MediaFile reconciler probes, sets labels, `probeHash`, `Probed`; item `HasFile`, `CutoffMet`, `Phase=Imported|CutoffUnmet`, `activeDownloadRef=nil`; SSA `Download.status.import` (manager `catalogarr`); grabarr sees `imported` → `MarkImported`, deletes on `SeedGoalMet` when `RemoveOnImport`. Blocked imports: `status.import.state=blocked` + message; override via Download annotations `catalog.clustarr.io/import-target=<kind>/<name>[/<key>]` and `catalog.clustarr.io/import-override=true`.

*Gap fixes (X7a):* a multi-file release imports **one file per single-file item, best first** -- every candidate is admitted, ranked by the profile's tier, then revision, then size, and a later file whose item is already filled is rejected "already has a file from this download" (Radarr ImportApprovedMovie, Sonarr ImportApprovedEpisodes); albums and audiobooks still import every file, and a manual album or audiobook import that brings a whole release recycles the item's earlier files. Episodes import (official, scene, absolute or air-date numbering), a multi-episode file becoming one MediaFile with `mediaRef.keys`. Scoring reads the release and file names (§7 `ItemContext`): a movie's release title (else the file name); an episode's release title only when the release is not a full season and holds one video file (Sonarr's SceneNameCalculator), else the file name. An untagged release freezes the item's original language (Radarr AggregateLanguages). Lossy music freezes a probed quality (`mediainfo.ProbeAudio` → `release.AudioFileQuality`). A single-track album file names its track (`mediaRef.track`). No import overwrites a library file without first linking it into the recycle bin, and an unreadable entry in a download is a rejection, not an abort.

*Gap fix (T2):* an automatic grab never replaces a transcoded file (§4.2's predicate, now `catalogv1alpha1.(*MediaFile).Transcoded`, which `rollup.Transcoded` wraps so importarr reads it too): a movie's or episode's file that would is a per-file rejection on `status.import` naming the transcoded MediaFile and the grab source, checked before `Upgradable`; only `grabbedBy=interactive` or a manual import (`spec.manual`, `import-override=true`) replaces it, as Radarr and Sonarr allow a user-chosen upgrade.

*Gap fixes (Z5):* **the movie gate covers every file.** A movie's transcoded check and upgrade comparison run over every MediaFile the movie has, listed through the manager's uncached API reader (`fileimport.Worker.APIReader`, filtered by the apiserver on `spec.mediaRef.name`), not over the first the cache returns; a grab that replaces them -- a person's, per T2 -- replaces all of them, as the episode path already did (Sonarr's UpgradeMediaFileService). **The rescan's kept-output rule** (`app/import/worker/rescan/keptoutput.go`): a `replaceSource=false` output stays out of the catalog after its TranscodeJob is gone. A file is a kept output when all three hold: it is named as `app/squash/worker.OutputPath` names one, `<stem> - <profile>.mkv|mp4` with a DNS-1123 profile name, in a movie or series root; a MediaFile records its kept source beside it (same stem, any extension); and squasharr's record confirms the profile -- the source's `status.transcode.profileTag`, or failing that the file's own `CLUSTARR_PROFILE` tag, read by probe. A recognised output is skipped and counted in `TranscodeOutputs`. When the tag cannot be read the file goes to `unmatched` as `unconfirmed_transcode_output`, never guessed. An output written to an explicit `spec.outputPath` follows no naming, so it is still protected only while its job exists.

*As built on the unify branch (2026-10-07, ADR-0019):* the import is two-phase. The downloads
stage dispatches an inspect task (the import agent probes and plans destinations and covered
items, `app/import/importplan`), decides, then dispatches an execute task (place the files);
both answer in `clustarr-imports`, and the manager creates the MediaFiles. A library scan
reports observations on `CLUSTARR_INTAKE` and writes nothing; the manager's scan applier
(`app/import/manager/scanapply`) makes every write, paced.

**8.5 Transcode.** *As built on the unify branch (ADR-0016):* the loop plans `status.transcode` → admission grants a slot → the loop dispatches a v2 task → the worker answers in `clustarr-transcodes` → the loop incorporates the swap and re-probes. Before the fold the ordering was: MediaFile `probeHash` set → a TranscodeJob created by squasharr → Job → worker swaps file at the **same path** (or, since R-11, at the new name §4.5 decides) → `Succeeded` → catalogarr MediaFile reconciler (Watches TranscodeJob mapped by `spec.mediaFileRef`) sets `spec.sizeBytes/modTime`, `Original=false` -- and `spec.path` when the output landed under a new name and the source is gone (gap fix X5a) -- re-probes, bumps `probeHash`, `status.transcode.compliant=true` → profile reconciler sees compliance; captionarr replans on the new `probeHash`. A `replaceSource=false` result is **not** a swap: the MediaFile keeps its path and original bytes, records `profileTag` and `lastResult` so the job is not planned again, and emits `TranscodeKept`; the kept copy is linked only by its TranscodeJob, and the rescan leaves any Succeeded job's output alone -- and, since gap fixes Z5, any output it recognises by squasharr's naming and profile tag once the job is gone (§8.4). *Bytes changed on disk after a transcode (gap fixes X5a/X7a):* the rescan never re-applies MediaFileSpec to a file with `original=false`; when its fingerprint moved it applies only the annotation `catalog.clustarr.io/observed-fingerprint` under `importarr`, and catalogarr re-probes, re-records size and mtime, and drops `compliant`/`profileTag` unless a newer Succeeded job explains the change (Warning `TranscodedFileChanged`); a transcoded file is also rechecked every 24h. Between swap and re-probe captionarr workers detect the mtime mismatch and `Retry`. Quality/formatScore never change (release-time values), so `x265 (HD)` -10000 cannot cause a spurious upgrade.

**8.6 Subtitles.** As §6.5. MediaFile reconciler Watches SubtitleRequests (mapped by `spec.mediaFileRef`) and rescans sidecars into `status.sidecars` — this is the sidecar feedback path. *As built on the unify branch (ADR-0016):* the loop plans `status.subtitles`, dispatches fetch tasks and incorporates the caption agent's `clustarr-subtitles` records, listing the sidecars itself on the same pass.

**8.7 RSS, lists, upgrades.** indexarr schedules `work.indexarr.rss` per Indexer; new rows → `CLUSTARR_RELEASES` (Msg-Id `sha1(indexer:guid)`, 2h Duplicates). rss-matcher maps each release to monitored items (ids or normalized title+year via informer index) and runs the same `Evaluate` for the single release; approved → the same delay/lease/grab path (pending CAS keep-best updates a delayed grab). Wanted cron republishes missing/cutoff-unmet searches at low tier. ImportList controller schedules sync tasks; worker fetches (Trakt device flow: `status.auth.userCode`, token pair rotated atomically in the owned Secret; Plex Discover; TMDB; MDBList; StevenLu; CSV; custom; arr), dedupes, drops `ImportExclusion`s, resolves ids via the gateway, creates items with `Source.ImportListRef` and list defaults (no ownerRef), applies `SyncLevel` to items absent from every enabled list. *Gap fixes (X7b, X4b):* ImportList semantics are in §4.2 (R-10 admission, `automaticAdd=false`, `removeAndDelete`/`removeAndKeep`, the synced-at stamp). The rss-matcher's series lookup follows Sonarr (clean title, then title plus first-aired year; an ambiguous title matches none), matches absolute-only anime, and reads scene numbering through TheXEM. *Gap fixes Z3:* the RSS path matches non-video releases too. `schema.Release` gains optional `artist`, `album`, `author` and `issue` (additive, no new schema version), which indexarr's projection fills from Newznab attributes, falling back to the parser (an issue from the title only); a title the classifier cannot place is refined by its categories when every standard one names the same non-video kind. The matcher then finds an album by artist then title within that artist (Lidarr), a book by author then title (Readarr), an audiobook by author and title together, and an issue by comic title then number, compared without padding (Mylar); names are keyed "Last, First" both ways and a co-credit is split by `decision.CoCredits`, an unmonitored Artist, Author or Comic hides its items, a name resolving to more than one item matches none, and a standalone Book is not indexed. Releases replayed from the release index (`rpc.indexarr.query`) do not carry the four names.

**8.8 Failure handling.** Controllers: `RequeueAfter` only, `reconcile.TerminalError` for invalid specs, `RecoverPanic`, `ReconciliationTimeout 5m`, conditions with `observedGeneration`, events via `mgr.GetEventRecorder`. Workers: `Retry(after)` → `NakWithDelay`; generic error → `NakWithDelay(backoff[attempt])`; `Discard` → DLQ; long tasks heartbeat. NATS outage: readiness fails (JetStream ping), controllers keep reconciling status-only paths, publishes requeue (dedup absorbs replays). Disk: statfs guards before assignment, import and Job creation (`DiskSpaceOK`). Engine restart: re-attach gate. Poison: DLQ projector → the `clustarr.io/dead-lettered` annotation, which the owning controller folds into its `DeadLettered` condition, + Event (Phase G ruling R1, gap fix X1; §5), and `clustarr.io/replay` republishes.

## 9. Quality model

Identity = `common.Quality` tuple for video with the canonical Radarr definition table (weights Unknown=1 … Remux-2160p=24, BR-DISK=25, Raw-HD=26) and Sonarr aliases (`Bluray-1080p Remux` ⇔ `Remux-1080p`); *arr numeric ids never persisted. Non-video tables: music = Lidarr 38 values in tiers (Trash/Poor/Low/Mid/High lossy, Lossless, 24-bit, WAV); book = PDF < MOBI < EPUB < AZW3; audiobook = Unknown Audio < MP3 < M4B < FLAC; comic = PDF < CBR < CBZ. Codec/HDR/audio are custom-format concerns, never quality.

Built-in immutable `QualityProfile`s installed by catalogarr at startup and re-seeded on version bump: `hd-bluray-web` (Bluray-1080p > WEB 1080p{WEBRip-1080p,WEBDL-1080p} > Bluray-720p; cutoff Bluray-1080p), `uhd-bluray-web`, `remux-web-1080p`, `remux-web-2160p`, `web-1080p`, `web-2160p`, `anime-remux-1080p` (minFormatScore 100, scoreSet anime-radarr; `anime-web-1080p` uses anime-sonarr), `music-lossless` (cutoff FLAC), `music-standard` (cutoff MP3-192), `ebook` (cutoff MOBI), `audiobook` (cutoff MP3), `comic` (cutoff CBZ). Video built-ins: upgradeAllowed, minFormatScore 0, cutoffFormatScore 10000, minUpgradeFormatScore 1, language original, properPolicy preferAndUpgrade, sizeTable movie/series/anime from TRaSH `quality-size` JSON. Users copy (`kubectl get qualityprofile hd-bluray-web -o yaml`, rename, set `builtIn: false`) and edit tiers/cutoff/`formatScores`/`enabledFormatGroups`; unknown slugs → `Invalid`; `conflicts.json` pairs rejected.

Custom formats are **not a CRD**: `pkg/quality/catalogue/catalogue_gen.go` is generated from `test/data/trash/docs/json/{radarr,sonarr}/cf` with stable slugs (unwanted, repack/proper, HD/UHD/Remux/WEB tiers 01–03, WEB Scene, HDR set, streaming services, audio, movie versions, language, anime tiers, season pack, optional unwanted), `trash_id` per app, `trash_scores` score sets (`default`, `anime-radarr`, `anime-sonarr`). Only ReleaseTitle, ReleaseGroup, Source, Resolution, Modifier, Language(+Except; `original` resolved from the item), IndexerFlag, ReleaseType are evaluated; Edition/Size/Year are accepted no-ops. Match rule verbatim: Negate per condition; group by kind; group ok iff no Required failed and ≥1 matched; format matches iff every group matches; score = Σ. Regexes via `dlclark/regexp2` (IgnoreCase, MatchTimeout 50 ms; timeout = no match + log), compiled at load, cheap kinds evaluated first. CI job diffs upstream trash_ids/scores/regexes.

`pkg/release` ports the *arr regex families (GPL): Source/Resolution/Remux/BRDISK/Proper/Repack/Version/REAL(case-sensitive)/Edition/ReleaseGroup (+ `[Group]` anime prefix, exceptions, InvalidReleaseGroupRegex)/LanguageParser and Sonarr's ordered episode families with SeriesType-aware selection; `moistari/rls` supplies hint tags and music/book/comic classification; dedicated regexes for music codec+bitrate → Lidarr enum, book/comic format by extension, audiobook `{Narrator}`/`[ASIN]` tokens.

`pkg/decision` ports the specification list and `UpgradableSpecification` verbatim (quality better & cutoff unmet → upgrade; worse → reject; revision better → upgrade unless doNotPrefer, only at equal quality; !upgradeAllowed → reject; revision worse → reject; cutoff met → reject; score ≤ current → reject; current ≥ cutoffFormatScore → reject; score < current+minUpgrade → reject), size checks, ranking. Every MediaFile records quality/revision/releaseType/score/matched formats/profile hash, so decisions never re-parse.

**Non-video pipelines (contract level, implemented after M6):** *Music* — Album search by artist+album (`t=music`, cat 3000*); release selection: parse track count/format from release, choose MB release matching `AnyReleaseOk` or pinned `ReleaseID` by track count and medium format; import matches tracks by number+duration (±5 s) via id3v2/dhowden tags, writes `{Artist}/{Album (Year)}/{Artist} - {Album} - {track:00} - {Title}` and tags files. *Books* — Book search by author+title (`t=book`, cat 7020) or ISBN; edition selection: `AnyEditionOk` accepts any edition whose format is in the profile, else pinned `EditionID`; `{Author}/{Title}/{Author} - {Title}.epub`. *Audiobooks* — search cat 3030 by title+author/narrator; N audio parts become N MediaFiles under `{Author}/{Series}/{Title} [ASIN]/`; Audiobookshelf layout, chapters from Audnexus. *Comics/manga* — Issue search cat 7030 by series+issue number (`v` volume tokens), CBZ preferred; importer writes `ComicInfo.xml` v2.1 (Series, Number, Volume, Year/Month/Day, Writer…, Manga=YesAndRightToLeft for manga, AgeRating) into the CBZ; weekly pull list = ComicVine `date_added` poll marks new Issues `wanted` when `MonitorNewIssues`.

*Built since (Phase G and gap fixes X2, X3, X4a, X4b, X5b):* non-video releases get a quality -- music through a verbatim port of Lidarr's QualityParser onto spec's eight tiers, which are Lidarr's own groups (Trash, Poor, Low with MP3-192, Mid, High, FLAC, 24bit Lossless, WAV; every one of Lidarr's 37 qualities sits on exactly one tier of each built-in), books and audiobooks through Readarr's codec rules, comics by format -- and a non-video profile scores no custom formats (the catalogue is TRaSH video data). Automatic search and grab cover albums, books, audiobooks and issues, text-only as Lidarr, Readarr and Mylar search (§6.1). Identity: an album needs its artist and title and a year within 5 (Lidarr's AlbumYearMatcher), or within 1 of any edition's year (`Identity.EditionYears`, gap fixes Z6, from each `ReleaseSummary.releaseDate` -- every release while `anyReleaseOk`, else the selected or pinned one -- as Lidarr's `r.Monitored || album.AnyReleaseOk`), so a dated remaster matches; a book or audiobook its author and title, no year (Readarr); an issue its series, the issue number compared numerically and the cover year ±1 (Mylar). Album release selection follows Lidarr's MonitorSingleRelease (§4.2), and the fan-out's secondary-type filter Lidarr's FilterAlbums (ANY allowed type).

## 10. Cross-service contract

| Watcher | Watches | Predicate | RBAC |
|---|---|---|---|
| squasharr `transcodeprofile` | catalog MediaFile | `status.probeHash` changed or created | get/list/watch mediafiles; create/update/delete/patch transcodejobs(+status) |
| captionarr `subtitleprofile`/`subtitlerequest` | catalog MediaFile, Movie/Episode (metadata for queries, read-only) | `status.probeHash` changed | get/list/watch catalog kinds; full on subtitlerequests |
| catalogarr `mediafile` | transcode TranscodeJob, subtitle SubtitleRequest | `status.phase==Succeeded` / `status.items` changed | get/list/watch those kinds |
| ~~catalogarr `importer`~~ importarr `fileimport` (amendment §A1) | work task `work.importarr.fileimport`, published by grabarr once per completion | -- | get downloads; patch downloads/status (SSA `status.import` only, manager `importarr`) |
| catalogarr item reconcilers (R-5) | download Download, mapped through `spec.target` | generation, `status.phase`, deletion timestamp | get/list/watch downloads |
| grabarr `download` | — | — | get/list/watch catalog kinds (owner resolution only) |

Each service gets its own ClusterRole generated by `controller-gen rbac` markers next to each reconciler; envtest proves the three managers on `Download.status` (`grabarr`, `grabarr-engine`, `catalogarr`) never clobber each other. *As built (gap fix X14):* this is now true -- until then one union Role served every service. The Makefile's `RBAC_ROLES` generates one ClusterRole per identity, each from its own packages' markers (`clustarr-<role>-role` in `config/rbac/<role>_role.yaml`): catalogarr, importarr, indexarr, grabarr (controller), grabarr-engine, squasharr, squasharr-worker and captionarr; the ui keeps its hand-written read-only role (plus `ui/actions`' writes, Phase G ruling R2). Each ServiceAccount is bound to its own role in both installers, and the chart's copies are held byte-identical between sentinels. The three managers on `Download.status` are `grabarr`, `grabarr-engine` and `importarr` (`status.import`, amendment §A1.3). Guards: every package with markers is in a role, every generated role equals its markers grant for grant, each ServiceAccount holds exactly its own role, and the `cmd/clustarr` start envtest runs every service as its ServiceAccount under only its generated role, so a missing grant fails there with Forbidden instead of on a cluster.

> *As built on the unify branch (2026-10-07, ADR-0016, ADR-0019):* this table is the record of
> the per-service watches. Only the remediation loop watches MediaFile; every cross-service watch
> is now inside one process, the manager, which writes every CR; agents hold read-only caches and
> roles of get, list and watch (Secrets get only), one generated ClusterRole per identity
> (`RBAC_ROLES`: `manager`, `agent-<domain>`, `grab-engine`; the ui's role is hand-written).

## 11. Storage

One RWX PVC `clustarr-data` (CephFS preferred; NFS/Longhorn RWX acceptable; never exFAT/SMB; chart validates access mode) mounted at `/data` in every media-touching pod with `fsGroup` + `fsGroupChangePolicy: OnRootMismatch`, UMASK 002:

```
/data/torrents/<category>/<download>/         anacrolix per-download storage, .part files, seeds in place
/data/torrents/.state/<infohash>.torrent      persisted metainfo
/data/usenet/<category>/<download>/           atomically published (_UNPACK_<download> staging)
/data/media/{movies,tv,music,books,audiobooks,comics}/   RootFolder paths (CEL-enforced prefix)
/data/.recycle/<yyyy-mm-dd>/                  recycle bin; importarr's worker sweeps per RootFolder.cleanupDays (gap fix X7a)
```
UMASK is applied by the binary itself, in the root command, for every subcommand (gap fix X14; the manifests set `UMASK=002`, an unparseable value is refused, and grabarr passes its own to the engine pods it builds). Node-local scratch: usenet engine `/scratch` (emptyDir or NVMe StorageClass ephemeral volume), transcode Jobs emptyDir (`profile.scratch`). *As built (2026-09-24, ADR-0014):* the usenet engine's working area is placed by `spec.usenet.scratch` -- a `path` on the shared data volume (`/data/usenet/incomplete`, so a transfer survives the pod and publishing to `spec.usenet.publishDir`, `/data/usenet/complete`, is one rename), an operator's `existingClaim`, a claim the controller makes from `storageClassName` or bound statically to `volumeName` with the `accessModes` asked (ReadWriteMany for NFS), or the emptyDir. The emptyDir is the default and is the wrong choice on a single-node cluster: it shares the node disk with etcd, and a 10 GB transfer plus its par2 verify starved etcd until the apiserver was killed by its liveness probe; and it discards a finished transfer with the pod. Never put anacrolix completion DBs/mmap on NFS (defaults avoid them). Other stores: etcd (CRs), JetStream file store PVC 20Gi R3, SQLite PVC `clustarr-index` 5Gi RWO (the SQLite-only shape since M7, 2026-09-24: unmounted, no PVC at all, when `--index-dsn` selects Postgres instead, ADR-0010), Secrets (provider keys, indexer credentials/sessions, Trakt tokens).

**Since M7.** Postgres is now a selectable release-index engine (`--index-dsn`), provisioned by an optional CloudNativePG `Cluster` the chart (`postgres.enabled`) and kustomize (`config/postgres`) can render — no Postgres is required, and the SQLite PVC above is the unchanged default (ADR-0010). A JetStream object store bucket, `clustarr-artwork` (5Gi, file storage, ADR-0011), holds provider-fetched and custom artwork; `ForSingleNode` maps every object store, not only KV buckets and streams, onto file storage, because mapping the artwork bucket to memory crash-looped every controller on a single-node kind cluster trying to reserve 5Gi of memory storage (CLAUDE.md gotchas). Redis remains unused.

> *As built on the unify branch:* the recycle sweep is a task the manager publishes every 6 h
> and the import agent runs; the manager mounts `/data` for the reconcilers that stat files
> (the loop's I/O executor), and the import agent probes in-process.

## 12. Scheduling / scaling

Controllers 1 replica each, leader-elected (catalogarr workers scale horizontally; `catalogarr-metadata` and `indexarr` pinned to 1). Torrent engines: StatefulSet ordinals = `DownloadClient.spec.replicas`, ≤500 torrents/pod, `GOMEMLIMIT` = 80 % of limit (grabarr computes it from `DownloadClient.spec.resources.limits.memory` when it builds the engine workload, gap fix X14; the chart's `clustarr.gomemlimit` helper and `config/manager` literals do the same for every Deployment, gap fix X12a; an engine without a limit gets the manager's per-protocol default, smoke finding O9). Transcode (ADR-0009, §6.4): one pool `batch/v1` Job per (TranscodeProfile, hardware class), suspended to zero when it has no dispatched work and otherwise gang-sized to `parallelism` (`spec.scheduling.schedulingPolicy.gang.minCount`, on clusters with `WorkloadWithJob`), admitted entirely by squasharr's own dispatcher against slot budgets (`--slots cpu=2,nvidia=1,intel=1`) and each profile's `maxConcurrent` -- no KEDA leg at all, queue depth never sizes a pool. Pod sizes and NVIDIA time-slicing are unchanged: 8 CPU/4Gi (1080p) and 8 CPU/8Gi (2160p), replicas ≤8 (default 4). Subtitle workers fixed 2 replicas. **KEDA is opt-in** (`keda.enabled=false` default; chart dependency 2.20.2, the newest release on 2026-09-23 -- tested upstream against Kubernetes 1.33-1.35, and no KEDA release has yet been tested against 1.37, gap fix X12a): when enabled, ScaledObjects on `captionarr-worker` and catalogarr search workers use the `prometheus` trigger on `jetstream_consumer_num_pending + jetstream_consumer_num_ack_pending` from `prometheus-nats-exporter` until kedacore/keda#8166 ships, `cooldownPeriod ≥ AckWait`, `terminationGracePeriodSeconds` = AckWait, workers drain on SIGTERM. Homelab: NATS 3×(100m/512Mi req, 1 CPU/2Gi lim, `GOMEMLIMIT` 1800MiB; *as built, smoke finding O10:* 1Gi was OOM-killed when every client reconnected at once during an upgrade on a library of 15k episodes and 12k files), fileStore 20Gi.

> *As built on the unify branch (2026-10-07, ADR-0018):* controllers are one leader-elected
> manager; the queue-driven agent Deployments (`catalog`, `events`, `import`, `caption`) and
> `markers` scale on HPAs the manager owns, from `clustarr_consumer_lag` through its own External
> Metrics API, and KEDA is gone (`docs/autoscaling.md`). `agent-metadata` and `agent-index` stay
> at exactly one; the engines and transcode pools keep their own sizing.

## 13. Observability

controller-runtime metrics + `metrics.RegisterRESTClientMetrics()` on `:8443` with auth filters and a ServiceMonitor; custom collectors: `clustarr_queue_pending{consumer}`, `clustarr_search_indexer_duration_seconds{indexer,outcome}`, `clustarr_indexer_escalation_level`, `clustarr_download_rate_bytes{client,direction}`, `clustarr_transcode_fps{job}`, `clustarr_transcode_slots{hardware,state}`, `clustarr_subtitle_provider_throttled{provider}`, `clustarr_metadata_cache_hits_total{tier}`. Readiness: JetStream ping (all), SQLite open (indexarr), engine re-attach complete (grabarr engines). Structured zap logs with `trace` from `Clustarr-Trace`. Kubernetes Events (events.k8s.io) on owning CRs: Grabbed, Imported, ImportBlocked, Failed, Transcoded, SubtitleDownloaded, DeadLettered. History = `CLUSTARR_EVENTS` (7d) + Events.

## 14. Testing

- **Unit/golden:** pkg/quality (all 2791 TRaSH regexes compile; score sets; conflicts; profile compile), pkg/decision (Radarr UpgradableSpecification and CustomFormatCalculation fixtures as tables; size/availability), pkg/release (~2k title corpus incl. anime brackets, daily, packs, music/book/comic/audiobook), pkg/naming (dialect goldens for TRaSH formats), pkg/transcode (argv goldens per encoder × SDR/HDR10/DV5/DV7/DV8 × remux; progress parser; verifier), pkg/mediainfo (recorded ffprobe JSON; moviehash `1606fd38140b6f23`), pkg/subtitles (planner cases, `hash == Σ−1`, sidecar parse/write, HI mods), pkg/cardigann (whole bundled corpus parses in CI; 1337x HTML + UNIT3D JSON fixtures vs cardigann-go/Prowlarr oracle; 25 filters; date translator), pkg/torznab (XML round-trips, error codes), pkg/metadata + importlist (httpmock recorded JSON incl. Trakt device flow, OpenSubtitles 406/429).
- **pkg/events contract suite** on membus (fake clock) and natsbus (embedded nats-server/v2): ack/nak-delay/term, AckWait redelivery, MaxDeliver→DLQ via sweeper, dedup window, WorkQueue delete-on-ack + non-overlapping filters, scheduled delivery, heartbeat, drain, KV Create/Update CAS/Watch, `ErrQueueFull`.
- **envtest (kube-apiserver 1.37):** per controller package with membus and fake providers: defaults/CEL (immutability, ExactlyOneOf, built-in protection, RootFolder prefix), finalizer without early return, Series→Episodes, Comic→Issues, MediaFile labels/probeHash, cross-kind watches and predicates (metadata refresh must not trigger transcode reconcile), TranscodeJob→Job (GPU placement, Downward API), Job completion mirroring (startTime → SuccessCriteriaMet → Complete), TTL, three-manager SSA no-clobber on Download, delay-profile scheduling with fake clock, grab lease race (two workers, one Download).
- **Engine integration (build-tagged):** two in-process anacrolix clients (per-download dir, `.part` re-attach, seed enforcement, remove-with-data); usenet pipeline against an in-process NNTP stub with yEnc articles, missing-article health, par2 repair, multi-volume RAR; transcode worker on lavfi-generated 10 s 1080p10 SDR + HDR10 clips (Main 10, MDCV/CLL preserved, packet counts, atomic swap); SQLite store (dedup, FTS, TTL sweep).
- **E2E (kind, `make test-e2e`):** chart with NATS R1, hostPath RWX, fixture Torznab server + seeder pod (30 s H.264 clip with embedded English subtitle), mock OpenSubtitles, stub TMDB; apply providers/Indexer/DownloadClient/RootFolder/Movie; assert ≤10 min: Download Imported, Jellyfin-dialect path, MediaFile labels, TranscodeJob Succeeded with hevc/main10, SubtitleRequest Satisfied with `<stem>.en.sdh.srt`, DLQ empty, expected EVENTS subjects. Scenarios 2–4: RSS upgrade (old file in `.recycle`), failed download → blocklisted → redownload, idempotency rerun (no duplicate Downloads/Jobs).
- **CI gates:** controller-gen drift, golangci-lint v2.13 (forbidigo on `Status().Update`), race detector on pkg/events and workers, TRaSH upstream diff, Cardigann corpus sync + schema validation, Helm lint + kind smoke, image matrix (static, cgo media, cuda).

## 15. Repo layout

```
go.mod  PROJECT  Makefile  LICENSE(GPL-3.0)  hack/{boilerplate.go.txt,gen-catalogue,sync-indexers,kind.sh,fixtures.sh}
cmd/clustarr/main.go                      cobra root: catalogarr|indexarr|grabarr|squasharr|captionarr|all|version
api/common/v1alpha1/                      shared Go types (no CRDs)
api/catalog/v1alpha1/  api/index/v1alpha1/  api/download/v1alpha1/  api/transcode/v1alpha1/  api/subtitle/v1alpha1/
                                          *_types.go, groupversion_info.go (GroupVersion + SchemeGroupVersion), zz_generated.deepcopy.go, applyconfiguration/
app/catalog/  run.go (manager wiring, roles)
  controller/{movie,series,episode,artist,album,author,book,audiobook,comic,issue,mediafile,rootfolder,qualityprofile,delayprofile,metadataprovider,importlist,importexclusion,search,importer,wantedcron}/
  worker/{search,grab,rssmatcher,importer,importlist}/   metadata/ (gateway: registry, cache, limiter, rpc)   history/ (event sink, dlq sweeper+projector)   builtin/ (profiles YAML)
app/indexer/    run.go  controller/{indexer,indexerdefinition,indexerproxy}/  search/ (micro rpc, fanout, dedup, download)  rss/  releaseindex/ (Store, sqlite/)  facade/  health/  defs/ (embedded v11 corpus + schema.json; as built: bundle/ + bundle/embedded/definitions.zip, packed by hack/pack-cardigann; schema.json in pkg/cardigann; proxy/ for IndexerProxy routing)
app/grab/     run.go  controller/{downloadclient,download,blocklist}/  engine/torrent/  engine/usenet/  assign/
app/squash/   run.go  controller/{transcodeprofile,transcodejob,slots}/  jobs/ (batch/v1 builders, GPU placement)  worker/
app/caption/  run.go  controller/{subtitleprofile,subtitleprovider,subtitlerequest,cron}/  worker/  providers/{opensubtitlescom,gestdown,subdl,subsource,embedded,whisper(stub)}/  throttle/
pkg/events/{natsbus,membus,contracttest,k8sbridge,schema}  pkg/quality/{catalogue}  pkg/release  pkg/decision  pkg/naming  pkg/mediainfo  pkg/transcode  pkg/subtitles  pkg/metadata/clients/{tmdb,tvdb,musicbrainz,coverart,fanart,openlibrary,hardcover,audnexus,comicvine,metron,mangadex,anilist,kitsu,animelists}  pkg/importlist/{trakt,plex,tmdb,mdblist,stevenlu,imdbcsv,custom,arr}  pkg/cardigann  pkg/torznab  pkg/newznab  pkg/download  pkg/fsops  pkg/k8s  pkg/ratelimit  pkg/version
config/{crd/bases,rbac,manager,nats,keda,prometheus,samples,default}   charts/clustarr/
images/{Dockerfile.controller,Dockerfile.media,Dockerfile.transcoder}   (Dockerfile.media-cuda is gone; Dockerfile.transcoder builds the transcoder target, ADR-0009; its transcoder-cuda target was removed 2026-10-01, ADR-0015)
test/{e2e,fixtures}   test/data/{trash,cardigann,releases,ffprobe,subtitles,nzb}   docs/adr/
```

> *As built on the unify branch (2026-10-07):* `cmd/{manager,agent,ui,markers,transcode}` (command
> trees in `internal/cli`), each `app/<service>` split into `manager/` and `agent/` registration
> packages over leaf packages, plus `app/remediation`, `app/dispatch`, `app/intake`,
> `app/autoscale`, `app/maintenance`, `app/segments` and `app/transcode` (was `app/squash`);
> `api/applyconfiguration/<group>/<version>`; `images/{Dockerfile.clustarr,Dockerfile.native,Dockerfile.e2e-fixtures}`;
> `config/` without `keda/` and with `autoscaling/`.

## 16. MVP scope (ordered milestones; each ends green in CI)

- **M0 Scaffold:** kubebuilder v4.16 multigroup bumped to controller-runtime v0.25.1 / k8s v0.37; all CRDs in §4 generated (types compile, CRDs install, CEL tested); cobra binary; two images; kustomize + Helm umbrella with NATS and the `/data` PVC; `pkg/events` natsbus+membus+contract suite+topology+DLQ+k8sbridge; `pkg/k8s`.
- **M1 Catalog core:** pkg/quality (catalogue, 13 built-ins), pkg/release (movie+TV incl. anime/daily/packs), pkg/decision; catalogarr Movie/Series/Episode/MediaFile/RootFolder/QualityProfile/DelayProfile/MetadataProvider(tmdb, tvdb)/ImportExclusion/Search controllers; metadata gateway; search/grab/rss-matcher workers with lease + delay profiles; wanted cron.
- **M2 Indexers (generic):** pkg/torznab + pkg/newznab; Indexer controller (generic Newznab/Torznab incl. Prowlarr/Jackett), caps/health/backoff/limits, `rpc.indexarr.search|download|query`, RSS worker, SQLite FTS5 store, `CLUSTARR_RELEASES` publishing.
- **M3 Downloads + import (end-to-end):** grabarr DownloadClient (torrent StatefulSet, usenet Deployment), Download lifecycle, engines, blocklist; catalogarr importer + naming (Jellyfin/Plex/Emby presets) + MediaFile probe/labels. **E2E scenario 1 passes here.**
- **M4 Transcode:** squasharr profiles/jobs/slots/worker, libx265 CPU + hevc_nvenc GPU, HDR10 explicit params, DV passthrough/downgrade/reject, HDR10+ drop, remux-only, verification, replace + recycle, MediaFile follow-up.
- **M5 Subtitles:** captionarr profiles/providers/requests, planner, fetch workers, opensubtitlescom + embedded + gestdown providers, Bazarr scoring/post-processing, throttles, adaptive + upgrade crons.
- **M6 Prowlarr parity + lists + non-video inventory** (automatic non-video search and grab, and the bundled corpus, landed with the gap fixes, §4.3/§9): pkg/cardigann (HTML/JSON/XML, all 25 filters, form/cookie/post/get login) with bundled corpus + IndexerDefinition + IndexerProxy (http/socks; FlareSolverr client) + Torznab facade; ImportList Trakt (device flow) + Plex Discover; history sink + DLQ projector; Artist/Album/Author/Book/Audiobook/Comic/Issue controllers with metadata (MusicBrainz+CAA, Open Library, Audnexus, ComicVine, MangaDex) and **manual import** (Download with `Manual=true` + `import-target` annotation) so every kind stores files end-to-end; automatic search/grab for these kinds follows the §9 contracts.
- **M7 Index/artwork/ratings/Plex (done, 2026-09-24):** `pkg/relindex` gains a selectable Postgres engine (`--index-dsn`, CloudNativePG, ADR-0010); a JetStream object store (`clustarr-artwork`) holds provider and custom artwork, served by `ui` at `/art` (ADR-0011); `status.metadata.ratings` from TMDB for movies only (series carry none until TMDB TV ratings or MDBList/OMDb land), with MDBList and OMDb declared but not built (ruling R5, no API keys); `OverlayProfile` and the `catalogarr --role artwork` renderer composite Kometa-style rating badges onto posters; `ui`'s `/plex/movies` and `/plex/tv` serve Plex's Custom Metadata Provider protocol (ADR-0012). Design: `docs/superpowers/specs/2026-09-24-index-artwork-ratings-plex-design.md`.

Must-fix resolution map: status ownership §3/§4/§10; double-grab §8.2; bounded lists §4 legend; no inline bytes §4.4; indexarr single writer §3/§6.2; grabarr placement/restart §6.3; CEL §4; watch predicates/RBAC §10; KEDA optional §12; Search CR + annotations in MVP §4.2/§8.2/§8.4; Comic issues as Issue Kind §4.2; DelayProfile in MVP; ScoreSet split; non-video contracts §9; catalogarr topology §3; blocklist source of truth §4.4; TranscodeProfile video-only; add-time fields on Movie/Series/Artist/Author/Album; rpc.indexarr.download; single-reply RPC; sidecar feedback §8.6; TranscodeJob name includes profile hash; AllowMsgSchedules on all WORK streams; MaxDeliver > len(BackOff) in every row; catalogarr uses SSA everywhere.

## 17. Deferred

Chunked transcoding (Indexed Jobs: `completions=chunks`, `backoffLimitPerIndex=2`, `maxFailedIndexes=0`, scene-aligned keyframe splits, concat/verify Job with `successPolicy`, RWX scratch `/data/.transcode/<uid>/`), HDR10+ preserve, dovi_tool profile-7, QSV/VAAPI hardening, Kueue; external download clients + RemotePathMapping; usenet transfer/post-process split; subtitle sync (ffsubsync/alass), Whisper, SubDL/SubSource/scraper plugins; import lists TMDB/MDBList/StevenLu/CSV/custom/arr/Simkl/AniList; Radarr/Sonarr v3 REST facade and `/release/push`; Jackett filter grammar; Postgres FTS Store; NACK-managed topology as default; TVDB `/updates` + TMDB `/changes` invalidation; anime crosswalks (Fribb/Kometa), XEM; NFO/artwork writing, media-server refresh notifications; rename-on-mediainfo-change; `kubectl-clustarr` plugin; multi-tenancy; web UI.

*Delivered from this list since it was written:* the web UI (amendment §A3); TMDB, MDBList, StevenLu and IMDb-CSV import lists (Phase G; custom and arr remain stubs that report `NotImplemented` on status, and Simkl/AniList are still deferred; as built 2026-10-21, a custom list in `format: rss` is read: ids from each item's guid, mdblist's `show:<tmdb>`, and its IMDb and TMDB links, `pkg/importlist/custom`, while `format: json` stays a stub); SubDL and SubSource subtitle clients (gap fixes X11a/X11b; scraper plugins still deferred); **TheXEM scene numbering** (gap fix X6b, `pkg/metadata/scenemap`, read by the decision identity and the RSS matcher) -- kept, by the gap-fix controller's ruling, because it fixes a live defect (valid scene-numbered anime releases were rejected `WrongItem`), unlike R-1's new features; QSV and VAAPI HEVC Main10, verified on one Comet Lake iGPU (gap fix X10). Fribb's anime-lists dataset is used only as a series-level id resolver (`animelists`: TVDB/TMDB/IMDb ↔ AniDB/AniList/MAL/Kitsu, gap fix X6b); the episode-level anime crosswalks (Fribb/Kometa season and episode-offset mapping) **remain deferred**. Still deferred by ruling R-1 and CEL-forced off: chunked transcoding, subtitle sync and Whisper.

## 18. Risks

- **Object count:** ~3 CRs per episode (Episode, MediaFile, SubtitleRequest) + TTL'd TranscodeJobs; 5k episodes ≈ 15k objects. Mitigation: no episodes/issues in parent status, status budget, `EnableWarmup`, `GroupKindConcurrency`. (Done early, ADR-0016, 2026-10-06.) Revisit trigger > 50k media objects: merge SubtitleRequest into `MediaFile.status.subtitles` under a `captionarr` field manager (the only planned multi-service status).
- **regexp2 backtracking** on RSS volume: pre-filters + 50 ms timeout; benchmark 10k titles × 242 CFs before GA.
- **anacrolix gotchas** (memory after Drop, client lock on Stats, NFS): GOMEMLIMIT, 5 s polling, no completion DB, seed counters persisted by us.
- **cgo usenet image** (nntppool → rapidyenc pin `v0.0.0-20251128204712-7aafef1eaf1c`); pure-Go fallback documented, not built. *Resolved in Phase D2 (ruling R9):* nntppool was ruled out as cgo-only and the usenet path is pure Go (`Tensai75/nntp`, `javi11/rapidyenc`, its own pool); the media image still builds with cgo for anacrolix's uTP and sqlite piece store.
- **Provider ToS/quotas** (TVDB PIN/licence, ComicVine non-commercial, MusicBrainz 1 rps, OpenSubtitles 20/day): single gateway is a deliberate bottleneck; KV token buckets for subtitle providers.
- **Single writers** (indexarr, metadata gateway, grabarr engine per ordinal): search unavailable during indexarr restart (catalogarr `Retry`s), documented upgrade paths (Postgres Store; KV limiter windows).
- **RWX semantics**: hardlinks/atomic renames must hold across pods; validate on target storage before GA; chart warns on non-RWX.
- **x265 throughput** (2–4 fps at 2160p): GPU tier and chunking are the levers.
- **GPL-3.0** constrains downstream embedding; accepted.

## 19. ADR summaries

- **ADR-0001 Task queue / event bus = NATS JetStream.** Compared: *Redis Streams* (go-redis v9.22 / asynq v0.26): no server-side AckWait/MaxDeliver/BackOff/DLQ, hand-rolled XAUTOCLAIM reclaimers, Redis 8 tri-licence → Valkey drift; *Kafka/Redpanda* (franz-go v1.22): ≥2 GiB/core, Go clients lack share groups (per-message ack), no work-queue semantics; *RabbitMQ*: quorum queues fine but replayable pub/sub needs Streams + second client, Erlang, cert-manager; *Postgres/River* v0.47: best Go job queue but not a bus, and etcd is the system of record so transactional insert buys nothing; *K8s-native (CRDs as queue)*: no ordering/ack/backoff, etcd churn for sub-minute tasks — used only for human-visible jobs. JetStream alone gives Ack/Nak(delay)/Term/InProgress, MaxDeliver+BackOff, Nats-Msg-Id dedup, WorkQueue retention with non-overlapping consumers, scheduled messages, KV CAS/TTL/Watch, micro request/reply, Helm chart, NACK operator, KEDA scaler in ~100 MiB. Revisit: Go Kafka share groups GA; KEDA #8166; a service needing relational history (River + CNPG for that service).
- **ADR-0002 Licence = GPL-3.0.** Enables verbatim ports of *arr parsers, decision tables, naming grammar and Bazarr scoring/HI regexes; TRaSH data is MIT.
- **ADR-0003 Release index = SQLite FTS5 (modernc) on RWO PVC, single writer, Store interface.** Rebuildable cache; Postgres FTS is the multi-replica path. **Superseded by ADR-0010**, 2026-09-24.
- **ADR-0004 One CR per human-visible unit, one controller-writer per CR.** Download, TranscodeJob, SubtitleRequest, Search, MediaFile, Episode, Issue are CRs; sub-minute tasks are messages; no cross-service status managers except `Download.status.import`. **Superseded by ADR-0016** (below), 2026-10-06.
- **ADR-0005 Transcodes are batch/v1 Jobs gated by suspend + slot budgets**, not queue messages; chunking = Indexed Jobs later. **Superseded by ADR-0009** (below), 2026-09-24.
- **ADR-0006 Storage = one RWX volume at `/data`, TRaSH layout, hardlink-else-copy / atomic move; no external object store for media.** S3-compatible storage stays rejected for the library (no hardlinks, no atomic rename, ffmpeg wants a seekable file); JetStream's own object store is in use since M7, for artwork only (ADR-0011).
- **ADR-0007 Metadata gateway is a single replica** owning all outbound metadata clients and limiters; other services use RPC/work queue.
- **ADR-0008 Grab semantics = DelayProfile (Radarr shape) via scheduled JetStream messages + pending KV keep-best + grab lease.** Under ADR-0019 the delay profile and the keep-best pending grab are the owning item's state machine in the manager (`status.pendingGrab`); the KV lease and the pending KV retired.
- **ADR-0009 Transcodes run on one long-lived worker-pool Job per (TranscodeProfile, hardware class)**, fed by a JetStream work queue instead of one `batch/v1` Job per TranscodeJob (supersedes ADR-0005). Kubernetes 1.37's mutable scheduling directives for a suspended Job and gang admission via `spec.scheduling.schedulingPolicy.gang.minCount` let squasharr reshape and gang-size a pool without a KEDA operator; the worker (`cmd/transcode`, the `native` image; ADR-0015, ADR-0018) holds no Kubernetes credentials at all and talks only to NATS, fenced by a server-expired lease rather than the ack window ADR-0005 rejected a queue for. Revisit: `WorkloadWithJob` changing shape or graduating; partial (not only to-zero) pool scale-down; chunked transcoding, which needs Indexed pools.
- **ADR-0010 The release index engine is selectable: SQLite FTS5 by default, Postgres FTS via CloudNativePG for multi-replica indexarr** (supersedes ADR-0003). `pkg/relindex` gains `OpenPostgres` behind the same `Store` contract, held to SQLite by one shared suite (`storetest.Run`); `--index-dsn` (`CLUSTARR_INDEX_DSN`) picks the engine at startup, a pivot from empty rather than a migration, since the index is a rebuildable cache. A DSN turns on leader election for every indexarr controller and the retention sweep, because more than one replica may now run; the chart and kustomize ship an optional CloudNativePG `Cluster` (`postgres.enabled`/`config/postgres`), and SQLite on its RWO PVC stays the default. Revisit: the Postgres query plan once real corpus sizes are observed; replicas pacing trackers per replica rather than sharing limiter state (an M7 carried item); removing SQLite as the default, only for a reason a single-replica homelab would notice.
- **ADR-0011 Artwork lives in a JetStream object store, one bucket (`clustarr-artwork`), two writers split by variant.** Supersedes amendment 1 §A3.4's `/data` disk-cache sketch, which was never built past the sentence (Phase G shipped hotlinking provider URLs instead); leaves ADR-0006's RWX `/data` volume for the primary media library untouched — artwork is small, wholly derived and disposable. The metadata gateway is the sole writer of `original` objects and `status.artwork`; the overlay renderer (`catalogarr --role artwork`) is the sole writer of `overlay` objects and `status.overlay`; `ui` gains a read-only bus connection to serve `/art`, never a write path. Revisit: a lower-trust caller (e.g. `ui/actions`) gaining a write path to `spec.artwork`, which needs a private-address deny-list first; the bucket approaching its 5 GiB cap.
- **ADR-0012 The Plex Metadata Provider is served read-only by the `ui` service, unauthenticated per protocol, and must not be publicly exposed.** Mounted on `ui` rather than a new service or `catalogarr`, because `ui` is the one process structurally incapable of writing (`ui/guard_test.go`); gated by `--plex-provider` and `--external-url`/`CLUSTARR_EXTERNAL_URL`, the base every image URL is built on. Revisit: Plex shipping authentication for custom providers; `ui` gaining any write path of its own; Phase H's real-PMS run settling 0- versus 1-based paging (design §D.2).
- **ADR-0016 Per-file work is MediaFile status, written by one remediation loop** (supersedes ADR-0004). `status.subtitles`, an expanded `status.transcode` and `status.graft` replace SubtitleRequest, TranscodeJob and AudioGraft. One loop in the manager, keyed by MediaFile, is the only writer of MediaFile status and writes through `PatchStatusCAS`; importarr keeps the spec. Workers report through sequence-fenced KV records (the probe protocol, `2026-10-06-manager-agent-split-design.md` §5.4 and §6.5), never through status; transcode admission is a ledger in the leader rebuilt from status; user intent is annotations carrying a nonce that status acknowledges. Download, Search, Episode and Issue stay CRs. Refines ADR-0009: pools, queue and lease stand, and admission reads MediaFile status. Revisit: more than one active leader; MediaFile writes becoming the apiserver's bottleneck; a remediation that is not per file.
- **ADR-0013 Controllers stay one Deployment per service until production ready.** **Superseded by ADR-0018**, 2026-10-06.
- **ADR-0017 No image ships or runs ffmpeg, ffprobe or par2.** Probe, decode and subtitle extraction run on ffgo behind `pkg/ffruntime`; par2 runs par2go in a re-exec'd child of the agent, and `pkg/par2child/exec.go` becomes the only production exec. Built except par2, which waits on a par2go release (the usenet engine still execs `par2`). Revisit: an exception-safe, fully cancellable par2; a probe difference the fork cannot remove.
- **ADR-0018 One manager runs every reconciler; workers run as one agent per domain** (supersedes ADR-0013): five binaries in two images, one lease and cache, NATS topology owned by the manager, agents autoscaled by an HPA the manager drives from its own External Metrics API, no KEDA. Revisit: indexers sharing a limiter; the manager's cache outgrowing its limit.
- **ADR-0019 The manager is the control plane; agents execute tasks and never write the Kubernetes API; the Download kind is removed.** Every lifecycle is a state machine in the manager, which routes and admits every task (`app/dispatch`) and reads records, intake and advisories (`app/intake`); a grab is an entry in its owner's `status.downloads[]`; the blocklist is the release index's. Reverses ADR-0016's "Download stays".
- **ADR-0020 NATS client resilience.** Graceful drain through `busconn.Shutdown`, bounded subscription buffers, slow consumers shed and alerted, request errors classified, per-store chunk sizes and an orphan purge, reconnect backoff with jitter. Built in Wave N.
- **ADR-0021 Object stores hold self-describing objects under deterministic names, never links.** One metadata builder per store, the complete map on every `Put` and `SetMeta`; readers decide from metadata. Built in Wave N.
- **ADR-0024 A kind a controller creates is a row in Postgres; a kind a person declares stays a custom resource.** MediaFile, Episode, Album, Book, Audiobook and Issue live in the library store (`pkg/library`), a required Postgres, read and written through the manager's existing seams (its cache's informers, `pkg/k8s.PatchStatus`, the client) with the apiserver's own field-ownership code run on the row; `kubectl` no longer reaches them. Fired by this spec's revisit trigger at 50,000 media objects (§18): on talos each apiserver held 1.7 GiB of them decoded. Revisit: `kubectl` access missed in practice (a read-only aggregated API over the store); the library database becoming the busiest thing clustarr runs.
- **ADR-0030 The five item kinds a person could declare -- Movie, Series, Artist, Author and Comic -- are rows in the library store too; settings, Live TV and Plex kinds stay custom resources.** The ui, import lists and the scanner create them and no one applies one by hand; an item kind in one store gives joins, typed columns and event triggers across every item (`docs/superpowers/specs/2026-12-03-library-typed-columns-design.md`). Gated on cluster-plex's push cutover (ADR-0027); a cold copy (`hack/librarycopy`, `docs/runbooks/declared-kinds-into-postgres.md`), the way back an off-cluster dump. Amends ADR-0024's last clause.
- **ADR-0025 The manager works in proportion to what changed.** Measured on talos on 2026-11-28: a start passes the whole library (72,200 reconciles in 30 minutes, 27,000 item applies) to change about 170 library rows, for 25 to 46 minutes, several times a day, and the settled process spends its largest share collecting garbage under `GOGC=20`. Decided (built in waves, none yet): per-key progress and a cursor for every input so a start passes only what changed, is due or is in flight; one pacer that audits every key in about a day and counts drift; derived state maintained, not rescanned; an unchanged apply decided before the merge; parsing in agents; the library queried, not cached; the Live TV data plane in its own binary. Design `docs/superpowers/specs/2026-11-28-manager-load-design.md`. Revisit: drift that cannot be driven to zero; a starved pacer; Postgres point reads slowing passes.
