# ADR-0027: The manager posts the library to cluster-plex; cluster-plex reads nothing of clustarr's

**Status:** Accepted, 2026-12-02 (owner: "I'm asking for a non-circular method of updating
an existing Plex media entry in metadata - mostly for scenarios like when video files
change, audio tracks, etc."; "determine a method for managing those items where clustarr
posts to cluster-plex *instead* of cluster-plex pulling clustarr CRDs"; of the method,
"This is the idea - begin design + implementation"). Amends ADR-0019's coupling rule with
one exception, and ADR-0024's "the tables are a contract with cluster-plex", which ends at
the cutover. **Built:** cluster-plex's routes and its `source: push` (its aea2aa6), and here the
client, the documents, the poster, `--plex-library-url` and the chart's
`manager.plexLibrary`. **Run together on a kind rig, 2026-12-02:** the client and the
document builder against a real cluster-plex and a stock PMS (a post, a transcode's new
tracks, a sync, ratings and a refresh, a scan, a delete; `TestALivePlexTakesTheLibrary`).
**Not done:** the poster inside a running manager against the library store, the cutover.
Nothing is deployed; the poster is off by default.

## Context

cluster-plex writes Plex's library rows itself (items, media files, video, audio and
subtitle tracks, sidecar subtitles, skip markers, labels, ratings) and gets every input by
reading clustarr: a watch of Movies and Series, and a reader of the library store's
MediaFile and Episode rows. clustarr installs cluster-plex, and cluster-plex reaches back
into clustarr's resources, its Postgres schema and its guid rules, which it carries a copy
of. Its four caches were about 130 MiB of its manager's live heap on talos.

Its projector, though, takes a self-contained input and keeps nothing: every row it writes
is stamped with the file's id and a version, and a row whose stamps are current is not
written again. Plex's own rows are the durable record. Only the reading of clustarr sits
in front of it.

## Decision

1. **clustarr posts; cluster-plex applies.** cluster-plex's manager serves, with a Plex
   token (its design `2026-12-02-pushed-library-design.md`):
   - `PUT /api/v1/library/files/{id}`: one file's document;
   - `DELETE /api/v1/library/files/{id}`;
   - `PUT /api/v1/library/items`: a movie's or show's two sortable ratings, and "what the
     provider answers changed", for any item;
   - `POST /api/v1/library/sync`: every file by id and version, answered with the ids to
     post; rows no file names are removed.

   Under `plex.clustarr.source: push` it starts no informer and opens no library store.

2. **A file's document is everything Plex's rows for it are written from**
   (`pkg/plexpush.File`): path, size, probe hash, `mediaInfo`, the markers' result and
   segments, the sidecars, and the chain of items it is on, one per Episode for a file
   holding several. `id` is the MediaFile's UID, so every row Plex has today is found by
   the stamp it already carries. `version` is the digest of the rest (`File.Stamp`): a
   status write that changes nothing Plex is told posts nothing.

3. **The guid rules are clustarr's alone** (`app/catalog/controller/plexlibrary`). A node's
   guid is what the provider in `cmd/ui` answers for it: `plex://` when the item records a
   well-formed Plex id nothing else records, the provider's own form otherwise, with the
   other form as what a row may still carry; an episode's own id only inside a season the
   Series records an unshared id for. cluster-plex's copies of these rules
   (`plexproject.Resolve`, `keys`, `EpisodePlexID`, `clustarrobj.WithoutSharedPlexIDs`) go
   with its watch.

