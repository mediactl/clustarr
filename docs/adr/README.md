# Architecture decision records

Each ADR records one decision the design of record
(`docs/superpowers/specs/2026-09-18-clustarr-design.md`, §19) rests on: the
context, the options weighed, the decision and its consequences. The spec says
*what* Clustarr does; an ADR says *why this and not the alternative*, so a
later change can tell whether its premise still holds.

## Index

Wave U (2026-10-07) renamed the internal *arr names to domain names, cold turkey; ADRs keep the names they were written with -- read them through docs/superpowers/specs/2026-10-07-unbranded-names-design.md §6.

| ADR | Decision | Status |
|---|---|---|
| [0001](0001-nats-jetstream-for-events-and-work-queues.md) | NATS JetStream is the event bus and the distributed work queue | Accepted, 2026-09-18 |
| [0002](0002-gpl-3-0-licence.md) | The project is licensed GPL-3.0 | Accepted, 2026-09-18 |
| [0003](0003-release-index-sqlite-fts5.md) | The release index is SQLite FTS5 on an RWO volume, behind a Store interface | Superseded by ADR-0010, 2026-09-24 |
| [0004](0004-one-cr-per-human-visible-unit.md) | One custom resource per human-visible unit, one controller-writer per resource | Superseded by ADR-0016, 2026-10-06 |
| [0005](0005-transcodes-as-batch-jobs.md) | Transcodes run as batch/v1 Jobs gated by suspend and slot budgets | Superseded by ADR-0009, 2026-09-24 |
| [0006](0006-single-rwx-data-volume.md) | Storage is one RWX volume at `/data`, TRaSH layout, hardlink-else-copy | Accepted, 2026-09-18 |
| [0007](0007-single-replica-metadata-gateway.md) | The metadata gateway is a single replica that owns all outbound provider clients | Accepted, 2026-09-18 |
| [0008](0008-delay-profile-grab-semantics.md) | Grab semantics are Radarr-shaped delay profiles on scheduled messages, with a keep-best pending record and a grab lease | Accepted, 2026-09-18 |
| [0009](0009-transcode-worker-pools-over-jetstream.md) | Transcodes run on per-profile-per-hardware-class worker-pool Jobs fed by a JetStream work queue (supersedes 0005) | Accepted, 2026-09-24 |
| [0010](0010-release-index-engine-selectable.md) | The release index engine is selectable: SQLite FTS5 by default, Postgres FTS via CloudNativePG for a multi-replica index domain (supersedes 0003) | Accepted, 2026-09-24 |
| [0011](0011-artwork-in-jetstream-object-store.md) | Artwork lives in a JetStream object store, one bucket, two writers split by variant | Accepted, 2026-09-24; the JetStream object store superseded by ADR-0029, 2026-12-02 |
| [0012](0012-plex-provider-on-the-ui-service.md) | The Plex Metadata Provider is served read-only by the ui service, unauthenticated per protocol, and must not be publicly exposed | Accepted, 2026-09-24 |
| [0013](0013-per-service-controllers-until-production.md) | Controllers stay one Deployment per service until production ready, then unify into one manager (design recorded, deferred) | Superseded by ADR-0018, 2026-10-06 |
| [0014](0014-download-working-areas-on-the-shared-volume.md) | Download working areas live on the shared data volume (`scratch.path`, `publishDir`), not on node-local scratch; the single shared volume stays the pattern for both engines | Accepted, 2026-09-24; amended 2026-10-15 |
| [0015](0015-no-cuda-image.md) | There is no CUDA image: nvidia pools run the transcoder image, the NVIDIA container runtime injecting the driver's libraries (NVENC, NVDEC, CUDA) from the host | Accepted, 2026-10-01 |
| [0016](0016-per-file-work-is-mediafile-status.md) | Per-file work (subtitles, transcode, graft) is MediaFile status written by one remediation loop; SubtitleRequest, TranscodeJob and AudioGraft go, Download stays (supersedes 0004) | Accepted, 2026-10-06 |
| [0017](0017-no-external-media-programs.md) | No image ships or runs ffmpeg, ffprobe or par2: probing, decoding, subtitle extraction and par2 run as libraries; par2 in a re-exec'd child of the agent (the par2 half waits on a par2go release) | Accepted, 2026-10-06 |
| [0018](0018-manager-agents-and-ui.md) | One manager runs every reconciler; workers run as one agent per domain (cmd/agent), with the ui, markers and transcode as their own binaries; agents autoscale without KEDA (supersedes 0013) | Accepted, 2026-10-06 |
| [0019](0019-agents-never-write-kubernetes.md) | The manager is the control plane: every lifecycle is a state machine in its reconcile loop, it routes and admits every task, and it is the only writer of every CR; agents execute tasks, report over NATS and never write the Kubernetes API; the Download kind is removed, a grab is an entry in its owner's status and converges with its transfer, and the blocklist lives in the release index (reverses 0016's "Download stays") | Accepted, 2026-10-07 |
| [0020](0020-nats-client-resilience.md) | NATS client resilience: graceful drain (`Bus.Drain`, responders drained, `busconn.Shutdown` then `nc.Drain`), explicit pending limits on every core subscription, slow consumers shed and alerted (not readiness), request errors classified, object store chunk size per store and orphan purge over every store, reconnect backoff with jitter; implemented in Wave N (2026-10-07) | Accepted, 2026-10-07 |
| [0021](0021-object-stores-self-describing-no-links.md) | Object stores hold self-describing objects under deterministic names, never links: one metadata builder per store, the complete map on every `Put` and `SetMeta`, readers decide from metadata and `Get` only for bytes; fingerprints gain metadata (built in Wave N, 2026-10-07) | Accepted, 2026-10-07 |
| [0022](0022-plex-music-metadata-through-nfo-files.md) | Plex reads clustarr's music and audiobook metadata from Kodi-shape `artist.nfo`/`album.nfo` the manager renders (`pkg/nfo`, the item key's `nfo` stage under `catalog-nfo`) and the import agent writes (`import-nfo`, answering in `clustarr-nfo`), never over a file it did not write; the custom-provider music roots stay behind `--plex-music-provider` until a PMS build accepts types 8, 9 and 10 (every build through 1.43.5.11079 refuses them) | Accepted, 2026-11-10 |
| [0023](0023-trailers-fetched-with-yt-dlp.md) | An item Plex has no trailer for gets one from the page TMDB or TheTVDB names: an optional `agent --domain=trailers` fetches it with yt-dlp (the one outside program clustarr runs, in the `trailers` image alone), joins it in process and keeps it under the root folder at `.clustarr/trailers/`; the provider's extras route answers the file to Plex | Accepted, 2026-11-17; decision 3 (yt-dlp, the `trailers` image) superseded by ADR-0026, 2026-12-02 |
| [0024](0024-library-kinds-are-rows-in-postgres.md) | A kind a controller creates (MediaFile, Episode, Album, Book, Audiobook, Issue) is a row in a required Postgres library store, read and written through the seams the manager already has; a kind a person declares stays a custom resource | Accepted, 2026-11-26 |
| [0025](0025-manager-work-proportional-to-change.md) | The manager works in proportion to what changed: reconciliation resumes from persisted progress and per-input cursors, one pacer audits the library at a fixed rate, the library is queried and not cached, derived state is maintained, and the Live TV data plane leaves the control plane | Accepted, 2026-11-28 |
| [0026](0026-trailers-fetched-in-process.md) | A trailer's page is fetched in process (`pkg/ytfetch`): upstream kkdai/youtube asking as yt-dlp's `visionos` client, whose stream addresses carry no challenge, for 1080p H.264 and AAC; no production code starts a process but the par2 child, and the trailers agent runs on the native image; yt-dlp's JavaScript solver waits on a kkdai/youtube hook (supersedes 0023's decision 3) | Accepted, 2026-12-02 |
| [0027](0027-the-manager-posts-the-library-to-plex.md) | The library is posted to cluster-plex, which reads nothing of clustarr's: a file's document (path, tracks, markers, sidecars, and the chain of items it is on with the guids the provider answers) goes to `PUT /api/v1/library/files/{id}`, items' ratings and refreshes and a sync beside it, and Plex's own rows, stamped with the file's id and the document's version, are the only record (`pkg/plexpush`, `app/catalog/controller/plexlibrary`). The manager's outbound calls that are not Kubernetes or NATS are this one and, since the 2026-12-03 amendment, the PlexUser reconciler's: Plex's own API, and plex.tv called directly on the owner's token since the 2026-12-08 amendment. The poster hangs off the remediation loop's passes (`Reconciler.OnPassed`); off by default, and not yet run against cluster-plex | Accepted, 2026-12-02; amended 2026-12-03, 2026-12-08 |
| [0028](0028-the-manager-is-the-data-layer.md) | The manager is the data layer: `pkg/data` is the byte face of its own client (the store, the byte cache and the index tables, unchanged), served as `clustarr.data.v1` on gRPC with selectors, search, order, pages, writes of the main resource and a Watch that carries each change's new value; a kind is a row or a custom resource and a caller cannot tell; phases after the first publish each custom-resource change as a JetStream message carrying the object (lifecycles as durable consumers, agents handed their task's data and reading neither the apiserver nor the database), move the ui onto the wire and add SQLite | Accepted, 2026-12-02; phase 1 built on `feat/data-service` |
| [0029](0029-object-stores-in-s3-records-in-nats-kv.md) | An object store's bytes are blobs in S3 (the chart's SeaweedFS: three masters, volume servers and filers on the control planes, its S3 API alone), each written once and never replaced; its records are a NATS KV bucket per store (`<store>-index`) that its watch, list and info read; one implementation (`pkg/events/objects`) over both buses; the orphan purge takes unnamed blobs and hollow records (supersedes 0011's JetStream object store and 0020 §5's chunk sizes) | Accepted, 2026-12-02 |
| [0030](0030-declared-item-kinds-are-rows-in-postgres.md) | Movie, Series, Artist, Author and Comic, which the ui, import lists and the scanner create and no one applies by hand, are rows in the library store like the six (amends 0024's last clause and 0025's "Movie and Series return to plain informers"); settings, Live TV and Plex kinds stay custom resources; cluster-plex's push cutover (0027) comes first; a cold copy with an off-cluster dump kept as the way back | Accepted, 2026-12-03 (built, not deployed) |
| [0031](0031-direct-downloads-and-library-genesis.md) | A third transfer protocol, `direct`: one file fetched over HTTP(S) from ordered sources named by a manifest the index agent builds (`pkg/download/direct/manifest`), run by a new agent domain `direct-engine` from `DownloadClient.spec.direct` (one engine a client, public addresses only); Library Genesis is its first indexer, `Indexer.spec.libgen` (`pkg/libgen`: the base URL a person gives and, with no mirrors named, the alternative domains that site's own home page lists, kept in `status.mirrors`; the tree names no mirror since the amendment of 2026-12-29; e-books and comics, no audio category) | Built, 2026-12-08, on the owner's request; the rulings are the implementer's; amended 2026-12-29 (owner: no built-in addresses, mirrors read from the site) and 2026-12-30 (owner: the site's addresses are placeholders in the tree and its history); not deployed, kind proof owed |
| [0032](0032-plex-configuration-is-clustarr-resources.md) | Plex's server settings and libraries are typed clustarr resources (`PlexServer`, one; `PlexLibrary`, one per library, naming RootFolders), Plex's providers derived from them; the manager puts one whole declaration to cluster-plex's `/api/v1/config`, which stores it and applies it with its provisioner; the values path stays for installs without clustarr and is replaced wholesale by a declaration; nothing is deleted from Plex; workloads stay in Helm; PlexCollection and PlexHubLayout follow later | Accepted, 2026-12-16 (Phase 1 being built) |
| [0033](0033-databases-declared-to-cloudnative-pg.md) | The manager may declare its databases to CloudNativePG (`postgres.cnpg.enabled`, and `cluster-plex.postgres.cnpg.enabled` for Plex's): the chart renders a declaration, `manager postgres declare` applies the Cluster, roles and databases and adopts what is there without changing it, and a database it creates comes with its schema as init SQL, the migration written down; nothing is deleted, and the migration in Go stays the upgrade | Accepted, 2026-12-30 |
| [0034](0034-recommendations-from-a-linear-engine-on-public-ratings.md) | A person's recommendations are made by an engine with no language model in it: one linear item-to-item model read two ways (RP3beta and EASE, fused by the length of the person's history), trained in Go on public ratings each instance fetches for itself (MovieLens 32M, off by default), one model a library, kept as one flat binary file of each title's strongest weights; named sources behind one join by scaled score (0.9 crowd and 0.1 content; a title the dataset has no row for by the provider's votes), lists made ahead and served by read and filter, after Gorse's shape; content is a table in the same file, made from the catalog's facts where there is a crowd model and from an embedded text card (nomic-embed-text, vectors in a flat object) where the kind has no dataset; pgvector evaluated and not used, and every vector method put forward kept with its measurement in the vector record; models in an object store, lists in NATS KV, trained and scored by the recommend agent; the language model is given one packet of the first 25 and may only nudge it within a limit | Accepted, 2026-12-31 |
| [0035](0035-a-served-model-is-a-clustarr-resource.md) | A served language model is a `Model` in `clustarr.io`, a settings kind managed in the ui: the manager runs it as a StatefulSet of one `llama-server` pod or none, with a claim for its weights, behind one headless Service of the chart, after KubeAI's shape; demand is a hold, a key a caller keeps fresh in `clustarr-progress`, and the manager wakes a held model, stops one nothing has held for `sleepAfter`, and takes its own hold ahead of a turn it can foresee; a caller is answered only when the model is ready and has counted its hold, inside a deadline; callers reach the model directly; when and where it runs are the resource's fields. Not built | Accepted, 2026-12-30 |
| [0036](0036-a-models-engine-is-clustarrs-own-server-on-yzma.md) | A Model's engine is `cmd/model`, a Go server of clustarr's own that calls llama.cpp through yzma (purego and libffi, no cgo, no `llama-server` process): one goroutine owns the context and packs every slot's tokens into one batch, the chat template, tool-call formats and grammars are clustarr's, and the kind names settings where it carried arguments. What a model is for is read from its weights: a file that names a pooling is an embedding model and answers `/v1/embeddings`, any other answers `/v1/chat/completions` | Accepted, 2026-12-31 |

