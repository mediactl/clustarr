# Declared kinds into Postgres: implementation plan

Phase 4 of `docs/superpowers/specs/2026-12-03-library-typed-columns-design.md`, approved by the
owner (2026-12-03, "Approve all phases"). Decision: `docs/adr/0030-declared-item-kinds-are-rows-in-postgres.md`
(Proposed; read it first). Mechanism: `docs/superpowers/specs/2026-11-26-library-store-design.md`
§9 ("as built": how six kinds moved) and `docs/runbooks/library-store-cutover.md` (how talos
was cut over).

**What moves:** Movie, Series, Artist, Author and Comic. **What stays custom resources:**
every settings, Live TV, Plex, Search and BacklogSearch kind.

**The shape of the work.** The six kinds moved in one change. This move does the same, but the
tree stays green at every commit by doing everything that works in both modes first (phase A),
then flipping the five kinds in one commit (phase B1) with nothing left that needs an informer or
the apiserver for them, then the rest of the move (B2-B12), the copy tool and the rehearsals (C),
the records (D) and cluster-plex (E).

## Rules for every task

- **Where:** worktree `~/src/mediactl/clustarr-typed`, branch `feat/library-typed-columns`
  (typed-columns phases 0-3 are committed there; this phase builds on them). Another session
  edits `pkg/library` (typed.go and friends) and the design doc in parallel: read `git log`
  before touching those and rebase on what is there. Tasks marked **[S39]** touch `pkg/data`
  and need clustarr-39 (the stateless ui and data service session): send it the change, agree
  who commits, and never edit under it unannounced.
- **Commits:** by pathspec only (`git add` new files first). No push (the controlling session
  pushes); no stash, no bare commit, no reset. Find commits by subject, not SHA.
- **Never** `go get` or `go mod tidy` from parallel agents.
- **Go files:** GPL header from `hack/boilerplate.go.txt`; gofmt and `go vet` clean
  (`go-format-lint` skill). Never write `''` inside a CEL marker (gofmt mangles it).
- **Tests:**
  - Postgres-backed tests: `make test-pkgs PKGS="./pkg/library/..."`, or
    `CLUSTARR_PG_ASSETS=$(go env GOPATH)/bin/pg-assets CLUSTARR_REQUIRE_TOOLS=1 go test ...` so a
    missing Postgres fails and does not skip.
  - A test's own manager or client on an envtest config is `librarytest.NewManager` and
    `librarytest.NewClient`, never `ctrl.NewManager` or `client.New`.
  - Envtest suites run once, at the end (F1). Per-task runs are the package's own tests.
  - Every new test is falsified: revert the change, watch it fail, say so in the commit body.
  - Inputs come from the real producer, never a fixture shaped like the answer.
- **The bar** (from the typed-columns design): at most 100 µs of added CPU per write, a Get
  within 10% at p50, a migration under a minute. Phase B12 measures it for the five.
