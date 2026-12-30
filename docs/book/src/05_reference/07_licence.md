# Licence

Clustarr is free software under the
[GNU General Public License, version 3 or later](https://github.com/mediactl/clustarr/blob/main/LICENSE).

## Why GPL-3.0

It is a deliberate choice, not a default. Clustarr ports logic directly from the \*arr projects
and Bazarr: release-title patterns, custom-format specifications, the ordering of the decision
engine, naming grammars, subtitle scoring weights and hearing-impaired detection. All of those
are GPL-3.0, and a port is a derivative work, so GPL-3.0 is the licence that makes the approach
lawful. Reimplementing them under a permissive licence would have meant discarding a decade of
accumulated edge cases.

The TRaSH Guides data is MIT-licensed and is marked as such where it is bundled. The reasoning
is recorded in
[ADR-0002](https://github.com/mediactl/clustarr/blob/main/docs/adr/0002-gpl-3-0-licence.md).

Every Go file carries the licence header. The `native-debug` image carries the notices of the
libraries it links.

## Lawful use

Clustarr is automation software. It hosts and distributes no media, and it comes with no
accounts, subscriptions or credentials for any indexer, usenet provider, tracker, IPTV service
or metadata source. You choose what it connects to, and you are responsible for having the right
to download, stream and keep everything you ask it for, under the law where you live and the
terms of each service you use. Do not use it to obtain or share material you have no right to.

## Trademarks

Clustarr is an independent project. It is not affiliated with, sponsored by or endorsed by Plex,
the Radarr, Sonarr, Lidarr, Readarr, Prowlarr or Bazarr projects, TRaSH Guides, or any metadata,
subtitle, indexer or streaming service it can talk to. Their names are their owners' trademarks
and are used here only to say what Clustarr works with or was ported from.

This product uses the TMDB API but is not endorsed or certified by TMDB.
