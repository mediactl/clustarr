# Searches

Clustarr searches for an item without being asked, and a person can search by hand at any time.
This page is how both work, and how to keep a large backlog moving.

## How an item is searched

1. **Once, live.** When an item first becomes wanted, every indexer enabled for automatic search
   is asked for it.
2. **Afterwards, from the release index.** Each indexer's feed is polled (every `rssInterval`),
   and what it lists is kept in a local release index. A wanted item is matched against that
   index, so a new release is found within one poll of being posted, at no cost to the indexer.
3. **Again, live, a few at a time.** A [`BacklogSearch`](#the-backlog) lets the items searched
   longest ago make another live search, on a budget.

Asking an indexer for everything missing, every night, is how accounts get limited. The release
index and the backlog budget are how Clustarr avoids doing that.

## How a release is chosen

Every candidate is parsed, scored and judged against the item's
[quality profile](../01_library/02_quality-profiles.md): its quality must be allowed, its custom
formats are scored, and it must be an upgrade over the file the item already has. A
[delay profile](../01_library/02_quality-profiles.md#delay-profiles) may hold an acceptable
release back for a while in case a better one arrives.

A release that fails a check is *rejected*, with a reason. Some rejections are temporary (the
delay has not run out) and some are permanent (the quality is not allowed). The best approved
release is grabbed on a [download client](02_download-clients.md) of its protocol.

### Season packs

A season is searched as a season first. A pack covering it is preferred to its episodes one at a
time, and a season is satisfied by as many packs as it takes: a release that states its episodes
("Episodes 14-26") is a pack of those, and two such parts are both grabbed. Episodes a pack
turned out not to hold are searched again at once.

## Searching by hand

On an item's page in the web UI, **Search** lists every release found, ranked, with why each
rejected one was rejected, and lets you grab any of them. For a series it searches one season at
a time.

Behind it is a `Search` resource (short name `srch`), which you can also create yourself. It is
short-lived: it is deleted `spec.ttl` (default `1h`) after it finishes.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: Search
metadata:
  generateName: by-hand-
  namespace: clustarr-system
spec:
  query: "Big Buck Bunny 2008"
  kinds: [movie]
  limit: 50
```

```bash
kubectl -n clustarr-system create -f search.yaml
kubectl -n clustarr-system get searches -w
```

| Field | Meaning |
| --- | --- |
| `query` | A free-text search. Exactly one of `query` and `mediaRef` is set |
| `mediaRef` | Search for one library item, by its `kind` and `name`, using its provider ids |
| `season` | With a series, the season searched (`0` is the specials) |
| `kinds`, `categories` | Narrow the search to media kinds or Newznab category ids |
| `indexerRefs` | Ask only these indexers; empty means every indexer enabled for interactive search |
| `limit` | How many results are kept (default `100`) |
| `grabBest` | Grab the top approved result, as the automatic search would |
| `grab` | The GUIDs of the results to grab |
| `override` | Allow grabbing a result that was permanently rejected |

The results are in `status.results`, each with its `rank`, `quality`, `formatScore`,
`matchedFormats`, whether it was `approved` and its `rejections`. `status.indexerOutcomes` says
what each indexer answered, which is where to look when one indexer returned nothing.

## The backlog

A `BacklogSearch` (short name `bls`) searches a namespace's backlog again: the monitored items
with no file, and the ones whose file is below their profile's cutoff. None exists until you
create one; without it an item is searched live once and afterwards only against the release
index.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: BacklogSearch
metadata:
  name: backlog
  namespace: clustarr-system
spec:
  interval: 15m
  hourlyLimit: 20
  missing:
    perCycle: 5
    cooldown: 168h
  cutoffUnmet:
    perCycle: 1
    cooldown: 336h
```

Every `interval` it picks the items whose last live search is oldest and lets each make one.
The values above are the defaults.

| Field | Default | Meaning |
| --- | --- | --- |
| `enabled` | `true` | `false` pauses the cycles |
| `interval` | `15m` | The time between cycles |
| `hourlyLimit` | `20` | The most backlog searches started in any hour. Each asks every indexer once, so read it per indexer |
| `missing.perCycle` | `5` | Searches a cycle starts for items with no file; `0` turns the queue off |
| `missing.cooldown` | `168h` | How long after an item's last live search it may be searched again |
| `cutoffUnmet.perCycle` | `1` | The same, for items below their cutoff |
| `cutoffUnmet.cooldown` | `336h` | |
| `seasonSearch` | `true` | Search two or more due episodes of one season as one season query |
| `kinds` | every kind | Limit the backlog to these kinds |

One `BacklogSearch` runs per namespace. If there are several, the oldest runs and the others say
so in their `Ready` condition.

```bash
kubectl -n clustarr-system get backlogsearches
```

The columns show how many items are due in each queue, the searches started in the last hour and
when the last cycle ran.

> [!TIP]
> Size `hourlyLimit` from your strictest indexer's daily query limit, leaving room for the
> searches people start by hand.
