# Clustarr

A distributed, event-driven media stack for Kubernetes: controllers and CRDs that
manage a media collection end to end, from wanting something through finding,
downloading, importing, transcoding and subtitling it.

Custom resources are the interface for what a person declares: every settings
kind (`kubectl get qualityprofiles,rootfolders,importlists,...`). Every item is a
row in Postgres, the **library store** (ADR-0024, ADR-0030, `pkg/library`), with the
same Go types, spec and status: what a controller creates (MediaFile, Episode,
Album, Book, Audiobook, Issue) and what the ui, an import list or the scanner
creates (Movie, Series, Artist, Author, Comic); `kubectl` does not reach those. An item's grabs are its
`status.downloads[]`, a file's transcode and subtitles its MediaFile's status,
and the web UI is a view over both stores.

**This file is the short core.** It is loaded into every session and every
subagent, so it holds only what most tasks need. The detailed records live in
`docs/claude/` (table below): read the one for the area you are about to touch,
`grep -n '^\*\*\|^- \*\*' <file>` first, then the section. **Record new decisions,
dated owner rulings and incident notes in the topic file, never here**; add a line
here only when it is a rule most tasks need. Keep this file under 200 lines.
A code comment or commit that cites `CLAUDE.md, "<section>"` means that section's
file in `docs/claude/` (they were this file's sections until 2026-11-17).

## Read before designing anything

- `docs/superpowers/specs/2026-09-18-clustarr-design.md` is the design of record;
  `2026-09-18-clustarr-design-amendment-1.md` adds `import`, observability and the
  UI. **Where the two disagree, the amendment wins.**
- The later designs, each with an "as built" record, and the ADR behind each
  (manager/agent split, remediation loop, agents over NATS, unbranded names,
  library store, data service) are listed in `docs/claude/overview.md`.
- `docs/adr/README.md` indexes the ADRs. `docs/research/*.md` holds verified API
  shapes: `grep -n '^#'` first, and prefer them over guessing.

The spec is authoritative for names, fields and behaviour. Do not invent fields;
do not drop them.

## Topic records (read before working in the area)

| File | Read it before touching |
| --- | --- |
| `docs/claude/overview.md` | the full Services tables (each binary's contents, the images and what they pack), the Commands notes, tool versions and fork tags |
| `docs/claude/transcoding.md` | `app/transcode`, `pkg/transcode`, the standard and its versions, encoder tiers, admission, the Transcoded / cutoff / baseline rules in `pkg/decision` and `importplan`, probing |
| `docs/claude/livetv.md` | `app/livetv`, `pkg/iptv`, the tuner and relay, lineups, guides, Plex DVR blocks, cluster-plex's Live TV half |
| `docs/claude/ui.md` | anything under `ui/`: pages, the look, htmx/portal/morph rules, settings forms, the Plex provider (`ui/plex`), search and ranking rules the pages show, anime and audio policy, collections and hubs |
| `docs/claude/music-books.md` | Artist/Album/Author/Book/Comic/Issue/Audiobook: containers, leaf phases, attribution, naming, root scans, NFO |
| `docs/claude/invariants.md` | the full text of the invariants summarised below, with their guard tests |
| `docs/claude/gotchas.md` | before debugging anything that "cannot happen": server-side apply, NATS/JetStream, usenet and torrent engines, caches and the row cache, object stores, ffgo, envtest, Helm, shared-checkout git |
| `docs/claude/conventions.md` | logging subsystems, metrics, memory limits, the `pkg/` conventions in full |
| `docs/claude/status.md` | what was built when (M0 through the manager/agent split and after), and what is next |

## Services

One Go module, seven binaries (ADR-0018, ADR-0025). What each one packs and which
directory owns what, in full: `docs/claude/overview.md`.

| Binary | Image | Runs |
| --- | --- | --- |
| `cmd/manager` | `clustarr` | the control plane (ADR-0019): every reconciler under one lease and one cache (`app/<svc>/manager`), the remediation loop (`app/remediation`), task admission and routing (`app/dispatch`), intake (`app/intake`), the NATS topology and the S3 buckets |
| `cmd/agent --domain <d>` | `native` (cgo) | one domain per process, never leader-elected, read-only to Kubernetes (`app/<svc>/agent`): `catalog`, `events`, `metadata`, `import`, `index`, `caption`, `torrent-engine`, `usenet-engine`, `direct-engine` and the optional `trailers` |
| `cmd/ui` | `clustarr` | the web UI (`ui/`: templ + htmx + SSE) and the Plex provider |
| `cmd/livetv` | `clustarr` | the Live TV executor: tuner, relay and renders; reads no custom resource |
| `cmd/markers`, `cmd/transcode` | `native` | segment detection; the transcode pool and graft Jobs, both on ffgo |
| `cmd/model` | `model` | a Model's engine (ADR-0035, ADR-0036): one model over OpenAI's chat route, or an embedding model over its embeddings route, on llama.cpp through yzma (`pkg/inference`); no Kubernetes client, no bus |

Each domain's code is `app/<domain>/` (`grab` is the download engines, `indexer`
the release index, `segments` markers' analysis); shared libraries are `pkg/`.

API groups: `{catalog,index,download,transcode,subtitle}.clustarr.io/v1alpha1`, and
`clustarr.io/v1alpha1` for Live TV and served models (`Model`, ADR-0035). Module `github.com/mediactl/clustarr`. Licence
GPL-3.0 (keep the header from `hack/boilerplate.go.txt` on every file).

**Names.** The domain names -- `catalog`, `import`, `index`, `grab`, `transcode`,
`caption`, `markers` -- are the only internal names. No per-service *arr brand
anywhere outside the dated records; `make brand-gate` fails on one. `clustarr`
is the product name and stays.

## Invariants — do not break these

Each is a summary. The full text, the exceptions and the guard tests are in
`docs/claude/invariants.md`: read the entry before working near one.

- **A library kind is a row, read and written through the seams a custom
  resource is** (ADR-0024): the manager's cache and client and
  `pkg/k8s.PatchStatus`, wired to the store (`pkg/library/ctrlwire`,
  `readwrite`). Never a hand `INSERT`/`UPDATE`, never a client-go or dynamic
  client for one, never a new CRD for an item kind. Its schema is its CRD file
  under `pkg/library/schemas/`; a validation rule on one is also written in
  `pkg/library/validate.go`. No agent links `pkg/library/readwrite`. The tables
  are a contract with cluster-plex.
- **The manager is the only writer of every CR and Secret** (ADR-0019). Agents,
  markers, transcode pods and the Live TV executor write no Kubernetes object; a worker answers in a
  record (`pkg/records`, compare-and-swap) or on the intake streams. Exceptions,
  legacy and closed to new kinds: PlexCollection status + finalizer and
  PlexHubLayout status are cluster-plex's. cluster-plex manages no other CRD:
  clustarr owns a kind end to end through cluster-plex's API.
- **One controller-writer per resource.** MediaFile is split spec (import) versus
  status (`catalog`, through the remediation loop), each under its own field manager.
- **All status writes go through `pkg/k8s.PatchStatus`** (server-side apply, named
  field manager). `.Status().Update()` / `.Status().Patch()` are banned outside `pkg/k8s`.
- **Every apply is a complete declaration of what that manager owns** — a field
  it stops sending is released (reads as reset). One apply per manager per
  reconcile; early returns re-assert known status; re-`Get` before applying after
  slow work. `ForceOwnership` is always on, so an over-claim is silent.
- **No `float32`/`float64` in `api/`.** Use `resource.Quantity` or scaled integers.
- **Cap every status list** with `+kubebuilder:validation:MaxItems`.
- **The manager couples through Kubernetes watches; agents through NATS only.**
  Only the manager ensures the NATS topology (and the object stores' S3
  buckets); subscriptions bind, never create.
  Exceptions, all the manager's: it posts the library and puts the Plex
  server's declaration to cluster-plex, reads its activity route, and
  reconciles PlexUsers and PlexSharings against plex.tv and the server's own
  API. The library's data is posted, never read back.
- **One domain per agent process**; every container names its binary; no image
  ships `ffmpeg`, `ffprobe` or `par2`; no production code starts a process
  (except the usenet engine's `par2` until par2go lands).
- **An object store is an S3 bucket of blobs and a NATS KV index**
  (`<store>-index`, ADR-0029, `pkg/events/objects`): a blob is written once
  under its own key and never replaced. Never write either half but through
  `events.ObjectStore`.
- **The scanner never guesses.** Unattributable files go to `status.unmatched`.
- **The UI never writes status** and owns no CRD; every write is a spec patch or
  create in `ui/actions` (`TestUINeverWrites`); it holds a bus connection for reads
  plus three metadata requests only; `cmd/manager` and `cmd/ui` never link ffgo or purego.
- **Artwork objects have two writers split by variant** (`original*` and `compact`:
  metadata gateway; `overlay*`: renderer), both through
  `app/catalog/artwork/sizes.Write`; no object links.

## Commands

The full list, tool versions and fork tags: `docs/claude/overview.md`.

```bash
make generate manifests # deepcopy, apply configurations, CRDs, RBAC
make build         # every binary into bin/ (never bare `go build` for a release)
make test          # unit + envtest + native suites; the gate
make lint          # golangci-lint v2
make assets templ  # ui/assets/css/app.css, ui/assets/js/app.js and *_templ.go, with the pinned tools (never the templ on PATH)
make e2e           # end-to-end suite against the kind cluster
```

**A third-party gap is never patched in this tree**: take the upstream release
with the fix, else a `mediactl/` fork rebased on the upstream tag with the PR opened.

## Working in this checkout

- **Other sessions share this checkout, its index and the scratchpad.** Commit
  only with a pathspec: `git commit -m '...' -- <paths>` (`git add` new files
  first). Never `git stash`, `git reset --hard`, bare `git commit`, or a push from
  a subagent. Find commits by subject, not SHA. No worktrees; work on `main`.
- **Never run `go get` or `go mod tidy` from parallel agents.**
- **`go test ./...` passing does not mean the CRDs are valid**: envtest suites
  skip silently without `KUBEBUILDER_ASSETS`. `make test` is the gate. A test's
  own manager or client is `librarytest.NewManager` / `librarytest.NewClient`,
  never `ctrl.NewManager` / `client.New`. A hand-run envtest's setup:
  `docs/claude/gotchas.md`.
- **On talos the library kinds are read with SQL, not `kubectl`** (recipe:
  `docs/claude/gotchas.md`, "Reading a library row on talos"). Never a hand
  `UPDATE`: a repair is a spec patch through the ui or the manager's client.
- **Generated files** (`ui/assets/css/app.css`, `*_templ.go`, `config/`, apply
  configurations) are built from the whole tree: regenerate from a clean state
  and commit them with their sources.
- **A UI markup or styling change is checked in a browser**, not only by tests
  (`docs/claude/ui.md`).
- **A test built from a fixture shaped like the answer cannot fail**: build inputs
  through the real producer, and falsify (revert the fix, watch the test fail).
- **After fixing a class of bug, grep for the other copies** of the thing you fixed.
- A guard test named with † in the records is planned, not yet written; review
  holds that invariant until it lands.

## Code conventions

In full, with the guard tests: `docs/claude/conventions.md`.

- GPL-3.0 header on every Go file.
- Logging is `slog` from `context` (`pkg/obs/logging.FromContext`); every entry
  point names its subsystem first (`logging.Subsystem`). An error's key is `err`.
- Spans wrap every `Reconcile`, work handler, outbound provider call and ffmpeg run.
- Metrics use the `clustarr_` prefix and are listed in `docs/observability.md`.
  **Never label by title, path or release name.**
- Tests: table-driven, testify, fixtures under `test/data/`.
- `pkg/`: the caller injects the rate limiter; every HTTP body is read through a
  cap; a write or copy onto `/data` goes through `pkg/fsops`, never `io.Copy`.

## Status

Pre-alpha, and it reconciles: one `cmd/manager`, one `cmd/agent` per domain,
`cmd/ui`, `cmd/livetv`, `cmd/markers`, `cmd/transcode`; live on the owner's talos cluster
(`cmd/model` is proven on kind; on talos its one Model ran on the T4 once and is asleep).
History, what is deployed versus only built, and what is next: `docs/claude/status.md`.
**Nothing is finished until it is proven end to end on a kind cluster** (`test/e2e`,
`hack/e2e.sh`); unit, envtest and integration suites do not substitute for it.
