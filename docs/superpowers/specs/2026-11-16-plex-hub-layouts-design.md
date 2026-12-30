# Plex hub layouts

Design of record, 2026-11-16. The clustarr half; cluster-plex's controller is
built from the same contract in its own repository.

## The request

Owner, 2026-11-16:

> Rename the Plex libraries from "Clustarr Movies" and "Clustarr TV" to
> "Movies" and "TV Shows". Add a mechanism for managing "Hubs" within the
> libraries - including collections, sorting, and everything available from
> the provided Plex Web UI image. We should also be able to control the
> "Library Recommended", "Home", and "Friends' Home" options directly from
> the collection UI.

The image was Plex Web's Settings > Manage > Libraries > "Manage
Recommendations": per library an ordered, drag-sortable list of hubs --
Plex's own ("Recently Released Movies", "Top Movies in (Genre)", "Seasonal
Movies") and collection hubs ("A24", "Pixar") -- each with three checkboxes
(Library Recommended, Home, Friends' Home), and "Reset Customization" per
library.

## 1. The contract: `PlexHubLayout`

`catalog.clustarr.io/v1alpha1`, namespaced, short name `phub`, one per Plex
library. As with a PlexCollection
(`2026-11-10-plex-collections-design.md`, option A): its spec is the UI's,
kubectl's or Terraform's; its status is cluster-plex's alone, under field
manager `cluster-plex`; clustarr's manager never reconciles or writes it.
It has **no finalizer**: deleting a layout leaves Plex's hubs as they are.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexHubLayout
metadata:
  name: movies
  namespace: clustarr-system
  annotations:
    catalog.clustarr.io/hubs-reset: "2026-11-16T21:00:00Z"   # optional, a nonce
spec:
  library: Movies                 # required, MinLength 1, immutable
  hubs:                           # optional, atomic list, MaxItems 100
    - identifier: movie.recentlyreleased   # exactly one of identifier,
      libraryRecommended: true             # collection, collectionTitle
      home: true                           # the three booleans are required
      friendsHome: false
    - collection: the-up-collection        # a PlexCollection of the namespace
      libraryRecommended: true
      home: false
      friendsHome: false
    - collectionTitle: A24                 # a Plex collection no resource manages
      libraryRecommended: true
      home: true
      friendsHome: false
status:                           # cluster-plex's
  observedGeneration: 3
  sectionKey: "1"
  resetHandled: "2026-11-16T21:00:00Z"
  hubs:                           # Plex's whole list, in Plex's order; MaxItems 200
    - identifier: movie.recentlyreleased   # required
      title: Recently Released Movies      # MaxLength 256
      kind: builtin                        # builtin | collection, required
      libraryRecommended: true             # the three booleans are always sent
      home: true
      friendsHome: false
    - identifier: custom.collection.1.77
      title: The Up Collection
      kind: collection
      collection: the-up-collection        # when a PlexCollection holds it
      ratingKey: "77"
      libraryRecommended: true
      home: false
      friendsHome: false
  conditions:                     # MaxItems 8; cluster-plex sets Ready
    - type: Ready
      status: "True"
      reason: Synced
```

Rules the CRD holds (CEL, checked offline against apiextensions-apiserver
v0.37.0's validator, which compiles them and enforces the cost budget; no
envtest ran):

- `spec.library` is immutable. Nothing validates the title: cluster-plex
  also takes a library's former title (below).
- A hub entry is exactly one of `identifier`, `collection`,
  `collectionTitle` (`identifier` and `collection` at most 253 characters,
  `collectionTitle` 256).
- An identifier, a collection and a collection title are each listed once.

Semantics, which are cluster-plex's to carry out:

- The listed hubs come first, in the spec's order. A hub of the library
  the spec does not list keeps Plex's relative order after them, and its
  visibility.
- A `collection` entry whose collection has no hub yet gets one created.
- A collection a layout lists takes its visibility from the layout, not
  from PlexCollection `spec.visibility`, which still holds for a collection
  no layout lists.
- **Reset.** The annotation `catalog.clustarr.io/hubs-reset`
  (`catalogv1alpha1.AnnotationPlexHubsReset`), an RFC 3339 time read as a
  nonce, asks for Plex Web's "Reset Customization" once: cluster-plex resets
  when the value differs from `status.resetHandled`, and records it there.
- An empty `spec.hubs` changes nothing in Plex; the layout then only has
  cluster-plex report the library's hubs.

## 2. The library names

The chart's cluster-plex libraries are `Movies` and `TV Shows`, each with
`formerNames` (`[Clustarr Movies]`, `[Clustarr TV]`), which cluster-plex
reads to rename the section it made under the old title and to resolve a
PlexCollection or PlexHubLayout that still names it. The metadata
providers' own titles (`ui/plex/provider.go`) are not the libraries' and
stay. **The pinned cluster-plex dependency must be one that reads
`formerNames`**: an older chart ignores the key and would make two new,
empty sections.

## 3. The ui

Every write is in `ui/actions/plexhublayout.go`, under field manager
`clustarr-ui`; the ui role gains create, patch and delete on
`plexhublayouts` and reads it with the rest of the group.

- `HubRows(layout)` is the order both the page and the writes use: the
  spec's entries, then the hubs `status.hubs` reports that the spec does
  not list, in Plex's order. A listed row shows the spec's flags, an
  unlisted one Plex's.
- `EditHubs(layout, edit)` is the `spec.hubs` an edit leaves: a flag set, a
  move to a position, a collection added, an entry removed. **A hub the
  spec does not list yet is materialised first**, with every row ahead of it
  (and up to the position a move reaches), each carrying Plex's flags, so
  the order shown and the other rows' visibility survive the write. The
  rows after it stay unlisted, which keeps them in Plex's order behind the
  listed ones.
- `EditPlexHubLayout` reads the layout through the apiserver (not the
  page's cache, so two quick edits build on one another) and sends one JSON
  patch: a test of `metadata.generation`, then `spec.hubs` whole. A layout
  that does not exist is created, named `PlexHubLayoutName(library)`
  ("tv-shows"; `hubs-<hash>` for a title with no Latin letter or digit).
- `ResetPlexHubLayout` is one merge patch: the annotation set to now and
  `spec.hubs` cleared, or the layout would put back what the reset undid.

**The Hubs page** (`/library/hubs`, Library sub-menu after Collections;
`ui/hubs.go`, `ui/views/hubs.templ`) has a section a library: the distinct
libraries of the layouts and of the PlexCollections. Each row has its kind
badge, title, three switches, up and down, and a remove for a listed entry;
the header has "Add collection" (the library's PlexCollections no row
shows) and "Reset customization" behind an alert dialog. A switch, a move
and a remove answer into `#action-status` with a toast and, out of band,
the library's rows drawn again from the layout the write returned. Adding,
resetting and "Manage hubs" (which creates the empty layout of a library
none holds, so cluster-plex reports its hubs) are form posts that redirect
to the page. A section waiting on cluster-plex's first report, or on a
reset, asks for itself every 5 s. A Ready condition that is not True shows
its message.

**The Collections list** carries three switches per collection
(`views.CollectionHubFlags`), showing the collection's entry in its
library's layout, else what Plex reports for its hub, else its own
`spec.visibility`. A switch writes the library's layout (creating it, and
the entry, as above). The editor keeps `spec.visibility` and says the hub
switches take precedence once a layout lists the collection.

