# Library Native Columns (Step 2) Implementation Plan

> **Status (owner, 2026-12-02): withdrawn, the native storage deleted.** "We should also remove support for the native sql we added previously and only support the json": the native code, the `library_v1` contract, the conversion tool and the storage setting are removed ("library: the native storage removed; JSON only"). What stays from this plan: the ownership table and its strict observer in the test suites (`pkg/library/ownership`), the stamp-trigger check at Open, and the annotation-key guard. The record below is kept.
>
> **Status (owner, 2026-12-01): talos stays on the JSON storage.** N0 to N11 and N12 step 1 are built and
> committed; the native storage stays in the code behind `library.storage` (default `json`). The
> measurements (N12) showed native Gets 5-10x slower than JSON's (one statement per table) and writes
> 10-25% slower at p50; with ADR-0025's phase E turning reconcile reads into store Gets, the owner chose
> to keep JSON and go on with the cache deletion: "If the native gets and writes are really that much
> slower, let's keep JSON on talos and move forward with the cache deletion". N12 step 2's native pass,
> N13 and N14 are not scheduled; the architect's single-statement Get (option a) is unbuilt.

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace the library store's JSON rows with typed Postgres tables generated from each kind's schema. Writes are judged by static ownership, the `library_v1` views become cluster-plex's contract, and talos converts in place, once, cold.

**Architecture:**
- `pkg/library` gains a second storage, `native`, built beside today's JSON storage behind `Options.Storage`. The shared checkout stays green while it is built, and the store's own tests run against both storages.
- The layout comes from the structural schema (`layout.go`). One exact codec maps unstructured objects to rows and back (`rows.go`). Writes compose under `pkg/library/ownership` and then diff rows. Reads are single statements or cursors in one snapshot.
- The cutover is a runtime setting, not a commit: `library.storage: json|native`, a chart value read by every pod that links `pkg/library`, defaulting to `json` until the window. The window deploys the image the rehearsal ran, with the value `native`. The JSON storage, the structured-merge-diff field managers, `CopyIn`, `hack/librarycopy` and the observer are deleted a day after a clean window (N14), in the runbook step that drops `library_json`. This is the architect's review of 2026-12-01: main stays deployable to talos throughout, and a rollback before the first start needs no image change.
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
  - The apiserver envtests run once, in N12, except N5's one targeted package (`TestTheNativeStoreMatchesTheApiserverOnLegalWrites`), which runs at the end of N5. The architect: the full runs are the owner's "one final run"; one targeted package is not.
  - Each test is falsified once.

## Review Focus

1. **A parent and its children read at two versions.** A Get or List racing a write must never return a parent at version v with children at v+1. Test: `TestAReadNeverTearsAcrossTables` (N4).
2. **A re-create during the window.** The gone row and the new row coexist, the feed joins by uid, and the gone views show only the old one. Test: `TestARecreateDuringTheWindowKeepsBothRows` (N5).
3. **A rolling deploy with an old writer.** A store built from a schema with one field fewer writes over the new tables, and the new column's values survive. Test: `TestAnOldWriterLeavesNewColumnsAlone` (N8).
4. **A date-time with an offset or nanoseconds.** It comes back canonical, with microseconds, and the codec counts the canonicalisation. Test: in N2's round trip.
5. **A write outside its share after the cutover.** `ErrNotOwner`, nothing written, counted. Test: `TestAWriteOutsideItsShareIsRefusedWhole` (N5).

---

### N0: A strict observer on every test store, and randomized equivalence

These replace the waived observation weeks: the architect, 2026-12-01, point 1 before N5, and point 2.

**Files:**
- Modify: `test/librarytest/shared.go`, `postgres.go`. Every store a test builds attaches step 1's observer in strict mode: a violation, a divergence or an observer error fails the test in `t.Cleanup`, with its paths.
- Create: `test/librarytest/foreign.go`. The tests that deliberately write as a foreign manager, each with its reason.
- Create: `pkg/library/ownership/observe/strict.go`. `NewStrict(t testing.TB, tab *ownership.Table) library.Observer`.
- Create: `pkg/library/ownership/random_test.go`. Seeded random sequences of legal writes per kind, drawn from the table: a share, an op, a random subset of its paths, random values, re-sends of the same value, omissions, merge-patch nulls and keyed omissions. Each step runs through today's store and through `Compose`, and the objects *and* the holder sets must be equal at every step.
  - 300 steps per kind run in the suite.
  - `-ownership.steps=100000 -ownership.seed=<n>` is the long run before the window, with its seed recorded.

