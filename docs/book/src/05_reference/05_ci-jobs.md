# CI jobs

Three workflows run in GitHub Actions. Every action is pinned to a commit, and every workflow
runs with read-only permissions unless a job needs more.

## `CI`

Runs on every pull request and every push to `main`.

| Job | Does | Fails when |
| --- | --- | --- |
| `lint` | `golangci-lint` v2 | A lint finding |
| `generated code is current` | Regenerates the deepcopy code, apply configurations, CRDs and RBAC, and compiles the end-to-end suite | Regenerating changed a file, `go.mod` carries a local `replace`, or the e2e suite does not compile |
| `unit + envtest` | `make test`: the unit suites, the envtest suites against a real API server and an embedded Postgres, and the native suites against FFmpeg's libraries | A test fails, or a required tool or asset is missing |
| `image <name> (<arch>)` | Builds the `clustarr` and `native` images for `amd64` and `arm64` and runs the image checks | An image does not build or fails a check |

## `Release`

Runs on a push to `main`, on a `vX.Y.Z` tag, and on pull requests that touch more than
documentation.

| Job | Does |
| --- | --- |
| `image <name> (<arch>)` | Builds and checks each image on a runner of its own architecture, and outside pull requests pushes it by digest |
| `publish <name>` | Joins the two architectures into one manifest and tags it |
| `chart lint` | `helm lint` and a render of the chart with its shipped values |
| `chart release` | On a tag: packages the chart, pushes it to the registry and creates the GitHub Release |

See [Releases](../04_developer/04_release.md) for the tags each event produces.

## `Docs`

Runs on a pull request or a push to `main` that touches the book or a source a generated page
is built from, and by hand.

| Job | Does |
| --- | --- |
| `build` | Installs the pinned book tools, generates the API reference and the copied records, builds the book and checks its pages and links. On `main` it uploads the site |
| `deploy` | On `main`: publishes the uploaded site to GitHub Pages |

See [Documentation](../04_developer/05_documentation.md).

## What CI does not run

The end-to-end suite runs on a kind cluster with stand-ins for every outside service, and is run
with `hack/e2e.sh` before a release rather than on every push. CI does compile it, so it cannot
rot unnoticed.
