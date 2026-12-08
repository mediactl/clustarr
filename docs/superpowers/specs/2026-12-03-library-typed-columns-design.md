# Typed columns over the library's JSON: design

**Status:** phases 0-4 built on branch `feat/library-typed-columns` (2026-12-03); phases 1-3b
are pushed to main, phase 4 (the five declared kinds, ADR-0030, Accepted) is on the branch;
nothing is deployed. Owner, 2026-12-03: the bar is raised for MediaFile (the subtitles activity
columns kept at about +120-140 µs under load) and accepted for the Movie and Series writes that
move `download_phase` (+105 and +115 µs): about 25 µs of Postgres CPU a second at talos's write
rate, against the roughly 6 s per 10 s of manager CPU the activity columns remove. Not yet
measured: the manager's heap and first pass, and the apiserver's heap without the five CRDs (the
rehearsal and the first rollout).

## Intent

The owner wants what a relational ("native") schema gives: fields that can be indexed,
related across kinds and watched for changes, so notifications and event-driven
automation can hang off "this field changed" rather than "something in this kind was
written". The previous native layout (2026-12-01, deleted 2026-12-02, clustarr
88c14eb7) gave that, but split every object across tables. A Get re-assembled the
object, one statement per table, and measured 5-10x slower than JSON's single row
(0.5-1.2 ms against 0.1-0.17 ms p50); writes were 10-25% slower.

Owner, 2026-12-03, on this design's proposal: "Your postgresql suggestion actually looks
like a great idea. Begin the implementation". Of native: "I'm still interested in native
mostly due to notifications and event driven automation, but last time we set this up we
took a huge performance hit."

## The approach

**The JSON stays the object. Typed columns are derived from it.**

- Each library table keeps `body`, `status` and `managed` as they are. A Get and a write
  read and write those three columns, as today: the read path is unchanged.
- Beside them, `GENERATED ALWAYS AS (...) STORED` columns extract the fields that are
  queried, related or watched: a phase, a title, a parent's name, a provider id, a size.
  Postgres computes them in the write's own statement. They are never written by
  clustarr, so they cannot drift from the JSON.
  - On Postgres 18 (talos runs 18.6) a generated column is virtual unless declared
    `STORED`, and a virtual one cannot be indexed. These are all `STORED`.
- Plain btree indexes on the columns serve the data service's page queries, its counts
  and its lookups (the stateless ui, `2026-12-03-stateless-ui-design.md`).
- **Relationships** are indexed parent columns (a file's media ref, an episode's series, a
  track's album), so a join is an index lookup.
  - Foreign keys go only where the parent is always written first. A foreign key orders
    writes and can cascade deletes, while today's controllers create in any order and
    delete through finalizers.
- **Events** are `AFTER UPDATE` triggers with `WHEN (OLD.col IS DISTINCT FROM NEW.col)`.
  Such a trigger writes one row to a semantic outbox: kind, name, event, old and new.
  `librelay` publishes those rows to JetStream as `clustarr.library.<kind>.<event>`. A
  write that moves no watched column fires nothing.

## What exists and is kept

- The `stamp` trigger and `library.change`, the feed every follower reads. It drops an
  update that changes nothing and wakes listeners with `pg_notify('library', kind)`.
- `librelay`, which relays the feed to JetStream (`CLUSTARR_LIBRARY`, 6f165429).
- The selectable fields' expression indexes. A typed column replaces such an index
  where it covers the same field.
- The index tables (`_ix`, `_ixv`; the ADR-0025 batch). The leader's Go indexer fills
  them from the feed with the informers' index functions. They are untouched.
- The CRD as the kind's schema (`pkg/library/schemas`). A typed column names a CRD path,
  and the migration refuses a path the CRD lacks.
- The per-kind `.sql` files under `schemas/ddl` were the deleted native layout's. Nothing
  read them; phase 1 removed them.

## Approaches considered

1. **Typed stored columns over the JSON** (chosen): the native layout's indexes,
   relationships and column triggers, with JSON's one-row read.
2. **The native split tables:** the read path that cost 5-10x; deleted by the owner.
3. **Expression indexes only:** the cheapest; already used for selectable fields. They
   have no column to join on by name, no foreign key, and a trigger's `WHEN` must repeat
   the JSON path.
4. **A read model computed in Go** (in the manager, or in a query service): moves the
   whole-library computation the ui does today to another process. The manager's 500m is
   for reconciling (owner, 2026-12-02).

## Constraints

- A library kind is still a row written through the store's seams (`ctrlwire`,
  `readwrite`). Nobody writes a typed column: Postgres computes it.
