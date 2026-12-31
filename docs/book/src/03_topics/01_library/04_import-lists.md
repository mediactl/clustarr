# Import lists

An `ImportList` (short name `il`) is a remote list of wanted media that Clustarr keeps the library
in step with. The import agent polls it, and the manager adds what it names.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: ImportList
metadata:
  name: watchlist
  namespace: clustarr-system
spec:
  kinds: [movie, series]
  plex: {}                      # the authenticated account's Plex watchlist
  secretRef:
    name: plex-token            # key: token
  defaults:
    rootFolderRef: movies
    qualityProfileRef: hd-bluray-web
  libraries:
    tv:
      rootFolderRef: tv
      qualityProfileRef: web-1080p
    anime:
      rootFolderRef: anime
      qualityProfileRef: anime-web-1080p
  syncLevel: logOnly
```

## Sources

Exactly one source is set.

| Field | Follows | Yields | Notes |
| --- | --- | --- | --- |
| `trakt` | A Trakt watchlist, user list, collection, or the popular or trending lists | movie, series | `listType`, with `username` and `listSlug` for a user's list. The Secret holds `clientID` and `clientSecret`. |
| `plex` | The Plex watchlist of the token's account, or of the managed members of its Plex Home | movie, series | The Secret holds `token`. See [Plex Home members](#plex-home-members). |
| `tmdb` | A TMDB list (`listID`) or discover query (`discover`) | movie, series | |
| `mdblist` | A list on mdblist.com (`url`) | movie, series | The Secret holds `apiKey`, and may hold `apiKeySecondary`, used once the first key's daily quota is out. |
| `letterboxd` | A public list or watchlist on letterboxd.com (`url`) | movie | |
| `stevenLu` | The Steven Lu popular-movies feed | movie | |
| `imdbCSV` | IMDb ids in a ConfigMap (`configMapRef`) | movie, series | |
| `custom` | A JSON or RSS feed (`url`, `format`) | movie, series | `json` is mdblist's list JSON; `rss` is a feed whose items carry IMDb or TMDB links |
| `arr` | The library of another instance (`baseURL`, `kind`) | that instance's kinds | `radarr`, `sonarr`, `lidarr`, `readarr` or `clustarr` |
| `llm` | The titles a language model answers a prompt with | movie, series | See [Recommendations](../04_plex/05_recommendations.md) |
| `recommended` | What the recommender found for one person and the library lacks | movie, series | See [Recommendations](../04_plex/05_recommendations.md) |

`spec.kinds` lists the kinds the list may add: `movie`, `series`, `album`, `book`, `audiobook` or
`comic`. A source that cannot yield a kind you name is refused when you apply the resource. Only
an `arr` list adds albums, books, audiobooks or comics: the other sources are lists of films and
series.

### Plex Home members

A managed member of your Plex Home (a profile with no sign-in of its own) has a watchlist, and no
token of its own to read it with. A Plex list that sets `accounts: managed` reads those watchlists
on your token instead of your own:

```yaml
spec:
  kinds: [movie, series]
  secretRef:
    name: plex-token            # key: token, the Home owner's
  plex:
    accounts: managed           # own (the default) or managed
    members: [Robin]            # optional: only these members
