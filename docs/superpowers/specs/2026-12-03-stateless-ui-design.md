# The ui serves pages and holds nothing: design

Date: 2026-12-03. Owner: "The UI should only be a service for sending htmx pages to
the web app - it should be calling standard grpc endpoints, it should not modify the
data it retrieves, and it should not be caching. The other layers are supposed to
provide a framework where the UI's sole responsibility is to serve web pages and
remote data." Decisions of the same day: the page-shaped queries are the data
service's, answered by SQL in the library store where the data lives; the Plex
provider stays in the ui, stateless; artwork is served straight from S3.

This reverses the 2026-12-02 choice of list-and-watch in the ui (design of the data
service, §6), which kept the manager's CPU for reconciling by moving the whole
library into the ui.

## What the ui holds and computes today (talos, sha-50f7a97)

| Holder | What | Cost |
| --- | --- | --- |
| `ui/mirror` | every Movie, Series, Episode, MediaFile, Album, Artist, Author, Book, Audiobook, Comic, Issue, LibraryScan, ImportList and RootFolder, decoded | 247 MiB live (wire 77 MiB), a full list at every start |
| `ui/projection` | the library's cards, the download rows, the dashboard, the activity pages, unmatched, import lists, recomputed from the mirror on every change while a stream is open | 75% of the ui's CPU (clustarr-12's profile: bursts of 200-700m every 5 s with a library page open) |
| `projection.Index` + `IndexMemo` | the Plex provider's lookups (uid, TMDB/TVDB/IMDb/Plex id, file name, a show's episodes, music) over the mirror, rebuilt every 5 s under Plex | per Plex window |
| `objindex.Index` (`artIndex`) | the artwork store's index, about 49,000 records | in memory, followed |
| `artCache` | /art's image bytes | 64 MiB |
| `liveTVStore` | decoded playlists, guides and lineups | per provider |

The pod rests at 520-630 MiB and takes 60-200 s to be ready (its start lists the
library through the manager, which serves it at its 500m limit).

## The rule

1. **No copy.** The ui keeps no message beyond the request that read it: no mirror,
   index, memo or byte cache, at package level or on the Server.
2. **No computation over a collection.** Filtering, sorting, searching, paging,
   counting and joining (an item's files, a series' episodes) are the data service's.
   The ui maps a message's fields to a view's (formatting a date, a size, a word),
   one message at a time.
3. **Live pages follow, they do not recompute.** A stream opens a `Watch` selected to
   what its page shows; an event re-reads the one object it names and swaps its
   fragment (htmx out-of-band). Nothing is rebuilt for a change elsewhere.
4. **A request costs a page.** Every call the ui makes is bounded by what one page
   shows (a page of cards, one item and its children, one lookup).

Held by guards (§Guards) and by a memory budget on the e2e cluster.

## The framework below: what the data service gains

The layer already pushes a query down for the library kinds (`pkg/library`
`RowQuery`: field selectors, `Where` matches, search, `OrderBy`, `Limit`/`Continue`,
`Mask`, `CountRows`) and reads the custom resources from the manager's cache, which
it holds for reconciling anyway. The services expose little of it: a list takes a
page token and one or two filters. The additions, all in `proto/clustarr/v1`:

- **Lists take a query.** Every `List*Request` of an item kind and of files gains
  `filter` (the kind's filters as words: monitored, missing, wanted, transcoding,
  ...), `order_by`, `search` and `read_mask`. The service turns each into a `Match`,
  an `Order` and a `Mask`; an unknown word is `InvalidArgument`.
- **`LibraryService.QueryLibrary`** (tab, filter, sort, search, page): the library
  page's cards, each a `LibraryCard` holding only what a card shows (title, year,
  poster URL, status word, profile, the sort key's value, the file facts the card
  shows). Every sort key the page offers (title, year, profile, status, added, size,
  rating, runtime, released, network, next/previous airing or release, episodes) is
  a field an item's status carries, written by its controller: what the projection
  derives today from the files and children (size on disk, episode and file counts,
  the status word) moves into the item's status, so the query orders by a column.
