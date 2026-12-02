# Library Native Columns (Step 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the library store's JSON rows with typed Postgres tables generated from each kind's schema. Writes are judged by static ownership, the `library_v1` views become cluster-plex's contract, and talos converts in place, once, cold.

**Architecture:**
- `pkg/library` gains a second storage, `native`, built beside today's JSON storage behind `Options.Storage`. The shared checkout stays green while it is built, and the store's own tests run against both storages.
- The layout comes from the structural schema (`layout.go`). One exact codec maps unstructured objects to rows and back (`rows.go`). Writes compose under `pkg/library/ownership` and then diff rows. Reads are single statements or cursors in one snapshot.
- The cutover commit makes `native` the only storage, deletes the JSON storage, and ships with `hack/libraryconvert` and cluster-plex's new reader.
- The typed reader is generated code, and comes last: until it lands, typed reads decode through the codec and the runtime converter.

**Tech Stack:** Go, PostgreSQL 18 (pgx v5 through `database/sql`), the structural schema (`k8s.io/apiextensions-apiserver`), `pkg/library/ownership` (step 1), testify, and the embedded Postgres (`CLUSTARR_PG_ASSETS`).

**Spec:** `docs/superpowers/specs/2026-12-01-library-v1-and-native-columns-design.md`, §2 and §4 to §7, §8 step 2. Rulings on it: the architect's (2026-12-01, three reviews), and the owner's (D-3 reversed, the CRDs "as if they never existed", step 1's week skipped).

## Global Constraints

- **No observation period anywhere in this plan** (the owner, 2026-12-01: skip the observe week for step 1 and for step 2). The cutover follows the kind rehearsal (N13); the proof is the tests, step 1's sequences and the conversion's checks.

- **No `jsonb` or `json` column anywhere in the `library` or `library_v1` schemas after the cutover.** `library.change` keeps no body, and `progress.refs` becomes `text[]`. Only a bytea that no query reads, if one appears, needs the owner's word; none is planned, because ownership records are gone.
- **Layout rules (spec §2.1):**
  - `uid uuid PRIMARY KEY`, with `UNIQUE (namespace, name) WHERE deleted_seq IS NULL`.
  - A column per scalar leaf, named by its snake-case path. A name over 63 bytes is cut and given an 8-hex FNV-1a suffix.
  - The type map:

| Schema | Column |
|---|---|
| `string` | `text` |
| `integer` int32 | `integer` |
| `integer` int64 | `bigint` |
| `boolean` | `boolean` |
| `date-time` | `timestamptz` |
| `date` | `text` |
| int-or-string | `text` |

  - A presence `boolean` for each optional object.
  - A length `integer` for each list or map.
  - A scalar list is an array.
  - An object list is a child table keyed `(uid, ord[, ord2…])`.
  - A map is `(uid, key, …)`.
  - Labels, annotations and owner references are child tables. Finalizers are `text[]`.
  - The generator refuses `number`, `x-kubernetes-preserve-unknown-fields`, embedded resources, and a list or map inside a map.
  - A schema default becomes a column `DEFAULT`.
- **Shared columns** carry `<column>__holders text[]`, each element `manager/subresource` (`main` or `status`).
- **Reads (spec §2.3):**
  - Every read of more than one statement runs in one `REPEATABLE READ READ ONLY` transaction.
  - Get is one statement.
  - A full List uses cursors per table, merged by uid.
  - Every read filters `deleted_seq IS NULL`, except the delete branch of the feed and the `*_gone` views.
- **Writes (spec §6):**
  - decode, then `ownership.Compose`, enforced (`ErrNotOwner`, whole and loud), then prepare, validate, `rows.Encode`, a row diff against the live rows under `FOR UPDATE`, and only the changed statements.
  - A write to a soft-deleted row is refused by the trigger.
  - Writes run at READ COMMITTED.
- **The feed (spec §2.4):**
  - `stamp` keeps the head lock and sets `version`.
  - It writes `change (kind, seq, namespace, name, uid, op)` and notifies `library` with the kind.
  - A delete is soft (`deleted_seq`). `Trim` purges in the floor's transaction and writes no change row.
- **Migrate (spec §7):**
  - It only adds, under `lock_timeout 5s`, retried 5 times.
  - Every binary that links `pkg/library` checks its layout at start, and refuses to start when it differs.
- **Contract (spec §4):**
  - `library_v1` views name their columns.
  - `ContractRole`: `CONNECTION LIMIT 4`, `statement_timeout 60s`, `idle_in_transaction_session_timeout 120s`, `default_transaction_read_only on`.
  - The view definitions live in `pkg/library/contract/v1.sql`.
- **Metrics** are listed in `docs/observability.md`; logs carry paths and keys, never values.
- **The usual rules:**
  - GPL header; `logging.Subsystem` literals (`library.store`, `library.convert`).
  - Commits by pathspec on main; no subagent pushes; no parallel `go get` or `go mod tidy`.
  - The shared tree stays green: `go build ./...` and today's store tests pass after every commit until the cutover commit.
- **Tests:**
  - Store tests run per task on embedded Postgres.
  - Apiserver envtests run once, in N12.
  - Each test is falsified once.

## Review Focus

1. **A parent and its children read at two versions.** A Get or List racing a write must never return a parent at version v with children at v+1. Test: `TestAReadNeverTearsAcrossTables` (N6).
2. **A re-create during the window.** The gone row and the new row coexist, the feed joins by uid, and the gone views show only the old one. Test: `TestARecreateDuringTheWindowKeepsBothRows` (N5).
3. **A rolling deploy with an old writer.** A store built from a schema with one field fewer writes over the new tables, and the new column's values survive. Test: `TestAnOldWriterLeavesNewColumnsAlone` (N8).
4. **A date-time with an offset or nanoseconds.** It comes back canonical, with microseconds, and the codec counts the canonicalisation. Test: in N2's round trip.
5. **A write outside its share after the cutover.** `ErrNotOwner`, nothing written, counted. Test: `TestAWriteOutsideItsShareIsRefusedWhole` (N5).

---

### N1: The layout

**Files:**
- Create: `pkg/library/layout.go`, `pkg/library/layout_test.go`
- Create (generated by the test with `-update`): `pkg/library/schemas/ddl/<kind>.sql`

**Interfaces:**
- Produces:
  - `type Layout struct{ Kind string; Parent *Table }`.
  - `type Table struct{ Name string; Path string; Keys []string; Columns []Column; Children []*Table }`. `Keys` are `uid`, `ord`, `ord2`, … or `uid`, `key`.
  - `type Column struct{ Name, Path string; Type ColumnType; Default string; Role ColumnRole; Array bool }`, where Role is one of Leaf, Presence, Length or Holders.
  - `func (s *Schema) Layout() (*Layout, error)`.
  - `func (l *Layout) DDL() []string`: the CREATE TABLE and CREATE INDEX statements, in order.

- [ ] **Step 1: Write the tests.**
  - `TestEveryKindHasALayout`: each embedded kind's layout builds, and its DDL equals `schemas/ddl/<kind>.sql`; run with `-update` to rewrite the goldens.
  - `TestTheLayoutRefusesWhatItCannotMap`: one sub-test per refused construct, on hand-written schemas.
  - `TestColumnNamesAreUniqueAndFit`: within a table, no name repeats, and none is over 63 bytes.
  - `TestSharedColumnsCarryHolders`: MediaFile's four shared columns and Episode's `spec_monitored` each have a `__holders` column, read from `ownership.Default()`.
- [ ] **Step 2:** Implement the layout and generate the goldens. Read MediaFile's golden by eye and record its table count in the ledger.
- [ ] **Step 3:** Commit.

### N2: The codec

**Files:**
- Create: `pkg/library/rows.go`, `pkg/library/rows_test.go`

**Interfaces:**
- Produces:
  - `type Rows struct{ Table string; Values []map[string]any; Children map[string]*Rows }`. A parent's Rows holds one row; a child's holds its rows in `ord` order.
  - `func (l *Layout) Encode(u *unstructured.Unstructured, h ownership.Holders) (*Rows, Canonical, error)`. `Canonical` counts the date-times rewritten into Go's RFC 3339 form.
  - `func (l *Layout) Decode(r *Rows) (*unstructured.Unstructured, ownership.Holders, error)`.

- [ ] **Step 1: Write `TestEveryObjectRoundTrips`.** For each kind, `Decode(Encode(u))` must equal `u` as JSON. The objects:
  - `crdcheck.FillToCaps`;
  - a sparse object, with every optional field absent;
  - 200 seeded random objects, including `{}` against absent, `[]` against absent, and times with offsets and nanoseconds.

  Times compare canonicalised, and the count is asserted. Holders round-trip too.
- [ ] **Step 2:** Implement. Falsify by dropping the presence columns: `{}` against absent must fail. Commit.

### N3: The native schema and the trigger

**Files:**
- Modify: `pkg/library/store.go`. Add `Options.Storage` (`StorageJSON` by default, or `StorageNative`). `migrate` under native creates each layout's DDL and the new `stamp`.
- Create: `pkg/library/native_ddl.go`. It holds:
  - `change` with `uid` and no body;
  - `progress.refs text[]`;
  - the `stamp` trigger: the head lock; `version`; the change row; notify; the soft-delete transition writes `D`; a write to a soft-deleted row is refused; a purge writes nothing.
- Test: `pkg/library/native_ddl_test.go`

- [ ] **Step 1: Write the trigger tests** against hand SQL on a migrated native store:
  - an INSERT, then an UPDATE, write `A` then `M` with increasing seq;
  - setting `deleted_seq` writes `D`;
  - an UPDATE of a soft-deleted row fails with a named error;
  - a DELETE of a soft-deleted row writes no change row;
  - two concurrent writes commit in seq order. Reuse the shape of `TestTheFeedIsInCommitOrder`.
- [ ] **Step 2:** Implement. The JSON storage's DDL is untouched.
- [ ] **Step 3:** Commit.

### N4: Native reads

**Files:**
- Create: `pkg/library/native_read.go` (Get, List and selectors), `pkg/library/native_read_test.go`
- Modify: `pkg/library/client.go` and `listwatch.go` so that `GetInto`, `ListInto`, the ListerWatcher and `sendInitial` branch on storage. `Raw` stays for the JSON storage only.

**Interfaces:**
- Produces:
  - `func (s *Store) getNative(ctx, sch, ns, name) (*unstructured.Unstructured, int64, error)`: one statement, with `ARRAY(SELECT ROW(...) ORDER BY ord)` per child table.
  - `func (s *Store) listNative(ctx, sch, ns string, sel selection, visit func(*unstructured.Unstructured) error) (version int64, err error)`:
    - a full list declares a cursor per table in one `REPEATABLE READ READ ONLY` transaction, fetches 500 rows at a time, and merges by uid;
    - a selector list reads the matching parent uids, then the children with `uid = ANY`.
  - Selectors: a field selector on any scalar leaf compiles to its column. A label selector, any operator, compiles to `EXISTS` on `__labels`.

- [ ] **Step 1: Write the tests.**
  - `TestANativeGetIsOneStatement`, counted through a pgx tracer on the store's connection.
  - `TestANativeListStreams`: a 5,000-object kind is listed with peak heap bounded, measured with `runtime.ReadMemStats` before and after.
  - `TestAReadNeverTearsAcrossTables`: a writer goroutine flips a list's length while readers Get and List. Every object read is consistent: its length column equals its child count, and its version is a committed one.
  - `TestSelectorsMatchTheJSONStorage`: the same objects and selectors on both storages give equal results.
- [ ] **Step 2:** Implement and commit.

### N5: Native writes, with static ownership enforced

**Files:**
- Create: `pkg/library/native_write.go`, `pkg/library/native_write_test.go`
- Modify: `pkg/library/write.go`. Under native: `mutate` reads the live rows `FOR UPDATE`; `next` is `ownership.Compose`, enforced; the result is encoded and diffed; only the changed statements are sent. Create and Delete are soft (the delete sets `deleted_seq`).
- Modify: `pkg/library/ownership`. Add `ErrNotOwner` and the refusal metric `clustarr_library_ownership_refusals_total{kind,manager,subresource}`.

- [ ] **Step 1: Write the tests.**
  - `TestAWriteOutsideItsShareIsRefusedWhole`: nothing changes, the version does not move, and the refusal is counted.
  - `TestAWriteSendsOnlyWhatChanged`: through the tracer, an apply that changes one status leaf sends one UPDATE, and the parent is touched once.
  - `TestARecreateDuringTheWindowKeepsBothRows`.
  - `TestTheNativeStoreMatchesTheApiserverOnLegalWrites`: the existing differential suites' legal sequences run against the native storage. Their illegal writes now assert `ErrNotOwner`.
- [ ] **Step 2:** Implement and commit.

### N6: The feed, the collector, the trim

**Files:**
- Modify:
  - `pkg/library/feed.go`: `Changes` under native joins by uid to the live row for `A` and `M`, and to the soft-deleted row for `D`, then reads that row's children.
  - `readwrite/collector.go`: reads `__owner_references`.
  - `Trim`: purges below the floor in the floor's transaction.
- Test: feed and collector tests parameterised over both storages.

- [ ] **Step 1:** Parameterise `feed_test.go`, `readwrite/collector*_test.go` and `owners_index_test.go` over both storages. Add `TestATrimPurgesTheGoneRowsItPasses`.
- [ ] **Step 2:** Implement and commit.

### N7: Grants, the contract and its role

**Files:**
- Create: `pkg/library/contract/v1.sql` (the views of spec §4) and `pkg/library/contract/contract.go` (embeds and runs it)
- Modify: `pkg/library/store.go`. Grants are generated per column from `ownership.Default()`'s ui share. Add `Options.ContractRole`.
- Modify: `internal/cli/manager/command.go` (`--library-contract-role`)
- Test: `pkg/library/contract_test.go`, rewritten as `TestTheViewsAreTheContractClusterPlexReads`; `TestEveryViewValueIsTheObjects`; `TestTheContractRoleSeesOnlyTheViews`; `roles_test.go`, which checks the ui's grants are exactly its share's columns.

- [ ] **Step 1:** Write the tests, implement, and commit.

### N8: Evolution

**Files:**
- Create: `pkg/library/evolve.go`. Add-only DDL under `lock_timeout`. `func (s *Store) CheckLayout(ctx) error`, called by `Open` in every process.
- Test: `pkg/library/evolve_test.go`:
  - `TestMigrateOnlyAdds`;
  - `TestARetypedColumnRefusesTheStart`;
  - `TestAnOldWriterLeavesNewColumnsAlone`, where the "previous schema" is built in the test by removing one field from a kind's CRD YAML;
  - `TestMigrateWaitsBehindALongReaderWithoutBlockingOthers`.

- [ ] **Step 1:** Write the tests, implement, and commit.

### N9: The typed reader

**Files:**
- Create: `hack/libgen/main.go` (from `api/` types and the layouts) and the generated `pkg/library/typed/zz_generated_<kind>.go`
- Modify: `Makefile` (`make generate` runs it), `pkg/library/client.go` (a typed Get or List under native uses it)
- Test: `TestTheTypedReaderEqualsTheCodec`: over N2's objects, typed equals `json.Unmarshal(Decode(...))`.

- [ ] **Step 1:** Write the test, implement, regenerate, and commit.

### N10: cluster-plex reads `library_v1` (repository cluster-plex)

**Files (cluster-plex):**
- Modify: `pkg/clustarrlib/clustarrlib.go`. List and feed read `library_v1`, joined by uid, with `*_gone` for deletes.
- Modify: `pkg/clustarrobj/object.go`. Typed `Probe`, `Markers` and `Sidecars`. The seed key's `v2:` canonical form, with a golden test.
- Create: `cmd/seedkeybridge`, the exact bridge of spec §4. It computes old keys from `library_json`, writes v2 keys where they match, and saves the old ones to a file.
- Remove: the apiserver fallback for MediaFile and Episode.
- Test: the contract test reads clustarr's `pkg/library/contract/v1.sql`. A list and feed test runs on an embedded Postgres migrated by clustarr's store (`replace` in a test-only module, or the SQL file applied directly).

- [ ] **Step 1:** Implement on a cluster-plex branch, run its tests, and commit there by pathspec.

### N11: The conversion

**Files:**
- Create: `hack/libraryconvert/main.go`. It runs the steps of spec §5.1 to §5.6b: the fence checks, the move of `progress`, `cursor` and `owed`, `migrate --native`, a transaction per kind, holder seeding from `managed`, orphan keys listed and removed, the head copy with `floor = seq`, the checks, and `ANALYZE`.
- Create: `docs/runbooks/library-native-columns-cutover.md`, the window step by step, with the rollback and the point of no return.
- Test: `hack/libraryconvert/convert_test.go`. A JSON store is filled through today's writes (the census sequences and a FillToCaps object per kind), converted, and every check of spec §5.4 must hold. Falsify by corrupting one row before conversion: the check names it.

- [ ] **Step 1:** Write the test, implement, and commit.

### N12: The cutover commit, and the one test run

- [ ] **Step 1:** One commit:
  - native becomes the only storage;
  - the JSON storage, `CopyIn`, `hack/librarycopy`, `managedFields` handling, the structured-merge-diff field managers and `typeConverter` are deleted;
  - `ApplySemanticsVersion` is raised;
  - the differential suites become semantics tests;
  - the observer is deleted, its job done by enforcement.
- [ ] **Step 2:** `make generate manifests`, `make test` (envtests included), and `make e2e`. Fix the reds. The red list holds only what is explained.
- [ ] **Step 3:** Send the architect the diff, the test results and N4's and N5's measurements for review.

### N13: The rehearsal on kind, then the window on talos

- [ ] **Step 1: The rehearsal on kind.**
  - A `pg_dump` of talos's library, restored into kind's Postgres.
  - Both repositories' new images.
  - cluster-plex against a scratch Plex database.
  - Run the conversion, time it, run e2e, count the first start's writes, and rehearse the rollback.
- [ ] **Step 2:** Send the architect the rehearsal's figures.
- [ ] **Step 3: The window on talos, with the owner's word.** Run the runbook. After it, measure ADR-0025's acceptance lines against set 18b: settled heap, the start's CPU and settle time, `mutate` p99 and Get p99.