```

- With no `members`, every managed member is read, including one you add to the Home later. The
  Home's guest profile is left out unless you name it.
- `members` names profiles as the Home shows them, in any case. A name the Home has no managed
  member of fails the sync and says which.
- The watchlists are merged into one list: a title two members want is added once. To give one
  person their own root folder, quality profile or collection, make a list that names only them.
- The import agent asks plex.tv for each member's token at every sync, the way the profile picker
  of a Plex app does, and stores it nowhere.
- A member behind a PIN is read with the PIN you put in the list's Secret under `pins`: one entry
  a member, `Robin: 1234`, on lines or with commas between (or a JSON object of names to PINs,
  each PIN a string). Without one the sync fails and names the member; so does a PIN plex.tv
  refuses. No PIN is ever written to a log or to the list's status.
- A film or show the list adds says who asked: its page lists the members under **Requested By**
  (`spec.source.requestedBy`), kept current at every sync while the list holds the title. A title
  that was already in the library is left as it was.
- A member with a Plex account of their own is not a managed member. Their watchlist is read by a
  list on their own token.

Your own watchlist stays a list of its own (`plex: {}`).

## What is added, and where

`spec.defaults` is required and applies to every item the list adds.

| Field | Default | Meaning |
| --- | --- | --- |
| `rootFolderRef` | required | The root folder an added item is created under |
| `qualityProfileRef` | required | The quality profile it is ranked against |
| `monitored` | `true` | Whether it starts monitored |
| `searchOnAdd` | `true` | Whether it is searched for at once |
| `monitorNewItems` | `all` | How a container's later children are treated |
| `minimumAvailability` | `released` | For movies |
| `seriesType`, `seasonFolder` | `standard`, `true` | For series |
| `delayProfileRef` | none | Pins a delay profile |
| `tags` | none | Applied to every item the list adds |

A list of films and series needs more than one destination. `spec.libraries` sorts what the list
adds into `movies`, `tv` and `anime`, each with a switch (`enabled`), a root folder and a quality
profile that override the defaults. A series goes to `anime` when its metadata says it is anime,
and to `tv` otherwise. With `enabled: false` a library's entries are recorded as listed and not
added.

The root folder places an item once. A later sync keeps the root folder an item already has, so
a series moved by hand, or routed to the anime root by its classification, is not moved back.

`automaticAdd: false` reports what the list would add without adding it.

## What happens to items that leave the list

| `syncLevel` | An item that has fallen off the list |
| --- | --- |
| `disabled` | Nothing is checked |
| `logOnly` (default) | Is reported |
| `keepAndUnmonitor` | Is kept and unmonitored |
| `removeAndKeep` | Is removed from the library; its files stay on disk |
| `removeAndDelete` | Is removed, files included |

> [!CAUTION]
> `removeAndDelete` deletes files when a title leaves the list, including when the list's owner
> removes it by mistake or the service returns a short answer. Start with `logOnly` and read what
> it reports.

An `llm` or `recommended` list names what the library lacks, so a title leaves it by being
downloaded. Such a list accepts only `disabled` or `logOnly`.

## Marking what a list names

`spec.listed` is put on every item the list names, whoever added it, and taken off when the list
no longer names it.

```yaml
spec:
  listed:
    tags: [Criterion Collection]
    labels:
      lists.example.com/criterion: "true"
```

`tags` are joined to the item's `spec.tags` and shown in Plex as written. `labels` and
`annotations` are set on the item; a key under `clustarr.io`, `kubernetes.io` or `k8s.io` is
refused. A label set here is what an
[overlay profile](../03_processing/04_artwork-and-overlays.md#overlays) can select on.

`spec.collection` goes one step further and keeps a Plex collection of the list's movies and
series that are in the library, with a `title`, a `summary` and where Plex promotes it.

## Polling

`refreshInterval` is how often the list is polled. It is kept to as written; a value under 15
seconds is refused. Unset, it depends on the source: 2 minutes for `plex` and for a `custom` list
of a Plex watchlist feed (`rss.plex.tv`), 15 minutes for `arr`, 1 hour for `recommended`, 6 hours
for `custom`, `imdbCSV` and `llm`, 12 hours for `trakt`, `tmdb` and `mdblist`, and 24 hours for
`stevenLu` and `letterboxd`.

Each poll of a `plex` or `custom` list only asks whether the source changed; when it did, the list
is synced at once. A full sync runs besides, every 6 hours, or every `refreshInterval` when that is
longer. Every other source is read whole at each poll, so a short interval spends that site's
request allowance.

## Status

```sh
kubectl -n clustarr-system get importlists
```

The columns show the item count, how many were added, the last sync and `Ready`.
`status.nextSyncAt` is the next sync of the whole list; a `plex` or `custom` list that is also
checked for changes at its `refreshInterval` does not wait for it. `status.excludedCount` how many entries an exclusion
suppressed, and `status.lastError` the last failure. For a source that signs in with a device
code, `status.auth` carries the code (`userCode`) and where to enter it (`verificationURL`) while
the list waits to be authorised.

## Exclusions

An `ImportExclusion` (short name `iex`) stops an item from ever being added by an import list.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: ImportExclusion
metadata:
  name: movie-tmdb-603
  namespace: clustarr-system
spec:
  kind: movie
  title: The Matrix
  year: 1999
  reason: Owned on disc
  externalIDs:
    tmdb: "603"
```

`kind` and at least one external id are required. The recognised ids are `tmdb`, `tvdb`, `imdb`,
`musicbrainz`, `openlibrary`, `asin`, `comicvine` and `mangadex`. `title`, `year` and `reason` are
kept for display. `status.matchCount` counts how often a list tried to add it.
