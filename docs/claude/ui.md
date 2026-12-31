# Clustarr record: UI

Moved verbatim out of CLAUDE.md on 2026-11-17 (owner: keep CLAUDE.md to the rules most tasks need). CLAUDE.md is the
short core and says when to read this file; new decisions, dated owner rulings and incident notes for this area are
recorded here.

## UI

The library's media types -- Movies, TV, Music, Books, Comics, Audiobooks
(six since 2026-11-10, `projection.Tabs()`) -- are the Library
entry's sub-menu in the sidebar (shadcn-templ `sidebar.MenuSub` under the
Library `sidebar.MenuItem`, since 2026-09-24; before that a tab strip in
the top bar). Each sub-entry swaps the page body through htmx so the
sidebar stays put.
**The four non-video libraries' pages are the movies' and TV's** (owner,
2026-11-10, "just like we did the movies and TV"; the design's §9, built as
plan W4a-W4c by ten agents in wave B): the Music tab lists Artists, the
Books tab Authors and standalone Books, the Comics tab Comics, the
Audiobooks tab Audiobooks, each card carrying the container rollup's status
(`projection.containerStatus`: downloading, missing, cutoff-unmet,
downloaded, unmonitored, so the Missing and Wanted presets match
containers) and its provider id (`ProviderID`: a Comic's `<source>:<id>`,
an Audiobook's `asin:`, a Book's `olid:`, which the typeahead matches by
bare id or under its own prefix). Every kind has a page under its literal
route, which beats the shared `/library/{ns}/{kind}/{name}` (`routes.go`'s
`kindPage` sends the kind there however it is reached): an artist's
(`ui/artist.go`) with Lidarr's albums table grouped by type and the album
page (`ui/album.go`: the tracks table, a music-column search modal); an
author's with its hero facts and the book page (`ui/book_page.go`:
editions, files, neighbours in series order; a standalone Book is added,
edited and shown from its own card); a comic's (`ui/comic.go`) with Mylar's
issues table, the volume search button and the `status.volumeSearch`
badge, and the issue page (`ui/issue_page.go`, its ComicVine or MangaDex
cover through `/art/search`); an audiobook's (`ui/audiobook.go`) with its
parts and chapters. Each child is listed through a reader field index
(`ui/reader.go`: `AlbumArtistRefField`, `BookAuthorRefField`,
`IssueComicRefField`, `AudiobookAuthorRefField`; a Book's and an
Audiobook's `spec.authorRef` are not selectable at the apiserver, so those
two work on the ui's cache alone), never a List filtered in memory. The
Files table is kind-aware (`views.FileHeads`/`FileCells`: video cells for
a movie or episode, codec, bitrate and sample rate for an album or
audiobook, format and pages for a book or issue), the action bar is
composed by name (`views.ItemActions` over `views.Action` slots;
Interactive only for a leaf), and the provider logos under
`ui/assets/images/shared` cover MusicBrainz, Discogs, Wikipedia, Open Library,
Hardcover, ComicVine, Metron, MangaDex, AniList, MyAnimeList, Audible,
Audnexus and Goodreads (Simple Icons where CC0, else drawn). Add New
serves every tab: Comics (ComicVine, then MangaDex; a hit's source badge
names the Comic's immutable `spec.source`), Audiobooks (Audible, in the
root's `defaults.region`) and on the Books tab an Author or a standalone
Book (`?kind=book`); a page whose item Add New just created answers the
"being added" page until the library view lists it
(`notFoundUnlessJustAdded`; never an author's book, which Add New does not
make). The Edit dialog fetches each kind's block as it opens
(`GET .../edit/fields`, `ui/editfields.go`: an artist's metadata profile
and monitor-new-albums, an author's languages, pages and skips, a comic's
kind, special version and monitor-new-issues, an audiobook's region and
its Author and Book links, a standalone book's profile and root) and saves
a kind's fields only under the block's "fields" marker, so a save before
the block lands leaves them alone; the Delete dialog counts a container's
files from its children's MediaFiles (`containerFiles`, one cached Get per
file). `--plex-music-provider` reaches the Plex roots
(`ui.PlexOptions.MusicProvider`, off). Since wave C (2026-11-10, the
same day): **one interactive-search panel serves every kind** --
`views.SearchPanel` carries the Search's kind and `SearchPanelView` draws
that kind's release table (`releaseTableFor`, `ui/views/search_tables.templ`:
the video columns, the album's music columns, the audiobook's with its
estimated bitrate, the format columns for a book or issue), every modal
polling and grabbing through the shared `/searches/{ns}/{name}` and `/grab`
routes, the video markup byte-identical; the children fragment is gone
(`ui/children.go`, `views.ChildrenPage`); an Album is editable
(`actions.EditItem`: monitored, the profile or the artist's, `anyReleaseOk`,
the release pin) and a standalone Book is a folder kind (Refresh & Scan,
Rename and Edit on its bar; an author's book renders no Edit); a container
page reads its children's files up to `maxContainerFiles` (500; a series
page renders in 4 ms at 50 files, 13 at 500, 3 at 1,100 with nothing read)
and the Delete dialog counts a series from its rollup past that; a Comic's
"Volume" and "Interactive" buttons create a planned volume Search
(`spec.season` 1 on the Comic, `catalogv1.VolumeSearchSeason`; the Music
section below). Since wave D (2026-11-10, the same day): Add New shows a
comic hit's publisher, issue count and start year and an audiobook hit's
authors, narrators and release date, asks ComicVine then MangaDex (one
search per source, `MetadataRequest.Source`, a source without a provider
skipped) and merges the hits under their source badges, and links an added
audiobook to the one Author of the hit's author's name in its namespace
(`release.TitleNorm`; the Audnexus lookup by ASIN through the third bound
request, `ui.Options.MetadataLookup`, only renders the name when the hit
carries none, and runs after the add's inputs are checked; no `bookRef`,
since Add New resolves no Book); the album page renders its own Edit over
the album's card (`ui.albumItem`; the artist's card is `AlbumView.Artist`);
a book row's forms return to the author's page (`views.AuthorURL`); the
per-kind search-panel types are gone; the comic page's Metron logo links
`status.metadata.links[type=metron]`; and an author's book whose
`spec.rootFolderRef` overrides its author's root is not a standalone book
(`bookHasFolder`: no authorRef); since wave E (ba7c7256) the Book
reconciler writes a standalone book's `status.path` as its own folder,
`<root>/{Book Title}`, where the import places its file (`book.Path` and
`catalogctx.BookFilePath` agree byte for byte, a test holds them), a book
written before it taking its folder at its key's next pass, and the ui
admits the folder to Refresh & Scan and Rename only once the book has a
file (`itemFolder`; its file's directory is the belt for the old path).
**An Album and a standalone Book are deletable** (wave E, 87afc7de,
a196a7ed; design §9.2, §9.3): `catalogv1.DeletableKinds` takes both and
`librarydelete` gains a kindSpec each -- an album's files delete removes
its track files and its own subfolder, never its artist's folder (a `Keep`
bound; refused while the artist's folder is unknown), an author's book is
deleted with its author, a standalone book's folder is its own; the delete
dialog names an album's shared folder only when the album's own lies
strictly inside it. A deleted album of a provider-listed release group
comes back at the Artist's next fan-out, monitored per its monitor mode,
as in Lidarr: unmonitor the album or the artist first to be rid of it. The
manager role's `delete` on albums and books lands with it (`config/rbac`,
the chart copy).
In the TV pane, only series should be shown. Clicking a series should present a page with the seasons and episodes.
A season's episodes are Sonarr's table (2026-10-07, `ui/series.go`,
`ui/episode.go`, `ui/views/episode.templ`): the monitor bookmark, number,
title (the episode's page, below), air
date, Sonarr's status cell (`episodeStatus`: downloading, pending, the
file's quality -- amber below the cutoff -- TBA, unaired, unmonitored,
missing; read from the Episode's status, which the catalog derives from
its Series' grab entries -- `activeDownloadRef`, `pendingGrab` -- and its
MediaFile's status) and two searches: the magnifier is "search now" (a
Search with `grabBest`), the person an interactive search -- a Search
without `grabBest` (`actions.InteractiveSearch`) whose ranked
`status.results` the modal polls (`GET /searches/{ns}/{name}`) and whose
download button adds the release to `spec.grab` (`actions.GrabRelease`: a
merge patch of the whole list under the read resourceVersion, so a
concurrent grab conflicts; `spec.override` for a permanent rejection,
after a confirm). The Search controller sends each pick to the item's
owner as a manual Candidate, and the panel polls until `status.grabbed`
names the grab entry it became (`downloadRef`) or the owner's refusal.
The ui role patches `searches` for it. Since 2026-11-04 (owner: "Each
item should also include Languages, Score, Video and Audio Codec,
Transcode status, Subtitle status, Marker status") the row also carries
its file's columns, read from the Episode's MediaFile by name
(`ui.episodeFiles`: a cached Get per file, never a List; `ui/episodefile.go`,
`views.EpisodeFile`, `views.Cell`): the languages its probe's tagged audio
tracks carry, and the frozen `spec.languages` only while the probe names
none (`ui.fileLanguages`, 2026-11-27, the modal's Files table too: a file a
library scan found before 2026-10-27 froze as its series' original
language whatever it carries, so 84 dual-audio files of JoJo's Bizarre
Adventure read "Japanese" and the owner asked why its Japanese-only files
were not marked for a graft; the item's `status.audio`, graft and cutoff
have always read the probe) (three as badges,
the rest behind a count), the format score, the probe's video ("HEVC 10-bit
HDR10", warned when `MediaFile.UndecodableVideo`) and its first audio track
as Radarr labels it ("EAC3 - 5.1") with the count of the others, and the
transcode, subtitles and markers as toned cells -- `status.transcode`'s
phase (Succeeded as Transcoded, and Transcoded for a tagged file the loop
holds no block for), `status.subtitles`' phase naming the languages still
missing, the segments' kinds ("intro · credits") -- each detail in its
tooltip, and every cell empty for a file the ui cannot read. Languages and
score fold away below a laptop's width, the rest below a desktop's. The
monitor toggle's reply reads the file too, so the swapped row keeps them. A
season is searched as one
query, planned by the Series (Wave S, 2026-10-07,
`docs/superpowers/specs/2026-10-07-series-search-design.md`): each season
header has Sonarr's two buttons -- the magnifier (`actions.SearchSeason`, a
Search with `grabBest` and `spec.season`) and the person
(`actions.InteractiveSeasonSearch`, `spec.season` without `grabBest`), whose
results open in the season's modal listing season packs first
(`?filter=packs|all`, `ReleaseDecision.coversSeason`) -- plus a badge from
`Series.status.seasonSearch`. The series header's "search now" is the
whole-series search. A planned Search (`SearchSpec.PlannedBySeries`) is
served by the Series key's season planner (`searchplan.DecideSeasons`,
the search stage's Series mode): one request at a time, one season task in
flight, each behind the namespace's live-search pace slot and admitted on
`catalog-search-high`; the Search mirrors it in `status.seasons`. With no
planned Search waiting it also serves the automatic season search (owner,
2026-10-27; the design's §17): every `searchplan.PackFirst` season (in
`status.seasons`: not the specials, monitored, no next airing, two or more
episodes without a file) with a wanted episode never searched is asked for
as a season, a pack ahead of its episodes, in a state whose request names
no Search (`searchplan.Automatic`, uid empty; never canceled, no
handshake, its task not user-invoked), an hour after the last automatic
state finished (`AutomaticCooldown`). An Episode never searched waits for
such a season (`View.SeasonPackFirst`; a redownload does not), since a
single grabbed first makes the grab planner refuse the pack as
overlapping; the season's answer folds in as its search, as a planned
one's does. A season answered with approved releases asks for the next
pass at once (`ItemResult.Again`, 2026-11-02): the grab stage runs before
the search stage and reads a season answer only from the stored
`status.seasonSearch`, which wakes nothing, so the answer otherwise waited
for an unrelated wake and aged out of `grabplan.CandidateWindow` ungrabbed
-- 62 series' automatic answers of 2026-10-28, 91 Days' 101 approved
releases among them, after which their episodes' searches went IndexOnly
and found nothing. A pack still downloading holds every episode it covers
(owner, 2026-11-02: "we shouldn't queue individual episode downloads
unless the season pack fails or ends up missing episodes";
`decision.ReasonPackDownloading`, `DownloadEntry.Pack`): no release is
grabbed beside it for one of them, an upgrade or another pack included,
only `spec.override`; once it has failed the episodes are wanted again,
and once it has imported their files decide. **A pack replaces the
singles of its season** (owner, 2026-11-03: "When a season pack is
downloaded, we should *wait* to queue any episodes and remove any existing
episode downloads for that season ... Episodes within the season pack
should *replace* single episode files within the season/series folder",
which reversed the same owner's 2026-11-02 "skip season pack
downloads/searches if single episodes are already downloading"): a pack is
grabbed over every single of an episode it covers that is downloading,
upgrade or not (`decision.queueRejection`'s pack), unless under
`audio.completeFirst` the single carries every wanted language and the pack
does not (`decision.AudioOutranked`, `grabplan.Holds`,
`decision.ReasonEpisodeDownloading`), and only such a single holds its
season against the automatic season search (`holdsSeason`); once the pack
is live, the lifecycle removes each automatic single-episode entry it
covers that is still transferring and was grabbed no later
(`lifecycle.supersede`, Event `SupersededByPack`: data removed, nothing
blocklisted, no redownload owed), a person's pick and a complete single
kept; and at import the pack's file (an entry of several episodes, or a
release titled as a whole season) replaces a file a single-episode release
brought (`spec.importedFrom.releaseTitle`), transcoded or not, past the
transcoded rule and the upgrade table (`importplan.packRefit`), unless its
probe lacks a language of the audio policy, wanted or optional, that the
file carries, or the file's HDR; a file an earlier pack brought, or one
recording no release, keeps the rules. A single still upgrades a live
single. A Series is still not a Search fan-out kind (`ContainerKind`). Every interactive
search's results are banded -- approved, rejected, then the identity
mismatches (`WrongItem`, `UnknownItem`, `UnableToParse`) last, counted by
`status.otherTitles` and collapsed behind "N releases for other titles",
never dropped -- in the agent before its cap and again after the
item-state rules; and a yearless, title-only match on a title another
library item carries is `UnknownItem` (`decision.Identity.Namesakes`).
An episode has a page of its own, the movie page for one episode (owner,
2026-11-03; `ui/episode_page.go`, `ui/views/episode_page.templ`):
`/library/{ns}/episode/{name}`, which its title in the season table opens
and preloads, and where the details route sends anything but htmx. Its
toolbar refreshes and scans the series (an episode's metadata is its
series') and runs the episode's automatic and interactive searches (the
modal, on its Search tab, in the page's `#episode-modal`); its hero is on
the series' fanart with the episode's still (TVDB's screenshot through
`/art/search`, else the series' poster), the bookmark, title, series,
season and `S01E03`, absolute number, air date, runtime, finale and
provider links (its own TVDB page, then the series' under a "Series"
caption), and the movie page's facts -- the Status fact Transcoded
from `status.cutoffReason` whatever the phase -- then the movie page's own
Files, extra files and Subtitles sections, and the episodes either side
of it. Edit, Image Set, Delete and Rename stay on the series' page. An item
page's provider links are each site's logo, not a generic link icon
(owner, 2026-11-04; `views.providerLinks`, `views.Link.Provider`): IMDb's
yellow badge, TMDB's stacked mark and TheTVDB's dark-background logo,
embedded under `ui/assets/images/shared` (IMDb's letters and TMDB's mark from
Simple Icons, CC0; TheTVDB's from its own site).
An author's books are the same table (2026-10-07, `ui/book.go`,
`ui/views/book.templ`): bookmark, title opening the book's modal
(`/library/{ns}/book/{name}/details`, `#book-modal`), release date,
`bookStatus` (an episode's cases with `unreleased` for TBA and unaired --
an undated book reads missing) and both searches, the interactive one
through the same `startInteractiveSearch` and `/searches` routes. The
episode and book templates share `searchButtons`, `searchTab`,
`fileTable` and `statusCell` (`views.RowStatus`); an artist's albums are
`AlbumRows` (`views.AlbumRow`, the same table, since 2026-11-10). A movie's interactive search is Radarr's (2026-10-20,
`ui/movie_search.go`): "Interactive Search" beside "Search Movie" in the
movie page's toolbar opens `views.MovieSearchModal` ("Interactive Search -"
and the title) in `#movie-modal`, the same results panel and `/searches` routes.
Those modals (and the season search's) are shadcn-templ dialogs open by
default, whose portal moves them to `<body>` a microtask after htmx swaps
them in and before htmx settles the swap, so htmx processed only the empty
portal owner and wired nothing inside: an interactive search's panel never
polled past "Searching indexers…" and the modal's forms fell back to full
posts (2026-10-19). `ui/assets/js/portals.js` has htmx process every portaled
node a loaded swap owns. A test of the rendered markup cannot see this --
the poll attributes were always there -- so check such a change in a
browser.
The live pages' stream containers (#unmatched-rows, #import-lists-rows)
morph each frame
in (idiomorph's htmx extension, `hx-swap="morph:innerHTML"`, 2026-10-21):
a node whose markup is unchanged is left alone, so a frame no longer tears
down every row's hover state and open menu. **The library tabs do not
paginate** (owner, 2026-11-10: "We should probably not paginate the
libraries so we can mass select and scroll more smoothly";
`ui/library_page.go`): a tab renders every card its view keeps (1,051
movies, 2.6 MB of markup, 225 KB gzipped -- the page is gzipped,
`compressed`), each card `content-visibility: auto`, and its stream sends
no markup: a `library-manifest` event lists the cards in order with each
one's fingerprint (`views.CardID`), only when that list moves,
and `ui/assets/js/library.js` fetches the new and changed cards from `POST
/library/{tab}/cards`, morphs them in with `Idiomorph.morph` (a card keeps
its loaded poster), drops the rest and reorders, re-applying the selection.
**A tab renders its first cards and fills the rest** (2026-12-02, branch
`ui-progressive-nav`): rendered whole, Movies (1,295 cards, 3.6 MB, 20,143
nodes) painted about a second after the press on a desktop, nothing on
screen meanwhile (84 ms answer; 97 ms parse, 220 insert, 512 layout, 175 htmx
processing). The page now renders `views.LibraryFirstCards` (60) and inlines
the manifest of every card (`#library-manifest`, `templ.JSONScript`, the
stream's format); library.js fetches the rest from `POST /cards` 200 at a
time in the manifest's order, `#library-page[data-filling]` until the grid is
whole. Every card still ends on the one page; mass select and the A-Z bar
see the whole grid once it has filled (about two seconds). The tests hold
the contract (`requireEveryCardOnThePage`). **The library page is a query of the data service** (the stateless ui
design, 2026-12-03, phase 1; owner: the ui "should not modify the data it
retrieves, and it should not be caching"): `/library/{tab}`, `POST
/library/{tab}/cards`, the filter builder's rows and `/events/library/{tab}`
each ask `clustarr.v1.LibraryService.QueryLibrary` (pkg/data/dataserver
`library.go`) for the tab in the page's view -- sort, preset, custom
conditions -- and render `views.Card`s mapped one message at a time
(`views.CardOf`). The service builds each item's card from its message
(`pkg/data/cards`, the engine `ui/projection` held: presets, fields,
predicates, sorts, `Arrange`, status, availability, fingerprint), keeps the
cards by resource version (`cardMemo`: a query maps only the items changed
since the last), reads the custom resources from the manager's cache
uncopied (`data.Layer.Cached`) and the standalone books and audiobooks from
the store's rows, and answers a page of cards, the manifest, the A-Z bar
(`pb.LibraryJump`) and the filter's choices (`facets`). A series' Anime/TV
tab is its root folder's, read at each query. A movie's file facts (size,
codec, HDR, audio languages) are its status' (`status.fileSizeBytes` ...,
written by the movie controller), so no file is read. The stream follows a
`Watch` of the tab's kinds (with the root folders for TV and Anime), asks
for the manifest 500 ms after a burst settles and every 30 s regardless
(`Options.LibraryRecheck`), and sends it when it moved; the ui keeps nothing
but the last manifest string. **The progress line**
(`#nav-progress`, feedback.js) shows from 150 ms or the swap's start until
the page has *settled* (it used to end at the answer, before the work), takes
the fill's share (`window.clustarrProgress`, `data-progress`), and runs out
and fades (`data-nav-done`); a navigation's new `#page-body` fades in over
160 ms (`data-entering`, none under reduced motion, none for
`#page-refresh`). **The kept tab** (owner, 2026-12-02: "UI caching should be
done in the web app instead of the server"): leaving a library tab for
another page moves its nodes into `#page-keep` (hidden, inert, at the end of
`<body>`), where its stream stays open and its last manifest is kept; a nav
link back to the same URL is not sent (library.js cancels it at
`htmx:beforeRequest`) and the nodes, the scroll, the title and the shell's
`#app-nav`, `#app-tabbar` and `#header-find` come back, then the manifest. One
tab is kept; a view change on the tab replaces it as before; scripts that
look a library page up scope to `#page-body` (`page()`, `grid()`, jump.js)
so the kept one is never taken for the page shown. `#library-page` carries
`hx-history="false"`: htmx's snapshot of Movies was 4 MB and about 450 ms at
every navigation away, and none is written while a library page is in the
document, so Back asks the server (which redraws the body, the kept tab with
it: library.js forgets it at `htmx:historyRestore` and
`htmx:historyCacheMissLoad`). Measured on the branch against talos's data:
Movies first paint about 300 ms, leaving it about 250 ms (was 760), returning
to it from the kept tab about 250 ms with no request (its layout).
The fingerprint must cover every field the card renders
(`TestCardFingerprintMovesWithEveryRenderedField`, by reflection over
`LibraryItem`). The A-Z letters link to their first title's card
(`#card-...`); `?page`, `?per`, `?pages` and `?jump` mean nothing there any
more. Every DOM change on a page has shadcn-templ's lifecycle observer
rescan the document for each registered component and walk every element
it started, so no card renders a component with a script: the cards' title
tooltip is one `<template>` (`views.cardTooltip`) that library.js clones
into a card when the pointer first rests on it or focus enters it, naming
its link the trigger, then replays the hover or `focusin` the tooltip
missed (owner, 2026-11-10: a tooltip per card was 40% of the page's load,
each found its trigger by a document-wide query, and a mutation cost 10 ms
over a thousand cards, 2.4 ms without them). Code that mutates the grid
often still batches it or waits for the pointer to rest, as the card
action bar does. A self-polling panel
(the interactive search's `hx-trigger="load delay:2s"`) must stay a plain
`outerHTML` swap: a morphed node whose attributes did not change is not
re-processed, so its `load` would never fire again. The preload extension
is on for the whole page (`hx-ext="preload"` on `<body>`): a library
card's link carries `preload="mouseover"`, and the item pages it opens
answer `Cache-Control: private, max-age=10` and `Vary: HX-Request`
(`preloadable`, `ui/routes.go`), without which the browser would fetch the
page a second time at the click; a page nothing preloads sends no
Cache-Control. **The sidebar's rows are fetched by the page itself**
(2026-12-02, owner: hovering and clicking both called the endpoint, "I
don't think we need both ... dynamically load the preloaded htmx when the
navigation is clicked"; `ui/assets/js/navcache.js`): a swapping row carries
`data-nav-preload` (not `preload`; none on the Live TV rows, `NoPreload`),
is fetched after a 120 ms hover or at once on a press, and its answer is
kept in the page for 10 s; the click's htmx request is answered from it at
`htmx:beforeSend` (its XMLHttpRequest's `send` replaced, the response
fields defined on the instance), still in flight or done, so htmx's swap,
history and events run unchanged and each navigation fetches once. Nothing
is fetched for the page shown, the kept library tab
(`window.clustarrKeptURL`) or twice while kept; a non-GET request forgets
every answer. The extension's way had fetched twice whenever the click came
after the 10 s HTTP cache or before the preload answered (a touch), and
fetched every row a pointer crossed for 100 ms. The Library tabs and
Activity pages, opened only from the sidebar, send no Cache-Control any
more.
**Every link swaps in place** (owner, 2026-12-08: "turn on hx-boost once
for the whole UI, with the same swap settings the section rows use"; until
then only the section rows did, and a card, Dashboard, Settings, Users,
Unmatched, Import Lists and the phone's tab bar reloaded the document).
`<body hx-boost="true">`, and `ui/assets/js/boost.js` (the first deferred
script) readies each boosted link at `htmx:beforeProcessNode`: the rows'
target, select, `views.ShellOOB` and swap on the link itself -- never on
`<body>`, where every other htmx element would inherit them -- and the
trigger `clustarr:navigate`, which it raises from a `window` click listener
only for a click nobody prevented. htmx's own boosted listener ignores
`defaultPrevented`, so with it a card tapped while selecting, a
`data-modal-open` link, the A-Z bar and a dashboard pager would all have
navigated as well. A modified click, a `download` and a same-page fragment
are the browser's. Forms are not boosted (boost.js marks them
`hx-boost="false"`): an action posts as it did. A boosted answer without
`#page-body`, an error status or no answer loads the URL whole. The server
answers a boosted request the page (`isHTMX` is false for `HX-Boosted`),
varies the preloaded and modal answers on `HX-Boosted`, and a dialog's own
URL answers it `HX-Redirect` (a 303 followed inside the XMLHttpRequest
would lose `#modal=`). `#app-nav-foot` (Settings at the sidebar's foot)
rides every swap with the rows. Proved in a browser against talos's data:
each row, a card, a season page (a URL that answers htmx a fragment), Back,
the phone's tab bar and sheet, select mode, a dialog link, a pager, the
A-Z bar, a 404, and a hovered card's click served from its preload.

**The navigation's lens glides** (owner, 2026-12-08: "make the navigation
buttons use proper liquid glass transitions for every media type. The
navigation buttons should also be loaded as hx-boost"). The section rows
and the strip's segments are plain boosted links now (`views.navAttrs`; no
`hx-get` of their own), still fetched ahead by navcache.js, keyed by
`href`, which asks with `HX-Boosted`. Add New's kind switch keeps its
`hx-get` (`subNavAttrs`): a toggle group's item is a `<button>`.
`ui/assets/js/lens.js` moves the lens of the sidebar's rows, the section strip,
the tablet's sections capsule and the phone's tab bar: at a press it leaves
the lit item and glides to the pressed one in a segment change (`--dur-3`
on `--ease-spring`, a slight stretch along the path), waits there for the
page and glides on across the swap; a group the press was not in glides
when the page lights another of its items. Under reduced motion it moves
without the glide. Only the page's content fades in (`[data-shell-page]`);
the chrome inside `#page-body` (the capsule, the toolbar, the strip) holds
still. Three things it rests on, each found in the browser:
- The lens in flight is a span each group is rendered with
  (`views.lensGlide`, hidden), never one lens.js adds: on Movies, adding
  any element anywhere restyles the whole page (about 95 ms), because of
  Tailwind `group-has-*` utilities in the vendored components
  (`:is(.group/card:has(:focus-visible) *)`, `.group/field:has(:disabled)`,
  a select trigger's `:has(select[aria-hidden]:last-child)`, one menu rule),
  which Chrome cannot invalidate narrowly. Every swap, toast and menu paid
  it too, until **Cheap :has** below; the lens keeps its rendered span.
- The glide is a `transform` alone (the span sized to its destination), so
  the compositor runs it while the swap and the new page's settling hold
  the main thread (190 to 360 ms each on Movies to TV, 90 to 180 ms since
  Cheap :has); its clock starts at
  the first frame that shows it.
- navcache.js gives a kept answer one frame after the press, not in the
  press's own task: otherwise the whole swap ran before any frame and the
  lens (as the old press-lit row before it) was never seen leaving.
lens.js loads before library.js: it hides the lens and lets the held item go
before library.js keeps a tab's page (both at `htmx:beforeSwap`), and at
`htmx:beforeHistorySave`, so no kept page or snapshot holds one in flight.
Proved in a browser against talos's data at 1600, 900 and 500 px: the
sidebar, the strip (a kept tab put back included), the capsule, the tab bar,
Back, reduced motion.

**Hit regions on every control, the pill's ring, an episode row, the sidebar at
first paint** (the designer, round 2, 2026-12-08; style guide §5.10, §15
rule 2). A control drawn under `--hit-min` answers on it through an invisible
pseudo-element, in three lists in `input.css` (one selector per line, after
"The hit region (§5.10)"): standalone controls on both axes (`[data-slot=button]`,
`toggle`, the dialog, popover and dropdown triggers, `[data-action]`,
`[data-select-toggle]`, `[data-inspector-toggle]`, `[data-clamp-more]`,
`[data-see-all]`, the hero's marks), controls side by side on the vertical axis
only (tabs and toggle-group triggers, `[data-toptabs] a`, menubar triggers, the
`.glass-pill` segments, `details > summary`, `[data-series-link]`,
`[data-artist-link]`, `[data-parent-link]`), and `position: relative` only
through a `:where` list with `:not(.absolute, .fixed, .sticky, [data-card-link])`.
A scrolling segmented list clips its triggers' extension to its own box: the
list's own height or padding (batch D) finishes those. On touch a pill's icon
segments are `min-width: var(--hit-min)` (Filter, Sort, Options: 44x36 each, the
pill 150 wide at 375 with its two separators, the toolbar still fits). The
Options ring's 10px trailing corners were not the pill's last child's: a
menu's popup follows each trigger as an empty sibling, so `:last-child` never
matched Options and the button group's `[&>[data-slot]:not(:has(~[data-slot]))]:rounded-r-md!`
won; an unlayered `!important` loses to a layered one, so the 9999px corners
are written `!important` inside `@layer utilities`, one class more specific, on
`.glass-pill > button:last-of-type`. An episode row is one target on touch (the
round-1 ruling assumed it and it never was): the title link's `::after` is
`inset: 0` over the `tr`, the chevron is `<span aria-hidden>`, the select mark
stands at `z-index: 1`, the link is inert under `[data-selecting]`; the pointer
tier is unchanged. The checkbox and the glass family's opacity and colour run on
`--dur-2` and `--ease-out`; the nav progress line and the kept banner's nudge
too. The sidebar's field is `display: none` while still in `[data-header-find-home]`
on a wide shell (find.js moves it into the top row after first paint; the 34 px
it took moved the sidebar's content on every desktop page: CLS 0.0027, now 0 in
three cold loads of /dashboard and /library/tv). The search row and the tab bar
read one `--tabbar-inset: 16px`. boost.js holds the `htmx:` console errors of an
abort it meant (a superseded navigation) back, from the request's `onabort`: five
presses 120 ms apart on Movies, TV and Anime logged 8 errors, now 0, and the last
press still wins. Guard: `TestStyleHitRegionsAndTouchRules`.

**Every control answers hover and press as Apple's** (owner, 2026-12-08:
"Each button and component should properly implement Apple design system's
animations - hover state, click state"). The rules are style guide §12.1;
what was found before them, on 37 pages at desktop and phone: no glass
control answered a press as interactive glass (the back capsule, the tab
bars, the toolbar's toggle and menu triggers gave nothing; the prominent
"+" dimmed), touch got no light, a select trigger, a disclosure and a text
link gave no press, and the back capsule took a rounded-rectangle focus
ring. Interactive glass now flexes on the spring and lights from the press
point (`glass.js` sets `--lx`/`--ly`; `--light-a`/`--light-r` are
registered so they transition, its light the control's `::after`
under the label); content controls press in, darken, or dim. Three things
found in the browser:
- The chrome's dim transition (`:is([data-topbar], ..., #library-page >
  [data-toolbar], ...) :is(.glass, ...)`) carries an id, so it beat the
  glass rule's `transition` on the back capsule: it is excluded there.
- A book's hero section carries `data-neighbours` (its order), so prev and
  next are `div[data-neighbours]`; the bare attribute made the author link
  a glass control.
- A segment of a joined capsule (`.glass-pill`, prev and next) that flexed
  grew past the capsule's edge: `--press-flex: 0` there, light only.
`TestGlassJSMatchesTheCSS` holds glass.js's list to input.css's four copies
(falsified both ways). Insertion cost on Movies is unchanged (0.1 ms in
`<body>`, ~2.3 ms in a card). Probe and crops: a CDP `forcePseudoState`
census of every control per page (scratchpad `pwkit/states.js`), and a
real mouse press sampled for the spring and the light's place.

**An item's art stands on a placeholder until it lands** (owner,
2026-12-08: "We also need placeholders for library items like movies,
series, etc until the image loads"; then, while a first build was under
way: "Consider using the following for the placeholder content as a start:
https://shadcn-templ.com/docs/components/skeleton"; style guide §7.5).
Every slot where a library item shows art -- a library card's poster of
every kind, an item's hero banner and wide art, its poster, portrait, cover
and still, an artist's album tiles and an author's book tiles, Add New's
results, Find's thumbnails, a collection's rows, members and image preview
-- has two looks. Loading: shadcn-templ's Skeleton itself
(`views.artSkeleton`, the vendored `@skeleton.Skeleton`) before the image,
filling the slot under it in the slot's shape, themed in a slot to the
art's opaque `--art-fill` (`--platter-solid-2`; the app's `--fill-4`
skeleton line is the near-black wall it replaced) and pulsing as the
component does, no glyph on it. Final -- no art (`data-art-empty`, a card's
`data-poster="none"`) or a failed load (`data-art-failed`): the tile and
the kind's glyph in `--art-ink`, static, a 2:3 poster with no art adding
its title. An image that is its own slot (the hero's art, which
`detail.templ` draws and another batch owned this round; a collection's
thumbnails) pulses its own box with the same animation over its tile.
**What changed between the two builds, and why.** The first build (before
the owner's second message) ruled one static stand-in for all three states,
the tile and the glyph from pseudo-elements, "no shimmer, no pulse", after
the Live TV guide's static tiles. The owner then pointed at the Skeleton as
the starting point, and his standing preference is to compose from
shadcn-templ's own components and theme them. The second build keeps what
was sound -- the hooked slots, the capture listener, no broken glyph or alt
text, the final tile and glyph, the title on a 2:3 poster with no art,
transparent art never showing a stand-in, the guard -- and makes loading the
component: a pulse says "coming", the still glyph says "there is none",
which the first build could not tell apart. The pulse must end, so the
marks had to become dependable: `art.js` now also sweeps a slot whose
image is complete but unmarked after every `htmx:afterSettle` and
`htmx:historyRestore`, and a `MutationObserver` on the two marks puts back
one idiomorph strips (proved by morphing a loaded card with a mark-less
copy: the mark is back before the next frame); the Skeleton is
`display: none` once marked, pulses only while `art.js` runs
(`html[data-art-watch]`), and stops after 15 runs (30 s), the backstop for
any mark still missed. Off-screen cards under `content-visibility: auto`
have no style, so no animation: Movies with images held runs 27 pulses on
a phone, 56 on a desktop, and none once the images in view have landed,
after a boosted navigation and Back, after the kept tab is put back, after
a reload (7 linger in the band Chrome renders beyond the lazy-load
margin, for at most 30 s). Note that a script measuring every card's rect
(the QA kit's frame sampler) styles every skipped card and starts every
pulse; the bound ends them. Reduce Motion: no pulse. Cost against the
first build, medians of seven runs in a private browser on a loaded shared
machine: elements on a filled Movies 20,564 to 21,859 (one per card); the
fill's style 922 to 1,057 ms, task 3,506 to 3,705; a 12-step scroll
unchanged (style 2,099/2,073, task 7,447/7,704); inside the first build's
own spread, and a pseudo-element variant of the Skeleton for grid cards
measured the same, so the component stays everywhere. CLS 0 on arrival.
Guard: `TestEveryItemImageStandsInASlot` (a wrapping slot whose image can
load holds one Skeleton before it; a slot with no art holds none and says
so), falsified by dropping the Skeleton from `views.poster` and from a
library card, by dropping `data-art-empty`, and by hiding rather than
removing the ended Skeleton.
**QA of the second build, and the repair** (2026-12-08). QA found the grid
slower than without placeholders (desktop Movies, medians of six: fill
style +54%, scroll style +90%, scroll task +27%), a tablet keeping 16
loaded slots unmarked for some seconds after a big scroll, and a failed
title logo drawing the broken-image glyph and its alt text over the hero.
Measured one cause at a time (CDP trace thread time, which a loaded host
inflates less than wall time): the pulse from the first paint started one
composited animation on every card a scroll renders (1,099 in a 12-step
scroll; a still Skeleton cost what the base did; running pulses cost no
main-thread frame), a mark per landing cost a style pass each (102 to 62),
and the Skeleton leaving the layout on each mark cost +41% layout; the
stacking context and the `:is()` selectors were not measurable. Repair:
the Skeleton is still until `art.js` marks its slot `data-art-wait` -- on
screen (`checkVisibility` passes over a skipped card unread) and not
landed a second after the page last settled or scrolled -- and only then
runs the component's pulse (so a quick image never pulses and a scroll
starts none; the ones still loading pulse a second after it rests); a
failure is marked at once, landings together when idle (at most 500 ms);
the ended Skeleton is `visibility: hidden; animation: none`, not
`display: none`; `html[data-art-watch]` is gone (the wait needs the
script anyway); every rule ends in a hook of its own, the Skeleton
carrying `data-art-skeleton`. The wait check also sweeps complete
unmarked images, the late marks QA saw (rerun: none, tablet and desktop).
A failed title logo is `display: none` and the heading it kept for a
screen reader comes back in the hero's Display style (CSS on the marks;
`detail.templ` untouched). Against the base after the repair: no pulse
started by the fill or the scroll; trace fill style +6%, scroll style -3%,
scroll layout 0%, scroll task +2%; QA's counters fill style 0%, fill task
+1%, scroll style +6%, scroll task +1%. Guard additions: the still and
waiting Skeleton rules, the hidden end, the logo fallback, no `:is()` list
in the block; falsified by a pulse from the first paint, an `:is()` list
put back, the logo fallback's sibling combinator narrowed, and the
Skeleton without its hook.
**Cheap :has** (owner, 2026-12-08: "fix the performance problem"). On a
library tab of 1,295 cards every element added anywhere -- a toast, a menu,
a swap, the card action bar -- cost about 95 ms of style, and an insertion
inside the grid another 16 ms: Chrome restyles far more than the rule
styles for three kinds of `:has()`, measured one rule at a time. Since then
an insertion in `<body>` costs 0.1 ms, in a poster 1 ms, Movies to TV runs
88/176/102 ms of long tasks (was 190/360/130). The rules, for every
`:has()` in `ui/assets/css/*.css`, the vendored components' utilities included:
- Never a `:has()` inside `:is()` or `:where()`: Tailwind's `group-has-*`
  compiles to `.x:is(:where(.group/g):has(A) *)`, and the whole document is
  restyled. A vendored one is dropped with `@source not inline(...)` in
  `input.css` and written flat after it (`:where(.group/g):has(A) .x`,
  same specificity and order), or a view's class is replaced by a rule.
- Never a `:has()` on `html`, `body`, `#page-body` or `[data-shell-page]`:
  the page is re-read at every insertion. What a rule wants to know about
  the page is a fact on `<html>`, `html[data-with-*]`, set by
  `views.pageFacts` (an inline script right after `#page-body`, before the
  first paint; again after a swap that brings a page body, a kept tab,
  history, an open or closed dialog or add hit, select mode, and livetv.js
  moving the page bar): `hero`, `back`, `empty-nav-row`, `library`,
  `strip`, `head-actions`, `bottom-bar`, `page-bar`, `search-home`,
  `dialog` (`add-sheet` went with the add hit's collapsible, 2026-12-08).
  Each fact is the selector its `:has()` held.
- A `:has()` on an ancestor of the styled element (`A:has(x) B`) restyles
  every element in the document that B's last part could match, wherever
  A is: B must be rare (a class, an id, a specific attribute), never a
  `[data-slot]`, a `*`, a `:not()` alone or a common tag. Better forms: a
  sibling (`[data-card-link]:focus-visible ~ [data-card-art] ...`), or a
  `:has()` on the styled element itself setting a custom property its
  descendants read (`[data-card-art]:has(:focus-visible) {
  --_avail-mark-opacity: 0 }`, the menus' `--menu-lead`).
- A `:has()` on the styled element itself whose argument reaches every
  descendant reads all of that element at each insertion inside it: never
  on an element holding a page or a grid. The item group's gap for small
  items and the sidebar wrapper's inset background are written for the
  children alone (`:has(> [data-size=sm])`).
- An argument naming a pseudo-class (`:focus-visible`, `:checked`,
  `:hover`, `:placeholder-shown`), a `:not()` or any attribute is re-checked
  at every insertion; a class or an id only when one comes or goes.
Guards: `TestAppCSSHasIsCheap` (the first three, on the built `app.css`)
and `TestNoElementHoldingTheGridLooksThroughIt` (the fourth, on a rendered
library tab); both falsified on the stylesheet before. Appending a last
child to `#page-body` or `[data-shell-page]` still restyles the old last
child's subtree (Chrome's `:last-child` bookkeeping, ~58 ms on Movies); no
code does it but a swap, which restyles the page anyway. The tablet's
`html:has(#page-body:not(:has(...)) ...)` edge rule (2026-12-01) nested one
`:has()` in another, which no browser accepts, so the collapsed navigation
row's edge stayed two rows deep, blurring an empty band, until the fact made
it apply. Proved in a browser against talos's data at 1600, 900 and 500 px:
every fact against its old selector on 16 pages, boosted, Back and full
loads; card focus and hover, the action bar and the availability glyph,
menus, a dialog, select mode, the add sheet, the hero glass.

**A library grid fills in frame-sized slices, its A-Z index lands, and Back
returns to the same place** (the designer's ruling R1-content-B2, 2026-12-08;
style guide §4.5.1, "An empty library tab"). QA measured 110-267 ms tasks and
200 ms frame gaps while a tab filled, 300-450 ms of script per scroll, letters
that landed a row off or not at all mid-fill, and Back that re-fetched the tab
and lost the scroll. Causes and changes, in `library.js` and `jump.js`: the
progress line wrote `--nav-progress` on `<html>`, an inherited property, so
every slice restyled the whole document (~115 ms on Movies); `feedback.js`
now writes it on `#nav-progress`. The fill places 24 cards a task
(`SLICE`, one fragment append, `htmx.process` on each new card's link only),
yields with `scheduler.yield` inside an 8 ms `FRAME_BUDGET` and past it waits
for a frame (a yield continuation runs ahead of rendering: one 776 ms frame
measured), orders cards only once the manifest is complete, and fires
`clustarr:cards-placed` after each slice. Hover after a scroll waits for a
real pointer move (Chrome sends boundary events, no move, after a scroll) and
a scroll drops an open title tooltip. `jump.js` caches the card list and
column count (a MutationObserver marks them stale), reads at most three rects
in a task posted after the frame, and corrects a landing after paint until two
checks agree within 1 px; a letter past the placed cards scrolls to the last
one, shows `[data-jump][data-pending]`, and lands when its card arrives; a
wheel, touch, scroll key or navigation cancels it. A skipped card's
`contain-intrinsic-block-size` is `--card-block`, the measured content height
of a rendered card (padding excluded; `content-visibility: auto` implies
`auto`, and no calc follows a `1fr` column), so the estimate matches at every
size and details setting. Back to a kept tab wraps htmx's `window.onpopstate`
(it runs before any capture listener), holds the tab's box across the visit,
aborts htmx's cache-miss request (`missXhr`) and restores the box at its
scroll in the first frame with no request; an htmx entry records
`libraryScroll` so a cold Back scrolls once the fill reaches it. A pop that
leaves or lands on a `{modal:"sheet"}` entry is not a navigation. An empty tab
(`data-empty-tab`) disables Select, Filter and Sort (`data-empty-disabled`,
`--label-4`) and shows the Empty component with an "Add <Noun>" capsule; the
stream re-enables them. Books count "authors". Proved against talos's data at
1600, 900 and 500 px, three private runs each: desktop long tasks 6-12 (max
97-170 ms) from 15-18 (126-267 ms), gaps over 150 ms 1-2 frames from 5-6;
phone max 73-86 ms from 106-150; scroll script 34-40 ms from 302-447; 52 of 54
letters within 2 px (Z, at the document's end, cannot reach the top); Back's
first frame at the kept scroll with no GET. Left to other owners: `shell.js`
`closePopups` and `onScroll` and `find.js` `placeAll` on scroll.

**A hover restyles only what is hovered, unfilled rows have a stand-in, a
kept tab rests, an empty tab is proved** (the designer's ruling R2-content-B2,
2026-12-08; style guide §4.5.1 "Rows still to come", §4.5.8). Four 900 px
wheel steps with the pointer resting on the filled Movies grid restyled
14,661-15,473 elements (2,940 in one pass). Three causes, each a selector
Chrome invalidates by feature, not by what it styles: the vendored sidebar's
`peer-hover/menu-button:*` compiles to `:is(:where(.peer/menu-button):hover
~ *)`, keyed on `:hover` with a universal sibling and the whole subtree, so
each card scrolled under a still pointer restyled every later card -- it is
an `@source not inline` entry now, drawn as `[data-sidebar="menu-button"]:hover
~ :is([data-sidebar="menu-action"], [data-sidebar="menu-badge"])` (no row
renders either today; a badge injected beside a nav row still takes the
accent on hover, identically before and after); the chrome dim rule keyed on
`html[data-scrolled]`/`html[data-with-hero]` ended in the glass list, which
the 1,295 card arts match by feature, so crossing scrollY 4 restyled them all
-- the html-keyed rule now sets `--chrome-glass-bg`/`--chrome-glass-bar-bg` on
the bars alone and the glass reads them with the at-rest tints as fallbacks;
and `dropTooltip` skipped a card's title tooltip that was attached but not
shown, whose trigger then opened and positioned it as cards scrolled under
the pointer -- a scroll (and now the wheel, which comes a frame or more
earlier) removes any attached clone. After: 2,781-2,837 elements, at most
474 a pass, no `peer-hover` invalidation, no `data-scrolled`/`data-with-hero`
invalidation inside the grid (the first step from scrollY 0, and a card press
onto a movie page), 0 `computePosition` calls during the steps (desktop,
private sessions, three runs each; `content-visibility: auto` stays). Rows
not delivered yet are one Skeleton after the last card (`views.gridPending`,
`[data-grid-pending]`): `library.js` measures the columns, row pitch and one
SVG tile of the Skeleton Card (poster on `--art-fill`, falling back to
`--platter-solid-2` until the artwork placeholders land, title and year lines
on `--fill-4`) with the card it already measures, sizes it before the first
frame after the manifest and once a slice, inserts each slice before it, and
removes it when the fill ends; the total rides on the element (a kept tab's,
put back, is its own). Phone-app, cards held 2.5 s: the page is 103,551 px
from the first frame after the manifest (final 103,530), no shift from the
fill, the tiles show at the foot, one pulse animation (none under Reduce
Motion), no spacer after. `jump.js` counts the held rows once (its range was
the placed rows plus the rows still to come, which the spacer now holds: at
the foot the handle read 51%) and a row not placed yet scrolls into its place
among them. A kept tab pauses its fill (`data-fill-paused`, `filling` cleared,
no slice runs) and `restoreKept` resumes it from the next undelivered card;
TV pressed mid-fill shows no `[data-filling]` outside `#page-body`, and Back
ends at 1,295 of 1,295 (desktop and phone-app). Also in `library.js`: one
listener for `[data-submit-form]` (Rescan Library and an item's "…" rows
posted twice); Escape leaves select mode unless a `dialog-content` or
`sheet-content` is `[data-open]` (the sidebar's sheet is always in the
document); the action bar and title tooltip arm for a hovering mouse or pen
only, and on focus only from the keyboard (a long-press's menu gave focus
back to the link, `:focus-visible`, and drew both); the kept shell's snapshot
drops htmx's in-flight classes (a restored sidebar link kept
`.htmx-request`); a Sort or Filter swap of `#library-page` turns scroll
anchoring off until it settles (htmx inserts the new page before removing the
old, and anchoring moved the scroll by the new page's height, then the
removal clamped it: 800 landed at 5,741 in 2 of 5 runs; 0 of 8 after).
Not a bug: `shell.js` `onScroll` calls no `getAnimations` (0 calls in four
steps, both builds); the review's 287 ms was the QA kit's own settle
(`document.getAnimations()`). The empty tab: `TestAnEmptyTabDisablesSelectFilterAndSortAndOffersAdd`
renders an empty Comics tab and a filtered Movies tab through the handler
(falsified: `tb.Total == 0` made `false`, and made `tb.Shown == 0`). Still
before the fill, on phone-app in both builds: one shift of `#library-page`
(y 62 to 14, CLS 0.05) at the first frames.

**A fill belongs to the page it started on; the phone's "…" is always
enabled** (the hotfix after round 2, R2-hotfix-H1, 2026-12-09; style guide
§4.5.3). Two P1 regressions of round 2's second commit. (1) Back onto a kept
tab while another was mid-fill showed an empty grid: Movies kept, TV opened
and filling, TV's stream frame arrived while TV's `/cards` answer was in
flight and waited in `pendingManifest`; `keepPage` paused TV's `filling` but
left that frame in the closure, Back put Movies back, TV's answer was dropped
(its grid not shown) and `applyManifest` then applied TV's frame to Movies as
a live one -- `orderCards` removed all 1,295 Movies cards, the count read
"249", and Movies asked `/library/movies/cards` for series ids in a loop
(traced with a `remove` hook: 3 of 3 phone-app runs on the round-2 build,
cards held 700 ms). Now every waiting manifest names its page
(`pendingPage`, set by the stream handler from the frame's own
`#library-page`, by `takePageManifest` and by `restoreKept`) and so does the
fill (`fillingPage`, by `setFilling`); `applyManifest` drops either when its
page is not the one shown; `keepPage` takes the page's newest manifest (the
waiting one, else its fill) into `kept.manifest` and clears both;
`takePageManifest` reads `#page-body #library-manifest`, never a kept tab's;
a failed answer stops only its own page's fill. Proved with cards held 700
ms, phone-app and desktop: Movies then TV then Back 5 of 5 each (own count,
own cards, 1,295 of 1,295, no `[data-fill-paused]` live); TV then Movies,
Music then Anime, Forward after Back, Back twice 150 ms apart (to Music),
the first tab left 150 ms after its load (before its first slice) and 1.2 s
in (mid-fill), 3 of 3 each; with no delay, Back still restores the kept
scroll with no GET. (2) Under 30rem Select All is a row of the bulk bar's
"…", and the "…" carried `data-bulk-action="more"`, so `render()` disabled it
with nothing ticked. It is `data-bulk-more` now, never disabled; the rows that
act on a selection carry a bare `data-bulk-action` and render as the menu
component's disabled item (`aria-disabled="true"`, `data-disabled`, 50%),
which `render()` toggles (a `role=menuitem` gets `aria-disabled`, a button
`disabled`); Select All carries neither. Proved on phone-app and phone-small,
Movies and TV: "…" enabled at 0, Select All ticks 1,295 (249), the rows come
alive, Done then Select returns to 0, bar geometry unchanged, invariants []
at 0 and all; tablet and desktop unchanged. Tests:
`TestThePhoneBulkMenuReachesSelectAllWithNothingSelected` (markup and
`render`) and `TestALibraryFillBelongsToItsPage` (library.js's ownership
checks), each failing on the round-2 sources; that Back shows Movies' own
cards and that Select All ticks every card only the browser proves.

**A fill looks its cards up in the grid shown, never the document** (round
3's probe, 2026-12-09, its one P0). After a Sort or a Filter change, Back
left the grid at the server's first 60 cards under a count of 1,295 (60 of
249 on TV, 60 of 515 on Anime), with no stand-in rows and no fill, until a
reload; so did Sort > Year, any other page, then the tab's own link. The
kept tab's box (`#page-keep`) stays in the document, and when it holds
another view of the tab shown it holds the same card ids: a pop keeps the
view being left in turn (`onPop`), and a link to `/library/tv` is not the
kept `/library/tv?sort=year`, so htmx fetches it beside the box.
`applyManifest`, `placeSlice` and `orderCards` asked
`document.getElementById` for a card, which answered with the kept copy for
every card the page shown did not have yet: nothing was needed, the fill
ended at once. The link's path predates the batch (the build of cca9c99d8
shows 60 of 249 by it; the three lookups and the kept tab are main's); Back's
is the batch's own, since round 1 made a pop keep the view it leaves.
`cardIn(g, id)` is the lookup now: the document's
first element with the id when it is a child of the grid given (the box is
the body's last child, so that is nearly every call), else
`g.querySelector("#" + CSS.escape(id))`, else nothing. Proved on a private
build, desktop TV and phone-app Movies, each failing on the build before:
Sort > Year, Back (249 of 249, no duplicate id), Forward (the kept Year view,
its own order), Back again; Sort > Year, Downloads, the tab's link; a filter
chip removed, Back; and round 2's Movies, TV mid-fill, Back, Forward still
holds. Test: `TestALibraryFillLooksItsCardsUpInItsOwnGrid` (the three callers
hold no document lookup), failing on the sources before; the fill itself only
the browser proves.

**A library grid's hover bar takes its press, its art is flat at rest, the
progress line has one writer, and the index is on the keyboard** (the
designer's ruling R4-content-B1, 2026-12-13; style guide §9a, §4.5.8,
§4.5.3). Found and changed:
- The card action bar's buttons could never be hit on a desktop: the
  art's transform and `will-change` made it its own stacking context under
  the card's link (z 1), so a press on Search opened the item. In a library
  grid the art is `z-index: 2; pointer-events: none` (input.css), and only
  the bar's buttons take the pointer, while hovered or focused as before; a
  press elsewhere on the poster falls through to the link, touch and select
  mode unchanged.
- Every card was a 3D context and a layer (`perspective` on the tile,
  `will-change: transform` on the art): Music held 288 layers on the old
  build (165 with the old rules injected into the new one), Movies 126 to
  149, and a wheel step was mostly Layerize. The art is `transform: none`
  at rest; the hovered art's transform begins with `perspective(...)`;
  keyboard focus lifts with a 2D `scale`; reduced motion keeps it flat.
  Measured in a private browser, median of three, 8 wheel steps of 300 px:
  both tabs hold 24 layers; Movies 724 ms against 1,235 with the old rules
  injected and 1,940 on round 3's build; Music 668 against about 800
  injected and 1,264 on round 3's build (the rest of Music's scroll is
  hover style, preload requests and paint, not layers).
- A Back that htmx restores from its cache, taken while a library tab was
  filling, left `data-navigating` and `data-progress` on the page returned
  to for good: the fill's line had no end once its tab was kept. feedback.js
  is now the only writer of the line's attributes and of
  `#page-body[aria-busy]`; `clustarrProgress` has `start()` and `end()` (a
  pop htmx asks the server for, library.js's popLine), `set(f)`,
  `fillDone()` and `release()` (a fill giving the line up: it stays a
  pending navigation's or pop's, indeterminate, else ends). keepPage
  releases a fill's line, and a restore ends any line nothing holds.
- The A-Z bar was tab stop 1,351 of 1,400, after every poster: it is now
  before the grid and one roving Tab stop (jump.js: arrows, Home, End,
  Enter, Space; a keyboard jump focuses the card it landed on), and a
  letter lands its card 4 px under the chrome's foot (the top bar and the
  toolbar in its row), not under the bar's own 7.5rem top, which had left
  68 px of grid above it since the toolbar moved into the top row.
- Escape in select mode from the keyboard did nothing while the focused
  card's tooltip was open (its dismissal stops Escape on the link), and
  focus stayed on the card or on `#page-body`. library.js hears Escape in the
  capture phase, still yields to an open menu, select, popover, sheet or
  dialog, and puts focus on the Select toggle.
Proved in the browser with the QA kit (scratchpad
`rounds/r4/fix-R4-content-B1/`: hover.js, layers.js, variants.js,
arrival.js, tilt.js, progress2.js, siblings.js, keys.js, handle.js,
escape.js, replay.js); guarded by `TestLibraryGridPressLayersLineAndIndex`
(falsified on `will-change` back on the art, and on library.js writing
`data-navigating`).

**Cheap restyles** (owner, 2026-12-31: "Stop whole-document restyles on
interaction. Move --foot-clear off <html> onto the few elements that read it
... Also find the rule that makes one node inserted under #page-body restyle
most of the page" -- "Approve"). Measured with the page at rest, pending style
flushed first, on the TV grid (8,813 nodes) at 402 px, in Chromium and in
WebKitGTK 2.54 (the nearest engine to the phone's that runs here; not the
iPhone):

| one change | Chromium before | after | WebKitGTK before | after |
| --- | --- | --- | --- | --- |
| a node added under `#page-body` | 30 ms | 0 | 260-290 ms | 0-1 |
| that node removed | 30 ms | 0 | 270-330 ms | 1 |
| the sheet's mark on `<html>`, on / off | 48 / 42 ms | 6 / 3 | 523 / 529 ms | 9 / 7 |

(Movies, 25,202 nodes, Chromium: 90 ms to 0 for the node, 110 / 102 ms to 5 / 3
for the mark.) Three shapes of rule, and the rule for each (style guide §14.2,
C15 to C17; `TestAnInteractionNeverRestylesTheDocument`, which reads the theme
and the built sheet):

- **A custom property on the root under a mark a press toggles.** The sheet's
  `html:is([data-with-dialog], [data-with-pending-sheet]) { --foot-clear }`
  was the last one (the selection bars' went on 2026-12-14): every element
  inherits a custom property, so each open and each close restyled the
  document. The toasts are the only reader that a sheet does not cover, so the
  mark sets it on the toast viewport. The page facts written at a navigation
  (`data-with-bottom-bar`, `data-with-empty-nav-row`) stay on the root: the
  body is new then anyway.
- **A structural pseudo-class before a descendant combinator** (Chromium).
  `.glass-pill > :last-child :is([data-slot$="-trigger"], ...)`, the button
  group's two twins of it and a release row's `:not(:last-child) > trigger`
  put every `[data-slot]` element under the changed node's sibling into the
  invalidation. The pill's ends are now two private properties set on its
  first and last child (`--_pill-start`, `--_pill-end`) and read by the one
  nested trigger rule; the group's nested button is reached by a child
  combinator and its class; the row's line region reads `--_line-hit-*` set
  on the row.
- **A structural pseudo-class tested first** (WebKit). WebKit records that an
  element answered `:last-child` whenever a rule tests it, matched or not,
  and restyles that element's whole subtree when a sibling is added after it
  or the last one is removed. A selector is rejected before the test only by
  the element's own tag, class, id or attribute in the same compound, or by
  the ancestor filter, which knows class names and attribute *names* (so
  `data-slot`, which is everywhere, rejects nothing). Fourteen rules tested
  it on every element, each alone enough: Tailwind's ten `space-y-N`,
  `divide-y` and `divide-border` (`:where(.space-y-N > :not(:last-child))`
  is one compound with nothing to reject on), the button group's
  `:is([data-slot="button"], .group/button):last-child` and the tables'
  `:is(th, td):last-child` (WebKit tests the structural pseudo-class before
  an `:is()`). The utilities are `@source not inline` entries redrawn with
  the class as a parent compound, in a layer `between` declared between
  Tailwind's components and utilities so they still lose to every utility as
  a zero-specificity rule did; the other two name each alternative in its own
  selector. A step of `space-y` a view starts using is added to both lists
  ("Space between" in `input.css`); the guard fails on Tailwind's own.

Nothing drawn changed: the computed corner radii of 3,261 elements on 18
pages and the computed margins, borders and cell paddings of 3,378 children
of a stack, a divided list or a table row on 53 pages, each at three sizes,
are the same before and after (the Activity page differs by its live rows).

**Left as measured.** (1) In Chromium a node added *before* a large sibling
still costs 40 ms on the TV grid (100 on Movies): eight sibling-combinator
rules whose first compound has no class or attribute (`[data-episode-meta] >
* + *::before` and its two twins, `br ~ *` in a settings row's description,
the sheet group's `~`, the find count's `+ kbd`, and two of the vendored
`typeset.css`, `h1 + *` and `hr + *`) put the whole next sibling into the
invalidation, each alone enough, so ours cannot fix it without the vendored
two; WebKit pays 1 ms for the same change, and nothing in the ui adds a node
before the page's content. (2) The vendored select item's `*:[span]:last:*`
classes test `:last-child` on every span: a *span* added last under
`#page-body` and removed again costs WebKit 300 ms on the removal; the ui
adds none there, and the three rules are pinned in the guard. (3) A custom
property changed on the root still restyles everything (320-540 ms in
WebKitGTK); no rule does it at a press now.

**How it was found, for the next one.** A rule is switched off in the page
by its `selectorText`, never by deleting it, and the change is timed after a
flush. In Chromium one page serves every trial
(`~/.cache/clustarr-users-mobile/perf/bisect4.js`). In WebKit an element's
marks outlive the rule that set them, so each trial runs on a fresh
`cloneNode(true)` of `#page-body` (`wk5.js`), the probe node is removed
before the next trial, and the probe's tag matters (a span found the select
item's rules, a div did not). WebKitGTK under xvfb paints no frames, so
pending style accumulates until a script asks for a computed value: an
unflushed first measurement reads as a cost of whatever is timed.

**A poster's mark carries no backdrop** (owner, 2026-12-31: "Take blur off
scrolling content. Every poster's availability mark has a backdrop blur ...
A solid fill on the marks keeps glass for the fixed bars only" -- "Approve").
The glyph's circle was `rgba(0,0,0,.55)` over `blur(8px)`: one backdrop pass
for each poster with a mark while a grid scrolls (22 on Movies, 26 on TV
today). The designer ruled the replacement (style guide §7.4): opaque
`--platter-solid`, the 0.5px light edge kept, no shadow, nothing translucent
(without the blur a poster's lettering crosses the glyph, at .78 still);
Increase Contrast raises the edge to .5 with the bar's, and the Reduce
Transparency override went, being the same thing lighter. With the grids at
rest no element under a library grid has a computed backdrop-filter at any
size (Movies 1,494 cards, TV 462, Music 387, Anime 521), and a card's action
bar is not in the document until a pointer hovers it. The designer passed
the built captures (missing on five kinds of art; in flight, below the
cutoff, deleting and an artist's round card drawn by swapping a live mark's
inner markup for the server's, no item being in those states; Increase
Contrast). Guarded by `TestAPosterMarkHasNoBackdrop`. Not measured: the
scroll itself, which is the phone's to show. Still blurred and scrolling
with content, deferred: the item page's clear-glass hero buttons and a
season row's action buttons.

**Two vendored scripts come from the fork** (owner, 2026-12-31: "Fix the
component bundle's observer upstream" -- "Approve"; "get the label
measurement cached upstream in shadcn-templ (the chart code is vendored, so
it is not ours to patch)" -- "Approve"). `ui/components/chart/chart.js` and
`ui/components/baseui/lifecycle.js` are those of
`github.com/mediactl/shadcn-templ`, branch `perf/both`: upstream `main` at
8fd627dd (v2.1.0) and one commit each, `perf/chart-string-size-cache` and
`perf/lifecycle-incremental-sync`. Upstream takes an issue first and a pull
request only after the maintainer's yes, so the two are open as
axadrn/shadcn-templ#675 and #676 with the branches linked, and no pull
request is: the dependency rule's "with the PR opened" waits on that yes.

- **The chart** measured every tick label in a hidden span on every render
  pass, each animation frame included, a forced layout a label (Recharts,
  which it ports, keeps an LRU). It keeps the sizes now, keyed on the text
  and the span's computed styles, cleared when fonts finish loading.
- **The lifecycle observer** ran `document.querySelectorAll` once per
  registered component (22 here) on every batch of mutations. It reads what
  the batch added or changed; what only a full query finds (a match through
  an attribute alone) waits for a sweep at most 250 ms after a change. No
  component here mounted late or not at all in the checks below.
- **In the app** (Chromium, phone viewport, medians of 5, the build without
  the commit against the build with it, on a busy machine): the Dashboard's
  label measuring 1,023 ms to 162, its forced layouts 8,248 to 1,497 and
  layout time 592 ms to 155 (script in all 716 to 614); on Movies the
  observer's script 751 ms to 203 on load and 1,060 to 189 during a tap's
  navigation and fill. The 18 control pages at three sizes wire the same
  components on both builds with no new error; a menu, a menubar and a sheet
  open and close; six charts show their tooltips and are drawn again after
  Movies and back; WebKitGTK draws the charts and wires the components.
- **How they were vendored**, never by hand: a docs server of the branch
  (`go tool templ generate && go build ./cmd/docs`, run with `PORT` and
  `BASE_URL` set) is a registry, and `shadcn-templ add chart --overwrite
  --registry http://localhost:<port>` (CLI v2.0.0-beta.10) writes both
  scripts and rebuilds the bundle; `templ fmt` on `chart.templ` and
  `golangci-lint fmt` on `scale.go` put back this tree's formatting, the
  only other difference.
- **MUST:** an `add` of chart or of any component that carries `lifecycle.js`
  from the public registry puts the old scripts back, silently, until
  upstream releases the fixes. `TestTheForksScriptsAreVendored` fails then:
  vendor from the fork again, or, once a release has both, from the registry
  and delete the test and this entry's MUST.

**Only the cards near the screen are built** (owner, 2026-12-31: "Remove far
cards and fill on approach. This is the 4.9x row and also drops the long
background fill. It costs more: every card needs a placeholder from the first
paint, and Select All and the A-Z bar must read the manifest. There are still
no page boundaries; a fast flick shows skeleton posters briefly, as Photos
does." -- "Approve"). Pagination was tried before and "felt much clunkier":
no page boundary, no "load more". **This supersedes the fill of 2026-12-02 and
its pending-rows spacer** (the entries further down that describe the inline
`#library-manifest`, `data-filling`, `[data-grid-pending]` and the fill's
progress line are history).

- **The roots are the manifest.** The server renders the first
  `LibraryFirstCards` whole and every other card the view keeps as an empty
  root (`views.libraryBlank`: id, `data-ref`, `data-kind`, `data-fp`,
  `data-blank`), in order. So everything that read "all cards" from the grid
  still does and is right with no card built: Select All and the count,
  the A-Z bar and handle and their targets, `data-ref` selection (a ticked
  empty card shows its mark, and gets `role="checkbox"` back when filled),
  sort and filter (a view change is a new page; a stream frame adds, drops
  and orders roots, `blankFor` from the id and the grid's `data-ns`). Built
  on the server, not from the manifest by the script: the page is its full
  height at the first paint with no script at all. It costs Movies 438 to
  589 KB of HTML, 86 to 97 KB on the wire.
- **The band** (`library.js`, "The cards in view"): one screen behind, 2.5
  ahead in the scroll's direction, the first 12 cards and the focused card's
  12 neighbours (Tab) are filled; 1.5 screens past it they are emptied, never
  under an open menu or dialog. Cards seen (800) are kept as markup, so a
  scroll back or a Back fills in the same task; else `POST
  /library/{tab}/cards`, 48 ids, at most two in flight, for what is on screen
  or at least 24 cards. There is no background fill. A request that failed
  is asked again without a scroll (designer, 2026-12-31: "if cards don't
  arrive, the grid must retry and not stay grey for good"): after 3 s, then
  twice the last wait up to 30 s, and at once on `online`. Before that the
  next scroll after 3 s was the only retry, and a still grid stayed
  skeletons (9 s idle: 15 on screen at a phone, 35 at desktop; after: 0).
  `TestAFailedCardsRequestIsAskedAgain`.
- **Nothing moves.** Every card, filled or empty, is `--card-h` tall
  (measured; `--card-h-tall` for comics, books and audiobooks, two title
  lines). Before a script has measured, an empty card takes its height from
  its width by percentage padding, and paints its art's box; after, its
  background is one SVG of poster, title and year. No element: the root's
  pseudo-elements are the select mark's. A fill restyles 10 elements and no
  sibling (CDP trace; WebKitGTK 4-6 ms to fill or empty one).
- **`rootsOf`, not `grid.children`, in anything that runs per frame:** the
  live collection is walked again at each index once anything changed, and
  `takePlace`'s bisection cost 1.1 s of a 400-frame scroll.
- **Measured** (Chromium, 402x874, medians of 5, loaded machine, against the
  build before): Movies 14,715 to 3,107 nodes at rest (14,715 to 3,087 at the
  foot), TV 5,328 to 2,152; load task time 2,250 to 668 ms (Movies) and 534 to
  428 (TV); heap after GC 3.31 to 2.34 MB; no layout shift on load or scroll.
  Against it: the longest task on load 108 to 185 ms (Movies), and a scripted
  flick at 7,200 px/s shows a skeleton under one of three probe points in a
  median 21 of 989 frames (2 to 109).
- **Given up, deliberately:** the browser's find-in-page and a screen reader's
  linear reading reach only built cards (the in-app search and the index
  reach everything); a Back to a tab that was not kept shows skeletons at the
  restored place until the answer lands.

**A waited-for skeleton pulses, and a card says its place** (designer,
2026-12-31, on the entry above: its two follow-ups).

- **Pulse:** a skeleton still on screen 1 s (`PULSE_WAIT`, art.js's wait)
  after the page last scrolled, or with no scroll after the band found it,
  is marked `data-blank-wait`; only the visible ones. `input.css` runs the
  art's pulse on the root (the skeleton is its background), `--art-pulse-runs`
  times, inside `prefers-reduced-motion: no-preference`, and not while
  selecting (the root also draws the select mark). A scroll removes every
  mark, so none pulses during a flick; a filled card drops its own.
  `TestAWaitedForSkeletonPulses`. Measured: 0 marked at 0.4 s after a jump,
  15 of 15 visible at 1.3 s with 15 runs, 0 through a 2 s flick, no
  animation under Reduce Motion.
- **Place:** `library.js` (`numberCards`) gives each filled card
  `role="listitem"`, `aria-posinset` and `aria-setsize` (its place among the
  grid's roots; the grid is already `role="list"`, `item.Group`). The server
  writes none of the three, and an empty root has none: it has no name to
  read, and as a generic element it is not counted. The link keeps its own
  role, `checkbox` while selecting. So without the script the cards are no
  list items, as before. `TestAFilledCardSaysItsPlaceInTheView`. Checked in
  Chromium's DOM and accessibility tree (role); what VoiceOver says of the
  place is not verified.

**The bar's colours are mixed in oklab** (2026-12-31, the coordinator's QA of
the change below: a WebKit capture drew the bar's green teal; it predates that
change). `color-mix(in oklch, var(--green), #1c1c1e 35%)` blends hue, and
`#1c1c1e` has a faint blue one: Chromium keeps the colour's hue, WebKitGTK
mixes the two (195.7 degrees for green's 147). Measured on painted swatches,
green / orange / blue / red:

| mix | Chromium | WebKitGTK |
|---|---|---|
| oklch (before) | 52 140 68 / 169 102 48 / 33 102 169 / 170 58 56 | 0 143 145 / 175 91 104 / 61 97 171 / 161 58 113 |
| oklab | 53 140 70 / 168 103 51 / 35 102 169 / 170 59 57 | the same as Chromium |

All four states were off in WebKit, not the green alone. Mix toward a grey in
oklab or srgb, never a polar space. `TestTheBarIsMutedInASpaceWithNoHue`. Not
measured on the iPhone.

**A library card is nine elements** (owner, 2026-12-31: "Slim the card. Each
card is 16 elements and about 980 characters of class names. Drawing the
select mark and availability bar in CSS and merging the text wrappers would
get to roughly 9-10 elements" -- "Approve - but it must look the same and pass
inspection from the Apple UX Designer agent"). The card is its root, link,
art, poster, image, availability bar, title, year and details. What went:
the select mark's span, svg and path (the root's `::after`, and `::before`
for the ticked check), the Skeleton element (the poster's `::before`, keyed on
`data-poster="art"`), the bar's wrapper and its segment spans (one element
whose `::before` and `::after` are the first and last segments; a third is a
span), and the text wrapper. Every utility class on the card but `group/card`
is a rule in `input.css` keyed on the card's data attributes ("A card's own
look", `@layer components`, so what beat a utility still beats it);
`library.js` measures a card from its lines rather than the wrapper.
`item.Item` and `aspectratio` are no longer used by a card. A glyph (ring or
icon) is elements still: few cards have one. Kinds: every library grid card
(movie, series, artist, author, book, comic, audiobook); album and book tiles,
season rows, Find and Add New are unchanged.

Two things bit, both found by comparing computed styles card by card:
`text-footnote` as a declaration sets `letter-spacing` itself, where the class
also sets `--tracking` and the unlayered `:where(body *)` rule draws it (§2.3),
so a text style moved off a class must set `--tracking`; and the first
"baseline" preview was an older build than HEAD, so compare against a build of
the commit the change sits on.

Measured 2026-12-31 against a build of the parent commit, read-only on
talos's library: a card 16 elements to 9, its markup about 2,700 bytes to
1,130-1,170, a fill chunk of 200 cards 540 KB to 228 KB, Movies 25,202 nodes
to 14,744 and TV about 8,470 to 5,357. Chromium headless, phone viewport,
medians of five: Movies script 507 to 290 ms, style 248 to 211, layout 159
to 160, task 1,699 to 1,348; TV barely moved. WebKitGTK, a root custom
property changed on TV: 301-1,078 ms (six runs) to 156-230 (four), on a
loaded machine, so read the direction and not the figure. **Its MiniBrowser
opens a real window when `WAYLAND_DISPLAY` is set**, whatever `xvfb-run`
says: run no WebKit kit from a desktop session (owner, 2026-12-31: "Stop
popping up windows - use chromium or puppeteer like before").

Pixels, before against after at phone, tablet and desktop (95 states): the
one difference above capture noise is the ticked mark's check, which the mask
rasterizes about one device pixel off the inline SVG (31 pixels a ticked card
at 1x, about 160 at 3x); no positioning or sizing of the pseudo-element
removed it. Not seen on a phone.

An empty card root is what a later "fill on approach" can use: its
attributes are all the manifest need supply, its poster's ratio follows
`data-kind`, and both its pseudo-elements stay the select mark's, so a
skeleton for a childless root is a background image on it.

**Under 64rem a library's index is a fast-scroll handle** (owner,
2026-12-08, with a screenshot of the Plex app on an iPhone: "Ensure the Plex
mobile scroll component exists on our libraries in mobile view. ... When
moved, it allows quickly navigating through the alphabet similar to the
scroll mechanic in desktop - with the current letter displayed on the left as
a circle component (similar to button) with the letter in the middle"; the
designer's ruling, style guide §4.5.8). The A-Z bar is `hidden lg:block`, so
a phone, a phone in landscape and a tablet in portrait had no index and no
fast scroll (Movies is ~430 rows on a phone). `views.jumpHandle` renders
ahead of the grid (the keyboard reaches it before 1,295 cards) on every tab
that keeps a card, letters or not, and names the bar's letters; `jump.js` drives
both, one card list and one mapping: the handle's place over its travel,
times the rows the tab can scroll through (the tab's whole count,
`data-total`), is the row put 4 px under the track's top -- the thumb's
card-counting mapping in rows. What was found building it:
- An arithmetic scroll target drifted 5-8 px over 300 rows and named the
  wrong letter at the foot: a drawn card is 235.016 px and a skipped one's
  `--card-block` estimate 234.97. A drag frame reads its row's first card
  (one rect; the post-frame geometry read is skipped while held), and the
  foot's letter is counted from that row where it ends up.
- The press look holds through the drag on `[data-dragging]`, not only
  `:active`, which a captured pointer does not keep on every engine.
- The kit's `s.scroll` (CDP `synthesizeScrollGesture`) did not scroll this
  page in either build; swipes were driven with `Input.dispatchTouchEvent`.
- The handle is a flex item of the knob, never positioned itself: the
  interactive glass rules give it `position: relative` at (0,2,1).
- QA, 2026-12-08: a release, and every key, scrolled a further
  navigation row's height (+122 on phone-app), leaving the first row under
  the navigation row. `land()` corrected against `under()`, the A-Z bar's
  top, and the bar is `display: none` under 64rem (a rect of 0). Under
  64rem `under()` is the track's top; a release now leaves the grid where
  the drag left it (33043 held, 33043 released) and Home lands the first
  row 4 px under the track.
- QA, 2026-12-08: Books' (and Comics', Audiobooks') handle, never shown,
  was still a Tab stop and a slider with no value. It is rendered
  `tabindex="-1"` and `aria-hidden`; `jump.js` makes it a Tab stop and a
  slider only once it measures a grid long enough to show it.
- QA, 2026-12-08: mid-fade the handle was visible and took no touch (the
  kit's invariants flagged it 32x44, narrow hit). It now takes a grab until
  its fade ends (`[data-fading]`, cleared on the knob's opacity
  `transitionend`); a grab shows it again. Faded, it takes none.
Proved against talos's data on phone-app: nine stops of a top-to-bottom
drag on Movies, TV, Music and Anime each, the circle's letter equal to the
first title in view every time (36/36); a drag mid-fill (CPU ×4) only ever
moves forward and a release past the fill lands on arrival; a year sort
fast-scrolls with no circle (`aria-valuetext` "50%"); a poster under the
idle handle and 30 px beside the shown one opens; a swipe 30 px left of it
scrolls the page and never grabs; Sort's menu (z 90) covers it, a sheet and
the phone's search hide it; desktop 1600 and 1180 identical to the branch
(bar, thumb, letter M, thumb drag); reduced motion: no scale or translate.
Books (11 cards) has no handle: under three screens it never shows.

**The phone's search is a field in the tab bar's place, and overlays end
with their page** (the designer's ruling R1-overlay-B1, 2026-12-08, after
iOS 26's Search tab; style guide §4.3, "The phone's search"). QA found the
search circle's sheet put its results under the screen's foot, scrolled
Movies to its last card (scrollY 0 to 141,283), widened the page to
410 px, cost 0.5 to 10 s of layout on the 1,295-card grid, and outlived
the link tapped in it; a Sort menu opened while a navigation loaded stayed
over the next page; two overlays opened by presses 40 ms apart both stayed;
the tablet's drawer let an outside press through to the card under it.
One cause for the first four: the shell's glass rule gave the phone's
sheet `position: relative` (meant for the sidebar's panel), so the sheet
sat in the document's flow at its foot. Now only `sidebar-inner` is put in
position; the sheet keeps the component's `position: fixed`. Under 48rem
the search opens as a transparent row in the tab bar's box (the field and
a close circle; the tab bar hidden) with its results above it, placed by
find.js; `--kb` rides it above the keyboard (needs a device: the keyboard
cannot be emulated). Found in the browser:
- The sheet's focus manager focuses its first tabbable (the close circle)
  a frame after it opens; find.js focuses the field in the tap's own task
  (so iOS raises the keyboard) and, in a microtask after the manager's,
  takes the field back through `templ.focusManager.enqueueFocus`, which
  cancels the queued one. The 260 ms re-focus is gone.
- `html[data-search-mode]` with rules whose subjects were `div` or `svg`
  restyled every div and svg of Movies (73 ms): Chrome keys invalidation
  by the attribute's name, wherever it is. The sheet's rules key on a mark
  of its own, `#app-sidebar-mobile[data-search-row]` (3 ms); the `<html>`
  mark styles only `[data-tabbar]`.
- Opening on Movies now runs 3 to 15 ms of layout (was 0.2 to 2.5 s); the
  giant first task of a fresh tab is the harness's first frame, and is
  there for a tap on nothing.
- A popup is closed by its API (popover) or by an Escape keydown on it,
  which its dismissal stops there, so the sheet behind does not close.
- A Sort menu opened while a library tab loaded away keeps its trigger
  connected: the tab is kept in `#page-keep`. After a `#page-body` swap a
  popup whose trigger has no box is closed as well as one whose trigger is
  gone.
- Restoring scrollY at close by number moved the view when scroll
  anchoring had shifted it while the grid filled above: only a jump of
  half a screen is put back.
- The "/" key never opened the search: its guard matched the phone's
  mounted, hidden sheet (`[role=dialog]:not([hidden])`); it asks for an
  open dialog now.
shell.js holds the one-layer rules (`window.clustarr.closePopups`, the
search-mode watcher, the navigation and `popstate` listeners, the
after-swap orphan check) and the tablet drawer's scrim and Escape; find.js
the search's life (`window.clustarr.endSearch`). Proved on the preview at
phone-app, phone, phone-small, tablet and desktop: the acceptance list of
the ruling, lens-chaos `two.js` (12 pairs, at most one overlay) and
grids-other `race2.js` (TV and Movies, gaps 0, 120, 300 ms; Comics is an
empty tab whose Sort is disabled now).

**Navigation: the last press wins, a push lands at the top, and the shell
follows the width** (the designer's ruling R1-content-B1, 2026-12-08; style
guide §4.3 "Navigation", "The sidebar follows the width", "Art extends
under the chrome", §4.6). QA found two tab presses 0 to 100 ms apart ended
on the first about half the time, two card taps left the URL and title on
the second artist over the first's body, Library then Activity left
/library under the title "Downloads"; a card, a tab or a Back capsule
opened at the old page's scroll (837 of a movie page); a rotated phone,
iPad or narrowed desktop kept the docked sidebar over the page; the
phone's hero art stopped under the status bar; at a root font of 150% the
tab bar's labels ran together. Causes and changes:
- No request was ever cancelled: htmx syncs a request on its own element
  by default, so each link's answer swapped in arrival order and the
  title, URL and body could come from different answers. `boost.js` now
  numbers every `#page-body` navigation (a boosted link, a row,
  `subNavAttrs`, library.js's kept tab via `clustarr:navigation`) at
  `htmx:confirm` -- before hx-sync aborts the older, so its
  `htmx:afterRequest` already reads as superseded and lens.js keeps the
  glide to the last press (`window.clustarr.navSuperseded`) -- aborts the
  one on the wire with `xhr.abort()` (`htmx.trigger(elt, 'htmx:abort')`
  reaches only the element's own request, and a synced one is kept on
  `#page-body`), and drops in a capture `htmx:beforeSwap` any answer that
  is not the latest's. Links and `subNavAttrs` carry `hx-sync:
  #page-body:replace`. Found: htmx's preload extension asks through the
  link, so its hx-sync would abort the navigation on the wire at every
  card hover; boost.js stops that `htmx:abort` (marked at the preload's
  `htmx:confirm`) before htmx's own listener on `<body>`. navcache.js's
  answered request was never sent, so a real `abort()` raised nothing and
  htmx kept `#page-body` busy (the next press would have queued): its
  patched `abort` drops the answer and raises `onabort` itself. A
  `#page-refresh` redraw while a navigation is on the wire is dropped.
  shell.js's navigation listener ignores preloads (a hover closed popups).
- `shell.js` sent only `data-nav-link` rows to the top, at afterSettle (a
  frame late). Now any `#page-body` swap that pushed a URL (htmx pushes in
  the swap's task, `htmx:pushedIntoHistory`) is at 0 at `htmx:afterSwap`,
  focus on `#page-body`; `history.scrollRestoration = "manual"`.
- The sidebar's state was set once, by the server's cookie and shellBoot.
  shell.js now listens to the 64rem and tablet queries' `change` and puts
  the fresh-load state (cookie at 64rem and over, collapsed below, the
  phone's sheet closed and `_templOpenMobile` false), with the gap's and
  container's transition off for two frames, never writing the cookie.
- The banner's `margin-top: -.5rem` stopped at sat; it is `-.5rem - sat`
  with `padding-top: sat` on a `content-box` 5:4, the img absolute.
- The tab bar's sizes were rem. `--tabbar-h` 58px, `--tabbar-bottom`
  `max(12px, sab - 12px)`, `--fs-tabbar` 10px / `--lh-tabbar` 12px (the
  style guard wants a token, so the tokens are px), the bar's inset, gap,
  padding, item gap and glyph in px.
Proved on a private build against talos's data (scripts and logs in the
round's `fix-R1-content-B1`), with 100 to 400 ms of emulated latency where
a race needs the first answer still on the wire: the five tab sequences
20/20 each (phone-app), Channels then Downloads 20/20 (desktop), two artist
cards 19/19 (one run's first page had already replaced the second card),
Library then Activity 10/10 on phone-app and tablet (was 3/5 on tablet,
the title on one page and the body on another), the kept tab against a
tab press both ways; the lens never heads back (sampled every frame); 10/10
per link kind at scrollY 0 in the first frame after the swap on phone-app
and desktop (was 0/2 each); a sort keeps 800; rotations equal a reload's
state from the first frame; the banner's img at 0 with the title and
actions unmoved; the tab bar identical at 100, 125, 150 and 200%.

**The guide is never blank, Select answers at once, and focus rings
everywhere** (the designer's ruling R1-content-B3, 2026-12-08; style guide
§4.5.3, §5.6, §9.3, §13 item 2). QA found a flung guide blank for seconds
(16 tile GETs in flight, the hours row scrolled away, logos empty), Select
on Channels holding the page 1.5 to 2.8 s, a programme tap shifting the
grid, and controls with the UA's auto ring or none. Causes and changes:
- guide.js's loader holds at most 4 tile requests (an abandoned one keeps
  its slot until it settles: the server renders it anyway), asks nothing
  while scrolling (100 ms rest, 300 ms dwell), serves on-screen tiles first
  and drops what left the ring. An unloaded `[data-guide-tile]` draws
  `--fill-4` placeholder cells by mask. The hours are a sticky strip above
  the scroller (`guideHours`, `[data-guide-hours-bar]` at `--chrome-top`,
  `[data-guide]` is `overflow: clip`), kept in step by `scrollLeft`, not a
  transform, so its labels stay sticky. A logo's tile shows until its img
  decodes.
- A programme press records `#guide-scroll`'s and the window's scroll and
  puts them back while its sheet opens and for 250 ms after it closes; a
  press elsewhere, a wheel or a navigation key ends the hold. The kit's
  `s.tap` scrolls a cell into view before it taps, which was most of the
  reported shift (a real tap at the same point moved nothing).
- Select's cost was style: `[data-selecting] ... > *`, `th`/`td`
  `:has()` rules in primitives.css and Tailwind's
  `group-data-selecting/library:*` variants each invalidated the whole
  39k-node table. Now `data-select-cell`/`data-active-cell` hooks, scope
  custom properties (`--select-pass`, `--select-rest`, ...) read by
  descendants, `@source not inline(...)` for those variants with plain
  rules in their place, a fixed table with a `<col>` that opens and one
  translate animation on the table. A circle's own click was four events
  through every document listener (11 ms each, Select All 8.4 s):
  livetv.js's bulk path sets the inputs and paints on-screen circles in
  the same task, the rest 120 a frame.
- Focus: a base-layer `:where(button, input, ..., [role=...]):focus-visible`
  default ring; the Select toggle, search scope segments and sidebar Search
  ring gold; `.glass-pill` segments ring inside at -2px with their own
  corners. The range picker's out-of-band swap is `morph`; the Sources
  disclosure is `chevron-right`, rotated 90° open.
Proved on the preview against talos's data (scripts in the round's
`fix-R1-content-B3`): a fling then stop on desktop and phone-app had no blank
tile or logo frame, the hours strip in every frame, at most 4 in flight, all
in view in 0.75 to 1.4 s; Select and Done first frame 135 to 230 ms with a
first task of 140 to 250 ms (layout, prepaint and paint of the 750-row table
are the floor; the 100 ms target is not met), Select All 12 ms of script, its
on-screen circles in the first frame; programme taps 8/8 still on phone-app.

**One bottom frame for every sheet** (owner, 2026-12-08: "Ensure as well
that the existing items like selects that come from below in iOS media
properly frame the bottom of the screen as intended"; style guide §4.5.4
Frame, §4.5.5, §8, §12). Under 40rem every `dialog-content`, form or not,
stands 8 from the left, right and foot in the app and in a tab alike (it
was `.5rem + safe-area-inset-bottom`: 42 off the foot in the app, the tab
bar's dimmed labels and search circle showing under its rim), its top
corners 34 and its foot `--sheet-foot-r` (47 in the app, concentric with
the display; 34 in a tab), as tall as its content up to `--sheet-top`
(`--sat + .875rem`; md, lg and xl were forced to the full 756 px, 300 px of
empty glass under Custom Filter, a bulk Edit, a programme). The home
indicator draws over the glass; the content clears it by padding, the
body's or footer's `max(..., --sab)`. While `html[data-with-dialog]` the
tab bar, bottom bar and selection bar are `visibility: hidden` (the fact,
never a `:has()` on `<body>`). A short landscape phone gets a centred
28-radius card 8 off the foot, inside the 62 px side insets (it was a
full-height square slab from `x 21`, its last row in the home indicator),
centred by `margin-inline: auto`, because `translate: -50%` is what the
slide's keyframes animate. Sheets leave as they came: `sheet-down` over
`--dur-3` on `--ease-sheet`, the scrim fading as long; Base UI's dialog
runtime (`use_transition_status.js`) waits for the popup's animations
before it unmounts, and the phone rule's one `animation` never changed at
close, so there was none to wait for (gone in a frame). Under reduced motion
both fade over `--dur-2`, which outranks the `1ms` guard by specificity.
The menu family (menubar and context menus and every submenu, which kept
the vendored 100 ms zoom) all enter with `menu-in` and leave with a
`--dur-1` fade. The Live TV filter panel and the channels inspector under
48rem and an Add hit's sheet under 40rem take the same frame; the filter
panel slides both ways (livetv.js sets `data-closing`, hides it at
`animationend`), takes focus as it opens and gives it back to the circle on
Done or Escape. A programme sheet's poster is a 4rem 2:3 slot from the first
paint (`[data-programme-poster]`). Its remaining layout shift is the guide
behind it: guide.js's `edge()` finds each row's straddling cell with
`elementFromPoint`, which hits the scrim once a sheet is open, so it drops
every cell's padding (x 102 to 93) and the cells stay unpadded after the
close until a scroll. `--sheet-foot-r` joined the radius scale in
`TestTheUIKeepsToItsStyleGuide`. Proved in a browser against talos's data on
phone-app, phone, phone-small and phone-land: Root Folders and Indexers Add,
a movie Edit, Custom Filter, a bulk Edit, a programme, the filter panel, the
inspector and an Add hit, the exit sampled per frame.

**Live TV's bottom surfaces are Sheets by construction** (the designer's
ruling R3-overlay-B5, 2026-12-08, built 2026-12-13; style guide §4.5.2,
§4.5.4 "Other bottom surfaces"). QA found the filter panel and the
channels inspector framed as sheets by CSS alone: the inspector deaf to
Escape and the scrim, both with no Back entry (Back left the page), no
scroll lock (three swipes inside the filter scrolled the page 405 to
2,053), no grabber and, for the inspector, no bar. Cause: both were plain
panels restyled into a sheet's frame; nothing that makes a sheet a sheet
(the dialog runtime, modal.js's layer) ever saw them. Now
`channelsBottomSheets` renders two `views.Sheet`s (`SheetDetails`, empty
bodies): Filter (`#channels-filter-sheet`, `FormDialogSm`) under 64rem and
Add Channels (`#channels-inspector-sheet`, `FormDialogMd`) under 48rem.
livetv.js opens them with `window.templ.dialog.open(el, opener)` and only
moves content: the one `[data-filter-fields]` between the popover and the
sheet's body (`placeFilter`, at load, settle and the 64rem query; the
circle's `aria-controls` follows), `#playlist-pane` into the sheet at open
and back to the aside at `dialog-close`; the frame, grabber, bar, scrim,
scroll lock, focus trap, Escape, history entry and focus home are the
dialog's and modal.js's, and modal.js is untouched. The fields name their
form (`form="channels-filter"`, the select's hidden input given it by
livetv.js), and a `change` from outside the form is re-raised on it
(`htmx.trigger(f, "change")`), because the dialog portals the sheet to
`<body>`. History: a filter change while the sheet is up pushed its URL
through htmx, whose same-URL snapshot `replaceState` wiped modal.js's
sheet entry, so Done, Escape or the scrim then popped the filtered URL
(the table filtered, the address not) and Back moved the address without
closing the sheet. The sheet now holds the form's `hx-push-url` off while
it is up (`holdHistory(true)`) and, once it is down, pushes one entry if
the filters differ from the address (none after a Reset back to where it
began), marking the form `hx-history="false"` until htmx's next history
event so htmx caches no snapshot under the old address. Reset Filters is
always in the markup (`#channels-filter-reset`, in the form's
`hx-select-oob`) and clears in place: livetv.js unchecks the fields, sets
each select to its empty value, keeps the popover or the sheet up and
sends one `change`; it is a centred tint row of its own, a row's height
(44 on touch; it was 42). input.css lost the panel's three hand-made
frames (phone, 48-64rem card, 48rem landscape exception) and the
inspector's phone frame and slide; the popover (64rem up) and the trailing
panel (48rem to 1800px, non-modal, Done a 44 box of its own that returns
focus to the `+`) stay. A page swap clears `data-inspector-open` and the
held history. Two old faults found on the way: the popover's transparent
`body::after` catcher (z 55) sat over the search slot (z 31) holding it,
so no desktop press reached its fields (it is gone; a press outside closes
the popover and acts); and a select opens its list at pointerdown, so its
click lands on `<body>` and closed the popover: the outside test now reads
where the press began. select mode's Escape no longer counts a closed
Sheet as open. Edit Channel and the Links sheet are built as Edit N
Channels: every group `<h3 data-sheet-group-header>` over one
`[data-sheet-group]` (General, Guide, Stream and Advanced, the All Settings
group's header; one fill; the picker rows `[data-sheet-picker]` fill edge
to edge, their hairline at the group's span), the Active Switch before its
label, the form `novalidate`. Every Live TV sheet opener carries
`data-sheet-title` (the row link and All Settings "Edit Channel",
`pickerSheetTitle` for Category, Guide Channel and Plex Lineup; the Plex
picker is titled "Plex Lineup" now, as its row reads). Guard:
`TestLiveTVBottomSurfacesAreSheets` (`ui/livetv_test.go`). Proved on a
private build against talos's data (scratchpad `rounds/r3/fix-R3-overlay-B5`:
`repro.js`, `accept.js`, `changeclose.js`, `phonefilter.js`, `replay.js`;
`before-*` and `final-*`): phone-app both sheets 8 off left, right and
bottom, Add Channels at the large detent (top 76) and Filter at its
content height (top 371), radii 34/47, grabber 36x5, centred title, Done
trailing, lock hidden; Escape, the scrim and Back close them, keep the
path and focus the opener; swipes leave scrollY 0; Tab stays inside;
phone 34/34; 667x375 the 28-radius card (Filter 512 wide, Add Channels
651); tablet the centred Filter card and the non-modal panel (page
scrolls 0 to 485 beside it, Done 58x44); desktop the popover filters and
resets, no duplicate id; reduced motion only `sheet-fade-in`/`-out`;
pending frames and landed sheets read Edit Channel, Category, Guide
Channel and Plex Lineup; a change then Done, Escape, the scrim or Back
leaves the filtered address with Back to the unfiltered one and Forward
again, Reset then Done pushes nothing; a cold load, a return by Back and a
boosted arrival each open and close both surfaces and the Links sheet by
every route with one field set, one pane and no stuck lock. Left to
others: modal.js's `replaceState` wrapper keeps no sheet marker (any htmx
push inside a sheet meets it); the summary's Clear link is a 38x19 hit;
`htmx:historyCacheError` on Channels (the page is larger than htmx's
cache), on the base build too.

The look is Plex's native one (2026-10-22, after the iOS, tvOS and web
apps): one dark canvas, every surface a translucent white over it so the
artwork behind a page shows through the glass, Plex Gold the one accent,
12px corners. The tokens are rgba in `ui/assets/css/input.css` (and
`ui/theme/plex.json`, kept in step), so a `bg-card` or `bg-muted/50` is
glass wherever it is used; the frosted surfaces -- the sidebar, the top
bar, a page toolbar (`glass`), every card and `.panel`, every dialog,
menu, popover and tooltip, and the charts' tooltip (a bare
`.recharts-tooltip-wrapper > div` that `chart.js` paints `bg-background`)
-- take their blur, and a floating one its popover glass, from unlayered
`[data-slot=...]` rules there, never from an edit to a vendored component
or a class of a view's own (owner, 2026-11-04). Write only the standard
`backdrop-filter`: Tailwind's minifier folded a pair written with
`-webkit-backdrop-filter` into the prefixed one alone, which Chrome and
Firefox ignore, so nothing blurred outside Safari until 2026-11-04; it adds
the prefix itself. A blurred card is a containing block for fixed
descendants, which is safe only because every floating layer portals to
`<body>`. An item page's fanart is the page's
backdrop: the hero's `<img data-backdrop class="page-backdrop">` is fixed
over the viewport at z-index -1 with a `page-backdrop-shade` fading it
into the canvas, which is why the canvas is the html element's background
and the body and the sidebar's inset are transparent -- an opaque
background on either paints over the art (both did, the first two tries).
Library posters (shadcn items, not cards) do not blur (hundreds a page, a
layer each) and lift under
the pointer (`[data-library-grid]` rules, off under reduced motion). A
reload shows a rebuilt stylesheet since 2026-12-02 (the head names it by
its digest, `?v=`); until then `/static` was cached for an hour and such a
change needed a fresh browser profile.
Series monitoring is Sonarr's (2026-09-29): an episode is searched only
when its Series and the episode itself are monitored (the Episode
reconciler reads its Series, a Series' `spec.monitored` change wakes its
episodes, and the search worker drops an automatic task for an item no
longer monitored, as the *arrs' Monitored*Specification does); a season
toggle writes `spec.seasons[n].monitored`, which the
Series controller applies once to every episode of the season
(`series.SeasonCascade`, recorded in `status.seasons[].appliedMonitored`, so
an episode toggled afterwards keeps its flag) and to the season's new
episodes; and a monitored series monitors all of its seasons but the
specials (owner, 2026-10-27): a series is added with `addOptions.monitor:
unmonitorSpecials` -- the CRD default, the rescan's, an import list's and
Add New's first choice -- and the monitor toggle on an unmonitored series
(card, page, bulk editor, Edit dialog) also writes every non-special
season's `spec.seasons[n].monitored` (`actions.MonitorSeries`,
`AllSeasonsMonitored`, under the read resourceVersion), which the cascade
applies. A series already monitored keeps its season flags: the owner chose
not to monitor the 6,967 missing episodes of the 331 series already in the
library. From 2026-09-29 to then a series was added with `none` and
searched nothing until a season or an episode was turned on, after the
rescan's first `all` default queued 5,718 episode searches for a 147-show
library. Specials never count
toward the series: `status.episodeCount`, `episodeFileCount`, `nextAiring`
and `previousAiring` leave season 0 out (`series.Rollup`, as Sonarr's series
statistics do), and only the Specials row of `status.seasons` counts them.
A series' library status is read from its episodes
(`projection.seriesStatus`): Downloading while an episode's grab is in
flight, Missing while `status.missingEpisodeCount` (monitored, aired, no
file -- phase Wanted) is above zero, Downloaded once files are on disk and
nothing is missing, else Unmonitored. A Series has no file of its own and
its phase is only Ready, Pending or Unmonitored, so the movie rule read
every monitored series as Missing until 2026-09-30.

Each item should show the cover art, monitored status and selected quality profile

The **Live TV** section (2026-10-27, the direct-tuners and ui design's
§5; Dispatcharr's pages in the Plex look) is a sidebar entry after Library
with three sub-entries swapped like the library's (every sub-entry carries
the whole menu out of band, `#app-nav`). **Channels** (`/livetv/channels`)
lists every IPTVChannel by number with its resolved name, group and logo
(`ui/projection.LiveTVChannels`: the overrides, else the guide index and
the playlist), edits number, name, active and the EPG mapping in place
(`actions.EditChannels`: the channel read again through the apiserver,
refused as a conflict, said in `#action-status`, when its
`metadata.generation` is not the one the page read, else one merge patch
under the version just read -- never the page's `resourceVersion`, which
the controller's status write after every edit made stale within a
second), edits in bulk (a delete asked about first), copies each
channel's tuner stream URL and each block's HDHR/M3U/EPG URL, and pages
the provider's playlist beside it, where an entry the provider's filters
admit (`pkg/iptv/filter`) is added as a channel at the next free number
(`actions.AddChannel`). The **M3U/EPG Manager** (`/livetv/sources`) lists
each provider's playlist, guide and blocks, refreshing every 10 s, with
"Refresh now" (the `clustarr.io/livetv-refresh` annotation) and the
settings forms of both kinds (`iptvproviders`, `iptvchannels`, which the
Settings page does not list). The **TV Guide** (`/livetv/guide`) draws the
guide index in six-hour windows at 7.5 px a minute, loaded as they scroll
into view, times in the browser's zone (`ui/assets/js/guide.js`). Since 2026-12-03 (the
stateless ui design, phase 5) the playlist, the guide's channels and the
guide index are rows the executor writes (`pkg/iptv/tables`) and the pages
read a page of through `LiveTVGuideService`; the lineup plan and the Plex
lineup are read from the `clustarr-livetv` store per request, kept nowhere
(`ui/livetvstore.go` is deleted). The ui serves logos
at `/livetv/logo/...` from the tuner's stored copies. There is no playback
in the browser and no DVR page (design §5.8, §5.9).

**Overlays keep to the safe frame, give focus back and close on Back**
(2026-12-08, UI batch round 1, overlay batch 3; style guide §5.9 and
§4.5.4 Closing, Focus). Four causes, found in the browser: (1) the vendored
`useAnchorPositioning` pads collisions by 5 px, so a select or menu went to
y=6 under the status bar, over the tab bar and into the home indicator;
`ui/assets/js/portals.js` wraps it (the components stay vendored) and gives a
caller that names no `collisionPadding` (none does) the safe frame, read
from a hidden `env(safe-area-inset-*)` probe and the showing tab, bottom or
bulk bar, measured again after every position (a changed frame restarts the
positioning, so a rotation refits), and closes a popup by an Escape once
its anchor has left the screen (a popover scrolled off the top had stayed
open, holding the Activity poll). The select's list is now its scroller
(`[role=listbox]`, as select.js's arrows and aligned mode expect) and a
popover is capped to `--available-height`; its overscroll is contained only
when it is capped (`data-overflows`): Chrome's contain on a scroll container
with nothing to scroll swallowed the wheel and the page under it never
moved. (2) A sheet opened from a menu item lost its opener with the menu:
`modal.js` records the control pressed (capture phase; a menu's item stands
for its trigger, a context menu's for the row), resolves it again by id or
an ancestor's id and path after a poll's redraw, and puts the focus there
at `dialog-close` when it fell to `<body>`; `ask()` no longer restores focus
itself. (3) Only addressable `#modal=` routes had a history entry: every
other sheet and alert now pushes `{modal: "sheet"}` (URL unchanged), Back
closes the top layer (asking when guarded, re-pushing on Cancel), any other
close pops its entry first. Our `history.go`s are queued one at a time, and
`history.pushState` is wrapped: a push waits for our pop in flight, and one
made from a sheet's entry replaces it; an `HX-Redirect` answer while layers
hold entries pops them first. Other popstate listeners ask
`clustarr.modal.ownsPop(e)`: a pop between a page's entry and a sheet entry
of the same URL is not a navigation. (4) The indexer's Definition section
had no `hx-target` and inherited the form's `#config-form`: choosing 1337x
replaced the whole form. `hx-target="this"`;
`TestTheDefinitionSectionSwapsOnlyItself` reads the target and includes as
htmx does (falsified without the attribute). Proved at phone-app,
phone-land, phone-small, tablet, tablet-land and desktop against talos's
data (scratchpad `rounds/r1/fix-R1-overlay-B3`).

**A Custom Filter with no condition draws no rule over Add Condition**
(owner, 2026-12-08: "After removing all filters in the library view, there
should be no horizontal separator above the "+ Add Condition""). A sheet
group rules every row after its first (`modal.css`, `[data-sheet-group] >
… ~ …`), and the conditions' wrapper, `[data-filter-rows]`, is `display:
contents` and stays when its last row is removed: it was that first row, so
Add Condition kept its hairline over nothing. One rule beside the group's
own: `[data-filter-group] > [data-filter-rows]:not(:has(> [data-filter-row]))
~ [data-filter-add] { box-shadow: none; }`, a `:has()` of the cheap kind (a
child argument on one attribute, the styled element another).
`TestAnEmptyCustomFilterDrawsNoRuleOverAddCondition` holds the page to the
shape the rule reads (the group is the wrapper, then the button; the
wrapper holds conditions only) and the built stylesheet to the rule
(falsified without it). Checked in a browser on the phone and the desktop:
none at no condition, one at one and at two, none again once both are
removed. Not changed here, and the designer's to rule: `input.css`'s
unscoped `[data-sheet-group]` rule, written for Edit Channel, gives every
sheet's group a 0.75rem gap and block padding that `modal.css`'s group does
not ask for, so a hairline between rows stands 24 px under one row and 12 px
over the next.

**After a request: the focus stays, a failure after the sheet left is a toast, Add New announces (2026-12-14, round 6, overlay-B4)**

feedback.js notes the focused control at `htmx:beforeRequest` (the request's element, inside it, or the submitter; not a sheet's requests, not a navigation) with its `:focus-visible`, and two frames after the request ends focuses it again, or its replacement (same id, same name+value or `data-action` in the same form, the form's first button, a menu's trigger), only if the focus is on `<body>`, no layer opened and the page did not navigate. A failure whose slot is in a closed sheet (`goneFailure`, the `gone()` check at `htmx:beforeSwap`) is one toast, the slot empty. Add New has `#add-status` (the answer is `AddAnswer`, `AddResults` plus the out-of-band line; the page render fills it in place). Rule Field select (Collections editor): `AlignItemWithTrigger` false and items with a negative scroll margin as tall as html's scroll-padding: the list's `scrollIntoView` counted the item above the chrome and moved the document 15 to 27 px. Switches name their row (Import Lists "Enabled: name", Collections `HubFlags.Title`, Channels "Active: name"); Access until has no `max-w-48`.

**Sheet modality: the scrim, the guard, Presenting, failures in the sheet**
(the designer's ruling R3-overlay-B2, built 2026-12-13; style guide §4.5.4
Presenting, Bar, Closing and "One threshold"). QA found a press on the scrim
closing a changed form without asking, or dropping the focus to `<body>`;
the item pages' Edit sheets unguarded; a page-level sheet reopening with what
was cancelled; a 403 save as a toast over the fields; item actions and the
Definition row presenting nothing (or a second, .6 look); "Edit M..." at 150%
text; pop-ups and their help moving at two widths. Causes and changes:
- The scrim was the vendored dialog's outside press, a close around
  modal.js's guard and history. Every `views.Sheet` renders
  `DisablePointerDismissal: true` whatever its caller asked; modal.js holds
  pointerdown and mousedown on the scrim (capture, `preventDefault`, so the
  focus stays) and closes the topmost layer by its own Cancel or Done:
  unchanged closes, a changed guarded one asks "Discard changes?", an alert
  stays, the pending frame cancels, a busy verb does nothing, a stacked
  picker closes alone.
- The guard was FormDialog's opt-in `Guard`, never set by the item Edit
  sheets. `SheetProps.guarded()` (`SheetEdit` with a `FormID`) marks the
  content `data-modal-guard`; the baseline is retaken after each settle until
  the first input. A page-level sheet closed without its verb resets its form
  (`form.reset()`, then a `change` per control).
- A failure with no answer to show: feedback.js's `sheetFailure` fills the
  edit sheet's `[data-sheet-error]` slot (the body's first child, from its
  sibling `<template id="sheet-failed-<id>">`) with "It was not saved." and
  why, and focuses it; no toast. confirm.js and `open()` drop what a closed
  or closing sheet asks for.
- Presenting: `REGIONS` names every sheet region, and any `#<kind>-modal`
  (`views.ModalRegion`) is one, so every opener and verb presents, with one
  busy look, `[data-opening]` at .45 (the Definition row's `.htmx-request`
  rule is gone). The pending frame has a history entry, which the sheet that
  lands takes over. Its Cancel and Escape aborted nothing for an item action:
  htmx keeps the request on the `hx-sync` element (`#action-status`), so
  `htmx:abort` on the button left it disabled and the focus on `<body>`; they
  abort the request's own XHR (`htmx:beforeRequest`'s `detail.xhr`). At the
  hand-over the frame was removed holding the focus (the open dialog's focus
  on `<body>` for 144 to 340 ms); the sheet that lands takes it first, a form
  sheet's first field (`FIRST_FIELD`) two frames later on a pointer screen.
  The focus goes back to an opener only when it is drawn (a phone's row hides
  its own "…"), else to the row's first drawn control.
- The bar's title is `line-clamp: 2` with `text-wrap: balance` in columns
  `minmax(max-content, 1fr) minmax(0, max-content) minmax(max-content, 1fr)`,
  its insets capped in px, so at 100% it is one line in a 44 bar on a phone.
  Every `@container modal` query is `width >= 27rem`.
Guards: `ui/views/modal_test.go` (`TestTheGuardIsTheSheetsOwn`,
`TestEveryEditSheetHasItsErrorSlotFirst`, `TestTheScrimIsModalJSs`,
`TestPresentingCoversEverySheetRegion`, `TestOneOfSheetThreshold`,
`TestASheetsTitleNeverEllipsises`), each falsified. Proved in a private build
against talos's data (scratchpad `rounds/r3/fix-R3-overlay-B2`): scrim on
Root Folders and Hubs (phone and desktop), Channels with 0 frames of focus on
`<body>` over 291, Interactive Search's frame (Back, Cancel, Escape, the
scrim) back to its circle, the proxy's 403 in the slot, Add New reopened
clean, titles at 125/150% on two lines, a chaos seed with no violation. The
per-sheet `<template>` holds a `role="alert"`: a test that greps a body for
`role="alert"` must skip `<template>` content (`ui/add_test.go`).

**A sheet presents in the frame of the tap, and opening one restyles
nothing behind it** (the designer's ruling R2-overlay-B1, 2026-12-08; style
guide §4.5.4 Presenting and Frame, §4.5.2). QA found a sheet 0.2 to 1 s
after its tap with nothing in between, a Channels picker costing 611 to
733 ms of style, an Add pressed while a sheet slid away dropped, the Live
TV filter panel a flush slab at phone-land, and the guide's cells losing
their padding behind a programme sheet (CLS 0.10). Causes and changes:
- The restyle: `html[data-with-dialog] [data-slot=alert-dialog-overlay]`
  (modal.css, an alert's lighter scrim over a sheet). Chrome keys a
  descendant rule's invalidation by the attribute's name, not its value, so
  each open and close of any sheet restyled every `[data-slot]` element:
  one pass of 20,470 elements on Channels, 0.7 to 0.9 s (CDP tracing with
  invalidation tracking named the rule; deleting it alone took the open to
  20 ms). modal.js marks the alert's own scrim `data-over-sheet` as it
  presents over a sheet. A category picker's open is now 32 to 37 ms of
  style, its largest pass 95 elements. `TestASheetsFactRestylesOnlyRareElements`
  holds every rule keyed on a sheet's fact to a rarer subject (falsified
  with the old rule). Left to its own batch (content-B2): the chrome-glass rule keyed on
  `html[data-scrolled]`/`[data-with-hero]` has `[data-slot=button]` in its
  subject's `:is()`, the same shape.
- Presenting: an opener (`a[data-modal-open]`, an `[hx-get]` into `#modal`
  or `#epg-picker`) is `aria-busy` in the tap's task; modal.css dims it to
  .45 with `!important`, because the glass press rule's `:is()` names
  `#library-page > [data-toolbar]` and its `:active` transition eased the
  '+' over 150 ms. At 150 ms modal.js clones `views.SheetPending` from the
  layout's `<template id="sheet-pending">` into `<body>` (never into
  `#modal`: the answer's swap of the region took the frame before the sheet
  opened in its place), with `html[data-with-pending-sheet]` hiding the
  bars. The answer's dialog is marked `data-instant` at `htmx:afterSwap`
  (no slide, no zoom, its scrim at once); when the dialog runtime opens it,
  a different height glides from the frame's bar (`sheet-detent`). The
  frame's end is a task later, so the runtime's microtasks open the sheet
  first. Cancel and Escape (window capture, so a sheet under the frame stays
  open) abort the request (its own XHR since 2026-12-13, above).
- Never dropped: `open()` while a sheet leaves stores the last open and runs
  it at that sheet's `dialog-close`; a press while one is on its way aborts
  it (htmx 2 would have queued it behind the first).
- The filter panel has a frame from 48 to 64rem (a centred card tall, the
  landscape card short), each with an exit animation for livetv.js's
  `animationend`; the inspector stands inside the side and foot insets.
- guide.js `edge()` does nothing while `html[data-with-dialog]`, finds a
  row's cell with `elementsFromPoint` (a fading scrim no longer hides it),
  and a close queues one pass.
Proved on a private build against talos's data (scratchpad
`rounds/r2/fix-R2-overlay-B1`): Indexers Add at 600 ms latency 3/3 (busy
in 7 to 15 ms at .45, the frame at 160 to 169 ms, the bar landing at the
frame's 616 then gliding to 96), Cancel at 300 ms 3/3 (no dialog, focus on
the '+', no invariant), Root Folders reopened 60/150/250 ms into the exit,
the filter panel at phone-land, tablet and phone-app, the inspector at
phone-land, the programme sheet's CLS 0 to 0.0018 in 3 private runs (0.10
before), a picker over Edit Channel on phone-app and desktop.

**Forms in sheets: the long-choice Picker, one invalid style, row-list
heads, the bulk channel sheet, one sheet group** (2026-12-08, round 2
batch B2: R1-settings-2, -6, -12, R1-livetv-4, R2-owner-sheet-group-gap).
Causes: the Indexer's Definition was a select of about 750 items rendered
into the form at every open (988 KB; 329 to 775 ms of style per open on
talos's data, no search); the invalid style lived only on a select trigger
while the browser's bubble showed for the rest, and a click-capture listener
opened every `:invalid` section; a row-list's head was one nowrap flex line
(the label clipped beside Add on a phone); Edit N Channels was loose rows with
no groups; and input.css's unscoped (Edit Channel's) `[data-sheet-group]` (gap .75rem,
padding .75rem 1rem) spread every sheet group in the app. Fixes:
- A settings select of more than `views.PickerOver` (30) real options is a
  pop-up row (`[data-picker-field]`, `ui/views/settings_picker.go`,
  `pickerControl`) whose press loads `GET /settings/choices/{kind}/{field}`
  (`handleSettingsChoices`; not `/settings/{kind}/choices/...`, which the mux
  refuses beside `/settings/bulk/{kind}/edit`) into `#settings-picker`: a
  `SheetPicker` sheet over the form, one-line rows (name, the hint as a
  `::after` from `data-hint`, the check on the current row only),
  `content-visibility: auto`, 44/32 tall; settings.js filters on
  `data-choice-text` and a tap fills the hidden input, fires its `change` and
  closes. The handler lists only that field's ref, once. A definition's label
  is its name; its language and privacy are the hint ("en-US · Semi-Private").
- Settings forms are `novalidate` (markup, and a settings.js guard for forms
  not yet marked); settings.js checks at submit in capture, marks the
  person-facing control `aria-invalid` (one rule in input.css: `inset 0 0 0
  2px var(--red)`), adds a `<p data-invalid-message>` Footnote in `--red-text`
  wired by `aria-describedby`, opens the first refused section, centres and
  focuses it. It reads `el.validity`, never `checkValidity()` (whose `invalid`
  events modal.js handles); a picker's hidden input is checked by hand.
- `[data-rows-head]` (rowsControl, mapControl) wraps under 30rem of sheet.
- ChannelsBulkSheet: General (State, Group: a text field with a clear button)
  and Numbering (Renumber, Start At only while it is on) groups, Copy as a
  centred tint row (`[data-sheet-action]`) alone in its platter, Delete last.
- The unscoped `[data-sheet-group]` rule is gone from input.css;
  modal.css's is the only definition.
Guards: `ui/settings_picker_test.go` (a long choice is a pop-up row, the
choices route answers a Picker sheet, an Indexer's row reads its
definition's name, 30 options stay a pop-up) and `settings_forms_test.go`'s
definition tests. Proved on a private build against talos's data (scratchpad
`rounds/r2/fix-R2-overlay-B2`): the form 138 KB, the picker 206 KB and no
long task over 100 ms in 3 runs; "1337" leaves one row, a tap closes only the
picker and the Definition section refetches; Back on phone-app closes only
the picker; New Root Folder refused shows three rings and messages, no
bubble; groups measured before/after in six sheets on phone-app and
desktop. Left: short pop-ups (10 items) stay menus; Edit Channel's form
lacks `novalidate` and its groups are `[data-filter-rows]`, not sheet
groups (content-B3's).

**Settings forms and pickers: a Picker that holds its frame and closes one
way, read-only built-ins, one marker, one unset word, one disclosure**
(2026-12-08, round 3 batch overlay-B4: R3-settings-3, -4, -5, -6, -10, -13,
-14 and the carried overlay-B2 regressions and copies). Causes: the
Definition picker's height followed its rows (790 to 176 px on phone-app
while typing "1337zzz", 896 to 136 on desktop) and a search with no row
left a bare field; its close emptied `#settings-picker` only from a 50 ms
timer after `dialog-close`, and the vendored focus manager gave a stacked
close's focus to the form sheet (`div#modal-dialog`) where modal.js then
deferred to it; the bulk sheet of a kind with no shared field printed
"Choose one to change its settings. … are deleted together here" and let a
built-in be selected; a built-in profile's sheet kept Save, Delete and 33 of
35 fields live under a footer saying it cannot be edited; Name's label had
no marker; a ref pop-up's unset option was "—" (and offered even when
required) beside the picker's "Choose…" and "None"; each section header was
two buttons (the title and an 18-px "Show or hide" chevron); Add left focus
on Add with the new row below the fold; a map row's key was `w-1/3` and
clipped "album". Fixes:
- `SettingsPickerSheet` carries `data-sheet-search`; modal.css fixes the
  height of `[data-sheet="picker"][data-sheet-search]` (the large detent
  under 40rem, `min(40rem, 100dvh - 4rem)` from 40rem), and holds the
  vendored Empty (`[data-picker-empty]`) that settings.js shows with the
  list hidden. settings.js's one close path: a row's click and
  `dialog-open-change {open:false}` mark the sheet `data-picker-closing`
  (window-capture swallows a press on it, so a double-click's second
  activation is ignored and moves no focus); `dialog-close` (or a 450 ms
  fallback) empties `#settings-picker` and focuses `#f-<field>-trigger`
  unless an alert holds the focus. The scrim press is modal.js's (B2).
- `forms.NoneLabel`: an optional choice's first option is "None"; a required
  ref select has no unset option; `unsetValue` gives a select "None" or
  "Choose…" (`data-placeholder:text-label-3`); the pop-up row and
  `handleSettingsChoices` follow (no "None" row for a required field).
- `FormPage.ReadOnly` (set by `formPage` from the stored spec's `builtIn`):
  `SheetDetails`, no guard, `extra()` nil (no empty danger row on an add
  either), and `readOnlyFields` puts a `<fieldset disabled data-read-only
  class="contents">` around each group's fields, never around the body: a
  fieldset disables every button in it, and the disclosures must still
  work. The Profile footer reads "Built-in profiles cannot be edited." (no
  copy route exists: no Duplicate row; the owner's question stands). A
  built-in card draws no quick upgrade form.
- `views.requiredMark` (`[data-required-mark]`) on every editable required
  label, Name and an add form's Namespace included; none inside a read-only
  record (`in-[[data-read-only]]:hidden`).
- `sectionTitleTrigger` is the header's one button, the chevron an
  `aria-hidden` span inside it; `sectionChevron` and `withLabel` are gone.
- listselect.js: a mark whose row is `data-built-in="true"` is
  `aria-disabled` (drawn at 30% by `aria-disabled:opacity-30` on the mark),
  `toggle` and Select All pass it by. The bulk sheet's delete-only footer is
  a `[data-sheet-note]` under Delete: "To change settings, edit one <Noun>
  at a time." (`BulkSheet.Singular`).
- settings.js `focusRow`: the new row's first field takes the focus and the
  row scrolls into view (`block: nearest`). `mapRow` is `[data-map-row]`, a
  grid: under 27rem the key with Remove on one line and the value under it,
  from 27rem 2fr/3fr.
Guards: `ui/settings_sheet_test.go` (built-in sheet read-only, one
disclosure, Name's marker on all nine kinds, None/Choose…, the bulk footer,
the map row, the picker's frame and empty state and the script text the
close path rests on), `settings_picker_test.go` (an optional Definition
reads None), `forms` tests ("None"). Proved on a private build against
talos's data (scratchpad `rounds/r3/fix-R3-overlay-B4`, `picker.js`,
`forms.js`): the picker's rect is constant through "1337zzz" on phone-app
(76/790), desktop (180/640) and tablet (277/640) and the empty state shows;
double-click, Escape, Back, scrim and Cancel each five times on phone-app,
desktop and tablet leave `#settings-picker` empty and the focus on
`#f-definition-trigger` 500 ms later; Tab from Name lands on the next
header; Add puts the focus in the new key, inside the body; "album" does
not clip (225/225 on a phone; 269/403 px on desktop).

**Add New: a hit's Add opens a real sheet; the hit never moves** (the
designer's ruling R2-overlay-B3, 2026-12-08: R1-add-flow-1, -2, -3, -5,
-6, -7, -8, -10, R2-review-add-hit-slide; style guide §4.5.4 Add New,
§4.5.6). One cause for five findings: an opened hit was a collapsible
spanning its grid row (desktop: the 10th hit jumped from (450,527) to
(288,848), 680 wide, its form below the fold) and `position: fixed` under
40rem, with no scrim, Escape, Back entry, focus, pinned bar or exit. Now
`addForm` is a `views.Sheet` per hit (`add-<id>`, `SheetEdit`,
`FormDialogSm`, `DisablePointerDismissal`), its trigger the hit's Add; every
`[data-add-hit]:has(> [data-add-collapsible][data-open])` rule, the
`[data-add-bar]` rules and the `html[data-with-add-sheet]` fact are gone.
The form posts with `hx-post` into `#add-error-<id>`: `ui/add.go` answers
htmx with `HX-Redirect` (seeOther) or a 200 `FormError` alone; the plain
form's 303 and re-rendered page stand, the refused hit's sheet opening with
the reason in its slot. New hooks, generic: `SheetProps.SubmitBusy` (two
spans, `data-verb-idle`/`data-verb-busy`, modal.css) with modal.js marking
the bar's `[form=<id>]` submit `aria-busy` from `htmx:beforeRequest` to
`afterRequest`; modal.js's afterSwap focuses a `[data-form-error]` in any
open sheet, not only `#modal-dialog`; feedback.js clones a target's
`data-failed-template` into it on `responseError`/`sendError`/`timeout`
instead of the toast (Add New's "Search Failed" and the sheet's "It was not
added"); `input[data-history-value]` writes its value attribute before
htmx's history snapshot. Found in the browser: `form.id` on the add form is
its `<input name="id">` (DOM clobbering), so the verb's lookup reads
`getAttribute("id")`. The search answers an empty query with `addStart` and
one character with the hint, neither asking a provider, and sets
`HX-Replace-Url` to the page's `?q=` (folder and root kept). modal.css's
pop-up-beside-label query is `width >= 27rem` of the body's content box,
which is the guide's "30rem of sheet" (at 30rem of body no sm sheet ever
qualified). Guards: `TestAddHitsAddOpensASheet` (no collapsible, each form's
hx-post and hx-target, the sheet's attributes, two groups, switches, title
case), `TestAddSearchAsksNoProviderForAnEmptyOrShortQuery` (a provider fake
that fails the test), `TestAddFromTheSheetAnswersHtmx`. Proved on a private
build against talos's data (scratchpad `rounds/r2/fix-R2-overlay-B3`):
desktop 'alien', the 10th hit's rect identical before, during and after,
no span, scrollY 185 throughout, one dialog at 544..1056 x 269..731 of
1600x1000, elementFromPoint at hit 1's Add is the overlay, Escape and Back
each close it with focus on that Add and 20 hits still there; phone-app TV:
gaps 8/8/8, radii 34/34/47/47, top 76, the bar at 96 before and after
scrolling to the end, Cancel and Add hit-testable, the last row 42 above the
foot, tab bar hidden, one backdrop and the body locked; the proxy's 403 left
the sheet open with the error focused in its body, every value, the URL and
history.length unchanged, no toast; in flight (a stubbed 1.5 s answer) the
verb read "Adding…" with aria-busy. Books: cleared gives "Find an Author",
'c' the hint; a stubbed 500 gives Search Failed and Try Again re-asks with
the box's query; Back from Books restored 'camus' with its 20 hits.

**Lists in edit mode: Channels' Select moves nothing, a row selects on a
press, a hub drag lifts** (round 2 batch content-B3, 2026-12-08:
R1-livetv-2, R1-item-video-5, R1-collections-users-5 and -6,
R2-review-inspector-slide, R2-review-guide-hours-doc; style guide §4.5.3,
§4.5.4, §9, §15 item 28). Causes: Channels' Select opened a `<col>` and a
select cell in each of 750 rows (4,560 to 5,320 layout objects a toggle,
tasks to 297 ms); a fading wrapper that is no stacking context at rest, or a
`translate` from `none`, lays its row out again; `pointer-events` or
`visibility` set on a row, or a rule on a component root (which sets
Tailwind custom properties), restyles the whole subtree.
- Channels: no select column. The circle (`[data-select-circle]`) stands in
  the Active cell beside the switch (`[data-active-switch]`, `position:
  relative; z-index: 1` at rest), the head's in `[data-select-all-circle]`.
  Wide: the switch fades over `--dur-2`, the circle is under it. Under 48rem
  the circle slides in at the leading edge and the logo and the name's words
  (`[data-select-slide]`, `translate: 0 0` at rest) slide by
  `--select-slide`; rows are `content-visibility: auto; contain-intrinsic-size:
  auto 60px`. Only the rows on screen (`tr[data-select-near]`, set by
  livetv.js's binary search over row rects, never a box's rect, which lays
  out a skipped row) take transitions. Select All measures rows only.
- Every selecting table (rowselect.js): a press anywhere on a row toggles it
  at pointerup (a scroll, a move over 10px or leaving the row cancels;
  `[data-pressed]` is the pressed fill); a blank cell's tap that lands on the
  table finds its row by y; the row's links are inert by `--select-pass`;
  Space and Enter toggle. A table row's `:hover` fill is the pointer tier's
  only (it stuck after a tap on touch).
- Hubs: the drag lifts (`tr[data-dragging]`, `--shadow-3`, scale 1.02), the
  passed rows slide (`[data-reordering] > tr`), the page scrolls within 64px
  of the chrome, the drop reorders once and settles (FLIP); a refusal slides
  the row back and says why in one toast. The handle is
  `data-feedback="none"`, a hook feedback.js now honours for its
  request-error toast.
- The channels inspector under 48rem leaves by `sheet-down`
  (`html[data-inspector-closing]`) as it enters by `sheet-up`.
Guards: `ui/livetv_channels_test.go` `TestChannelsSelectMovesNothing` (the
markup, and no `[data-selecting]` rule in the Channels section ends in `*`,
`th`, `td`, `:has(` or a slot, or sets an inherited or geometric property).
Proved on a private build against talos's data (scratchpad
`rounds/r2/fix-R2-content-B3`): Select and Done lay out 49 to 67 objects on
phone and desktop (was 4,560 to 5,320), restyle about 600 elements on phone
and under 2,000 on desktop, tasks under 125 ms; Select All 749 rows in 61 to
125 ms; three taps on a season select three rows with no navigation; a hub
drag refused by the proxy's 403 is back in its slot in 250 ms with one
toast. Left: a nav link kept `.htmx-request` after Back (library.js's
`shellNow` snapshots it; content-B2's).

**An item's pages read their item from the data service** (the stateless
ui design, phase 3, 2026-12-03; `ui/library_item.go`): `GetLibraryItems`
(with its neighbours for prev/next), `FindLibrary` for the find boxes,
`CountLibrary` for the Library root, `InLibrary` for Add New's marks, and
`QueryLibrary` facets for a collection's suggestions; `Options.Library` is
gone. **The dashboard, the Activity pages, Unmatched and Import Lists are queries
of the data service** (the stateless ui design, phase 2, 2026-12-03):
`clustarr.v1.ActivityService.ListActivity` answers each asked list -- a
state of the transcodes, downloads, subtitles or markers -- with its total
and the page the URL names (offset and limit), ordered by
`pkg/data/activity`'s rules (what runs or waits the longest-waiting first,
what ended the newest first) -- a file list is a page of SQL over MediaFile's
activity columns, so a ui test of these pages serves its files from a real
store (`storeOpts`, `ui/data_test.go`); `GetDownload` is one grab (an entry's import
page); `ListUnmatched` the scans' unattributable files, newest first, held
folders left out; Import Lists read `ImportListService`. The ui maps each
message to its row (`ui/views/activity_rows.go`, `lists_rows.go`) and reads
a running transcode's percent per row on the page only. The dashboard and
Activity pollers ask once a poll; the Unmatched and Import Lists streams
follow a Watch of their kinds (`watchKinds`, `streamFragment`) and send a
fragment only when it changed. The projection's dashboard, rows, import
lists and unmatched code are gone. What the text below says of
`projection.Dashboard` and its rounds is history. **Activity** (owner, 2026-11-10: "Move pipeline and downloads into a new
group Activity ... Downloads, Transcodes, Subtitles, Markers. Each page
should have tabs like Running, Failed, etc like on the dashboard. We can
remove the pipeline page entirely") is a sidebar entry after Live TV whose
sub-entries swap the page body as the Library's do (`ui/activity.go`,
`ui/views/activity.templ`): `/activity/{downloads,transcodes,subtitles,markers}`,
each the dashboard's tabbed card (`sectionCard`) over the projection's
per-state lists (`projection.Dashboard`, now with `Subtitles`, `Markers`
and `Downloads.Completed`; `ui/projection/activity.go`), 25 rows a page,
refreshed every 10 s by a hidden `[data-list-poller]` that
`ui/assets/js/dashboard.js` tells which tab and pages are open
(`/activity/{section}/list`, out of band). Downloads keeps the clients and
each entry's actions; subtitles are Searching, Wanted, Failed (Blocked, or
a language whose fetch failed) and Done; markers are Pending (probed, no
result yet), Found, None found and Error. A list holds at most
`projection.DashboardRows` (500) rows while its tab counts all. The
pipeline page, `/events/pipeline`, `/events/downloads` and Options
`Entries`, `Subscribe` and `SubscribeDownloads` are gone; `/pipeline` and
`/downloads` redirect. The e2e scenarios that read them (`test/e2e`
ui, subtitle and transcode) still do, and are Phase H's to rewrite.

**The Activity pages were redrawn on 2026-11-27** (owner: "selected tab
should be both saved on page refresh and reflected in the url"; "the tabs
should be simplified to use the shadcn-templ tabs component and drop the
overly fancy styling"; "each item in the list should follow the dashboard
page's styling and how it leveraged the progress component. It should look
similar to a table where each entry is concise"; "the item buttons should
be consolidated into a grouped, selectable action button that is aligned to
the right of each row"; "the current subtitle text ... should be moved into
an info button that presents a shadcn-templ popover listing the expected
files"). They no longer use the dashboard's `sectionCard`:

- **Tabs** are `tabs` as it comes (the default pill list), a tab its name
  and its count in a badge, under `data-activity-tabs` -- not
  `data-dashboard-tabs`, which the dashboard's frosted tile is keyed on.
  The open tab is `?tab=<value>` and its page `&page=<n>`
  (`ui/assets/js/dashboard.js` replaces the URL at a tab or a pager click,
  never at a poll; `activityView` reads both, and the poller's
  `tab-<section>` / `page-<list>` win when present). A pager links
  `/activity/{section}?tab=&page=`.
- **A list is a grid its rows share** (`views.activityList`, rows
  `grid-cols-subgrid`), not a `<table>`: from 48rem of card (`@3xl/activity`)
  a row is one line -- name, line, state, actions -- with a header; narrower
  it is two lines. Every row is `views.activityRow`: the name linking to the
  item, the info button, the line (`rowProgress`, the dashboard's bar, while
  a transfer or a transcode moves; a detail or a failure otherwise; a
  download past its transfer has no bar), a state badge toned by meaning
  (`downloadPhaseTone`, `stateTone`).
- **A download's actions are one button**: a `buttongroup` of its first
  action (`downloadActionList`: pause or unpause, else import again, else
  remove) and a `dropdownmenu` of the rest, each still the same
  `hx-post` into `#action-status` with the layout's confirm.
- **The info button** opens a `popover` (vendored 2026-11-27 with
  `shadcn-templ add popover`): a download's expected files (its entry's
  episodes in order as `S02E01`, issues as `#n`, else the item), then item,
  size, indexer, client, when and by what it was grabbed, the transfer and
  swarm, the import with its detail link, the failure or note; a
  transcode's profile, class, plan, reason and message; a file's state,
  detail and when.
- **Menus and popovers in a polled list.** They are portaled to `<body>`
  and stay there closed, so: every one has an id from its row
  (`views.rowID`), the poll's trigger waits while one is open
  (`activityPollTrigger`, `window.activityFloatOpen`), and before the card
  is swapped `dashboard.js` removes every portal the old rows own
  (`htmx:oobBeforeSwap`; an out-of-band swap's element is `detail.target`,
  the event's own target is the requester by `oobAfterSwap`). Checked in
  Chromium against talos at 1600px and 430px: no stray portal and no
  duplicate id after a redraw. The poll's answer for Downloads is about
  1.2 MB of markup (88 KB gzipped) for four tabs of 25 rows, most of it the
  menus' and popovers' class strings.

The ui's home page is the **Dashboard** (2026-10-22: `ui/dashboard.go`,
`ui/views/dashboard.templ`). `/` redirects to `/dashboard`, the sidebar's
first entry. It is a section per subject (owner, 2026-11-04), in the order
work flows: Downloads, Transcodes, then Plex's and Live TV's charts, each
section a grid of eighths on a wide screen.

Downloads and Transcodes are two half-row cards each, laid out as
shadcn's "Bar Chart - Interactive" (`views.sectionCard`): the title and
its one-line description at the header's left, square tabs at its right
(one size on every card -- 4rem on a phone, 5 on a laptop, 6 on a wide
screen -- so every header is as tall; on a phone a line of their own),
each tab's colour a line along its bottom edge, dim until it is open, the
open tab a frosted tile (input.css: the page's four UltraBlur corner
colours fixed to the viewport as the html background is, so the tab shows
the patch of canvas behind it, under a thin white frost, with a faint 1px
rim and a soft shadow -- settled with the owner over six passes on
2026-11-04, "looks *perfect*"; change its numbers only on the owner's
word), its
name and its figure (owner, 2026-11-04: "the tabs should be square ...
the same size for all cards"; "moving the colored lines to the bottom";
"Card height should be identical for all cards"). The cards of a grid row
stretch to the tallest.

- The first card's tabs are its lists from the projection round
  (`Projection.Dashboard`): Running, Queued and Failed grab entries;
  Running, Pending (Pending, Planned, Queued), Failed and Skipped
  transcodes (MediaFile `status.transcode`). A tab counts its list and
  opens its rows, every list a row a line, four to a page
  (`ui.listPerPage`; five until the cards had to fit beside their charts)
  with a pager under it, one page or many (up to
  `projection.DashboardRows`, 100); a row's bar is the progress component
  in full, its details the label and its percent the value.
- The second card's tabs are the section's charts (`dashChartTabs`): a
  series or a chart a tab, its figure the range's total, peak or latest.

A section's grid holds two `display: contents` groups, its live cards and
its charts, and two hidden pollers refresh them out of band: the summary
every 10 s (`/dashboard/summary`), the charts every 60 s and at a range
pick. `ui/assets/js/dashboard.js` adds every card's open tab and every paged
list's page to those requests (`tab-<card>`, `page-<list>`), and a pager's
link asks for its page at once, so a refresh never snaps either back.

The charts are shadcn-templ's chart component (`ui/components/chart`, an
SVG runtime in the component bundle). They chart range queries the ui runs
against a Prometheus-compatible API (`ui/prom`): `--metrics-url`, chart
value `ui.metrics.url`, e.g. Mimir's `/prometheus`. Without one the charts
show as not configured. They cover:

- Plex sessions, bandwidth and plays, from cluster-plex's
  `clusterplex_plex_*`;
- Live TV;
- transcodes finished, transcode workers and the transcode backlog;
- grabs and imports.

The range is 6h, 24h or 7d (`/dashboard/charts?range=`), refreshed every
60 s. A gauge is charted as each step's peak (`max_over_time`). Answers are
cached for 30 s and capped at 4 MiB, and only the ui queries the store,
never the browser. A cached answer is shared by every render, so never
modify its points in place: rescaling them did, and turned 40 Mb/s into 0
from the second render on.

Each library page has an **Add New** (`/library/{tab}/add`, since
2026-09-29): it searches its kind through catalog's metadata search RPC
(TMDB movies, TVDB series, MusicBrainz artists, Open Library authors) and
adds the chosen item through `ui/actions.AddItem`; an item the library
already holds is found by `LibraryItem.ProviderID` and opened instead.
The top bar (2026-10-06, after Sonarr's) is shadcn's navigation menu: the
sidebar trigger and the breadcrumbs (`#page-crumbs`) on the left, the
search centred as an input group (`#header-find`), an Add New menu on the
right; a tab's htmx swap carries the crumbs and search out of band beside
`#library-subnav`. The search is a typeahead (2026-10-01, Sonarr's and
Radarr's header search): on a tab `GET /library/{tab}/find?q=`, elsewhere
`GET /library/find?q=` over every tab, answers a dropdown of up to 10
**monitored** items (`projection.Find`: titles through
`release.TitleNorm`, ranked exact, prefix, word prefix, anywhere; a
`tmdb:603`-style or bare provider id first; since 2026-12-31 titles close to
a misspelled query when none holds it, said to be so and with the Add New
links kept, `pkg/data/cards/close.go`; and since then, with no title holding
the text, a second ask 300 ms later, `GET /library/described`, that takes it
for a description of a film or series and lists what the recommend agent
finds under "Matches your description:", nothing where none answers -- the
library search design, `app/recommend/search`), from the projection alone,
with the count (`#library-find-count`) out of band;
`ui/assets/js/find.js` gives it arrow keys, Enter and Escape and places the
dropdown `position: fixed`. No match links to Add New with `?q=`, which
fills and runs its search. The page toolbar is shadcn's menubar
(`views.toolbar`; Options, Sort and Filter are its menus). An item page's
bar -- a movie's, series', season's or episode's (`views.actionBar`, owner
2026-11-04) -- is one shadcn-templ button group at its large size, the
group itself the glass with no panel around it, centred under the top bar
(owner, same day: "Simplify the toolbar ... like the large variant", then
"a tad bit smaller"): outline buttons joined at their borders, each an
icon over one word (Refresh, Search, Interactive, Preview,
Rename, Edit, Images, Delete) with the whole action as its title. An
action's form is hidden and named by its button's `form` attribute
(`views.actionForm`), so the button is the group's own child and takes the
joined borders while htmx still catches the submit; a dialog's trigger
stands in the group itself, its portal hidden beside it. The library has
Sonarr's mass editor: Select marks cards (`ui/assets/js/library.js`, client
side, re-applied over every stream frame) and a bottom bar posts the
selection as `item=namespace/kind/name` to `POST /library/{tab}/bulk`
(monitor, unmonitor, search, refresh, delete), which accepts only items on
that tab in the projection, validates all before writing, and runs each
item page's own `ui/actions` call; Options (poster size, details) are the
reader's own, in localStorage. Every card has its actions on hover
(Sonarr's poster buttons): the card is a div with a stretched link
(`data-card-link`), and Refresh & Scan, Search, Monitor/Unmonitor post
through htmx to the item's own routes with `HX-Target: action-status`,
which `finishActionWith` answers in place (200 with `ActionStatus` or
`ActionError`, never a redirect; the monitor toggle skips its row reply);
Delete opens the page's delete dialog for that item alone. Since
2026-11-10 one bar serves the page (`views.cardActionBar`): library.js
moves it into the card the pointer rests on (60 ms) or focus enters, and
names that card's route at `htmx:configRequest` in place of the
placeholder `/library/card-action`; the card's `data-monitored` picks
Monitor or Unmonitor by CSS. Four buttons a card had been half of every
card's 10 KB. **The library filters as Radarr and Sonarr do** (owner,
2026-11-10: "many more filtering options ... including custom filter
options"): per-tab presets (`projection.LibraryFilters`, TV adding
Continuing Only and Ended Only) and sorts (`LibrarySorts`: Added, Size on
Disk, Rating, Runtime, Release Date; TV Network, Next and Previous Airing,
Episode Progress; an unknown value sorts last either way), and custom
filters: rows of field, predicate and value over about 35 fields a tab
(`projection.LibraryFields`: genres, keywords, studio, original and audio
language, certification, ratings, size, codec, HDR, quality, release dates,
series status and type, network, airings, episode counts...; the
projection reads them off each Movie, Series and the movie's MediaFile),
every row kept, a row's values any of them. A filter is the page's URL, a
repeated `?f=<field>:<op>:<value>[|<value>]` (`projection.Condition`;
`ParseConditions` drops what a tab cannot test), so the page, its stream
and a shared link agree; the active filter is chips under the toolbar,
each removing itself. The builder is a dialog (`views.filterDialog`) whose
rows `GET /library/{tab}/filter/row` draws and redraws on a field or
predicate change, applied by a plain GET of `/library/{tab}/filter`, which
redirects to the page's URL. Saved custom filters are the reader's own, per
tab, in localStorage (`clustarr.library.filters`), listed in the Filter
menu: the ui has no CRD to keep them in. TestUINeverWrites reads any
`.Delete(` selector as a write, `slices.Delete` included. Tailwind's
`group-hover` applies only under `(hover: hover)` -- headless Chromium
reports `none`, so a screenshot shows no hover bar unless the rule is
injected. The vendored shadcn-templ components are
the registry's own (`shadcn-templ add … --overwrite`, 2026-10-06: hooks are
`data-templ-*` and `window.templ`, the select's hidden input follows its
trigger and a read-only select is `ReadOnly` with a disabled trigger, so
its value still posts); Clustarr no longer keeps its own navigationmenu or
scrollarea. The registry's catalogue and docs index is the `shadcn-templ`
project skill (`.claude/skills/shadcn-templ/SKILL.md`): read it before
choosing a component or running `shadcn-templ add`. Since 2026-11-04
(owner: "determine what can migrate to a
native shadcn-templ component"; "use the select component from
shadcn-templ"; "all inputs/forms ... input groups or field groups") every
control a person sees is a component: `shadcn-templ add` (the registry
inlines its `cn-*` styles for the base-vega style as it writes, so a
vendored file never carries them) brought collapsible, progress, spinner,
toast, kbd, toggle, toggle-group and alert-dialog beside the earlier set,
and the views hold no raw `<input>`, `<select>`, `<textarea>`, `<label>`,
`<details>` or `<button>` -- only hidden inputs and the `<form>` elements
themselves, which have no component. The rules the sweep settled: a select
is `select`, never `nativeselect` (vendored once and removed); a disclosure
is `collapsible`, and one that loads on first open asks on
`views.expandOnce` (the collapsible's `collapsible-open-change[detail.open]
once`, since a collapsible fires no `toggle`); a destructive question is an
`alertdialog` (an item's Delete, Settings' and Import Lists' deletes, a bulk
channel delete), and every `hx-confirm` asks through the layout's one
(`views.confirmDialog`, `ui/assets/js/confirm.js`), so nothing calls
`window.confirm`; a card action's answer into `#action-status` is a toast
marker (`ActionStatus`, `ActionErrorToast`; `toast.Toaster` in the layout)
with the tests' `data-action-*` on its wrapper, while `ActionError` stays
the inline alert an error page shows; an empty list is `views.emptyState`
(icon, title, a line) and an empty section `views.emptyNote`; a progress
bar is `progress`, its percent on `data-progress`; a segmented filter (the
season search's packs|all, the dashboard's range) is a `togglegroup`; the
alert dialog and the toast take their glass from input.css's `[data-slot]`
rules as the dialog does. Not swapped, on purpose: the library's A-Z bar,
the guide grid's geometry, the channel logos (`avatar.js` hides the image
until it loads, which would flash the number tile on every refresh), the
header search's dropdown shell (`command` and `combobox` filter client-side
over their own items while find.js's list is server-filled), the sort and
filter menus (menubar radio items carry no `href`), the Live TV copy
button (`copy-button` is a docs-site part, not a registry item) and the
monitor bookmarks (`toggle` is `type="button"`, and theirs are submits).
Format a template with the project's templ, `go run
github.com/a-h/templ/cmd/templ@v0.3.1118 fmt <file>` (the pin moved from
v0.3.1020 on 2026-11-26, owner: "the latest templ release with a rebuild";
v0.3.1100 removed the runtime functions v0.3.1020's generated files called,
so the runtime in go.mod and the generator in the Makefile move together and
every `*_templ.go` is regenerated with them). Every source was formatted by
v0.3.1118 the same day (it laid fifteen out differently from v0.3.1020: ten
vendored components and the add, detail, edit, movie search and season
search views), so `fmt -fail ui` reports nothing on a clean tree and a
formatter that rewrites a file nobody touched is the wrong version. **From v0.3.1100 the generator writes no whitespace between
neighbouring elements** (`</svg> <span>` became `</svg><span>`) and ends a
computed `style` attribute with `;`: two inline elements side by side keep a
gap only from their parent (`flex` or `grid` with a `gap`, which is what every
page had on 2026-11-26: 410 pages and 249 fragments from the ui tests were
laid out in Chromium old against new and no element moved), never from the
space between them in the template.
**The settings forms follow their own choices** (owner, 2026-11-16:
"selecting an option like music or movies limits which fields are valid ...
filter which input groups and specific inputs display based on the selected
options"). A kind's overlay (`ui/forms/kinds.go`) states it three ways
beside a group's `When`: `Only` (a field, or everything under an object,
shown only while a condition holds: a movie root's series type is not
drawn), `OptionsWhen` (one option of an enum or of a checkbox group) and
`RefOptions` (a live object offered by its `Option.Class`: a root folder
gets the quality profiles of its media kind, an indexer the download
clients of its protocol). A `When` is `path=v1|v2`, `path!=…` with `Not`,
joined by `And`; a field of several values has each, and **a field a
condition hides reads as unset**, so what depends on it follows
(`ui/assets/js/settings.js` repeats the pass until nothing moves). Hide only
what is certainly meaningless for the choice, and state it against the
CRD's own rules: `TestEveryConditionWatchesARealFieldAndItsRealValues`
holds every condition to a field the form carries and to values it can
take. A hidden input still posts (the choices that hide are immutable or
shaped by the kind's `Ensure`); only a hidden option of a checkbox group
(`Checks`, an array of an enumerated string whose order means nothing)
posts nothing. **An Indexer's settings are its definition's**
(`ui/forms/definition.go`): the Definition section is built from the
chosen IndexerDefinition's YAML (`cardigann.Load`), each declared setting
an input of its type posting into `spec.settings` at map index 1000+i, a
password or a credential by name (`SecretSetting`: username, cookie,
passkey...) into the Indexer's Secret under the setting's name, which the
engine reads over `spec.settings`; undeclared settings, and a credential
an indexer keeps in `spec.settings`, stay in the free "Other settings"
table so an edit never loses one. The section is a `forms.Dynamic`: htmx
fetches `GET /settings/indexer-definition` again when the select changes,
it carries `__meta.protocol` (every Cardigann definition is a torrent
site's) for the torrent-only fields and clients, and offers the
definition's first address to Base URL. A save drops settings that only
restate the definition's defaults (`PruneDefinitionDefaults`). **Sections
are accordion areas** on the Settings page and in every form: a Card that
is a `collapsible`, its header shadcn's own (title, description, and Add
and the chevron in `card.Action`), the Settings page's closed until
opened and remembered in localStorage (`clustarr.settings.open`,
`/settings#<slug>` opens one), a form's Advanced ones closed; a submit
first opens a closed section holding an input the browser will refuse.
The registry's `accordion` is not used: under the pinned CLI
(v2.0.0-beta.10) `shadcn-templ bundle` concatenates scripts
alphabetically, so `accordion.js` runs ahead of `baseui/` and its
uncaught error stops every component on every page; check the bundle's
order before adding any component that sorts before `baseui`. A map's
rows decode by index, not position (`schema.decodeMap`: until then
removing a middle row dropped every row after it on save).
An import list likewise finds an item by provider id
(`importlist.loadLibrary`) and writes only the items it added itself:
one added by hand, by a rescan or by another list is recorded as listed
and never changed or removed by it (Radarr), since item names hash the
title as well as the id. **The one exception is `spec.listed`** (owner,
2026-11-17: "import lists should be able to add additional tags and
metadata to each item. This way it's easy to bundle them back into a
collection"): its `tags`, `labels` and `annotations` go on every Movie and
Series the list names, whoever added it, at each sync
(`app/import/controller/importlist/listed.go`), under a field manager of
the list's own (`k8s.ManagerImportListed`, "import-listed/<list>", a
family `FieldManager.Valid` takes by prefix). Movie and Series
`spec.tags` are a set (`+listType=set`), so the list's tags sit beside the
ones an item was added with and beside another list's, a changed block
replaces only the list's own, and an empty apply takes them off: when the
item leaves the list, when the block goes, and when the list is deleted,
which the finalizer `catalog.clustarr.io/listed-items` holds until its
marks are off. A disabled list keeps what it put. Each remembered item
records the block it carries (`StoredItem.Listed`), so a sync writes only
where the block moved or someone removed a mark. The marks are
written eight at a time (`listedWriters`), and an item that carries them
with nothing recorded is taken as marked without a write: on talos a write
is a quarter of a second and the list's reconcile has five minutes, so the
first run on `great-films`' 755 films, one write at a time, ended past its
deadline at 593, saved no record, and every retry wrote the same films
again (2026-11-17). A label or annotation key
under `clustarr.io/`, `kubernetes.io/` or `k8s.io/` is refused (CEL, and
again in the controller): those are read as instructions, and
`catalog.clustarr.io/delete` on a list's 755 films would remove them.
cluster-plex writes an item's `spec.tags` as Plex labels beside its
keywords, so a smart PlexCollection filtering `label is <tag>` gathers a
list: talos's Criterion Collection is the `great-films` list's tag.

**An import list's libraries (owner, 2026-12-08: "the plex import list
should allow categorizing the media to import and selecting the correct
root folder and quality profile per library"; any list type, the owner
chose).** `spec.libraries.{movies,tv,anime}` each carry `enabled` (default
on), `rootFolderRef` and `qualityProfileRef` over `spec.defaults`'; the
settings form draws them first, after Provider, each library's dropdowns
offering only its own kind (`ofClass`). A list sorts a series before adding
it only when that decides something (`importliststate.SortsSeries`: TV or
Anime switched off, or Anime naming its own root folder): the import agent
asks the gateway's lookup verb for the series and applies
`metadata.SeriesIsAnime`, the catalog classifier's own rule (TheTVDB genre
"Anime"), and the list creates an anime under the Anime root folder with
its profile (none: that root folder's default) and the anime series type,
so a root folder's anime defaults never move it; a series the gateway
cannot answer waits for the next sync, and a switched-off library's entries
are recorded as listed only. A library's root folder must be its own
(`defaultsFor`: a movie root, a non-anime series root, an anime root),
else that library adds nothing and the list's lastError says why. Films
are not sorted: an anime film stays in Movies, as root folders already
keep it. An Anime profile without its root folder is refused (CEL): the
root folder's anime defaults would replace it. A remembered item records
its library (`StoredItem.Library`), so an unmonitor re-declares the profile
it was added with. Tests: `app/import/worker/importlist/libraries_envtest_test.go`
end to end through the worker and the controller (each falsified), the
admission rule, `importliststate`'s table.

catalog seeds a MetadataProvider for every
type that needs no key (`metadataprovider.SeedDefaults`: MusicBrainz,
Cover Art Archive, Open Library, Audnexus, MangaDex, AniList, Kitsu,
Anime-Lists) in its own namespace at start, create-only, skipping a type
already configured under any name; `spec.enabled: false` turns one off,
since a deleted seed returns at the next start. caption likewise seeds
the default SubtitleProfile `english` (`subtitleprofile.SeedDefault`)
when the cluster has no SubtitleProfile at all, with `audioExclude` so
only media whose audio is not English is searched; a file with untagged or
unprobed audio counts as its item's original language (the Movie's or the
Series' `status.metadata.originalLanguage`, `subtitleplan.audioLanguages`).
Books take English titles as movies and TV do (2026-09-30): the Open
Library client (`WithLanguage`, from MetadataProvider `spec.language`)
lists an author's works through its search API with `lang`, titles each
by its edition in that language (and `Book` by its most common edition
title, so a refresh keeps it), names the author by Wikidata's label, and
gives each work `Languages` so `metadataProfile.allowedLanguages` can drop
translations catalogued as works of their own; Add New sets it to `en`.
One book is one Book: Open Library holds many works per book (19 for The
Brothers Karamazov in Dostoevsky's top 100), so `Books` collapses works
whose titles are the same book (`bookKey`: case, punctuation, articles,
subtitle, brackets, byline, volume and edition words) into the
most-published one, and with a language lists no work it cannot title in
it (only-Cyrillic volumes).
Each library item's page has **Delete**
(`docs/superpowers/specs/2026-09-30-library-delete-design.md`, 2026-09-30):
the ui only patches `catalog.clustarr.io/delete` (`files` or `records`)
and `delete-add-exclusion`; import's `librarydelete` controller removes
the folder permanently for `files` (never the RootFolder, refusing a path
outside it or a folder holding another item's MediaFile), deletes the
MediaFiles and then the item, or writes `delete-error`. The library scan
skips a folder whose id an ImportExclusion names (unmatched `excluded`).
Search posters are provider URLs, so they go through `/art/search` --
signed by the ui, fetched only from the four providers' image hosts,
capped and cached -- never straight to the browser (ADR-0011).
The Plex provider answers with the full Metadata Response (2026-09-30,
`docs/superpowers/specs/2026-09-30-plex-full-metadata-response-design.md`):
tagline, studios, countries, per-country certifications (`contentRating`
by `X-Plex-Country`, `cc/rating` outside the US), `isAdult`, season posters,
episode stills, `SeasonType` for the stored order, `theme` for shows, and
the original-language title, genres and images when Plex asks in another
language; people and similar titles come from the
`clustarr-metadata-extended` KV document the metadata gateway writes per
item (`pkg/metadata/extended`; file-backed even on single-node NATS,
`BucketSpec.Durable`, since a document is rebuilt only at the item's next
refresh), which the ui reads through a closure under a 2 s deadline, never
a KV handle. PMS 1.43 (11029) reaches the ui's cluster address only
through its agent, which downloads a refreshed item's images; any image
URL it keeps it fetches later through `images.plex.tv` or itself, refusing
a private address ("not a permitted destination for a caller-supplied
URL"; through `images.plex.tv` the failure reads "URL requested for photo
transcode is over maximum size of 104857600 bytes", though nothing was
that big). So, since 2026-10-26:
- a movie's or show's poster, background and logo, and a season's
  fallback to them, stay the ui's `/art` URLs, the poster overlay-first,
  which PMS downloads, so the rating-badge overlay reaches Plex;
- **the compact rendition is served beside it and never instead of it**
  (the compact-posters design, 2026-11-27): `/art/<kind>/<uid>/poster?size=compact`
  answers a movie's or a series' compact overlay, else its compact poster,
  else **404** -- never the regular poster, and 404 for any other `size`,
  type or kind (`chooseArt`, `artVariants`), because the proxy in the Plex
  pod takes a 404 to mean "let Plex serve what it holds". `/art` scales
  nothing. `GET /plex/compact-posters` (`ui/plex/compact.go`) is the
  pairing list that proxy reads: for each movie and series with a compact
  rendition, the poster URL the provider hands Plex **exactly as handed**
  (built by `artworkFor.url`, the `:443` and `&nowebp=1` included: Plex
  names its stored poster by that URL's SHA-1) and the twin's path with
  its digest in `?v`; sorted, no title, ETag and 304. A ui whose artwork
  index is not synced lists nothing. The list pairs like with like
  (`Server.compactArt`): an overlaid poster with its compact overlay only,
  an original with the compact poster, so a phone never gets a poster
  without the badge the large one carries (`/art?size=compact` itself
  still falls back from an unreadable compact overlay to the compact poster);
- a match result (`POST .../matches`) carries them by the artwork entry's
  `sourceURL` instead (`urls.sourced`, `artworkFor.url`), because PMS makes
  a match result's thumb the item's and selects a refresh's download only
  when it is a new file -- never a season's, whose poster is its show's.
  Every season of 86 and A Model Family and 14 movies lost
  their posters that way, as did 214 seasons in all;
- person photos, season posters, episode stills and image-set overrides
  go through `Options.PhotoURL` (`plexPhotoURL`): the source itself, only
  on a host `/art/search` would fetch from. PMS keeps a person's photo as
  a URL, which had broken 17,086 cast photos.

ADR-0011's rule against hot-linking concerns the browser, and Plex's
servers fetch these URLs. `/art/search` still signs with
`$CLUSTARR_ART_SIGNING_KEY` from the chart's kept
`<release>-ui-art-signing-key` Secret for the ui's own pages. A Movie or Series document
older than `pkg/metadata.SchemaVersion` (`status.metadata.schemaVersion`)
is refreshed once, past the L2 cache (whose key carries the version), and
stays ready meanwhile -- raise the version when the gateway learns a field.
An image set from MediUX or ThePosterDB (2026-10-21,
`docs/superpowers/specs/2026-10-21-image-sets-design.md`) replaces a
movie's or series' poster and background, a series' season posters and
backgrounds and its episodes' thumbnails: the item page's **Image Set**
dialog takes Kometa's image-files YAML (`pkg/imageset`: `url_poster`,
`url_background`, `tpdb_*` ids, `seasons{n}`, `episodes{n}`), and
`ui/actions.SetArtwork` patches `spec.artwork` and
`Series.spec.seasonArtwork` (`{season, episode?, type, url}`, 1000 at
most), the item's overrides of other types kept. The Plex provider hands
PMS the season and episode overrides' own URLs on a host the `/art/search`
allowlist names (it gained `api.mediux.pro` and `theposterdb.com`). PMS shows
them at its next refresh of the show.
**The Images sheet** (2026-12-31,
`docs/superpowers/specs/2026-12-31-custom-images-design.md`; owner: "a menu
that lets you specify urls or upload images for every supported Plex image
type") took that dialog's place: `ui/images.go`, `ui/views/imageset.templ`,
`POST .../images`. A row for each image -- poster, logo, background and square
art of an item, poster, background and square art of a season, the still of
an episode -- takes an address, a file or "Use Default"; a season's rows load
when it is opened (`GET .../seasons/{n}/images`). The YAML is an import at the
sheet's foot, and a row changed in the same save beats it. `url_square_art` is
read. "Draw the Logo on This Poster" (`spec.artwork[].drawLogo`) has the title
logo drawn on the poster the owner chose, unread for text, ratings over it as
on any. The logo drawn, there and on an automatic textless poster, is the one
the owner chose when there is one (the provider's always, until then). An
override of the owner's reaches Plex from any host, an uploaded one at
`/art/upload/{kind}/{uid}/{digest}`; a chosen set's stays held to the
allowlist. The item page's Images fact says "Custom images".
Sets are also chosen automatically (2026-10-22,
`docs/superpowers/specs/2026-10-22-mediux-image-sets-automation-design.md`;
owner: automatic for every item, opt-out per item): a `mediux`
MetadataProvider (secretRef key `token`, a MediUX bearer token; `spec.mediux`
`preferredCreators`, `languages`, `quality`, `refresh`) makes the remediation
loop's image-set stage (`app/remediation/imageset`, after metadata, before
artwork) ask the metadata agent's `catalog-imageset` worker for every Movie
and Series with a TMDB id (a series' TheTVDB id is mapped) whose
`spec.imageSet` is not `none`, through a `clustarr-image-sets` record and
the dispatch ledger; the agent (`app/catalog/worker/imagesets`) reads MediUX
through `pkg/metadata/mediuxsets` over the `clustarr-mediux` cache
(`pkg/metadata/mediuxcache`: id mappings for good, set lists a week, "no
sets" a day, the daily `content_ids` list first, so an item MediUX has
nothing for costs no request) and composes the item's images from all of
its sets, slot by slot (owner, 2026-10-27: "combining various sets";
`mediux.ComposeShow`/`ComposeMovie`, the design's "Composed sets"): the
anchor -- a pinned set, else the best by preferred creator, poster
language, completeness, a film's own set over a collection's,
popularity, recency -- gives what it has, its creator's other sets and
then the rest fill each poster, backdrop and season poster it lacks, and
each season's titlecards come from one set (the anchor creator's with the
most for it) with only its gaps filled elsewhere. MediUX's `popularity` is
a rank, 1 the most popular, which the first cut read upside down. A film's
candidates include the collection sets' images of it (a second query in
AURA's shape, never recorded live: a GraphQL error from it alone,
`mediux.ErrQuery`, leaves the film its movie sets). Every image carries
its scope (a specials poster is season 0's, never the item's) and the set
it came from; the stage writes the result into `status.imageSet` under
`catalog-imageset` (its one field; `setID`, `title`, `creator` the
anchor's, `sets` every set that supplied an image, at most 32),
reconsidered every `refresh` (7 days; an hour after a failure), never the
spec. MediUX has no logos, banners or season backgrounds, and any slot no
set fills keeps the providers' images. Every reader takes the owner's
`spec.artwork`/`spec.seasonArtwork` over it: the Plex provider's
`seasonOverride`, the artwork fetch (`catalogartwork.WithImageSet`, so the
set's poster and background are stored as custom originals) and the item
page's "Images" fact (pasted set, else "MediUX set <title> by <creator>"
and how many more sets filled it, linked to the anchor's
`mediux.io/sets/<id>` page (`mediux.pro/sets/<id>` until 2026-12-30), built from the set id, never from `status.imageSet.url`, which held AURA's `mediux.io/<kind>-set/<id>` until 2026-11-04 and which mediux.io no longer serves; the pin form accepts both shapes). A set cached as JSON must round-trip: `ShowSet` and `File` have
`MarshalJSON` writing the wire's nested shape their decoders read, without
which every cached set came back poster-only and the second choice was never
the first's. The proxy allowlist has `images.mediux.io` too, the host the
chosen sets link (`api.mediux.pro` refuses `key=jpg`). The dialog's second
form sets the policy per item (`ui/actions.SetImageSetPolicy`): untick
"choose automatically" for `spec.imageSet: none`, or pin a set by id or
page URL into `spec.imageSetID`, which anchors the composition and keeps
every image it has (fetched by id when the item's list lacks it, taken
alone when the item has no id, passed over and named in the reason when
MediUX does not find it, never a NotFound that clears the item's images)
and a changed pin asks for at once. Only a series' own slots are filled
when its shape is known (its seasons and the specials, each season's
episode count). A MediUX limit longer than five minutes defers the record and acks,
and the stage republishes the task at the reset (`Decision.Resume`,
`MsgIDForImageSetAt`), as the markers worker does.

**MediUX moved to mediux.io (seen 2026-12-30; owner: "Ensure url_logo is
preserved - we also need to fix mediux links \"images.mediux.io\" are now
\"img.mediux.io\"").** More than a host changed, all checked live that day:
`images.mediux.io` no longer resolves and `api.mediux.pro` answers 502; an
image is `https://img.mediux.io/assets/jpg/<id>.jpg` (its JPG copy) or
`/assets/original/<id>.<extension>`, and the old path `/assets/<id>?key=jpg`
is a 403 on the new host; asset ids were kept; a set's page is
`https://mediux.io/sets/<id>` (AURA's `SetPageURL`; `mediux.pro/sets/<id>`
redirects to the front page; the page itself sits behind a Cloudflare
challenge and was not opened); the API is a new REST one at
`https://api.mediux.io` (docs.mediux.io/api, anonymous), and the Directus
GraphQL endpoint is gone. What was done:

- **A link is rewritten where it is fetched, never where it is stored**
  (`metadata.MediUXAssetURL`): the artwork fetcher and the ui's `/art/search`
  proxy ask it first, so a link in a spec or a status, a set the provider
  chose, and a signed URL Plex stored for a season's poster or a titlecard
  all answer again, and nothing stored is fetched again for the change. A
  link that asked for the original gets the JPG copy: an original's address
  needs its extension, which only the API tells. The proxy's allowlist has
  `img.mediux.io` and keeps the two retired hosts, since signed URLs name
  them.
- **The export is a Kometa metadata file now** (`https://api.mediux.io/show-set/<id>.yaml`):
  entries under `metadata:`, keyed `show-<tmdb>-set-<id>`, the item in
  `match.mapping_id` (TheTVDB for a show, TMDB for a film; `null` where
  MediUX has no TheTVDB id, and then the entry stands only as a document's
  one entry). `pkg/imageset` reads it and the older shape, and what it
  writes into `spec.artwork` is the current address.
- **`url_logo` is the item's logo** (`ImageTypeLogo` in `spec.artwork`,
  which the fetcher already took as a logo override). `url_square_art` is
  not read: no image type is square art. Two real exports are in
  `test/data/imageset`; neither has a logo, and none was found to record.
- **The item page links `mediux.io/sets/<id>`**, and the pin field takes
  that, the two older pages and the export's own URL.
- The provider's client was ported the same day: the next record.

**The mediux provider speaks MediUX's REST API (2026-12-30; owner:
"Investigate and fix the mediux api usage"). Built and proven against the
live API from a workstation; not rolled.** What was wrong: the client spoke
the Directus GraphQL endpoint, which went with the move. On talos the
provider has been not Ready since 2026-12-07T15:37Z (`POST
https://images.mediux.io/graphql`: no such host) and no item's
`status.imageSet.checkedAt` is later than that day; 286 of 981 series and
643 of 1,494 movies keep the set they had. What the record of 2026-10-22
above says that no longer holds: the token, the `content_ids` list,
`popularity`, `mediux.ErrQuery` and "MediUX has no logos".

- **The API** (docs.mediux.io/api; `https://docs.mediux.io/llms-full.txt`
  is the whole of it as text): every route an anonymous `GET` with no query
  string, the answer under `data`, a failure as `{"data":null,"error":{code,
  message}}`. The client sends no credentials: a `secretRef` on the provider
  is accepted and not read, the settings form no longer asks for a token, and
  `mediux.ErrNoToken` is gone.
- **A title is looked up by its provider id, never assumed.**
  `/shows/tvdb/<id>`, `/shows/tmdb/<id>` and `/movies/tmdb/<id>` answer 302
  to the title's own route (`/shows/<MediUX id>`), or 404, which is the whole
  of "MediUX has nothing for this item" and is kept a day. MediUX's id
  equalled the TMDB id in every probe, and its documentation still calls it
  MediUX's own, so the client reads it from the answer. The `content_ids`
  list is not replaced: the indexes (`/shows`, 34 chunks; `/movies`, 186)
  would be 220 requests a day for what one lookup per item answers.
- **What an item costs.** A series: the lookup, `/shows/<id>/sets` (heads
  only: id, title, creator, `downloadCount`), `/shows/<id>/assets` (every
  poster, backdrop and logo with the set it belongs to) and
  `/seasons/<id>/assets` once per season (season posters and titlecards), so
  the count follows the seasons, not the sets. A film: the lookup, its sets
  and its assets, which carry its images in its collection's sets too, and
  once per collection `/collections/<id>/sets` (kept a week, shared by the
  collection's films) for those sets' titles and download counts
  (`Movie.WithCollection`). A pinned set alone is one request
  (`/show-set/<id>`, `/movie-set/<id>`). A series found by its TheTVDB id is
  read twice the first time (the id, then its sets); the mapping is kept for
  good.
- **Ranking.** The popularity rank went with the old API: a set's
  `downloadCount` breaks the ties it broke. An image's language is a code
  (`en`), so the provider's `spec.language` is the policy's default as it
  stands, and `spec.mediux.languages` takes a code or, as before, the
  language's English name (`sameLanguage`).
- **A set's logo is the item's logo** (slot `logo`, `ImageTypeLogo` in
  `status.imageSet.artwork`, below the owner's `spec.artwork`), fetched at
  its original's address, since MediUX makes a JPG copy of posters and
  backdrops only. An SVG logo is left out (the fetcher renders SVG from
  TMDB's host alone), and so is an image of no set (`"set": null`: a loose
  upload, nobody's choice). Rare in practice: of eleven titles asked that
  day one had a logo, and it was of no set. `thumb` and `squareArt` are not
  read; no image type is either. As with a pasted set's `url_logo`, the
  logo drawn on a titled poster stays the provider's.
- **Limits.** MediUX publishes one: the same URL more than five times in ten
  seconds is a 429 with `Retry-After: 10`. A 429 with no `Retry-After` is
  the network edge's and is waited out ten minutes (`mediux.RateLimitWait`),
  which the worker defers the record for. 410 (removed) and 422 (not on
  MediUX) are `ErrNotFound`. The default is one request a second, burst
  five (`spec.rateLimit` overrides), one limiter per agent process. A
  redirect is followed within the API's host only when the client follows
  it itself; net/http's own following is not narrowed.
- **The cache's keys are new** (`v2/sets/show/<tmdb>`, `v2/sets/movie/<tmdb>`,
  `v2/sets/collection/<MediUX id>`; `ids/show/<tvdb>` is unchanged): a set
  list the retired client wrote would decode into today's types as sets
  with no images, so it is never read. `clustarr-mediux` has no TTL, so
  talos's 2,060 old set lists and its `content/all` stay until deleted: at
  the roll, `nats kv ls clustarr-mediux`, then `nats kv del` every key that
  begins `sets-2f`, and `content/all` (10 MiB; nothing reads them).
- **Tests are on what MediUX answered** (`test/data/metadata/mediux`, its
  README the list; `pkg/metadata/clients/mediux/recorded` serves the files
  by path, answers the lookups 302 and fails a test whose client sends a
  query string, another method or an `Authorization` header). Composition,
  cache, source, the agent's registry and the manager's prober all run on
  the real client over it.
- **At the roll** (the worker is the metadata agent's, the probe the
  manager's, the form the ui's): the provider turns Ready and source S33
  enqueues every Movie and Series, all of them due since none was checked
  after 2026-12-07; some 2,500 items at one request a second is hours, not
  minutes. An item whose set stands gets the same images at their new
  addresses (`https://img.mediux.io/assets/jpg/<id>.jpg` where the status
  held `images.mediux.io/assets/<id>?key=jpg`), and a changed source URL is
  a fetch (`PlanFetch`'s `moved`) and a new address for Plex, so every
  set-supplied poster and background is fetched once more and every season
  poster and titlecard is asked for again as Plex refreshes; nothing was
  added to hold the old text in place (cold turkey). The `mediux` Secret
  and the provider's `secretRef` can go from the declaration whenever.

A season named by TheTVDB ("Book 1: Water", "Steel Ball Run";
2026-10-21) is titled by that name in Plex instead of "Season N", and on
the series page beside its label: `/series/{id}/extended` carries each
season's `name` in the show's original language, the client asks
`/seasons/{id}/translations/<lang>` for the titles' language where
`nameTranslations` lists it (at most 40 per series, a failed one keeping
the original), and the gateway writes `status.metadata.seasonTitles`
(per order, `SchemaVersion` 6); the provider takes the series' own
order's title, else the aired order's, as it does the season poster.
TheTVDB's Sub-Genre tags (Dark Comedy, Psychological Thriller;
2026-10-27, `SchemaVersion` 7) are a series' `status.metadata.subGenres`,
kept apart from `genres` (which classification and `originalGenres` read),
and the Plex provider lists them after the genres as further `Genre`
entries (`withSubGenres`), since Plex builds a TV library's categories from
Genre and keeps no Label, Style or Mood from a provider (spike
2026-10-08). Only the Sub-Genre group is taken: Setting, Time Period and
Geographic Location are no genres, and coverage is crowd-sourced (Breaking
Bad has three, Stranger Things none). TMDB's keywords ("time travel",
"heist"; 2026-10-27, the same `SchemaVersion` 7) are a Movie's and a
Series' `status.metadata.keywords` (50 at most; a movie's appended to its
one TMDB request, a series' to the tv request that already fetches its
tagline, `SeriesExtrasProvider`), and they never go through the Plex
provider: PMS keeps no Label from one, so cluster-plex writes them into
Plex's database as the item's Labels (tag type 11, verified live) beside
the markers and streams it already seeds.
Images are chosen per (type, language) before the CRD's 50
(`selectImages`), so the original language's and fanart.tv's survive;
TheTVDB's artworks, a series' own image and a season's list poster
among them, rank by their score, ties going to the titles' language, no
language, then the original (`tvdb.rankArtworks`, `SchemaVersion` 8,
owner 2026-10-28: TheTVDB's own image for an anime is its best English
poster, often never scored -- Cautious Hero's was a title card on black);
`contentRating` prefixes the country the gateway chose the certification
from (`status.metadata.certificationCountry`), and a request naming no
language is answered in `status.metadata.language`. Response customization (`includeFields`/`excludeFields`/
`includeElements`/`excludeElements`, never dropping ratingKey, key, guid or
type) and `episodeOrder` (no seasons for an order clustarr does not store)
are honoured. An episode answers its own `tvdb://` Guid and, since
2026-10-07, its guest cast and crew: after each Series refresh the gateway
lists the series' Episodes from the apiserver by Episode's selectable field
`spec.seriesRef` (no cache, no index -- what the first cut lacked), and for
each with a file whose document is missing or over 30 days old asks
TheTVDB's `/episodes/{id}/extended` (`pkgmetadata.EpisodePeopleProvider`),
at most 300 a pass, heartbeating the delivery
(`app/catalog/metadata/episodepeople.go`); `SchemaVersion` 4 refreshes
every series once to backfill.
PMS also asks every provider for an item's extras on each refresh
(`GET {root}/library/metadata/{ratingKey}/extras`, not in Plex's provider
docs) and reads a 404 or an empty list as "none", deleting the trailers it
holds -- which cost the library its Internet Video Archive trailers on
2026-10-06. The route (`ui/plex/extras.go`) answers Plex's own extras for the
item's (or season's) Plex id, which it asks the metadata gateway for over
`rpc.catalog.metadata.extras` (2026-10-06): the gateway answers from the
file-backed `clustarr-plex-extras` bucket (`pkg/metadata/plexextras`, keyed
by Plex id) and on a miss, or an entry older than 7 days, fetches from
`metadata.provider.plex.tv` with the `plex` MetadataProvider's token and
stores it (`app/catalog/metadata/extras.go`); "none" is stored too, and a
failed refetch serves the stale entry. The ui holds no Plex token. An item
without a Plex id answers none, and a gateway that cannot answer is 502/503,
never an empty list. A show answers its own extras and then each season's
in season order, specials left out, each clip once (2026-11-17,
`extrasPlexIDs`): Plex's service keeps most TV trailers on a season
(Succession: none on the show, five on its fourth season) and PMS stores
none for a season, so 390 of talos's 541 shows had no trailer; one season
that cannot be answered fails the whole list. Extras reach Plex only at an
item's refresh. A movie or a show whose Plex extras hold no trailer answers
its own after them, when the trailers agent has fetched one (ADR-0023,
`ui/plex/trailer.go`): a clip whose part is the file under the root folder
at `.clustarr/trailers/`, named where Plex mounts it (`--plex-path-map`,
`ui.plex.pathMappings`; no mapping, no clip). PMS takes a part's `file`
from a provider, reads the file itself and plays it as a local part
(checked on PMS 1.43.5.11079); a part naming an outside address was stored
and did not play, and a provider path answered 404. The clip's guid is the
video's site and id, so a refresh that finds the same video changes
nothing. The record is a read of the `clustarr-trailers` bucket; one that
cannot be read fails the list.
Skip segments come from TheIntroDB (2026-09-30,
`docs/superpowers/specs/2026-09-30-plex-analyze-bypass-design.md`): for a
probed movie or episode MediaFile whose `status.markers` are due
(`app/catalog/markers.Due`: never fetched, a new probe hash, Found older
than 30 days, Error than 1, NotFound than 7 the first time, then 30, then
90 once TheIntroDB has had nothing for 90 days, from
`status.markers.notFoundSince`) the remediation loop's markers planner
writes a request into the `clustarr-markers` record and publishes a
`catalog-markers` task; the metadata agent's marker worker asks the keyless
`theintrodb` MetadataProvider (a movie by TMDB id, an episode by its series'
TVDB id, season and episode -- only in the aired order TheIntroDB numbers)
with the probe's duration and answers in the record (`records.Answerer`), and
the loop writes `status.markers` under `catalog` (ADR-0016; the
`catalog-markers` field manager is gone, and a deferral to a key's reset is
republished by the loop, ADR-0019). A series TheIntroDB
lacks outright (`metadata.ErrNoTitle`, its `"media not found"` as against
`"... for provided season/episode"`) answers its other episodes without a
request for 24 hours; a file holding several episodes is not asked. Each
key's allowance is its own: Secret `apiKey`, plus `apiKeys` one per line,
spent in order, a spent key resting until its reset; the provider is
probed every 6 hours, since its probe is a counted lookup. cluster-plex seeds them
into Plex, with the probe's streams, straight into Plex's database: Plex's
API can write neither (the spec's §2 is the proof).
clustarr also detects segments itself (2026-10-01,
`docs/superpowers/specs/2026-10-01-segment-detection-design.md`,
`docs/research/segment-detection.md`), so Plex's pods run no detection
(cluster-plex sets `MarkerSource=cloud`): `markers` (`cmd/markers`), a
credential-less binary on the native image, decoding in-process on ffgo
(`pkg/segments/decode`, ADR-0017), takes a season's (or a movie's)
`AnalyzeTask` from the manager's segment planner (`app/catalog/segmentplan`,
through its Episode and MediaFile indexes), and analyzes in Go -- a
Chromaprint port bit-exact against ffmpeg's muxer for season-wide intros
and ending themes, black/entropy/edge/scroll statistics of end frames, chapter
names (Intro Skipper's patterns), and PaddleOCR text density on ONNX
Runtime through purego only when the cheaper signals are weak. Fingerprints
are cached in the `clustarr-fingerprints` object store (versioned keys and
metadata, `segments.FingerprintVersion` 2) and raw results in the
`clustarr-segments` bucket, written by compare-and-swap; its work and
TheIntroDB's ride the durable `CLUSTARR_WORK_MARKERS` stream (gotcha below);
the loop's markers planner merges them into `status.markers.segments` (each
tagged `source` and `confidence`; `pkg/segments.Merge`) under
TheIntroDB per kind, then chapters, then analysis at 60 or more -- except
that a chapter wholly titled as credits ("Credits", "End Credits",
"Ending", "Outro", and since 2026-11-09 anime's bare "ED") outranks
TheIntroDB's credits (2026-10-01: of 107 files with both, 36 disagreed by
more than 5 s, the chapter right in the worst cases), and TheIntroDB credits
that start before the intro ends or cover more than half the runtime are
dropped, leaving credits to the next source (owner, 2026-11-09: TheIntroDB
answers To LOVE-Ru's first season with credits `{start_ms: 0, end_ms:
null}`, the whole episode, so Plex offered to skip the credits as the intro
ended on 21 of 26 episodes; `segments.implausibleCredits`, and a stored
block holding such credits is merged again, `segments.ImplausibleCredits`;
chapter confidence is set in the segments record, so the "ED" rule raised
`AnalyzerVersion` to 4 and every file is analysed once more, its cached
fingerprints kept), and a chapter intro that is the cold open beside an
"OP" or "Opening" chapter is left out (owner, 2026-11-10: To LOVE-Ru
S01E01's Blu-ray chapters "Intro" 0:00-1:29 then "OP" 1:29-2:59 both read as
intros, so Plex offered "Skip intro" over the cold open; `segments.ColdOpens`,
judged at every merge from the probe's `chapterList` titles rather than at
analysis, so it raised nothing, and a stored block holding one is merged
again, `segments.HasColdOpen`) -- in the loop's markers planner, which reads both records
(TheIntroDB's in `clustarr-markers`, the analysis in `clustarr-segments`) and
writes the merge in the loop's one apply (`app/catalog/segmenting.Applier`,
the compare-and-swap path the two used to share, went with ADR-0016's fold).
Raise `pkg/segments.AnalyzerVersion` when detection changes.
The Plex provider (`ui/plex`, ADR-0012) matches a request by the file Plex
names first (2026-09-30, rule 0 in `ui/plex/matchfile.go`): `filename`,
relative to Plex's library folder, is matched as a path suffix of
`MediaFile.spec.path` (`projection.Index.FilesEndingWith`) and answers only
when it resolves to exactly one item; a path two items share, an unknown
file or an unsafe name falls through to the guid and title rules, so the
provider never guesses between two items.
The provider answers items Plex knows with Plex's own GUIDs (2026-10-06,
`docs/superpowers/specs/2026-10-06-plex-native-guids-design.md`): Plex Web
offers Watchlist and Discover only for an item whose own `guid` is
`plex://`, and PMS 1.43.4 accepts one from a custom provider while still
reading the item from it, fetching by the GUID's id
(`/library/metadata/<24 hex>`). A keyed `plex` MetadataProvider (secretRef
key `token`) resolves the ids from `metadata.provider.plex.tv`
(`pkg/metadata/clients/plex`): a Movie's or Series' into
`status.metadata.externalIDs["plex"]` through the gateway's resolvers,
seasons into `status.metadata.plexSeasons`, and episodes into Episode
`status.plexID`, joined by TVDB episode id in the gateway's episode list,
written by the Series reconciler and kept when a later list carries none.
`ui/plex` builds `guid`, `parentGuid` and `grandparentGuid` from them
(`--plex-guids`, chart `ui.plex.plexGuids`, on by default); `ratingKey` and
`key` stay clustarr's, and every ratingKey route also resolves a Plex id
(`projection.Index.ByPlexID`, which refuses an id two items claim), with the
flag off too. This rests on PMS not enforcing its documented rule that a
provider's GUID starts with its identifier; `--plex-guids=false` is the way
back.
Series type `anime` keeps the episode order (2026-10-06,
`docs/superpowers/specs/2026-10-06-anime-dual-audio-design.md`): it reads
absolute numbers for search, import and naming from
`status.absoluteNumber`, and only `spec.episodeOrder: absolute` changes
the order (design §4.2's "absolute forced when anime" collapsed a
multi-season anime into one season). A RootFolder's `defaults.anime` moves
a series whose TVDB genres name it Anime to that profile and type once
(`series.Classify`, recorded in `status.classification`, spec patched
under field manager `catalog-classify`), so the owner's later change
stays; `catalog.clustarr.io/classify: off` skips one, and an import list's
re-apply keeps a classified series' values. Movies have the same once-only
move since 2026-10-20 (`movie.Classify`, Movie `status.classification`): TMDB
has no anime genre, so a film is anime when a genre names Animation (or
Anime) and its original language is Japanese, and the movie folder's
`defaults.anime` (`anime-remux-1080p`, the Radarr anime built-in) gives it
English plus the original in one release. That profile does not graft
(owner, 2026-10-20: a dual-audio release, not a grafted dub) and scores
Anime Dual Audio 1000. A file missing a language a non-grafting policy
wants (`decision.IncompleteAudio`) reads CutoffUnmet, reason
`MissingAudio`, transcoded or not, until a release carrying every wanted
language replaces it. `videoItemState` lets such a release past
TranscodedFinal, the baseline rules and the upgrade table. Import's
`audioFill` takes it only when the file's own probe carries them all, and
refuses it as a releaseFault when it does not. Akira had played
Portuguese: its scanned file carried only Portuguese and Japanese audio,
which `hd-bluray-web`'s `language: original` accepted. A file whose probed audio
lacks the profile's language (`decision.LacksLanguage`; unknown or
untagged audio never lacks) reads `WrongLanguage` and CutoffUnmet, unless
it is transcoded. Without a quality upgrade it is replaced only by a
release whose title names its language (an untagged one merely assumes the
original, the assumption that imported the wrong file) and only when the
new file's own probe carries the language (`importplan.replacesWrongLanguage`),
so it never loops grab, reject and blocklist. The Movie and Episode
item keys wake on a probe's audio languages
(`rollup.AudioLanguagesObject`), and a RootFolder's spec edit wakes its
unclassified series. A profile's `audio` (`languages`, `graft`, `default`;
the anime built-ins want `[en, original]`, grafted) replaces its
`language` in the decision (`decision.audioRejection`): a release carrying
every wanted language is complete, a partial one is a video candidate only
when the profile grafts and the release carries the original language (the
anchor a graft aligns on), and a complete one wins a tie. The built-in
`anime-web-1080p` scores Anime Dual Audio 1000 (2026-10-20; TRaSH 0, or
101 to prefer), past the release-group tiers' spread (WEB 100-600, BD
700-1400), so a dual-audio release outranks every Japanese-only one of its
quality -- the quality tier and a REPACK's revision still rank first, and
a -10000 group stays below the minimum. **Releases are ordered by one
rank score** (owner, 2026-11-03: "all of our current rules impact scoring
- which determines the order. For instance, instead of bumping dual audio
to the top, we should add to the score so that we end up with the same
order"; `pkg/rankscore`): the format score, clamped to +-9,999, plus a
bonus per rule, each larger than everything below it can add -- the
preferred protocol 20,000, a whole season 40,000 (owner, 2026-10-27:
within a quality both rank ahead of the format score, where Sonarr has
them after it), each version past the first 100,000 and each REAL
1,000,000, each tier above the profile's worst 10,000,000, and complete
audio under `completeFirst` 1,000,000,000 -- so the order is the one the
rules made as a chain of tie-breaks (`decision.Rank` through
`RankKey.Score`, `grabplan.better`), with size, episode count, indexer,
flags and seeders breaking a tie after it. Search results carry it as
`ReleaseDecision.score`, which the ui's results table shows, its title
naming the parts (`rankscore.Parts`); the minimum, cutoff and upgrade rules
still read the format score alone. Every built-in prefers usenet (`preferredProtocol: usenet`). A profile's `preferSmallest`
(owner, 2026-10-28: every file is transcoded, so a bigger source is only a
longer download and transcode) ranks the smallest release first right after
the format score and languages, ahead of indexer, flags and seeders
(`decision.less`, `grabplan.better`); the owner's transcode-first profiles
pair it with one 1080p tier, `x265-hd` +300 at a minimum score of 0 (until
2026-11-02 also `10bit` -150, which held x265 10-bit back with H.264 10-bit;
now `h264-10bit` refuses H.264 10-bit, which no GPU here decodes, and
`av1` 0 takes AV1, decoded on the Intel GPU since ffgo
`v0.0.0-clustarr.16`) and a 5 MB-a-minute floor in `sizeLimits`,
since TRaSH's x264 minimums reject a small HEVC encode. Their anime twins
(`hevc-small-1080p-anime`, `-anime-tv`) also zero TRaSH's anime group tiers,
which score 100-1,400 under every score set and would carry a tier-1 10-bit
H.264 past the minimum (`TestAnAnimeTranscodeFirstProfileIgnoresGroupTiers`).
An audio policy's `completeFirst` (owner, 2026-10-28: "We *must* always take
dual audio if it exists") ranks a release carrying every wanted language ahead
of every other key -- tier, revision, season pack, protocol, format score and
size -- as the rank score's largest bonus
(`decision.ReleaseCompletesAudio`); it ranks and never approves, so a
dual-audio 10-bit H.264 is still refused, and it matters only to a grafting
policy, since one that does not graft refuses an incomplete release outright.
Under it the audio also decides before the upgrade table (owner, 2026-11-02:
"Ensure we use dual audio as the highest priority"): a complete release passes
a queued grab whose release languages (`decision.Queued.Languages`) lack one,
a pack included, and an incomplete one is refused by a complete grab
(`queueRejection`, `decision.AudioOutranks`); a file known to lack a wanted
language is `decision.ReplaceableAudio` -- CutoffUnmet, reason
`MissingAudio`, transcoded or not, replaced by a complete release (import's
`audioFill`), its graft only the fallback -- and an incomplete release never
replaces a file carrying them all (`ExistingHigherPreference`). Only a
dual-audio single downloading holds a pack that is not dual audio back, and
its season against the automatic season search (`grabplan.Holds`,
`holdsSeason`; every other single a pack replaces, above). Remake our Life!'s
EMBER dual-audio pack had been refused for SENPAI's Japanese-only singles, one
1080p tier and a format cutoff of 0 making each "equal or higher preference";
2,068 episodes of `hevc-small-1080p-anime-tv` held Japanese-only files, their
grafts still searching. Only a non-grafting policy's import blocklists a file
lacking a language as mislabelled (`decision.IncompleteAudio`).
**A tier can be a last resort (owner, 2026-11-26, for `hevc-small-1080p-anime-tv`:
720p "*should* be blocked and should also not meet the quality cutoff *even*
when transcoded. The only time a 720p release should be allowed is if there
are literally no other releases that exist. But in this scenario, season
packs, episode packs, etc should take precedence and block an episode release
if one is found that is 1080p").** `Tier.lastResort` marks it; such a tier is
below the cutoff and every tier under it is one too (`quality.FromCRD` reports
anything else; `Profile.LastResortFrom`, `LastResort`, `Outranks`). Four rules
follow, each a person's pick is exempt from:
- its audio earns it nothing: a release of it is never "complete" in the
  rank score, the queue rules or the audio shortcut (`videoItemState`,
  `queuedComplete`, `ReleaseCompletesAudio`), so a dual-audio 720p release
  ranks below every 1080p one and replaces or passes none. Among the tiers
  that are not a last resort dual audio still decides first (2026-10-28
  stands: a dual-audio remux is taken ahead of a Japanese-only encode);
- it is grabbed only from a search's answer: the grab planner refuses an RSS
  match or a pushed release of it (`reasonLastResortAlone`), since one
  release says nothing of what else exists. The release stays in the release
  index, so the item's next search, or its season's, judges it beside
  everything known, at the wanted sweep's backoff;
- it is refused while a release of a better tier approved in the same pass
  would be taken for an item it brings, a pack included, whether that one is
  grabbed, delayed or waiting on its indexer's grab limit
  (`decider.outranked`). A better release the rules refuse for good (blocked,
  under the minimum score, over the size limit) does not count as existing;
- a file of it is never final: the Episode and Movie reconcilers read it
  CutoffUnmet, a transcode included, and a release of a better tier passes
  the file's audio and `TranscodedFinal` to the upgrade table at the decision
  (`overLastResort`), in `grabplan.StillWants` and at import (`gate`), where
  a file of such a tier also fills nothing by its audio or by coming in a
  pack. A release of the same or a worse tier still meets a final transcode.
The same request put Remux-1080p in that profile as its own tier under the
1080p encodes, at the cutoff: taken last of the 1080p releases, and a remux
file is not replaced by an encode (the transcode encodes a remux like any
H.264 file). Tests: `pkg/decision/lastresort_test.go`, `pkg/quality`,
`grabplan` and `importplan`'s `lastresort_test.go`, the Episode envtest's
"a transcode of a last-resort tier" subtest; the Movie reconciler's identical
block has none.

**`hevc-small-1080p-tv` takes 720p as a last resort too (owner, 2026-12-14:
"Update hevc-small-1080p-tv to allow 720p as an absolute last resort").** One
tier under its 1080p cutoff, 720p (WEBDL, WEBRip, HDTV, Bluray), marked
`lastResort`; 480p and Unknown stay unwanted there. Set on talos by a JSON
patch at 10:20Z (generation 4, "resolved cleanly") and written to
cluster-bootstrap's `clustarr/resources.yaml` (8b40402, local). The profile's
`upgradeAllowed: false` does not keep a 720p file: `UpgradeDecision` takes a
better tier over a file below the cutoff before it reads the switch. Read
before: 9 monitored transcoded 720p episodes on the profile (Alaska State
Troopers S06E01-02, six of The Penguin S01, The Sopranos S06E16) and 313
unmonitored. Seen after: the nine read CutoffUnmet within six minutes (the
Episode reconciler maps a profile's generation to its episodes), and Alaska
State Troopers, 93 episodes Wanted with no 1080p release on any indexer, was
searched within a minute: 21 `...720p.HDTV.x264-BORKED` singles grabbed and
blocklisted missingArticles (their NZBs list fewer articles than the posts
hold), one single imported, a 720p season pack started. A series whose every
release is one broken group's fills its 24 entries with tombstones for
`BlockYield` each; nothing was done about that.

**A custom format can be a last resort (owner, 2026-11-27, for the anime
low-quality groups: "low-quality-group encodes should be allowed as a last
resort when nothing else exists").** `QualityProfile.spec.lastResortFormats`
names catalogue slugs (`anime-lq-groups`). A release those formats alone put
below `minFormatScore` is not refused for its score
(`Profile.LastResortScore`, `qualityRejections`); one below the minimum for
another format as well (a raw, a dub alone) is refused as before. Its score
is unchanged, so it ranks under everything else. The grab planner holds it to
the last-resort rule of a tier (`decider.lastResort`): an RSS match or a
pushed release of it is refused, and from a search it is refused while any
approved release that is no last resort would be taken for an item it
brings, whatever that one's tier, a pack included. A person's pick is
exempt. Not carried over from the tier's rule, my default: its audio counts
as any release's, and a file of it is final once transcoded like any other,
so a better release is taken over it only by the usual upgrade rules.
Seasons this was for (talos, 2026-11-27): Altair, Yuuki Yuuna's third,
Sacrificial Princess, every candidate an ASW or Sokudo encode. No settings
form field yet: the list is set in the profile's manifest.
**An anime season search asks a text indexer for the season's own names
(owner, 2026-11-27: "The sixth season should also show [SubsPlease] Lupin
III - Part 6 (00-24) (1080p) [Batch]").** An anime season's text is the
series title alone, with no season (its packs are named by absolute range
or "Batch"), and a text indexer answers one page of that, newest first.
For a franchise the page holds none of the season's packs: nyaa has 809
"Lupin III" torrents in its English-translated category and returned 75,
neither Part 6 batch among them, while the search of one of the season's
episodes ("Lupin III 2", 455 results) happened to return both. That was
luck, not a rule. The season search now sends further requests
(`search.seasonNamed`, merged as `otherSeasons`' are), each with one of
`TargetIDs.SeasonTexts` as its text: TheXEM's scene titles of the season,
then the series' alternate titles that end in the season's number, in
digits or as a Roman numeral ("Lupin III Part 6", "Lupin III Part II"),
three names at most, and "<title> Snn" for a season past the first. They
carry `SearchRequest.TextOnly`, so the indexer agent skips every indexer
that takes the series' id (`resolveQuery`, `skipTextOnly`): those answered
the first request by id, and their queries are not spent twice. What comes
back is judged by the search's identity like any release. Cost: up to four
more queries of each text indexer per anime season search, at its
`requestDelay`. A standard series is unchanged: its season goes on the
wire as a parameter.
**An indexer's id does not carry a release whose title names something
else (owner, 2026-11-27: "This obviously needs fixing and warrants a deep
investigation into how we search and filter. I've been seeing many random
and incorrect responses, some of which are even getting approved as
releases").** Two things skip the title check for a series' release: the
release carries the series' tvdb id, or its indexer answered a query for it
(`Identity.IDQueryIndexers`). Both are the indexer's catalogue speaking,
and it is sometimes wrong: the 22 best-ranked answers for Lupin III's
third season were the live-action "Lupin" (Netflix, 2021), which amenzb
files under the anime's tvdb, tmdb and imdb ids, and 17 of Unlimited
Psychic Squad's were Takopi's Original Sin. The sample behind the rule: 20
look-only season searches of random monitored anime series (the tv half
of the sample never folded: see the manager's CPU below), 3,482
candidates, 3,016 approved; 318 approvals had a title matching none
of the series' titles or TheXEM names, 276 of them the series under a name
the titles do not list (a year, a season marker or a group left in the
title; "Romaji (English)"; an unlisted romanisation) and 42 another show,
every one from amenzb with the id carried. `decision.vouchContradiction`
now holds an id to the title, word by word against every name the series
has (titles and scene season names): a title that is a name, holds one
whole, is one less a year or a country, or shares a word with one without
being its start, is believed; one that is only the start of a name
("Lupin" of "Lupin III": what follows a name's start is what tells a
sequel or a namesake from it) or shares no word with any is `WrongItem`.
Replayed over the sample it refuses the 42 and nothing else. A title in
another script has nothing to compare and keeps the id; a movie is left to
its ids and year. The cost: a release named only by the first words of a
long title, or by a romanisation unlike every listed name, was carried by
the id and is refused now; the name belongs in the series' titles.
**An episode's title carries its second name**
(`release.withSecondNames`): "[Group] Romaji (English) - 25", or either
side of a bar, as a pack's already did (`animeTitles`). Of the 53 releases
the sample refused for their title, all from the one text-query indexer
(nyaasi), 40 were the series under such a name; 33 match now, and the 20
left are 17 right refusals (Detective Conan, Magia Record, Lupin's films)
and 3 forms not read ("A - B", "[v2] A", a trailing "1"). A release with
several names is numbered under the one that is a season's scene name
(`sceneIndex.namingTitle`), the same one that places it: "[KaiDubs] JoJo's
Bizarre Adventure: Golden Wind (Part 5) - 02" is also "... Golden Wind",
so it is season 4's second episode, where the day before it was placed
nowhere and, before that, approved for S01E02. Other findings
of that pass, not changed: the manager spent 63% of its CPU decoding rows
(`rowcache.(*codec).decodeInto`, half of it under the item reconciler's
search stage) at its 750m limit, so 30 interactive searches answered by
the agents in seconds were still unfolded 30 minutes later and titles
timed out being read; and "DUAL" on a series whose original language is
Japanese is read as Japanese and English, which ranked the live-action
releases first. Tests: `TestAnIndexersIDDoesNotCarryATitleThatNamesSomethingElse`,
`TestAnIndexersIDStillCarriesANameTheTitlesDoNotList`,
`TestAnEpisodesTitleCarriesItsSecondName` (the first falsified).

**A bare number under a title the series does not know is placed nowhere
(owner, 2026-11-27: "that's season 5 --- definitely should not be an
approved S01E02 release!", "Ensure that only the correct season is
selected. Either Season 1 or 'Phantom Blood & Battle Tendency'").** JoJo's
Bizarre Adventure (TVDB 262954; six seasons, each counted from 1 by the
scene as by TVDB): `[Erai-raws] JoJo no Kimyou na Bouken - Stone Ocean
Part 2 - 01 ~ 12` and `[KaiDubs] JoJo's Bizarre Adventure: Golden Wind
(Part 5) - 02` were approved for S01E02, and the first was taken for
S01E02 and S01E03 twice in two minutes (23:15Z and 23:16Z, two postings on
amenzb), each a pack that displaced the live download of the right
episode; both failed as missing articles, so nothing was imported. Two
standing rules met. An anime episode is asked for by the series' id and
its number with no season, so an indexer that takes ids (amenzb,
animetosho, added that day) answers with that number of every season; and
a release from an indexer asked by id passes the title half unread
(`Identity.IDQueryIndexers`). Its number then counts in the season its
title names (`sceneIndex.sceneSeason`): one of TheXEM's names is that
season, and ANY other title was the series' own, the first season. Neither
title is a TheXEM name (it lists "JoJo no Kimyou na Bouken: Stone Ocean"
and "JoJo's Bizarre Adventure - Golden Wind"), so both were season 1's.
Now `sceneIndex.places`: on a series whose seasons have scene names, a
bare number is read only under a title that is one of those names or one
of the series' own (`Identity.Titles`, keyed with the year as the title
half keys them, and TheXEM's names for every season at once, which
`SceneReadings` now passes as `SceneSeasonName{Season: 0}`); under any
other it is left out of the coverage (`Coverage.Unplaced`), neither mapped
nor read literally, and `numberingRejection` answers UnknownItem naming the
title. Not placed in the later season either, my call: "Stone Ocean Part
2 - 01" is the season's episode 13 and "Golden Wind (Part 5) - 02" its
episode 2, and nothing tells a cour's count from a season's. Replayed over
the 3,842 JoJo titles in the release index: 1,661 carry a bare number,
1,501 are placed (203 in season 1, 143, 463, 515, 80, 97) and about 130
are not, every one a later season's under another spelling ("Stone Ocean
Part 3", "Stardust Crusaders Egypt Hen", "Golden Wind (Part 5)"); all of
those were season 1's before. Unchanged: a series with no scene season
names, an identity that carries no titles (the import agent's: a file is
read by its download's episodes, and files inside a rightly taken pack
carry titles of their own), SxxEyy and "Show S2 - 05" releases. Tests:
`TestABareNumberUnderATitleTheSeriesDoesNotKnowIsPlacedNowhere`,
`TestAnEpisodeRefusesAReleaseOfAnotherPartOfItsSeries`,
`TestABareNumberIsReadAsBeforeWithoutSeasonNames`.
**An indexer kept to anime is asked for anime alone (owner, 2026-11-27:
"ensure the amenzb and anime tosho indexers are only combined with the
other usenet indexers for anime series. otherwise, it will be a collosal
waste of resources, rate limits, etc").** A search went to every enabled
indexer whose advertised categories overlap the request's, and a parent
category survives when the indexer serves any child of it
(`queryCategories`): amenzb advertises the whole Movies and TV trees and
animetosho Movies (2020) and Anime (5070), so every film and every
standard series search on talos spent a query of each. `spec.categories`
never narrowed that: only the RSS poll reads it. `Indexer.spec.animeOnly`
(default false) now leaves the indexer out of a request that is not anime
(`selectCandidates`): not a candidate, with no outcome, so a search whose
other indexers were all paced or in backoff still reads as no attempt
(`allPaced`, `noIndexer`). A request that names the indexer
(`IndexerRefs`: an interactive Search of chosen indexers, the Torznab
facade) asks it whatever it is for; its RSS poll is unchanged, one query
an interval. Anime is `SearchRequest.Anime` or the older absolute-number
shape (`isAnimeRequest`): a Series of `seriesType: anime`, and, new with
this, a Movie whose `status.classification.anime` is set
(`snapshot` to `TargetIDs.Anime` to `BuildSearchRequest`), so an anime
film is still searched there and each indexer's `animeCategories` are
added to its query; `Target.Anime` stays a series'. Not set on nyaasi (my
call: the owner named the two usenet indexers, and nyaa carries live
action too). Tests: `TestAnAnimeOnlyIndexerIsAskedForAnimeAlone`,
`TestAnAnimeFilmIsSearchedAsAnime`.
**Raws, dubs alone and releases naming no quality are last resorts too
(owner, 2026-11-27: "Allow dubs-only (or vice versa - *with* the graft),
tentatively allow "unknown" quality releases - but we should find out the
quality after download to determine if we'll keep it (or from metadata
etc), allow raws").** About 190 missing anime episodes had nothing else.
Three different mechanisms:
- *A raw* is refused by its format's score alone, so the profile names
  `anime-raws` in `lastResortFormats` and no code changes.
- *A dub alone* (a wanted language without the original) was refused twice:
  by two -10000 formats, `dubs-only` (its title) and `language-not-original`
  (its languages), which the profile names as last resorts, and by
  `audioRejection`, which took a partial release only when it carried the
  anchor a graft aligns on. A grafting policy now takes it
  (`decision.dubAlone`), and the planner holds it to the last-resort rule
  whatever its formats (`decision.DubAlone`, `decider.lastResortFormat`),
  so one whose indexer names English and whose title names nothing is held
  too. A policy that does not graft refuses it as before, and so does an
  anime MAL-Dubs says has no dub, whose English is not wanted (`ForDub`).
  **Its graft runs the other way**: the file's missing language is the
  original, and the anchor is the dub it carries (`rollup.GraftAnchor`,
  read by the donor search, the donor's import and the graft planner, so
  the three name one track). Its donor is a release carrying that dub and
  the original, an H.264 10-bit dual-audio one included, since a donor is
  judged on its languages alone. A file carrying no wanted language has no
  anchor and no donor search. Not changed: such a file is `MissingAudio`,
  below the cutoff, and a complete release replaces it; a release of the
  original alone replaces it only while it is not transcoded
  (`upgradeRejection`'s `LacksLanguage`), since `TranscodedFinal` still
  holds a transcoded one.
- *A release naming no quality* is `Unknown`, which a profile takes by
  listing it in a tier: `{name: Unknown, lastResort: true, qualities:
  [Unknown]}`, last. The import then reads the file: after
  `AugmentFromMediaInfo`, `quality.ResolveUnknown` makes an unknown source
  HDTV at the probed resolution (SDTV below 720p), the parser's own rule
  for a title naming a resolution alone, and the profile judges that. A
  1080p file is kept, a 720p one is kept as the last-resort tier it is, an
  SD one is refused as the release's fault and blocklisted. Only the
  import of a download does this; the scanner and the renamer keep ruling
  R13 (an unknown source stays `Unknown`). A file whose probe gives no
  frame size stays `Unknown`, in the last-resort tier, never final.
  **The tier as first rolled (sha-6f8a8fb) held nothing**: a tier matches a
  video quality by source, resolution and modifier, the table's `Unknown`
  names no source and a parsed one names `unknown`, so Yozakura Quartet's
  batch was still "Unknown is not wanted" minutes after the profile took
  the tier. `Definition.holds` now takes an unknown source at any
  resolution. I had tested the import half through the planner's harness
  and the grab half not at all; its test builds the profile from its
  manifest (`TestAReleaseNamingNoQualityIsALastResortUnderAProfileThatListsUnknown`).

**A season is satisfied by as many packs as it takes (owner, 2026-11-27, of
How a Realist Hero Rebuilt the Kingdom 1x14-26: "we should download and
extract *both* packs to satisfy the season. Each pack will account for the
files it provides for things like downloading statuses etc. This should be a
rule when searching/selecting releases for a full season").** TVDB lists the
show as one season of 26 and its releases come as two parts of 13. Three
usenet packs named "S01" were grabbed in turn for 14-26, each held 1-13,
was held at import over the files those episodes already had, and went on
covering 14-26 for the 24 hours of its hold; EMBER's "(Season 1 | Part 02
[EP: 14-26])", the release that held them, read as the whole season too and
ranked fourth, under the usenet packs. Three rules, each in its own place:
- **a pack that states its episodes is a pack of those**
  (`release.stateEpisodes`, both series types): "[EP: 14-26]", "(Episodes
  01-13)", "Eps 1~12" beside one season marker make `Episodes` the range,
  `Partial` true and `FullSeason` false, so `decision.CoverageOf` names the
  pairs. Two parts overlap nowhere and one grab pass takes both, each entry
  for its own episodes; a part is still refused beside a pack of the whole
  season (`reasonOverlapsPass`, one release per episode). Only a worded
  range counts: "Part 02" alone, a year range or "S01-S02" change nothing;
- **an entry accounts for the files it holds** (`importplan`'s `provide`,
  `lifecycle.ImportDecision.Episodes`): the first inspection is the first to
  know which episodes a pack's files are, and from it `status.downloads[]
  .episodes` are the ones the entry was grabbed for and holds, or, when it
  holds none of them, the ones its files are. Only that first inspection is
  read (once an execute has answered, a later one lists what is left of the
  payload), and only when every file is attributed: a file nobody could
  attribute may be any episode the entry names, so such a pack keeps its
  episodes until a person says or its hold expires (iAHD's "S01-S02", whose
  second half is named S02E01-13, is that case and is not helped). A person's
  target, a donor and a set are left alone;
- **the episodes it did not hold are searched again at once**
  (`lifecycle.Plan.Freed`, the downloads stage's `followUps`,
  `remediation.GrantSearch`): each still wanted one is granted a live search
  in the BacklogSearch grant book for `remediation.FollowUpLapse` (3 h), and
  two or more make their Series hold the season's grant, so its automatic
  season search asks again (`SeasonFacts.BacklogDue`; within the hour's
  `AutomaticCooldown` after an automatic one, at once after a requested
  one). The held pack is "already a grab of the owner", and since the same
  day holds none of its episodes against another release
  (`docs/claude/gotchas.md`, "A download held at import holds nothing"), so
  the answer's
  next release is taken. The book is the leader's: a grant lost with it
  leaves the episodes to their own backoff.
Not built, my choices: nothing prefers a release that states its episodes
over one that only claims the season, so several mislabelled packs are
still tried one after another, a download each; and a pack is never taken
beside another for episodes both claim. Tests: `pkg/release`'s
`statedrange_test.go`, the coverage corpus in `pkg/decision`'s
`seasonsearch_test.go`, `grabplan`'s `parts_season_test.go`, `importplan`'s
`provide_test.go` (through the real inspect worker), `lifecycle`'s
`provide_test.go`, `followups_internal_test.go` and
`grantsearch_internal_test.go`. Not proven end to end: no engine ran.

**An anime wants English only when the MAL-Dubs list names it** (owner,
2026-11-03: English dubs and dual audio "*only* for series who's
status.externalIDs.mal exists within" github.com/MAL-Dubs/MAL-Dubs'
`dubInfo.json`; `pkg/dubs`). The manager's leader fetches the list once a
day by its ETag (`dubs.Refresher`) into the durable `clustarr-mal-dubs`
bucket, and the manager and every agent watch it into an index on their root
context (`dubs.WithIndex`, as `pkg/grouplang`'s). An anime -- a Series of
type `anime`, a Movie its classification calls anime -- is `Dubbed`,
`Incomplete` (the list's `incomplete`: a simuldub), or `NotDubbed` (no MAL
id, or one the list does not name); anything else, and every item before a
list was read, is `Ungoverned`. `decision.ForDub` makes the state the item's
audio policy wherever its profile is resolved (`itemread.ItemProfile`, the
Episode and Movie reconcilers, the downloads stage, the search worker's
snapshot, the RSS matcher), and the remediation loop's `dubs` source
(`dubSource`) re-plans at low priority the anime a list change moved -- every
one on the first list a process reads, then those whose MAL id changed
state -- since nothing else wakes an item when the list changes (rev 177
loaded the list and moved none of 864 not-dubbed episodes): NotDubbed drops English from the languages the
policy wants, so no dub, donor or dual-audio release is searched for or
ranked first; Incomplete moves it to `quality.Profile.AudioOptional`, so a
file without it meets the cutoff and a release without it is not refused,
while a release with it still ranks first (`LanguagesComplete`) and replaces
a file lacking it (`decision.AudioUpgradeable`), and `status.audio` keeps it
missing, so the donor search looks for it on the wanted backoff (weekly
from the sixth try; IndexOnly after the first). An English original is
still wanted through `original`, and the K-dramas' dual-audio profile, whose
series carry no MAL id, is untouched. On talos then: 383 dubbed, 2
incomplete, 97 not dubbed and 26 without a MAL id of the 508 anime series;
27 of 28 anime films have one.
**A dubbed anime's poster says so** (owner, 2026-11-17: "a simple overlay
for all dubbed series denoting that the anime is dubbed"): an anime the list
names `Dubbed` -- a Series or a Movie, the same state the audio policy wants
English for -- carries the dub mark, a box reading `DUB` in the score's face
(`overlay.DubBadge`; Plex's episode-count box is itself a box of text), drawn
after the rating badges of the OverlayProfile that selects it and standing
alone when no badge has a rating (`overlayplan.Plan`), which is how nearly
every anime carries it: talos' one profile draws Metacritic, and no anime
there has a Metacritic score, so none had an overlay before. It is no
profile field and no `RatingSource`: a profile says which items carry an
overlay and where, and an item no profile selects carries no mark.
`Incomplete` is not marked (its English is optional, so its files may have
none), and the mark is the list's word, not a probe of the files. It is an
input of the render (`overlayplan.InputsDigest`, a `dub=` line only when
drawn, so no unmarked poster's digest moved and none was re-rendered), and a
list change re-plans the item through the `dubs` source as it does the audio
policy. **An anime's overlay is not judged before the process has read the
list** (`dubs.Index.Unread`, `overlayplan.Item.DubUnread`): read then, the
anime is `Ungoverned`, which plans as not dubbed, and a manager or agent
that started ahead of the bucket would have every marked poster removed and
drawn again -- a poster change Plex refreshes for. The overlay stage keeps
status.overlay as the object says and publishes nothing, the OverlayProfile
controller skips the item, and the renderer retries the task
(`ErrDubUnread`, 30 s); the first list read wakes every anime.
**An anime's score is MyAnimeList's, not Metacritic's** (owner, 2026-11-25:
"pivot from metascores for anime overlays to mal scores"). The score is
rating source `myanimelist`, from the response MDBList already gives
(`pkg/metadata/clients/mdblist`: out of 10 to one decimal for an anime, null
for anything else; 86 read 8.3 with 533,936 votes and no Metacritic), so no
provider and no request was added; it draws as the other 0-10 scores do,
"8.3", under Kometa's MAL mark. A profile takes it for anime alone through
`OverlayProfile.spec.anime` (`only`, `exclude`, unset for both;
`overlayplan.Selects`, by `itemread.Anime`: a Series by its type, a Movie by
its classification), because nothing on a Series or Movie says anime to a
label selector: one profile `anime: only` drawing `myanimelist`, the other
`anime: exclude` drawing `metacritic`
(`config/samples/catalog_v1alpha1_overlayprofile_anime.yaml`). An anime film
with both scores, as 31 of talos' 34 had, shows MyAnimeList's. The selection
is no render field and moves no profile hash. A Movie's and a Series'
`status.metadata.ratings` went from seven entries to eight with it: the list
is cut by source name, so at seven an anime film with every score would have
lost trakt. The CRDs go on before the images, as ever: an eighth rating is
refused by the old schema.
**A series is rated from TheTVDB and TMDB together, and by translation when
no rating it can show was published** (owner, 2026-11-27: "Why do many anime
series not have a content rating? Can we retrieve this from tmdb? e.g.
Maria the Virgin Witch", then "Build it and also translate foreign only
ratings like MA 15+ as TV-MA"). A series' ratings were TheTVDB's alone and
its rating the region's, else the origin country's, else the US one: 210 of
752 series on talos had none, 168 of them anime (TheTVDB lists Germany's
16+ alone for Maria). Now `tmdb.SeriesExtras` asks for `content_ratings` in
the request the tagline, keywords and images already come in, the gateway
adds those countries to the series' list, TheTVDB's kept where both have
one (`metadata.MergeCertifications`, `enrich.withExtraCertifications`), and
the rating is chosen again in the same order with one more step
(`metadata.PickSeriesCertification`): another country's rating read on the
US television scale (`TranslateCertification`, table `tvTranslations`:
Australia, New Zealand, the UK, Canada, Brazil, South Korea, Singapore,
Germany, Austria, the first that has a rating it knows). A translated
rating is stored as `certification` with `certificationCountry` "US" and
**no US entry in `certifications`**, which stays the published list: that
is how a reader tells it, and the Plex provider shows it unprefixed while
a client in a country with a published rating still gets that one.
The table is each rating's own meaning (G and PG keep their word, an age is
its age), and data only where a country's 15 or 16 could be TV-14 or TV-MA:
South Korea's 15 is TV-14 (198 series against 64), Australia's MA 15+
TV-MA (170 against 33). One entry is the owner's ruling against its word
("Australia's PG -- map to TV-14", 2026-11-27: the series carrying it are
TV-14 in the US 42 times against 25 TV-PG). Measured on the 687 series with
a US rating and a rating the table reads: the same rating for 82 in 100, a
neighbouring one for 99 in 100. Taiwan is left out (its 6+ and 0+ sit on TV-14 series). Of
the 210, TMDB's US rating answers 158, a published origin-country rating
5, a translation 45 (41 through Australia: 34 TV-14, 10 TV-MA, 1 TV-Y) and
2 have no rating anywhere; 9 series rated from their own
country (eight Korean, one German: "kr/15" in Plex) take TMDB's US rating. A film is never translated: its
ratings are cinema scales (`PickCertification`). It is Series'
`SchemaVersion` 10, and **each kind has had a version of its own since**
(owner, 2026-11-27: "Can we split this for each type?" -- one number for
all eight kinds meant this refreshed the roughly 6,900 Albums too):
`metadata.SchemaVersion(kind)`, every other kind at the 9 they shared, the
L2 cache key and a refresh's inputs carrying the kind's. Raise the one
kind that learned the field. The region and origin the gateway chooses by are the TMDB
provider's and the tv record's; a TMDB MetadataProvider with another
`spec.region` than TheTVDB's would choose by its own.
**Anime is becoming a library of its own, by root folder** (owner,
2026-11-25; design of record
`docs/superpowers/specs/2026-11-25-anime-library-design.md`, its §10 says
what is built). The rule: an anime root is a series RootFolder whose
`defaults.seriesType` is `anime` (`RootFolderSpec.AnimeRoot`), and a Series
is anime when it is stored under one; anime films stay in Movies. Built so
far (step 1, not deployed): `defaults.anime.rootFolderRef` on a series root
moves a newly classified anime to the anime root in the classification's one
spec patch, before the episode fan-out, so nothing is searched or imported
under the TV root first (`series.AnimeRoute`); a Series under an anime root
is recorded anime with no detection (`series.Classify`), which is what keeps
`status.classification` derivable between the classification's two writes;
an anime whose destination is missing or is no anime root is held
(Ready=False `AnimeRootFolderNotFound`, no Episodes) rather than classified
without the move. **A list places an item once and never moves it**
(`importlist.applySeries`, `applyMovie` send the root folder the item has):
until this, every sync forced the list's `defaults.rootFolderRef` onto
everything it had added, so re-pointing a list would have re-rooted all of
it with nothing moving the files. **The ui has an Anime tab** (step 3 in
part, not deployed): `projection.TabAnime` after TV; a Series is carded on
it when its root folder is an anime root, whatever its series type
(`buildLibraryItems` with `AnimeRoots`), so until the existing anime are
moved they show on TV; `RootFolderOnTab` puts every RootFolder on exactly
one tab (a series folder on TV or Anime), which is what Rescan and Add New
read; Add New on TV offers `standard` and `daily`, on Anime no type, and the
handler holds a posted type to the folder. The projection lists and watches
RootFolders for it (one more List a round).
**A file's history follows it across a rename or a move** (owner,
2026-11-26: "Carry the history across a path-only move"; the anime library
design's §8a and §10). The probe hash is `sha1(path|size|mtime)`, so a
change of path alone moves it, and until this every rename read as new
bytes to the stages keyed by it: subtitles reset every language's attempts
and searched again, markers were fetched and the segments analysed again,
a Failed or Skipped transcode verdict was made again. Now
`status.formerProbeHashes` (four at most) keeps the hashes the same bytes
had; the probe planner appends to it at a path-only change
(`mediafile.PlanProbe`) and clears it when the bytes change; and the file
loop, right after the probe planner, re-points every block at rest to the
new hash (`MediaFileStatus.CarryBytes`, in `v.Prev` and the draft) so the
later planners of that same pass see their block as current and one status
write stores hash and blocks together -- no stored status ever names the
new hash beside a block under the old. A block with work in flight is left
to its stage. **A planner compares its block with the draft's probe hash,
never the stored one**: one that read `v.Prev.ProbeHash` would see the
carried block as changed. The segments record and the fingerprint cache are
keyed by hash outside the status, so the markers planner
(`markers.Adapter.input`), the analyze task (`AnalyzeFile.formerProbeHashes`)
and the worker (`worker.record`, `worker.window`) take a former hash for the
file's own. The mediafiles CRD goes on before the manager that writes the
field.
**A re-rooted series' files follow it, one at a time, through the rename
actuator** (anime library design §3 and §10; not deployed). Not a folder
rename by an agent, which the design first described: the file loop's
rename actuator already moves a file and records its path in one guarded
step, so `rename.Actuator.relocation` adds a second kind of move ahead of
its rename gate -- an episode's file under another series root folder than
its Series', to the same place under the Series' new folder, name kept --
and `specwrite.RelocateFile` shares `RenameFile`'s move-and-record. No root
folder's rename switch decides it; it waits for the file to be Ready and
Probed, for no transcode or graft in flight, and for no LibraryScan over
the folder it leaves or the one it goes to; a target that exists is never
replaced. The Series reconciler still renders `status.path` under the
current root at once, so new imports land in the new folder while the old
files drain; a scan of the old root refuses them (`other_root_folder`).
The Series is read only for a file whose path and proposed name are not
under one root folder, so a library at rest pays the cached RootFolder list.
**Move is how a series changes library** (not deployed): a bulk action on
TV and Anime (`Server.moveSeries`, `moveTargets`, the bulk bar's Move
dialog) that patches `rootFolderRef`, the series type the folder makes it
and the folder's default profile in one `EditItem`, after which the files
follow by the relocation above. The Edit dialog no longer offers `anime`
(`views.seriesTypeChoices`): none on Anime, `standard` and `daily` on TV,
and an anime not moved yet keeps its type as a third choice; the handler
drops a type posted for a series on Anime and refuses `anime` elsewhere.
Still not built: the Plex library.
An Episode carries two conditions, Ready and DeadLettered (owner,
2026-11-03, cutting the manager's memory): the Aired, HasFile, CutoffMet and
WrongLanguage conditions every episode carried restated `status.phase`,
`hasFile` and `cutoffMet`, and their five structs per episode were 26 MB of
the manager's cache for 27,558 episodes. What their readers needed is now
`status.cutoffReason` (Pending, Transcoded, ProfileUnresolved, WrongLanguage,
MissingAudio, BitrateOutOfRange, UndecodableVideo, CutoffMet, CutoffUnmet;
the season search's `replacesAsPack` reads it) and `status.wrongLanguage`;
the Episode reconciler drops the retired four from an episode still carrying
them on its first pass (`retiredEpisodeConditions`), since an apply that
copied them from the cache would keep them for good. Movies keep theirs
(1,050 objects). The tuner keeps no guide in memory between renders (same
day): a render drops the parsed programmes once the guides are built and
reads them back from the guide cache object when needed, and a device serves
`xmltv.xml` from the store (`GuideObject`, or `GuideBlockObject` for a block
that does not hold the whole lineup), its ETag answered from the stored hash
without a read.
anime-web-1080p ranks Bluray-1080p, then WEB 1080p, then Remux-1080p,
below the cutoff, so an encode replaces a remux, which is never transcoded
(`demotedTiers` exempts that tier from the best-first guard). A bare scene WEB is a WEB-DL
(`release.sourceRegex`, 2026-10-26: `1080p.WEB.h264-GROUP`, and the
anime `[WEB]`, `(WEB 1080p`, `(BD 1080p` and `BD1080p` fallbacks); the
first port read every one as quality Unknown, which every profile
rejects, 20 of A Model Family's 26 episode results among them. A title
naming a resolution and no source is HDTV at that resolution, SDTV below
720p (*arr's last fallback, 2026-11-02): fansubs name only the resolution
("[SubsPlease] ... (1080p)", "[Cleo]...Dual.Audio.10bit.1080p.x265"), and
Somali and the Forest Spirit's dual-audio Cleo episodes read Unknown. A title
naming neither stays Unknown: nzbgeek's and nzb-life's APIs report a
release's audio and subtitle languages from its MediaInfo but no video
(`t=details&extended=1`: no `video`, `resolution` or `framerate`), and the
details page carrying it needs a web login. A file
named for its episode alone parses, as Sonarr's "episodes without a title"
do (`release.titlelessEpisodeRegex`, 2026-10-27): "S01E01 - Title.mkv",
"1x05", leading bracket tags passed over. It parses with no title, so the
import attributes it by its numbering, and when its name names no source it
takes the release title's quality, revision, group and languages
(`fileimport.fillFromRelease`, Sonarr's aggregation). A download's one
video file whose own name attributes it to no episode of the series takes
the release title's numbering when that names one (`plan.sceneParsed`,
`fileimport.takeNumbering`), and a person's named episode takes such a lone
file whatever its name says; a pack's numbered files keep their own
verdicts. A resolution is never an episode number (`release.notResolution`):
GUACAMOLE's "gua-drifters.2016.e08-1080p.mkv" read as absolute episode
1080 (talos, 2026-11-02), and all eleven files were held for a person. The usenet engine
names a file whose subject quotes an empty name (`- "" yEnc`) by the
file-name-shaped token in it, as SABnzbd's name_extractor does
(`usenet.fileName`), never by the subject's wrapper. A Sign of Affection's
EMBER pack had all twelve files held as unparseable until then. A movie's
edition (MediaFile `spec.edition`, which cluster-plex's projection writes
as the Plex edition since 2026-10-27) is read after its title, never from
it: "Uncut Gems" had been frozen as the Uncut edition. The parser
reads a release's audio markers past Sonarr (2026-10-19,
`release.namedLanguages`): a dual-audio title -- "Dual Audio"/"Dual-Audio",
`[DUAL]`, or a bare DUAL after the resolution or right after the episode or
year -- is English beside what it names, or beside the item's original
language when it names nothing else (`ParsedRelease.DualAudio`,
`LanguagesFor`); a bare DUBBED is English; a JA+EN-style code pair names
both. Every reader takes that one reading -- the decision, the Search
results the ui lists, import's frozen `spec.languages` -- under every
profile; until then only the decision knew, under an anime score set, so a
dual-audio release showed Japanese alone. Outside anime, DUAL means the
original language plus the group's own language (2026-10-20: PD's "DUAL" NF
WEB-DL of Akira carries Portuguese, as PD's file in the library did). So a
DUAL title that names nothing else reads as the original plus the group's
language (`ParsedRelease.LanguagesWith`). That language comes from
`pkg/grouplang`'s index, learned from imports, or else
`release.builtinGroupLanguages`, seeded from the library's evidence. The
manager's downloads stage records every inspected file's pre-transcode
audio against its release group (`grouplang.Observe`), refused imports
included, in the durable `clustarr-release-groups` bucket. Only a file with
exactly one language beside English and its original votes, and a group's
verdict needs 2 votes, two thirds of the votes and a third of its files.
Each binary puts the index on its root context (`release.WithGroupLanguages`),
so every reader resolves through `release.GroupLanguagesFrom(ctx)`. The
parser also reads Sonarr's original-language scene tags
(`ParsedRelease.NamesOriginal`, resolved by `LanguagesFor`): German beside
DL (never WEB-DL's) or ML, and French (VF, VFF, VFI, VFQ, VF2, TRUEFRENCH)
beside VO or MULTi. It reads explicit runs of three-letter codes in title
order (`ENG.ITA`, `JPN.ENG`); a code alone is no language. Where the
indexer reports a release's audio languages from its MediaInfo, they beat
all of these: nzbgeek sends one `language` attribute per track, and
nzb-life sends `audio`/`language` lists mixing codes and names.
`rss.ProjectRelease` stores them as `ReleaseInfo.IndexerLanguages`
(`catalogue.ResolveLanguageName`), the grab entry keeps them
(`DownloadRelease.IndexerLanguages`), and `decision.indexerLanguages` makes
them the release's languages at search and at the grab check. Example:
hallowed's untagged Akira Blu-ray is English and Japanese. One exception
(owner, 2026-10-21): a title that says dual audio keeps the title parser's
reading when the indexer names fewer than two languages. nzb-life names only
Japanese for many dual-audio TV posts (Kitsune's DUAL Monster, 86 and BLUE
LOCK), and such a release is Japanese and English for an episode, a season
pack and a film alike. NFOs are not
fetched, since nzbgeek ignores `t=getnfo`. Items report `status.audio` (wanted, present, missing,
graft); a missing dub never blocks the video. Grafting (phase 4): the
search planner queues a donor search (`SearchTask.Purpose: audioDonor`) for
a monitored item whose graft reads `searching` or `failed`, on its own
backoff (`status.donorSearchAttempts`), at most 20 first-time live ones per
namespace per sweep (`searchplan.DonorBudget`); a donor is judged on its
languages, never its quality, and is grabbed as a grab entry with
`purpose: audioDonor` (a donor and a video grab of one item coexist, and a
donor moves neither `activeDownloadRef` nor the phase). The import agent's
execute task places it under `<RootFolder>/.clustarr/donors/<item-uid>/` (no
walk enters `.clustarr`) and reduces it to its `.mka` at once
(`pkg/transcode/donoraudio`), and the item records it (`status.audio.donor`,
derived by the item key from the entry's execute record). The remediation
loop's graft planner (`app/transcode/graftplan`) runs one graft Job per file
-- `transcode --graft-task` on the cpu pool's pod template, owned by its
MediaFile, at most `--graft-concurrency` (2) ledger slots, never beside an
open transcode of the file, answering in `clustarr-grafts` -- which aligns
the anchors (`pkg/audioalign`), muxes the dub in beside every copied stream
(`engine.Options.Graft`), verifies the muxed track and swaps it in, tagged
`CLUSTARR_GRAFT`. catalog re-probes it without making a transcode:
`spec.original` stays, `status.graftTag` is recorded, and the size, mtime and
path are catalog's from then on. A failed graft rejects that donor for the
item (`status.audio.rejectedReleases` on the item). A graft rides along with
its file's transcode when one is due: the transcode dispatch carries the
file's graft (`task.Task.Graft`, recorded as `status.transcode.joinedGraft`),
the pool worker aligns before it encodes and muxes the dub in the same pass
(`worker.GraftEngine`), and a graft waits up to 6 h for such a transcode
(`graftplan.JoinWait`) before it grafts alone; only a standalone graft
(`status.graft` Running) holds a transcode back. A multi-episode file is
never grafted (`MultiItemFile` on the item).
The movies provider has Plex's collection feature (2026-10-06; type 18,
Feature `collection` at `/library/collections`, movie libraries only): a
collection is a TMDB collection (`status.metadata.collection`), its items
the library's movies in it, answered at `/library/collections/<key>` and its
`/children` (`ui/plex/collection.go`), by Plex id or `tmdb-collection-<id>`,
and matched as type 18 by GUID or name. The gateway learns the collection's
Plex id from the movie's own Plex metadata (Plex cannot look a collection up
by TMDB id) into `collection.plexID`, and its summary, poster and background
from TMDB into the movie's extended document. Both providers declare `match`,
which Plex's provider docs require.

**Why these titles** (2026-12-29): a recommended collection's editor, and the
editor of each row the keeper made beside it (a `clustarr-rec-` label), links to
`GET /library/collections/{namespace}/{name}/why`, a read-only page over
`RecommendService.Why` (`proto/clustarr/v1/recommend.proto`, served from
`pkg/data/dataserver/recommend.go`, built by `pkg/recommend/why`). A row
resolves to the Top picks it belongs to (its `clustarr.io/recommend-family`
label); a declaration that says everyone gives each person's collection a
section. Per person, by name and never by account: each row in Plex's order
(Top picks, then `status.recommended.rows`) with each pick's title, reason, a
muted basis line ("Because: Heat (rated 9) · pool: neo-noir · note: ..."; a
pool id is its name or its two heaviest titles, a note id its text, a title id
the title with the taste ledger's phrase), Something different's shares and
differs, "on the row since" and "first seen in" (read from the journal's
`+id via source`, so an older pick has none), then Notes, the last 10 turns and
the wants at 8.0 or more (first 10). Nothing here is a custom resource: the
manager fills `dataserver.Recommend` from its bus after `dataservice.Register`.
Test fixture: `datatest.RecommendedWorld`.

**Plex collections are resources** (owner, 2026-11-10: "Custom Resource the
clustarr UI can edit", then "also include normal collections, the ability to
customize the image, the ability to change its settings";
`docs/superpowers/specs/2026-11-10-plex-collections-design.md`). A
`PlexCollection` (catalog.clustarr.io) is smart -- `spec.filter`, Plex's own
filter keys (`show.genre`, `episode.audioLanguage`) with word operators and
tag values by name, one level of groups, which cluster-plex compiles to Plex
Web's encoding -- or normal -- `spec.members.items`, clustarr Movies or Series
by name, found in Plex by the GUID cluster-plex's projection gives them -- or
a TMDB collection's (owner, 2026-11-17; the design's amendment) --
`spec.tmdbCollection.id`, a normal collection in Plex whose members are the
library's Movies TMDB lists in it, which cluster-plex asks clustarr's own Plex
provider for (`/plex/movies/library/collections/tmdb-collection-<id>` and its
children) and whose title, summary, poster and background left out are TMDB's
-- exactly one of the three, and the choice, `library` and `itemType` never
change. **A smart collection never hides its items** (2026-11-17, the same on
a stock server): Plex hides an item by a flag on its row
(`metadata_items.absolute_index`) recomputed from the members it stores
(`taggings`), and a smart collection stores none, so a collection whose items
should hide behind it ("Hide items in this collection", or the library's
setting) is a normal or a TMDB one. Its
presentation is optional: `summary`, `sortTitle`, `poster`/`background` URLs
(https on a public host, or under the UI's own `/art/`), `settings.mode` and
`settings.order`, and `visibility` (library Recommended, Home, friends' Home).
Every field left out keeps what Plex has, so adopting an existing collection
by title changes only what the spec states; a collection Plex made from
metadata (GUID not `collection://`) is never adopted. cluster-plex
reconciles them on its lease holder and writes their status and finalizer
(below); the UI's Collections page (Library sub-menu) edits their spec.

**A library's hubs are a resource too** (owner, 2026-11-16: "Add a mechanism
for managing \"Hubs\" within the libraries - including collections, sorting,
and everything available from the provided Plex Web UI image", Plex Web's
"Manage Recommendations"; `docs/superpowers/specs/2026-11-16-plex-hub-layouts-design.md`).
A `PlexHubLayout` (catalog.clustarr.io, `phub`, one per Plex library,
`spec.library` its title, immutable) lists the library's hubs in the order
wanted: each `spec.hubs` entry (100 at most) is exactly one of `identifier`
(a built-in hub: `movie.recentlyreleased`), `collection` (a PlexCollection
of the namespace) and `collectionTitle` (a Plex collection no resource
manages), with `libraryRecommended`, `home` and `friendsHome` always
stated. The listed hubs come first in that order; a hub not listed keeps
Plex's relative order after them, and its visibility; a listed collection
without a hub gets one, and takes its visibility from the layout, not from
PlexCollection `spec.visibility`. The annotation
`catalog.clustarr.io/hubs-reset` (an RFC 3339 time, a nonce;
`catalogv1alpha1.AnnotationPlexHubsReset`) asks for Plex's Reset
Customization once, recorded in `status.resetHandled`. cluster-plex applies
it and is the only writer of its status (`status.hubs`: Plex's whole list in
Plex's order, 200 at most; condition `Ready`); it has no finalizer, and
clustarr's manager never touches it. The UI's **Hubs** page (`/library/hubs`,
Library sub-menu; `ui/hubs.go`, `ui/views/hubs.templ`) is a section a
library, each row a hub with three switches, up and down and, for a listed
entry, a remove, with "Add collection" and "Reset customization" (an alert
dialog) above; the Collections list carries the same three switches per
collection, which write the library's layout. Every write is
`ui/actions/plexhublayout.go`: `HubRows` is the order shown (the spec's
entries, then the hubs Plex reports that it does not list), and `EditHubs`
first materialises a hub the spec does not list, with every row ahead of
it and Plex's flags, so an edit never reorders the rest or drops their
visibility; `EditPlexHubLayout` reads the layout through the apiserver and
patches `spec.hubs` under the generation it read, creating the layout
(`PlexHubLayoutName`) at a library's first write, and the reset sets the
annotation and clears `spec.hubs` in one merge patch. An edit's answer
draws the rows from the layout the write returned, never from the cache.
The chart's Plex libraries are `Movies` and `TV Shows` since then, with
`formerNames` the old `Clustarr Movies` and `Clustarr TV`, which needs a
cluster-plex chart that reads the key. Built 2026-11-16, not deployed, not
seen in a browser, and not yet run against cluster-plex's half.

**A library's recommended collections are one hub** (owner, 2026-12-29:
"Can we manage the position on home for *all* recommended and apply to each
collection instead of adding entries for each generated recommended
collection?", then "The result should be a combined \"Hub\" for each
library i.e \"Recommended Movies\", \"Recommended Shows\", etc"; the
hub-layouts design's §6, cluster-plex's §8). A `spec.hubs` entry may be
`recommended: true` instead of a name: it stands for every recommender
collection of the library (each person's own, then its rows), gives a
place only (its three booleans are false; each collection keeps its own
`spec.visibility`) and is listed once. cluster-plex marks every
recommender's hub `status.hubs[].recommended`, and `actions.HubRows` folds
those into one row, key `group:recommended`, at the entry or, unlisted,
where the first stands in Plex. On the Hubs page the row is titled from
the library's declaration for everyone ("Recommended Shows for {name}"
reads "Recommended Shows"; else "Recommended <library>",
`Server.recommendedHubTitle`), has one cell in place of three switches and
a "Show rows" sheet (`hubGroupSheet`) of the collections behind it. Move,
remove and add are one entry's; `HubSetFlag` on it is refused; a switch on
one of its collections from the Collections page gives that collection an
entry of its own, which takes it out of the group. Never offer a
recommender's collection in "Add collection": they come and go with every
turn. Tests in `ui/actions/plexhublayout_test.go`, `ui/hubs_test.go` and
`pkg/crdcheck/plexhublayout_cel_test.go` (each falsified); seen in
headless Chromium on the preview rig, 2026-12-30.

**The recommender's collections are one entry on the Collections page, and a
person has a profile (2026-12-30, owner: "Recommended collections should appear
like they do in Hubs - like Recommended Anime etc. - representing every user's
personal recommended collection"; personal collections design §4.6 and §8).**
Built and seen in a browser against a made-up library at desktop and phone
width (`ui/collections.go`, `ui/collections_form.go`, `ui/users.go`). Rules a
later change keeps:
- **One entry a library.** A library's recommender collections (a declaration,
  the collections a declaration's state names, and any carrying a person's row
  label: `isRecommenderCollection`) are folded out of the list into one entry
  (`recommendedGroup`) titled by `Server.recommendedHubTitle`, the function the
  Hubs page titles its hub with; never a second title function. It opens to
  each declaration, who it is for, the people it is for and each person's
  collection with its rows. A collection no declaration's state names stays in
  the entry (`Others`), so nothing disappears. A library with none has no entry.
  A declaration whose title has no `{name}` is titled by the title itself.
- **A person's line is a count.** `personStatus`: "Waiting: n of 3 titles of
  evidence", "Listed: n titles", "Listed, too few titles that suit them" (under
  `recommend.MinRowPicks`). It never carries a title they watched, a watchlist
  title or a profile value. Guard: `TestWhatThePageSaysOfAPerson`.
- **The editor's masks** (`collections_form.go`): `topics` is the form's on
  every kind but recommended (a recommended collection is refused topics by
  the CRD, so naming them there only clears what cannot be);
  `recommended.smart` is named whole (the switch and its unwatched); a normal
  collection's `members` is named whole, so `members.smart` is written with
  it and never erased; `recommended.everyone` is carried by the form so a
  redraw knows whom the declaration is for and is never written (the update's
  mask leaves it). A declaration for everyone says so in place of the box of
  users, and offers "drop {name}" (`drop-name`, `dropName`) once it is smart.
  `pkg/plexfilter.Validate` takes a sort on a collection of members written
  as smart and refuses a sort on any other that is not a filter.
- **A Smart switch just turned on starts shuffled** (`smartJustOn`, only on
  the `refresh` redraw whose `focus` is `recommended.smart` or
  `members.smart`, and only when no sort is chosen): `random`, and on a
  recommended declaration `unwatched` too. Both stay the form's to change; a
  later redraw never resets them.
- **The profile** is the user editor's whole `profile` field (a save that
  sends none clears it, `userEditorFields`); the owner's is PlexSharing
  `spec.ownerProfile`, saved alone by `Actions.UpdatePlexOwnerProfile` with the
  mask `owner_profile` at `/plex/users/owner/profile`, never with the rest of
  the sharing. The page says that sex, region and politics are context the
  model reads and hide nothing, and that avoids hide collections of a topic
  and keep its titles out.
- **A refusal names a field and its limit, never what was typed**
  (`profileFromForm`: "notes is at most 1000 characters"). A profile is in no
  log line, address or refusal: `TestAProfileIsInNoLogLineNoAddressAndNoRefusal`.
- **The ui is dark only.**
- Other guards: `TestTheCollectionsPageFoldsTheRecommenderIntoOneEntryTitledAsTheHubs`,
  `TestARecommenderCollectionNoStateNamesStaysInItsEntry`,
  `TestTurningSmartOnStartsShuffledAndUnwatched`,
  `TestSavingARecommendedDeclarationWritesItsSmartAndLeavesTheManagers`,
  `TestUpdatePlexOwnerProfileWritesTheProfileAlone`,
  `TestTheUserEditorRoundTripsAndEditsTheProfile`.

**A stale layout can be deleted, and none is made under a former title**
(owner, 2026-12-03: "Why does it keep coming back?", then "I want it").
PlexHubLayout `clustarr-movies` (library "Clustarr Movies") was made by a
switch on 2026-11-17 07:44Z, when Plex briefly held a library under its old
title (rev 259); cluster-plex resolves the old title to Movies through
`formerNames`, so it sat in Conflict with `movies` and showed as a section
"Plex does not hold this layout yet". The page offered no delete (edit and
reset only; a reset even makes a missing layout), so the clean-ups from the
page (11-27: a remove, two switches) only edited it; it was deleted with
kubectl on 2026-12-03. Now: (1) a layout whose Ready reason is `Conflict`
or `LibraryNotFound` -- it changes nothing in Plex, `actions.LayoutInert`
-- carries a Delete Layout button in its alert, through the layout's
confirm (`POST /library/hubs/{ns}/{name}/delete`, redrawn with
`page-changed`); `actions.DeletePlexHubLayout` refuses any other layout and
logs "ui action: hub layout deleted". (2) The ui knows the former titles:
the chart renders `cluster-plex.plex.libraries[].formerNames`, the list
cluster-plex reads, as `--plex-former-library=<former>=<title>`
(`actions.WithFormerLibraries`, `LibraryTitle`, matched without case). A
collection naming a former title is grouped, offered and switched under the
library it became (`Server.libraryTitle`), so the Hubs page shows no
section for the old title, and `EditPlexHubLayout`/`ResetPlexHubLayout`
refuse a former title before any layout is made. Tests:
TestOnlyALayoutThatChangesNothingInPlexIsDeleted,
TestAFormerLibraryTitleIsNeverLaidOut, TestAnInertLayoutOffersItsDelete,
TestACollectionUnderAFormerTitleIsItsLibrarys, TestPlexFormerLibrariesParse,
TestTheFormerLibraryTitlesReachTheUI (each falsified). Checked in headless
Chromium over fixtures: the button on the conflicting section only, the
confirm, the section gone after it, the collection's switch posting
`movies`, 400 px with no overflow, no script errors.


**The 2026-11-17 polish** (owner: "polish Clustarr's UI as much as possible
... a fully polished, production ready, UI design system"; fifteen review
areas at phone, Galaxy Note, tablet and desktop widths, then the fixes;
commits `ui: ...` of 2026-11-17 on main). What it left as rules:

- **Tokens and glass.** One `:root, .dark` token block in
  `ui/assets/css/input.css`; `<html class="dark">`, so `dark:` utilities apply.
  Three glass levels: resting (cards, panels), bars (`.glass-bar`, and
  `.glass-pill` for a button group), floating (dialogs, menus, toasts). An
  unlayered `box-shadow` replaces a component's `ring-*`/`shadow-*`, so each
  rule states its whole stack. Every dialog is bounded by the theme's guard
  (`max-height: calc(100dvh - 2rem)`, scrolls); never add a per-dialog one.
- **Widths follow the container, not the viewport.** Page content keys on
  `@container/hero`, `/table`, `/bar`, `/modal`: the sidebar (a sheet below
  768px, an icon rail to 1023px, expanded from 1024px, remembered in the
  `sidebar_state` and `nav_closed` cookies) changes the room a page has.
- **One feedback path.** Every write answers through `finish` in
  `ui/respond.go`: an htmx request is always 200, a refusal a toast in
  `#action-status`, a success a toast or a redraw (`HX-Trigger:
  page-changed`); a plain post that fails gets a styled page in the shell
  (`views.ErrorPage`), never Go's bare text. Forms post with `hx-post` into
  `#action-status`. Responses are gzipped (`ui/compress.go`).
- **A question goes through the layout's confirm**: `confirmAttrs(title,
  text, action)` on the asking element (`hx-confirm` plus
  `data-confirm-title`/`-action`/`-variant`). Never a dialog inside a polled
  or streamed region: the next frame tears it down.
- **Polled and streamed regions morph** (`hx-swap-oob="morph"`,
  `morph:outerHTML`, `morph:innerHTML`), so focus, hover and motion survive,
  and poll with `pollTrigger` (paused while the tab is hidden). **A filter
  form never redraws itself**: it targets its results (`#guide-body`,
  `#playlist-results`, `#channels-table`); a swap that replaces the search
  box throws away what was typed while the request was out.
- **Inner tables select** (seasons' episodes, an artist's albums and
  tracks, an author's books, a comic's issues): `selectHead`/`selectCell`
  marks, `ui/assets/js/rowselect.js`, the gold-rimmed `selectionBar` across the
  top, `POST .../rows/bulk` (`ui/rows_bulk.go`). Live TV's channels use the
  same head mark over their own bulk form (`ui/assets/js/livetv.js`).
- **Settings add and edit in a dialog**: an opener carries
  `views.ModalOpen`; `#modal` in the shell, `ui/assets/js/modal.js` (the hash
  `#modal=<url>`, a guarded close), `ui/modal.go`; a plain GET of a form URL
  redirects to its page with the hash.
- **An item's page is the Plex apps'** (owner's iPad and Plex Web
  screenshots): the fanart sharp across the top right fading into the
  blurred page, the title logo (a tablet, and over the banner on a phone)
  or the title in type beside the poster (from 1024px of hero), the meta
  line, a marks row (the monitor bookmark and the provider logos, all 20px
  tall), the actions as icon-only frosted circles with their word as a
  tooltip, the overview, then the facts as a two-column list.
- **The library** is Plex's grid: a card is the art alone with its status
  stripe, its title and a line under it on the page; the toolbar is two
  shadcn-templ button groups, the docs' pill (`[--radius:9999rem]`), ghost
  buttons with a `buttongroup.Separator` between each pair -- actions left,
  view menus right; under it the filter's Edit/Save/Clear group, the count
  as a bare number, then the chips; selecting swaps the toolbar for the
  gold-rimmed selection bar of the same height; the A-Z strip is 44px, the
  thumb at its left and the letters in its right 24px.

Still open from that review (majors, none blocking): the Settings list as
click-to-open rows with a switch, read-only built-in profiles with Copy,
and Save disabled on an untouched form; the collection editor, Add New and
manual assign as dialogs; the guide's own scroller and "jump to now"; the
dashboard's charts replaying their entrance at every poll and its empty
states (Activity's rows became one component with toned badges on
2026-11-27); the Files
tables' narrow layouts; the nine hero copies folded into one component.

**The ui counts its requests, and its autoscaler waits five minutes**
(owner, 2026-11-26: "Add request metrics", "Keep the autoscaler but make it
harder to trigger", after asking why the ui pods "scale up (HPA) but not
down"). What was found on talos that night: the HPA went 1 -> 2 -> 3 in five
minutes on a minute over its target and held three for the 30-minute
scale-down window it has had since 2026-11-17, twice; one pod held a steady
210-265m while the other two idled at 2-6m, because the ui's load arrives on
long-lived connections (Plex's to the provider, a browser's streams) that
stay on the pod they opened on. So a new pod takes none of the load that
started it, one busy pod at X asks for ceil(X / target) pods however many
there are, and every new pod costs about 900 MiB, a whole-library LIST
through a kube-apiserver that sat at its 4 Gi limit, and a read of the
artwork store. What the busy pod was serving could not be read: the ui
logged no request and served no metrics.

- **Request series** (`ui/httpmetrics.go`): `clustarr_ui_http_requests_total`
  (`route`, `method`, `code`), `_request_duration_seconds` (`route`,
  `method`), `_response_bytes_total` (`route`) and `_requests_in_flight`
  (`route`), on the ui's default registry with `go_*` and `process_*`,
  served on `--metrics-bind-address` (`:8081`, container port `metrics` in
  both installers, a ServiceMonitor each) and never on the pages' address.
  `route` is the mux pattern the request matched, read from `r.Pattern`
  after the handler returns: the wrapper sits directly around
  `compress(mux)`, and nothing between it and the mux may copy the request
  (`r.WithContext`), or every request reads `unmatched`
  (`TestARequestIsCountedByTheRouteItMatched` fails that way). The Plex
  provider's mux is mounted on the request path unchanged and names its own
  routes; the in-flight gauge, set before the handler runs, reads `/plex/`
  for all of them. The counting writer passes `Flush` through, which the
  streams assert (`TestAnOpenStreamIsInFlightAndStillFlushes`).
  `TestUINeverWrites` refuses any `.Serve(` call in `ui/`, so the listener
  is `ListenAndServe`.
- **The autoscaler on talos**: target 600 (% of the 100m request), scale-up
  after five straight minutes above it, one pod per five minutes, scale-down
  window 1800 s as before; set on the live HPA by kubectl and in
  `talos-values.yaml` (`ui.autoscaling`). The chart's values comment carries
  the reasoning. Raise or lower the target from the pods' own series, not
  from a guess.

**The 2026-11-28 Liquid Glass redesign** (user: "Scrutinize every aspect of
the design like this is a first party Apple application ... Apple's new
liquid glass design system ... Plex native app adjacent ... think Apple
Music", and "use shadcn-templ components wherever possible ... the design
system nearly writes itself"; reviewed round by round by an Apple-UX
designer subagent on desktop, tablet and phone captures; commits `ui: ...`
of 2026-11-28 on main). It overrides the 2026-11-17 polish where they
differ. What it left as rules:

- **The look is the theme's, never a view's.** Tokens (Apple's label, fill
  and system colours, the Plex gold tint `--tint`, the type scale
  `--fs-*`/`--lh-*`/`--ls-*` in touch and desktop tiers, concentric radii,
  the glass recipes `--glass-*`, `--lens-*`, `--platter`) and unlayered
  `[data-slot]` rules in `ui/assets/css/input.css` (with `primitives.css` and
  `modal.css`) style the vendored shadcn-templ components; never edit
  `ui/components/`. A view names a pattern with a `data-*` hook and the
  theme draws it: `data-grouped` (a Settings-style platter of rows),
  `data-icon-tile="<colour>"`, `data-info-grid`, `data-hero-meta`,
  `data-action-bar`/`data-act`, `data-select-scope`/`data-selecting` and
  `data-select-toggle` (Select mode, `rowselect.js`),
  `data-edit-scope`/`data-editing`/`data-edit-toggle`/`data-edit-only`/
  `data-edit-hide` (Edit mode, `hubs.js`), `data-card-open` +
  `data-card-link` and `data-row-link` (a card or row that opens its sheet,
  its own controls above the link), `data-settings-list`, `data-inplace`,
  `data-filter-chip`, `data-source-state`, `data-add-hit`.
- **Buttons are capsules** keyed on `:is([data-slot="button"],
  .group\/button)` (a menu trigger carries `data-slot="dropdown-menu-trigger"`);
  a content cell drawn as a button (`h-auto`) keeps a rounded rectangle.
- **The shell**: a full-height floating glass sidebar on a desktop; on a
  tablet an overlay sidebar and a fixed first row; on a phone a floating
  bottom tab bar and a search circle; the page's toolbar `[data-topbar]`
  with a scroll edge (`html[data-scrolled]`) and an inline title once the
  large one is under it (`html[data-title-collapsed]`, `shell.js`).
- **Sheets** (`FormDialog`) have a navigation bar: Cancel, the title, Save;
  Delete is the body's last row (`data-modal-danger`); fields are one
  column of hairline rows, label beside control from 30rem of sheet.
- **A row's face keeps one or two controls**; the rest are the sheet's or
  a "…" menu's. A menu in a live (morphed or polled) region is portaled to
  `<body>` when open, and a morph re-inserts its content: prefer the sheet
  or put the menu outside the live part. A disclosure (`collapsible`) in a
  polled region is closed by every poll: render it outside (Sources'
  Blocks and Categories).
- **Accessibility fallbacks**: Reduce Transparency makes every glass
  surface and scroll edge solid; Increase Contrast strengthens labels,
  fills, separators and edges; Reduce Motion stops the transitions and the
  scroll-fade mask.
- Captures for review are the scratchpad's Playwright scripts against a
  preview `bin/ui` on talos (read-only browsing: never press a control
  that posts).
- **The style guide is the contract for every measurement**:
  `docs/design/style-guide.md` (type ramp and tracking, control families,
  icons, lists, radii, materials, colour, motion, parallax), built into the
  theme's tokens. `ui/style_guard_test.go` holds the views and the theme
  to it: ban rules allow only `ui/style_allowlist.txt`'s reasoned
  exceptions, ratchet rules its counts, which only go down (lower the count
  when you fix one). `hack/ui-metrics/metrics.js` measures the rendered
  pages by role.
- **The spacing round (owner, 2026-11-28, after sign-off: "zone in on the
  minor details ... I wonder if the margin between the sidebar as well as
  the search/right aligned buttons is too small ... I also am suspicious of
  the episode numbers and their spacing/relation to the row and corner").**
  The wide shell's trailing top-row controls stand on the page margin
  (`--page-gutter`), not 8 from the window's right: this **reverses** the
  earlier same-day ruling that put them at the sidebar's inset, because a
  browser viewport has no rounded window corner to be concentric with and
  the content below ends at the margin. The sidebar's own 8 inset, the
  row's top of 8 and the 40 from the sidebar panel to the content stay
  (macOS 26 Music). Every table's first and last cell take the platter's
  inset, also beside a hidden select or edit-only column; a leading number
  column is `[data-num-cell]` (style guide §7.2). Large titles stand at one
  height per width on every page (64 wide shell, 60 phone, 108 under a
  phone strip).
- **Only monitored releases are tracked (owner, 2026-11-28: "I really
  don't want to download all the artists albums - just monitored. Really,
  we should only track monitored releases").** The availability mark's
  first pass (d4a6a16b, 3c76f11c) read each album's own flag without its
  artist's gate (`itemread.Monitored`). On talos every artist is
  unmonitored and every album's own flag is on (the fan-out's default), so
  the controllers search none of the 6,891 albums (all phase
  `Unmonitored`). The grid still drew them wanted and red, and the
  write-up wrongly called the controllers' rollup a bug. Corrected: a
  leaf is wanted only while its phase is not `Unmonitored`
  (`projection.LeafWanted`). A container's counts are its rollup's again
  (the UI's own child tally is gone), and a container is wanted by its
  own flag. Every count beside the mark (the bar, a card's words, a
  season's, an album group's, an author's Books fact) is of what is
  tracked: on disk, in flight, or monitored, released and missing
  (Sonarr's and Lidarr's progress rule). An unaired, unreleased or
  unwanted unit is not counted. The album, book, issue, audiobook and
  episode rows read "Unmonitored", not "Missing", for a child its
  container gates (`TestARowItsContainerGatesIsUnmonitoredNotMissing`,
  `TestAnAlbumIsWantedOnlyWhileItsArtistIs`, both falsified). A UI
  reading of "monitored" is the controllers' (the child's phase, or
  `itemread.Monitored`), never a child's own flag alone. Style guide §7.4.
- **The bar's scroll edge and the installed app (owner, 2026-12-01: "the
  background for the entire element doesn't change, but possibly the button
  elements if the UX designer approves"; "make the UI a PWA so it can be
  installed on iOS and iPadOS").** The designer's V4: the scroll edge only
  blurs, never tints (two layers on the bars' `::before`/`::after`, scroll-
  driven over the first 24px), and the chrome's glass takes the 35% dim
  whenever content is under the bar, a bleeding hero at rest included. The
  installed app: `/manifest.webmanifest` (`ui/manifest.go`; its service
  worker is the next entry but one), Apple's web-app tags, `black-translucent`, every top-anchored
  value + `--sat`, the tab bar on `--tabbar-bottom`, the icon from
  `ui/assets/images/icons/*.svg` (`make icons`), and launch images drawn per screen
  in `views.LaunchScreens` (`/launch/{w}x{h}.png`; Safari ignores the
  manifest's colours). Check it in Chromium with
  `Emulation.setSafeAreaInsetsOverride` over CDP (iPhone 59/34, iPad 24/20):
  `display-mode` emulation does not take, and nothing keys on it.
  Style guide §4.4 ("Bars have no fill"), §4.6, §9.3.
- **The installed iPhone app's chrome clears iOS's top blur; the status
  bar stays transparent (owner, 2026-12-13: "In the UI on iOS (iphone 15),
  the top navigation buttons are blurred at the top where they should not
  be blurred - fix this"; then, of the default status bar: "looks worse. We
  should find a cleaner method to make the top nav buttons more clear", and
  of three mockups, "Transparent, row lowered").** iOS 26 lays its own
  Liquid Glass scroll-edge blur (WebKit's "top scroll pocket") over the top
  of a Home Screen web app, above the page: the status bar and about 40pt
  below it, at rest and scrolled, so it softened the navigation row's
  controls (59 + 4 to 48pt on a Face ID iPhone). Nothing a page does under
  `black-translucent` hides it: `WKWebView _shouldHideTopScrollPocket`
  hides it for a hide reason (fullscreen, a site quirk, and scrolled to top,
  which is macOS's) or a visible top colour extension, and that needs a
  covered top inset, which `black-translucent` has not. The default status
  bar was tried first (4a03cec91) and was wrong twice over: an opaque strip,
  and the blur still runs about 40pt below it unless a full-width fixed
  element of 11px or more with a background colour stands at the top edge
  (planestro #562/#574, rexdotsh/ios-pwa-top-blur). So `black-translucent`
  is back, and in the installed iPhone app (`@supports (-webkit-touch-callout:
  none)`, `display-mode: standalone`, under 48rem) `--sat` is the inset plus
  `--pocket-clear` (40px): every top-anchored value (the navigation row, the
  library's actions, the edges, `--chrome-top`, the phone's form sheets'
  top in modal.css, now `var(--sat)`) clears the band, while art still runs
  to the window's top under it. `--sat-bar` is the status bar alone, for
  its tint (`body::before`). The phone's banner now runs up under the status
  bar on main too (the batch's rule of round 1, ported as is); without it
  the clearance left a 99pt canvas band over a hero. Safari tabs, iPadOS and
  other browsers keep `--sat` as the inset. Chromium matches neither
  `-webkit-touch-callout` nor `display-mode`, so it is checked by injecting
  the rule's two values over a 59pt inset with iOS's blur simulated (a 10px
  backdrop blur, full to 59pt, gone by 105pt): back control 103 to 147, the
  tint 59, a phone md sheet 697 tall (top at 113); in a tab nothing moves.
  Our own edge (the bars' `::before` and `::after`) was never the cause:
  WebKitGTK 2.54 at iPhone 15 size paints it behind sharp controls. iOS
  reads the status-bar tag when the icon is added: the owner deletes and
  re-adds the Home Screen app after each change of it. Still to see on the
  device: whether 40px clears the band (it is one token to tune). Test:
  `TestTheUIInstallsAsAnApp` (the tag, the served rule, the tint's height;
  fails on the stylesheet before). Style guide §4.6.
- **The clearance is for iOS before 27.3 only (owner, 2026-12-30:
  "Determine if we can fix the top bar blur with iOS 27 PWA for clustarr's
  UI - which currently requires us to move the static nav way down", then,
  of the gate, "Looks good - implement it").** Apple ended the band itself.
  Safari 27.3's release notes (iOS 27.3, 2026-12-14), Web Apps: "Fixed an
  issue where Home Screen web apps showed an overly pronounced blur at the
  top of the screen. (190659242)"; WebKit bug 324438 (our configuration:
  `black-translucent` with `viewport-fit=cover`, a fixed toolbar blurred),
  comment 7: "this is fixed in iOS 27.3". No public WebKit commit carries
  either radar, so the fix is in Apple's shell. The band was UIKit's soft
  scroll-edge style, about 35pt past the inset on an iPhone at 27.2.1
  (benark/ios-webview-edge-effect-test); the style the shell appears to
  draw from 27.3 ends at the inset's foot in the simulator, and what
  scrolls under the status bar itself is still blurred.
  - **The gate.** `@supports (-webkit-touch-callout: none) and (not
    (corner-shape: round))`. An installed app cannot read its iOS version
    (its User-Agent names none), WebKit ships with the system, and
    `corner-shape` is new in Safari 27.3 (in none of 27.0 to 27.2's notes):
    it stands for "before 27.3" exactly, a proxy and never a use of the
    property. From 27.3 `--pocket-clear` is 0 and the row stands under the
    status bar as on an iPad: on an iPhone 15 the back control 63 to 107
    (103 to 147 before), 40pt back on every page.
  - **Checked** in Chromium at 393 by 852 over a 59pt inset, the served
    sheet as it is for 27.3 and the rule's two values injected for before,
    on the rig and on talos's library through the read-only proxy: the back
    control 63 to 107 and 103 to 147 on a grid (at rest and scrolled 700),
    Settings, Users, an artist, a book, a comic, a movie and a series; a
    movie's fanart runs to the window's top in both; the tint 59 in both;
    no invariant broken. Chromium has `corner-shape` and no
    `-webkit-touch-callout`, so the gate was read from the CSSOM as written
    and its grammar tried with a property the engine lacks (true) and one
    it has (false).
  - **Not seen:** an iPhone at 27.3 (the owner was updating from 27.2 as
    this was written). Should the band reach below the inset there, the
    gate comes off or `--pocket-clear` is tuned under it. A phone sheet was
    not opened in the check (its top is `--sheet-top`, `--sat` + 14).
  - **The other remedy stays refused:** status bar `default` and an opaque,
    full-width fixed bar with no backdrop filter, which WebKit samples for
    a colour extension (rexdotsh/ios-pwa-top-blur). It works on every
    version and is the opaque strip of 2026-12-13, with no art under the
    chrome. Apple calls `black-translucent` deprecated ("Home Screen web
    apps does not support drawing arbitrary content below the status bar",
    bug 317153, comment 2): it works on 27.3, and a release that drops it
    would put that strip back.
  - Test: `TestTheUIInstallsAsAnApp` (the gate as served, and that nothing
    else lowers the chrome; seen failing on the stylesheet before). Style
    guide §4.6.
- **The service worker (owner, 2026-12-02; the 2026-12-01 "no service
  worker ... a cache would only serve stale" is reversed on these terms).**
  `/sw.js` (`ui/sw.go` serves `ui/sw.js` under its build and install list)
  keeps what does not go stale and never answers live data from a cache
  while the ui can be reached.
  - **What it answers.** `/static/*` from a cache filled at install;
    `/art/*?v=` from a cache, kept when the server says immutable (600
    entries); a navigation from the network, its document kept as it goes
    by (40) and answered only when the request fails or the ingress says
    502 to 504; and the page htmx asks for (`HX-Target: page-body`, never
    a history restore) the same way from a cache of its own (60). Nothing
    else: other htmx requests, the event streams and every non-GET pass
    untouched. A write is never queued.
  - **Two caches for one URL.** A URL answers a navigation the document and
    htmx its page; they are kept apart and each answers only its own kind
    of request. A sidebar row's page is a whole document (htmx selects
    `#page-body` from it), so a kept one also stands in for a missing kept
    document: a reload of a page reached in the app finds it.
  - **A kept copy says so.** `html[data-kept]` (written by the worker into
    a document, by `pwa.js` from a page's `Clustarr-Kept` header) shows
    `views.keptBanner` at the foot of the window with when it was kept and
    Retry; nothing is sent from it (`pwa.js` stops a non-GET htmx request
    and a posted form); the browser coming back online reloads it; a page
    the ui answers clears it. With no copy, `/offline`.
  - **The login is the ingress's.** The worker keeps only a response
    carrying its own build's `Clustarr-Build` header (`withBuild`, on every
    response but `/plex/`), never a redirected one, and a document only
    when whole (`</html>` last). Kept pages stay readable on the device
    after the ingress session ends (owner: acceptable "as a starting
    point").
  - **Builds.** `staticBuild` is the static files' digests, the worker's
    source and the binary's version in one: the document's `data-build`,
    the header, the caches' names. The head names its stylesheet and
    scripts by digest (`?v=`, `views.staticURL`): immutable when it is this
    binary's, `no-cache` when another build's, an hour on a bare path. A
    page body of another build is not swapped into the document; `pwa.js`
    loads that URL as a document. The worker installs only when every file
    was answered by its own build (two builds answer during a roll) and
    takes over at once; other builds' caches go at activation.
  - **The way back.** `--service-worker=false` (chart `ui.serviceWorker`):
    `/sw.js` becomes a worker that deletes the caches and unregisters, no
    page registers one, and `pwa.js` unregisters and deletes at each load.
  - **A ui that is stopping answers 503** (`refuseWhenStopping`): a request
    under the server's cancelled context was answered 200 and empty, which
    the worker kept over its good copy.
  - **Not built:** Web Push and the app badge (deferred by the owner; needs
    a key Secret, a kind for a device's subscription and one sender);
    `share_target` (Chromium on Android only, and needs a route that reads
    a shared link); a streamed app shell. The manifest has `shortcuts` and
    `launch_handler` (Chromium; iOS shows neither).
  - **Checking it.** The worker's logic has no Go test (the tree runs no
    JavaScript): the Go tests hold what the server gives it
    (`ui/pwa_test.go`), and the rest is a browser pass against a local ui
    on `127.0.0.1` (a secure context): install and control, the caches'
    counts, stop the ui and open a kept page, an unkept one, a sidebar row;
    a stand-in server answering 200 without the header (not kept); two
    binaries built with different `-X pkg/version.Version` (the update, and
    the reload at a build change); `--service-worker=false` twice.
- **An installed app reopens where it was (2026-12-01, "the screen goes
  black and returns to the dashboard").** iOS relaunches a Home Screen app
  at its start URL (`/`, so the Dashboard) after evicting a backgrounded
  app or killing one over its memory budget; the black is the launch image.
  - `layout.templ`'s `appResume` (inline in the head, standalone only) sends
    a fresh launch landing on the Dashboard to the page `shell.js` last
    saved, with its scroll, once.
  - The save is consumed, and re-written only when a page is left or has
    lived 10 s, so a page that crashes sooner never loops.
  - No leak was found: a page left open for six minutes kept its heap and
    nodes flat.
  - Page weight is the risk; the guide was the outlier (see
    `docs/claude/livetv.md`).
  - Movies is about 30k nodes and 1,295 posters (500x750). WebKit drops
    off-screen decoded images, so it was left as is.
  - Measure a page's weight with Playwright on Chromium: renderer RSS from
    the browser's process tree (`ps` by ppid from the launch's `--class=`
    marker) after scrolling it end to end. Chromium keeps RSS at its peak,
    and raster caches grow with content.

**Users** (owner, 2026-12-02: "Investigate wizarr ... implement the basic
functionality for managing plex users ... invites, statuses, libraries &
features enabled for user, ratings available for user for library";
`docs/superpowers/specs/2026-12-02-plex-users-design.md`). The Plex
section's **Users** row (`/plex/users`, `ui/users.go`, `views/users.templ`)
lists PlexUsers (state from status, "Pending" until cluster-plex has read
the generation; each shared library with the ratings the user sees in it),
PlexInvites (link, uses of max, state computed from the spec and the users
that name the invite in `spec.invite`) and PlexSharing's
`status.unmanaged` (**Manage** opens Invite User filled with the share Plex
already holds, so a save changes nothing in Plex; for a member of the
owner's Plex Home it carries the member's name and `home`, the editor says
a member is never invited and keeps the flag, and the name may hold spaces:
2026-12-16; a member of the Home with no share of the server is a row of
state `Unshared`, drawn with the badge "No libraries" and **Give Access**
in place of Manage, which opens the editor on the sharing's defaults since
the member has no share to start from: 2026-12-29). With no PlexSharing the
page offers **Set up** (`Actions.EnsurePlexSharing`, named `plex`). Every
read and write is the data service's (`PlexUserService`, `PlexInviteService`,
`PlexSharingService`; ADR-0028). The
user, invite and defaults editors are pages saved by a form post, as the
Collections editor; their share section (`views.ShareSection`) redraws on
any change (`POST /plex/share`, nothing written) so each library's line
strikes the ratings the type's rule hides. Plex filters a library *type*,
not a library, and the editor says so. **`/join/{code}` is the one page
meant for people outside**: its own minimal HTML (no Shell, no sidebar),
`Cache-Control: no-store`, joins serialised and paced (`joinGate`, 10 then
one per 3 s) so two people cannot take an invite's last use; the ingress
must expose `/join/` and `/static/` without its authentication. No Plex
sign-in yet: the invitee names an account and accepts Plex's invitation in
Plex. Built 2026-12-02 with cluster-plex's `pkg/plex/users`; not deployed,
not run against plex.tv.

**Dashboard and Activity change only what changed; settings and Plex users
forms speak to a person** (round 2, batch B5, 2026-12-08, the principal's
rulings on R1-activity-dashboard-5, -7, -9, R1-lens-input-4, R1-settings-8,
-11, -13, R1-collections-users-9 and R2-orch-import-lists-stream-resends).
(1) A range pick morphs: `chartsGroup`'s oob is `hx-swap-oob="morph"`, and
`ui/assets/js/dashboard.js` sets an idiomorph default callback
(`beforeNodeMorphed`) that leaves a `.recharts-wrapper` alone (the renderer's
svg, tooltip and sizes), takes its new model script text and, after the
swap, calls the component's own `window.templ.chart.update(panel, model)`;
a panel out of view is told when it comes into view (an IntersectionObserver),
since the renderer redraws every frame. Measured on the private build, 7d
from 24h: 6.3k layouts before the viewport rule, about 1.6k to 2.2k after
(was 7.6k to 15.7k); the vendored renderer's per-frame cost is the floor.
(2) A chart is a picture: `chartView` gives `[data-slot=chart]` `role=img` and
an aria-label of the card and range; dashboard.js keeps each
`svg.recharts-surface` at `tabindex=-1` and `aria-hidden` (the renderer
writes tabindex 0 back at every frame, so a MutationObserver per chart
container); a focused tab panel draws the gold ring (input.css,
`[data-slot=tabs-content]:focus-visible`). (3) A poll whose answer would
change nothing is a 204: `ListPage.Fingerprint` (a hash of a list's rows as
data, total and page, `ui/fingerprint.go`) is on the list's element as
`data-fingerprint`; dashboard.js sends `fp-<list>` (and `fp-counts`, the
tiles' totals) on the summary and Activity list polls; the handlers answer
204 when every one matches. The charts' poll is unchanged. A relative time
("5m ago") is rendered from the data, so it stands until the data changes.
(4) A touch readout is transient: a scroll of anything (capture) or a press
outside a chart sends the renderer's own leave events to the panel, after
blurring the focused chart (a tap focuses it, which puts the renderer in
keyboard mode, where a leave keeps the readout), and a finger that has begun
to scroll is not told of its `touchmove` over a chart. (5) Settings words:
an enumerated value shows `Kind.EnumLabels` or `forms.HumanizeValue` (the
value is still what is posted); a field's help is `Kind.FieldHelp`
(`ui/forms/help.go`), else the CRD's first sentence only when `plainHelp`
accepts it (no Go identifier, CRD, section sign, ADR, design, date or
*arr brand); `TestNoFormTextIsJargon` and `TestAnOptionIsNotItsIdentifier`
hold it over every kind's New and Edit form. The last section is "More
settings", and an add form's Namespace sits in it. (6) A sheet's subtitle is
one sentence of context; a rule is the first group's `Footer`
(`[data-section-footer]`). (7) A settings row whose subtitle equals its title
has none (`detailsFor`); every Add is `Add <Kind>` (`configNoun`) and its
opener carries `data-sheet-title`; a switch row's help is a full-width
footnote under the row. (8) Plex users: each library is one row (name, and
the type trailing only when it differs), the ratings reference a footnote
under the group, the Restrictions helper a footnote. (9) The Import Lists
stream sent its whole grid at every recheck because each `Enabled` switch's
hidden input took a random id: the switch now has an id from the list
(`import-list-enabled-<ns>-<name>`), and `TestAStreamSendsNothingWhenNothingChanged`
holds that two rechecks over the same data send one frame. The "next in 14m"
relative time still re-sends the grid once a minute; left as it is.

**Item actions never navigate, honest menus, Find finds what the page shows (2026-12-08, round 2, overlay-B5).** actionFormAttrs(id, ...) adds `hx-sync="#action-status:drop"` and `hx-disabled-elt="[form='<id>']"`; the four hero bookmark forms (monitorBookmark, albumBookmark, episodeBookmark, issueBookmark) take `bookmarkFormAttrs` (hx-post, target #action-status, hx-sync drop, hx-disabled-elt `find button`), so a tap on Monitor while Refresh & Scan runs is dropped and never a native post that replaced the page; handleSetMonitored redraws the page (page-changed) when the htmx post names a `return`, a library card (which names none) keeps flipping itself. Test: TestNoHeroFormPostsNatively. actionSet and ItemActions pass their overflow through `lone`: what renders nothing is dropped, one action left becomes a circle in the group (the book's Search beside Interactive Search), none draws no "…". actionMenuItem wraps its label in `span.flex-1` (the ellipsis rule of §5.9); the album's rows read "Preview Rename…" and "Rename Artist's Files". findLibrary sends Unmonitored: true; a result of an unmonitored item has data-unmonitored and `#library-find-results [data-unmonitored] img` greys it as the grid does; empty copy is "No {noun} match “{q}”.". find.js carries the phone search's query into the field the new width shows when the phone media query stops matching. The collection editor's value lists (libraries, and the suggestions of its item type) are rendered once by CollectionEditorPage outside #collection-editor, so an editor answer holds no `<option>` (557,984 bytes became 196,679 for the first add; what is left is the selects' own items, 59 KB a condition); only the answer to a change of item type carries the new type's lists, `hx-swap-oob`; valueAttrs finds a field's list by suggestsField, not by the answer's own data. An answer marks the control at the same place with `autofocus` (CollectionEditor.FocusName, carried by context to ruleSelect, editorSelect, the url inputs and the Add a condition buttons): add-rule and add-group the new row's first field, remove the group's Add a condition button, refresh the control whose change asked (hx-vals reads window.event.target.name). Tests: collections_test.go's editor focus and datalist tests.

**Item pages: one prominent action, Manage rows that fit a phone, Links that read the same, a bar that never clips (2026-12-08, round 2, content-B4).** primaryAction leads with Search only when `searchFirst` holds (`cards.LeafWanted(monitored, phase)` and `cards.LibraryStatus` is missing; a container with a monitored child missing counts); otherwise Refresh & Scan is the gray capsule and Search a row of the "…". ItemActions takes `own ...OwnAction` (an Action with the page's own component), so the album (its own Refresh and the artist's Rename pair) and the comic (Search Volume, Interactive Volume Search…) use the one bar; albumToolbar and comicActions are Go funcs now. actionLayout ranks the circles (rankLone 1, rankInteractive 2, rankMonitor 3): each sits in `div[data-overflow-rank].contents` and has a hidden twin in the "…" rendered under overflowTwinKey (`data-overflow-twin`, no data-action, data-submit-form or data-open-dialog, no danger separator); a bar with nothing else to overflow keeps a hidden `[data-act-overflow]` "…" (aria-label "More", so B5's lone-circle test holds). `ui/assets/js/actionbar.js` (after rowmenu.js in headScripts) observes the bar and the capsule, hides the lowest rank while `scrollWidth > clientWidth` (`data-overflowed`), unhides its twin, restores from the highest rank when room returns, and a twin's click presses the circle on the next tick. monitorBookmark's glyph is no longer wrapped in a span (the circle's tooltip rule drew it as a second ring); the hero's marks row holds only the provider links, and the title-row bookmarks of artist, album, author and book are gone (audiobook, comic, episode and issue keep theirs under the CSS hide rule). In actionMenu mode monitorBookmark is a menu row (bookmark-x / bookmark-check). linksFact shows three links inline then `linksMore` ("More", `data-links-more`, VariantLink with chevron-down, the vendored dropdown); linksMenu and its "Links" pill are gone. A discography heading is `g.Label` alone, `data-album-group-files` moved to the group div. Manage: `manageDisclosure(label)` is a full-width `[data-manage]` row at `--row-min`; AlbumRowView and BookRowView carry `data-rm-title`, `td[data-row-main]`, `[data-row-sub]` (rowSub: "status · year") and `rowMore` (`[data-rm-more]`, ghost icon-sm); the panel's `data-row-menu` names a `leafRowMenu(id, kind)` (Open in New Tab, Search, Interactive Search…, Monitor/Unmonitor, Select). rowmenu.js turns a `[data-rm-more]` click into the list's contextmenu at the button's bottom edge, kept 16px inside the viewport. Below 48rem input.css makes `tr[data-row-ref]` a two-column grid (select cell, main), hides the head and other cells, ellipsizes the title and shows the subtitle and "…"; wider, the "…" and subtitle hide. `[data-tile] > span:first-child` takes `min-width: 0; overflow-wrap: anywhere; hyphens: auto` so a dashboard tile label wraps inside its padding at 150%. Tests: itemactions_test.go (search rule, falsified against the old rule; twins; one bookmark; three then More; label-only heading; ≤40-element list rows); album_test.go and audiobook_test.go follow the new rule; the style ratchet drops the artist's V5 line.

**Nothing clips a hit region, and the phone's selection bar holds every action (2026-12-08, round 2, overlay-B4).** Style guide §5.10, §4.5.1, §4.5.3. Cause of most of round 1's touch findings after content-B1's lists landed: the regions existed but an ancestor's overflow clipped them. A segmented list scrolls (`overflow-x: auto`, so its block axis clips too): `[data-slot=tabs-list]`/`toggle-group` now pad on the block axis by `--seg-hit-pad` (`max(0px, (--hit-min - --seg-h) / 2)`, 4 on touch, 0 on the pointer tier) and paint the content box (`background-clip: content-box`; segments keep their 2 px by `margin-block` and first/last `margin-inline`, `:nth-child(1 of …)`); the negative `margin-block` that gives the room back is in `@layer components`, so a view's margin utility wins (add.templ's `mb-6`: the field below moves 4 px). A tab panel after a list, and what follows a list that ends its header (the Dashboard's cards), stand the pad further away. A grouped list (`[data-grouped]`) is `overflow: visible`, its first and last rows taking its corners; a settings sheet's section card (`[data-settings-form] > card`, no background) is `overflow: visible`; a user row's title clips inline only. A link with an ellipsis clips its own `::before`, so `a[data-row-title]` and the Dashboard's row titles carry their region as padding with an equal negative margin and `position: relative` (§5.10 d); `[data-picker-link]` instead moves its ellipsis to its inner span and joins list (a); `select[data-segment-select]` takes a transparent border. Added to list (a): `collapsible-trigger`, `[data-picker-link]`, `[data-add-in-library]`, `[data-user] [data-slot=item-title] > a`. A row's two action circles dropped the joined group's borders (the "…" lost its left border, so its region sat half a pixel left and overlapped Pause's); a season row's Monitor is `z-index: 1` over the season link's stretched `::after`, which had taken every tap on it (a tap on Monitor opened the season), and its searches stand 8 apart on touch. `[data-remove-row]` is the small family (36) on touch. The selection bar (views.bulkBar): no scroller; 44 circles at gap 0 (`border-width: 0`, so a region never overflows its button); under 30rem `[data-bulk-compact]` (the vendored dropdown: "…" `data-bulk-action="more"`, menu `[data-bulk-menu]` 250 wide above it, rows Select All, Monitor, Unmonitor, Search, Refresh & Scan, Move… on TV/Anime) plus `bulkActionForm` hidden forms `#library-bulk-<action>` that library.js already fills and submits, "N Selected" centred (`aria-live`), Delete; from 30rem `[data-bulk-wide]` (the icon row) and no "…". Labels are `max-lg:hidden` with `aria-label`s (an sr-only label overflowed its 1 px box). Proved on phone-app, tablet and desktop in private sessions on 8353: the touch census of the twelve pages went from 34 (phone-app) and 95 (tablet) flagged controls to 10 and 1, each partly under the tab bar or Channels' search bar or behind the open Add sheet (each passes scrolled clear); Monitor from the "…" sent one POST with two items; Move… opened the Move sheet and Done left More disabled. Tests: TestStyleNothingClipsAHitRegion (falsified), TestLibraryPageHasTheMassEditor and TestTheBulkBarOffersMoveBetweenTVAndAnime (the menu, its order, its forms).

**Touch, keyboard and accessibility settings: one hit system, Escape is Done, a hidden sidebar is out of the focus order, Reduce Transparency is whole, motion is tokens (2026-12-13, round 3, content-B3).** Style guide §5.10, §4.5.3, §9.6, §12, §13. Causes. (1) Hit regions: the links in a line of text (`a[data-season-link]`, `a[data-author-link]`, `a[data-comic-link]`, the drawer's `a[data-brand]`) and `[data-links-more]`, `[data-select-all]`, `[data-select-row]`, `a[data-imageset-source]` were in none of the §5.10 lists; the Manage tables' and Activity's title links were 22 tall, so on touch they are stretched over their row (the episode row's rule; pointer tier unchanged, 0 px against base on five pages); Prev and Next are 44 each with 8 between; the Select toggle measured 36 because the table under it came later in the stacking order, fixed at `[data-select-bar]` (`z-index: 1`), not on the control. (2) Escape: rowselect.js and listselect.js tested `[role=dialog]:not([hidden])`, which the sidebar sheet always matches, so Escape never left Select; both now use library.js's open-overlay test (captured, so the menu is still open when it is read) and Escape runs Done's own code with focus on the toggle (Done on a settings list). listselect.js's scope exists only on a page with its `[data-pick-toggle]`: it also read a season's table scope and left it without telling rowselect.js. (3) A collapsed sidebar is `visibility: hidden` after its 280 ms slide (`transition: visibility 0s linear var(--dur-3)`), expanded visible at once: the 48-64rem drawer kept 25 tab stops at x = -238. (4) Reduce Transparency set the root's tint and filter, but a bar, panel or sheet re-points its own: `--lg-filter-*` are `none` and each scope's tint is the platter in the RT block, and the guide's strips and the tab bar take the solid platter. (5) Motion: `@theme` carries `--default-transition-duration/-timing-function` as `--dur-2` and `--ease-out`, the vendored slot literals are written over by slot, bare-duration items in our CSS name `var(--ease-out)`, recharts' tooltip is `--dur-4`; `TestStyleMotionUsesTheDurationTokens` fails on a literal ms. (6) `--unmonitored-filter` is one token (the contrast value on `:root`), `[data-add-in-library]` lost its `2.75rem`, the bulk bar's controls are `var(--hit-min)`. Not fixed: the season page's Select All lives in the `sr-only` table head (a screen-reader control, no sighted press reaches it) and the audit still counts it; a place for it is a design call. The stale "§6.5" cross-reference was already "Hubs' reorder", §4.5.3.

**Item pages hold still: the hero, the title while its logo loads, rows that fit, an action bar and a head row at large text, one rule for every hero (2026-12-09, round 3, content-B4).** Style guide §4.3, §4.4, §4.5.1, §5.2, §5.10, §7.2, §7.4, §7.5. Causes and changes. (1) The hero grew 24 px when an overview clamped (558.6 to 582.6 on phone-app): "More" was a line of its own under the three. It is absolute at the third line's trailing end (`[data-clamp] > [data-clamp-more]`, `--lh-body-loose` tall) over a mask that fades that line's tail. A provider's mark was 0 wide until its SVG landed and moved its row, so it carries its file's shape as `width` and `height` (`views.ProviderMarkSize`, `TestEveryProviderMarkHoldsItsShape`). (2) A title logo that had not landed left the page untitled. art.js marks a logo `data-art-wait` as any slot (`check()` uses `onScreen`; `mark()` marks a logo at once, not in the idle batch); while it waits the title in type stands in the logo's box (the phone banner's `[data-hero-banner-title]`, the wide hero's h1 in Display) and the logo dissolves in over `--dur-2`. The box is its size from the first frame (6rem by 72%; 9rem by `min(26rem, 80cqw)`), the wide h1 is laid out absolutely in it from the first frame with only its opacity changing (laid out on the wait it was a shift), and a failed logo is `visibility: hidden` and keeps its box (`display: none` collapsed the wide hero 78 px). (3) The action bar overflowed at 175 and 200% text: actionbar.js's `fit()` has a last step, `data-stacked` (the capsule takes the row, the circles wrap under it), and re-observes the bar after each change (`rewatch`). (4) Bars scaled with text: `--toolbar-ctl-h` is px, 44 on touch (input.css `:root`) and 40 on the pointer tier (so the narrow pointer window's head group is 40, was 34); the tablet's first row is px; the wide shell's and the page head's controls read `--bar-*`. The page head wraps in reverse with the title's basis at its longest word, so at 150% the group keeps the trailing edge and the title wraps under it. (5) Season Select hid the accessory cells, and with them the selected fill and the hairline short of the platter's edge: now their contents hide (`[data-selecting] [data-row-accessory]`). An anime season's search badge goes to line 2 under `sm` (`Short()`, with `Lead()` for a screen reader). A book's Editions are two-line rows on a phone, the one cell inset both sides, columns empty on every edition not drawn, the ID's hit the row's height on touch. (6) An episode and an issue follow the one rule (`rowSearchFirst`, `bookmarkCircle` in the bar); the title-row bookmarks and the rule hiding them are gone, and every search button has `hx-sync="#action-status:drop"` (`TestEpisodeAndIssueBarsFollowTheOneRule`, failing on the old `!HasFile`). Proved on a private build against talos's data (scratchpad `rounds/r3/fix-R3-content-B4`): the hero's height constant in every frame, cold and boosted, on phone-app, tablet and desktop, six kinds; a logo held 2.5 s shows the type about 1.1 s after the hero's first frame and is gone about 135 ms after the logo lands, CLS 0; ten cached visits never show the type; a 404 logo shows it and moves nothing; the bar at 150, 175 and 200% on phone-small and phone-app, seven kinds: nothing scrolls sideways, "…" inside the edge, no label cut, 200% stacked, no ResizeObserver error through rotation; the bars at 100% identical to base on phone-app, tablet and desktop (the h1's box width aside); at 150% the head group ends at 378 on phone-app and the tablet's Search at 798; Select keeps the row heights and fills to the table's edge; Editions' invariants [] at 402, 834 and 1600. Departures: at 150% "Download Clients" stays beside the group on two lines (its longest word fits; a max-content basis moved four titles at 100%); at 375 an anime season's badge ends in an ellipsis. Not fixed, other owners: a shift of about 0.002 on a first, uncached visit off Apple systems is Inter's swap (`font-display: swap`; a preload in layout.templ's head); the phone's nav row and the library toolbar still scale with text, and at 150% the toolbar's Select overlaps Back, in base as here.

**Back, history and the library tab: never an empty page, never a stale title, a tab owns its state (2026-12-09, round 3, content-B1; built 2026-12-13).** Style guide §4.3 "Navigation", §4.5.1 "Rows still to come", §5.5, the A-Z bar. Causes and changes. (1) A pop was no navigation: Back pressed while a press was on the wire took the page from htmx's history, and the pressed page's answer, still the latest, then gave the document its title and body (R3-shell-nav-1). boost.js numbers a pop that moves to another page as a press (`number()`: `latest++`, `pending = null`, `abortWire()`, `clearSuperseded()`), from its own `popstate` listener, whichever of it and htmx's `onpopstate` runs first; a sheet's entry and a pop that stays on the page shown (`shown`, moved by htmx's push and replace events only, never by a restore) are not; and no answer is swapped into a `#page-body` that left the document (`detached`). (2) Back emptied the page: library.js emptied the body at the pop and htmx's server answer filled it 65 to 650 ms later (R3-grids-video-2, R3-add-flow-1's Back, Back). A pop htmx answers from its cache is kept in the pop's task as before (`popMark`); one it must ask the server for (`htmxCached` reads htmx's own cache key; every library tab misses) leaves the page shown in place under the progress line (`popLineStart` after 150 ms, `aria-busy` on `#page-body`) until `htmx:historyCacheMissLoad`, where the tab left is kept and the box held, at the last moment; a second Back, a press or a kept tab put back drops the wait (`dropMiss`), an error answer loads the page whole. (3) htmx asks its restore with HX-Request, which a route answers with a part of its page (`isHTMX`): a season's page sent its episode list alone and htmx put it in place of the body, no page body, no tab bar, the last page's title (chaos phone-app seed 7 on TV, base too). boost.js drops the header from htmx's restore request (`htmx:historyCacheMiss`, before htmx opens it), so every restore is asked as the browser's own navigation and gets the whole page (`seed7.js`: base swaps a 78,624-byte fragment and keeps Downloads' title; the build restores the season's whole page in 451 ms under its own title). (4) A kept tab dropped for good kept its stream: keepPage's `box.replaceChildren()` and restoreKept's discard of the page shown let the library's `sse-connect` element go without htmx's cleanup, and the SSE extension closes a stream only at that cleanup or at its next message; from the seventh library tab the browser's six connections to the server were all streams and every request waited for ever, the app frozen with `.htmx-request` on the press (chaos desktop seed 2 from step 18; base too, `sseleak.js`: the seventh tab STUCK on 8300 and on the build before this). `discard(nodes)` triggers `htmx:beforeCleanupElement` on each `[sse-connect]` it drops (keepPage, restoreKept, rehome's stale box); restoreKept takes the tab coming back out of the box first. Now 14 of 14 tab visits land with two streams open (the page shown's and the kept tab's), and a kept Movies put back twice keeps its first stream while the TV and movie-page streams it replaced close (`sserestore.js`; base keeps three stale). (5) Every arrival reads the compact title at once: shell.js's `arrive()` runs on a settle of `#page-body` and on every `htmx:historyRestore` (a cache miss's included), sets `data-title-collapsed` from the h1's rect in that task, and holds `html[data-title-instant]` (transition none on `[data-inline-title]`) for two frames (R3-add-flow-1). (6) No stuck request class: boost.js tracks each element a navigation was numbered for and takes the class off a superseded one's at once (R3-lens-chaos-3); navcache.js already adds and removes it symmetrically. (7) A tab owns its state: keepPage carries `selected` and the next page starts with none (R3-carried-hotfix-H1); the library scripts look a page's hooks up through `#page-body`, the grid or `inShown`, never the kept copy (the A-Z thumb, tooltips, forms, the bulk bar; modal.js's lines 170 and 200-201 are the other principal's). (8) Select is paint: a card's mark is `display: flex` from the server, `opacity`/`visibility` under `#library-page[data-selecting]` (at once under Reduce Motion); QA's "1,240 layouts a toggle" was its sampler (a no-op `s.measure` reads 1,239; `Performance.getMetrics` reads 1 layout a toggle, base and build), and the toggle's style was the still-art rule on every card (`[data-selecting] [data-parallax]`, about 60 of 90 ms): it is set on the art (`[data-selecting] [data-parallax] [data-card-art]`). (9) The A-Z thumb moves by `transform: translateY` (`placeThumb`), never `top`. (10) A library page's facts come on `<html>` from the server (`Chrome.Library`: `data-with-library`, and `data-with-strip` on a section page), so a phone's cold load no longer moves `#library-page` from y 62 to 14. (11) The stand-in rows are anchored to their foot (`background-position: 0 100%`) and their pitch is the row's tallest card to 1/64 px (`measureCard` reads the card's row, `rowOf`; `measurePending` takes block plus row gap; `sizePending` rounds to 1/64): the first card's own height (218.98 against a row of 219.016) drifted the foot 14 px over a Movies fill. Proved on 8350 (scratchpad `rounds/r3/fix-R3-content-B1`, base on 8300): shell-nav 7/7 (five phone-app runs from a movie to Downloads, tablet, desktop from a series to Channels: origin title, URL and h1, the press aborted, no swap, no request class); Back from a sorted grid 8/8 runs with 0 empty frames (`blank.js`; `s.measure` emptyFrames [] where base desktop had 5); kept tabs 3/3 desktop TV and 3/3 phone-app Movies (Sort, Back, Forward, Back; Downloads and the tab's link; mid-fill Back and Forward; kept Back with no GET at its scroll, 3000 to 3000; Back, Back 150 ms apart and a held fill's Back with 0 empty frames); Comics, Add New, Library, Back, Back 150 ms apart 3/3 on Comics with 0 empty frames; the compact title 0 at 50 and 500 ms on phone-app, phone and tablet (Movies, Books) and no frame mid-fade after Settings, Dashboard, Back; a double tap on Live TV from a movie 10/10 with no request class; selection as ruled (3 ticked on Movies come back, TV starts at 0, TV's Select All leaves Movies' 3); a Select toggle moves no card, its style 28-37 ms on desktop (base 75-79) and 15-18 ms on phone-app (base 64-99); the thumb 0 shifts (base 7); the cold phone-app load's `#library-page` at 14 from its first frame; the foot during a held fill: rows 239.016 apart, the stand-in's bottom constant, scrollY drift 0 (base 14). The chaos replays, none with an empty page or a request class shown: desktop seed 2 from a movie (QA's base: an empty page at step 7; this build before the stream fix: frozen from step 18), phone-app seed 1 from a movie (base: the class at step 11, empty at 26 and 27), phone-app seed 2 from a movie (base: the class at step 4), tablet seed 1 on Movies (base: the class at step 9), phone-app seed 7 on Movies, and three runs of seed 7 on TV (before the restore fix: the season's fragment for a body at steps 24 to 29); their errors are Live TV logos' 404s and a spell of the data service's 503s. Go: `TestALibrarySelectMarkIsNeverDisplayToggled` (with the still-art rule), `TestABackKeepsThePageLeftUntilItsAnswerAndEachTabItsSelection`, `TestLibraryScriptsReadThePageShownNeverTheKeptCopy`, `TestAPopIsANumberedNavigation`, `TestABackAsksTheServerForTheWholePage`, `TestADroppedLibraryTabClosesItsStream`, `TestEveryArrivalReadsTheTitleAtOnce`, `TestALibraryPageCarriesItsFactsFromTheServer`, each falsified. Departures: a cold load's CLS is 0 in 8 of 13 runs and at most 0.0115 in the rest, Inter's late swap off Apple systems (`font-display: swap`; a fallback face with Inter's metrics is typography's, not this batch's); the Layout Instability API still reports the stand-in's top moving as a fill turns its first rows into cards (its bottom and paint hold; a box that does not move is a structural change). Other owners: `isHTMX` (ui/series.go) should read HX-History-Restore-Request as a navigation, so a client other than boost.js gets the whole page too.

**Item sheets and forms post like Add; collection and user fields** (the designer's ruling R3-overlay-B3, 2026-12-13). The item Edit sheet (`edit.templ`, every kind) and Images posted natively (`method="post"` alone, boosted): a refused save replaced the whole app with the bare answer. Both now carry `sheetPostAttrs` (`hx-post`, `hx-swap="none"`, `hx-sync="this:drop"`, `hx-disabled-elt` on the verb, which reads "Saving…"), and their handlers end in `finishSheet` (`ui/respond.go`): `HX-Redirect` to the return on success, `views.FormError` answered 200 with `HX-Retarget: previous [data-sheet-error]` and `HX-Reswap: innerHTML` for an `ErrInvalid`, the status with the reason as plain text for the rest (feedback.js `sheetFailure` writes it into the slot). Departure from the ruling: 200, not 422, for the answered refusal, since htmx swaps no error status and a retarget does not change that (Add's `addFormError` does the same). Save Filter posts nothing (localStorage), so it is unchanged. The Delete alert posts through htmx into `#action-status` (`deletePostAttrs`), its verb carrying `data-templ-dialog-close` so it closes at the tap; `finishDelete` answers a failure as the toast "Not Deleted"; the "…" dims (`aria-busy`, input.css) and takes the focus back through two inline `hx-on` handlers (`templ.JSUnsafeFuncCall`: templ drops an `hx-on` string as unsafe). A form in the `actionHost` position omits `hx-disabled-elt` (`actionFormAttrs`; `TestNoItemActionFormPostsNatively` keys on whether a button names the form). The artist sheet's three lists are groups of `<label>` rows (`ownGroups`: its block stands beside the form's group, not in it); an item page's Interactive Search menu row reads "Interactive Search…" (`menuLabel`); the Links "More" menu's marks are 16 square and stand in the menu's leading column (input.css's `:is(svg, img):first-child`, the menu's one leading column). Add New's sheet ids come from `hitKeys` (source, "-", the id with every character outside `[A-Za-z0-9_-]` replaced, the index added on a collision; the hidden `name=id` keeps the raw id; `TestAddHitSheetsHaveDistinctValidIDs`). A new collection's Library is the vendored select of the sharing catalogue's Plex libraries of the type Holds names (`editorLibraries`; "Choose…" in `--label-3`), redrawn with Holds; an existing collection's Library, a TMDB collection's id and an existing user's Plex username are `readOnlyRow`s (text, no input, no focus stop) with a hidden input keeping the value in the post. A member search with no hit answers "No Matches for “q”" and the empty list's "No titles yet." steps aside by a sibling selector (no `:has`). Every value list of the collection editor stands in `#collection-suggest-lists`, and a type change swaps that one wrapper (`TestATypeChangeAnswersEveryListOfTheNewTypeInOneWrapper`): swapped one list at a time, a key the old type's page lacked had no target (`htmx:oobErrorNoTarget`) and the new type's suggestions were lost. Proved on a private build against talos's data (scratchpad `rounds/r3/fix-R3-overlay-B3`): a refused Save on the movie, series, album and artist sheets is one POST, "Saving…" while held, the slot reading "Not allowed", no load, the tab bar in place; the Delete alert closes at the tap, the "…" at .45 while held, then the toast and the focus on "…"; the artist lists 46 tall, tapping a name toggles its box, invariants []; Library, the read-only rows, "No Matches" and the Shows swap (one wrapper, no oob error) on phone-app.

**The dashboard holds still, keeps whole words and names its panels; an Activity row names what it is for; Users read straight; the hub drag slides (2026-12-09, round 3, content-B5).** Style guide §5.10 untouched. Causes and changes. (1) The chart legend is absolutely positioned in a box the renderer sizes at its first pass, so it stood at the top and jumped to the foot (CLS 0.0088 on desktop). dashboard.js marks a `[data-slot=chart]` `data-chart-placed` once its svg is drawn (the watcher puts the mark back after a morph takes it), and until then `[data-slot="chart"]:not([data-chart-placed]) .recharts-legend-wrapper` is `visibility: hidden`; the chart's own box is fixed, so nothing else moves. (2) The tile grid is two columns, and one below `@max-[calc(19rem+0.75rem)]/page` (a tile under 9.5rem), so at 125% text and above a phone has one column; a label wraps between words only (`overflow-wrap: anywhere` and `hyphens: auto` are gone). (3) The vendored Trigger writes `aria-controls` on the open tab only (and tabs.js removes it from the rest); `tabAttrs` writes it on the others and dashboard.js's `nameTabs` keeps it after a change, so every `[role=tab]` names its `tabpanel`. The Range group is `role=radiogroup` of `role=radio` items with `aria-checked` (the toggle's `aria-pressed` taken off), one tab stop (0 on the chosen item, -1 on the others), the arrows, Home and End move focus and choose, re-applied by a MutationObserver since the server's morph writes `aria-pressed` back. (4) A grab's row leads with the item's title as the library names it (`DownloadActivity.owner_title`, from `status.metadata.title`; `proto/clustarr/v1/activity.proto` field 6, `pb` regenerated) and, for a series, the episode (`views.downloadHeadline`: `S01E14`, `Season 1`, `S01E13–E14`, then quality and group); without a title a dotted release name reads with spaces. The Item line and the expected-file badge name the item's title, never `series <key>`. (5) Users: the "Other Plex users" copy has the heading's inset (`mx-(--platter-pad)`); a row's secondary line is built by `subLine` from the parts that exist (no orphan dot); under 40rem a user card's actions are a row of their own at the name's leading edge, 44 tall, the name nowrap and the email cut at the card's width (`[data-user-actions]`); `titleSaysType` hides a library's type when the title holds its word (word-level, case-insensitive, singular or plural). (6) `countOf` is the one count-and-noun helper ("1 language"). (7) A hub drag's rows take `transform var(--dur-3) var(--ease-spring), background-color var(--dur-2) var(--ease-out)` under `[data-slot="table-body"][data-reordering] > [data-slot="table-row"]`, which outranks the table's own `[data-slot=table-body] [data-slot=table-row]` transition that had replaced it. Guards: `TestDashboardRulesStandInTheSources`, `TestTitleSaysType`, `TestLibraryTypeTemplate`, `TestDownloadHeadline`, `TestUnmanagedSubHasNoOrphanDot`, `TestCountOf`. Proved on a private build against talos's data (scratchpad `rounds/r3/fix-R3-content-B5`): CLS entries none on desktop and phone-app; tiles 2 columns at 100%, 1 at 125, 150 and 200% with no word broken; every tab of both pages names a panel labelled by it; ArrowRight chooses the next range, one tab stop; hubs rows transition `transform .28s`, transitionrun for transform fires, the dragged row's slide takes about ten frames. The live data service predates `owner_title`, so the preview shows the parsed title; the library's own title shows once the data service rolls.

**Context menus on touch, the library grid's selection and controls (2026-12-13, round 3, overlay-B1).** Style guide §4.4, §4.5.3, §4.5.7, §4.6 (toasts), §5.9. Causes and changes. (1) A long-press's menu closed 0 ms after the lift (R3-grids-video-3): Chromium's compatibility mousedown for the lift landed on the menu's own backdrop, which the vendored `useDismiss` took for a press outside. rowmenu.js keeps the touch that opened a menu (`held`) and cancels its `touchend` (window capture, `{ capture: true, passive: false }`), so no mousedown, mouseup or click follows; the browser's own trusted `contextmenu` for that touch is cancelled; the 800 ms click swallow stays as the fallback where a `touchend` cannot be cancelled. The press's movement is measured from the finger's own point (it compared the menu's clamped x, so every press right of 136 px on a phone cancelled at the first jitter). A tap outside the open menu closes it and does nothing else (`dismissed`). After Back and Forward the held menu still closed at the lift: the vendored `openAt` announces a close for every other context menu, a kept tab's copy of this one included, on the trigger it resolves by id, which is the row being opened; rowmenu.js ignores a close announced inside an open (`opening`, cleared in a microtask). (2) A poster's menu held Select alone on touch and on a desktop right-click with no pointer move (R3-grids-other-1): its proxied rows look for the grid's one action bar in the card, which only a hover or a synthetic `focusin` placed. library.js lends it: `window.clustarr.cardBar = { place(card), park() }`; rowmenu.js places it silently for a poster (no tooltip, nothing drawn on touch) and parks it when a touch's menu closes; the `FocusEvent` is gone. (3) The filter chip's x (a 20 mark in a 32 badge) lost its 44 to the badge's `overflow: hidden` (R3-grids-video-4): `[data-filter-chip] { overflow: visible }` in §5.10's "Nothing clips a hit region". (4) A phone's three poster sizes all clamped to three columns (R3-grids-other-2): a size carries `data-cols` (Small 4, Medium 3, Large 2), library.js sets `--library-cols` on `<html>` beside `--library-poster-width`, input.css's phone rule is `repeat(var(--library-cols, 3), minmax(0, 1fr))` under 40rem (the grid's `grid-cols-3` class is gone, the auto-fill width is `sm:`), and a size or details change raises `clustarr:grid-layout`, on which jump.js counts its columns again. (5) A selecting grid was links to assistive technology (R3-lens-input-4): each card's link is `role="checkbox"` with `aria-checked` while the page selects (`checkLink`, written only on change, fresh and morphed cards included), Space toggles a focused card without scrolling. (6) The scope radios were two tab stops and Space sent the focus to the field (R3-lens-input-5): a roving tabindex, arrows that move focus and choice and wrap, Space and Enter keep the focus. (7) Sort and Filter were plain items with a drawn check (R3-lens-input-8): the vendored `menubar.RadioGroup` / `RadioItem` (`views.viewChoices`, controlled by the current choice), each carrying its `hx-get` swap and `data-href`; library.js closes the menu at a choice by the vendored dismissal's Escape. (8) Move posted twice on a double tap (R3-carried-overlay-B3-copies): `SubmitBusy: "Moving…"`, `hx-disabled-elt` on the verb, `hx-sync="this:drop"`. (9) A rotation with a typed query fired one find 158 ms after the resize (hx-trigger's queued `delay:150ms`), and its results opened under a field the new width had moved off screen, where only the field heard Escape (R3-carried-overlay-B5-regression-1): `carryQuery` sets `carried`, which cancels every find of the field in `htmx:beforeRequest` until the reader types in it (a trusted input or key) or chooses a scope, and closes every results list; a document Escape closes `#library-find-results` wherever the focus is. (10) A phone's toast covered the selection bar's "…" (R3-carried-overlay-B4-regression-1): under 48rem it stands 12 above the highest foot bar, keyed on `html[data-with-bottom-bar]` (layout's page facts) and `html[data-with-bulk-bar]` (new, library.js's `bulkFact`, set while the page shown selects). Proved on a private build against talos's data (scratchpad `rounds/r3/fix-R3-overlay-B1`, base on 8300): a long-press, 3 runs each on Movies, Music and Books, the menu open at 100, 500 and 1000 ms after the lift with the URL unchanged (base: closed at every sample); the season's Episode 2 row the same, Escape giving the focus back to its link; Select from the menu enters select mode with the card checked; a tap outside closes the menu and opens nothing; a 100 ms tap opens the item; a 20 px move opens no menu; every kind on phone-app and tablet lists the header, Search, the Monitor or Unmonitor that matches, Refresh & Scan, Select and Delete…, the bar at opacity 0, no tooltip; after Movies, TV, Back, Forward, Back three menus in turn each the page shown's, painted for its card (before the `opening` guard: closed at the lift 3 of 3); a desktop right-click with no move lists Open in New Tab to Delete… (base: Open in New Tab, Select) and Search sends one POST naming the item; the chip's x hit at ±21 px on phone-app and tablet; phone sizes 4, 3, 2 columns (base 3, 3, 3), art 144/185/251 on tablet and 123/162/234 on desktop; after Large the handle's circle names the first title in view (M, "Mona Lisa"); Select gives 1,296 checkbox links, Space toggles with scrollY unchanged, Done removes the role; the scope's arrows; Sort and Filter all `menuitemradio` with one checked, Year by keyboard navigates and closes the menu, Back puts Title back; a rotation sends no find and leaves no list (base: one find), the field finds again once typed in, Escape from a card closes the results (base: left open); a refused Monitor's toast 12 above the selection bar with its "…" hit (base: over it), 12 above the tab bar with no selection; Move's verb pressed twice 30 ms apart posts once, "Moving…", `aria-busy`, disabled (base: two posts). Select's toggle cost, medians of 3 private runs: 9.5 ms script, 87 ms style against base's 8.2 and 89. Go: `TestTheLibraryKeepsItsTouchSelectionAndLayoutHooks`, and Move's, Sort's and Filter's assertions in `TestTheBulkBarOffersMoveBetweenTVAndAnime` and `TestLibraryToolbarHasRescanSortAndFilter` (`requireOneChecked`), each falsified. Departures: `--library-cols` rides on `<html>` with the poster width, not on the grid (a swap or a kept tab put back never draws a frame at the default); Sort and Filter keep `hx-get` on the radio item (no link inside it) and close by Escape. Other owners: rowselect.js's `[data-selection-bar]` stands where the toast does on a phone and needs an html fact of its own; the kit's `s.scroll` swipe scrolls neither build here (the handle's proof scrolls by script).

**Live TV and streams: send what is on screen, and only what changed (2026-12-13, round 3, content-B2).** Style guide §4.5.1 ("A table's rows still to come", "Select on a paged table", "The guide's bands", "Sources on a phone"), §5.10 list (a). Causes and changes. (1) Channels sent all 896 rows (46,878 elements; every departure overflowed htmx's history storage): the page and `/livetv/channels/table` now carry the filter's first 100 rows (`?offset=` the next 100) and a stand-in (`tr[data-rows-pending]`, the vendored Skeleton painted as one row's tile, sized `--rows-pending` × `--row-pitch`) that asks for the next page within 1500 px (`rows-near`, a `livetv.js` IntersectionObserver: htmx's `intersect` takes no margin). The count line is the filter's total. `#channels-page` is `hx-history="false"`; the scroll is written into the entry left (`channelsScroll`, at `htmx:beforeHistoryUpdate`) and put back from the `popstate` event's own state (htmx writes `{htmx: true}` over `history.state` before its restore), again after shell.js's `revealStrip` in a microtask, and as pages land. The switch's id is `channel-active-<namespace>-<name>` (it was random, so a row rendered twice differed). A phone's rows' `contain-intrinsic-size` is the content box (`auto 2.5rem`): `auto 60px` made a skipped row 80 tall, and the rows under one rose as it was drawn (CLS 0.22 to the end). (2) Select All ticked every row: it is now the filter's whole set on the server (`ChannelSelection{All, Filter, Except}`), "N Selected" is the total less the rows unticked, and the bulk sheet and forms post `all=1`, `filter=` and `except=` (namespace/name); the select circles are `visibility: hidden` at rest, out of Tab, and Select moves no row. (3) The Guide sent 622 heads and 896 tiles: the first answer holds two bands (40 heads, 56 tiles), every band below a column slot (`[data-guide-band]`) and one canvas strip (`[data-guide-strip]`), so the column's height is the guide's from the first frame; `guide.js` expands a strip into its 28 placeholders as the band nears, the band's heads come with its first tile (`heads=1`, a `<template>`), and far bands fold back. The page draws tile k of band 0 with what airs on from k−1 (`carry`, dropped when k−1 lands); a programme's times and progress bar are written by `guide.js`; the programme's `hx-target`, `hx-swap` and provider are the canvas's (`hx-vals`). (4) Sources' Blocks and Categories are rows under 40rem (`[data-source-rows]`: the title, its status trailing, a `--label-2` footnote "Base 10 · 24 channels · Device"); tablet and desktop keep the tables; a provider's switch has the provider's id (`provider-enabled-<namespace>-<name>`, it was the component's random one). (5) **Relative times are the client's**: the import lists' "Synced 5m ago · next in 14m" made the stream send a new frame every minute with nothing changed. The server writes `<time data-local="relative" datetime=RFC3339>` (`data-relative-next` for the next sync) and `livetv.js` words it ("just now", "5m ago", "3h ago", "2d ago"; "any moment", "in 14m", "in 3h", "in 2d") every 30 s and in the task of every swap and settle. A fragment that streams or morphs never carries words that age. Proved on a private build against talos's data (scratchpad `rounds/r3/fix-R3-content-B2`, base on 8300): Channels 1,194,992 B, 100 rows, 6,171 elements, 0 random ids in the table, `offset=100` 100 rows; to the end on phone-app and desktop all 896 rows land, blanks 0, empty frames 0, CLS 0; entering Channels' largest long task, medians of 3 private runs, 112 ms against base's 1,443 on phone-app and 224 against 1,553 on desktop, 14-15 layouts leaving it; Channels, Dashboard, Live TV, Activity, Live TV, Library, Live TV with 0 `historyCacheError` and Back 0 px off, 3/3 on phone-app, desktop and tablet; tablet and phone-app Select All "896 Selected", one untick "895", the sheet "Edit 895 Channels", the POST `all=1&filter=&except=…` (refused by the read-only proxy); the Guide 296,323 B, 40 heads, 56 tiles, 2,403 elements (base 9,940), its tab's long task 165 ms against 1,173 (phone-app) and 148 against 1,201 (desktop), the column 55,980 tall at the first frame, after a fling, at the end and back at the top, a fling's bands placeholders (blank 0) with heads 0.3-0.7 s after the rest, a programme's dialog localised; Sources on phone-app every table container 370 = 370; the import-lists stream one frame in 130 s (base five). Go: `TestTheChannelsTableComesAHundredRowsAtATime` (offset pages, a filter's total, no random id, a row twice byte-identical), `TestSelectAllEditsTheFiltersWholeSetButItsExceptions`, `TestTheGuidePageCarriesTheFirstBandsHeads`, `TestGuidePageDrawsTheTilesAroundNow` (the carry), `TestAStreamSendsNothingWhenNothingChanged` (every stream of a page's content: the import lists, unmatched and a library tab's manifest, a 61 s injected clock a read; the instant a word apart from "Synced" and "next"; `/events/art` sends a changed image's key, nothing a clock varies), each falsified. Other owners: the Dashboard's and Activity's relative times are still the server's; shell.js's `revealStrip` scrolls a restored page to its strip; the guide's `edge()` pads a programme straddling the edge in the frame after a vertical scroll brought it in (9 px shifts, CLS 0.15 on a fling, base 0.38); on desktop the open Add Channels inspector covers the toolbar's + and Escape leaves it open (base too).

**modal.js is the one history and modality for every layer: Forward reopens nothing, the mark survives htmx, the page behind is inert, one busy face (2026-12-13, round 4, overlay-B1).** Style guide §4.5.4 (Presenting, Closing) and §4.5.2 (the address follows at the close). Causes: handlePop's "Forward onto it" branch reopened a `#modal=` sheet (and its pending frame pushed a second entry, so the next Back was swallowed: 12 of 12 on the round-3 build, desktop, phone-app and tablet); the replaceState wrapper passed htmx's snapshot state through, so a sheet's `{modal: "sheet"}` mark was lost and livetv.js patched around it (holdHistory, settleURL, a 2000 ms timer, hx-push-url and hx-history toggling); the page behind a sheet was only `aria-hidden`, so Tab left through the vendored focus guards to `<body>` and the Skip link; and `[data-opening]` dimmed a settings row's opacity-0 full-size anchor to .45, drawing its "Edit" over the row. Changes, all in modal.js: every layer entry is `{modal, depth}` and every pop is decided by mark and depth (`holders`, `handlePop`), never by href; an entry no open layer holds is stepped off with our own `go(-1)` (`bounce`; a `#modal=` address opens only in `start()`); the replace wrapper merges the mark (and keeps the hash) into whatever state it is given on a layer's entry; a push while a layer holds the entry and htmx says the step is a region's own (`htmx:beforeHistoryUpdate`, target not the page) replaces the layer's entry, keeps the mark and records the address, which `follow` pushes once after the entry pops (not when it equals the landed one, empty params ignored), marking the landed entry `{htmx: true}` so htmx restores the list on the next Back (a cold load's entry has no state); `modality()` sets `inert` on every `<body>` child but the top layer's portal, the toast portal, live regions and popup portals, and on a lower layer's siblings inside a nested portal, restoring only what it set, deferred past the layers' running finite animations (inert restyles the whole page: 150 ms on Channels' 6,149 nodes, as `pointer-events` would; base 0) and applied at once at `dialog-close` and on a pending frame's cancel so the focus can come home; a capture-phase Tab handler cycles the top layer's tabbables (the vendored `tabbable`, focus guards dropped); `clustarr.modal.hold(el)` / `release(el)` give another surface the same inert, Tab and scroll lock (the tablet drawer, content-B4); `face()` maps an opacity-0 or undrawn opener to its row (`[data-slot=item]`, `[data-slot=card]`, `tr`, `[data-row-ref]`) and `words()` reads such an opener's row title; the pending frame always takes the focus (an open sheet under it is inert). livetv.js lost its history workaround and its `data-picker-filter` handler (overlay-B3 moved the Category picker onto settings.js). Not changed: R4-lens-motion-2 did not reproduce in 3 private runs on phone-app and tablet at 150 ms and 200 kB/s (0 frames with the sheet's top dropping more than 2 px; the answer's bar starts at the frame's bar): QA's sampler measured the pending wrapper (top 0) and a frame still rising. Guards: `TestModalJSIsTheOneHistoryAndModality` (`ui/views/modal_test.go`, falsified against HEAD's modal.js) and livetv.js's absent hooks in `TestLiveTVBottomSurfacesAreSheets`. Proved in a private build (scratchpad `rounds/r4/fix-R4-overlay-B1`: fwd.js 36/36 over three runs, livetv.js 20 presses 0 dead, marker.js, trap.js 80/80 on nine sheet-device pairs, siblings.js, busy.js, season.js, slide.js, perf.js). Measured cost: opening Edit Channel now has one 130 to 180 ms task after the sheet's rise on desktop (50 to 67 ms on phone-app); none inside the motion.

**Live TV's pickers, the programme tile's title, Select All then Delete, Clear and the inspector (2026-12-13, round 4, overlay-B3).** Style guide §4.5.4 and §4.5.2. The Category and Guide Channel pickers carry `data-sheet-search` (a fixed frame) and search through settings.js's `[data-choices-filter]` (livetv.js's `data-picker-filter` handler is batch 1's to delete); an answer with no match is the vendored Empty with the query, and the Guide Channel field is `[data-select-on-focus]` (selected whole on a pointer screen). A programme tile's `data-sheet-title` and the sheet's Title are one function (`programmeSheetTitle`). The bulk-delete question carries the set it resolved (one `item=ns/name@generation` each, never `all=1`), and the confirmed post (`deleteNamedChannels`) deletes those whose generation still matches and says "1 channel changed and was not deleted" for the rest. `a[data-filter-clear]` takes the 44 hit extension (a phone's filtered summary line stands 14 lower, `[data-filtered]`, so its region and the `+`'s do not overlap); the picker Empty's `margin-top` is 1.5rem (the capsule's own 6 collapses into it: 24 in all, it was 18); from 48rem to 1800px the open inspector panel's top is `--sat + --topbar-h + .5rem`, 8 below the `+` that toggles it (`anchor(bottom)`, floor `--sat + --topbar-h + .5rem`).

**Users reachable and tidy, Activity rows as a table at every text size, SSE keepalive (2026-12-13, round 4, content-B2).** Users is a Library row on the phone (`LibraryRootRows`' Plex group: Collections, Hubs, Users) and its crumbs start at Library (`usersCrumbs`), so the phone's Back goes to Library and the tab bar's Library item is lit (`Chrome.tabSection`; the sidebar still lights Users via `Nav`). Its head is one `[data-toolbar-group]` of icon circles (Invite User, New Invite Link, Sharing Defaults; Title Case, `title` as the pointer tooltip). A share's library row is the checkbox and title only: `libraryType` and the ratings footer are gone (the Restrictions preview is the one place they show). An Activity row is `[data-activity-row]` and CSS keys on it, never on `col-span-full.grid-cols-subgrid`; the title block is `flex-1`, so the (i) sits at one x per list, and under 22rem of `@container/activity` the row restacks (`[data-activity-end]` groups state and actions). `itemLinkLabel` is the popover's Item link: the headline title when OwnerTitle is empty, never the resource key (`ownerLabel` still feeds the expected-file badge of a movie: open). `.recharts-tooltip-wrapper`'s transition is wrapped in `prefers-reduced-motion: no-preference` (its `!important` stays, against recharts' inline style). Every SSE handler (`ui/sse.go` `keepalive`, `streamFragment`, `handleLibraryEvents`) writes `: keepalive` after `sseKeepaliveEvery` (25 s) without a frame and never resends data (`TestEveryStreamWritesAKeepaliveComment`).

**Forms: a built-in record to read, one unset value, ellipsised pop-ups, a title never cut, even insets, field edges at increased contrast (2026-12-13, round 4, overlay-B4).** Style guide §4.5.4 (Bar), §5.3. A built-in quality profile's sheet (`FormPage.ReadOnly`) is titled by its name (`sheetTitle`), subtitled "Built-in Quality Profile" (`sheetSubtitle`), its first group (General) carries "Built-in profiles cannot be edited." and `readOnlyControls` marks every control, row and row template `ReadOnly` so the vendored Switch renders disabled; `[data-read-only]` draws at .5 and hides field help (modal.css). The bar's title has no clamp. The album Release pop-up passes `Items` and its unset option reads "Automatic". `[data-slot=select-value]` ellipsises (input.css). A Name field's placeholder is "Required" with its rule as help; `[data-checks]`, `[data-rows]` and `[data-map]` carry the field row's .75rem. The `prefers-contrast: more` block gives fields a 1px `--label-3` inset edge.

**The Guide's empty search and sticky titles, Add New's one message and aligned Add, one status word, safe action ids, counts, restores (2026-12-13, round 4, content-B3).** Style guide §4.5.1 (the guide's two new bullets) and §4.5.4 (Add New). (1) A guide filter that leaves no channel drew the hours strip and nothing else (R4-livetv-1): `guideBody` draws `guideNone` instead (the vendored Empty, "No Results for “q”" over "Check the spelling or try a new search.", Footnote `--label-2`, a gray "Clear Search" capsule, `[data-guide-clear]`, that empties `#guide-q` and dispatches `change`, the form's own trigger, provider and group kept); the Now button is `aria-disabled` from the server while `guideless` and `guide.js nowState()` keeps it after a swap; the field has spellcheck, autocorrect and autocapitalize off. (2) `guide.js edge()` is gone, with its scroll pass, its dialog-close pass and its probe: a programme's text is one block, `[data-programme-text]`, sticky at `inset-inline-start: 0` with `.5rem` padding inside its cell, `margin-inline-end: -100%` for room to slide (a sticky box keeps its margin box in its containing block), and the cell is `overflow: clip` (hidden made it the block's scroller). `label()` finds a time's programme by `closest`, not `parentNode`. Measured in private browsers, 3 runs each (`cls.js`, `edge.js`, `layers.js` in the scratchpad's `rounds/r4/fix-R4-content-B3`): arriving from Sources CLS 0 on phone-app and desktop (base 0.09 phone-app, 0.033 desktop), a 2000 px fling CLS 0 (base 0.36-0.39 and 0.10) with no inline padding, its script 114-137 ms against 347-387 and its layout 0-10 ms against 116-140; scrolled 400 px every straddling programme's title is 8 from the edge (desktop 8 of 8, phone-app 5 of 5) and still opens its sheet. The cost: a sticky box is a composited layer, 36 to 246 layers on desktop and 55 to 266 on phone-app, their area +16% and +1% (the canvas dominates); a real iPhone's memory is owed a look. (3) Add New (R4-add-flow-4, -5): the invitation stands beside the results (`[data-add-invite]`); `[data-add-search]:has(> input:placeholder-shown)` hides the results and shows it (an argument on the tiny search box only), `#add-searching.htmx-request ~ ... [data-add-start]` hides it while a search is on its way, and the search triggers filter an empty field (`input[target.value.trim()!==''] changed delay:400ms`: htmx runs a filter only when it returns `true`, so a bare string filters everything, and the filter goes right after the event name), so emptying the field is the invitation with no request. A hit is a flex column; `[data-add-foot]` holds Add or "In Library" at `margin-top: auto`, `min-height: calc(--ctl-h + .5rem)`: on tablet every Add of a row at y 564 and "In Library"'s middle on the Add's (586), phone-app the same. (4) A leaf whose own flag is on but whose phase is Unmonitored reads "<Container> Unmonitored", "The artist is not monitored, so this album is not searched" (`containerUnmonitored`, ui/album.go): Artist for albums, Author for books and audiobooks, Volume for issues, and for episodes `episodeContainer` (Series when the series is off, Season when only its season is, Series when not known: `episodeRow`, rows_bulk, the episode page); the season page and an episode toggle's row pass the season's. Test `TestALeafItsContainerKeepsOffNamesTheContainer`, falsified. (5) "Also Known As" and "Blocks and Categories" name their panel at all times (`disclosureTrigger`, a stable id: `titles-<domID(name)>`, `sources-blocks`); the vendored collapsible.js drops `aria-controls` at a close, and boost.js writes it back in a microtask after `collapsible-open-change` for `[data-disclosure]` and `[data-disclosure-row]` triggers whose panel is in the document. (6) `actionForm` passes its id through `domID` ([A-Za-z0-9_-], else "-"): htmx looks a submit button's form up by "#"+id, and an issue's "001.0" threw a SyntaxError at each tap. (7) Counts on the item, Add, Find and Sources pages go through `countOf` ("1 song", "1 result from 1 indexer"; three tests pinned "1 indexers"); `TestACountOfOneIsSingular` and `TestNoBarePluralCount`. (8) `isHTMX` reads `HX-History-Restore-Request: true` as a navigation, `renderModal` and `preloadable` vary on it, and boost.js's `htmx:historyCacheMiss` setRequestHeader wrapper is gone: a cache-miss Back asks with HX-Request and the restore header and gets the season's whole page (`back.js`; curl with both headers returns `<html>`). Tests `TestAHistoryRestoreIsANavigation` (falsified) and `TestABackAsksTheServerForTheWholePage` (no wrapper).

**Tiles open their row's menu, one item's delete speaks of one, the kind switch keeps the query, value lists on demand, fixed fields as rows (2026-12-13, round 4, overlay-B5).** Style guide §4.5.7 (Where), §4.5.4 (Add New; the destructive confirm). (1) An artist's album tiles and an author's book tiles had no context menu (R4-item-other-1): the album group (`#albums-<type>`) and the Books section are now the row menu's scope (`data-row-menu`, moved off the Manage disclosure's content), and each tile carries `data-rm-row="<its row's ref>"`; rowmenu.js's `rowFor` resolves a pressed tile to `tr[data-row-ref]` in its own scope for the header, the `data-rm-when` facts and every proxy (they press the row's controls in the closed, `hidden` disclosure), `isTile` hides Select and skips the selecting check (a tile is never a toggle), and the ring, `data-context-open` and the vendored focus return stay on the tile. input.css (the context-menu block): a tile's ring is its art's (2 wide, 2 off, `--tint`) on a pointer and the pressed fill lies over the art through its `::before` on touch; the tile itself draws neither. (2) The single Delete's alert read "Their folders …" and "… every selected folder …" (R4-grids-other-5): the description and the files note are `[data-delete-copy]` spans with `data-singular` and `data-plural`, and library.js `deleteSubject` writes the singular for a card or a selection of one, the plural for more, at every open. (3) Author | Book dropped the typed query (R4-add-flow-2): `kindSwitchAttrs` no longer bakes the drawn `q` into its URL; `hx-include="[data-add-search] input[name='q']:not(:placeholder-shown), [data-add-kinds]"` adds the box's value at the press (the switch itself, which holds no input, keeps the selector from matching nothing, which htmx logs as an error), and the new kind's page searches it once on load. (4) The editor page carried every value list of its type, 599 KB and 9,258 options (R4-collections-users-2): `#collection-suggest-lists` ships empty; a value box of a field with a list has `list=` its id and `hx-get=/library/collections/suggest?field=&itemType=` (`SuggestionPath`), `hx-trigger="focus[!document.getElementById('<id>')] once"` (a redraw's new box and a second box of the same field ask nothing while the list is there), `hx-target` the wrapper, `hx-swap="beforeend"`, `hx-params="none"` (the editor's inherited `hx-vals` and the box's value stay out); `handleCollectionSuggest` answers one `<datalist>` (`views.SuggestionList`), asking the data service only the facets that feed that field (`valueSuggestions(ctx, t, field)`), 404 for a field with no list; a change of item type answers the wrapper empty, out of band. (5) An existing collection's Holds and Kind were dimmed pop-ups (R4-collections-users-4): with Library they are `readOnlyRow`s ("Shows", "Smart (a filter)", `choiceLabel`), their values in hidden `itemType` and `kind` inputs, so a save posts them unchanged; a new collection keeps the three pop-ups. Guards: `TestAnAlbumOrBookTileOpensItsManageRowsMenu`, `TestTheDeleteAlertSpeaksOfOneForACard`, `TestValueSuggestions` (the endpoint), `TestTheEditorAsksForAValueListWhenABoxFirstTakesTheFocus`, `TestATypeChangeEmptiesTheValueListsInOneWrapper`, `TestAnExistingCollectionsFixedFieldsAreRowsAndPostUnchanged`, and the switch's `hx-include` in `TestAddBooksOffersAnAuthorOrAStandaloneBook`. Proved on a private build against talos's data (scratchpad `rounds/r4/fix-R4-overlay-B5`: tile.js, row.js, del.js, kind.js, suggest.js, rerender.js, leak.js, fixed.js): a desktop right-click on "Another Night Out" and on a Camus book lists Open in New Tab, Search, Interactive Search…, Unmonitor or Monitor as the row is, no Select, the art ringed; a 600 ms long-press on phone-app the same without Open in New Tab, headed "Another Night Out" / "Vivir La Lucidez", open 500 ms after the lift; Search with the disclosure closed posts the row's `/search` (the proxy's refusal toast); Escape leaves the focus on the tile's link; a Manage row's own menu still lists Select and Select from it ticks the row. Comics and Music on phone-app: a card's Delete… reads the singular, two selected the plural, a card again the singular. Books Add: "camus", then Book: `?kind=book&q=camus`, the box "camus", 2 provider searches in all (the second paced 429 by the proxy, so "Search Failed" stood for the results); an emptied box switched back sends no search and no console error. `/library/collections/new` 599,290 B → 237,704 B decoded (93 KB → 29 KB on the wire), 0 options, 10,292 → 1,029 elements; Genre's box asks once and its list has 19 options, a second focus asks nothing, Holds Shows drops `suggest-genre` and the show Genre box asks once (68 options). Three conditions added, medians of 3 private runs: script 135 ms against base's 333 on desktop, 130 against 302 on phone-app; long tasks over 50 ms 0 in 3 of 3 (desktop) and 2 of 3 (phone-app), base the same; five field-change redraws leave 1,030 elements against 1,029 at load. English Dub's edit page: Library, Holds and Kind rows in `--label-2`, no select trigger and no chevron in the section (base: 2 and 13).

**Overlays move by transition, the menu family's one radius, toasts under popups and gone at a sheet, the bulk bar over the column, the delete alert's one busy look (2026-12-13, round 4, overlay-B2).** Style guide §4.5.3, §4.5.4, §4.5.5, §4.6, §5.9, §12. **Every overlay is a transition, not keyframes** (R4-lens-motion-1): `sheet-up`/`sheet-down`, `menu-in`/`menu-out`, `sheet-fade-*` and the vendored tw-animate enter/exit are gone; dialog and alert content, their overlays and the menu family rest at the open state and are off under `[data-starting-style]`, `[data-ending-style]` and `[data-closed]` (a base-ui menu is drawn closed while it is positioned, so without `[data-closed]` its open began at opacity 1 and showed no motion), so Escape during an open reverses from where the layer stands (phone-app Edit Movie: 736 → 815 → 874, no snap to 462; before, 671 → 462 in 2 of 2). Phone sheet and landscape card off at `translateY(calc(100% + .5rem))` (`--dur-4` in, `--dur-3` out, `--ease-sheet`), the touch tier from 40rem at `translateY(calc(50dvh + 50%))`, the pointer tier opacity 0 and `scale(.96)` (`--dur-3`/`--dur-2`), alerts from `scale(1.06)` and out by opacity, menus `scale(.96)` about `--transform-origin` (`--dur-3` in, `--dur-1` out), reduced motion opacity alone over `--dur-2` for every overlay. The pending frame (no runtime popup) enters from `@starting-style` and its modal.templ tw-animate classes are written over by `animation: none`. modal.css's `[data-instant]` rule is deliberately not `!important`: an important declaration beats the `sheet-detent` keyframes and flashed the landing sheet at its final top for a frame. **Menus:** the context menu and the sub-menus take `--menu-r` (18/12 touch, 14/8 pointer; it was 14 on touch, R4-lens-bottom-6). The tablet's 100 ms fade-zoom is the touch tier's rise (R4-lens-bottom-5): first frame 754 below its final top at tablet-app, 420 ms in, 280 out. **Toasts:** z-index 85, over sheets and alerts (81) and the pending frame (82), under popups (90), so the bulk bar's More menu takes its rows' presses (6 of 6 `elementFromPoint` hits, Move… opens its sheet; R4-carried-overlay-B1-regression-1). feedback.js closes the toasts through `window.templ.toast.close()` when `html[data-with-dialog]` or `html[data-with-pending-sheet]` comes on (a MutationObserver on html) and on an alert's `dialog-open-change` (pageFacts sets no html fact for an alert); 0 toasts open from the sheet's first frame, 3 of 3 (R4-lens-bottom-3). While a sheet covers the foot `--foot-clear` is `--sab` (composed with content-B5's one lift rule), so a toast raised over it stands 12 above the home indicator. **The bulk bar** is `--bulk-bar-h` tall at `--bulk-bar-bottom` (under 48rem `--tabbar-bottom + --tabbar-h + --bottom-bar-gap`: 8 above the tab bar, 88 off the foot in the app, 78 in a tab; it was 116 by an `env()` of its own), and from 64rem with the sidebar expanded it is centred on the column by sibling selectors (R4-grids-other-1; `[data-slot=sidebar][data-state=expanded] ~ [data-slot=sidebar-inset] [data-bulk-bar]`; `100%`, not `100vw`, since the fixed bar's containing block excludes the scrollbar); under 75rem beside the sidebar the capsules lose their words (TV's row is 867 wide with them; at 1024 it ran 15 past the bar). Bar centre = main's centre at 1180, 1194 and 1600, collapsed centred on the window, the 390–1020 sweep unchanged. The tablet first row's 60/30/44/36/12 px literals are tokens (R4-carried-review-726-12) (`--bar-row-h`, `--bar-pad`, `--bar-seg-h`, `--bar-seg-px`, `--bar-hit`): 117 rects and variables compared at tablet, tablet-land and tablet-app, 0 differences. modal.css's bar insets are `--sheet-bar-px`/`-end-px`/`-gap`; the stacked action bar's gap is `calc(var(--spacing) * 2)`. **Popover** (R4-activity-dashboard-4): under 40rem `max-width` is the safe frame (`--sal`/`--sar`, new), side gaps 8 and 8 (were 8 and 24). **The delete alert** (R4-carried-item-video-2, R4-carried-review-726-9): no `hx-on` and no `JSUnsafeFuncCall`; its form carries `data-busy-for="[data-act-more], [data-act-overflow]"` and `data-fail-title="Not Deleted"`, feedback.js sets and clears `data-opening`/`aria-busy` on the visible faces and focuses the visible one on a refusal, and a failure from a `[data-fail-title]` form is that title over `why()`; input.css's own `[aria-busy=true]` dim is deleted. With the POST held 1.2 s, 3 of 3: '…' `data-opening`, `aria-busy`, opacity .45; one toast "Not Deleted", focus on '…', URL unchanged. Guards: `ui/delete_test.go` (`TestDeleteAlertIsBusyAndFailsThroughFeedback`, `TestSheetAndMenuMotionAreTransitions`). Evidence in the round's `rounds/r4/fix-R4-overlay-B2/`.

**One foot clearance, focus never under a bar, inert list rows, a visible Select All, an opaque lifted row (designer's ruling R4-content-B5, 2026-12-13; style guide §4.5.3, §4.6, §5.10).** `--foot-clear` (input.css, after the `:root` size blocks) is where the highest foot bar showing ends: the tab bar's top; plus `--bottom-bar-gap + --bottom-bar-h` under `html[data-with-bottom-bar]`; `--bulk-bar-bottom + --bulk-bar-h` under `html[data-with-bulk-bar]` or the new `html[data-with-selection-bar]`; from 48rem the bottom bar's or the selection bar's top, else 0 (from 64rem the bottom bar is in the top row). The phone's toast lift is one rule, `bottom: calc(var(--foot-clear) + 12px)` (it was three; tab bar alone 782 and bottom bar 726 on phone-app, unchanged; the season's selection bar 12 under the toast, which covered its verbs before). `html` takes `scroll-padding-top: calc(var(--chrome-top) + 8px)` (`--edge-h` with the navigation row collapsed) and `scroll-padding-bottom: calc(var(--foot-clear) + 8px)`: Tab on phone-app's Dashboard put 6 stops under the tab bar and Shift+Tab 4 on the season page under the navigation row; after, 0 and 0 (the movie page 0 and 0; tablet's one under its navigation row and desktop's two also gone). `--chrome-top` matched the sticky chrome's real bottom on every class (114 phone-app, 112 tablet, 56 desktop), so no token moved. The only stop still over a bar is the skip link (`layout.templ`, `focus:top-2`: under the status bar in the installed app, not this batch's file). `window.scrollTo` ignores scroll-padding, so the index's jumps land where they did (desktop M at 60 under a 56 chrome, the phone handle at 126 under 114) and Back restores within 0 px. rowselect.js `barFact()` sets the selection bar's fact from `#page-body` only, on every render; `htmx:beforeSwap` of `#page-body` drops it, and `htmx:historyRestore` takes the ticks back from the restored rows (`data-state="selected"`), so a page put back mid-selection shows its bar, count and fact together (before, its bar showed with an empty selection). `--bulk-bar-h` is 52px (bars keep their geometry at any text size), and `[data-selection-bar]`'s bottom and height are the bulk bar's tokens (rowselect.templ's `bottom-6`/`max-md:bottom-[calc(...)]` and rowselect.go's `h-[3.25rem]` are gone; the allowlist's V8 ratchet for rowselect.go went with it). **Select lists:** Collections' title link carries `data-row-link`, so `--select-pass` makes all 60 row links `pointer-events: none` and a tap on "Isekai" toggles its row on `/library/collections`; `[data-select-scope] [data-select-mark]::before` is a centred `--hit-min` square (an item row's mark is `position: relative`; settings and import-list marks were already positioned; the library grid's mark is in no select scope), and Channels' circle takes `z-index: 2` while selecting from 48rem too, as a phone's did, so its checkbox's 44 region is its own: small-touch-target on phone-app Collections 18 to 0, Import Lists 4 to 0, Indexers 5 to 0, tablet Channels 14 to 0. Import Lists and Settings lists have no unhooked row link. **Select All:** `views.selectAllCapsule` (datatable.templ, the vendored button with `data-glass="capsule"`, Control 600, `--toolbar-ctl-h`) stands right before Done in every rowselect table's `[data-select-bar]`; setSelecting unhides it, `capsules()` flips "Select All"/"Deselect All", and `selectAll()` marks the rows within a screen of the view in the frame and the rest 60 a frame (a `pass` counter drops a stale run). `selectHead` keeps its signature for its callers but draws only the label, sr-only, so no head holds a control. 105x44 on phone-app and tablet, 5 of 5 points at 21 px land on it, no row circle under it, 14 of 14 ticked at the tap, Escape is Done with focus on the toggle; Manage Albums shows the same capsule. **The lifted hub row** fills with `--platter-solid` (alpha 0.68 before, 1 after; the 5 points across it land on it); hubs.js already slid the passed rows by the lifted row's height (phone-app -78, desktop -52), and under reduced motion it now moves none of them. **Season rows** wrap their subtitle by parts at every width (`flex flex-wrap`, the badge `max-w-full whitespace-normal`): phone-small rows 79 to 99 with "Searched: 112 approved" whole (it was cut to "112 app…" by the line's ellipsis), phone-app 79 and 79, tablet 66. **expandTrigger** uses `disclosureTrigger` (aria-controls closed and open; boost.js keeps it after a close) and `[data-expand-row]` takes the first cell's inline padding with no side border: "Hide editions" at the cell's text x (it was 5 px in). Collections' counts go through `countOf`. Guards: `ui/footbar_test.go` (`TestFocusIsNeverUnderAFootBar`, `TestSelectAllIsNeverInAHiddenHead`, `TestAListRowNeverNavigatesWhileSelecting`), each falsified on the copy. Evidence and scripts in the round's `rounds/r4/fix-R4-content-B5/` (focus.js, sel.js, away.js, toast.js, coll.js, inv.js, pe.js, drag.js, rows.js, jumps.js).

**The shell: the toggles keep the focus, the tablet's drawer is modal, strips never scroll the page, facts before first paint, a top row that holds at any text size (2026-12-13, round 4, content-B4).** Style guide §4.3 (the Sidebar row, "The whole family", "A strip never scrolls the page", the tablet's drawer, Navigation's facts) and §4.4 (`--search-w`). (1) R4-shell-nav-4: "Hide the sidebar" left the focus on `<body>` (2/2). shell.js `syncSidebar`, a MutationObserver on the sidebar's `data-state`, moves it to the toolbar's "Show the sidebar" and back (`[data-sidebar-hide]`, new); Ctrl+B does so only from the sidebar or a toggle (a capture keydown records where the focus was). (2) R4-lens-input-2 (and R4-shell-nav-3): the drawer took no focus, Tab went to the page behind, the trigger had no state and a 600 px wheel over the scrim scrolled the page 600. The tablet bar's trigger (`[data-drawer-trigger]`) carries `aria-controls="app-sidebar"` and `aria-expanded`; opening the drawer marks `#app-sidebar` `role=dialog aria-modal=true aria-label=Sidebar`, calls modal.js's `clustarr.modal.hold(panel)` (inert, Tab cycle, scroll lock: no second mechanism) and focuses the `aria-current` row; closing releases and gives the focus to the trigger, or to `#page-body` when a row's navigation closed it (`hideOverlay(true)` on the settle; the flag is read in the observer's task, which runs after the settle's listeners). `#app-sidebar [data-slot=sidebar-content]` is `overscroll-behavior: contain`. (3) R4-carried-content-B3-regression-1: the rows were already 44 at 100%; the flagged 36-tall controls were the top tabs and the page behind the open drawer, which the kit no longer sees once the page is inert. A coarse pointer's sidebar row is `min-height: var(--bar-hit)` so it stays 44 under 100%. (4) R4-carried-review-726-3: `revealStrip` sets the strip's own `scrollLeft` (centred, clamped, whole), never `scrollIntoView`; livetv.js's microtask re-scroll after `htmx:historyRestore` is gone. (5) R4-carried-content-B4-regression-1: reproduced in 1 of 4 and 1 of 3 cold private loads on phone-app (a frame with the hero laid out at 467 and no `data-with-*` on `<html>`, then 559 when the script at the body's end ran). `views.Shell` is now a Go function (`ui/views/shell_facts.go`) that renders the page first and writes every geometry fact on `<html>` (`shellFacts`: the Chrome for back, strip, library and the empty row; the page's markup, by the script's own attribute names, for hero, head actions, search home and the foot bar); the templ is `shellPage`. On desktop Channels the server's `data-with-page-bar` is cleared once livetv.js moves the bar into the top row (the server cannot know the width; only the page's foot padding reads it). (6) R4-lens-input-6, R4-carried-lens-input-7: at 150% the phone's Back circle (rem `size-11`) and the library's actions (rem `size-9`, `size-11`, `--toolbar-gap` .75rem) grew into each other, at 200% the group ran off the leading edge (Select at x −120), and the wide field's `min-width: 18rem` kept it under the desktop group. The back circle is `--toolbar-ctl-h` with a `--bar-icon` glyph; the library toolbar maps `--ctl-h`, `--ctl-icon*`, `--hit-min` to the bar tokens under 64rem and its menus and Select are `--bar-btn` (36px, new) at every width; `--toolbar-gap` is 12px; `--search-w`'s floor is 160px (`clamp(160px, 40%, 512px)`, touch `45%, 576px`) and the field's `min-width` 160px; the tablet bar's trigger reads `--ctl-h: var(--toolbar-ctl-h)` (its min size was rem, 66 at 150%); the title is `flex: 1 1 auto; min-width: 0`, the back and the trailing group `flex: none`; the back capsule's label is `--fs-bar-label`. At 100% the field narrows only where 40% of the row is under 288 (1024 to about 1056 px with the sidebar open). Guard: `TestShellFactsAreServerRendered` (a movie hero, a series, a season, a library tab, two settings lists, Activity, Dashboard; the server's facts equal the script's selectors read over the same page, on `<html>` before `<head>`; falsified by dropping the hero fact). Proved on a private build (scratchpad `rounds/r4/fix-R4-content-B4`: nav.js, drawer2.js, back.js, back2.js, strip.js, paint.js, facts.js, toprow.js against 8300): desktop and tablet-land Hide → Show focused with a ring and back, Ctrl+B from a poster leaves it there twice; tablet Enter → `aria-expanded=true`, focus on the Dashboard row, `#page-body` inert, 30 Tabs 0 outside, wheel 600 → scrollY 0, Escape → trigger, nothing inert; a row press (touch and Enter) navigates with the focus on `#page-body` and 0 inert; open drawer invariants [] and rows 44; desktop never inert, phone-app no drawer; Back 1500 px restored 5/5 on Transcodes, Channels (sheet and tab bar), Downloads, Markers and Collections, the lit segment whole on phone-app, phone-small and tablet; 8/8 cold loads each on the anime series (phone-app) and A Bona Fide Killer (desktop): hero varies 0 px, CLS 0, facts at the first hero frame equal those at 3 s; 104 page loads with server facts equal to the script's but desktop Channels' page bar; Movies → item → Back equals a cold load; top row 36 cases at 100/125/150/200% 0 overlaps and 0 past the gutter (base: 14 failing), 100% rects 0 differences against 8300.

**Hotfix: Back after a drawer row's navigation left a dead page; a restored page's drawer was not modal (2026-12-13, round 4 hotfix of content-B4).** htmx's history element is `<body>`, and its snapshot is taken before a row's navigation settles, so it carried the drawer's hold (13 `inert` children, `#app-sidebar` `role=dialog aria-modal`, the trigger's `aria-expanded=true`). Back restored that page with nothing open to release it: nothing could be pressed, Escape did nothing, only a reload cleared it (tablet, touch and keyboard; the verifier's `a4.js`). The restore also replaced the sidebar, so `syncSidebar`'s MutationObserver watched a detached element and a drawer opened on a restored page was not modal. shell.js now closes a held drawer synchronously at `htmx:beforeHistorySave` (`hideOverlay(true)` then `syncSidebar()`: the saved page is the page without it), re-watches the sidebar at `htmx:historyRestore` (`watchSidebar`), and sheds a stale dialog role and `aria-expanded` from a snapshot saved before the fix. Guard: `TestShellDrawerHoldNeverSnapshotted` (`ui/style_guard_test.go`, falsified against round 4's shell.js). Proved on a private build (scratchpad `rounds/r4/hotfix/a4b.js`, tablet, touch and Enter, two cycles each): Back and Forward leave no `inert` except the library's `#page-keep`, `role` null, `aria-expanded=false`, invariants []; a drawer reopened on the restored page is modal again (12 inert, `role=dialog`, focus on the row); Escape releases it; the page takes a press.

**Settings forms, round 5 (2026-12-14, R5-overlay-B3; R5-settings-3, -4, -5, -6, -7, R5-collections-users-4).** A control is entered as its data is: `forms.Entry` (ui/forms/entry.go) gives each text control its keyboard (technical fields `autocapitalize=none`, `autocorrect=off`, `spellcheck=false`; `type=url` for a full address; `inputmode` numeric, decimal or url; prose such as a channel's Name and Group keeps the defaults, `forms.prose`) and its check before submit (the schema's own `Pattern` through `forms.HTMLPattern`, else the name, root path, cron and duration rules, each with its `data-invalid-message`; settings.js already reads `validity`). The pattern attribute is compiled by the browser with the `v` flag: a class's `-`, `|`, brackets and braces must be escaped, so never hand a raw CRD pattern to the attribute and never write `[a-z0-9-]`. A group's Help and Footer are `<p data-section-footer>` after the platter, inside the collapsible content (no `card-description`, nothing inside `card-content`); a footer that explains one field is that field's help (`help.go`). A map row is a platter row (padding .5rem, the group's hairline) with columns named by `Kind.MapLabels` (`Kind` and `Folder` for category folders); after Add the row is scrolled into view, then focused. An Edit sheet's subtitle is its record's name. Guards: `TestSettingsFieldsAskForTheKeyboardOfTheirData`, `TestSettingsRulesTheFormStatesAreCheckedBeforeSubmit`, `TestSettingsHelpAndFootersStandUnderTheirPlatter`, `TestSettingsMapRowsAreRowsWithNamedColumns`, `TestSettingsEditSheetNamesItsRecord` (ui/settings_sheet_test.go), `TestEntryPatternsFollowTheSchema` and `TestHTMLPattern` (ui/forms). The URL keyboard and the absence of autocapitalisation are read from the markup: the on-screen keyboard needs a device.

**The member search searches, the kind switch keeps the focus, Add Channels holds its frame, invite fields say what empty means (2026-12-14, round 5, overlay-B4; R5-collections-users-3, R5-add-flow-2, -6, R5-livetv-4, R5-collections-users-5).** Style guide §4.5.4 (Add New, "Other bottom surfaces"). (1) R5-collections-users-3: the "no request" was the probes', not the field's: `s.settle(1500)` returns at once when nothing is in flight, so a fill read the hits before the 300 ms delay ran (on 8300 a fill and a 2 s wait sent `GET …/members?itemType=movie&q=alien&focus=` and drew "No Matches for “alien”", which is true of the library). What was missing was the search field's behaviour: `memberSearchAttrs` (collections.templ) is `input delay:300ms, search` (no `changed`: a filtered empty value leaves htmx's last value behind, and the same query typed again asked nothing), `hx-params="q"` (the editor's inherited `focus` stays home), `hx-sync="this:replace"`, and three constant `hx-on` handlers through `templ.JSUnsafeFuncCall` (templ replaces a plain string in an event-handler attribute): `config-request` cancels an emptied field's request, after the sync has dropped one in flight, and clears the answer; `before-request`/`after-request` set and clear `aria-busy` on `#collection-member-hits`. The vendored Spinner (16, `--label-2`) stands in `[data-member-pending]`, after the hits in the source for the sibling rule and `order-first` on screen, so it shows above the last answer, which stays until the new one lands; "No titles yet." hides while one is on its way. htmx logs an aborted request (`htmx:sendAbort`, `htmx:afterRequest`) as a console error: that is replace doing its job. (2) R5-add-flow-2: the toggles carry `id="add-kind-<k>"` (`views.AddKindToggleID`), htmx sends it as `HX-Trigger`, and `handleAddPage` renders that page with `autofocus` on the chosen toggle instead of the field (`AddPageData.Switched`; `Vary: HX-Trigger`). Focus restoration by id alone loses: shell.js focuses `#page-body` at the pushed swap's `afterSwap`, and htmx focuses `[autofocus]` later, as it settles. (3) R5-add-flow-6, not a bug: the hit's sheet is portalled to `<body>`, its overlay (80) above the docked sidebar (40); `elementFromPoint(100,300)` is the overlay, the sidebar clip's mean luma 46.0 → 25.2 (0.55, as the settings and movie sheets), max 135, and a press on Anime closes the sheet at `/library/tv/add?q=breaking`. The 0.45 scrim leaves white text at light gray, which read as bright. (4) R5-livetv-4: `[data-slot=dialog-content][data-form-dialog][data-inspector-sheet]` takes a fixed height in each sheet width (input.css, three attributes over modal.css, which loads after). (5) R5-collections-users-5: Uses reads "Any number" and Access for "No end", their help "How many people may join." and "From joining.". Guards: `TestMemberSearchIsWiredAsASearchField`, `TestAddBooksOffersAnAuthorOrAStandaloneBook` (the switch's autofocus and HX-Trigger), `TestInviteOptionalFieldsSayWhatEmptyMeans`. Proved on a private build (scratchpad `rounds/r5/fix-R5-overlay-B4`: mem-check.js, kind.js, arrive.js, addch.js, scrim-after.js, filt.js): member search on desktop and phone-app one GET 304-314 ms after each fill, "No Matches for “qzqz”" after alien, cleared 0 requests and "No titles yet.", a 2 s hold `aria-busy=true` with the Spinner shown above the kept answer, a retype replacing it, a clear in flight leaving no answer, Holds Shows `itemType=show`; desktop Enter on Book then Author 3/3 focus the pressed toggle with `:focus-visible` and one search each, phone-app tap 3/3 a BUTTON without a ring, cold load and an arrival from the Books page focus the field, Back restores the field's focus; Add Channels phone-app 3/3 private top 76 and height 790 from the first resting frame through the list's landing, 0 px of top change at rest, CLS 0 (8300: 364/502 then 76/790, CLS 0.3291 2/2), phone top 14 height 738, 700x380 the card 8/8, 700x900 640 tall, phone-land (874 wide, so the trailing panel) and tablet unchanged, Filter and Edit Channel CLS 0.

**modal.js's layer state is one machine: a layer never opens inert, the focus never rests on `<body>`, Escape and Back peel one layer, one press is one open, a busy opener swallows presses (2026-12-14, round 5, overlay-B1).** Style guide §4.5.4 (Presenting, Closing, Focus on open, Focus on close). **The Delete alert's second open (R5-lens-input-2), and the Definition picker's `<body>` (R5-settings-1), were one cause:** `modality()` sets `inert` on every `<body>` child but the top layer's portal, and takes it back only after the layers' running transitions end. The layout's `#confirm` alert is a `<body>` child once it has opened, so the next sheet's modality made it inert; its next open ran while it was still inert, so the vendored focus manager (a rAF later) could not focus into it, and the deferred pass then inerted the sheet under the focused Delete (`<body>`, 4 of 4 on desktop). The picker opening in the form sheet's portal while the pending frame held the top was the same story (`<body>` in 3 of 6). Now `unblock(top)` takes back, in the open's own microtask, any inert modal.js set on the topmost layer's root or its ancestors; only the rest waits for the motion. The backstop is `guardFocus`: a focus that falls to `<body>` while a layer is open (focusout with no relatedTarget, a swap or settle, an applied modality) goes, in the next frame, to a pointer screen's `[autofocus]` search, else the layer (tabindex -1, no ring). It waits while a layer is opening (`opens`), because pre-empting the open's focus manager left the region's `data-modal-fresh` up, and that made a person's first tap into a field hand the focus back to the sheet. **Escape** (window, capture, trusted) with the focus outside the topmost layer and no pop-up open goes to that layer's own close request (`templ.dialog.toggle`, so a changed guarded form asks): with the focus on `<body>` both document dismissals had closed. **Back with a pop-up over a layer** (R5-lens-chaos-1): shell.js's popstate listener closes every pop-up by its Escape and runs before htmx's `onpopstate`, which modal.js wraps (a capture listener on window did not run first, measured). So the layer observer notes a select or menu that closes (`noteShut`, kept for the rest of its task), `handlePop` peels it (`peel`: its own Escape if still open), and the layer's entry is put back (`repush`, or `rehash` for the region's `#modal=`), with no dirty guard; a one-step Back only. **One press, one open** (R5-lens-chaos-2): `open()` folds the same URL while it is on its way or its sheet is up (a cancel clears `st.pending`), and the region's baseline is retaken after every settle until `st.touched` (a trusted input, change or key in a field). The phone's double activation had landed a second form after the first's baseline, with switches unset, and Escape asked "Discard changes?" (4 of 4). **A busy opener swallows presses** (R5-livetv-5): `[data-opening]` loses `pointer-events: none` (modal.css), and `swallow` (window capture: pointerdown, mousedown, click) ends any press inside one, so a double-click's second click no longer reaches Channels' row link (Edit Channel, 9 of 9). A click with `detail > 1` on a scrim is no dismissal attempt (at 150 ms the second click landed on the rising sheet's scrim and closed it, or on the frame and cancelled it). **The home is the opener whose request landed** (R5-livetv-6): `openerFor` takes `pend.opener` (its `home()`) for a fetched dialog sheet, so tile A then tile B goes home to B, a script's click too (`<body>` 3 of 3 before). **Channels' Edit Channel link** carries `data-opening-face="row"`, which `face()` honours: the `tr` reads .45 by the first frame, the link keeps opacity 1 and its ring (R5-carried-review-00e-8). **SheetPending** loses its tw-animate classes, and input.css loses the two `animation: none` lines that only cancelled them; the frame enters by its `@starting-style` transition (a transform transition, no animation, phone-app). Not changed, reported instead: the carried copies in layout.templ (`html[data-with-dialog]` for alerts), the selection bar under a sheet (content-B5's), and style_guard C1/V8 (content-B5's, from round 4). Guards: `TestModalJSLayerStateIsOneMachine` (`ui/sheet_presenting_test.go`) and the busy-look lines of `TestPresentingCoversEverySheetRegion` (`ui/views/modal_test.go`). Proved in a private build (scratchpad `rounds/r5/fix-R5-overlay-B1`, before on 8300 and after on 8350): acc1.js, the alert 5 of 5 on downloadclients and indexers, Escape then Delete then the Edit row (before 1 of 3); esc0.js, Escape after a blur closes the alert alone, and with the rule removed both close; acc4.js, the Definition picker 0 `<body>` samples in 219 with the search at 1.5 s 6 of 6 (before 83 samples, 3 of 6, Escape on the trigger 0 of 6), and the phone's container 5 of 5; acc6.js, Back over a select 3 of 3 on phone-app, tablet and desktop, clean and changed (before 0 of 2); dbl.js, 0 of 5 failures at 30 ms on phone-app and 0 of 15 at 25, 60 and 150 ms on tablet and on desktop (before 3 of 3); acc10.js, Live TV double-clicks 18 of 18 with one picker and no Edit Channel (before 0 of 18), the `tr` at .45 3 of 3 on desktop and phone-app (before 0 of 3), the search focus 6 of 6 with the Guide Channel value selected whole; acc11.js, the guide race home on B 3 of 3 (before 0 of 3); acc3.js, acc8.js and replay.js, the siblings and the Back set unchanged.

**Library grids keep the place, select restyles less, the tilt only under a moving pointer, a finger-wide index, honest nouns, one Tab per card (2026-12-14, round 5, content-B3; R5-grids-video-1, -2, -3, R5-grids-other-1, -4, -5, -6, R5-carried-review-00e-6, -9, R5-carried-content-B1-copies).** Style guide §4.5.1 (the count, two-line titles), §4.5.3 (select's cost, one Tab stop, "N Selected", the bulk bar's hooks), §4.5.8 (a short grid has no index, the coarse letter, keeping the place), §9a.3. (1) A poster size, Show Details, a resize or a rotation lost the reader's card (0 of 16 held): library.js takes the first card at or below the chrome's foot and its offset (`readerPlace`, a bisection) before the change and puts it back after, in the same task and then each frame until three frames are still. One frame was not enough: content-visibility's remembered size keeps a card drawn at the old width at that size while it is skipped, and it is laid out again a frame or two later (500 px on a desktop's Small). The card stays the reader's while it has not moved, or Large, Small, Medium hands the place to a row-mate each time (833 px off by the fourth). Measured 16 of 16 within 1 px (desktop Movies from 20000, desktop TV, tablet TV, phone-app TV), a tablet's rotation both ways at the same offset under the chrome's foot (the toolbar leaves the top bar's row in landscape), the top kept at 0, mid-fill 4 of 4. (2) Select's toggle restyled 4,387 elements: 2,712 of them because two `:has()` arguments named `role` and `aria-checked` (the filter chip's checkbox and a table cell's Tailwind `[&:has([role=checkbox])]:pr-0`, now `@source not inline` with a hook rule), so the 1,296 link writes re-checked every card; now `TestNoHasArgumentNamesRoleOrAriaChecked`. The rest is not mine to fix: `html[data-with-bulk-bar]` changes `<html>`'s `--foot-clear` and `scroll-padding-bottom`, and any change to the root's computed style (an unused custom property, a non-inherited property) restyles the document and re-attaches the content-visibility cards, about 4,300 elements; deleting those three rules through the CSSOM took the toggle to 548. A grid-level reset of `--foot-clear` does not shield it. The fix is a root fact that does not change at the toggle (B5's and B2's rules). (3) The 3D tilt keys on `[data-parallax][data-tilting]` (parallax.js, a moving pointer), not `:hover`: a still pointer under a wheel made 1 art 3D at most, not every card passing under it. (4) On `(pointer: coarse)` from 64rem a letter's hit is 44 wide by a `::before`; the drag thumb stands over the letter at the scroll's place and keeps its own hit. (5) Books counted 11 authors; the count is `countPhrase` (views, `countOf` per kind, joined) and library.js's twin reads the manifest's card ids. (6) Kept for the next round: a Sort moves the scroll from 8000 to about 1,970 on this build and on the one before.

**Item pages say provider text as prose, a failed delete in plain words, a book's whole menu, a full-bleed hero, rings inside full-bleed rows (2026-12-14, round 5, content-B4; R5-item-other-1, -2, -3, R5-item-video-1, -4, R5-lens-input-1, R5-collections-users-1, R5-carried-review-00e-7, R5-carried-content-B3-copies, R5-carried-content-B5-copies, R5-add-flow-3, -4).** Style guide §4.5.4 (Add New), §4.6 (landscape iPhone), §7.1, §13 item 2. (1) R5-item-other-2: ComicVine's overview is HTML, and the comic, issue and issue-page views drew it as text (`<p><a data-ref-id=…>`). `providerText` (ui/providertext.go, x/net/html's tokenizer) keeps the text, unescapes entities, ends a paragraph at a block element or `<br>`, drops script and style, and joins paragraphs with a blank line; `providerOverview` draws each as its own `<p>` inside `[data-overview]`, which keeps its three-line clamp. (2) R5-item-other-3: a failed delete drew `Delete failed: librarydelete: refused: folder …` in the Status fact and pushed the grid out. Now every item page's Status says "Delete Failed" with the fail dot (`statusDot`), a `--label-2` footnote (`deleteNote`: a folder refusal reads "Its folder also holds another item's files, so nothing was deleted.", anything else "The files could not be deleted."), and Retry and Cancel on their own line at the content button size (`deleteState`, delete.templ); the raw error is never rendered; `[data-info-grid] dd` takes `min-width: 0; overflow-wrap: anywhere`. (3) R5-item-other-1: an author's book showed four circles and no menu; `bookXToolbar` gives it Search, Preview Rename…, Rename Author's Files (the author's rename routes, since a book's files move with its author's) and Edit… (`Editable` is the kind's; the sheet says the profile and folder are the author's). **Delete is not offered**: librarydelete refuses an author's book ("an author's book is deleted with its author", app/import/controller/librarydelete/kinds.go), a server change outside the ui. (4) R5-item-video-1: in landscape the hero's negative margin was the gutter alone, so the art stopped 62 px short of each edge; `[data-hero]` now takes `--sal`/`--sar` into its margins (phone-land hero 0–874, art to 874, the tv luma at x 811/814 163/168, was 189/7). (5) R5-item-video-4: a season search that approved nothing read "0 approved" in green; `SearchedLabel`/`seasonSearchTone` take the approved count and say "Searched: None approved" in `--label-2`. (6) R5-lens-input-1: a settings list's card, an Import Lists card link and a season row had no visible ring (the outline was clipped by the full-bleed edge); they ring inside at -2px on the row (`:has` on the card itself, the cheap form). (7) R5-collections-users-1: a collection title's `data-row-link` floated it over the row's art; it is `data-row-open`. (8) R5-carried-review-00e-7: Manage Albums, a settings section's title and an episode's Other Titles use `disclosureTrigger(ctx)` with a stable Collapsible ID, so a closed disclosure names its panel. (9) Copies: episode rows read their container through `episodeRowIn` on the episode page, the episode list and bulk rows; Live TV's counts through `countOf`; a Manage row's search circle passes the press through in Select (`--select-pass`). (10) R5-add-flow-3, -4: below two characters Add New asks nothing and changes nothing (the trigger's filter is `target.value.trim().length>1`; the hint paragraph `data-add-prompt` is gone, the invitation stays), and the field says "Search for an artist by name", "… an author by name", else "by title". Guards: `TestProviderTextIsPlainProse`, ui/views `item_words_internal_test.go` (singular counts, the season outcome, the plain delete words, `Paragraphs`, Add's words, `TestAClosedDisclosureNamesItsPanel`, falsified by reverting Manage Albums' trigger), and the updated delete, album, book page, footbar and add tests. Proved on a private build (scratchpad `rounds/r5/fix-R5-content-B4`: probe.js, probe2.js, shot.js; before on 8300, after on 8357): no `<` or `data-ref-id` in a comic overview; Delete Failed with no leak, the Status column's right edge 742 within 766; Retry and Cancel 28 tall on desktop and 36 on touch with a 44 hit; the book's menu on desktop, tablet and phone-app; the hero's other devices unchanged; Abyss's Season 1 not green; collections 0 of 60 titles floating on three devices and Select's press marking, not navigating; Add 0 requests after one character; every settings list and the season row ring on four sides by keyboard and none by pointer; Manage Albums' search circle 0 POSTs in Select. Left to their owners: settings_form.templ's section Collapsible has no stable ID (overlay-B3), the V8 count for library.templ in style_allowlist.txt (content-B3), issue rows' title links are 21×20 on a tablet.

**Back returns to the place, nothing transient rides into history, and the tablet drawer sits in the safe area (2026-12-14, round 5, content-B1; R5-item-other-4, R5-carried-carried-review-726-3, R5-activity-dashboard-1, R5-shell-nav-2, -3, -4, R5-lens-input-3, R5-lens-bottom-3, R5-lens-motion-2, R5-carried-content-B5-regression-1).** One owner of Back's scroll (shell.js): an entry's scroll is `history.state.pageScroll`, written at the press that leaves the page (capture pointerdown/click/Enter on a link or form in `#page-body`, else a navigation's `htmx:beforeRequest`), carried through htmx's `{htmx: true}` replaceState by a wrapper (only that write, only for the same URL), and applied by `holdScroll` in `htmx:historyRestore`, in the restore's own task and again on every frame and after htmx's own timeout scroll, until it holds, 1,500 ms or the reader scrolls (wheel, touchstart, keydown, a scrollbar press); a library tab with `libraryScroll` is library.js's. Measured on the private build: item, strip, list and `?tab=` pages come back at the left scroll from the first frame that shows them (desktop and phone-app, 3/3 to 5/5; the 1-frame 0 before htmx's timeout and the `?tab=` 0 are gone), Channels with livetv.js's hold beside it does not fight (1500, 2420), kept Movies and TV 6000 on phone-app and desktop and after a cold reload. QA's 820-to-180 artist case was the harness: Playwright scrolled the off-screen 'Hella Greedy' tile into view (180) before its pointerdown, and Back returned there; a visible link from 820 returns 820. find.js closes its results (aria-expanded false, no options, the count emptied, a find in flight aborted) at `htmx:beforeHistorySave`, at a leaving `#page-body` `htmx:beforeSwap` (capture, before library.js's keepPage) and at a restore: Dashboard, Movies and TV 8/8 closed after Back (the kept tab also kept a stale "10 results" count before). The drawer closes at the same capture beforeSwap, and a restore drops a hold whose page took no snapshot (`hx-history="false"`: Guide, Channels, a library tab gave no beforeHistorySave, so the detached panel kept the body's scroll lock: that was chaos seed 11's stuck-scroll-lock, 0 violations after, 2/2) and strips an inert no layer explains from `#app-tabbar`, `#app-nav`, `#header-find`. The Search circle opens the drawer through `clustarr.openDrawer(input, circle)`: the caret in the drawer's field, Escape back to the circle. feedback.js ties the line to its xhr (`htmx:beforeSend`, `loadend`; navcache.js's answered request now raises loadend), ends it at a popstate with no `#page-body` request on the wire and at a restore unless a request is still on the wire: 0 of 40 stuck on desktop and on phone-app at 150-400 ms, was 7 of 12. The drawer (48-64rem): padding `sat+8 / 8 / 8 / sal+8`, width `--sidebar-width + --sal`, footer `padding-bottom: max(.5rem, --sab)`; open `--dur-4`, close `--dur-3` on `--ease-sheet` (phone-land panel left 70, tablet-app top 32, the Settings row 8 clear of the band). Guard: `TestBackOwnsItsScrollAndCarriesNothingTransient`, `TestTabletDrawerKeepsTheSafeAreaAndTheSheetsMotion` (ui/back_history_test.go).

**Live TV: a Guide right from its first frame and after Back, a Channels Name column that takes the room, the foot bars' leftovers (2026-12-14, round 5, content-B5; R5-livetv-1, -2, -3, R5-lens-motion-1, R5-carried-review-00e-1, -2, -4, -5, -10, -11).** The guide is placed before it is painted: guide.js is a parser-blocking head library (`views/build.go`, headLibraries) and the guide's markup ends with an inline `clustarr.guide.place(...)` that localises the hours and times, sets the now line and scrolls to Now (or to the place Back remembers) before the first frame; until then `[data-guide]:not([data-guide-placed])` keeps the scroller and the hour strip hidden. The same placer runs on `htmx:afterSwap` and `htmx:historyRestore` (a Back with `hx-history=false` is a server reload whose swap fires neither afterSwap nor afterSettle). Back's place is `history.state.guideScrollLeft`, written 150 ms after a scroll and before every history update, kept across htmx's own `replaceState({htmx:true})` by a wrapper that merges it in (the shell.js pageScroll pattern); a guide left at Now drops the key so Back lands at the new Now. A programme straddling the leading edge whose sticky text runs past its end fades over its last 24 px (`[data-programme][data-overrun]`); the text's width is the title's scrollWidth plus its pills and the sub and time lines' Range width (those lines are cell-wide blocks: their scrollWidth is the cell's). Channels' rows-pending stand-in is one `<td>` (`width: 100cqw`), never a `colspan` past the head's visible cells: under `table-layout: fixed` Chrome made one phantom auto column per extra span and the Name column fell to 75 px; Plex now drops below 80rem (`@7xl/table`). On wide screens Channels' search bar is placed by the theme alone (`[data-page-search-home] > form[data-page-search]`, fixed in the top row, `--search-x` from the sidebar's state) instead of being moved into `[data-search-slot]` by livetv.js after first paint; with the sidebar collapsed every capsule leads by `--search-lead` and clears the reopen circle by 12. `--bottom-bar-bottom` is the bottom bar's foot, used by the bar and by `--foot-clear`; the dialog and pending-sheet visibility rules hide `[data-selection-bar]` too. Increase Contrast's field edge leaves the search capsules and the inside of an input group alone and composes with the focus halo instead of replacing it. Proved in a browser: rounds/r5/fix-R5-content-B5 (cold.js, back2.js, chan5.js, geo2.js, film.js, contrast2.js, selbar.js, fade4.js).

**Popups hold the page on touch, toasts stand in the safe area and fade at a layer, a sheet's frame holds at its error, a poll never closes an open float (2026-12-14, round 5, overlay-B2; R5-lens-bottom-1, R5-lens-bottom-4, R5-carried-overlay-B2-regression-1, R5-add-flow-1, R5-activity-dashboard-2).** Style guide §4.5.4 ("Its frame holds"), §4.6 (toasts), §5.9. **The lock** (`ui/assets/js/portals.js`): the vendored `anchoredPopup(enabled, touchOpen, …)` skips the lock for a touch open unless the popup is nearly full width, so menus, selects and context menus left the page free and a swipe beside one scrolled it 335 to 1,159 px while closing it; the wrap calls it with `touchOpen = false`, and a coarse pointer's popover takes `scrollLock.acquire(trigger)` while its popup is `data-open` (one MutationObserver on `data-open`, one on `<body>`'s children for a portal removed open). Locking was not enough: the swipe that closes the popup released the lock mid-gesture (a menu's backdrop leaves the document with the close, so its `touchend` never reaches `document`), and a lock let go at the lift gave the fling 10 to 12 px. A release asked for while a finger is down waits for the lift (heard on the document and on the touch's own target) and 150 ms more; every listener is passive and nothing calls `preventDefault`, so the long-press menu still consumes its lift. phone-app, phone and tablet-app: Sort, a downloads row '…', the Guide's select, a poster's long-press menu and (tablet-app) the Details popover, scroll moved 0 in 14 of 14 (before 35 to 656); overflow restored, CLS 0; long-press open after the lift 6 of 6; desktop's popover still closes on a wheel 3 of 3. **Toasts:** from 48rem `bottom: max(1rem, sab + .5rem, foot-clear + 12px)`, `right: max(1rem, sar + .5rem)` at every width and `left: max(1rem, sal + .5rem)` under 40rem: phone-land 70/29 (was 16/16, 5 px in the indicator), tablet-app 16/28, desktop 16/16, phone-app and phone 12 above the tab bar, tablet 12 above the bulk bar. **A toast closed by a layer** is marked `data-layer-dismissed` with its computed transform (`--toast-held-transform`) and fades over `--dur-1` (reduced motion too, outranking the 1ms guard); the layer's fact had also moved `--foot-clear` to `--sab` under it, which dropped it 46 px, so feedback.js notes the viewport's `bottom` while a toast shows and no layer is up (at `toast.add`, a foot bar's fact, a resize) and holds it inline (`data-foot-held`) until the dismissed toasts have gone. phone-app Unmonitor then Edit…: top moved 0 (was 702 → 891 at opacity 1), opacity ≤ .05 at 42 to 60 ms and gone at 95 to 124 ms, 4 of 4 with one under reduced motion; a toast left alone keeps its slide; one raised over the Edit sheet stands 46 (sab + 12) above the foot. **The held frame** (feedback.js `holdFrame`): before an open sheet's `[data-sheet-error]`/`[data-add-error]` fills (a `htmx:beforeSwap` into the slot, `ownFailure`, `sheetFailure`) the dialog-content takes its laid-out height inline (`data-frame-held`; `offsetHeight` when a transform scales it), the body scrolls to the top smoothly (at once under reduced motion); `dialog-close` and the next `dialog-open-change` let it go. Add New on phone-app: top 182 → 182 and the Add verb unmoved, 3 of 3 (was 182 → 76), desktop bar unmoved 2 of 2, movie Edit and Add Root Folder unmoved, every reopen at its content height. modal.js's own `scrollTop = 0` for a retargeted FormError (another batch's file) is still instant. **The poll** (dashboard.js): a `[data-list-poller]` answer that lands while a dropdown, popover or context menu is open is dropped at `htmx:beforeSwap` (`shouldSwap = false`, so no oob swap and no portal removal), and two observers (one `observe()` per target: a second call on one target replaces the first's options, which first hid the close) trigger one `dashboard:page` 150 ms after the last float closes. Desktop, phone-app and tablet menus and desktop and phone-app popovers stayed open with the focus in them, 5 of 5; one request 156 to 159 ms after the close; with no float the held answer swaps; the Dashboard's summary the same. Guards: `ui/portals_test.go` (`TestAnOpenPopupNeverLetsATouchScrollThePage`, `TestAToastNeverLeavesTheSafeArea`, `TestAToastClosedByALayerNeverSlidesOverIt`, `TestASheetFrameHoldsWhenItsErrorSlotFills`), `ui/activity_test.go` (`TestActivityPollAnswerNeverClosesAnOpenFloat`). Not proved here: WebKit's chaining of the dismissing swipe under the lock (needs an iPhone), and Interactive Search's grab over its sheet (the read-only proxy refuses the search's POST, so the sheet never opens). Scripts and before/after: rounds/r5/fix-R5-overlay-B2 (lock.js, guide.js, sib.js, sib2.js, toast.js, toast2.js, fade.js, add.js, frame2.js, poll.js).

**The shell's chrome and Activity: a kept tab costs nothing, a poll morphs only the shown panel, the chrome is opaque under Reduce Transparency, words not enums, whole-number ticks, Library's children, the top row at 320 and the skip link (2026-12-14, round 5, content-B2; R5-item-video-3, R5-activity-dashboard-3, R5-item-video-2, R5-activity-dashboard-6, R5-activity-dashboard-7, R5-collections-users-2, R5-lens-chaos-3, R5-carried-content-B4-copies, R5-carried-review-00e-3).** Style guide §4.3 ("Glyphs and paddings in px too", "The row at 320"), §9.6, §13 item 9. **The kept tab**: lens.js finds a group under its own root (`ROOTS`/`SCOPED`: `#app-sidebar`, `#page-body`'s strip or top tabs, `#app-tabbar > nav`), never `document`, and dashboard.js's watchers (`watchCharts`, `watchTabs`, `hideReadouts`, the click and request handlers) return at once off the Dashboard and Activity (`onPage()`) and query under `#page-body`, so `#page-keep`'s ~21k nodes are never walked: a QSA wrapper counts 0 kept hits; the Movies→Dashboard swap's dashboard.js time fell from 94 to 10 ms (watchTabs 68 → 5); lens.js's ~33 ms is `shown()`'s getClientRects forcing the new page's first layout, not the kept tab. **The poll**: an Activity list answer is the shown panel (`hx-swap-oob="morph"`, `data-list`) and the four counts (`#activity-count-<list>`, `data-count-for`, `data-list-fp`), never the card; the hidden panels are skipped through an empty `tabs.Content` written to `io.Discard` so each panel keeps its `data-index` and every tab's `aria-controls` resolves. A count whose fingerprint differs from its panel's marks the panel `data-stale`; choosing it asks once (`dashboard:page`), and the request sends `fp-<list>` for every hidden count. An oob panel that lands hidden is not swapped (`shouldSwap = false`, marked stale). 119 KB and 1 panel per answer (was 404 KB and 4), 7 mutations outside the shown panel per poll, all htmx's own class on the poller (was 714); a Details popover stays open through a poll. A trigger's own `data-count` is not refreshed by a poll (the badge is). **Reduce Transparency**: the material tints (`--lg-tint-control`, `-dim`, `--lg-tint-bar`, `-dim`, `--lg-tint-panel`, `--lg-tint-sheet`) are the solid platters at `:root` in one block after the contrast blocks, replacing the per-surface `--glass-bg` list; the tab bar keeps `backdrop-filter: none`. The back capsule, neighbours, search circle, sections, sidebar trigger, Select and the View pill were 0.55 or 0.3 alpha; after, no translucent or blurred chrome on the item page, Movies and the Dashboard (phone-app, tablet, desktop). **Words**: `views/activity_words.go` (`activityWord`, `encoderName`, `resultWords`) names every reason, state and class an Activity popover shows ("Failed verification", "Out of retries", "Unreadable source", "Nothing to do", "Intel GPU") and splits a CamelCase detail into a sentence; an engine's own diagnostic text (`missingArticles`, `ServiceUnavailable`), units and brands are left. **Ticks**: a count panel (`panelDef.Count`: sessions, plays, Live TV, transcodes, workers, backlog, grabs) ticks whole numbers through `countAxis` (step 1 to a top of 4, else 1-2-5 × 10ⁿ in at most 4 steps, top at least 1): 0,1 not 0,0.5,1; grabs 0,50,100,150 not 0,70,140; bandwidth is unchanged. **Library's children**: Collections, Hubs, Import Lists, Unmatched and Users light the Library tab (`libraryChildren`, `libraryChildOf` in layout.templ; users.go's `tabSection`); on phone-app each lit exactly one tab-bar item (Import Lists and Unmatched lit none). **The top row at 320**: the toolbar's groups never shrink (`#library-page > [data-toolbar] > :not(form)`), under 21.25rem `--toolbar-gap` is 8 and the View pill's padding and gap 0, so Select clears Back (was 10 px over it on all four grids); 340, 360 and 402 are unchanged to 0.0 px. The chrome's glyphs and paddings are px tokens (`--toolbar-glyph: 18px`, `--toolbar-glyph-sm: 16px`; the back chevron, toolbar buttons, Select, neighbours and back capsule paddings), so at 150% text the top row and the library toolbar do not grow; the hero's action row (`actionButtonClass`) is content and still scales. **The skip link** (`data-skip-link`) stands at `sat + .5rem`, `sal + .5rem`, z 75 when focused: phone-app 70/8, phone-land 8/70, and no focus stop sits under a bar. Departures: the breakpoint is 21.25rem, not 22.5rem (340 had to stay unchanged); the skip link's left is the ruling's calc, not the review's max(). Guards: `ui/chrome_scope_test.go` (`TestAKeptTabIsNeverWalkedByTheLensOrTheDashboard`, `TestActivityPollAsksForAStalePanelOnce`, `TestTheChromeIsOpaqueUnderReduceTransparency`, `TestTheTopRowHoldsAt320`, `TestTheSkipLinkIsInsideTheSafeArea`), `ui/views/chrome_words_internal_test.go` (`TestAnActivityEnumIsNeverShownRaw`, `TestACountChartTicksWholeNumbers`, `TestALibraryChildLightsTheLibraryTab`), `ui/activity_test.go` (`TestActivityListIsTheShownPanelOutOfBandOnItsPage`). Not done here: the tablet's top tabs still light nothing on Import Lists and Unmatched; the Dashboard's summary poll still morphs whole cards. Scripts and before/after: rounds/r5/fix-R5-content-B2 (toprow.js, text150.js, rt.js, nav.js, skip.js, words.js, ticks.js, poll.js, pollt.js, kept.js, prof.js, lensck.js, aria.js).

**Item pages, round 6 (2026-12-14, R6-content-B4).** A season row's Monitor bookmark is state and is drawn at rest on every tier (only the two searches reveal on hover/focus-within; guard: `TestSeasonMonitorShownAtRestMoreKeepsFocusIssueRowsHit`). "More" is one-way but hands the focus to the overview's text (`tabindex="-1"`, `[data-clamp] > [tabindex="-1"]:focus` no outline), so focus never falls to body. The audiobook hero names three narrators at most ("A, B, C and N others", full list in `title` and the details). An untitled issue's hero H1 is "Comic #n" and drops the line under it. `a[data-issue-title]` joins the §5.10 (a) list and the issue row's two search circles stand `--hit-min - --ctl-h-sm` apart on touch (`[data-issue-actions]`).

**Words a person reads, and the contrast and ring rules the review left (2026-12-14, round 6, content-B3; R6-activity-dashboard-1, R6-carried-activity-dashboard-6, R6-collections-users-1, R6-collections-users-6, R6-settings-7, R6-carried-review-f4f-5, -6, -7).** **A failed download** reads in words: `failureWords` (`views/activity_words.go`) names every `DownloadFailureReason` but `none`, and `downloadFailureDetail` shows it for an empty message or the engine's echo (`the engine reported <reason>`); any other message shows as it is, and the fallback is "No reason given" (Activity row, popover and Dashboard row share the function). **A message line** (`cleanMessage`, applied where `activity_rows.go` fills a transcode's and a file's Message) is cut at the first `<!doctype`/`<html`, loses a trailing ": " and words each ": "-separated enum token (`opensubtitlescom: service unavailable: http 503`); import text is not touched. **Users**: an Other Plex users row without an account has no Manage (it would open a blank Invite User page); the Edit page is titled "Edit " + the list's display name (`UserEditor.Display`), the account when there is none, and the read-only first row keeps the account. **Settings**: a secretRef's list line is "Credentials set", never the Secret's name or kind (`credentialsLine`). **Increase Contrast**: only the four controls that get the edge-plus-halo rule (input, textarea, select-trigger, input-group) leave the edge rule while focused; a picker field and an unchecked switch keep the 1px edge and show their own outline. **A collection's row** rings inside (`[data-collection][data-slot="item"]:has([data-row-open]:focus-visible)`, 2px, offset -2px) and its title link draws none; the row's switches keep their own ring. **The row at 320** is the library toolbar's rule (style guide §4.3 now says so); measured at 320 with no overlap: a movie page (back only; no prev/next on it), /livetv/guide (the section strip) and /activity/downloads (the strip scrolls, clipped by design). Guards: `ui/views/chrome_words_internal_test.go` (`TestAFailedDownloadReadsInWords`, `TestAMessageLineHasNoHTMLOrEnums`). Proved in a browser: rounds/r6/fix-R6-content-B3 (c.js, d.js, w.js). The picker field's focus was proved on an injected `[data-picker-field]` button (the real ones live in sheets the read-only preview cannot open).

**Settings forms: required only where its block applies, one voice, words a person reads (2026-12-14, round 6, overlay-B1; R6-settings-1, -2, -3, -4, -5, -6, -8).** A torrent client could not be saved, new or edited (Proxy Host and Port and the collapsed Engines' Most engines were required with no proxy and no autoscale), nor a Movie or Series root folder (the anime defaults' profile). The cause was `forms.control`'s `Required: f.Required` on a field whose parent object the CRD leaves optional; the round-5 `When`/`OptionsWhen` merge was not it. **Rule:** a control is required only when its field is required and every object between it and the spec root is required (`builder.optional`, carried down `emit`/`emitField`, set by an optional object, cleared by a row, which counts as the root; `optionalAbove` for a group's nested path), unless the kind draws it only while a condition holds (`Kind.Only` names the field); the None/Choose… unset presentation follows the same effective value. kinds.go: the torrent proxy's settings are `Only` `torrent.proxy.type!=` (Host and Port required once a type is chosen; `Ensure`'s no-host-no-proxy stays); an import list provider's own fields (`trakt.listType`, `mdblist.url`, `imdbCSV.configMapRef.name`, `custom.url`, `arr.baseURL`, `arr.kind`) and an indexer's `generic.protocol` gained the `Only` their section's `When` already states, so they stay required. Census (`TestRequiredOnlyWhereItsBlockApplies`): against the list before, the proxy's host and port became conditional, and these became optional: usenet autoscale's limits, `defaults.anime.qualityProfileRef`, a quality profile's `audio.languages` and an IPTV provider's `plexGuide.lineup`, `plexGuide.credentialsRef.key`, `guideSources.plex.credentialsRef.key` (a new IPTV provider could not be saved either; each block is dropped by its `Ensure` when unfilled). No CRD changed. settings.js: `reveal` waits (rAF, at most 20 frames) until the field has a box, and a field more than one body height away is jumped to within one body height, the rest smooth (the usenet form's body is 8,500 px tall: a smooth scroll took over 1.2 s); `refusal` never returns `validationMessage`: an own `data-invalid-message` wins, else "Enter a value." / "Choose one.", "Use a number from {min} to {max}." (one bound: "of at least" / "no more than"), "Use a whole number.", "Use a number.", the URL sentence, "Check the format."; every `[data-remove-row]` is `aria-label` "Remove row {n} of {field label}", set at `htmx:load` and `htmx:afterSettle` for every settings form and after each Add and Remove. Labels are names (`TestEveryLabelIsAName`: only (%), (bytes), (bytes/s), (cron)); `Kind.Placeholders` gives Direct's 2, 8Gi, 60s, 30m; every Direct row has a help line. Root folders: `defaults.anime.rootFolderRef` is the "Anime root folder" pop-up in Anime (`rootForRoot`, root folders of the form's own kind, None first). Indexer: the group is "Custom definition" (sentence case, as every group header, style guide §7.3), no footer, its row "Definition name". Proved in a browser on desktop and phone-app: rounds/r6/fix-R6-overlay-B1 (acc.js, sib.js; before-*.json on the shared preview, after-*.json and rep-*.json on the private build).

**The shell: every press is a boosted navigation, one lit section, quiet streams, a tooltip on every icon circle (2026-12-14, round 6, content-B1; R6-shell-nav-1, R6-collections-users-2, R6-guide-console-event, R6-lens-input-3, R6-shell-nav-2, R6-carried-content-B5-copies, R6-carried-content-B2-copies).** A link is a boosted navigation from the moment it is in the document, not from its settle: htmx processes what a swap brings (the page body, and `#app-tabbar`, `#app-nav`, `#header-find` out of band) only at settle, 90 to 150 ms later on a heavy page, and boost.js's window click listener returned for a link it had not readied, so the browser followed it as a document load and a later press swapped into the page that load replaced (desktop 3 of 6 runs on the shared preview, each with a document load). The listener now readies an unreadied boostable link at the press (`prepareLink`, then `htmx.process`) and goes on as for a readied one; htmx's own process at settle finds the same attribute hash and binds nothing again. Proved with rounds/r6/fix-R6-content-B1/rapid.js: 12 of 12 desktop runs (sidebar, 100 ms), phone-app tab bar and tablet capsule at 0, 50, 100 and 200 ms each 6 of 6 end on the last press, with `window.__qaMark` kept, one navigation entry, no document load and never more than one `#page-body` `htmx:beforeRequest` a press (a press on an unreadied link ran in 26 of the 60 runs); sib.js: Select's card press, an A-Z letter, a ctrl, meta, shift or middle click, a dialog link, the skip link and a link in an opted-out form behave as before. One lit section: `Chrome.litSection` (Library for a Library child, else the section) lights the tablet's capsule and the phone's tab bar (`tabSection` is now it), so Users and its editors, Import Lists and Unmatched light Library in the capsule as Collections and Hubs did; the sidebar's rows are unchanged on every page (lit.js). The Guide's console "Event" was no Guide error: a probe of `console.error` with its stack showed htmx-ext-sse's `source.onerror` (htmx:sseError, logged by htmx as the bare Event) of the page being left, its EventSource (`/events/library/movies`) dropping as a document load went to the Guide. boost.js's console wrapper drops exactly that shape (one argument, an Event whose target is an EventSource); htmx:sseError still fires and `console.error(new Error('probe'))` still logs (streams.js: none after Guide loads on three devices, Import Lists exits and Back/Forward on phone-app). Every icon-only control carries `title` equal to its `aria-label` (the search circles, Add New, Settings, the sidebar's three toggles and Close, a hub's "More for …", Activity's Details and More actions, an item's "Copy the path"; tips.js and QA's tip2.js on the 9 pages leave only Live TV's "Select every channel" checkbox, overlay-B4's file). The pageFacts comment no longer says livetv.js moves the page search. Under Reduce Transparency the wide shell's `[data-search-scope]` was already `backdrop-filter: none` and opaque (#1c1c1e, as its field) from the root glass tokens; the "literal blur(12px)" R5 named is the tab bar's edge, already neutralised. The phone search row's `--glass-bg` override is not redundant (without it the row takes `--lg-sheen` over the solid tint), so both stay. Not done: "Show the sidebar" before the search in Tab order (R6-shell-nav-2): the move takes the desktop toggle out of `#page-body` (the search slot is outside it), and shell.js hands the focus back after Hide only to `#page-body [data-sidebar-show]`, so the move would lose that focus without a shell.js change.

**Library grids: a slice costs a slice, Select restyles only the bars, the reader's card stays put, one toolbar circle, honest Sort and Options (2026-12-14, round 6, content-B2; R6-grids-video-1, -2, R6-carried-review-f4f-3, -4, -8, R6-carried-grids-video-1, R6-carried-content-B3-copies).** Style guide §4.3 (the whole family), §4.5.1 (rows still to come, the Add label), §4.5.3 (select's cost), §4.5.8 (keeping the place), §4.6 (one foot clearance). (1) A fill slice's style cost grew with the grid: 1,507 elements a slice at the start of desktop Movies, 3,408 at the end, long tasks summing 1.8-2.1 s over 23-25 tasks. Counted with a CDP trace per slice and a MutationObserver on the page, then bisected through the CSSOM (rounds/r6/fix-R6-content-B2: fill.js, probe.js, bisect.js): `placeSlice` inserted each fragment before the pending rows' spacer, and with any `~` rule in the sheets (the vendored `peer-*` utilities, `[data-slot] ~ [data-slot]`, two dozen of ours) Chrome marks the grid "affected by indirect adjacent rules" and recalcs its whole subtree at an insertion that has a node after it (3,780 elements at 1,296 cards; an append, 12). The slice now takes the spacer out, appends, and puts it back: 6 elements a slice at either end, long tasks 133-431 ms over 2-4 tasks, 3 runs each against 8300 in a private browser. jump.js places its thumb when the grid is whole or the page scrolls, never at each slice (each one re-read the 1,300 cards and rewrote the thumb), and maps the whole tab from the first paint (the thumb was 308 px over 60 cards, 16 at the end; it is 16 throughout). `render()` writes the bulk actions' disabled state and the count only when they change. What still writes per slice is feedback.js's `set()`: `show()` re-sets `html[data-navigating]` and `#page-body[aria-busy]` to the same value (2 elements each, not mine; reported). phone-app Music (387 cards) went from 1,234 elements a late slice to 6; its long tasks are the load's one 60-90 ms task on both builds, so its ms ratio did not move. (2) Select restyled 4,387 elements on desktop Movies and 3,396 on phone-app because `html:is([data-with-bulk-bar], [data-with-selection-bar])` changed `<html>`'s `--foot-clear` and `scroll-padding-bottom`. The facts stay; no rule whose subject is html is keyed on them (`TestSelectNeverRestylesTheRoot`): the toast viewport sets its own `--foot-clear` to the bar's top, and html's `scroll-padding-bottom` is the constant `max(--foot-clear, --bulk-bar-bottom + --bulk-bar-h) + 8px`. The viewport's selector names `[data-templ-limit]` before `[data-slot="toast-viewport"]`: Chrome builds the invalidation set from the compound's first attribute, and with `[data-slot]` first a toggle restyled all 4,182 elements that carry one (2 with the viewport's own attribute first, measured). Now 550/416 on desktop Movies, 277/213 on phone-app, a season table's first tick 139 (was 624). Toasts stand where they did on both builds: tab bar top minus 12 (782), bulk bar top minus 12 on phone-app (722), tablet (1106) and desktop (912), Channels' bottom bar minus 12 (726), sab + 12 under a sheet over a selection (828); the bulk bar's rect and the scrub's bottom are unchanged. `--bulk-bar-bottom` is `var(--bottom-bar-bottom)` under 48rem. (3) The place hold ends when the menu that made the change is closed and its scroll lock released, a grid-layout of the change was handled, and the card has stood within half a pixel for 6 frames, 2 s at most; an arrow inside an open menu is not a scroll, a scrollbar or index press is. Two more movers were found: a half-pixel residue a whole-pixel scroll cannot remove kept the hold running to its cap (`putPlace` now counts 0.5 as placed), and focus on a control in the sticky toolbar scrolled the page 500 px (the top scroll padding covers the chrome; Playwright's click did it too, which is why R5's verifier saw 0 of 16): `#library-page > [data-toolbar] *` takes `scroll-margin-top: calc(-1 * (var(--chrome-top) + 8px))`. A poster size closes Options (the vendored dismissal's Escape, focus back on Options). Measured with R5's d.js unchanged: desktop Movies from 20000 239, 240, 239, 239 (two runs; a cold first run read 171 for Small), desktop TV 315 ×4, phone-app TV 166/167 ×4; tablet TV holds the reader's card (the first at or below the 112 px chrome foot, at 128) within 1 px 4 of 4, while d.js's anchor is the first card at or below 150, the next row, which moves with the column count. Rotation 15.8 → 15.8 → 15.8; the top stays 0; mid-fill from 660 cards 4 of 4 within 0.6 px with pointer clicks (Playwright's locator clicks scrolled the page mid-fill). (4) A Sort or a Filter scrolls to 0 when the swap lands (Sort > Year from 8000: 0 at 500 ms and at the fill's end; 1,982 before), drops a pending Back scroll and lets a held place go; Sort then Back returns to 8000. (5) Select is a circle of the row: `size-(--toolbar-ctl-h)`, width, min-width and height `--toolbar-ctl-h`, radius 9999px, the 16 glyph centred (40×40 desktop and desktop-small, 44×44 tablet-land, tablet, phone-app, at 150% too, on every tab); at 320 the row has no overlap and Select clears Back by 6. (6) Add's title and aria-label are "Add Movie", "Add Series", "Add Anime", "Add Artist", "Add Author or Book", "Add Comic", "Add Audiobook". Guards: `TestSelectNeverRestylesTheRoot`, `TestLibraryFillAppendsEachSlice`, the updated foot-bar and toolbar tests.

**Item sheets: one row per field, the rule as a footer, tabbed Details hold their frame, the alert names its kinds, a fast category picker (2026-12-14, round 6, overlay-B5; R6-item-other-1, -4, R6-item-video-1, R6-grids-other-1, R6-livetv-2).** `EditKindFields` for every kind but Artist no longer wraps its fields in a `space-y-4` div: the hidden `fields` input (it carries `data-edit-fields-loaded`) and then one element per field, each a direct child of the form's first `[data-sheet-group]` when the placeholder's outerHTML swap lands, so the group's hairline sits between every pair (the `~` rule skips hidden inputs). A book's rule ("This book's quality profile and root folder are its author's.") is `<p data-section-footer data-edit-footer data-edit-inherits hx-swap-oob="true" id="edit-footer-<name>">` in the fields' answer, swapping out of band over the empty `hidden` `<div data-edit-footer>` that editSheet draws after the group for every Book (Detail does not say whether a book has an author); `[data-edit-form] > [data-section-footer]` styles it as a settings footer. modal.css: the Picker-with-search height rule now also names the five tabbed Details sheets (`[data-episode-modal]`, `-album-`, `-book-`, `-audiobook-`, `-issue-`), 790 on the phone, 640 on desktop. library.js `deleteSubject` counts the selected items by kind through `gridKinds()` (the count's `data-nouns`) on Books and Audiobooks; the bulk bar's own Delete keeps its "Delete" label (it names no count). `handleChannelCategory` reads the one channel (`getIPTVChannel`) and builds its row over its own provider alone, not every channel's row with the playlist entries of all. Guards: `TestItemSheetsHoldRowsFootersAndFrames`, the Edit-fields test, `TestSettingsDefinitionPickerHoldsItsFrame`.

**modal.js's layer stack, round 6: an outside press peels the top pop-up, a double press keeps its opener, the pending frame is modal, the foot returns after the exit (2026-12-14, round 6, overlay-B2; R6-add-flow-1, R6-item-video-3, R6-livetv-1, R6-lens-bottom-1, R6-carried-review-f4f-2, R6-lens-input-2, R6-lens-input-4, R6-carried-overlay-B1-acceptance-1).** Style guide §4.5.4 (Closing, Presenting, Focus on close, "The foot hides under it"). **Outside press** (R6-add-flow-1): the scrim's pointerdown was prevented (it holds the focus), and a touch's prevented pointerdown raises no compat mousedown, which is where the vendored select's touch outside-press closes it; so on phone-app the scrim tap left the select open and asked "Discard changes?" under it (three layers, the alert under the pop-up, 3 of 3). Now `holdFocus` decides at the pointerdown: with any pop-up open (`POPUP_OPEN` or a `[data-slot=popover-content][data-open]`) it closes the topmost by its own Escape (`escapeOut`, peel's path, focus to its trigger) and marks the press `peeling`, whose click is no dismissal attempt; `ask()` first closes every open pop-up. The R5 rule that a scrim click with `detail > 1` is no dismissal now holds only when the click before it was not on a scrim too (`scrimClicked`): Chromium counts two scrim taps 0.9 s apart as a double tap, and the peel's next tap is the sheet's own attempt. The pending frame's Escape listener now takes trusted keys only, so a pop-up's scripted Escape never cancels a frame. **Double press** (R6-item-video-3): `press()` keeps `prevAct` and each press's time; a press on no control within `DOUBLE_MS` (500) replaces nothing, and `openerFor` takes the newest of the two that resolves outside the layer (inside the layer below, if any); `pend.opener` keeps its precedence. That alone fixed nothing: the second press focused `#page-body` (tabindex -1), the sheet's focus manager restored the focus into it at the close ("Back to Movies"), and `comeHome` respects a focus placed on the page. So `secondPress` (window capture) prevents that press's default (no focus) while the first press's control has gone (unmounted, undrawn, or in a closed menu); and one within 16 px of a menu row's press is that press again, swallowed whole (pointerdown, mousedown, click): on an author's phone page the "Edit…" row lies over the Goodreads link, which the second press opened in a new tab, and the hidden page then held the sheet's exit (`data-ending-style` for over 1 s, no `dialog-close`). A select's option is not swallowed: a field under it pressed 200 ms later is a second press. **Pending frame** (R6-livetv-1): `present()` takes `templ.scrollLock.acquire(frame)` and keeps the release on the frame; `frameOut()` calls it once, at a cancel and at the hand-over (the landing dialog has acquired its own at its open). **Foot after exit** (R6-lens-bottom-1): a `[data-slot=dialog-content]` losing `data-open` sets `html[data-with-leaving-sheet]` (a Map of leaving sheets, each with a 600 ms fallback), cleared at its `dialog-close` (a sheet replaced by a load too) or when it opens again; input.css's two foot rules read `html:is([data-with-dialog], [data-with-leaving-sheet])`. Not in `--foot-clear`, feedback.js's `LAYER_FACTS` or guide.js. **Smooth refusal** (R6-carried-review-f4f-2): the `[data-form-error]` afterSwap uses `b.scrollTo({top: 0, behavior: reduced() ? "auto" : "smooth"})`, feedback.js's `toTop` rule; its instant `scrollTop = 0` had overridden feedback.js's smooth scroll. **Key reference** (R6-lens-input-2): `refTo` records `key` (`hx-get`, else `hx-post`, else `href`) for an element with no id, and `resolve` falls back to the shown element with that request when the anchor path finds nothing or a different key. **Menubar** (R6-lens-input-4, `portals.js`): a trusted ArrowRight/ArrowLeft inside a `[data-slot=menubar-content]`; two frames on, a focused menubar container gives the focus to its first enabled `[role^=menuitem]` with a ring. Guards: `TestModalJSLayerStateIsOneMachine` (new strings, `b.scrollTop = 0` absent, the two input.css rules, no `data-with-leaving-sheet` in feedback.js or guide.js, the menubar line) and `TestASheetsFactRestylesOnlyRareElements`, whose fact scan now reads `html:is([data-with-…], …)` and `data-with-leaving-sheet`. Proved in a private build on 8351 (scratchpad `rounds/r6/fix-R6-overlay-B2`): acc-scrim.js, the pop-up peeled with the focus on its trigger and the second scrim press the Discard alert alone, on top, phone-app 3 of 3, tablet 2 of 2, desktop 3 of 3 (l3.js before: three layers); scrim-rules.js, the settings select peeled 3 of 3 and the R3 rules held (unchanged closes, changed asks, alert's scrim stays, frame cancels, picker closes alone); acc6.js and acc3.js 3 of 3; dbl-item.js, Edit…, Delete…, Images… double-clicked home to "More actions" in all 11 combinations 3 of 3 (before "Back to …" 3 of 3), author-acc.js dialog-close at 316 to 331 ms 3 of 3 with no tab opened (before 0 of 3, three Goodreads tabs); ring.js, a click home without a ring and Enter with one, 3 of 3; dbl.js (R5) 0 failures at 30, 25, 60 and 150 ms; acc11.js 3 of 3; the 18 at 2400 wide (the Plex column is drawn there, not at 1600, 1180 or 1194): acc10l.js 18 of 18 with Edit Channel never open (acc10w.js gave 17 of 18 and a single click with nothing open, both the 2.6 s category answer outliving its 3 s wait); pend-lock.js, the wheel moved 0 behind the spinner 3 of 3 on the Guide and on Channels' category (before 500), the page scrolls after Escape, no stuck lock after 5 cancels and 3 landings; foot-acc.js, no frame with the tab bar visible under a leaving sheet in 8 of 8 closes on phone-app and phone, visible again at the first frame after `dialog-close` (before 17 to 19 frames, 0 of 8), the fact gone after a picker's close and a replacing load; foot-sib.js, the bulk bar and Channels' bottom bar the same (before 18 frames); fade.js, the toast's top moved 0 and gone at 106 to 119 ms; smooth.js, 14 to 18 distinct scroll positions and 0 at 281 to 300 ms with the error focused, desktop and phone-app 3 of 3, reduced motion at once (before instant); guide-home.js, a forced redraw then Escape home to the same `hx-get` with a ring, tablet and desktop 3 of 3 (before 0 of 3); mb-acc.js, ArrowRight to "Rescan Library", on to Filter's first row, back, Escape to the trigger, 3 of 3 (before the container); replay.js and replay2.js unchanged from the shared build.

**A phone sheet's grabber drags to dismiss, as on iOS (2026-12-14, round 6, overlay-B3; R6-owner-grabber-drag, the owner's "Yes" to R5-lens-bottom-2).** Style guide §4.5.4, Dragging. The grabber was drawn and did nothing. New `ui/assets/js/sheetdrag.js`, in `views/build.go` headScripts right after `modal.js`; it edits neither modal.js nor anything vendored. Under `(width < 40rem) and (pointer: coarse)`, a touch on the topmost open `[data-slot=dialog-content]` (not starting, not ending; none while the pending frame stands) or on `[data-sheet-pending-frame]` may drag when it starts in the top 24 px or on `[data-sheet-bar]`, or in `[data-modal-body]` with no scroller between it and the sheet scrolled (`scrollTop > 0`) and a first move that is not up. Never with an alert or a pop-up open (select, menu, popover: the touch is their outside press), never from `input, textarea, select, [data-slot=select-trigger], [role=switch], [role=slider], a[href], [contenteditable]`. touchstart is passive (capture, document); a candidate adds a non-passive capture touchmove listener for that touch only and removes it at its end. A drag begins past `--sheet-drag-slop` with `|dy| > |dx|`; across, or a body's finger going up, hands the touch back. While dragging: inline `transition: none !important` on the sheet and its scrim, `transform: translateY(off)`, the scrim's `opacity: 1 - min(1, off/h)`. Down is 1:1; up is `-d * (1 - 1/(0.55*|dy|/d + 1))` with `d = min(h, the sheet's top)`. Release (touchend, prevented, so no click or compat mouse events; a trusted click inside the sheet before the next touch is also dropped): dismiss when `off >= min(--sheet-drag-distance, --sheet-drag-fraction * h)` or the downward speed over the last 80 ms is `>= --sheet-drag-velocity` (px/ms), else spring back. The four tokens are input.css `:root` (140px, 0.35, 0.5, 6px, beside `--sheet-top`), read by `getComputedStyle(sheet)` at each touch, so they inherit from `:root` and a sheet may carry its own: tune them there on the owner's iPhone. Dismiss presses the sheet's word, `[data-sheet-bar] > [data-sheet-cancel], [data-sheet-bar] > [data-sheet-done], [data-sheet-bar] > :first-child[data-templ-dialog-close]` (modal.js's scrim's selector, letter for letter; else `templ.dialog.toggle`), or the frame's `[data-sheet-pending-cancel]`; a sheet whose verb is `aria-busy` springs back, as on the scrim. Before the press it flushes the dragged style (`getComputedStyle(el).transform`) and removes the inline transform and transition in the same task, so the exit (`--dur-3`, `--ease-sheet`) runs from the dragged offset. A sheet still `data-open` after the press (the guard asked "Discard changes?") springs back at once and again checks a frame later. Spring back: inline `transition: transform var(--dur-3) var(--ease-sheet)` (scrim: opacity), transform removed, the inline transition removed `--dur-3 + 60` ms later. Reduce Motion: the spring back is instant; the dismissal keeps the offset (`transform … !important`, over the reduced rule's `transform: none !important`) and fades by the existing opacity exit where it stands; `dialog-close` clears every inline property on the sheet and its overlay. input.css's phone block: `:is([data-slot="dialog-content"], [data-sheet-pending-frame]) > [data-slot="dialog-header"], [data-sheet-bar] { touch-action: none }` (the header's top padding is the strip; the body keeps its scrolling). Guard: `TestAPhoneSheetDragsToDismiss` (headScripts order from a rendered page, the four tokens in sheetdrag.js and `:root`, the word identical to modal.js's, no close or history of its own, the listener options, the touch-action rule; it fails with sheetdrag.js after pwa.js). Proved in a private build on 8356 (scratchpad `rounds/r6/fix-R6-overlay-B3`, CDP touches with explicit timestamps): dismiss.js, Edit tv on /settings/rootfolders dragged 200 px in 400 ms on its bar closes, `dialog-close`, the entry popped (no mark, no `#modal=`; history.length as after a Cancel), focus home on "Edit tv", the tab bar visible, the exit's first frame at 364 from the dragged 276 (phone: 294 from 214), phone-app and phone 3 of 3 each (before, on 8300: the sheet stayed at 76); acc.js spring (60 px slowly, top 76 and no inline transform 400 ms on), flick (50 px in 60 ms), guard (Edit torrent changed: the alert over the sheet at rest at 76, Cancel kept the value, Discard closed), body (scrolled to 300, a downward swipe scrolled to 118 with the sheet at 76; at 0 the body's drag closed it), up (rose 45 px, back to 76), taps (Cancel with 3 px of travel closed, Save posted; a select trigger 42 px under the bar opened), picker (the Definition picker dragged alone, the form's top 76 every frame), pending (a held 2.5 s answer: the frame's drag cancelled it, no sheet came, focus on "Edit tv"), rm (the closing frames all at 276, opacity 1 to 0), each 3 of 3 on phone-app; desktop and tablet mouse drags, a tablet touch drag and a phone-land touch drag moved nothing; an alert's drag moved neither the alert nor the sheet; acc.js clean, 10 mixed drags: `s.invariants()` [], no inline transform, transition or opacity left, no errors; details.js, Live TV Channels' Add Channels (Done) closes by drag with the focus home, and Back still closes it. Left as found: under Reduce Motion a sheet that landed in its pending frame (`data-instant`) leaves in one frame with no fade, by Cancel as by drag, because the reduced-motion off-state rule excludes `[data-instant]` for its ending too (rm-instant.js); that rule is not this batch's region.

**A list of objects in a settings sheet is one inset group per item (2026-12-14, owner: "The quality profile settings modal doesn't look right for nested tiers"; R6-owner-tiers).** Edit anime-web-1080p's Tiers drew "Tiers" twice (the section's header, then the rows control's own label), and each tier as three nested surfaces: `formRow`'s `card.Card` (`bg-muted/30`, an empty band above its content) holding a `card.Content` that modal.css's descendant `[data-settings-form] > [data-slot="card"] [data-slot="card-content"]` painted as a second platter, then a `card.Footer` band holding a grey "Remove"; no tier said which it was; a built-in profile still drew a disabled Add and Remove; on a phone Add wrapped under the label (R1-settings-12's rule). **Rule (style guide §4.5.4, "A list of objects is one inset group per item"):** a section holding a `ControlRows` renders its content as a column of groups (`card.Content` `data-split-groups`, `views.sectionSegments`: the fields between lists one `[data-split-group]` platter, each list a `[data-rows]` fieldset outside any platter); `formRow` is a plain `[data-row][data-row-group]` platter -- a header row (`[data-row-head]`: position, " · ", the title field's value or "New {noun}"), the item's fields, and a full-width `[data-row-remove]` "Remove Tier" row in `--red-text`, `--row-min` tall -- and composes no card. `forms.Control.Noun` (`forms.RowNoun`, the label in the singular, "item" when it is no plural) and `TitleField` (the row field named "name", else the one named as the noun, else the first required text or number) are set in `builder.rows`. A section that is its list alone, titled as it is (`soleRows`), draws no second title: its Add is the section header's `card.Action` (`data-rows-add`, the header `data-rows-header` padded so Add clears the first item), naming its list in `data-add-row`, which settings.js resolves inside the section and opens a closed section first. A record to read draws no Add, no Remove and no template. Every `[data-rows-head]` is one line at every width (Add trailing on the label's first line). settings.js renumbers `[data-row-number]` with the Remove names ("Remove tier 2, WEB 1080p") after every Add and Remove, follows the title field's `input`, and focuses the title field of a new item. A `<fieldset>` is at least its min-content wide, so `[data-rows]` is `min-width: 0` (a category named "Entertainment / Science, Nature & History" widened the list past the sheet). Field names and their numbering are unchanged. Checked on phone-app (and desktop, phone-small for Tiers): Tiers (built-in and new), Size limits (Bitrate limits is hidden by its condition on a new form), usenet's Servers and Connection pools, a subtitle profile's Languages, acme-tv's Filters (53) and lineup Categories (18); mapRow is unchanged (it was one row of its platter already). Guards: `ui/settings_form_rows_test.go` (formRow's source has no `card.Card`, `card.Footer` or `card.Content` and draws its header and Remove; the Tiers section has no second title, Add on its header line, one group per tier; a built-in has no Add or Remove; every kind's every list is groups; `RowNoun`; the CSS and script text), falsified against the round-5 view (four fail). Proved on a private build (scratchpad `rounds/r6/fix-R6-owner-tiers`: tiers.js before on the shared preview and after; addremove.js Add, type, Add, Add, type, Remove, clear on a new profile, headers "1 · New tier" to "1 · Bluray 1080p", 1..n after Remove, FormData names `tiers.N.*` as before; lists.js per list; replay.js Escape, Back and the changed-form guard).

**Round 6 close-out: the review's must-fix list, the tiers review, and one regression that was the harness (2026-12-14, R6-closeout).** The last change of round 6, after the nine batches (a34985935) and the tiers batch (ea9ec01a6). **Docs:** the style guide's §4.3 (Select clears the back by 6 at 320; its glyph is centred in its `--toolbar-ctl-h` circle), §4.6 (a stray capital), §5.3 (only an input, a textarea, a pop-up's trigger and an input group leave the prefers-contrast edge when focused; a picker field and an unchecked switch keep it beside their own ring) and §5.10 (`a[data-issue-title]` in list (a); an issue row's two searches share the season row's `column-gap: calc(var(--hit-min) - var(--ctl-h-sm))`) now say what the round's commit made true; "row list" is no longer called a group row (a list of objects is one inset group per item, §4.5.4). **Markup:** `views.selectMark` carries `title` equal to its `aria-label`, so Channels' "Select every channel" and every table row's circle meet §13 item 6 (tips.js over the nine pages: 1 left before, 0 after). An untitled issue's row reads a muted "Untitled" (`text-label-2`, `data-untitled`, named "Untitled, issue #1"), never the number the # column already shows, as its hero shows one identifier (R6-item-other-7); `a[data-issue-title]`'s 44 region is unchanged (`elementFromPoint` 21 px each way). A list item's Remove is sentence case, "Remove tier" (`views.titleWords` is gone). **Settings lists (R6-closeout-tiers-1, -3):** `soleRows` is now `titledRows`: a section's one list whose label is the section's title draws no second title whatever else the section holds, so a subtitle profile's Languages (the list beside "Language equals") reads its title once, Add on the section's header line; `TestSettingsEveryListOfObjectsIsGroups` fails on any `[data-rows]` head label equal to its section's `data-section` (falsified with the old `len(s.Controls) == 1`: subtitleprofiles languages fails). The header holding Add is three columns, title | Add | chevron (modal.css `[data-rows-header]`, the title and its one disclosure button subgrids across all three), so the chevron stays in the column every section's chevron stands in (phone-app 341-361 for every section, Tiers and Languages included, desktop 1159-1175, phone-small 314-334; Add just before it; still one tab stop with the chevron inside the button). **The A-Z scrub joins its foot-bar siblings:** hidden under `html:is([data-with-dialog], [data-with-leaving-sheet], [data-with-pending-sheet], [data-search-mode])`; scrub-acc.js on /library/movies phone-app, a sheet closed by Escape, Cancel, the scrim and Back: 18 frames with the scrub visible under a leaving sheet each before, 0 after; with the answer delayed into the pending frame 40 before, 0 after. guide.js's scroll hold counts the pending frame as a presented layer (it reads `data-with-pending-sheet` beside `data-with-dialog`), never the leaving fact (`TestModalJSLayerStateIsOneMachine`). **Scroll paddings are tokens (R6-closeout-review-4):** `--scroll-pad-top` and `--scroll-pad-bottom` on `:root` (`html[data-with-empty-nav-row]` sets the top one); html's scroll-padding, the library toolbar's negative `scroll-margin-top` and the anchored select's items read them; the top arithmetic is written once (`TestFocusIsNeverUnderAFootBar` counts it). The collection editor's `ruleItemClass` is gone: the theme keys the compensation on the component's own `[data-slot="select-content"][data-align-trigger="false"]`. Departure from the review: not every `[data-slot=select-item]`. Measured, the negative margins hide a select's keyboard focus: after twelve ArrowDowns the active item stood 100 px under its list's foot (the listbox, not the content, is the scroller), on the Field select as overlay-B4 shipped it too; and a default select's touch open moves nothing (the Operator select, phone-app, six positions: 0). So the anchored select's listbox takes both paddings back as its own `scroll-padding-block`, and the Field select now neither moves the page on open (phone-app, phone-small, desktop: 0 at every position) nor loses its active item (visible at every position). The combined build's page move that the review read from the CSS (B4's margin short of the new padding) did not reproduce with a real touch: new5.js's 327 px move is Playwright's tap scrolling the trigger into view through html's 148 px bottom padding before the press. **Reduce Motion (R6-closeout-review-5):** the overlay off-state rule exempts a frame-landed sheet (`data-instant`) from `[data-starting-style]` only, so it leaves fading: phone-app, Escape, Cancel, scrim and Back each pass 1, .75, .40, .18 ... where it vanished in one frame; a normal sheet's open and close are as before; the instant sheet still lands with no fade-in. **The fill writes nothing it holds (R6-closeout-review-9):** feedback.js `show()` writes `html[data-navigating]`, `data-nav-done` and `#page-body[aria-busy]` only on a change; a cold Movies fill on desktop wrote each 64 times before, 2 after (a boosted arrival on phone-app 65 to 2/3), `#nav-progress`'s style 57 as before. **Not a bug (R6-closeout-regression-1):** a poster size picked 50, 150 or 250 ms after Options opens, by a real mouse press, keeps the reader's card at 183 on every size (desktop, three runs); the verifier's 50 is Playwright's click scrolling the still-animating menu row into view through html's scroll padding, scrollY 20000 to 20133 before the pointerdown, and the hold then keeps that honest new place. **Left open (R6-closeout-review-6):** the desktop "Show the sidebar" still follows the search in Tab order: moving the toggle out of each page's `[data-bar-lead]` (inside `#page-body`, swapped by every navigation) into the shell's `[data-search-slot]` changes its swap and history lifecycle (ShellOOB, the kept tab's shell snapshot, the snapshot Back restores) as well as its rect, wider than this last change allows. Proved on a private build (scratchpad `rounds/r6/fix-R6-closeout`: chev.js, langsheet.js, scrub-acc.js, sel-sweep.js, sel-kb.js, early.js, fillw.js, libreplay.js, tips.js, comic.js, and overlay-B2's foot-acc.js and overlay-B3's acc.js flick, pending and rm replayed).

**A list item's Remove trails its header, and a built-in list says why it has none (2026-12-14, owner: "The tiers layout lost the ability to remove items", then "the delete/remove button should be in the same row as the tier title like `4 - Unknown Audio                      Remove`", then "Ignore the last command for the remove button - in favor of allowing the UX designer decide"; the designer's ruling).** Round 6 drew an item's Remove as the group's last row, full width: on phone-app an editable tier is 466 px tall in a 692 px sheet body and its "Remove tier" stood 422 px under its name, a few points over the next tier's header, so it read as the next item's or was not seen; and a built-in profile (anime-web-1080p) drew no Add and no Remove with nothing saying why, where round 5 drew a grey disabled Remove. **Ruling (style guide §4.5.4):** the item's header row holds its Remove, trailing: "Remove" in `--red-text`, Body 400, the row's height (44 on touch, 40 pointer) and at least 44 wide, the name ellipsised before it; the heading is `[data-row-title]` alone, the button its sibling (`formRow`, `removeRowAttrs`, which also names it server-side: "Remove tier 2, WEB 1080p"); no Remove row. Not swipe and not an Edit mode: the sheet is already the edit mode, a swipe has no pointer or keyboard form, and nothing is written until Save (Cancel and the changed-form guard bring an item back), so no confirmation. After a Remove settings.js moves the focus to the next item's title (`tabindex=-1`, else the previous one's, else the list's Add), never to body nor to another Remove. A record to read draws `[data-rows-locked]` in each list's head, where Add would stand: "The tiers of a built-in quality profile cannot be changed. To use other tiers, add a quality profile of your own." (`views.lockedNote`, the kind's singular from `forms.Lookup`; no Duplicate exists in the ui and the server's refusal says "copy the profile instead", which the ui cannot, so the sentence says add). Field names and their numbering unchanged. Proved on a private build (scratchpad `~/.cache/clustarr-qa/rounds/r6/remove-ruling`: look.js before on the shared preview and after on phone-app, phone-small and desktop, Remove 0 px from its header (was 422), 80x44 touch, 74x40 desktop; rm.js on anime-dual-audio-bluray-1080p, a tap on tier 2's Remove then Enter on tier 1's: 4, 3, 2 tiers, headers and names renumbered "1 · Bluray-720p", FormData `tiers.N.*` as before, focus "title:2 · Bluray-720p"; rm.js new: Add, type, Add, type, Remove; lists.js: usenet's Servers and Connection pools, a subtitle profile's Languages, acme-tv's Filters (54) and lineup Categories (19), Size limits, every item Remove on its header and none as last row; overlap.js phone-small: 71 headers, 0 overlaps, 14 long names ellipsised before Remove). Guards: `ui/settings_form_rows_test.go` (`requireOneGroup`: the header is a heading and a trailing "Remove" named as the item, no button in the heading, no Remove row; a built-in's every list has its `[data-rows-locked]` sentence, a new profile none; the CSS and script text). Left open: the "Last resort" switch (63x28) and a list head's Add (59x36) report a short hit on phone-app on the base build as well.

**The account page is one of Settings' pages (2026-12-16, owner: "Move the account page into a settings page that mirrors other existing settings pages in the UI").** `/settings/account` (`views.AccountPath`, `views.SettingsAccount` in `ui/views/settings_account.templ`) replaces `/account`, which is no page now (no redirect: cold turkey). **An admin's** is in the app's shell as a category's page is (`Chrome{Nav: "/settings"}`, the crumb back to Settings) and drawn as Settings is: `[data-group-header]` over `item.Group[data-grouped][data-settings-group]`, each row a glyph tile, a title and a line. The groups are who is signed in; what a reader app is given (catalogue address, username and app password, each a value a press selects whole with `select-all`, never a read-only box, then Reset); and Sign Out, last. Settings' Account row is a boosted link like every other row there; it was `hx-boost="false"` only while the page stood outside the shell. **A reader may open no other page of the app**, so theirs is the same groups standing alone in `authShell`, as `/recommended` is for them, plus a row to their recommendations (an admin has the sidebar's). `authShell` loads no script, so every action on the page is a plain form post and nothing on it may need one. `accessFor` classes `/settings/account` and the paths under it `accessSignedIn`, ahead of the rest of Settings' `accessAdmin`; under `--auth-mode=anonymous` the path is not found, as any unknown path under Settings. The page stays `Cache-Control: no-store`. Guards: `TestTheAccountPageIsASettingsPage`, `TestSettingsLeadsToTheAccount`, `TestAccessFor`. Checked in a browser at desktop and phone widths, both roles, the boosted open from Settings and a failed reset, against the real handler with fake accounts.

**The Plex page is one of Settings' pages, read only (2026-12-16, ADR-0032).** `/settings/plex` (`views.PlexPath`, `views.SettingsPlex` in `ui/views/settings_plex.templ`, handler `ui/plexconfig.go`) is drawn as the account page is and shows the PlexServer named `plex` and every PlexLibrary as the data service carries them (`PlexServerService`, `PlexLibraryService`: Get and List only, since both are declared in the cluster): where the declaration stands (Applied with the answering pod and time, Paused with the plan as its own group, or the reason and message it was refused), the server's settings ("As Plex has it" where a field is unset), the metadata providers as cluster-plex registered or refused them, each library (type, agent, projected or scanned by Plex, former titles, then its section and folders in Plex or why not), and the sections no library declares. A status whose condition is of an earlier generation reads "Waiting for the manager", never as current. The manager's condition messages are lower-case clauses; the page makes each a sentence (`joinSentences`). With no PlexServer the page says Plex is configured by its chart. Settings' first group is a "Plex Server" row (where it stands and how many libraries); no data service, no row. Guards: `TestThePlexPageShowsTheDeclarationAndWhatClusterPlexAnswered`, `TestAPausedPlexServerShowsItsPlan`, `TestAStatusOfAnEarlierGenerationIsNotShownAsCurrent`, `TestSettingsHasAPlexRow`, and `TestEverySettingsServiceAnswersThroughTheStore` (read-only kinds made through the manager's client). Checked in a browser on the preview rig (applied, paused with a plan, a drifted, a failed and an applied library, an undeclared section, and the Settings row).

**An import list may name one person's wants (2026-12-29; the recommender design §10, owner: "for missing recommendations of a certain weight, items should be added to the import list and downloaded", "Weight should be >= 8/10 - no upper limit", "One import list per person").** `spec.recommended: {user, minScore}` is one more source beside trakt, plex, tmdb, mdblist, llm and the rest (exactly one; movie and series only, admission refuses another kind), shown in the Import lists form as "Recommended for one person". `user` is the name a PlexCollection's `spec.recommended.users` names a person by (`recommend.PersonName`, any case); `minScore` is in tenths (80 = 8.0, the default; 60 to 100). A **want** is a title the catalog holds and the server lacks, a film or a show, that the person has no signals entry for, is not ruled out of, may play under their share's content-rating filter (the section of their share cannot be asked of a title that is in none), and whose steadied score is 7.0 (`wants.Floor`) or more with a confidence of 0.2 (`wants.MinConfidence`) or more. The confidence floor is a call the owner may overturn: with no evidence the steadied score is the community rating alone, and a title nothing they watched resembles is no recommendation for them however well rated. The recommend agent's settler writes each managed person's record, at most 200 (`wants.Max`) best first, to `clustarr-recommend-wants` (key the account; `pkg/recommend/wants`) whenever their signals change and it differs from the record that stands (`wants.Same`), each want keeping its first `at` and naming the three watched titles it most resembles. The import agent reads the bucket (`pkg/importlist/recommended`), finds the person's record by username, keeps the wants at the list's bar of the list's kinds and answers them as items with their TMDB, TVDB and IMDb ids, so the add, search and download are the usual ones; a person with no record yet is an empty list. The refresh floor is an hour. The list's `defaults` and `libraries` choose the root folder and quality profile as for any list. Guards: `pkg/recommend/wants` tests (what is wanted and what is not), `pkg/importlist/recommended` tests (the bar, the kinds, a missing record), `TestASettleKeepsThePersonsWantsEvenWithNoCollection`, `TestAdmissionHoldsACollectionToMoviesAndSeries` (the bounds) and `TestAdmissionMatchesYieldableKinds`.

**A Plex list may follow its Home's managed members (2026-12-30; the Home watchlists design, owner: "Investigate, design and implement a method to properly retrieve managed plex user watchlists for importing in clustarr").** `spec.plex` is no longer empty: `accounts: own|managed` (unset is own, and no default is written into a list that says nothing) and `members`, the managed members read by the Home's name for each, empty for every one. The form's "Plex watchlist" group draws both: "Whose watchlists" ("My own", "My Plex Home's managed members"; its unset choice reads None as every optional choice does) and "Managed members", one per line, drawn only for managed (`Only`). **A hidden field still posts what it held** (settings.js disables only a hidden section's required inputs), and the CRD refuses names without managed, so a list turned back to its own account was refused with the names it had: `shapeImportListProvider` drops `plex.members` unless accounts is managed (`TestAPlexListKeepsItsMembersOnlyWhileItFollowsManagedMembers`; found in the browser, 2026-12-30). Checked in a browser on the preview rig: a new list saved `{accounts: managed, members: [...]}`, an edit to "My own" saved `{accounts: own}`, and None saved `{}`. What the list does is the import agent's (`pkg/importlist/plex.Home`): it reads nothing through the ui.

**Member PINs and Requested By (2026-12-30; owner: "Build it").** A list of a Plex Home's managed members takes each PIN-protected member's PIN in its own Secret under `pins`: the form's Credentials group gains **Member PINs**, a password field like the token's, drawn only for provider Plex with "Whose watchlists" on managed members (`and(whenProvider("plex"), when("plex.accounts", "managed"))`), its help giving the form (`Robin: 1234`, commas between). An item such a list added says who asked: `views.Detail.RequestedBy` from the data service's `source.requested_by`, a row **Requested By** in the page's Information for a film and a show (`data-fact="requested-by"`), absent when nobody is named (`TestAnItemAHomeListAddedSaysWhoAsked`). Checked in a browser on the preview rig: the row on a film and a show, none on a film another list added; the PINs field hidden until both choices are made, hidden again on "My own", and a save writing `pins` into the list's Secret.

**The owner's row, profile images and Change Image (2026-12-30; owner: "Managed users should be listed under the owner account in the UI", "Managed users and the logged in user should display the profile image and allow updates to the profile images").** The Users page's list opens with the Plex server's owner, once the manager has read who that is (`PlexSharing` `status.ownerID`, with the new `status.ownerTitle` and `status.ownerThumb` from plex.tv's `GET /api/v2/user`), on a platter of its own with the managed members of the owner's Plex Home under it, each row starting where the owner's name does (`[data-user-member]`): a member a PlexUser declares and one none does alike. A managed member is a Home member plex.tv reports with an id, no username and no email (`ui.managedMember`, the data service's `ManagedMember`); a Home member with an account of their own stays in the list below, with everyone else. Before the owner is read there is no owner's row and the lists are as they were. Every row and the account page's first row show the account's image over its initial's tile (`views.avatar`, `[data-avatar]`, round): the tile shows until the image loads and stays when there is none. The image is `/art/search` of the address the manager read, so the browser loads no plex.tv address (ADR-0011); the proxy's allowlist gained `plex.tv` and `assets.plex.tv` (an avatar is `https://plex.tv/users/<id>/avatar?c=<time>`, which redirects to a drawn initial at `plex.tv/avatars/` or to the account's own image at `assets.plex.tv`, seen 2026-12-30).

Change Image (`views.changeImage`: a label dressed as a button around a file input, posted by htmx on `change` as multipart, `POST /plex/users/avatar`) is on the owner's row and a declared managed member's, and the account page has a plain form for it (`POST /settings/account/avatar`, the owner only). Those two are the only images the owner's token can set at plex.tv, and the owner's is the only token kept: a friend's, and a Home member's with their own account, is shown and the page points them at plex.tv. The ui makes the upload the square PNG Plex Web sends (`ui/avatar.go` `squareAvatar`: the centre square, upright by the JPEG's EXIF orientation, at most 1024 a side; a source over 32 megapixels or 24 MB is refused) and asks `PlexSharingService.SetPlexAvatar`, the first ui write that is neither a spec patch nor a create: it writes no object. The data service resolves a PlexUser to the member's plex.tv id from its status and refuses any that is no managed member; the manager's Plex users reconciler sends `PUT /api/v2/user` as multipart (`avatar`, and `userId` for a member; read from Plex Web 4.163.0's bundle) and asks for its pass out of turn (`Reconciler.Again`, a channel source), so the new address is in the statuses in seconds, not at the next five-minute turn. On a replica that does not hold the lease the ask is dropped and the turn's pass answers. The upload's answer waits up to 8 s for that address (`avatarWait`) so the page it redraws shows the new image.

Deploy order: `status.ownerTitle` and `status.ownerThumb` are in the PlexSharing CRD, and a status apply that names a field the installed CRD lacks is refused whole, so the CRD is applied before the manager is rolled. Not proven: an upload against plex.tv itself (every test is against `sharingtest`'s fake, which reads the form as a server does; the request's shape is Plex Web's own), so whether plex.tv changes the `c=` of an avatar's address on a new image is an inference from its being the account's update time; if it does not, the ui shows the old image for up to an hour (the proxy's cache and `max-age`). No crop chooser: the centre square is used.

**Pull to refresh, the Users list on a phone, Add Managed User (2026-12-30; owner: "Update the UI for iOS so that scrolling up past the top of the page refreshes the page without pulling the background down past the top bar", "the buttons go off the screen and do not fit nicely in the containers", "less margin on the left for managed users", "We should be able to add managed users from this page"; the designer's four rulings of that day).** Style guide §4.3 (Pull to refresh) and §7.1 (The Users list).

*The pull.* iOS rubber-banded the document, which dragged the sticky top bar and the fixed backdrop's first paint down with it and showed the black above the gradient. The root no longer overscrolls (`overscroll-behavior-y: none` on `html, body`), and `ui/assets/js/pullrefresh.js` makes the gesture itself on a coarse pointer: a spacer under the top bar opens as the finger travels, a spinner sits in it, and a release past 64 px fires `pull-refresh` on `#page-refresh`, the shell's in-place redraw. Nothing is transformed; the bars and the backdrop do not move. Measured in Chromium at 402 px with touch events: the top bar, the back button and the tab bar held their place through the whole pull while the title moved 122 to 212; a short pull asked nothing; a full one asked exactly one `GET` of the page and left the state clean; no pull from a scrolled page or on an editor. **Not seen on a device:** whether iOS Safari and the installed app honour `overscroll-behavior-y: none` on the root as Chromium does (Safari has since 16) is the one thing a phone has to show; if it does not, the gesture still refreshes but the bounce stays.

*The Users rows.* At 402 px a declared member's three text buttons ended 25 px past the card, rows were 122 to 518 px tall, and a managed member's avatar began at 72 px. Under 40rem a row is now one target with a trailing "…" and chevron, 64 to 108 px tall, every row starting at 32 px; the row's buttons stay in the markup undrawn and the list's row menu (`usersRowMenu`, `invitesRowMenu`) presses them. The owner's name links to the profile page. "Managed" replaces the repeated account on a managed member's line. `restrictionLines` merges and shortens what a restriction profile lists (a Younger Kid's forty ratings, twice). From 40rem nothing changed but the owner's link and the avatar's stand-in (`[data-avatar] > img[data-art-slot]`, transparent, so a failed image shows the initial's tile, not a grey disc).

*Add Managed User.* `GET /plex/users/managed/new`, `POST /plex/users/managed` (`handleManagedUserCreate`): the form is checked whole first (the name, the profile, the share, that no PlexUser has the name, and that a restriction profile comes with no hand-set restrictions, which plex.tv would not keep: such a user would read `NotKept` for good), then `Actions.CreatePlexHomeMember` asks `PlexSharingService.CreatePlexHomeMember`, the second ui write that writes no object, and only then is the PlexUser created (`home: true`). The manager's `Reconciler.CreateManaged` reads the Home first and refuses a name it has (any case), since the call is not idempotent; then `sharing.TV.CreateManaged` sends what Plex Web 4.163.0 sends, read from its bundle: `POST /api/v2/home/users/restricted?friendlyName=<name>` with `restrictionProfile=little_kid|older_kid|teen` only when one is chosen, and an empty body. A member made whose PlexUser was then not saved is answered 502 with where it is (under the owner, with Give Access). Nothing from here deletes a Home member. **Not proven:** the call has never been made against plex.tv (every test is against `sharingtest`'s fake); what plex.tv answers for a name its Home has, and whether an account with no Home yet gets one made by this call, were not seen. Kind proof owed with the rest of the Users page's.

*Live on talos since 2026-12-31 00:17Z (owner, 2026-12-30: "Push and deploy"; Helm rev 905, chart 0.6.40 unchanged, no CRD).* `image.ui.tag` and `image.clustarr.tag` went from sha-d3eb0e7 to **sha-a7ebe6d** by a HelmChartProxy patch (cluster-bootstrap c4512cc has the same edit); native stayed sha-d3eb0e7. The manager and the ui restarted on the new image, the agent Deployments on their unchanged one (the chart's version label), and the Live TV executor, the engines and Plex did not. sha-a7ebe6d is **not main**: it is the temporary branch `deploy/users-mobile`, d3eb0e759 plus b56bca6d1 and 3cb3707a9, built by a dispatch of the release workflow, because main also held the Postgres address change (ca315909b), which had run in no cluster and was not this roll's to ship. So: the next manager or ui image must be cut from main at or after 3cb3707a9, or it takes this work away; once a roll of main has replaced it, delete the branch (local and origin). Checked after the roll: every pod ready with no restart, no error in the manager's first minutes, the ui serving `/static/js/pullrefresh.js` and the stylesheet's pull rules. Not done live: a pull on an iPhone, and Add Managed User itself, which is a write to the owner's Plex Home and waits for the owner.

*Seen on the owner's iPhone (owner, 2026-12-30, of "Pull to refresh on your iPhone": "Works").* The pull refreshes on the device from the sha-a7ebe6d ui, so the "not seen on a device" above is closed for the gesture; the owner said nothing of a bounce remaining. Still not done live: the row menu's Change Image file chooser on a phone, and Add Managed User.

*The branch image is gone (2026-12-31 00:51Z).* Another session's roll of main on the owner's word (Helm rev 906, chart 0.6.41) put the manager and the ui on sha-e899a42, main at e899a42d0, which holds b56bca6d1 and 3cb3707a9: the work is on talos from main now, and `deploy/users-mobile` is deleted, locally and on origin. Nothing above about sha-a7ebe6d describes what runs any more.

**An interactive search's releases are list rows on a phone and a fixed table on a desktop (2026-12-30; owner: "Fix the interactive search table rendering for mobile and all platforms - the columns are unreadable with vertical text titles").** The rule is the style guide's §7.2, "the releases of an interactive search", with §2.5's two roles and §5.8's exception; the code is `ui/views/search_tables.templ` (the one table and its rows), `ui/views/releases.go` (columns, facts, names, ids, the alert's words), `SearchPanelView` and `grabCell` in `ui/views/episode.templ`, and the block "Interactive search: the releases" in `ui/assets/css/input.css`. Not pushed and not on talos when this was written.

*The defect.* The name's cell alone could wrap, and at any character (`break-all`), in an auto-layout table whose other cells were `nowrap`: the others kept their widths, the name was squeezed to one or two letters a line, and the table still scrolled sideways. Measured in a phone's sheet (354 px): a 44 px Title column, rows 328 to 416 px tall, 397 px of sideways scroll; a tablet's sheet the same at 47 px. Now the panel is a container and its releases answer to its width: a list row under 64rem (rows 102 to 184 px on a phone, the name's box 243 to 286 px), a `table-layout: fixed` table from there whose name column is never under 24rem (428 to 544 px measured). The Title column leads in every kind; the indexer and the protocol share Source.

*The owner's words that shaped a row, each over the designer where they differ.* "The first row of text for the phone view looks too large to me - also, it looks redundant - ie it includes the AZW3/EPUB which is already a label below. The label pattern will look cleanest with minimal info in the title - possibly just the Author and title, maybe year - possible we should put author on another line" (`displayName`: the name is Footnote 600 and drops what its badges say; the by-line). "The alert text could be on one line with the icon and cut off - with the ability to click it to view the full text. What we really want to see is the source, the download type, the size, the release group (if relevant - but parsed into another pill/label), the format, and the score" (the six primary facts; `ReleaseRow.Group` from the decision's parsed group). "For items like EPUB (format), the KiB count, indexer source, etc - it might look better to use shadcn-templ's badge component", and for the warning line "a new component that will work perfectly": the vendored `trace`. The designer had ruled text, not pills, and a badge for state alone (§5.8); the owner's word is the exception recorded there.

*Why the band's state is the server's.* The panel replaces itself by a plain `outerHTML` swap every two seconds while its search runs (it must: see the self-polling rule above), so nothing may live in the page alone. The band of other titles is a link that asks for the panel with it open (`?others=open`, `SearchPanel.Others`, `withView` and `viewQuery` in `ui/season_search.go`), carried by the poll, the filter, the grab and the no-script redirect; a closed band draws no row, which also keeps a hundred other-title rows out of every poll. A rejection line is a client collapsible, so `shell.js` remembers the open ones by their panel's id (`lineID`, a hash of the guid) and opens them again after each swap. The download control keeps `grabID` through its four states for the same reason.

*Vendored.* `shadcn-templ add trace` (CLI v2.0.0-beta.10) brought `ui/components/trace`; it needs `collapsible.ContentProps.KeepMounted`, so `shadcn-templ add collapsible --overwrite` updated the collapsible, two `baseui` scripts and the script bundle (`shadcn-templ-da4071530b062c8c.js`). After it, the collapsibles and the menus and selects of the author, artist, movie, indexer form and Users pages open and close as the build before did, on a phone and a desktop, with no new console error. The trace's trigger takes `lineTrigger`'s attributes so the line names its panel while closed too, as `disclosureTrigger` does for every other disclosure.

*Checked.* Chromium at 375, 402, 834 and 1600 wide, in the sheet and on the page, for a book, an episode (closed and open band), an album and an audiobook, from fixtures drawn by the real template: no sideways scroll and no document overflow anywhere; the line opens, stays open through a real htmx swap, closes and stays closed; the alert reads "Download rejected release?" with Cancel and Download Anyway. The first captures were of two live Searches, which expired before the last build; nothing was grabbed and no Search was made for the check. Not seen on a device.

*Not taken.* The designer's 16 px between a sheet's tabs and the panel's summary: the gap is the sheet frame's rule for every tab of every sheet (`[data-form-dialog] [data-slot="tabs-list"]` in `ui/assets/css/modal.css`), not the panel's. The secondary facts on a line of their own: they follow the indexer's badges for as long as the line has room, which saves a line a row on a phone.

**A provider's Markdown is read, and set by the typeset (2026-12-30; owner: "Notice how Dostoyevsky's author page has html and markdown - we should use shadcn-templ's typeset to remedy this `class=\"typeset typeset-docs\"`").** Open Library's biographies and descriptions are Markdown, often inside HTML wrappers of the provider's own (`<div lang="en">…</div>`, `<hr/>`), and the author and book pages printed them: "<div lang="en">Russian novelist **Fyodor…". `ui/prose` (`prose.Render`) reads one: goldmark (v1.8.8, new in `go.mod`; CommonMark, a bare URL a link, a typed line break kept) and then an allowlist writer over `golang.org/x/net/html`, which is the only writer of the result. Paragraphs, emphasis, links, lists, quotes, rules, tables and headings (from h3 down) are written; what runs or loads (script, style, frames, svg, images, forms) goes with its contents; any other element is opened and its text kept; no attribute survives but a link's absolute http or https address, a list's start and a language tag. A wrapper's `lang` is written on the blocks inside it, so the Russian half of that biography is `lang="ru"`. A link opens in a new tab with `rel="noreferrer nofollow"`, and a relative one is its text (it would point into this site). `views.proseOverview` writes the result unescaped inside `<div data-overview data-prose class="typeset typeset-docs line-clamp-3">`, under the clamp and "More" every item page has; a description with nothing to draw (an image alone) draws no overview.

*The typeset.* `ui/assets/css/typeset.css` is the registry's file as the owner placed it, imported after Tailwind in `input.css`; nothing in it is edited. The preset `typeset-docs` is ours, beside the Prose role's rule in `input.css`: the role map's Prose at every width (the typeset's own step up under 48rem is not this app's ramp), with the secondary label and the separator for what the typeset mutes and rules. Any other page that draws rendered prose uses the same two classes.

*Which kinds.* On the owner's library the stored overviews with markup are an author's (4 with an overview, 2 with Markdown, 1 with HTML), a book's (108, 16 and 1; 43 with typed line breaks) and a comic's (ComicVine's HTML, which `ui.providerText` has made plain paragraphs since 2026-12-14 and still does). Movies, series, artists and audiobooks hold plain text and are drawn as before: a plain overview is not run through Markdown, which would read "1984. In a year…" as a numbered list. A feed's summary of a book (`ui/opds.go`) reads the same text as plain prose (`proseText`: `prose.Render`, then its text), so no "**" or "[Source](http…)" is left in a reader app either. `views.plainText`, the regular expressions that removed some of the marks since 2026-11-28, is gone; a "([Source][1])" citation it deleted is now a link, which keeps the attribution the text asks for.

*The cap.* No schema caps an overview and Open Library's text is anyone's to edit. goldmark reads prose in linear time but has inputs that cost the square of their length (mismatched emphasis marks, unclosed links, nested brackets or list markers on one line: 2 to 4 s at 64 KiB, measured). `prose.maxSource` is 16 KiB, about 0.15 s for the worst of them, against 7.4 KB for the longest overview stored; what is past it is cut at a paragraph's end and marked with "…". Nesting is written 32 deep, and markup the parser gives up on is drawn as the text it is.

*Checked.* The package's tests feed it the four stored texts (`test/data/prose`, written from the store, not retyped), a table of constructs and of things that must not pass, and a fuzz target whose seeds run with every `go test`; each output is parsed again and held to the list of elements and attributes. `TestAnAuthorsBiographyIsReadNotPrinted` draws the stored texts through the author and book pages. In Chromium at 402 and 1600 wide the author's page and two books' clamp to three lines with "More", open to their paragraphs, keep Body 17/24 and 15/22 as before, and scroll nowhere sideways. Not seen on a device: the three-line clamp over several paragraphs in Safari (the comic page has drawn the same shape since 2026-12-14). Not pushed and not on talos when this was written.

*Found beside it, not this work's.* `go test ./test/guards` fails on main in two tests that predate the session: `TestUILinksNoAppOrManagerCode` (the ui links the archive readers through `pkg/mediainfo/pages`, since the OPDS work of 2026-12-15) and `TestEveryTickerIsListed` (`ui/auth.go` `pinToken` and the import-list worker's `keepAlive` have no row).

**A release's row names it by its parts, and a badge is drawn by its kind (2026-12-30; owner, of the phone's sheet: "We can align the author name to the right when there's enough space. For Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook - we should parse the title and display it as we are the others. We should also parse the edition/published ie (Everyman's Library Classics) (2005) - and display the year and edition accordingly. The badges should be colored/styled based on the information they hold. So EPUB and AZW3 would be styled the same as the format. Score should contain just the score number and a relevant icon").** The second round on the rows above; style guide §7.2, §5.8's amendment and §2.5 hold the rule.

- **The reading** is `ui/views/release_name.go` (`displayName`, `bookName`, `readBook`). A book's and an audiobook's name goes through `release.ParseKind`, the parser the decision reads it with, so the row shows what the decision understood: title, author, year, and each bracketed group that is no tag as an edition (the parser lists those among the book's titles). A group that opens with its year ("(1972, Penguin)") gives the year and leaves the rest an edition.
- **A scene name has no shape** ("Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook": no " - ", no " by "), and the parser refuses it. The row reads it by the searched item's author: `searchPanelFor` hands the panel the Book's Author's name (an audiobook's metadata authors, else its Author's), only for a search with a result to name; `creatorRun` finds the whole of that name among the release's words, in its order, in another ("Last First") or run together, never by a part of it ("King" is as likely a title's word); the words left are handed to the parser behind a placeholder author. The by-line is then the item's author as the item writes it. With no author known, or none found, the name's words stay together and only its tags leave.
- **The parser cuts a title where nothing but its own tags follows**, and a scene audiobook carries others between ("2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested"), so a name read by its words is cut at its last year that only tags follow (`titleAndYear`, with `release.IsBookNameTag`), after its group and a reposter's suffix are taken off (`sceneGroupCut`).
- **Nothing a person chooses by is lost** (`bookNotes`): a narrator ("Read by ..."), "Unabridged" and the tags a name ends with ("RETAIL", a language, a bitrate, a group the parser read none from) follow the badges as text. An ASIN and the kind's own word ("eBook", "Audiobook") are printed nowhere but in the name's tooltip. `TestABooksNameLosesNoWord` holds every word of every case and of the parser's corpus (`test/data/releases`) to being printed somewhere.
- **The ui does not link `pkg/decision`**, whose second reading of a book's name (`identity_bookname.go`) is anchored on the item's titles and is the one that grabs. The row's reading is for the eye alone and anchors on the author; where the two differ the rejection line says what the decision made of it.
- **The designer's ruling on the badges** (one consult, the Apple UX designer agent): two hues to a row, indigo for the format or quality and purple for the protocol, because only those two facts have a small fixed vocabulary; the rest by fill against outline; the score a `gauge` and its number with a true minus, nothing or less in the secondary label; the year after the name and the edition on a line of its own, never a capsule; the table's Score column stays a plain number under its head. **One point of the designer's was not taken:** it advised leaving scene names as they are, and the owner asked for them read. **One caution stands:** on a phone the by-line is at the right in a row whose pair fits and under the name in one whose pair does not, so it changes side between rows.
- **Checked in Chromium** against fixtures rendered by the real template (a panel's seven kinds of row, the owner's two names among them), at 375, 402, 834 and 1600 wide, in the sheet and on the page: a list under 64rem and a table from there, the name's column 456 to 568 px, nothing scrolling sideways; each badge's ink against the pixels behind it at 5.4:1 or better; the rejection line opens, stays open through the panel's swap and closes, and the override's alert names the release as the indexer gave it. **Not seen on a device.**
- **Left as it was:** a long indexer name still breaks inside the table's 7rem Source column, and a rejection line's region stops two pixels short of the row's foot in a table row whose Source cell is taller than its name's.

**The phone's bottom sheet is attached to the screen and opaque (2026-12-30; owner, of the sheet a book's search opens in: "I also think our bottom screen popup modals in mobile view could be stylized more simply to better match Apple's native apps. While liquid glass looks great in many places, the highlighted border is unnecessary since it's at the edge of the screen and should be simplified to match Apple's native app styles").** Style guide §4.5.4, Frame, holds the rule.

- **The frame.** Under 40rem every `dialog-content` and the pending frame stand on the screen's left, right and bottom edges, top corners 34, foot square, in `--platter-solid`: no sheen, no blur, no rim, no shadow. Inside it `--platter` is `--platter-solid-2`, and a form sheet's header and footer bars take the sheet's fill (`ui/assets/css/modal.css`). `--sheet-foot-r` is retired, and with it its atom in the style guard's radius rule. The short landscape card, the centred card from 40rem and every alert are unchanged, measured the same as the build before (834, 1194 and 1600 wide, and a phone on its side).
- **This reverses the owner's frame of 2026-12-08** ("selects that come from below ... properly frame the bottom of the screen": 8 from three edges, foot corners concentric with the display). The designer's ruling (one consult, the Apple UX designer agent; its account of Apple's own sheets was from memory): the rim, the glass and the inset are one decision, and an inset frame with its rim taken off reads as a card that missed its edge, so the simpler frame is the attached one. If the owner wants the float back, the smaller change is the old geometry with `box-shadow: var(--shadow-4)` alone.
- **The fill below the foot.** The drag's rubber band (`sheetdrag.js`) lifts a sheet by up to its `room`, the lesser of its height and its top: 29 for a full-height sheet, 157 for one half the screen tall dragged from its header to the screen's top, 224 from its foot. The designer's 128 was short of that, so the fill is 256 (`--sheet-fill`, four `box-shadow` copies 64 apart; a spread would round the copies' corners out past the sheet's own). Measured by a held finger in Chromium on a sheet held to half and to three tenths of the screen: every pixel under the lifted foot is the sheet's.
- **The top edge has no hairline.** The scrim's step marks it: 1.17:1 over a dark page at the 45% scrim, which is a native dark sheet's step over black; a deeper scrim adds nothing over a page already near black, so it stays 45%. Increase Contrast draws the hairline.
- **Contrast inside it** falls, since a group is now #2c2c2e and not glass over a dimmed page: the indexer's badge and a score of nothing or less 4.62:1 (5.43 on the page), the format's 5.29, the protocol's 5.65, secondary text 5.52. All hold 4.5:1; a fill any lighter under secondary ink would not.
- **Checked in Chromium** at 375 and 402 wide: the detail sheet, the search tab and a root folder's form, each flush to three edges; the pending frame is the frame that lands in it (same edges, corners and fill); after a close no sheet is left and the foot's bars are back; no request but GETs went. Not seen on a device: the drag under a real finger, and Safari's own bottom bar in a tab.

**A release's row: the author under the name, badges on two flowing lines, one line of text, and a rejection that opens in place (2026-12-30; owner, of the phone's sheet: "We now need to figure out proper placement for the badges. The badge text should also be the same casing - so probably lowercase (except for something like MiB or KiB which needs the casing preserved) ... Title / Author / (badge)(badge)(badge) / 2 years - ext data ... with additional attention to grid alignment so we don't have multi rows of badges with the time in the same row").** Style guide §7.2, §5.8, §2.4 and §2.5 hold the rule; `ui/views/releases.go` (`releaseBadgeLines`, `releaseText`, `scoreShort`, `reasonsHTML`) and `search_tables.templ` the code.

- **Built twice in the day.** The designer's first ruling was badges in columns the whole list shared (subgrid from the rows' group: format over indexer, size over protocol, score over group). It passed every check the designer set (one left x per kind, nothing cut, nothing scrolling) and looked wrong: a track as wide as one row's "myanonamouse" left 60 to 70 of nothing after every "epub". The owner, of the capture: "Did you show g2-open-phone-app.png to the UX designer agent yet? the badge alignment does not look good". Shown the built row, the designer withdrew it ("My shared-column ruling was the mistake ... the gaps carry no meaning") and ruled the flow that stands: two fixed lines of capsules at their own widths, 6 apart, the protocol leading the second. **A ruling made on arithmetic is shown the pixels before the owner is**: the same agent was sent the rebuilt captures and passed them.
- **What stands.** The by-line always a line of its own (it alternated sides for a day). Badges: format or quality, size, score / protocol, indexer, group; one line of six from 40rem (the designer said 48rem; six fit from 640, measured at 668 and 754, and a tablet's panel is 754). Lower case in the stylesheet but the size and the score, the source's casing as each badge's `title`. A score from ten thousand short under 40rem. The text line: age, peers, languages or bitrate, notes, parts; no leading or trailing dot (each fact leads with its dot, the line is cut 14 at its start). The table: the by-line under the name, the group's badge under the format's or quality's, Source 8rem and Score 6rem, the text line for what no column says.
- **The rejection line opens in place** (owner, the same day: "the warning text appears to be duplicated - can we have the dropdown simply reveal the remaining text instead of re-printing the first line?"). The line's text is its reasons as spans; closed it is cut, open it is not, a reason a line with 4 between two (the designer's one change to the open state). The trace's panel is rendered empty and hidden in CSS, because `shell.js` and the vendored collapsible know a line by its panel's id. A line whose text already fits opens to nothing new; its chevron is still drawn.
- **Not added:** the designer asked for an inset hairline between list rows; every row but the last already draws one (the table row's rule: 0.5px, white at 16%, inset 16), which a downscaled capture does not show.
- **Checked in Chromium** on fixtures drawn by the real template, at 375, 402, 834 and 1600 wide, sheet and page, for a book, an episode (band closed and open), an album and an audiobook: neighbouring badges 6 apart (4 under 22.5rem), two lines 4 apart under 40rem and one from there, one left x for the name, the by-line, the edition, each badge line and the text line, no badge cut, nothing scrolling sideways, the download control at one x, the rhythm 2 / 6 / 6 / 4; a rejection line opens to four lines with its text printed once, stays open through the panel's swap, and no badge moves across a swap; the override alert still asks. Contrast inside the phone's sheet is as the sheet's record above. Not seen on a device.

**Models in Settings (2026-12-31; owner: "I mostly want to manage the models within clustarr's ui"; ADR-0035, model host design §5.8 and §12).** A group "Language models" with one category, Models (`brain`, purple), reading and writing `Model` through the data service's `ModelService`.

- **A row's one line is the reason, while there is one.** A settings list draws the first line of a card's description and hides the rest (`input.css`, `[data-settings-list]`). The card first put its source first and its node, time and reason on later lines, so an unschedulable model showed nothing of why: seen only in a browser, and its test passed, since it asked whether the words were in the page. The first line is now the Ready condition's message while a model is waking or failed and its source otherwise, and `TestSettingsModelsCards` reads the first line.
- **The form** is the spec in six groups (Model, Gated repository, Resources, GPU, Placement, Cache). The cache is read-only on an edit: the kind refuses a change of it. The engine is hidden while there is one. A new model's Mode reads "None", which is Asleep.
- **Not there yet:** a wake or sleep button on the row (it is the form's Mode), and a phase that moves without a reload.
- **Checked in Chromium** against the kind rig at 1280 and 390 wide: the list with a ready, an unschedulable and an asleep model, the add sheet and an edit sheet.


**One script, built and minified ahead of time (2026-12-31; owner: "Update our project to use just the minified results of the codegen").** `ui/ui.go` holds two `go:generate` lines the owner wrote: Tailwind (`go tool tailwindcss`, the owner's `appkins/go-tailwindcss` v4.3.5) builds `assets/css/app.css`, and esbuild (`go tool esbuild --minify --bundle assets/js/input.js`) builds `assets/js/app.js`; `make assets` runs them (`css` and `js` are its other names; the standalone Tailwind CLI v4.3.3 and its sha256 table are gone from the Makefile). The Shell's head links the stylesheet and that one script, deferred (`views.appScript`; `headLibraries` and `headScripts` are gone), then the component bundle. The binary embeds `app.css` and `assets/js/*.js` and no script source: `/static/js/library.js` answers 404, and the service worker's install list, which is every embedded file, shrank by itself.

**The bundle has a source map; tree shaking removes nothing (2026-12-31; owner: "Bundle our scripts and css using `github.com/evanw/esbuild`. Should include Tree shaking, minification, and source maps").** ui.go's esbuild line carries `--sourcemap`: `ui/assets/js/app.js.map` (1.3 MB, 453 KB gzipped, 32 sources with their text) is committed beside the bundle, whose last line names it; the script's bytes are otherwise the same. It is embedded and served at `/static/js/app.js.map` as `application/json`, `no-cache`, and is **not** in `staticDigests` (`sourceMap` in `static.go`): no `?v=`, not in the worker's install list, no part of the build's name. Only a browser's developer tools ask for it (a plain load of a page at three sizes: 0 requests; the debugger reads `sourceMapURL: app.js.map`), so the app pays nothing for it, and a roll's bundle never meets the last one's map. The sources are this public repository's files, comments included. `TestTheBundlesSourceMapIsItsSources` holds the map to the scripts as they stand (a script edited and not built again fails there and in `TestTheBundleIsBuiltFromItsSources`), the header, the type and the worker's list. **Tree shaking** is on whenever esbuild bundles; it removes 0 bytes here, since every script is imported for its effects and exports nothing. **The stylesheet stays Tailwind's**: `app.css` is built and minified by `go tool tailwindcss`, which esbuild cannot replace (it does not know Tailwind's directives); passing its output through esbuild's minifier as well takes 413,915 bytes to 411,693 and 66,958 gzipped to 66,803, so it is not done. Not asked of the owner again: say so if a stylesheet map or that pass is wanted. The vendored component bundle (`shadcn-templ-<digest>.js`) is upstream's, minified as shipped, with no map.
- **`assets/js/input.js` holds the order** the two lists held, with the reasons, as imports. A new script is an import line there; a script edited ships only once the bundle is built again, which `TestTheBundleIsBuiltFromItsSources` holds by running ui.go's own line and comparing bytes (`TestThePageLoadsTheBundleAndNoSourceIsServed` holds that every `assets/js/*.js` is imported and none is served).
- **A bundled file is a module: its top-level names are its own.** The classic builds of htmx and Idiomorph made their globals with a top-level `var`, which esbuild scopes (it wraps htmx, which uses direct `eval`, as CommonJS), so the first build ran with no `window.htmx` and no `window.Idiomorph`. `assets/js/globals.js` names both from upstream's module builds (htmx 2.0.4 `dist/htmx.esm.js`; idiomorph 0.8.0 `dist/idiomorph.esm.js`), and the morph extension is upstream's `dist/idiomorph-htmx.js`; `htmx.min.js` and `idiomorph-ext.min.js` (byte for byte those releases) are deleted. Every script of ours is an IIFE that speaks through `window.clustarr`, so nothing else leaned on a shared top level. esbuild warns of htmx's direct eval at each build; it is htmx's own `js:` evaluation and is left.
- **What one deferred script changes.** htmx, its extensions and guide.js no longer block the parse. htmx does nothing before DOMContentLoaded either way. The guide's inline `clustarr.guide.place(...)` finds no placer on a cold load, so guide.js places the guide as it runs, once the page is parsed (its last lines); a boosted arrival, a filter's swap and a history restore are placed in the swap's task as before. Measured on a cold load of `/livetv/guide` in headless Chromium against talos: first paint 416 ms, the page parsed at 528 ms, DOMContentLoaded 707 ms: the first frame can show the guide's panel with its hours and programmes still hidden (never a wrong time), about 0.1 s before they appear. That softens R5-content-B5 ("right from its first frame") on a cold load only; putting guide.js back as a parser-blocking file of its own (a second esbuild line) would restore it, and was put to the owner. Also: an error thrown at one file's top level now stops every file after it in the order, where each script tag failed alone; and the seven scripts with no "use strict" (art, feedback, jump, portals, pwa, settings, shell) now run strict, as all module code does (the Clustarr UI session's scan found no implicit global).
- **Checked in Chromium** against talos through the GET-only proxy: `window.htmx` 2.0.4 and `Idiomorph.morph` there, Movies filled its 1,494 cards over the stream, a sidebar link swapped the page in the same document, the guide was placed on now, an import list's edit sheet opened, and no page error was logged.

**A pull's touch listener is passive, and turns blocking if the page moves (2026-12-31; owner: "6. Make the scroll start passive. Pull to refresh adds a non-passive touchmove listener for any touch that starts at the top of a page (pullrefresh.js:88) ... Stopping the bounce in CSS (overscroll-behavior) would let the listener be passive, but that needs a device check." -- "Approve").** Style guide §4.3. A non-passive `touchmove` listener made every scroll that began at a page's top wait for script before its first frame. It was non-passive only to stop iOS's rubber band, which `overscroll-behavior-y: none` on the root (`input.css`, since 2026-12-30) stops already on an engine that honours it (Safari since 16). Nothing that runs here can see that band, so `pullrefresh.js` corrects itself: a touch starts passive where `CSS.supports` the property; if the page then moves (`scrollY` below -1, or the visual viewport's `offsetTop` more than 4 px at scale 1, read at each `touchmove`, `scroll` and `touchend`), the listener is re-added blocking for that touch, for the session, and for later loads of the same build (`localStorage` `clustarr.pull.bounced` holds `data-build`). One bad gesture is the most a device sees per build; the touch that bounced is probably not cancellable any more, the next one is. A passive pull that turns back up past the page's top closes the gap and scrolls, where the blocking listener held the page. Proved: `TestAPullsTouchListenerIsPassiveUntilThePageMoves` runs the served script in goja (`ui/testdata/pull_env.js`), eight of its cases failing on the old script; in Chromium at 402 px with CDP touch events (`~/.cache/clustarr-users-mobile/work/nav-qa/pull.js`): a pull adds one passive listener, refreshes and prevents nothing, a scroll from the top prevents nothing, a simulated negative `scrollY` switches it, and the blocking listener stands after a reload. **Not verified:** iOS itself, on a device.

**A tap is answered from the kept copy, and the fresh page morphed in (2026-12-31; owner: "4. Answer taps from the kept copy. The service worker already keeps the last 60 page bodies but uses them only when offline. Showing the kept page immediately and morphing in the fresh answer removes the network and server wait from every repeat visit. The catch is a brief moment of stale state after an action." -- "Approve").** Style guide §4.3. `ui/sw.js` answers a boosted link's page (`HX-Boosted`: a tap, navcache's press, htmx's preload) from `BODIES` at once, marked `Clustarr-Stale`; `ui/assets/js/pwa.js` (§5) asks for it anew once it has settled, through `#page-refresh` (not boosted, so the worker goes to the network and keeps the answer), with a `morph:outerHTML` swap. A tap costs one request, as before.

*Which pages, and how old* (`KEPT_FIRST`; anything else, and any path with a query, is the network's as before): a library tab 24 h (its stream corrects cards, order and count, so it is **never morphed**: the fresh body holds only the first cards and a morph would drop the filled grid); an item's and a season's page 1 h; Settings' lists 24 h (not the account page); the dashboard 1 h. Not an Activity queue (the owner, 2026-12-31, on the built figures, 1,955 to 1,798 ms and within the noise: a queue shown old for one request is wrong more often than it is quick). Not Live TV (the guide is the clock), not Add New, search, Users, Collections, Hubs, Unmatched or Import Lists.

*Staleness.* (a) After a write: any non-GET through the worker (a `POST /library/{tab}/cards` is a read) stamps a time in the `meta-<build>` cache, which outlives the worker; no page asked for before that time plus 5 s is answered first. The plain "forget everything older" was chosen over tracking which page a write touches; it also counts the POSTs that only open a sheet (an episode's or book's details), which costs a tap its kept copy and nothing else. What the reader can see stale: a change made elsewhere (another device, a controller, a download finishing), or one an action sets going that lands more than 5 s later, for as long as the fresh answer takes, or until the next visit if they touch the page first. (b) The age bounds above, from when the request was sent. (c) Accounts: any `/auth/` request, a 401 or 403, an `HX-Redirect` or redirect to `/auth/` deletes both kept caches, documents too; a revalidation answered by the sign-in goes there. A session that only expired shows the kept page for the one round trip before that. (d) An answer of another build deletes the kept bodies, and `pwa.js` loads the document anew as before. Offline is as it was: a revalidation gets the worker's kept copy with `Clustarr-Kept` (or nothing), which raises the banner and refuses actions, with no toast and no document load.

*When the fresh answer is not morphed in* (it is dropped, not queued; the copy is refreshed for next time): the URL moved; the reader clicked, typed or changed something in `#page-body`, or sent an action; a sheet, dialog, menu, select, popover or the drawer is open or pending, a list is selecting, a navigation or pull is under way; a field differs from its default or has the focus; or the page body says nothing new once the components' random `id-…` are blanked. Before the morph those ids are replaced, in order, by the ones on screen, so idiomorph keeps the elements that carry them. The scroll is put back.

*navcache, preload, the kept copy.* The worker decides, so neither script changed: a press's fetch or a preload of a kept page is answered from the cache and asks the network nothing, and the tap's one request is the revalidation. A page a preload brought under 10 s before the tap is served unmarked (it is not old), which is what htmx's HTTP cache did. A kept library tab is still put back by `library.js` with no request at all.

*Measured.* Tap to first frame of a repeat visit, baseline then new, Chromium at the phone viewport with the CPU slowed 4x, against the live library (`measure.js`). The machine was loaded by other builds (load average 18 to 35 on 12 cores), so **every frame figure is noisy**: single runs of one page range two- to six-fold, and only the item page and the Dashboard differ by more than that noise. Medians of 5: Movies 1,698 then 2,336 ms (890 to 4,111 on both sides: no conclusion), TV 1,431 then 1,215, item page 2,189 then 936. Medians of 7: Settings list 799 then 740, Dashboard 3,525 then 1,639, Activity 1,955 then 1,798. The part this change removes, the tap to the answer's arrival, was split out in the second run: Settings list 141 then 43 ms, Dashboard 876 then 20, Activity 585 then 108. The rest of each tap is the browser building the page, which a kept copy does not shorten (Movies and TV answer in tens of milliseconds, so there is little to save there). Each tap asked the network once on both sides.

Proved: `TestTheWorkerAnswersATapFromItsKeptCopy` and `TestAKeptPageIsAskedForAgainAndMorphedOnlyWhenItMay` run the served `sw.js` and `pwa.js` in goja (`ui/testdata/`), each rule falsified by breaking it; in Chromium against the live library (`~/.cache/clustarr-users-mobile/work/nav-qa/swr.js`, `morph.js`, `charts.js`, `measure.js`): a changed page is shown kept then fresh with the scroll held, an open sheet or a press leaves it alone, offline raises the banner, the images and headings are the same elements after a morph, no id doubles, menus open after it and the dashboard's charts are drawn as before. **Not verified:** WebKit and the iPhone; the plex sign-in mode against a live ui (its rules are tested on the worker alone).

**The Dashboard is sent as its frame, and a chart is drawn near the screen
(2026-12-31; owner: "Send the Dashboard's shell first. The summary and charts
already have their own endpoints; the page can render at once and load them
after. Separately, draw only the charts on screen" -- "Approve").**

- **The frame reads nothing** (`handleDashboard`, `dashboardFrame`): no data
  service, no metrics store. The two pollers ask at `load` and then keep 10 s
  and 60 s. Style guide §7.6 is the frame's rule: skeletons for what is not
  known, never an empty state, a status line for a first summary that fails.
- **Without JavaScript the Dashboard now stays a frame.** Its pager links were
  already hidden.
- **The designer's follow-ups (same day):** no count placeholders; no tab
  drawn as chosen while it is a guess (`data-tab-unknown`: the vendored tabs
  need one marked, so only its look is taken away); a capsule for a strip that
  lands as a pull-down (`data-tabs-skeleton`, by the card's width); the first
  charts request's failure said in each chart's place (`chartsFailed`).
- **A strip is measured against its row's content box** (`fitSegments`,
  `shell.js`). It was measured against the padding box, so a strip up to 32 px
  too wide stayed a strip, centred, with its first tab's left edge clipped
  where no scroll reaches: "Finished" in a phone's Transcode activity, 348 wide
  in 338. Every segmented filter is judged so now, not the Dashboard's alone.
- **The sizes are the browser's memory** (cookie `clustarr_dash`, path
  `/dashboard`): a live card's height depends on its rows, which the server
  cannot know without the read it no longer makes. A first visit has one row's
  height, so a card with more rows grows once.
- **A frame's tab is not the reader's.** `data-pending-tabs` keeps
  `dashboard.js` from sending it, so the answer opens the first tab with rows,
  as the page did; a tab the URL names is sent.
- **A chart is held** in `<template>` inside `[data-dash-chart]` until it is
  within a screen of the viewport. The morph does not reach into a template, so
  `dashboard.js` hands the answer's chart to the morph for a drawn frame and
  takes the answer's nodes whole for a held one. A tab not open has no box, so
  its chart is drawn when it opens.
- **A skeleton that is replaced by rows carries an id**, else idiomorph turns it
  into a row and the browser counts a layout shift (0.04 to 0.06, measured).
- **The vendored tab panel is flex-1**, which overrides a height: a frame's
  panel is `flex:none`.
- **Measured** against the live library, Chromium, a 402 px installed app, CPU
  slowed 4 times, medians of 5, on a machine shared with builds (load 25-35):

  | | before | after |
  | --- | --- | --- |
  | `/dashboard` first byte (10 runs) | 470 ms | 2.4 ms |
  | page bytes | 250,274 | 166,646 |
  | tap from Settings: page drawn | 2,293 ms | 698 ms |
  | tap: summary landed | 2,293 ms | 2,000 ms |
  | tap: first chart landed | 2,293 ms | 1,618 ms |
  | load: script / layouts | 1,224 ms / 1,847 | 784 ms / 628 |
  | load, then every chart scrolled past: script / layouts | 1,249 ms / 1,847 | 2,872 ms / 3,278 |

  The last row is the renderer's entrance animation, which measures every label
  at every frame: a chart drawn alone runs more frames than six drawn at once.
  With Reduce Motion (no animation) the same run is 1,479 ms / 638 against
  1,270 ms / 632. Layout shift with the data landing, at 402, 834 and
  1600 wide: 0.0004 at most on a returning visit (the tab strip, when a count
  has more digits than its skeleton); 0.006 at most on a first visit, when a
  live card with more rows than the default grows (more rows, more shift).
  The landed page's 33 boxes are the same as before at all three widths. Not measured on the iPhone; in
  WebKitGTK the frame lands and a scroll draws the held charts.

**The Dashboard's summary asks for the four activities at once (2026-12-31,
the same approval).** `ListActivity` gathers within one request in turn, and
the dashboard asked for all thirteen lists in one. Timed against the live
library, one request per activity: the grabs about 400 ms (`eachGrabbed` reads
and decodes every item of every kind that holds grabs, to find the few that
do), transcodes 60 to 70 (four counts and pages, and the succeeded count),
markers 20, subtitles 5. `askDashboard` sends the four together. Over 100
alternated pairs on a loaded machine `/dashboard/summary` went from 504 to 454
ms at the median and 739 to 624 at p95 (less than the 80 to 90 the parts
allow). The rest is the grabs, and is the data service's: reading only items
whose `status.downloads` is not empty needs a store query on a derived column
(`pkg/data/dataserver/activity.go`, `pkg/library/typed_derived.go`), outside
the ui. The ui's own reads after it (a progress read per running row, four at
most) stay in turn.

- **The Import Lists page is in sections by importer type** (owner, 2026-12-31), every
  card a quarter of the page and at most two sections to a row ("All columns should effectively
  be 1/4 width"): one or two lists take half the width, four or more all of it, three a row of
  their own or, when a half would stand alone, the other half two rows tall. Whole-width
  sections first; the columns go by the room `#import-lists-rows` has (`@4xl`, else two cards
  to a row, one on a phone). A list
  the import agent watches (`pkg/importlist/watch`, the rule the agent itself keeps to) says
  "Checked Every 15s" and has its next full sync in the tooltip; the others say "Next In 4h".
  It says "Synced", not "Changed": `status.lastSyncAt` moves at a full sync and at an agent's
  start too. The sync line's title case is CSS (`capitalize`), livetv.js wording its times.
- **The ui's files are in `ui/assets`, by kind** (owner, 2026-12-31: "clean up the contents of
  ui/static to use the standard conventions for file placement"): `css/` (`input.css`,
  the sheets it imports, the built `app.css`), `js/` (the sources, `input.js`, the built
  `app.js` and its map, the component bundle), `images/icons/` (favicon, app icons),
  `images/shared/` (the logo and the providers' logos), `fonts/`. The URL prefix is still
  `/static/`, which a proxy exposes and the worker caches; the path after it is the folder's
  (`/static/css/app.css`). A test of what a page runs reads the served bundle
  (`servedBundle`), one of how a script is written reads its source (`scriptSource`).
  Six tests had read `/static/<name>.js`, gone since the bundle, and nobody saw it: they need
  `CLUSTARR_PG_ASSETS` and skip without it, so a bare `go test ./ui` is no proof.
