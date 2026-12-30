# Collections and hubs

With cluster-plex, a Plex collection is a resource, and so is the order of the rows on a
library's Home and Recommended tabs.

## Collections

A `PlexCollection` (short name `pcol`) is one collection in one library. It is exactly one of
four kinds, decided by which field is set, and cannot change kind afterwards.

| Field | Kind | Its members are |
| --- | --- | --- |
| `filter` | Smart | Whatever matches the filter, kept up to date by Plex |
| `members` | Normal | The movies or series you list |
| `tmdbCollection` | A TMDB collection | The films of that collection on TMDB that the library has |
| `recommended` | Recommended | Chosen for a person by the [recommender](05_recommendations.md) |

`library` names the Plex library by its title and `itemType` says what the collection holds
(`movie`, `show`, `season` or `episode`). Neither can be changed.

### Smart

```yaml
{{#include ../../../../../config/samples/catalog_v1alpha1_plexcollection_netflix.yaml}}
```

A rule is a `field`, an `operator` and a `value`. The field is Plex's own filter key for the
library (`title`, `genre`, `show.network`, `episode.audioLanguage`), and the operator is written
in words: `is`, `isNot`, `contains`, `doesNotContain`, `beginsWith`, `endsWith`, `greaterThan`,
`lessThan`, `before`, `after`, `isTrue`, `isFalse`. A rule with `match` and `rules` of its own is
a group. `sort` and `limit` order and cap a smart collection.

```yaml
spec:
  filter:
    match: all
    rules:
      - {field: genre, operator: is, value: Animation}
      - match: any
        rules:
          - {field: year, operator: greaterThan, value: "2015"}
          - {field: contentRating, operator: is, value: PG}
  sort:
    field: audienceRating
    descending: true
  limit: 50
```

> [!WARNING]
> Plex refuses a filter whose value it does not know, such as a genre or network no item in the
> library carries yet, and the whole collection is then not synced. The `Synced` condition says
> which rule.

### A TMDB collection

```yaml
{{#include ../../../../../config/samples/catalog_v1alpha1_plexcollection_the_up_collection.yaml}}
```

The title, summary and images are TMDB's unless you set your own. `status.missingMembers` counts
the collection's films Plex does not hold yet, and `status.missing` names the first of them.

### Normal

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexCollection
metadata:
  name: favourites
  namespace: clustarr-system
spec:
  library: Movies
  title: Favourites
  itemType: movie
  members:
    items:
      - {kind: Movie, name: <a movie's name>}
```

The web UI's **Collections** page builds these for you, with a picker for the members.
An [import list](../01_library/04_import-lists.md) can also keep a collection of what it adds.

### How it looks

| Field | Meaning |
| --- | --- |
| `title`, `sortTitle`, `summary` | The collection's texts. Absent, Plex's are kept |
| `poster.url`, `background.url` | Images cluster-plex uploads: an `https` address on a public host, or one under the web UI's `/art/` |
| `settings.mode` | How the collection and its items show in the library: `default`, `hideCollection`, `hideItems` or `showCollectionAndItems` |
| `settings.order` | A normal or TMDB collection's order: `releaseDate` or `alphabetical` |
| `visibility` | Where Plex promotes it: `libraryRecommended`, `home`, `friendsHome` |
| `labels` | Plex labels on the collection; a share can exclude a label |
| `contentRating` | The collection's own content rating, for people whose share is limited by rating |

```bash
kubectl -n clustarr-system get plexcollections
```

`Items` is how many the collection holds and `Synced` whether Plex has it as declared.

## Hub layouts

A hub is a row on a library's **Recommended** tab or on **Home**: "Recently Released", "Top
Rated", or one of your collections. A `PlexHubLayout` (short name `phub`) orders one library's
hubs and says where each shows.

```yaml
{{#include ../../../../../config/samples/catalog_v1alpha1_plexhublayout_movies.yaml}}
```

Each entry names one hub, in one of four ways:

| Field | Names |
| --- | --- |
| `identifier` | One of Plex's built-in hubs, such as `movie.recentlyreleased` or `tv.toprated` |
| `collection` | A `PlexCollection` in the same namespace |
| `collectionTitle` | A collection in Plex that no resource manages, by its title |
| `recommended: true` | The library's one row of [recommended](05_recommendations.md) collections, which shows each person their own |

and three places it may show: `libraryRecommended` (the library's Recommended tab), `home` (the
owner's Home) and `friendsHome` (the Home of the people the server is shared with).

The hubs you list come first, in your order. A hub you do not list keeps Plex's order after
them. `status.hubs` reports Plex's whole list, which is where to read a built-in hub's
identifier. A collection a layout lists takes its visibility from the layout, not from its own
`visibility`.

The web UI's **Hubs** page shows each library's layout and lets you drag the rows.
