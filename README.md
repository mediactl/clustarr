# Clustarr

Clustarr is a media stack built for Kubernetes. It manages a media collection end to end: it
tracks what you want, finds releases on indexers, downloads them over usenet, BitTorrent or plain
HTTP, imports and names the files, transcodes them to one playback standard, fetches subtitles and
keeps Plex in step with the result. It covers movies, series, anime, music, books, audiobooks and
comics, and it carries Live TV from IPTV providers.

It is one Go module that builds six binaries. One manager holds all the control logic. Workers do
the slow and heavy work and report back over NATS JetStream; they never write to Kubernetes.
Settings are custom resources, the library is rows in Postgres, and a server-rendered web UI is a
view over both.

> **Pre-alpha.** Every API is `v1alpha1` and changes without a migration path. See
> [Status](#status) for what is proven and what is not.

## Contents

- [What it does](#what-it-does)
- [Status](#status)
- [Architecture](#architecture)
- [Binaries and images](#binaries-and-images)
- [Resources](#resources)
- [Installing](#installing)
- [Using it](#using-it)
- [Development](#development)
- [Repository layout](#repository-layout)
- [Documentation](#documentation)
- [Lawful use and trademarks](#lawful-use-and-trademarks)
- [Licence](#licence)

## What it does

| Area | What Clustarr does |
| --- | --- |
| **Library** | Tracks movies, series and episodes, artists and albums, authors and books, audiobooks, and comics and issues. Scans root folders for what is already on disk and never guesses: a file it cannot attribute is listed as unmatched for a person to resolve. |
| **Search and decisions** | Quality profiles built on a strict subset of the TRaSH Guides, delay profiles, RSS matching, backlog search and interactive search, for single releases and for season packs. |
| **Indexers** | Torznab and Newznab indexers and Cardigann definitions (a bundled corpus plus your own). Releases seen on RSS are kept in a local release index, with its blocklist. |
| **Downloads** | Three embedded engines and no external download client: BitTorrent, usenet (NNTP, yEnc, PAR2 repair, unpacking) and direct HTTP. A grab is an entry in its item's status. |
| **Import** | Completed downloads are imported by hardlink or atomic rename and named in a Jellyfin, Plex, Emby or Kodi dialect. Import lists add items from Trakt, Plex watchlists, TMDB, MDBList, Letterboxd, IMDb exports, custom RSS or JSON feeds, or a language model you host. |
| **Transcode** | One fixed standard, run in process on FFmpeg 9: HEVC in MP4, an AAC stereo track and a Dolby surround track per language, subtitles as `.srt` sidecars. Worker pools run on CPU, NVIDIA or Intel hardware; the output is verified before it replaces the original. |
| **Subtitles** | Searches providers, scores candidates, fetches and post-processes them, and extracts embedded tracks. |
| **Markers** | Detects intros and credits so Plex can offer to skip them. |
| **Plex** | Serves Plex a custom metadata provider. With [cluster-plex](https://github.com/mediactl/clusterplex) it also posts the library to Plex and declares Plex's server settings, libraries, collections, hub layouts, users, shares and invites as resources. |
| **Live TV** | Turns an IPTV subscription's playlist into tuners Plex can add as DVRs, with planned channel lineups and guides. |
| **Recommendations** | Builds per-person recommendation rows from what each person played and rated, using a language model you host. |
| **Web UI** | Library, activity, downloads, settings, Live TV and Plex pages, installable as a web app. Books and comics are also served to reader apps over OPDS. |
| **Operations** | Prometheus metrics, OpenTelemetry traces, Grafana dashboards, and queue-driven agents that scale to zero without KEDA. |

Clustarr takes its domain logic from the projects that already got it right: release parsing,
quality decisions and naming from Radarr, Sonarr, Lidarr and Readarr, indexer definitions from
Prowlarr, subtitle scoring from Bazarr, and its quality model from the TRaSH Guides. That is why
it is licensed GPL-3.0 (see [Licence](#licence)).

## Status

Clustarr is pre-alpha. It reconciles, and it has run the author's own library (tens of thousands
of files) on a multi-node cluster since October 2026. Read the following before you depend on it.

- **No migrations.** A breaking change to a resource, a store or the process layout ships as a
  cold cutover with a runbook under [docs/runbooks/](docs/runbooks/), not as an upgrade path.
- **The end-to-end suite is not green.** The project's own bar is that nothing is finished until
  it is proven on a kind cluster ([test/e2e](test/e2e), [hack/e2e.sh](hack/e2e.sh)). The last
  full recorded run, on 2026-12-03, passed 25 of 42 scenarios. Features built since then, among
  them direct downloads, the recommender and Plex sign-in, have not been proven there.
- **No versioned release has been cut.** Every push to `main` publishes the images as `:main` and
  `:sha-<short>`, and the chart is installed from a checkout. Its default image tag is a version
  that was never published, so an install names the tags itself (see [Installing](#installing)).
- **The Plex integration beyond the metadata provider needs cluster-plex**, a separate project
  that runs Plex itself on Kubernetes.

What was built when, and what is deployed as opposed to only built, is recorded in
[docs/claude/status.md](docs/claude/status.md).

## Architecture

```mermaid
flowchart TB
    you([You])
    crds[(Kubernetes API<br/>26 settings kinds<br/>as custom resources)]

    subgraph control[Control plane]
        ui[ui<br/>web UI, Plex provider, OPDS]
        manager[manager<br/>every reconciler, admission, routing,<br/>data service on gRPC]
    end

    pg[(Postgres<br/>library store:<br/>11 item kinds as rows)]
    nats{{NATS JetStream<br/>task streams, answer records}}
    s3[(S3 object stores<br/>artwork, fingerprints,<br/>nzb bodies, Live TV)]

    subgraph workers[Workers, which never write to Kubernetes]
        agents[agent, one domain each<br/>catalog, events, metadata,<br/>import, index, caption,<br/>recommend, trailers,<br/>torrent, usenet, direct engines]
        pools[transcode pools<br/>CPU, NVIDIA, Intel]
        markers[markers]
        livetv[livetv executor<br/>tuner and relay]
    end

    data[/One RWX volume<br/>mounted at /data/]
    plex[Plex<br/>through cluster-plex]

    you -- kubectl apply --> crds
    you -- browser --> ui
    crds <-- watch and apply --> manager
    ui -- reads and spec writes --> manager
    manager <-- rows --> pg
    manager <-- tasks out, answers back --> nats
    manager --- s3
    nats <-- tasks and answers --> workers
    s3 --- workers
    workers -- media files --- data
    manager -- the library --> plex
    ui -- metadata provider --> plex
    livetv -- channels and guides --> plex
```

The design rests on a few rules, each recorded as an architecture decision:

- **The manager is the control plane and the only writer.** Every lifecycle is a state machine in
  its reconcile loop. It admits and routes every task, and it alone writes custom resources,
  Secrets and library rows ([ADR-0018](docs/adr/0018-manager-agents-and-ui.md),
  [ADR-0019](docs/adr/0019-agents-never-write-kubernetes.md)). Each object's status has exactly
  one writer, through server-side apply under a named field manager.
- **Workers answer over NATS.** An agent, a transcode pod, markers and the Live TV executor take a
  task from a JetStream stream and answer in a compare-and-swap record or on an intake stream. The
  manager folds the answer into status
  ([ADR-0001](docs/adr/0001-nats-jetstream-for-events-and-work-queues.md)).
- **Per-file work is one loop.** A file's probe, transcode, subtitles and markers are the status
  of its MediaFile, written by one remediation loop in the manager
  ([ADR-0016](docs/adr/0016-per-file-work-is-mediafile-status.md)).
- **Media never travels over the bus.** Every process that touches files mounts the same
  `ReadWriteMany` volume at `/data`, so an import is a hardlink and a move is atomic
  ([ADR-0006](docs/adr/0006-single-rwx-data-volume.md)).
- **No external media programs.** No image ships or runs `ffmpeg`, `ffprobe` or `par2`. Probing,
  transcoding, subtitle extraction and PAR2 repair run as libraries
  ([ADR-0017](docs/adr/0017-no-external-media-programs.md)).

### Where state lives

| What | Where | How you read it |
| --- | --- | --- |
| Settings: profiles, root folders, indexers, download clients, import lists, Plex and Live TV configuration | Custom resources in the Kubernetes API | `kubectl`, the web UI |
| Items: movies, series, episodes, music, books, comics and every media file, with their status | Rows in Postgres, the library store ([ADR-0024](docs/adr/0024-library-kinds-are-rows-in-postgres.md), [ADR-0030](docs/adr/0030-declared-item-kinds-are-rows-in-postgres.md)) | The web UI, SQL with a read-only role |
| Tasks, workers' answers, the release firehose, object-store records | NATS JetStream streams and key-value buckets | `nats` CLI, metrics |
| Artwork, segment fingerprints, `.nzb` bodies, Live TV playlists and guides | S3 buckets, one per store ([ADR-0029](docs/adr/0029-object-stores-in-s3-records-in-nats-kv.md)) | The web UI, any S3 client |
| Media files and download working areas | The `/data` volume | The filesystem |

Items are rows and not custom resources because on a large library they were most of what the
Kubernetes API server held in memory. The library kinds keep the same Go types, spec and status,
and the manager reads and writes them through the same client seams as a custom resource. The
manager also serves both stores to the UI as one gRPC data service
([ADR-0028](docs/adr/0028-the-manager-is-the-data-layer.md)), so a caller cannot tell a row from
a resource.

### How an item moves

Every arrow from the manager to a worker below is a task on a JetStream stream, and every arrow
back is a record the manager incorporates into the item's status.

```mermaid
sequenceDiagram
    autonumber
    actor You
    participant M as manager
    participant Meta as metadata agent
    participant Idx as catalog and index agents
    participant Eng as download engine
    participant Imp as import agent
    participant Tx as transcode pool
    participant Cap as caption agent and markers
    participant Plex

    You->>M: add a movie (web UI or an import list)
    M->>Meta: fetch metadata and artwork
    Meta-->>M: metadata, artwork in S3
    M->>Idx: search the indexers
    Idx-->>M: candidate releases
    Note over M: quality and delay profiles pick one,<br/>the grab becomes status.downloads[]
    M->>Eng: fetch the release
    Eng-->>M: transfer progress, then the published files
    M->>Imp: inspect and import
    Imp-->>M: file hardlinked into the root folder
    Note over M: a MediaFile row is created and<br/>the remediation loop takes it over
    M->>Imp: probe the file
    Imp-->>M: codecs, tracks, HDR
    M->>Tx: transcode to the standard, if the profile asks
    Tx-->>M: verified output swapped in
    M->>Cap: fetch subtitles, detect intros and credits
    Cap-->>M: sidecars written, markers recorded
    M->>Plex: post the file and its item
```

## Binaries and images

| Binary | Image | Runs |
| --- | --- | --- |
| `manager` | `clustarr` | The control plane: every reconciler under one lease, the MediaFile remediation loop, task admission and routing, intake of the workers' answers, the data service, the NATS topology and S3 buckets, and the agents' autoscaling. |
| `agent --domain <d>` | `native` | One domain per process, never leader-elected: `catalog`, `events`, `metadata`, `import`, `index`, `caption`, the three download engines (`torrent-engine`, `usenet-engine`, `direct-engine`), and the optional `trailers` and `recommend`. |
| `ui` | `clustarr` | The web UI, the Plex metadata provider and OPDS. It never writes status. |
| `livetv` | `clustarr` | The Live TV executor: the tuner, its relay and its renders. One replica. |
| `markers` | `native` | Intro and credits detection on ffgo and ONNX Runtime. |
| `transcode` | `native` | Transcode pool Jobs and audio graft Jobs on ffgo. |

Two images carry them. `ghcr.io/mediactl/clustarr` is static and distroless.
`ghcr.io/mediactl/clustarr/native` is built `FROM scratch` with FFmpeg 9's shared libraries, the
ffgo shim, ONNX Runtime and the PAR2 library, and serves every hardware class: NVIDIA pools get
their driver from the container runtime, so there is no CUDA image
([ADR-0015](docs/adr/0015-no-cuda-image.md)). Neither image has an entrypoint; every container
names its binary.

The queue-driven agents scale on HorizontalPodAutoscalers the manager owns and feeds from its own
External Metrics API ([docs/autoscaling.md](docs/autoscaling.md)).

## Resources

The 26 custom resource definitions are the settings a person declares. They live in
[config/crd/bases/](config/crd/bases/).

| API group | Kinds |
| --- | --- |
| `catalog.clustarr.io` | `QualityProfile`, `DelayProfile`, `RootFolder`, `MetadataProvider`, `ImportList`, `ImportExclusion`, `LibraryScan`, `Search`, `BacklogSearch`, `OverlayProfile`, `PlexServer`, `PlexLibrary`, `PlexCollection`, `PlexHubLayout`, `PlexUser`, `PlexSharing`, `PlexInvite` |
| `index.clustarr.io` | `Indexer`, `IndexerDefinition`, `IndexerProxy` |
| `download.clustarr.io` | `DownloadClient` |
| `transcode.clustarr.io` | `TranscodeProfile` |
| `subtitle.clustarr.io` | `SubtitleProfile`, `SubtitleProvider` |
| `clustarr.io` | `IPTVProvider`, `IPTVChannel` |

The 11 library kinds are rows in Postgres and `kubectl` does not reach them: `Movie`, `Series`,
`Episode`, `Artist`, `Album`, `Author`, `Book`, `Audiobook`, `Comic`, `Issue` and `MediaFile`.
Their schemas are generated beside the others, into
[pkg/library/schemas/](pkg/library/schemas/).

Field-level definitions are in the
[design spec](docs/superpowers/specs/2026-09-18-clustarr-design.md) and its
[amendment](docs/superpowers/specs/2026-09-18-clustarr-design-amendment-1.md).

## Installing

The Helm chart in [charts/clustarr/](charts/clustarr/) is the install for a real cluster. Its
[README](charts/clustarr/README.md) documents every value; this is the short form.

**You need:**

| | |
| --- | --- |
| Kubernetes | 1.31 or later; 1.37 for agents that scale to zero |
| Helm | 3.x or 4.x |
| Storage | One `ReadWriteMany` StorageClass for `/data` (CephFS preferred; NFS or Longhorn RWX work), or a claim you already have. A filesystem without hardlinks and atomic renames, such as SMB or exFAT, does not work. |
| Postgres | [CloudNativePG](https://cloudnative-pg.io/) running in the cluster before the install, or a Postgres of your own |
| Object storage | Three control-plane nodes for the bundled SeaweedFS, or an S3 of your own |

```sh
helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm repo add cloudnative-pg https://cloudnative-pg.github.io/charts
helm repo add seaweedfs https://seaweedfs.github.io/seaweedfs/helm
helm dependency build charts/clustarr

# Helm does not manage CRDs: apply them first, and again before every upgrade.
kubectl apply --server-side -f config/crd/bases/

# The images CI published for the head of a push to main.
tag=sha-$(git rev-parse --short=7 origin/main)

helm install clustarr charts/clustarr --namespace clustarr-system --create-namespace \
  --set storage.data.storageClass=<your RWX class> \
  --set image.clustarr.tag=$tag --set image.native.tag=$tag --set image.livetv.tag=$tag
```

Four things go wrong most often:

- **An image tag that does not exist.** CI builds the head of each push, not every commit. If
  the pods sit in `ImagePullBackOff`, pick a `sha-` tag from the
  [package's tag list](https://github.com/mediactl/clustarr/pkgs/container/clustarr).
- **`storage.data.storageClass` left unset.** The claim then binds against the cluster's default
  class, which is usually `ReadWriteOnce`, and stays `Pending` with no error from Helm. Check
  `kubectl -n clustarr-system get pvc` after installing.
- **CloudNativePG not ready.** Its admission webhook refuses the library store's `Cluster` until
  the operator is up. Install the operator first, or in two steps as the chart README's
  [library store section](charts/clustarr/README.md#the-library-store) shows.
- **The UI exposed without authentication.** The UI refuses to start without an explicit
  `ui.auth.mode`. `anonymous`, the chart's default, serves every request without a login and
  must sit behind your ingress's own authentication. `plex` signs people in with their plex.tv
  account. The Plex metadata provider is unauthenticated by protocol and must never be exposed
  publicly ([ADR-0012](docs/adr/0012-plex-provider-on-the-ui-service.md)).

The library is in Postgres, so an etcd snapshot no longer backs it up. The chart configures no
database backup; add one.

## Using it

### Declare the settings

Settings are plain custom resources. This is the smallest set that lets a movie be found,
downloaded and imported: a metadata provider, a root folder, an indexer and a download client.
`QualityProfile` is cluster-scoped and the manager seeds the built-in profiles at start
(`kubectl get qualityprofiles`).

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: tmdb
  namespace: clustarr-system
stringData:
  apiKey: <your TMDB API key>
---
apiVersion: catalog.clustarr.io/v1alpha1
kind: MetadataProvider
metadata:
  name: tmdb
  namespace: clustarr-system
spec:
  type: tmdb
  enabled: true
  secretRef:
    name: tmdb
---
apiVersion: catalog.clustarr.io/v1alpha1
kind: RootFolder
metadata:
  name: movies
  namespace: clustarr-system
spec:
  path: /data/media/movies        # must be under /data/media/
  kind: movie                     # movie, series, music, book, audiobook or comic
  defaults:
    qualityProfileRef: hd-bluray-web
---
apiVersion: v1
kind: Secret
metadata:
  name: my-indexer
  namespace: clustarr-system
stringData:
  apikey: <the indexer's API key>
---
apiVersion: index.clustarr.io/v1alpha1
kind: Indexer
metadata:
  name: my-indexer
  namespace: clustarr-system
spec:
  baseURL: https://indexer.example
  generic:                        # any Torznab or Newznab endpoint
    protocol: torrent
  secretRef:
    name: my-indexer
---
apiVersion: download.clustarr.io/v1alpha1
kind: DownloadClient
metadata:
  name: torrent
  namespace: clustarr-system
spec:
  protocol: torrent               # the manager renders the engine's own pod
  torrent:
    listenPort: 42069
```

Each kind reports whether it works in its status:

```sh
kubectl -n clustarr-system get rootfolders,indexers,downloadclients,metadataproviders
kubectl -n clustarr-system describe indexer my-indexer
```

### Add items and watch them

Items are added in the web UI, by an import list, or by a root-folder scan that finds them on
disk. Reach the UI through your ingress, or directly:

```sh
kubectl -n clustarr-system port-forward svc/clustarr-ui 8080   # svc/ui on a kustomize install
```

The library page adds and searches for items, the activity and downloads pages show what is in
flight, and each item's page shows its files with their transcode, subtitle and marker state.

For anything the UI does not show, read the library store with SQL. The download queue, for
example:

```sh
kubectl -n clustarr-system exec clustarr-postgres-1 -c postgres -- \
  psql -U postgres -d clustarr -c \
  "select name, download_phase from library.movie where download_phase is not null"
```

Read only. A repair is a spec change through the UI or a settings resource, never a hand `UPDATE`:
the manager's ownership records live in the same rows.

### Go further

- **Transcoding**: a `TranscodeProfile` selects files and a hardware class;
  [docs/gpu-nodes.md](docs/gpu-nodes.md) covers NVIDIA and Intel nodes.
- **Subtitles**: a `SubtitleProvider` per source and a `SubtitleProfile` for the languages wanted.
- **Plex**: the chart README's [Plex provider](charts/clustarr/README.md#plex-provider) and
  [cluster-plex](charts/clustarr/README.md#plex-cluster-plex) sections; reference collections and
  a hub layout are in [config/samples/](config/samples/).
- **Live TV**: an `IPTVProvider` with a lineup;
  [docs/examples/iptvprovider-lineup.yaml](docs/examples/iptvprovider-lineup.yaml) is
  a worked example.
- **Monitoring**: every metric, span and log subsystem is listed in
  [docs/observability.md](docs/observability.md).

## Development

Requires Go 1.27, Docker, `kind`, `kubectl`, `helm`, and a C compiler for the native test assets.
`make help` lists every target.

```sh
make build          # the six binaries into bin/
make test           # unit, envtest and native suites; downloads the assets it needs
make lint           # golangci-lint v2
make generate manifests   # deepcopy, apply configurations, CRDs and RBAC, after an API change
make templ css      # the UI's generated templates and stylesheet, after a UI change
make proto          # the data service's Go code, after a .proto change
```

`go test ./...` alone is not the gate: the envtest suites skip silently without the assets
`make test` sets up.

### A local cluster

[hack/e2e.sh](hack/e2e.sh) is the one command that does everything: it creates a kind cluster
with `./.data` mounted at `/data`, builds and loads the images, installs the CRDs, CloudNativePG
and the kustomize install with in-cluster stand-ins for every outside service, and runs the
end-to-end suite. Nothing inside that cluster reaches the Internet.

```sh
make chart-deps     # vendor the chart's dependencies; the script installs CloudNativePG from them
hack/e2e.sh         # E2E_ARGS="-run TestName" narrows the run; E2E_SKIP_BUILD=1 reuses the cluster
make kind-down
```

`make run-dev` instead runs the manager, one agent per domain and the UI as local processes
against the current kube context and a NATS at `$NATS_URL`;
[hack/dev-run.sh](hack/dev-run.sh) says what it expects of that cluster.

[config/default](config/default) is the plain kustomize install that the script's overlay,
[config/e2e](config/e2e), builds on (`make install` for the CRDs, `make deploy` for the rest). It
is smaller than the chart and meant for kind, not for a real cluster.

### Conventions

- A third-party gap is never patched in this tree: take the upstream release with the fix, or a
  `mediactl/` fork rebased on the upstream tag with the pull request opened.
- Every Go file carries the GPL-3.0 header from
  [hack/boilerplate.go.txt](hack/boilerplate.go.txt).
- Internal names are the domain names (`catalog`, `import`, `index`, `grab`, `transcode`,
  `caption`, `markers`); `make brand-gate` fails on a retired per-service brand name.
- The invariants a change must not break, each with its guard test, are in
  [docs/claude/invariants.md](docs/claude/invariants.md).

## Repository layout

```text
api/                  API types, one directory per group, all v1alpha1
  applyconfiguration/ generated server-side-apply configurations
cmd/                  manager, agent, ui, livetv, markers, transcode (internal/cli holds their command trees)
app/                  one directory per domain: manager/ and agent/ registrations over leaf packages
  catalog/ import/ indexer/ grab/ transcode/ caption/ segments/ livetv/ recommend/
  remediation/        the MediaFile loop
  dispatch/ intake/   task admission and routing; intake of the workers' answers
  autoscale/ maintenance/ dataservice/
pkg/
  library/            the library store: rows, schemas, the client seams
  data/               the manager's data layer and its gRPC face
  events/             the JetStream bus: topology, subjects, object stores, typed payloads
  records/            the compare-and-swap records workers answer in
  ...                 release parsing, quality, decisions, naming, metadata, subtitles, transcode
proto/                clustarr.data.v1
ui/                   the web UI (templ, htmx, SSE), the Plex provider, OPDS
config/               kustomize: crd, default, manager, rbac, library, nats, seaweedfs, e2e, samples
charts/clustarr/      the Helm chart (NATS, CloudNativePG, SeaweedFS, optional cluster-plex)
images/               Dockerfile.clustarr, Dockerfile.native, Dockerfile.e2e-fixtures
hack/                 kind.sh, e2e.sh, dev-run.sh, native-assets.sh, image-checks.sh and one-off tools
test/                 e2e, guards, fixtures and the shared test harnesses
docs/                 specs, ADRs, research, runbooks and the topic records
```

## Documentation

- **[The documentation site](https://mediactl.github.io/clustarr/)**: the book under
  [docs/book](docs/book/), with the concepts, installation, a page for each feature, operations
  and the API reference generated from the types. `make book-serve` previews it locally.
- **[Design spec](docs/superpowers/specs/2026-09-18-clustarr-design.md)** and its
  **[amendment](docs/superpowers/specs/2026-09-18-clustarr-design-amendment-1.md)**: the design of
  record for API shapes, controller contracts and the subject grammar. Where the two disagree, the
  amendment wins. Later designs sit beside them in
  [docs/superpowers/specs/](docs/superpowers/specs/), each with an "as built" record.
- **[Architecture decision records](docs/adr/README.md)**: 32 decisions with their status, from
  NATS JetStream (ADR-0001) to Plex configuration as resources (ADR-0032).
- **Operations**: the [Helm chart](charts/clustarr/README.md),
  [autoscaling](docs/autoscaling.md), [observability](docs/observability.md),
  [GPU nodes](docs/gpu-nodes.md) and the [runbooks](docs/runbooks/).
- **[Topic records](docs/claude/)**: the working notes for each area, including
  [status and history](docs/claude/status.md), [invariants](docs/claude/invariants.md),
  [gotchas](docs/claude/gotchas.md), [transcoding](docs/claude/transcoding.md),
  [Live TV](docs/claude/livetv.md), [music and books](docs/claude/music-books.md) and the
  [UI](docs/claude/ui.md).
- **[Research notes](docs/research/)**: the comparisons the spec is built on, with verified API
  shapes for the queue, indexers, downloads, metadata, naming, quality, subtitles and transcoding.

## Lawful use and trademarks

Clustarr is automation software. It hosts and distributes no media, and it comes with no
accounts, subscriptions or credentials for any indexer, usenet provider, tracker, IPTV service or
metadata source. You choose what it connects to, and you are responsible for having the right to
download, stream and keep everything you ask it for, under the law where you live and the terms of
each service you use. Do not use it to obtain or share material you have no right to.

Clustarr is an independent project. It is not affiliated with, sponsored by or endorsed by Plex,
the Radarr, Sonarr, Lidarr, Readarr, Prowlarr or Bazarr projects, TRaSH Guides, or any metadata,
subtitle, indexer or streaming service it can talk to. Their names are their owners' trademarks
and are used here only to say what Clustarr works with or was ported from. This product uses the
TMDB API but is not endorsed or certified by TMDB.

## Licence

GPL-3.0-or-later. See [LICENSE](LICENSE).

This is a deliberate choice, not a default. Clustarr ports logic directly from the *arr projects
and Bazarr: release-title regexes, custom-format specifications, decision-engine ordering, naming
grammars, subtitle scoring weights and hearing-impaired detection. All of those are GPL-3.0, and a
port is a derivative work, so GPL-3.0 is the licence that makes the implementation strategy legal.
Reimplementing them under a permissive licence would mean discarding a decade of accumulated edge
cases. TRaSH Guides data is MIT and is marked as such where it is bundled. The reasoning is in
[ADR-0002](docs/adr/0002-gpl-3-0-licence.md).
