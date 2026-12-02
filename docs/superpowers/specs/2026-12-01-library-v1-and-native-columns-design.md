# The library's storage goes private: native columns, static ownership, and the `library_v1` contract

**Status:** Withdrawn 2026-12-02. The owner removed the native storage: "We should also remove support for the native sql we added previously and only support the json". Its code, the `library_v1` contract and the conversion tool are deleted ("library: the native storage removed; JSON only"), and ADR-0026 was never filed. Revised 2026-12-01 after the architect's review of the first draft (2cf12893); kept as the record of what was tried and measured.

**Owner's direction (2026-12-01):**
- "implement the sql schema changes first and design everything around that ... move all json based postgresql to native postgresql columns".
- "Views contract first", the architect's recommendation over the manager serving reads.
- "Can we do the migration as if the original CRDs never existed? There is only a single instance deployed of this application - the talos cluster. We don't need to work around any backwards compatibility besides moving talos in-place with whatever custom temporary scripts we need in the interim."

**Supersedes:**
- ADR-0024's object-per-row storage.
- ADR-0024's "the tables are a contract with cluster-plex"; the `library_v1` views are the contract now.
- Server-side apply on library kinds.
- The manager-load design's L§6 refusal of "server-side apply rewritten as writer documents". The architect withdrew that refusal on 2026-12-01, because parity with the apiserver is no longer a goal.

**Stands:**
- "A library kind is a row, read and written through the manager's seams".
- The manager as the only writer of status.
- The ui's spec writes.

**The order (§8):**
1. the census, which is done (§3.1);
2. the ownership table and observe mode, built and tested (no week of observation: the owner, 2026-12-01);
3. the build;
4. a rehearsal on kind with a dump of talos;
5. one cold cutover;
6. the ADR-0025 batch, re-cut.

## 1. What changes, in one paragraph

Each library kind becomes typed Postgres tables generated from its CRD schema, with no `jsonb` anywhere in the `library` schema:
- A parent row per object, keyed by `uid`.
- A child table per list of objects.
- Arrays for lists of scalars.
- Key/value tables for maps, labels and annotations.

Writes stop emulating server-side apply. Each field manager owns a set of columns declared once, and an apply sets exactly that set. Reads scan rows straight into the Go types, with no JSON.

cluster-plex reads a small relational view contract, `library_v1`, and never the tables. Talos moves in place, once, cold, by a conversion script with every value checked. Nothing is kept for compatibility.

## 2. The layout

### 2.1 Generated from the structural schema

`pkg/library/layout` derives each kind's tables from the schema `NewSchema` loads, so `make manifests` stays the one source. A golden file per kind, `pkg/library/schemas/ddl/<kind>.sql`, shows every layout change in review.

**The parent table, `library.<table>`:**
- `uid uuid PRIMARY KEY`.
- `namespace`, `name`, `generate_name`.
- `version bigint`, `generation bigint`.
- `creation_timestamp`, `deletion_timestamp` and `deletion_grace_period_seconds`.
- `finalizers text[]`.
- `deleted_seq bigint`.
- `UNIQUE (namespace, name) WHERE deleted_seq IS NULL`.

**A scalar leaf** reached through objects becomes a column named by its path in snake case: `spec.mediaRef.kind` becomes `spec_media_ref_kind`. A name over 63 bytes is cut and given an 8-hex FNV suffix. The types:

| Schema type | Column type |
|---|---|
| `string` | `text` |
| `integer` | `integer` (`int32`) or `bigint` (`int64`) |
| `boolean` | `boolean` |
| `format: date-time` | `timestamptz` |
| `format: date` | `text` |
| int-or-string | `text` |

Enums are `text`, with no `CHECK`: validation stays in Go.

