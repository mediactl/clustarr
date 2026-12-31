# Personal collections: evidence, profiles, shared titles, tailoring

Design, 2026-12-30. Owner: "I need you to greatly enhance the quality of
suggestions, collections and hubs", with four points: recommended
collections shown like the Hubs page shows them, collections on a person's
Home tailored to that person (with declared metadata about the person), no
recommendations for a person with no history, and an evaluation of smart
collections for a shared title. It changes the recommender
(`2026-12-16-recommender-service-design.md`), the Plex users design, the
hub-layouts design, and cluster-plex's collection sync.

## 1. What was found (2026-12-30)

- **Lists without evidence.** The keeper makes a collection for the owner
  and every managed person with no test of what they watched
  (`app/recommend/controller/people.go`, `everyone`). A person with fewer
  than five weighted titles is "thin": the model is skipped and the list is
  the library's best-rated and newest titles in turn
  (`pkg/recommend/window`, `thin`; `harness/thin.go`). A short model answer
  is topped up from the window in score order (`harness/verify.go`, `fill`).
  On talos, of six people with lists, two have no entry at all and hold two
  lists of 20; two more have one entry.
- **Ranking does not reach Plex.** `spec.members.items` is ordered, but
  cluster-plex never moves a collection's items and the collections carry no
  order, so Plex shows them by release date.
- **Watchlists are not evidence.** Nothing under `app/recommend` or
  `pkg/recommend` reads one.
- **Plex has no per-person Home.** A hub's visibility is the same for every
  viewer but for owner's Home against shared Home. The one per-person lever
  is a share's `label!` exclusion, which hides a labelled collection from
  that person everywhere. The owner cannot be filtered; a member under a
  Plex restriction profile keeps no filter edit.
- **Smart collections of one title stay apart** (PMS 1.43.5.11079, the rig,
  2026-12-30): two smart collections titled alike are two filters, take a
  label and a content rating each, and `unwatched=1` drops a title once it
  is watched. Plex sorts them itself: by title with no sort, or by rating,
  year, `random` (a new order at each read). A normal collection can be
  ranked (`collectionSort=2` and item moves), but two normal collections
  whose titles differ only by case, zero-width characters or the kind of one
  trailing space are one member list.

## 2. Owner's decisions (2026-12-30)

1. **Titles:** "Smart, shared title": every person's collection is a smart
   collection of one title ("Recommended Movies"), only unwatched titles
   show, Plex shuffles the order.
2. **Profile:** "Also sex, region, political leaning": birth year, likes,
   avoids and notes, plus those three as context the model reads.
3. **Tailoring:** "Declared now, learned next": collections carry topics and
   a person's avoids hide the matching ones; a later phase also hides what
   fits a person's history least.
4. **Build:** all of it, with agents.

## 3. Approaches considered

- **Shared title.** (a) Smart collections: Plex's own form, no ranking,
  watched titles leave at once. Chosen. (b) Normal collections named per
  person, ranked: keeps the name in the title. (c) Normal collections told
  apart by trailing spaces: ranking and a shared title, on undocumented
  comparison rules; a change in Plex would merge people's lists.
- **Per-person Home.** (a) Label exclusions: Plex's own, hides the
  collection everywhere for that person. Chosen. (b) Filtering `/hubs`
  answers in cluster-plex's proxy: keeps collections browsable, but the
  proxy sees one request a connection, JSON only, and nothing that bypasses
  it.
- **What tailors.** Declared topics act at once and are predictable; fit
  learned from history needs history (one person has it today, the owner,
  whom Plex cannot filter). Both, in that order.

## 4. Rules

### 4.1 Evidence

- **Evidence** for a person in a library is the count of that library's
  titles, of the collection's item type, that they played, finished, rated,
  marked, are part way through, or hold on a Plex watchlist.
- A person gets a library's recommended collection when the evidence is at
  least `MinEvidence` (3), or when they have a declared like that titles of
  the library match. Below that nothing is made: an `everyone` declaration
  makes no collection for them (one already made is deleted, its rows with
  it), and a collection declared for named people holds no members.
- **Every pick has a reason in the person.** A title is placed only if it
  is near something they watched or want (the score moved by evidence), or
  matches a declared like. The thin list's turn of best-rated and newest
  titles is removed, and the top-up of a short answer takes only such
  titles. A list with fewer than `MinRowPicks` titles is not made.
