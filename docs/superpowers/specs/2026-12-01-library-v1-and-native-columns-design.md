# The library's storage goes private: the `library_v1` contract, then native columns

**Status:** Draft, 2026-12-01, for the architect's review. This is ADR-0026's design.

**Owner's direction (2026-12-01):**
- "Can we implement the sql schema changes first and design everything around that? When we re-design the schema, can we move all json based postgresql to native postgresql columns?"
- Then, of the read path: "Views contract first", the architect's recommendation against the manager serving reads over gRPC.

**Supersedes:** ADR-0024's "the tables are a contract with cluster-plex" and its object-per-row storage. ADR-0024's "a library kind is a row read and written through the manager's seams" stands.

**The order:** Part 1 ships first, over today's JSON storage. Part 2 then changes the storage behind it. The ADR-0025 batch, paused after A1 to A3, is re-cut around Part 2 (§3).

## 0. What the two surveys found (2026-12-01)

**The six library kinds hold no free-form JSON** (from the schemas in `pkg/library/schemas/`):

| Kind | Scalar leaves | Object lists | Scalar lists | Maps |
|---|---|---|---|---|
| MediaFile | 247 | 8 | 8 | 0 |
| Album | 241 | 11 | 10 | 1 |
| Audiobook | 237 | 10 | 12 | 1 |
| Book | 233 | 12 | 9 | 1 |
| Episode | 104 | 3 | 7 | 0 |
| Issue | 86 | 3 | 3 | 1 |

**JSON in the `library` schema today:**
- each kind table's `body`, `status` and `managed` columns;
- `library.change.body`, written only on a delete (the trigger copies `OLD.body ‖ status`);
- `library.progress.refs`.

**Inside clustarr:**
- The manager and the ui link `pkg/library` and `readwrite`. The ui writes spec under column grants that exclude `status`.
- The agents link `pkg/library` read-only, through informers fed by `Store.ListerWatcher`.
- markers and transcode link neither.
- Outside `pkg/library`, only `hack/librarycopy` and `hack/transcoderetry` read `Raw.Body`.

**cluster-plex** reads with direct SQL, from one file (`pkg/clustarrlib/clustarrlib.go`):
- It lists, then follows `library.change` (LISTEN, plus a 15 s poll), for MediaFile and Episode, on its leader only.
- Of those kinds it uses about 30 fields (`pkg/clustarrobj/object.go` `FieldPaths`).
- It persists a seed key per file in Plex's database (`cp:seedKey`, `plexproject/media.go:21`). The key is a SHA-256 of the JSON of `spec.{path,sizeBytes}` and `status.{probeHash,mediaInfo,markers,sidecars}`, so a change of that key re-seeds every file once.
- Its `MetadataHash` is compared only in memory, so its form is free to change.
- For a delete it reads the last state from `change.body`: `spec.path`, `spec.mediaRef.*` and `metadata.uid`.

## Part 1: the `library_v1` contract

### 1.1 What it is

The `library_v1` schema holds views and nothing else. It is the only part of the database a reader outside the module may see. cluster-plex is the only such reader today. It is versioned: a change a reader would notice is a `library_v2`, served beside v1 until no reader is left on v1.

**The views over MediaFile:**
- `library_v1.mediafile`: one row per live MediaFile.
  - Columns:
    - `namespace`, `name`, `uid`, `version`, `created_at`;
    - `path`, `media_kind`, `media_name`, `size_bytes`, `mod_time`, `edition`, `probe_hash`;
    - `media_info`, a boolean: the file has been probed;
    - mediaInfo's scalars: `container`, `video_codec`, `video_profile`, `pixel_format`, `video_bit_depth`, `width`, `height`, `fps_milli`, `video_bitrate_kbps`, `runtime_millis`, `hdr`;
    - markers: `markers`, a boolean (a block exists), plus `markers_result` and `markers_analysis_result`.
  - Types are Postgres-native: `text`, `bigint`, `boolean`, `timestamptz`, `uuid`.
- Child views, keyed by `(uid, ord)`, with `ord` the position in clustarr's list:
  - `library_v1.mediafile_key (uid, ord, key)`;
  - `library_v1.mediafile_audio (uid, ord, index, codec, profile, language, title, channels, channel_layout, bitrate_kbps, is_default, commentary)`;
  - `library_v1.mediafile_subtitle (uid, ord, index, codec, language, title, forced, hearing_impaired, bitmap)`;
  - `library_v1.mediafile_segment (uid, ord, kind, start_ms, end_ms, source, confidence)`;
  - `library_v1.mediafile_sidecar (uid, ord, name, language, forced, hi)`.
