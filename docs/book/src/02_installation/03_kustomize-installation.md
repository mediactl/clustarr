# Kustomize and kind

[`config/default`](https://github.com/mediactl/clustarr/tree/main/config/default) is the plain
kustomize install. It is smaller than the chart and has no chart dependencies: a single-node NATS
StatefulSet in place of the clustered `nats` chart, and none of the chart's values. It is meant
for kind and for development, not for a real cluster.

## A local cluster in one command

[`hack/e2e.sh`](https://github.com/mediactl/clustarr/blob/main/hack/e2e.sh) does everything: it
creates a kind cluster with `./.data` mounted at `/data`, builds and loads the images, installs
the CRDs, CloudNativePG and the kustomize install with in-cluster stand-ins for every outside
service, and runs the end-to-end suite. Nothing inside that cluster reaches the Internet.

```sh
make chart-deps     # vendor the chart's dependencies; the script installs CloudNativePG from them
hack/e2e.sh
make kind-down
```

It needs `kind`, `kubectl`, `docker`, `go`, `make` and `kustomize`, and Internet access for the
one-time image builds.

| Variable | Default | Meaning |
| --- | --- | --- |
| `KIND_CLUSTER_NAME` | `clustarr` | The cluster's name; the kube context is `kind-<name>` |
| `CLUSTARR_DATA_DIR` | `<repo>/.data` | The host directory mounted at `/data` |
| `E2E_SKIP_BUILD` | unset | `1` reuses the existing images and a running cluster |
| `E2E_ARGS` | unset | Extra arguments for `go test`, for example `-run TestLibraryRescan` |

The overlay it applies, [`config/e2e`](https://github.com/mediactl/clustarr/tree/main/config/e2e),
builds on `config/default` and adds the stubs: a Torznab indexer, an NNTP server, TMDB and TheTVDB,
subtitle providers, an IPTV panel and a Plex.

## Step by step

To bring the pieces up yourself, for example to work on one controller:

```sh
make kind-up                 # the cluster, /data, the namespace and NATS
make docker-build            # the clustarr and native images, tagged :dev
make kind-load               # load them into the kind node
make install                 # the CRDs
make deploy                  # config/default
```

`hack/kind.sh up` creates the directories a library expects under the data directory: `torrents`,
`usenet`, `.recycle` and one folder per media kind under `media/`. `make deploy` applies
`config/default` with server-side apply; the library store it declares needs CloudNativePG in the
cluster, which `hack/e2e.sh` installs for you and the step-by-step path leaves to you.

Reach the UI with a port-forward. The Service is `ui` on a kustomize install, where the chart's is
`<release>-ui`:

```sh
kubectl -n clustarr-system port-forward svc/ui 8080
```

## Running the processes locally

`make run-dev` runs the manager, one agent per domain and the UI as local processes against the
current kube context and a NATS at `$NATS_URL`, which is the fastest loop for a change that does
not need a new image:

```sh
kubectl -n clustarr-system port-forward svc/nats 4222 &
NATS_URL=nats://127.0.0.1:4222 make run-dev
```

It builds the binaries and the native assets first. One Ctrl-C stops every process.
[`hack/dev-run.sh`](https://github.com/mediactl/clustarr/blob/main/hack/dev-run.sh) says what it
expects of the cluster.

## Optional components

`config/default` leaves out what needs an operator the cluster may not have. Add them to a
kustomization of your own when it does:

| Directory | Adds | Needs |
| --- | --- | --- |
| `config/prometheus` | `ServiceMonitor`s | The Prometheus Operator CRDs |
| `config/postgres` | The release index on CloudNativePG, as a kustomize Component | CloudNativePG |
| `config/trailers` | The trailers agent | Nothing more |

## Removing it

```sh
make kind-down       # deletes the kind cluster
```

On a cluster you keep, `make uninstall` removes the CRDs, and with them every settings resource.