**The full run's timing:** the strict observer's findings over the 127 packages come at N12's single envtest run (the owner's one-run rule). Each finding is a table or call-site fix, made before the window. The cost of finding them late is a data edit.

- [ ] **Step 1:** Write `NewStrict`, and a test that a violation fails a store test.
- [ ] **Step 2:** Wire it into librarytest.
- [ ] **Step 3:** Write the randomized test. Run it at 300 steps, then once at 10,000. Falsify it by never joining.
- [ ] **Step 4:** Commit.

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
  - `TestANativeListStreams`: the merge never holds more than (tables × 500) rows, counted inside the merge (a deterministic bound, not `ReadMemStats`).
  - `TestAReadNeverTearsAcrossTables`: a writer goroutine stamps a counter into a parent leaf and into every child row of a list on each write, while readers Get and List. A read is consistent only if every stamp it returns is equal: a check on the length alone misses a tear between two versions whose child counts are equal.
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
- [ ] **Step 3:** Run `TestTheNativeStoreMatchesTheApiserverOnLegalWrites`'s envtest package (with `KUBEBUILDER_ASSETS`). It is the main proof now; it runs here, not first at N12.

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

- [ ] **Step 1:** Write the tests, implement, and commit. Column grants enforce the ui's columns. Its keyed annotations stay enforced in Go, because the ui is granted every row of `__annotations`. If `ui/actions` deletes library rows, the ui's grant includes `deleted_seq`.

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

