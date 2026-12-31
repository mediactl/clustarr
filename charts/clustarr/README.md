# clustarr

Kubernetes-native, event-driven media automation: catalog, indexers,
downloads, transcoding and subtitles as CRDs and controllers. See
[`docs/superpowers/specs/2026-09-18-clustarr-design.md`](../../docs/superpowers/specs/2026-09-18-clustarr-design.md)
(and its amendment) for the design of record; this file documents the chart
only.

This is the umbrella chart for a production install. `config/default`
(plain kustomize) is the smaller, dependency-free alternative used by
`hack/e2e.sh` and local kind clusters; prefer this chart for anything real --
it swaps `config/default`'s single-node dev NATS StatefulSet for the
upstream `nats` chart (clustered R3, config reloader,
`prometheus-nats-exporter`), and it is the one `values.schema.json` and
`clustarr.validate` protect.

## Requirements

| | |
| --- | --- |
| Kubernetes | >= 1.31 (CEL validation rules in the CRDs, `podFailurePolicy` on transcode Jobs); 1.37 for scale-to-zero (see [Autoscaling](#autoscaling)) |
| Helm | 3.x or 4.x (this chart ships `values.schema.json`, validated by every release) |
| Storage | One `ReadWriteMany`-capable `StorageClass` (CephFS preferred; NFS or Longhorn RWX acceptable) for `/data`, or a claim you already run. See [Storage](#storage). |
| Postgres | [CloudNativePG](https://cloudnative-pg.io/) running in the cluster before this chart is installed, or a Postgres of your own. See [The library store](#the-library-store). |
| Object storage | Three control-plane nodes for the bundled SeaweedFS, or an S3 of your own. See [Object storage](#object-storage). |

The chart declares conditional dependencies (`nats`, `cloudnative-pg`,
`external-secrets`, `seaweedfs`, `cluster-plex`); `helm dependency build charts/clustarr` must run
before `lint`/`template`/`install`, even with all left at their defaults, because
Helm checks that every declared dependency is present under `charts/`
regardless of whether its `condition` is true.

## Installing

```sh
helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm repo add cloudnative-pg https://cloudnative-pg.github.io/charts
helm repo add external-secrets https://charts.external-secrets.io
helm repo add seaweedfs https://seaweedfs.github.io/seaweedfs/helm
helm dependency build charts/clustarr

# CRDs are not managed by Helm (see Upgrading below) -- apply them first.
kubectl apply --server-side -f config/crd/bases/

helm install clustarr charts/clustarr --namespace clustarr-system --create-namespace
```

Read the `NOTES.txt` Helm prints after install (or `helm get notes
clustarr`): it lists every workload and its replica count for the values you
actually used, the Torznab facade API key command, and a storage warning
when `storage.data.storageClass` is unset.

## Upgrading

Helm never manages CRDs (its own documented limitation, not a Clustarr
choice): re-apply `config/crd/bases/` before every `helm upgrade`, or a
controller can start rejecting objects against a schema the cluster has not
seen yet.

## Upgrading from 0.4.x

Chart 0.5.0 replaces the per-service Deployments with the manager, one agent
per domain, markers and the ui (spec 2026-10-06), and its schema rejects every
retired key with a message naming its replacement. There is no in-place
upgrade: the move is a cold cutover, done once, by
[`docs/runbooks/unify-cold-cutover.md`](../../docs/runbooks/unify-cold-cutover.md).
Write the 0.5.0 values file from `helm get values <release> -o yaml` with the
keys below renamed and the retired ones deleted, and pass it with `-f`, never
`--reuse-values`.

| 0.4.x key | 0.5.0 key |
| --- | --- |
| `image.controller` | `image.clustarr` |
| `image.transcoder` | `image.native` |
| `image.media` | gone: everything that used it runs `image.native` |
| `image.transcoderCuda` | gone: there is no CUDA image ([ADR 0015](../../docs/adr/0015-no-cuda-image.md)) |
| `catalogarr`, `importarr`, `grabarr`, `squasharr`, `captionarr` | `manager` (one block; size its `resources` for the merged controllers) |
| `squasharr.slots`, `.intelRenderGroups`, `.gpuNodeLabelNvidia`, `.gpuNodeLabelIntel` | `manager.*` |
| `squasharr.workerEngine` | gone (no template read it) |
| `catalogarrMetadata` | `agents.metadata` (no `replicas`: always one) |
| `importarrWorker` | `agents.import` |
| `indexarr.replicas` | gone: the index agent always runs one |
| `indexarr.facade`, `indexarr.resources`, scheduling | `agents.index.*` |
| `indexarr.facade.apiKeySecret`'s default, `<release>-indexarr-facade` | `<release>-index-facade`, created by the manager |
| `indexarr.cardigann` | `manager.cardigann` |
| `captionarrWorker` (incl. `ackWaitSeconds`) | `agents.caption` (the grace comes from the code) |
| `segmentarrWorker` (incl. `concurrency`) | `markers` (`concurrency: N` becomes `consumerSlots: {markers-analyze: N}`) |
| `keda` | `autoscaling.enabled` |
| the engine ServiceAccount `<release>-grabarr-engine` | `<release>-grab-engine` |

## Storage

One `ReadWriteMany` PersistentVolumeClaim, `<release>-data`, is mounted at
`/data` in every media-touching pod (the manager, the import and caption
agents, markers, the download engines and the transcode pools). Import is a
hardlink or an atomic rename inside this one filesystem, which is why it must
be exactly one volume shared by all of them, never one per workload, and
why `clustarr.validate` in
`templates/_helpers.tpl` fails the render outright if
`storage.data.accessMode` is anything but `ReadWriteMany` while the chart is
provisioning its own claim. CephFS is preferred; NFS or Longhorn RWX are
acceptable. exFAT and SMB are not: neither can represent the hardlinks or
atomic renames the importer, the usenet publisher and the transcode worker
all depend on.

`storage.data.size` defaults to `100Gi` -- large enough to hold a starter
library plus in-flight downloads and transcodes without immediately needing
a resize, small enough not to over-claim a homelab's storage pool by
default. Resize it for your own library before installing; growing a bound
RWX PVC later depends entirely on whether your CSI driver supports online
expansion.

`storage.data.storageClass` is left unset by default, which is standard
Helm chart practice and matches `config/default/pvc.yaml`'s own,
deliberately identical choice (see that file's comment): an unset
`storageClassName` binds against whatever `StorageClass` your cluster marks
default. **This chart does not, and by design cannot, fail the render when
that is left unset**, even though an unset default is the single most
common way this install goes wrong: most clusters' *default* `StorageClass`
provisions `ReadWriteOnce` block storage (EBS, GCE PD, Azure Disk, local
`StorageClass`es), which cannot satisfy a `ReadWriteMany` claim, and the
PVC simply sits `Pending` forever with no indication from Helm at all. A
hard `fail` here was considered and rejected: `helm lint`/`helm template`
with the chart's own shipped values (no `--set` at all) is exactly the case
CI protects (`.github/workflows/release.yml`'s `chart-lint` job) and the
case `test/guards`' installer-parity tests render against
(`TestChartAndKustomizeAgreePerComponent`, and
`TestManagerStampsAClaimTheInstallerCreates` with its siblings once the test
batch writes them) -- making
the *shipped default* fail would break exactly the safety net meant to
catch a real regression, and would leave this chart refusing to install
where `config/default` installs fine, an installer disagreement rather than
a fix. So: **always set `storage.data.storageClass` to your RWX class, or
`storage.data.existingClaim` to a claim you already created, before
installing for real** -- `values.schema.json` still rejects `storage.data.size`
and `storage.data.accessMode` being empty or malformed, and Helm's own
post-install `NOTES.txt` output repeats this warning when neither is set,
but nothing will stop the install from starting. After install, always
check the PVC actually reached `Bound`:

```sh
kubectl -n clustarr-system get pvc clustarr-data
```

The index agent's release index (`storage.index`, `5Gi` default,
`ReadWriteOnce`) is a second, separate PVC, and one reason the index agent
always runs one replica with strategy `Recreate`: a second replica could
neither bind an RWO volume nor safely share the SQLite database. Like
`/data`, it carries `helm.sh/resource-policy: keep`, so `helm uninstall`
leaves it, and every release the RSS feeds collected, behind. See
[Postgres release index](#postgres-release-index) for the alternative.

## Object storage

Artwork, segment fingerprints, Live TV's playlists and guides and fetched
`.nzb` bodies are the object stores (ADR-0029): each object's bytes are a
blob in S3, one bucket per store, and its record is a NATS KV bucket
(`<store>-index`). The manager creates the buckets; every process that reads
or writes a store is given `CLUSTARR_S3_ENDPOINT` and the key pair.

By default the `seaweedfs` subchart (SeaweedFS 4.55) provides the S3, and
only its S3 API is used, sized to the minimum: three masters, three volume
servers and three filers with the S3 gateway embedded, one of each per
**control-plane node** (node affinity, the control-plane toleration and
required hostname anti-affinity), every blob on two volume servers
(replication `001`), each volume server capped at 40 volumes of 256 MB, and
an access key pair generated into `<release>-seaweedfs-s3-secret` and kept
across upgrades. A cluster with fewer than three control-plane nodes sets
`seaweedfs.master.replicas`, `seaweedfs.volume.replicas` and
`seaweedfs.filer.replicas` to what it has (and replication to `000` for
one), or brings its own S3:

```yaml
seaweedfs:
  enabled: false
objectStorage:
  endpoint: https://s3.example.internal   # path-style
  existingSecret: my-s3-keys              # its keys named below
  accessKeyIDKey: access-key-id
  secretAccessKeyKey: secret-access-key
  readOnly:                               # the ui's; it only reads
    accessKeyIDKey: access-key-id
    secretAccessKeyKey: secret-access-key
```

Every size of every image -- the stored original or overlay, its responsive
widths (posters 185 and 342 wide, backgrounds 780) and a poster's compact
twin -- is its own object, its key carrying its size
(`movie/<uid>/poster/original-w342/342x513-<digest>.jpg`). With
`objectStorage.publicURL` set, the manager puts each one's URL in
`status.artwork[].renditions` and `status.overlay.renditions`, and the ui's
pages and the Plex provider load those; without it, and for an image status
names no URL for, both keep the ui's `/art`. The URLs must be public (Plex
refuses a private image URL): `objectStorage.publicRoute` adds a Gateway API
HTTPRoute that sends only GET and HEAD under `/clustarr-artwork/` to
SeaweedFS, where the artwork bucket alone reads anonymously:

```yaml
objectStorage:
  publicURL: https://art.example.com
  publicRoute:
    enabled: true
    parentRefs:
    - name: cilium
      namespace: gateway
      sectionName: https
    hostnames:
    - art.example.com
```

Moving an install whose object stores are JetStream's (charts before
ADR-0029) is `docs/runbooks/objects-to-seaweedfs.md`.

## The library store

The kinds a controller creates -- MediaFile, Episode, Album, Book, Audiobook
and Issue -- are rows in Postgres, not custom resources (ADR-0024): on a
large library, as custom resources, they were most of what each kube-apiserver
held in memory. Every install has the store; `kubectl get` does not reach
those kinds, and the UI and SQL with a read-only role do.

By default (`library.cluster=true`) the chart renders a CloudNativePG
`Cluster`, `<release>-postgres`, the one `postgres.cluster` describes, and
every process connects to its `clustarr` database with the Cluster's app
Secret. The manager creates the `library` schema there when it starts.

**CloudNativePG must be running first.** Its admission webhook fails closed
until its own Deployment is Ready, so a first `helm install` that would
install the operator (`cloudnative-pg.enabled=true`) and the Cluster in one
pass is refused at render time. Either install the operator on its own
beforehand, or in two steps:

```sh
helm install clustarr charts/clustarr -n clustarr-system --create-namespace \
  --set cloudnative-pg.enabled=true --set library.cluster=false --wait
helm upgrade clustarr charts/clustarr -n clustarr-system \
  --set cloudnative-pg.enabled=true
```

Until the second step the manager, the ui and four agents wait for a Secret
that does not exist yet.

- **More than one instance** (`postgres.cluster.instances`) gets a synchronous
  standby (`{method: any, number: 1, dataDurability: preferred}`) unless
  `postgres.cluster.synchronous` says otherwise: a failover that dropped
  commits the manager had seen would leave its cache ahead of the database.
- **Back it up.** An etcd snapshot no longer holds the library. The chart
  configures no backup; CloudNativePG's `ScheduledBackup` is yours to add.
- **Separate roles** hold the ui and the readers to their share in the
  database itself. Declare them in `postgres.cluster.managedRoles`, each with
  a password Secret, and name each in `library.ui` and `library.readOnly` with
  a Secret holding its address: the manager grants the ui's role an object's
  row, body and ownership records, never its status, and the read-only role
  (the agents', cluster-plex's, a person's) reads alone. Left unset, every
  process shares the app role and only the code keeps the ui off status.
- **An outside Postgres**: `library.cluster=false` and
  `library.existingSecret` naming a Secret with its address under
  `library.secretKey`. The role needs to create a schema.
- **A rotated password** is followed with no restart, by clustarr's own
  processes: the manager, the catalog, events, import, metadata and index
  agents and the Live TV executor. Each has the Secret its address comes from
  mounted as a file beside the variable (`CLUSTARR_LIBRARY_DSN_FILE`,
  `CLUSTARR_INDEX_DSN_FILE`, `CLUSTARR_LIVETV_DSN_FILE`, under
  `/var/run/secrets/clustarr/`) and reads it for every connection it opens,
  so whoever changes the role's password need only write the new address into
  that Secret's key. The server has the new password first: on a kind
  cluster CloudNativePG set it within a second of the Secret changing, and
  the kubelet rewrote the file 86 to 89 seconds later. In between, the
  connections a process holds stay open (Postgres asks a session for its
  password once), and a new one waits for the file to change -- two minutes
  at most, or its caller's own deadline, after which it is refused -- and is
  made with what the file holds then. Should the file change before the
  server does, a connection is made with the address that last worked. A
  Secret that holds a password the server never takes costs that wait once;
  connections after it are refused at once. The variable alone is still
  enough for a process run by hand. The SeaweedFS filers and Plex read a
  password from their environment and are not followed: restart them after
  theirs changes.

## Postgres release index

`postgres.enabled=false` is the default: the index agent keeps its local SQLite
FTS5 database on the `storage.index` PVC above (ADR-0003). Set
`postgres.enabled=true` to run the release index on a
[CloudNativePG](https://cloudnative-pg.io/) `Cluster` instead (ADR-0010):
`agent-index` gets `CLUSTARR_INDEX_DSN` from a Secret rather than a volume
(and the Secret's key as a file, `CLUSTARR_INDEX_DSN_FILE`, read for every
connection) and the `storage.index` PVC is not rendered. It still runs exactly one replica
with strategy `Recreate`: its search RPC, RSS polls, Torznab facade and
per-host rate limiter are one process (spec 2026-10-06, R4 amendment; ADR-0018's
refinement of ADR-0010), so a second replica would pace every tracker twice.

This chart renders the `Cluster` itself
(`templates/postgres-cluster.yaml`, named `<release>-postgres`) as a normal
resource whenever `postgres.enabled`, with `postgres.cluster.instances`
Postgres replicas (CNPG's own streaming replication; unset is one, or with
`placement.enabled` and `postgres.cluster.placement: controlPlane` three, one
per control-plane node, as `plexDatabase` has it -- a switchover update, the
slot WAL capped by `maxSlotWalKeepSize`, and synchronous commit only when
`postgres.cluster.synchronous` asks) and a
`postgres.cluster.storage.size` volume. It
bootstraps a `clustarr` database owned by a `clustarr` role and creates
`<release>-postgres-app` holding that role's DSN under key `uri` -- what
the index agent reads by default; `postgres.existingSecret` points it at a DSN
Secret you already have instead. Like `pvc.yaml`'s `/data` claim, it carries
`helm.sh/resource-policy: keep`, so neither `helm uninstall` nor any upgrade
ever deletes your database -- remove it yourself when you actually want it
gone.

**CloudNativePG must already be `Ready` before `postgres.enabled=true` is
applied.** Its admission webhook fails closed until its own Deployment is
up, so a `Cluster` submitted while the operator isn't running yet is
rejected outright. `--wait` does **not** solve this on its own: it only
waits on the resources *this release* creates, so `helm install --set
cloudnative-pg.enabled=true --set postgres.enabled=true --wait` still
submits the `Cluster` in the very same pass as the operator's own
Deployment, before `--wait` has anything to wait *for* yet -- the render
below fails immediately rather than let you find that out from a rejected
apply. There are two supported paths:

- **This chart also installs the operator** (`cloudnative-pg.enabled=true`):
  install it first, alone, then add the Postgres index in a second step.
  `clustarr.validate` refuses the render outright if you set both
  `cloudnative-pg.enabled=true` and `postgres.enabled=true` on a first
  install, with this same two-step instruction in the error message.

  ```sh
  helm install clustarr charts/clustarr --namespace clustarr-system \
    --create-namespace --set cloudnative-pg.enabled=true \
    --set postgres.enabled=false --wait

  helm upgrade clustarr charts/clustarr --namespace clustarr-system \
    --set cloudnative-pg.enabled=true --set postgres.enabled=true
  ```

- **CloudNativePG already runs elsewhere in the cluster** (the common case;
  see [Requirements](#requirements)): leave `cloudnative-pg.enabled=false`
  and wait on the existing operator's own Deployment yourself before
  installing with `postgres.enabled=true`:

  ```sh
  kubectl wait --for=condition=Available deployment/cnpg-controller-manager \
    -n cnpg-system --timeout=120s

  helm install clustarr charts/clustarr --namespace clustarr-system \
    --create-namespace --set postgres.enabled=true
  ```

## GOMEMLIMIT

Every clustarr binary sets its own Go memory limit before `main` runs: it
imports `github.com/KimMachineGun/automemlimit`, which reads the container's
memory limit from the cgroup and takes 90% of it, or the share
`AUTOMEMLIMIT` names. The chart sets `AUTOMEMLIMIT` only where FFmpeg, par2
and ONNX Runtime allocate outside the Go heap: `agent-import` and
`agent-caption` (`0.60`) and `markers` (`0.50`); the transcode pool and graft
pods the manager builds get `0.60` the same way
(`app/transcode/controller/pool`). No env carries a byte count, so a memory
limit's edit needs no matching edit of the Go limit, and a container with no
memory limit runs with no Go limit. A workload's own `goMemLimit` (the
manager's, in Go's syntax, e.g. `1GiB`) renders `GOMEMLIMIT`, which wins.
`config/manager` sets the same, and `TestTheGoMemoryLimitIsItsShareOfTheLimit`
holds the two installers together.

The torrent/usenet engines the manager's DownloadClient controller builds
take the default 90% of their memory limit, which is the `DownloadClient`'s
own, or, when its `spec.resources` sets none, `manager.engineMemoryLimits`
(the manager's `--engine-memory-limit-usenet`/`-torrent`, `8Gi` and `2Gi`):
an engine never runs without a limit and a Go limit. Without them a usenet
engine's garbage grew to 20.7 GiB; under `8Gi` it plateaus near 5.5 GB.

`GOMAXPROCS` needs nothing of the kind: since Go 1.25 the runtime sizes it
from the cgroup's CPU limit (rounded up, at least 2) and follows a change.

## Autoscaling

`autoscaling.enabled=true` (the default) lets the manager scale the
queue-driven workloads itself (spec 2026-10-06 §9). It owns one
HorizontalPodAutoscaler per Deployment labelled `autoscale.clustarr.io/domain`
(`agent-catalog`, `agent-events`, `agent-import`, `agent-caption`, `markers`)
and scales each on JetStream consumer lag: to zero while its queues are empty
(`agent-events` to one, its stream cannot buffer through zero) and up to the
number of nodes its pods can schedule on. The lag comes from an External
Metrics API the manager serves itself: `templates/autoscaling.yaml` renders the
`v1beta1.external.metrics.k8s.io` APIService, its `<release>-external-metrics`
Service and a `kube-system` RoleBinding that lets the manager read the
front-proxy client CA. The manager creates its own CA and serving certificate
in `<release>-external-metrics-tls` and injects the APIService's `caBundle`.

The chart never renders an HPA, and the autoscaled Deployments carry no
`replicas`: the manager's reconciler owns both, and Helm's server-side apply
would fight it. On a cluster without the `HPAScaleToZero` feature (on by
default from Kubernetes 1.37) the manager keeps one replica of each and records
a `ScaleToZeroUnavailable` Event.

Only one APIService may hold `v1beta1.external.metrics.k8s.io`. Where KEDA or
prometheus-adapter already does, set `autoscaling.enabled=false`: the chart
then renders `agents.<domain>.replicas` and `markers.replicas`, no APIService,
and passes `--autoscale=false` to the manager. Helm refuses to adopt an
APIService it does not own, so the conflict is a loud install error.

`agents.<domain>.consumerSlots` and `markers.consumerSlots` set a consumer's
per-pod handler count (`CLUSTARR_CONSUMER_SLOTS`), which is also the HPA's
per-pod target, for example `--set markers.consumerSlots.markers-analyze=3`.
markers runs a pod per node instead, and its `consumerSlots` is empty by
default: each pod then runs one analysis per `markers.coresPerSlot` (default
2) of the CPUs it can use, from 1 to 8, so its default resources set no CPU
limit and a 4Gi memory limit that holds eight slots (`values.yaml` has the
per-slot figures, measured under the fixed mmap threshold the pod's
`GLIBC_TUNABLES` sets). Set `markers.coresPerSlot: 1` where reads from `/data`, not
the CPUs, bind.
If the manager is down, `kubectl delete ns` of its namespace can hang on the
unavailable APIService; `kubectl delete apiservice v1beta1.external.metrics.k8s.io`
releases it. The metric, the HPA's shape, who owns which object and the failure
modes are [`docs/autoscaling.md`](../../docs/autoscaling.md) (ADR-0018).

## Ratings providers

The metadata gateway's `enrichRatings` (in `agent-metadata`) fills `status.metadata.ratings` on a Movie or Series
(and Series' `status.metadata.firstAired`) from every enabled `MetadataProvider` that declares
ratings sources, in ascending `spec.priority` order: a higher-priority provider's value for a
source is never overwritten by a lower-priority one, and a provider that fails or is disabled
leaves whatever a previous refresh already had (spec §C.2).

| `spec.type` | Sources | `secretRef` key | Status |
| --- | --- | --- | --- |
| `tmdb` | `tmdb` (movies only -- reuses the same fetch that fills `status.metadata` itself; this client has no TMDB series lookup, so it never rates a Series) | `apiKey` | implemented |
| `mdblist` | `imdb`, `tmdb`, `rottenTomatoesCritic`, `rottenTomatoesAudience`, `metacritic`, `trakt`, `letterboxd`, for movies (by TMDB id) and series (by TMDB, else TVDB id) | `apiKey`, optional `apiKeySecondary` | implemented. The quota is per key per day (1000 on the free plan); a second key is spent once the first is out, and a key that is out rests until its `X-RateLimit-Reset`. The probe (`GET /user`) spends no quota |
| `omdb` | `imdb`, `rottenTomatoesCritic`, `metacritic` | `apiKey` | **not yet implemented** -- the CRD accepts the type, but ruling R5 (`docs/superpowers/specs/2026-09-24-index-artwork-ratings-plex-design.md` §C.3) blocks writing the client until a response shape is recorded (`docs/research/ratings-providers.md`); a CR of this type reports `Ready=False` with a message naming the block |

`spec.baseURL` overrides apply the same way they do for every other provider (an e2e stub can
point at itself); `spec.rateLimit` overrides the per-host limiter the controller holds, as for
every provider -- clustarr never defaults a limiter on inside a client library.

## Cardigann definitions

The manager's bundle loader applies Cardigann indexer definitions as
`IndexerDefinition`s at startup, so an `Indexer`'s `spec.definition` can name any of them. By default
they come from the corpus compiled into the binary (Prowlarr's definitions,
packed by `hack/pack-cardigann`); nothing needs mounting.

To pin, trim or update that set without a new image, mount a directory of
definition files -- what `hack/sync-cardigann` writes -- from an existing
ConfigMap or PVC:

```sh
kubectl -n clustarr-system create configmap cardigann-defs --from-file=defs/
helm upgrade --install clustarr charts/clustarr -n clustarr-system \
  --set manager.cardigann.definitions.configMap=cardigann-defs
```

The chart mounts it read-only into the manager at `/etc/clustarr-cardigann` (beside
`/etc/clustarr`, the logging ConfigMap's directory, since 2026-11-10) and sets
`CLUSTARR_CARDIGANN_DEFINITIONS_DIR`. The directory **replaces** the embedded
corpus rather than adding to it, and only files directly in it (`*.yml`,
`*.yaml`) are read. A ConfigMap holds at most 1 MiB, so for the whole corpus
use `existingClaim`. To add or override a single definition on top of the
corpus, create an `IndexerDefinition` instead of mounting anything.
`manager.cardigann.bundled: false` loads no corpus at all when nothing is
mounted. The manager reads the directory once at startup, so restart it after
changing the files.

**Trackers with a login captcha.** Clustarr never solves a captcha (45 bundled
definitions declare one). When the tracker's login page shows it, the
`Indexer` reports `Authenticated=False` with reason `CaptchaRequired`, and the
condition's message names the captcha. The workaround is a browser session:
sign in to the tracker in a browser, copy the Cookie header of a request it
makes, and store it under the `cookie` key of the Secret the Indexer's
`spec.secretRef` names:

```sh
kubectl -n <namespace> patch secret <indexer-secret> --type merge \
  -p '{"stringData":{"cookie":"uid=...; pass=..."}}'
```

The manager and the index agent then use that cookie as the session whenever the captcha appears,
and checks it with the definition's `login.test` on every renewal. When the
tracker expires it, the condition turns to `CredentialsRejected`; sign in
again and replace the cookie.

## Plex provider

`ui` can serve Plex's Custom Metadata Provider protocol (PMS ≥ 1.43.0,
movie and TV libraries only, `docs/research/plex-metadata-provider.md`) read
over the same catalog `ui` already renders the Library page from -- Movie,
Series and Episode `status.metadata`, `status.artwork` and their ratings.

**Adding it in Plex:** *Settings → Metadata Agents → Add Provider*, and
enter each root's URL separately -- one provider per parent type
(Plex's own recommendation, so it can be combined with other providers):

- `http://<host>/plex/movies` for movies
- `http://<host>/plex/tv` for TV shows, seasons and episodes

`<host>` is wherever `ui.plex.externalURL` points (below); PMS must be able
to reach it, unauthenticated, over plain HTTP.

**Music and audiobooks are built, flagged off.** `ui` also carries two
music roots, `http://<host>/plex/music` (Artist -> Album -> track) and
`http://<host>/plex/audiobooks` (Author -> Audiobook -> part), both
declaring Plex's music types 8, 9 and 10 to the shapes
`docs/superpowers/specs/2026-11-10-non-video-libraries-design.md` §7 infers.
They are served only under `ui.plex.musicProvider` (`--plex-music-provider`,
default `false`), and the chart lists their URIs commented out under
`cluster-plex.plex.metadataProviders`, because PMS through 1.43.5.11079
refuses a custom provider declaring those types (`The provider supports
unsupported metadata types`, §7.6's as-run note). Leave both off until a PMS
build accepts the registration; then set `ui.plex.musicProvider=true`,
uncomment the two URIs, and add a music library (`type: artist`) per root.

**It is unauthenticated by the Plex protocol itself.** There is no token,
header or query parameter for auth -- Plex states plainly that "only
unauthenticated requests are currently supported". Anyone who can reach
`ui.plex.externalURL` can read the *entire* catalog: every title, every
poster and backdrop URL, every rating. **Never put this Service, or a path
that routes to it, behind a public ingress.** It belongs on the cluster's
private network only -- the same `ClusterIP` Service the rest of `ui`
already uses, reachable by PMS from inside that network (a Tailscale/VPN
overlay, a private ingress class, or PMS itself running in-cluster), never
through the public ingress `ui.auth.mode` already warns you to keep the
rest of the UI off.

**Photo URLs are signed with a kept Secret.** Cast photos, season posters
and episode stills are provider-hosted, so the provider hands Plex signed
`/art/search` URLs, and Plex stores them. The chart creates
`<release>-ui-art-signing-key` once (64 random characters, carried over on
upgrade and kept on uninstall, `helm.sh/resource-policy: keep`) and gives it
to `ui` as `CLUSTARR_ART_SIGNING_KEY`, so a stored URL survives a restart
and every replica verifies it. Deleting the Secret rotates the key: every
photo URL Plex holds then answers `403` until Plex refreshes the item.

**`ui.plex.enabled`** (default `true`) maps to `--plex-provider`. `false`
unmounts `/plex` entirely -- a plain `404`, not the `503` below -- and
silences the startup warning an empty `externalURL` would otherwise log.

**`ui.plex.externalURL`** (default `""`, env `CLUSTARR_EXTERNAL_URL`) maps
to `--external-url`: the absolute base every `thumb`, `art` and `Image[]`
URL this provider hands Plex is built on (`GET /art/{kind}/{uid}/{type}`,
ADR-0011). It is empty by default because no shipped value could ever guess
an operator's own reachable hostname -- with it empty, both roots answer
`503` with a body naming the flag, logged once at startup, and readiness is
unaffected. Set it to wherever PMS can reach this Service, for example the
in-cluster DNS name if PMS runs as a pod too:

```sh
helm upgrade --install clustarr charts/clustarr -n clustarr-system \
  --set ui.plex.externalURL=http://clustarr-ui.clustarr-system.svc.cluster.local:8080
```

## Web UI: scaling and exposure

The ui is stateless across replicas: it holds no session or login (the only
`ui.auth.mode` is `anonymous`, behind your ingress authentication), every
action it takes is a Kubernetes write any replica serves, and the key that
signs its `/art/search` URLs is the shared `<release>-ui-art-signing-key`
Secret. What each replica duplicates is a cache of the whole library and the
projection round over it, so more replicas cost the apiserver one list and
watch set each, and two on one node buy nothing.

`ui.autoscaling.enabled=true` renders an `autoscaling/v2`
HorizontalPodAutoscaler on the pods' CPU (`targetCPUUtilizationPercentage` of
`ui.resources.requests.cpu`, averaged, which may pass 100: with a 100m
request, 300 adds a pod at 300m each) between `minReplicas` and
`maxReplicas`. The Deployment then carries no `spec.replicas`, so an upgrade
never resets the count the HPA chose (`ui.replicas` beside it fails the
render), its pods take a required anti-affinity on `kubernetes.io/hostname`
(one per node; a fixed `ui.replicas` above 1 takes the same, HPA or not),
and the rollout surges one pod and takes one down at a time, since with
every eligible node taken a surge pod has no node until an old pod frees one.
Where the pods run is the placement profile's with `placement.enabled`
(`ui.placement: controlPlane`: the control-plane nodes, with the profile's
toleration, and `maxReplicas` at most the profile's `replicas`), or
`ui.affinity` and `ui.tolerations` with placement off -- for the control
plane alone, the `controlPlane` profile's node affinity and toleration
verbatim. The HPA needs the metrics API (metrics-server). It is Helm's own
object: the manager's autoscale reconciler ([Autoscaling](#autoscaling))
labels and owns only the HPAs it creates.

`ui.httpRoute.enabled=true` renders a Gateway API HTTPRoute to the ui's
Service: `parentRefs` (the Gateway's name, namespace and the listener's
`sectionName`, verbatim) and `hostnames`, every path to the Service's port.
Attach it only to a listener that is itself behind authentication, or
internal: the ui has no login, and the [Plex provider](#plex-provider) under
`/plex` none by protocol.

## Plex (cluster-plex)

`cluster-plex.enabled=true` installs Plex beside clustarr, in the release's
namespace, from cluster-plex's chart (`oci://ghcr.io/mediactl/charts/cluster-plex`,
a dependency pinned in `Chart.yaml`; its own `values.yaml` documents every key
under `cluster-plex:`). Every Plex pod runs against one library in PostgreSQL:
`templates/plex-db.yaml` renders the CloudNativePG Cluster `<release>-plex-db`
(Postgres 15, `plexDatabase`), kept on uninstall like the release index's.
CloudNativePG must be Ready first, exactly as for `postgres.enabled` above.

The defaults wire it to this release: clustarr's ui as the movie and TV metadata
providers, the two libraries on them, the library read-only from
`storage.data`'s claim at `/media` (clustarr's `/data/media`), and
cluster-plex following clustarr's catalog in this namespace with the plex.tv
account in Secret `plex-token`. Values that name this release's resources are
templates assuming the default fullname; set `cluster-plex.storage.media.existingClaim`
to `storage.data.existingClaim` when you bring your own claim (the default is
`<release>-data`). Pin `cluster-plex.plex.machineIdentifier` to keep a server
identity clients already know, and set `cluster-plex.image.tag` and
`cluster-plex.remux.image.tag` to the images you run.

Live TV (cluster-plex 0.4.0) is on with `livetv.enabled`: `cluster-plex.plex.liveTV.enabled`
(default true) has the Plex lease holder add this release's IPTVProviders to
Plex as DVRs, one per block, each registered at its `status.blocks[].uri` on
the `<release>-livetv` Service. Set both false together.

An IPTVProvider's channels can be planned automatically (2026-11-10, design
`docs/superpowers/specs/2026-11-10-livetv-custom-guides-design.md`): `spec.lineup`
names categories (each a `base`, `groups`, `names`, `exclude`) and the manager's
lineup controller numbers every admitted channel alphabetically within its
category, one DVR block per category; `spec.guideSources.plex` (`credentialsRef`,
`lineups`, `refresh`, `rate`) adds Gracenote grids fetched by the tuner, ahead of
the XMLTV guide. Review it before it writes anything: set `spec.lineup` with
`enabled: false` (the dry run: nothing is written to a channel), read the plan on
the Live TV Channels page (category, number, rule, duplicates, guide source), edit
the categories until it reads right, then set `enabled: true`. The example is
`docs/examples/iptvprovider-lineup.yaml`. The Plex half is cluster-plex's
`plex.liveTV.xmltvGuide`.

## Values

The full reference is `values.yaml` itself -- every value has a comment
explaining what it does and why its default is what it is, organised into
the same sections as this table. `values.schema.json` enforces the types,
enums and formats below (and a handful of cross-field invariants also
enforced at render time by `clustarr.validate` in
`templates/_helpers.tpl`, noted where they overlap) so a bad value fails
immediately with a message naming the exact key, rather than deep inside a
template.

| Key | Description | Default |
| --- | --- | --- |
| `nameOverride`, `fullnameOverride` | Override the chart/release-derived name. | `""` |
| `global.logging.level`/`.format`/`.addSource`/`.subsystems` | The logging knob every pod reads from the `<release>-logging` ConfigMap, mounted at `/etc/clustarr` and polled every 10 s, so an edit reaches a running pod without a restart. `global` so the cluster-plex subchart reads it too. `level` is the floor (`trace`..`fatal`), `format` `json` or `text`, `addSource` adds `file:line`, `subsystems` is per-subsystem levels by dotted prefix (`{livetv: warn, "livetv.tuner": trace}`; the table is `pkg/obs/logging/subsystems.go`). See `docs/observability.md`'s Logging section. | `info`, `json`, `false`, `{}` |
| `logging` | clustarr's own override of `global.logging`, key by key, its `subsystems` merged over the global's; the cluster-plex subchart does not see it. | `{}` |
| `image.registry` | Registry prefix for both images. | `ghcr.io` |
| `image.pullPolicy` | `Always` \| `IfNotPresent` \| `Never`. | `IfNotPresent` |
| `image.clustarr.repository`/`.tag` | The static image: `manager` and `ui`. An empty tag falls back to `.Chart.AppVersion`. | `mediactl/clustarr`, `""` |
| `image.ui.repository`/`.tag` | The ui's: the clustarr image under a tag of its own, to deploy the ui ahead of the manager through the values (a `kubectl set image` is undone by the next Helm run). Moving it rolls the ui alone, its pod template's version label being its tag. Empty, the ui runs `image.clustarr`'s tag; clear it once that has caught up. | `mediactl/clustarr`, `""` |
| `image.native.repository`/`.tag` | The FROM-scratch image: `agent`, `markers` and `transcode` on FFmpeg 9 and ONNX Runtime. Every agent, markers, the download engines and the transcode pools (NVIDIA pools included: the NVIDIA container runtime injects the driver, [ADR 0015](../../docs/adr/0015-no-cuda-image.md)) run it. | `mediactl/clustarr/native`, `""` |
| `image.model.repository`/`.tag` | The model engine's image: `model` (`cmd/model`) with llama.cpp's libraries and the CUDA runtime. Every `Model`'s pod runs it (`models.enabled`). An empty tag falls back to `.Chart.AppVersion`. | `mediactl/clustarr/model`, `""` |
| `imagePullSecrets` | `[{name: ...}, ...]`. | `[]` |
| `natsUrl` | External NATS URL; leave empty to use the bundled `nats` subchart. | `""` |
| `natsSingleNode` | Force single-node (R1) JetStream topology; `null` derives it from the bundled subchart. Only the manager ensures topology. | `null` |
| `nats.enabled` | Install the bundled `nats` subchart. | `true` |
| `nats.config.cluster.replicas` | NATS cluster size; R3 in production, drop to 1 on kind. | `3` |
| `nats.config.jetstream.fileStore.pvc.size` | JetStream file store PVC size. | `20Gi` |
| `nats.container.merge.resources` / `nats.container.env.GOMEMLIMIT` | The NATS server's resources and Go soft limit, sized for every client reconnecting at once: `1Gi` was OOM-killed during an upgrade on a library of 15,000 episodes and 12,000 files. Keep `GOMEMLIMIT` below the memory limit. | `512Mi` request, `2Gi` limit, `1800MiB` |
| `postgres.enabled` | Run the index agent's release index on a CloudNativePG `Cluster` instead of local SQLite. See [Postgres release index](#postgres-release-index). | `false` |
| `postgres.cluster.instances` | CNPG `Cluster.spec.instances` (Postgres streaming replicas). Unset is 1, or a onePerNode placement profile's count. | unset |
| `postgres.cluster.placement` | The placement profile the `Cluster` takes with `placement.enabled`: `controlPlane` is three instances, one per control-plane node, with its toleration. Unset moves nothing. | unset |
| `postgres.cluster.affinity` | CNPG `Cluster.spec.affinity`, verbatim, laid over the profile's: how to place the instances (three on the control plane, one per node) with `placement.enabled` off. `plexDatabase.affinity` is the same for Plex's database. | `{}` |
| `postgres.cluster.primaryUpdateMethod`/`.synchronous`/`.maxSlotWalKeepSize` | With more than one instance: the update method (unset is `switchover`), CNPG `postgresql.synchronous` (unset keeps asynchronous streaming; the index is rebuilt from the feeds), and `max_slot_wal_keep_size`. | unset, unset, `2GB` |
| `postgres.cluster.parameters` | CNPG `postgresql.parameters`, verbatim, merged over the defaults (a key set to `null` removes one). The defaults fit the `2Gi` memory limit and the library store's load, measured on talos: `shared_buffers` a quarter of the limit, so a scan of any library table stays cached; `work_mem` past the sorts that spilled; `random_page_cost` for an SSD; `jit` off; `track_io_timing` on; and `pg_stat_statements` loaded (`pg_stat_statements.max`). Changing `shared_buffers` or loading a library restarts every instance, the primary by switchover. | `shared_buffers` `512MB`, `effective_cache_size` `1536MB`, `work_mem` `16MB`, `random_page_cost` `1.1`, `jit` `off`, `track_io_timing` `on`, `pg_stat_statements.max` `5000` |
| `postgres.cluster.resources` | CNPG `Cluster.spec.resources`, every instance's. Requests and a memory limit keep an instance out of BestEffort, which a node short of memory kills first; no CPU limit. `plexDatabase.resources` is the same for Plex's database (requests `100m`/`512Mi`, limit `3Gi`). | requests `50m`/`768Mi`, limit `2Gi` |
| `postgres.cluster.storage.size`/`.storageClass` | The `Cluster`'s own PVC. | `5Gi`, `""` |
| `postgres.existingSecret` | An existing Secret (key `uri`) to use instead of the one CNPG's `bootstrap.initdb` creates. Setting it also stops the chart rendering its own `Cluster`. | `""` |
| `cloudnative-pg.enabled` | Install the CloudNativePG operator as a chart dependency. Most clusters install it once, cluster-wide, instead -- leave this `false` and set only `postgres.enabled=true` in that case. | `false` |
| `postgres.cnpg.enabled` | The library store's database is declared to CloudNativePG by the manager, not rendered by this chart (ADR-0033). The chart renders a declaration, and the manager's pod applies it before the manager starts (`manager postgres declare`): the `Cluster` from `postgres.cluster`, a `DatabaseRole` per role, a `Database` per database with its schemas and extensions, then waits until the operator has made them and until the Secret the manager reads its address from holds one (which is why the manager's reference to that Secret is optional in this mode and no other: the init container waits, where everywhere else the kubelet does). A first install that also sets `cloudnative-pg.enabled` is one step. An install that turns it on keeps its databases: objects that exist are applied to, and a role or database PostgreSQL holds with no object gets one that states what it already is. Nothing is deleted. | `false` |
| `postgres.cnpg.cluster` | Further fields of the `Cluster`'s spec, verbatim, laid over what `postgres.cluster` produces (`imageName`, `backup`, `monitoring`, ...); a list replaces the list. | `{}` |
| `postgres.cnpg.roles`/`.databases`/`.secrets` | Roles as `DatabaseRole` specs, databases as `Database` specs (an extension: `extensions: [{name: bloom, ensure: present}]`), and password Secrets the manager makes once when absent. What a spec states is done to the database. | `[]` |
| `postgres.cnpg.needs` | What code requires of a database, which is less than a spec: `database`, `owner`, `schemas`, `extensions`, and `init`. A schema or extension that is there meets the need where it is. `init` is init SQL (`sql` kept by the manager and run as the owner, or a `configMap`/`secret` and `key` somebody else keeps), run by the `Cluster`'s `bootstrap.initdb.postInitApplicationSQLRefs` when it creates the database, and never added to a `Cluster` that exists. The manager's own schema is declared so by the binary: its pod then starts with `CLUSTARR_POSTGRES_INIT_SQL` and sends no schema statement to a database that came with it. | `[]` |
| `cluster-plex.postgres.cnpg.enabled` | The same for Plex's database (`plexDatabase`, with `plexDatabase.cnpg` for its `cluster`, `roles`, `databases`, `needs`, `secrets`): clustarr's manager declares it from a second init container, with the schemas and extensions cluster-plex needs, and cluster-plex waits for them instead of creating them. With a cluster-plex chart from 0.6.19 the database is created with Plex's tables in it, from the init SQL that chart ships. | `false` |
| `postgres.cnpg.externalSecrets.enabled` | With `postgres.cnpg.enabled`: the password Secrets of the declared database (the filers' and every one in `postgres.cnpg.secrets`) are made by [External Secrets](https://external-secrets.io/) and not by the manager. The manager declares a `Password` generator and an `ExternalSecret` for each Secret, as [CloudNativePG documents](https://cloudnative-pg.io/docs/1.31/cncf-projects/external-secrets/), and its pod waits for each to be synced. The chart renders neither, so one install can bring the operator and use it. A Secret that is already there, with no `ExternalSecret` of its name, is left as it is: delete it to have it made again, then restart what reads it. `plexDatabase.cnpg.externalSecrets` is the same for Plex's database. | `false` |
| `postgres.cnpg.externalSecrets.generator` | The generator: `name` (empty is the Cluster's name with `-password`), `create` (`false` names one that is in the namespace already) and `spec`, the `Password` generator's own, verbatim. | 40 characters, 8 digits, no symbols |
| `postgres.cnpg.externalSecrets.spec` | Further fields of every `ExternalSecret`'s spec, verbatim. Empty, a password is made once (`refreshPolicy: CreatedOnce`). `refreshInterval: 24h` rotates it: CloudNativePG sets the role's new password, and clustarr's own processes follow it with no restart ("A rotated password" under The library store). It is one spec for every `ExternalSecret` of the declaration, the SeaweedFS filers' among them, and the filers read their password from the environment once: with `seaweedfs.enabled`, a rotation locks them out at their next connection until they are restarted. | `{}` |
| `postgres.cnpg.certManager.enabled` | With `postgres.cnpg.enabled`: the Cluster's server certificate is issued by [cert-manager](https://cert-manager.io/) and not made by CloudNativePG, as [its certificates page](https://cloudnative-pg.io/docs/1.31/certificates/) describes. The manager declares the `Certificate`, waits until it is issued, and only then declares the Cluster, whose `spec.certificates` names the Secret. The chart renders none of it and does not install cert-manager. `plexDatabase.cnpg.certManager` is the same for Plex's database. | `false` |
| `postgres.cnpg.certManager.issuerRef` | `name`, `kind` (`Issuer` or `ClusterIssuer`) and `group` of an issuer that is there already. It must put `ca.crt` in what it issues, which an ACME issuer does not. With no `name` the manager declares the issuers too: a self-signed `Issuer` and an authority of the Cluster's own. | no name, `Issuer`, `cert-manager.io` |
| `postgres.cnpg.certManager.server.spec` | Further fields of the server `Certificate`'s spec, verbatim (`duration`, `renewBefore`, `privateKey`). `dnsNames` are added to the names of the Cluster's three Services. | `{}` |
| `postgres.cnpg.certManager.client.enabled`/`.spec` | The replicas' client certificate (`streaming_replica`) from cert-manager too. Its authority is then the one PostgreSQL trusts for every client certificate: with an `issuerRef`, name only an issuer that is this Cluster's own. | `false`, `{}` |
| `external-secrets.enabled` | Install the External Secrets operator as a chart dependency. Like CloudNativePG, most clusters that have it install it once, cluster-wide -- leave this `false` then. It needs no ordering with `postgres.cnpg.externalSecrets.enabled`: what the manager declares is offered again until the operator is up. | `false` |
| `autoscaling.enabled` | The manager scales the queue-driven workloads through its own External Metrics API. See [Autoscaling](#autoscaling). | `true` |
| `metrics.secure` | Serve the manager's and every agent's metrics on `:8443` over HTTPS. `false` passes `--metrics-secure=false` and serves plain HTTP, for a scraper that cannot speak TLS to a pod (Grafana Alloy's `discovery.kubelet` scrapes every declared port over http); the `ServiceMonitor`s then scrape http with no token. Anyone who can reach a pod can read its metrics then. | `true` |
| `metrics.serviceMonitor.enabled` | Create `ServiceMonitor`s (needs the Prometheus Operator CRDs). | `false` |
| `metrics.prometheusRule.enabled` | Create a `PrometheusRule` alerting on any NATS slow-consumer drop (`ClustarrNATSSlowConsumer`, ADR-0020 §3; needs the Prometheus Operator CRDs). | `false` |
| `metrics.grafanaDashboard.enabled` | Create a ConfigMap holding the Grafana dashboard `Clustarr` (`dashboards/clustarr.json`, uid `clustarr`) for Grafana's dashboard sidecar (the grafana chart's or kube-prometheus-stack's `sidecar.dashboards`). It picks a Prometheus data source in a variable and filters by namespace and pod. | `false` |
| `metrics.grafanaDashboard.namespace` | The ConfigMap's namespace: Grafana's own when its sidecar searches only that one. Empty is the release's. | `""` |
| `metrics.grafanaDashboard.labels` | The labels the sidecar selects on. | `grafana_dashboard: "1"` |
| `metrics.grafanaDashboard.annotations` | For example `grafana_folder: Media`, where the sidecar's `folderAnnotation` is `grafana_folder`. | `{}` |
| `storage.data.existingClaim` | Bring your own `/data` claim instead of provisioning one. | `""` |
| `storage.data.storageClass` | `StorageClass` for the chart-provisioned `/data` claim. **Read [Storage](#storage) before installing for real.** | `""` |
| `storage.data.accessMode` | Must be `ReadWriteMany` when `existingClaim` is unset (`clustarr.validate` fails otherwise). | `ReadWriteMany` |
| `storage.data.size` | `/data` PVC size. | `100Gi` |
| `storage.index.existingClaim`/`.storageClass`/`.size` | The index agent's `ReadWriteOnce` SQLite index PVC, kept on uninstall. Not rendered when `postgres.enabled`. | `""`, `""`, `5Gi` |
| `podSecurityContext` | Pod-level `securityContext` for every PVC-mounting workload (`fsGroup` chowns a fresh PVC root to uid 1000). | see `values.yaml` |
| `securityContext` | Container-level `securityContext` (non-root, read-only rootfs, all capabilities dropped). | see `values.yaml` |
| `manager.slots` | Transcode admission per hardware class (`--slots`), e.g. `cpu=2,nvidia=1,intel=1`. | `cpu=2,nvidia=1,intel=1` |
| `manager.intelRenderGroups` | GIDs of the host group owning `/dev/dri/renderD*` on the Intel GPU nodes (`--intel-render-groups`), added to every Intel transcode pod as `supplementalGroups`. Host-specific, so no default. | `[]` |
| `manager.gpuNodeLabelNvidia`/`.gpuNodeLabelIntel` | Override the node labels that mark GPU nodes. Empty uses `nvidia.com/gpu.present` and `intel.feature.node.kubernetes.io/gpu`. | `""` |
| `manager.cardigann.bundled` | Load the Cardigann corpus compiled into the binary (`--cardigann-bundled`). See [Cardigann definitions](#cardigann-definitions). | `true` |
| `manager.cardigann.definitions.configMap`/`.existingClaim`/`.subPath` | A ConfigMap or PVC of definition files, mounted read-only into the manager as `--cardigann-definitions-dir`, **replacing** the corpus; one, not both. | `""` |
| `manager.graftConcurrency` | Audio grafts running at once in the namespace (`--graft-concurrency`): the admission ledger's graft slots, each a CPU pod of a cpu pool's size. | `2` |
| `manager.videoTranscodeLease` | `<namespace>/<name>` of cluster-plex's video-transcode Lease (`--video-transcode-lease`): while it counts a conversion on the GPU pool, transcode admission admits no new file to intel, and running encodes finish. With cluster-plex's `videoTranscode` on, `<release namespace>/cluster-plex-video-transcodes`. | `""` |
| `manager.intelWorkLease` | `<namespace>/<name>` of the Lease transcode admission publishes its intel work in (`--intel-work-lease`; annotation `clustarr.io/intel-work`, renewed every 10 s while above zero): the running, queued and Planned intel files and the gpu files it holds for cluster-plex's conversions. cluster-plex's manager reads it to send Plex's conversions to its CPU pool while clustarr holds intel work, so clustarr keeps both of the Intel GPU's video engines. The namespace must be the manager's own (its leader-election Role grants the writes there), e.g. `<release namespace>/clustarr-intel-work`. Empty publishes nothing. | `""` |
| `manager.engineMemoryLimits.usenet`/`.torrent` | Memory limit of a download engine pod whose `DownloadClient.spec.resources` sets none (`--engine-memory-limit-usenet`/`-torrent`); its Go memory limit is 90% of it and it requests `512Mi`. A `DownloadClient`'s own memory limit wins. See [GOMEMLIMIT](#gomemlimit). | `8Gi`, `2Gi` |
| `manager.remediation.concurrency` | MediaFiles and items the remediation loop reconciles at once (`--remediation-concurrency`, 1-64). | `16` |
| `manager.remediation.bulkWritesPerSecond` | MediaFile status applies per second that no grant, answer, intent or first probe caused (`--remediation-bulk-writes-per-second`); `0` disables the pacing. | `25` |
| `manager.remediation.ioWorkers` | Goroutines for the loop's `/data` calls (`--remediation-io-workers`, 1-64). | `8` |
| `manager.resources`/`.nodeSelector`/`.tolerations`/`.affinity` | The manager's resources (also the input to [GOMEMLIMIT](#gomemlimit)) and scheduling; the default memory includes 128Mi for the Live TV tuner's stream buffers. It always runs one replica. | see `values.yaml` |
| `models.enabled` | Served language models (ADR-0035): the manager's model controller, which runs each `Model` (`clustarr.io/v1alpha1`, made in the ui's settings) as a StatefulSet of `image.model`'s engine, one pod or none, with a volume claim for its weights, and the headless `<release>-models` Service every model's pod answers under (`http://model-<name>-0.<release>-models.<namespace>.svc:8080`). `false` renders neither, and a Model is left as it is declared. | `false` |
| `models.hubEndpoint` | The hub every `Model`'s `hf://` source is downloaded from (`--model-hub-endpoint`, the engine's `HF_ENDPOINT`): an `http` or `https` URL, such as a mirror's. Used with `models.enabled`. Empty is huggingface.co. | `""` |
| `livetv.enabled` | Live TV: the IPTVProvider and IPTVChannel controllers and the HDHomeRun tuner in the manager, the `<release>-livetv` Service (port 80 to the tuner), and the NetworkPolicy below. `false` renders `--livetv-bind-address=0` and none of them. | `true` |
| `livetv.port` | The tuner's container port (`--livetv-bind-address=:<port>`). | `5004` |
| `livetv.networkPolicy.enabled` | A NetworkPolicy on the manager pod admitting the tuner port only from `allowFrom`; every other manager port stays open. `false` for a CNI that enforces none. | `true` |
| `livetv.networkPolicy.allowFrom` | NetworkPolicyPeers allowed to reach the tuner port. Narrow the default with a `namespaceSelector` naming Plex's namespace. | Plex's pods (`app.kubernetes.io/component: plex`) in any namespace |
| `agents.<domain>.enabled` | Render that agent (`catalog`, `events`, `metadata`, `import`, `index`, `caption`). | `true` |
| `agents.<domain>.replicas` | Replicas with `autoscaling.enabled=false` (`catalog`, `events`, `import`, `caption`). `metadata` and `index` always run one. | `1` |
| `agents.<domain>.consumerSlots` | Per-pod handler slots by consumer (`CLUSTARR_CONSUMER_SLOTS`), also the HPA's per-pod target; only that domain's consumers. | `{}` |
| `agents.<domain>.resources`/`.nodeSelector`/`.tolerations`/`.affinity` | Standard resources and scheduling. | see `values.yaml` |
| `agents.recommend.ratings.enabled`/`.dataset` | Fetch the public ratings and train the film libraries' recommendation models from them (ADR-0034). MovieLens 32M is for research use: no commercial use without GroupLens's permission, and acknowledgement of Harper and Konstan (2015) is required; `values.yaml` has the terms. Off, a model holds its content table alone. The switch governs fetching alone: an object already in the store is trained from either way. A cluster with no way out to `files.grouplens.org` puts it with `hack/recommend-ratings -put`. | `false`, `movielens-32m` |
| `agents.recommend.llm.url`/`.model` | The server the recommend agent and the llm import lists ask (the root without `/v1`) and the model's name there. An empty `url` says `model` names a Model clustarr serves, which needs `models.enabled`: a Model in `Auto` is woken before a turn is due and sleeps after. | `http://llama-swap.llama-swap.svc.cluster.local:8080`, `qwen4-35b-a3b` |
| `agents.recommend.content.encoder` | What makes a model's content table: `auto`, `facts` (the catalog's facts) or `cards` (a vector of a short text about each title). `auto` is `facts` for a film library, and for the others `cards` when `content.embed.url` is set, else `facts`. | `auto` |
| `agents.recommend.content.search` | What answers the library search when no title holds what was typed, taking it for a description: `off`, `words` (words shared with a title's facts) or `vectors` (those and the model at `content.embed`, which is sent every film's and series' overview; TMDB's terms restrict its content's use with AI applications). | `off` |
| `agents.recommend.content.embed.url`/`.model` | The embeddings server the `cards` encoder asks (`POST /v1/embeddings`, OpenAI's shape; the root without `/v1`) and its model. It is sent each title's public facts. Set both or neither. When it fails, that training uses `facts`. | `""`, `""` |
| `agents.recommend.resources` | The recommend agent's requests and limits. A training holds matrices of a library's titles squared (ADR-0034), so the limits are higher than the other agents'. | requests `10m`, `48Mi`; limits `cpu: "2"`, `memory: 1Gi` |
| `agents.index.facade.service.type`/`.port` | The Torznab facade Service (`/{indexer}/api`, `/{indexer}/download`, `/search/api`). | `ClusterIP`, `8080` |
| `agents.index.facade.apiKeySecret` | Secret holding the facade's API keys, named to the manager and the index agent alike; empty means `<release>-index-facade`, created by the manager with one random key. | `""` |
| `markers.enabled`/`.replicas`/`.consumerSlots`/`.coresPerSlot`/`.resources` | Skip-segment detection, a pod per node. Its per-pod analyses are `consumerSlots.markers-analyze` when set, else one per `coresPerSlot` of the pod's CPUs, from 1 to 8; `resources` sets no CPU limit, so they follow the node. | `true`, `1`, `{}`, `2`, requests 250m/512Mi, limit 4Gi memory |
| `ui.auth.mode` | The web UI's authentication mode (`--auth-mode`), chosen explicitly: the binary refuses to serve without one. `anonymous`, the only mode, serves every request without a login -- put the Service behind ingress authentication and never expose it directly. | `anonymous` |
| `ui.plex.enabled` | Mount the Plex Custom Metadata Provider routes (`--plex-provider`). See [Plex provider](#plex-provider). | `true` |
| `ui.plex.externalURL` | Absolute base every `thumb`/`art`/`Image[]` URL is built on (`--external-url`). Empty means the provider roots answer `503` naming the flag. **Unauthenticated by protocol -- never a public ingress hostname.** | `""` |
| `ui.plex.musicProvider` | Also serve the music and audiobook roots, `/plex/music` and `/plex/audiobooks` (`--plex-music-provider`). Keep `false` until a PMS build accepts a provider declaring types 8, 9 and 10; see [Plex provider](#plex-provider). | `false` |
| `ui.service.type`/`.port` | The web UI's Service. | `ClusterIP`, `8080` |
| `ui.autoscaling.enabled` | An HPA on the ui's CPU between `minReplicas` and `maxReplicas`, the pods one per node; the Deployment then has no `spec.replicas`. See [Web UI](#web-ui-scaling-and-exposure). | `false` |
| `ui.autoscaling.minReplicas`/`.maxReplicas`/`.targetCPUUtilizationPercentage`/`.behavior` | The HPA's bounds, CPU target (a percentage of `ui.resources.requests.cpu`, above 100 allowed) and `autoscaling/v2` behavior. `maxReplicas` is at most a onePerNode profile's `replicas`. | `1`, `3`, `70`, `{}` |
| `ui.httpRoute.enabled` | A Gateway API HTTPRoute to the ui's Service, from `parentRefs` (required) and `hostnames`, with `annotations`. Only behind an authenticated or internal listener. | `false` |

`imagePullSecrets`, `nodeSelector`, `tolerations` and `affinity` are plain
Kubernetes structures and intentionally not constrained further by the
schema beyond their shape.