## 4. Rulings where the request was silent

1. A status hub is listed under the name the spec would use for it: a
   built-in hub by `identifier`, a collection's by the PlexCollection that
   holds it, else by `collectionTitle`.
2. A collection added from the page that Plex shows no hub for starts on
   Library Recommended alone; one added by a switch starts with that flag
   alone.
3. Adding a collection lists every hub ahead of it, since it goes last.
4. More than 100 hubs to list is refused, naming the count.
5. "Remove" drops the spec entry only; the hub stays Plex's.
6. The reset is not generation-tested: it discards the spec's hubs anyway.
7. Two layouts of one library in a namespace: the first by name stands in
   the ui. Nothing refuses the second.
8. The ui role has `delete` on the kind and `ui/actions` has
   `DeletePlexHubLayout`, but no page offers it yet.
9. Reordering is by up and down buttons; drag and drop was not built.
10. The samples and `pkg/plexfilter`'s reference specs name the new
    library titles; the ui's own test fixtures keep the old ones, which are
    only strings there.

## 5. As built (2026-11-16)

Built as above in clustarr, not deployed, not seen in a browser, and never
run against cluster-plex's controller, which was written at the same time.
Unit tests cover the order and materialise logic, the writes against a fake
client, and the handlers; the CRD's CEL rules were validated offline only.
Open: the chart's cluster-plex dependency version; a browser pass of the
page (the out-of-band row swap, the select and the alert dialog); a
`pkg/crdcheck` envtest of the CEL rules in the final envtest run.

