# Plex's images: one copy, in S3

**Status:** Draft for the owner's review, 2026-12-03.
**Repos:** clustarr (renditions, the name map's source), cluster-plex (proxy, map, cleanup), plex-postgresql (the shim's file layer).
**Relates to:** ADR-0029 (object stores in SeaweedFS S3, every size its own object), the compact-posters design (2026-11-27), cluster-plex ADR-0008 (Plex's rows are a projection) and ADR-0009 (the FUSE asset cache, deferred and not revived here).

## Goal

The owner, 2026-12-03:
- Plex keeps no copy of an image clustarr already stores.
- Phones and other small displays get custom-sized overlay posters, rendered ahead of time and kept in S3 at a known key.
- "We should ensure there are no file duplicates."
- The overlay resizing already built must not regress.

## What Plex stores today (talos, measured 2026-12-03)

| Tree | Size | Files | What it is |
| --- | --- | --- | --- |
| `Metadata/` | 9.05 GiB | 47,914 | Item images Plex downloaded into its bundles, including every poster it ever fetched |
| `Cache/PhotoTranscoder/` | 4.51 GiB | 44,412 | Plex's resized copies, one per (image, size) a client asked for |
| `Media/` | 27 MiB | 915 | Frames Plex took from video (207 episodes, `media://`); not clustarr's; out of scope |

**A bundle image's path is predictable.** It was proven for three of three images of one movie:

    Metadata/<section type>/<hash[0]>/<hash[1:]>.bundle/Contents/_combined/<posters|art|clearLogos>/<agent>_<sha1(source URL)>

- `hash` is `metadata_items.hash`.
- `<agent>` is the section's agent (`tv.plex.agents.movie`).
- The source URL is the one clustarr's provider handed Plex: since ADR-0029 the stored image's S3 URL, before it `/art/...?v=<digest>`, and for a match result the artwork's own `sourceURL`.
- The bytes are clustarr's: the fanart file is exactly the size of the stored fanart.
- `metadata_items.user_thumb_url` names the file as `metadata://posters/<agent>_<sha1>`. Extras (6,241 rows) already reference plain https URLs.

**A PhotoTranscoder entry's name is not predictable.** No SHA-1 or MD5 of the request, the source path or the reference matched (4,848 variants). This design never needs to predict it.

**Plex reaches files only through musl's exported symbols, so the preloaded shim can intercept them** (PMS 1.43.5.11079, `readelf`/`nm`):

| Caller | File calls it imports |
| --- | --- |
| PMS | `open fopen stat lstat fstat access readlink realpath symlink unlink mkdir opendir readdir read write ftruncate mmap` |
| boost::filesystem | `rename sendfile`, plus the above |
| FreeImage, OpenCV | `fopen` (FreeImage also `rename`) |
| libcurl | `open fopen fdopen stat rename unlink` |

The plex-postgresql shim is already preloaded into PMS and interposes `sqlite3_*` the same way.

**What clients ask for.** On 2026-11-28, Plex for iOS asked for every grid poster in a 360 × 360 box. Since then cluster-plex has answered poster requests no wider than 450 px with clustarr's compact overlay (`plex.compactPosters`, serve). A request the proxy answers never reaches Plex and is never cached; the cache holds every request the proxy passed on.

On talos, serve is held up by hand-set ConfigMap lines. Chart 0.6.29 vendors cluster-plex chart 0.6.12, which does not render the key, so every Helm run removes the lines. Today's 10:17Z roll restarted Plex with serve off. The lines were put back at 12:55Z and take effect at Plex's next start.

## Design

Three layers. Each removes one kind of copy, and together they leave the S3 object as the only copy of any image clustarr stores.

### 1. Requests: the proxy answers every size of a clustarr image (cluster-plex)

`pkg/plexposters` grows from "small posters" to every image of a clustarr item: poster, art, logo, at any size. The proxy decides by the box asked for.

- **Small** (the existing rule, `maxWidth`): the compact overlay at a size rendered ahead of time.
- **Anything else:** the regular overlay or original rendition at the nearest width at or above the box, scaled in the proxy when no stored width fits (`scale.go` exists).

Sizes rendered ahead are clustarr's: the compact variant gains responsive widths like the regular ones (`artwork.RenditionWidths`), chosen from what clients ask for. Each is its own object `<path>/<W>x<H>-<digest>.<ext>`, named in the item's status, so the proxy goes from item to S3 key without asking the ui's `/art`.

Plex sees only what the proxy cannot answer: a `blur=` background, an image that is not clustarr's (people, plex.tv, Live TV logos, collections), or any doubt. Those keep working exactly as today.

`Cache/PhotoTranscoder` leaves the shared claim for each pod's `emptyDir`, with a size limit. What is left in it is a rebuildable cache of what is not clustarr's, and it is no longer shared state.

### 2. Files: bundle copies of clustarr images become virtual (plex-postgresql + cluster-plex)

**The map.** cluster-plex keeps a table in Plex's Postgres: `sha1(source URL)` → S3 key, size, SHA-256 and mtime.
- It covers every URL clustarr's provider hands Plex for an item: the stored image's S3 URL, the `/art` URL for an item not yet moved, and a match result's `sourceURL`.
- It comes from the library clustarr already posts to cluster-plex (ADR-0027) and the artwork entries' renditions and `sourceURL`s.
- Plex's own database connection is the shim's, so the shim reads the map where it already is.

**The shim's file layer.** For a path under `Metadata/` whose last segment is `<agent>_<40 hex>` and whose hex is in the map:

| Call | What the shim does |
| --- | --- |
| `open`/`fopen` for writing (Plex storing a download) | A sink. The bytes are hashed, not stored. If they match the map's SHA-256, the file is virtual and nothing reaches the disk; if they don't, they are written to the real path as today and logged, so a stale map loses nothing. |
| `stat`/`lstat`/`fstat`/`access` | Answered from the map: size, mtime, mode 0644. |
| `open`/`fopen` for reading, `mmap`, `sendfile` | The bytes, from S3 through a bounded read-through cache on the pod's `emptyDir`, under a deadline. |
| `readdir` | The real entries, plus the virtual ones the map holds for that bundle. |
| `rename` | Moves the map entry when the source is virtual. |
| `unlink` | Forgets the file in Plex's view. The S3 object is clustarr's and stays. |

Every other path passes through untouched: Plex's own agent images, uploads, collections, `Media/`, and anything not in the map. If S3 cannot be reached, a read fails fast with `EIO` and Plex shows no poster. It never blocks.

**Rows keep `metadata://`.** Plex's model stays as it is; only the bytes behind the name are not on disk. Pointing rows at https URLs (the owner's option 2) is the fallback if experiment E1 shows a download writing through a call the shim cannot see. The extras prove Plex accepts such rows, but a refresh rewrites a row to `metadata://` when it downloads, so it would be a fight with Plex on every refresh.