**As built (2026-12-01, the architect's ruling):** the typed reader is `FromUnstructured` over the object a native read decoded, with no JSON between, proved equal to the codec for random and capped objects of every kind. `hack/libgen` is built only if N12's start profile shows `Decode` plus `FromUnstructured` above 10% of the manager's start CPU, or their allocations pushing the start's live-heap peak above 1.25x the settled heap (ADR-0025's line). Otherwise it is not built, and this records that.

### N10: cluster-plex reads `library_v1` (repository cluster-plex)

**Files (cluster-plex):**
- Modify: `pkg/clustarrlib/clustarrlib.go`. List and feed read `library_v1`, joined by uid, with `*_gone` for deletes.
- Modify: `pkg/clustarrobj/object.go`. Typed `Probe`, `Markers` and `Sidecars`. The seed key's `v2:` canonical form, with a golden test.
- Create: `cmd/seedkeybridge`, the exact bridge of spec §4. It computes old keys from `library_json`, writes v2 keys where they match, and saves the old ones to a file.
- Remove: the apiserver fallback for MediaFile and Episode.
- Test: the contract test reads clustarr's `pkg/library/contract/v1.sql`. A list and feed test runs on an embedded Postgres migrated by clustarr's store (`replace` in a test-only module, or the SQL file applied directly).

- [ ] **Step 1:** Implement on a cluster-plex branch, run its tests, and commit there by pathspec.
- [ ] **Step 2 (architect, 2026-12-01):** cluster-plex sets `statement_timeout` and `idle_in_transaction_session_timeout` on its own sessions, a second line behind the contract role's settings. Copy its statements into `TestTheViewsAreTheContractClusterPlexReads`. Its list and its feed each run in one repeatable-read transaction. Its pool's maximum stays under the contract role's 4, counting its LISTEN connection and the two leaders that overlap during a roll.

### N11: The conversion

**Files:**
- Create: `hack/libraryconvert/main.go`. It runs the steps of spec §5.1 to §5.6b: the fence checks, the move of `progress`, `cursor` and `owed`, `migrate --native`, a transaction per kind, holder seeding from `managed`, orphan keys listed and removed, the head copy with `floor = seq`, the checks, and `ANALYZE`.
- Create: `docs/runbooks/library-native-columns-cutover.md`, the window step by step, with the rollback and the point of no return.
- `--reverse`: native rows back to JSON rows, with empty ownership records, so nothing written since the first start is lost. Server-side apply with `ForceOwnership` then re-learns ownership as each manager applies. The point of no return moves from the manager's first start to dropping `library_json`.
- Test: `hack/libraryconvert/convert_test.go`. A JSON store is filled through today's writes (the census sequences and a FillToCaps object per kind) and converted, and every check of spec §5.4 must hold. It is then converted back with `--reverse`, and equals the original apart from the ownership records. Falsify by corrupting one row before conversion: the check names it.

- [ ] **Step 1:** Write the test, implement, and commit.
- [ ] **Step 2 (architect, 2026-12-01):** the conversion's equality check reads both sides as a reader sees them, and counts each normalisation class it applied (canonical dates, defaults filled on read, `labels: null`, orphan keys removed, holder sets seeded), zero expected unless the class is explained. `--reverse` is tested on the converted fixture and round-trips to the JSON rows apart from their ownership records. The classes:
  - a schema default a JSON row lacks (the JSON storage never fills defaults on read; native fills a NULL defaulted column on read, N8);
  - a `"labels": null` (or annotations) an apply's release left in a JSON body, which reads as absent.
- [ ] **Step 3 (architect, 2026-12-01):** the conversion Job, which connects as the superuser, runs the contract role's `ALTER ROLE ... SET` statements (statement_timeout 60 s, idle_in_transaction_session_timeout 120 s, default_transaction_read_only); CNPG's managed role carries the connection limit.

### N12: The storage setting, and the one test run

- [ ] **Step 1:** `library.storage: json|native`:
  - the `--library-storage` flag, with `CLUSTARR_LIBRARY_STORAGE`, on every binary that links `pkg/library`;
  - the chart value, defaulting to `json`;
  - under `native`, `ApplySemanticsVersion` is raised;
  - the alert `clustarr_library_ownership_refusals_total` on its first increment.
- [ ] **Step 2:** `make generate manifests`, `make test` under both settings, and `make e2e` under `native`, in this order (architect, 2026-12-01):
  1. the full suite on the **JSON** storage with the strict observer (`CLUSTARR_OWNERSHIP_FINDINGS`): only this pass sees divergences. The findings file is empty, or every finding is fixed in the table or at its call site;
  2. the full suite on **native**, with zero `ErrNotOwner` outside the tests that expect one.

  The red list holds only what is explained. The collector's envtest suite holds two cases written for this run, each falsified: a soft-deleted owner collects its children; a soft-deleted or going child is not collected again. The second 50-seed sweep (2026-12-01) was 50 of 50.
- [ ] **Step 3:** Send the architect the diff, the test results, the long randomized run's seed and result, and N4's and N5's measurements.

### N13: The rehearsal on kind, then the window on talos

- [ ] **Step 1: The rehearsal on kind.**
  - A `pg_dump` of talos's library, restored into kind's Postgres.
  - Both repositories' new images.
  - cluster-plex against a scratch Plex database.
  - Run the conversion, time it, run e2e, count the first start's writes, and rehearse the rollback: the setting flipped back, the schema renamed, and `--reverse`.
  - Expect the first native start to send every apply again, because `ApplySemanticsVersion` is raised and `applied` dropped: a CPU burst with almost no writes. It is no counting start; time it.
- [ ] **Step 2:** Send the architect the rehearsal's figures. Write the go/no-go list into the runbook (it includes `pg_db_role_setting` holding the contract role's three settings):
  - every check of §5.4;
  - the rehearsal's first-start writes within the census's prediction;
  - zero refusals in its e2e;
  - set 20's counters, if any roll carried it;
  - the long randomized run green, with its seed.
- [ ] **Step 3: The window on talos, with the owner's word.** Run the runbook. After it, measure ADR-0025's acceptance lines against set 18b: settled heap, the start's CPU and settle time, `mutate` p99 and Get p99.

### N14: A day after a clean window

- [ ] **Step 1:** In the runbook step that drops `library_json`, delete the JSON storage and the setting, the structured-merge-diff field managers and `typeConverter`, `CopyIn`, `hack/librarycopy`, the observer and the JSON branches of the tests. The differential suites become semantics tests.
- [ ] **Step 2:** `make test`, then commit.