- **`LibraryService.Summary`**: the dashboard's counts, grouped in SQL (`COUNT ...
  GROUP BY` on the store, a count over the cache for the custom resources), and the
  markers', subtitles' and transcodes' totals the dashboard shows.
- **Activity** is `ListFiles` with a filter (transcoding, queued, failed; subtitles
  wanted; markers missing) and `ListDownloads` with one (active, failed).
- **Lookups** (`ItemService.Lookup`): by uid; by an external id (tmdb, tvdb, imdb,
  musicbrainz, asin) and kind; by a Plex id; by a file name's tail (indexed on the
  base name); "is it in the library" for the add pages. Each is an index: an
  expression index on the store's table, a field index on the manager's cache.
- **Children** are the existing selected lists (a series' episodes, an artist's
  albums, an author's books, a comic's issues), with `read_mask`.

The manager's cost per call is a page or a lookup decoded and encoded, not the
library. Measured after each phase: the manager's CPU, and `clustarr_data_request_
duration_seconds` per method.

## The ui after

- Every page handler calls the service for what it shows and renders it. The 37
  reads of `Options.Library` (detail pages finding neighbours, the add pages' "in
  library", bulk edits) become a `Get`, a selected list or a `Lookup`.
- Streams: `/events/library` follows `Watch` with the page's kind and re-renders the
  changed card; the dashboard's and activity's streams likewise for theirs.
- **Plex provider** (stays in the ui): each Plex request is the lookups and gets it
  needs, no index and no memo. A Plex scan becomes many small indexed calls; the
  provider's metadata answers read the one item they describe.
- **Artwork:** pages and Plex link the stored image's URL in S3, which status already
  carries (`renditions`, ADR-0029) once `objectStorage.publicURL` is set. `/art`
  remains only as a redirect for links already handed out (Plex stores them), read
  from the item's status per request. No `artIndex`, no `artCache`.
- **Live TV** pages read playlists and guides through the service per request (a
  `LiveTVService` read of the executor's records), no `liveTVStore`.
- Removed: `ui/mirror`, `ui/projection` (its view-mapping helpers move to the pages
  that use them), `pkg/events/objindex` from the ui, `--art-cache-bytes`.

## Guards

- `cmd/ui`'s dependency graph links no `ui/mirror`, no `objindex` and no
  `container/list`-based cache (`test/guards`, as `TestUIHoldsNoClientOf...`).
- No field of `ui.Server` and no package-level variable under `ui/` holds a slice or
  map of `pb` messages (an AST guard).
- The e2e suite's ui pod stays under a memory budget (100 MiB) after the library
  page, the dashboard and a Plex scan have been served.

## Order of work, each phase shippable

1. **The library page and its stream** (the most CPU and the memory): the list
   queries, `QueryLibrary`, the card facts into status, the stream on a selected
   `Watch`. The projection stops computing the library.
2. **Dashboard, activity, downloads, unmatched, import lists**: `Summary`, the
   filtered lists. The projection is gone.
3. **Detail pages**: the 37 `Options.Library` reads.
4. **Plex provider** on `Lookup`; `Index`/`IndexMemo` and `ui/mirror` deleted.
5. **Artwork and Live TV**: the public artwork host, direct URLs, `/art` as a
   redirect; `artIndex`, `artCache`, `liveTVStore` deleted. The guards land here.

## Open

- **The public artwork host** (phase 5): a host Plex and browsers reach, its DNS
  record and the Gateway listener (`objectStorage.publicURL`, `publicRoute`). Until
  it is set, `/art` proxies the blob from S3 per request, uncached.
- The page size of the library (today the projection hands the page every card; the
  query pages by 60, the grid's first screen, and the grid asks for the next page as
  it scrolls).

## As built

### Phase 1: the library page (2026-12-03)

- **`clustarr.v1.LibraryService.QueryLibrary`** (`proto/clustarr/v1/library.proto`,
  `pkg/data/dataserver/library.go`): tab, sort, direction, preset, conditions, page
  (size and token), named cards, manifest, facets. It answers `LibraryCard`s (what a
  card shows, its status word, availability and fingerprint), the manifest (name, kind,
  fingerprint of every kept card), the A-Z bar and the facets. An unknown word is
  `InvalidArgument`.
- **The engine moved, not rewritten**: `ui/projection`'s cards, presets, fields,
  predicates, sorts and `Arrange` are `pkg/data/cards`, which builds a card from each
  kind's message (`cards.Movie`, `cards.Series` ...). `ui/projection` keeps aliases to
  them until it is deleted (phase 4); `ui/mediakind` moved to `pkg/mediakind`.
- **Not SQL yet, by measurement of where the items are**: Movie, Series, Artist,
  Author and Comic are custom resources, held by the manager's cache, read uncopied
  (`data.Layer.Cached`, no JSON encoding); books and audiobooks are rows, the Books tab
  pushing "no author" down (`spec.authorRef` absent). A tab's cards are arranged in Go
  over a per-resource-version memo (`cardMemo`), so a query maps only the items changed
  since the last. When clustarr-12's typed columns land (`2026-12-03-library-typed-
  columns-design.md`, branch `feat/library-typed-columns`), the row kinds' orders and
  filters can move into the query.
  **Later (owner, 2026-12-03: "Feed-kept card memo")**, ahead of ADR-0030 making
  Movie, Series, Artist, Author and Comic rows: a library kind's cards are kept by its
  change feed (`cardFeed`, `pkg/data/dataserver/cardfeed.go`). The kind is read whole
  at the first read of a tab, through `Layer.Subscribe` taken before the read, and each
  change after it is carded again, or dropped, by the object's version. A read first
  reads the kind's head (`Layer.Head`, one row) and waits up to 2 s for the cards to
  reach it, so it shows every write made before it. A feed that fell behind, was
  trimmed past or ended is read whole again at the next read. The card build declines
  what the kind's match leaves out (an author's book), so a change needs no match.
  Custom-resource kinds keep the per-read memo over the cache. `ListPosters` reads a
  row kind cut to its poster (`posterMask`), in uid order, no further than the page.
  Tests: `TestTheLibraryCardsFollowTheirKindsFeed`, with the five as rows and the
  store's lists counted: one whole read per kind, and every change shown by the read
  right after it. Falsified: always reading whole, never applying a change, and
  reading without waiting for the head (that one fails every time).
- **Card facts in status**: a Movie's `status.fileSizeBytes`, `fileVideoCodec`,
  `fileHdr`, `fileAudioLanguages` (the movie controller, from the file it names;
  `remediation.FileSignature` gains the codec and HDR so a re-probe alone wakes it). A
  Series' size is the sum of its seasons' (its own status), computed in the card.
  Rollout: an existing Movie gains them at its next reconcile; under the manager's
  resume start that is not every Movie, so the deploy runs one start with
  `CLUSTARR_REMEDIATION_START=full` (or a Movie shows no size or codec until it is next
  reconciled).
- **The ui**: `views.Card` per message, `views.LibraryPage` (first 60 cards, the kept
  count, the manifest when more are kept); the stream watches the tab's kinds and asks
  for the manifest after a change settles (500 ms) and every 30 s. `Options.Library` and
  the projection still serve the other pages (phases 2-4).
- Tests: `pkg/data/dataserver/library_test.go` through the real service and the store
  (falsified: the memo's version check, the anime root, named cards, the bar, the page
  token, the facets over the tab), `pkg/data/cards` through `pkg/data/mapping`, the
  movie controller's envtest for the facts (falsified: no facts, no codec in the file
  signature), the ui's library tests over `datatest`.

### Phase 2: dashboard, activity, downloads, unmatched, import lists (2026-12-03)

- **`clustarr.v1.ActivityService`** (`proto/clustarr/v1/activity.proto`,
  `pkg/data/dataserver/activity.go`): `ListActivity` (each list's total and a page,
  plus the succeeded and imported counts), `GetDownload`, `ListUnmatched` (offset or
  token paging). The design's `Summary` became `ListActivity` with total-only pages: the
  dashboard asks its lists in one call.
- **The rules moved**: `ui/projection`'s dashboard, activity and grab-row rules are
  `pkg/data/activity` (one file's or grab's list and row, each list's order);
  `FolderHolderOf` is `pkg/data/cards`'.
- **Where the files are picked**: a list's files are picked in the store by the state
  their status holds (`status.transcode.phase`, `status.subtitles.phase`, a video
  file's `spec.mediaRef.kind`), cut to the paths a row reads, ordered and paged in the
  manager. The succeeded transcodes are a count in SQL. The markers' and the satisfied
  subtitles' lists read every such file per ask: when the typed columns
  (`feat/library-typed-columns`) land, their order and counts move into the query.
  **As of 2026-12-03 (later), they have**: a transcode, subtitles or markers list is a
  page of SQL over MediaFile's activity columns (`derived.transcodeSince`,
  `derived.subtitlesList`/`subtitlesSince`, `derived.markersState`/`markersSince`,
  the typed-columns design's phase 3b): the list's files picked and ordered by the
  column, `Limit` offset+limit (the store pages by its own token, so a page at an
  offset passes the rows before it by), the page alone decoded and mapped by
  `pkg/data/activity`'s rule, the total a count. No list reads a file its page does
  not show. Measured on talos before this: ~6 s of manager CPU a dashboard poll
  (the markers ~3.9 s, the subtitles ~1.4 s). Test:
  `TestAnActivityPageIsWhatTheRulesMakeOfEveryFile` (80 files in every state through
  the store; each list whole and at four windows against the rules over every file).
- **Grabs** are read from every grab-holding item (the custom resources from the
  cache, the rows cut to their grabs); a series' or comic's grab names the episodes or
  issues it covers, read for the page's rows only.
- **The ui**: rows mapped one message at a time; pollers unchanged (one call a poll);
  Unmatched and Import Lists follow a Watch. `Options.Dashboard`, `Downloads`,
  `Unmatched`, `ImportLists` and their subscriptions, and the projection's code for
  them, are deleted; the mirror no longer holds scans or import lists.

### Phase 3, the service's half (2026-12-03)

`LibraryService.GetLibraryItems` (items by kind and name, with everything their cards
know, `clustarr.v1.LibraryItem`, and one item's neighbours on its tab),
`FindLibrary` (the find box: `cards.Find`, moved from the projection, on a tab or
across them; unmonitored items when asked), `CountLibrary` (each tab's count) and
`InLibrary` (which provider ids an item of a kind holds). `cards.ItemMessage` and
`cards.ItemOf` carry an item field for field (`TestAnItemSurvivesItsMessage`).

### Phase 3, the ui's half (2026-12-03)

Every read of `Options.Library` asks the service (`ui/library_item.go`): an item's page
`GetLibraryItems` for its one item, with its neighbours where the page shows them; a
child's page its parent; a bulk edit its selection in one call; Add New `InLibrary` for
the ids of its page's hits; the Library root `CountLibrary`; the find boxes
`FindLibrary`; collections `GetLibraryItems` (members), `FindLibrary` (the picker) and
`QueryLibrary` facets (the suggestions). `Options.Library`, `SubscribeLibrary` and the
ui's polling of the projection are deleted; the projection's library is computed for
nothing in the ui any more but the Plex index (phase 4).

### Phase 4: the plan as it stands (2026-12-03)

The Plex provider reads `projection.Index` (about 30 lookups: by uid, TMDB, TVDB, IMDb,
MusicBrainz, ASIN, Plex id, name; a series' episodes, an artist's albums, an author's
audiobooks and their parents; files by a path's tail; a TMDB collection's movies) and
iterates the whole library in six places (compact posters, a movie's, a series', an
artist's, an album's, an author's and an audiobook's match by title, a collection's
match by name, audiobooks with no author). The work:

- **Indexes, not scans**: field indexes registered at the manager's start
  (`IndexField`, which a library kind's `libindex` serves from its index table): the
  uid of every kind, a movie's TMDB/IMDb ids and TMDB collection, a series' TVDB/TMDB/
  IMDb ids, an artist's and an album's MusicBrainz ids, an audiobook's ASIN and first
  author, a file's base name, the Plex ids items carry. Each lookup is a `Fields`
  selector on one of them.
- **A lookup service** (`LookupService` in `clustarr.v1`): one call per `Index` method,
  and the title matches (`ui/plex`'s match rules moved to `pkg/plex/match`, run where
  the items are), the collections by name, the compact posters (paged, streamed by the
  ui as it reads) and the unlinked audiobooks.
- **The ui**: `ui/plex` reads an `Index` interface of the same methods, implemented
  per request over the service; `ui/mirror` and `ui/projection` are deleted, their last
  aliases replaced by `pkg/data/cards` at their call sites.

### Phase 4, as built (2026-12-03)

- **The service** (`LookupService`, `pkg/data/lookup`, pushed first): every read by an
  index registered at the manager's start; the title keys are `pkg/plex/titles`.
- **The provider**: `ui/plex` reads an `Index` interface (`ui/plex/index.go`) built per
  request over `LookupService` (`LookupIndex`); nothing is kept between requests. It has
  no whole-library method: title matches ask `MatchTitle` and rank the candidates by
  year as before; collections `ListCollection`; synthetic authors
  `ListUnlinkedAudiobooks`; the compact posters `ListPosters`, written as read, in the
  service's uid order (cluster-plex keys them by URL, so the order is no contract). A
  lookup the service could not answer is a 500, never a "not found" Plex would take for
  a deletion (`recoverLookups`; a failure on an enrichment goroutine is carried back to
  the request's).
- **Deleted**: `ui/mirror`, `ui/projection`, `Options.Mirror`, the Plex index memo.
  Readiness is the data service's connection (`Options.DataReady`). The projection's
  per-message helpers live in `ui/views`; its engine in `pkg/data/cards`.
- **Guard**: `test/guards`' `TestTheUIHoldsNoCopyOfTheLibrary` (cmd/ui's graph links no
  mirror or projection, and neither package exists).

### Phase 5: the owner's rulings (2026-12-03)

- **The public artwork host is `s3.appkins.io`** (`objectStorage.publicURL`): pages
  and Plex link a stored image's rendition there; `/art` stays only as a redirect to
  it (and, where an image has no rendition yet, a read of the blob per request, kept
  nowhere). **Live on talos since rev 365 (2026-12-03, 21:21Z).** At rev 359 the
  host was a Cloudflare R2 custom domain, and its renditions answered 403, so rev
  360 unset it. The owner then deleted the R2 mapping. The chart's
  `clustarr-artwork` HTTPRoute (public Gateway, GET and HEAD under
  `/clustarr-artwork/` only) was applied by hand with Helm adoption metadata and
  proven with a poster before any URL went into status. Rev 365 set `publicURL`
  with one full start (49 min); rev 366 set resume again. After it, every card on
  the first page of each tab links `s3.appkins.io`, and `/art` answers 302 to it.
- **Live TV playlists and guides are batched into native PostgreSQL by the Live TV
  executor** (owner: "batch it and possibly store it in native postgresql. This would
  allow us to have greater flexibility and not need to pull every entry every time.
  This would be done in the live tv executor, but we could add an rpc service to get
  paged views of the live tv guide over grpc client afterwards"). The executor already
  parses them; it writes them as rows when a source's digest moves, and a gRPC service
  answers paged views (a playlist's page, the guide's window of channels and hours).
  The ui then reads pages, and `liveTVStore` (which decoded the 16 MB playlist in the
  ui) is deleted. The manager does no parsing (its rule: no heavy work in the manager).

### Phase 5, as built so far (2026-12-03)

- **Artwork**: `/art` holds nothing. It picks the variant per request (`Info`, the
  overlay first for a movie's or a series' poster), answers 304 on a matching ETag
  without a read, and with the public URL known (`--artwork-public-url`,
  `$CLUSTARR_S3_PUBLIC_URL`, the chart's `objectStorage.publicURL` -- `https://s3.appkins.io`)
  redirects (302: a URL without `?v` names whatever image is current) to the blob; with
  none, or a WebP asked as JPEG (`nowebp`), it reads the blob per request and converts it
  per request. `artIndex`, `artCache` and `--art-cache-bytes` are deleted. The compact
  posters pair from each poster's renditions (none without a public URL). Art events
  follow a store `Watch` per stream, the stream's keys only.
- **Live TV**: the executor's rows and `LiveTVGuideService` (`2026-12-03-livetv-rows-design.md`);
  the pages read a page or a lookup per request: a channel row's entry
  (`GetPlaylistEntries`), the add-from-playlist pane (`ListPlaylistEntries`, the
  provider's filters applied in SQL), the EPG picker (`FindGuideChannels`), a TV Guide
  tile (`GetGuideWindow`, 20 channels). `liveTVStore` is deleted; the lineup plan and the
  Plex lineup (small objects) are read per request, nothing kept.
- **What still reads a list whole, bounded and known**: the TV Guide's group and search
  filters read the guide's channels (its channel count, low thousands, a number and a
  name each) and the active channel rows, and filter them in the ui; the Plex lineup's
  stations (one object) are ranked per request. Next if they matter: a query on
  `GetGuideWindow` and a group on `ListIptvChannels`.
- **Guards**: `test/guards/ui_stateless_test.go` -- cmd/ui links no `objindex` and no
  module `container/list` cache (cardigann's compiled-regex LRU allowlisted), and no
  `ui.Server` field or package variable under `ui/` holds a slice or map of `pb`
  messages (type-checked).
