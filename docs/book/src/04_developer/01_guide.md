# Developer guide

## What you need

- Go 1.27
- Docker, `kind`, `kubectl` and `helm`
- A C compiler, for the native test assets
- `protoc`, only if you change a `.proto` file

Everything else (controller-gen, envtest, golangci-lint, the Tailwind CLI, templ) is a pinned
tool the Makefile installs into `$(go env GOPATH)/bin` when a target needs it. `make help` lists
every target.

## The everyday loop

```bash
make build          # the six binaries into bin/
make test           # unit, envtest and native suites; downloads the assets it needs
make lint           # golangci-lint v2
```

After a change of a certain kind, regenerate what is built from it and commit the result with
the source:

| You changed | Run |
| --- | --- |
| A type under `api/` | `make generate manifests` |
| A `.templ` file or the UI's styles | `make templ css` |
| A `.proto` file | `make proto` |
| Anything with a name in it | `make brand-gate` |

> [!IMPORTANT]
> `go test ./...` passing is not the gate. The envtest suites skip silently without the assets
> `make test` sets up, so a CRD that does not validate can look fine. Run `make test`.

Generated files are built from the whole tree, so regenerate from a clean state. CI regenerates
everything and fails if anything changed.

## A local cluster

One script does everything: it creates a kind cluster with `./.data` mounted at `/data`, builds
and loads the images, installs the CRDs, CloudNativePG and the kustomize install with in-cluster
stand-ins for every outside service, and runs the end-to-end suite. Nothing inside that cluster
reaches the Internet.

```bash
make chart-deps                       # vendor the chart's dependencies, once
hack/e2e.sh                           # build, deploy and run the suite
E2E_ARGS="-run TestName" hack/e2e.sh  # one test
E2E_SKIP_BUILD=1 hack/e2e.sh          # reuse the cluster and its images
make kind-down
```

**Nothing is finished until it is proven end to end on a kind cluster.** Unit, envtest and
integration suites do not substitute for it.

## Running the processes locally

`make run-dev` runs the manager, one agent per domain and the web UI as local processes against
your current kube context and a NATS at `$NATS_URL`. It is the fastest loop for a change that
does not need the images.

```bash
make kind-up
kubectl -n clustarr-system port-forward svc/nats 4222 &
NATS_URL=nats://127.0.0.1:4222 make run-dev
```

[`hack/dev-run.sh`](https://github.com/mediactl/clustarr/blob/main/hack/dev-run.sh) says what it
expects of the cluster.

## Working on the web UI

The UI is server-rendered Go: [templ](https://templ.guide) templates, htmx for partial updates
and server-sent events for live ones, styled with Tailwind. After changing a template or a
style, run `make templ css`.

A change to markup or styling is checked in a browser, at a phone's width and a desktop's, not
only by tests.

## Tests

- Table-driven, with testify. Fixtures live under `test/data/`.
- Put tricky logic in pure functions and test those.
- A test built from a fixture shaped like the answer cannot fail. Build inputs through the real
  producer, and prove the test can fail: revert the fix and watch it go red.
- A test that needs a manager or a client on an envtest API server uses
  `librarytest.NewManager` and `librarytest.NewClient`. The plain controller-runtime
  constructors cannot see the library's kinds, which are rows.
- After fixing one of a class of bug, grep for its other copies.

## Repository layout

```text
api/                  API types, one directory per group, all v1alpha1
cmd/                  manager, agent, ui, livetv, markers, transcode
app/                  one directory per domain: manager/ and agent/ registrations over leaf packages
pkg/
  library/            the library store: rows, schemas, the client seams
  data/               the manager's data layer and its gRPC face
  events/             the JetStream bus: topology, subjects, object stores
  records/            the compare-and-swap records workers answer in
  ...                 release parsing, quality, decisions, naming, metadata, subtitles, transcode
proto/                clustarr.data.v1
ui/                   the web UI, the Plex provider, OPDS
config/               kustomize: crd, default, manager, rbac, e2e, samples
charts/clustarr/      the Helm chart
images/               the Dockerfiles
hack/                 kind.sh, e2e.sh, dev-run.sh and one-off tools
test/                 e2e, guards, fixtures and shared harnesses
docs/                 specs, decisions, research, runbooks, the topic records and this book
```
