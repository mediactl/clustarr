# Cold cutover: the library store from JSON documents to native columns

**Status:** written 2026-12-01 (the native-columns plan, N11), not run: the owner kept talos on the JSON storage (2026-12-01). It is rehearsed on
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

## The rehearsal (kind, from talos's dump)

Restore the dump into the kind rig's `clustarr-postgres` and run the window's steps 1 to 5
against it. Before the talos window, a person reads the conversion report's `OrphanCounts` -- each
key no share owns and how many objects carry it -- and `DeletingUnheld`: every key some code
reads must be declared by the ownership table (the guard holds the code's `Annotation*`
constants to it; on 2026-12-01 it found `catalog.clustarr.io/upgradeable`, a person's, missing),
so anything left there is a key nobody reads. **The rule:** any orphan key with a count above
zero blocks the window, unless it is on the known-junk list (today
`kubectl.kubernetes.io/last-applied-configuration`) or the owner accepts its removal by name. The
guard reads both the code's `Annotation*` constants and every literal it uses as an annotation
key.

## The window

1. **Stop everything.** Scale the manager, the ui, every agent and cluster-plex's manager to 0,
   and wait for the pods to go. The conversion raises the fence itself: it revokes `CONNECT`
   from `PUBLIC` and the library's roles, ends their sessions, and fails if any other session is
   connected at its start or at its end (an old pod must not commit into the old tables after
   the conversion has read them).
2. **A copy proven restorable.** `pg_dump -n library -Fc` to the NAS; restore it into a scratch
   database and compare each kind's count and `library.head`.
3. **Convert.** Run `hack/libraryconvert` as a Job connected as the superuser, with `-owner`
   (the manager's role), `-ui-role`, `-read-role` and `-contract-role`. It raises the fence,
   renames `library` to `library_json`, creates a new `library` owned by the manager's role and
   moves `progress`, `cursor` and `owed` into it (refs to `text[]`; `applied` stays behind), and
   then, acting as the manager's role so everything it makes is that role's, runs the native
   migration (layout, grants, `library_v1`), converts each kind in one transaction keeping every
   uid and version, copies each head with its floor at its sequence (every reader lists again),
   checks (each object also converts into its Go type) and runs `ANALYZE`. As the superuser it
   sets the contract role's statement, idle and read-only settings. Keep its JSON report.
4. **The checks.** The Job fails on any problem, before anything starts: an object that reads
   back otherwise (it names the first path), a count, a list's length against its rows, a head.
   In the report, every normalisation class is counted and none is expected that is not
   explained: `CanonicalDates` 0; `DefaultsFilled` the rows older than a default; `NullMetadata`
   the labels a release left null; `OrphanKeys` each key no share owns; `HoldersSeeded`.
5. **Lower the fence, then hold the readers to each other.** `hack/libraryconvert -unfence`
   gives `CONNECT` back to exactly the roles that held it when the fence went up. Then, before
   any workload starts, `seedkeybridge -verify -schema library_json -contract-dsn <the contract
   role's>` must find no difference between the JSON tables and `library_v1` on any MediaFile or
   Episode (every field cluster-plex reads); reading `library_v1` as the contract role proves its
   grants and its statement, idle and read-only settings (`pg_db_role_setting`) on talos's rows.
6. **The seed-key bridge,** only once `-verify` has passed (the go/no-go comes before the first
   write to Plex's database), with cluster-plex still at 0 (a live reconcile would race it), as
   the conversion's role, from the same cluster-plex commit as the reader: a dry run first, then
   `seedkeybridge -schema library_json -write`. Keep the keys file it writes, and log its counts
   (stamped, stale, unknown).
7. **Start.** Set both settings in the same apply: clustarr's
   `library.storage: native` and cluster-plex's `CLUSTARR_LIBRARY_CONTRACT=v1` on the contract
   role. Start the manager, then the ui and the agents, then cluster-plex.
8. **Watch the first start.** Count the rows it writes: anything beyond what the census predicts
   is a finding. Then ADR-0025's acceptance lines against set 18b: settled heap, the start's CPU
   and settle time, `mutate` p99 and Get p99.

## Rollback

- **Before the manager's first start** (the conversion completed, or failed its checks):
  `hack/libraryconvert -abort` moves the manager's memory back into `library_json` (refs to
  `jsonb`), drops the new `library` and renames `library_json` back, reading no native row. Then
  `-unfence`, leave `library.storage` at `json` and cluster-plex's reader off, and restore its
  keys with `seedkeybridge -restore <old-keys file> -write` if the bridge had run (it writes an
  old key back only where the row still holds the v2 key the bridge wrote).
- **After it,** the way back keeps what was written since: `hack/libraryconvert -reverse -owner …` puts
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
