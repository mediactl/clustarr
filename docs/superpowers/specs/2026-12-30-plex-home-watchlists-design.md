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
  PIN (`ErrProtected`). A member behind a PIN that the list does not name
  is not in its way. A list holds no PIN.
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

- **A PIN.** A list cannot read a member behind one; it says so and names
  the member. Holding PINs in a Secret is the way if it is ever wanted.
- **Who asked.** A merged list does not record which member a title came
  from; a list that names one member does, by being that member's.
- **Friends by the community API.** `accounts` leaves room for a third
  word; friends' watchlists stay on the RSS feed.
- **A member's content rating.** A list adds what a member watchlisted
  whatever its rating; what a restricted member can find to watchlist is
  already narrowed by cluster-plex's search filter, and what they can play
  by their share.