**A field with a schema default** keeps the default in the layout, but no column carries a `DEFAULT` (amended at N7, 2026-12-01). Writes default in Go before they encode. A read fills a defaulted column's NULL with the default where the field's objects are there (N8, the architect's rule): only a row older than the column holds such a NULL, no version moves, and a write's diff compares the filled row, so the same value sends nothing. A field both nullable and defaulted is refused by the layout. With no column `DEFAULT`, an insert leaves a NULL column out, so a role inserts only the columns it is granted: the ui never names a status column.

**An optional object** gets a `boolean` presence column, so `{}` and absent stay apart: `true` where the object is, NULL where it is not.

**A scalar list** is an array column (`text[]`, `bigint[]`, `boolean[]`). NULL is absent and `'{}'` is empty.

**An object list** is a child table `library.<table>__<path>`:
- `(uid, ord, <leaves>)`, with `PRIMARY KEY (uid, ord)` and `REFERENCES` the parent `ON DELETE CASCADE`.
- A list inside a list item is keyed `(uid, ord, ord2)`, and so on to the deepest list.
- A length column where the list sits records absent (NULL) against empty (0). It is not used to decide which children to fetch.

**Maps and metadata:**
- A map is `(uid, key, <value leaves>)`.
- Labels and annotations are `__labels` and `__annotations` (`uid, key, value`). Labels are indexed on `(key, value)`.
- Owner references are `__owner_references (uid, ord, api_version, kind, name, owner_uid, controller, block_owner_deletion)`, indexed on `owner_uid`.

**The generator refuses** a construct it does not map: `number`, `x-kubernetes-preserve-unknown-fields`, an embedded resource, or a list or map nested in a map. Today's six schemas contain none (§0 of the first draft).

**Other tables:**
- `library.progress.refs` becomes `text[]`, each element `kind/namespace/name`.
- `library.change` loses `body` and gains `uid`.
- `library.applied` is dropped at the cutover (§5.4).

### 2.2 One codec, and a typed reader

**`pkg/library/rows`:**
- `Encode(sch, *unstructured.Unstructured) (Rows, error)` and `Decode(sch, Rows) (*unstructured.Unstructured, error)` are exact. Presence, empty against absent, list order and every value round-trip.
- A `date-time` comes back in Go's RFC 3339 form. The conversion counts the values it canonicalises, and expects zero.
- `timestamptz` keeps microseconds. The tests include sub-second and nanosecond times, so a truncation is seen.

**`pkg/library/rows/typed`** is generated by `make generate` from the `api/` types and the layout. It scans rows straight into the Go structs. It is used by `GetInto`, `ListInto` and the ListerWatcher. It is proven equal to `json.Unmarshal` of the codec's output.

### 2.3 Reads

**Every read of more than one statement runs in one `REPEATABLE READ READ ONLY` transaction.** That covers Get, List, the watch's children, and cluster-plex's list and its feed. A parent row and its children must be read at one version. A batch alone does not give that.

**Get** is one statement: the parent row with one `ARRAY(SELECT ROW(...) FROM <child> c WHERE c.uid = p.uid ORDER BY ord)` per child table. A single statement has one snapshot even under READ COMMITTED, with no transaction and one round trip.

**A full List** declares a cursor per table (`DECLARE ... CURSOR FOR SELECT ... ORDER BY uid, ord`) inside one repeatable-read transaction, fetches each in pages, and merges them by `uid`. The heap stays flat however large the kind is. **A selector List** reads the parent's matching uids, then the children `WHERE uid = ANY($1)`.

**Selectors:**
- A field selector on any scalar path compiles to its column.
- A label selector, negations included, becomes `EXISTS` on `__labels`.

**Every read filters `deleted_seq IS NULL`,** except the watch's delete branch and the `*_gone` views.

### 2.4 The feed and deletes

The **`stamp` trigger** stays on the parent table:
- It takes the head row's lock, so commit order is version order.
- It sets `version`.
- It writes `change (kind, seq, namespace, name, uid, op)`.
- It notifies the `library` channel with the kind as payload.

**A delete is soft:** `deleted_seq` is set, the trigger writes op `D`, and the row and its children stay readable.

**The trigger refuses any write to a soft-deleted row.**

**`Trim` purges** the rows whose `deleted_seq` falls below the new floor, in the same transaction that raises the floor. A purge writes no `change` row, and this is coded, not assumed: today `stamp` writes a `D` on every `DELETE`.

**A re-create under the same name** gets a new `uid` beside the gone row. The feed joins by `uid`, never by name.

### 2.5 Indexes and grants

**Indexes:**
- A btree on each selectable field's column, on `version` and on `owner_uid`.
- The computed indexes stay in the leader-maintained `_ix` tables of the ADR-0025 batch's D-2, for the extractors that are truly computed. Every plain-path extractor becomes a column index (§8).

**Grants are generated from the ownership table (§3):**
- `UIRole` gets column grants for exactly the ui's set.
- `ReadRole` gets `SELECT` on `library`.
- `ContractRole` gets `library_v1` only.

## 3. Ownership: declared once, per field manager

### 3.1 The census (talos, 2026-12-01, read from the `managed` column of a replica)

Owners by kind (objects; A is apply, U is update or create):

| Kind | Owners |
|---|---|
| MediaFile (35,618) | `import-worker` A spec; `catalog` A, the loop's labels and the swap's spec takeover; `catalog` A/status |
| Episode (27,975) | `clustarr` U (create); `catalog`, `catalog-series` and `catalog-grab` A/status; `catalog-series` U spec.monitored (2,075); `clustarr-ui` U (186) |
| Album (6,897) | `clustarr` U (create); `catalog`, `catalog-metadata`, `catalog-nfo` and `catalog-grab` A/status; `import-worker` A (15); `clustarr-dlq-projector` U (33) |
| Book (148) | `clustarr` U (create); `catalog`, `catalog-metadata` and `catalog-grab` A/status; `clustarr-ui` U (4) |
| Audiobook, Issue | none on talos |

Not in the ownership table, and gone at the cutover:
- One-off writers: `kubectl-annotate` (1,671), `kubectl-patch`, `hand-repair` (60), `transcoderetry` (133), `kill-staging` and `adr25-staged-kill`.
- `clustarr`, the client's default field owner, used for creates. It becomes each creator's own name.

**Shared by design, so the table must model them:**
1. **MediaFile `spec.path`, `sizeBytes`, `modTime`, `original` and `sourceSizeBytes`:** import observes them, and catalog takes them over after a transcode or graft swap (`app/remediation/main.go:41-90`, about 18,000 files).
2. **Episode and Book `spec.monitored`:** the Series' first fan-out (`InitialEpisodeMonitored`), then the person, through the ui.
3. **Album spec at creation:** the Artist's fan-out, plus `import-worker` creating an album it found on disk.
4. **MediaFile annotations:** the dead-letter projector (`dead-lettered`), and the ui's and tools' intents (`retry`, `cancel`, `reprobe`, `search`), each a different key.

### 3.2 The table

`pkg/k8s/ownership` sits beside `fieldmanager.go`. **A share belongs to `(kind, manager, subresource)`**, where the subresource is `""` for the object itself or `status`.

That keying is required: on a MediaFile, `catalog` writes twice and neither write may clear the other's fields:
- a main apply with the loop's labels and the swap's spec takeover (`reconciler.go:397`);
- a status apply (`PatchStatus`).

Every column, child table and key prefix has exactly one class:

- **Exclusive:** one share. Its apply is a complete declaration within its subresource. A column it does not send becomes absent, then the schema's defaults apply (in Go), and its child rows are replaced. Almost all of status is exclusive. So is MediaFile `spec.sourceSizeBytes`: catalog is its one writer (`main.go:68`), and its release is relied on (`main.go:83-87`).
- **Shared:** a column held by a **holder set**, a `text[]` beside the column (`<column>__holders`) naming the shares holding it. Server-side apply's rule is kept for these columns only:
  - an apply that sends the field **with the same value** joins the set;
  - one that sends a **different** value takes the field alone;
  - one that **omits** it leaves the set;
  - the column clears when the set is empty;
  - a merge patch of the field takes it alone.

  The shared columns are MediaFile `spec.path`, `spec.sizeBytes`, `spec.modTime` and `spec.original`, held by import-worker's and catalog's main shares, and Episode `spec.monitored`, held by catalog-series and clustarr-ui. (Book's has one writer after its create, the ui, so it is exclusive: the census, 2026-12-01.) The conversion seeds the initial sets from each object's ownership records.
- **Keyed:** labels, annotations and finalizers are owned by key or key prefix.
  - An owner's apply replaces every key under its prefixes, so a key it omits is removed. The loop's labels depend on this (`MirrorLabels` against `LoopLabelKeys`).
  - A merge patch names keys, and `null` removes one.
  - `finalizers` are judged per element.
  - A key nobody declared is refused.
  - Examples: catalog's main share owns the loop's label keys; the dead-letter projector owns `clustarr.io/dead-lettered`; clustarr-ui owns the intent annotations.

**The rules beside the table:**
- **A create may set initial values of any field,** under its own name. Ownership governs every write after it.
- **An apply that finds no live row is a create.** One that finds a live row is judged by the table.
  - `applyAlbum` (`scanapply/create.go:638`) is an apply used as a create. It sends `monitored: false`, which against a live Album would be refused.
  - It becomes a Create that tolerates AlreadyExists. The observe week shows whether it ever finds a live row.
- **A merge patch writes only the fields it names,** and takes a shared field alone. The ui's spec patches are merge patches.
- **An update** (a whole-object PUT) is judged on the paths it changes.
- **The finer rules, found by the randomized equivalence test** (`TestStaticOwnershipEqualsServerSideApply`, 2026-12-01; each is server-side apply's own behaviour, kept so that nothing the conversion carries over changes meaning):
  - **One share per (manager, subresource).** Server-side apply keeps a record per operation, so a field a manager merge-patched survives its own apply's omission. Static ownership does not: the census found no share that writes one subresource both ways (the ui and the Series' monitored flag patch, every other share applies), and the store refuses nothing for it.
  - **An applied empty object, list or map is no field.** A container that an apply's omissions leave holding nothing (or only empty lists and maps) goes.
  - **A merge patch follows RFC 7386:** a patched object stands, even emptied by its nulls, and defaults then fill it.
  - **A write of the value that stands moves no ownership,** except an apply's, which joins the holders.
  - **Defaults:** an apply owns what it sent, and its defaults are no one's. A merge patch or an update owns the shared fields its defaults bring in when they change the value, and leaves the holders as they were when a default restores the value that stood (`ownership.TakeDefaulted`).
- **A delete is outside the table:** any writer may delete an object, and finalizers protect it (the architect, 2026-12-01).
- **Annotations are declared key by key**, never `[*]`, so a writer of an undeclared key shows during observe mode (the architect, 2026-12-01). Labels stay `[*]` for the ui: a person's labels are free-form.
- **Ownership is judged on the paths a writer sent, before defaults.** Defaults then apply to the composed object.
  - Today's `Apply` already merges before defaulting.
  - It matters because `spec.original` has `default: true` and is shared: a defaulted incoming apply would write `true` over a swap.
- **One declaring function per `(manager, kind, subresource)`,** as `SetDeclarer` and `WorkerFields` do today, held by a guard test. Two call sites sending parts of one share would still clear each other.
- **People and tools.**
  - A person's intent annotation, set from the ui or by `hack/transcoderetry`, is written as `clustarr-ui`.
  - A repair is a merge patch under the owning manager's name.
  - The ADR-0025 kill-staging tools write the same way, before Deploy 1's counting starts.
  - The hand-repair recipes in the records are updated to match.

**A guard test holds the table:**
- disjoint per kind and subresource, shared columns excepted;
- complete: every column has an owner;
- in agreement with `fieldmanager.go`.

### 3.3 Refusal

A write outside its share fails whole:
- It returns `ErrNotOwner{Manager, Kind, Subresource, Path}` from `PatchStatus` and the client.
- It is counted in `clustarr_library_ownership_refusals_total{kind,manager,subresource}`.
- The pass fails and backs off.
- Nothing is partly written.

### 3.4 Observe first: violations, divergences, coverage

The table ships first, in **today's** store, with `ownership.Compose(live, write, share) (*unstructured.Unstructured, error)`. Compose computes the static rules' result for a write on unstructured objects; step 2 uses it before `rows.Encode`.

Beside every write, today's store records:
- **violations:** writes that would be refused, in `clustarr_library_ownership_violations_total{kind,manager,subresource}`;
- **divergences:** the composed object differs from what server-side apply produced, or the holder sets static ownership would keep after the write differ from the ones server-side apply recorded (`holders(<path>)`), in `clustarr_library_ownership_divergences_total{kind,manager,subresource}`, with a log line naming the path (never a value). The holder comparison proves the shared paths' rule write by write: observe mode reads the holders before each write from server-side apply's records, so a wrong join or take shows only there;
- **coverage:** writes checked per share, in `clustarr_library_ownership_checked_total{kind,manager,subresource}`.

It refuses nothing, and changes nothing that is written.

**The exit, before the cutover: waived by the owner** (2026-12-01: "Skip watching talos for a week - move on to step 2", then "We should also skip the 'observe week' for step 2"). Nothing waits on observation. The proof of the static rules before the cutover is the tests of §3.5, step 1's sequences, and the conversion's checks (§5.4). The observer rides main's next roll as information only, and goes at the cutover.

### 3.5 Proved equivalent once

Until the cutover, the differential suites keep running against a real apiserver. They include `main.go`'s sequences: swap, re-point, graft start and graft end.
- On any sequence of legal writes, the static rules must produce the apiserver's object.
- An illegal write must be refused.

After the cutover they become tests of our own semantics.

Two rules are kept only for equivalence with the deployed store (server-side apply), because callers may lean on what it does:
- an applied null is judged with its nulls (`decodeApplied`): one the schema does not take is Invalid;
- a release that leaves nothing held under its root nulls the root (`emptiedRoot`), which the schema refuses. An empty granular list holds nothing up; an empty atomic list does.

One difference is deliberate: an applied empty map is no field to static ownership, so native accepts the write, where server-side apply makes it null and refuses it. Nothing depends on a write that fails today.

After the JSON storage is deleted (N14), each of the three and this difference are reviewed together: dropped or kept on purpose, not by inertia.

`ApplySemanticsVersion` is raised and `library.applied` dropped at the cutover. Whether `ApplyMemo` still pays for itself is measured afterwards (§8), because an unchanged apply is now a diff of rows in Go.

## 4. The `library_v1` contract

`library_v1` holds views and nothing else. Each view names its columns, never `*`. A change a reader would notice is a `library_v2`, served beside v1 until no reader is left on v1. A column a v1 view reads is never dropped without that.

**The views:**
- **`library_v1.mediafile`:**
  - Identity: `namespace`, `name`, `uid`, `version`, `created_at`.
  - Spec: `path`, `media_kind`, `media_name`, `size_bytes`, `mod_time`, `edition`, `probe_hash`.
  - mediaInfo: a `media_info` presence boolean, then `container`, `video_codec`, `video_profile`, `pixel_format`, `video_bit_depth`, `width`, `height`, `fps_milli`, `video_bitrate_kbps`, `runtime_millis`, `hdr`.
  - Markers: a `markers` presence boolean, `markers_result`, `markers_analysis_result`.
- **The child views,** keyed `(uid, ord)`:
  - `mediafile_key (key)`;
  - `mediafile_audio (index, codec, profile, language, title, channels, channel_layout, bitrate_kbps, is_default, commentary)`;
  - `mediafile_subtitle (index, codec, language, title, forced, hearing_impaired, bitmap)`;
  - `mediafile_segment (kind, start_ms, end_ms, source, confidence)`;
  - `mediafile_sidecar (name, language, forced, hi)`.
- **`library_v1.episode`:** `namespace`, `name`, `uid`, `version`, `created_at`, `series_ref`, `season_number`, `episode_number`, `plex_id`, `title`, `overview`, `air_date`.
- **`library_v1.mediafile_gone` and `library_v1.episode_gone`:** the same columns plus `deleted_seq`, for soft-deleted rows still in the window. The child views answer a gone file's `uid` too.
- **The feed:**
  - `library_v1.head (kind, seq, floor)`;
  - `library_v1.change (kind, seq, namespace, name, uid, op)`;
  - the `library` NOTIFY channel, carrying the kind.

**What the contract promises:**
- Changes commit in `seq` order.
- A row's `version` is its last change's `seq`.
- A reader below `floor` re-lists.
- Each column holds the API object's value at its path. Absent is NULL; an absent list has no rows.
- A delete's last state stays readable in `*_gone`, children included, while its change row is in the window.

**`ContractRole`** (`--library-contract-role`):
- `USAGE` on `library_v1` and `SELECT` on its views, nothing in `library`.
- `CONNECTION LIMIT` 4.
- `statement_timeout` 60 s.
- `idle_in_transaction_session_timeout` 120 s: a held repeatable-read snapshot holds back vacuum for the whole database.
- `default_transaction_read_only`.

**Tests:**
- `TestTheViewsAreTheContractClusterPlexReads` copies cluster-plex's statements and checks every column's name and type.
- `TestEveryViewValueIsTheObjects` covers capped and sparse objects, a gone row, and a re-create in the window.
- `TestTheContractRoleSeesOnlyTheViews`.
- The view definitions live in `pkg/library/contract/v1.sql`. cluster-plex's tests read that file from the sibling checkout.

**cluster-plex** (`pkg/clustarrlib`, same cutover):
- **List:** `head`, then `mediafile` and its child views, in one repeatable-read snapshot.
- **Feed:** `change` joined by `uid` to the live views for A and M, and to `*_gone` for D. Its window and compaction stay as today.
- **Decoding:** rows decode straight into `clustarrobj.Object`. `Probe`, `Markers` and `Sidecars` become typed. `Of(unstructured)` stays for Movie and Series, which come from the apiserver.
- **Removed:** the apiserver fallback for MediaFile and Episode.
- **The seed key** is computed in Go from the v1 values, in a tagged canonical form: `v2:` plus SHA-256 of a fixed-order encoding, not `json.Marshal` of a struct. A golden test pins it.
- **At the cutover, an exact bridge** (the architect's refinement of the owner's options) runs for each Plex row:
  - It computes the old-form key from `library_json` with today's code.
  - Where that equals the stored `cp:seedKey`, it writes the new-form key.
  - Otherwise it leaves the row, for Reconcile to seed.
  - The old keys are saved to a file. A rollback of cluster-plex costs a full re-seed.

## 5. The cutover (cold, in place, by script)

### 5.1 The fence

1. Announce it and choose a quiet hour (the ADR-0025 outage ruling).
2. Scale the manager, the ui, every agent and cluster-plex to 0. That includes the ui, which writes spec, and the agents, which re-list.
3. `REVOKE CONNECT` on the database from the library roles, and `pg_terminate_backend` their sessions. Without this, an old pod could commit into the old tables after the conversion has read them, and the write would be lost silently.

### 5.2 A copy proven restorable

1. `pg_dump -n library -Fc` to the NAS. `clustarr-postgres` has no backup.
2. Restore it into a scratch database and compare the counts.
3. Check that the volume has room for two copies of the library plus WAL until §5.6.

### 5.3 Convert (`hack/libraryconvert`, an in-cluster Job)

1. `ALTER SCHEMA library RENAME TO library_json`.
2. Move `progress`, `cursor` and `owed` into a new, empty `library` schema with `ALTER TABLE ... SET SCHEMA`, **before** `migrate` runs, so `migrate` finds them. Drop `applied`. Rewrite `progress.refs` to `text[]`.
3. Run the new release's `migrate`, which creates the layout and `library_v1`.
4. Convert each kind in one transaction:
   - Decode each `library_json` row.
   - `rows.Encode` it, keeping uid, version, generation, timestamps, finalizers, owner references, labels and annotations. Nothing is defaulted, validated or merged.
   - Ownership records are not carried over: their content is now the table.
   - Copy `head.seq`, and set `floor = seq`. Every reader re-lists; cluster-plex's informer does on `ResourceExpired`, and the manager's first start reads `cursor_lost` and is not counted.
5. Create v1's JSON-bodied views temporarily in `library_json`, for the checks.
6. `ANALYZE` the new tables.

### 5.4 Checks

Every check must hold before anything starts:
- Each object read back through `rows.Decode` equals its `library_json` original. Canonicalised dates are counted, and expected to be 0.
- The typed reader equals `json.Unmarshal` of the original.
- Every length column equals its child count. uid and version per row, `head.seq` and the counts match.
- The `library_v1` views give the same values, row for row, over `library_json` (the temporary views) and over the new tables.
- cluster-plex's seed-key bridge (§4) has run, and its counts are logged.

### 5.5 Start

1. Restore `CONNECT`.
2. Start the manager, then the ui and the agents, then cluster-plex on `ContractRole`.
3. If the read role's password was ever in cluster-plex's Secret, rotate it.
4. Watch the first start: count the rows it writes. Anything beyond what the census predicts is a finding.

### 5.6 Rollback and cleanup

**Rollback:**
- Until the manager's first start: drop the new `library`, rename `library_json` back, and run the old images and the saved seed keys.
- **The manager's first start is the point of no return.** After it, the way back is the dump, losing what was written since.

**Cleanup:** `library_json` is dropped by a later runbook step, after a day of normal running.

### 5.6b Ownership and keys at the conversion

- **Owner of the schema.** The Job creates the new `library`, and everything in it, owned by the manager's role. The views' owner rights and the trigger's `SECURITY DEFINER` depend on that.
- **Who connects during the fence.** The checks and the seed bridge run as the conversion's own role, the only one with `CONNECT`.
- **Keys without an owner.** Every label, annotation and finalizer key in the data must have a declared owner. The script lists each one without, such as `kubectl-annotate`'s 1,671 values, and removes them.
- **The shared columns' holder sets** are seeded from each object's ownership records (§3.2).
- **`ContractRole`'s connection limit.** cluster-plex's pool maximum is set below `ContractRole`'s `CONNECTION LIMIT`, counting the LISTEN connection and a roll's two leaders.

### 5.7 Rehearsal

First on kind:
- with a dump of talos's library and both repositories' new images;
- cluster-plex against a scratch Plex database, never the pinned production identity.

It times the window, runs e2e, and counts what the first start writes. It also rehearses the rollback: rename back, start the old images, restore the seed keys. The rollback is the only safety if a check fails in the window.

## 6. Writes, in order

Unchanged:
- `decode`'s pruning, null removal and defaulting;
- `prepare`'s protected metadata;
- the validators and the Go-coded rules;
- `FOR UPDATE` and the version compare.

Gone:
- the structured-merge-diff merge;
- the type converter;
- `managedFields`;
- `CopyIn`;
- `hack/librarycopy`.

**An apply** computes the manager's share from the table (§3.2), applies the class rules, then runs `rows.Encode`.

**`mutate`** diffs the new rows against the live rows it read under the lock, and writes only what changed:
- the changed parent columns;
- each changed list's child rows, replaced;
- a parent touched (`SET version = version`) when only its children changed.

Writes run at READ COMMITTED, under the parent row's lock.

## 7. Evolution

**`migrate` only adds:** tables, columns, indexes, view bodies. It runs under `lock_timeout` 5 s, retried. `ADD COLUMN` and `CREATE OR REPLACE VIEW` take an exclusive lock, and queued behind a long reader they would queue every other reader behind them.

**Every binary that links `pkg/library` checks at start** that each table and column its layout reads exists, with its type. It refuses to start otherwise. A pod left on an old image after a destructive change fails loudly instead of misreading.

**A destructive change** (a drop, a rename, a type change) ships as that deploy's script, with every library-reading pod rolled together. A guard test makes a store built from the previous schema write over the new tables, and the new columns must survive. That covers a writer left on an old image through a roll.

## 8. The order of work

| Step | What | Lands |
|---|---|---|
| 0 | The census (§3.1) | done |
| 1 | The ownership table, its guards, and the observe-mode checker in today's store (§3.4) | built and tested; rides main's next roll as information, no week (owner, 2026-12-01) |
| 2 | The layout generator, the codec, the typed reader, reads, writes with static ownership, the feed, soft deletes, grants, `migrate`'s checks, `library_v1`, cluster-plex's reader, the conversion script and checks, and the tests | built together, held behind the cutover |
| 3 | The rehearsal on kind (§5.7) | kind |
| 4 | The cutover (§5) | talos, cold |
| 5 | The ADR-0025 batch, re-cut | as the batch plans |

**What the re-cut batch (step 5) contains:**
- **A1 to A3** stand.
- **B1** becomes column reads.
- **B2 and B3** keep only the truly computed extractors. The plain ones (`spec.seriesRef`, `spec.artistRef`, `spec.comicRef`, `spec.authorRef`, `spec.qualityProfileRef`, `spec.bookRef`, `spec.importedFrom.downloadRef`, `metadata.uid`, `spec.mediaRef.kind`) become column indexes.
- **Wave 5's byte cache and `ApplyMemo`** are each decided by a rule fixed before measuring: Get p99, allocations per pass, and settled heap, against ADR-0025's targets.
- **C and D** are unchanged.
- **Deploy 1's three counting starts** begin after the cutover.

**Not in this design:** a read service. The triggers are a reader outside the module that views cannot serve, or a rule that no database credential leaves the control plane. Either leads to a separate read service over NATS, never to the manager.

## 9. For the owner

1. **The shared fields (§3.2):** with holder sets, keeping them shared carries no risk, so this is a product question only. The default is to keep them shared, as they are today.
2. **The cutover window:** to be timed by the rehearsal. The first estimate is 20 to 30 minutes with the checks.
