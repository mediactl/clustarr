# ADR-0027: The manager tells Plex what no metadata agent can set, through an API cluster-plex owns

**Status:** Accepted, 2026-12-02 (owner: "I would like to replace all CRD references in
cluster-plex as it feels circular", then "clustarr pushes to an API cluster-plex owns.
cluster-plex would stand alone as 'Plex on Kubernetes' and know nothing of clustarr. Cost:
clustarr's manager gets a new outbound client with retries and full re-syncs, and
cluster-plex must keep durable state of everything it was told", then "Design and
implement the best strategy to push non metadata agent data to our Plex items on
refresh"). Amends ADR-0019's coupling rule with one exception. Built on main the same day
in both repositories; not deployed, and not proven on kind.

## Context

Plex keeps some of an item's data where no metadata agent reaches it. The provider in
`cmd/ui` answers an item's ratings as badges, and PMS still leaves the two columns it
sorts by (`metadata_items.rating`, `audience_rating`) NULL and **sets both back to NULL at
every metadata refresh of the item** (stock PMS 1.43.5.11079, 2026-11-27). They are the
only ratings behind a library's rating sorts, a smart collection's and Plex's own Top
Rated hub.

Since 2026-11-27 cluster-plex wrote them itself: it watched clustarr's Movie and Series
resources, picked two ratings by a rule about clustarr's rating sources, and ran one
`UPDATE` a section every 10 minutes. So a refreshed item had no rating for up to 10
minutes, and cluster-plex read clustarr's custom resources and carried clustarr's policy:
the circle the owner wants cut. It reads Movies, Series, Episodes, MediaFiles,
PlexCollections, PlexHubLayouts and IPTVProviders today; this decision is the first of
them to turn round.

A provider callback cannot do it. PMS asks the provider *before* it writes the item and
erases the ratings at the end, so anything written while answering is erased by the
refresh that asked.

## Decision

1. **cluster-plex owns an items route and keeps what it is told.** `PUT /api/v1/items` on
   its manager port takes item documents and stores them in its own schema of Plex's
   database. It writes them onto Plex's rows when told, **when Plex's notification stream
   reports the item's refresh finished**, and in its 10-minute pass as the backstop. The
   contract is its design `2026-12-02-pushed-item-extras-design.md`; it names no pusher.

2. **An item document is the provider's metadata document, cut down and extended.**
   `ratingKey` (the item's UID, as the provider answers), `type`, the `guids` a Plex row
   may carry (`plex://` once the item has a Plex id, and the provider's own form), and
   the fields PMS takes from no provider: today `rating` and `audienceRating`. Every such
   field is told on its own: absent is not told, null is none. A later kind of extra is
   one more optional field, never a resource cluster-plex reads.

3. **The manager is the pusher** (`app/catalog/controller/plexitems`, client
   `pkg/plexitems`). A Movie's or Series' document is told when its digest moves; a
   deleted item is forgotten; everything is told with `replace=true` at a start and
   whenever an answer's `previous` revision is not the one last answered (the receiver's
   store was restored, or another pusher writes the source). A full sync that fails is
   waited out on a backoff (5 s doubling to 5 min) shared by every item, so a receiver
   that is down costs one request a step. The pusher keeps no state of its own beyond the
   process: the receiver's store and its revision are the durable half.

4. **Which rating is which is clustarr's rule, in clustarr.** The critics' rating is
   Rotten Tomatoes' Tomatometer; the audience's is IMDb's, else TMDB's, else Rotten
   Tomatoes' audience score (`plexitems.sortable`, moved from cluster-plex's
   `clustarrobj.ratingsOf`). Both are always told, none included, so a rating clustarr no
   longer has is taken off Plex's row.

5. **This is the manager's one outbound call that is not Kubernetes or NATS.** ADR-0019
   says the manager couples through Kubernetes watches. The exception is narrow: a
   leader-only controller that reads Movies and Series from the manager's cache, writes
   no Kubernetes object, and speaks to one configured URL (`--plex-items-url`, off when
   empty) with the Plex token from `--plex-token-secret`. No agent links
   `pkg/plexitems`, and the ui does not push.

6. **The push is the change's work.** No ticker: the controllers wake on a Movie's or
   Series' event, an unchanged document costs one hash, and a start costs one request
   that the receiver answers by writing only what differs (ADR-0025).

## Alternatives considered

- **cluster-plex asks clustarr at refresh time.** No durable state, but Plex's ratings
  would depend on clustarr answering at that moment, cluster-plex would have to know
  where clustarr is, and the dependency would still point the way being removed.
- **Push from the provider's handler in `cmd/ui`.** It races the refresh it is part of,
  and the ui would gain a write path it must not have.
- **A route the manager calls to refresh an item, carrying the payload** (the owner's
  question, 2026-12-02). Not as the only carrier: PMS also refreshes items nobody asked it
  to, each erases the ratings, and a rating that drifts daily must not cost a refresh. What
  is right in it is adopted or next: the document is the metadata document extended, each
  payload is told on its own, and the pusher should own *when the agent's answer changed*
  -- an opaque `version` in the document that cluster-plex refreshes on, replacing its
  watch of clustarr's resources for refreshes. That is the next slice.
- **An agent domain as the pusher.** Agents couple through NATS only and read Kubernetes
  read-only, which fits; but the push needs the Plex token Secret and one writer's view of
  every Movie and Series, and a tenth domain for a few requests an hour is a pod for
  nothing. Revisit if the push grows to files.

## Consequences

- An item Plex refreshed has its ratings back about 10 seconds after the refresh ends,
  not up to 10 minutes; Plex keeps them while clustarr is down.
- cluster-plex reads no rating from clustarr and holds no rule about rating sources. It
  still reads the other six kinds: each is a slice of its own (labels with the library
  push, since a label is part of each file's stamped item key).
- Both halves deploy together, cold: a cluster-plex with the route no longer runs the old
  pass, so until this manager's first full sync an item's ratings are what Plex holds, and
  a manager telling an older cluster-plex is answered 404 and retries every 5 minutes.
- `clustarr_plex_item_pushes_total{scope,outcome}` shows the push; cluster-plex's
  `clusterplex_item_extras_applied_total{trigger}` shows what put a row right, and a
  `pass` count that stays above zero means refresh reports are being missed.

## Revisit triggers

- The library push (files, markers, labels): its volume and its need for the library
  store's feed may make the pusher an agent domain or a binary of its own.
- A second Plex deployment: `--plex-items-url` is one receiver.
