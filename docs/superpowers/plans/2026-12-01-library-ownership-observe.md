# Library Ownership, Observe Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Declare each field manager's share of every library kind once, compute what static ownership would make of every write (`ownership.Compose`), and run that beside today's server-side apply on talos for a week. The run counts violations, divergences and coverage, and changes nothing that is written.

**Architecture:** A new package, `pkg/library/ownership`, holds the table, keyed by `(kind, manager, subresource)`, with a class per path: exclusive, shared with holders, or keyed. It also holds `Compose` and an observer. The store calls the observer inside `mutate`, after server-side apply has produced its object and before anything is written. The observer derives the shared columns' holder sets from the live object's ownership records, composes the write under static ownership, and compares the two. A failure in the observer is logged and counted, and never touches the write. Three code paths change because the rules require it: `applyAlbum`, `hack/transcoderetry` and the hand-repair recipes.

**Tech Stack:** Go, `sigs.k8s.io/structured-merge-diff/v4` (`fieldpath.Set`, to read FieldsV1), `k8s.io/apimachinery` unstructured objects, testify, the store tests on embedded Postgres (`CLUSTARR_PG_ASSETS`).

**Spec:** `docs/superpowers/specs/2026-12-01-library-v1-and-native-columns-design.md`, §3 (ownership) and §8 step 1. The architect approved step 1 on 2026-12-01, with the changes in commit 36a14718.

## Global Constraints

- The observer never changes, delays or fails a write. Any error inside it is counted (`clustarr_library_ownership_errors_total{kind}`), logged, and swallowed. A panic is recovered.
- Logs name kinds, managers, subresources and paths, never field values. A label or annotation path names its key, not its value.
- Metric names, exactly:
  - `clustarr_library_ownership_violations_total{kind,manager,subresource}`
  - `clustarr_library_ownership_divergences_total{kind,manager,subresource}`
  - `clustarr_library_ownership_checked_total{kind,manager,subresource}`
  - `clustarr_library_ownership_errors_total{kind}`

  All four are listed in `docs/observability.md`.
- **Subresource labels:** `main` (written `""` in code) and `status`.
- **Classes and their rules** (spec §3.2):

| Class | How a write treats a field |
|---|---|
| Exclusive | An apply is a complete declaration within its subresource. |
| Shared (holder sets) | A send with the same value joins the holders. A send with a different value takes the field alone. An omission leaves the holders. The field clears when no holder is left. A merge patch takes the field alone. |
| Keyed (labels, annotations, finalizers) | Owned by key or prefix. An owner's apply replaces every key under its prefixes. A merge patch names keys, and `null` removes one. Finalizers are judged per element. |

- **Other rules from spec §3.2:**
  - A create may set any field.
  - An apply that finds no live object is a create.
  - An update is judged on the paths it changes.
  - Ownership is judged on the paths sent, before defaults.
- **The shared columns:**
  - MediaFile `spec.path`, `spec.sizeBytes`, `spec.modTime` and `spec.original`, held by `import-worker` and `catalog` (main).
  - Episode `spec.monitored`, held by `catalog-series` and `clustarr-ui` (main). Book's is the ui's alone (one writer after its create, per the census).
  - MediaFile `spec.sourceSizeBytes` is exclusive to `catalog` (main).
- Retired writers, which are census entries with no share: `kubectl-annotate`, `kubectl-patch`, `hand-repair`, `transcoderetry`, `kill-staging`, `adr25-staged-kill`.
- The usual rules: the GPL header; `logging.Subsystem` with a literal in `logging.Subsystems` (`library.ownership`); commits by pathspec on `main`; no push from a subagent.
- Store tests run with `CLUSTARR_PG_ASSETS=$(go env GOPATH)/bin/pg-assets`. Apiserver envtests are not needed by this plan.

## Review Focus

1. **A status write and a main write by `catalog` to one MediaFile.** Expected: neither composes away the other's fields, because shares are per subresource. Test: `TestTwoSubresourcesOfOneManagerKeepEachOthersFields` (Task O2).
2. **A swap, then import's next rescan.** Catalog takes path and size, then import sends the same values. Expected: both hold the fields, with no divergence from server-side apply. Then a re-point drops `sourceSizeBytes`. Test: `TestMainGoSequencesComposeAsServerSideApply` (Task O6).
3. **An object whose ownership records name a retired writer** (`kubectl-annotate` on 1,671 MediaFiles). Expected: the observer counts no violation for writes by others, and the predicted divergence list names the key. Test: `TestARetiredWritersKeysAreReported` (Task O4).
4. **A write while the observer cannot parse a record.** Expected: the write lands as it would have, and `errors_total` counts one. Test: `TestAnObserverErrorNeverTouchesTheWrite` (Task O4).
5. **An apply that creates.** Expected: counted as checked, never a violation. Test: in O2's table.

