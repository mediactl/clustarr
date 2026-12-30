# Quick start

This guide installs Clustarr with its Helm chart, declares the smallest set of settings that lets
a movie be found, downloaded and imported, and adds one. It takes the short path through each
step; [Installation](../02_installation/00.md) has the detail.

## Prerequisites

- A Kubernetes cluster, 1.31 or later, and `kubectl` pointed at it.
- [Helm](https://helm.sh/docs/intro/install/) 3.x or 4.x.
- A `ReadWriteMany` StorageClass for the shared `/data` volume.
- [CloudNativePG](https://cloudnative-pg.io/) running in the cluster.
- A TMDB API key, one indexer and, for usenet, a provider account.

[Prerequisites](../02_installation/01_prerequisites.md) explains each and what to do when you lack
one, for example on a cluster with fewer than three control-plane nodes.

## Install Clustarr

No versioned release has been cut yet, so the chart is installed from a checkout and the image
tags are named explicitly.

```sh
git clone https://github.com/mediactl/clustarr.git
cd clustarr

helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm repo add cloudnative-pg https://cloudnative-pg.github.io/charts
helm repo add external-secrets https://charts.external-secrets.io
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

Check that the volume bound and the pods started:

```sh
kubectl -n clustarr-system get pvc clustarr-data
kubectl -n clustarr-system get pods
```

> [!WARNING]
> The web UI refuses to start without an explicit `ui.auth.mode`. The chart's default,
> `anonymous`, serves every request without a login and must sit behind your ingress's own
> authentication. See [Authentication and exposure](../03_topics/06_web-ui/01_authentication.md).

If a pod sits in `ImagePullBackOff` or the claim stays `Pending`, see
[Troubleshooting](../03_topics/07_operations/07_troubleshooting.md): those are the two most common
first-install failures.

## Declare the settings

Settings are plain custom resources. This is the smallest set that lets a movie be found,
downloaded and imported: a metadata provider, a root folder, an indexer and a download client.
`QualityProfile` is cluster-scoped and the manager seeds the built-in profiles at start, so
`hd-bluray-web` below already exists (`kubectl get qualityprofiles`).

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

Save it as `settings.yaml`, fill in the placeholders and apply it:

```sh
kubectl apply -f settings.yaml
```

Each kind reports whether it works in its status:

```sh
kubectl -n clustarr-system get rootfolders,indexers,downloadclients,metadataproviders
kubectl -n clustarr-system describe indexer my-indexer
```

Wait until each reads `Ready`. The manager builds a download client's engine pod itself, so that
one takes a little longer than the rest.

## Add a movie

Items are added in the web UI, by an import list, or by a root-folder scan that finds them on
disk. Reach the UI through your ingress, or directly:

```sh
kubectl -n clustarr-system port-forward svc/clustarr-ui 8080
```

Open `http://localhost:8080` and add a movie from the library page. A root folder searches for
an item as soon as it is added unless its `defaults.searchOnAdd` says otherwise, so the search
starts at once. The activity and downloads pages show what is in flight, and the movie's own page
shows its files with their transcode, subtitle and marker state.

For anything the UI does not show, read the library store with SQL. The download queue, for
example:

```sh
kubectl -n clustarr-system exec clustarr-postgres-1 -c postgres -- \
  psql -U postgres -d clustarr -c \
  "select name, download_phase from library.movie where download_phase is not null"
```

> [!NOTE]
> Read only. A repair is a spec change through the UI or a settings resource, never a hand
> `UPDATE`: the manager's ownership records live in the same rows.

## Where to go next

- **More of the library**: [root folders and scans](../03_topics/01_library/01_root-folders.md),
  [quality profiles](../03_topics/01_library/02_quality-profiles.md) and
  [import lists](../03_topics/01_library/04_import-lists.md).
- **Usenet**: a [usenet download client](../03_topics/02_search-and-downloads/02_download-clients.md#usenet)
  with your provider.
- **Transcoding**: a [`TranscodeProfile`](../03_topics/03_processing/01_transcoding.md) selects
  files and a hardware class.
- **Subtitles**: a provider per source and a
  [`SubtitleProfile`](../03_topics/03_processing/02_subtitles.md) for the languages wanted.
- **Plex**: the [metadata provider](../03_topics/04_plex/01_metadata-provider.md), and the rest
  through [cluster-plex](../03_topics/04_plex/02_server-and-libraries.md).
- **Live TV**: an [`IPTVProvider`](../03_topics/05_live-tv/01_providers-and-channels.md) with a
  lineup.
- **Monitoring**: [metrics, logs and traces](../03_topics/07_operations/06_monitoring.md).
