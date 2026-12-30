# Root folders and scans

A `RootFolder` (short name `rf`) is a library location on disk. It holds one kind of media, says
how files under it are named, and carries the defaults an item added there starts with.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: RootFolder
metadata:
  name: movies
  namespace: clustarr-system
spec:
  path: /data/media/movies
  kind: movie
  minFreeBytes: 53687091200          # refuse imports under 50 GiB free
  scanSchedule: "0 4 * * *"          # a LibraryScan every night at 04:00
  naming:
    dialect: plex
    renameFiles: true
  defaults:
    qualityProfileRef: hd-bluray-web
    minimumAvailability: released
    monitored: true
    searchOnAdd: true
  recycleBin:
    path: /data/.recycle
    cleanupDays: 7
```

## Path and kind

| Field | Notes |
| --- | --- |
| `path` | Absolute, under `/data/media/`, and a clean path with no `.`, `..` or empty segment. Immutable. |
| `kind` | `movie`, `series`, `music`, `book`, `audiobook` or `comic`. Immutable. |

Both are immutable: to move a library, create a new root folder.

## Naming

`spec.naming` controls the layout on disk.

| Field | Default | Meaning |
| --- | --- | --- |
| `dialect` | `jellyfin` | The media server's layout convention: `jellyfin`, `plex`, `emby` or `kodi` |
| `renameFiles` | `false` | Let import rename a library file to its canonical name whenever it differs |
| `renameTranscoded` | unset | Let import rename a transcoded file whose name still describes its source codec |
| `colonReplacement` | `smart` | How a colon in a title is written: `delete`, `dash`, `spaceDash`, `spaceDashSpace` or `smart` |
| `multiEpisodeStyle` | `prefixedRange` | How a file holding several episodes is named |
| `organizeFolders` | `false` | Let the rename pass move a non-video file into its container's folder |
| `writeNFO` | unset | Write `artist.nfo` and `album.nfo` beside music and audiobooks, for Plex's music agent |
| `overrides` | none | Replace individual naming templates of the dialect |

`renameFiles` is off by default because a library imported before a naming change differs on every
file. Turn it on once you have reviewed what would move, with a scan whose `rename` is `dryRun`.

`overrides` is a map from a template's name to its replacement. The recognised keys are
`movieFolder`, `movieFile`, `seriesFolder`, `seasonFolder`, `episodeFile`, `animeFile`,
`dailyFile`, `artistFolder`, `albumFolder`, `trackFile`, `multiDiscTrackFile`, `authorFolder`,
`bookFile`, `audiobookFolder`, `audiobookFile`, `comicFolder` and `issueFile`.

## Defaults

`spec.defaults` are applied to items added under the folder.

| Field | Default | Applies to |
| --- | --- | --- |
| `qualityProfileRef` | none | Every kind; names a `QualityProfile` |
| `delayProfileRef`, `subtitleProfileRef`, `transcodeProfileRef` | none | Pin a profile instead of matching one |
| `monitored` | `true` | Every kind |
| `searchOnAdd` | `true` | Every kind |
| `monitorNewItems` | `all` | Containers: `all`, `none` or `new` |
| `minimumAvailability` | `released` | Movies: `tba`, `announced`, `inCinemas` or `released` |
| `seasonFolder` | `true` | Series |
| `seriesType` | `standard` | Series: `standard`, `daily` or `anime` |
| `region` | `us` | Audiobooks: the Audible marketplace searched |
| `tags` | none | Applied to every item added |

### Anime

`defaults.anime` says where an item goes once its metadata shows it is anime: a series by the
TVDB genre "Anime", a movie by the TMDB genre "Animation" or "Anime" with Japanese as its
original language.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: RootFolder
metadata:
  name: tv
  namespace: clustarr-system
spec:
  path: /data/media/tv
  kind: series
  defaults:
    qualityProfileRef: web-1080p
    anime:
      rootFolderRef: anime             # a series root folder whose default series type is anime
      qualityProfileRef: anime-web-1080p
      seriesType: anime
```

A series is moved to the anime root, its profile and its type. An anime film takes the profile
and stays under its movie root, so a movie folder's `anime` names no root folder.

## Space, permissions and the recycle bin

| Field | Default | Meaning |
| --- | --- | --- |
| `minFreeBytes` | `0` | Free space that must remain for imports to be allowed; `0` disables the check |
| `permissions.fileMode`, `.dirMode` | `0664`, `0775` | Octal modes for imported files and created directories |
| `permissions.group` | unset | A numeric GID imported files are given |
| `recycleBin.path` | `/data/.recycle` | Where a deleted or replaced file is moved |
| `recycleBin.cleanupDays` | `7` | How long a recycled file is kept; `0` keeps it until removed by hand |

## Status

```sh
kubectl -n clustarr-system get rootfolders
```

The columns show the kind, the path, the item count, free space and `Ready`.
`status.accessible` says whether the path can be reached, `status.unmappedFolders` lists folders
under it that no item claims, and `status.lastScannedAt` is the last scan's time.

## Scans

A `LibraryScan` (short name `lscan`) asks the import agent to walk a root folder and reconcile
what it finds. It is a request: it reports its progress, survives a restart, and is deleted once
`ttlSecondsAfterFinished` has passed after it settled.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: LibraryScan
metadata:
  generateName: movies-
  namespace: clustarr-system
spec:
  rootFolderRef: movies
  mode: incremental
  dryRun: true
```

Use `kubectl create -f` for a resource with `generateName`.

| Field | Default | Meaning |
| --- | --- | --- |
| `rootFolderRef` | required | The root folder to scan |
| `mode` | `incremental` | `incremental` skips files whose size and modification time match a known file; `full` examines everything |
| `subpath` | unset | Restrict the scan to one directory or one file beneath the root |
| `dryRun` | `false` | Report what would change without creating or updating anything |
| `rename` | `off` | Run a rename pass over the scanned files: `dryRun` records what would move, `apply` moves it |
| `ttlSecondsAfterFinished` | `3600` | When the settled scan is deleted |

A root folder's `scanSchedule`, a cron expression, creates a scan at each tick; leave it empty for
no periodic rescan. The web UI's library scans page creates and lists them too.

```sh
kubectl -n clustarr-system get libraryscans
```

### The scanner never guesses

A file the scanner cannot attribute to an item is not imported under a best guess. It is listed in
the scan's `status.unmatched`, newest first, and on the web UI's unmatched page, for a person to
resolve. Assigning one by hand there starts a scan of that single file with its target named.

Start with `dryRun: true` on a library you are bringing in. The scan's status then shows what
would be created, matched and left unmatched, and nothing is written.
