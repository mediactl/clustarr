# The data service: the manager is the data layer

**Status:** design of record for ADR-0028. Phase 1 is built on branch `feat/data-service`
(§9), the typed API for every kind (§3A); phase 2 is begun (§7.3); phases 3 to 5 are
designed here and not built.

**Owner's brief (2026-12-02).** Split the manager's PostgreSQL backend into a service that
gives a layer over the data with the byte cache; use it inside the manager and expose it
as a protobuf-generated gRPC API for any other workload; allow a pivot between PostgreSQL
and SQLite; serve filters, searches, updates and patches; keep the cache true to every
write made through it; publish every change with the item and its new value so the ui can
show it; have the ui hold no cache and depend on the manager; and let the manager run
custom-resource lifecycles from the data service's change signals instead of watching
every custom resource. "A rough design ... a baseline for how to alter the control flow",
with NATS and JetStream used alongside it: "a controller manager model that is a kube-api
+ db hybrid".

## 1. Where things stand (main `bb5f1c97`)

- **The manager** reads the six library kinds from the store with no informer (ADR-0025,
  E4 to E7): a Get through `pkg/library/bytecache` (64 MiB of stored JSON, kept by each
  kind's change feed), a list by a registered index through the kind's index table, and
  watches as `libfeed` sources. It still holds every custom resource in informers
  (Movie 1,290 and Series 752 on talos, and every settings kind).
- **The ui** holds the whole library a second time: `pkg/library/libview` keeps every row
  of the six kinds decoded (248 MB on talos by the architect's count), a
  controller-runtime cache keeps every custom resource, and `ui/projection` re-lists
  whole kinds (every MediaFile, ten item kinds) to build the library grid, the dashboard
  rows and the Plex provider's index. It opens the database and the apiserver itself and
  writes both.
- **Agents** read the store with their own connection and hold informers of the custom
  resources they read.

So three kinds of process each hold their own copy or connection, and the two that hold
the most (manager and ui) hold the same objects.

## 2. The shape

```
   kubectl ──▶ apiserver ◀──────────── writes of custom resources ───────────┐
                  │ watch (phase 2: a reflector with no cache)               │
                  ▼                                                          │
     JetStream: one subject per object, ──▶ durable consumers (lifecycles),  │
     last message kept, the object in it     agents' tasks and configuration │
                  │                                                          │
   library tables ─▶ change feed ─▶ feed sources, index tables, byte cache   │
        ▲      │         │                                                   │
        │      │ rows    ▼                                                   │
        │      └──▶  THE DATA LAYER (pkg/data) ──────────────────────────────┘
        │  writes        │ byte face: Get / List / Count / Create /
        └────────────────┤ Update / Patch / Delete / Subscribe
                         │
       in process ───────┼─────────── on the wire
   the manager's         │   clustarr.data.v1.Data (gRPC, protobuf)
   client.Client         │   pkg/data/dataclient: client.Reader,
   every controller      │   writer, Watch ── the ui
```

One layer, two faces:

- **In process** the manager's controllers keep the `client.Client` they have
  (`readwrite.Client`). It is the layer's typed face: same store, same byte cache, same
  index tables.
- **On the wire** `pkg/data.Layer` is the byte face of that same client: objects travel as
  the JSON the store and the cache already hold, so a cached Get is copied to the wire
  without a decode, and the reader decodes once into its own type.

The layer routes by kind. A library kind is read from the store through the byte cache;
any other kind is read from the apiserver through the manager's cache (phase 1) and from
its JetStream subject (phase 2). A caller cannot tell which: that is the hybrid.

## 3. The first API (replaced by §3A)

Phase 1 first served the layer as one generic service, `clustarr.data.v1.Data`, described
below. The owner replaced it with typed services (§3A) the same day; its wire is gone and
the layer under it stays. The rules it set that §3A keeps are marked.

`Object` is `{kind, namespace, name, resource_version, json}`; `json` is the object with
its status and without its ownership records.

| RPC | What it does |
| --- | --- |
| `Get` | one object by key, optionally cut to `fields` |
| `List` (server stream) | objects of a kind: `namespace`, `label_selector` and `field_selector` in the apiserver's grammar (a field is `metadata.name`, `metadata.namespace`, a selectable field, or a registered index by equality), `search` (a text found in any of the named paths, case-insensitive), `order_by` (paths, ascending or descending, as text or number), `limit` and `continue`, and `fields` (the paths to keep). Pages of at most 256 objects or about 1 MiB. |
| `Count` | how many objects a `List` without `limit` would answer |
| `Create`, `Update` | the main resource, as `field_manager` |
| `Patch` | a merge patch, a JSON patch or a server-side apply of the main resource |
| `Delete` | with optional `uid` and `resource_version` preconditions |
| `Watch` (server stream) | every change of the selected kinds (by namespace, name, labels) from the moment the stream answers `READY`: the event's type and the object's new value (its last value, at a delete) |
| `Kinds` | the kinds served, where each is kept, its selectable fields and indexes |

Rules of the wire:

- **No status write.** The API has no status subresource: a write through it cannot change
  status (the store keeps the live status on a main-resource write, as the apiserver
  does). "The ui never writes status" becomes a property of the API, not of a database
  role. Status is written in process, by the manager, through `pkg/k8s.PatchStatus`.
- **Errors are the apiserver's.** A refusal carries its `metav1.Status` in the gRPC
  status details, and the client rebuilds the `*StatusError`, so `apierrors.IsNotFound`,
  `IsConflict`, `IsAlreadyExists` and `IsInvalid` hold on both faces.
- **A shared token.** `--data-token-file` names a bearer token every call must carry;
  the chart generates it. Without one the port answers anyone who reaches it (a
  developer's machine).
- **Watch is subscribe, then read.** A client subscribes, waits for `READY`, then reads
  what it shows; every later change arrives as an event. A subscriber that falls behind
  its buffer is dropped with `RESOURCE_EXHAUSTED` and reconnects (slow consumers are shed,
  ADR-0020). Resuming from a version is not served in phase 1.

## 3A. The typed API (owner's feedback, 2026-12-02; built)

The owner on §3's API, as built in phase 1: "The protobuf definitions should be directly
under proto and should be specific to each type rather than a generic CRD wrapper ... CRUD
+ search/query for each of the CRD types with the final type (i.e. movie, episode, song)
to include the mediafile data as well ... configuration CRD CRUD like Plex Collection, Root
Folder ... statuses and *possibly* annotations if they trigger functionality, but the data
structure should be idiomatic and not be forced to look like a K8S manifest. The backing
GRPC service should map all of the values to the correct CR fields, choose the correct
store, and manage the mapping for the types. Relational objects like series -> season ->
episode should permit a proper rest-like pattern of lookups, get by id, etc".

So §3's `Data` service, which carries any kind as its manifest's JSON, is not the wire
API. What phase 1 built under it stays and becomes what the typed services stand on:
`pkg/data.Layer` already chooses the store per kind and serves the byte cache, selectors,
search, order, pages, cuts and change subscriptions. The typed API is a mapping over it.

**Layout.** `proto/clustarr/v1/*.proto` (owner: "your original proto path made sense for
the package"), package `clustarr.v1`, one file per family, generated into `pkg/data/pb`:

| File | Services (33) and what they hold |
| --- | --- |
| `common.proto` | no service: `Quality`, `Image`, `MediaFile` (path, quality, probe facts, transcode and subtitle state, sidecars), `Download`, `Condition`, `MediaRef`, the selector, toleration and resources messages, the shared enums |
| `movie.proto` | `MovieService` |
| `series.proto` | `SeriesService`: Series, Season, Episode |
| `music.proto` | `ArtistService`, `AlbumService` (an album's `Track`s, each with its file) |
| `books.proto` | `AuthorService`, `BookService`, `AudiobookService` |
| `comics.proto` | `ComicService`, `IssueService` |
| `files.proto` | `FileService`: a file, an item's files, and what is asked of a transcode, of subtitles, of a probe |
| `search.proto`, `downloads.proto` | `SearchService` (a search and its results; grab); `DownloadService` (the queue; pause, priority, remove, resume, import, unblock) |
| `indexers.proto`, `downloadclient.proto` | `IndexerService`, `IndexerDefinitionService`, `IndexerProxyService`; `DownloadClientService` |
| `rootfolder.proto`, `imports.proto` | `RootFolderService` (with `ScanRootFolder`); `LibraryScanService`, `ImportListService`, `ImportExclusionService`, `BacklogSearchService` |
| `profiles.proto`, `providers.proto` | a service each for the quality, delay, transcode, subtitle and overlay profiles; for the metadata and subtitle providers |
| `plex.proto` | `PlexCollectionService`, `PlexHubLayoutService` (with a reset) |
| `recommend.proto` | `RecommendService.Why`: a read of the recommender's KV records (memory, picks, signals, catalog, wants) for a recommended collection, per person; no write; `dataserver.Options.Recommend` holds the buckets (the manager fills them once its bus is up) |
| `livetv.proto` | `IptvProviderService` (refresh, leave to collapse a lineup), `IptvChannelService` |
| `events.proto` | `EventService.Watch`: typed change events, a `oneof` of the 32 kinds' messages |

**Shape.** A message is the thing, not its manifest: no `apiVersion`, `metadata`, `spec`
or `status`. A Movie:

```proto
message Movie {
  string id = 1;                 // the object's name: stable, what a URL carries
  string title = 2;              // output only: from metadata
  int32 year = 3;                // output only
  int64 tmdb_id = 4;
  bool monitored = 5;
  string quality_profile = 6;    // the profile's id
  string root_folder = 7;
  repeated string tags = 8;
  MovieState state = 20;         // output only: phase, available, cutoff met, downloads
  repeated MediaFile files = 21; // output only: the Movie's file(s), with their probe,
                                 // transcode and subtitle state
  string version = 30;           // for an update that must not overwrite a newer one
}
service MovieService {
  rpc GetMovie(GetMovieRequest) returns (Movie);
  rpc ListMovies(ListMoviesRequest) returns (ListMoviesResponse);   // filter, search, order, page
  rpc CreateMovie(CreateMovieRequest) returns (Movie);
  rpc UpdateMovie(UpdateMovieRequest) returns (Movie);              // with a field mask
  rpc DeleteMovie(DeleteMovieRequest) returns (DeleteMovieResponse);
  rpc SearchReleases(SearchReleasesRequest) returns (SearchReleasesResponse);
  rpc RefreshMetadata(RefreshMetadataRequest) returns (Movie);
}
```

**Rules of the mapping** (`pkg/data/mapping`, each kind held by a round-trip test
against the Go type):

- **Status is read, never written.** What a controller wrote is output-only fields
  (`state`, `metadata`, `files`); a write ignores them (Movie and Series, whose message
  mixes the provider's title in with the settings, refuse a create that sets one). This
  keeps §3's rule that the wire has no status write.
- **A final item carries its files.** Movie, Episode, Track, Book, Audiobook and Issue
  answer their `MediaFile`s inline, joined in the store by the file's `mediaRef` index; a
  list asks for them with a flag, since a grid does not need them.
- **An annotation that triggers work is an RPC**, not a field: refresh metadata, replay
  history, retry a transcode, search now, grab a release, request or cancel a delete. The
  service writes the annotation or the request object (`Search`, `LibraryScan`) the
  controllers already act on. An annotation that triggers nothing is not on the wire.
- **Relations are paths.** `GetSeries(id)`; `ListSeasons(series)`, `GetSeason(series,
  number)`; `ListEpisodes(series, season)`, `GetEpisode(series, season, number)` and
  `GetEpisode(id)`; the same for artist -> album -> track, author -> book, comic -> issue.
  A Season is a view (Series' season entry and its rollup), not a stored kind.
- **The service chooses the store.** A Movie is a custom resource and its files are rows;
  `GetMovie` reads both through the layer and answers one message.
- **Updates name fields.** An item's update carries a field mask; a settings object's
  may, and without one replaces every setting, as a form does.

**What changes in what is built.** `proto/clustarr/data/v1/data.proto`, `pkg/data/datapb`,
the `Data` server and `dataclient`'s `client.Reader` go; `pkg/data.Layer`, its hub and
`pkg/library`'s byte reads stay. The ui (phase 3) calls typed clients, not a
`client.Reader`.

**Order of building.** Movie with its files; Series, Season and Episode; RootFolder and
PlexCollection (the two settings kinds the owner named); then the rest by the ui's pages.

**As built (2026-12-02).** All of the above: 18 files, 33 services, 189 calls, and
`dataclient.Client` with a field for each service. Three shapes of service:

- **Movie and Series, mapped by hand** (`mapping/movie.go`, `series.go`): the provider's
  metadata flat in the message beside the settings; update by field mask as a merge patch
  of spec leaves; seasons a view of the Series (`ListSeasons`, `GetSeason`,
  `UpdateSeason`, which patches the Series' whole list of seasons at the version read and
  is made again, three times at most, over another writer's change); episodes listed by
  series and season in the order of their numbers, read by id or by (series, season,
  number).
- **Settings kinds, mapped by name** (20 services; `mapping/convert.go`, `kind.go`): a
  kind's spec is copied to and from its message a field at a time, each Go field finding
  the message field of its JSON name (`qualityProfileRef` is `quality_profile`). The
  messages are written by hand and typed (enums, optional fields for what is nil or set,
  `Timestamp`, `Duration`); the copying is not. `Kind.Check` names every field one side
  has and the other has not, and `TestEverySettingsKindIsItsMessage` holds every kind to
  it: a field added to a kind without its message field fails, unless the kind lists it
  as left out on purpose (`Unexposed`: a seed hash, a pod's resource claims, an indexer's
  links, which carry its key). Get, List (by name, paged, a filter where one is natural),
  Create (by id), Update, Delete. An update reads the object, sets the settings the
  message carries (all of them, or the ones `update_mask` names, each whole) and writes
  at the version read, so what the message does not expose and what another writer
  changed are both kept; with a `version` a change since is `ABORTED`, with none the
  update is made again over the newer object.
- **Music, books and comics, mapped by name too** (7 services; `mapping/library.go`,
  `dataserver/items.go`): the settings, the provider's metadata lifted beside them
  (`Kind.Lifted`), a state, and what code sets (`Kind.Computed`): downloads, files, a
  pending removal. An album's tracks each carry their file; a book its file, an audiobook
  its parts, an issue its file. List by what it is called, monitored, parent (an artist's
  albums, an author's books, a comic's issues), in a set order, paged, with a total and
  with files when asked; Create under the name `pkg/names` gives (from the id it is known
  by and what it is called in `metadata`), update by mask, and Delete, RefreshMetadata and
  Search as the annotation or `Search` object their controllers act on. Albums and issues
  have no create: their artist and their comic make them.

What a person asks that is an annotation is a call: of a download (`DownloadService`:
the standing lists of paused entries and priorities are read and written at the version
read, the four one-shot requests open with a nonce of the time asked, all in the forms
`app/grab/lifecycle` parses); of a file (`FileService`: retry and cancel a transcode,
search subtitles, reprobe, each a nonce; suspended, priority, hardware, excluded,
upgradeable, each a standing value); of a hub layout (reset), of a provider (refresh,
leave to collapse a lineup), of an item (delete, refresh). A scan and a search are the
request objects they always were. No credentials cross the wire: a provider, an indexer
or a client names the Secret that holds them.

`EventService.Watch` puts the layer's subscriptions (§5) on the wire: selectors of kind
and, optionally, id; each change as an `Event` with the object's message. The stream's
header says the watch is in place. Changes of one row made one after the other may arrive
as one event (the store's feed carries a row's latest value), so an addition may arrive
as `MODIFIED`: an event is the object's present value. `TestEveryKindCanBeWatched` holds
every `ResourceKind` to a field of `Event` and to a kind the layer serves.

Found on the way: the layer refused `ImportList` as not served (its name ends in `List`;
fixed, with a test); the kustomize NetworkPolicy on the manager did not list the data port
(fixed; the chart's did).

**Not built, and what is thin.** Movie and Series still leave out the add options'
monitor mode, collection settings, artwork overrides, image-set choice, aspect ratio and
languages, and from the status the ratings, release dates, artwork, overlay, audio state
and classification (the kinds mapped by name expose theirs). A `Download` carries no
live progress: an item's status has none. `ListDownloads` answers at most 2,000 and says
when it cut; the cut has no test, nor has the retry of a write over a concurrent writer's
(nothing in the rig writes between a read and a write). The typed services have run
against a fake apiserver and an embedded Postgres, never a cluster; a kind's CRD
validation is the apiserver's, so a message the fake took may be `INVALID_ARGUMENT`
there. The protos were scaffolded from a script kept out of the tree; they are edited by
hand from here.

## 4. The cache reflects every write

The store and the byte cache are the ones ADR-0024 and ADR-0025 built, unchanged (owner,
2026-12-02: "we had a solid implementation of the cache and store already - consider
using the original"). What they already guarantee is what the layer relies on:

- a write through the manager's client drops the object's entry at once
  (`readwrite.Client` tells `ReadClient.Wrote`), so the next Get reads the row the write
  left;
- a write by any other process reaches the cache by the kind's change feed
  (`libfeed.Invalidator`), and a read that raced a write puts nothing
  (`bytecache`'s tickets);
- a kind whose feed is not followed is not cached at all.

A write through the gRPC API is a write through the manager's client, so it is covered
by the first rule with no code of its own. The layer adds only the byte face of the same
reads: `ReadClient.GetBytes` (the fill of a typed Get, less the decode) and
`ReadClient.ListBytes` (a list whose search, order, page and cut the database does).

## 5. Change signals

The store's change feed (`library.change`: one entry per write, in commit order, resumed
from a cursor) stays the one source of order.

- **In the manager** a controller's watch is a `libfeed` source over the feed (built in
  ADR-0025). Phase 2 puts the custom resources on the same feed (§7), which is what lets
  a lifecycle run from the data layer's signal instead of an informer.
- **On the wire** `Watch` fans a kind's feed out to its subscribers from one follower per
  kind per serving replica, started with the first subscriber and stopped with the last.
- **On the bus** a custom resource's change is a JetStream message carrying the object
  (phase 2, §7.1). A library kind's change stays in the store's feed; phase 5 publishes
  it as a signal for cluster-plex, which polls the tables today.

## 6. The ui (phase 3): the data service's client and nothing of Kubernetes

**The owner's ruling (2026-12-02):** "Ensure that the UI application *only* uses the grpc
client and never k8s clients/crds". So the end state is stricter than this section first
drew (a `client.Reader` over the wire, the custom resources' types kept): the ui holds no
client of the cluster, no informer, no connection to the database, **and none of the
custom resources' Go types**. A page is rendered from the messages of `clustarr.v1`; an
action is a call of a typed service. Its ServiceAccount then needs no right on any API
group, and its database role, its DSN, `libview` and `seenWrites` go.

**Where it stood when the ruling came:** 107 of the ui's source files import a Kubernetes
client, the API machinery, a custom resource's type or the library store: 41 handlers in
`ui/`, 20 views, 16 files of the Plex provider (`ui/plex`), 16 of `ui/actions`, 10 of
`ui/projection`, 3 of `internal/cli/ui` and `ui/schema`; about 5,200 references to 550
names of the API's types, and 39,000 lines of tests built on custom-resource fixtures. It
is a rewrite of the ui's data model, done a family at a time.

**What holds it (built):** `test/guards`' `TestTheUIMovesOffKubernetes` is a ratchet over
`test/guards/testdata/ui_kubernetes.txt`, the list of the files still importing one of
them. A file not on the list may not import one, so nothing new is built on Kubernetes;
a file on the list that no longer does must be struck from it, so what has moved stays
moved. When the list is empty the guard is replaced by one on `cmd/ui`'s dependency
graph. **Done 2026-12-02:** the list emptied with the wiring; `TestTheUIMovesOffKubernetes`
now refuses any such import under `ui/`, `internal/cli/ui` and `cmd/ui`, and
`TestUIHoldsNoClientOfTheClusterOrTheDatabase` holds `cmd/ui`'s graph to linking no
Kubernetes client (`client-go`, controller-runtime's client and cache), no `pkg/k8s`, no
library store and no Postgres driver. The API's types still reach `cmd/ui` through
the shared packages it calls (`pkg/events/schema`'s `MetadataRequest.Kind`,
`pkg/release`, `pkg/metadata`, `pkg/iptv/lineup`), and controller-runtime's `signals`,
`log` (`pkg/obs`'s bridge) and `scheme` (through the API's group versions); no file of the
ui names one.

**The foundation (built):** `cmd/ui` takes `--data-address` (`$CLUSTARR_DATA_ADDRESS`)
and the token `$CLUSTARR_DATA_TOKEN`; the chart sets both from the manager's data Service
and its token Secret, and kustomize the address. `actions.Actions` holds the service's
clients beside the cluster writer (`WithData`), and an action on the service needs no
writer. `pkg/data/datatest` serves the real layer and services to a test over the test's
own objects, so a ui test asserts what the manager's controllers would find; the ui's
fixture builds its actions that way.

**The ruling restated (2026-12-02, with `ui/actions/actions.go` open):** "The UI should
not use *any* kubernetes/manifest types. I.E no commonv1.MediaKindMovie no
catalogv1alpha1 - it should use simple go types that easily map to the grpc client. The
manager will handle the k8s manifests - the UI should manage friendly types that simplify
the web requests in the UI app". So an action's signature is strings, numbers and the
service's messages; logic that reads an object to write it (a standing list, a list held
to the version read, a batch held to a generation) is the service's, not the ui's.

**Moved so far** (each asked of the service through `actions.ask`, a nil service answering
`ErrNoWriter`; each family's test runs against `datatest.Serve` and reads back what the
manager's controllers would find, with the real consumer's parser where there is one):

- downloads (`downloads.go`): pause, priority, remove, resume, import, unblock --
  `DownloadService`;
- what an item is asked whatever its kind (`items.go`): monitored, refresh, delete,
  cancel delete -- **`ItemService`**, new, keyed by kind and id; a series switched on
  brings its seasons but the specials, which was the ui's rule and is now the service's;
  one season of a series -- `SeriesService.UpdateSeason`;
- searches (`search.go`): now, interactive, a season's, a comic's volume, and a grab --
  `SearchService`. The results panel is read from the service too (`ui/data.go`
  `getSearch`, `searchPanel` over `pb.Search`): the first page off the cluster reader.
  A release's `info_url` is answered for it (the link a result's title is); where a
  release is downloaded from still is not;
- scans (`scan.go`): rescan, a folder's, a rename on paper or for real, and the Unmatched
  page's assignment -- `RootFolderService.ScanRootFolder`, which gained `assign` (the
  import worker's `<kind>/<name>[/<key>]` target, read back in the tests with its
  parser);
- Live TV (`livetv.go`): a channel added, a provider refreshed, and the Channels page's
  edits and removals -- **`IptvChannelService.EditIptvChannels` and
  `RemoveIptvChannels`**, new: batches held to the generation the page read every
  channel at (`IptvChannel.generation`), checked whole before anything is written.

- the Settings page's quick edits (`settings.go`): the eight setters, each the kind's own
  `Update` with a mask of the one or two settings its row shows.

**Found on the way, and fixed in the service:**

- *A zero is not undone.* A custom resource's type marks most settings `omitempty` and
  its schema defaults an absent one, so a whole-object update written through the type
  drops a setting a person set to 0 and the default comes back (the typed-client
  defaulting trap; the ui's forms wrote maps and never met it). Fourteen settings can be
  0 and default to something else -- a quality profile's cutoff score, a transcode
  profile's priority, a subtitle profile's thresholds. `mapping.Kind.Document` writes
  those zeros out from the embedded CRD schemas (`config/crd/bases`); `settings.update`
  writes it. **Not solved for a create:** a setting left at 0 in a new object still takes
  its default, since the message cannot tell 0 from unset; making those fields
  `optional` is the fix when a form needs it.
- *A kind of no namespace.* QualityProfile, SubtitleProfile, TranscodeProfile and
  IndexerDefinition are cluster-scoped. The service names everything in its one
  namespace; the layer now drops the namespace for those kinds on every read and write
  (their scope read from the embedded CRDs), where before it leaned on the client's
  leniency and a test's client had none.
- *An update held to what was read.* A message that carries the `generation` it read
  (PlexCollection, PlexHubLayout, IptvChannel) is refused when the settings changed
  since; a version would refuse every edit made after a controller's status write.
- `ResetPlexHubLayout` makes the layout of a library that has none (the ui's action
  did), given the library.

`dataclient.Options.Origin` (the `clustarr-origin` call header) keeps the `ui` origin
label on the request objects the service makes for the ui; the lineup's origin, the one a
controller acts on, is not a caller's to claim. The ui's ClusterRole lost its writes of
searches and library scans; the manager's role gained the data service's writes of every
settings kind (`app/dataservice`'s markers). `ui.Options.Data` is the service's client
for the pages.

**No `api/*` in the ui at all (the owner, 2026-12-02, third time, with `ui/album.go`
open):** "this needs to be either the protobuf type or a derivative with standard go
types. Ensure there are **no** references to `github.com/mediactl/clustarr/api/*` in the
ui package". So a page is drawn from `pb` messages read of the service, never from a
custom resource, and never through one as a bridge. How a page moves, as the album and
artist pages did (`ui/album.go`, `ui/artist.go`, the first two off):

- its reads become calls of the service (`s.getAlbum`, `s.listAlbums` a page of 500 at a
  time), its row builders take the message, and a row redrawn after a write is the
  message read back with the written setting set on it;
- **what the page shows that the message lacks is added to the message**, not read
  around it: an item's `uid` (its artwork is served under `/art/<kind>/<uid>/<type>`),
  `state.artwork` (each image's type and digest), `state.active_download`,
  `state.grab_pending`, `state.delete_files` and `delete_add_exclusion`; a file's
  `audio_languages` (the manager's reading of the probe, `decision.AudioLanguages`),
  `markers`, a book's `page_count`, an audio track's sample rate and bit depth. A fact a
  page derived with the manager's own code is derived by the manager and carried;
- `ui/pbview.go` holds what pages drawn from messages share (an image's URL, a file's
  row), `ui/data.go` the enum-to-word helpers;
- a test of a page's own functions builds its message through `pkg/data/mapping` from
  the object the manager holds (`ui/pbtest_internal_test.go`), so a fixture is never
  written in the shape of the answer; a handler test serves the real data service over
  its fixtures (`dataOf`).

`ui/mediakind` is the ui's own names for the kinds of item (about 1,070 of the 5,000
references were `commonv1.MediaKind`). Its `Kind` is still the custom resource's type
under an alias, in that one file, so the unconverted pages keep compiling; it becomes
`string` there when the last of them has moved.

**Where it stands (2026-12-02):** drawn from messages alone: every item page and its
rows -- movie, series, season, episode, album, artist, author, book, audiobook, comic
and issue -- and the shared detail and file code (`detail.go`, `episodefile.go`,
`series.go`, `episode.go`, `episode_page.go`, `season_search.go`, `audio.go`,
`rows_bulk.go`, and the music, book and comic pages). Movie, Series and Episode are
mapped by name now (§3A), as every other kind is. What the pages drew of a custom
resource that no message carried was added to the messages: a series' and a comic's
season search (`SeasonSearchState`); a file's `undecodable_video`, `transcoded`,
`upgradeable`, its probe's `transcode_profile`, `video_encoder` and
`transcoded_elsewhere`, its transcode's `plan` (in a line) and `pool`, its subtitles'
per-language `items` and its markers' `message`. Two reads a page made of children it
does not show became calls: `ItemService.ListItemFiles` (an item's files, a container's
its children's, through their parent's index, none and `over_limit` past 500) and
`ItemService.GetItemFolder` (the root folder and the path below it a scan names, worked
out of the item and its root, the standalone book's rules with it). An audiobook's
files come in the order its parts play (the service orders them by
`catalogctx.PartNumbers`, the controller's rule, and says how many it names:
`state.file_count`). The Edit dialog reads its kind fields from messages and saves as
one typed `Update<Kind>` with a field mask; a mask may now name a part of a setting by
a dotted path (`metadata_profile.min_pages`), the rest of it kept, so an author's
filters are edited without the popularity floor the dialog has no control for. A
series switched on in it goes through `SetItemMonitored`, the seasons rule's one home.
An image set is `ItemService.ApplyImageSet` (the YAML read, the item's entry chosen and
merged with what it keeps, in the manager); the MediUX choice is a masked update of
`image_set` and `image_set_id`. Live TV (channels, sources, guide) reads IptvProvider
and IptvChannel messages in the namespace the ui serves (`ChannelPlexMatch` gained OFF
and NO_LINEUP, which read as unspecified before). The Collections and Hubs pages hold
`PlexCollection` and `PlexHubLayout` messages: `pkg/plexfilter` (only the ui uses it)
describes and checks the message; a collection is written whole held to the generation
the editor read; a hub edit reads the layout of the service, applies itself and writes
the hubs alone held to the generation that read found; a reset is stamped by the
manager, and the layout's message says when one was asked (`state.reset_requested`).
Add New creates through the typed `Create<Kind>` calls (the item named as import names
it, an existing one answered as existing), reads its root folders and profiles of the
service, and checks a pinned folder against the items of the service; the ui is one
namespace's, the data service's, so a root folder of another is none of its. The
settings forms (2026-12-02, §6 item 2 decided: the schema is served) draw each kind
from `SettingsFormService.GetSettingsForm`: the kind's settings by their CRD names,
types, enums (each word paired with the message's value), bounds and defaults, each
paired with the message field that carries it (`pkg/data/mapping.SettingsForms`, built
from the CRD schema, the Go spec type and the message descriptor together; a setting no
message field carries is left out, and an object reference the message holds as its
name is marked `reference`). The ui keeps its form engine and overlay (`ui/forms`, paths
by CRD name) and converts a spec to the message and back by that tree (`ui/schema`
`ToSpec`, `FromSpec`, and `Mask`, which turns an edit's diff into a field mask); every
write is the kind's typed `Create`/`Update`/`Delete`, sent through one helper over the
kinds' uniform requests (`ui/actions/config.go`), with `validate_only` -- the check
before any Secret is written -- on each create and update request. Secrets are
`SecretService.WriteSecret`: made labelled with the caller's origin, written into by a
JSON patch that tests that label first, never read; the manager is now the only writer
of a Secret. Every object the service creates carries the caller's origin label and is
refused a name the apiserver would refuse. No file under `ui/` calls a client's
`Create`, `Patch` or `Delete` any more (`TestUINeverWrites` bans them everywhere). No
file is left on the ratchet (after the projection, the Plex provider and the wiring, below). Left, in the order they depend on each other:

- the projection (library, activity, dashboard) -- **built 2026-12-02**: the round
  reads `ui/mirror` (the items, files, scans, import lists and root folders), driven by
  the mirror's changes; an unwatched mirror lists every round. Nothing read the
  pipeline stages since the pipeline page went (2026-11-10), so they were not ported:
  a card takes its kind, title and id from its item's message. What the pages read
  that the messages lacked was added: a grab's uid, the episodes or issues it covers
  and its import (`DownloadImport`); a file's uid, creation, probe hash, transcode plan
  time, class and profile tag (a pre-phase result maps to SUCCEEDED), its markers'
  fetch and analysis times and a subtitle's dispatch, last attempt and download times;
  an item's generation and a condition's observed generation; the file an item names
  (`state.file`). `--pipeline-history` is accepted and ignored until the chart stops
  passing it (it does from this change). The ui is one namespace's: an item of another
  is on no page. The decision, as made: **list-and-watch
  in the ui**, not aggregate calls in the manager: the owner's ruling of that day keeps
  the manager's CPU for reconciling (500m stands, heavy work moves out), and the
  projection is a whole-catalogue computation every few seconds. `ui/mirror` (built,
  48635c17) holds the service's messages of the kinds the pages read -- listed once
  after the watch is in place, then followed by `EventService.Watch`, re-listed where
  no watch can be had -- and the projection computes from it. The manager lists once
  per ui start and streams the changes. The order: the stage logic (`pkg/pipeline`,
  which only the ui uses) ported into `ui/projection` over messages, with what it needs
  added to them (a condition's observed generation and an item's generation, for
  "metadata synced"); the library cards (`describeLibraryItem`) over each kind's
  message, `LibraryItem.Ref` a plain namespace and name, `Ratings` the messages'; the
  related index, the download rows (`DownloadRow.Entry` the message's entry), activity,
  the dashboard, the import lists and the unmatched files over the mirror; the round
  driven by the mirror's changes; then the views and handlers, and `pkg/pipeline`
  deleted;
- the Plex provider (`ui/plex`) -- **built 2026-12-02**: its index
  (`projection.IndexOf`) is built from the mirror's messages of one namespace, memoised
  for `IndexTTL` as before; every lookup is by uid or id as a string, an episode's
  series and an album's or audiobook's owner by the name the message says. A track
  says the file that holds it (`Track.file`) and an audiobook the files of its parts
  in order (`AudiobookState.files`): the by-file match places a file the importer gave
  no recording or part index by them. The art handlers (`ui/art*.go`) take a kind, a
  uid and an image type as words (`events.ArtworkKeyOf`, `extended.KeyOf`);
- the wiring -- **built 2026-12-02**: `ui/reader.go`, `Options.Reader` and
  `Options.WaitForSync` are gone (/readyz waits for the first projection round, which
  lists the service unless the mirror already holds a full listing); `internal/cli/ui`
  builds no cluster reader, opens no library store (`--library-dsn` is accepted and
  ignored; the chart and kustomize no longer give the ui `CLUSTARR_LIBRARY_DSN`) and logs
  what it does before the bootstrap through a logger of its own options on the context;
  `mediakind.Kind` is a plain word, and a bus request takes it through `schema.KindOf`
  (`release.ParseKind` takes any string kind). The tests keep building the manager's
  objects (`ui/fixtures_cluster_test.go`: the scheme and the child indexes the service
  selects by). **Owed:** the ui's database role -- `library.ui.role`, which the manager's
  migration still grants (`--library-ui-role`) -- is dropped in the deploy that removes it.
- the Plex users (PlexUser, PlexInvite, PlexSharing; the 2026-12-02 plex users design),
  built that day on the ui's own client in main's checkout and moved here before main
  took the branch -- **built 2026-12-02**: three services in `plex.proto`, every field by
  name (a kind with no status, PlexInvite, is held to its message too), the manager's
  role carrying their writes; the Users page and `/join/{code}` read and write through
  them, an invite's uses counted by the users' `spec.invite` (its label dropped).

The tests of the ui still build their fixtures as custom resources (107 test files):
those are the manager's objects, which the test serves through the real data service
or maps through `pkg/data/mapping`, so the page under test reads what the manager
would send it. They are the one place `api/*` stays in the tree under `ui/`.

**Bridges that go with their pages:** a handler that redraws a row after a write (an
episode, album, book or issue toggle, a season header, a channel) draws it from the
cluster reader's copy with the written settings set on it, since that copy may not have
seen the write. Each goes when its page reads the service.

**Still on the cluster writer in `ui/actions`** (100 files on the ratchet, 2026-12-02):

- *add, edit, artwork and the image-set policy*: they set fields Movie and Series leave
  unmapped (§3A). First: map Movie and Series by name, as every other kind is.
- *the Plex collections and hub layouts*: the service's side is ready (above). The pages
  (`ui/collections.go`, `collections_form.go`, `hubs.go`, `bulk.go`, and
  `pkg/plexfilter` under them) build a custom resource's spec from the form: they are
  rewritten over `pb.PlexCollection` and `pb.PlexHubLayout`, about 2,100 lines with the
  two action files, read through the service at the same time.
- *the generic settings forms*: moved (above). **Done 2026-12-02:** `ui/actions` holds
  no cluster writer (`actions.New(Data)`; no `Writer`, `Grants` or field manager),
  cmd/ui builds none (and no store writer, `seenWrites`, is left), and the ui's role
  (`config/rbac/ui_role.yaml` and the chart's copy) grants reads alone, which
  `TestUIRoleGrantsOnlyReads` holds; ui/actions imports no API type. The reads go
  with the Plex provider and the wiring; the ui's database role keeps its grants
  until the DSN goes.

**Owed with them:** an envtest of the data service's writes on a real apiserver (the
ui's own, `TestUIManagerNeverOwnsStatus` and the settings one, went with the actions they
covered): that `clustarr-api` owns exactly the leaves it wrote and never status, that a
zero written out survives the schema's defaulting, and that a cluster-scoped kind is
read and written by name alone.

**The order of the rest, and what each needs of the API first:**

1. **The other actions** (`ui/actions`, 16 files): each is one or two calls that exist --
   search, refresh, delete, monitored, edit, add, scan, the settings kinds' create,
   update and delete, hub layouts, Live TV channels. Needs: manual assignment of an
   unmatched file (a scan with an import target), bulk edits as one call, and the fields
   Movie and Series leave unmapped that the edit forms set (§3A).
2. **The settings pages** (`ui/settings*.go`, `ui/forms`, `ui/schema`): today a form is
   drawn from a kind's OpenAPI schema and posts a custom resource's spec. It becomes a
   form over a kind's message; the schema-driven drawing either reads the message's
   descriptor or is written out per kind.
3. **Item pages** (detail, series, episode, album, book, audiobook, comic, issue): a Get
   with files and the child lists the API has. Needs the unmapped Movie and Series
   fields, an item's history and its transfer's live progress (records the ui reads from
   the bus today).
4. **The library, activity and dashboard** (`ui/projection`, the "massive cache"): the
   grid becomes paged `List`s with the fields a tile shows, the counts and facets
   aggregate calls the manager answers, and live pages follow `EventService.Watch`. This
   is what frees the ui's memory, and it needs new calls: a library index (a tile's
   fields for every kind, filterable), activity rows by phase, and the dashboard's
   totals.
5. **The Plex provider** (`ui/plex`): Plex Media Server's metadata requests, answered
   today from the same cache. Each becomes lookups by Plex id, provider id and name,
   which the layer's indexes serve; the calls for them are not written.
6. **The wiring** (`internal/cli/ui`): the cluster reader, `libview`, the DSN and the
   writer are deleted last.

**Open:** the ui also holds a bus connection -- the artwork and Live TV object stores
behind `/art`, three metadata requests, and the transfer, import and trailer records.
"Only the grpc client" read strictly takes those too, which would have the data service
serve artwork bytes; the ruling's words are about Kubernetes clients and custom
resources, so the bus stays until the owner says otherwise.

## 7. The agents (phase 2): a task carries what its job reads

A kind a person declares stays a custom resource: `kubectl` and the apiserver's
validation, RBAC and field ownership are its interface (ADR-0024). What changes is how an
agent comes by what it reads of one (owner, 2026-12-02: an agent should be given "exactly
what's needed for the job via JetStream queue messages").

### 7.1 No mirror of the custom resources on the bus

The first plan here published every custom-resource change, with the whole object, to a
bucket an agent followed in place of an informer, and the first slice built it
(`clustarr-objects`, a leader's publisher, a reader, the trailers agent on it). The owner
asked whether it was needed (2026-12-02: "Can't we pass a json object in the queue
message with a trimmed set of fields - only those the agent needs per job? Then the agent
can ack and the controller will have a response"). It was not: its one reader took nine
small fields of an item, and to hand it those the leader listed and watched every Movie
and Series and kept a second copy of each on the bus. The bucket, the publisher and
`pkg/data/objbus` are deleted. The manager's lifecycles keep their watches of the custom
resources; what a consumer of changes outside the manager needs is `EventService.Watch`
(§5).

### 7.2 An agent reads nothing: its task carries what the job needs

Today every agent holds informers of the custom resources its role may read, and four
(catalog, events, import, metadata) also open the library store:

| Agent | Custom resources it reads today |
| --- | --- |
| catalog | Movie, Series, Artist, Author, Comic, Search, QualityProfile, OverlayProfile |
| events | Movie, Series, Artist, Author, Comic, QualityProfile |
| import | the five item kinds, RootFolder, LibraryScan, ImportList, QualityProfile |
| metadata | the five item kinds, MetadataProvider |
| index | Indexer, IndexerDefinition, IndexerProxy |
| caption | SubtitleProfile, SubtitleProvider |
| trailers | none (§7.3) |
| engines | DownloadClient |

The rule for each: **the manager decides, and the task it publishes carries exactly the
fields the job reads**, with nothing else of the object; the agent does the job, writes
its answer in a record, and acks. The manager reads the answer from the record, which
names its item so the record wakes that item's pass (an ack alone tells JetStream the
message is done; it tells the manager nothing). A message is bounded by JetStream's
payload limit: it carries the fields a job reads, never a whole Series with its episodes.

Reads that are not yet shaped like a job become one of these:

1. **A sweep an agent runs over a kind** (the trailers sweep, the RSS matcher's wanted
   items, a root scan's candidates) becomes tasks the manager dispatches per item, from
   the pass of that item it already makes, or a trimmed set (ids, titles, years, profile)
   the task carries.
2. **Standing configuration** (an indexer and its definition, a provider, a download
   client's settings) rides the task that needs it. A long-lived client that needs it
   before any task exists (an engine at its start) asks the manager for it; this case is
   not designed yet.

Secrets are not carried: a credential stays a `get` of its Secret by the agent that uses
it, as now.

With that an agent opens neither the apiserver (but for its Secrets) nor the database,
which SQLite needs of every process but the manager (§8).

### 7.3 As built: the trailers agent (2026-12-02, on `feat/data-service`)

- **The decision is the manager's**: the remediation loop's `trailers` stage
  (`app/remediation/trailers`, for Movie and Series, registered with `--trailers`, which
  the chart sets where `agents.trailers.enabled`). A pass plans with
  `app/catalog/trailerplan`: an item that is monitored or holds a file, whose metadata is
  there and whose root folder's path is known, is owed a look when it has no record or its
  record's decision has lapsed (`trailers.Entry.DueAt`: a failed fetch's retry, Plex's and
  the providers' rechecks, and a ready file's verification every six hours). The loop
  keeps each item's next due time on its progress row, so the schedule survives a restart.
- **The task** (`schema.TrailerLookTask`, on `clustarr.work.catalog.trailers.look.<kind>.<uid>`,
  consumer `trailers-look` on the catalog work stream): the item's reference, the ids the
  providers are asked by, the Plex ids whose extras are asked for first, and the root
  folder's path. A look is admitted through the dispatch ledger, so a library with no
  trailers yet is asked for a few at a time; its Msg-Id names the decision it is owed for
  and the two-hour lapse it is asked in, so a look asked again while it is out is absorbed.
- **The agent** (`app/trailers/agent`, `Looker`) is that consumer's handler and nothing
  else: no informer, no sweep, no timer but a heartbeat. It checks the record still wants
  a look, looks (Plex's extras, the providers' videos, the fetch), writes the record with
  the item's reference, and acks. A look it could not decide is delivered again on the
  consumer's backoff; a task naming a root off the media volume is dead-lettered.
- **The answer** is the record in `clustarr-trailers`, as before, now naming its item: the
  stage's record source wakes the item, the look's slot is freed, and the item is planned
  next when the record lapses.
- **Gone items**: a deleted item is passed by no stage, so the leader compares the
  records' keys with the Movies and Series in its cache once an hour
  (`trailers.Forgetter`) and publishes a `TrailerForgetTask` for each record whose item is
  gone, with every root folder's path; the agent removes the file (only from a root's
  trailers directory on the media volume) and the record. A library that reads as empty
  asks nothing.

What it costs, and what is not done: adding a stage raises every item kind's planners
version, so the first start after it is deployed passes every item key once, at the
pacer's bounded rate. A ready trailer's verification is now a task and a record write
every six hours for each (it was a `stat` in the agent's own sweep). The agent's
ClusterRole still renders, unused. An item that becomes wanted only by a change the loop
itself wrote (a first file on an unmonitored item) is not looked at until its next pass.
The stage's admission, and the whole exchange, have run on the in-memory bus and never on
NATS or a cluster. The other agents are untouched.

## 8. SQLite (phase 4)

`pkg/library`'s SQL is PostgreSQL's today: `jsonb` operators, a PL/pgSQL trigger,
`LISTEN/NOTIFY`, row locks, roles. The pivot is a dialect inside `pkg/library`, chosen by
the DSN's scheme: the JSON path, object and containment expressions; the stamp trigger;
the notifier (in process for SQLite, which one process opens); the row lock
(`BEGIN IMMEDIATE`); no roles. The driver is `modernc.org/sqlite`, which the release
index already uses and which keeps the manager static (a guard forbids the manager
that driver today, as the release index's storage: phase 4 lifts it for the store). The suites that pin behaviour
(`contract_test.go`, the differential tests) run on both. With SQLite only the manager
opens the file, which is the reason every other process must stop opening the database
first: the agents by phase 2 (§7.2), the ui by phase 3.

## 9. Phases

| Phase | What | State |
| --- | --- | --- |
| 1 | `pkg/data` (the byte face over the existing store and byte cache), the typed services of `clustarr.v1` in the manager (§3A: every kind, and `Watch`) and `dataclient`, the chart's port, Service and token | built on `feat/data-service`; not run against a cluster |
| 2 | agents handed what a job reads in its task's message, answering in a record (§7.2); no informer and no database in an agent | begun (§7.3): the trailers agent. A first slice that mirrored custom resources on the bus was built and deleted (§7.1) |
| 3 | the ui on `dataclient` alone: no Kubernetes client, no custom-resource type, no database (§6); the projection as queries, `Watch` for live pages | built 2026-12-02 (§6): no file of the ui imports a Kubernetes client, an API type or the store, and `cmd/ui` links no client of the cluster or the database; the projection is list-and-watch in the ui (`ui/mirror`), not queries. Owed: the ui's database role, and an envtest of the service's writes on a real apiserver |
| 4 | the SQLite dialect | designed (§8) |
| 5 | library-kind change signals on the bus, for cluster-plex | designed (§5) |

Each phase is deployable on its own. Phase 1 changes no read or write the manager makes:
it adds a face to what is there.

## 10. What phase 1 does not do

- The ui is untouched: it still holds `libview` and its cache. Moving its reads to the
  wire before the projection is rewritten would send every MediaFile over gRPC on each
  projection round.
- A custom resource is served from the manager's informer cache: a search, a filter and
  an order of one are computed in memory, over the whole kind.
- `Watch` does not resume from a version, and a replica that is not the leader answers a
  library Get from the store, not the cache (its kinds are armed by the leader's feeds
  alone, as before).
- Secrets are not served: the ui's one Secret write moves in phase 3, as a create or
  patch of a Secret in the release's namespace and nothing else.
