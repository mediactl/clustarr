# Plex's configuration as clustarr resources: design

Date: 2026-12-16. Owner, asked whether cluster-plex should be deployed by an operator:
no operator, but "moving cluster-plex configuration into clustarr CRDs -- things like
root folders, metadata providers, live tv, settings, etc. ... so that we can audit all
config in one place and don't rely on untyped config map settings passed to
cluster-plex". Choices of the same day: cluster-plex keeps its values path for
installs without clustarr, and a declaration from clustarr replaces it when one
arrives; PlexCollection and PlexHubLayout move onto the same route in a later phase.

Status: approved 2026-12-16 (owner: "Yes" to Phase 1). Being built. ADR-0032 records the decision.

## 1. What there is today

- **The chart's values are the only declaration.** cluster-plex's chart renders
  `<release>-config` (`charts/cluster-plex/templates/storage.yaml`), a `config.yaml`
  with `plex.preferences`, `plex.metadataProviders`, `plex.libraries` (each with
  `preferences`), `plex.clustarr`, `plex.compactPosters` and `plex.liveTV`, all
  untyped name/value lists or loose maps. clustarr's chart supplies the two
  provider URIs; talos supplies the rest (`cluster-bootstrap`
  `clustarr/talos-values.yaml`, `cluster-plex.plex`):
  - preferences `FriendlyName`, `logDebug`, `ButlerStartHour`, `ButlerEndHour`,
    `LanNetworksBandwidth`;
  - libraries Movies (`/media/movies`, former name Clustarr Movies), TV Shows
    (`/media/tv`, former name Clustarr TV) and Anime (`/media/anime`), all
    projected on clustarr's providers;
  - Live TV on, several pods, both guides built by the manager, the build Job's
    resources; compact posters served at 450 wide.
- **Some of Plex's configuration is nowhere.** Audio Books (section 69, a music
  section on Plex's NFO agent `tv.plex.agents.nfo.music`, at `/media/audio`) was
  made by hand in Plex; it is the only such section (checked 2026-12-16). A setting changed in
  Plex's own UI is not seen by anyone.
- **A change is a Helm deploy.** Every key above is in a ConfigMap the pods read;
  changing a preference rolls the StatefulSet, and every Plex pod restarts.
- **cluster-plex already guards what it must own.** `pkg/plex/prefs` writes the
  required and Butler preferences on every start and refuses a declared one
  (`RelayEnabled`, `ManualPortMappingMode`, `TranscoderTempDirectory`, the
  marker and analysis behaviours, every `ButlerTask*`, ...).
  `pkg/plex/provision` (on the lease holder, every `provisionEvery`) registers the
  providers, creates or adopts each library by name or former name, moves its agent
  only when `switchAgent` is set, and writes the section settings: its defaults
  (`useSeasonTitles` on for a show), then the library's own, then the analysis
  switches, which nothing overrides. A library is *projected* (movie or show,
  clustarr's provider, rows written from clustarr's scanner) or *native* (Plex's
  scanner and a built-in agent).
- **clustarr already reaches Plex through cluster-plex's API.** The manager posts the
  library to `/api/v1/library` (`pkg/plexpush`, ADR-0027) and owns PlexUser and
  PlexSharing end to end. The owner's ruling of 2026-12-03 stands: cluster-plex
  holds no reconciler, informer or status write for a clustarr kind; clustarr's
  manager owns each kind end to end, reaching Plex through cluster-plex's API.
  PlexCollection and PlexHubLayout are the two legacy exceptions.
- **The Plex-side "metadata providers" are not clustarr's `MetadataProvider`.** The
  latter is an upstream source clustarr reads (TMDB, TVDB, ...). Plex's are the
  agents clustarr's ui serves (`/plex/movies`, `/plex/tv`, and the music and
  audiobook roots PMS still refuses through 1.43.5.11079). This design never
  reuses the name.

## 2. Goal and limits

**Goal.** Every setting that shapes what Plex shows or does is a typed field on a
clustarr resource. It is validated at admission, visible with `kubectl get`, held
in Terraform with the other settings kinds, and reported back in status with what
Plex actually has. Changing one is a spec patch that applies within a reconcile,
not a deploy.