- `library_v1.mediafile_gone`: one row per MediaFile deleted within the feed's window, with its last state. The columns are those of `mediafile` plus `deleted_seq`. The child views answer a gone file's `uid` as they answer a live one's.

**The views over Episode:**
- `library_v1.episode`: `namespace`, `name`, `uid`, `version`, `created_at`, `series_ref`, `season_number`, `episode_number`, `plex_id`, `title`, `overview`, `air_date`.
- `library_v1.episode_gone`: the same columns plus `deleted_seq`.

**The feed:**
- `library_v1.head (kind, seq, floor)`.
- `library_v1.change (kind, seq, namespace, name, uid, op)`. `op` is `A`, `M` or `D`. It is today's feed without its body.
- The `library` NOTIFY channel, carrying the kind as its payload, stays part of the contract.

### 1.2 What the contract promises

1. **Commit order.** A kind's changes commit in `seq` order. A row's `version` is the `seq` of its last change. `floor` is the oldest `seq` still in `change`, and a reader below it re-lists.
2. **Values.** Each column holds the value clustarr's API object holds at that path, as its Go type marshals it. An absent value is NULL, and a list or block that is absent has no rows. A guard test (§1.4) holds this for every column against objects written through the store.
3. **Deletes.** A delete's last state stays readable in the `*_gone` views, children included, for as long as its `change` row stays in the window.
4. **Stability.** Part 2, the storage change, leaves every value of every view as it was. The conversion checks this for every row on talos before the store opens (§2.9).

### 1.3 Over today's storage

The views read `body` and `status`:
- `->>` with casts gives the scalars.
- `jsonb_array_elements(...) WITH ORDINALITY` gives the lists.
- The `*_gone` views read `library.change.body` where `op = 'D'`, taking the latest row per object that is no longer live.

They are created by `migrate`, under its advisory lock, in the same transaction as the tables.

**Roles:**
- A new role option, `Options.ContractRole` (`--library-contract-role`), is granted `USAGE` on `library_v1` and `SELECT` on its views, and nothing in `library`.
- The views run with their owner's rights, so the role needs no grant on the tables.
- cluster-plex's Secret moves to that role in Part 1's step 4 (§3).
- `ReadRole` and `UIRole` stay, inside the module.

### 1.4 Tests (clustarr)

- **`TestTheViewsAreTheContractClusterPlexReads`** replaces `TestTheTablesAreTheContractClusterPlexReads`. It copies cluster-plex's v1 statements word for word, runs them on a store, and checks every column's name and type.
- **`TestEveryViewValueIsTheObjects`** writes MediaFiles and Episodes through the store and checks each view column against the typed object's field.
  - The objects are built with `FillToCaps` (A1), plus a sparse variant with every optional field absent.
  - It covers a gone row after a delete, and a re-create under the same name while the gone row is in the window.
- **`TestTheContractRoleSeesOnlyTheViews`**: the role can select every view, and is refused on every `library` table.

### 1.5 cluster-plex

`pkg/clustarrlib` reads `library_v1`:
- **List.** `head`, then `mediafile` and its child views, in one repeatable-read snapshot: one query per view, children selected `WHERE uid = ANY(...)` in pages.
- **Feed.** `change` joined to the live view for `A` and `M`, and to the `_gone` view for `D`. The window and compaction rules stay as today.
- **Decoding.** Rows decode straight into `clustarrobj.Object`, with no unstructured step.
  - `Probe`, `Markers` and `Sidecars` become typed fields, built from the child rows, in place of raw JSON.
  - `Of(*unstructured.Unstructured)` stays for Movie and Series, which are still custom resources read from the apiserver.
- **Hashes.**
  - The seed key is computed in Go from the v1 values: the same inputs as today's `seedKey`, encoded from the typed fields.
  - Its form changes once, at the switch. **The owner chooses between:**
    - **(a)** one re-seed of every file (about 14,600 on talos), announced and run in a quiet hour. The architect accepted this.
    - **(b)** a `--rebaseline-seed-keys` run that rewrites the stored keys without seeding. It is cheap, but a real change made during the switch would wait for the file's next change.
  - The metadata hash moves in memory only, and needs no step.
