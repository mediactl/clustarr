# Typed columns: implementation plan

Design: `docs/superpowers/specs/2026-12-03-library-typed-columns-design.md`. Every phase
was approved by the owner (2026-12-03, "Approve all phases").

**The bar, as restated after phase 0:**
- at most 100 µs of added CPU per write;
- a Get within 10% at p50;
- the migration under a minute.

## Rules for every task

- **Where:** worktree `~/src/mediactl/clustarr-typed`, branch `feat/library-typed-columns`.
- **Commits:** by pathspec only (`git add` new files first). No push; the controlling
  session pushes.
- **Never** `go get` or `go mod tidy` from parallel agents.
- **Go files:** the GPL header from `hack/boilerplate.go.txt` on every new one. gofmt and
  `go vet` clean.
- **Tests:**
  - Postgres-backed tests run with `make test-pkgs PKGS="./pkg/library/..."` (it sets
    `CLUSTARR_PG_ASSETS`), or with `CLUSTARR_PG_ASSETS=$(go env GOPATH)/bin/pg-assets
    CLUSTARR_REQUIRE_TOOLS=1 go test ...` so a missing Postgres fails instead of skipping.
  - Envtest suites only at a phase's end (`make test`).
  - Every new test is falsified: revert the change, watch it fail.
  - Inputs come from the real producer, never a fixture shaped like the answer.
- **Timing:** the phase-0 harness and the talos dump are in the session scratchpad
  (`typed-phase0/`: `data.sql`, `schema.sql`, `bench/*.sql`, `run.sh`). The dump is the
  owner's private data: never print rows, never copy it into the repo.

## Phase 1: the registry and the migration

1. `pkg/library/typed.go`: `TypedColumn{Name, Path, Type, Index}`.
   - `Type` is one of text, bigint, integer, boolean.
   - `Index` is one of none, btree, btree partial `IS NOT NULL`.
   - A kind's columns are declared in Go per kind. `NewSchema` validates each against
     the CRD's structural schema: the path exists, and its type fits the SQL type (an
     integer path fits bigint, or integer when the CRD bounds it).
   - The expression is built as phase 0 proved it:
     - `#>>` for text;
     - `CASE WHEN jsonb_typeof(x) = 'number' THEN (x)::bigint END` and `'boolean'`
       likewise.
     - a `status.*` path reads the `status` column, any other path reads `body`.
   - Timestamps stay text.
2. **Migration** in `Store.migrate`, per kind, after `kindDDL`:
   - Read the kind's generated columns and their comments
     (`clustarr:typed:<sha256 of type+expr>`).
   - Build one `ALTER TABLE`:
     - `DROP COLUMN` for a clustarr-typed column that is gone or changed;
     - `ADD COLUMN ... GENERATED ALWAYS AS (...) STORED` for one that is new or changed;
     - then `COMMENT ON COLUMN`.
   - No ALTER when nothing changed.
   - The indexes are `<table>_t_<column>`.
   - A selectable field's `<table>_sel_*` expression index is dropped when a typed column
     covers the same path.
3. **Selectors.** `Schema.fieldSQL[path]` reads the typed column where one covers a
   selectable text path. The meaning stays the same: text equality, an absent value equal
   to `''`.
   - The index the query uses must be the column's.
   - Rewrite `TestEverySelectableFieldHasTheIndexItsListUses` to find the column's index
     for a typed path.
   - The differential tests (SQL against Go `matches`) must still pass.
4. **The first columns**, from the stateless ui's author and the data service's queries.
   Validate every path against the CRD and fix the names where the CRD differs.
   - **mediafile:** `media_ref_kind`, `media_ref_name`, `transcode_phase`,
     `subtitles_phase`, `graft_phase`, `naming_current` (boolean), `size_bytes` (bigint).
     No stored path: the Base lookup is the `_ix` table's.
   - **episode:** `series_ref`, `season_number`, `episode_number` (integer), `has_file`,
     `phase`, `download_phase`, the air date (text).
   - **album:** `artist_ref`, `title` (`status.metadata.title`), `phase`,
     `release_date` (text), `download_phase`.
   - **book:** the author ref, `work_id`, `monitored`, `phase`, `has_file`,
     `quality_profile_ref`, `title`, `release_date`, `download_phase`,
     `created` (`metadata.creationTimestamp`, text).
   - **audiobook:** `asin`, `monitored`, `phase`, `has_file`, `quality_profile_ref`,
     `title`, `release_date`, `runtime_minutes` (integer), `download_phase`, `created`.
   - **issue:** `comic_ref`, `calculated_number_centis` (bigint), `download_phase`.
