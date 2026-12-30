# Server and libraries

With cluster-plex, the Plex server itself is part of the release: it runs in the cluster,
reads the library from the same volume Clustarr imports to, and is configured by resources.

## Installing Plex with the chart

```yaml
cluster-plex:
  enabled: true
```

The defaults wire it to the release: the web UI is its metadata provider for movies and TV,
the two libraries are created on it, the media volume is mounted read-only at `/media`
(Clustarr's `/data/media`), and its database is a CloudNativePG cluster named
`<release>-plex-db`, kept on uninstall. CloudNativePG must be ready first, as for
[the library store](../07_operations/02_library-store.md).

Every key of cluster-plex's own chart goes under `cluster-plex:`. Two are worth setting early:

```yaml
cluster-plex:
  plex:
    machineIdentifier: <an identifier>   # pin it to keep an identity clients already know
  storage:
    media:
      existingClaim: my-media            # when storage.data uses a claim of your own
```

### Claiming the server

Put a claim code from <https://plex.tv/claim> in a Secret, by default `<release>-plex-claim`
under the key `claim`. Plex exchanges it for the server's token at its next start.

```bash
kubectl -n clustarr-system create secret generic clustarr-plex-claim \
  --from-literal=claim=claim-xxxxxxxxxxxxxxxxxxxx
```

cluster-plex then keeps the server's plex.tv account in the Secret `plex-token` (keys `token`,
`username`, `email`). That Secret is what Clustarr's Plex watchlist
[import lists](../01_library/04_import-lists.md), its `plex`
[metadata provider](../01_library/03_metadata-providers.md) and
[user management](04_users-and-sharing.md) read.

### How the library reaches Plex

Plex does not scan for Clustarr's files. The manager posts each file to cluster-plex as the
file's work finishes: its path, its video, audio and subtitle tracks, its markers, the subtitle
files beside it and the items it belongs to. cluster-plex writes Plex's rows from that, so Plex
shows a new file, with its markers, without scanning for it.

```yaml
manager:
  plexLibrary:
    enabled: true
cluster-plex:
  plex:
    clustarr:
      source: push
```

The two are turned on together; the chart refuses one without the other.

## The server's settings

A `PlexServer` (short name `pserver`) declares settings of the server.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexServer
metadata:
  name: plex
  namespace: clustarr-system
spec:
  friendlyName: Home
  lanNetworks: ["10.0.0.0/8"]
  maintenanceWindow:
    startHour: 2
    endHour: 5
  paused: true                  # a dry run: report what would change, change nothing
```

| Field | Meaning |
| --- | --- |
| `friendlyName` | The server's name in every Plex app |
| `lanNetworks` | The networks Plex treats as local, each a CIDR |
| `maintenanceWindow` | The hours between which Plex runs its scheduled tasks |
| `debugLogging` | Write Plex's debug log lines |
| `paused` | Send the declaration as a dry run |

Start with `paused: true`. cluster-plex answers with what it would change, in `status.plan`, and
with anything it found on the server that no resource declares, in `status.undeclared`. When the
plan reads right, remove `paused`.

## Libraries

A `PlexLibrary` (short name `plib`) is one library section.

```yaml
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexLibrary
metadata:
  name: movies
  namespace: clustarr-system
spec:
  title: Movies
  type: Movie
  agent: Clustarr
  rootFolderRefs: [movies]
---
apiVersion: catalog.clustarr.io/v1alpha1
kind: PlexLibrary
metadata:
  name: music
  namespace: clustarr-system
spec:
  title: Music
  type: Music
  agent: PlexMusicNFO
  mode: Native                  # Plex scans this one itself
  rootFolderRefs: [music]
```

| Field | Default | Meaning |
| --- | --- | --- |
| `title` | | The library's name in Plex. A section already of this title is adopted, never made twice |
| `formerTitles` | | Names the section used to have; a section found under one is renamed |
| `type` | | `Movie`, `Show` or `Music` |
| `agent` | | `Clustarr`, or one of Plex's own: `PlexMovie`, `PlexTVSeries`, `PlexMusic`, `PlexMusicNFO` |
| `mode` | `Projected` | `Projected`: Clustarr's files are written into Plex as described above. `Native`: Plex scans the folders itself |
| `rootFolderRefs` | | The root folders the library shows; their paths are mapped to Plex's mounts |
| `language` | `en-US` | The library's metadata language |
| `switchAgent` | `false` | Move a section found on another agent onto `agent` and refresh it. Off, the difference is reported |
| `settings.seasonTitles` | on | Show a season's own title, for a show library |

A `Projected` library is a movie or show library on the `Clustarr` agent. A `Native` library is
on one of Plex's agents, which is how music and audiobooks are served.

```bash
kubectl -n clustarr-system get plexlibraries
```

`Section` is the library's key in Plex, and `Applied` says whether the declaration is in place
or has drifted.
