# Artwork and overlays

## Where artwork comes from

Posters, backgrounds, logos and episode stills are fetched by the metadata agent from your
[metadata providers](../01_library/03_metadata-providers.md): TMDB and TheTVDB for video, the
Cover Art Archive for music, and so on for each kind. A `fanart` provider adds logos and clear
art, and a `mediux` provider chooses a whole
[image set](../01_library/03_metadata-providers.md#image-sets) for an item.

On a movie's or series' page in the web UI, **Images** has a row for every image Plex shows: the
poster, logo, background and square art, and each season's and episode's own. Give a row an
address or upload a file, or choose **Use Default** to go back. **Draw the Logo on This Poster**
draws the title logo on the poster you chose; turn it off for a poster that already has its
title. Your images win over a `mediux` set's, which the same sheet lets you pin or opt out of,
and an image set exported as YAML can be imported at its foot.

## Where it is kept

Each image is stored once, at its original size and at several widths, in the artwork bucket of
the [object store](../07_operations/03_object-storage.md). An image never changes under its
name: a new poster is a new object, so browsers and Plex can cache every one indefinitely.

By default the web UI serves artwork itself, under `/art`. To serve it straight from the bucket
instead, give the bucket a public host:

```yaml
objectStorage:
  publicURL: https://art.k8s.example.com
  publicRoute:
    enabled: true
    parentRefs:
      - name: my-gateway
        namespace: gateway
    hostnames:
      - art.k8s.example.com
```

The route allows `GET` and `HEAD` of the artwork bucket and nothing else; every other bucket and
every write stays keyed. With `publicURL` set, the web UI's pages and the Plex provider hand out
those addresses.

> [!IMPORTANT]
> Plex refuses an image address that is not public. Whichever of the two you use, the web UI's
> own address or `publicURL`, it must be one both Plex and your browsers can reach.

## Overlays

An `OverlayProfile` (short name `ovp`) draws rating badges onto the posters of the movies and
series it selects. The poster with its badges is a second rendition, which Plex shows; the
original is never altered.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: OverlayProfile
metadata:
  name: ratings
  namespace: clustarr-system
spec:
  selector: {}                  # every movie and series in the namespace
  badges:
    - source: imdb
    - source: rottenTomatoesCritic
  corner: bottomRight
```

| Field | Default | Meaning |
| --- | --- | --- |
| `selector` | selects nothing | A label selector over movies and series. `{}` selects all of them |
| `kinds` | both | `movie`, `series` or both |
| `anime` | | `only` selects anime alone, `exclude` everything else |
| `badges` | one, `metacritic` | The rating sources drawn, bottom-up along the corner |
| `corner` | `bottomRight` | `bottomRight`, `bottomLeft`, `topRight` or `topLeft` |
| `geometry` | | The badge stack's size and look, as percentages of the poster |
| `compactGeometry` | | The same for the compact poster drawn for clients that show it small |

A badge's `source` is a rating source: `imdb`, `tmdb`, `rottenTomatoesCritic`,
`rottenTomatoesAudience`, `metacritic`, `trakt`, `letterboxd`, `myanimelist` and the per-kind
sources in the [API reference](../../05_reference/01_api/00.md). A badge is drawn only when the
item has that rating, so the profile depends on a
[provider that supplies it](../01_library/03_metadata-providers.md#ratings).

### Selecting by label

To badge some items and not others, select on a label. An
[import list](../01_library/04_import-lists.md) can set labels on the items it adds:

```yaml
spec:
  selector:
    matchLabels:
      lists.example.com/criterion: "true"
```

### Two profiles, one library

`spec.anime` divides a namespace without labels. This pair gives an anime its MyAnimeList score
and everything else its Metacritic score:

```yaml
{{#include ../../../../../config/samples/catalog_v1alpha1_overlayprofile_anime.yaml}}
```

`kubectl get ovp` shows how many items each profile selects.