Refinements that did not change a decision are recorded in the spec, not here:

- **0004:** the one sanctioned exception is `MediaFile`, split spec versus
  status between import and catalog (amendment §A1.3 erratum), and the
  one cross-service status field is `Download.status.import`, owned by
  import.
  (As built on the unify branch, 2026-10-07: both MediaFile writers are in the manager, and
  `Download.status.import` went with the Download kind, ADR-0019.)
- **0008:** the lease bucket has no TTL. The grab path reclaims a lease whose
  holder Download is terminal, being deleted, or missing for ten minutes, and
  re-enters one it holds itself (gap fix X4a, spec §5 and §8.2).
- **0008:** under ADR-0019 the delay profile and the keep-best pending grab are the owning
  item's state machine in the manager (`status.pendingGrab`); the KV grab lease and
  `clustarr-pending` retire, because one reconcile per owner serialises grabs (2026-10-07).
- **0005:** TranscodeJob is gone (ADR-0016); ADR-0009's worker pools remain.
- **0009:** under ADR-0016 the remediation loop admits transcodes from
  `MediaFile.status.transcode` rather than from TranscodeJobs, and is the one
  writer the transcode controller was; the pools, the JetStream queue and the task lease are
  unchanged.
- **0009:** pool Jobs run `/usr/bin/transcode` from the `native` image, component
  `transcode` (2026-10-06, ADR-0018).
