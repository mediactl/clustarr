# Indexers

An `Indexer` (short name `idx`) is one configured torrent or usenet indexer. The index agent
polls its feed, answers searches against it and fetches the release a grab names.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: my-indexer
  namespace: clustarr-system
stringData:
  apikey: <the indexer's API key>
---
apiVersion: index.clustarr.io/v1alpha1
kind: Indexer
metadata:
  name: my-indexer
  namespace: clustarr-system
spec:
  baseURL: https://indexer.example
  generic:
    protocol: usenet            # torrent for a Torznab endpoint
  secretRef:
    name: my-indexer
  categories: [2000, 5000]      # Newznab category ids: movies and TV
  priority: 25
```

## What kind of indexer

Exactly one of four fields says how the indexer is spoken to.

| Field | For |
| --- | --- |
| `generic` | A plain Newznab or Torznab endpoint. `protocol` is `usenet` or `torrent`; `apiPath` defaults to `/api` |
| `definition` | A site described by a bundled Cardigann definition, named by its id (for example `1337x`) |
| `definitionRef` | A site described by an [`IndexerDefinition`](#your-own-definitions) of your own |
| `libgen` | A [Library Genesis](#library-genesis) search, for books |

`baseURL` is always required. For a Cardigann definition, the definition's non-secret settings go
in `spec.settings`.

The Secret `secretRef` names holds whatever the indexer needs. The recognised keys are `apikey`,
`username`, `password`, `cookie`, `passkey` and `rss_key`.

## What it is used for

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | Turns the indexer off without deleting it |
| `enableRss` | `true` | Poll its feed for new releases |
| `enableAutomaticSearch` | `true` | Use it for automatic searches |
| `enableInteractiveSearch` | `true` | Use it for searches a person starts |
| `rssInterval` | `15m` | How often the feed is polled |
| `priority` | `25` | When several indexers offer the same release, the lower number wins |
| `categories` | | Newznab category ids to search |
| `animeCategories` | | Category ids to search for anime |
| `animeOnly` | `false` | Ask this indexer only about anime |
| `tags` | | Labels that match the indexer to catalog items |
| `downloadClientRef` | | Send this indexer's grabs to one named `DownloadClient` |

Releases seen on a feed are kept in a local release index. A later search for an item reads that
index instead of asking the indexer again; see [Searches](03_searches.md).

## Being a good client

| Field | Default | Meaning |
| --- | --- | --- |
| `requestDelay` | `2s` | The least time between two requests; raised to the definition's own delay when that is longer |
| `timeout` | `30s` | The timeout of one request |
| `limits.queryLimit` | | The most searches per `limits.unit` (`day` or `hour`) |
| `limits.grabLimit` | | The most grabs per `limits.unit` |

An indexer that keeps failing is backed off: `status.disabledUntil` says when it is tried again,
and `status.lastFailure` says why.

## Torrent settings

`minimumSeeders` (default `1`) is the fewest seeders a release may have to be considered.
`seedCriteria` overrides the download client's seed goal for this indexer's releases: `ratio`,
`seedTime`, `packSeedTime` for a season pack or discography, and `inactiveTime`.

```yaml
spec:
  minimumSeeders: 3
  seedCriteria:
    ratio: "2.0"                # a decimal string
    seedTime: 240h
    packSeedTime: 480h
```

## Proxies

An `IndexerProxy` (short name `idxproxy`) is an HTTP or SOCKS proxy, or a FlareSolverr instance,
that indexers send their requests through.

```yaml
apiVersion: index.clustarr.io/v1alpha1
kind: IndexerProxy
metadata:
  name: flaresolverr
  namespace: clustarr-system
spec:
  type: flaresolverr            # flaresolverr, http, socks4 or socks5
  host: flaresolverr.tools.svc
  port: 8191
  selector:
    matchLabels:
      proxy: flaresolverr
```

An indexer uses a proxy either by naming it in `spec.proxyRef` or by carrying a label the proxy's
`selector` matches; `proxyRef` wins. An empty selector matches no indexer. Credentials, if the
proxy needs them, go in the Secret `secretRef` names.

## Your own definitions

The image ships a bundled set of Cardigann definitions. An `IndexerDefinition` (short name
`idxdef`, cluster-scoped) adds one, or replaces a bundled one.

```yaml
apiVersion: index.clustarr.io/v1alpha1
kind: IndexerDefinition
metadata:
  name: my-site
spec:
  # replaces: some-bundled-id   # override a bundled definition instead of adding one
  yaml: |
    id: my-site
    name: My Site
    # ... the full Cardigann definition
```

The controller validates the definition against the Cardigann schema and reports the result in
the `Valid` condition; `kubectl get idxdef` shows it. An indexer then names it in
`spec.definitionRef`.

## Library Genesis

Setting `spec.libgen` makes the indexer a search of Library Genesis, for books. Clustarr names no
address for it: `baseURL` is the mirror you choose, asked first, and the mirror whose home page
names the others.

```yaml
apiVersion: index.clustarr.io/v1alpha1
kind: Indexer
metadata:
  name: library
  namespace: clustarr-system
spec:
  baseURL: https://mirror.example
  libgen: {}
  # libgen:
  #   mirrors: ["https://other.example"]   # asked in order after baseURL
```

With `mirrors` unset, the other domains are the ones the site itself lists; `status.mirrors` shows
what was found. Its releases are fetched over the `direct` protocol, so it needs a
[direct download client](02_download-clients.md#direct).

## Status

```bash
kubectl -n clustarr-system get indexers
```

| Column | Meaning |
| --- | --- |
| `Protocol` | `torrent`, `usenet` or `direct`, resolved from the definition |
| `Ready` | The spec is valid and the indexer can be used |
| `Healthy` | The indexer answered its last probe |

`status.lastRssAt` and `status.lastRssNewCount` say when the feed was last polled and what it
brought; `status.queriesInWindow` and `status.grabsInWindow` count against the limits.
