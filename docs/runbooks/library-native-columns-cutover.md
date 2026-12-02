# Cold cutover: the library store from JSON documents to native columns

**Status:** written 2026-12-01 (the native-columns plan, N11), not yet run. It is rehearsed on
kind first (N13 step 1), and the talos window waits for the owner's word. Every step that writes
to a cluster needs the owner's explicit OK.

**Why this exists.** The native-columns design (`docs/superpowers/specs/2026-12-01-library-v1-and-native-columns-design.md`)
keeps each library kind as columns and child tables instead of one JSON document, judges writes
by a static ownership table instead of server-side apply's records, and serves cluster-plex a
view contract, `library_v1`. The library on talos is converted once, in place, by
`hack/libraryconvert`, with every process stopped.

**What is kept.** Every object's uid, version, generation, creation time, finalizers, owner
references, labels, annotations, spec and status; the manager's memory (`progress`, `cursor`,
`owed`); each kind's head. **What is not:** the ownership records (`managed`), whose content is
now the table: the shared paths' holder sets are seeded from them. Label, annotation and
finalizer keys no share owns (`kubectl-annotate`'s and the like) are listed and removed.

**Names used below.** Kube context `admin@talos`, namespace `clustarr-system`. Set
`K="kubectl --context admin@talos -n clustarr-system"`. On talos the release is Terraform's.

## Before the day

1. **The images.** clustarr's images from the commit that carries the native storage, with
   `library.storage: native` ready in the values (not applied); cluster-plex's image from the
   commit whose reader takes `CLUSTARR_LIBRARY_CONTRACT=v1`, with that value ready.
2. **The bridge is built from that same cluster-plex commit.** `cmd/seedkeybridge` computes each
   file's old seed key with the reader's own code; a bridge from another commit stamps nothing
   and every file re-seeds.
3. **The roles.** The library's three roles exist (`postgres.cluster.managedRoles`): the ui's,
   the read role, and the contract role cluster-plex will read as, its `connectionLimit` 4.
   cluster-plex's pool in contract mode holds two (a shared LISTEN and one for reads), so a
   roll's two leaders reach the limit and no more.
4. **Room.** The volume holds two copies of the library plus WAL until the cleanup:
   `$K exec clustarr-postgres-1 -c postgres -- psql -U postgres -d clustarr -c "select pg_size_pretty(sum(pg_total_relation_size(c.oid))) from pg_class c join pg_namespace n on n.oid = c.relnamespace where n.nspname = 'library'"`.
5. **Announce it** and choose a quiet hour (the ADR-0025 outage ruling).

## The window

1. **The fence.** Scale the manager, the ui, every agent and cluster-plex's manager to 0, and
   wait for the pods to go. `REVOKE CONNECT ON DATABASE clustarr` from the library roles and
   `pg_terminate_backend` their sessions: an old pod must not commit into the old tables after
   the conversion has read them.
2. **A copy proven restorable.** `pg_dump -n library -Fc` to the NAS; restore it into a scratch
   database and compare each kind's count and `library.head`.
3. **Convert.** Run `hack/libraryconvert` as a Job connected as the superuser, with
   `-ui-role`, `-read-role` and `-contract-role`. It refuses while any other session is
   connected. It renames `library` to `library_json`, moves `progress`, `cursor` and `owed` into
   a new `library` (refs to `text[]`, `applied` dropped), runs the native migration (layout,
   grants, `library_v1`, and the contract role's statement, idle and read-only settings, which
   only the superuser may set), converts each kind in one transaction keeping every uid and
   version, copies each head with its floor at its sequence (every reader lists again), checks
   and runs `ANALYZE`. Keep its JSON report.
4. **The checks.** The Job fails on any problem, before anything starts: an object that reads
   back otherwise (it names the first path), a count, a list's length against its rows, a head.
   In the report, every normalisation class is counted and none is expected that is not
   explained: `CanonicalDates` 0; `DefaultsFilled` the rows older than a default; `NullMetadata`
   the labels a release left null; `OrphanKeys` each key no share owns; `HoldersSeeded`.
5. **The seed-key bridge,** with cluster-plex still at 0 (a live reconcile would race it), as
   the conversion's role against `library_json` and Plex's database: first a dry run, then
   `seedkeybridge -schema library_json -write`. Keep the old-keys file it writes, and log its
   counts (stamped, stale, unknown).
6. **Start.** Restore `CONNECT`. Set both settings in the same apply: clustarr's
   `library.storage: native` and cluster-plex's `CLUSTARR_LIBRARY_CONTRACT=v1` on the contract
   role. Start the manager, then the ui and the agents, then cluster-plex.
7. **Watch the first start.** Count the rows it writes: anything beyond what the census predicts
   is a finding. Then ADR-0025's acceptance lines against set 18b: settled heap, the start's CPU
   and settle time, `mutate` p99 and Get p99.

## Rollback

- **Before the manager's first start:** drop the new `library`, rename `library_json` back to
  `library`, run the old images, and restore cluster-plex's keys with
  `seedkeybridge -restore <old-keys file> -write` (it writes an old key back only where the row
  still holds the v2 key the bridge wrote).
- **After it,** the way back keeps what was written since: `hack/libraryconvert -reverse` puts
  every live object back as JSON at its version, with empty ownership records (server-side apply
  learns them again as each manager applies), and keeps the native schema as `library_native`.
  The point of no return is dropping `library_json`, not the first start.
- **The read role's password is rotated only at the cleanup (N14):** cluster-plex's way back
  reads as it.

## After

- A day of normal running, then the cleanup step (N14): drop `library_json` (and any
  `library_native`), delete the JSON storage from the code, rotate the read role's password if it
  was ever in cluster-plex's Secret, and remove cluster-plex's JSON reader and its apiserver
  fallback.
- A person reads the library through `library_v1` as the contract role, or the tables as the
  read role: `select name, spec_path from library.mediafile where spec_media_ref_name = '<episode>' and deleted_seq is null`.