- A relational schema needs its own ADR (owner, 2026-12-02, when native was deleted).
  This design becomes one when phase 0's numbers hold.
- No storage switch and no conversion: the columns are added to the existing tables by
  the migration (`ALTER TABLE ... ADD COLUMN ... GENERATED ... STORED`). That rewrites
  the table once, so it is timed in phase 0.
- **Acceptance:**
  - a write at p50 no more than 10% slower than JSON-only;
  - a Get unchanged;
  - the migration of the largest table (MediaFile, about 35,600 rows on talos) under a
    minute.

## Phases

0. **Measure** on talos-shaped data, the library tables copied to a local Postgres 18:
   - write and Get latency before and after typed columns on MediaFile and Album;
   - the cost of an event trigger;
   - the `ALTER TABLE` time;
   - one page query (albums by title with their file counts) and one dashboard count
     (files by transcode phase).
1. **Columns for the six library kinds:** a registry in Go of each kind's typed columns
   (CRD path, SQL type, index), DDL from it in `migrate`, and the dead `ddl/` files
   removed. The first columns are the ones the stateless ui's phase-1 queries sort,
   filter and look up by (asked of its author).
2. **Events:** the semantic outbox, its triggers from the registry, and `librelay`
   subjects per event; one consumer to prove it (a notification).
3. **Queries:** `pkg/library`'s `RowQuery` orders, filters and counts on a typed column
   where one exists, which the data service's page calls use.
4. **The declared kinds into Postgres** (Movie, Series, Artist, ...): their own ADR. It
   gives the joins between declared and created kinds, and costs `kubectl get movies` and
   the Kubernetes watches the manager uses for them.

## Phase 0, as measured (2026-12-03)

Postgres 18.7 in Docker on a workstation, with talos's library schema and its MediaFile
(35,651 rows, 174 MB) and Album (6,897 rows, 48 MB) tables, dumped from a replica.
pgbench, 30 s per cell, two repetitions; repetitions of one cell differ by up to about
10% at p50. Full numbers and scripts: the session's scratchpad `typed-phase0/results.md`.

- **Columns tried:**
  - MediaFile, 10 in one ALTER: the transcode, subtitles and graft phases, mediaRef kind
    and name, spec.path, spec.sizeBytes, the video height and codec, the probe hash.
  - Album, 6: title (`status.metadata.title`; spec has none), artistRef, monitored,
    phase, the release date, metadata.refreshedAt.
  - They replace the five MediaFile and one Album selectable-field expression indexes
    they duplicate.
- **Queries, JSON expressions against typed columns:**

  | Query | JSON expressions | Typed columns |
  |---|---|---|
  | Albums by title, page 11 of 60, with file counts | 113 ms | 4.6 ms |
  | Files counted by transcode phase | 293 ms | 16.5 ms |
  | A file by its name's tail, `reverse(spec_path)` with `text_pattern_ops` | 74 ms | 0.05 ms |

- **Writes, durable (`synchronous_commit` on):** 8-15 ms p50, dominated by the fsync and
  varying 2x between repetitions, so a typed-column cost cannot be seen there.
- **Writes, CPU only (`synchronous_commit` off):**
  - A MediaFile write grew from 436 to 513 µs p50 (+18%), an Album write from 420 to
    484 µs (+15%). A write that moves a typed column grew 18-33%.
  - The added cost is about 60-80 µs a write: the columns recomputed (six of MediaFile's
    read `body`) and their indexes kept.
  - The event trigger added little over the columns.
- **Gets:** +6-16% at p50 (10-30 µs), mostly from rows 17% wider (MediaFile 174 to 204
  MB). The path is the widest copy.
- **The migration:** one ALTER per table (MediaFile 9.5-16 s, Album 2-6 s), the indexes
  about 1.5 s; the whole migration 13-26 s.
  - Every ALTER rewrites the table (one column alone took 17 s), so a kind's columns go
    in one ALTER.
- **Expressions:**
  - Every one is a `#>>` read or a cast guarded by `jsonb_typeof`, so an odd value is
    NULL, not an error.
  - A value outside a column's integer range would still fail the write: a column's type
    must hold every value the CRD allows.
  - mediaRef kinds are lowercase in the data (`album`, `episode`).

