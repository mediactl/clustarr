# Helm chart

The chart in [`charts/clustarr`](https://github.com/mediactl/clustarr/tree/main/charts/clustarr) is
the install for a real cluster. It is an umbrella chart: NATS, CloudNativePG, SeaweedFS and
cluster-plex are conditional dependencies. Every value is documented in
[`values.yaml`](../05_reference/02_helm-values.md), and `values.schema.json` rejects a bad value
with a message naming the key.

## Install

No versioned chart has been published yet, so install from a checkout of the repository.

```sh
git clone https://github.com/mediactl/clustarr.git
cd clustarr

helm repo add nats https://nats-io.github.io/k8s/helm/charts/
helm repo add cloudnative-pg https://cloudnative-pg.github.io/charts
helm repo add external-secrets https://charts.external-secrets.io
helm repo add seaweedfs https://seaweedfs.github.io/seaweedfs/helm
helm dependency build charts/clustarr
```

`helm dependency build` must run before `lint`, `template` or `install` even with every dependency
left at its default, because Helm checks that each declared dependency is present under `charts/`
whether or not its condition is true.

Apply the CRDs, then install:

```sh
# Helm does not manage CRDs: apply them first, and again before every upgrade.
kubectl apply --server-side -f config/crd/bases/

# The images CI published for the head of a push to main.
tag=sha-$(git rev-parse --short=7 origin/main)

helm install clustarr charts/clustarr --namespace clustarr-system --create-namespace \
  --set storage.data.storageClass=<your RWX class> \
  --set image.clustarr.tag=$tag --set image.native.tag=$tag --set image.livetv.tag=$tag
```

Read the notes Helm prints after the install, or `helm get notes clustarr`. They list every
workload and its replica count for the values you used, and repeat the storage warning when
neither a storage class nor an existing claim is set.

### Image tags

The chart's default image tag is its `appVersion`, which names a version that was never
published. Until a release is cut, name the tags yourself:

| Value | Image | Runs |
| --- | --- | --- |
| `image.clustarr.tag` | `ghcr.io/mediactl/clustarr` | `manager` and `ui` |
| `image.native.tag` | `ghcr.io/mediactl/clustarr/native` | Every agent, markers, the download engines and the transcode pools |
| `image.livetv.tag` | `ghcr.io/mediactl/clustarr` | The Live TV executor |
| `image.ui.tag` | `ghcr.io/mediactl/clustarr` | The ui alone, to deploy it ahead of the manager; empty follows `image.clustarr.tag` |

CI publishes `:main` and `:sha-<short>` for the head of each push to `main`, not for every commit.
Pick a tag from the
[package's tag list](https://github.com/mediactl/clustarr/pkgs/container/clustarr) if the one you
computed does not exist.

### Installing CloudNativePG with the chart

CloudNativePG's admission webhook fails closed until its own Deployment is ready, so an install
that would create the operator and the library store's `Cluster` in one pass is refused at render
time. Where the operator is not already running, install in two steps:

```sh
helm install clustarr charts/clustarr -n clustarr-system --create-namespace \
  --set cloudnative-pg.enabled=true --set library.cluster=false --wait
helm upgrade clustarr charts/clustarr -n clustarr-system \
  --set cloudnative-pg.enabled=true
```

Until the second step the manager, the ui and the agents that read the library wait for a Secret
that does not exist yet. Pass your other values to both commands.

## A values file

For anything beyond a first look, keep your values in a file. This one names the storage class,
pins the images, exposes the UI through a Gateway and turns on the monitoring objects.

```yaml
image:
  clustarr:
    tag: "sha-0123abc"
  native:
    tag: "sha-0123abc"
  livetv:
    tag: "sha-0123abc"

storage:
  data:
    storageClass: cephfs
    size: 2Ti

ui:
  auth:
    mode: plex                 # sign in with a plex.tv account
  httpRoute:
    enabled: true
    parentRefs:
      - name: internal
        namespace: gateway
        sectionName: https
    hostnames:
      - clustarr.example.internal

metrics:
  serviceMonitor:
    enabled: true
  prometheusRule:
    enabled: true
  grafanaDashboard:
    enabled: true
```

```sh
helm upgrade --install clustarr charts/clustarr -n clustarr-system --create-namespace -f values.yaml
```

## The values that matter most

| Value | Default | What to decide |
| --- | --- | --- |
| `storage.data.storageClass` / `.existingClaim` | unset | Your RWX class or claim. See [Storage](../03_topics/07_operations/01_storage.md). |
| `storage.data.size` | `100Gi` | The whole library plus in-flight downloads and transcodes. |
| `library.cluster` | `true` | Whether the chart renders the library store's CloudNativePG `Cluster`. See [The library store](../03_topics/07_operations/02_library-store.md). |
| `seaweedfs.enabled`, `objectStorage.*` | bundled SeaweedFS | The bundled S3 or your own. See [Object storage](../03_topics/07_operations/03_object-storage.md). |
| `nats.config.cluster.replicas` | `3` | One on a single-node cluster. |
| `autoscaling.enabled` | `true` | `false` where KEDA or prometheus-adapter holds the External Metrics API. |
| `ui.auth.mode` | `anonymous` | `anonymous` behind your own authentication, or `plex`. See [Authentication and exposure](../03_topics/06_web-ui/01_authentication.md). |
| `ui.plex.externalURL` | empty | The address Plex reaches the metadata provider at. See [The metadata provider](../03_topics/04_plex/01_metadata-provider.md). |
| `manager.slots` | `cpu=2,nvidia=1,intel=1` | Transcodes running at once per hardware class. |
| `placement.enabled` | `false` | Run the control plane on control-plane nodes and the workers elsewhere. |
| `livetv.enabled` | `true` | `false` to leave Live TV out. |
| `cluster-plex.enabled` | `false` | Install Plex beside Clustarr. See [Server and libraries](../03_topics/04_plex/02_server-and-libraries.md). |

### Placement

`placement.enabled=true` applies two named profiles, and each workload names one in its own
`placement` value. `controlPlane` puts the manager and the ui on the control-plane nodes, the ui
one pod per node. `workers` keeps every agent, markers and the Live TV executor on amd64 nodes
that are not control-plane nodes, and the manager hands the same profile to every pod it builds.
Edit `placement.profiles` to change what either means. It is off by default so that a kind or
single-node install schedules as before.

### A small cluster

On one node, or any cluster with fewer than three control-plane nodes, lower what the defaults
size for three:

```yaml
nats:
  config:
    cluster:
      replicas: 1
seaweedfs:
  global:
    seaweedfs:
      replicationPlacement: "000"   # one copy of each blob; the default keeps two
  master:
    replicas: 1
  volume:
    replicas: 1
  filer:
    replicas: 1
```

The bundled SeaweedFS pins its pods to control-plane nodes, one of each kind per node.
[Object storage](../03_topics/07_operations/03_object-storage.md) has the details and the
alternative, an S3 of your own.

## After the install

```sh
kubectl -n clustarr-system get pvc          # clustarr-data must be Bound
kubectl -n clustarr-system get pods
kubectl get qualityprofiles                 # the built-in profiles the manager seeded
```

Then continue with the [quick start](../01_user/02_quick-start.md#declare-the-settings) to declare
the first settings.

> [!IMPORTANT]
> The library is in Postgres, so an etcd snapshot does not back it up. The chart configures no
> database backup; add one. See
> [The library store](../03_topics/07_operations/02_library-store.md#back-it-up).
