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