**Against the acceptance bar:** the Get and the migration pass; the write's +10% p50
fails as written. The relative bar was the wrong test.

- On talos a committed write is bound by its fsync and replication. The added 60-80 µs
  of CPU is under 1% of it.
- At talos's 0.45 library writes a second it is about 30 µs of Postgres CPU a second.

**The bar restated** (proposed to the owner):

- at most 100 µs of added CPU per write;
- a Get within 10% at p50;
- the migration under a minute.

**Columns are stored only for what is joined, watched by an event or returned by a
query.** A field used only to find rows (the path's tail) is an expression index, not a
stored copy that widens every row a Get reads.

## The first columns

These are the fields the stateless ui's queries sort, filter, count and look up by,
named by its author (clustarr-39, 2026-12-03). The ui reads Movie, Series, Artist,
Author and Comic from the manager's cache, so its library page needs few store columns.

- **book:** spec.author (the parent; the Books tab cards only books with none, `IS
  NULL`), spec.monitored, status.phase, status.hasFile, spec.qualityProfileRef,
  status.metadata.title, status.metadata.releaseDate, metadata.creationTimestamp.
- **audiobook:** the same without the author, plus status.metadata.runtimeMinutes.
- **mediafile** (activity, dashboard and Plex lookups): spec.mediaRef.kind and name (and
  keys), the base name of spec.path (a Plex lookup by a file name's tail),
  status.transcode.phase, status.graft.phase, the subtitles-wanted and markers-missing
  facts (exact paths to come), spec.sizeBytes.
- **episode:** spec.seriesRef, the season and episode numbers, status.hasFile,
  status.phase, the air date.
- **album:** spec.artistRef, status.phase, the release date.
- **issue:** spec.comicRef.
- **status.downloads[].phase on episode and album** (the activity and downloads pages).
  A generated column cannot hold a subquery. It can hold
  `jsonb_path_query_array(status, '$.downloads[*].phase')` as jsonb with a GIN index
  (`@>`), or one boolean per page filter through `jsonb_path_exists` (both immutable).
  The alternative is a child table of grabs kept by a trigger, which makes the
  downloads page a plain query. Phase 1 decides between them.

A timestamp stays text (RFC 3339 in UTC sorts as text), because `::timestamptz` is not
immutable and a generated column must be.

## Open

- Which fields per kind beyond the ui's first queries: driven by the pages and by the
  automations the owner wants first.
- The foreign-key policy, per relationship.
- Whether an event carries the whole new object or only the changed columns (the relay
  today sends a reference and the version).

## Phase 1, as measured (2026-12-03)

The real migration (`library.Open` with `Migrate`, the embedded schemas, a throwaway
program) against the phase-0 restore of talos's tables (MediaFile 35,651 rows, Album
6,897), Postgres 18 in Docker (`shared_buffers` 1 GB). **The workstation was loaded
(load average 25-33 from other sessions) during every number below**, so they are
noisier than phase 0's, whose idle-machine baselines were about half as slow.

- **Columns added:** MediaFile 7, Episode 7, Album 5, Book 10, Audiobook 10, Issue 3.
- **The migration:** the whole `Open` took 14.5 s on the restored dump.
  - MediaFile's one ALTER: 11.3 s. Album's: 2.7 s.
  - The empty kinds' ALTERs: under 6 ms each.
  - A second `Open` sent no ALTER.
  - Table sizes: MediaFile 174.2 to 180.1 MB (+3%), Album 47.9 to 49.6 MB. The
    columns are narrower than phase 0's ten, with no path column.
- **Writes, CPU only.** One session, 4,000 `UPDATE`s of distinct rows in a single
  `DO` loop, `synchronous_commit` off, alternating typed and plain four times on the
  same database (the plain state is the same tables with the typed columns dropped,
  which drops their indexes too; the `_sel_` expression indexes the columns replace
  are in neither state):

  | | typed (4 runs, µs/write) | plain (4 runs) | added, medians |
  |---|---|---|---|
  | MediaFile | 643, 512, 537, 523 | 384, 392, 463, 331 | about 140 µs (min to min 180) |
  | Album | 506, 557, 722, 378 | 503, 539, 460, 460 | about 50 µs |

  - **MediaFile misses the 100 µs bar** under this load. Its seven columns make every
    update read `body` and `status` and keep six btrees, four of them over text
    phases that move rarely.
  - Album is inside it, but its runs vary 2x.
  - **To settle it:** repeat on an idle machine; if MediaFile still adds over 100 µs,
    take `subtitles_phase` and `graft_phase` out of the btree set (their selectors are
    rare) before phase 2.
- **pgbench**, 15 s cells, `-c 1`, p50 in µs (two repetitions, A then B; A is before
  the migration, B after): MediaFile Get 204 and 179 against 203 and 184; Album Get
  275 and 187 against 255 and 397. The MediaFile Get is unchanged. The Album Get and
  every pgbench write cell are noise-bound (the same configuration differs by 2x
  between repetitions); the full per-repetition lines are in the session scratchpad's
  `typed-phase0/summary.txt` (labels `P1A`, `P1B`, `*_nosync`).
- **Against the bar:** Get passes (MediaFile; Album undecided under load); the
  migration passes (14.5 s of 60); the write bar passes for Album and is over for
  MediaFile by about 40 µs on a loaded machine.


## Phase 3, as measured (2026-12-03)

Queries read the columns, and the data service's ordered pages have composite
indexes.

**What reads a column** (`pkg/library/rowread.go`; `Mask` stays on the JSON, `CountRows` follows
`planRows`). A path reads the column of the registry whose `Path` it is:

- **Where** compares in the column's type. A boolean column takes `true` and `false`;
  an integer or bigint column takes a value only when it is exactly the text of an
  integer (`05`, `+5`, `5.0`, ` 5` and a number past int64 never equalled a JSON number's
  text, and match nothing now, as then; no value is an error). OrAbsent is `col IS NULL`; on a
  selectable (COALESCEd) column it is `col = '' AND <json read> IS NULL`, which keeps the
  index and tells an absent field from a stored `''`. A value list naming `''` on a
  COALESCEd column reads the JSON.
- **OrderBy**: an integer or bigint column orders by the column (`Numeric`), or by its text
  (not `Numeric`, as the JSON read did); a boolean by the column; a text column by the
  column, `Numeric` keeping the regex `CASE` over it. A COALESCEd (selectable) column orders
  by the JSON read, since `''` would sort first where absent sorted last.
- **Search**: `lower(col)` for a text column.

The results equal the JSON reads for every value the CRD admits. The one difference: a
number or boolean column is NULL for a value of another type (a string in an integer field),
where the JSON text read compared it as text.

**Indexes.** `TypedIndex{Name, Columns}` per kind, composite btrees, all ascending NULLS LAST as
`RowQuery` orders: Album (artist_ref, release_date, namespace, name); Book and Audiobook
(title, namespace, name); Issue (comic_ref, calculated_number_centis, namespace, name);
Episode (series_ref, season_number, episode_number, namespace, name). A descending page is not
served by them (the tie-breakers stay ascending). A column's own btree is not made when a
composite is led by it (`artist_ref`, `series_ref`, `comic_ref`): the composite serves the
equality (`Schema.ColumnIndexName`), and the selector test holds it to that. Each typed index carries the hash of its
definition in `COMMENT ON INDEX`; the migration drops an index named `<table>_t_*` the registry
no longer names, and drops and makes again one whose definition changed (phase 1's fingerprint
covered columns only). An index made before the comment is made again once.

**Write bar, re-measured.** Postgres 18.7 in Docker (`shared_buffers` 1 GB), talos's restored
tables (MediaFile 35,651 rows, Album 6,897), the real migration with phase 3's indexes
(21.7 s for the first `Open`; a second took 0.1 s). Two databases from one restore
(`CREATE DATABASE ... TEMPLATE`), the plain one without the `_sel_` indexes the typed one
replaces, 4,000 `UPDATE`s in a `DO` loop, `synchronous_commit` off, alternated eight times.
**The workstation was not idle** (load average 10 to 12 throughout; it was 7.2 at the start
and never held under 8), so the figure is the backend's own CPU time
(`/proc/<pid>/schedstat`), not wall time, which phase 1 measured and which load inflated:

| CPU, µs/write | typed (8 runs) median / min | plain median / min | added (median / min) |
|---|---|---|---|
| MediaFile | 271 / 260 | 199 / 195 | 72 / 65 |
| Album | 306 / 301 | 281 / 262 | 24 / 39 |

Both are under the 100 µs bar, with phase 3's indexes in place; **no index was removed**
(`subtitles_phase` and `graft_phase` stay: they are selectable fields, and
`TestEverySelectableFieldHasTheIndexItsListUses` holds their selector to the column's index).
The measure ran before the three redundant single-column btrees were dropped (above), so the
typed figures carry three more btrees than the committed registry. Two of the eight pairs (runs 2 and 3) were disturbed by other load and are in the medians.

## Phase 2, as built and as measured (2026-12-03)

**The registry.** `TypedColumn.Event` names a column's event (lowercase kebab-case, unique
within the kind; `setTyped` refuses anything else, so an event is always a subject token).
The initial set:

| Kind | Column: event |
|---|---|
| MediaFile | `transcode_phase`: `transcode-phase`, `subtitles_phase`: `subtitles-phase` |
| Episode | `has_file`: `has-file`, `download_phase`: `download-phase` |
| Album | `download_phase`: `download-phase` |
| Book, Audiobook | `has_file`: `has-file`, `download_phase`: `download-phase` |
| Issue | `download_phase`: `download-phase` |

**The outbox** (`pkg/library/typed_events.go`): `library.event (seq bigserial, kind, namespace,
name, event, old, new, version, at)`, indexed on `(kind, seq)` and `at`. Per kind with an
evented column, `library.events_<table>()` (generated from the registry, `SECURITY DEFINER`
like `stamp`, so a role that may write the table and nothing else still writes the outbox) and
one `AFTER INSERT OR UPDATE` trigger `events`. Per evented column it inserts one row when the
value moved (`IS DISTINCT FROM`; an INSERT with a value is a move from NULL) and calls
`pg_notify('library_event', kind)` once. Old and new are the column as text. A text column behind
a selectable field is `''` when absent (phase 1), so text is compared and carried through
`NULLIF(col, '')`: absence is no value. `stamp` returns NULL for an update that changes nothing,
so a no-op write never reaches the trigger. A DELETE fires no event: the feed's delete covers
it. The function's comment holds the hash of its source; a changed set is a `CREATE OR
REPLACE`, a kind with none has its trigger and function dropped, and a second migration
replaces nothing. `Store.Trim` (the feed's, retention one hour) deletes outbox rows by the same
rule; the outbox has no floor, so an event the trim removed before the relay read it is gone, as
a notice of something that happened while nobody listened.

**The relay** (`pkg/library/librelay/events.go`) reads each evented kind's outbox from a cursor
and publishes `schema.LibraryEvent{Kind, Ref, Event, Old, New, Version}` on
`clustarr.library.<kind>.<event>` under Msg-Id `library/<Kind>/event/<seq>`; the envelope's time
is the row's `at`. **One cursor per kind**, `relay-events/<Kind>` in `library.cursor`, not one
global one: rows of a kind are inserted behind the head row's lock that the BEFORE `stamp`
trigger holds until commit, so within a kind seq order is commit order and a reader past N has
missed nothing below it, whereas a bigserial's allocation order across kinds is not commit order
and a global cursor could step over a row that commits late. A first start begins at the kind's
newest row, as the change relay begins at its head. Lag is
`clustarr_library_feed_lag_seconds{consumer="relay-events"}`; `clustarr_library_events_relayed_total`
counts by kind, event and outcome.

**The notifier** (`app/notify`, wired in `internal/cli/manager/notify.go`): a leader-only durable
`notify-library` on `clustarr.library.*.*` (four tokens: a kind's change subject never matches).
It posts `{kind, namespace, name, event, old, new, version, at}` as JSON to the address in a
Secret, per rule `<kind>/<event>[=<new>]`; 10 s timeout, the answer read through a 64 KiB cap,
no redirect followed, 5 posts/s. 2xx acks; 429 retries after its `Retry-After`; 5xx or no answer
retries on the consumer's backoff (30 s, 1 m, 5 m, 15 m, 1 h, six deliveries, about 80
minutes, then dead-lettered); any other 4xx is discarded (dead-lettered) and logged. The address
is never logged. Delivery is at least once. Flags `--notify-secret`, `--notify-secret-key`
(default `url`) and repeated `--notify-rule`; chart `manager.notifications.{enabled, secretName,
secretKey, rules}`, off unless enabled with a Secret named, the defaults `MediaFile
transcode-phase Failed` and `Episode, Album, Book, Audiobook download-phase Failed`. The manager's
ClusterRole already reads Secrets, so no RBAC changed.

**Measured.** Postgres 18 in Docker (`shared_buffers` 1 GB), talos's restored MediaFile table
(35,651 rows), the real migration with the event triggers (17.6 s for the first `Open`, which
includes phase 1's columns and indexes on the plain restore; a second took 0.1 s). 4,000
`UPDATE`s in a `DO` loop, **one `COMMIT` per write** (so a trigger's `NOTIFY` costs what it does
per transaction), `synchronous_commit` off, backend CPU from `/proc/<pid>/schedstat`, four
variants alternated eight times, in one database with the trigger enabled or disabled. A write
sets `status.transcode.phase` (evented) or `status.transcode.note` (not a column), by one JSON
expression, so the two differ only in whether an evented column moved. Median CPU, µs/write
(min in parentheses): moves none, trigger on 291 (281); moves none, trigger off 282 (274);
moves `transcode_phase`, trigger on 314 (306); moves it, trigger off 285 (271).

| Added CPU per write | median |
|---|---|
| a write that moves none: the trigger's own evaluation | +10 µs |
| a write that moves one evented column: outbox row, index entries, `pg_notify` | +29 µs |

Both are under the 100 µs bar, and the move costs 23 µs more than the write that moves none
with the trigger on. The workstation was loaded throughout (load average 23 to 31).

## Phase 3b, the activity columns (2026-12-03)

The data service's dashboard activity lists (`ActivityService.ListActivity`) read every movie
and episode file for the markers lists, and every file with a subtitles phase for the
subtitles lists, to apply `pkg/data/activity`'s rules in Go (about 6 s of manager CPU per 10 s
poll on talos). Six **derived columns** on MediaFile (`typed_derived.go`) move the rules into
the row. A derived column is a typed column whose value is a rule over several fields, not
one field; it has no JSON path, so its `RowQuery` path is virtual (`derived.<name>`), and
`Schema.DerivedColumns()` lists them apart from `TypedColumns()`.

| Column | `RowQuery` path | Value | Go twin |
|---|---|---|---|
| `probed` (boolean) | `derived.probed` | `status.probeHash <> ''` | `MediaFile.ProbeHash` |
| `markers_state` | `derived.markersState` | `pending`, `found`, `none` or `error` for a movie or episode file with a probe hash; NULL otherwise | `activity.Markers`' list |
| `markers_since` | `derived.markersSince` | creation time while pending, else the later of `fetchedAt` and the analysis' `analyzedAt` | `Markers`' Since |
| `subtitles_list` (new) | `derived.subtitlesList` | `searching`, `failed`, `wanted` or `satisfied`; NULL for a file in none | `activity.Subtitles`' list |
| `subtitles_since` | `derived.subtitlesSince` | by that list: earliest `dispatch.dispatchedAt` of the `searching` items; latest `attempts.latest` (else the creation time); earliest `nextSearchAt`; latest `downloadedAt` | `Subtitles`' Since |
| `transcode_since` | `derived.transcodeSince` | by phase: `startedAt` then `plannedAt` (Running, Swapping); `plannedAt` (Pending, Planned, Queued); `finishedAt` then `plannedAt` (Failed, Skipped); NULL for any other | `activity.Transcode`' Since |

`subtitles_list` is not one the data service asked for: the Failed list takes a Wanted file
with a failed language, so the list cannot be had from `subtitles_phase` alone.

**Times and order.** A time stays text (RFC 3339 UTC, fixed width, so text order is time
order; the min, max and GREATEST compare under `COLLATE "C"`). A *since* column is `''` for a
file that is in the list but has no time, and NULL for a file in no list. `''` sorts before
every time, which is Go's zero time, so `ORDER BY since ASC` is the longest-waiting-first
order and `DESC` the newest-first one, exactly `activity.Order`'s; ties break by namespace and
name.

**The item aggregates.** A generated column holds no subquery and no aggregate, and the
subtitles' times are a min or a max over `status.subtitles.items[]`. They are written as one
SQL helper, `library.items_extreme_<hash>(items, state, path, want_max)`, an IMMUTABLE
function over `jsonb_array_elements`, which a generated column may call. The migration makes
it before the ALTER; its name carries the hash of its body, so a changed body is a changed
expression (the column is added again) and the older function is dropped once nothing calls
it. This keeps the rule in `pkg/library`: no status field, no CRD change, no second writer in
the remediation loop. (The alternative is a `status.subtitles.since` the loop writes in the
same apply as the items; it would need the whole list rule copied into `app/remediation` and
the field backfilled by every MediaFile's next reconcile.)

**Indexes.** Two composites serve the pages and their counts: `mediafile_t_markers_page`
(`markers_state, markers_since, namespace, name`) and `mediafile_t_subtitles_page`
(`subtitles_list, subtitles_since, namespace, name`). An ascending page is read in index order
with no sort; a descending (newest-first) page reads its state's rows and sorts them, since
`RowQuery`'s tie-breakers ascend.

**Tests.** `typed_derived_test.go`: 2,500 MediaFiles built from the API's own types over every
branch of the three rules (kinds, probe hashes, markers with and without a result, segments,
analysis, every subtitles phase and item state, every transcode phase, times from a pool that
ties), written through the store, each column compared with the Go function for the same file
(the seed must reach each list at least 20 times); and 1,500 files read by list and ordered by
the column against `activity.Order`. Falsified by breaking each expression (probed's empty
test, the analysis' error, GREATEST for LEAST, the Wanted-with-failed rule, the transcode
time order, the wanted min as a max, the searching filter, the failed fallback).

**Cost.** The six expressions cost 0.25 to 1 µs each to evaluate, and `subtitles_since` 6 µs
(the helper). Written into a MediaFile that already has the other typed columns, with the two
composites maintained, a whole-row `status` update on the workstation (loaded) took 50 to
70 µs more per row, on a status of 3.8 KB stored as well as one of a few hundred bytes. That is
on top of phase 3's +72 µs: past the 100 µs bar taken together; `subtitles_since` and
`subtitles_list` are about half of it.

## Phases 1-3b, as deployed on talos (2026-12-03)

Pushed to main as 7e08ad909..dd59dc52b (owner: "Approve, push to main"). Deployed by
clustarr-39 in Helm rev 364 (chart 0.6.30, main 16c607af, 19:41:42Z), with the data
service's `ListActivity` moved onto the `derived.*` columns in the same roll.

- **The migration:** "the library store is migrated" in 24.8 s on the manager's first
  start, one transaction for every kind. It met no stall (no open transaction before the
  roll), and the manager logged no error after it.
- **The dashboard and activity pages,** timed through the ui (three runs each):

  | Page | Before | After |
  |---|---|---|
  | `/dashboard/summary` | 7.3, 7.3, 10.0 s | 0.47, 0.62, 0.51 s |
  | `/activity/markers/list` | 4.3, 4.0, 4.3 s | 0.37, 0.12, 0.10 s |
  | `/activity/subtitles/list` | 1.7, 1.1, 1.3 s | 0.48, 0.07, 0.08 s |
  | `/activity/transcodes/list` | (not measured) | 0.25, 0.05, 0.07 s |
  | markers "found", page 3 | (not measured) | 0.31, 0.12, 0.18 s |

- **The tab counts equal SQL over the columns:**
  - markers: found 17,971, none 1,284;
  - subtitles: wanted 629, failed 36, satisfied 3,161;
  - transcodes: failed 97, skipped 81, succeeded 18,058.
- **The write bar,** as the owner settled it: MediaFile's is raised to cover the subtitles
  columns (+120-140 µs measured under load), and Movie and Series writes that move
  `download_phase` (+105, +115 µs, the outbox row) are accepted on the same ground.
  - The cost is about 25 µs of Postgres CPU a second at talos's write rate.
  - It removes several seconds of the manager's CPU per dashboard poll.
- **17,416 MediaFiles hold `transcode_phase = ''`**, by design. A selectable field's
  column is `COALESCE(..., '')`, so the selector keeps the apiserver's meaning (absent
  equals `''`). `RowQuery`'s OrAbsent on it reads the JSON as well.

## Phase 4, the five declared kinds, as built and as measured (2026-12-03)

ADR-0030 moves Movie, Series, Artist, Author and Comic into the store. Their columns
(`pkg/library/typed.go`, each path checked against the kind's CRD file by `NewSchema`):

| Kind | Columns | Evented | Composite indexes |
|---|---|---|---|
| Movie | title, sort_title, year (integer), monitored, phase (partial), has_file, download_phase, quality_profile_ref, root_folder_ref, created | has-file, download-phase | sort_page (sort_title), year_page, added_page (created), each with namespace, name |
| Series | title, sort_title, year, monitored, series_type, phase (partial), download_phase, quality_profile_ref, root_folder_ref, next_airing, created | download-phase | sort_page, year_page, added_page, airing_page (next_airing) |
| Artist | artist_name, sort_name, monitored, quality_profile_ref, root_folder_ref, musicbrainz_id, created | none | sort_page (sort_name) |
| Author | author_name, sort_name, monitored, quality_profile_ref, root_folder_ref, openlibrary_id, created | none | sort_page (sort_name) |
| Comic | title, sort_title, year, monitored, download_phase, quality_profile_ref, root_folder_ref, source_id, created | download-phase | sort_page (sort_title) |

`quality_profile_ref`, `root_folder_ref`, `phase` and `download_phase` carry a plain btree (phase a
partial one); `musicbrainz_id`, `openlibrary_id` and `source_id` are the CRDs' selectable text
fields, so their column's btree serves the selector and the `_sel_` expression index is not made.
`spec.tmdbID` and `spec.tvdbID` are int64 selectable fields: their `_sel_` expression index
stays and no column is added (a column would not serve the selector and would cost a write).
The plan's `imdb_id`, `plex_id`, Series' `tmdb_id` and `first_aired` are not made: no page, join
or event reads them. Artist and Author have no phase, Series and Comic no `has_file`: their CRDs
have neither. A descending page is not served by the composites, as before.

**Write bar.** Postgres 18 in Docker (`shared_buffers` 512 MB, `fsync` off), the real migration,
and synthetic rows built from the API's own types at the measured size: no talos dump of these
kinds exists (they were custom resources), so 1,295 Movies of 5.6 KB (body plus status) and 758
Series of 22 KB (twelve `plexSeasons`) in one database, copied by `CREATE DATABASE ... TEMPLATE`
into a plain twin with the typed columns, the events trigger and the typed indexes dropped (and
the `download_phase` expression index back, as the plain kind had it). 4,000 Movie and 3,750
Series `UPDATE`s of one status field in a `DO` loop, `synchronous_commit` off, alternated eight
times, backend CPU from `/proc/<pid>/schedstat`, on an idle workstation:

| CPU, µs/write | typed median (range) | plain median (range) | added |
|---|---|---|---|
| Movie, a field no column reads | 364 (358-373) | 281 (274-290) | 82 |
| Movie, `downloadPhase` moving | 390 (385-391) | 285 (281-290) | 105 |
| Series, a field no column reads | 844 (829-881) | 759 (757-779) | 84 |
| Series, `downloadPhase` moving | 884 (865-936) | 769 (757-783) | 115 |

**Against the 100 µs bar:** met by a write that moves no evented column (82 and 84), **missed by
one that moves the download phase** (105 and 115): that write also inserts the outbox row and
changes an index entry (the phase's btree, and the partial `phase` index when the phase moves
too). A phase move is a handful of writes per item per download, not the bulk of a reconcile
pass. Cost is about 8 µs per generated column, in line with phase 3's MediaFile (72) and Album
(24), and is per column, not per byte of status: Series' status is four times a Movie's and
costs the same. (A first run on a loaded workstation gave 245 µs for one Series pair; the idle
repeat above is the figure.) Cutting `title` and `created` from each kind would save about
16 µs; they stay because the library page searches by title and orders by when an item was added.

**Get and a page** (SQL only, no decode, 3,885 Movie and 2,274 Series reads): a Get by key is
9-10 µs (Movie) and 10-11 µs (Series), typed and plain alike. A page of 50 ordered by title:
14 µs (Movie) and 15 µs (Series) on the composite, against 11.5 ms and 17 ms ordered by the JSON
expression, which reads every row's status. A page before the move was an in-memory sort of the
informer cache, not measured here.

**Migration.** The five tables, 1,295 Movies and 758 Series populated, three artists-to-comics
tables empty, 0.52-0.57 s from a plain copy including connection and the whole library's checks;
a second start 0.13 s; nothing is rewritten on a second start (the tests hold it).

Not measured here, and left to the rehearsal (plan tasks 19, 20) and the first rollout: the
manager's heap at start and after an hour of load with no informer of the five against the
272 MiB baseline, its first pass at 500m, and the kind apiserver's heap with and without the five
CRDs. Each needs the whole stack running; none can be read from a database.
