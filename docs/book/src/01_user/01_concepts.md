# Concepts

## The processes

Clustarr is one Go module that builds six binaries, carried by two container images.

| Binary | Image | What it runs |
| --- | --- | --- |
| `manager` | `clustarr` | The control plane: every reconciler under one lease, the per-file remediation loop, task admission and routing, intake of the workers' answers, the data service, the NATS topology and S3 buckets, and the agents' autoscaling. One replica. |
| `agent --domain <d>` | `native` | One domain per process, never leader-elected: `catalog`, `events`, `metadata`, `import`, `index`, `caption`, the three download engines (`torrent-engine`, `usenet-engine`, `direct-engine`), and the optional `trailers` and `recommend`. |
| `ui` | `clustarr` | The web UI, the Plex metadata provider and OPDS. It never writes status. |
| `livetv` | `clustarr` | The Live TV executor: the tuner, its relay and its renders. One replica. |
| `markers` | `native` | Intro and credits detection. |
| `transcode` | `native` | Transcode pool pods and audio graft Jobs. |

`ghcr.io/mediactl/clustarr` is static and distroless. `ghcr.io/mediactl/clustarr/native` is built
`FROM scratch` with FFmpeg 9's shared libraries, ONNX Runtime and the PAR2 library, and serves
every hardware class. Neither image ships or runs `ffmpeg`, `ffprobe` or `par2`: probing,
transcoding, subtitle extraction and PAR2 repair run as libraries.

```mermaid
flowchart TB
    you([You])
    crds[(Kubernetes API<br/>settings kinds<br/>as custom resources)]

    subgraph control[Control plane]
        ui[ui<br/>web UI, Plex provider, OPDS]
        manager[manager<br/>every reconciler, admission, routing,<br/>data service on gRPC]
    end

    pg[(Postgres<br/>library store:<br/>item kinds as rows)]
    nats{{NATS JetStream<br/>task streams, answer records}}
    s3[(S3 object stores<br/>artwork, fingerprints,<br/>nzb bodies, Live TV)]

    subgraph workers[Workers, which never write to Kubernetes]
        agents[agent, one domain each]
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

## The rules the design rests on

- **The manager is the control plane and the only writer.** Every lifecycle is a state machine in
  its reconcile loop. It admits and routes every task, and it alone writes custom resources,
  Secrets and library rows. Each object's status has exactly one writer.
- **Workers answer over NATS.** An agent, a transcode pod, markers and the Live TV executor take a
  task from a JetStream stream and answer in a record or on an intake stream. The manager folds the
  answer into status. A worker holds no Kubernetes write permission at all.
- **Per-file work is one loop.** A file's probe, transcode, subtitles and markers are the status
  of its `MediaFile`, written by one remediation loop in the manager.
- **Media never travels over the bus.** Every process that touches files mounts the same
  `ReadWriteMany` volume at `/data`, so an import is a hardlink and a move is atomic.

Each rule is an architecture decision with its reasoning recorded; see
[Architecture decisions](../05_reference/04_architecture-decisions.md).

## Where state lives

| What | Where | How you read it |
| --- | --- | --- |
| **Settings**: profiles, root folders, indexers, download clients, import lists, Plex and Live TV configuration | Custom resources in the Kubernetes API | `kubectl`, the web UI |
| **Items**: movies, series, episodes, music, books, comics and every media file, with their status | Rows in Postgres, the *library store* | The web UI, SQL with a read-only role |
| Tasks, workers' answers, the release firehose, object-store records | NATS JetStream streams and key-value buckets | The `nats` CLI, metrics |
| Artwork, segment fingerprints, `.nzb` bodies, Live TV playlists and guides | S3 buckets, one per store | The web UI, any S3 client |
| Media files and download working areas | The `/data` volume | The filesystem |

### Settings are custom resources

The 26 settings kinds are what a person declares. They live in six API groups:

| API group | Kinds |
| --- | --- |
| `catalog.clustarr.io` | `QualityProfile`, `DelayProfile`, `RootFolder`, `MetadataProvider`, `ImportList`, `ImportExclusion`, `LibraryScan`, `Search`, `BacklogSearch`, `OverlayProfile`, `PlexServer`, `PlexLibrary`, `PlexCollection`, `PlexHubLayout`, `PlexUser`, `PlexSharing`, `PlexInvite` |
| `index.clustarr.io` | `Indexer`, `IndexerDefinition`, `IndexerProxy` |
| `download.clustarr.io` | `DownloadClient` |
| `transcode.clustarr.io` | `TranscodeProfile` |
| `subtitle.clustarr.io` | `SubtitleProfile`, `SubtitleProvider` |
| `clustarr.io` | `IPTVProvider`, `IPTVChannel` |

`QualityProfile`, `TranscodeProfile`, `SubtitleProfile` and `IndexerDefinition` are cluster-scoped;
the rest are namespaced, and a Secret one of them names is read from its own namespace. The
examples in this book use `clustarr-system`, the namespace the install creates. Every kind reports
whether it works in `status.conditions`, so `kubectl get` and `kubectl describe` are the first
things to reach for. The [API reference](../05_reference/01_api/00.md) lists every field.

### Items are rows

The 11 library kinds are rows in Postgres, and `kubectl` does not reach them: `Movie`, `Series`,
`Episode`, `Artist`, `Album`, `Author`, `Book`, `Audiobook`, `Comic`, `Issue` and `MediaFile`.

They are rows and not custom resources because on a large library they were most of what the
Kubernetes API server held in memory. They keep the same Go types, the same `spec` and `status`,
and the manager reads and writes them through the same client seams as a custom resource. The
manager serves both stores to the UI as one gRPC data service, so a caller cannot tell a row from
a resource.

Two things follow for an operator:

- You read items in the web UI or with SQL, never with `kubectl`. See
  [The library store](../03_topics/07_operations/02_library-store.md).
- An etcd snapshot no longer backs up the library. The database needs a backup of its own.

### A grab is status, not an object

There is no download object. An item's grabs are its `status.downloads[]`: each entry names the
release, the download client and engine it was assigned to, and its phase. In the same way a
file's transcode, subtitles and markers are blocks of its `MediaFile`'s status.

## How an item moves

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

## The vocabulary

| Term | Meaning |
| --- | --- |
| **Monitored** | An item Clustarr searches for and upgrades. An unmonitored item is tracked and left alone. |
| **Cutoff** | The quality tier at which upgrading stops. A file below it is *cutoff unmet*. |
| **Transcoded** | A file the transcode standard has produced. It is final: Clustarr does not replace it with a better release, except where a profile marks its tier a last resort. |
| **Unmatched** | A file a scan found and could not attribute to an item. Clustarr never guesses; a person resolves it. |
| **Root folder** | A directory under `/data/media/` that holds one media kind. |
| **Domain** | One area of work and the only internal name for it: `catalog`, `import`, `index`, `grab`, `transcode`, `caption`, `markers`. |

The [Glossary](../05_reference/06_glossary.md) has the rest.
