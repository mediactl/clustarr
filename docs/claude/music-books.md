# Clustarr record: Music, books, comics and audiobooks

Moved verbatim out of CLAUDE.md on 2026-11-17 (owner: keep CLAUDE.md to the rules most tasks need). CLAUDE.md is the
short core and says when to read this file; new decisions, dated owner rulings and incident notes for this area are
recorded here.

## Music, books, comics and audiobooks

The four non-video libraries reached the movies' and TV's parity on
2026-11-10 (owner: "just like we did the movies and TV";
`docs/superpowers/specs/2026-11-10-non-video-libraries-design.md`, D1-D15,
with the plan's per-task "Done" notes naming every leftover). The shape:

- **Containers are loop keys.** Artist, Author and Comic are container item
  keys of the remediation loop beside Series (`remediation.KindArtist`,
  `KindAuthor`, `KeyKind.Container()`); each pass fans its children out
  behind the in-process `app/remediation/childsync` memo (due again only
  when the spec generation or `metadata.refreshedAt` moved;
  `status.addOptionsApplied` is no input since 2026-11-10, every container
  keying its fan-outs under it true, so `childsync.Key` dropped it; a subpackage because `app/remediation` imports the three
  controller packages for their indexes), folds them into
  `rollup.Container` (one `ContainerRollup` inline on the three kinds:
  phase, missing/downloading/cutoff-unmet child counts, next and previous
  release dates) and records phase edges as Events (`rollup.Reporter`).
  The standalone artist and author controllers and
  `metadataset.Incorporator` are gone. A container's monitoring gates its
  children (`itemread.Monitored`: an Album's Artist, a Book's or an
  Audiobook's Author, an Issue's Comic), as a Series gates its episodes.
- **One leaf vocabulary.** Album, Book, Audiobook and Issue read one
  `commonv1.LeafPhase` (Pending, Unavailable, Wanted, Delayed, Downloading,
  Imported, CutoffUnmet, CutoffUnevaluated, Unmonitored) and a
  `cutoffReason` through `rollup.LeafPhase`, with `hasFile`,
  `fileQuality`, `fileFormatScore`, `fileFormat` (Book, Issue), an Album's
  `trackSummary` ("files/tracks", reason `TracksMissing` while short) and an
  Audiobook's `partCount`. Issue's Mylar `state` and the leaves' HasFile and
  CutoffMet conditions went cold turkey (2026-11-10); the leaves skip idle
  items at start as Episode does (`rollup.LeafIdleAtStart`).
- **Every album track is attributed, never guessed** (D6): an album
  download's or folder's audio files are attributed to the selected
  release's tracks by their tags (disc and track number, recording id), then
  their name (`release.ParseTrackFileName`), then a lone file's one track;
  a file for no track or a second file for one track is `needsPerson`
  naming the track (`fileimport.AttributeTrack`; the rescan does the same
  and lists an unattributable file in `status.unmatched`). An audiobook's
  parts are ordered by `MediaFileSpec.partIndex` (tags' track number, else
  the name's part through `release.PartOf`, else path order). The probe
  records a music or audiobook file's format tags, sample rate and bit depth
  and a comic archive's or PDF's page count (`pkg/mediainfo/pagecount`, the
  import agent's alone; `ProbeVersion` 4, which re-probed every file once).
- **Naming is kind-neutral** (D7): `{PartNumber}`, `{PartCount}`, `{Special
  Version}`; `catalogctx.Album/Book/Audiobook/Issue` contexts and the
  `TrackFilePath`/`BookFilePath`/`AudiobookFilePath`/`IssueFilePath` rules
  under the container folder the import places by; the naming planner and
  rename actuator cover album tracks, books, audiobook parts and issues
  (`renameFiles` for every kind; `renameTranscoded` stays video-only).
  `{PartNumber}` is an audiobook part's place among its parts (1..n in the
  Audiobook controller's play order, `catalogctx.PartNumbers`; a lone part
  renders none), never `spec.partIndex`, which keeps its disc*1000+track
  ordering key (2026-11-10: a tagged disc 1 track 3 had imported as
  "Title (1003).mp3"); the import numbers an inspect's parts once the walk
  has found them all, and the loop in `mediafile.LoadNaming`'s audiobook
  case (`audiobookPartNumber`, over the Audiobook's MediaFiles through
  `mfindex.FilesOf`, number and count from one read); the naming planner's
  S12/MediaFile source (`app/remediation/naming/partwake.go`) wakes a
  part's siblings at low priority on any change of its mediaRef, partIndex
  or path, since a numbered part's path is the tie-break among equal keys
  (a disc rip without disc tags keys every disc's track 1 as 1001);
  `release.PartOf` reads parts 1..99. The audiobook page shows the same
  ordinal (never `spec.partIndex`). The rename actuator forgets a
  remembered collision after a minute (6760dc20), so a sibling whose
  target the renamed part vacated is tried again at its next pass instead
  of never. A manual
  assignment keeps the file's track attribution and part. `.fb2` and
  `.djvu` are books to `pkg/fsops`, probed without FFmpeg, but
  `pkg/quality`'s book ladder has no tier for them, so such a file is held
  for a manual import (owner's call).
- **A Comic is searched as a volume** (D10): the Comic key's pack-first
  search is its one season (`searchplan.VolumeNumber`,
  `status.volumeSearch`, a `SeasonSearchState`), its Issues wait for it and
  fold its answer, the grab stage reads the answered volume as a season
  answer and `pkg/decision` approves a volume-search release whose series is
  the comic's whatever its issue or year (`volumeRejection`); grabplan's
  coverage and lifecycle's supersede take an Episode or an Issue. Comic
  `spec.addOptions` (monitor mode, `searchForMissing`), `specialVersion`
  (`volumeAsIssue` numbering) and `nextPullDate`; Audiobook `addOptions`
  and `spec.authorRef`, linked once from its Book's Author. Since wave C
  (2026-11-10) a volume search is also a planned Search: the Search CEL
  admits `spec.season` 1 on a comic (`catalogv1.VolumeSearchSeason`;
  `SearchSpec.PlannedBySeries` covers a comic's grabBest one,
  `PlannedByComic` names it, `FansOut` the Search that fans out per child),
  the Comic key's season planner serves it as a Series' (trigger "volume",
  S31 wakes the Comic), and the ui's `actions.SearchVolume` and
  `InteractiveVolumeSearch` create it. The Search controller's half landed
  the same day (bd9f4d79): it reads the container by the Search's kind (a
  Comic gone is `ComicGone`), mirrors `status.volumeSearch` into the
  Search's `status.seasons` with the Series' Event reasons and comic-worded
  messages, and runs an interactive volume Search as one season task of
  the Comic (`SearchSpec.FansOut` decides the fan-out), so both buttons
  work end to end; a release naming an issue the comic lacks reads
  WrongItem in the modal's other-titles band, and a coverage rejection
  names the covered items' kind ("the release covers no issue of the
  comic"; `grabplan.CoverageRejections`' nouns, b903ea47).
- **Every kind's `status.path` is the folder the import places files in**
  (§5.5, wave F, 2026-11-10): one exported rule in `pkg/naming/catalogctx`
  -- `ItemFolder` (movie, series, artist, author, audiobook, comic: a pinned
  `spec.folder` joined as written on both sides, else the kind's preset,
  every component sanitized and held strictly under the root), `BookFolder`
  (an author's book under its Author's folder, a standalone one
  `{Book Title}`), `AlbumFolder` (the album segment below the Artist's
  folder) -- which the `*FilePath` functions join their file onto, so the
  controller's folder and the import's file path cannot diverge (a "?" in a
  title had put them one character apart; an agreement test per kind holds
  them). A preset that renders nothing degrades to the root; a known title
  the rule cannot render (only dots, or nothing once sanitized) reads Ready
  False reason `FolderUnrenderable` with `reassertKnownStatus` and a
  minute's requeue, never an endless backoff. A changed `status.path` moves
  no file: the sanitizer is its own fixed point (`pkg/naming` trims after
  the 255-byte cut as well as before), so a stale path renders the same
  file path and the rename planner's proposal does not move; the ui's
  folder, the delete's bound and the nfo stage's folder become the real one
  at the item's next pass.
- **A root scan creates Artists, Authors and Audiobooks from their folders,
  and tracks attribute by their tags whatever the folder depth** (wave G,
  D16-D20, §5.7, §9.7, 2026-11-11; owner's music root is 390 FLAT artist
  folders the old matcher refused file by file, and `scanapply` created
  movies and series only). The rescan agent (`rescan/identify.go`) resolves
  a first segment no item holds by identity first -- a `[mbid-…]`,
  `[olid-OL…A]` or `[ASIN B0…]` token in the folder's name, else the
  `MUSICBRAINZ_ARTISTID` up to five of its files agree on, validated by the
  gateway's lookup -- then by the provider's search read strictly: the hits
  whose `release.TitleNorm` equals the folder's, and exactly one at the top
  score among them (`SearchHit.Score`/`Disambiguation`, MusicBrainz's,
  carried since W7.0), else the folder is one `UnmatchedFile{folder: true}`
  with the hits as `Name (disambiguation) [id]` candidates (`no_match`,
  `ambiguous_title`, `lookup_failed`), its files counted in
  `scanprogress.AwaitingChildren` (per container kind; `AwaitingEpisodes` is
  gone), never guessed (amendment A1.5 as written; the never-guess comments
  in `rescan/match.go` and `nonvideo.go` were reworded). The walk proposes
  one `present` observation per folder carrying `schema.ItemCreate`
  (`musicBrainzID`/`openLibraryID`/`asin`+`region`, `folder` pinned,
  `Evidence: folder`) and the manager's applier (`scanapply/create.go`:
  `applyArtist`, `applyAuthor`, `applyAudiobook`, modelled on `applySeries`)
  creates it with the root's `defaults.qualityProfileRef` (required),
  `monitored`, `monitorNewItems` and `tags`, `addOptions{monitor: all,
  searchForMissing: false}` (`monitor: none` under a root not monitored by
  default, since 2026-11-28, below), an Author's `allowedLanguages: [en]`, an
  Audiobook's `authorRef` to the one Author of the name, under one lock per
  item; an ImportExclusion of kind `artist` or `author` (the delete dialog
  writes them now) refuses it, and a refused folder is listed as a folder
  row. **An Artist applied by SSA must send `metadataProfile` as an object**:
  the CRD defaults its type lists only when the object is present, and an
  empty profile accepts no album. Identification RPCs run under
  `IdentifyTimeout` (2 min) on their own goroutine while the walk heartbeats
  (they queue on the metadata agent's one MusicBrainz limiter beside the
  fan-outs the walk's creates start; a 10 s deadline failed fast). An
  Album's track listing (the lookup RPC, `album.Reconciler.syncTracks`) is
  answered from the gateway's metadata cache, where the Album's own refresh
  left the whole release list (`metadata.cachedAlbum`; a miss asks
  MusicBrainz and caches nothing), and a failed one holds that Album's next
  lookup back for as long as it has been failing, 30 s to 1 h, jittered
  (`album.ReleaseCache.Failed`; owner, 2026-11-15: 1,082 of talos's 1,092
  Albums retried it every 30 s on MusicBrainz's one request a second behind
  a 10 s deadline, almost every request was abandoned mid-call, and the
  music scan matched none of 3,249 files). An Artist's album list is
  cached by the gateway for a day after a fetch (`albumlist` keys,
  `metadata.lookupAlbums`) and a failed listing holds the Artist the same
  way (`lookuphold`, the rule both share; 28 of 145 Artists had no albums
  after five days). The Author and Comic fan-outs still retry their RPCs
  every 30 s. **A failed refresh of a listing already synced keeps the
  listing** (the architect, 2026-12-02, after rev 345's on-demand audit
  forced 387 Artists' listings, MusicBrainz throttled 32, and each read
  not-Ready and Pending for minutes over albums it had synced): a lookup
  nobody ran -- no agent, a busy one, the gateway's limiter, a provider's
  throttle (`metadata.unanswered`, answered Busy before the caller's
  deadline, `metadata.answerable`) -- changes nothing on an item with a
  synced condition; a timeout or the gateway's error changes nothing on an
  item whose synced condition is True until it is the third in a row
  (`lookuphold.Persistent`, counted in the process by `Holds` and
  `Streaks`), and then reports (`rollup.KeptOverFailure`, all five kinds:
  Artist, Author, Series, Comic, the Album's tracks). This reverses "a
  timeout still reports" for a synced item. A container's phase is its
  lifecycle and not its listing's health: once out of Pending it stays out
  while its metadata is ready, whatever a refresh does (`rollup.Listed`);
  the synced condition and Ready carry the failure. A music
  file is probed before it is matched, and `MatchAlbum(absPath, rel, tags,
  cands)` takes the Artist the first segment names (as written, CleanTitle
  or TitleNorm, so 宇多田ヒカル and !!! keep their albums) and the Album by
  the release-group tag, the release-id tag (`AlbumCandidate.ReleaseIDs`),
  the album folder at three or more segments, else the ALBUM tag (a DATE
  before the first release refuses; two hits `ambiguous_title`, none
  `no_child_item` naming the tag), a title compared as cleaned, then
  spelled loosely (spacing, "&" or "+", hyphens, a Roman numeral, interior
  articles: "19NaughtyIII", "SremmLife II", "Flesh and Blood"), then as one
  of the group's releases' own titles ("F-1 Trillion: Long Bed",
  `AlbumCandidate.ReleaseTitles`), then without an edition note
  ("(Expanded Edition)", "Deluxe", "CD", "(2015 SHM-SACD)", a vinyl or
  hi-res note "(180g 24/96)", a trailing "Chopped & Screwed ..."; never
  "(Live ...)" or a remix), then one side of a double A-side's "A / B",
  the first tier naming an album deciding (`albumTitleTiers`), a tag DATE a year before the album's
  first release still the album's (a pre-release's), and two albums of one
  title told apart by the one holding the file's track (`byTrackTitle`;
  owner, 2026-11-16: 230 of 386 held files, and Boavista's single and
  album). **An ALBUM tag naming a release group the artist's metadata
  profile leaves out creates that album** (owner, 2026-11-16: "Ensure
  that Unmatched has no remaining music entries"; the library is a
  person's picks, a few tracks of a compilation, mixtape or single):
  `rescan.tagAlbum` matches the file by MatchAlbum's own rules against the
  artist's every release group (the gateway's album-list cache, asked once
  a walk per artist), those an Album holds aside, and proposes one album
  create a walk (`schema.ItemCreate` kind album), which
  `scanapply.applyAlbum` makes as the fan-out would (`names.Album`, owned
  by the Artist) and unmonitored, never searched; its files await its
  tracks until the next scan of the folder (an artist's own folder scan is
  asked for once in its life, so a full root scan places them);
  the first file in walk order holds a
  track and a second is `duplicate_track` (the album's recorded MediaFiles
  read once per walk; two scans at once can still race, open). A track is
  never attributed by a number its title tag contradicts
  (`fileimport.AttributeTrackIn`, `TitlesAgree`: featured-artist credits,
  "&", apostrophes and spacing aside, any script): the scan asks the
  gateway once a walk for the group's every release and takes the one
  whose track at that number carries the title -- the file's own edition --
  then the title alone, and holds a file whose title no release has; and an
  album's selection goes, among releases holding the same files, to the one
  with fewer tracks (`album.SelectRelease`; without files still the most).
  On talos (owner, 2026-11-16) the flat scene rips were numbered against
  the largest edition each album selected (Old's 4x12" vinyl numbered per
  side, a 24-track deluxe, an a cappella edition): one matched track in six
  was held and one in twenty would have been renamed to another song. The
  title rule is `release.TrackTitlesAgree` (featured-artist and producer
  credits with a colon, a co-star or "Scored By", " F/ X", remaster and
  bonus-track notes, the album's own version notes -- "(Album Version
  (Explicit))", "(Explicit Version)", "(Original Mix)", never a single
  version, radio edit or session -- and "part"/"pt" aside; where the number
  agrees too, also a bracketed "(with X)", a bare " Ft X", "(Skit)" or
  "(from ...)", one part of MusicBrainz's "Interlude / Song", a title
  ID3v1 cut at 30 characters, the same words in another order and a typo
  of one or two letters in a title of eight or more,
  `release.TrackTitlesAgreeAtNumber`), and a selection tie on the
  same files goes to fewer tracks, then fewer media, then digital or CD
  over vinyl. **An album file's track is correctable**: MediaFile
  `spec.mediaRef`'s CEL rule keeps kind, name and keys immutable but not
  the track, a full scan attributes a recorded album file again within its
  recorded Album (`rescan.reattributeTrack`) and the applier writes the
  corrected track (the walk's holds follow, so a shifted album is put right
  in one pass); an incremental scan does not look again. And **an album file
  whose title tag is another song than its track is never renamed**:
  status.naming reads `TrackTitleMismatch` with no expectedPath
  (`mediafile.RenderNaming`), the guard for every attribution made before
  2026-11-16 (3,664 on talos, by number alone). A file whose
  Album lists no tracks yet is counted awaiting, and a container's owed
  folder scan waits for its children (`folderscan.Request.ChildrenSettled`:
  every listed Album with its document and a TracksSynced answer, a
  transient gateway failure being no answer, every Book with its document;
  `ChildrenWait` 24 h), since on talos the albums' track lists arrive over
  hours and a scan 30 s after the listing would attribute nothing.
  `RootFolder.naming.organizeFolders` (default false, needs `renameFiles`)
  lets the rename pass move a non-video file into its canonical folder
  strictly under its container's (an Audiobook's author's since
  2026-12-13, below; `specwrite.RenameFile`'s `RenameOrganize`
  mode: `fsops.MkdirUnder`, the sidecars along, `PruneEmptyDirs` up to the
  container, a move into the container itself made, a symlink on the way a
  Collision), where the 2026-09-24 naming design's D5 still holds every
  video move and every default; a two-medium release renders Lidarr's
  `{Album Title}{ (Release Year)}/{Medium Format }{medium:00}/…` (`Disc NN`
  when the release records no format, `catalogctx.DefaultMediumFormat`;
  `MultiDisc` reads the media off `status.tracks` when the capped releases
  list lacks the selected release). The ui's Unmatched page draws a folder
  row with one "Add as artist/author/audiobook" button per candidate and a
  "Search Add New" link (both pin `spec.folder` and take the root's
  defaults and tags); one folder holds one item (`projection.FolderHolder`,
  `checkFolderFree`). Nothing scans without a request (no root has a
  scanSchedule) and nothing moves until both naming fields are set; the
  owner's call before the first music scan is `defaults.monitored` on the
  music root (spec Q9: every created artist's albums are monitored, so the
  wanted sweep eventually searches every missing album of 390 artists).
  **Albums are opt-in under an unmonitored root (owner, 2026-11-28:
  "I really don't want to download all the artists albums - just
  monitored").** A root whose `defaults.monitored` is false creates its
  artists and authors with `addOptions.monitor: none`
  (`scanapply.childrenMonitoredByDefault`). The Unmatched page's "Add as"
  and both Add New forms start on the same mode and on the root's
  `monitorNewItems` (`ui/add.go` `rootDefaults`, `formDefaults`).
  Until then every scanned artist was created with `monitor: all`: on
  talos all 6,872 albums' own flags are on, gated only by their
  unmonitored artists, so monitoring an artist wanted its whole
  discography. An album is wanted only while its artist is too
  (`itemread.Monitored`), so opting in is: monitor the artist (harmless
  once its albums are off and `monitorNewItems` is none), then each album.
- **A supplementary provider's own page** (§9.3, §9.4, 2026-11-10):
  `metadata.PageProvider` (`Page(ctx, kind, ids)`, a Link of the provider's
  own type -- Hardcover's for an Author or Book Open Library answered,
  Metron's for a ComicVine-keyed Comic through its crosswalk) is asked by
  the gateway's `enrich` after the primary lookup when the document names
  no page of that type; `ComicMetadata.Links` carries it to the comic page
  and `IssueStatus.Volume` a chapter's tankobon volume (written by the Comic
  fan-out on every apply). `pkg/metadata.SchemaVersion` stays 8 (a raise
  refreshes every Movie and Series once), so a document already cached
  shows its new links at its next refresh or a per-item Refresh (owner's
  call).
- **Metadata parity** (§5.4): every non-video document carries
  `schemaVersion`, `language` (the primary provider's `spec.language`, else
  en; an Audiobook's `fetchLanguage`), ratings through `enrichRatings` over
  the kind's `RatingsProvider`s (sources musicbrainz, audnexus, hardcover,
  anilist, comicvine beside the video seven), images chosen per (type,
  language); MusicBrainz pages its browses (Muse's 175 albums came as 25),
  carries aliases and the artist credit; keyless `wikipedia` (an artist's or
  author's biography through its Wikidata sitelink when the primary's
  overview is empty) and `audible` (the Add New audiobook search in the
  root's region) are seeded like the other keyless types, and so is
  `listenbrainz` (2026-12-16, recommendations design §13: an Artist's
  similar artists by its MBID, 1 request/s, folded in by `enrich`; an
  Author with no ASIN is found on Audnexus by exact name and its Audible
  similar authors taken; Artist and Author schema 10); ComicVine pages
  its issues and the fan-out writes each Issue's store date, overview,
  cover, credits and ids; Open Library gives an author's remote ids; an
  Artist's and an Audiobook's extended documents hold members/similar and
  narrators/authors. `pkg/metadata.SchemaVersion` stayed 8 so only the
  non-video documents (reading 0) refreshed once.
- **Music images are square, and album covers are the archive's 1200-pixel
  JPEG** (owner, 2026-11-16, "artist images are missing", "what's filling
  the artwork object store?"): an Artist's images come from fanart.tv
  alone (MusicBrainz has none; MetadataProvider `fanart`, Secret key
  `apiKey`), its square `artistthumb` offered as its poster too -- an
  artist fanart.tv has no portrait for takes its Wikidata image (P18) at
  Commons' ~1000-pixel rendition (`wikipedia.Client.Portrait`, a
  `PortraitProvider` the gateway asks with the artist's links when no
  artwork provider gave a poster; 111 of the 157 on talos) -- and the
  gateway keeps a URL once per image type (`imageRole`), not once, or the
  poster repeating the thumb's URL was dropped and no Artist had one; an
  Album's front cover is the Cover Art Archive's `thumbnails["1200"]`
  (`coverart.coverURL`), and the fetcher takes an original's
  `<id>-1200.jpg` rendition (`Fetcher.getCover`): 655 originals of up to
  18 MB were 2.5 GB of the 5 GiB `clustarr-artwork` store, which filled at
  03:30Z, after which every artwork Put failed (discard New), the fetch
  durable's 32 slots sat in its 1-6 h backoff (a store fault redelivers)
  and nothing was stored for any kind.
- **An anime's poster is the textless one with its logo drawn on it**
  (owner, 2026-11-17: "For anime posters, we should prefer posters with no
  text - where we will overlay the english logo at the bottom center",
  after github.com/elfhosted/PostersPlus). For an anime Movie or Series
  (`itemread.Anime`) whose metadata lists both a poster naming no language
  -- how TMDB, TheTVDB and fanart.tv list one without text -- and a logo in
  the titles' language (`status.metadata.language`, else English),
  `catalogartwork.Item.Sources` (which the artwork stage plans from, where
  it called `ResolveSources`) makes the poster a *titled* source: the
  untagged posters in order, at most six (`Titled`, `Source.Candidates`),
  the logo (`Source.Logo`, also the item's logo), and the poster
  `ResolveSources` chose as the one to fall back to (`Source.Plain`). Both
  or neither: without the pair the item keeps the poster it had. The
  owner's poster wins -- a `spec.artwork` override or a pinned image set
  (`spec.imageSetID`) -- and a set the mediux provider chose by itself
  yields its poster, which carries the set maker's title, keeping its other
  images. **"No language" is a provider's word, so the fetcher reads each
  candidate for text** (owner, same day: "follow the OCR pattern for
  finding posters with no text"; TMDB's first untagged poster for Your Name
  carries its handwritten title): `Fetcher.fetchTitled`
  (`app/catalog/metadata/artwork`) fits each candidate into the poster box
  and asks `Fetcher.Text` how much of it is text -- PaddleOCR's
  text-detection model on ONNX Runtime, `pkg/segments/textdet`, the one
  markers finds credits with, wired in the metadata agent as the caption
  agent wires its recognizer (`app/catalog/agent/metadata/postertext.go`:
  built at the first titled poster from `$ORT_LIB_PATH`, proven by `agent
  --self-check`). 3 thousandths of the pixels or more is a title
  (`titleTextPermille`; of 44 posters of three items the fourteen textless
  ones read 0-1, the untagged ones with a title 11-30, tagged ones 3-54,
  though a title drawn as artwork can read 0). The first candidate without
  text is drawn (`title.go`): a shade over the lower half, the logo trimmed
  of its transparent margins, fitted to 78% of the width and 24% of the
  height, 5% above the bottom edge, white when 85% of its opaque pixels are
  dark; when every candidate carries text the plain poster is stored as it
  is. Either is the poster *original*, so the rating overlay, the ui and
  Plex take it as any poster. The object records `clustarr.io/title`, the
  source's `TitleMark` -- `TitleVersion` and a hash of the logo, the
  candidates and the plain poster, the question rather than the answer --
  and `clustarr.io/titled` when the logo was drawn; `PlanFetch` judges a
  titled source by that mark alone, never by the URL and kind the object
  came from, since it cannot know which candidate carried text. Raise
  `TitleVersion` when the threshold or the drawing changes. What cannot be
  judged is not guessed: a logo that cannot be had, no detector
  (`ErrNoTextDetector`) or one that fails all fail the poster's fetch,
  which keeps the stored poster and rests the source for `FailureRetry`.
  The detector holds about 180 MiB outside the Go heap, so agent-metadata
  takes `AUTOMEMLIMIT` 0.60 in both installers, as the import and caption
  agents do.
- **Every Movie and Series takes the titled poster, its logo is TMDB's,
  and the poster it falls back to is in the titles' language** (owner,
  2026-11-17: "TMDB seems way more reliable for this", "We should always
  overlay the title image ourselves to standardize the positioning", "we
  can standardize on TMDB for english logos, still use mediux for season
  art, square art, episode art and backdrops (when found, else fallback to
  others)", "tmdb may also be used for falling back to english language
  posters when no xx/no language poster is found for overlay";
  SchemaVersion 9). A Livid Lady's Guide to Getting Even showed a Japanese
  poster and no logo: TheTVDB lists a Japanese ClearLogo alone (left out,
  not the titles' language), so the titled pair never formed, and its
  Japanese poster, one vote above two without text, led. What changed:
  - `Item.TitledPoster` is every Movie and Series whose owner chose no
    poster, no longer an anime alone. A pinned set's or a `spec.artwork`
    poster still wins; a set the mediux provider chose yields its poster to
    a titled one and keeps its background, season posters and titlecards.
  - A series asked TMDB for its tagline and keywords only:
    `tmdb.SeriesExtras` appends `images` to that one request
    (`include_image_language=<titles'>,null`, as a movie asks), and
    `enrich` (`withExtraImages`) puts TMDB's logos and posters in the
    titles' language ahead of the series provider's own and the rest --
    posters without text, backdrops -- after them (171 of 750 series had
    no logo; TMDB has an English one for 160 and an untagged one for 4).
  - Every image says the language of its text: `tvdb.Series` tags its
    posters, backgrounds and banners (`jpn` -> `ja`, none -> ""), and a
    film's own poster and backdrop take the tag TMDB's images list gives
    them (`listedLanguage`). Both were listed without one, so TheTVDB's
    Japanese poster and every film's English poster read as "no language"
    and were the first candidates tried for a logo, the text check alone
    turning them away.
  - The plain poster (`Item.Sources`) is the first provider poster in the
    titles' language when the provider's first is not, with no poster
    without text and as the titled source's `Plain`.
  **The text check stays**: of the first "no language" TMDB poster of 48
  anime series sampled that day, three carried a title (Chinese-release
  posters) and one a credits line. Not built: TMDB's series images are
  best effort like the keywords, so a refresh in which TMDB fails drops
  them until the next, and a series whose logo was TMDB's falls back to
  its plain poster for that long; **square art does not exist** -- the
  catalog has no image type for it, the mediux client reads posters,
  backdrops, season posters and titlecards only, and the Plex provider
  sends no `backgroundSquare` (`ui/plex/images.go`).
- **Sized originals are stored fitted** (owner, 2026-11-16: "We can greatly
  reduce the image cache by compressing jpegs and resizing images"): the
  fetcher scales a poster into 500x750, a fanart, thumb or screenshot into
  1280x720 and a banner into 758x140 (`catalogartwork.FitBox`; aspect kept,
  never up, so a square album cover is 500x500) and encodes it as a JPEG at
  quality 85 (`Fetcher.fit`); a transparent one stays a PNG, an image that
  fits is encoded again only for a tenth saved, one over 40 megapixels is
  stored as fetched, and logos, clearart, disc art and headshots are
  untouched. Each such object records `clustarr.io/fit`
  (`catalogartwork.FitVersion`), and the item key's plan fetches an
  original without the current one again (`Object.Unfit`), so the first
  deploy, or a raised version, refits the store as items are next planned.
- **An image over 8000 pixels on a side is taken as its host's narrower
  rendition, where the host serves one** (owner, 2026-12-30: "In these
  events, can we resize the logo and serve it from s3?", then "Actually,
  tmdb images have the ability to be resized via url like: replace original
  with "w500""). The fetcher refuses an original wider or taller than
  `MaxImageDimension` before it decodes it, and a titled poster whose logo
  cannot be fetched is not drawn, so on talos Foundation (logo 8790x840),
  Dickinson (8029x2872) and Night Is Short, Walk On Girl (8165x1398) had
  neither a logo nor a poster since they were added: TMDB's first English
  logo for each is over the limit, the plan names the same one every six
  hours, and each item's metadata record carried "the title logo: too
  large" (three of 2,475 series and movies, read 2026-12-30). Now
  `fetchImage` asks a host in `DefaultSizedRenditionHosts` (image.tmdb.org)
  for the same path with `w1280` where it says `original`
  (`Fetcher.sizedRendition`, `SizedRendition`) and stores or draws that.
  1280 wide because that is the box Plex asks for a logo in (owner, the
  same day: "What is the correct logo size for plex?"; Plex's provider
  documentation names no size, and Plex for iOS asks for a show's
  `clearLogo` to fit 1280x1280 as PNG, the compact posters design §5.4.1,
  the one client measured); TMDB lists no logo size over `w500` and serves
  `w780`, `w1280` and `w1920` of one all the same (`w2000` is a 400), so a
  day it stops is a failed fetch that keeps what is stored. The object still names
  the URL the plan named, as an SVG's PNG rendition does, so the plan finds
  it unchanged. Asked once: a rendition too large itself, a path that names
  no original and another host are refused as before. Nothing is decoded to
  scale it here -- the metadata agent's memory is small -- so an oversized
  image from TheTVDB or fanart.tv is still refused (none on talos). An item
  heals at its failure's next retry, at most six hours after the metadata
  agent runs the build. Built and proven against TMDB with the real fetcher
  (Foundation: logo stored 1277x122, poster drawn 500x735). **On talos since
  2026-12-30 15:35Z**: first on the metadata agent alone (owner, asked
  whether to edit Foundation's row by hand, roll the agent or wait: "Roll
  the metadata agent"; `kubectl set image` to `native:sha-ea1fd56`), then
  with the whole release at Helm revision 900, 15:54Z, on sha-782242b
  (`docs/claude/status.md`). The row was not edited: a hand `UPDATE` is
  refused by the rule, and the poster's failure rests on the poster's URL,
  not the logo's, so it is asked again six hours after it failed whatever
  the row says. **What lifts a failure's wait before its six hours**
  (2026-12-30, all three items): a source of another URL, which is what an
  image set applied in the ui gives a poster (Foundation's came so at
  16:06Z, from MediUX set 29964); or the failure's entry gone from the
  item's record in `clustarr-item-metadata`, whose change wakes the item
  (S25) so the fetch is planned at once. The second was done by hand for
  the three, on the owner's word each time ("Force the logo refresh", "do
  the same for Dickinson and Night Is Short"): the record read, only its
  `artworkFailures` cut from the bytes, written back with `nats kv update`
  at the revision read, so a record that moved meanwhile refuses the write
  (it did once, under the image set). It is a hand write to a record the
  metadata agent owns, so it is the owner's to ask for, not a routine
  repair; there is no action for it in the ui.
- **Plex reads music metadata from NFO files, not a provider** (ADR-0022,
  D12, D13): every PMS build through 1.43.5.11079 refuses a custom provider
  declaring artist/album/track (types 8, 9, 10: HTTP 400 "The provider
  supports unsupported metadata types", spike §7.6), so the `/plex/music`
  and `/plex/audiobooks` roots are built to the inferred shapes behind
  `--plex-music-provider` (chart `ui.plex.musicProvider`, false) and PMS
  1.43.5.11029's NFO reading is the live route: `pkg/nfo` renders Kodi-shape
  `artist.nfo`/`album.nfo` (an Author as the artist, an Audiobook as the
  album), the item key's `nfo` stage (`app/remediation/nfo`, after artwork,
  field manager `catalog-nfo`, `status.nfo{hash,path,files,writtenAt}`)
  plans a write when the rendered hash moves, and the import agent's
  `import-nfo` consumer writes the bytes it was handed beside the music with
  `folder.jpg`/`artist.jpg` copied from the artwork store, never over a file
  it did not write (the task's `Owned` names and the record's last answer
  are the allow-list), answering in the `clustarr-nfo` record.
  `RootFolder.naming.writeNFO: false` plans nothing and removes nothing. The
  Plex side (cluster-plex: `type: artist` sections on the Plex Music Scanner
  with the NFO agent and "Prefer local metadata", §10) is not built yet.
- **The ui is at parity** (§9, W4, 2026-11-10): six library tabs, a page
  per kind under its literal route, kind-aware file cells, Add New for
  every tab and the Edit dialog's kind blocks -- the UI section above,
  "The four non-video libraries' pages".
- **Deploying it:** the CRDs go on by hand first, as every CRD change on
  talos does (wave G: rootfolders, libraryscans, importexclusions); `ProbeVersion`
  4 re-probes the library once through the low lane; the nfo stage writes
  into every music and audiobook root at the first pass.


- **A book release is "Author - Title" or "Title by Author"**
  (`pkg/release/book.go`, `bookShape`). Owner, 2026-12-08: "Determine why a
  search for audiobook \"Harry Potter and the Chamber of Secrets (Full-Cast
  Edition)\" doesn't approve the release
  \"Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost\"".
  The parser knew only " - " (and the `{Narrator} [ASIN]` form), so the
  search verdict and the item-state stage both refused it `UnableToParse`
  ("does not match any book title pattern"), and the owner grabbed it by
  hand.
  - **The " by " reading.** Without " - ", the pair splits at the last
    " by ". A narration after the author ("read by", "narrated by",
    "performed by") is the narrator; what follows the author is tags.
  - **A bracketed name is also part of the title.** An audiobook's title
    often carries its edition: its Audible title is "Harry Potter and the
    Chamber of Secrets (Full-Cast Edition)". So a release's non-tag group is
    offered both alone (an alternate title, as before) and appended to the
    title. A release without the edition stays another production
    (`WrongItem`).
  - **The scanner.** `rescan.MatchBook`'s `<author>/<file>` layout matches
    the file name as written or as the release parse reads it, because
    "Stand by Me" now parses as "Title by Author". A candidate must equal a
    reading exactly; two readings naming two books are ambiguous.
  - **Tests:** `TestParseBookAsIndexersNameIt`,
    `TestIdentityAudiobookTitleByAuthor` (the whole decision under the
    built-in audiobook profile approves it at M4B), `TestMatchBook`. Each
    was falsified: the old parser, no title-with-group reading, the
    scanner's single reading.
- **A book's release is also read against the book searched for
  (2026-12-14). Live on talos since 08:20Z (Helm revision 383,
  `sha-5ae9134`); kind proof owed.** Owner: "Determine why audiobook
  searches for \"Harry Potter and the Goblet of Fire (Full-Cast Edition)\"
  return no results", then "The name parser for audiobooks/books should be
  as robust as movies/tv". Five Full-Cast Editions were wanted on talos and
  nzbgeek held every one (nzb-life none of the five); two things kept each
  from being taken.
  - **The query named the author.** `"<author> <title>"` is all a book
    search asked, and an indexer answers the names that hold every word.
    nzbgeek's only Goblet of Fire posts are
    `Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]`:
    no author, so nothing came back, and the title alone finds both. A
    book's and an audiobook's search now asks a second request, the title
    alone (`search.bookTitleAlone`, every search, the release index too).
    The same day a person's search for "Harry Potter and the Sorcerer's
    Stone, Book 1" answered nothing: Audible's ", Book N" is in no
    release's name. It is the same book, so the title without it is one of
    the item's titles and the one asked for (`identity.WithoutBookNumber`).
  - **No shape read the names.** Of the six names nzbgeek held for the five
    books, five were `UnableToParse` (no " - ", no " by ") and one
    `WrongItem` ("... by J.K", cut short inside the author). The second
    reading is Readarr's `ParseBookTitleWithSearchCriteria`: find the
    searched book inside the name. `decision.bookNamed` (the rule is at its
    top) takes a name when one of the item's titles is in it whole
    (`titleKey` over `release.BookWords`), nothing but the author and the
    book's number stands before it (with the author named, a series and its
    number too), and after it nothing, a tag, "by" and the author, a
    narration, one of the item's own narrators or a bracketed group. "by"
    another name is another author's; a title that goes on ("Dune Messiah",
    "Dune 2") is another book, and so is another reader's name. It is
    tried when `release.Parse` fails or its reading is not the item's, in
    `evaluateOne` beside `seriesBatch`; the item-state stage reads such a
    title by what the search read it as (`ParseForItemState`, as before).
  - **A name with no author is the item's when its title is three words or
    more** (`minUnauthoredTitleWords`, stop words aside), **and a shorter
    title's when the item's year follows it.** Owner, 2026-12-14: "Title
    may match without author but should include year with fewer than three
    significant words". "Dune.1965.Audiobook.MP3" is the Dune of 1965's;
    "Dune.2021.Audiobook.MP3" and "Dune.Audiobook.MP3" are refused for it.
    The year is `Identity.Year`, the day the item's own production was
    published; reading the ruling's year as the item's is mine (a name
    with any other year does not say which book it is). Readarr takes no
    release without its author, and half of the posts above name none.
  - **The Hobbit, added the same morning, failed the same way.** Its
    search (07:23Z) was answered with ten releases and approved none
    (the Sorcerer's Stone's, a minute before, with none at all). The post of the wanted reading's own
    day, `J.R.R.Tolkien-The.Hobbit.Unabr-FLAC.[2020]`, ends its title on a
    tag no vocabulary had: "Unabr" is now a tag word of `parseBook` too
    (`bookTagWords`, and it sets `Unabridged`). The item's readers are in
    its identity (`Identity.Narrators`, `status.metadata.narrators`), never
    as creators: "...The.Hobbit.Rob.Inglis-PoF" is refused for an item
    Andy Serkis reads and would be taken for one Rob Inglis reads. An
    author misspelt ("Tolkein") stays refused: no reading here is fuzzy.
  - **What the two indexers held, judged (2026-12-14).** Both requests of
    the seven wanted audiobooks were asked of nzbgeek and nzb-life and
    every name answered was run through `decision.Evaluate` under the
    built-in audiobook profile (a scratch test, the names as data). The
    author-and-title request returned nothing for the six Harry Potter
    books; the title alone returned a name for five of them, each approved
    (Goblet of Fire, Order of the Phoenix twice, Half-Blood Prince, Deathly
    Hallows, Sorcerer's Stone). The Hobbit: four approved (three of them
    the FLAC of 2020), eleven refused: the translations, the BBC's
    dramatisation, excerpts, Rob Inglis's reading, the misspelt author.
    Prisoner of Azkaban: nothing returned (below).
  - **An edition in the item's title still binds it:** the Full-Cast item
    refuses "4 HARRY POTTER AND THE GOBLET OF FIRE", and an item with the
    plain title takes any name of it, a bracketed edition included, as
    before. Whether an edition item may fall back to any production is the
    owner's open question of the same day (the model would be the Album's
    `spec.anyReleaseOk`).
  - **The feed reads such a name too** (owner, 2026-12-14, to "Extend the
    RSS matcher to use the same reading?": "Yes"). A release whose name no
    shape reads carried nothing the matcher looks up by, not even its
    kind. The index agent's projection now keeps a book's and an
    audiobook's kind on it (`rss.ProjectRelease`); the matcher, when the
    author-and-title lookup finds nothing, takes the items filed under a
    lead the name gives and keeps those the reading says it is
    (`matchBookNamed`, `matchAudiobookNamed`, `decision.BookNameTitle`), the
    longest title winning ("Title (Full-Cast Edition)" over "Title"). An
    item is filed under the first six letters of each title's key
    (`decision.BookTitleLead`; a shorter title's whole key), in two new
    library indexes (`IndexBookTitleLead`, `IndexAudiobookTitleLead`); a
    name gives one or two leads for each of its words
    (`decision.BookNameLeads`), each an indexed list, so a release nothing
    in the library is costs a few dozen empty lookups. Not measured on
    talos' feed; a memo of empty leads is the cut if it shows.
  - **The roll.** The manager's indexer builds the two new indexes on its
    first start and rebuilds `audiobook-author-title`, raised to version 2
    in `libindex.Versions` because an audiobook is now also filed under its
    title without ", Book N"; until then the catalog agent's lists on them
    wait (`waitIndex`). No planner version is raised: no pass writes
    differently. The wanted audiobooks are searched on their backoff or by
    the ui's Search.
  - **On talos (2026-12-14, owner: "Yes" to push and roll).** Revision 383
    at 08:20:40Z; the manager's indexer rebuilt the Audiobook indexes
    (9 rows, 4 s) and built the Book one (158 rows, 6 s), and the events
    agent found its sixteen live. Within five minutes, by the searches the
    manager owed and the ui's Search for two: Goblet of Fire, Order of the
    Phoenix, Half-Blood Prince and Deathly Hallows imported (three m4b of
    about 1 GB, forty mp3), The Hobbit imported as the FLAC of 2020 (114
    parts, 3.1 GB; its search answered 16 releases and approved 5).
    Sorcerer's Stone was grabbed three times and each was blocklisted, the
    engine reporting missing articles: its two posts are on no server
    (the Sorcerer's Stone bullet below). Prisoner of Azkaban's search answered nothing, as
    above. Plex had not scanned the new folders when this was written.
  - **A title asked in 40 characters or more is asked in short too
    (2026-12-14; live on talos since 08:52Z, Helm revision 384,
    `sha-025d839`; kind proof owed).** Owner: "Determine why
    we still get no results for Prisoner of Azkaban despite the following
    nzbgeek release existing:
    J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested".
    nzbgeek holds it (18 November 2026, cat 3030, 1.4 GB) and every word of
    its name finds it, two at a time. It came back to every query of its
    words of 39 characters or fewer ("Harry Potter Prisoner Azkaban Full
    Cast", 39; "K Rowling Harry Potter Prisoner Azkaban", 39) and to none
    of 40 or more, whichever words they were ("Harry Potter and the
    Prisoner of Azkaban", 40; "the Prisoner of Azkaban Full Cast Edition",
    41). The search's two requests are 70 and 58 characters. Three other
    dot-named posts of 12 and 13 December had the same edge (Infinite Jest:
    returned at 39, not at 40); posts of September and before, and a recent
    one named with spaces, came back to queries of 53 to 60. What nzbgeek
    does at 40 is not visible from outside. `search.bookTitleShort` is a
    further request of a book's or an audiobook's live search whose
    title-alone text is 40 or more: its words in order without the stop
    words (`decision.TitleStopWord`), as many as stay under 40 ("Harry
    Potter Prisoner Azkaban Full Cast", which returned that one post). The
    identity check refuses what else a shorter text brings. Not asked of
    the release index, which has no such edge. Mine, to be told otherwise:
    asked by every such search, automatic ones too, so a long-titled book
    costs each indexer a third query; and the length is counted in bytes.
    Albums and comics were not probed: the newest music posts are named
    with spaces and hyphens, which long queries do return.
    On talos (owner: "Yes" to push and roll; chart 0.6.32, no CRD
    changed, revision 384 at 08:52:20Z): the manager's own search of the
    Prisoner of Azkaban at 08:53:57Z answered one release and approved it,
    and it was imported within five minutes (one m4b, 1.2 GB): six of the
    author's seven audiobooks have their file. Sorcerer's Stone's search
    answers the same two posts as before the roll (next bullet).
  - **Sorcerer's Stone: no server holds any post of it (2026-12-14).**
    Owner: "Determine why \"Sorcerer's Stone\" failed to download (missing
    articles) - did we properly attempt all the nzb backups?", then "Do the
    articles exist on frugal backup?". nzbgeek holds two posts of one name
    and size (`Harry Potter and the Sorcerers Stone [Full-Cast Edition]
    EAC3-Atmos 6ch-J.K`, 11 December 2025 and 14 January 2026, 4,328
    articles each, no message-id shared). The three grabs were the January
    post once (a person's) and the December post twice (the redownload's,
    then a person's): both were tried. Each grab failed in under a minute
    as the engine's rule says (`leave.go`, 2026-11-27): frugal, easynews
    and newsdemon were each asked 50 to 53 articles and refused every one
    (430), a chase of 88 on a primary recovered none, 0 of 4,328 fetched,
    "no primary server holds the post". frugal-bonus was not asked: a
    backup fills a few articles and never the bulk of a download
    (`overBackupShare`, the owner's ruling of 2026-11-27). Asked by hand it
    has none either: a STAT of 61 articles spread over each post, one
    connection a server from the engine's node, was refused 61 of 61 on all
    four servers for both posts, while every server held all 69 sampled
    articles of the Prisoner of Azkaban post imported that morning. A third
    post (`Harry Potter and the Sorcerers Stone vol 01 [2025] [J.K.
    Rowling] {ASIN`, 22 November 2025, 509 MB, not named Full-Cast, so no
    request of the item returns it) is gone from all four the same way. So
    the backup rule cost nothing here, and nothing on nzbgeek or nzb-life
    can be downloaded for this book today. A release of the feed that
    names it is matched as it is posted (above). The probe: a throwaway
    `python:3.12-alpine` pod on the engine's node with the providers'
    credentials by `secretKeyRef`, the sampled message-ids in a ConfigMap,
    STAT only, while the engine is idle; both objects deleted after.
    Corrects this file's commit of 08:5xZ, which read the second post as
    newly found by the short request: it was the redownload's grab at
    08:23Z.
  - **Seen there, not this change's.** The Hobbit landed under `J. R. R.
    Tolkien/` (Audible's spelling) while the author's row holds `J.R.R.
    Tolkien/`, where The Silmarillion was put by hand: two folders, so two
    artists in Plex. nzb-life holds the Full-Cast first book under its
    British title ("Philosopher's Stone"), which is another Audible item
    and no title of the American one.
  - **Not covered.** The root scan still reads a name by its shape alone
    (`rescan.MatchBook`; the scanner never guesses). An album's and a
    comic's long text were not asked of nzbgeek (next bullet).
  - **Tests:** `TestABookIsReadAgainstTheBookSearchedFor` (the names the two
    indexers held, and what stays refused),
    `TestABookReadAgainstItsSearchKeepsWhatItsNameSays`, `TestBookWords`,
    `TestIsBookNameTagLeavesTitleWordsToParseBook`, `TestNamedBook`,
    `TestABookIsAskedForByItsTitleAloneToo`,
    `TestAnAudiobookIsKnownWithoutItsSeriesNumber`. Falsified: with the
    reading off every accepted name fails; without the title's end, the
    head rule and the short-title rule, the refusals of each fail; without
    the narrator rule and without "Unabr", the names that need them fail;
    with any year taken for the item's, and with none, the year cases
    fail. The two request tests were not falsified. The short request:
    `TestALongBookTitleIsAskedForInShortToo` (fails with the stop words
    kept, with a text of exactly 40 let through, and with a title of
    exactly 40 not counted long) and the envtest
    `TestWorkerAsksForALongTitledAudiobookInShortToo`, a whole search
    against an indexer that answers only a text under 40 (fails without
    the request in `handleSearchTask`). The feed:
    `TestAnAudiobookNoShapeReadsIsFoundByItsTitle` and the unread names of
    `TestEveryWayAnIndexerNamesABookFindsIt` (each release built by
    `rss.ProjectRelease`), `TestABookIsFiledUnderALeadItsNameGives`, and
    two unread names in the envtest `TestMatch_NonVideoKinds`, read through
    the index tables. Falsified: without the kind on the release, without
    either named lookup, and without the longest-title rule, the names
    that need each fail. `TestAnIndexVersionMovesWithItsOutput` holds the
    three index lines.

## Parity audit, 2026-12-03

Owner, 2026-12-03: "Ensure the index searches, scoring, release selection,
etc is on par with movies and tv", and that music and audiobooks reach Plex.
Found and fixed, each with a test that fails without it:

- **A VBR MP3 has a quality.** ffprobe reports no VBR, so every V0 or V2
  album file froze as Unknown, which only a manual import accepts (1,183
  album files on talos had no quality). `mediainfo.ReadMP3Rate` reads the
  first frame's Xing or VBRI header and LAME's recorded -V level; the
  native probe fills `AudioProbe.Rate` for an MP3, and
  `release.AudioFileQuality` makes a VBR file MP3-VBR-V0 (Lidarr's
  FindQuality: every MP3VBR file) or MP3-VBR-V2 when LAME recorded V2 or
  below. A full scan settles the quality of a recorded file that has none
  (`rescan.settleQuality`, the applier's fill in `scanapply.recordFile`); a
  quality once frozen is never re-decided. talos needs a Full scan of the
  music root for the 1,183.
- **"[MP3 V0]" is V0** whether or not "VBR" is written, and "[V0]" alone too
  (Lidarr reads both as Unknown); a LAME preset in a music title is no
  release version ("[V0]" was revision 0, "[V2]" revision 2).
- **An untagged comic release is "Unknown Comic"**, the comic ladder's
  lowest tier, below PDF: usenet comic posts name no format and Mylar takes
  any. Before, they read "Unknown", on no tier, and every one was refused.
  The built-in `comic` profile lists it; talos's `comic` QualityProfile CR
  does not until it is updated.
- **The comic parser reads Mylar's other forms**: "#1", one digit, a point
  issue and "(of N)". The year stays required -- it tells two volumes of one
  title apart -- and a TPB's "Vol. 01" stays unparsed.
- **The comic parser reads a name written with dots, and the scene's
  name** (2026-12-14, owner: "Read those release names"). An indexer
  lists one post both ways, "Hellblazer 026 (1990) (digital)
  (Marika-Empire)" and "Hellblazer.026.(1990).(digital).(Marika-Empire)",
  and the scene names an issue
  "DC.Comics.-.Hellblazer.No.117.1997.HYBRID.COMIC.eBook-21A1" (another
  indexer: "DC.Comics-Hellblazer.No.60.1992.HYBRID.COMIC"). Only the
  spaced form was read: all 100 releases a search for Hellblazer returned
  were UnableToParse (85 scene, 8 dotted, 7 of another series, dotted).
  `comicWords` gives a name without spaces its spaces back and leaves a
  reposter's suffix off ("-xpost", also after ".cbz", so the format is
  read), as the book parser does; `comicSceneRegex` reads "Publisher -
  Series No N Year ... COMIC", the COMIC tag required. Not read, on
  purpose: a bare year outside the scene's shape
  ("The.Hellblazer.015.2017.2.covers.digital..."), and "Hellblazer - 1988
  - 014", whose year is the volume's and would be tested as the issue's.
  A point issue written with dots reads as an issue of a series ending in
  a number, which names nothing asked for.
  - **On talos, 2026-12-14** (owner: "Yes, one every 5 seconds", then
    "Yes, push and roll"; Helm revision 389 on sha-625d461 at 15:02:51Z).
    Before the roll a search-and-grab of each of Hellblazer's 286 wanted
    issues was posted through the ui, 5 s apart (14:38Z to 15:02Z): all
    286 answered, 285 grabbed, and by 15:03Z 293 of the 300 issues were
    imported; one download was blocklisted for missing articles and its
    issue filled from another release. Issue 141 was the one left: its
    three releases were the dotted name
    ("Hellblazer.141.(1999).(digitalEmpire)") and the scene's two, every
    one UnableToParse. On the new build the same search approved all three
    (15:04:06Z), grabbed one and the file was in the folder at 15:06Z:
    300 files of 300 in "Hellblazer (1988)", 293 CBZ, 6 CBR and 1 PDF.
    That one is issue 141: the three releases tied (no format in a name,
    "Unknown Comic", one score), the first was grabbed and the scene's
    "eBook" is a PDF. Seven issues read CutoffUnmet against the `comic`
    profile's CBZ cutoff, as all 60 of Transmetropolitan (CBR) do. Not
    seen on talos: a volume answer folded under the new rule (no comic was
    added since) and a container Search of more than 200 children (no
    comic has that many wanted).
- **The comic parser reads a year in square brackets** (2026-12-14,
  owner: "Why are there no results for the Incal (2001) from basic
  search - seems we can find the volumes from manual search", then "Read
  a [year]"; live on talos since 20:28Z, Helm revision 390,
  `sha-196b54f`). An indexer lists a post's "(2001)" as
  "[2001]": "The Incal 006 [2001]", "The Incal 002 [2001] 1", "The Incal
  004 [2001] [humanoids] [nuther]". The Incal (ComicVine 4056, 12 issues,
  added 16:45Z) had its volume searched at 16:46Z (165 candidates) and
  each issue searched live by 17:20Z, and nothing was approved: all 100
  results of a search for issue 1 were UnableToParse, 30 of them these
  forms, the rest names with no year ("The Incal 001", "The Incal 01
  [Humanoids]", refused on purpose), collected volumes and other series.
  A manual search lists a refused release and a person may pick it,
  which is why the volumes were "found" there. `comicIssueRegex` takes
  either bracket around the year; the manga pattern is unchanged (no
  such name seen). Reading the names is half of it: these releases'
  NZBs number their RAR volumes wrongly and failed to unpack until the
  engine read the volumes' own numbers (gotchas.md, "A RAR 5 set the NZB
  numbers wrongly"). On talos after the roll one search of the comic
  (20:29:34Z, 12 children) approved one to ten releases an issue and
  grabbed one each; three minutes later every issue had its file, 6 CBZ
  and 6 CBR in "The Incal (2001)".
- **An ebook format is no audiobook's**: FB2, DJVU and the other text
  formats without a tier read "Unknown Text", never "Unknown Audio".
- `pkg/decision`'s `TestNonVideoReleasesThroughEvaluateWithTheBuiltinProfiles`
  runs real release names of every kind through parse, quality, the
  built-in profile and the identity rule.
- **At parity, not changed:** the ebook profile's MOBI cutoff and the
  audiobook profile's MP3 cutoff with Unknown Audio allowed are Readarr's
  own default eBook and Spoken profiles; the music ladder is Lidarr's.
- **A tracker that files a leaf under its family is asked.** A book search
  ([7020, 8010]), an audiobook search ([3030]) and a comic search ([7030])
  skipped every indexer whose caps carry "Books" or "Audio" with no leaf
  ("serves none of the request's categories"): index's `queryCategories`
  now falls back to the leaf's parent when the indexer serves it, and an
  index-only search asks for each leaf's family too (`newznab.WithParents`
  in the search worker's `searchIndex`). The release index reads a parent
  as Newznab does, with its sub-categories (`query.expandCategories`), so
  an index-only film search for 2000 matches a tracker's 2040-only release.
- **A non-video query is the words an indexer matches** (Lidarr's and
  Readarr's GetQueryTitle): accents folded, apostrophes dropped, "&", "/",
  "-" and every other mark a space, a leading "The" left off each name
  (`search.queryTitle`). "Björk" found no "Bjork-...", "AC/DC" no "AC_DC".
- **A comic issue is asked for as releases print it**, three digits before
  any point ("Saga 001", "Spider-Man 001.1"); "Saga 1" matched no scene or
  DCP release on a word-matching indexer or in the release index. The
  number's other forms, two digits and as stored (`issueOtherForms`), are
  asked for too: all of them at once by a person's search, and one at a
  time by an automatic search while nothing it has is approved
  (`Worker.issueFallback`; 2026-12-14, owner: "It seems like no comic
  downloads are queueing??"). The 1997 Transmetropolitan's releases print
  two digits ("Transmetropolitan 14 (1998)"): the nightly search of issues
  14, 16, 18 and 23 asked "Transmetropolitan 014" and read releases=0, and
  a person's search of 14 minutes later found five and grabbed one. The
  fallback costs an indexer up to two more queries for an issue nothing
  answers, and none for one the first form fills. A form that fails ends
  the fallback with what the search has.
- **A volume's answer is an Issue's search, not its live search**
  (2026-12-14, owner: "Check why hellblazer in comics is not searching or
  downloading missing issues when it's monitored", then "Search issues the
  volume missed"). `searchplan.View.Volume`: the fold of a Comic's volume
  answer still counts the attempt and starts the Issue's backoff, so no
  search of its own follows in the pass, but leaves `lastLiveSearchAt`
  alone, where a season's answer sets its Episode's. A season query names
  the season; a volume query is the title, cut at the search's limit (100).
  Hellblazer (300 issues, added 13:20Z) was searched once, at 13:35:28Z:
  100 releases, none readable (the bullet on dotted names above), approved
  0. All 286 missing issues then read "searched live 13:35:28Z, attempt
  1": their own automatic searches are index-only from the second on (6 h
  doubling to 7 d) and the release index holds no back issue, and the
  backlog search gives a missing item a live search 7 days after its last
  (`DefaultBacklogMissingCooldown`), so nothing would have asked an
  indexer for any of them before 2026-12-21. With no live search recorded
  the backlog's missing queue takes an Issue at once, at its own pace (5 a
  cycle, 20 an hour). A covered Issue is grabbed and stops being wanted;
  one a cycle reaches first costs a live search. No planner version is raised: an Issue
  already folded is written the same again. The two envtests that held
  the old rule (`volume_envtest_test.go`) are edited to the new one and
  were not run here.
- **A container Search works through its children 200 at a time**
  (2026-12-14, owner: "Let a comic search pass 200"). The owner's Search
  of Hellblazer at 14:03:41Z failed `TooManyChildren` ("287 monitored
  issues ... more than the 200 one search fans out to") and created
  nothing. `MaxContainerChildren` is now the size of one lot: `fanOut`
  applies the first 200 wanted children in name order, and
  `countChildren`, once none is running, applies the next
  (`nextChildren`: wanted, and no child Search of this parent yet, so a
  child searched and still wanted is not searched twice) and completes
  when none is left. Children are still kept until the parent goes, about
  20 kB a Search on talos and up to 100, so
  `MaxContainerChildrenTotal` (2000) still refuses a larger container
  outright. The 2026-09-30 container search design's step 2 is superseded
  by this.
- **Not built: structured t=music / t=book queries.** Lidarr and Readarr ask
  an indexer that lists artist/album or author/title under its music or
  book mode by those fields first, then by text when that finds nothing.
  No indexer on talos lists any of them (2026-12-03: one lists `audio: q`,
  one `music: q` and `book: q`), and a Cardigann definition reads
  `.Keywords` alone, so a structured query there searched nothing; the text
  query reaches every indexer. Build it with a text tier behind it when an
  indexer that lists the fields is in use.
- **An album's grab fills and upgrades it without a person** (P64 as
  revised): each track file is judged against that track's file alone --
  none, and it fills the track; one, and it replaces it when an upgrade --
  as Lidarr imports per track (`importplan.multiFileCompared`). An
  audiobook's parts are judged against its lowest part and replace every
  part as a set, or none: a release imported in part is held with the parts
  kept. Every monitored album short of a track or below its cutoff was
  grabbed and then held "needs a manual import". An album with a file tied
  to no track (imported before D6, not rescanned) still needs a person.
  The search decides an album with a track missing as having no file
  (`itemread.Current`, Lidarr's UpgradeDiskSpecification skip), so a
  release of the album's own quality can fill the track; one whose files
  are tied to no track keeps its quality.
- **A comic's volume pack imports.** A download keyed to no one issue (the
  volume search's grab, design D10) was refused at inspect as a comic
  "which holds no files itself", so every volume grab waited for a person.
  `fileimport.inspectIssuePack` attributes each file to the issue its name
  numbers (the comic parser, else the "{Series} c{issue}" preset), among
  the comic's issues (`spec.comicRef`); a file naming another series (a
  crossover in the pack), no number or a number the comic lacks is held,
  never guessed. Each file is its issue's one file, judged as a single
  issue's is.
- **An empty or unplayable non-video file is the release's fault**, as an
  unplayable video file is (`notMediaRejection`): an album's or an
  audiobook's file the audio probe finds no media or no audio stream in,
  and any non-video file of no bytes (a book or comic is read by its
  extension alone). A zero-byte "01 - Track.flac" imported as the album's
  FLAC track before. A probe that fails otherwise (out of time) keeps the
  extension's quality (`fileimport.emptyOrUnplayable`).
- **A track carried twice is the better file's** (D6 as refined): a release
  with every track in two formats ("[FLAC+MP3]", a folder of each) held
  every track for a person; the file of the quality the profile ranks
  higher is now the track's and the other is left behind
  (`fileimport.betterTrackFile`). Two files of one quality still need a
  person.
- **artist.nfo carries the MusicBrainz artist id as Plex reads it.** Plex's
  NFO agent (`tv.plex.agents.nfo.music`) read the lower-case
  `<musicbrainzartistid>` and matched an artist.nfo spelling it as Kodi's
  wiki does (`musicBrainzArtistID`) by name alone (a PMS 1.43 section,
  2026-12-03). Both spellings are written, in artist.nfo and album.nfo's
  credits; every NFO's hash moves, so each is rewritten once.
- **A comic is known by its alternate titles too**, as a series is: the
  issue identity (`identity.Issue`), the RSS matcher's comic index
  (`comicTitleKeys`) and a search's further requests (`issueAlternates`,
  two at most, automatic or not, Latin-script titles only) all take the
  comic's `alternateTitles`. A manga released under its romanized title
  ("Shingeki no Kyojin 001" for Attack on Titan, both filled by MangaDex
  and AniList) was refused as the wrong item, missed by RSS and never
  found by a search. ComicVine's `aliases` are not read (Mylar searches
  under its own alternate names, not ComicVine's): a western volume's
  alternates stay empty.
- **An issue's file pads its number to three digits** (`c{issue:000}`,
  `naming.PadIssue`, as Mylar and Kapowarr name it): the preset rendered
  the number as the fan-out stores it, so a volume's files were "Saga c1",
  "Saga c10", "Saga c2", out of reading order (the tests passed "001" in,
  a fixture shaped like the answer; the new one builds the context through
  `catalogctx.Issue`). `{issue}` without a width is the stored number, for
  a template of the user's own. A comic file already named "c1" is a
  rename once its root renames; talos has no comic.
- **A comic's folder carries the year its volume began** (2026-12-14,
  owner: "The comic folder naming needs the year"): the preset is
  `{Comic Series Title}{ (Release Year)}` (`naming.comicFolderTemplate`),
  "Transmetropolitan (1997)", Mylar's default for a volume's folder.
  Seven ComicVine volumes are titled "Transmetropolitan" and all seven had
  one folder (`gotchas.md`, "One NZB grabbed by two owners"). The year
  never makes a folder of a title that renders none: `ItemFolder` tries
  the title alone first and answers the root, or its error, as before. A
  volume whose year has not arrived has the title's folder until it does.
  A root's own `comicFolder` template and a pinned `spec.folder` are used
  as written.
  - **Two years, two meanings** (owner, the same day: "The year in the
    issue title represents the year *that* issue was released while the
    folder year represents when the first issue of the series was
    released"). A release's or a file's year is tested against the
    Issue's cover date, a year either way (`decision.issueYearTolerance`,
    `IssueYearAgrees`; grabplan's volume answer since the same day); a
    folder's year against the volume's start year. The scanner read a
    file's year as the volume's and so matched "Transmetropolitan 14
    (1998).cbr" to no 1997 volume: `rescan.MatchIssue` now takes the
    folder's year for the volume and, when several volumes share the
    title, the file's year to pick the one with an issue of that number
    dated within a year (`withIssueOfYear`; all are kept when no year
    decides, and the file goes to `status.unmatched` as before).
  - **Files already in the old folder** stay there: the Comic's pass
    renders `status.path` anew (`item/Comic` raised to 2 for it), new
    imports go to the folder with the year, and a file is moved only by
    the rename pass under a root with `renameFiles` and `organizeFolders`.
    For that, an Issue's organize bound is the root
    (`rename.organizeBound`): the Comic's folder is the thing renamed and
    nothing stands between it and the root, the shape that held every
    audiobook part under D19's own-folder bound. My reading of the
    owner's line, not a ruling of its own. Root `comics` on talos had
    neither switch on; asked, the owner turned both on ("Yes, turn both
    on", 2026-12-14 13:59:11Z, cluster-bootstrap `6f9bcad`) and the 69
    files in the old folders (51 Transmetropolitan, 14 Hellblazer, 4
    Spider-Man) were in the folders with the year 22 s later, the old
    folders pruned.
- **Not built: non-video import lists.** A movie or series list may follow
  Trakt, Plex, TMDB, mdblist, StevenLu or an IMDb CSV; an album, book,
  audiobook or comic list only another *arr or clustarr (`spec.arr`).
  Lidarr's MusicBrainz series, Spotify and Last.fm lists and Readarr's
  shelves were never scoped (owner's call: music is opt-in, 2026-11-28).
- **Not built: writing audio tags.** Plex's music scanner groups tracks
  and audiobook parts by their own tags, beside the NFO and the folder;
  clustarr writes no tag into a file, which is Lidarr's and Readarr's
  default too (their "write audio tags" setting is off until chosen). A
  release tagged with another album title can split in Plex. Building it
  needs a tag writer that starts no process (ffgo or a Go tag library).
- **Music and audiobooks reach Plex as native sections** (cluster-plex
  b5e70cf, `native: true` on a `plex.libraries` entry). PMS refuses a custom
  provider for types 8/9/10 (ADR-0022), so cluster-plex creates a Plex Music
  section (type 8, scanner Plex Music) on one of Plex's own agents and owns
  nothing in it: no projection, no seeding, no scan diversion, Plex's
  analysis settings. The chart carries both entries commented out until the
  cluster-plex dependency is raised (an older one refuses type artist).
  Proven against a throwaway `plexinc/pms-docker:1.43.5.11079` with a tree
  built from `pkg/nfo`'s goldens:
  - the provisioner's create took the legacy form (`POST
    /library/sections`, type=artist) and a second run wrote nothing;
    `preferences` reached the section once (`respectTags`,
    `enableTrackOffsets`: the audiobook entry's);
  - **the built-in `tv.plex.agents.music` reads artist.nfo's MusicBrainz
    artist id in either spelling**: an artist.nfo with only the camelCase
    tag, or only the lower-case one, matched `mbid://<id>`; the same folder
    with no NFO matched Plex's own `plex://artist/...`. Its text is Plex's,
    not the NFO's;
  - **an image's bytes need not match its name**: PNG bytes as artist.jpg
    and folder.jpg were each the item's selected poster (provider local),
    so the 609 album and 203 artist originals talos holds as PNG need no
    rename;
  - **the audiobook layout scans**: Author/Series/Book/part files made one
    artist and one album by their tags, the cover from the book folder;
  - the NFO agents (`tv.plex.agents.nfo.*`) are not listed on an unclaimed
    PMS (talos lists them, groups 7-9), so clustarr's own text in Plex is
    unproven here and waits on a section on talos (owner's word).
  A native section is scanned by the nightly refresh CronJob only: nothing
  asks Plex to scan an album folder when an import lands (Lidarr's Plex
  connection does). Not built.
- **Scenario 11 on kind, 2026-12-07** (`hack/e2e.sh`, `-run TestNonVideo`,
  a cluster of its own): all five legs pass. The two music legs had never
  passed since they were written (2026-11-10). (1) An artist's life-span
  read "1991-01-01" for MusicBrainz's "1991": the client parses a partial
  date to a time and the builder wrote its day. `pkg/metadata.Artist`
  now keeps the provider's spelling (`BeginDate`, `EndDate`), and the
  builder writes it; a document cached before it falls back to the day
  until its 7-day refresh (no early refetch, so MusicBrainz is not asked
  again for every artist). Album release dates are `metav1.Time`s and
  member dates never reach status, so this was the only copy. (2) The Muse
  leg expected all 175 release groups from an Artist on the default profile
  (album and ep, studio), which admits 15; it now asserts those 15, 3 of
  them on the second browse page. A profile admitting all 175 was tried
  first and showed (3) below.
- **Open: metadata lookups of every kind share one queue.**
  `catalog-metadata` is one consumer (32 slots a pod), and a MusicBrainz
  lookup holds its slot while `metadata.Wait` waits on MusicBrainz's one
  request a second. A queue of N album lookups delays every Movie, Series,
  Book or Comic lookup behind it by about N seconds: on kind, 160 album
  lookups held the next leg's Author lookup past its two-minute timeout.
  The 12-03 artist batches and 30-day listings cut how many album lookups
  there are; nothing keeps them from holding the other providers' turn.
- **"No matches" for a western comic was two things (2026-12-13, owner:
  "Our comics search doesn't return any results for hellblazer").**
  - **talos had no ComicVine provider**, only the seeded MangaDex, which
    holds manga. Add New's Comics tab asks both sources at once and skipped
    the unconfigured one without a word, so MangaDex's empty answer was the
    page. The owner gave a key; the Secret `comicvine` (key `apiKey`, plain,
    made by kubectl) and the MetadataProvider `comicvine` are live
    (cluster-bootstrap, "MetadataProvider comicvine").
  - **ComicVine was paced as one bucket for everything**: 200 an hour,
    burst 3, across search, volume, issue and issues. Six volumes added at
    once queued their lookups and issue pages, and for minutes every search
    was refused by the limiter inside its ten seconds ("the rate limiter
    cannot admit the call before the deadline"), which the page again
    showed as "No matches". ComicVine counts 200 an hour **per resource**
    (the research note said so; the client did not do it). Now
    `comicvine.New` keeps a bucket of the caller's rate and burst for each
    resource and spaces any two requests `velocityGap` (1 s) apart while
    that rate is slower than one a second. `spec.rateLimit` on the provider
    is therefore one resource's pace.
  - **An empty answer never hides a source that was not heard**
    (`ui/add.go` `addSearch`): when no source found anything, a failed
    source is the error shown, with Retry (a limiter refusal reads "ComicVine
    is at its request limit ..."), and an unconfigured one is named under
    "No matches" with the link to Settings. With hits from another source
    both are skipped as before.
  - **Tests:** `TestAResourceOutOfTurnsHoldsNoOther` (falsified with one
    shared bucket: talos's error, word for word), three "an empty answer
    ..." cases in `TestAddComicsAsksEachSourceAndShowsTheVolumesFields`
    (falsified against the old switch). Checked in a browser. **Not rolled**:
    until the metadata agent and the ui carry it, a search made while comics
    are being added on talos still reads "No matches"; wait a minute and
    search again.
- **A name cut to the limit keeps its extension (2026-12-13, owner: "The
  NFO agent seems to be working, however, we don't get the harry potter
  book. Only a JRR tolkien book. Seems Plex does not like the nested paths
  possibly?").** Not the nesting: Plex's file browser listed all of
  `Author/Series/Book/`, and listed the book's one file, whose name had no
  extension. The audiobook preset puts every narrator in the folder's name
  and the file's (`{Book Title}{ Narrator}`), a full-cast edition has 15,
  and every `*FilePath` builder joined `name + ext` and gave it to the
  sanitizer as one component, which cuts at 255 bytes from the end: the
  file was imported as 255 bytes of title and cast with no `.m4b`
  (`mediaInfo.container` empty for the same reason). Plex's music scanner
  takes a file by its extension, so the folder read as empty.
  - **The rule:** `naming.SanitizeOptions.Ext` names the final segment's
    extension, and both cuts (the 255-byte component cap, the total cap)
    shorten the stem before it and put it back whole. `catalogctx.joinUnder`
    takes the extension as its own argument and appends it itself, so no
    caller can join first; the import's keep-own-name fallback
    (`nonVideoPlan.ownName`) names it too. Every kind had the defect;
    one file in the library had met it.
  - **A name that fits is byte for byte what it was** (a title's own
    trailing dots before the extension included), so the rename loop moves
    nothing: `TestSanitizePathWithAnExtensionLeavesANameThatFitsAlone`.
    Guards: `TestSanitizePathKeepsTheExtensionThroughEveryCut`,
    `TestAFileKeepsItsExtensionWhateverItsNameIsCutTo` (every kind through
    its own builder, a 15-narrator audiobook among them; both fail with the
    option ignored, the audiobook with the owner's name shape).
  - **The file already on disk is not healed by this.** A non-video file's
    extension at its canonical path is its own (`catalogctx.FileExt`), and
    it has none, so the planner still reads it as current. Its repair is a
    rename on disk to a name ending `.m4b` and a scan of the root; the
    frozen `quality: M4B` would let the planner propose it, not built.
  - **A cast is not in the name (owner, 2026-12-13: "No, the whole cast
    should not go in the name").** `{Narrator}` renders an audiobook's
    narrators while there are at most three, and nothing past that
    (`catalogctx.NarratorToken`, `MaxNamedNarrators`): the token tells one
    recording of a book from another by its reader, which a cast list does
    not. Its three fillers call the one function: the Audiobook
    controller's folder (`namingContext`), the import's folder
    (`fileimport`) and `catalogctx.Audiobook`. It also ends the worse half
    of the cut: a many-part book's part number is the tail of its name
    (`{ (PartNumber:00)}`), so twelve parts of a full-cast edition rendered
    one path, which importplan refuses. The scanner still reads a folder
    named by the title and every narrator as the audiobook's
    (`nonvideo_scan.go`'s title readings), for one written before.
    Guards: `TestACastIsNotInAnAudiobooksName`,
    `TestNamingContextNamesNoCast`, and two full-cast cases in
    `TestImportPlacesNonVideoFilesWhereTheRenameWould` (the import and the
    loop's planner agree, part number kept).
  - **What the rule does to folders already written:** the Audiobook
    controller renders `status.path` on every pass, so a full-cast book's
    folder becomes the title's alone. Nothing moves a file there unless
    the root renames (`renameFiles` and `organizeFolders`, and the bound
    below); the NFO stage writes `album.nfo` and `folder.jpg` into the new
    folder and leaves the old one's behind (nothing removes an NFO file:
    a folder the parts left keeps them, so it is not pruned). A file left
    in the old folder keeps its MediaFile, reads `NamingCurrent` False,
    and is no longer under `status.path` for a scan to match by folder.
- **An audiobook's part follows its book under the author's folder
  (2026-12-13, owner: "Turn on renameFiles and organizeFolders for the
  audio root").** Both went on for root `audio` on talos (2026-12-14
  03:59Z, cluster-bootstrap `4b0ffff`) and moved nothing: design D19 bound
  an Audiobook's moves by its own `status.path`, and that folder is named
  by the series, position, year, title and readers, so the folder itself
  is what changes -- the part was in the folder beside the one the book
  has now, and the rename pass held it for good ("the move would leave
  ...", the Event on the MediaFile). I had told the owner the two switches
  would move it; they could not.
  - **The rule:** `rename.organizeBound` -- an Audiobook's bound is its
    author's folder, the first one of `status.path` below the root, where a
    part follows its book as a track follows its album under the Artist's;
    the folder the parts left is pruned once empty, up to the author's
    folder and never it. An audiobook stored directly under the root keeps
    its own folder as the bound, and a move out of the author's folder (an
    author's name that changed) is held as before. Every other kind's
    bound is what `rootFolderRef` returns, unchanged.
  - Guards: `TestAnAudiobookPartFollowsItsBookUnderItsAuthorsFolder` (the
    owner's folder shapes; fails with the old bound) and the audiobook
    rows of `TestRenameModeOrganizesANonVideoFileInsideItsContainer`.
- **An audiobook's author is an Author of its own, known by its Audible id
  (2026-12-13, owner: "Our audio book library should include author images
  and metadata like the music library for artist"). Live on talos since
  2026-12-14 05:41Z (Helm revision 382, `sha-163f0f9`); kind proof
  owed.** Before it an Author existed only by an Open Library
  key, so an audiobook was linked to one only when a person had added the
  author for books, and on talos none of the seven was: Plex drew the
  author with no photo and no summary, though it reads the author's folder
  as the artist's (`/library/metadata/<artist>` answers `Location
  /media/audio/J.K. Rowling`), where `artist.nfo` and `artist.jpg` go.
  - **Identity.** `AuthorSpec` takes `openLibraryID` or `asin` (+ `region`),
    one of them required (the CEL rule and `pkg/library/validate.go`), `asin`
    immutable. An Audible Author lists no Books (`syncBooks` answers synced
    at once) and its document is the Audible author page through Audnexus
    (`metadata.AuthorIDs`, `Registry.Lookup`'s `AudiobookAuthors` branch):
    name, biography, photo, genres. Its row is
    `names.AudibleAuthor(name, asin, rootFolder)`.
  - **Who creates it.** The Audiobook controller, once the audiobook's own
    document names its people: `CreditedAuthor` is the first of
    `status.metadata.authors`, only when it carries an ASIN and
    `spec.authorRef` is empty; `ensureAuthor` finds the Author of that ASIN
    under the audiobook's root folder or creates it (the audiobook's
    region, root and profile, monitored, no owner reference) and
    `LinkAuthor` sets `spec.authorRef`. A `bookRef` still wins (the Book's
    author). One Author per (ASIN, root folder).
  - **Decisions of mine, not the owner's -- flagged to them:**
    an audiobook's author is an Author **of its own root folder**: the
    by-name links of the root scan (`audiobookAuthor`) and of Add New
    (`audiobookAuthorRef`, which now links by ASIN first and asks no
    lookup) no longer pick an Author of another root, so the same person
    is one Author per library they are in (the books' Tolkien is not the
    audiobooks'); an Audiobook whose Author is gone reads its own
    monitored flag (`itemread.Monitored`: for an audiobook the Author is a
    link, not an owner); deleting an Audible Author records the
    ImportExclusion of kind author under the `asin` key
    (`librarydelete`), and `ensureAuthor` reads it, so a deleted author
    stays deleted and its audiobooks stay, unlinked.
  - **What Plex gets.** The NFO stage already wrote `artist.nfo` and
    `artist.jpg` for an Author under an audiobook root into
    `Author.status.path`; it now writes them only while one of the author's
    audiobooks' `status.path` is strictly under that folder
    (`nfo.HoldsAnAudiobook`), since an author folder nothing is in is no
    Plex artist. Plex takes them at a refresh of the section.
  - **What it holds.** An Audible Author's leaves are the Audiobooks that
    name it: `status.bookCount` and `status.bookFileCount` count them and
    the container rollup (phase, missing, downloading, cutoff unmet, the
    release dates) reads them (`AudiobookRollup`, `AudiobookChildren`), as
    an Artist's read its Albums -- the fields keep their names. The
    Author wakes on an audiobook's phase and file as well as its document
    (`audiobookChanged`). An author's Search fans out to the wanted
    audiobooks that name it beside its wanted books
    (`search.wantedChildren`), for either kind of author.
  - **The ui (owner: "like the music library for artist").** The data
    service cards an Author of an audiobook root on the Audiobooks tab
    (`libraryService.every`, by root folder as TV and Anime are) and
    files an audiobook under its author's card when that author is carded
    on the tab with it (`cards.Filed`, by the card's `Container`, the
    audiobook's `spec.authorRef`): the tab shows authors, each holding
    its audiobooks, and the audiobooks no author of the tab holds -- one
    naming none, and one whose author is an author of books. A filed
    audiobook is still read by name (its page), found by its title and
    known to Add New as in the library (`every`, not `tab`); it has no
    neighbours. `ListAudiobooks` takes `author`; the author page lists
    its audiobooks as square tiles in reading order (a series' places,
    then the rest oldest first), words its count and its Search by them,
    links the Audible author page, and drops its Books section when it
    has audiobooks and no books. The first cut carded authors and
    audiobooks side by side; in the browser the tab counted the author as
    an audiobook and stood a tall card among square ones, so it went.
    The tab's count and its selection bar say "authors", as the Books
    tab's do, a loose audiobook's card among them.
  - **The preview rig serves pages again** (`ui/preview_harness_test.go`,
    `PREVIEW_UI_ADDRESS`): the ui reads through the data service alone
    since ADR-0028, so the rig now serves one over its own client and
    runs the ui command in process on an embedded JetStream server; it
    seeds an Audible author and seven audiobooks. No artwork is held.
  - **Known gaps.** An author with no Audible page (Tolkien's
    `B000AQ1S22` answers 404) gets no document: no name, no folder, no
    photo, no NFO, and a nameless card. A folder of two authors
    ("A, B") is no one author's and gets no `artist.nfo`. The author
    page's spelling of a name differing from the book's credit puts the
    Author's folder beside the audiobooks' and the guard writes nothing.
    An Audible Author cannot be added from the ui. An author's Files
    view lists its Books' files only, and its delete with files is
    refused while its folder holds its audiobooks' files
    (`librarydelete`'s "also holds media file" check: the audiobooks are
    not its children there). A deleted author's audiobooks keep naming it
    in `spec.authorRef` and get their own cards back; nothing files them
    under a new Author until that field is cleared.
  - Guards: `TestCreditedAuthor`, `TestEnsureAuthor*` (per root, the
    exclusion, a delete in progress, a lost create race),
    `TestAnAudiobookIsFiledUnderTheAuthorItCredits` (envtest: the gateway's
    answer, the Author made once, two audiobooks linked),
    `TestHandlerWritesAnAudibleAuthorsDocumentFromItsAuthorPage`,
    `TestAnAuthorKnownByItsASINIsTheAudiobookProviders`,
    `TestAnAuthorsFolderIsTheArtistsWhileItHoldsAnAudiobook`,
    `TestAnAudibleAuthorsDeleteIsKeyedByItsASIN`,
    `TestAnAuthorIsCardedWithTheAudiobooksByItsRootFolder` (the filing,
    a filed one's page, find and in-library answers),
    `TestAnAudiobookIsFiledUnderItsAuthorsCard`,
    `TestAnAudibleAuthorRollsUpItsAudiobooks` (envtest),
    `TestAudiobookRollup`, `TestAnAudiobooksFileWakesItsAuthor`,
    `TestAnAuthorSearchReachesTheAudiobooksThatNameIt`,
    `TestAnAudiobookAuthorsPageListsItsAudiobooks`.
  - **The roll (2026-12-14, owner: "Push and roll to talos").** The
    deploy alone changed nothing: the manager starts in resume mode, and
    the change did not raise `item/Audiobook` in
    `app/remediation/plannersversion.go`, so no existing audiobook was
    passed by the new code (the audit lane would have reached each within
    its 24 hours). The six on talos were woken through the ui's Refresh
    (`POST /library/<ns>/audiobook/<name>/refresh`): within 20 s the
    Author existed with its document and artwork, all six were linked,
    `status.bookCount` read 6 and `bookFileCount` 1, `artist.nfo` and
    `artist.jpg` were written, and the one part on disk was renamed into
    its book's short folder (the `spec.authorRef` patch woke the file's
    key). **A change to what a pass writes raises that pass's version**,
    or its existing keys wait for the audit.
  - **Plex reads `artist.nfo` on a metadata refresh, not on a scan.** A
    scan of the section found the moved part and left the artist as it
    was (no photo, no summary); `PUT /library/metadata/<artist>/refresh`
    filled both. An artist Plex meets for the first time with the files
    already in its folder needs neither.
- **Library Genesis, over a third protocol `direct` (2026-12-08, ADR-0031;
  owner: "greatly expand the search horizon for books and audio books ...
  Add complete support for library genesis - using a client that includes
  all known mirrors and domains"). Built, not deployed, kind proof owed.**
  - **What it widens: e-books and comics. Not audiobooks.** Library Genesis
    holds no audiobook collection: a few hundred zip and rar archives of
    MP3s, which the importer does not unpack. The adapter advertises
    Books (7000), E-books (7020) and Comics (7030) and no audio category,
    so an Audiobook search skips it at the category gate. Audiobooks still
    need another source.
  - **The pieces.** `pkg/libgen` (the site's client: search page, JSON
    interface, mirror fail-over), `app/indexer/clients/libgen.go` (the
    adapter: releases, caps, the manifest), `Indexer.spec.libgen` (the
    fourth source, `controller_libgen.go`), `pkg/download/direct` and its
    `manifest` (the transfer), `app/grab/{engine,agent}/direct` (agent
    domain `direct-engine`), `DownloadClient.spec.direct`.
  - **Mirrors: the tree names none (owner, 2026-12-29: "we should follow
    option A - but we should also attempt to retrieve mirrors from
    https://${baseurl}/mirrors or other known urls when none are
    provided"; ADR-0031's amendment of that date).** `spec.baseURL` is the
    person's to give and is asked first; the form presets none.
    `spec.libgen.mirrors`, set, is the whole rest. Unset, the rest is what
    the site names: the "alternative domains:" line of its home page (the
    page the probe reads; struck-through domains are dead and left out),
    read by `libgen.AlternativeDomains`, kept by the controller in
    `status.mirrors` and read from there by the manager and the index
    agent (`idxclients.LibgenMirrors`, `LibgenFoundMirrors`). `/mirrors`
    exists but lists a file's download links, not the site's domains: it is
    not read. A found mirror is only ever the base URL's own name under
    another top-level domain, over https (`libgen.Alternative`), so a page
    cannot send the client to an address or another site. A probe that
    reads no list leaves the one kept. `libgen.DefaultMirrors` is gone, and
    so is `libgen.RetiredDomains` (2026-12-30, ADR-0031's second amendment):
    no address of the site is written in the tree or its history, and the
    records, tests and saved pages name its hosts by placeholders
    (`shelf.x?` for the site under one top-level domain, `site-?.example`
    for the other hosts its pages link). A mirror
    that times out, refuses, challenges or serves another site's page is
    passed over; the one that answered last is asked first.
  - **A release** is one file: GUID `md5:<md5>`, link the first mirror's
    `ads.php?md5=` page with `#name=...&size=...` (a fragment, so no site
    sees it). The engine asks the index agent for the payload
    (`rpc.index.download`) and gets a manifest with one source a mirror:
    its download page and the pattern of the keyed `get.php` link on it.
    A page with no link, or a body of another size or MD5, is that mirror
    not having the file; every mirror without it is `payloadUnavailable`.
  - **Titles are projected for the parser**, not trusted: a book is
    `Author - Title (Year) [EXT]`, a comic `Series 001 (Year).ext`
    (`libgenRelease`, `comicStem`), and the identity check judges
    them as it does any release. The catalogue's cells are its
    contributors': an author cell holding the title is common.
  - **Only the importer's formats** (`fsops.MediaExtensions`): epub, mobi,
    azw, azw3, pdf, fb2, djvu; cbz, cbr, cb7, cbt, pdf for a comic.
  - **To use it**: an Indexer of source "Library Genesis", its base URL
    typed by the person, whose download client is a DownloadClient of
    protocol `direct`; both from Settings. Without an enabled direct client
    an automatic search rejects its releases as "protocol disabled".
  - **On talos since 2026-12-30** (the owner made the Indexer and the
    `direct` DownloadClient in the ui; image sha-782242b). What the first
    hour showed, and what was built for it the same day (owner: "build the
    control-character fix and the paging"; not rolled):
    - **The site lists 25 files a page whatever `res` asks** (the pages
      saved on 2026-12-08 already showed it; four mirrors did on 12-30),
      while the client asked for 100 and read one page. `libgen.Search`
      now reads the site's pages that hold a query's 100
      (`libgen.PageRows`, `res=25` sent so the page numbers mean what it
      counts by), one request apiece behind the limiter, to the last page
      the page's own paginator names. Only the first page has to come: a
      later one that fails, or that the caller's deadline leaves no time
      for (`timeFor`: twice the slowest page so far), leaves the pages
      read as the answer, details included. A query is so up to five
      requests; at the Indexer's 2 s `requestDelay` about 10 s on a quick
      mirror.
    - **Science and technical rows come before fiction.** A title alone
      ("Crime and Punishment": 801 files) returns other books for its
      first hundred too; the author's name in the query is what finds a
      novel, and the fan-out's `<author> <title>` request sends it. Asking
      the two collections apart was not built.
    - **A standalone Book finds nothing, by design**: no author to ask by
      or to hold a release against (`identity.Book`). The same book under
      its Author is found.
    - **A mirror that hangs used to cost the whole query**: the client's
      timeout a mirror and the fan-out's deadline for the indexer are both
      `spec.timeout` (30 s), so the first mirror spent all of it, nothing
      failed over, and each such query was the indexer's failure
      (`context deadline exceeded`, class timeout; three of them put the
      Indexer in backoff at level 2 within twenty minutes). `shelf.xa`,
      the base URL typed, took 13 s to over 100 s a search that day from
      two unrelated addresses while `shelf.xb`, `.xd` and `.xe` took 1 to
      6 s; no answer of any mirror was a refusal (no 429, no 503, no
      challenge), so it is the host's own slowness and not a rate limit.
      `libgen.Client.get` now gives a mirror at most half of what is left
      of the caller's deadline while other mirrors are still to ask; the
      one that answers is asked first from then on. Until that is rolled,
      a quick mirror as the base URL is the cure.
    - **A non-browser User-Agent gets a page titled "Welcome to nginx!"**
      from the site, status 200: a hand probe with curl needs a browser's
      User-Agent or it reads as the site being gone. The client sends one.
  - **Tests:** `pkg/libgen` (fixtures under `test/data/libgen/`, saved from
    the live site), `app/indexer/clients/libgen_test.go` (search through
    the real decision), `app/grab/engine/direct/libgen_test.go` (search to
    a published file across stub mirrors), `pkg/download/direct`,
    `controller_libgen_envtest_test.go`, `ui/settings_libgen_test.go`.
    `search-pages-1..3.html` are the three pages one query filled on
    2026-12-30, each under its page number.
