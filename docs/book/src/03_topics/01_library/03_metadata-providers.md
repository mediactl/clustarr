# Metadata providers

A `MetadataProvider` (short name `mdp`) is a configured upstream metadata service: where titles,
overviews, release dates, artwork, ratings and identifiers come from. The metadata agent is the
one process that calls them, behind a rate limiter per provider.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: tmdb
  namespace: clustarr-system
stringData:
  apiKey: <your TMDB API key>
---
apiVersion: catalog.clustarr.io/v1alpha1
kind: MetadataProvider
metadata:
  name: tmdb
  namespace: clustarr-system
spec:
  type: tmdb
  secretRef:
    name: tmdb
  language: en
  region: US
```

## Provider types

`spec.type` identifies the service and is immutable.

| Type | Serves | Secret keys |
| --- | --- | --- |
| `tmdb` | Movies | `apiKey` |
| `tvdb` | Series, seasons and episodes | `apiKey`, and `pin` where the key needs one |
| `fanart` | Additional artwork | `apiKey` |
| `musicbrainz`, `coverart` | Artists and albums; album covers | none |
| `openlibrary` | Authors and books | none |
| `hardcover` | Authors and books | `bearer` |
| `audnexus`, `audible` | Audiobooks by ASIN; Audible's catalogue search | none |
| `comicvine` | Western comics | `apiKey` |
| `metron` | Western comics, beside ComicVine | `bearer` |
| `mangadex` | Manga | none |
| `anilist`, `kitsu`, `animelists` | Anime identifier resolution | none |
| `mdblist` | Ratings only | `apiKey`, optional `apiKeySecondary` |
| `omdb` | Ratings only; the type is accepted but not implemented yet | `apiKey` |
| `theintrodb` | Skip segments per file | none; an optional `apiKey` raises its limits |
| `plex` | Resolves items to their ids in Plex's own metadata service | `token`, a Plex account token |
| `mediux` | Chooses an image set for each movie and series | none |
| `wikipedia` | Artist and author biographies | none |
| `listenbrainz` | Similar artists | none |

### Seeded providers

The manager creates a provider for each type that needs no key, in its own namespace, at start:
`musicbrainz`, `coverart`, `openlibrary`, `audnexus`, `mangadex`, `anilist`, `kitsu`,
`animelists`, `theintrodb`, `wikipedia`, `audible` and `listenbrainz`. It only ever creates. A
seeded provider you edit or disable is left as you made it, and one you delete comes back at the
next start, so turn one off with `spec.enabled: false`.

You declare the ones that need a key. Movies need `tmdb` and series need `tvdb`: a series is
identified by its TheTVDB id.

## Common fields

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | Turns the provider off without deleting it |
| `priority` | `50` | Orders providers that can answer the same question; lower wins |
| `secretRef` | none | A Secret in the same namespace holding the credentials |
| `language` | `en` | The BCP-47 language metadata is requested in |
| `region` | `US` | The ISO 3166-1 region for release dates and certifications |
| `baseURL` | the service's own | Overrides the endpoint |
| `contactUserAgent` | none | The contact string sent in the User-Agent; required for `musicbrainz` and `openlibrary` |
| `rateLimit` | per provider | `requestsPerSecond` as a decimal string such as `"1.5"`, `burst`, and `perDay` |
| `cacheTTL` | per class | How long each class of answer is cached: `search`, `released`, `announced`, `ended`, `crosswalk` |

## Ratings

Ratings on a movie or series come from every enabled provider that declares rating sources, in
ascending `priority`. A higher-priority provider's value for a source is never overwritten by a
lower one, and a provider that fails leaves whatever the previous refresh had.

| Type | Sources |
| --- | --- |
| `tmdb` | `tmdb`, for movies |
| `mdblist` | `imdb`, `tmdb`, `rottenTomatoesCritic`, `rottenTomatoesAudience`, `metacritic`, `trakt`, `letterboxd`, for movies and series |

`mdblist`'s quota is per key per day. With an `apiKeySecondary` in the Secret, the second key is
spent once the first is out. Ratings are what an
[overlay profile](../03_processing/04_artwork-and-overlays.md#overlays) draws on posters.

## Image sets

A provider of type `mediux` chooses a MediUX image set for each movie and series that has a TMDB
id. `spec.mediux` is its policy:

| Field | Meaning |
| --- | --- |
| `preferredCreators` | MediUX usernames whose sets win, in order |
| `languages` | Image languages to prefer, by code (`en`), in order; the provider's language when unset |
| `quality` | `optimized` (the default) or `original` |
| `refresh` | How often an item's choice is reconsidered; 7 days when unset |

A series or movie can opt out, or pin a set by id, in its own spec.

## Status

```sh
kubectl -n clustarr-system get metadataproviders
```

`Ready` says the provider's probe succeeded. `Throttled` is true while the provider has asked
Clustarr to back off; `status.throttledUntil` says until when, and `status.quotaRemaining` and
`status.quotaResetAt` report a daily quota where the provider has one. `status.lastError` is the
last failure.
