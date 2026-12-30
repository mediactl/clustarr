# Architecture

This is the short version, for orientation. [Concepts](../01_user/01_concepts.md) has the
diagrams, and the decision behind each choice is in the
[architecture decisions](../05_reference/04_architecture-decisions.md).

## One module, six binaries

| Binary | Image | Runs |
| --- | --- | --- |
| `cmd/manager` | `clustarr` | The control plane: every reconciler under one lease and one cache, the per-file remediation loop, task admission and routing, intake of the workers' answers, the data service |
| `cmd/agent --domain <d>` | `native` | One domain per process, never leader-elected, read-only to Kubernetes: `catalog`, `events`, `metadata`, `import`, `index`, `caption`, the three download engines, and the optional `trailers` and `recommend` |
| `cmd/ui` | `clustarr` | The web UI, the Plex provider and OPDS |
| `cmd/markers` | `native` | Intro and credits detection |
| `cmd/transcode` | `native` | Transcode pools and audio graft Jobs |
| `cmd/livetv` | `clustarr` | The Live TV executor: tuner, relay and guide renders |

The `clustarr` image is static and distroless. The `native` image is built with cgo against
FFmpeg's libraries and ONNX Runtime. No image ships `ffmpeg`, `ffprobe` or `par2`, and no
production code starts another program: all of that work runs in process.

Each domain has a directory under `app/`, split into `manager/` (what it registers with the
manager) and `agent/` (what it registers with an agent process) over leaf packages.

## Two stores

- **Settings are custom resources.** Everything a person declares is a CRD in one of six API
  groups, reconciled by the manager.
- **Items are rows.** The eleven library kinds live in Postgres with the same Go types, spec and
  status. They are read and written through the same seams a custom resource is (the manager's
  cache and client, and `pkg/k8s.PatchStatus`), wired to the store, so a controller does not
  know the difference.

## How the processes talk

- **The manager couples through Kubernetes watches.** It is the only writer of every custom
  resource and Secret.
- **Workers couple through NATS only.** A worker is handed a task on a JetStream stream and
  answers in a record (compare-and-swap) or on an intake stream. It writes no Kubernetes object.
- **Only the manager creates the NATS topology** and the object stores' buckets. Everything else
  binds to what exists.
- **The web UI never writes status.** Every write it makes is a spec patch or a create.

Per-file work is one loop. A file's probe, transcode, subtitles and markers are stages of the
manager's remediation loop over that file, each planned from the file's current state, handed to
a worker, and merged from the worker's answer.

## The invariants

A change must keep these. Each has guard tests; the full text is in
[`docs/claude/invariants.md`](https://github.com/mediactl/clustarr/blob/main/docs/claude/invariants.md).

- A library kind is a row, read and written through the seams a custom resource is. Never a hand
  `INSERT` or `UPDATE`, never a new CRD for an item kind.
- The manager is the only writer of every custom resource and Secret.
- One controller writes each resource. Where two must, the split is by field, each under its own
  field manager.
- Every status write goes through `pkg/k8s.PatchStatus`: server-side apply under a named field
  manager. `.Status().Update()` and `.Status().Patch()` are banned elsewhere.
- Every apply is a complete declaration of what that manager owns. A field it stops sending is
  released, so an early return re-asserts the status it knows.
- No floating-point fields in `api/`. Use `resource.Quantity` or scaled integers.
- Every list in a status is capped with `MaxItems`.
- One domain per agent process, and every container names its binary.
- An object in an object store is written once under its own key and never replaced.
- The scanner never guesses. A file it cannot attribute goes to `status.unmatched`.
- The web UI never writes status and owns no CRD.

## Things that surprise people

Before debugging something that "cannot happen", read
[`docs/claude/gotchas.md`](https://github.com/mediactl/clustarr/blob/main/docs/claude/gotchas.md):
server-side apply, JetStream, the download engines, the caches, envtest and Helm each have a
section of hard-won notes.