- The declaration's status says, for each person, whether they are listed or
  waiting and on how much evidence (`status.recommended.people`), so the ui
  can say why a person has no list.

### 4.2 Watchlists

- A title on a person's Plex watchlist is a signal of its own
  (`signals.Entry.Wanted`, `WantedAt`): it counts as evidence and weighs as
  a title they are for (near a film finished once, at its confidence), so it
  draws picks toward what resembles it. It seeds no "Because you liked" row.
- The source is what the Plex watchlist import lists already read: each
  listed item names who asked (`requestedBy`). A list of the owner's own
  watchlist names the owner. The names are matched to the recommender's
  people without regard to case; a name nobody bears is ignored.

### 4.3 Profile

`PlexPersonProfile`, on `PlexUser.spec.profile` and, for the owner,
`PlexSharing.spec.ownerProfile`:

| Field | Form | Used by |
| --- | --- | --- |
| `birthYear` | 1900 to 2100 | a small lift for titles of their younger years; the model |
| `sex`, `region`, `politics` | free text, short | the model only |
| `likes` | topics, at most 32 | the score (a lift), evidence (4.1), the model |
| `avoids` | topics, at most 32 | titles ruled out; collections hidden (4.5); the model |
| `notes` | free text, 1000 | the model only |

- A **topic** is a word or phrase: a genre, a keyword, a theme ("westerns",
  "horror", "LGBTQ+"). Topics are compared by slug: lower case, letters and
  digits only.
- **Avoids are the only thing that removes.** A title one of whose genres or
  keywords matches an avoid is never recommended to that person, on any row
  or wants list. `sex`, `region` and `politics` rule nothing out and hide
  nothing: they are context for the model's ranking of what is already
  eligible.
- A topic matches a title when its slug is the slug of one of the title's
  genres or keywords, when its words are all words of one keyword, or
  through a short built-in table of common topics and the keywords and
  genres that mean them (`pkg/recommend/topics`).
- The model is told the profile in one paragraph and told to judge by it
  without citing sex, region or politics in a reason.
- A profile is never logged, never a metric label, and leaves the cluster
  nowhere: the model is the cluster's own.
- A change of profile rebuilds that person.

### 4.4 Shared titles

