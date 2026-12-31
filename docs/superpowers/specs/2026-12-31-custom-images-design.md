# Custom images: an address or an upload for every image Plex shows

Design as built, 2026-12-31. Tested by unit suites and in a headless browser
over a fixture; not on kind or talos. Owner: "Replace the mediux yaml UI input
with a menu that lets you specify urls or upload images for every supported
Plex image type", with MediUX's YAML permitted but "not the only or primary
way", and "a specific poster along with the logo that will be used to create
the final poster with the logo overlaid as it is now along with ratings".
"(call)" marks a judgement of mine.

## 1. The images

| Of | Image | Type | Plex's |
| --- | --- | --- | --- |
| movie, series | poster, background, square art, logo | `poster`, `fanart`, `squareart`, `logo` | `coverPoster`, `background`, `backgroundSquare`, `clearLogo` |
| season | poster, background, square art | the same | the same |
| episode | still | `screenshot` | `snapshot` |

`squareart` is new, and set only by a person or an imported set: no provider
lists one. `spec.artwork` and `Series.spec.seasonArtwork` hold the choices, as
they did for a pasted set.

## 2. The sheet

One row an image: as it is now, an address, a file, "Use Default". Each row
posts what it had (`was.<slot>`) and only a changed row is written, so two
people editing different images do not undo each other. A save applies the
MediUX choice, then an imported set, then the rows (call: what is typed on a
row is the more particular wish).

## 3. Uploads

The ui reads the form's files one at a time, takes a JPEG, a PNG or a WebP
(converted: PMS does not decode one) of at most 12 MB, and hands each to
`ItemService.UploadArtwork`. The data service stores it under its digest in
the item's part of `clustarr-artwork` and answers `upload:<kind>/<uid>/<sha256>`,
which `ItemService.SetArtwork` takes for that item alone. Uploads no override
names are removed at the item's next image change once an hour old, and with
the item.

An item's own upload becomes its image through the metadata agent, as an
address does. A season's or an episode's image is no object of the item's:
Plex is given `/art/upload/{kind}/{uid}/{sha256}`, open as `/art` is.

## 4. A poster and its logo

`spec.artwork[].drawLogo` on the poster: the fetcher draws the logo on that
poster as it does on a provider's textless one, without reading it for text,
and the renderer adds the ratings. The logo is the owner's, else the
providers' in the titles' language, else a chosen set's; with none the poster
is stored as it is. The switch starts on for an item with no poster of the
owner's (call). A logo the owner chose is also drawn on an automatic textless
poster now (call), so an item that already had one gets a new poster at the
first pass after the roll.

## 5. Rolling it

The metadata agent rolls with or before the manager: an older agent does not
know `upload:` or a given poster, and records a failure, which is tried again
six hours later. The library kinds' schemas ship with the binaries; the
Series and Movie rows need no migration.