**Not in scope.** Anything that shapes the workloads stays in Helm (§6). No
operator: the manager creates no StatefulSet, Deployment or Role. No free-form
name/value list survives: a Plex setting that is not a field cannot be declared.
That is deliberate: adding one is a field, a CEL rule and a line in this design.

## 3. The kinds (`catalog.clustarr.io/v1alpha1`, custom resources)

Both are settings kinds a person declares, so they are custom resources, not
library rows (ADR-0024, ADR-0030). Both live in the manager's namespace.

### 3.1 PlexServer: one, named `plex`

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexServer
metadata: {name: plex, namespace: clustarr-system}
spec:
  paused: false               # true: plan only; nothing is written to Plex (§5.4)
  friendlyName: Cluster Plex
  debugLogging: false         # logDebug
  maintenanceWindow: {startHour: 8, endHour: 11}   # ButlerStartHour / ButlerEndHour
  lanNetworks: [10.0.0.0/8]   # LanNetworksBandwidth, each a CIDR
  compactPosters:            # Phase 2 (§7): each proxy reads it at start
    mode: Serve               # Off | Serve
    maxWidths: [450]
  liveTV:                     # Phase 2 (§7); behaviour only
    language: eng
    restartEvery: 10m
    staleGrabAfter: 5m
    guideRefreshWindow: {startHour: 8, endHour: 11}
    onNowHubs: true
    trimAired: true
status:
  observedGeneration: 3
  source: Declared            # Declared | Values: what cluster-plex applies (§5.3)
  declarationHash: 9f2c...
  leader: plex-1              # the lease holder that answered
  providers:                                       # MaxItems 16
    - {identifier: tv.plex.agents.custom.clustarr.movies, state: Registered}
  conditions: [Applied, Reachable, Planned]
```

- CEL: `metadata.name == 'plex'`; hours 0-23; `startHour != endHour`; each
  `lanNetworks` entry a CIDR; durations as `metav1.Duration`; no floats
  (invariant).
- **No path mappings here** (amended while building, 2026-12-16). cluster-plex
  already maps clustarr's paths to its own mounts (`plex.clustarr.pathMappings`)
  for every file the manager posts, and the mounts are the chart's. A library's
  folders are sent as clustarr's paths and mapped there, so there is one copy.
- The machine identifier stays a Helm value. It is the server's identity, bound
  to its config volume, and is only reported here.

### 3.2 PlexLibrary: one per Plex library

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexLibrary
metadata: {name: tv-shows, namespace: clustarr-system}
spec:
  title: TV Shows
  formerTitles: [Clustarr TV]
  type: Show                  # Movie | Show | Music
  mode: Projected             # Projected | Native
  agent: Clustarr             # Clustarr | PlexMovie | PlexTVSeries | PlexMusic | PlexMusicNFO
  language: en-US
  rootFolderRefs: [tv]        # RootFolders; mapped by cluster-plex
  switchAgent: false
  settings:
    seasonTitles: true        # useSeasonTitles; Show only
status:
  observedGeneration: 2
  sectionKey: "2"
  locations: [/media/tv]
  agent: tv.plex.agents.custom.clustarr.tv
  conditions: [Applied, Drifted]
```

- **Folders are referenced, not repeated.** A library's locations are its
  RootFolders' `spec.path`, which cluster-plex maps to its mounts. A path no
  mapping covers is refused with the declaration (422), and the library reads
  `Applied=False`. One library may span several roots; a root may be in no
  library. A missing RootFolder is `Applied=False`, `RootFolderNotFound`, and
  the library is left out of the declaration, which keeps it in Plex (§5.2).