- **The apiserver fallback** for MediaFile and Episode is removed: they have not been custom resources since 2026-11-26.
- **`pkg/clustarrobj/contract_test.go`** holds `FieldPaths` to the v1 columns (read from clustarr's `pkg/library/contract/v1.sql`, §1.6) instead of the CRD schemas.

The two repositories deploy in order, not together:
1. clustarr adds the views. This is additive; nothing reads them yet.
2. cluster-plex switches to them.
3. The role is narrowed.

**A digest in SQL is not built** (the architect's suggestion). The v1 values are themselves the contract, and the conversion proves every value unchanged (§2.9), which is stronger than a digest. A seed key computed by cluster-plex from those values is therefore stable across any storage change. If the architect still wants it, it is one SQL function over the views.

### 1.6 Where the contract lives

`pkg/library/contract/v1.sql` holds the view definitions over the current storage. `migrate` runs it. Part 2 replaces the file's bodies, never its column lists.

cluster-plex's tests read the file from the sibling checkout, as its contract test reads the schemas today.

## Part 2: native columns

### 2.1 The layout, generated from the structural schema

Each kind's layout is derived from the schema `NewSchema` already loads, so `make manifests` remains the one source. A golden file per kind, `pkg/library/schemas/ddl/<kind>.sql`, makes every layout change visible in review.

**The parent table, `library.<table>`, one row per object:**
- Keys and metadata:
  - `uid uuid PRIMARY KEY`;
  - `namespace`, `name`, `generate_name`;
  - `version bigint`, `generation bigint`;
  - `creation_timestamp`, `deletion_timestamp` and `deletion_grace_period_seconds`;
  - `finalizers text[]`;
  - `deleted_seq bigint`;
  - `UNIQUE (namespace, name) WHERE deleted_seq IS NULL`.
- **A scalar leaf** reached through objects, not through a list or map, is a column. Its name is the path in snake case: `spec.mediaRef.kind` becomes `spec_media_ref_kind`. A name over 63 bytes is cut, and an 8-hex FNV suffix is added, as the selectable indexes' names are today.
  - `string` becomes `text`.
  - `integer` becomes `integer` (`int32`) or `bigint` (`int64`).
  - `boolean` becomes `boolean`.
  - `date-time` becomes `timestamptz`.
  - int-or-string becomes `text`.
  - An enum is `text`, with no `CHECK`: validation stays in Go, and L§6 refuses Go rules repeated in SQL.
- **An optional object** gets a `boolean` presence column named by its path, so `{}` and absent stay apart.
- **A scalar list** is an array column (`text[]`, `bigint[]`, `boolean[]`). NULL is absent, and `'{}'` is an empty list.

**Child tables:**
- **An object list** is a child table, `library.<table>__<path>`, holding `(uid, ord, <its leaves>)`, with `PRIMARY KEY (uid, ord)` and `REFERENCES` the parent `ON DELETE CASCADE`.
  - A list inside a list item is a grandchild keyed `(uid, ord, ord2)`, and so on to the deepest list.
  - The list's length is an `integer` column where the list sits. NULL is absent, 0 is empty. It also tells a read which children to fetch.
- **A map** is a child table `(uid, key, <value leaves>)`.
- **Labels and annotations** are `library.<table>__labels` and `__annotations`, each `(uid, key, value)`. Labels are indexed on `(key, value)`.
- **Owner references** are `__owner_references (uid, ord, api_version, kind, name, owner_uid, controller, block_owner_deletion)`, indexed on `owner_uid`. This replaces the GIN index the collector uses.
- **`__managed`** holds `(uid, ord, manager, operation, api_version, time, subresource, fields_type, fields bytea)`.

**The one opaque value, for the owner to confirm:**
- `FieldsV1` is structured-merge-diff's own encoding of the field set an owner holds. Only server-side apply reads it. No query reads it.
- Made relational, it would be a row per owned path per manager per object. That is roughly 100 to 300 paths, times 2 to 4 managers, times 72,000 objects: tens of millions of rows.
- It is therefore kept as `bytea`, compared as bytes.

`library.progress.refs` becomes `refs text[]`, each element `kind/namespace/name`. `library.change` loses `body`.

### 2.2 One codec

`pkg/library/rows` is the store's one definition of the layout.

**`Encode(sch, *unstructured.Unstructured) (Rows, error)` and `Decode(sch, Rows) (*unstructured.Unstructured, error)`** are exact. Presence, empty against absent, list order and every value round-trip, with one exception: a `date-time` comes back in Go's RFC 3339 form. That is the form every writer in the module sends; a hand-written object with another offset is normalised, which the differential tests record.

**`pkg/library/rows/typed` is generated** by `make generate` from the `api/` types and the layout. It scans rows straight into the Go structs, with no JSON and no unstructured step. It is the hot read path: `GetInto`, `ListInto` and the ListerWatcher's typed decode. It is proven equal to `json.Unmarshal` of the codec's output for every kind, over `FillToCaps` objects and seeded random ones (§2.8).

### 2.3 Writes

Every step up to `split` stays as it is:
- `decode`: prune, `pruneNulls`, `applyDefaults`;
- the structured-merge-diff merge and the ownership records;
- `prepare`;
- the validators and the Go-coded rules.

`split` becomes `rows.Encode`. `mutate` compares the new rows with the live rows it read under `FOR UPDATE`, and writes only what changed:
- the parent's changed columns;
- each changed list's child rows, replaced (delete, then insert, for that `uid` and path);
- a parent row whose only change is in its children is touched (`SET version = version`) so its version moves.

Today the trigger decides that an update is unchanged. In Go, `mutate` already decides it before any statement is sent.

**The `stamp` trigger** stays on the parent table:
- It takes the head row's lock (commit order is version order).
- It sets `version`, writes the `change` row (without a body) and notifies.

**A delete is soft:** `deleted_seq` is set, and the trigger writes op `D`. The row and its children stay until `Trim` raises the feed's floor past `deleted_seq`; then they are deleted, and a purge writes no `change` row.

**A re-create under the same name** gets a new `uid` beside the gone row. The partial unique key allows this.

**Compare-and-swap** stays as it is: `FOR UPDATE`, then the version compared in Go.

### 2.4 Reads

- **Get** is one round trip: a pgx batch of the parent row, plus each child table whose length column says it has rows.
- **List** is the parent query, then one query per child table with rows: `WHERE uid = ANY($1)`, in pages of 1,000. The number of round trips is fixed, whatever the list's size.
- **Field selectors:** every scalar leaf is a column, so a field selector on any scalar path compiles to SQL. `narrow` loses its JSON expressions and its "filter after a decode" case for scalars.
- **Label selectors** become `EXISTS` on `__labels`, for every operator, negations included.
- **The collector** reads `__owner_references`.
- **The watch** (`changes`) joins `change` to the parent for `A` and `M`, and to the soft-deleted row for `D`, then reads the children of the rows it returns.
- **Every read filters** `deleted_seq IS NULL`, except the feed's delete branch and the gone views.

### 2.5 Indexes

- **A selectable field** gets a btree on its column. The expression indexes go.
- **`version`** gets a btree, as today.
- **`owner_uid`** gets a btree.
- **The computed indexes** (`searchInFlight`, `backlog`, `replaceable`, `metadataAsked`, the MediaFile item, probe-hash and profile/phase extractors, `missingfile.marked`, `dlindex`) stay in the leader-maintained `_ix` tables of the batch's D-2. **Every index whose extractor is a plain path becomes a column index instead.** The re-cut batch lists them (§3).

### 2.6 Grants

The grants are generated per column:
- **`UIRole`**: `INSERT`, `UPDATE` and `DELETE` on the parent's metadata and `spec_*` columns and on the metadata and spec child tables. Nothing on a `status_*` column or a status child table.
- **`ReadRole`**: `SELECT` on `library`.
- **`ContractRole`**: `library_v1` only.

`roles_test.go` checks every grant against the layout.

### 2.7 Evolution: expand, then contract

`migrate` compares the generated layout with `information_schema`.

**It adds** what is missing: tables, columns, indexes, and the views' bodies. This is the expand step.

**A column the schema no longer has stays.** It is logged at start and counted in `clustarr_library_orphan_columns`. A runbook drops it one release later: the contract step.

**A column whose type changed refuses the start,** naming the column. A type change needs its own conversion.

**The guard `TestASchemaChangeOnlyExpands`:**
- It compares the generated layout with `pkg/library/schemas/ddl/deployed/<kind>.sql`, the layout of the last deployed release, which the deploy step copies.
- A removed, renamed or retyped column fails it, unless the deployed golden file says the contraction is due.
- It holds the rule that a migration never removes what the previous release reads, so a rolling deploy's old pods read a new schema.

### 2.8 Tests (clustarr)

**New:**
- **The codec round trip, for every kind:** `FillToCaps`, a sparse variant, and seeded random objects, through Encode, Decode, and JSON equality.
- **The typed reader against `json.Unmarshal`**, over the same objects.
- **The golden layout per kind.**
- **`TestASchemaChangeOnlyExpands`.**
- **Migration from a layout with a field missing:** the column is added, and existing rows read the field as absent.
- **A soft delete, a purge at the trim, and a re-create during the window.**
- **One round trip per Get,** counted through the driver's tracer.

**Rewritten:**
- `contract_test.go` (it becomes §1.4's test);
- `roles_test.go`;
- `owners_index_test.go`, which uses the `owner_uid` btree;
- `feed_test.go`'s raw `UPDATE`;
- `selector_test.go`'s `EXPLAIN`s, which use the column btrees.

**Unchanged, and the safety net:**
- the two differential suites against an apiserver: `TestIssueWritesMatchTheAPIServer` and `TestEveryKindsWritesMatchTheAPIServer`;
- `TestSelectorListsMatchTheAPIServer`;
- `wire_envtest_test.go`;
- `feed_test.go`'s other tests;
- the 127 packages that build a store through `test/librarytest`.

**Removed:**
- `CopyIn`;
- `copyin_test.go`;
- `hack/librarycopy`. The ADR-0024 runbook already says it goes.

`hack/transcoderetry` reads typed objects.

### 2.9 The conversion on talos (cold, by runbook)

The ADR-0024 runbook is the model. The tool is `hack/libraryconvert`, run as an in-cluster Job. The `port-forward` used for the November copy died under that copy's connections.

1. Announce it. Stop the manager. Stop cluster-plex's library watcher, by scaling its leader or with a flag.
2. `pg_dump -n library -Fc` to the NAS. `clustarr-postgres` has no backup.
3. `ALTER SCHEMA library RENAME TO library_json`. Run the new release's `migrate` (`libraryconvert --migrate`) to create `library` and `library_v1`.
4. **Convert each kind** in one transaction:
   - Read each `library_json` row and decode its JSON.
   - `rows.Encode` it, keeping uid, version, generation, timestamps and the ownership records as they are. Like `CopyIn`, nothing is defaulted, validated or merged.
   - Insert the rows.
   - Copy `head.seq`, and set `floor = seq`. Every reader's cursor is then expired, and it re-lists.
5. Carry over `progress`, `cursor`, `owed` and `applied` with `ALTER TABLE ... SET SCHEMA library`. Rewrite `progress.refs` to `text[]`.
6. **Verify, with every check required to hold before step 7:**
   - Every object read back through `rows.Decode` equals its `library_json` original, with `date-time` canonicalised.
   - The `library_v1` views give the same values over `library_json`, through a copy of v1's JSON bodies created in that schema for the check, as over `library`, for every row.
   - The counts match.
7. Start the manager, then cluster-plex.
8. Drop `library_json` by a later runbook step, after a day of normal running.

Sizing: talos has 33,814 MediaFiles, 27,693 Episodes, 6,890 Albums and 148 Books. The November copy took 5 minutes for 68,000 rows over the network.

## 3. The order of work, and what it does to the paused batch

| Step | What | Deploys |
|---|---|---|
| 1 | Part 1: `library_v1` over JSON; `ContractRole`; the §1.4 tests | clustarr, additive; it rides the next manager roll |
| 2 | cluster-plex onto `library_v1`, with the owner's choice (a) or (b) | cluster-plex |
| 3 | The contract role into cluster-plex's Secret; the read role off its Secret | Secrets, then a cluster-plex restart |
| 4 | Part 2: layout generator, codec, typed reader, writes, reads, indexes, grants, evolution, the §2.8 tests | clustarr, with the conversion (§2.9) |
| 5 | The ADR-0025 batch, re-cut | as the batch plans |

**The re-cut batch (step 5):**
- **A1 to A3** stand. A1's budget ceilings now bound rows as well as objects.
- **Phase B:** B1, keys without bodies, is the parent table's columns. B2 and B3, the `_ix` tables, keep only the truly computed extractors.
- **Wave 5 (phase E):** reads query the columns, through the typed reader. The "bounded byte cache" is reconsidered once a Get is measured at one round trip. With no JSON to decode, the cache may not pay for itself, and the decision is taken on the measurement.
- **Phases C and D** (the pacer, the start sequence) barely depend on storage and are unchanged.

## 4. For the owner

1. **cluster-plex's seed key at the switch:** (a) one announced re-seed, or (b) a rebaseline run (§1.5).
2. **`FieldsV1` as `bytea`** (§2.1). It is the one value that stays opaque.
3. **The conversion's downtime:** the manager and cluster-plex's watcher stop for the conversion, estimated at 10 to 20 minutes for talos's library. It runs in a quiet hour, as the ADR-0025 outage ruling allows.

## 5. What would change this

**A reader outside the module that views cannot serve** (pushed delivery, filtered subscriptions), **or a rule that no database credential may leave the control plane,** leads to the architect's option (3): a read service over NATS, separate from the manager. Those were the architect's triggers.
