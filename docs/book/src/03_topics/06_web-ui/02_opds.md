# OPDS

OPDS is the catalogue format e-reader and comic apps browse a library with. The web UI serves
your books and comics over it, so an app on a tablet can list, search, download and, for comics,
read page by page straight from the server.

Music and audiobooks go to Plex instead; see
[Music, books and comics](../01_library/05_music-books-comics.md#reaching-your-players).

## Turning it on

```yaml
ui:
  opds:
    enabled: true
```

This mounts the media volume read-only into the UI's pods, which serve the files themselves.

## Connecting a reader

Add a catalogue in your reader app with the address `https://<your UI>/opds`.

| Mode | Sign in with |
| --- | --- |
| `anonymous` | Nothing; `/opds` is as open as every other page |
| `plex` | Your Plex username and the [app password](01_authentication.md#app-passwords) from the **Account** page, as HTTP Basic |

Under `plex` mode a person can use OPDS when their `PlexUser` share is active and allows
downloads.

## What is served

The catalogue is OPDS 1.2.

| Feed | Lists |
| --- | --- |
| `/opds` | The entry point: Books, Comics, Recent books, Recent issues, and search |
| `/opds/authors` | Each author with a book on disk, then that author's books |
| `/opds/comics` | Each comic with an issue on disk, then its issues in order |
| `/opds/recent/books`, `/opds/recent/issues` | The newest imports first |
| `/opds/search` | A search across books and issues, with an OpenSearch description |

Each entry carries its title, authors, summary, date, language and cover, and one download per
file in its own format: EPUB, MOBI or AZW3, PDF, CBZ or CBR.

### Reading comics page by page

For comic archives (`.cbz`, `.cbr`, `.cb7`, `.cbt`) each entry also offers page streaming
(OPDS-PSE), so an app that supports it opens an issue at once and fetches pages as you turn
them. Pages are sent as they are in the archive. PDFs are downloads only.

Only the files of books and issues can be fetched through `/opds`; it cannot be used to read
anything else on the media volume.