- **Providers are derived, not declared.** A `Clustarr` library implies the ui's
  provider for its type (`/plex/movies`, `/plex/tv`, later `/plex/music`). The
  manager registers exactly the providers some library uses, at the ui's
  in-cluster URL it already knows. A provider PMS refuses is reported on
  `PlexServer.status.providers` (`state: Refused`, PMS's message), and the
  libraries on it are `Applied=False`. That replaces today's commented-out URIs.
  Built-in agents need no registration.
- CEL rules mirror `provision.Config.Validate`, so a wrong library is refused at
  admission, not on the lease holder:
  - `Projected` requires `agent: Clustarr` and `type` Movie or Show.
  - `Native` requires a built-in agent.
  - `formerTitles` never repeat a title. Uniqueness across libraries is checked by
    the manager, as CEL cannot see other objects.
  - `settings.seasonTitles` is allowed on Show only.
- `settings` is typed. Today it is `seasonTitles` alone, the one setting
  cluster-plex chooses a default for. The analysis switches stay fixed by
  cluster-plex and are not fields.

## 4. The route

```
PlexServer + PlexLibrary + RootFolder (watches)
   -> manager: app/catalog/controller/plex/server   (one reconciler)
   -> PUT  <cluster-plex>/api/v1/config            (the declaration, whole)
   <- 200  observed state                           (sections, providers, pods)
   -> PatchStatus on each kind, field manager catalog
```

- **One declaration, one apply.** The reconciler builds one document from the
  PlexServer, every PlexLibrary and the RootFolders they name, and puts it whole.
  It is the complete statement of what clustarr declares, so a library left out
  is one clustarr no longer declares. The removal rule is §5.2's.
- **It is the existing client.** `pkg/plexpush` already authenticates to
  cluster-plex's `/api/v1/library` with the manager's token, retries "this pod
  does not hold the lease", and is wired by the manager's flags. `/api/v1/config`
  is one more route on it.
- **Resync.** On any change to the three kinds, and every 10 minutes. Each put
  carries the declaration's hash; cluster-plex answers an unchanged one from its
  last result without touching PMS.
- **Status.** The response carries what the lease holder observed after applying:
  each library's section key, title, agent, locations and drift, the providers'
  states, the server version, the leader and its pods. The manager writes each
  object's status once per reconcile (invariants: one apply, complete). This is
  the server's own report of an apply clustarr asked for. It is not library data
  read back, which ADR-0027 still forbids.
- **Invariant text.** CLAUDE.md's manager exceptions grow from "the manager posts
  the library to cluster-plex" to "the manager posts the library and the Plex
  server's declaration to cluster-plex".

## 5. cluster-plex's side

### 5.1 Storing what it was told

- `PUT /api/v1/config` on any pod goes to the lease holder, as the library routes
  do. The lease holder validates the declaration with the existing
  `Config.Validate` and the refused-preference check, writes it crash-safe to the
  config volume (`/config/cluster-plex/declaration.json`) and answers after one
  provisioning pass.
- A pod that starts, or a new lease holder, reads the stored declaration before
  the manager's next put. Plex keeps its last declared state while clustarr's
  manager is down. Nothing in Plex depends on the manager being up; only changes
  wait.
- **Preferences are every pod's** (amended while building, 2026-12-16). Each pod
  runs its own PMS, which reads `Preferences.xml` only at its start. Each pod's
  manager therefore re-reads the stored declaration from the shared config
  volume every 10 seconds, as it does its logging section. It writes a changed
  preference into its own PMS through `PUT /:/prefs`, so a change needs no
  restart, and into `Preferences.xml` at the next start, as the values'
  preferences are today. Libraries and providers stay the lease holder's work.

### 5.2 Applying it

- The provisioner's `Config` (providers, libraries) and the preferences map come
  from the declaration instead of the file. `pkg/plex/provision` is otherwise
  unchanged: adoption by title or former title, `switchAgent`, section defaults,
  analysis switches.
- **Removal.** A library no longer declared is **left in Plex and reported**
  (`undeclared` in the response, a WARN, and the gauge
  `clusterplex_libraries_undeclared`). It is never deleted, because deleting a Plex
  section deletes its watch state. A person deletes it in Plex. This matches
  today's file path, which only adds.
- A preference no longer declared is set back to Plex's default, since the
  declaration is complete.

### 5.3 The values path stays (owner, 2026-12-16)

- Without clustarr, or before the first put, cluster-plex applies the values as
  it does today (`source: Values`).
- Once a declaration is stored, it **replaces** the values' `preferences`,
  `metadataProviders`, `libraries`, `compactPosters` and Live TV behaviour keys
  wholesale. They are never merged key by key, so no single value can silently
  win or lose. cluster-plex logs one WARN at start for each such key the values
  still set while a declaration is in force, and reports `source: Declared`.
- Deleting the PlexServer sends an empty declaration with `release: true`.
  cluster-plex removes the stored file and returns to the values. Nothing in Plex
  is removed (§5.2).

### 5.4 Paused, for a first apply

`spec.paused: true` puts the declaration with `?dryRun=true`. The lease holder
answers the plan (libraries it would create, adopt, rename or move, and
preferences it would change) and stores nothing. The manager writes it to
`status.conditions[Planned]` with the plan in the message, capped at 32 lines.
The cutover (§8) starts paused, and an owner reads the plan before
`paused: false`. Following "a Plex scan of section 69 needs the owner's word each
time", a plan that would move an agent or a location says so in its first line.

## 6. What stays in Helm

Replicas, images, resources, affinity and tolerations; the proxy, the video and
remux pools and their leases; storage and the media mount; the Gateway route and
`externalURL`; `machineIdentifier`; the clustarr wiring (`plex.clustarr.*`:
enabled, namespace, token Secret, ui URL, `source`); logging; codec prefetch.
Live TV's `enabled`, `severalPods`, `guideLoadsInPostgres`, `cloudGuide`,
`xmltvGuide`, `cloudGuideBuild` and `cloudGuideJob` also stay, because the
chart's RBAC and Job templates read them. Live TV's channels, lineups and DVR
are already clustarr's (`IPTVProvider`, `IPTVChannel`).

## 7. Phases

1. **PlexServer and PlexLibrary** (§3.1 without `liveTV`, §3.2).
   - The reconciler, `/api/v1/config`, storing and replacing (§5), paused plans.
   - The talos cutover (§8).
   - A read-only Plex section in the ui's Settings showing both kinds' status.
     Edits come later, through `ui/actions` spec patches.
2. **Live TV behaviour and compact posters**: `PlexServer.spec.liveTV` and
   `spec.compactPosters`, which each pod's proxy and DVR watchdog read at start
   today and must read live.
3. **PlexCollection and PlexHubLayout onto the route.**
   - cluster-plex drops their watches and status writes; the manager writes
     their status from cluster-plex's answers; the finalizer becomes the
     manager's.
   - This closes the legacy exception in `docs/claude/invariants.md`. It gets its
     own design, because collections hold members and a finalizer.

Each phase is proven on kind (`test/e2e`) before talos, per CLAUDE.md. The
cluster-plex half ships in its own chart release, and clustarr's chart vendors it.

## 8. Cutover on talos (runbook, cold turkey)

1. Roll cluster-plex with `/api/v1/config` (it does nothing until it is called)
   and the manager with the reconciler.
2. Apply, through Terraform with the other settings kinds:
   - one PlexServer, `paused: true`, equal to today's five preferences;
   - PlexLibraries `movies`, `tv-shows` and `anime`, equal to today's three;
   - PlexLibrary `audio-books`: Native, Music, `PlexMusicNFO`, on RootFolder
     `audio`, adopting section 69 by its title.
3. Read `Planned`. It should say "adopt" for every library and change nothing
   else. Then set `paused: false`.
4. Delete `plex.preferences`, `plex.libraries` and `plex.metadataProviders` from talos' values in the same
   cluster-bootstrap commit. The chart keeps the keys for standalone installs.

## 9. Open questions

- **Who may edit.** Phase 1's ui only reads. Whether Plex admins (`spec.admin`
  PlexUsers) may edit these kinds from the ui is a later ruling.

## 10. Guard tests (planned)

- `TestPlexDeclarationIsComplete`†: the reconciler's document holds every
  PlexLibrary and no others, and an empty one releases.
- `TestDeclaredReplacesValuesWholesale`† (cluster-plex): a declared library list
  leaves no values library behind, and a values preference never survives
  beside a declared one.
- `TestUndeclaredLibraryIsKept`† (cluster-plex): a dropped library is reported
  and its section stays.
- CEL tests for every rule in §3, through envtest with the real CRDs.