- **0010:** the index agent stays at one replica with `Recreate` under Postgres too, until
  indexers share a KV limiter (2026-10-06, ADR-0018).
- **0011:** 2026-10-07: no object links; objects carry versioned metadata; the
  ui indexes the bucket by watch; the reaper audits and purges orphan chunks
  (`docs/superpowers/specs/2026-09-24-index-artwork-ratings-plex-design.md` §B,
  amended 2026-10-07).
- **0015:** the transcoder image is now the `native` image, which also carries the agent and
  markers (2026-10-06, ADR-0018).
- **0016:** as built (2026-10-07): each remediation's records live in one Durable KV bucket;
  segment analysis and markers are fenced by their inputs, not a loop-issued sequence; the
  admission ledger rebuilds through the APIReader with a status selectable field, which the
  apiserver accepts on 1.37, so no label fallback is built; user intent is nonce annotations for
  one-shot actions and value annotations for standing preferences; planner failures are
  per-planner conditions present only while failing, with conditions MaxItems 12.
- **0024, 0025:** ADR-0030 (accepted 2026-12-03, built, not deployed) moves Movie, Series, Artist, Author and Comic into the library store too. Until the talos cutover (`docs/runbooks/declared-kinds-into-postgres.md`) runs, those five are custom resources there; in the code, 0024's "a kind a person declares stays a custom resource" now holds for the settings kinds only, and 0025's "Movie and Series return to plain informers" no longer holds: no informer of an item kind exists.
- **0016, 0019:** under ADR-0024 (2026-11-26) "MediaFile status" and "every CR" read as the
  library store's row for MediaFile, Episode, Album, Book, Audiobook and Issue: the one
  remediation loop still writes per-file work, the manager is still the only writer of status,
  and an agent still writes nothing, now in either store (`pkg/library/readwrite` is linked by
  no agent). The ownership records are kept, in the row, where ADR-0024's Decision said they
  would go: the store runs the apiserver's own field-ownership code (design §9).
