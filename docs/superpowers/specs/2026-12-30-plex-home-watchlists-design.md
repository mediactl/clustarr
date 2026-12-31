# Plex Home watchlists: a managed member's watchlist as an import list

2026-12-30. Owner: "Investigate, design and implement a method to properly
retrieve managed plex user watchlists for importing in clustarr".

## 1. Why

A managed member of the owner's Plex Home (a profile with no sign-in of its
own) can now find a title the library lacks and add it to their Watchlist:
cluster-plex adds the cloud's titles to a managed account's search, and the
title's page offers Add to Watchlist (cluster-plex `pkg/plex/search`, live
on talos since 2026-12-30). Nothing read that watchlist, so the title was
never asked for. clustarr read two: the owner's own (`plex-watchlist`, the
owner's token) and friends' (`plex-friends-watchlist`, the owner's RSS feed
at rss.plex.tv).

## 2. What Plex answers (plex.tv and Plex Discover, 2026-12-30)

Probed read-only on the owner's token; the Home had four managed members,
none behind a PIN, one of them with a film on their watchlist.

| Route | Answer for a managed member |
| --- | --- |
| `community.plex.tv/api` GraphQL `user(id){watchlist}` on the owner's token (how a friend's watchlist reads) | `User not found`, for every managed member. The owner's own id answers. |
| The owner's friends-watchlist feed (rss.plex.tv) | Does not carry the member's film. |
| `GET discover.provider.plex.tv/library/sections/watchlist/all` on the **member's own token** | 200, the member's watchlist, with `Guid` ids (imdb, tmdb, tvdb) and `totalSize`. |

So the watchlist answers the member's token and nothing else, and a managed
member has no credentials to get a token with. plex.tv gives one to another
member of the Home: the profile switch a Plex app's picker makes.

- `GET https://plex.tv/api/v2/home/users` lists the Home: `users[]` with
  `id`, `uuid`, `title`, `username` and `email` (empty for a managed
  member), `admin`, `restricted` (managed), `guest`, `protected` (a PIN),
  `restrictionProfile`.
- `POST https://plex.tv/api/v2/home/users/<uuid>/switch` answers 201 with
  the member's account and `authToken`. It needs `X-Plex-Client-Identifier`
  (400, code 1000 without), a token plex.tv knows (401, code 1001) and a
  uuid of the Home (404, code 1002).
- **The token is the member's on one client identifier.** Asked twice from
  the same identifier, plex.tv answered the same token; the first stayed
  good, and so did the owner's token. No device appeared among the owner's.
- **The PIN is the only gate.** plex.tv answered a managed member's token
  asking for another member's just as it answered the owner's. A switch to
  a member behind a PIN needs the PIN (python-plexapi sends it as `pin`);
  the Home has none, so its refusal was not recorded.

## 3. Approaches

1. **The import agent switches at each fetch (chosen).** A Plex list that
   says so lists the Home on its own token, asks plex.tv for each managed
   member's token and reads each watchlist with it. Nothing is stored, no
   new writer of anything, one more call path in a provider that already
   calls Plex Discover on a token from the list's Secret.
2. The manager keeps a Secret of member tokens and each member gets a list
   of its own on it. More parts (a controller, Secrets that hold other
   accounts' tokens at rest, a list to declare for every member) for a
   token plex.tv hands back on request anyway.
3. cluster-plex sees the press. It cannot: the app sends
   `PUT /actions/addToWatchlist` to Plex's own host, not through the proxy.

## 4. The contract

`ImportList.spec.plex` gains two fields; a list made before them is
unchanged (`plex: {}` is the token's own watchlist, and no default is
written into it).

```yaml
spec:
  kinds: [movie, series]
  secretRef: {name: plex-token}     # token: a member of the Home, the owner's
  plex:
    accounts: managed               # own (default) | managed
    members: [Robin]                # optional; empty is every managed member
```

- `accounts: managed` is the watchlists of the Home's managed members,
  merged into one list: a title two members hold is listed once. It is in
  place of the token's own watchlist, not beside it; the owner's own stays
  a list of its own.
- `members` names the members read, by the name the Home gives each,
  matched without regard to case. Empty reads every managed member but the
  Home's guest profile, and so a member made later with no edit. A list for
  one person (its own root folder, profile, tags or collection) names that
  one. CEL: `members` needs `accounts: managed`.
- The word is cluster-plex's (`plex.discoverSearch.accounts: managed`, the
  same people).

## 5. Rules

- **A fetch is whole or it failed.** Reading the Home, any member's switch
  or any member's watchlist failing fails the kind's fetch (the snapshot's
  `Fetched: false`), so the controller never reads a short list as titles
  having left it. A token plex.tv refuses is an error, never an empty Home
  (`sharing.TV.Home`, where the manager's `ListHome` reads some refusals as
  "no Home").
