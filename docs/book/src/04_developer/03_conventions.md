# Conventions

## Licence

Clustarr is GPL-3.0-or-later, and every Go file carries the header from
[`hack/boilerplate.go.txt`](https://github.com/mediactl/clustarr/blob/main/hack/boilerplate.go.txt).
See [Licence](../05_reference/07_licence.md) for why.

## Names

The domain names are the only internal names: `catalog`, `import`, `index`, `grab`,
`transcode`, `caption`, `markers`. `clustarr` is the product's name. `make brand-gate` fails on
a retired per-service name anywhere outside the dated records.

**A package name is one short word.** Where a name would join two concepts, nest instead of
concatenating: `plex/filter`, not `plexfilter`; `artwork/sizes`, not `artworksizes`. The import
path carries the grouping and the package clause stays a single word. Never `util`, `common`,
`helpers` or `misc`.

## The API

- The spec is authoritative for names, fields and behaviour. Do not invent a field, and do not
  drop one.
- No `float32` or `float64` under `api/`. Use `resource.Quantity` or a scaled integer, so a
  value round-trips exactly through every client.
- Cap every list in a status with `+kubebuilder:validation:MaxItems`.
- A new settings kind is a CRD. A new item kind is a row, with its schema under
  `pkg/library/schemas/` and any validation rule also written in `pkg/library/validate.go`.
- A CEL rule never compares with `''`, which `gofmt` mangles inside a marker. Use `has()`.

## Controllers

- All status writes go through `pkg/k8s.PatchStatus`.
- One apply per field manager per reconcile, and each apply states everything that manager
  owns. After slow work, read the object again before applying.
- Agents, markers, transcode pods and the Live TV executor write no Kubernetes object. A worker
  answers in a record or on an intake stream.

## Logging, tracing and metrics

- Logging is `slog`, carried through `context` (`logging.FromContext`). There is no
  package-level logger. Every entry point names its subsystem first, with a literal from the
  subsystem table, and an error's key is `err`.
- Spans wrap every `Reconcile`, every work handler, every outbound provider call and every
  FFmpeg run.
- Metrics are prefixed `clustarr_`, use base units, and are listed in the
  [observability reference](../05_reference/03_observability.md). **Never label a metric by
  title, path or release name.**
- Every binary imports `automemlimit`. Never add `automaxprocs`.

## Library code under `pkg/`

- The caller owns rate limiting: inject the limiter.
- Every HTTP response body is read through a size cap.
- Provider errors expose sentinels a caller can test for.
- Crash-safe writes go through `pkg/fsops`. A copy onto `/data` uses it too, never `io.Copy`.

## Dependencies

A gap in a third-party library is never patched in this tree. Take the upstream release that has
the fix; failing that, a fork under `mediactl/` rebased on the upstream tag, with the pull
request opened upstream. `go.mod` carries no local `replace`, and CI checks that.

## Commits

Say what changed and why in the subject, in plain words. Commit generated files together with
the sources they were generated from. Record a decision, with its date and reason, in the
matching file under `docs/claude/`.