- `PlexCollection.spec.members.smart` keeps a collection of listed members
  in Plex as a smart collection whose filter names exactly those items
  (`guid=` of each member Plex holds). `smart.unwatched` adds, for whoever
  looks, "not watched": a film not played through, a series with an episode
  left. `spec.sort` orders it (`random` among Plex's own keys). At most 200
  members.
- A recommended declaration asks for it with `spec.recommended.smart`; the
  manager writes `members.smart` on each collection it keeps. With it the
  title needs no `{name}` and each row's title drops its "(name)". An
  `everyone` declaration whose title lacks `{name}` must be smart (admission
  refuses it otherwise): two normal collections of one title are one.
- cluster-plex: a smart collection of the title held by another
  PlexCollection is no conflict; with several of a title it tells its own by
  the ratingKey it recorded, then by its labels. A filter of no members is
  never written (it would match the whole library): with none in Plex the
  collection is deleted. A collection that changes form is deleted and made
  again.
- Each person still sees their own alone, by the label and the exclusions
  as today. The owner's Collections tab lists every person's under one
  title; `sortTitle` and `summary` still take `{name}`.

### 4.5 Tailored collections

- `PlexCollection.spec.topics` (at most 16) says what a collection is
  about. cluster-plex puts a label `Clustarr-topic-<slug>` on the collection
  for each.
- The users controller excludes `Clustarr-topic-<slug>` for each of a
  person's avoids, on every library kind's filter, beside the row labels it
  already excludes. Row labels come first under the cap of 64.
- So a collection is hidden from a person when one of its topics is one of
  their avoids. It is hidden everywhere for them, not only on Home; its
  titles stay in the library. The owner, and a member under a restriction
  profile, are not filtered.
- **Learned, next (§7):** not built in this round unless the first parts
  land cleanly.

### 4.6 The ui

- **Collections page:** a library's recommender collections are one entry,
  titled as the Hubs page titles them ("Recommended Anime"), that opens to
  each person's collection and its rows, with who is waiting and why.
- **Users page:** the profile, for each person and for the owner.
- **Collection editor:** topics; on a recommended declaration, the smart
  switch, unwatched and the sort.

## 5. Order of a deploy

1. CRDs (PlexCollection, PlexUser, PlexSharing), by hand.
2. cluster-plex (it must know `members.smart` before any spec carries it: an
   older one would make normal collections of one title).
3. clustarr manager, ui and agents.
4. The declarations: title without `{name}`, `recommended.smart`, `sort`.

## 6. Proof

Unit suites with each rule falsified; envtest for the keeper's gate and the
admission rules; cluster-plex's live test for smart collections of members
under one title; the ui in a browser; a kind run of the recommender scenario
with a person of no evidence (no collection), a person with a watchlist, a
smart family under one title, and an avoid that hides a collection.

## 7. Learned tailoring (the next phase)

For a managed, filterable person with history, hide the curated collections
that fit them least: cluster-plex answers a collection's members, the
recommender scores each collection for each person from the scores it
already keeps, and the users controller excludes a label per hidden
collection, within the cap, with the reason shown on the person's page. It
needs a new read of cluster-plex by the manager, which the invariants must
name.

## 8. As built (2026-12-30)

Built on main in clustarr (d44ea2d40, c7f272e15, 19edce1fa, b2f5dc21d,
83ece1acd, 403eaeca5, 42273c731) and cluster-plex (4dc6407, bc5e5e4). **Not
deployed**: talos runs the earlier code. §5's order holds, with the additions
in "On talos" below. Where the build differs from §1 to §7 it is said here;
the sections above are left as they were designed.

### 8.1 What was built, by section

- **§4.1 Evidence.** `recommend.MinEvidence` is 3, `MinRowPicks` 4. The keeper
  (`app/recommend/controller/people.go`, `collections.go`) makes a person's
  recommended collection only when they are listed, and writes who is listed
  and who waits to `status.recommended.people` (name, account, `Listed` or
  `Waiting`, evidence, liked, picks). A person below the evidence gets none
  from a declaration for everyone (one already made is deleted, its rows
  with it); a collection that names them holds no members, and nor does a
  list of fewer than four picks. Every pick has a reason in the person:
  `Taste.Reasoned` gates Top picks, the thin window, the top-up of a short
  answer, the verification of a model's answer and wants. The thin list's
  turn of best-rated and newest titles is gone. A person with nothing in
  their record gets no picks and no request to the model.
- **§4.2 Watchlists.** `signals.Entry.Wanted` and `WantedAt`, built in
  `signals.Build` (`Input.Wanted`); `Diff` says `wanted` once. The feed
  (`app/recommend/controller/feed.go`) reads the import lists' stored items.
  An own-account Plex watchlist list now asks plex.tv whose account the token
  is and names it on every item (`pkg/importlist/plex/watchlist.go`); a read
  of the account that fails is the fetch's failure.
- **§4.3 Profile.** `PlexPersonProfile` on `PlexUser.spec.profile` and
  `PlexSharing.spec.ownerProfile`; `pkg/recommend/topics` (slug, label,
  built-in table). Avoids rule titles out of every row and wants list; likes
  lift the matching titles and are evidence; a birth year lifts the titles of
  the person's younger years, a little. The model reads the profile as one
  bounded paragraph, the media server's resource `clustarr://me/profile`,
  after the ledger in the shelf prompt, kept by the session's trimming
  (`pkg/mcp/media/profile.go`, `pkg/recommend/prompt`); the standing prompt
  tells it how to read it. A changed profile is a rebuild.
- **§4.4 Shared titles.** `spec.members.smart` and `spec.recommended.smart`
  (`unwatched`, with the spec's `sort`), admitted by CEL
  (`pkg/crdcheck/personal_cel_test.go`). A declaration that says
  `recommended.smart` has each person's collection and each row written as a
  smart collection of its members with the declaration's sort, the rows named
  for nobody, so all may share a title. cluster-plex (4dc6407) keeps such a
  collection as a smart collection of the members' GUIDs, ordered by the
  sort, with `unwatched` when asked; a filter of no members is never written
  and the collection is withdrawn; a collection that changes form is deleted
  and made again. cluster-plex bc5e5e4: the hub layout skips a recommender
  collection that has no ratingKey, and refuses a named entry for one alone.
- **§4.5 Tailored collections.** `spec.topics` (16) become labels
  `Clustarr-topic-<slug>` on the collection in cluster-plex. The users
  controller (`app/catalog/controller/plex/users/rowlabels.go`) excludes one
  per avoid on every library kind's filter, after the row labels, under the
  cap of 64; the owner is never filtered; a change of a collection's topics
  queues the people.
- **§4.6 The ui.** The Collections page folds a library's recommender
  collections into one entry titled by the Hubs page's function
  (`recommendedHubTitle`); the entry opens to each declaration, the people it
  is for (with "Waiting: n of 3 titles of evidence" or "Listed: n titles"),
  each person's collection and its rows. The editor has Topics, the Smart
  switch with Unwatched and the sort, and offers to drop `{name}`. The user
  editor and the owner's row have a Profile (the owner's saved alone, mask
  `owner_profile`). `pkg/plexfilter.Validate` takes a sort on a collection of
  members written as smart.

### 8.2 Where the build differs from the design

1. **The declaration shares the title.** cluster-plex's first-holder rule
   skips a declaration for everyone (it is never a collection in Plex) and
   skips the pair when both of a title are smart of members.
2. **The form is read as smart before the members are.** The person's spec
   is applied by `catalog-recommend-people` and its members by
   `catalog-recommend`, in two applies; cluster-plex reads the form as smart
   when `members.smart` is set or the spec is recommended with
   `recommended.smart` (`Spec.SmartMembers()`), so no reading in between sees
   a normal collection under the shared title.
3. **Rows are smart too.** Two people's "Up next" under one title would be
   one member list; a row of a smart family carries `members.smart` and the
   family's sort in the apply that writes its members.
4. **A profile edit does not re-invite.** An edit bumps the generation, and
   the users controller invites once a generation. `status.shareHash`, the
   digest of what an invite or a Home member's share is sent for (account,
   home, share, expires, invite), lets a new generation with the same digest
   keep the last generation's invite state; a status without a digest is left
   as it was.