- **Refused before anything is asked for**, each with its sentinel and the
  member's name: a name the Home has no member of (`ErrNoSuchMember`), one
  two managed members share (`ErrAmbiguousMember`), a named member with an
  account of their own (`ErrNotManaged`: their watchlist is their own
  token's, or a friend's), and anyone the list would read who is behind a
  PIN the list's Secret holds none for (`ErrProtected`; §8.1, which
  replaced "a list holds no PIN"). A member behind a PIN that the list does
  not name is not in its way.
- **A Home with no managed member is an empty list**, not an error.
- **The token is asked for under an identifier of the list's own**
  (`clustarr-watchlists`, `plex.HomeClientID`), so it is no token a Plex
  app, the manager or the list's own account holds, and every sync is
  answered the same one. It lives for the fetch and is written nowhere; no
  error or log line carries it (the watchlist request's URL is redacted as
  the own list's is). A log line names a member by id.
- **Who does it.** The import agent, as for every list: it reads the
  list's Secret, calls out and writes a snapshot record. The manager links
  none of it (`pkg/importlist/plex` stays on the manager's deny list).
- The refresh floor is the Plex list's, 6 h.

## 6. As built

- `api/catalog/v1alpha1`: `PlexAccounts` (`own`, `managed`),
  `PlexWatchlist.{accounts,members}` and the CEL rule; the proto and the
  data service's mapping carry both.
- `pkg/plex/sharing`: `HomeMember` gains `UUID`, `Managed`, `Guest` and
  `Protected`; `TV.Home` (strict) under `ListHome`; `TV.SwitchHome`.
- `pkg/importlist/plex`: `Home` (`NewHome`, `Members`, the sentinels)
  beside `Watchlist`; `app/import/worker/importlist.BuildProvider` builds
  it for `accounts: managed`. `--plex-tv-base-url`
  (`CLUSTARR_PLEX_TV_BASE_URL`) points the agent's plex.tv elsewhere, as
  `--plex-base-url` does Discover.
- The ui's import-list form has a Plex watchlist group: whose watchlists,
  and the members (drawn for managed only).
- Tests: the reader against a stand-in for both hosts in the recorded
  shapes (`pkg/importlist/plex/home_test.go`; seven faults put in the
  reader each failed it), the two plex.tv calls
  (`pkg/plex/sharing/home_test.go`), the builder on a Secret
  (`app/import/worker/importlist/plexhome_test.go`), the CRD's rules on a
  real API server (`pkg/crdcheck/importlist_plex_cel_test.go`, falsified),
  the e2e stub serving a recorded Home
  (`test/fixtures/importliststub`) and the kind scenario
  `TestImportListPlexHomeMembersWatchlists`.
- **Against the real plex.tv**, read-only: the built reader on the owner's
  token returned the one film a managed member holds, refused an unknown
  name before asking for anything and answered a bad token with an error.
- **On kind** (2026-12-30): the import agent and the stub on images built
  from this change alone, the CRD applied; the scenario passed (the agent
  logged the two managed members' watchlists read, two titles each, and
  the list counted three) beside the own-watchlist scenario, and the rig
  was put back on its images after.
- **In a browser** (the preview rig): the form saved
  `{accounts: managed, members: [...]}`; turned back to its own account it
  was refused, the hidden names still posted, which
  `shapeImportListProvider` now drops; then `{accounts: own}` and `{}`
  saved.
- **On talos** (2026-12-30, owner: "Push and deploy all" and "One list,
  everyone"): the ImportList CRD by hand, then Helm revision 899 with the
  manager, the ui and the native image on `sha-026214d`, then the list
  `plex-home-watchlist` (movie and series, `plex: {accounts: managed}`, no
  member named, adding automatically, the folders and profiles of
  `plex-watchlist`). Its first sync read one title and added one film with
  no error. The list is declared after the import agent rolled, never
  before: an agent older than this change ignores `accounts` and reads the
  token's own watchlist under the list's name.

## 7. Not built

- **Friends by the community API.** `accounts` leaves room for a third
  word; friends' watchlists stay on the RSS feed.
- **A member's content rating.** A list adds what a member watchlisted
  whatever its rating; what a restricted member can find to watchlist is
  already narrowed by cluster-plex's search filter, and what they can play
  by their share.
- **Who asked, on a title the list did not add.** A film that was in the
  library before a member watchlisted it keeps its own source (§8.2).
- **Per-member folders or profiles from one list.** A list that names one
  member is that member's, as before.

## 8. PINs and who asked (2026-12-30)

Owner, on the two things §7 first listed as not built: "Build it".

### 8.1 A member behind a PIN

- **Where the PIN lives.** In the list's own Secret (`spec.secretRef`),
  under `pins`: one entry a member, `Robin: 1234` or `Robin=1234`, on lines
  or on one line with commas or semicolons between, a `#` line passed
  over; or a JSON object of names to PINs, each PIN a string so a leading
  zero stays. Names are the Home's, matched as `members` are. The agent
  reads that Secret already (the token), so nothing new is granted, and the
  settings form writes it as it writes the token (**Member PINs**, a
  password field shown for `accounts: managed`). Considered and left: a
  Secret key a member (a key cannot hold a name with a space) and a second
  Secret named in the spec (another reference to grant and to watch).
- **What a PIN is.** Plex's four digits. An entry that is not a name and
  four digits, and a member named twice, refuse the list before anything
  is asked (`ErrPINs`); the error names the entry by its place and its
  member and never repeats what stood for a PIN.
- **The switch.** `POST /api/v2/home/users/<uuid>/switch?pin=<pin>`: the
  query is where a Plex app puts it and the only place plex.tv is known to
  read it (python-plexapi's `switchHomeUser`). It is sent for a member the
  Home lists as `protected` and for nobody else: a PIN held for a member
  with none, or for a name the Home has no member of, is not sent.
- **Refusals.** A protected member the Secret holds no PIN for stops the
  fetch before any switch (`ErrProtected`, as before, now saying where the
  PIN goes). A switch plex.tv answers 403 is the PIN's refusal (`ErrPIN`);
  the fetch fails and names the member. plex.tv is recorded by other
  clients as answering a missing or wrong PIN `403` with code `1041`
  ("Invalid PIN"); **no member of the owner's Home has a PIN, so that
  answer has not been seen here**, and the reader does not depend on the
  code: any 403 to a switch is read as the PIN's.
- **No PIN in a log, a trace or status.** An error of a switch carries the
  method and the path, never the query: `sharing.TV.do` drops the address
  a Go client puts in its own error, and a refused switch's error leaves
  out what plex.tv wrote back. The agent's HTTP client records no request
  address in a span.
- **A wrong PIN is asked again at every sync** (once a kind, every six
  hours by default). Whether plex.tv locks a profile after wrong PINs is
  not known; the list's `lastError` says which member's to correct.

### 8.2 Who asked

- **On the title.** `spec.source.requestedBy` on an item an ImportList
  adds (`commonv1.AddSource`, so every kind that has a source carries the
  field; Movie and Series are the two a list writes): the names of the
  Home's members whose watchlists hold it, in the Home's order, at most 16
  of at most 128 characters, a set. The controller trims to that, so a name
  the schema would refuse never keeps a title from being added.
- **The path.** `importlist.Item.RequestedBy` (the Home reader, as it
  merges) → `schema.ListedItem.requestedBy` (the snapshot) → the
  controller's item → `addSource` in `movieSpecFor` / `seriesSpecFor`. It
  is no part of an item's key.
- **Kept current.** The list declares the source of what it added at every
  sync, under its one field manager, so a member who adds the title later
  is named then, and one who drops it, or whom the list stops reading, is
  released. A title that leaves the list keeps what was last written.
- **Not on a title the list did not add.** One that was in the library
  already, by hand, by a scan or by another list, is not this list's to
  change and gains no names.
- **Where it shows.** The data service's `AddSource.requested_by`; the
  item's page lists them in Information under **Requested By**, for a film
  and a show. No other list fills it: one account's list is that account's.
- **Cost.** A Movie and a Series at every cap grow 2,131 bytes; both were
  already over `TestMediaFileAtEveryCapFitsTheBudget`'s ceilings for their
  status before this.

### 8.3 Proven

- Unit: the reader against a stand-in for plex.tv and Discover (a PIN sent
  only with its member's switch; the wrong one, none, and one held for
  another member refused; the names on a merged title), `ParsePINs`, the
  switch's query and its errors, `addSource` and its caps, the mapping and
  the page. Seventeen faults put in the code one at a time each failed a
  test.
- Envtest (`TestAHomeListsFilmsSayWhoAskedAtEverySync`): the worker and the
  controller against the stub: four films added naming their members, the
  names released when the list came to read one member, and a wrong PIN
  failing the sync with the member named, no PIN in `lastError`, nothing
  changed.
- The real plex.tv, read-only, on the owner's token: the built reader read
  the Home's watchlists and named the member on each title (two films and
  a show, each asked for by one member).
- In a browser (the preview rig): **Requested By** on a film's and a
  show's page and absent from a film no such list added; **Member PINs**
  shown only for a list of managed members, and saved into the list's
  Secret under `pins`.
- On the kind rig (`TestImportListPlexHomeMembersWatchlists`, the manager,
  the import agent and the stub on images built from a clean copy of this
  change, the rig put back after): every managed member read with the
  Secret's PIN (four titles); a list that adds made four Movies, each
  naming its members in `spec.source.requestedBy` (two members on the two
  films two watchlists hold); and the same list without the PIN failed with
  the member's name in `lastError`.

The first kind run found two things. A film another scenario's list had
left on the rig was counted as there, not added, and got no names, which is
the rule of 8.2 at work: the scenario now removes its own four films before
it counts. And the first list never synced: it was made 1 ms before its
task reached the agent, whose cache did not hold it yet, so the worker
called it gone and discarded the task. The worker now asks the apiserver
before it does (`app/import/worker/importlist/worker.go`,
`TestAListTheCacheHasNotSeenIsReadFromTheAPIServer`); the record is in
`docs/claude/gotchas.md`.

## 9. A watchlist that changed is synced at once (2026-12-31)

Owner: "The really important thing we need to solve is efficient, immediate
watchlist importing for both plex users and managed users", then "Can we
create a reconciler/service loop that keeps tokens for all managed users and
periodically calls the watchlist endpoint (every couple of minutes maybe)".

### 9.1 Why it asks and is not told

Looked for on 2026-12-31 and not found: a watchlist change is on no event of
the media server's stream (`/:/eventsource/notifications`, every type and the
log lines, during timed adds and removes), in no table of its database (so a
trigger has nothing to fire on), and in no page of the server's API
documentation. The iOS app sends the press to Plex's cloud, past the server
and past cluster-plex. `/library/sections/watchlist/all` answers the token's
own account alone: the administrator's token returned its own list whatever
member was named beside it, so each member is asked after on their own token.

What Plex does give is a cheap question: the newest title's key and the
list's length (`X-Plex-Container-Size=1`, newest first, both kinds) is about
200 bytes with a weak ETag, and an unchanged list answers 304 with no body.

### 9.2 What was built

- `pkg/importlist/plex.Watch`: the accounts one list reads, the Home's
  members as `Members` chooses them or the token's own. It keeps each
  member's token and last ETag in memory alone, asks plex.tv for a token
  again only when Discover refuses it, and reads the Home's members again
  each hour. `Look` returns one digest over every account; a member it could
  not ask after is an error and no digest.
- `app/import/worker/importlist.Worker.Watch`: each enabled list with
  `spec.plex`, every `spec.refreshInterval` (9.4). A digest other than the one the last good sync
  followed runs the list's sync there and then, the same one a task runs and
  never beside another of that list; the snapshot wakes the controller, which
  applies one newer than `status.lastSyncAt` whatever the schedule says.
- A look or a sync that failed is tried again after the interval, then after
  twice as long each time, up to 30 minutes.
- The first look after a start syncs, for what changed while no agent ran.
- The schedule (6 h at the least) goes on beside it.

It is in the agent and not a reconciler: agents make the calls to
providers (ADR-0019). The import agent was scaled to zero when its queues
were empty, which would have ended the watch: its domain now keeps one
replica (`pkg/agentdomain`). No flag or chart value changed.

### 9.3 Friends, and feeds

A friend's watchlist is on the RSS feed, a `custom` list. `custom.Watch` asks
after a feed with the last answer's ETag or Last-Modified: Plex's feed and
mdblist's JSON answer 304 (measured 2026-12-31); mdblist's RSS has neither, so
it is read whole and compared. mdblist's JSON is cached at its edge for 12 h,
so a change there shows no sooner than that.

### 9.4 The interval is the list's own

Owner, 2026-12-31: "The CRD should let us control the polling interval *and*
respect it - minimum poll should be 15s". `spec.refreshInterval` was clamped
to 6 h for a Plex list without a word. It is now how often the watchlists are
asked after, as written: 2 minutes when unset, and a value under 15 s is
refused by the CRD, for every kind of list. The full sync keeps the old clamp
(6 h, or the interval when longer).

Asked whether the other lists' intervals should be kept to as well: "Yes".
A `custom` list with an interval is watched the same way (one of
`rss.plex.tv` with none, each 2 minutes). The rest cannot be asked for less
than the whole list, so the controller syncs them whole at the interval they
set; the old minimums are what an unset one waits. The sync task's id is cut to
the interval when that is under a minute, or the stream would drop the second
sync of a minute as a copy. Each list is looked at on its own goroutine: a slow
one holds up no other.