- **0016:** its "These stay resources: Download" is reversed by ADR-0019 (2026-10-07); the
  rest of 0016 stands. A grab now lives in its owning item's status, not on the MediaFile,
  for the reasons 0016 gave for not folding Download into per-file work.
- **0016:** 2026-10-07, the owner: cold turkey, no migration. The three folded kinds are
  deleted right after the waves that replace them, with no adopting release; the live
  cluster's objects are removed by hand (`docs/runbooks/unify-cold-cutover.md`) and their
  history is not kept. The Consequences bullet about a copying release no longer holds.
- **0018:** "Every Go binary is UPX-packed" no longer holds: the owner had the manager
  unpacked on 2026-11-04, the ui on 2026-11-16 and the `native` image's agent, markers and
  transcode on 2026-12-01, because a packed binary is wholly resident, unevictable memory in
  every pod. No image packs a binary; staged shared libraries are still stripped.
- **0019:** 2026-10-07, the owner: cold turkey, no migration. Download is deleted once nothing
  creates or reads it (after waves A4-A6), with no adopting release, export or rollback; the
  live cluster's Downloads and their blocklist labels are an accepted loss
  (`docs/runbooks/unify-cold-cutover.md`).

## Writing one

- Number it with the next free four-digit number and a kebab-case title:
  `0009-short-decision-title.md`. Numbers are never reused, even for a
  rejected ADR.