### 3. Cleanup: the existing copies go (cluster-plex)

Once layer 2 is on, a cluster-plex maintenance pass lists the real files under `Metadata/` whose names are in the map and whose SHA-256 matches. It deletes them after a dry-run count, with the same refusal guards the empty-trash job has. Posters Plex no longer references (the stale ones in each bundle) are left to Plex's own Clean Bundles task.

## Where each image's bytes live afterwards

| Image | Before | After |
| --- | --- | --- |
| A clustarr poster, art or logo | S3, plus a bundle copy, plus one transcoder copy per size asked | S3 only (its sizes are S3 objects) |
| A compact overlay for a phone | S3 at one size, scaled per request | S3, at each size clients ask for |
| A blurred background, a person, a plex.tv image | `PhotoTranscoder` on the shared claim | Each pod's `emptyDir` cache |
| Plex's video frames (`Media/`) | Shared claim | Shared claim (unchanged) |

SeaweedFS's own two copies (`defaultReplication: 001`) are its durability, not a duplicate.

## Experiments before the plan

Run on a scratch PMS from the local `plexinc/pms-docker:1.43.5.11079` image with a logging preload, or on the kind rig, never on talos:
- **E1:** the exact calls of a bundle download during a refresh: open flags, whether there is a temp name and a rename, and whether Plex reads the file back at once (blur hash, UltraBlur colours).
- **E2:** the read path when Plex serves or transcodes a bundle image itself: `fopen` with `read`, `mmap` or `sendfile`.
- **E3:** that every image URL Plex downloads for a clustarr item is one the map can know. Match results use `sourceURL` (MediUX, TMDB, fanart.tv).
- **E4:** which clients ask for `/library/metadata/<id>/thumb` directly rather than through `/photo/:/transcode`, so layer 1 answers both.

## Phases

0. **Make serve durable.** The clustarr chart carries a cluster-plex chart that renders `plex.compactPosters` (0.6.14 or later), so a Helm run stops turning it off. This rides the next chart release, with SeaweedFS's `maxVolumes` 200 and the filer store on Postgres.
1. **Layer 1:** responsive widths for the compact variant (clustarr); the proxy answers every clustarr image by size (cluster-plex); `PhotoTranscoder` on `emptyDir`.
2. **Layer 2,** after E1–E3: the map (cluster-plex) and the shim's file layer (plex-postgresql) behind a switch, proven on kind first.
3. **Layer 3:** the cleanup pass, dry run first.

## Questions for the owner

1. **Which small sizes to render ahead.** Proposal: after serve is back, read a day of `clusterplex_poster_requests_total` by platform and width, and render the widths that cover most requests. The 360 box is first.
2. **Blurred backgrounds** (`blur=`, Plex's UltraBlur): render them ahead in S3 too, or leave them to Plex's per-pod cache?