## 6. The recommended entry: one hub for a library's recommended collections (2026-12-30)

Owner, 2026-12-29: "Can we manage the position on home for *all*
recommended and apply to each collection instead of adding entries for each
generated recommended collection?", then "Go ahead with the new field as
well as the recommended placement for recommended. The result should be a
combined \"Hub\" for each library i.e \"Recommended Movies\",
\"Recommended Shows\", etc". The recommender (its design, 2026-12-16)
keeps a collection a person and a row, and they come and go with every
turn; an entry a collection would be dozens of entries that are wrong by
the next day. cluster-plex's half is its design's §8.

**The titles in Plex stay as they are.** The owner, asked on 2026-12-30,
also wanted each person's own collection to read "Recommended Movies" in
Plex, and, told that cluster-plex keeps one PlexCollection of a title in a
library, said "Check Plex first, then build". The check (a real PMS
1.43.5; cluster-plex's `TestLiveANormalCollectionIsItsTitle`) found the
rule is Plex's: two normal collections of one title in a library share one
list of members, and a rename to a held title is refused. So a declaration
for `everyone` keeps `{name}` in its title, and the one name a library's
recommendations have in common is this row's on the Hubs page. Two smart
collections of one title do stay apart, at the cost of the ranking (Plex
sorts a filter's films itself); that would be another kind of recommended
collection and was not built (`docs/claude/status.md` has the check).

**How "a combined Hub" was read.** Plex has no hub that holds other hubs: a
hub is one collection's row. So the combined hub is one entry in the layout
and one row on the Hubs page, titled for the library; behind it stand all
of the library's recommended collections, kept together at that place. A
collection's title in Plex is unchanged, and a person still sees only their
own rows (each row's label and visibility are the recommender's).

**The contract.** `spec.hubs[]` gains `recommended` (bool). An entry is
exactly one of `identifier`, `collection`, `collectionTitle` and
`recommended: true`; the recommended entry's three booleans are false (it
gives a place only: each collection behind it is shown where its own
`spec.visibility` says, which the recommender keeps per person); a layout
holds it at most once. Three CEL rules say so, and
`TestPlexHubLayoutEntryCEL` (`pkg/crdcheck`, an envtest) holds them:
twelve layouts, nine refused each with its rule's message.
`status.hubs[]` gains `recommended`: cluster-plex marks every recommender's
hub, listed or not. The data service carries both (`plex.proto`:
`PlexHubEntry.recommended = 7`, `PlexHubState.recommended = 9`).

**Which collections, and their order** are cluster-plex's (its §8): every
PlexCollection of the library with `spec.recommended`, and every row
collection (label `clustarr.io/recommend-family`), that holds a Plex
collection with a hub; each person's own, oldest first, then its rows as
`status.recommended.rows` orders them. One named by a `collection` entry of
its own is that entry's.

**The ui** (`ui/actions/plexhublayout.go`, `ui/hubs.go`,
`ui/views/hubs.templ`). `HubRows` folds every status hub marked
`recommended`, and not taken by an entry of its own, into one row (key
`group:recommended`): at the layout's recommended entry when it has one,
else where the first of them stands in Plex's order, shown "Plex's own" as
any unlisted hub. The row's title is the library's declaration for
everyone up to its `{name}` ("Recommended Shows for {name}" reads
"Recommended Shows"), else "Recommended" and the library's title
(`Server.recommendedHubTitle`). It has no switches: its three cells are one
that says each row shows where its own collection says, and "Show rows"
opens a sheet of the collections behind it with where each shows. Moving
it writes one `{recommended: true}` entry (an unlisted one is materialised
first, as any hub is); removing it leaves the collections in Plex's order;
"Add collection" offers it once, while no row is it, and offers none of the
recommender's collections one by one. A switch on one of those collections
(the Collections page) still gives that collection an entry of its own,
with Plex's flags, as it did before: it then leaves the group.

**As built.** `api/catalog/v1alpha1/plexhublayout_types.go`, the CRD and
apply configurations, `proto/clustarr/v1/plex.proto` and `pkg/data/pb`,
the three ui files and the sample
(`config/samples/catalog_v1alpha1_plexhublayout_movies.yaml`). Tests, each
falsified: `ui/actions` TestTheRecommendersHubsAreOneRow,
TestMovingTheRecommendedHubListsOneEntryAndNoCollection,
TestTheRecommendedHubHasNoSwitch,
TestASwitchOnOneOfTheRecommendedHubsCollectionsGivesItAnEntryOfItsOwn,
TestAddAndRemoveTheRecommendedHub; `ui`
TestTheHubsPageShowsTheRecommendedCollectionsAsOneHub,
TestMovingTheRecommendedHubWritesOneEntry,
TestTheRecommendedHubIsOfferedWhileNoRowIsIt; `pkg/crdcheck`
TestPlexHubLayoutEntryCEL (which closes §5's open envtest of the CEL
rules for this kind's entry). Seen in headless Chromium on the preview rig
(`ui/preview_harness_test.go`: a real API server admitting the layouts, the
data service and the ui in process) over three libraries: listed second
(Movies), unlisted (TV Shows) and a hand-declared collection with no
declaration for everyone (Anime, the fallback title).

**Order of a roll.** The CRD first (server-side apply refuses a status
field the schema does not declare), then cluster-plex and the ui with the
manager's data service in either order, and the layouts' entry last. An
older cluster-plex skips the entry with `InvalidEntry` and applies the
rest. An older ui and data service do not know the field: they show the
entry as a row without a name, and any edit of that layout from the Hubs or
Collections page writes the entry back without it, which the CRD refuses.
So no layout takes the entry before the ui and manager are rolled.

**On talos (2026-12-30), live at Helm revision 897.** The CRD at 03:50Z,
the Plex pods on cluster-plex `3f6094d` at 04:30Z, the manager and ui on
`sha-db7a746` at 04:35Z, and the entry second in `movies`, `tv-shows` and
`anime` at 04:36Z: each read "applied to Plex: order" within six seconds,
and Plex's own managed-hub lists have the recommender's hubs in one block
at places 1 to 7, 1 to 7 and 1 to 8 after Recently Added, every hub's
visibility as its collection's. Before the roll, a read-only run of
cluster-plex's new sync over talos's layouts, collections and Plex's hub
lists, its writes kept in memory, made no write with the layouts as they
are and 8, 7 and 8 moves (order only) with the entry second in Movies, TV
Shows and Anime. `docs/claude/status.md` has what the two rolls carried
besides this.

**On kind (2026-12-30).** The clustarr half on the CI image
(`sha-db7a746`): the page's one row and a move writing one entry, through
the chart's ui and data service. The status was written by hand in
cluster-plex's stead, which the rig does not run.