- Use the sections every existing ADR uses: a **Status** line, then
  **Context**, **Decision**, **Alternatives considered**, **Consequences** and
  **Revisit triggers**.
- Add a row to the index above in the same commit, and a one-line summary to
  the spec's §19 if the decision is architectural.
- Carry the GPL-3.0 posture of ADR-0002 into anything that ports upstream
  code: name the source and the commit it was taken from.

## Lifecycle

An ADR's **Status** line is the only part that changes after it is accepted.
The body is a record of what was known at the time; do not rewrite it to match
later events.

| Status | Meaning |
|---|---|
| Proposed | Written and under review. The code does not rely on it yet. |
| Accepted, *date* | The decision in force. |
| Rejected, *date* | Considered and declined; kept so the question is not reopened blind. |
| Deprecated, *date* | No longer applies and nothing replaces it (the feature went away). |
| Superseded by ADR-NNNN, *date* | A later ADR reverses or replaces the decision. |

To supersede an ADR:

1. Write the new ADR. Its Context names the ADR it replaces and says what
   changed: a premise that no longer holds, or a revisit trigger that fired.
2. In the same commit, change the old ADR's Status line to
   `Superseded by ADR-NNNN, <date>`, leaving its body untouched, and update
   both rows of the index.
3. Update the spec's §19 summary and every passage that cited the old
   decision, so the spec and the ADRs never disagree.

A partial change, one that keeps the decision but alters how it is carried
out, is not a supersession: record it in the spec and, if it is worth
knowing when reading the ADR, as a one-line refinement under the index.
