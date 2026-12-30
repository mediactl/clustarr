# Prerequisites

| | Requirement |
| --- | --- |
| Kubernetes | 1.31 or later; 1.37 for agents that scale to zero |
| Helm | 3.x or 4.x |
| Storage | One `ReadWriteMany` StorageClass for `/data`, or a claim you already have |
| Postgres | [CloudNativePG](https://cloudnative-pg.io/) running in the cluster before the install, or a Postgres of your own |
| Object storage | Three control-plane nodes for the bundled SeaweedFS, or an S3 of your own |

## Kubernetes

The CRDs use CEL validation rules, which need Kubernetes 1.31. The manager scales its queue-driven
workers to zero through `HorizontalPodAutoscaler`s, which needs the `HPAScaleToZero` feature, on by
default from Kubernetes 1.37. On an older cluster the manager keeps one replica of each and records
a `ScaleToZeroUnavailable` Event; nothing else changes.

Only one `APIService` may hold `v1beta1.external.metrics.k8s.io`. The manager serves it by default
to feed its own autoscalers. Where KEDA or prometheus-adapter already holds it, install with
`autoscaling.enabled=false`; see [Autoscaling](../03_topics/07_operations/04_autoscaling.md).

## The shared volume

Every process that touches media mounts one volume at `/data`: the manager, the import and caption
agents, markers, the download engines and the transcode pools. An import is a hardlink or an
atomic rename inside that one filesystem, which is why it must be exactly one volume shared by all
of them.

- It must be `ReadWriteMany`. CephFS is preferred; NFS and Longhorn RWX work.
- It must support hardlinks and atomic renames. SMB and exFAT do not, and do not work.
- Set `storage.data.storageClass` to your RWX class, or `storage.data.existingClaim` to a claim you
  already created.

> [!WARNING]
> Leaving `storage.data.storageClass` unset is the most common way an install goes wrong. The claim
> then binds against the cluster's default class, which is usually `ReadWriteOnce`, and stays
> `Pending` with no error from Helm. Always check `kubectl -n clustarr-system get pvc` after
> installing.

[Storage](../03_topics/07_operations/01_storage.md) covers sizing and the directory layout.

## Postgres

The library store is a Postgres database. By default the chart renders a CloudNativePG `Cluster`
for it, so the CloudNativePG operator must already be running: its admission webhook refuses a
`Cluster` until the operator's own Deployment is ready.

```sh
kubectl wait --for=condition=Available deployment/cnpg-controller-manager \
  -n cnpg-system --timeout=120s
```

If CloudNativePG is not installed, either install it first on its own, or let the chart install
it in two steps as [the chart install](02_helm-chart-installation.md#installing-cloudnativepg-with-the-chart)
shows. To use a Postgres you run yourself, see
[The library store](../03_topics/07_operations/02_library-store.md#an-outside-postgres).

## Object storage

Artwork, segment fingerprints, `.nzb` bodies and Live TV's playlists and guides are kept in S3
buckets, one per store. By default the chart's `seaweedfs` subchart provides the S3, sized to the
minimum: three masters, three volume servers and three filers, one of each per control-plane
node.

A cluster with fewer than three control-plane nodes either lowers the replica counts or brings
its own S3. Both are shown in [Object storage](../03_topics/07_operations/03_object-storage.md).

## What you bring

Clustarr comes with no accounts, subscriptions or credentials. Depending on what you use, you
need:

| For | You need |
| --- | --- |
| Movie and series metadata | A TMDB API key; a TheTVDB key for series |
| Music, books, audiobooks, manga | Nothing to start: the manager seeds the providers that need no key. A key for each of the others you enable, such as ComicVine for western comics |
| Searching | At least one Torznab or Newznab indexer, or a tracker a bundled definition covers |
| Usenet downloads | A usenet provider account |
| Subtitles | An account with each provider you enable |
| Live TV | An IPTV subscription: an Xtream Codes account or an M3U playlist |
| Plex beyond the metadata provider | [cluster-plex](https://github.com/mediactl/clusterplex) and the server owner's Plex token |

You are responsible for having the right to download, stream and keep everything you ask
Clustarr for. See [Licence and lawful use](../05_reference/07_licence.md).

## Optional

- **GPU nodes** for hardware transcoding: [GPU nodes](../03_topics/07_operations/05_gpu-nodes.md).
- **The Prometheus Operator** CRDs for the chart's `ServiceMonitor`s and alert rule, and Grafana's
  dashboard sidecar for its dashboard: [Monitoring](../03_topics/07_operations/06_monitoring.md).
- **A Gateway API implementation** for the chart's `HTTPRoute`s to the UI and to public artwork.