5. **Evidence is counted through an index the catalog pass keeps.** A signals
   entry has no Plex section, so the catalog's pass keeps the last complete
   pass's titles in memory (`Place`, `Liked`, `Unplaced`). The keeper reads
   the people and what is known of their evidence as one reading (the `gate`
   in `collections.go`), and a keeping asks only that reading, never the
   catalog as it is a moment later. What the reading cannot say is "not
   known", and then nothing is made and nothing is deleted: no pass has been
   through the library (a restart would read zero evidence and delete
   everyone's); a signals record is there and does not decode (a read that
   fails, fails the keeping); a person is below the bar with evidence on a
   title the first pass after a start could not place. A pass that fails more
   than the larger of 3 and one in a hundred of its titles leaves the index it
   had, and a few failing titles keep their last place. A pass that finds no
   title on the server makes no index, and one that finds under half of what
   the index holds is refused twice running: Plex answers "no section holds
   it" for every title while it starts.
6. **Watchlists come from the import lists' stored items**
   (`clustarr-importlist`, `importliststate.LoadItems`), not from
   `spec.source.requestedBy` on library rows, which is missing on items a list
   did not add.
7. **The profile rides the signals record**, and `Due` keeps its digest
   (`recommend.ProfileDigest`) in the due record and publishes a rebuild
   ("the person's profile changed") when it moves. `rebuildVersion` is 5, so
   everyone is chosen again once.
8. **What "a reason" covers.** The gate applies to Top picks (so the thin
   path, the top-up and the verification of a model's answer inherit it) and
   to wants. Up next and panels are reasoned by construction. Something
   different (far) is exempt and still passes avoids.
9. **A wanted title** weighs as a film finished once, at lower confidence,
   with class `wanted` and no role: it moves the score of what resembles it,
   joins no pool, heads no panel and is never a candidate itself (it is on
   their list). Wanted-only entries are capped on their own
   (`signals.MaxWanted`, 200), apart from the cap on unrated titles. A title
   on a watchlist is not watched: it does not count toward "thin".
10. **Topics are refused on a recommended collection** (CEL): a person's own
    collection would be hidden from them by their own avoid.
11. **`status.labels` is capped at 24** (spec labels 8, topic labels 16); it
    was 8.
12. **An avoid's label is excluded only where it hides something**: for an
    avoid whose slug is the slug of a topic some live PlexCollection declares.
13. **The like path's threshold** is `recommend.MinLiked` (= `MinRowPicks`,
    4) on-server titles of the library and item type that match, since fewer
    could not fill a list.