- **Never touch** the existing `clustarr-smoke` kind cluster, the shared kubeconfig's
  current-context, or `admin@talos` (the talos cutover is the owner's separate word, task F3).
- **The talos data is the owner's:** never print rows; counts and sizes only.

## The five kinds, as the CRDs name them (verified 2026-12-03 against `api/catalog/v1alpha1`)

| Kind | Table | Provider id (spec) | Status carried | Selectable fields in the CRD today |
|---|---|---|---|---|
| Movie | `library.movie` | `spec.tmdbID` (int64) | phase, downloadPhase, downloads[], hasFile, metadata (title, sortTitle, year, externalIDs) | `.spec.tmdbID`, `.status.downloadPhase` |
| Series | `library.series` | `spec.tvdbID` (int64) | phase, downloadPhase, downloads[], metadata (title, sortTitle, year, externalIDs, plexSeasons) | `.spec.tvdbID`, `.status.downloadPhase` |
| Artist | `library.artist` | `spec.musicBrainzID` | metadata (name, sortName, externalIDs); no phase | `.spec.musicBrainzID` |
| Author | `library.author` | `spec.openLibraryID` | metadata (name, sortName, externalIDs); no phase | `.spec.openLibraryID` |
| Comic | `library.comic` | `spec.sourceID` | downloadPhase, downloads[], metadata (title, sortTitle, year, externalIDs); no phase | `.spec.sourceID`, `.status.downloadPhase` |

All five have `spec.monitored` (a `*bool`), `spec.qualityProfileRef`, `spec.rootFolderRef`.
The CRDs' validation rules are `self == oldSelf` (an immutable field) and the download
one-of, both already in `pkg/library/validate.go`'s table; `checkRules` refuses a schema
naming a rule the table lacks, so a missed one fails at load, not in production.

## Phase 0: what moves, measured

**1. Count and size what moves (talos, read only).**
- Files: none in the repo; the numbers go into ADR-0030's Context and the design's phase-4
  section.
- Change: read each kind's object count from `apiserver_resource_objects{group="catalog.clustarr.io"}`
  (`/metrics`, as the 2026-11-26 run did; never a list of a kind). Size from a decode of the
  five lists, once, taken through a single `kubectl get ... -o json` per kind to a scratchpad file
  (one list from etcd per kind, accepted once), counting bytes and `managedFields` share only.
  Search the cluster workspace (`~/src/tfc/cluster`, read only; do not edit it) and
  cluster-bootstrap for any manifest naming one of the five kinds: ADR-0030 says none exists.
  Split the 2026-12-02 manager profile's "informers 44 MiB" by kind if the profile allows.
- Test: none (a measurement). The numbers are recorded with the date.
- Commit: `docs: ADR-0030's numbers -- what the five kinds hold on talos`

## Phase A: everything that works while the kinds are still custom resources

**2. Every watch predicate on the five is a projector.**
- Files: `app/catalog/controller/episode/reconciler.go` (`seriesMonitoredChanged`, :291, a hand
  `predicate.Funcs`), `app/catalog/controller/{movie,series,artist,author,comic}/reconciler.go`
  (`moviePredicate`, `artistPredicate`, `authorPredicate`, `comicPredicate` and the series'),
  `app/catalog/controller/book/reconciler.go` (`authorPredicate`), the Album and Issue watches
  that use `k8s.GenerationChanged()`, and `pkg/k8s` (`ProjectorOf`).
- Change: a predicate that the loop's feed cannot derive a projection from
  (`feedOf` in `app/remediation/feedwatch.go` returns "has a predicate that is no projector")
  becomes a `k8s` projector over the same fields. `seriesMonitoredChanged` compares monitoring,
  profile and original language: three projections.
- Test: `TestEveryItemWatchOnTheFiveKindsIsAProjector` builds each item kind's `Watches()`
  and asserts `k8s.ProjectorOf(w.Predicates)` is ok for every watch whose `Object` is one of
  the five; plus, for the rewritten predicate, an event-sequence test (old object, new object)
  that gives the same answer through the old `predicate.Funcs` shape and the projector.
  Falsify: leave one hand-written `predicate.Funcs` in, the first test names it.
- Commit: `catalog: the item watches on Movie, Series, Artist, Author and Comic compare by projection`

**3. The two controllers that watch the five through the builder follow the feed for a library kind.**
- Files: `app/catalog/controller/overlayprofile/controller.go:272-273` (`Watches(Movie)`,
  `Watches(Series)` mapped by `mapNamespaceProfiles`), `app/catalog/controller/search/reconciler.go:207-208`
  (`Watches(Series)`, `Watches(Comic)` mapped by `searchesOfContainer`), and the place
  `librarydelete` and `metadatarefresh` already switch on `lib.Schemas().For(gvk)`
  (`app/import/controller/librarydelete/reconciler.go:93`, `app/catalog/controller/metadatarefresh/refresher.go:138`).
- Change: one helper, in the style of those two (`libfeed.Source` over the store and the
  schema when the kind is a library kind, `k8s.KindSource` over the cache when not, an error
  when it is a library kind and there is no store), used for these four watches. The mapping
  functions are unchanged; the predicates are task 2's projectors.
- Test: a table over the helper, run once with Episode as the stand-in library kind (feed) and
  once with a settings kind (informer), asserting a change enqueues the mapped requests in
  both; and the two controllers' existing tests unchanged (Movie is still a custom resource,
  so they exercise the informer branch). The feed branch for Movie itself is proven in B1 by
  the manager-start test. Falsify: make the helper always pick the informer; the Episode case
  fails with `ErrLibraryInformer`.
- Commit: `catalog: overlayprofile and search watch a library kind by its change feed when it is one`

**4. [S39] The data service reads the five by `layer.List`, not `layer.Cached`.**
- Files: `pkg/data/dataserver/library.go:334`, `pkg/data/dataserver/lookup.go:447,478`,
  `pkg/data/dataserver/activity.go:286,534` (every `s.layer.Cached(...)` over a kind of the
  five), `pkg/data/layer.go` (`Cached` refuses a store kind, :564; `InStore`, :740), the
  cards' `cardMemo.of` (it already branches on `layer.InStore`).
- Change: replace each `Cached` visit over Movie, Series, Artist, Author or Comic with
  `layer.List` (with the query's order and limit where the caller pages), so one code path
  serves a custom resource now and a row after B1. A caller that needs the whole kind (the
  library's cards, the activity page's walk) lists it in pages and keeps its own memo by
  resource version, as it does for Episode. Name each change to clustarr-39; it owns `pkg/data`.
- Test: the existing dataserver, lookup, activity and cards tests, run with the five served
  as custom resources (today) and, as soon as B1 lands, as rows: the same fixtures through the
  real producer (`librarytest` store), same outputs. Add one test that a `Cached` on a store
  kind is refused (exists) and that no production caller of `Cached` names one of the five
  (a source scan, `TestNoCachedReadOfTheFiveKinds`). Falsify: put one back.
- Measure here, on a kind rig seeded at talos's size: the library page's p50 before (cache)
  and after (SQL page). The row path has the typed columns of B11 behind it; if p50 regresses
  before B11, record it, do not block.
- Commit: `data: the library's pages read Movie, Series, Artist, Author and Comic with List`

**5a-5e. Convert the envtest suites that plant the five to `librarytest`.** (Five commits, one per
area; the mechanical bulk of the move.) After B1 the five CRDs leave envtest, so every suite
that creates one through an envtest apiserver must already use `librarytest.NewClient` or
`NewManager` (a client that passes a non-library kind through, so it is harmless today).
About 300 test files name the five kinds in a literal; 39 already use `librarytest`; the
envtest ones are the ones to convert (about 27 files named by `envtest`, `testenv` or
`_envtest_test.go`; the rest use the fake client and need nothing). Find the exact set with
`grep -rlE '\.(Movie|Series|Artist|Author|Comic)\{' --include='*_test.go' | xargs grep -lE 'envtest|testenv'`,
minus the ones already on `librarytest`.
- 5a: `pkg/data/**` and `ui/**` and `cmd/ui` (`cmd/ui/start_envtest_test.go`, `pkg/data/layer_test.go`,
  `pkg/data/dataserver/{movie,lookup}_test.go`, `pkg/data/cards/*_test.go`). **[S39]**
- 5b: `app/catalog/**` (controllers, workers, plexlibrary, metadatarefresh, history).
- 5c: `app/remediation/**` (`items_test.go`, `kindwatch_envtest_test.go`, `dubsource_internal_test.go`,
  `graftjob_test.go`, `passreader_test.go`, and the rename, search, naming, imageset, artwork,
  trailers, manager subpackages).
- 5d: `app/import/**` and `app/dispatch/**` (`rebuild_envtest_test.go`, the importlist and
  scanapply suites).
- 5e: `pkg/**` (`pkg/k8s/*envtest*`, `pkg/library/readwrite/collector_envtest_test.go`),
  `test/system`, `test/starttest`, `test/installtest`.
- Change: only the harness line (`ctrl.NewManager` to `librarytest.NewManager`, `client.New` to
  `librarytest.NewClient`, and `librarytest.Use` where a suite builds a store); no assertion
  changes.
- Test: each area's own `go test` passes with Movie still a custom resource. The falsification
  is B1: with the CRDs gone from envtest, a suite not converted fails with "no matches for
  kind", which is how a missed one is found; none may be left after B1.
- Commit subjects: `test: <area>'s envtests plant through the library-aware client` (five times).

## Phase B: the flip and what follows from it

**6. B1: the five become library kinds.**
- Files: `Makefile` (`LIBRARY_RESOURCES`, :55-56, gains `catalog.clustarr.io_movies`,
  `_series`, `_artists`, `_authors`, `_comics`), the generated moves into
  `pkg/library/schemas/`, `config/crd/kustomization.yaml` (drop the five), the
  `+kubebuilder:rbac` markers for the five (so `make manifests` drops their rules from
  `config/rbac/*.yaml`), `app/remediation/watchmux.go` (`libraryKinds`, :89, gains the five;
  `TestTheLoopKnowsTheLibraryKinds` holds it to the schemas), `internal/cli/manager/run.go:300`
  (`WarmInformers(mgr, Movie, Series)` goes; `pkg/k8s/warm.go` stays if another caller exists,
  else it goes), `pkg/library/schema_test.go` and the guards that count the library kinds
  (six becomes eleven), `pkg/library/differential_kinds_test.go` (the five join the
  every-kind differential: the same writes to a real apiserver and to the store must agree).
- Change: only the above. The Go types, markers and field managers are untouched; a CEL rule
  the five carry is already in `validate.go`.
- Test:
  - `pkg/library` differential tests for the five (apply, update, merge patch, JSON patch,
    status, finalizers, defaults, pruning, a null where the schema takes none);
  - `TestEveryRuleAKindsSchemaNamesIsKnown`: loading each of the five succeeds, and a schema
    naming an unknown rule does not load (exists as `checkRules`; extend its table of kinds);
  - the manager-start test (task 12) as the end-to-end proof that nothing asks the cache for
    an informer of the five.
  - Falsify: leave Series out of `LIBRARY_RESOURCES`; the loop's guard test and the
    differential for it fail.
- Fallout: expect the first run to find readers this plan missed (a `cache.List` of a Movie, a
  `MatchingFields`). Fix each in its own follow-up on the branch; do not merge a red tree.
- Commit: `library: Movie, Series, Artist, Author and Comic are rows (ADR-0030) -- their CRDs become their schemas, the loop treats them as library kinds, the manager warms no informer for them`

**7. B2: the loop's sources on the five follow the feed.**
- Files: `app/remediation/itemsources.go:63-64` (S24/Series, S24/Comic: `containerWakes`, with
  its `Replay`), `app/remediation/search/sources.go:93` (S33/Comic, `volumeWakes`, `comicIssues`),
  `app/remediation/naming/sources.go:54,62,77,85,105` (S2'/Movie, S4'/Series, S12/Artist,
  S12/Author, S12/Comic: `MapFiles(via(...))`), `app/remediation/naming/nonvideo_sources.go`
  (:312-348, the artists, authors and comics replays), `app/catalog/controller/mediafile/watch.go:60-61`
  (the naming index of Movie by root folder).
- Change: a source whose handler compares old with new by hand (`containerWakes`,
  `volumeWakes`) is given a `Feed` and `Projections` (the pattern of `wantedFeed` in
  `app/remediation/search/sources.go:166`); a source whose handler is a map under projector
  predicates (the naming ones) needs none (task 2 made the predicates projectors). Each
  `Replay` reads the store, not an informer.
- Test: per source, a feed test in the style of `feedwatch_internal_test.go` and
  `search/feed_internal_test.go`: a change to the field the source watches enqueues the keys
  the informer handler enqueued, a change to another field enqueues none, a delete enqueues the
  parents. Falsify by removing one projection: the matching case fails. A start-replay test in
  `kindwatch_envtest_test.go`: an object that changed while no manager ran is replayed from
  the stored floor.
- Commit: `remediation: the sources on Series, Comic, Movie, Artist and Author follow the library feed`

**8. B3: the rollup watches and the cross-kind watches.**
- Files: `app/catalog/controller/{movie:147,series:191,artist:173,author:173,comic:189}/reconciler.go`
  (each kind's own `rollup.Watch`) and the watches on the five from `book:145`
  (`Author`), `issue:111` (`Comic`), `episode:154` (`Series`) and `album:181` (`Artist`);
  `app/remediation/items.go` (`watch`, :550-565, and `parentsOf`, :821).
- Change: none expected in the watches (they pass through `ws.add` and follow the feed once
  the kind is in `libraryKinds`); the `Map` functions read the object as it stands and the
  `parentsOf` of a delete names the parents from a stub. Where a `Map` reads another object
  through the cache (`mapAuthor`, `mapArtist`, `mapComic`, `mapEpisodeToSeries`), it reads
  through the client (the store) instead.
- Test: one wake test per parent-child pair, five in all (Series-Episode, Artist-Album,
  Author-Book, Author-Audiobook, Comic-Issue): a child's rollup field moving wakes the parent,
  a parent's spec moving wakes the child, a child's delete wakes the parent once its body is
  gone. Falsify by breaking `Map` for one pair.
- Commit: `catalog: the rollup watches between the five and their children run on the feed`

**9. B4: the field indexes on the five.**
- Files: the registrations `idx.IndexField` makes on the five, which become `libindex`
  registrations by the cache wrapper (`libindex.NewCache`, `internal/cli/manager/options.go:490`)
  with no change to the call:
  `app/catalog/controller/movie/reconciler.go:130` (by quality profile),
  `app/catalog/controller/episode/reconciler.go:133` (Series by quality profile),
  `app/catalog/worker/rssmatcher/index.go:100-112` (Movie tmdb id, title-year and title;
  Series tvdb id and title-year; Artist, Author and Comic names and titles),
  `app/catalog/worker/titleindex/titleindex.go:62-63`,
  `app/catalog/controller/plexlibrary/poster.go:67,74` (`PlexIDIndex` on Movie and Series, only
  when the poster is on), `app/catalog/controller/mediafile/watch.go:60-61`
  (`movieByRootFolderIndex`, `seriesByRootFolderIndex`), and `pkg/data/lookup/indexes.go`
  (registered by `app/dataservice/register.go:88`; the five's `PlexID`, `External`, `Title`,
  `Collection` indexes). Agents register theirs in `internal/cli/agent/run.go:194` through the
  agent's own cache.
- Change: check that each registration reaches the `_ix` table through `libindex.Registry`
  (a name registered at two versions panics, so a shared name needs one version); give each a
  version; confirm the agents' cache (`queried`) serves them. A field index that is only a
  lookup by one field becomes a selectable field with an expression index or, where B11 makes
  one, a typed column (the plan's B11 names which).
- Test: a differential per index (about twenty): for a seeded library, the keys the index
  function gives through the informer-shaped path and the rows `_ix` holds after the leader's
  indexer has run agree, and a `List` by `MatchingFields` returns the same objects. Falsify
  by raising one extractor's logic without raising its version: the check in `indexcheck.go`
  (`StoreIndexCheck`) reports the stale rows.
- Commit: `library: the indexes on the five kinds are table indexes -- every registration reaches _ix with a version`

**10. B5: delete, refresh and replay on the five.**
- Files: `app/import/controller/librarydelete/kinds.go:168-311` (the kinds' delete
  semantics: finalizer, what a Movie's or Series' delete removes), `reconciler.go:93`
  (`library.IsKind` branch), `app/catalog/controller/metadatarefresh/refresher.go:138`,
  `app/catalog/history/replay/replay.go:160`, `app/catalog/history/target.go` (resolves an
  object by an unstructured read).
- Change: the `IsKind` branches already serve a library kind; check the five go through them,
  that a Movie or Series row with a finalizer is held until the delete controller removes it
  (`readwrite` honours finalizers), and that `history/target.go` resolves a row by the store
  and not by the apiserver.
- Test: a delete request (the annotation, `libfeed.MarkedFor`) on each of the five rows runs
  the same flow it runs on an Episode row: the row is marked, the controller acts, the
  finalizer clears, the row goes; a refresh request is picked up from the feed and from the
  index after a restart (E3's path); a replay resolves a Movie. Falsify: break the
  `IsKind` branch for one kind.
- Commit: `catalog, import: delete, refresh and replay requests on the five kinds ride their feed`

**11. B6: the collector, across one store.**
- Files: `pkg/library/readwrite` (`Collector`, `owners.go`), `app/catalog/controller/{series:998,comic:769,author:793,artist:803}/reconciler.go`
  (the `SetControllerReference` of each child), `app/import/manager/scanapply/create.go:647`
  (an Album created with an Artist owner reference, by UID).
- Change: none expected: an owner that is now a row is resolved in the same store. Verify the
  collector's rule (delete the object whose owners are all gone) with a UID that survives the
  copy (`librarycopy` keeps `uid`), and that an Episode whose Series was copied keeps its owner
  match.
- Test: delete a Series row; its Episodes are collected after the sweep and not before;
  a child whose owner UID differs from the row's is collected (the stale-owner case); an object
  with one live owner stays. Falsify by changing the collector to compare names, not UIDs.
- Commit: `library: the collector sweeps the children of the five within one store`

**12. B7: the manager starts with no informer of the five, and the records say so.**
- Files: `internal/cli/manager/run.go` (the warm step, the failover comment), a new test
  `internal/cli/manager/noinformer_envtest_test.go`, `cacheguard` (the refusal metric
  `clustarr_library_informer_refusals_total`).
- Change: remove the Movie and Series entries wherever the manager treats them specially (the
  warm step; a comment that "a standby keeps the failover kinds warm"). Anything left that
  asks the guarded cache for one of the five is a bug the guard names at start.
- Test: start a real manager (envtest plus the embedded Postgres, with the five tables),
  create one of each kind, and assert the refusal counter is 0 and the manager reports ready.
  Falsify: re-add one `Watches(&Movie{})`: the manager fails to start with
  `ErrLibraryInformer (Movie)`. This is the test that catches a builder `Watches` the plan
  missed (a grep for `Watches(` is not enough: a helper may call it).
- Commit: `manager: the start holds no informer of Movie, Series, Artist, Author or Comic -- ADR-0025 decision 7 for every item kind`

**13. B8: the ui creates and edits the five as rows.**
- Files: `ui/actions/**` (every create and spec patch of Movie, Series, Artist, Author, Comic;
  `TestUINeverWrites` holds that every write is a spec patch or a create there),
  `pkg/data/layer.go` (`Create`, :621; `Patch`, :668; `Delete`, :707),
  `pkg/library/store.go:433-460` (`grant`: the ui role's `INSERT (namespace, name, body,
  managed)`, `UPDATE (body, managed)`, `DELETE`), `ui/plex` (the provider reads through the data
  service). **[S39]**
- Change: none expected where the actions already go through the data service; where one takes
  a typed client to the apiserver for one of the five, it goes through the layer.
- Test: with a store whose ui role is a real Postgres role (the `roles_test.go` pattern),
  a ui create of each kind inserts a row with no status; a spec patch updates the body; a
  status patch is refused by the column grant; an annotation (the monitor toggle, delete
  request) is written; the ui's role cannot write `status` (the grant is the proof). Falsify:
  widen the grant, the refusal test fails.
- Commit: `ui: creating and editing the five kinds is a row write through the data service, held by the column grant`

**14. B9: the agents read the five with the read-only role.**
- Files: `internal/cli/agent/run.go` (agent wiring and `registerIndexes`),
  `app/import/worker/fileimport/episode_import.go:98` (`getItem(ctx, ns, "series", ...)` and
  its siblings for the other kinds), `app/catalog/worker/**` (`rssmatcher`, `titleindex`,
  metadata), `config/rbac/agent_*_role.yaml` (generated).
- Change: find each agent read of the five (`grep -rE 'Get\(.*(Movie|Series|Artist|Author|Comic)'`
  in `app/*/worker` and `app/*/agent`), confirm it uses the queried client over the read-only
  role; no agent links `pkg/library/readwrite` (`TestAgentsLinkNoReadwrite` exists for the six).
- Test: start the catalog and import agents against a store whose only role is the read-only
  one, plant one of each kind, and run their read paths (an RSS match against a Movie and a
  Series, an import that finds its Series). Falsify: make one read go to the apiserver; it finds
  no CRD.
- Commit: `agents: the catalog and import agents read the five kinds from the store with the read-only role`

**15. B10: chart and RBAC.**
- Files: `charts/clustarr/templates/rbac.yaml` (the `movies`, `series`, `artists`, `authors`,
  `comics` rules and their `/status` and `/finalizers`, at about :144-194 and :349-379),
  `charts/clustarr/values.yaml` (the one mention), `charts/clustarr/README.md`,
  `config/rbac/*.yaml` (regenerated by `make manifests`).
- Change: drop the five from every ClusterRole the manager, agents and ui run under; the chart
  and the generated `config/rbac` agree (the repo's RBAC and placement guards hold that). The
  chart ships no CRD for them (talos applies CRDs by hand); a note in `NOTES.txt` and the
  runbook says to delete them by hand after the copy.
- Test: the chart, RBAC and placement guard tests pass; `helm template` renders no rule naming
  the five; a guard that no identity may `get` or `list` the five from the apiserver
  (`TestNoIdentityReadsTheFiveFromTheApiserver`). Falsify: add one rule back.
- Commit: `chart: no RBAC for the five kinds -- they are rows`

**16. B11: typed columns for the five, and the pages that use them.** **[the session editing `pkg/library`]**
- Files: `pkg/library/typed.go` (`typedColumns`, `typedIndexes`), `pkg/library/selector.go`
  (the CRD's selectable fields become `fieldSQL` over a column where the column covers the
  path), `pkg/library/typed_test.go`, `typed_index_test.go`, `pkg/data/dataserver/library.go`
  (ordered pages; **[S39]**). Read `git log pkg/library` first; this adds entries to maps the
  other session edits.
- Change (column names follow the field; every path is checked against the CRD by `NewSchema`,
  and a name the CRD lacks fails loading, so correct it from the failure):

  | Kind | Columns (name from path, type, index) |
  |---|---|
  | Movie | `title` (`status.metadata.title`, text), `sort_title` (`status.metadata.sortTitle`, text), `year` (`status.metadata.year`, integer), `monitored` (`spec.monitored`, boolean), `phase` (`status.phase`, text, partial), `has_file` (`status.hasFile`, boolean), `download_phase` (`status.downloadPhase`, text, btree, event `download-phase`), `quality_profile_ref`, `root_folder_ref` (text, btree), `tmdb_id` (`spec.tmdbID`, bigint, btree), `imdb_id` (`status.metadata.externalIDs.imdb`), `plex_id` (`status.metadata.externalIDs.plex`), `created` (`metadata.creationTimestamp`, text) |
  | Series | the Movie set with `tvdb_id` (`spec.tvdbID`) in place of `tmdb_id`, plus `series_type` (`spec.seriesType`), `tmdb_id` as text (`status.metadata.externalIDs.tmdb`) and `first_aired` (`status.metadata.firstAired`, text) |
  | Artist | `name` (`status.metadata.name`), `sort_name`, `monitored`, `quality_profile_ref`, `root_folder_ref`, `musicbrainz_id` (`spec.musicBrainzID`), `created` |
  | Author | `name`, `sort_name`, `monitored`, `quality_profile_ref`, `root_folder_ref`, `openlibrary_id` (`spec.openLibraryID`), `created` |
  | Comic | `title`, `sort_title`, `year`, `monitored`, `download_phase` (event `download-phase`), `quality_profile_ref`, `root_folder_ref`, `source_id` (`spec.sourceID`), `created` |

  - A column is stored only where it is joined, evented or returned by a page query; a field
    used only to find rows is an expression index, not a column (the design's rule). Drop any
    row above that no query, join or event uses when it is written (the pages' needs are asked
    of clustarr-39, as for the first six).
  - A selectable field the CRD declares (`spec.tmdbID`, `spec.tvdbID`, `status.downloadPhase`,
    `spec.musicBrainzID`, `spec.openLibraryID`, `spec.sourceID`) reads its column and the
    `<table>_sel_*` expression index goes where a column covers it (as for the six).
  - Composite indexes for the ordered pages: `(sort_title, namespace, name)` for Movie and
    Series, `(sort_name, namespace, name)` for Artist and Author,
    `(sort_title, namespace, name)` for Comic.
  - `year` is `integer` (the CRDs' `int32`); `tmdb_id` and `tvdb_id` are `bigint` (`int64`): a
    column's type must hold every value the CRD allows.
  - `monitored` is a `*bool`: check whether the CRD defaults it, since the store applies
    defaults and an absent value reads as NULL in the column.
- Test:
  - the migration adds each kind's columns in one ALTER and a second start alters nothing;
  - a write's columns follow the JSON; an odd value (a string where a number is expected) is
    NULL, never an error;
  - the selectors' differential tests (SQL against Go `matches`) still pass for the five;
  - EXPLAIN under `enable_seqscan=off` uses the column's index for a selector, an ordered page
    and a count;
  - a join across kinds through the real producer: a Movie, a MediaFile naming it by
    `media_ref_kind = 'movie'` and `media_ref_name`, and an Episode of a Series, then
    "movies whose file's `transcode_phase` is Failed" and "series with an episode in
    `download_phase` Downloading" answered by one SQL statement each;
  - an event: a Movie's `download_phase` moving writes one outbox row and one message on
    `clustarr.library.movie.download-phase`, and a write moving nothing evented writes none.
  - Falsify: drop one registry row, its test fails.
- Commit: `library: typed columns for Movie, Series, Artist, Author and Comic -- titles, year, monitored, phase, provider ids, download phase, profile and root folder, with their pages' indexes`

**17. B12: measure against the bar.**
- Files: the design doc's phase-4 section is the other session's; record in a new
  "as measured" subsection there only after agreeing with it, otherwise in this plan's
  Progress notes. Harness: the phase-0 scratchpad harness and a talos-shaped restore (counts
  from task 1, synthetic bodies of the measured size: never copy the owner's rows).
- Measure: the migration of the five tables; write and Get p50 for Movie and Series against
  JSON only; the library page's p50 (cache before, SQL after); the manager's live heap at
  start and after an hour of load with no informer of the five, against the 272 MiB baseline
  of 2026-12-02; the manager's first pass at 500m; the apiserver heap on the kind rig with
  and without the five CRDs.
- Test: the numbers meet the bar or are recorded as missing it, with the cause.
- Commit: `docs: the five kinds' typed columns and informer-free manager, as measured`

## Phase C: copy, rehearsal, runbook

**18. The copy tool takes the five.**
- Files: `hack/librarycopy/main.go` (it iterates the schemas it is given, so the five arrive
  with B1; the work is its tests and its edge cases), `pkg/library/copyin.go` (`CopyIn`),
  `pkg/library/copyin_test.go`, `test/librarytest` (a helper that installs a library kind's
  CRD file from `pkg/library/schemas` into an envtest apiserver, because the five CRDs no
  longer sit in `config/crd`).
- Change: a test-only helper that installs the five CRDs from the schemas directory;
  `librarycopy` gets a `--kind` list (it has a single `--kind` filter now) so one rehearsal can
  copy only the five; a `--verify` pass (it exists) checks the five decode and would not be
  refused a write.
- Test: in envtest with the five CRDs installed, create each kind through the apiserver with
  server-side apply under two field managers (spec by the ui's manager, status by the
  catalog's), with a finalizer and an owner reference, a large status (`downloads[]`, images)
  and an object using every defaulted field; copy into a `librarytest` store; read each back
  and compare `body`, `status` and `managed` with the apiserver's object (resourceVersion
  aside); then have the manager's field manager apply to it and assert no field the other
  manager owned is released. A second copy writes nothing. Falsify: drop `managedFields` from
  the copy, the apply test fails with a released field; drop `uid`, the collector test (task
  11) fails.
- Commit: `librarycopy: the five kinds, with envtest-proved fidelity of body, status and ownership`

**19. Rehearse the cutover on a kind cluster of its own.**
- The rig. Never the shared kubeconfig and never `clustarr-smoke`:
  ```
  export SCRATCH=<the session scratchpad>/clustarr-typed-rig
  export KUBECONFIG=$SCRATCH/kubeconfig KIND_CLUSTER_NAME=clustarr-typed-rehearsal
  hack/kind.sh up
  ```
  Before and after, `KUBECONFIG=~/.kube/config kubectl config current-context` must print the
  same context. Tear down with `kind delete cluster --name clustarr-typed-rehearsal` under the
  same `KUBECONFIG`, never `--all`. `hack/kind.sh` takes the name from `KIND_CLUSTER_NAME`
  (default `clustarr`) and writes the kube context `kind-<name>`; with `KUBECONFIG` set, kind
  writes only that file.
- Files: none (a rehearsal), plus notes into the runbook (task 21).
- Procedure:
  1. Install the previous release (main's CRDs, images and chart) and seed it at talos's
     counts from task 1 with synthetic Movies, Series (with a very large one), Artists, Authors
     and Comics through the typed client, including one grab history and one pending grab, a
     finalizer, a Series with Episodes already rows, and a graft Job owned by a MediaFile.
  2. Follow the runbook's steps (stop writers, count, dump the YAML, copy, check, start the new
     release, verify, strip finalizers, delete the CRDs). Time each step; record the manager's
     first pass and the window's length.
  3. The rollback: stop the new release, restore the five CRDs, `kubectl apply --server-side`
     the YAML dump, start the old release, check the objects and that the controllers rebuild
     status. Record what is lost (`status.downloads`, `pendingGrab`).
  4. The cluster-plex hazard: run cluster-plex in watch mode against the post-flip cluster and
     record what it does (task 24 makes this a test); run it in push mode and record that it
     does nothing to Plex.
- Test: the rehearsal's counts and checks pass; the timings are recorded.
- Commit: none (notes go in task 21).

**20. The kind e2e (`hack/e2e.sh`) on a fresh cluster of its own.**
- The rig: a second cluster, fresh, never reused from the rehearsal and never `clustarr-smoke`:
  ```
  export KUBECONFIG=$SCRATCH/e2e-kubeconfig KIND_CLUSTER_NAME=clustarr-typed-e2e
  hack/e2e.sh
  ```
  `hack/e2e.sh` reads `KIND_CLUSTER_NAME` and uses the context `kind-<name>`; run it with the
  scratch `KUBECONFIG` so the shared current-context is never switched, and check the default
  config's current-context is unchanged afterwards. `E2E_SKIP_BUILD=1` only on a rerun against
  the same fresh cluster.
- Files: `test/e2e/*` (the suite's `k8sClient` is already `readwrite.NewClient` over the store,
  `test/e2e/main_test.go:160`, so Movies, Series and the rest are planted through the library
  client with no change), `config/e2e/*` if a stub or the seeder names one of the five,
  `hack/e2e.sh` only if its CRD install list names them.
- Change: add one scenario, `TestDeclaredKindsAreRows`: create a Movie through the ui path,
  assert a `library.movie` row with typed columns filled (`tmdb_id`, `title` once the
  metadata gateway has written status), assert `kubectl get crd movies.catalog.clustarr.io`
  does not exist, delete it through the delete annotation, assert the row goes. Run the full
  suite and name every failure with its cause; the bar is "the scenarios that pass on main
  pass here".
- Test: the e2e itself; falsify the new scenario by leaving one CRD installed (the CRD assertion
  fails).
- Commit: `e2e: declared kinds are rows -- the scenario and the suite on a cluster of its own`

**21. The runbook.**
- Files: `docs/runbooks/declared-kinds-cutover.md` (new; model: `library-store-cutover.md`),
  `docs/runbooks/library-store-cutover.md` (a line pointing at it).
- Change, the sections: Before the day (images and chart from the commit; cluster-plex in
  push mode and `CLUSTARR_LIBRARY_DSN` no longer read for Movie and Series; the database's
  free space; announce; a verified etcd snapshot and `pg_dump -n library -Fc`); the cutover
  (stop manager, ui, agents and cluster-plex's manager; count from
  `apiserver_resource_objects{group="catalog.clustarr.io"}`; `kubectl get movies,series,artists,authors,comics -o yaml`
  to a file kept off-cluster; copy from a pod in the cluster (not a port-forward, as in the
  2026-11-26 run) with a static build of `librarycopy`, `--kind` for the five; check counts
  and `library.head`; install the new release; watch; only then strip finalizers by name from
  the store's list and delete the five CRDs by hand); the garbage-collection check (list
  every object in the apiserver whose `ownerReferences` name one of the five and strip those
  references first, the graft-Job lesson); rollback (decision 7 of ADR-0030, with the timings
  from task 19); after (delete the copy's special case, CRD note, the `kubectl` replacements:
  the ui, `psql` with the read-only role, the `library` subcommand); and the as-run table left
  empty for the day.
- Test: the runbook's commands were run in task 19; each is copied from a real run.
- Commit: `runbook: declared kinds from custom resources to the library store`

## Phase D: records

**22. The records say the five are rows.**
- Files: `CLAUDE.md` (the second paragraph, "Custom resources are the interface for what a
  person declares", and the first invariant, which says "never a new CRD for a kind a
  controller creates"; keep the file under 300 lines), `docs/claude/overview.md` (its
  `kubectl get movies,series,mediafiles` paragraph), `docs/claude/invariants.md`,
  `docs/claude/gotchas.md` (the cutover's lessons), `docs/claude/status.md` (what was built),
  `docs/claude/ui.md` and runbooks that name the five resources in a `kubectl` recipe,
  `docs/superpowers/specs/2026-09-18-clustarr-design.md` §19 (a line for ADR-0030, as ADR-0024
  has), the design doc's phase-4 "as built" (the session editing it), and
  `docs/adr/README.md` and ADR-0030's Status line (Accepted, with the owner's words, once
  said).
- Test: `make brand-gate` and the docs link checks; a grep for `kubectl get movies` finds only
  dated records.
- Commit: `docs: Movie, Series, Artist, Author and Comic are rows -- the records, the index and the spec's section 19`

## Phase E: cluster-plex (`~/src/mediactl/cluster-plex`, its own branch)

**23. The gate: push mode runs on talos.**
- Files: none here. cluster-plex's `source: push` (its aea2aa6) and clustarr's poster
  (`app/catalog/controller/plexlibrary`, `--plex-library-url`) are built; ADR-0027's "Not done"
  is the poster in a running manager against the store and the talos cutover.
- Change: finish ADR-0027's remaining steps first (the owner's separate word to deploy):
  `plex.clustarr.source: push` live on talos, the sync run, Plex's rows unchanged.
- Test: ADR-0027's `TestALivePlexTakesTheLibrary` against the kind rig of task 19, and on
  talos the first sync "applied 0 and deleted 0" as on 2026-11-26's watch.
- Marked **needs cluster-plex**; this is the precondition of F3, not a commit here.

**24. cluster-plex: a missing resource is an error, never an empty library.**
- Files: `cluster-plex/pkg/clustarrwatch/watcher.go` (the dynamic informer over `Movies` and
  `Series`, :185-260), and its projector entry (`pkg/plexproject/pushed.go` and `reconcile.go`).
- Change: when the apiserver does not serve the resource, the watcher reports an error and the
  projector projects and deletes nothing (it holds the last state).
- Test: a watcher against an apiserver with no `movies` resource: no deletes reach Plex;
  falsify by treating NotFound as an empty list, the test deletes. This is the guard for the
  one case where push has not yet been switched on.
- Commit (in cluster-plex): `clustarrwatch: a resource the apiserver does not serve is an error, never an empty list`

**25. cluster-plex: remove the dead reads.**
- Files: `cluster-plex/charts/cluster-plex/templates/rbac.yaml:112` (the `movies`, `series`
  rules; with a library secret it lists `"movies", "series"`), `cmd/manager/leaderwork.go:201-218`
  (`clustarrLibrary`, its `MediaFile` and `Episode` sources), the `CLUSTARR_LIBRARY_DSN`
  contract and its read-only role, as ADR-0027 decision 6 says they go once push has run.
- Change: after push is live and the five CRDs are gone, drop the RBAC and the watch mode's
  Movie and Series path.
- Test: cluster-plex's own suite with `source: push` and no RBAC for `movies`.
- Commit (in cluster-plex): `clustarr: push mode reads no Movie or Series -- RBAC and watch path removed`
- **Fallback if task 23 slips** (ADR-0030 decision 5): instead of 24-25, add the two table
  sources (`Kind: "Movie", Table: "movie"` and the Series equivalent, in
  `cmd/manager/leaderwork.go`'s `kinds` map beside MediaFile and Episode, and `clustarrwatch.Movies`
  and `Series` pointed at them), with a test that a Movie row projects the chain the watch
  resolved (`TestADocumentConvertsToTheChainTheWatcherResolves`'s pattern). About one task.

## Phase F: gate and handover

**26. The one full run.**
- `make test` (unit, envtest, native), once, at the end (owner's rule); `make lint`;
  `make brand-gate`; `make manifests generate` leave no diff. Name the known failures with
  their cause.
- Commit: none, or `fix: ...` for what it finds.

**27. A final review by a fresh reviewer (opus).** One pass over the branch's diff since the
typed-columns plan's last commit, given the code and not this plan's conclusions; then fix and
re-run what it finds.

**28. The talos cutover (the owner's separate word).** Nothing here deploys. When the owner
says go: announce, run the runbook of task 21, record the as-run table, remove cluster-plex's
RBAC (task 25). Not part of this branch's done.

## Done when

- Tasks 1-22 and 24-25 (or the fallback) are committed on the branch; every commit builds and
  its package tests pass.
- `make test` passes, the known failures named with their cause.
- The kind e2e passes the scenarios that pass on main on a cluster of its own, the same
  failures named; the rehearsal's rollback was run once.
- The bar is measured for the five.
- ADR-0030 is Accepted by the owner.
- Nothing is deployed.

## Where the other sessions touch this

| Task | Needs |
|---|---|
| 4, 5a, 13, 16 (ordered pages) | clustarr-39 (`pkg/data`, ui) |
| 6, 16 | the session editing `pkg/library` (typed.go, the migration) |
| 22 | the session editing the design doc |
| 23, 24, 25 | cluster-plex repo and the owner's deploy word |

## Size

28 numbered tasks (task 5 is five commits; 1, 19, 23, 26-28 are measurements, rehearsals,
gates or handover with no commit or a trivial one), so about 33 commits. Non-test files that name each kind: about 70, 83, 43, 43 and 50
(Movie, Series, Artist, Author, Comic), but most of them need no change: they use the Go
types, which do not move. The code that changes is the loop's sources, two controllers, the
data service's `Cached` calls, the manager's start, the chart and RBAC, the registry, and
the copy tool: about 40 non-test files. The test side is larger: 27 envtest files to
convert, about 20 index differentials, 8 new guard and feed tests, one e2e scenario. Roughly
3,000 to 5,000 changed lines, two thirds of them tests. Of the effort, the harness
conversion (5a-5e) and the loop's sources and predicates (2, 7, 8) are about half; the
rehearsals and the runbook a quarter; the rest is small.

## Progress

| Task | State | Commits | Notes |
|---|---|---|---|
| 1 numbers | done | `docs: ADR-0030's numbers -- what the five kinds hold on talos` | 2,442 objects (Movie 1,295, Series 758, Artist 387, Author 2, Comic 0); 42.1 MB with `managedFields` (14.4 MB, 34%); in ADR-0030's Context. The design's phase-4 section is the other session's: not edited |
| 2 projectors | done | `catalog: the item watches on Movie, Series, Artist, Author and Comic compare by projection` | Only three predicates were no projector (Series' and Comic's own `AnnotationsChanged`, the Episode's `seriesMonitoredChanged`); the rest already were. Adds `k8s.UpdateOf` (an updates-only projector the feed honours: a Projector's creates and deletes otherwise always pass, which would have woken every Episode at start) and `k8s.LabelsChanged` |
| 3 builder watches | done | `catalog: overlayprofile and search watch a library kind by its change feed when it is one` | New package `app/catalog/controller/watch` (`watch.Kind`); both controllers gain `Library`. The informer branch is tested with a fake informer cache; the plan's `ErrLibraryInformer` is what the real cache gives, the fake gives silence, so the falsification shows as a missing request |
| 4 data service List | done by clustarr-39 on main | `data: every read of a whole item kind follows the kind into the store -- ADR-0030's plan, task 4` (3f4be60e0) | Deviation: `Cached` kept on the custom-resource path behind `eachItem` (a layer with no store, the tests' fake client, still reads the cache) |
| 5a-5e envtest harness | done (one change) | `test: internal/cli/manager's envtest reads a CRD that stays a CRD` | The plan's premise was stale: every envtest suite that plants the five already builds through `librarytest`, `looptest`, `itemtest` or `starttest`, or through `readwrite.NewClient`; the file list the plan's grep gives is comments and fake-client tests. The one real change is `applied_envtest_test.go` (read the movies CRD). Left to B1, which the unconverted-suite falsification cannot show before it: `pkg/crdcheck` (`admission_test.go` plants an Artist through a dynamic client; `budget_test.go` reads the Movie and Series CRD files), `test/e2e/main_test.go`'s CRD count and `crdKustomization` |
| 6 B1 the flip | done | `library: Movie, Series, Artist, Author and Comic are rows (ADR-0030) -- their CRDs become their schemas, the loop treats them as library kinds, the manager warms no informer for them` | Deviations: the RBAC markers of the five went in this commit with the chart's copies of the generated roles (the chart drift guard needs both together; task 15 keeps the hand-written ui role, the values and the guard); `pkg/k8s.InformerWarmer`/`WarmInformers` are deleted (no caller left; `LeaderGauge` stays) with the standby-warm envtest. Fallout the plan missed, fixed in the same commit: the collector asked the guarded cache for an informer of the owners (now the store and the owners' feeds, `libfeed.RunDeletes`), the artwork reaper's kind split (now by whether the store holds the kind), `history.libraryKindNames`, the ownership observer (skips a kind the table does not declare: no table for the five, native-columns being shelved), the loop's resource-harness tests that used Movie or Series as a custom resource, the data-service and ui tests (store defaults, uids, a valid grab), and the typed-column tests (the five have none until task 16). `config/crd/bases` and the generated roles regenerate to the same bytes. The budget test's failures (Album, Series, Movie) are the base's |
| 7 loop sources | done | `remediation: the sources on Series, Comic, Movie, Artist and Author follow the library feed` | Only S24 (Series, Comic) and S33 (Comic) compared by hand: they keep their coverage and season search as projections (`rollup.Coverage`, `SeasonSearchKept`). The naming sources were maps under projector predicates already. The plan's `kindwatch_envtest_test.go` start-replay is `TestAReplaysDryRunOnlyNamesKeys` (internal/cli/manager, already runs one of each of the five) plus a replay-from-the-store test for the two containers |
| 8 rollup watches | done | `catalog: the rollup watches between the five and their children run on the feed` | No watch changed; one wake test for all 13 parent-child watches (`remediation.WatchWakes`). Audiobook has no watch on its Author: it watches its Book |
| 9 indexes | done | `library: the indexes on the five kinds are table indexes -- every registration reaches _ix with a version` | The gap: the agents' lookups on the five (rssmatcher, titleindex) were declared only in the agents, so the leader's indexer kept no rows for them; their extractors moved to `app/catalog/identity` (`RowIndexes`, the manager registers them). 21 indexes of the five are held to their extractors by `TestTheFiveKindsIndexesAreTableIndexes` (rows and a `MatchingFields` List). The data service's lookup indexes are held by it too, not by the golden file (Run registers them apart from `register`) |
| 10 delete, refresh, replay | done | `catalog, import: delete, refresh and replay requests on the five kinds ride their feed` | The gap: the request indexes (`librarydelete.requested`, `metadata.refresh.requested`, `history.replay.requested`) were registered on Album, Book and Audiobook (and Episode, Issue) only, so a request made while no manager ran would have been lost for the five |
| 11 collector | done | `library: the collector sweeps the children of the five within one store` | The collector's own change is in task 6's commit (it found the informer ask). The old collector tests use a RootFolder as the owner left that is no row |
| 12 manager start | done | `manager: the start holds no informer of Movie, Series, Artist, Author or Comic -- ADR-0025 decision 7 for every item kind` | A manager built by `register` alone does not show the collector's ask (Run adds it): the test runs `manager.Run` |
| 13 ui | done by clustarr-39 on main | `ui: creating and editing the five declared kinds is a row write through the data service -- ADR-0030's plan, task 13` (7e08ad909) | Deviation: no ui-role test (no ui role since the stateless ui: the ui holds no database role, so the plan's column-grant test has no subject) |
| 14 agents | done | `agents: the catalog and import agents read the five kinds from the store with the read-only client -- ADR-0030's plan, task 14` | No agent code changed: `WireReadOnly` wires every kind the registry holds and the agents' lookups are index rows the manager keeps (task 9). The trailers and caption agents read none of the five. The test is a store-level one (`internal/cli/librarycli`), not a started `cmd/agent` (native assets) |
| 15 chart and RBAC | done | `chart: no RBAC for the five kinds -- they are rows (ADR-0030, plan task 15)` | The ui role (config and the chart's copy) lost the five; values.yaml and the README name none; NOTES.txt says to delete the CRDs by hand. Guard `TestNoIdentityReadsTheFiveFromTheApiserver` (config/rbac parsed, chart templates scanned) |
| 16 typed columns | done | `library: typed columns for Movie, Series, Artist, Author and Comic -- titles, year, monitored, phase, provider ids, download phase, profile and root folder, with their pages' indexes` | 44 columns, 11 composites; deviations: no tmdb_id/tvdb_id (int selectable: expression index stays), no imdb/plex/first_aired, `artist_name`/`author_name` (`name` is reserved), added `next_airing` and `series_type`. Columns and indexes per kind: the design doc's Phase 4 |
| 17 measure | partly | `docs: the five kinds' typed columns, as measured` | Done: migration (0.5-0.6 s), Movie/Series write (+82/+84 µs; +105/+115 when the download phase moves: over the bar), Get (unchanged), a page (14-15 µs vs 11-17 ms). Not done, need the stack: manager heap and first pass at 500m, apiserver heap with and without the CRDs (rehearsal, tasks 19-20) |
| 18 copy tool | done | `librarycopy: the five kinds, with envtest-proved fidelity of body, status and ownership` | `hack/librarycopy` already iterated the schemas and the five were already in `kindLives` (`TestACopiedObjectLivesOnAsTheAPIServersDoes`, run for all eleven). Added: `--kind` as a comma list defaulting to the five (a typo is an error), a refusal while the manager's lease is held (`--lease-namespace`, `--allow-running-manager`), a clear error for a kind the apiserver no longer serves, and removal of the `library.event` rows the copy's INSERTs wrote (`EventHead`/`DropEventsAfter`; found by the typed-columns events: it would have published one per copied row). Tests: typed columns set on every copied row, a 12-condition Movie status, the event drop; the tool's own lease and `--kind` tests. No test helper to install the five CRDs was needed: `startDifferential` reads the CRD file from `pkg/library/schemas`. Falsified (no-op drop, status left out, lease comparison reversed, typo accepted) |
| 19 rehearsal | done (steps 1-3; step 4 not run) | `runbook: the declared kinds' cutover as rehearsed on kind (plan task 19)` | Run on kind `typed-rehearsal` (deleted): old release from dd59dc52b with the five as CRDs, 2,445 synthetic objects through the typed client (Movie 1,296, Series 759, Artist 387, Author 2, Comic 1; a finalizer, an 8-grab history, a pending grab, a 150-season Series, two real Episode rows, a graft Job), the runbook followed to the CRD deletion, then the way back from the dump. Counts, uids, finalizers, spec ids, grab counts equal; `--verify` clean; no list or watch of the five reached the apiserver; a Movie added through the ui became a row. Runbook fixes: the dump's kubectl argument must be comma-separated, the copy pod needs the restricted Pod Security context, the dry run's `already there` column means nothing, the old release's RBAC is part of the way back; as-run table filled in. Measured into ADR-0030: manager 80 MB heap / 212 MB RSS as CRs, 36 MB / 159 MB with rows (99 MiB working set at peak), reckoning 1.0 s after the lease, apiserver heap 0.71-0.77 GB to 0.44-0.52 GB without the CRDs. Not done: step 4 (cluster-plex in watch and push mode; tasks 23-25 are not built) and the first pass at 500m (kind gives the manager the whole node) |
| 20 e2e | done | `e2e: declared kinds are rows -- TestDeclaredKindsAreRows` ... (1e132706b) | Fresh kind cluster `typed-e2e` (deleted), branch build: 21 pass, 3 skip, 20 fail of 44 scenarios (the new one included). Of the 20: 17 fail identically on the pre-flip build (dd59dc52b, a fresh cluster, the same assertions at the same lines: the baseline's 17), `TestArtworkIsStoredAtEverySizeInS3` failed because the host disk filled (SeaweedFS refused to assign volumes at 0.7% free; passes on rerun after 69 GB of old Docker build cache was pruned), `TestPlexProvider` matched a Movie the failed artwork scenario left for TMDB 27205 (skips at its thumb step, as on the pre-flip build, once alone), and my first `TestDeclaredKindsAreRows` used an id the stub has no details for. `TestLibraryRescan` also failed in the suite from leftovers and passes alone. No regression from the flip found. New scenario: no CRD of the five, a ui-added Movie is a row with its typed columns, title and phase follow status, its external-id index row, a List, the delete annotation; falsified by leaving the movies CRD installed. A scenario that shares TMDB 27205 with a failed one fails by contamination: the ui opens a Movie that exists for an id |
| 21 runbook | done | `runbook: declared kinds from custom resources to the library store` | File is `docs/runbooks/declared-kinds-into-postgres.md` (the plan said `declared-kinds-cutover.md`). Commands checked against code and chart, not rehearsed (task 19); the dump is JSON, not YAML, so the restore can `jq` the server fields out |
| 22 records | done | `docs: the records say the five are rows -- ADR-0030 Accepted with the owner's answers, CLAUDE.md, the claude records, the index and the spec's section 19` | ADR-0030 Accepted (answers recorded: rollback by off-cluster dump, order, Terraform, the raised write bar for MediaFile and the accepted Movie/Series download-phase writes); phases 1-3b pushed to main, nothing deployed. CLAUDE.md 230 lines, no line added. Not edited: `docs/claude/ui.md` and other runbooks name no `kubectl` recipe on the five (the one hit is `unify-cold-cutover.md`, a dated record) |
| 23-25 cluster-plex | | | gate for the talos cutover |
| 26 full run | | | |
| 27 review | findings 1-5 fixed | `librarycopy: refuse a kind with rows unless --replace...`, `manager: refuse to start while the five declared kinds' CRDs are served...`, `runbook: ...` | The review's five: (1) the way back after step 9 deleted every child and all artwork (a restore gives new uids; the old collector and reaper read them as gone): the CRDs now stay a confidence period (step 10 is separate), and `librarycopy --reparent --dump F [--write]` rewrites every table's owner references old uid to new (and the ownership records), tested with envtest + Postgres against the collector of the build that holds the five as CRs (deletes the child without it, nothing with it); artwork stays a known loss. (2) a new-build manager before the copy swept every child: start guard `checkDeclaredCopy` (discovery serves one of the five and `library.copied` has no row for the kind), tests refuse/start, falsified. (3) a re-copy kept stale rows: refused unless `--replace`, `already there` must be 0, tested falsified. (4) step 10 strips the finalizers of every object the apiserver lists. (5) the events are dropped in a defer, tested falsified (mutation left 2 rows). |
| 28 talos | | | owner's word |
