# Clustarr

**Clustarr** is a media stack built for Kubernetes. It manages a media collection end to end: it
tracks what you want, finds releases on indexers, downloads them over usenet, BitTorrent or plain
HTTP, imports and names the files, transcodes them to one playback standard, fetches subtitles and
keeps Plex in step with the result. It covers movies, series, anime, music, books, audiobooks and
comics, and it carries Live TV from IPTV providers.

It is a set of controllers and custom resources, not a group of web applications to keep in sync.
Settings are custom resources you declare with `kubectl` or Git; the library is rows in Postgres;
slow and heavy work runs in workers that take tasks from NATS JetStream; and a server-rendered web
UI is a view over all of it.

> [!WARNING]
> Clustarr is pre-alpha. Every API is `v1alpha1` and changes without a migration path, no versioned
> release has been cut, and the end-to-end suite is not green. Read
> [what to expect](01_user/00.md#what-to-expect) before you depend on it.

## Features

- **One declarative interface.** Quality profiles, root folders, indexers, download clients, import
  lists, Plex libraries and Live TV providers are resources: reviewable, versionable and applied by
  the tools you already use for the rest of the cluster.
- **Every media kind.** Movies, series and episodes, artists and albums, authors and books,
  audiobooks, and comics and issues, each with its own quality ladder and naming.
- **No external download client.** Three embedded engines, BitTorrent, usenet and direct HTTP, run
  as pods the manager builds from a `DownloadClient`.
- **One playback standard.** Files are transcoded in process on FFmpeg 9 to HEVC in MP4 with
  stereo and surround audio per language and `.srt` subtitle sidecars, on CPU, NVIDIA or Intel
  hardware, and verified before they replace the original.
- **Plex as a first-class target.** A custom metadata provider, and, with
  [cluster-plex](https://github.com/mediactl/clusterplex), Plex's own settings, libraries,
  collections, hub layouts, users and shares declared as resources.
- **Live TV.** An IPTV subscription becomes tuners Plex adds as DVRs, with planned channel lineups
  and guides.
- **Built to scale down.** Queue-driven workers scale on their own queue depth, to zero when idle,
  without KEDA.
- **Observable.** Prometheus metrics, OpenTelemetry traces, structured logs and a Grafana dashboard
  ship with it.

## Getting started

- [Concepts](01_user/01_concepts.md): the processes, the three stores and how an item moves
  through them.
- [Quick start](01_user/02_quick-start.md): install the chart, declare the smallest useful set of
  settings and add a movie.
- [Installation](02_installation/00.md): prerequisites, the Helm chart and the kind install.
- [Topics](03_topics/00.md): each area in depth, from the library to Live TV to operations.
- [Developer guide](04_developer/00.md): building, testing and contributing.
- [Reference](05_reference/00.md): every resource field, every chart value, every metric.

## Where Clustarr comes from

Clustarr takes its domain logic from the projects that already got it right: release parsing,
quality decisions and naming from Radarr, Sonarr, Lidarr and Readarr, indexer definitions from
Prowlarr, subtitle scoring from Bazarr, and its quality model from the TRaSH Guides. That is why
it is licensed GPL-3.0; see [Licence and lawful use](05_reference/07_licence.md).