14. **Not made, in Plex.** A smart collection with no member Plex holds is
    deleted; a normal recommended collection keeps its last items (cluster-plex
    never empties one). A gated person's collection keeps that person's row
    label, so nothing Plex still holds is shown to anyone else.
15. **The ui's rules** (docs/claude/ui.md, "The recommender's collections are
    one entry") are the design's §4.6 made exact: a person's line is a count,
    never a title or a profile value.

### 8.3 Not built

- **Learned tailoring (§7).** Not built, for three reasons: one person has
  real history, Plex cannot filter the owner, and it needs a new manager read
  of cluster-plex, which the invariants would have to name first.
- **Sex, region and politics move no score.** They are text the model reads
  (and never names in a reason); they change no candidate, no score and no
  label. Notes likewise. Only likes, avoids and the birth year act on
  anything.
- Not rolled, not deployed, and the declarations are unchanged on talos.

### 8.4 What was proven where

- Unit suites per rule, envtests for the share hash and the admission rules
  (`TestPersonalCollectionsCEL`), and the ui in a browser against a made-up
  library at desktop and phone width.
- cluster-plex's half: its live tests against a real Plex on the rig
  (PMS 1.43.5.11079), `TestLiveSmartCollectionsOfMembersShareATitle`: two
  smart collections of one title stay apart, each with its own label and
  content rating, on a film library and a show library, 100 GUIDs in one
  filter. Hub promotion is not testable there: the rig's Plex is unclaimed
  and has no hub management route.
- A read-only verification pass over the commits, before any roll, found
  five defects, none seen live; all are fixed (clustarr 7fc1f1a29, 1fa5bff89,
  3f0f73bf2; cluster-plex 3a87795). Three were the keeper's: §8.2, 5 says
  what it now does when its reading is incomplete. The record is
  `docs/claude/status.md`, "Personal collections".
- The kind rig, `TestRecommendedRowsAreChosenForTheirPersonAlone` with the
  personal scenario's steps: on a build from before the fixes, a person with
  no plays waits with their evidence and has no collection, and three films
  on a Home watchlist give a managed member a list while a friend still
  waits. The steps after those (a smart family of one title, topics, the
  profile) and a whole run on the fixed build were still owed when talos was
  rolled on the owner's word (2026-12-30: "Commit, push, deploy"). The whole
  scenario then passed on the images talos runs (707250a10, 1608 s).
- Run once more with the agent from before d3eb0e759, the scenario showed
  that commit was not needed (a turn forms its rows itself; taken back in
  a14d33373) and found a fault of the keeper's: a full pass deleted the
  answer of a collection it had made itself, when the answer came before
  the pass ended (7c2d7d7cf: an answer with no collection is deleted only
  after it has stood so for five minutes).

### 8.5 On talos

Deploy in §5's order: the three CRDs by hand (`kubectl apply --server-side`),
cluster-plex 4dc6407 or later, then the manager, ui and agents together; only
then the declarations. The manager's roll acts at once, before any
declaration changes: people below the evidence lose their recommended
collections (deleted, with their Plex collections), once the catalog's first
pass is Ready, and everyone is chosen again once (rebuild version 5, one turn
of the model a listed person). **Not to be rolled back** once a declaration is
smart without `{name}`: an older cluster-plex, or an older manager, makes
normal collections of one title and Plex joins their members. The way back is
`{name}` in the titles, every child normal again, then the roll. The CRD's
`status.labels` cap is not lowered while any status holds more than 8.

**Rolled 2026-12-30** (Helm rev 903 at 21:12Z: cluster-plex 3a87795; manager,
ui and native sha-d3eb0e7), the three declarations and the owner's
hand-declared Movies smart from 21:18Z. The record of what the roll did is
`docs/claude/status.md`, "Personal collections", "The roll". Two things it
settled that nothing before it could: Plex promotes a smart collection of
members to a library's Recommended tab and to Home like any other
collection, and two people's smart collections of one title in one library
stand apart there with their own members and labels. One thing it showed
that the design did not weigh: on a Home that carries two libraries'
families, two rows are titled "Up next", since a smart row's title names
nobody and no library. And one the gate of §4.1 did not ask: whether the
library is shared with the person at all. A managed member given a profile
was listed by a like in a library their share does not hold, and their
collection there stood empty; a person is now given none of a library that
is not shared with them (f8d760380, live since Helm rev 906 on 2026-12-31).
