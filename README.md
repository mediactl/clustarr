<p align="center">
<img src="ui/assets/images/shared/logo.svg" width="120" alt="Clustarr">
</p>
<p align="center">
<a href="https://mediactl.github.io/clustarr/"><img src="https://github.com/mediactl/clustarr/actions/workflows/docs.yml/badge.svg" alt="Docs"></a>
<a href="https://pkg.go.dev/github.com/mediactl/clustarr"><img src="https://pkg.go.dev/badge/github.com/mediactl/clustarr.svg" alt="Go Reference"></a>
<a href="LICENSE"><img src="https://img.shields.io/badge/licence-GPL--3.0--or--later-blue.svg" alt="Licence: GPL-3.0-or-later"></a>
</p>

# Clustarr

A distributed, event-driven media stack for Kubernetes.

## What is Clustarr?

**Clustarr** manages a media collection end to end: it tracks what you want, finds releases on
indexers, downloads them over usenet, BitTorrent or plain HTTP, imports and names the files,
transcodes them to one playback standard, fetches subtitles and keeps Plex in step with the
result. It covers movies, series, anime, music, books, audiobooks and comics, and it carries Live
TV from IPTV providers.

It is a set of controllers and custom resources, not a group of web applications to keep in sync.
Settings are custom resources you declare with `kubectl` or Git, the library is rows in Postgres,
slow and heavy work runs in workers that take tasks from NATS JetStream, and a server-rendered web
UI is a view over all of it.

## Documentation

Please see the [book](https://mediactl.github.io/clustarr/) for in-depth documentation.

- [Concepts](https://mediactl.github.io/clustarr/01_user/01_concepts.html): the processes, the
  stores and how an item moves through them.
- [Quick start](https://mediactl.github.io/clustarr/01_user/02_quick-start.html): install the
  chart, declare the smallest useful set of settings and add a movie.
- [Installation](https://mediactl.github.io/clustarr/02_installation/00.html): prerequisites, the
  Helm chart and the kind install.
- [Topics](https://mediactl.github.io/clustarr/03_topics/00.html): each area in depth, from the
  library to Live TV to operations.
- [Reference](https://mediactl.github.io/clustarr/05_reference/00.html): every resource field,
  every chart value, every metric and the architecture decisions.

## Features

- **One declarative interface.** Quality profiles, root folders, indexers, download clients,
  import lists, Plex libraries and Live TV providers are resources: reviewable, versionable and
  applied by the tools you already use for the rest of the cluster.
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
- **Observable.** Prometheus metrics, OpenTelemetry traces, structured logs and a Grafana
  dashboard ship with it.

## Status

Clustarr is pre-alpha. Every API is `v1alpha1`. It reconciles, and it has run the author's own
library (tens of thousands of files) on a multi-node cluster since October 2026. Read the
following before you depend on it.

- **No migrations.** A breaking change to a resource, a store or the process layout ships as a
  cold cutover with a runbook under [docs/runbooks/](docs/runbooks/), not as an upgrade path.
- **The end-to-end suite is not green.** The project's own bar is that nothing is finished until
  it is proven on a kind cluster ([test/e2e](test/e2e), [hack/e2e.sh](hack/e2e.sh)). The last
  full recorded run, on 2026-12-03, passed 25 of 42 scenarios. Features built since then, among
  them direct downloads, the recommender and Plex sign-in, have not been proven there.
- **No versioned release has been cut.** Every push to `main` publishes the images as `:main` and
  `:sha-<short>`, and the chart is installed from a checkout. Its default image tag is a version
  that was never published, so an install names the tags itself.
- **The Plex integration beyond the metadata provider needs cluster-plex**, a separate project
  that runs Plex itself on Kubernetes.

What was built when, and what is deployed as opposed to only built, is recorded in
[docs/claude/status.md](docs/claude/status.md).

## Contributing

Bug reports and pull requests are welcome on
[GitHub](https://github.com/mediactl/clustarr/issues). The book's
[developer guide](https://mediactl.github.io/clustarr/04_developer/00.html) covers building and
testing, the architecture, the conventions a change must follow and how to write documentation.
`make help` lists every target; `make build`, `make test` and `make lint` are the everyday loop.

## Lawful use and trademarks

Clustarr is automation software. It hosts and distributes no media, and it comes with no
accounts, subscriptions or credentials for any indexer, usenet provider, tracker, IPTV service or
metadata source. You choose what it connects to, and you are responsible for having the right to
download, stream and keep everything you ask it for, under the law where you live and the terms of
each service you use. Do not use it to obtain or share material you have no right to.

Clustarr is an independent project. It is not affiliated with, sponsored by or endorsed by Plex,
the Radarr, Sonarr, Lidarr, Readarr, Prowlarr or Bazarr projects, TRaSH Guides, or any metadata,
subtitle, indexer or streaming service it can talk to. Their names are their owners' trademarks
and are used here only to say what Clustarr works with or was ported from. This product uses the
TMDB API but is not endorsed or certified by TMDB.

## Licence

GPL-3.0-or-later. See [LICENSE](LICENSE).

Clustarr takes its domain logic from the projects that already got it right: release parsing,
quality decisions and naming from Radarr, Sonarr, Lidarr and Readarr, indexer definitions from
Prowlarr, subtitle scoring from Bazarr, and its quality model from the TRaSH Guides. A port is a
derivative work, so GPL-3.0 is the licence that makes that possible. The reasoning is in
[ADR-0002](docs/adr/0002-gpl-3-0-licence.md) and in the book's
[Licence and lawful use](https://mediactl.github.io/clustarr/05_reference/07_licence.html).
