# MediUX's API, recorded

Answers of MediUX's public REST API (`https://api.mediux.io`,
docs.mediux.io/api), asked anonymously on 2026-12-30, the day the client
(`pkg/metadata/clients/mediux`) was ported to it from the GraphQL endpoint
MediUX retired. `pkg/metadata/clients/mediux/recorded` serves them to the
tests by path: `/shows/105248/sets` is `shows_105248_sets.json`.

| File | Route |
| --- | --- |
| `shows_105248.json` | `/shows/105248`, which `/shows/tmdb/105248` and `/shows/tvdb/384541` answer 302 to (Cyberpunk: Edgerunners, two seasons) |
| `shows_105248_sets.json`, `shows_105248_assets.json` | its sets, and its own images of every set |
| `seasons_154580_assets.json`, `seasons_547653_assets.json` | its two seasons' posters and their episodes' titlecards |
| `show_set_41471.json` | `/show-set/41471`, one of its sets whole |
| `movies_328387.json`, `movies_328387_sets.json`, `movies_328387_assets.json` | Nerve, a film in no collection |
| `movies_603.json`, `movies_603_sets.json`, `movies_603_assets.json` | The Matrix: one set of its own, and its images in fifteen sets of collection 2344 |
| `collections_2344_sets.json` | `/collections/2344/sets`, those collection sets as the collection lists them |
| `movie_set_28860.json` | `/movie-set/28860` |
| `config.json` | `/config` |
| `not_found.json` | the body of a 404 (`/shows/tmdb/999999999`) |
| `logo_of_no_set_1396.json` | one entry of `/shows/1396/assets`' `logos` |

`cache_entry_of_the_retired_api_863.json` is no answer of MediUX's: it is
the value the retired client's cache kept for a film (TMDB 863, fetched
2026-11-25), read from talos's `clustarr-mediux` bucket. The cache's test
puts it under the key that client wrote it at and proves it is never read.

Every file is as it was answered, but the three titles (`shows_105248.json`,
`movies_328387.json`, `movies_603.json`), whose `cast` and `crew` lists are
emptied: they were nine tenths of each and the client reads neither.

**No set with a logo was found.** Eleven titles were asked for their assets
(these three, Foundation, Game of Thrones, Breaking Bad, Stranger Things, The
Last of Us, House of the Dragon, Inception, Interstellar, Fight Club) and one
had a logo, Breaking Bad's, which is an image of no set (`"set": null`):
`logo_of_no_set_1396.json`. The tests of a set's logo put that entry into a
recorded answer and give it a set, in the test, where it can be read.
