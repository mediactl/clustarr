# ADR-0030: The five item kinds a person declares (Movie, Series, Artist, Author, Comic) are rows in the library store; settings stay custom resources

**Status:** Accepted, 2026-12-03. The owner approved phase 4 of the typed-columns design
("Approve all phases", 2026-12-03; `docs/superpowers/specs/2026-12-03-library-typed-columns-design.md`),
which named this ADR, and accepted the ADR with his answers to its open questions ("Approve,
push to main", 2026-12-03; below). Built on branch `feat/library-typed-columns` (plan tasks 1-18, 21,
22); phases 1-3b of the typed-columns design are pushed to main and **deployed** (talos rev 364,
chart 0.6.30, 2026-12-03 19:41Z); the move of the five kinds themselves is not, and the
talos cutover waits on cluster-plex's push cutover running there and on the owner's word. Amends ADR-0024's last clause ("a kind a person declares stays a custom resource") for
these five kinds and reverses the part of ADR-0025 decision 7 that says "Movie and Series
return to plain informers". Plan: `docs/superpowers/plans/2026-12-03-declared-kinds-into-postgres.md`.

## Context

ADR-0024 (2026-11-26) moved MediaFile, Episode, Album, Book, Audiobook and Issue into the
library store, the kinds a controller creates, and left the kinds a person declares as custom
resources. Its reason was the size of the objects (the six were about 68,000 of 72,000
clustarr objects and 1.55 of 1.7 GiB of each apiserver's heap) and the premise that a
declared object is something a person writes, so `kubectl` and the apiserver's admission are
its natural interface. ADR-0025 (2026-12-02) then removed every informer of a library kind
from the manager, the agents and the ui, and kept informers for Movie and Series.

Three things have changed since:

1. **A person does not declare these kinds, in practice.** The ui creates them through the
   data service (ADR-0028); an import list creates them (`importlist.ApplySeries` and its
   siblings); the scanner creates Artists, Authors and Albums it finds on disk
   (`app/import/manager/scanapply`); the metadata gateway writes their status. No Terraform,
   Helm, kustomize or sample creates a Movie, Series, Artist, Author or Comic (the owner
   says Terraform and Helm create none; in this repo no file under `config/samples`,
   `config/e2e` or `charts/` names one, and the e2e suite plants them through a client; the
   plan's first task re-checks the cluster workspace). What a person declares by hand, and keeps in
   Terraform, is the settings: quality profiles, root folders, delay, transcode and subtitle
   profiles, import lists, indexers, download clients, Plex collections and hub layouts, Live
   TV providers and channels.
2. **The relational design needs both ends of a relationship in one store.** The typed-columns
   design (2026-12-03) gives the library kinds indexed parent columns (an Episode's
   `series_ref`, an Album's `artist_ref`, a MediaFile's `media_ref_kind` and `media_ref_name`)
   and `AFTER UPDATE` event triggers on moved columns. The parent of each of those is one of
   the five. A join "movies whose file failed to transcode" or "series with an episode
   downloading" cannot be written when one side is in etcd, and an event on "this Movie's
   download phase moved" has no trigger to hang off.
3. **The informers that remain are the ones this ADR removes.** ADR-0025's profile on
   2026-12-02 put the manager's live heap at 272 MiB without informers on the library kinds:
   the byte cache 71, informers 44 (Movie, Series and the settings kinds), the artwork index
   35. The data service reads the five from the manager's cache by `layer.Cached`, which
   refuses a store kind, so the ui's library page is the one reader that forces them to stay
   cached. The apiserver still holds them too: ADR-0024 put the declared kinds at a few
   thousand objects and under 0.2 GiB of its heap, and a Movie or Series is a large object
   (about 2,350 Movie and Series status applies went to the apiserver in the burst ADR-0025
   measured).

**What moves, measured on talos (2026-12-03, read only).** `apiserver_resource_objects`
counts: Movie 1,295, Series 758, Artist 387, Author 2, Comic 0 (2,442 objects, against the
72,000 of ADR-0024). One `kubectl get <kind> -A -o json --show-managed-fields` per kind,
decoded and counted compactly: Movie 23.3 MB (average 18 KB, largest 31 KB), Series 15.1 MB
(average 20 KB, largest 186 KB), Artist 3.7 MB (average 9.7 KB), Author 14 KB, Comic nothing:
42.1 MB in all, of which `managedFields` is 14.4 MB (34%: Movie 34%, Series 32%, Artist 44%).
The five hold about 0.04 GiB of serialized data, well under ADR-0024's 0.2 GiB bound. No
manifest in the cluster workspace (`~/src/tfc/cluster`) or in this repo names one of the five
(the workspace's only `catalog.clustarr.io` mention is the settings kinds), so nothing declared
by Terraform or Helm moves. The 2026-12-02 profile does not split its 44 MiB of informers by
kind; by serialized size Movie and Series are nearly all of it (the settings kinds are a few
hundred small objects), which is an inference, not a measurement.

The mechanism for moving a kind exists and has run on talos once (2026-11-26): the kind's Go
type and markers stay, its CRD file becomes its schema, the store makes its table, the
manager's client and mapper serve it, a guard refuses an informer for it, and the copy tool and
a runbook carry the existing objects over.

## Decision

1. **Scope: the five item kinds move.** Movie, Series, Artist, Author and Comic become library
   kinds, in the same store, schema and database as the six, by the same mechanism (design
   `2026-11-26-library-store-design.md` §9): each is added to `LIBRARY_RESOURCES`, its CRD file
   becomes `pkg/library/schemas/<file>`, its table is `library.<kind in lower case>`, its
   validation rules are in `pkg/library/validate.go` (the five CRDs carry only rules that table
   already holds: `self == oldSelf`, and the download one-of), and no informer of it exists
   anywhere (`cacheguard`).
2. **Settings, Live TV, Plex and every other kind stay custom resources.** These are written
   by a person or by Terraform (`kubernetes_manifest` and the cluster workspace apply the
   settings; `kubectl apply` and server-side apply are their interface), they number in the
   hundreds, they are small, and an informer over them is cheap. Moving them would remove
   what Terraform does for them (drift detection, plan, RBAC on who may edit a profile) for
   no memory saved and no join gained. `Search` and `BacklogSearch`, which controllers and the
   ui create, stay too: they are few and short-lived, and nothing joins on them yet. This is a
   line drawn by who writes the kind and how many there are, recorded so a later kind lands on
   one side or the other by the same test.
3. **The ADR-0024 invariants carry over unchanged.** A library kind is a row, read and written
   through the seams a custom resource is. The manager is the only writer of status; the ui
   may create an object and update its spec, labels and annotations (the column grant already
   gives its role `INSERT (namespace, name, body, managed)` and `UPDATE (body, managed)`);
   agents and cluster-plex read with the read-only role. One field manager per section, one
   apply per manager per reconcile. The ownership records are kept, in the row.
4. **Typed columns for the five** (the plan names each path, checked against the CRD): the
   title and sort title, year, monitored, phase, the provider ids, `download_phase`, the
   quality profile, the root folder, and a creation time. A column is stored only where it is
   joined, evented or returned by a page query (the design's rule).
   `download_phase` is evented on Movie, Series and Comic (`download-phase`), as it is on
   Episode and Album.
5. **The order: cluster-plex's push cutover (ADR-0027) first, then this move.** The flip is
   gated on `plex.clustarr.source: push` running on talos. Reasons:
   - cluster-plex's reader of Movie and Series is a dynamic informer
     (`pkg/clustarrwatch/watcher.go`, the `Movies` and `Series` resources) in watch mode; its
     `clustarrlib` table sources are built only for MediaFile and Episode
     (`cmd/manager/leaderwork.go`). After this move a watch on `movies` has no resource to
     list. Whether cluster-plex then reads "nothing" as an empty library and removes Plex's
     rows is not established here; the plan makes cluster-plex prove it cannot (a missing
     resource is an error, not an empty list), but under `push` the question does not arise,
     because it opens no informer and no store.
   - ADR-0027 already ends the contract in which clustarr's tables are read by cluster-plex.
     Table sources for `movie` and `series` would extend that contract by two kinds the day
     before it is removed, and carry cluster-plex's copy of the guid rules for them one
     release longer.
   - The push is built and run against a real Plex on a kind rig. What it lacks is the poster
     inside a running manager against the store and the talos cutover, which both have to
     happen anyway.
   The fallback, if the push cutover slips, is two table sources (`Kind: "Movie", Table:
   "movie"` and the same for Series) and a RBAC trim in cluster-plex: about one task, kept in
   the plan as the labelled alternative.
6. **The cutover is a cold copy by hand, in the shape of 2026-11-26's** (the runbook is its
   own deliverable). The manager, ui, agents and cluster-plex's manager stop; `hack/librarycopy`
   (already generic over the schemas it is given) copies every object of the five kinds as it
   stands, with uid, generation, finalizers, owners, labels, annotations, spec, status and
   ownership records; the counts are checked against `apiserver_resource_objects`; the new
   release starts; and only after it has run and been checked are the five CRDs'
   finalizers stripped and the CRDs deleted. Until that last step the old release can start
   again with nothing lost.
   *Amended 2026-12-03 (the final review).* The deletion is a separate, later step after a
   confidence period (one week, the owner's call), so the old release can start for that long
   with every uid kept. The copy refuses a kind whose table holds rows unless `--replace`,
   removes its outbox rows even when it fails, and writes a row per finished kind to
   `library.copied`; the manager refuses to start while the apiserver serves one of the five
   CRDs and the store has no such row for it (an empty table at that start would have the
   collector and the artwork reaper delete every child and its artwork). The finalizers are
   stripped from every object the apiserver lists, not the store's names. After the CRDs are
   deleted, the way back restores objects under new uids, which the old collector would read
   as owners gone: `hack/librarycopy --reparent` rewrites the children's owner references
   from the dump's uids to the restored ones first. Artwork, keyed by uid in the object store,
   is not remapped and is fetched again.
   *Amended 2026-12-03 (the re-review).* A copy marker says the rows are the apiserver's
   objects under their uids, and the manager cannot check that (the new chart grants it no
   list of the five), so both ways back delete the markers: `--forget-copy` before the
   deletion, and `--reparent --write` after it, which also takes the manager's lease check as
   the copy does. Going forward again is a `--replace` copy. `--replace` first proves the
   source is served and not empty, and deletes only the namespace it copies; a kind that
   reads 0 objects is copied (and marked) only when named in `--expect-empty`.
7. **Rollback differs from ADR-0024's, because these are declared intent.** A library kind's
   state can be re-derived by a rescan; a Movie's `monitored`, quality profile and root
   folder, a Series' monitor mode and its grab history cannot. Before the CRDs are deleted the
   operator writes `kubectl get movies,series,artists,authors,comics -o yaml` to a file kept
   outside the cluster (one list from etcd, accepted once, as the copy's). A rollback is the
   old CRDs, the old release, and `kubectl apply --server-side` of that file: spec and labels
   come back, derived status is rebuilt by the controllers, and what is lost is each item's
   `status.downloads` history and pending grab. No export tool is built and nothing in the
   release carries a migration (owner, 2026-10-07: cold turkey).

## The owner's answers (2026-12-03, "Approve, push to main")

- **Rollback:** a `kubectl get <five> -o yaml` dump kept off-cluster before the CRDs are
  deleted is accepted; no export tool. Restore is `kubectl apply --server-side` after
  re-installing the CRDs. Spec and labels come back; `status.downloads` and pending grabs are
  lost. (The runbook dumps JSON, the same objects, so `jq` can strip the server's fields
  before the restore.)
- **Order:** the flip waits on cluster-plex's push cutover (ADR-0027) running on talos. The
  fallback (two table sources in cluster-plex) stays in the plan.
- **Terraform:** no Terraform or manifest creates the five (task 1 checked `~/src/tfc/cluster`
  too).
- **The write bar:** the owner kept the subtitles activity columns although they put a
  MediaFile write over 100 µs. The bar is raised for MediaFile (about +120-140 µs measured
  under load). Movie and Series writes that move `download_phase` measured +105 and +115 µs
  (the outbox row): accepted on the same reasoning. Their cost is about 25 µs of Postgres CPU a
  second at talos's write rate, against the roughly 6 s per 10 s of manager CPU the activity
  columns remove.

## Alternatives considered

- **Leave them custom resources and fix only the ui's reader.** Make the data service read
  Movie and Series through the store's mirror columns while the CRs stay. Rejected: it keeps
  two writers of one fact and does not give the joins or events, which was the point.
- **Move Movie and Series only** (the two with informers). Rejected: Artist, Author and Comic
  are the parents of Album, Book, Audiobook and Issue, which are already rows; leaving the
  parents in etcd leaves the same split for three of the five relationships, and the mechanism
  costs no less per kind than for all five.
- **Move the settings kinds as well.** Rejected (decision 2).
- **A read-only aggregated API over the store** to keep `kubectl get movies`. Rejected in
  ADR-0024 for the six; the same reasons hold, and the question reopens only on the trigger
  below.
- **cluster-plex table sources first** (decision 5's fallback): the smaller change, and
  independent of the poster's readiness, at the price of extending a contract that is ending.
- **A mirrored custom resource** (a thin Movie CR for `kubectl` kept in step with the row).
  Rejected: it is the apiserver's copy of every object again, and a second writer to keep
  consistent.

## Consequences

- **What it gives.**
  - Joins and typed columns across declared and created kinds, and triggers on a Movie's,
    Series' or Comic's phase and download phase, so notifications hang off "this field
    changed".
  - No informer of Movie or Series in the manager (its start no longer warms them,
    `internal/cli/manager/run.go`), none in the ui, and no apiserver heap for the five. The
    plan measures the manager's heap and the apiserver's before and after (the rehearsal and
    the rollout; none is claimed here).
  - One store for every item: one backup, one feed, one set of tests (the envtest suites that
    plant a Movie already run an embedded Postgres beside envtest).
  - The ui's library page is queried (SQL order and page) and not cached.
- **What it costs.**
  - **`kubectl get movies`, `series`, `artists`, `authors`, `comics`, `mov`, and every recipe
    that annotates or patches one go away** (as `kubectl get mediafiles` did). The ui, the
    data service, `psql` with the read-only role and the manager's `library` subcommand
    replace them. A CLI that lists them is a later change, not part of this one. The
    documented recipes that name these resources (`docs/claude/overview.md`, runbooks,
    memory notes, `docs/claude/ui.md`) are rewritten in the plan.
  - **Kubernetes watch semantics.** A controller's `Watches(&Movie{})` and a raw informer
    become feed sources: no resourceVersion bookmarks, no old object (so a handler comparing
    old and new must become a projection, `libfeed.Projection`), a source's initial list is a
    catch-up from a cursor. Two controllers (`overlayprofile`, `search`) use the builder's
    `Watches` directly and are rewritten; the rollup and remediation watches already pass
    through the loop's one watch per kind and follow the feed once the kind is in
    `libraryKinds`, but each hand-written predicate must be a projector.
  - **Schema validation moves into Go.** Defaulting, pruning, type and range checks come from
    the same apiserver libraries over the same CRD file; the two CEL rules are in the Go rule
    table already. What goes is the apiserver's admission of a hand-written manifest and its
    RBAC on who may create a Movie: that becomes the store roles (the ui's grant) and the
    ui's own authorisation.
  - **Version skew with cluster-plex.** A cluster-plex in watch mode cannot read these kinds
    after the flip; this is why decision 5 gates the flip on push mode.
  - **Garbage collection.** Nothing in the apiserver names the five as an owner (checked: the
    child Searches name their parent Search; a graft Job names its MediaFile), and the plan
    re-checks on talos before the CRDs are deleted, because a Job whose owner the garbage
    collector can look up and finds gone is deleted (the 2026-11-26 lesson). Episode, Album,
    Book and Issue name an owner that is now a row too, so `readwrite.Collector` sweeps within
    one store.
  - **Kubernetes Events** recorded against a Movie or Series (`recorder("series")` and the
    like) still reach the apiserver, whose `kubectl describe` can no longer find the object,
    as already holds for MediaFile.
  - **A bigger first start.** The store lists five more kinds. Measured on the kind rehearsal
    (2026-12-03, plan task 19: 2,445 objects of the five, a new manager on the branch build,
    no CPU limit): the store is migrated 0.03 s after the process starts, the lease is taken
    0.3 s later, the start's reckoning (2,444 keys due) is made 1.0 s after that, and the
    shadow start is over 5 s later (19 s on a second start while the agents came up). The
    five kinds are listed from the store once each (`clustarr_library_list_rows_total`: 7,070
    Artist rows, 4,309 Movie, 2,532 Series after three minutes: the loop's lists, not an
    informer), and the apiserver sees no list of them after the flip. Not measured: the pass
    at 500m (kind gave the manager the whole node).
  - **A wider migration.** Five new tables and 44 typed columns (Movie 10, Series 11, Artist 7,
    Author 7, Comic 9, plus their composite indexes). Measured 2026-12-03 on Postgres 18 with
    synthetic rows of the talos sizes (1,295 Movies of 5.6 KB, 758 Series of 22 KB): the
    migration of the populated tables took 0.5 to 0.6 s, a second start 0.13 s.
  - **A dearer write.** A status write into a Movie or Series costs 82 and 84 µs more backend
    CPU with the columns than without (under the 100 µs bar), and a write that moves the
    download phase 105 and 115 µs, which misses it: about 8 µs per generated column, with the
    outbox row and the index entry on top. In exchange a page of 50 ordered by title reads in
    14 to 15 µs on its composite index, where the JSON expression took 11 to 17 ms; a Get is
    unchanged (9 to 11 µs). Numbers and method: the typed-columns design, "Phase 4". The
    manager's memory and the apiserver's were read on the kind rehearsal (2,445 objects of the
    five, Movie 1,296, Series 759, Artist 387, Author 2, Comic 1; synthetic, so the sizes are
    the rig's, the ratios are what carries): the manager held 80 MB of Go heap and 212 MB
    resident as a custom-resource manager and holds 36 MB and 159 MB (99 MiB working set at
    its peak in the first 100 s) with no informer of the five; the kube-apiserver's
    `go_memstats_heap_alloc_bytes` fell from 0.71-0.77 GB to 0.44-0.52 GB when the five CRDs
    were deleted (its resident size stays at 1.1 GB: Go keeps it). talos's own numbers are the
    first rollout's to read.
- **Operations.** A second one-time cutover on talos: a window with the manager and ui down
  (its length is measured on a kind rig first, not guessed), cluster-plex already in push
  mode, the five CRDs applied by hand removed afterwards, `chart` RBAC and cluster-plex's
  RBAC for `movies` and `series` removed.
- **Records.** CLAUDE.md's first paragraph and its first invariant ("never a new CRD for a
  kind a controller creates") say the five kinds are rows; the spec's section 19 gets a line;
  the index gets refinements under ADR-0024 and ADR-0025.
- ADR-0016, 0019 and 0024's other decisions stand; ADR-0027's push is a precondition, not
  changed.

## Revisit triggers

- `kubectl` access to these five is missed in practice (a person reaches for it for repair
  or inspection weekly): add the read-only aggregated API or a `library get` subcommand.
- A declared kind is found to be written by a person or Terraform after all (a manifest
  appears in cluster-bootstrap): that kind returns to a custom resource, or Terraform is
  taught to post through the data service.
- The feed's cost for a handler that compared old and new by hand (a projection per source)
  shows in the manager's profile.
- cluster-plex's push cutover is abandoned: decision 5's fallback becomes the plan, and
  ADR-0027's end of the table contract is withdrawn for these two kinds.
- A second install exists whose declared kinds must stay Terraform-managed: the line in
  decision 2 is drawn again.