4. **The poster hangs off the loop's passes** (owner, 2026-12-02: "Pushing to plex should
   likely be run after metadata for an item is updated (mediafile, episode, movie, series,
   season, etc). We should hook this into existing handlers for metadata updates").
   The remediation loop is where a MediaFile's, a Movie's, a Series' and an Episode's
   metadata is written, and it already tells whoever asks of each pass that ended well
   (`Reconciler.OnPassed`, the delivery book's). `internal/cli/manager` chains
   `plexlibrary.Poster.Passed` onto it; the loop's code is unchanged and is never held by
   Plex, since `Passed` only queues.
   - A worker reads the object and posts what differs from what it last posted: a
     MediaFile's document when its version moved; a file that is gone is deleted there by
     the id it was posted under.
   - A Movie's or a Series' ratings are posted when they move (Rotten Tomatoes'
     Tomatometer; IMDb's, else TMDB's, else Rotten Tomatoes' audience score, the rule
     cluster-plex held), and any item whose displayed metadata moved is posted with
     `refresh: true`, which replaces cluster-plex's own watch for refreshes. What every
     metadata refresh rewrites (when it was fetched, the votes, when the overlay was
     rendered) is not a displayed change.
   - An item whose chain moved (its Plex id, a season's, its title, its labels) has its
     files queued, and so have the other Movies and Series recording a Plex id it began
     or stopped recording: whether that id names one thing or several changed for them.
   - Its memory is the process's. A file seen for the first time since a start is posted
     (the receiver finds the row stamped with that version and writes nothing); an item
     seen for the first time is only remembered, so a start asks Plex for no refresh.
     The loop's pacer passes every key about once a day, which is also how a post lost
     with the process is made again. No feed is followed and no position is kept for it.
   - A sync runs when the receiver asks for one (someone asked Plex to scan a library)
     and when a file is found gone that this process never posted, at most once in ten
     minutes. It reads the library an item at a time through the indexes and keeps an id,
     a version and the keys for each file. A file whose item is gone is not listed, so
     its rows go.
   - Whether a Plex id is shared is asked of one field index over Movies, Series and
     Episodes (`plexlibrary.PlexIDIndex`), registered only when the poster is on.
   - A receiver that is down, refuses the token or takes no pushed library pauses every
     post (5 s doubling to 5 min): one request a step, whatever is queued.
   - It writes no Kubernetes object and no library row.

5. **This is the manager's one outbound call that is not Kubernetes or NATS**: one URL
   (`--plex-library-url`, off when empty), the Plex token from a Secret. No agent and no ui
   code links the client; the ui takes only the two provider identifiers, which now live
   in `pkg/plexpush`.

6. **The cutover is one release and rewrites nothing.** cluster-plex's `source` goes to
   `push` as the pusher goes on. The first sync finds every row at a version of
   cluster-plex's own making and asks for every file; each post finds the same probe hash,
   so the projector keeps the row's streams, asks Plex for no refresh and re-stamps. Held
   by cluster-plex's `TestADocumentConvertsToTheChainTheWatcherResolves`, which compares a
   posted document with the chain its watch resolves. `watch`, `CLUSTARR_LIBRARY_DSN`, the
   read-only role for it and cluster-plex's RBAC for `catalog.clustarr.io` movies and
   series go once `push` has run on talos.

## Alternatives considered

- **Post clustarr's objects as they are** and resolve in cluster-plex: the transport
  changes and the copy of the guid rules and the caches stay.
- **A store in cluster-plex of what it was told**: built for ratings on 2026-12-02 and
  removed the same day (owner: "We shouldn't need a new schema - all of the fields are
  available in the plex db + metadata"). Plex's rows already are that store.
- **An agent domain as the pusher.** It would keep ADR-0019's rule for the manager, at the
  cost of a pod and of a second reader of every MediaFile, Episode, Movie and Series; the
  manager already holds the Movie and Series informers and the library's client. Revisit
  if the push's work shows in the manager's profile.
- **A stage of the remediation loop.** The loop already passes every file, but a post is
  not a decision about the file, and a receiver that is down must not hold a pass.

## Consequences

- A transcode's new tracks reach Plex as one post about one file, not as a 15-second poll
  of clustarr's Postgres by cluster-plex.
- cluster-plex needs neither clustarr's CRDs for the library nor its database; the
  library store's tables stop being a contract with anything outside clustarr.
- Collections, hub layouts and Live TV still read clustarr's resources from cluster-plex;
  each turns round the same way, separately. cluster-plex's collections ask its watcher
  whether a Plex id is shared, which under `push` answers no.
- The pusher's correctness now decides what Plex shows: its guid rules are tested here
  (`document_test.go`) and against cluster-plex's resolution there.

## Revisit triggers

- A second Plex deployment: one URL is one receiver.
- The sync's cost at a library several times talos's (19,000 files).

## Amendment, 2026-12-03: the Plex users are reconciled through cluster-plex

The owner ruled that only clustarr manages CRDs, and that cluster-plex "should
attempt to look/appear faithful to a plex server, but enhances all of Plex's API
endpoints"; of two ways to reach plex.tv for the PlexUsers, the owner chose the
one through cluster-plex. So a second exception joins the library post: the
manager's PlexUser reconciler (`app/catalog/controller/plex/users`) reads the
server's identity and libraries from Plex's own API on the Plex Service, and
reads and writes plex.tv's sharing through cluster-plex's `/api/v1/plextv`
relay, which signs each call with the server's token. The library's data is
still posted and never read back; what is read is Plex's sharing, which no
clustarr object holds. Design: `docs/superpowers/specs/2026-12-02-plex-users-design.md`.

## Amendment, 2026-12-08: plex.tv is called directly

The owner ruled (2026-12-08) that the manager calls plex.tv itself with the
owner's Plex token, the plex-token Secret the Plex watchlist import lists and
the plex MetadataProvider already name, rather than through cluster-plex's
relay. The relay's write for a friend's features (`PUT
/api/v2/sharings/{user}`) is gone from plex.tv (404), so every PlexUser whose
settings differed read PlexUnavailable; a share is now read and written as
plex.tv's own web client does (`GET`/`POST /api/v2/shared_servers/{share}`).
The manager still reads the server's identity and libraries from Plex's own
API on the Plex Service; cluster-plex's `/api/v1/plextv` routes are unused by
clustarr. The library post is unchanged.
