# Music, books and comics

Beyond video, Clustarr tracks music, books, audiobooks and comics. Each has a container you add
and leaves the manager creates beneath it.

| Media | You add | The manager creates | Root folder `kind` | Built-in profiles |
| --- | --- | --- | --- | --- |
| Music | `Artist` | `Album` | `music` | `music-lossless`, `music-standard` |
| Books | `Author` | `Book` | `book` | `ebook` |
| Audiobooks | `Author` | `Audiobook` | `audiobook` | `audiobook` |
| Comics | `Comic` | `Issue` | `comic` | `comic` |

A container's monitoring gates its children, as a series gates its episodes: an album is searched
for only while its artist is monitored.

## Setting one up

Each kind needs a root folder of its kind and a quality profile of its media kind. The metadata
providers it needs are seeded; see
[Metadata providers](03_metadata-providers.md#seeded-providers).

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: RootFolder
metadata:
  name: music
  namespace: clustarr-system
spec:
  path: /data/media/music
  kind: music
  naming:
    writeNFO: true              # artist.nfo and album.nfo for Plex's music agent
  defaults:
    qualityProfileRef: music-lossless
---
apiVersion: catalog.clustarr.io/v1alpha1
kind: RootFolder
metadata:
  name: audiobooks
  namespace: clustarr-system
spec:
  path: /data/media/audiobooks
  kind: audiobook
  defaults:
    qualityProfileRef: audiobook
    region: us                  # the Audible marketplace searched
```

Then add artists, authors and comics from the web UI's library tabs, one per kind.

| Media | Metadata comes from |
| --- | --- |
| Music | MusicBrainz, with covers from the Cover Art Archive and biographies from Wikipedia |
| Books | Open Library; Hardcover when you declare it |
| Audiobooks | Audnexus by ASIN, with Audible's catalogue for searching |
| Comics | ComicVine for western comics, MangaDex for manga |

## Bringing in an existing library

A scan of a music, book or audiobook root creates the artists, authors and audiobooks it finds
from their folders. A folder is resolved by identity first: an identifier in its name, or the
MusicBrainz artist id its files' tags agree on. Failing that, it is resolved by a provider search
read strictly, where one exact match at the top score is taken and anything less is not.

Album tracks are attributed by their tags, then by their names. A file for no track, or a second
file for one track, is not guessed at: it is listed as unmatched for a person to resolve, as a
video file is. See [Scans](01_root-folders.md#scans).

## Searching and downloading

The leaves are searched like any other item, with a few differences worth knowing.

- **A comic is searched as a volume first.** A pack of the whole volume is preferred to issues one
  at a time.
- **An album's grab fills and upgrades it as a whole.**
- **Books can also come over direct HTTP.** An indexer of the Library Genesis kind and a
  `DownloadClient` with `protocol: direct` add a third protocol beside usenet and BitTorrent. See
  [Indexers](../02_search-and-downloads/01_indexers.md#library-genesis) and
  [Download clients](../02_search-and-downloads/02_download-clients.md#direct).
- **Import lists are video only**, except a list that follows another instance (`spec.arr`).

## Reaching your players

**Plex, for music and audiobooks.** Plex refuses a custom metadata provider for music, so Clustarr
writes Kodi-shape `artist.nfo` and `album.nfo` files beside the music, with `folder.jpg` and
`artist.jpg` from its artwork, and a Plex music library reads those. An author is written as the
artist and an audiobook as the album. Declare the library as a
[`PlexLibrary`](../04_plex/02_server-and-libraries.md#libraries) in `Native` mode on one of Plex's
own music agents. `naming.writeNFO: false` on the root folder writes nothing.

Clustarr writes no tags into audio files. Plex's music scanner groups tracks by their own tags,
so a release tagged with a different album title can split in Plex.

**Reader apps, for books and comics.** The web UI serves both over
[OPDS](../06_web-ui/02_opds.md), with covers and, for comics, page streaming.
