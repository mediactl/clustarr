# Live TV's playlists and guides as rows: design

Date: 2026-12-03. Owner, of where the Live TV pages read playlists and guides: "Ideally,
we would batch it and possibly store it in native postgresql. This would allow us to
have greater flexibility and not need to pull every entry every time. This would be
done in the live tv executor, but we could add an rpc service to get paged views of the
live tv guide over grpc client afterwards." Part of the stateless ui design's phase 5
(`2026-12-03-stateless-ui-design.md`): the ui's `liveTVStore`, which decodes a
provider's 16 MB playlist and its guide index in the ui, is deleted.

## Today

The Live TV executor's tuner (`app/livetv/tuner`, in `cmd/livetv`) fetches a provider's
playlist and guide and writes them to the `clustarr-livetv` object store as gzip JSON
(`pkg/iptv/livetvstore`): the playlist (`Playlist`, up to 53,000 entries), the guide's
channels (`GuideChannel`), the guide index (`GuideIndex`: channels and a week of
programmes, a few MiB), the Plex lineup it fetched. The manager's lineup controller
writes the lineup plan. The ui reads each whole, decodes it, and keeps the decoded view
while its digest stands; every page then filters, searches and windows it in the ui.

## The rows

A schema `livetv` in the `clustarr` database (the library store's CNPG cluster),
written by the executor in batches and read by the data service:

| Table | Key | Columns |
| --- | --- | --- |
| `livetv.source` | provider (namespace, name), kind (playlist, guide) | digest, account, fetched_at, rows |
| `livetv.playlist_entry` | provider, key | name, grp, tvg_id, guide_id, tvg_name, logo, url, user_agent; indexes (provider, grp), (provider, lower(name)) |
| `livetv.guide_channel` | provider, id | display_name, icon; index (provider, lower(display_name)) |
| `livetv.programme` | provider, channel, start | stop, title, sub_title, descr, episode, image, poster, backdrop, still, plex_guid, categories, live, new; index (provider, start) |
| `livetv.guide_number` | provider, number | name, logo (the guide index's channels) |

- **Batched by digest**: when a source's digest moves the executor replaces that
  provider's rows of that kind in one transaction (delete, `COPY`, the `source` row),
  so a reader sees the old batch or the new one, never half. A digest that has not
  moved writes nothing. The object store keeps the objects the tuner's renders and Plex
  read; the rows are for paged reads.
- **Who writes**: the executor, as a role of its own (`clustarr_livetv`: write on
  schema `livetv` only), its DSN from a Secret the chart wires
  (`postgres.cluster.managedRoles`, as the ui's read role is). The manager migrates the
  schema (it migrates the library store already) and grants the role.
- **Who reads**: the data service (`clustarr.v1.LiveTVService`), by SQL, a page at a
  time -- the manager parses nothing (its rule: no heavy work in the manager).

## The service

- `ListPlaylistEntries(provider, group, query, page)`: a page of a playlist, by
  name, with the groups and the count; `GetPlaylistEntries(provider, keys)` the entries
  a provider's channels name.
- `FindGuideChannels(provider, query, limit)`: the guide channels a mapping picker
  offers, ranked by name.
- `GuideWindow(provider, from, to, channel page)`: a page of the guide's channels and
  their programmes overlapping the window.
- `GetSource(provider)`: each kind's digest, fetch time and row count (the M3U/EPG
  Manager's lines).

The lineup plan and the Plex lineup stay objects (small, written whole); the ui reads
them per request through the service, uncached.

## Order

1. Schema, migration and the writer (`pkg/iptv/tables`), tested on the embedded
   Postgres; the executor writes on a digest move.
2. `LiveTVService` in the data service, tested through `datatest` and the store.
3. The ui's Live TV pages on it; `liveTVStore` deleted; the chart's role and Secret.
