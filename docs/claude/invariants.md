# Clustarr record: Invariants

Moved verbatim out of CLAUDE.md on 2026-11-17 (owner: keep CLAUDE.md to the rules most tasks need). CLAUDE.md is the
short core and says when to read this file; new decisions, dated owner rulings and incident notes for this area are
recorded here.

## Invariants — do not break these

A guard name marked † is the one the plan gives a guard the test batch has yet
to write: the unify branch's waves were built implementation-first (owner,
2026-10-07), and `.superpowers/unify/progress.md` lists every deferred test.
Until the guard lands, review holds the invariant; drop the mark when it does.

- **A library kind is a row in Postgres, held to what the apiserver held it to**
  (ADR-0024, ADR-0030; design `docs/superpowers/specs/2026-11-26-library-store-design.md`,
  §9 for what was built). MediaFile, Episode, Album, Book, Audiobook, Issue and,
  since ADR-0030, Movie, Series, Artist, Author and Comic are no custom
  resources: the apiserver serves none of them (on talos the five of ADR-0030
  stay custom resources until the cutover runbook runs; no code reads them).
  A settings, Live TV, Plex, Search or BacklogSearch kind stays one: the line is
  who writes the kind and how many there are (ADR-0030 decision 2). Everything below
  that says "CR", "status" or "resource" holds for them in the library store.
  - **Read and write one through the seams a custom resource uses**: the
    manager's cache (`mgr.GetCache()`, fed by `library.ListerWatcher`), its
    client (`pkg/library/readwrite`) and `pkg/k8s.PatchStatus`. A client-go
    or dynamic client, a `ctrl.NewManager` or `client.New` that was not wired
    (`pkg/library/ctrlwire`, `test/librarytest` in a test), and a statement of
    the caller's own cannot see one, or write one without its rules.
    `TestAManagerServesAKindThatHasNoCRD`.
  - **A typed column is generated, never written** (typed-columns design,
    `pkg/library/typed.go`): `GENERATED ALWAYS AS (...) STORED` from the body, so it
    cannot drift; a column is kept only where a page, a join or an event reads it.
    A column that names an Event writes a `library.event` row in the write's own
    transaction (`typed_events.go`); the manager's leader relays them
    (`pkg/library/librelay`). A tool that inserts rows by hand (the copy) removes the
    event rows its inserts wrote (`Store.DropEventsAfter`).
    `TestACopyKeepsALargeStatusAndWritesNoEvents`.
  - **Each field manager writes only its share** (`pkg/library/ownership`,
    2026-12-01): the table declares, per kind,
    which `(manager, subresource)` writes which paths. The test suites hold
    every write to it: their store composes each one under the table beside
    server-side apply, and `CLUSTARR_OWNERSHIP_FINDINGS` collects what
    differs (a gate reads it empty). Production runs no observer: server-side
    apply judges its writes. The library is JSON only (the native storage was
    removed, owner 2026-12-02). A test client that names no field manager writes as the default
    owner, as the manager's client does. A repair or a tool writes as the
    manager that owns the fields, a person's intent annotation as
    `clustarr-ui`, never under a name of its own (`hack/transcoderetry`).
    `TestEveryCensusPathHasItsWritersShare`, `TestEverySchemaPathHasAnOwner`.
  - **A write follows the apiserver's rules by running its code**: defaults,
    pruning and value checks from the kind's schema, field ownership by
    `k8s.io/apimachinery/pkg/util/managedfields`, the status subresource's
    split, generation, finalizers, and a Conflict on a stale
    `resourceVersion`. The differential tests hold every kind to a real
    apiserver, write for write (`TestIssueWritesMatchTheAPIServer`,
    `TestEveryKindsWritesMatchTheAPIServer`); a change to the write path that
    they do not cover is not proven.
  - **A kind's schema is its CRD file under `pkg/library/schemas/`**, moved
    there by `make manifests` (`LIBRARY_RESOURCES`) and installed nowhere. A
    validation rule (`XValidation`) on a library kind is also written in Go in
    `pkg/library/validate.go`: the manager links no CEL, and a schema naming a
    rule that table lacks does not load.
  - **The change feed is in commit order by construction**: a write takes its
    version from its kind's row in `library.head`, in the table's trigger, and
    holds that row until it commits. Never give a write a version any other
    way (a sequence, the clock). `TestTheFeedIsInCommitOrder` fails with the
    lock gone.
  - **The manager is the only writer of status, in the database too**: the
    ui's role is granted an object's row, body and ownership records and not
    its status column (`TestTheDatabaseHoldsEachRoleToItsShare`); agents and
    cluster-plex read with a role that writes nothing, and no agent links
    `pkg/library/readwrite` or calls a `library.Store` writer
    (`TestAgentLinksNoManagerRegistration`, `TestAgentsCallNoKubernetesWriter`).
    The chart grants neither role unless `library.ui.role` and
    `library.readOnly.role` name one; by default every process shares the
    Cluster's app role and only the code holds the rule.
  - **An owner in Kubernetes cannot collect a row.** `readwrite.Collector`
    (the leader's) deletes the objects all of whose owners are gone; a kind
    that needs its children gone sooner than its sweep deletes them itself.
    `TestTheCollectorDeletesWhatItsOwnerLeftBehind`.
  - **The tables are a contract with cluster-plex**, which reads
    `library.mediafile`, `library.episode`, `library.head` and
    `library.change` with its own statements
    (`TestTheTablesAreTheContractClusterPlexReads` runs them). Change both
    repositories together.
- **The Live TV executor decides nothing and writes no Kubernetes object**
  (ADR-0025 part 8). `cmd/livetv` serves the tuner Config the manager's
  provider controller wrote as a plan record, whole or not at all, and says
  what it serves in a status record; a plan it cannot apply leaves the
  provider served as it was. Its only use of the Kubernetes API is `get` on
  the Secrets a plan names, under a namespace Role of that one rule
  (`TestTheExecutorReadsSecretsAndNothingElse`). It links no controller, no
  controller-runtime manager or cache and no library store, and the manager
  links no tuner, relay or executor (`TestTheExecutorLinksNoManagerCode`,
  `TestTheManagerLinksNoTuner`). No credential is ever in a plan or a status
  record (`TestAPlanCarriesTheWholeConfigAndNoCredential`).
- **The manager is the only writer of every CR and Secret** (ADR-0019). Agents,
  markers and transcode pods write no Kubernetes object: an agent's client is
  read-only (`k8s.ReadOnly`, which counts a refused write in
  `clustarr_agent_write_refused_total`; `TestAgentsCallNoKubernetesWriter`†), its
  generated role grants get, list and watch only, Secrets get only
  (`TestNoAgentRoleGrantsAWriteVerb`†), and markers and the transcode pods run
  with no ServiceAccount token at all. A worker answers its task in a record
  (`pkg/records`: Durable KV, compare-and-swap) or on the intake streams, and the
  manager incorporates the answer under its own field manager. Every lifecycle --
  an item, a MediaFile, a grab and its transfer, a scan, a list sync, a search,
  an indexer's health -- is a state machine in the manager's reconcile loop, and
  every task an effect it admits and routes (`app/dispatch`).
  One exception, outside clustarr's own processes: a `PlexCollection`'s status
  and its finalizer (`clusterplex.io/plex-collection`) are cluster-plex's,
  written under field manager `cluster-plex` (owner, 2026-11-10, the
  collections design's option A); its spec is the UI's, kubectl's or
  Terraform's. The manager writes three things of a PlexCollection, each
  under its own field manager, and all for `spec.recommended` (the
  recommender service design, 2026-12-16): `spec.members` of a declared
  collection (`catalog-recommend`, the keeper in `app/recommend/controller`);
  the collections it makes for that collection's rows, whole, created and
  deleted by the keeper, owned by the declared one and labelled
  `clustarr.io/recommend-family` (`catalog-recommend-rows`); and
  `status.recommended`, the rows as they stand, under `catalog-recommend-rows`
  too. A fourth since the design's §19 (2026-12-16): each person's
  collection of one that says `recommended.everyone`, created and deleted
  by the keeper, owned by the declaration and labelled
  `clustarr.io/recommend-everyone`, its labels, owner reference and spec
  but `members` and `labels` under `catalog-recommend-people`. That last is a second status writer on the kind: cluster-plex applies
  every other status field under `cluster-plex`, and neither names a field
  of the other's, so server-side apply keeps the two apart.
  A `PlexHubLayout`'s status is cluster-plex's the same way (2026-11-16,
  the hub layouts design); it has no finalizer.
  These two are legacy, and no kind joins them (owner, 2026-12-03: "Only
  clustarr should manage CRDs. Cluster Plex should attempt to look/appear
  faithful to a plex server"): cluster-plex holds no reconciler, informer,
  finalizer or status write for a `catalog.clustarr.io` resource, and
  clustarr's manager owns each end to end, reaching Plex through cluster-plex's
  API. `PlexUser` and `PlexSharing` (the 2026-12-02 plex users design, as
  amended 2026-12-03) are the manager's: `app/catalog/controller/plex/users`
  writes their status under `catalog` and PlexUser's finalizer
  (`catalog.clustarr.io/plexuser`), calling plex.tv directly on the owner's
  token in the plex-token Secret (ADR-0027's 2026-12-08 amendment); a
  `PlexInvite` has no status and no controller. The same controller
  creates a PlexUser, and nothing else, for a share nobody declared when
  a PlexSharing says `spec.adopt` (the recommender design's §19.3):
  labelled `clustarr.io/origin: adopted`, never updated or deleted by it
  afterwards. `PlexServer` and
  `PlexLibrary` (ADR-0032, 2026-12-16) are the manager's the same way:
  `app/catalog/controller/plex/server` writes their status under `catalog`
  and PlexServer's finalizer (`catalog.clustarr.io/plexserver`), and puts
  one whole declaration to cluster-plex's `/api/v1/config`; cluster-plex
  answers it and reads no resource.
- **One controller-writer per resource.** The sole exception is `MediaFile`, and
  the split is **spec versus status**, not status versus status, with both
  writers in the manager: `import-worker` creates the resource and owns
  `MediaFileSpec` (the observed path, size and fingerprint, plus the quality,
  revision, formatScore, matchedFormats and releaseType frozen at import),
  through the scan applier (`app/import/manager/scanapply`) and the downloads
  stage's import materialisation; `catalog` is the sole writer of all of
  `MediaFileStatus`, through the remediation loop, and additionally takes over `spec.sizeBytes`,
  `spec.modTime`, `spec.original` and `spec.sourceSizeBytes` once it incorporates a transcode swap —
  and `spec.path` too when the transcode landed under a new name and the
  source is gone (a container change or an explicit `spec.outputPath`, ruling
  R-11). A `replaceSource=false` result is not a swap and claims nothing.
  Both write with their own field manager, so the apiserver enforces the split
  rather than convention. (Until Phase C this file claimed `import` owned
  `status.file`/`status.probe` and `catalog` `status.quality`/
  `status.formatScore`. No such fields exist — `MediaFileStatus` is flat and
  the decided fields are spec, frozen at import per spec §8.4. Nothing had
  reconciled yet, so no code ever contradicted the claim.) Since ADR-0016 the
  per-file work is MediaFile status too: the manager's one remediation loop
  (`app/remediation`, controller `mediafile`) plans and writes
  `status.subtitles`, `status.transcode`, `status.graft` and `status.markers`,
  so `catalog` owns every `MediaFileStatus` leaf
  (`TestMediaFileStatusIsOwnedByCatalogAlone`†). Workers answer through records
  in Durable KV buckets (`clustarr-probes`, `clustarr-transcodes`,
  `clustarr-grafts`, `clustarr-subtitles`, `clustarr-markers`), written by
  compare-and-swap, and hold no MediaFile RBAC (`TestFoldedAgentsWriteNoPerFileWork`†).
  Only the loop watches MediaFile (`TestOnlyTheLoopWatchesMediaFile`†); the slim
  TranscodeProfile and SubtitleProfile reconcilers and `transcode-admission`
  are woken by the loop's and the ledger's signals. SubtitleRequest,
  TranscodeJob, AudioGraft and Download are deleted (cold turkey, 2026-10-07):
  no code names them (`TestNoCodeNamesTheFoldedKinds`†, `TestNothingNamesDownload`†).
- **All status writes go through `pkg/k8s.PatchStatus`** (server-side apply with a
  named field manager). `.Status().Update()` and `.Status().Patch()` are banned
  outside `pkg/k8s` and golangci-lint's forbidigo rule enforces it.
- **No `float32`/`float64` in `api/`.** controller-gen rejects them without
  `allowDangerousTypes`, and floats do not round-trip across API clients. Use
  `resource.Quantity` for decimals a human types (e.g. seed ratio `"2.0"`) and
  scaled integers for machine telemetry: `Milli` (thousandths, 23.976 fps →
  `23976`), `Centis` (hundredths), `Percent` (whole 0-100).
- **The manager couples through Kubernetes watches; agents couple through NATS
  only** (ADR-0019). The manager's one other outbound call is the post of
  the library to Plex (ADR-0027, 2026-12-02; off unless `--plex-library-url`):
  `app/catalog/controller/plexlibrary.Poster` is told of each pass of the
  remediation loop that ended well over a MediaFile, Movie, Series or Episode
  (`Reconciler.OnPassed`, chained in `internal/cli/manager`) and posts what
  moved to cluster-plex's `/api/v1/library` routes through `pkg/plexpush`. It
  only queues on the loop's side, writes no Kubernetes object and no library
  row, and runs no ticker. cluster-plex reads nothing of clustarr's under its
  `source: push`: data for Plex is a field of a posted document, never a
  resource or a table cluster-plex reads, and the guid rules are
  `plexlibrary`'s alone (the provider's, `ui/plex`). The Plex server's
  declaration (ADR-0032) is a second outbound call of the same kind: one
  `PUT /api/v1/config` through `pkg/plexpush` per PlexServer reconcile (off
  unless `--plex-library-url`), its answer written to the PlexServer's and
  PlexLibraries' status. The recommender's feed (the recommender service
  design, 2026-12-16; `app/recommend/controller.Feed`, off unless
  `--recommend-every`) is a third, and the only read: `GET /api/v1/activity`
  through `pkg/plexpush`, every 30 s, answers what each account played,
  marked and rated out of Plex's own tables (`metadata_item_views`,
  `metadata_item_settings`) after a cursor. That is Plex's data, which
  nothing else holds; the library's data is still posted and never read
  back. The feed writes no Kubernetes object: a person's signals are a
  record in `clustarr-recommend-signals`. The data service, in the manager,
  asks an agent one thing over the bus, `clustarr.rpc.recommend.search`
  (`LibraryService.DescribeLibrary`, 2026-12-31): which titles a typed
  description names; it writes nothing and waits a second. No agent and no ui code
  links `pkg/plexpush`'s client (the ui takes its two provider identifiers). An agent reads Kubernetes through a read-only cache, takes
  its tasks from JetStream and answers in records, on `CLUSTARR_INTAKE` (grab
  candidates, scan observations) and in RPC replies; JetStream's nak and term
  advisories reach the manager on `CLUSTARR_TASK_EVENTS`. NATS otherwise carries
  rate-limited or long-running work, RPC, the release firehose, scheduled
  delivery and KV caches.
- **An object store is an S3 bucket of blobs and a NATS KV index** (ADR-0029,
  2026-12-02; `pkg/events/objects`, the one implementation both buses bind).
  A blob is written once under a key of its own (`<escaped name>@<random>`)
  and never replaced; a `Put` writes the blob, then the record by
  compare-and-swap, then deletes the replaced blob; `SetMeta` and `Delete` are
  compare-and-swaps. So a record never names a blob being written, and a
  reader gets the bytes its record describes (the digest is checked at the
  read's end). `Watch`, `List` and `Info` read the index alone. Nothing writes
  either half except through `events.ObjectStore` (the cut-over's
  `hack/objects-to-s3` goes through it too). Guards: the contract suite over
  both buses, `pkg/events/objects`' tests, `TestEveryObjectStoreUserCarriesTheS3`.
- **Only the manager ensures the NATS topology** (`busconn.EnsureTopology`, and
  `busconn.KeepTopology` after a NATS restart), and the object stores' S3
  buckets, before their indexes: an index that exists names a bucket that does. `Subscribe` binds its durable and
  its dead-letter watcher and never creates either, so an older agent can never
  revert a newer topology (`TestEveryConsumerHasExactlyOneHome`†).
  The leader also spreads the JetStream leaders, which nats-server never
  moves once elected (`natsbus.Bus.BalanceLeaders`, `--nats-balance-leaders`;
  owner, 2026-11-03).
  - **Weights are measured, not declared:** a third traffic (appends or
    deliveries per second, an hourly EWMA), a third stored bytes, a third
    being one more RAFT group.
  - **When it runs:** a pass runs at the manager's start and once leader
    elections it did not ask for settle (the account's `LEADER_ELECTED`
    advisories: a NATS restart).
  - **How it moves:** account-level stepdowns to a named, current follower.
  - **What it can't move:** the meta leader needs the system account, which
    clustarr holds none of.
  - **Clients:** a durable whose leader moves ends a waiting pull with
    `ErrConsumerLeadershipChanged`, which the subscription loop treats as
    routine.
- **One domain per agent process.** `--domain` takes exactly one name; there is
  no `all` (`TestEveryAgentDeploymentRunsOneDomain`†).
- **Every container names its binary** (`pkg/binpath`); no image has an
  ENTRYPOINT (`TestEveryContainerNamesItsBinary`†).
- **No production code starts a process** but the usenet engine's `par2`
  (`pkg/download/usenet/repair.go`, `usenet.Par2Runner`) until par2go lands as a
  library; then only `pkg/par2child/exec.go`, whose only target is
  `os.Executable()` (ADR-0017; `TestNoProductionCodeStartsAProcess`†). The
  trailers agent's yt-dlp was the one other start (ADR-0023) until
  2026-12-02; it fetches in process now (`pkg/ytfetch`, ADR-0026): only
  `pkg/ytfetch` links kkdai/youtube, and only `app/trailers` links it
  (`TestOnlyTheFetcherLinksTheYouTubeClient`). **No test, test helper,
  script or `hack/` program
  runs the ffmpeg or ffprobe CLI either, and the test environment installs
  neither** (2026-11-26, owner: migrate *from* the command line):
  a test makes its media with `internal/testmedia` (a Spec is an ffmpeg
  command line on ffgo; `Remux`/`Mux` are `-c copy`, with a codec tag, an
  input format, a packet's bytes or its timestamp changed) and reads it back
  with `Inspect`, `Frames`, `Packets` and `ChannelRMS`, and an oracle is a
  recorded golden under `test/data/media-goldens` (`TestNoGoFileRunsFFmpeg`,
  `TestNoScriptRunsFFmpeg`, `TestTheTestEnvironmentHasNoFFmpegProgram`). The
  par2 CLI stays for `test/par2test.CreateSet`. What ffmpeg(1) did silently
  and a Spec must say: the layout an encoder takes (TrueHD and DTS want
  `5.1(side)`, DTS a bit rate), the `ENCODER` stream tag it wrote on what it
  encoded (which is what reads as another tool's transcode), and a muxer
  whose name the file's extension does not give ffgo (`Format: "flac"`).
- **Cap every status list** with `+kubebuilder:validation:MaxItems`. Unbounded
  lists in status are how operators melt etcd.
- **The scanner never guesses.** Unattributable files go to
  `LibraryScan.status.unmatched` with the reason, never a speculative item.
- **The UI never writes status** and owns no CRD. User actions patch spec,
  create short-lived resources, or -- since the settings CRUD design
  (`docs/superpowers/specs/2026-09-24-settings-crud-design.md`) -- create,
  patch and delete the ten Settings kinds (RootFolder, QualityProfile,
  MetadataProvider, Indexer, IndexerProxy (2026-09-30), DownloadClient,
  SubtitleProvider, SubtitleProfile, TranscodeProfile, and ImportList from
  the Import Lists page) and create or patch the Secrets their
  credentials live in, never reading one (the role grants no get, list or
  watch on secrets) -- and, since Add New
  (`docs/superpowers/specs/2026-09-29-add-new-design.md`), create a Movie,
  Series, Artist or Author with spec only, named by `pkg/names` as
  import names it (the role's `create` on those four) -- and, since the
  Collections page (`docs/superpowers/specs/2026-11-10-plex-collections-design.md`),
  create, replace the spec of (a JSON patch testing `metadata.generation`)
  and delete a PlexCollection, whose status and finalizer are
  cluster-plex's -- and, since the Hubs page
  (`docs/superpowers/specs/2026-11-16-plex-hub-layouts-design.md`), create,
  patch `spec.hubs` and the `catalog.clustarr.io/hubs-reset` annotation of,
  and delete a PlexHubLayout, whose status is cluster-plex's. So anything
  the UI does, `kubectl` can do.
- **The UI may hold a bus connection for reads plus three requests.** `cmd/ui`
  (`internal/cli/ui/bus.go`) calls `busconn.Connect` and passes
  `Bus.ObjectStore(...)` into `ui.Options.Artwork` to serve `/art` (indexed by a
  read-only watch, `pkg/events/objindex`, which also feeds the SSE `art`
  event); closures over KV `Get` alone for the Plex provider's extended
  documents (`clustarr-metadata-extended`), a transfer's and a transcode's
  progress (`clustarr-progress`) and an import's detail (`clustarr-imports`);
  and three requests, `ui.Options.MetadataSearch`, bound to
  `clustarr.rpc.catalog.metadata.search` (Add New, 2026-09-29),
  `ui.Options.MetadataLookup`, bound to `clustarr.rpc.catalog.metadata.lookup`
  (the audiobook add's author by ASIN, 2026-11-10, the non-video design's
  D11; `requestIdempotent` as the search), and `ui.Options.PlexExtras`,
  bound to `clustarr.rpc.catalog.metadata.extras` (2026-10-06), so the ui
  never holds a requester and can ask nothing else --
  `TestUINeverWrites` bans `Request`, `Publish` and `Serve` anywhere in `ui/`.
  `ui/` still never imports `pkg/k8s`.
  `TestUINeverWrites`' AST guard extends its banned-selector list with every
  object-store write method (`Put`, `PutBytes`, `UpdateMeta`, `Seal`,
  `AddLink`, `Purge`) so a NATS write is caught the same way a Kubernetes
  write already is — the connection is read-only by construction, not by
  omission.
- **Artwork objects have two writers split by variant, the same discipline
  as spec versus status on MediaFile.** (Since 2026-12-31 there
  is a third variant with a writer of its own: `upload`, an image a person
  uploaded, stored by the manager's data service,
  `pkg/data/dataserver/artwork.go`, as `<kind>/<uid>/<sha256>/upload`, whole
  and with no widths, never replaced, and removed by it once no override
  names it and it is an hour old. It is a source the gateway reads
  (`upload:<kind>/<uid>/<sha256>` in an override), never an image served as
  the item's.) (Since ADR-0029's amendment of
  2026-12-02 each also writes its variant's responsive widths, `original-w185`
  and so on, and every artwork write goes through
  `app/catalog/artwork/sizes.Write`, which names the blob for its size and
  digest and converts a WebP.) The metadata gateway (agent
  `metadata`) is the sole writer of `original` objects and their metadata; the
  renderer (agent `catalog`) is the sole writer of `overlay` objects and theirs
  (Movie and Series only). Neither writes status since ADR-0019: the manager's
  item keys render `status.artwork` (under `k8s.ManagerCatalogMetadata`) and
  `status.overlay` (under `k8s.ManagerCatalogArtwork`) from the objects'
  metadata, read through the manager's own `objindex`. Neither writer reads,
  writes or deletes the other's variant. Each `Put` sends the variant's
  complete header and metadata set (`artwork.ObjectMeta`), and `SetMeta` is the
  owner's alone, under its per-item lock. No code creates object links
  (`TestNoObjectLinks`†). The ui watches the bucket read-only
  (`pkg/events/objindex`). The reaper (the manager's, leader-only) is the only
  code that deletes both; the manager's object-store maintenance loop
  (`app/maintenance`, ADR-0020 §5) purges orphan chunks in every store.
  **Each writer has a compact variant beside its regular one** (the
  compact-posters design, 2026-11-27; owner, 2026-11-28: "Approve the
  design"): `compact` is the metadata gateway's, the twin of a titled
  `original` with the logo in the larger box, drawn in the fetch that draws
  the original and stored before it, and deleted with a poster that is no
  longer titled or is dropped; `overlay-compact` is the renderer's, the same
  badges in the profile's compact geometry (`spec.compactGeometry`,
  `overlay.CompactTemplateSpec`), drawn on `compact` when the item has one
  and on `original` when not, in the render task that settles `overlay`, and
  cleared with it. `events.KnownArtworkVariant` is the one enumeration.
  What must hold: **a regular `original` or `overlay` keeps its bytes for
  the same inputs** -- the compact draw is on a copy of the canvas
  (`TestFetchTitled_StoresCompactAndLeavesOriginalAlone` pins the digest,
  `TestDrawTitled_RegularUnchanged` the pixels), `TitleVersion`,
  `RenderVersion`, `InputsDigest`, `ProfileHash` and `status.overlay` do not
  see the compact rendition (its own versions are `CompactTitleVersion` and
  `overlayplan.CompactRenderVersion`, its own digest
  `overlayplan.Compact.InputsDigest`), since a new regular digest is a new
  poster URL and Plex refreshes the item. No status field records a compact
  object: the plan fetches a titled poster whose twin's mark is not its
  source's (`Source.CompactMark`), and the overlay stage asks for a render
  when the compact overlay's `Clustarr-Rendered-From` is not the plan's.
  The ui's pages never show one and raise no art event for one
  (`TestACompactObjectRaisesNoArtEvent`).
  A profile edit that moves only the compact template
  (`spec.compactGeometry`) wakes its namespace's items through the overlay
  stage's source S41 (`app/remediation/artwork/overlaysource.go`): the
  OverlayProfile controller compares `status.overlay` and cannot see it.
  The compact digest carries `RenderVersion` as well as its own version.

- **A recommended declaration's `status.recommended.people` is the keeper's
  people manager's** (`k8s.ManagerCatalogRecommendPeople`, field manager
  `catalog-recommend-people`; personal collections design, 2026-12-30). It
  says, for each person, `Listed` or `Waiting` with a count of evidence, of
  liked titles and of picks, and it is written only when it changes. The
  same manager owns each person's collection's spec but its members
  (`catalog-recommend`'s) and its labels (`catalog-recommend-rows`'s): one
  apply per manager per reconcile, each a complete declaration of its own
  fields. The status holds counts and names, never a title or a profile
  value. Guard: `TestThePeoplesStatusIsWrittenOnlyWhenItChanges`.
- **The keeper never reads "not read" as "no evidence".** It reads the people
  and what is known of their evidence as one reading (the `gate`,
  `app/recommend/controller/collections.go`), and a keeping asks only that
  reading, never `Catalog.Indexed` again as it goes. While the reading cannot
  say where a person stands, nothing of theirs is made, emptied or deleted:
  no complete catalog pass has been through the library, a signals record
  does not decode (a read that fails, fails the keeping:
  `signals.AllCounted`), or the person is below the bar with evidence on a
  title the index could not place (`Catalog.Unplaced`). The index is not
  replaced by a pass with many failures, by one that found no title on the
  server, or (twice running) by one that found under half of what it holds.
  A new caller that deletes or empties on a person's absence or on a count
  of zero must take the gate, not a second look. Guards:
  `TestWhileTheCatalogHasNotBeenThroughTheLibraryTheKeeperNeitherMakesNorDeletes`,
  `TestAPassWithManyFailuresLeavesTheIndexItHad`,
  `TestACatalogPassThatEndsDuringAKeepingEmptiesNothing`,
  `TestARecordThatDoesNotDecodeIsNotAPersonWhoIsGone`,
  `TestARecordThatCannotBeReadFailsTheKeeping`,
  `TestATitleTheFirstPassCouldNotPlaceIsNotMissingEvidence`,
  `TestAPassThatFindsTheServerEmptyOrHalfGoneDoesNotReplaceTheIndex`.
- **A topic is a Plex label `Clustarr-topic-<slug>`, written by cluster-plex,
  and its slug is computed in two repos that must agree.** The slug is the
  lower-cased topic with only its letters and digits
  (`pkg/recommend/topics.Slug`, `Label`; cluster-plex
  `pkg/plex/collections/topics.go`). The users controller excludes the label
  of each avoid whose slug is the slug of a topic a live PlexCollection
  declares, after the row labels, under the cap of 64; a recommended
  collection takes no topics (CRD rule). A change to either function changes
  what a share hides. Guards: `TestSlugAndLabel` and `TestMatch` here;
  `TestTopicLabelIsClustarrsLabelByteForByte` there;
  `TestAnAvoidedTopicOfALiveCollectionIsExcludedOnMoviesAndTV`,
  `TestTheOwnersShareIsNeverGivenATopicExclusion`.
- **A person's profile is never logged, never a span attribute, never a
  metric label and never in a status.** It is in the signals record
  (the manager's feed writes it) and on the person's PlexUser or the owner's
  PlexSharing, and the recommend agent reads the record; a due record keeps
  its digest only (`recommend.ProfileDigest`). **Sex, region, politics and
  notes are read by the model alone**: they change no score, no candidate
  set and no label (`TestTheDeclaredFieldsOfAnotherKindMoveNothing`). Only
  likes, avoids and the birth year act on anything. Guards:
  `TestNoProfileFieldIsLogged` (the media server's profile resource),
  `TestAProfileIsInNoLogLineNoAddressAndNoRefusal` (the ui),
  `TestOnlyWhatWasDeclaredIsTold`. No test holds the span, metric and status
  halves: `TestNoProfileInASpanMetricOrStatus`†.
- **The recommender's feed reads the import lists' items and writes nothing
  to them.** It reads `clustarr-importlist` (`events.BucketImportList`, the
  ImportList controller's remembered items) through
  `importliststate.LoadItems` for every ImportList with `spec.plex`, and
  takes who asked from each item's `requestedBy`; the watchlist titles it
  finds go into a person's signals record as wanted. Guard:
  `TestWhatPeopleWantIsWhatTheirWatchlistsHoldOfTheLibrary`.