5. Delete `pkg/library/schemas/ddl/` (the deleted native layout's dead goldens) and the
   docs' references to it.
6. **Tests:**
   - the migration adds the columns, and a second start alters nothing;
   - a changed expression is re-added;
   - a column taken out of the registry is dropped;
   - a write's columns follow the JSON;
   - an odd value (string where a number is expected, missing) is NULL, never an error;
   - the selector uses the column's index (EXPLAIN under `enable_seqscan=off`).
7. **Measure** with the phase-0 harness, using the real migration (`library.Open` with
   `Migrate` against the restored dump): the ALTER time per table, writes and Gets
   against the baseline. Record in the design's phase-1 section.

## Phase 3 (done second, in the same code): queries on the columns

1. `pathExpr` becomes schema-aware (`(*Schema).pathExpr`): a path with a typed column
   reads the column.
   - `Order`: a typed integer or bigint column orders directly; the `Numeric` regex `CASE`
     stays only for untyped paths.
   - `Where`: `col IN (...)`, with values compared as the column's type where it isn't
     text.
   - `OrAbsent`: `col IS NULL`.
   - `Search`: lower(col) for a text column.
   - `Mask` keeps reading the JSON.
   - `CountRows` follows `planRows`.
2. **Indexes for the ordered pages:** `(<sort column>, namespace, name)` where the data
   service orders a store kind: Album by `release_date`, Book and Audiobook by `title`,
   Issue by `calculated_number_centis`, Episode by `series_ref, season_number,
   episode_number`.
3. **Tests:** `RowQuery` results unchanged against the Go authority (the differential
   tests). EXPLAIN shows the column's index for an ordered page and a count.
4. Send clustarr-39 the column names, and which `RowQuery` paths now read columns.

## Phase 2: events

1. **The registry** gains `Event string` on a column: e.g. mediafile `transcode_phase`
   gives event `transcode-phase`, episode and album `download_phase` give
   `download-phase`, `has_file` gives `has-file`.
2. **The outbox and its trigger:**
   - `library.event (seq bigserial, kind, namespace, name, event, old text, new text,
     version bigint, at timestamptz)`;
   - per kind, one `AFTER INSERT OR UPDATE` trigger function generated from the
     registry, inserting one row per moved evented column (`IS DISTINCT FROM`) and
     calling `pg_notify('library_event', kind)`;
   - trimmed like `library.change` (retention one hour, by the same trim).
3. **Relay:**
   - `librelay` follows `library.event` with its own cursor (`relay-events`);
   - it publishes `schema.LibraryEvent{Kind, Ref, Event, Old, New, Version}` on
     `clustarr.library.<kind>.<event>`, Msg-Id `library/<Kind>/event/<seq>`;
   - the payload goes in `schematest` and `roundtrip`, with a resolver in
     `app/catalog/history/target.go`.
4. **The proving consumer, a notifier:**
   - `app/notify` in the manager, leader-only, a durable consumer on
     `clustarr.library.*.*`;
   - a POST of a JSON message to a webhook URL from a Secret, for configured
     `(kind, event, new value)` rules;
   - off unless a URL is set (chart `manager.notifications`), defaults
     `mediafile transcode-phase Failed` and `episode/album download-phase Failed`;
   - tested with httptest.
5. **Tests:**
   - a write moving an evented column makes one outbox row and one message;
   - a write moving nothing evented makes none;
   - the relay's cursor survives a restart (no duplicate past dedupe);
   - the notifier posts once per matching event.
6. **Measure:** a write moving an evented column, against phase 1's numbers.

## Phase 4: the declared kinds into Postgres

1. **ADR-0030:** Movie, Series, Artist, Author and Comic become library kinds.
   - What it costs: `kubectl get movies`, the informer watches, version skew with
     cluster-plex's watch mode.
   - What it gives: joins and typed columns across declared and created kinds, and no
     informers for the biggest custom resources.
   - Settings kinds stay custom resources.
2. **The kinds:** `LIBRARY_RESOURCES` gains the five, and `make manifests` moves their
   CRDs into `pkg/library/schemas`. Their CEL rules are ported to `pkg/library/validate.go`.
3. **Watches:**
   - each `rollup.Watch`, remediation `Source{Object:}` and `Watches(...)` on the five
     becomes a feed source, following how the six kinds were moved;
   - the `IndexField`s on them become `libindex` registrations;
   - `WarmInformers` loses Movie and Series;
   - `librarydelete` follows `library.IsKind`.
4. **The data service:** `layer.Cached` reads of the five become `layer.List`
   (`library.go`, `lookup.go`, `activity.go`).
5. **Typed columns for the five:** sort title, year, monitored, phase, the provider ids,
   `download_phase`, the quality profile, the root folder.
6. **Cutover:**
   - a copy tool (a revived `hack/librarycopy`, or a `CopyIn` path) from the custom
     resources into rows;
   - a runbook following `library-store-cutover.md`;
   - CRDs deleted from the cluster after the copy.
7. **cluster-plex:** `clustarrlib.Source` for `movie` and `series` in
   `cmd/manager/leaderwork.go` (watch mode). This is a separate change in that repo, on
   its own branch.
8. **Tests:**
   - the envtest suites (`make test`);
   - the kind e2e (`hack/e2e.sh`), with a fresh kind cluster of its own and its own
     kubeconfig. Never the shared current-context. Leave `clustarr-smoke` alone.

## Done when

- Every phase is committed on the branch.
- `make test` passes (the known-failing tests named with their cause).
- The kind e2e passes the scenarios that pass on main (the same failures named).
- The bar is measured.
- A final review by a fresh reviewer (opus).
- Nothing is deployed: deploying is the owner's separate word.

## Progress

| Phase | State | Commits | Notes |
|---|---|---|---|
| 0 measure | done | c588619b..88019d3f | design + results |
| 1 registry + migration | done; the MediaFile write measure repeated in phase 3 (+72 µs CPU) | 0a0159c9, and the measurement commit | design "Phase 1, as measured"; MediaFile +140 µs/write on a loaded machine (bar 100) |
| 3 queries | done | the commit "library: queries read the typed columns" (see git log) | design "Phase 3, as measured"; MediaFile +72 µs/write CPU, Album +24 (bar 100); no index removed |
| 2 events | done | the commits "library: events" (outbox, trigger, relay) and "notify: library events to a webhook" (see git log) | design "Phase 2, as built and as measured"; +10 µs/write moving none, +29 µs moving an evented column (bar 100); not deployed |
| 3b activity columns | done | the commit "library: the activity columns" (see git log) | design "Phase 3b"; six derived MediaFile columns, differential-tested against pkg/data/activity; +50 to 70 µs/write (phase 3's +72 on top: past the bar together) |
| 4 declared kinds | | | |
| final review + e2e | | | |
