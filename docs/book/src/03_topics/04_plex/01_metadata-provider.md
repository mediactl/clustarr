# The metadata provider

The web UI serves Plex's Custom Metadata Provider protocol for movie and TV libraries. It reads
the same catalog the Library page is drawn from, so what Plex shows for a title is what Clustarr
shows.

It needs Plex Media Server 1.43.0 or later.

## Turning it on

```yaml
ui:
  plex:
    enabled: true               # the default
    externalURL: http://clustarr-ui.clustarr-system.svc.cluster.local:8080
```

`externalURL` is the base of every image address the provider hands Plex, so it must be an
address Plex can reach. No default could guess it; until it is set the provider answers `503`
with a message naming the setting. For a Plex server outside the cluster, use the private
address your network reaches the web UI on.

## Adding it in Plex

In Plex, open **Settings → Metadata Agents → Add Provider** and add each address as its own
provider:

| Library type | Address |
| --- | --- |
| Movies | `<externalURL>/plex/movies` |
| TV shows | `<externalURL>/plex/tv` |

Then create a metadata agent that uses the provider, and set each library to that agent. With
[cluster-plex](02_server-and-libraries.md) all of this is done for you.

> [!CAUTION]
> Plex's provider protocol has no authentication: there is no token, header or parameter for
> it. Anyone who can reach these addresses can read your whole catalog. Keep the web UI's
> Service on a private network that Plex can reach, and never route `/plex` through a public
> ingress.

## Images

Posters and backgrounds are served from the artwork store; see
[Artwork](../03_processing/04_artwork-and-overlays.md#where-it-is-kept). Cast photos, season
posters and episode stills are fetched on demand, so the provider hands Plex signed addresses
for them. The chart creates the signing key once, as the Secret `<release>-ui-art-signing-key`,
and keeps it across upgrades and uninstalls. Deleting it rotates the key, and every such
address Plex holds then answers `403` until Plex refreshes the item.

## Trailers and other extras

With the [trailers agent](../03_processing/03_markers-and-trailers.md#trailers) on, the provider
answers an item's trailer file to Plex. Plex reads that file from its own mount of the library,
so tell the provider how Clustarr's paths map to Plex's:

```yaml
ui:
  plex:
    pathMappings:
      - {clustarr: /data/media, plex: /media}
```

## Music and audiobooks

Plex refuses a custom provider for music libraries, so the provider's music and audiobook roots
are built and switched off (`ui.plex.musicProvider: false`). Music and audiobooks reach Plex
through NFO files instead; see
[Music, books and comics](../01_library/05_music-books-comics.md#reaching-your-players).
