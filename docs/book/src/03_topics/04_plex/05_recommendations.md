# Recommendations

The optional recommender keeps, for each person, a Plex collection of titles from your library
that a language model chose for them from what they have watched and rated. It can also name
titles the library lacks and add them.

The model is yours: any server that speaks the OpenAI chat API, such as a llama.cpp server on
your own hardware. Watch history never leaves the cluster unless the server you name is outside
it.

## Turning it on

It needs [cluster-plex](02_server-and-libraries.md), with the library posted to it, because
what people watched is read from there.

```yaml
agents:
  recommend:
    enabled: true
    every: 6h                   # how often each person's history is read again
    llm:
      url: http://llama.ai.svc.cluster.local:8080   # the server's root, without /v1
      model: my-model
      context: 32768            # the context the server gives the model, in tokens
manager:
  plexLibrary:
    enabled: true
  plexUsers:
    enabled: true
```

## A recommended collection

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexCollection
metadata:
  name: recommended-movies
  namespace: clustarr-system
spec:
  library: Movies
  title: Recommended for {name}
  itemType: movie
  recommended:
    everyone: true
    limit: 20
```

| Field | Default | Meaning |
| --- | --- | --- |
| `users` | the owner | The plex.tv usernames whose history it is chosen from, merged |
| `everyone` | `false` | Keep a collection like this one for the owner and for each person a `PlexUser` declares, each from that person's own history |
| `limit` | `20` | The most titles it holds, best first |
| `rows` | `1` | More than one adds "Up next" and "Because you liked ..." rows beside the top picks, for one person |
| `prompt` | | Steers the choice: "lighter things for a weeknight" |
| `model`, `url` | the agent's | Ask a different model or server for this collection |

With `everyone`, `{name}` in the title, sort title and summary becomes each person's name, and
each person's collection is seen by them alone; the owner sees every one.

> [!NOTE]
> Keep `{name}` in the title. Plex merges two ordinary collections of one title in a library
> into one list of members, so two people's collections cannot share a title.

### One row for everyone

In a [hub layout](03_collections-and-hubs.md#hub-layouts), a single entry stands for every
recommended collection of the library, and each person sees their own in that place:

```yaml
spec:
  hubs:
    - recommended: true
      libraryRecommended: true
      home: true
      friendsHome: true
```

### People with a ratings limit

A person whose share lists the content ratings they may play is shown only collections that
carry a content rating themselves, and Plex gives a collection none. A recommended collection is
given one that fits its members, so a limited account still sees its own. For any other
collection, set `contentRating` yourself.

## Adding what the library lacks

Two [import list](../01_library/04_import-lists.md) sources use the same machinery.

**`recommended`** adds the titles the recommender scored highly for one person and the library
does not have:

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: ImportList
metadata:
  name: wanted-for-sam
  namespace: clustarr-system
spec:
  kinds: [movie]
  recommended:
    user: sam
    minScore: 85                # tenths of a point: 8.5 out of 10
  defaults:
    rootFolderRef: movies
    qualityProfileRef: hd-bluray-web
```

**`llm`** asks the model a question of your own:

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: ImportList
metadata:
  name: family-night
  namespace: clustarr-system
spec:
  kinds: [movie]
  llm:
    prompt: what we should watch on a family night
    limit: 10
  defaults:
    rootFolderRef: movies
    qualityProfileRef: hd-bluray-web
```

| Field | Default | Meaning |
| --- | --- | --- |
| `prompt` | | What the list is for, in a sentence or a few |
| `limit` | `10` | How many titles of each kind the list adds |
| `users` | the owner | Whose watch history the model is shown |
| `freeform` | `false` | Let the model name titles of its own, instead of choosing among those the history recommends |
| `ignoreHistory` | `false` | Show a freeform model the prompt alone |
| `model`, `url` | the agent's | Ask a different model or server |

Both lists add items as any import list does: into the root folder and with the quality profile
the list names.