---

### Task O1: The census, the table's types, and the table

**Files:**
- Create: `pkg/library/ownership/doc.go`, `table.go` (types and lookup), `kinds.go` (the six kinds' entries)
- Create: `pkg/library/ownership/testdata/census-2026-12-01.tsv`. Its columns are `kind`, `manager`, `subresource` and `leafpath`, for talos's leaf paths per share, normalised: `k:*` and `v:*` stand for keyed entries, and no values appear. Generate it from the scratch census (`scratchpad/census/*.tsv`) with a one-off script; the script is not committed.
- Test: `pkg/library/ownership/table_test.go`

**Interfaces:**
- Produces:
  - `type Class uint8` with `Exclusive`, `Shared` and `Keyed`.
  - `type Share struct{ Manager, Subresource string }`. Subresource is `""` or `"status"`.
  - `type Rule struct{ Path string; Class Class; Shares []Share }`.
    - `Path` is dotted from the root: `status.metadata.selectedReleaseID`, `spec.path`.
    - A rule covers its subtree.
    - A keyed rule's path is `metadata.labels[<prefix>]`, `metadata.annotations[<prefix>]` or `metadata.finalizers[<prefix>]`, where `<prefix>` may end in `*`.
  - `type Table struct{...}`, with `func Default() *Table` (the six kinds).
  - `func (t *Table) Rule(kind, path string) (Rule, bool)`: the longest matching path; for keyed paths, the longest matching prefix.
  - `func (t *Table) ShareOf(kind, path string, sh Share) bool`.
- The entries come from the census (summarised in spec §3.1), `fieldmanager.go`'s documented field sets and the per-manager summary.
  - Album `status.metadata.selectedReleaseID` belongs to `catalog`/status; the rest of `status.metadata` belongs to `catalog-metadata`/status.
  - Audiobook follows Book, and Issue follows Episode with `catalog-fanout` in place of `catalog-series` (`fieldmanager.go`'s documentation of `ManagerCatalogFanout`).

- [ ] **Step 1: Write the tests.**
  - `TestEveryCensusPathHasItsWritersShare`: every testdata line whose manager is not retired resolves to a rule that names `Share{manager, subresource}`.
  - `TestEverySchemaPathHasAnOwner`: walk each kind's structural schema (`library.Embedded()`) to every leaf of spec and status. Each leaf resolves to a rule. Keyed metadata is checked by the census test.
  - `TestTheTableIsDisjoint`: within a kind and subresource, no path resolves to two exclusive rules with different shares.
  - `TestEveryManagerIsDeclared`: every `Share.Manager` is a `FieldManager` constant in `pkg/k8s/fieldmanager.go`, read by `go/parser` because `pkg/library` must not import `pkg/k8s`.
- [ ] **Step 2:** Run `go test ./pkg/library/ownership/`. Expected: FAIL, the package being undefined.
- [ ] **Step 3:** Implement the types, the lookup and the six kinds' rules.
- [ ] **Step 4:** Run it. Expected: PASS. Each failure the census test reports is a missing or wrong rule: fix the rule, never the census.
- [ ] **Step 5:** Commit `-- pkg/library/ownership/`.

### Task O2: `Compose`

**Files:**
- Create: `pkg/library/ownership/compose.go`
- Test: `pkg/library/ownership/compose_test.go`

**Interfaces:**
- Produces:
  - `type Op uint8` with `OpCreate`, `OpApply`, `OpMergePatch` and `OpUpdate`.
  - `type Write struct{ Op Op; Share Share; Body map[string]any }`. `Body` is the applied configuration, the merge patch document, or the whole object for `OpUpdate`, always undefaulted.
  - `type Holders map[string][]Share`: each shared path's holder set.
  - `type NotOwner struct{ Kind string; Share Share; Path string }`, implementing `error`.
  - `func Compose(t *Table, kind string, live *unstructured.Unstructured, h Holders, w Write) (out *unstructured.Unstructured, next Holders, violations []NotOwner, err error)`.
    - `live` is nil for a create.
    - Compose returns every violation and composes as if each refused path had not been sent, so observe mode sees all of a write's violations at once.
    - Compose never applies defaults; the comparison in O4 defaults both sides.

- [ ] **Step 1: Write `TestCompose` (table-driven) with these cases:**
  - an exclusive apply sends a subset, and the omitted fields of its share become absent;
  - an exclusive apply leaves another share's fields as they were;
  - `TestTwoSubresourcesOfOneManagerKeepEachOthersFields`;
  - shared: same value joins, a different value takes alone, an omission leaves, the last holder's omission clears, and a merge patch takes alone;
  - keyed labels: an owner's apply replaces its prefix's keys and removes an omitted key, leaving other prefixes untouched;
  - a merge patch with `null` removes an annotation key;
  - finalizers per element;
  - an apply with nil `live` is a create: any field, no violation;
  - an update is judged on changed paths only;
  - a write outside the share returns `NotOwner` with its path, and the rest composes;
  - `spec.original` sent as `false` by a swap is never defaulted back to `true`.
- [ ] **Step 2:** Run it. Expected: FAIL (undefined).
- [ ] **Step 3:** Implement on `map[string]any`, walking the rules. Lists of objects under an exclusive rule are replaced whole, as server-side apply's atomic and map lists are for a single owner.
- [ ] **Step 4:** Run it. Expected: PASS.
- [ ] **Step 5:** Commit.

### Task O3: Holder sets from today's ownership records

**Files:**
- Create: `pkg/library/ownership/managed.go`
- Test: `pkg/library/ownership/managed_test.go`

**Interfaces:**
- Produces: `func HoldersFromManaged(t *Table, kind string, managed []metav1.ManagedFieldsEntry) (Holders, error)`. For each shared path, it lists the `Share{entry.Manager, entry.Subresource}` whose FieldsV1 contains the path's leaf. FieldsV1 is read with `fieldpath.Set.FromJSON`.

- [ ] **Step 1:** Write `TestHoldersFromManagedReadsTheSharedPaths`. Build the records with today's store, through `Store.Apply` of import-worker's and catalog's sends, on embedded Postgres; never write them by hand. Assert the holders of `spec.path` before and after a swap.
- [ ] **Step 2:** Implement, run and commit.

### Task O4: The observer in the store

**Files:**
- Create: `pkg/library/ownership/observe.go`
- Modify: `pkg/library/store.go` (`Options.Observer`), `pkg/library/write.go` (`Apply`, `Patch`, `PatchJSON`, `Update` and `Create` pass a `Write` to `mutate`; `mutate` calls the observer after `prepare`, before validation, with `live`, the write and the composed result of server-side apply)
- Modify: `pkg/obs/metrics/library.go` (four counters), `docs/observability.md`, `pkg/obs/logging` (`library.ownership` subsystem)
- Modify: `internal/cli/manager/run.go` and `internal/cli/ui/cluster.go` (both writers set `Options.Observer = ownership.NewObserver(ownership.Default())`)
- Test: `pkg/library/ownership/observe_test.go`

**Interfaces:**
- Consumes: `Compose` (O2), `HoldersFromManaged` (O3).
- Produces:
  - `type Observer interface{ Observe(ctx context.Context, kind string, w ownership.Write, live, result *unstructured.Unstructured) }`, in `pkg/library`, so the store imports no ownership code.
  - `func NewObserver(t *Table) library.Observer`. It is called synchronously, does work bounded by the object's size, and recovers.
- **Comparison:**
  - Before comparing, both the composed object and `result` are defaulted with the schema's defaults (`library.Schema.Default`, exported for this).
  - Only the written subresource's part is compared: status for `status`; spec, labels, annotations and finalizers for `main`.
  - Every differing leaf path counts one divergence, and one log line lists them.

- [ ] **Step 1: Write the tests.**
  - `TestAnObserverErrorNeverTouchesTheWrite`: an observer that panics; the write lands, and the error is counted.
  - `TestARetiredWritersKeysAreReported`: a `kubectl-annotate` key present, then `catalog`'s main apply; the divergence log names the key, and no violation is counted for `catalog`.
  - `TestEachWriteIsCheckedOnce`: `checked_total` moves by one per write.
- [ ] **Step 2:** Implement and wire it.
- [ ] **Step 3:** Run `CLUSTARR_PG_ASSETS=... go test ./pkg/library/...`. Expected: PASS, with today's store tests unchanged.
- [ ] **Step 4:** Commit.

### Task O5: What the rules change in the code

**Files:**
- Modify: `app/import/manager/scanapply/create.go:638` (`applyAlbum` becomes a Create that treats AlreadyExists as done) and its test
- Modify: `hack/transcoderetry/main.go`: its annotation write becomes a merge patch as `clustarr-ui`
- Modify: the hand-repair recipes in `docs/claude/*.md` (`grep -rn "hand-repair\|Patch(.*\"hand-repair\"" docs/claude`): a repair is a merge patch under the owning manager's name

- [ ] **Step 1:** Write `TestAnAlbumFoundOnDiskTwiceIsCreatedOnce`. A second `applyAlbum` for a live Album sends nothing to it, and its `monitored` is untouched. Run it and watch it fail.
- [ ] **Step 2:** Implement all three changes. Run `go test ./app/import/manager/scanapply/ ./hack/transcoderetry/`.
- [ ] **Step 3:** Commit.

### Task O6: The sequences that matter, composed against today's server-side apply

**Files:**
- Create: `pkg/library/ownership/sequences_test.go` (a store test on embedded Postgres)

- [ ] **Step 1:** Write `TestMainGoSequencesComposeAsServerSideApply`. It drives today's store with the observer attached, through the real producers where they can run without a cluster (`remediation.renderMain` for the main writes, and the import spec writer).
  - The sequences:
    - import, then status passes;
    - a swap (catalog's takeover);
    - import's next rescan with the same values;
    - a re-point, where `sourceSizeBytes` is released;
    - a graft start, then a graft end;
    - a Series' first fan-out setting `monitored`, then a ui toggle.
  - Assert zero divergences and zero violations.
  - Any divergence the test finds goes in the spec's "predicted releases" list (§3.4), with its reason, or is a bug in the table or in `Compose`.
- [ ] **Step 2:** Run it. Expected: PASS after the table and `Compose` are right.
- [ ] **Step 3:** Commit.

### Task O7: Gates and the roll

- [ ] **Step 1:** Run `go build ./... && make lint`, `CLUSTARR_PG_ASSETS=... go test ./pkg/library/... ./app/import/... ./app/remediation/...` and `make brand-gate`. Expected: green. Each red is investigated, never skipped.
- [ ] **Step 2:** Send the architect the diff (`git log` from this plan's first commit) for review before anything rolls.
- [ ] **Step 3:** The roll rides the next manager and ui roll, with the owner's word; the ui is a writer and observes too.
  - It changes no write.
  - The exit query, in VictoriaMetrics: `sum by (kind,manager,subresource) (increase(clustarr_library_ownership_{violations,divergences,checked}_total[7d]))`.
  - The exit criteria are spec §3.4's.
- [ ] **Step 4:** Report the week's figures to the architect and the owner. Any divergence that was not predicted is a finding, fixed in the table or `Compose`, and the week restarts.
- [ ] **Step 5: The architect's additions to the exit report (2026-12-01).**
  - **Errors:** `clustarr_library_ownership_errors_total` must be 0 in both processes.
  - **The ui's metrics:** confirm the ui pods are scraped. Until the ui rolls from main, its share goes unobserved.
  - **Coverage:** counts per (kind, manager, subresource, op).
    - Every entry with zero writes is mapped to a named test: Audiobook, Issue, `catalog-fanout`, the ui's rare edits.
    - Any manager that writes but is not declared is listed.
  - **Divergent paths:** the distinct paths behind every violation or divergence, with counts. The roll's own start is shown apart from settled operation.
  - **The observer's cost:**
    - its share of the manager's CPU profile (Compose, `HoldersFromManaged`, `Normalize`);
    - `mutate`'s p99 before and after;
    - the start's settle time against set 18b.

    None of ADR-0025's settled targets may regress. If one does, the observer moves after the commit and works on copies.
  - **A census of holders at the week's end, on a replica:** the shared paths whose only holders are retired writers. They become unheld at the conversion, so they are counted before the window.
