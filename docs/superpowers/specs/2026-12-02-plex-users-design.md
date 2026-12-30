# Plex users, shares and invites: design

Date: 2026-12-02. Owner's ask: "Investigate wizarr
(https://github.com/wizarrrr/wizarr). Implement the basic functionality for
managing plex users in clustarr. The user management area should include
invites, statuses, libraries & features enabled for user, ratings available
for user for library."

**Superseded in part (owner, 2026-12-03).** "Only clustarr should manage CRDs.
Cluster Plex should attempt to look/appear faithful to a plex server." The
"Reconciling (cluster-plex)" section below no longer holds: cluster-plex gets
no controller, finalizer or status write for these kinds (its half, d28bf78,
was reverted in 24857e1). "Reconciling (the manager), as built 2026-12-03"
replaces it. The kinds, the data service's three services and the Users page
are live on talos since 2026-12-03 (rev 352).

## Add Managed User, as built 2026-12-30

The owner, 2026-12-30: "the user page does not have an option to add managed
users - only to manage existing ones. We should be able to add managed users
from this page".

A managed member is made on plex.tv and declared in one save. Nothing new is
declared for it: the PlexUser is the same `home: true` user Give Access
makes, so the reconciler's Home path (below) shares with it as with any
member. What is new is the one call that makes the member:

- **plex.tv** (`sharing.TV.CreateManaged`): `POST
  /api/v2/home/users/restricted`, parameters in the query string, empty
  body: `friendlyName`, and `restrictionProfile` (`little_kid`, `older_kid`,
  `teen`) only when one is chosen. Read from Plex Web 4.163.0's bundle; the
  answer's `id` is the member's. A 2xx with no id is still a member made.
- **The manager** (`Reconciler.CreateManaged`): reads the Home first and
  answers `sharing.ErrMemberExists` for a name it already has, in any case,
  with nothing sent (the call is not idempotent, and plex.tv's own answer to
  a second member of a name was not seen); a Home that cannot be read makes
  nothing. Then it asks for its pass out of turn, as SetAvatar does.
- **The data service**: `PlexSharingService.CreatePlexHomeMember` (name,
  restriction_profile) answers the member's id and title; `AlreadyExists`
  for a name the Home has. It writes no object.
- **The ui**: `POST /plex/users/managed` validates everything first, makes
  the member, then creates the PlexUser. A restriction profile with hand-set
  restrictions is refused: plex.tv derives a profiled member's filters and
  keeps no edit (`NotKept`, see the 2026-12-16 record).

Not built: deleting a Home member (Remove deletes the PlexUser and its
share; the member stays in the Home, under the owner's row with Give
Access), renaming one, changing its restriction profile, a PIN. Not proven
against plex.tv itself.

## A Home member with no share, as built 2026-12-29

The owner, 2026-12-29: "Determine why new managed user accounts have no
libraries in the Plex app", then "Why are those users not listed in
https://clustarr.k8s.appkins.io/plex/users?", then "Yes, build it".

- **What was found on talos.** Two members made in the owner's Plex Home on
  2026-12-28 held no share of the server: plex.tv's list of the server's
  shares had four, none theirs, so the Plex apps showed them no library.
  Plex Web makes a managed member in two requests, the account and then one
  share for each server ticked; with none ticked no share is made, and a
  Plex app's "add profile" has no library step at all.
- **Why clustarr did not see them.** `GET /api/users`, the pass's whole
  reading of people, names only those who hold a share of one of the owner's
  servers. A member with none is on the Home's own list alone (`GET
  /api/v2/home/users`), which nothing read: adoption skipped them, the
  PlexSharing counted them nowhere, and a hand-made PlexUser with `home`
  would have read "the Home has no member named ...".
- **The Home's members are read** (`sharing.TV.ListHome`, in `sharing.Load`):
  every member the users list leaves out is added to the pass's users as a
  Home member with no server. The owner is nobody's user. An account with
  no Home (a 4xx that is not 401, 408 or 429) has no members; plex.tv not
  answering fails the pass as any other read does.
- **Listed.** A member with no share of the server that no PlexUser declares
  is a row of PlexSharing's `status.unmanaged` with state `Unshared` (a new
  value of `PlexUserState`), and the Synced message counts them. The Users
  page shows the row under Other Plex users with the badge "No libraries"
  and **Give Access**, which opens the new-user editor on the member's name
  with `home` and the sharing's defaults (the member has no share to start
  from).
- **Given a share.** A PlexUser with `spec.home` that names such a member has
  the share made (`sharing.TV.CreateShare`): `POST /api/v2/shared_servers`
  with `machineIdentifier`, `invitedId`, `librarySectionIds` (`[]` for every
  library) and `settings`, the request Plex Web sends when it makes a
  managed member with a server ticked (its bundle, 4.163.0). A Home member
  accepts nothing, so the share is held at once; it is then read and judged
  as any share is. This replaces "a member Plex Web gave no share is left
  without one". Still never invited, and the share still never removed.
- **Once a generation** (`status.invitedGeneration`), as an invite: a share
  this generation's sync held and that is gone was taken away in Plex Web
  and reads `Removed`; one plex.tv refused reads `Refused`; neither is asked
  again until the spec changes. plex.tv not answering is asked again at the
  next pass.
- **Adopting gives nobody a library.** `spec.adopt` states shares as
  plex.tv holds them; under it alone, granting access stays a person's act
  (Give Access).
- **The switch that does: `PlexSharing.spec.shareHome`** (owner, 2026-12-29,
  asked whether new members should be shared with automatically: "Approve
  ... 2"). With it the pass declares a PlexUser (label `clustarr.io/origin:
  home`) for every member of the Home that holds no share and that no
  PlexUser declares: `home`, the member by the name the Home gives it, and
  the sharing's `defaults` as its share (`declareHome`, beside adopting).
  Declaring sends plex.tv nothing; the share is made by that PlexUser's own
  sync at the next pass, under the once-a-generation rule above. So a share
  taken away in Plex Web afterwards is not made again while its PlexUser
  stands (it reads `Removed`, and the member is claimed); deleting that
  PlexUser has the member declared, and shared with, again, which is how a
  member is kept without libraries under the switch: leave its PlexUser. A
  member whose name is not its alone in the Home, or that a PlexUser of
  another kind already names, is left and named in the `Synced` message
  ("given no share: ..."). Of several PlexSharings that set it the first by
  name gives the defaults. Not on the Users page, as `adopt` is not: the
  page's save names `defaults` alone and leaves both. **Not seen live:** a
  member under a restriction profile given a share this way; plex.tv, not
  Plex Web, writes a profile's ratings (the web bundle holds no such list),
  and keeps no other filter on such a share, so that PlexUser is expected
  to read `NotKept` as an adopted one does.
- **Against plex.tv itself (2026-12-29).** The two members were given their
  shares by `sharing.TV.CreateShare` run by hand on the owner's word
  ("Approve ... 3"), every library and downloads: plex.tv answered each
  with the share (ids 44595156 and 44595160, `allLibraries`, four
  sections), and `/api/users` listed both from then on. The request is the
  one the manager sends.
- **Tests:** the fake leaves a Home member with no share out of `/api/users`
  and lists it in `/api/v2/home/users`, as plex.tv does, and makes a share on
  the v2 create. Unit tests over it (each falsified by taking the Home read
  out), the client's wire shapes from talos's answers, an envtest of the
  whole pass on the generated CRDs, the ui test over the data service, and
  the kind scenario `test/e2e/plexhome_test.go`. For `shareHome`: unit tests
  of the declaring, an envtest of the passes from nothing to a share and
  through a share taken away and a PlexUser deleted (falsified by taking the
  declaring out of the pass), the data service's field guard, and a second
  kind scenario in the same file.

## Reconciling (the manager), as built 2026-12-08

The owner (2026-12-08) chose the other way to plex.tv: "Direct, shared
plex-token". The manager calls plex.tv itself with the owner's token in the
plex-token Secret, the one the Plex watchlist import lists and the plex
MetadataProvider name; the relay below is no longer used by clustarr.

- **Why:** plex.tv answers `PUT /api/v2/sharings/{user}` (the relay's write
  for a friend's features and filters) with 404, so every PlexUser whose
  settings differed from the share read `PlexUnavailable`, its status frozen
  at the last success.
- **plex.tv** (`pkg/plex/sharing.TV`, `--plex-tv-url`, default
  `https://plex.tv`, with an `X-Plex-Client-Identifier`): the friends, the
  pending invites, the server's sections, an invite and a removal stay on
  plex.tv's v1 paths; a share is read with `GET
  /api/v2/shared_servers/{share}` and written with one `POST` to the same path
  (`allLibraries`, `librarySectionIds`, `settings`), as plex.tv's web client
  does. The write starts from the settings it read, so a setting clustarr
  does not hold (subtitle admin, the retired channels flag) is kept.
  **Every library is an empty `librarySectionIds`, and `allLibraries` is
  not sent (2026-12-16).** plex.tv keeps a share as all libraries when no
  section is named and as a list otherwise; every section id beside
  `"allLibraries": true` was kept as a list (talos: a share that read all
  libraries read the four listed after its first update). The web client
  posts `settings` and `librarySectionIds` alone, `[]` for "All Libraries".
- **Live TV** is plex.tv's `allowTuners`. plex.tv keeps it for members of the
  owner's Plex Home alone; for anyone else it stays off.
- **A write plex.tv does not keep:** the share is re-read after a write; if
  it still differs, `Synced` is False with reason `NotKept`, naming what
  differs, and the write is not sent again until the spec (a new generation)
  or the share changes.
- **A failed call** keeps the share as last read (`state`, `libraries`,
  `observed`, `observedGeneration`) with the condition's reason and message;
  `lastSeenAt` is the friend list's, read before the write.
- **Wiring:** `--plex-server-url` and `--plex-token-secret`; chart
  `manager.plexUsers.serverURL` (or the subchart) and `tvURL`.
- **Tests:** the fake (`pkg/plex/sharing/sharingtest`) answers as plex.tv
  does: the sharings `PUT` 404s, no other `PUT` is accepted, a non-Home
  friend's tuners are clamped; one write for all differences, one ask per
  generation for a setting plex.tv refuses, the unheld settings kept, a failed
  write keeping the share (each falsified).

## Reconciling (the manager), as built 2026-12-03

**Superseded for plex.tv by "as built 2026-12-08" above.**

Of the two ways to reach plex.tv the owner chose "1": through cluster-plex,
with the token it holds, rather than from the manager directly.

- **cluster-plex** (6664b5b, `cmd/manager/plextv.go`) relays ten of plex.tv's
  own sharing paths under `/api/v1/plextv` on its API port, answered as
  plex.tv answers them: the friends, the pending invites and their cancel, the
  server's sections, a share's invite, sections and removal, a friend's
  features and filters, the owner's account. It takes a caller whose
  `X-Plex-Token` is the server's `PlexOnlineToken`, on every hop; `{machine}`
  must be the server's. Its plex.tv lease holder asks plex.tv; another pod
  forwards; `block-plex-tv` refuses. It reconciles nothing.
- **The manager** (`app/catalog/controller/plex/users`, the Plex half in
  `pkg/plex/sharing`) runs one pass per namespace -- on a PlexUser's or
  PlexSharing's create, spec change or deletion, and every 5 minutes (1 after
  Plex did not answer) -- with the steps of "Reconciling (cluster-plex)"
  below unchanged: one read of Plex (`/`, `/library/sections` and each
  section's `/contentRating` and `/label`, on the Plex Service) and of
  plex.tv (through the relay), then each PlexUser judged against it, then
  each PlexSharing's status. Status under the `catalog` field manager through
  `pkg/k8s.PatchStatus`; the finalizer is `catalog.clustarr.io/plexuser`.
- **Wiring:** `--plex-api-url` (cluster-plex's API), `--plex-server-url` (the
  Plex Service) and `--plex-token-secret`, the Secret the library push reads
  too; chart `manager.plexUsers` (on wherever the subchart runs).
- **Tests:** the state machine against a fake cluster-plex
  (`pkg/plex/sharing/sharingtest`; one invite per generation and the
  unmanaged list falsified), an envtest of the pass's finalizer, status
  applies and held delete, and cluster-plex's relay tests. Not yet run against
  plex.tv itself.

## What wizarr does (read 2026-12-02, commit 87ca94a, MIT)

Wizarr is a Flask app over plexapi 4.18.3 plus a few raw plex.tv v2 calls
(`app/services/media/plex.py`, `plex_custom.py`, `plex_restrictions.py`):

- **An invitation** is a row: a code (the link `/j/<code>`), an expiry, a
  used flag or unlimited reuse, a `duration` that becomes the joined user's
  expiry, the libraries to share, and the share's settings: `allow_downloads`
  (Plex `allowSync`), `allow_live_tv` (`allowChannels`), `allow_mobile_uploads`
  (`allowCameraUpload`), `plex_home`, and per library type a filter
  (`plex_filter_movies`, `_television`, `_music`).
- **A filter** is Plex's: per library type, `label`, `label!`,
  `contentRating`, `contentRating!`, each a list (`contentRating=G%2CPG|label!=private`
  on the wire). Music takes labels only. Plex has no "maximum rating": an admin
  lists the ratings to allow or to hide. Filters are per library *type* and
  per user, not per library.
- **Joining**: the invitee signs in with Plex (OAuth PIN), wizarr shares the
  server with that account (`inviteFriend`), then accepts the share with the
  invitee's own token (`clients.plex.tv/api/v2/shared_servers/{id}/accept`).
- **Users** are synced from `plex.tv/api/users`; each user's libraries come
  from the share. Statuses are the invite's (used, expired) and the user's
  expiry; wizarr removes an expired user (`removeFriend`).
- **Updates** go through `plex.tv/api/v2/sharings/{userId}` (settings and
  filters) and the shared server's sections.

## What clustarr builds

Three kinds in `catalog.clustarr.io/v1alpha1`, beside PlexCollection and
PlexHubLayout, with the same split: **the spec is the UI's, kubectl's or
Terraform's; cluster-plex reconciles it into plex.tv and Plex and is the only
writer of status and of the finalizer** (field manager `cluster-plex`). The
manager reads no Plex data (ADR-0027's rule) and the UI holds no Plex token.

### PlexShare (a type, not a kind)

What a person sees of the server:

| Field | Plex |
| --- | --- |
| `libraries []string` | the library sections shared, by title; empty shares every library |
| `allowDownloads` | `allowSync` |
| `allowLiveTV` | `allowChannels` (what wizarr sends for Live TV) |
| `allowCameraUpload` | `allowCameraUpload` |
| `restrictions.movies`, `.television` | `filterMovies`, `filterTelevision`: `allowRatings` (`contentRating`), `excludeRatings` (`contentRating!`), `allowLabels` (`label`), `excludeLabels` (`label!`) |
| `restrictions.music` | `filterMusic`: labels only (a CEL rule refuses ratings) |

A value holds no `,`, `|` or `=` (Plex's separators). On the wire a filter
is each key as `key=v1%2Cv2`, joined by `|`, each value form-encoded, as
Plex's own clients write it (a Plex Home restriction profile holds
`UK%3A+Uc`, `fr%2FTous+publics`, `0%2B`; read on talos, 2026-12-16):
`sharing.ParseFilter` and `Filter.Encode` read and write that, and an
update sends back the part of a filter it does not change as plex.tv wrote
it (`Filter.EncodeOver`).

### PlexUser

One person's share of the server.

- `spec.account`: the plex.tv username or email. Immutable.
- `spec.share`: a PlexShare.
- `spec.expires`: past it, cluster-plex removes the share and the user reads
  `Expired`. Absent: no end.
- `spec.invite`: the PlexInvite redeemed, if any: an invite's uses are the
  PlexUsers that name it. Immutable.

`status` (cluster-plex's): `state`, the account as plex.tv knows it (`id`,
`username`, `title`, `email`, `thumb`, `home`), `invitedAt`,
`invitedGeneration`, `lastSeenAt` (the share's), `libraries` (what the share
holds, each with the content ratings this user can see in it: the library's
ratings that pass the user's filter for its type), `observed` (the share as
Plex holds it after the last sync), `lastSyncedAt`, `observedGeneration` and a
`Synced` condition.

States:

| State | Means |
| --- | --- |
| `Invited` | the invite is sent and not yet accepted |
| `Active` | the share is accepted and holds the spec |
| `Expired` | `spec.expires` passed; the share is removed |
| `Declined` | an invite this generation sent is gone without a share (declined, or cancelled in Plex Web); no new invite until the spec changes |
| `Removed` | an accepted share is gone (the user left, or it was removed in Plex Web); no new invite until the spec changes |
| `Failed` | plex.tv refused (the condition's message says why) |

**At most one invite per generation** (`status.invitedGeneration`): a
declined invite is not resent every pass. Any spec edit is a new generation
and sends a new one.

### PlexInvite

An invitation link, as wizarr's.

- `spec.code`: the last part of the link `/join/<code>`, 8-64 letters and
  digits. Immutable. The UI generates 16 random ones.
- `spec.share`: what a person who joins gets.
- `spec.expires`: the link stops working. Absent: never.
- `spec.maxUses`: how many people may join; 0 or absent is unlimited.
- `spec.accessDuration`: each joined user's `spec.expires` is the join time
  plus this. Absent: no end.

No status and no controller: its uses are the PlexUsers that name it, and
its state (`Active`, `Expired`, `Used up`) is the spec read against that count
and the clock. The UI computes both.

### PlexSharing

The server's side of sharing: one per namespace, usually named `plex`. The UI
creates it from the Users page's empty state ("Set up"); kubectl or Terraform
may declare it.

- `spec.defaults`: the PlexShare a new user or invite starts with in the UI.
- `spec.adopt` (2026-12-16; the recommender service design, §19.3): the
  manager creates a PlexUser, labelled `clustarr.io/origin: adopted`, for
  every accepted share that none declares, stating the share as plex.tv
  holds it, so that every person on the server is managed without one
  being written for them. A share a PlexUser cannot state whole is left
  and named in the `Synced` message.
- `spec.shareHome` (2026-12-29; "A Home member with no share" above): the
  manager creates a PlexUser, labelled `clustarr.io/origin: home`, for
  every member of the owner's Plex Home that holds no share and that none
  declares, with `home` and `defaults`, and so gives it a share.
- `status` (cluster-plex's): `server` (`name`, `machineIdentifier`), `owner`
  (the plex.tv account's username), `libraries` (each section's `key`,
  plex.tv `id`, `title`, `type`, the content ratings and labels its items
  carry), `unmanaged` (the server's shares and pending invites that no
  PlexUser declares, each with its observed share, so the UI can offer to
  manage one without changing it), `lastSyncedAt`, `observedGeneration`, a
  `Synced` condition.

## Reconciling (cluster-plex)

On the lease holder (the one pod that talks to plex.tv), behind the same
switch as the collections (`plex.clustarr.enabled`), every 5 minutes and on
any PlexUser or PlexSharing change. The token is the server's plex.tv account
token cluster-plex already holds (clustarr's `plex-token` Secret); the server
is PMS's `machineIdentifier`.

One pass:

1. **Catalog**: PMS `GET /library/sections`; per movie and show section
   `GET /library/sections/{key}/contentRating` and `/label`; per music
   section `/label`. plex.tv `GET https://plex.tv/api/servers/{machineId}`
   (XML `<Server><Section id key title type/>`) maps each section's key to the
   plex.tv id the share calls take.
2. **plex.tv state**: `GET https://plex.tv/api/users` (XML `<User id title
   username email thumb home restricted allowSync allowCameraUpload
   allowChannels filterMovies filterMusic filterTelevision><Server id
   machineIdentifier lastSeenAt numLibraries allLibraries pending/></User>`),
   `GET https://plex.tv/api/invites/requested` (XML `<Invite id email username
   thumb friend home server createdAt>`), and for each share of this server
   `GET https://plex.tv/api/servers/{machineId}/shared_servers/{serverShareId}`
   (XML `<SharedServer><Section id key title type shared/>`).
3. **Each PlexUser**, matched to a plex.tv user or pending invite by username
   or email, case folded:
   - deleting: remove the share (`DELETE
     https://plex.tv/api/servers/{machineId}/shared_servers/{serverShareId}`)
     or cancel the pending invite (`DELETE
     https://plex.tv/api/invites/requested/{id}?friend=&server=&home=`), then
     drop the finalizer `clusterplex.io/plex-user`;
   - expired: remove the share or cancel the invite; `Expired`;
   - an accepted share: if the sections differ, `PUT
     .../shared_servers/{serverShareId}` with `{"server_id": machineId,
     "shared_server": {"library_section_ids": [...]}}`; if the settings or
     filters differ, `PUT https://plex.tv/api/v2/sharings/{userId}?allowSync=0|1&allowCameraUpload=…&allowChannels=…&filterMovies=…&filterTelevision=…&filterMusic=…`;
     `Active`;
   - a pending invite: `Invited` (a pending invite is not edited; the
     accepted share is brought to the spec);
   - none, and no invite sent this generation: `POST
     https://plex.tv/api/servers/{machineId}/shared_servers` with
     `{"server_id": machineId, "shared_server": {"library_section_ids": [...],
     "invited_email": account}, "sharing_settings": {"allowSync": "0|1",
     "allowCameraUpload": …, "allowChannels": …, "filterMovies": …,
     "filterTelevision": …, "filterMusic": …}}` (for a known friend without
     this server's share, `invited_id` in place of `invited_email`); record
     `invitedAt` and `invitedGeneration`; `Invited`;
   - none, an invite sent this generation: `Declined` (never shared) or
     `Removed` (it was `Active`).
4. **Status** of every PlexUser and PlexSharing, by server-side apply under
   `cluster-plex`.

A filter is encoded as plexapi's `_filterDictToStr`: `key=v1%2Cv2` joined by
`|`, keys `contentRating`, `contentRating!`, `label`, `label!`.

## The UI

A **Users** entry in the sidebar (`/users`), one page:

- the server's name and Synced state from PlexSharing, or an empty state
  with **Set up** while there is none;
- **Users**: each PlexUser with its state badge, the account, the libraries,
  the features (Downloads, Live TV, Camera upload), the rating restrictions
  per type, the expiry and the last seen time; a row's **Edit** and
  **Remove**; expanding a row lists each shared library with the ratings
  the user can see in it;
- **Invites**: each PlexInvite's link (copy), what it shares, uses of max,
  expiry, state; **Delete**;
- **Other Plex users**: PlexSharing's `unmanaged`, each with **Manage**,
  which creates a PlexUser from the share it already has;
- dialogs: **Invite user** (an account and a share), **New invite link**
  (a share, expiry, max uses, access duration), **Edit user**. The share
  editor lists the catalog's libraries with their types, the three features,
  and per library type a rating rule (none, only these, hide these) over the
  ratings that type's libraries carry, showing under each library the
  ratings the rule leaves.

**The join page** `/join/{code}` is the one page meant for people outside:
the invite's server and libraries, and a field for a Plex username or email.
Joining checks the code, the expiry and the uses, then creates the PlexUser
(`spec.invite` naming the invite, the invite's share, `expires` from
`accessDuration`) and says to accept the invitation in Plex. The ui serves it
under its anonymous mode like every page; to reach it from outside, the
ingress exposes `/join/` alone without authentication (as `/art` is for
Plex).

The ui reads and writes the three kinds through the manager's data service
(ADR-0028; owner, 2026-12-02: the ui holds no Kubernetes type or client):
`PlexUserService`, `PlexInviteService` and `PlexSharingService` in
`proto/clustarr/v1/plex.proto`, every field mapped by name
(`pkg/data/mapping`), an update held to the generation the editor read. The
manager's role carries the writes; the ui's grants nothing for them. Every
write is a call in `ui/actions`, never of status. **As built (2026-12-02):**
first built on the ui's own client and an invite label; moved onto the data
service before main took the data-service branch, the label dropped (only
the ui read it, and it always equalled `spec.invite`), an invite's name
`invite-` and five random characters chosen by the ui (the service creates
by name).

## Left for later

- Plex sign-in on the join page (the PIN flow) and accepting the share with
  the invitee's token, which proves the account is the invitee's and skips the
  email. It puts a person's Plex token in the ui for a moment.
- Per-user session limits, notifications, wizarr's onboarding wizard.
  (Members of the owner's Plex Home are managed since 2026-12-16 by a
  PlexUser with `spec.home`: never invited, their share never removed;
  the 2026-12-16 recommender service design, §18.)
- Resending an invite without a spec edit.
