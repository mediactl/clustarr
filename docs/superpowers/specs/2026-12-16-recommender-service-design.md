# The recommender: a harness, a memory and an MCP server (design)

Owner, 2026-12-16: "Design a comprehensive recommender service that leverages
the `qwen4-35b-a3b` model served via llama-swap", with four wishes:

1. An agent with an initial prompt tuned for recommending.
2. The agent retains each Plex user's watch history and ratings, and all the
   media it can recommend; "the model's context should be unique per user and
   should persist across multiple recommendations".
3. "Each time a user watches media on the server, a prompt should be sent to
   the agent that requests updates to the recommended media."
4. "The collection for user recommendations should be kept in sync based on
   the user's Plex history."

Owner, the same day, on a first draft: "The harness should contain: a user's
watch history *with* user ratings - these two data points should provide a
weighted guide for user taste. TMDB and TVDB provide similar media for each
item - which can be used when building the initial context window. The agent
should be provided two tools - a metadata client/MCP for the type of media -
i.e. TMDB for movies; an MCP that shows available media on the server along
with whether it's been watched, its ratings, etc."

Owner, later that day, on the MCP side: "Resources provide structured access
to information that the AI application can retrieve and provide to models as
context. Provide our library with all required metadata attached to each item
as well as custom user ratings. It should also provide functions for search,
TMDB recommendations, etc. Optimize the design based on this info - tuning
the behavior to best optimize for MCP server tool usage."

Owner, later again, on what is recommended: "We should consider designing a
spec that recommends *per* watch history filtered by rating. For instance, a
user watches the film 'Uncut Gems' and rates it 4/5 - we would show 'More
like Uncut Gems' or 'Because you watched Uncut Gems'. Meanwhile, a user
watches Spaceballs and rates it a 1/5 - this item will be skipped for
providing a recommendation panel, but can still be used to generate
recommendation lists by providing media the user doesn't like. We can then
expand this to improve over time ... Each item with high score and/or that is
similar to other watched media will increase the weight of that media pool.
The media pool represents an inclusive filter that seeks similar media to the
joint profile of the media within this grouping. Scores within this pattern
are weighted - so The Master 5/5 and The Aviator 3/5 - we will weight The
Master much higher but keep The Aviator as a lower threshold for exclusions
and similarity comparisons."

Owner, last, on what the service supplies: "A running list of top
recommendations based on all data. Recent user history based recommendations
for what to watch next. Related, but not nearest media neighbor
recommendations that capture the ethos of a preference and attempt to find a
complementary recommendation."

The same day the owner settled four questions. They are recorded in
`2026-12-16-rated-recommendations-design.md` §9, the concept document this
one gives fields and numbers to. Panels are seen only by their person. Each
person has "1-10 panels". "Each watch should contribute to the weight of
that thing - along with its similarity to other media defining trends." And
"the recommender service should create collections based on available media
- *but* for missing recommendations of a certain weight, items should be
added to the import list and downloaded."

And three more (its §9, items 6 to 8). The want bar: "Weight should be >=
8/10 - no upper limit - and this should determine if it gets added to the
import list." "One import list per person." And the order of the rows:
"'Top picks' should be our top recommendations - running list - then we
should include the most recent to least recent (highest weight) in 'Because
you liked' collections - where we also factor the overall confidence and
determined score."

**Status: proposed, nothing built.** It keeps the resources of
`2026-12-16-recommendations-design.md` §14 (a PlexCollection with
`spec.recommended`, an ImportList with `spec.llm`) and replaces the engine
behind them. It adds `spec.recommended.rows` and a label to PlexCollection,
and a source to ImportList (§13). A choice marked *(call)* is the
designer's; §14 lists the ones that most need the owner's word.

Words used below, each with one meaning:

| Word | Meaning |
| --- | --- |
| person | an account that plays on the server: the owner, a friend it is shared with, or a member of the owner's Plex Home |
| signals | what Plex recorded about a person and a title: plays, rating, progress |
| weight | how strongly one watched title speaks for or against a person's taste, on Plex's 0 to 10, worked out from its signals; 6 is neither |
| confidence | how much evidence stands behind a weight or a score, from 0 to 1 |
| score | what the person is expected to make of a title they have not watched, on the same 0 to 10 (§5.4) |
| ledger | a person's titles with their weights, as the model reads them |
| notes | the model's own observations of a person's taste, kept between turns |
| shelf | the ordered picks behind one recommended collection |
| record | signals, notes and shelves together: everything kept about a person |
| window | the candidate titles a turn opens with, before the model asks for anything |
| harness | the program around the model: it builds the session, runs the tools, checks and stores the answer |
| resource | information the MCP server holds under an address; the harness decides what to read and show the model |
| tool | a function on the MCP server that the model decides to call |
| pool | watched titles that resemble each other, grouped; a pool may hold one title |
| seed, edge, dislike | a title's role, from its weight: it heads a panel; it marks where a pool ends; it counts against (§5.1). The concept document calls an edge a member |
| trend | a pool that is gaining weight |
| ethos | what a pool is about beneath its genre, in the model's words (§5.8) |
| row | one Plex collection of recommendations, seen only by its person: Top picks, Up next, a panel, or Something different |
| panel | the row one pool gives: "Because you liked …" |
| complement | a title related to a pool without being its neighbour (§5.8) |
| want | a recommended title the server lacks, strong enough to download (§10) |
| turn | one run of the harness for one shelf |
| session | the text a turn sends the model |

## 1. What is wrong today

Measured on talos, 2026-12-16 (1,483 movies, 978 series, 4 Plex accounts, 3
with plays, 1,633 view rows, no ratings yet):

- **No memory.** Each question shows the last 30 titles and up to 100
  candidates. Nothing carries over.
- **Every watched title counts the same.** A film watched three times and
  one abandoned after ten minutes are both "watched". Plex keeps a rating,
  a play count and the stopping point per account
  (`metadata_item_settings`), and none of it is read.
- **The model cannot look anything up.** It sees a title and a year, and
  cannot ask what a film is about or what else the server holds.
- **Slow to follow.** History is read every 6 hours.

## 2. Intent

**Goals**
- A person's taste is a weighted reading of their history and ratings, and
  the model is shown the weights with the evidence behind them.
- A person is given three lists: a running list of the best from all the
  data, what to watch next from their last days, and complements, which are
  related to a preference without being its nearest neighbour.
- Beside them come panels, each from one thing they liked or a pool of
  things that resemble each other. A pool sharpens as they watch and rate
  more of its kind.
- Every watch adds weight, and so does resemblance to the rest of what they
  watch. A title they rated low heads nothing, and steers every row away
  from what resembles it.
- A person's rows are seen by that person alone.
- A strong recommendation the server lacks is downloaded.
- What the metadata providers list beside a title counts in how alike two
  titles are, and is how titles the server lacks are found.
- One MCP server holds the library, every item's metadata and the person's
  ratings as resources the harness reads, and offers the model functions for
  search and for TMDB's recommendations.
- The model should seldom need a function: what it will need is read for it
  first.
- A context per person that persists and grows: what was learned on one turn
  shapes the next.
- A play or a rating brings a turn within minutes. A watched title leaves
  its collection within a minute, model or no model.
- Every pick is a title a tool or the window showed, with a reason built
  from facts the harness supplied.

**Non-goals**
- Music and books.
- Removing anything from the library.

**Anti-goals**
- One person's history, ratings or notes reaching another person's session.
- A title recommended to someone whose share does not let them play it.
- The manager waiting on the model, or a collection emptied by an outage.

## 3. Shape

```
Plex's database
   │  cluster-plex: GET /api/v1/activity?after=<cursor>         (new, read only)
   ▼
manager, app/recommend/controller                                 (lease holder)
   ├─ feed     writes clustarr-recommend-signals/<account>
   ├─ catalog  writes clustarr-recommend-catalog/<kind>.<id>
   ├─ keeper   drops a watched title from spec.members at once    (no model)
   └─ due      publishes one task per person once they go quiet
                              │ JetStream
                              ▼
recommend agent, app/recommend/agent                              (one turn at a time)
   media server (MCP)                                                           (§6)
     ├─ resources  the library, each item, the person's ledger, ratings, pools, panels
     │               taste:  signals ─► weights ─► ledger and seeds             (§4)
     │               pools:  liked titles grouped ─► each pool's candidates    (§5)
     │               from the catalog and signals buckets
     └─ tools      search, similar titles, details
                     from the buckets and the metadata gateway (NATS) ─► TMDB, TheTVDB
   harness                                                                      (§7)
     ├─ reads the resources into the session and hands the tools to the model
     ├─ model    llama-swap, qwen4-35b-a3b: explore with tools, then commit
     └─ writes   clustarr-recommend-memory/<account>, clustarr-recommend/<collection UID>
                              │
manager keeper ─► PlexCollection spec.members ─► cluster-plex ─► Plex   (as today)
```

Every bucket has one writer. The manager's parts are an HTTP poll, KV writes
and one apply. The model work is the agent's.

## 4. Taste: the weighted history

### 4.1 Signals

`clustarr-recommend-signals`, key = plex.tv account, written by the manager's
feed (§8). One entry per movie or series the person has touched:

- identity: kind, provider ids, title, year;
- `firstAt`, `lastAt`, `plays`; for a series, episodes watched, episodes the
  library held at the time, and the days its busiest season took;
- `rating`, Plex's 0 to 10, and `ratedAt`;
- `progress` in thousandths for an unfinished movie;
- `marked`: marked as watched, never played here.

All rated titles are kept, and the 500 most recently watched others.

### 4.2 From signals to a weight

A weight is on Plex's own scale of 0 to 10, where 8 is four stars and 6 is
neither for nor against. Beside it stands a **confidence**, from 0 to 1: how
far the evidence can be trusted. A rating is the person telling us;
everything else is inferred.

| Evidence | Weight | Confidence |
| --- | --- | --- |
| Rated | the rating, on the person's own scale (§4.3) | 1.0 |
| Rated and watched again | the rating's, plus 0.4 | 1.0 |
| Movie, unrated, 3 or more plays | 9.0 | 0.8 |
| Movie, unrated, 2 plays | 8.2 | 0.8 |
| Movie, unrated, finished once | 7.0 | 0.4 |
| Movie, stopped between 10% and 70%, not resumed in 14 days | 4.6 | 0.5 |
| Movie, stopped before 10% | none: they sampled it | 0 |
| Series, unrated, every held episode of 3 or more seasons | 8.8 | 0.7 |
| Series, unrated, 80% or more of the held episodes | 8.0 | 0.7 |
| Series, a season inside 7 days | a further 0.6 | |
| Series, played in the last 30 days, unfinished | 7.2, provisional | 0.3 |
| Series, 1 to 3 episodes, then none for 30 days with more held | 4.4 | 0.5 |
| Marked as watched, never played, unrated | none: seen, nothing more | 0 |

Two rules follow from the table. A rating always overrides what the plays
suggest: a film watched twice and rated 4 is a dislike. And finishing
something once is weak: people finish things they did not much like.

**Each watch, and the trend.** Owner: "each watch should contribute to the
weight of that thing - along with its similarity to other media defining
trends." The table counts the watches. Resemblance is counted from the
title's pool (§5.3):

```
trend      = the sum of its likeness to the pool's other members, over 1.5, at most 1
weight     = the table's + 1.2 × trend, for a title they are for
confidence = the table's + 0.4 × trend, at most 1
```

A film finished once weighs 7.0 at a confidence of 0.4. With three others
like it finished it weighs about 8.1 at 0.76, which makes it a seed (§5.1):
four of a kind is a taste, where one finish was only an evening. A dropped
or disliked title is pushed down the same way by the other dropped and
disliked titles it resembles. Watches and trends can carry a weight past 10.

**Pull** is how hard a title pulls, for or against, and is what the sums of
§5 use:

```
pull = (weight − 6) × confidence
```

A film rated 10 pulls 4.0, one rated 8 pulls 2.0, one finished once 0.4, and
one rated 2 pulls −4.0.

*(call)* The numbers are a starting point. They live in one file with a
version (`TasteVersion`), and §11's replay is what changes them.

### 4.3 A person's own scale

People rate differently: one gives 10 to anything they enjoyed, another
keeps 10 for a handful. A rating is read against the person's own centre and
spread, each pulled towards a default (centre 6, spread 2) until they have
rated enough to trust their own:

```
centre = (sum of their ratings + 5 × 6) / (n + 5)
spread = the same shrinking of their standard deviation towards 2, never under 1
weight = 6 + 2 × (rating − centre) / spread
```

With no history of rating, a rating is its own weight: 10 is 10, 8 is 8.
For someone whose ratings sit at 8.5 with a spread of 1, an 8 weighs 5:
mildly against.

Nobody on talos has rated anything yet, so the inferred rows of §4.2 carry
the whole design at first. Ratings take over per title as they arrive.

### 4.4 Two clocks

Evidence goes stale on two clocks, because "what they have always liked"
and "what they are in the mood for" are different questions. Age lowers a
title's confidence and leaves its weight alone.

- **Lasting taste:** confidence halves every 2 years, never below 0.4 of
  its value. A title rated well above the person's centre never falls below
  0.7.
- **Current mood:** confidence halves every 45 days, fading to nothing.

A title so has a lasting pull and a mood pull.

### 4.5 The ledger

The model is shown each title's class in words, with the evidence, so it
can see why and disagree:

| Class | Lasting pull |
| --- | --- |
| loved | 2.4 or more |
| liked | 1.2 to 2.4 |
| watched | 0.4 to 1.2 |
| seen | within 0.4 of nothing |
| dropped | -0.4 or less, from stopping |
| disliked | -1.2 or less, from a rating |

```
loved     m603    The Matrix (1999) · sci-fi, action · rated 10 · 3 plays · last 2026-11-02
loved     s95396  Severance (2022) · drama, mystery · 19 of 19 episodes, a season in 6 days · 2026-12-01
liked     m27205  Inception (2010) · sci-fi, thriller · rated 8 · 2025-03-10
watched   m438631 Dune (2021) · sci-fi, adventure · finished once · 2026-10-19
seen      m13     Forrest Gump (1994) · marked as watched, never played here
dropped   s4607   Lost (2004) · 3 of 121 episodes, none since 2026-08-02
disliked  m9999   (a title) · rated 3 · 2026-05-11
```

(Illustrative.) The ledger holds every rated title and the 150 strongest
others by lasting pull, strongest class first, newest first within a class.
The dislikes stay in: what someone turned off is as telling as what they
finished.

For the model the ledger is laid out by pool (§5.3): each pool's titles
together under its name and ethos, then the titles alone, then the dislikes.

### 4.6 Habits

Beside the ledger the harness works out, with no model, what a person's
history says in aggregate:

- their genres by share of positive weight, and the same for decades and
  original languages;
- films against series;
- the usual length of what they finish on weeknights and at weekends;
- the highest certification they have finished three times;
- how they rate: how many, their centre;
- how they have used the shelf: how many picks they went on to watch.

## 5. What a person is given: three lists and their panels

A person's recommendations are **rows** in Plex, each a collection only they
see (§5.10). Three are the lists the owner named, and the rest are panels.

| Row | The owner's words | Reads | Moves |
| --- | --- | --- | --- |
| **Top picks** (§5.5) | "a running list of top recommendations based on all data" | every pool by its lasting weight, the dislikes, habits, notes, what became of earlier picks | slowly: it is kept, and amended for cause |
| **Up next** (§5.6) | "recent user history based recommendations for what to watch next" | the last days: what follows what they finished, and what is nearest to it | within a minute of each watch |
| **Panels** (§5.7) | "Because you liked Uncut Gems" | one seed each, read with its pool | with their seed |
| **Something different** (§5.8) | "related, but not nearest media neighbor recommendations that capture the ethos of a preference" | a pool's ethos, and the titles at a distance from it | weekly: it is the model's work |

All four read the same thing: the person's **pools**, watched titles that
resemble each other, each title counted by its weight. The rows differ in
how far they stand from what the person already knows. Up next is nearest.
A panel stays inside one pool. Top picks is the best across all of them. A
complement is deliberately not the nearest.

Top picks is the declared collection, the shelf of the sections that follow.

### 5.1 What its weight lets a title do

Every watched title takes one role. Where there is a rating it decides, in
Plex's stars, because a person should be able to predict it: four stars
gets a panel, one star never does. Without a rating the weight decides
(§4.2), and the weight counts each watch and the trend the title is part of.

| Role | Which titles | Heads a panel | In its pool's profile | Otherwise |
| --- | --- | --- | --- | --- |
| **seed** | rated 4 stars or more; unrated with a weight of 8 or more at a confidence of 0.6 or more: watched again, a series watched through, or one finish lifted by a trend | yes | by its pull, over 4: 5 stars 1.0, 4 stars 0.5, a series watched through about 0.35 | |
| **edge** | rated 3 or 3½ stars; unrated below a seed's bar: finished once, in no trend | no | at 0.2, and it marks where the pool ends (§5.4) | |
| **dislike** | rated 2 stars or fewer; dropped, at half strength | never | never | pushes what resembles it down on every row, and can rule a title out |
| none | rated 2½ stars; marked as watched and never played | no | no | never recommended again |

How much a seed counts is its pull, from its weight on the person's own
scale (§4.3): for someone who gives five stars to everything, four stars is
a seed that pulls little.

Nobody on talos has rated anything. Until they do, seeds come from watching
again, from series watched through, and from trends: an unrated film becomes
a seed when about three others like it have been finished (§4.2). A person's
latest watches reach them through Up next whatever their role.

### 5.2 How alike two titles are

One measure, from 0 to 1, between any two titles, from what the catalog and
the providers' documents hold. It needs no model: llama-swap holds one model
at a time, so an embedding model would evict Qwen on every comparison.

| Part | Share | Measure | Side |
| --- | --- | --- | --- |
| keywords | 0.35 | overlap, a rare keyword counting for more than a common one | theme |
| the provider's lists | 0.20 | one title lists the other as similar; failing that, how far their lists overlap | surface |
| genres | 0.15 | overlap | surface |
| people | 0.15 | the same director or creator counts most, then shared leading cast | surface |
| franchise | 0.10 | the same franchise | surface |
| era, language, length | 0.05 | closeness | surface |

The provider's lists are TMDB's for movies and for series alike. A series is
keyed by TheTVDB, which supplies its identity, seasons and episodes; its
keywords and its similar list are read from TMDB through the id the gateway
already maps. If TheTVDB's API offers a list of its own it is merged as a
second source (§15).

**Surface likeness** is the same measure without the keywords. A nearest
neighbour is alike on the surface. A complement is not (§5.8).

*(call)* The shares are a starting point, tuned by §11.

### 5.3 Pools

A pool belongs to one person and one library *(call)*.

- **Forming.** Every title the person is for is fitted to each pool (§5.4).
  At 0.35 or more it joins the pool it fits best. Otherwise it is a pool of
  one.
- **Merging.** Two pools that are alike at 0.45 become one.
- **Weight.** A pool grows heavier in the two ways the owner named: a member
  that weighs more, and another member that resembles the rest.

  ```
  weight(pool) = Σ over its members:  pull(title) × (½ + ½ × its mean likeness to the other members)
  ```

  A pool of one counts its title at half. The sum is taken twice, with the
  lasting pulls and with the mood pulls (§4.4).
- **Trend.** A pool whose mood weight has grown by a third in 30 days is a
  trend. Its members are lifted (§4.2), it moves up the order of panels, and
  the model is told.
- **Dislikes** join no pool. They are kept on the person's list of dislikes,
  each with its likeness to every pool.
- **One pass.** Members are settled on their weights without the trend,
  then the trend is worked out from the pool, then the roles.
- **Repair.** Once a week the grouping is done again from nothing and
  matched to the standing pools by shared members, so a pool keeps its id,
  its name, its ethos and its Plex collection.
- **The model's say.** On a rebuild turn the model may move a title, split a
  pool or merge two, with its reason (§7.3). Its changes are pinned: the
  weekly repair does not undo them.

### 5.4 Fit and score

"The media pool represents an inclusive filter that seeks similar media to
the joint profile of the media within this grouping."

```
fit(c, pool) =   Σ role weight(m) × likeness(c, m)  /  Σ role weight(m)      over the pool's members m
               + 0.1 for each further seed that c is alike to at 0.4 or more
               − 0.5 × the greatest of likeness(c, d) × strength(d)           over the dislikes d
```

The first line is the joint profile: a five-star member pulls with 1.0, a
four-star one with 0.5, an edge with 0.2. The second prefers a title that
fits the pool to one that fits a single member of it. The third is the
dislikes.

- **The edge is the floor.** `floor = the mean fit of the pool's edge
  titles`, and at least 0.30. A candidate below it is not a neighbour. The
  Aviator at three stars sits in the pool at 0.2: its traits count a little,
  and its distance from the seeds marks where the person's interest thinned.
  Nothing further from the seeds than The Aviator is offered as more of the
  same.
- **Ruled out.** A candidate more alike to a dislike (0.6 or more) than to
  any seed is left off every row. Nobody is shown "more like Spaceballs".
- **Every title is tried.** Each unwatched title the person can play in the
  library is fitted to each pool: about 2,500 fits a pool, which takes no
  time worth measuring. The members' provider lists also name titles the
  server lacks; those are fitted and scored the same way, for wants (§10).

**Score.** Fit says which pool a title belongs to. The score says what the
person would make of it, on the same 0 to 10 as a weight, from everything
they have watched:

```
score(c)      = Σ likeness(c, t) × confidence(t) × weight(t)  /  Σ likeness(c, t) × confidence(t)
                over the 20 watched titles t most alike to c, at 0.2 or more
confidence(c) = E / (E + 1.5),      E = Σ likeness(c, t) × confidence(t)
steadied(c)   = b(c) + (score(c) − b(c)) × confidence(c),      b(c) = the title's community rating, steadied by its votes
```

A dislike is counted like any other watched title: its weight is low, so
what resembles it scores low. Weights can pass 10, so a score can.

The **steadied score** is the score and its confidence together (owner: "we
also factor the overall confidence and determined score"). Where the
evidence is thin it falls back to what everyone makes of the title. Five
seeds rated 9 or 10, each alike to a title at 0.5, give it a score of 9.6 at
a confidence of 0.63: with a community rating of 7.2, a steadied score of
8.7. One loved film alike at 0.5 gives a confidence of 0.25 and a steadied
score of 7.9. Rows are ordered by the steadied score, and the want bar reads
it (§10).

### 5.5 Top picks: the running list

The best of everything known about the person, across all their pools.

It is ordered by the steadied score (§5.4), which reads every watched title
the candidate resembles, liked or not. A title that arrived in the last 30
days gains 0.2. The target mix (§7.1) keeps a taste that is 60% one kind
from a list that is 100% that kind.

**Its window** is filled by quota *(call)*, 60 lines on an update turn and
120 on a rebuild:

| Share | Source | Why |
| --- | --- | --- |
| 55% | the greatest steadied score | all the data |
| 20% | titles that fit two pools at 0.3 or more | what lies between two tastes belongs to neither panel, and is the surest wide pick |
| 15% | titles added in the last 30 days with a steadied score of 7 or more | new arrivals should be noticed |
| 10% | the next unwatched title of a franchise whose earlier titles they liked, where Up next has not taken it | the most reliable pick there is |

**Running.** The list is kept from turn to turn. A title leaves when it is
watched, when it has been ignored for 6 weeks (§7.1), when it is ruled out,
or when the model names something clearly better. An update turn changes at
most a fifth of it (§7.4).

**Whole (2026-12-16, §20.3).** The row has as many titles as its limit
when its window has them. The places an answer leaves open are filled from
the window in score order, with no reasons, after what the model named and
in the window's order: no title passed over before or in that answer, and
no fourth of a franchise. The ask says so ("the row has 20 places, and one
you leave open is filled without you"). The journal marks such a place
`via fill`, and `clustarr_recommend_picks_total{source="fill"}` counts
them.

**With no Something different row**, the last two places of Top picks are
complements (§5.8), marked as such.

**Someone new.** With fewer than five weighted titles there are no pools to
read. The window is the best-rated and newest of the library, and the prompt
is told the evidence is thin and to favour breadth.

### 5.6 Up next: from what they just watched

What to watch now. It reads the finishes and ratings of the last 14 days,
each counting half as much after 5 days, and never fewer than the person's
last three finishes, up to 60 days old.

1. **What follows.** The next film of a franchise whose earlier film they
   finished and did not dislike. In a series library: a series they had
   watched to its last held episode, when a new season arrives. A series in
   progress is Plex's own Continue Watching row and is left to it.
2. **What is nearest.**

   ```
   near(c) =   Σ over the recent titles r they are for:  recency(r) × liking(r) × likeness(c, r)
             − Σ over the recent dislikes d:             recency(d) × likeness(c, d)
   ```

   `liking` is 1 for a seed and 0.6 for any other finish: an unrated finish
   still says what they were in the mood for. A film turned off on Tuesday
   takes its kind out of the row for the week.
3. At most three titles from one recent title, so one evening does not own
   the row. Up to the collection's `limit`.

It is formed with no model, within a minute of a finish or a rating, in the
order above. At the person's next turn the model orders it, may bring in a
title a tool showed, and writes each reason from the recent title it
follows: "After The Master on Sunday: …". A title leaves when it is watched,
and after 14 days on the row unwatched: this row turns over. It may stand on
another row afterwards.

### 5.7 Panels: because you liked

Owner: "then we should include the most recent to least recent (highest
weight) in 'Because you liked' collections - where we also factor the
overall confidence and determined score."

- **One for a seed.** "Because you liked Uncut Gems" holds the neighbours of
  that one title: unwatched titles alike to it at 0.3 or more, or on its
  provider list, that clear its pool's floor (§5.4).
- **Which seeds.** The heaviest by lasting pull, as many as the budget has
  places for (§5.10). A seed needs at least six such neighbours.
- **Their order.** The most recently watched seed first, down to the least
  recent.
- **Inside one.** Up to 12 titles, ordered by `likeness to the seed ×
  steadied score`: how well the title fits the seed, and what the person
  would make of it given everything else, with the confidence counted. A
  turn may reorder them and writes the reasons.
- **The pool's part.** The seed's pool sets the floor, by its edge titles,
  and its other members raise or lower each neighbour's score. Where two
  seeds of one pool both have panels, a title goes to the seed it is most
  alike.
- **A pool's own panel** *(call; open with the owner)*. A pool with three
  seeds or more would fill three places with near-identical neighbours. It
  shows one panel in their place, where its most recent seed would stand:
  "More like Uncut Gems and The Master" for two or three members, and from
  four a name the model gives it for what its titles share, kept until half
  the pool has changed. Its titles are ordered by `fit × steadied score`.
- **Leaving.** A panel whose neighbours have been watched down to fewer than
  four, or none of whose titles was watched in 6 weeks, gives up its place
  to the next seed. The seed keeps its weight as taste.

### 5.8 Something different: complements

A complement is related to a preference without being its neighbour. It
carries what the preference is about into a genre, an era, a country or a
form the pool does not hold. For a pool of Uncut Gems, Good Time and The
Master, the neighbours are more American character dramas. A complement
might be a French heist film of 1955, or a documentary about a con, if it
has the same nerve.

**Ethos.** What a pool is about beneath its genre, in the model's words and
at most 30 of them: a mood, a theme, a kind of person, a way of telling a
story. With it the model marks the five to eight keywords that carry it,
chosen from the keywords the pool's seeds hold. That leaves out the
incidental ones: the city, the trade. The ethos is written on a rebuild turn
for each pool with two seeds or more, or one seed rated five stars. It is
rewritten when a third of the pool has changed, and kept in the memory
(§7.1).

**The band.** To a pool, a title is one of four things:

| Band | Test | Goes to |
| --- | --- | --- |
| neighbour | its fit is at or above the pool's floor; or a seed's provider list holds it; or it shares a franchise or a director with a seed | the pool's panel, Top picks, Up next |
| complement | its surface likeness to every seed is 0.25 or less, and its ethos likeness is 0.3 or more | Something different |
| far | neither | nothing |
| ruled out | §5.4 | nothing |

Ethos likeness is the overlap of a title's keywords with the pool's ethos
keywords, a rare keyword counting for more. The surface test is hard, and
the harness enforces it. The ethos test only opens the door: keywords are a
coarse reading, and whether a title shares an ethos is the model's
judgement, which it has to state.

**Candidates.** For up to four of the person's heaviest pools that have an
ethos: the 12 titles in the band with the greatest ethos likeness × community
rating. A difference the person's habits (§4.6) show little of is preferred:
a decade, a language, documentary, animation. A complement is rated 7.0 or
more by the community, steadied by its votes: a leap asks more of the
person, so the title has to repay it. The model may add titles through
`search_library` (the ethos keywords, `unlike` the pool's seeds), and checks
a pick with `fit_titles` (§6.3).

**The answer** names, for each complement, the pool it answers, what it
shares with the pool and how it differs. The reason shown in Plex is built
from the two: "The nerve of Uncut Gems, in 1950s Paris." Up to two for a
pool, eight on the row.

**What becomes of one.**

- Watched and liked: it is a seed like any other. Fitting no pool on the
  surface, it starts one, and the person's taste is wider than it was. The
  ethos behind it gains a hit.
- Dropped or rated low: the difference it tried (that era, that form) is not
  tried again for that pool for 180 days, and the model is told.
- Ignored for 6 weeks: it is passed over.
- If complements are watched less than a third as often as Top picks over 90
  days, the surface limit rises to 0.35: nearer to what they know.

### 5.9 What a watch does

| They | Within a minute, with no model | At their next turn |
| --- | --- | --- |
| finish Uncut Gems and rate it 4 stars | it is a seed and a pool of one; Up next is formed again around it; the panel "Because you liked Uncut Gems" appears first among the panels, with its 12 best neighbours | the model orders both rows and writes the reasons |
| finish Spaceballs and rate it 1 star | it is a dislike: no panel; what resembles it sinks on every row and leaves Up next for the week; what resembles it more than any seed is ruled out | the model is told, and may note what they turned off |
| finish The Master and rate it 5 stars; it fits the pool at 0.41 | it joins; "Because you liked The Master" appears ahead of the Uncut Gems panel; the pool's weight more than doubles; every candidate is fitted and scored again, The Master pulling 1.0 to Uncut Gems' 0.5 | both panels are ordered again |
| finish The Aviator and rate it 3 stars; it fits at 0.38 | it joins as an edge: 0.2 in the profile, and the floor is set by it | |
| finish two more of the kind, unrated | each is lifted by the trend and is a seed; the pool has four seeds and is a trend; its panels become one | the model names the pool's panel; at the weekly rebuild it writes the pool's ethos, and Something different gains a complement to it |
| watch that complement and rate it 4 stars | it is a seed, and starts a pool of its own | the ethos behind it gains a hit |
| later lower Uncut Gems to 1 star | it leaves the pool and is a dislike; the pool stands on The Master | the model is told |

(The fits are illustrative.)

### 5.10 The rows in Plex

**How many, and in what order.** The declared collection's `rows`, from 1
to 10 (owner: "1-10 panels"). The default is 1, which is Top picks alone, as
today. The owner settled the order's first two parts:

1. Top picks first, the declared collection itself.
2. Then "Because you liked X", one for each of the heaviest seeds, the most
   recently watched first.

Where the other rows stand is not settled (the concept document's §10). This
design proposes *(call)*:

- Up next directly after Top picks, from three rows up. It changes most
  often, and it is the row a person opens Plex for.
- Something different last, from five rows up.
- A pool's own panel in place of its seeds' panels, as §5.7 says.

A row with fewer than four titles is not shown, and its place passes to the
next seed. The count is for one person in one library *(call)*: someone with
rows declared in Movies and in TV Shows has both sets on their Home.

**One title, one row.** Rows claim in this order: what follows (Up next),
Top picks, the rest of Up next, then the panels as they stand. Complements
cannot collide: their band leaves out every pool's neighbours. A panel
therefore goes deeper into its pool than Top picks did.

**Who sees them.** Owner: panels are seen only by their person. Plex shows a
library's collections to everyone who has the library, and can restrict a
share by label. So:

- every row's collection carries a label for its person;
- every other person's share excludes that label: Plex's `label!`, which a
  PlexUser's filter already has as `excludeLabels` (`allowLabels` is an
  allow-list and cannot do this). The users controller adds the labels when
  it writes a share's filter. The PlexUser's spec is not touched, and its
  status says which were added;
- the owner's rows are promoted to the owner's Home only
  (`visibility.home`), another person's to shared Homes only
  (`friendsHome`);
- a person whose share lists the content ratings they may play is shown
  only the collections whose own rating is one of them, and Plex gives a
  collection none: each collection for such a person carries one,
  `spec.contentRating` (2026-12-16, §20.5).

The owner's account cannot be restricted: it has every library whole.
Another person's rows are not on the owner's Home, but the owner finds them
in the library's Collections tab, sorted to its end under the person's name.
Whether a label exclusion hides a collection is the first thing phase 3
checks (§15). If it does not, rows are for the owner alone until Plex offers
a way.

**Members of the owner's Plex Home.** talos has three managed members, and
Plex's database already holds their plays. The feed (§8) reads them like
anyone's, so their weights, pools and scores need nothing more. Their rows
do. The users controller refuses a Home member today ("Home users are not
managed yet"), so clustarr can neither set their label filter nor read their
content-rating limit, and the earlier engine's pass takes only the owner and
the Active PlexUsers. Until the users controller manages Home members, they
get no rows and nothing is wanted for them *(call)*, and the owner's and the
friends' rows stay in the Collections tab for them. Managing them is part of
phase 3. Once they are managed, their wants download like anyone else's
(owner, 2026-12-16: "Yes"), inside their content-rating limit as every want
is (§10). *(Built 2026-12-16: §18.)*

**Made by the manager.** The agent's picks record lists a family's rows. The
keeper creates a PlexCollection for every row but Top picks, beside the
declared one: owned by it, labelled `clustarr.io/origin: recommend`, its
library, item type and `limit` copied, its members applied like any other.
It is deleted when the row loses its place. Its title in Plex is the
row's with the person's name after it, "Up next (name)": two people's
rows are titled alike, and cluster-plex keeps one PlexCollection of a
title in a library (2026-12-17, §20.6).

**Filters**, for every row. A title is left out if the person has watched it
or marked it, if it is on the passed-over list (§7.1), if it is ruled out
(§5.4), or if they cannot play it: it must be in a library shared with them
and inside their share's content ratings (the PlexUser's rating filter). It
must be on the server, in the collection's library and of its item type.

**A candidate line** carries the facts a reason may be built from:

```
m680 · Pulp Fiction (1994) · crime, thriller · 154 min · R · 8.5 · nonlinear, dark comedy, hitman
       score 8.4, confidence 0.6 · fits p3 at 0.52, nearest The Matrix (seed), Heat (seed) · neighbour
```

## 6. The MCP server

One server, `clustarr-media`, in the recommend agent, written on the official
Go SDK (`github.com/modelcontextprotocol/go-sdk`). The harness is its first
client, over the SDK's in-memory transport.

*(call)* The draft before this had two servers, one for metadata and one for
the library. They are one here for two reasons. A TMDB answer is only useful
joined to the library (is it on the server, have they seen it), and inside
one server that is a lookup, where between two it is a second call. And a
client configures one address. The two halves stay separate packages and can
be split later without renaming a resource or a tool.

It reads only what an agent may read: the catalog bucket, which the manager
writes from the library as items change (an agent cannot read Postgres); the
person's signals; and the metadata gateway over NATS
(`clustarr.rpc.catalog.metadata.<lookup|search|resolve>`), which keeps the
provider keys, caches and rate limiters, so the model cannot run up a
provider's quota.

### 6.1 Three kinds of thing, and who reaches for each

MCP gives a server three ways to offer something. They differ in who decides
to use them, and the design leans on that difference.

| | Who decides | Here |
| --- | --- | --- |
| **resource** | the application: the harness reads it and puts it in front of the model | what is known before the question: the library, each item, the person's ledger, ratings and shelf |
| **tool** | the model, mid-thought | what only the model can think to ask: a search by trait, TMDB's recommendations for a title it has settled on |
| **prompt** | whoever starts the conversation | the recommender's standing instructions with the right resources attached |

**The rule: whatever the harness can know the model will need is a resource,
read before the model starts.** A tool call costs the model a round of
thinking and a wait of most of a minute on this card. A resource read costs
neither. Tools are for the long tail.

### 6.2 Resources

A connection is bound to one person when it is made. `me` is that person,
and no address names an account, so nobody else's record can be asked for.

Listed (`resources/list`):

| Address | Holds | Priority |
| --- | --- | --- |
| `clustarr://me/ledger` | the weighted history (§4.5): each title's class and the evidence for it | 1.0 |
| `clustarr://me/pools` | the pools (§5.3): each one's name, weight, seeds, edge titles, ethos, whether it is a trend and whether it has a panel | 1.0 |
| `clustarr://me/dislikes` | the dislikes, each with what it resembles | 0.9 |
| `clustarr://me/activity` | plays and ratings since the ledger was written, oldest first | 0.9 |
| `clustarr://me/notes` | the model's notes on this person (§7.1) | 0.9 |
| `clustarr://me/ratings` | every title the person rated: the rating, when, its class, and their centre and spread (§4.3) | 0.8 |
| `clustarr://me/habits` | §4.6 | 0.6 |
| `clustarr://library/arrivals` | titles added in the last 30 days, with the person's state for each | 0.4 |
| `clustarr://library/overview` | the sections they can play; counts by kind, genre, decade and language | 0.3 |

Templates (`resources/templates/list`):

| Address | Holds |
| --- | --- |
| `clustarr://library/{kind}/index{?state,cursor}` | every title of a kind the person can play, a row each |
| `clustarr://library/{kind}/{id}` | one title on the server: everything known about it and what this person did with it |
| `clustarr://title/{kind}/{id}` | a title the server lacks: the provider's document in the same shape |
| `clustarr://me/shelf/{collection}` | one row: its picks and reasons, what became of earlier picks, the passed-over titles; for Top picks also the family's other rows and the titles each holds |
| `clustarr://me/pool/{pool}` | one pool: its members by role, its floor, its ethos and ethos keywords, its panels' picks and reasons, each seed's neighbours in order (§5.7) and its complement band (§5.8) |
| `clustarr://me/window/{collection}{?size}` | a row's opening candidates by its own recipe (§5.5, §5.6, §5.8), worked out when read |

**An item** carries all of its metadata and the person's own record of it:

```json
{"id": "m603", "kind": "movie", "title": "The Matrix", "year": 1999,
 "ids": {"tmdb": 603, "imdb": "tt0133093"},
 "genres": ["science fiction", "action"],
 "keywords": ["simulated reality", "dystopia", "chosen one"],
 "summary": "…", "tagline": "…", "runtime": 136, "certification": "R",
 "language": "en", "countries": ["US"],
 "ratings": {"tmdb": 8.2, "imdb": 8.7, "metacritic": 73}, "votes": 26000,
 "franchise": {"name": "The Matrix Collection",
               "titles": [{"id": "m604", "title": "The Matrix Reloaded", "year": 2003, "state": "unwatched"}]},
 "people": {"directors": ["…"], "cast": ["…"]},
 "similar": ["m78", "m1891"],
 "server": {"section": "Movies", "addedAt": "2025-01-03", "resolution": "1080p",
            "audio": ["en"], "subtitles": ["en", "es"]},
 "you": {"state": "watched", "plays": 3, "lastAt": "2026-11-02", "progress": null,
         "rating": 10, "ratedAt": "2026-03-14", "class": "loved", "onShelf": false}}
```

(Illustrative values.) A series adds `seasons`, `episodes`, `status`, and in
`you` the episodes watched. `server` says what the copy is: a person who has
never finished a subtitled film should not be handed one that has no audio
in their language. `you.rating` is the person's own rating, as Plex holds
it; `ratings` are everyone else's.

**The index** is columnar: the column names once, then a row per title.

```json
{"columns": ["id", "title", "year", "genres", "runtime", "certification", "rating", "state", "yours", "class", "added"],
 "rows": [["m603", "The Matrix", 1999, "science fiction, action", 136, "R", 8.2, "watched", 10, "loved", "2025-01-03"]],
 "total": 1483, "next": "…"}
```

It costs about half the tokens of a list of objects. At roughly 30 tokens a
row the movies are about 45,000 tokens: too many for Qwen's 32,768, so the
harness reads the index as a program and filters it, and never shows it
whole. A chat client on a model with a large context can attach it whole.
The same resource serves both.

**Annotations.** Every resource carries `audience` (the assistant), a
`priority` and `lastModified`. The harness fills the session in priority
order under its budget. `lastModified` lets it skip a read, and is what keeps
the start of the session the same text from turn to turn (§7.2).

**Subscriptions.** The server already watches the signals and catalog
buckets, so a client that subscribes to `me/activity`, an item or
`library/arrivals` is told when it changes. The harness does not depend on
this: its turns are started by the manager's task (§8). A chat client left
open does.

**Completions.** The server completes `{kind}`, `{collection}` and, by the
start of a title, `{id}`, so a person in a chat client can attach a title
without knowing its id.

### 6.3 Tools

Five in phase 2, six once the rows come (phase 3) and eight in phase 4, and
no more *(call)*. A model of this
size chooses worse as the list grows, and every definition is sent with
every request, about 180 tokens each.

| Tool | The model uses it to | Arguments | Answered from |
| --- | --- | --- | --- |
| `similar_titles` | get TMDB's recommendations for one title | id, limit | the title's document (`lookup`, exists) |
| `search_library` | find titles on the server by trait, or by likeness to titles it names | kind, query, like, unlike, genres, keywords, year_from, year_to, max_runtime, language, state, sort, limit | catalog and signals |
| `search_titles` | find a title by name, on the server or not | kind, query, year | gateway `search`, exists |
| `get_titles` | read up to 5 titles in full | ids | the item resource: the library's if held, else the provider's |
| `watch_history` | look through the person's plays and ratings beyond the ledger | query, since, until, rated_only, sort, limit | signals |
| `fit_titles` (phase 3) | check titles against the person's taste before choosing them | ids, pool | pools and signals: each title's score and confidence, its fit to its two best pools, its surface and ethos likeness to the named pool, the dislike it is nearest, and its band (§5.8) |
| `discover_titles` (phase 4) | find titles by trait, with no title to start from | kind, genres, keywords, year_from, year_to, language, sort, limit | TMDB discover, a new gateway operation |
| `titles_by_person` (phase 4) | see what a director, creator or actor made | person, role | TMDB credits, a new gateway operation |

`like` and `unlike` take title ids. The results are ordered by fit to the
first set taken together and away from the second: §5.4's measure, put in
the model's hands for a grouping the pools did not make.

**Every tool answers in one shape.** A row has the columns of a candidate
line (§5.10): id, title, year, genres, runtime, certification, community
rating, a few keywords, the person's score for it with its confidence, the
pool it fits best, and the person's state, which always says where the title is:
`on the server, unwatched`, `on the server, watched, rated 9 (loved)`, `not
on the server`. The model learns one format, and never needs a second call
to find out whether a TMDB title is on the server.

Each result is given three ways, so both a program and a model can use it:

- `structuredContent` that fits the tool's `outputSchema` (the rows, `total`,
  `shown`), which the harness reads;
- a text block with the same rows as lines, for a client that reads only text;
- a `resource_link` per row to the item's resource, so a client can fetch
  the full entry without another tool call.

All tools are marked read-only and idempotent; the TMDB ones are marked as
reaching outside (`openWorldHint`).

### 6.4 Tuned for a small, slow model

| Rule | Why |
| --- | --- |
| Arguments are flat: strings, numbers and closed lists. No nested objects, at most two required. | llama.cpp binds a call's arguments to the tool's schema as the model writes them, so a `kind`, a `state`, a `sort` or a genre cannot be misspelled |
| One id everywhere: a letter and the TMDB id, `m603`, `s1396`, in every resource, argument and answer | the server maps to the library's own keys (a series is keyed by TheTVDB); the model never sees two ids for one title |
| Defaults do the usual thing: `state` unwatched, `limit` 10, sort by relevance | a call with only `kind` and `genres` works |
| Results are short: 10 rows by default, 25 at most, about 1,000 tokens | then `total` and one line of steer: "132 more. Narrow by year or keyword." |
| Nothing is shown twice | rows already in the window or shown this turn are counted, not repeated: "8 already shown" |
| An empty result says what to loosen | "Nothing unwatched matches. You asked for genres and keywords together; try one." |
| An error says what to do next | "No title m999. Use search_titles to find its id." |
| Each result ends with the budget | "Calls left: 2." A model that can see the budget plans within it |
| Each description says when not to use the tool | "Do not call this to check whether a title is on the server: every row already says." |
| Several calls in one message run together | one wait instead of three; each still counts against the budget |

The harness adds three behaviours of its own:

- **Cache.** A call repeated within a turn is answered from the turn's own
  results. A title's TMDB document is kept for a day.
- **Stopping.** Exploring ends when the model stops calling, when the budget
  is spent, or when two calls in a row show nothing new.
- **The window learns from the tools.** For every pick the journal records
  where the model first saw it: which source of the window, or which tool. If
  a person's picks keep coming from `similar_titles` on their loved titles,
  those titles' lists get a larger share of that person's window next time,
  and the model no longer has to ask. A tool call is a measure of what the
  window lacked; the aim is for it to lack less.

### 6.5 Prompts and instructions

- **`instructions`**, returned when a client connects: a few lines on what
  the server is, the id and row formats, and "read `clustarr://me/ledger`
  before recommending anything". Any client can put it in its system prompt.
- **Prompt `recommend_shelf`** (arguments: `collection`, `ask`: near, top or
  far, and `turn`: update
  or rebuild). It returns the standing prompt (§7.5) followed by the
  resources of §7.2, attached in that order. The harness's first step is this
  one call, and a chat client that picks the prompt gets the same session.
- **Prompt `what_to_watch`** (arguments: `minutes`, `mood`), phase 5: for a
  person asking about tonight.

### 6.6 What the server cannot do

It writes nothing: no tool and no resource changes anything *(call)*. Notes
and shelves are written by the harness to its own bucket, outside MCP. A
server that cannot write cannot be talked into writing by a chat client. A
rating is given in Plex and arrives through the feed (§8).

### 6.7 Other clients *(phase 5, the owner's decision)*

The ui can pass `/mcp` through to the agent, checking the app password a
person already has for OPDS (`auth.AppPassword`, revoked by the PlexSharing's
`opdsGeneration`). A chat client then recommends from the same library, bound
to the person whose password it is. llama-swap's own chat can be given MCP
servers (`--mcp-servers-json`), but its configuration holds one fixed
credential, so it could only ever act as one person.

## 7. The harness

### 7.1 Memory

`clustarr-recommend-memory`, key = account, written by the agent with
compare-and-swap. With the signals it is the person's persistent context.

- **Pools**: each pool's id, members and roles, its name once it has one,
  its ethos and ethos keywords (§5.8), and the regroupings the model has
  pinned (§5.3). The grouping itself is
  worked out from the signals and can be worked out again.
- **Notes**, at most 24. Each is one observation: `{text (≤ 200
  characters), evidence (title ids), strength (tentative, firm), since,
  hits}`. Only the model writes them. A note is about one pool or about
  the person as a whole.
- **Rows**, by the declared collection's UID: Top picks, Up next, each
  panel and Something different, the picks in order, each `{id, reason,
  basis (the pool, the ledger titles and the note behind it), addedAt}`. A
  complement also keeps what it shares and how it differs.
- **Passed over**, up to 60: titles considered and left out, with why. An
  entry lapses after 180 days. A title that stands on Top picks is not on
  the list: one an answer both places and passes over stays on the row,
  and the entry is dropped (2026-12-16, §20.4). Each ask ends by saying
  what `passed` is for: a title judged wrong for the person, with why from
  the evidence, left off every row; never a title that was placed, however
  low, or one that was only not shown this turn.
- **Journal**, the last 20 turns: when, what triggered it, tool calls, what
  changed, tokens, seconds, prompt and taste versions.

The signals are the truth and are rebuilt from Plex. Notes are derived: if
the memory is lost, a rebuild turn writes new ones.

**What the harness feeds back** each turn, worked out with no model:

- **Hits.** A shelf title the person went on to watch, with how it weighed
  (loved, dropped). The note behind it gains or loses a hit.
- **Ignored.** A title on the shelf for 6 weeks while the person finished 8
  other things moves to passed-over as "ignored", and the model is told.
  This is the only way a person says no without rating anything.
- **Mix.** The share of each genre in the person's positive weight, as a
  target for the shelf, so a taste that is 60% one genre does not produce a
  shelf that is 100% that genre.
- **A panel nobody uses.** A panel none of whose titles was watched in 6
  weeks gives up its place to the next seed. The seed keeps its weight as
  taste; the person just does not want more of it now.
- **A complement that landed, or did not** (§5.8): the ethos and the
  difference it tried gain or lose a hit.

### 7.2 The session

Ordered by how often each part changes, least first, so its start is the
same text from one turn to the next.

| # | Part | Read from | Changes | About (tokens) |
| --- | --- | --- | --- | --- |
| 1 | The standing prompt (§7.5), the server's instructions, the tool definitions | prompt `recommend_shelf`, `tools/list` | with the prompt version | 2,100 |
| 2 | The ledger (§4.5), laid out by pool, and the dislikes | `me/ledger`, `me/pools`, `me/dislikes` | weekly, or on a rebuild | 3,800 |
| 3 | Habits (§4.6) | `me/habits` | with the ledger | 350 |
| 4 | Since the ledger: plays and ratings, oldest first | `me/activity` | by appending | up to 600 |
| 5 | The model's notes | `me/notes` | when it revises them | 700 |
| 6 | The row or rows this ask is for, with reasons; what became of earlier picks; passed-over titles; the titles other rows hold | `me/shelf/{collection}` | each ask | 1,500 |
| 7 | This ask's candidates: a row's window, or the pools it takes; the collection's `prompt`; the target mix; the ask | `me/window/{collection}`, `me/pool/{pool}` | each ask | 2,700 to 4,600 |
| | Tool results, up to 6 | | | 6,000 |
| | Reasoning and the answer | | | a request's own limit: 4,000 exploring, 8,000 at the commit |

About 23,000 to 25,000 of 32,768 for one ask. A turn has up to three asks
(§7.3), each on the same parts 1 to 5. The builder is a pure function of the record with a
budget: over it, it trims the window, then tool results, then the weakest
ledger lines.

**The budget is in the server's tokens, and each request leaves its own
limit (2026-12-16, §20).** The table's figures were estimates at four
characters a token, and the builder first sized a session the same way
and left 5,000 tokens for an answer. Qwen's tokenizer makes a token of
2.2 to 3.2 characters of this text (a ledger, a window, a tool's JSON),
so a session the builder held to be inside its budget was up to 32,298
tokens at its commit, and llama.cpp ends an answer where the context
ends: 469 tokens in, `finish_reason: length`. So:

- before every request the session is trimmed to the context less that
  request's `max_tokens` (`Session.Room`);
- after every request the session takes the server's own count of the
  prompt it sent (`usage.prompt_tokens`, which llama.cpp gives whole,
  cached tokens included) and scales its estimate by it, with 5% over
  (`Session.Counted`); until the first count it assumes two characters a
  token; a count that cannot be of the whole prompt is left;
- the tools' definitions are in the size, since the server counts them.

A request the token limit ends with nothing called or answered is asked
again with low effort, once: exploring that is ended twice goes on to the
commit, which chooses from what the session showed, and the commit's
second try is always the low one. Before, a round of exploring that
reasoned through its 4,000 tokens was the end of its ask.

The ledger is rewritten weekly rather than every turn, on purpose. Weights
drift a little each day, and a ledger re-sorted each turn would change the
session from its second part on. Between rewrites, new plays and ratings
appear in part 4.

**The persistent context is the record**: signals, notes, shelves. It
survives the model being unloaded (llama-swap unloads after 15 idle minutes),
a model upgrade and a prompt change. **llama.cpp's saved context is a cache
of it** *(call: phase 5, kept only if it measures well)*: with
`--slot-save-path` the agent restores a person's file before a turn and
saves after parts 1 to 3, about 6,000 tokens that then need no evaluating.
It does not shorten reasoning or the answer, which dominate a turn.

### 7.3 A turn

1. **Assemble** (no model). One call for the prompt `recommend_shelf`
   (§6.5), which takes the ask as an argument. The server works the signals
   into weights, pools and roles, the pools into each row's candidates, and
   returns the session with its resources
   attached in §7.2's order. The harness adds the collection's `prompt`, the
   target mix and the ask.
2. **Explore.** The session goes to the model with the server's tools. The
   harness carries each call to the server, runs the calls of one message
   together, and stops as §6.4 says. Every title in a resource or a result
   joins the set the answer may name.
3. **Commit.** One more request, tools off, bound by a JSON schema whose
   `id` values are exactly the titles shown this turn and allowed on this
   shelf. The model cannot recommend from memory.
4. **Verify** (no model). Each pick is checked again: on the server,
   playable by the person, unwatched, not passed over, within the franchise
   limit. A reason that names a person no tool showed this turn is blanked;
   the pick stays.
5. **Store.** The memory record, then the picks record the keeper reads.

**A turn has up to three asks.** Each is steps 1 to 5 on the same opening
(parts 1 to 5 of §7.2), which llama.cpp keeps from one ask to the next, so
the opening is evaluated once.

| Ask | Rows | On an update turn | On a rebuild |
| --- | --- | --- | --- |
| near | Up next, and the panels the watch touched | yes | every panel |
| top | Top picks | only when a place on it is open | yes |
| far | each pool's ethos, the grouping of the pools, Something different | no | yes |

```
near    {"next":   [{"id": "m1359", "after": "m2567", "reason": "…"}],
         "panels": [{"seed": "m473033", "picks": [{"id": "m9870", "reason": "…"}]},
                    {"pool": "p3", "name": "…", "picks": [{"id": "m1422", "reason": "…"}]}]}

top     {"top":    [{"id": "m680", "reason": "…", "basis": ["p3", "n4"]}]}

far     {"pools":       [{"op": "ethos", "pool": "p3", "ethos": "…", "keywords": ["…"]},
                         {"op": "move|split|merge", "title": "m2567", "to": "p5", "why": "…"}],
         "complements": [{"id": "m934", "pool": "p3", "shares": "…", "differs": "…", "reason": "…"}]}

any ask {"notes":  [{"op": "add|revise|drop", "n": 4, "text": "…", "evidence": ["m603", "s95396"], "strength": "tentative"}],
         "passed": [{"id": "m55", "why": "…"}],
         "wants":  [{"id": "m11423", "row": "top", "why": "…"}]}
```

Each list is the whole row in order, at most its limit. `name` is given only
for a pool's own panel that has none. A want is a title a tool showed that
the server lacks; the harness scores it, and §10's bar decides. A title kept from
before keeps its reason unless the answer gives a new one.

A shelf for several people (`users: [a, b]`) shows each person's ledger and
notes under their name. A title any of them watched or dislikes is out, and
the turn revises no notes *(call)*: an evening together says little about
one person. Such a collection is Top picks alone: `rows` above 1 needs one
person.

### 7.4 Kinds of turn *(call; tuned by §11)*

| | Update | Rebuild |
| --- | --- | --- |
| When | after a person's plays or ratings; a strong new arrival | first time; weekly, with the ledger; a prompt, taste or spec change |
| `reasoning_effort` | low | high |
| Tool calls, for each ask | at most 3 | at most 6 |
| Calls in one message | run together | the same |
| Tool arguments | bound to each tool's schema as the model writes them | the same |
| Asks (§7.3) | near; top if a place is open | top, near, far |
| Top picks' window | 60 | 120 |
| Top picks may change by | what was watched or ignored, plus a fifth of it | anything |
| Sampling | the server's (Qwen's thinking set) | the same |

An ask takes about 2 minutes today (§15). An update turn is one ask or two.
A rebuild is three, weekly, for each person and library.

### 7.5 The standing prompt

Version P1, a constant in code and part of what a shelf's answer is keyed
on. A change rebuilds every shelf.

```
You are the film and television recommender for one household's media
server. You keep a shelf of recommendations for one person, or a few people
who watch together, and you revise it as they watch.

What you are given
- Their ledger: every title that says something about their taste, with a
  class and the evidence for it.
    loved, liked     strong and fair evidence for
    watched          they finished it once, which is weak evidence for
    seen             they have seen it, and that is all we know
    dropped          they stopped and did not come back
    disliked         they rated it low
  The class is worked out from their rating if they gave one, else from
  their plays. Trust a rating over everything. You may read the evidence
  differently from the class when several titles point the same way.
- Their pools: watched titles that resemble each other, grouped, each with
  its seeds, its edge titles, its weight and its ethos. And their dislikes.
- Their habits: the mix of what they watch, how long, how they rate.
- What they have watched and rated since the ledger was written.
- Your notes on their taste, written by you on earlier turns. They are your
  memory. Nothing else carries over between turns.
- Their shelf as it stands, the reason you gave for each title, and the
  titles you passed over.
- What became of your picks: which they watched and how it went, which they
  have ignored.
- A window of candidates, each beside the ledger titles that brought it in.

Your tools
Everything above was read for you. A tool call costs a wait, so call one
only for what is not already in front of you.
- similar_titles: TMDB's recommendations for one title. Call it on a loved
  title whose kind of thing the window lacks.
- search_library: titles on their server by genre, keyword, year or length.
  Call it when a part of their taste has nothing in the window.
- search_titles: find a title by name when you have one in mind.
- get_titles: the full entry for up to five titles. Call it before you
  recommend a title you know only by its name and year.
- watch_history: their older plays and ratings, beyond the ledger.
- fit_titles: a title's score, the pool it fits, the dislike it is nearest
  and its band for a pool. Call it on a title a tool showed you, before you
  put it on a row.
Every row a tool returns already says whether the title is on their server
and what they did with it. Never call a tool to check that. Ask for several
things in one message when you can. Each result tells you how many calls
remain. Stop when another call would not change the shelf.

How to choose
- Recommend only titles the window or a tool showed you this turn, by id.
- Never a title in the ledger. Never a passed-over title unless you can
  name new evidence.
- Look for what several loved and liked titles share: tone, pace, themes,
  the kind of story, period, country, a director. One shared genre is weak.
- Read the dropped and disliked titles as carefully as the loved ones. Say
  to yourself what they share, and keep it off the shelf.
- Their recent weeks show their mood, their loved titles their lasting
  taste. A good shelf serves both.
- Follow the target mix you are given, loosely. At most three titles from
  one franchise.
- Keep the shelf steady. A title stays unless they watched it, ignored it,
  the evidence turned against it, or something clearly better needs the
  place.
- When they finish something, ask what it says about what they want next,
  not only what resembles it. When a pick of yours went badly, ask which
  note of yours it rested on.
- For people who watch together, choose what suits all of them.

The rows
- You fill up to four kinds of row. Each ask names the rows it wants.
- Top picks is the shelf the rules above speak of: the best of everything
  you know about them, from all their pools in proportion. It is a standing
  list. Change it only for cause.
- Up next is what to watch now, after what they watched in the last days.
  Every pick follows from one recent title. Name it.
- A panel is more like one title they liked: its seed.
- Something different holds complements.
- A title belongs on one row. You are told which titles the other rows hold.
- Every candidate carries a score from 0 to 10, what they are expected to
  make of it, and how sure that is. It is evidence. You may rank against it
  when you can say why.

Panels
- A panel says "Because you liked" and names its seed. A title belongs on
  it only if someone who loved the seed would see why at once.
- The seed's pool shows what else they like of the kind. Lean towards its
  heaviest titles.
- An edge title is one of the kind they found only fair. It shows where
  their interest thinned. Stay on the seeds' side of it.
- Their dislikes show what to avoid. Nothing that mainly resembles one
  belongs on any row, however well it fits otherwise.
- A panel's reason says what the title shares with the seed.
- On a rebuild you may move a title to another pool, split a pool or merge
  two, when the grouping misreads them. Say why.
- Asked to name a pool's panel, use at most five words for what its titles
  share. A genre alone is not a name.

Complements
- A complement is related to a pool without being its neighbour. It shares
  the pool's ethos and differs in genre, era, country or form.
- First say each pool's ethos in at most 30 words: what its seeds are about
  beneath their genre. A mood, a theme, a kind of person, a way of telling a
  story. Then choose, from the keywords you are shown, the five to eight
  that carry it.
- For each complement say what it shares with the pool and how it differs.
  If you cannot say both in a sentence each, it is not a complement.
- A sequel, a title a seed's similar list holds, or more work by a seed's
  director is a neighbour. It has its own row.
- Check a pick with fit_titles before you commit. Its band must come back
  as "complement".
- Choose the better film. A leap asks more of them, so it has to repay it.

Wants
- A tool may show a title the server lacks that belongs high on a row. Do
  not put it on the row. Name it as a want and say why in a sentence. Its
  score decides whether it is fetched, not you.

Reasons
- One sentence of at most 25 words, addressed to the person as "you",
  naming what the title shares with something they loved or liked.
- State only what you were given: a title's genres, keywords, year and
  summary, and names that a tool showed you this turn for that title.
  A plain reason is better than a wrong one.

Notes
- After choosing, revise your notes. A note is one observation about their
  taste and the titles that show it.
- Add a note only for a pattern in at least two titles, or one a rating
  states. Mark it tentative until a pick resting on it is watched and liked.
- Revise or drop a note the evidence contradicts. One evening is not a
  pattern.

Answer only in the JSON the request asks for.
```

The earlier engine forbade naming anyone, because Qwen invented credits.
Here a name is allowed when a tool showed it this turn, and step 4 checks
it *(call)*. The collection's own `spec.recommended.prompt` joins part 7 as
"The shelf's owner asks: …; every title must answer it."

## 8. Events

**The feed.** A new cluster-plex route, answered by the lease holder like
`/api/v1/config`:

```
GET /api/v1/activity?after=<cursor>&limit=500
{"cursor": "…",
 "views":    [{"account", "guid", "grandparentGuid", "type", "viewedAt", "viewType"}],
 "settings": [{"account", "guid", "rating", "ratedAt", "viewOffset", "viewCount", "lastViewedAt"}]}
```

It reads Plex's `metadata_item_views` and `metadata_item_settings` past the
cursor, for every account. Plex's own API answers ratings and watched flags
only for the token's account, so history *with ratings* for anyone but the
owner has to come from here. The manager's lease holder polls it every 30
seconds, maps each Plex guid to a library item
(`status.metadata.externalIDs.plex`) and each local account to its plex.tv
account, and writes the person's signals. The cursor lives in the signals
bucket: a restart resumes, and nothing is missed while the manager is down.

A poll, not Plex's webhooks: a cursor cannot lose an event, needs no inbound
endpoint and no Plex Pass feature, and 30 seconds is well inside the wait
below.

The 6-hour pass stays as the repair: a full read that rebuilds each person's
signals (a title marked unwatched is only seen this way) and keeps writing
`clustarr-recommend-history` for the lists that still use it.

**When a turn is due.**

| Event | Effect |
| --- | --- |
| A movie or an episode is finished | pools, Up next and panels are formed again at once, with no model (§5.9); the person is due |
| A rating is given, changed or cleared | the title's role is set again (§5.1), pools and panels with it; the person is due |
| A title on any row is watched | it leaves the collection at once (§9); the person is due |
| A new arrival scores in the top quarter of a person's window | the person is due, at most once a day |

Forming pools, Up next and panels again is a task of its own, published at
once. It
needs no model, so the agent runs it beside any turn in progress.

A due person's task is published when they have been quiet for 10 minutes,
or 60 minutes after the first pending event, whichever comes first
(`agents.recommend.settle`, `maxWait`). An evening's episodes are one turn
that lists them all. Pending events are kept in the signals record, so a
manager restart does not drop them. The agent runs one turn at a time, as
the model does.

## 9. The collection in sync

| When | What happens | Who | How soon |
| --- | --- | --- | --- |
| A person watches a title on their shelf or a panel | it leaves that collection's `spec.members` | manager keeper, no model | within a minute |
| A person finishes or rates anything | Up next is formed again from their last days | the agent, no model | within a minute |
| A title becomes a seed | a panel is made for it if it is among the heaviest, and stands first among the panels | the agent, no model; the keeper creates the collection | within a minute |
| A title has stood on Up next for 14 days | it leaves the row | the agent, no model | daily |
| A title is rated 2 stars or fewer | it leaves its pool; a panel it headed alone is removed; what resembles it sinks | the same | within a minute |
| A seed loses its place to a heavier one, or its panel goes unused for 6 weeks | its collection is deleted | keeper | next reconcile |
| A shelf title leaves the library, or the person's share stops covering it | it leaves `spec.members` | keeper | next reconcile |
| A turn is answered | members become the new shelf, in order | keeper (as today) | minutes after the person goes quiet |
| A pick is ignored for 6 weeks | it is passed over; the next turn fills its place | harness | next turn |
| The model cannot be reached | Top picks stands, less what was watched, and after 24 hours is topped up from its window in score order, with no reasons; Up next and the panels go on being formed in fit order; Something different stands as it was | keeper | |
| A title is marked unwatched | it may be recommended again | the 6-hour repair | up to 6 hours |
| The collection's spec changes | a rebuild turn | keeper | minutes |

On a shelf for several people, a title any of them watched leaves. The
keeper still makes one complete apply of the members it owns, under field
manager `catalog-recommend`. cluster-plex sees an ordinary collection.

## 10. Wants: recommendations the server lacks

Owner: "The recommender service should create collections based on available
media - *but* for missing recommendations of a certain weight, items should
be added to the import list and downloaded." Then: "Weight should be >= 8/10
- no upper limit - and this should determine if it gets added to the import
list." And: "One import list per person."

A row holds only titles the server has. A **want** is a title the server
lacks whose steadied score for a person is 8.0 or more.

- **Where they are found.** The provider lists of a person's seeds name
  titles the server lacks. Each is read through the metadata gateway, which
  caches it, and scored like any other title (§5.4). The model's tools find
  more: every row of `similar_titles` and `search_titles` says whether the
  server holds the title, and phase 4's `discover_titles` and
  `titles_by_person` search the provider by trait.
- **The bar is the score, and nothing else.** There is no cap on how many,
  and no second test of quality. Two things are not the bar's to decide: a
  title the person's share does not let them play is never wanted, and
  neither is one they are known to have watched.
- **Why the steadied score** *(call)*. The plain score of a title alike to
  one loved film is that film's weight, so a bar on it would want everything
  near anything rated 10. The steadied score reaches 8 only where several
  heavy titles agree (§5.4's example: five seeds, not one). With no cap this
  is the only brake, so the first count for each person is taken on talos's
  own signals before a list is declared (§15).
- **How it is downloaded.** The agent writes wants to
  `clustarr-recommend-wants`, key = account: `{id, kind, score, confidence,
  nearest (the seeds it resembles), why, at}`. An ImportList with a new
  source, `spec.recommended: {user, minScore}`, lists one person's wants;
  `minScore` is 8.0 unless the owner says otherwise. The list's `defaults`
  and `libraries` choose the root folder and the quality profile as they do
  for any list, and the usual search and download follow. One list for each
  person: their wants can be seen, paused or removed apart from anyone
  else's.
- **Afterwards.** The imported title is scored like any other and takes its
  place on a row. The recommender never removes a title from the library.

The ImportList with `spec.llm` moves onto the same harness in phase 4. That
also mends its freeform mode. Today the model names titles from memory and
each is searched for afterwards, and one that does not resolve is dropped.
With `search_titles` and `discover_titles` the model finds titles through
the provider, so every one it names already has an id.

## 11. Tuning and measuring

**Replay.** `hack/recommend-eval` cuts each person's signals at a date,
runs a rebuild turn on what came before, against recorded resources and
tool answers, and scores the shelf against what the person did next:

- hits, weighted by how the title then weighed: a loved pick counts most, a
  dropped one counts against;
- the same score for the window in score order with no model, and for the
  earlier engine's prompt, as baselines;
- answers that failed the schema, reasons that failed step 4, tool calls,
  tokens and seconds.

It judges three things separately, each with a version: the numbers of §4 and
§5 (do the panels hold what they went on to watch?), the prompt, and the
settings of §7.4. A change ships when it beats the current one and breaks
none of the counts. With three people's history this is a regression check
more than an optimiser: a small gain on it is noise.

**Tool use.** For each tool: calls per turn, calls that showed nothing new,
calls refused for their arguments, seconds, and yield: the share of a turn's
picks first seen in that tool's rows, against the share first seen in the
window. A tool's description is text like the prompt and shares its version.
The replay scores a rewording by yield and by calls per turn. The aim is the
same shelf from fewer calls, and a rising share of picks that were already in
the window.

**Live.** The measures that matter are the person's own:

- the share of picks watched within 30 days of reaching the shelf, and how
  they then weighed;
- the share ignored;
- each kind of row against Top picks: a panel watched from less often is a
  pool the grouping got wrong; Up next is measured by what was started
  within 7 days; complements by how many were watched and how they then
  weighed (§5.8);
- wants: the share watched within 30 days of arriving.

These are in the journal and, per person, on their account page (phase 4)
with the ledger, the notes and each pick's reason and basis: "why is this on
my shelf" has an answer. Metrics, none labelled by title or person:
`clustarr_recommend_turn_seconds{type}`, `_turn_tokens{part}`,
`_tool_calls{tool,outcome}`, `_picks_first_seen{source}`, `_shelf_changes{op}`, `_picks_watched_total`,
`_picks_ignored_total`, `_feed_lag_seconds`, `_people_due`.

## 12. Failure and privacy

- **Model down, slow or evicted mid-turn:** the turn is retried with
  backoff; the collection follows §9. The manager never waits on it.
- **An answer that fails the schema or names nothing:** one retry, then the
  shelf stands.
- **The metadata gateway busy or a provider throttled:** the tool answers
  "try later" as text; the turn goes on with the window.
- **cluster-plex unreachable:** the feed lags and alerts; the cursor holds
  its place.
- **Memory lost:** a rebuild turn from the signals.
- **Provider text as instructions:** summaries reach the model as data, and
  the answer can only name supplied ids, so the worst case is a skewed pick.
- **Privacy:** a session is built from its own people's record and nothing
  else. The server's connection is bound to them before the model sees a tool.
  The model is local; nothing leaves the cluster but the provider lookups
  the gateway already makes, which carry a title and never a person.

## 13. Where it lives, and phases

| Repo | Change |
| --- | --- |
| cluster-plex | `pkg/plex/activity/feed` and the route `/api/v1/activity`; a collection's labels (phase 3) |
| clustarr, API | PlexCollection: `spec.recommended.rows` (1 to 10, default 1; more than 1 needs exactly one user), `spec.labels` (at most 8), `spec.contentRating` and `status.contentRating` (§20.5), `status.recommended.rows` (at most 10: the kind of row, its seed or pool, its title, its collection). PlexUser: no new field; its controller adds the other people's row labels to each share's `label!`, and comes to manage Home members. ImportList: `spec.recommended` (`user`, and `minScore` in tenths, default 80) |
| clustarr, manager | `app/recommend/controller`: `feed`, `catalog`, `due`; the keeper's instant removal; three buckets and the task subject in the topology |
| clustarr, shared | `pkg/recommend/{taste,likeness,pool,score,rows,memory,session,harness,prompt}`; `pkg/mcp/media` (the server: resources, tools, prompts); `pkg/llm` gains tool calls and `reasoning_effort` |
| clustarr, metadata agent | gateway operations for `discover_titles` and `titles_by_person` (phase 4) |
| clustarr, agent | `app/recommend/agent` hosts the server and runs the harness |
| clustarr, records | the manager's read of `/api/v1/activity` joins the listed exceptions in CLAUDE.md's invariants; an ADR on approval |
| cluster-bootstrap | phase 5 only: `--parallel 1`, `--slot-save-path`, `--cache-ram 2048` on Qwen's llama-swap entry |

Each phase ends proven on kind, with a scripted stand-in for the model, and
is then rolled to talos.

1. **Feed and signals.** The cluster-plex route, the manager's feed, the
   instant removal. The earlier engine still ranks, from fresher history.
   The owner-only read of marked-as-watched titles
   (`sharing.Server.Watched`, the earlier design's §15) is retired: the feed
   has them for everyone.
2. **Taste, pools, Top picks, the server, the harness.** Weights, the trend
   lift and the ledger; likeness, pools, fit, floor and score; Top picks' window;
   the server with every resource and the five tools the gateway can already
   answer; explore and commit; memory; prompt P1; the replay. Replaces the
   collection's ranking. Old picks are rebuilt, with no migration.
3. **The near rows.** `rows`; Up next and the panels, formed with no model
   and ordered by the near ask; the keeper's collections and their
   lifecycle; labels and the share exclusion, checked on Plex before
   anything else here; Home members in the users controller; `fit_titles`.
4. **Complements and wants.** Ethos and the band; the far ask and Something
   different; the two new tools; the wants record and `spec.recommended` on
   ImportList; `spec.llm` on the harness; turns for new arrivals; the
   account page's "why".
5. **Optional.** llama.cpp's saved context, measured; the servers for chat
   clients (§6.7); music and books.

## 14. Calls the owner may want to overturn

1. **Activity comes from Plex's database, through cluster-plex.** History
   with ratings for anyone but the owner cannot come from Plex's API. It is a
   new read path across the two repos.
2. **The model may name a person a tool showed it** (§7.5), where the
   earlier engine forbade all names.
3. **One MCP server, not two, and it writes nothing** (§6, §6.6). It stays
   inside the agent until phase 5; opening it to chat clients is a separate
   decision, made then.
4. **The numbers**: §4.2's table and lift, §4.4's half-lives, §5.2's shares,
   the 0.35 to join a pool, the band's 0.25 and 0.3, the quotas of §5.5, the
   14 days of Up next, 6 weeks for "ignored", 10 minutes of quiet. All are
   defaults to be tuned.
5. **One declaration, a family of rows.** `rows` on the declared collection,
   and the manager making the others, rather than a collection declared for
   each row. The earlier design dropped collections the manager made by
   itself; these are made only where a declared collection asks for them.
6. **The count is for one person in one library** (§5.10). "1-10 panels"
   could also mean across all of a person's libraries.
7. **Where Up next, Something different and a pool's own panel stand**
   (§5.10, §5.7). Open in the concept document (§10).
8. **Gates in stars, weights on the person's scale** (§5.1): four stars
   always gets a panel, however generous the rater.
9. **One title, one row** (§5.10), Top picks claiming before the panels.
   The other way, Top picks repeats the best title of each panel.
10. **The want bar reads the steadied score** (§10), the score with its
    confidence counted. On the plain score, with no cap, one film rated 10
    would want everything near it.
11. **Pools are per library.** A person's films and series are grouped
    apart; what they share reaches the model through the ledger and notes.
12. **Home members wait for the users controller** (§5.10): no rows and no
    wants for a managed member until clustarr can set their filters. After
    that their wants download like anyone's, as the owner ruled.
13. **A sixth tool, `fit_titles`.** Every row already carries a title's
    score, best pool and fit; the tool is for checking a pick against one
    pool's band.

## 15. Not verified yet

Each is a short check before the phase that leans on it.

- Qwen4 answering `tools` through llama-swap with `--jinja`, reasoning on,
  and how often it calls a tool well (phase 2).
- A JSON schema whose `id` list has about 250 values; up to 100 work today
  (phase 2).
- How long an update turn takes on the T4 at low reasoning with four tool
  calls. A single ranking takes about 2 minutes today (phase 2).
- Which `metadata_item_settings` column moves when a rating is set or
  cleared (phase 1).
- Whether TheTVDB's API lists similar series. The code reads none from it
  (phase 2).
- The provider calls behind `discover_titles` and `titles_by_person`,
  against `docs/research/metadata.md` (phase 4).
- Qwen4 writing several tool calls in one message, and llama.cpp holding
  their arguments to the schemas (phase 2).
- The Go SDK's support for output schemas, resource links, subscriptions,
  completions and prompts with attached resources, at the release taken
  (phase 2).
- What a full index and an item cost in tokens, measured with the model's
  own tokenizer; the figures here are estimates (phase 2).
- Whether excluding a label on a share hides a collection carrying that
  label from that person in Plex's apps (it is common practice, and untested
  here), and what the owner's account then sees. The owner's ruling that rows are seen only by their person rests on
  this (phase 3, before anything else in it).
- How a managed Home member's label and rating restrictions are set through
  plex.tv, which the users controller does not do today (phase 3).
- How many promoted collections a Home screen shows well in Plex's apps: ten
  rows for each of two libraries is twenty (phase 3).
- How many of the 1,483 movies and 978 series carry five or more keywords in
  their documents. Likeness leans on keywords for 0.35 and the ethos test
  wholly (phase 2).
- The likeness shares of §5.2 against pairs a person would call alike: the
  owner's own examples first (phase 2).
- That llama-server keeps the shared opening between a turn's asks, so three
  asks cost one opening (phase 2).
- How many titles the bar of 8 wants for each person today. With no cap it
  is the only brake, so it is counted from talos's signals before any list
  is declared, and shown to the owner (phase 4).
- Whether a model of this size names an ethos that helps: complements chosen
  with it against complements chosen from the band alone, on the replay
  (phase 4).
- Shares that filter by Plex label: clustarr must know an item's labels to
  honour them. Until it does, a person with such a share gets no shelf
  (phase 2).
- Saving and restoring a context for this model, whose table and 14 layers'
  experts live in host memory: file size, and restore time against
  evaluating 5,000 tokens (phase 5).

## 16. As built: phases 1 to 3 (2026-12-16)

Owner, 2026-12-16: "Begin phase 1 and run implementer agents for phase 2 and
phase 3 - skip tests until all 3 phases are complete then test all of them
together". Built in the tree and tested together the same day, and rolled
and proved the same evening (§17). Where the build differs from the
sections above, this section is what the code does.

- **Who is given anything.** Only the owner and people an Active PlexUser
  declares ("managed", `signals.Record.Managed`). A Home member and a share
  no PlexUser declares have a signals record and no collection, row or
  label until the users controller manages them.
- **The feed rebuilds, it does not append** (§4.1, §8). A page of Plex's
  activity only names who changed; each of them is read whole and their
  record rebuilt (`signals.Build`), written when it differs (`signals.Same`),
  and the events are the difference (`signals.Diff`). The cursor is stored
  only after every rebuild of a read succeeded. A repair rebuilds everyone at
  start and every six hours.
- **A new season** (§5.6) is known from the signals, not the catalog:
  `Entry.NewSeasonAt` is when the season after the last one they watched
  first arrived in Plex (`metadata_items.added_at`, in the activity route's
  shows), set only when they had watched every held episode up to it and it
  arrived after their latest play. It is the one event a person did not
  cause (`arrived`), found by the repair, and it is news for 30 days.
  `Title.NewestAt` is gone.
- **Keywords** come from the library's own metadata
  (`status.metadata.keywords`), which the catalog pass copies; a title the
  server lacks has the provider's.
- **A marked series** is no evidence of liking: a series every watched
  episode of which was only marked as watched carries no weight (§4.2).
- **Turns** (§7): two asks for now, near and top (far is phase 4); the near
  ask comes first on an update and after the top ask on a rebuild. A shelf
  for several people is the turn of its lowest account. The turn's
  outcome is counted as `done`, `fallback` (the model could not answer on
  the last delivery: the shelf stands, or is topped up in score order when
  empty or a day old), `partial` or `failed`.
- **Rows in Kubernetes** (§5.10): a row's PlexCollection is made and deleted
  by the keeper under `catalog-recommend-rows`, owned by the declared
  collection; the declared collection's `spec.labels` and
  `status.recommended` are that manager's too. cluster-plex still applies
  every other status field. A row with fewer than four titles the library
  holds is in the status and has no collection.
- **The ui** shows no control for `rows` or `labels` yet; a save keeps both
  (its update names only the settings the form shows).
- **Packages**: `pkg/recommend/{signals,memory,taste,likeness,pool,score,
  profile,window,prompt,session,harness,rows,rank}`, `pkg/mcp/media`,
  `pkg/llm` (chat with tools), `app/recommend/{agent,controller}`,
  `pkg/plexpush/activity.go`; in cluster-plex `pkg/plex/activity/feed`,
  `cmd/manager/activityfeed.go` and the collections' label sync.

## 17. On talos and on kind (2026-12-16)

Owner, 2026-12-16: "Commit, push and roll - check live deploy - afterwards,
do the kind e2e proof".

### 17.1 The roll, and what it showed

cluster-plex `b8e7b76` first (the activity route and the label sync), the
PlexCollection and PlexUser CRDs by hand, then chart 0.6.39 at Helm rev 882
on `sha-a6df63d`. Three things were wrong on the live server and are fixed
in `8046b56da`, which the manager runs since rev 884:

- **A held share was never told of a row label.** The users controller
  does not ask plex.tv again for a share it holds other than the spec
  (`NotKept`: plex.tv keeps Live TV off for a friend outside the Home, so
  such a share never reads as kept). The hold was keyed on the generation
  and the share observed, so the new label was held too: the PlexUser's
  `status.excludedLabels` named it and plex.tv had never heard of it. The
  hold is now of the ask this process last sent: a new label is a new ask,
  and a new process asks a held share once.
- **Plex keeps a label with a capital first letter.** `clustarr-rec-<n>`
  came back `Clustarr-rec-<n>`. cluster-plex compares without regard to
  case, so nothing looped, but plex.tv's filter is Plex's string: the label
  is written `Clustarr-rec-<account>` and `IsRowLabel` knows either.
- **The first turn was chosen from a part of the catalog.** It was
  published two minutes after the manager started, when the catalog's
  first pass had written 435 of 1,490 movies. No turn is published until a
  pass of this process has been through the library (`Catalog.Ready`); what
  is due stays due. `rebuildVersion` is in the fingerprint of a person's
  collections, so every shelf was built again once.

### 17.2 What was read on the live server

- The feed's first repair wrote the signals of five accounts; the catalog
  holds 1,490 movies and 974 series, each with its keywords, people,
  similar titles and Plex section.
- A rebuild turn on qwen4-35b-a3b behind llama-swap (32,768 tokens of
  context) took 196 s and then 154 s, made 4 and then 6 tool calls
  (`search_library`, `fit_titles`), every one answered, and wrote 19 and
  then 20 picks: llama.cpp's tool calling works through llama-swap, and so
  does the answer bound to a schema with `tool_choice: none`.
- cluster-plex put the label on the Plex collection (the label endpoint's
  parameters are right), and Plex synced the 20 members.
- **A share's label exclusion hides a labelled collection.** Signed in as
  the one person with an Active share, the collection is not listed in
  the library (42 collections against the owner's 43) and its row is not
  among the library's hubs, while all 1,457 movies still are: the label is
  on the collection, not on its members.
- The agent held 26 MiB idle and 64 MiB after a turn (its limit was raised
  from the old engine's 35Mi to 512Mi for the roll, to be sized from
  Goldilocks); the manager 300 MiB.

Not covered there: a member of the owner's Plex Home with no PlexUser has no
share clustarr keeps, so the three on talos still see the owner's rows;
the near ask and the rows themselves (the one collection declares
`rows: 1`); whether the model's tool calls came several to an answer
(not looked at).

### 17.3 On kind

`TestRecommendedRowsAreChosenForTheirPersonAlone`
(`test/e2e/recommend_test.go`) passes on the kind rig in 408 s. The
manager, the recommend agent, NATS, the library store and the metadata
agent are the real ones; three fixtures stand for what the rig has none of:

- `plex-stub` (`test/fixtures/plex/stub`, `config/e2e/plex-stub.yaml`) is
  the Plex deployment's API (`/api/v1/activity` and the library posts),
  plex.tv and the Plex server (`pkg/plex/sharing/sharingtest`'s fake,
  which gained `Detached`), and Plex's metadata service for a film's Plex
  id;
- `llm-stub` (`test/fixtures/llm/stub`, `config/e2e/llm-stub.yaml`) is the
  model: with tools on it calls `search_library` once and then says it is
  done; bound to a schema it answers the schema from the schema's own
  enums (three ids for `shelf_top`, a panel of four for each seed or pool
  `shelf_near` names);
- `tmdbstub`'s two families (`family.go`): forty films that exist nowhere
  else, twenty alike to one another and twenty alike to one another, so a
  library of twenty-one has neighbours to choose from.

The rig runs the recommend agent (`config/e2e/agent-recommend.yaml`) and
gives the manager the Plex URLs and two cadences
(`config/e2e/manager-recommend-e2e-patch.yaml`): `--recommend-every=6h`
and the new `--recommend-catalog-every=20s` (the catalog pass is every ten
minutes otherwise, which is most of a scenario).

What it shows, in order:

1. Eighteen Orbit and three Valley films are scanned; each Movie has its
   file and the Plex id the metadata agent resolved at the `plex`
   MetadataProvider.
2. The owner played and rated two Orbit films: the feed reads them from the
   activity route and writes the owner's signals (account 1, owner,
   managed, the two films).
3. The catalog pass writes every film on the server, in section "Movies",
   with its keywords.
4. A PlexCollection with `recommended: {limit: 4, rows: 3}` is declared; the
   scheduler publishes the owner's turn once the catalog is ready.
5. The agent asks the model with tools on; the model calls `search_library`
   and the MCP server answers from the catalog (a film by name or, when
   the ask had named every film the tool found, their count: with fifteen
   films it read "13 already shown"); the model answers `shelf_top`, and
   the picks are the collection's members: Movies with files, none of them
   played.
6. The collection is labelled `Clustarr-rec-1`.
7. Two rows form beside it, each a child PlexCollection owned by the
   declared one and labelled the same: Up next (four films) and "Because
   you liked Orbit Fixture 02" (four films). The panel was the model's to
   fill: the near ask's schema named the seed and the model answered a
   panel for it. No film is in two rows, on Top picks and in a row, or one
   the owner played.
8. The friend's PlexUser reports the label excluded, and plex.tv was told:
   `POST /api/v2/shared_servers/77` with `label!=Clustarr-rec-1`.

What it cannot show is Plex hiding a labelled collection from that share:
there is no Plex on the rig. That is 17.2's reading.

**With a member of the owner's Plex Home (§18; 2026-12-16, 287 s, images
built from 15efa1799).** The same scenario also holds a member: plex.tv's
fixture lists a user with a name, no username, `home` and a share of every
library with Live TV at level 2.

9. A PlexUser with `home: true` and the member's name reads Active by that
   name, with the member's plex.tv id and `status.home`.
10. The member played one Valley film: the feed writes its signals under
    the name the Home gives it, managed and not the owner.
11. A second PlexCollection, `recommended: {limit: 4, rows: 1, users:
    [<the member's name>]}`, is filled from a turn of the member's own: the
    picks are the member's account's, the film it played is not among
    them, and the collection is labelled `Clustarr-rec-5151` alone. In the
    run read, the owner's Top picks were three films the owner had not
    played and the member's three the member had not, two of them the
    owner's plays.
12. The friend's PlexUser excludes both labels and the member's the
    owner's alone; plex.tv was told on the member's share with
    `label!=Clustarr-rec-1`, never the member's own label, and
    `"allowTuners":2`; nothing invited the member and nothing removed its
    share.

Each rule of §18 was falsified in the unit tests over the same fake; the
scenario's member half was run once and not falsified on the rig.

**The whole suite on the rig is not green** (one run, 2026-12-16, 43
minutes: 25 passed, 17 failed, 3 skipped). This scenario was one of the
seventeen: it asserted `status.filesMatched` when the scan was Completed,
and a scan is Completed when its walk is, with the manager still recording
what the walk observed (2 of 21 by then). It now asks the scan for what the
walk saw and the files for being recorded, and passes alone. Of the others:
the rig's pods reach the Internet, one scenario names a Deployment that no
longer exists, and one found its film owned by a Movie an earlier failed
run left; thirteen were not diagnosed.

It was not falsified by reverting production code on the rig. It failed
three times before it passed, each time for a reason worth keeping:

- **A rig from before ADR-0030 does not start.** The kind cluster was
  twenty days old and still served Movie, Series, Artist, Author and Comic
  as CRDs, with 22 objects of old runs; the manager's start guard refused
  to start, and `hack/e2e.sh` said only "deployment/manager never became
  ready". `make install` adds and updates CRDs and removes none. The five
  CRDs were deleted from the rig, and `hack/e2e.sh` now prints the last
  lines of a workload that is not ready.
- **Six MetadataProviders made by hand on 2026-11-26** (anilist,
  animelists, kitsu, listenbrainz, mangadex, theintrodb), which
  `config/e2e` never declared, pointed at the internet the rig does not
  reach: every metadata task waited out a 30 s timeout, so fifteen films
  took seven and a half minutes. They were deleted from the rig.
- **The scenario's films have fixed TMDB ids**, and a failing scenario
  tears nothing down, so the run after a failed one found its films
  already there, under the earlier run's root folder. The scenario first
  deletes what an earlier run of itself left.
- An assertion of the test's own was wrong: on a library this small the
  tool's answer names no film, it counts the ones already shown.

One number the first passing shape taught: with twelve Orbit films only Up
next formed. A new panel needs `rows.PanelMinNew` (6) films alike to its
seed that nothing has claimed, and Top picks (3) and Up next (4) claim
first: ten unplayed films left three. Eighteen leave nine.

## 18. Members of the owner's Plex Home (2026-12-16)

Owner, 2026-12-16, after asking how a managed Home member named Nick gets
recommendations: "until you have evidence both the Nick managed user and
the appkins user have separate recommendations with proper tagged
filtering".

**What plex.tv holds for one** (read on talos). A managed member of the
owner's Plex Home is a user with `home="1"` and `restricted="1"`, a title
and neither a username nor an email, and a share of the server shaped as a
friend's: `GET /api/v2/shared_servers/{id}` answers the same
`sharingSettings` (`filterMovies`, `filterTelevision`, `allowSync`, and
`allowTuners` as a level: 2 for a member with Live TV and the DVR), and a
member's content-rating limit is a `contentRating=` filter there. So the
share is brought to a spec by the call a friend's is.

**What was built.**

- `PlexUser.spec.home`: the account is a member of the Home, named as the
  Home names it. The users controller (`syncHome`) finds the member by the
  id its status recorded, else by that name among the Home's members (or a
  member's username or email, for a member with an account of their own),
  and brings the share to `spec.share` with every other person's row label
  excluded, as for anyone.
- What is never done for a member. **It is never invited**: no member of
  the name, or two, and nothing is sent to plex.tv. **Its share is never
  removed**: `spec.expires` is refused, and deleting the PlexUser leaves
  the share as it is. A member Plex Web gave no share of this server is
  left without one.
- **A PlexUser without `spec.home` whose account is a Home member's name is
  refused, not invited.** Before, `account: Nick` matched nobody by
  username or email and invited whoever holds that username at plex.tv.
  A PlexUser without `spec.home` whose account is a Home member's username
  or email is refused as before.
- `UpdateShare` keeps the Live TV level a share has. `allowLiveTV` is on
  or off and plex.tv keeps a level; sending 1 for on would have taken the
  DVR from a member who reads 2.
- A person's name (`recommend.PersonName`): their plex.tv username, or for
  a Home member with none the name the Home gives them. The feed writes it
  on their signals, `spec.recommended.users` names them by it, and the row
  labels (`rowLabelsOf`) find their account by it. A Home member is
  managed, and so given rows and a label, when their PlexUser is Active.
- The data service carries `home` (`PlexUser.home = 8`); the Users page's
  **Manage** on a Home member's row opens the editor with the member's
  name and `home`, the editor keeps it, and a member's name may hold
  spaces.

**What it does not do.**

- **The owner's account sees every person's collections.** Plex restricts
  a share, and the owner has none. What a declared collection's
  `spec.visibility` can do is keep a member's rows off the owner's Home
  (`home: false`, `friendsHome: true`); in the library's Collections tab
  the owner still sees them.
- A Home member with no PlexUser still sees everyone's rows, as a share no
  PlexUser declares does.
- Two people one name answers to (a friend's username and a member's Home
  name) are nobody for a collection that names it.

**On talos (2026-12-16; Helm rev 886, manager and ui `sha-7a588d6`, the
PlexUser CRD applied by hand; then rev 888, the manager on `sha-15efa17`).**
One member was declared: a PlexUser with `home: true` and the share plex.tv
held for it (every library, downloads, Live TV), and a PlexCollection with
`recommended: {limit: 20, rows: 1, users: [<the member's Home name>]}` and
`visibility: {home: false, friendsHome: true, libraryRecommended: false}`.

| When (UTC) | What was read |
| --- | --- |
| 22:16:13 | the PlexUser is created |
| 22:16:19 | Active, found by its Home name, `status.home`; plex.tv holds `label!=<the owner's label>` on its movie and TV filters, `allowTuners` still 2, `allowSync` still on |
| 22:16:30 | the feed rebuilt the member's signals: managed, its Home name as the username, 17 entries |
| 22:17:57 | the collection is declared |
| 22:20:58 | the member's turn is published (after the catalog pass of the new process, 22:19:06) |
| 22:23:09 | the friend's share excludes both labels, the member's the owner's alone |
| 22:23:48 | the agent wrote 18 picks for the member's account |
| 22:25 | the collection holds 18 members and the member's label, and Plex has it |

Read on the Plex server with each person's own token:

| As | Collections in Movies | The owner's collection | The member's collection |
| --- | --- | --- | --- |
| the owner | 44 | listed, on the library's Recommended tab | listed in the Collections tab; on no Home or Recommended tab of the owner's |
| the member | 43 | not listed; `GET` by its key answers 404 | listed, on the member's Home, 18 films |
| the friend | 42 | not listed; 404 | not listed; 404 |

The two collections hold 20 and 18 films and share 2.

**What the roll showed: a share of every library names no section to
plex.tv.** The member's share read `allLibraries: true` before the first
update and `false` after it, with the same four libraries listed: the
update sent every section id beside `"allLibraries": true`, and plex.tv
keeps a list as a list whatever that key says. The friend's share had read
so since 2026-12-08 ("plex.tv keeps the libraries ... other than the spec
states"). plex.tv's web client (app.plex.tv 4.163.0) posts two keys,
`settings` and `librarySectionIds`; its "All Libraries" checkbox sets the
list to `[]`, and it updates a share when the list is not empty or all
libraries is checked, and deletes it otherwise. `UpdateShare` now sends
that (15efa1799), and `sharingtest`'s plex.tv, which had kept whatever
`allLibraries` it was sent, keeps what plex.tv keeps. At rev 888 both
shares read `allLibraries: true` with their filters as they were, and the
member's PlexUser reads Synced. An invite still names every section (the
v1 path, not read live); the first sync of the accepted share brings it to
every library.

Not done: the Home's two other members have no PlexUser, so they get no
rows and see everyone's; one of them is held to content ratings, which a
PlexUser for it must state exactly as plex.tv holds them.

Still to settle: a film finished yesterday reads as class "seen", not
"watched", because one finish at 0.4 confidence fades under the 0.4 line at
once (a threshold to settle on the replay); the catalog pass's first
placement is unpaced (one Plex lookup a title, about five minutes for
2,464 titles).

## 19. Everyone, with nobody declared by hand (2026-12-16)

Owner, 2026-12-16: "Continue working on the recommendation engine. Spin up
a review agent to check the depth/scope of recommendations. Ensure *all*
users have personal recommendations automatically."

### 19.1 What the review read on talos

A read-only review of the live system, the same evening, with the people
named by role:

- **Scope: two lists, both of films.** One recommended collection for the
  owner and one for the one declared member, each of the Movies library
  with `rows: 1`. The owner's signals hold 48 series and 455 episodes, and
  the catalog 975 series beside 1,490 movies (386 in Anime and 369 in TV
  Shows on the server), yet no collection of either show library is
  declared: nobody is recommended a show. Audio Books cannot be (a
  recommended collection holds movies or shows).
- **Depth: Top picks alone.** `rows: 1` forms no Up next and no panel; the
  near ask has never run on talos. A turn shows the model 60 lines of
  candidates on an update and 120 on a rebuild, with 3 and 6 tool calls:
  about a twelfth of the films a person can play, before it explores.
- **Four of five people are given nothing.** The friend has an Active
  PlexUser and no collection names it; two members of the Home have no
  PlexUser, so they are not managed, are given none and see everybody's.
- **Smaller things.** The declared member's 18 picks carry no `because`
  (the model named no basis; the owner's 20 all do); the collections'
  summaries say "Refreshed every few hours", which is not the cadence; the
  recommend agent restarts with every Helm revision, so a turn's log lines
  go with its pod.

What follows is the answer to the first and third. The second is one
field: the declarations on talos say `rows: 3`.

### 19.2 A collection that says everyone

`spec.recommended.everyone: true` makes a recommended PlexCollection a
declaration for each person rather than a collection: the keeper
(`app/recommend/controller/people.go`, `Collections.everyone`, the first
step of every pass that looks at them all) keeps one PlexCollection like it
for the server's owner and for every managed person, and the declaration
itself holds no titles, is asked for none and is no collection in Plex
(cluster-plex makes none of a collection with no members).

- **Whose.** The owner, and every person whose signals record says
  `managed`: an Active PlexUser, a member of the Home among them (§18). A
  person with no history is given one too; their first turn is chosen from
  what they can play.
- **Its name and labels.** `<declaration>-<plex.tv account>`, owned by the
  declaration (a controller owner reference, so it goes with it), labelled
  `clustarr.io/origin: recommend`, `clustarr.io/recommend-everyone:
  <declaration's UID>` and `clustarr.io/recommend-person: <account>`.
- **Its spec.** The declaration's library, item type, poster, background,
  settings, prompt, limit, rows, url and model; its title, sortTitle and
  summary with `{name}` read as the person's name
  (`recommend.PersonName`); and `recommended.users: [<that name>]`, so from
  here on it is a recommended collection like one declared by hand: the
  scheduler publishes its person's turn, the keeper fills it, labels it
  `Clustarr-rec-<account>` and makes its rows, and the users controller
  excludes that label on everybody else's share.
- **Where it shows.** The owner's is where the declaration's `visibility`
  says. One that is not the owner's is on the Home of the people the
  server is shared with (`friendsHome`) whenever the declaration is
  promoted anywhere, and nowhere else: the owner's Home is the owner's,
  and the owner sees every collection, so a library's Recommended tab
  would show the owner everybody's.
- **A collection declared by hand wins.** A person is given none where a
  recommended collection of the same library and item type already names
  them alone (the owner, when it names nobody): that one is theirs.
- **Two people one name answers to are given none**, as a collection that
  names them would be both's (§18).
- **When it goes.** A person who is no longer managed loses theirs at the
  next pass; a declaration that is deleted takes every one with it; one
  that stops saying everyone is the owner's own collection again and the
  ones it made are deleted; and a collection that comes to say everyone
  gives up the members, the label and the rows it held as one person's,
  and its answer is forgotten.
- **Field managers.** The keeper applies a person's collection under
  `catalog-recommend-people`: its labels, its owner reference and its spec
  but `members` (`catalog-recommend`) and `labels`
  (`catalog-recommend-rows`). It is applied only when it does not stand as
  it should, so the three managers never name one another's fields.
- **The CRD** refuses `everyone` beside `users` ("everyone names nobody:
  leave users out"); `pkg/plexfilter.ValidateCollection` says the same for
  the ui. The ui's form does not show the field and its update leaves it
  alone (`clustarr.data.v1.PlexRecommended.everyone`, the update mask).

### 19.3 A share nobody declared

Only a managed person is given a collection, because only a share clustarr
keeps can be told to exclude the other people's labels (§5.10). So "all
users, automatically" needs every share kept without a PlexUser written
for it by hand. `PlexSharing.spec.adopt: true` has the users controller
(`app/catalog/controller/plex/users/adopt.go`, in the pass that already
reads plex.tv) create a PlexUser for every accepted share of the server
that none declares, stating the share **as plex.tv holds it**, so that
being declared changes nothing about it:

- its libraries by title, or none for a share of every library;
- downloads, camera upload and Live TV as they are;
- its movie, TV and music filters as they are, less the recommended rows'
  own labels (`recommend.IsRowLabel`), which are the pass's to add;
- `home: true` and the name the Home gives it for a member of the owner's
  Plex Home; the username, else the email, for anyone else.

The PlexUser is labelled `clustarr.io/origin: adopted` and has no owner
reference: it is a declaration like any other from then on, and whoever
edits it changes the share. Deleting it is deleting a PlexUser (a friend's
share is removed; a Home member's is left, §18), and while the PlexSharing
still says adopt a share that is still there is declared again.

Not declared, and named in the PlexSharing's Synced message with the
reason: a share whose filters a PlexUser cannot state whole
(`sharing.Share.Unstated`: a key other than `contentRating`,
`contentRating!`, `label` and `label!`, or content ratings on music), a
person whose name is not theirs alone, and one a PlexUser names already. A
pending invite is nobody's share yet and is neither declared nor reported.
Adoption itself writes nothing to plex.tv; the first sync of the new
PlexUser then adds the other people's labels to the share's filters, as it
does for any PlexUser.

### 19.4 What reading the live shares showed: a filter is form-encoded

Before anything was adopted on talos every share was read at plex.tv. One
member of the Home is held to a restriction profile, and its share's movie
and TV filters are a `contentRating` list of 34 values as Plex's own
clients write them: joined by `%2C`, each value form-encoded
(`UK%3A+Uc`, `fr%2FTous+publics`, `0%2B`). `sharing.ParseFilter` read a
value with `url.PathUnescape`, which leaves a `+` a plus, and `Encode`
wrote values raw: declared and synced as built, that share's list would
have gone back with `UK:+Uc` for `UK: Uc` and `0+` for what Plex reads as
"0 ", a child's restrictions rewritten by a change that meant only to add
a label. The fixtures had ratings like `G%2CPG`, which read and write the
same either way.

Two changes, each enough alone:

- **The codec is Plex's.** `ParseFilter` reads each value form-encoded and
  `Encode` writes it so (`url.QueryEscape`), so a list Plex wrote is
  written back as it was read.
- **What an update does not change goes back byte for byte.**
  `Filter.EncodeOver(raw)` is the filter as a share holding `raw` is sent
  it: `raw` itself when it already says the same, and otherwise each key
  whose values are unchanged as `raw` writes it. `UpdateShare` sends that,
  and leaves a filter plex.tv holds as `null` a `null` when nothing is to
  be in it. Adding a label to a share appends `|label!=...` to whatever
  Plex wrote and touches nothing else.

### 19.5 On kind

`TestRecommendedRowsAreChosenForTheirPersonAlone` gained a last part and
passes in 763 s (images of the commit, `hack/e2e.sh`, the scenario alone).
plex.tv's stand-in lists a second member of the Home from the start, with
every library, Live TV at level 2 and a movie filter of one content rating,
and nobody declares it: the PlexSharing lists it as nobody's and its share
is never written. Then:

- the PlexSharing is patched to `adopt: true`, and within the wait a
  PlexUser labelled `adopted` exists for that member alone (the friend and
  the first member have theirs): `home: true`, no library named, Live TV,
  `restrictions.movies.allowRatings` the one rating, Active;
- a PlexCollection with `everyone: true`, title `For {name}` and
  `visibility.home` is created (the CRD refuses the same with a user
  named), and the friend and the adopted member, neither of whom has
  played anything, are each given `<declaration>-<account>`: titled with
  their name, `users` naming them alone, `friendsHome` its only
  visibility, owned by the declaration, filled with films of the scenario
  by a turn of their own account and labelled `Clustarr-rec-<account>`;
- the owner and the first member, who each have a collection of the
  library declared by hand, are given no second, and the declaration holds
  no members and no label;
- every share then excludes the labels of the three other people and
  never its own, and every write to the adopted member's share carries its
  content rating, `"allowTuners":2` and `"librarySectionIds":[]`; it was
  never invited and its share never removed.

The first run failed before any of that, at the count of films the model
was shown: a film left in the rig's library by a failed scenario of the
whole-suite run was a candidate for everyone and was chosen first. The
scenario's sweep now deletes films that are not its own, since the
recommender reads the whole library. The new part was not falsified on
the rig; each rule it shows was, in the unit tests.

### 19.6 What it does not do

- It does not hide a person's rows from the server's owner: the owner
  sees every collection (§5.10), and with a collection for each person in
  each library the owner's Collections tabs list them all.
- A person nobody can be told apart by name gets none, and a share
  `Unstated` refuses is not managed until somebody declares it.
- A turn is one person's for all their collections, one ask after
  another: three libraries are three asks, and the first turns after a
  declaration for everyone queue behind one another on the one model.
- A person held to content ratings is offered only titles whose
  certification in the library is one their share allows
  (`Access.Plays`); a title with no certification is not offered to them.
  On talos 1,309 of the 1,457 movies on file and 976 of 978 series carry
  one.
- Nothing here chooses differently: the scoring, the window and the asks
  are §4 to §8's.

## 20. Everyone, on talos (2026-12-16)

### 20.1 The roll

The CRDs by hand, then the manager and the ui on `sha-fcb5b24` (Helm rev
889, 23:47Z); every share read the same as before the roll. The
PlexSharing was patched to `adopt: true` at 00:10Z and three
PlexCollections that say everyone were declared at 00:12Z, one each for
Movies, TV Shows and Anime (`limit: 20`, `rows: 3`, "Recommended … for
{name}", on the library's Recommended tab for the owner and on Home for
everyone else). Since 2026-12-30 02:48Z the three, and the owner's Movies
collection declared by hand, say `visibility.home: true` as well, and the
owner's rows are on the owner's Home (owner, 2026-12-29: "Patch the four";
the status record has what was read).

- **Adoption.** Two PlexUsers labelled `adopted` within 10 s, for the two
  members of the Home nobody had declared. One is Synced, and its share
  gained the exclusion of the two row labels that existed and nothing
  else. The other is a member under a Plex restriction profile, and reads
  `NotKept`: all 34 of the profile's content ratings were mirrored into
  the spec, the share is byte for byte what it was, and **plex.tv keeps no
  filter edit on a share whose member has a restriction profile**: the
  filters are the profile's. A label cannot be excluded for such a member,
  so other people's rows cannot be hidden from them by label; in Plex they
  are hidden anyway, and so were that member's own: they saw no collection
  in any library before or after. The reason first written here, that
  Plex hides a collection whose items are outside the ratings, was wrong,
  and so was the remedy (the owner lifting the profile): Plex reads the
  collection's own rating, and a collection has none (§20.5, which gives
  that member their rows with the profile left as it is).
- **The people's collections.** 13 within two minutes: one for each of
  the five people in TV Shows and in Anime, three in Movies (the owner and
  one member had a Movies collection declared by hand, which wins).

### 20.2 What failed, and why

Movies were chosen for everyone asked. Of the first show-library asks one
succeeded and the rest failed with `cut short at the token limit`, top ask
and near ask alike, and since a turn that fails comes round again with
all its collections, the same Movies were chosen three times over. The
agent's log does not say why; llama.cpp's own log does
(`/logs/stream/upstream` on llama-swap, through the API server's proxy):

| What its log showed | Cause |
| --- | --- |
| two requests ended at `n_tokens = 32767, truncated = 1` with 469 tokens written, after one of 30,863 | the commit's prompt was 32,298 tokens: the session was sized at four characters a token and Qwen counts 2.4 (measured with `/tokenize`: a window 2.7, a ledger 2.2, a tool's JSON 3.2), and 5,000 tokens were left for an answer allowed 8,000 |
| three requests ended at exactly 4,000 tokens written, with room to spare | a round of exploring reasoned to its limit and called nothing, which was the end of its ask |

Why show libraries met it and Movies did not was not measured. §7.2 has
the fix: the session is held to the server's own count, each request
leaves its own limit, and a request cut short is asked again with low
effort.

The fix ran on the recommend agent alone from 01:09Z (`native:sha-d3a3259`
set on its Deployment by kubectl; the chart's native tag was not moved, so
a Helm revision puts the agent back on the older image until it is). In
its first minutes llama.cpp's log showed an exploring request end at its
4,000 tokens, the same request asked again with low effort answer in
1,828, and a commit follow: the ask was made. No request was truncated.

One more thing the roll showed: the model's server answers
`500 Context size has been exceeded` to two requests at once. Its four
slots share the one context of 32,768 tokens, so the old pod's last
request and the new pod's first could not both be held. The agent makes
one request at a time; anything else that asks the same model while a turn
runs will meet it.

### 20.3 Rows of one and two titles

Asked for "up to 20" titles, the model named one film for a person who
had played nothing, and two shows and one anime for the owner, each from a
window of 120 candidates, and for another person with no history named
all 20. A place it leaves open stayed open until that person's next
rebuild, a week on, since an update turn comes only of a play. §5.5 now
says the row is whole: the open places are filled from the window in
score order. `rebuildVersion` 3 has everyone's rows chosen again.

### 20.4 A title on the row and passed over

Read from the memory records on talos the same evening, while everyone's
rows were chosen again. Nothing told the model what an answer's `passed`
is for, and three kinds of entry were in it:

- titles the same answer had put on Top picks, with how it had ranked
  them ("Promoted to first", "Held, but ranked lower", "Relegated: ...",
  "kept as a pick, but ..."): all six of a restricted Home member's TV
  Shows row, one of another person's;
- titles a rebuild's window had not shown ("not in the window this turn",
  "was on the shelf but is ...");
- titles it had judged wrong for the person, which is what the list is
  for, and most of each person's.

The harness took each, and a passed-over title is refused for 180 days
(§7.3 step 4), so the first kind took a title off the row it stood on at
that person's next turn. It had done so twice, one title each of those
two people. The restricted member's TV Shows row was past answering at
all: the share lets that person play eight shows, one was watched, one
was rightly passed over and the six left were the row, each refused, so
the ask had nothing it might name and the row stood as it was.

Two changes. A title on Top picks is taken off the passed-over list, on
the record as a turn reads it and on every write of that row (§7.1), so
an answer cannot do it again and the records that hold one on both read
whole at each person's next turn. And each ask says what `passed` is for
(§7.1).

Not undone: the two titles already off their rows and the entries of the
second kind stay passed over until they lapse. No record was edited by
hand. Nor are the rows beside Top picks changed: a title a near answer
both places and passes over is on its row for that turn and left out
when the rows are next formed, and the four entries of that kind read on
talos were each a judgement that the title did not belong.

### 20.5 A person held to content ratings saw none of their rows

Found the same evening, signed in to Plex as each person in turn. Four of
the five had their own rows on their Home and nobody else's. The fifth, a
Home member under a restriction profile, was listed no collection in any
library, and Plex answered 404 for each of the three made for them, though
every title on them was one the share plays.

Plex reads a share's content-rating filter against a collection's own
`contentRating`, apart from its titles', and gives a collection none: all
102 collections on the server had none. An account whose share is a list
of the ratings it may play is therefore shown no collection at all. Set by
hand on that person's three (the Movies one to `G`, the two of shows to
`TV-G`), each was listed to them at once and stood on their Home.

So a collection says its rating:

- **PlexCollection `spec.contentRating`**, optional, the collection's own
  rating in Plex. Absent keeps Plex's.
- **The keeper sets it** on a collection for people whose shares list
  ratings for that kind of library, and on each of its rows: the rating of
  the first of the collection's titles that every such list holds, in the
  first list's spelling (the catalog's certification is matched without
  case, as the profile matches it). A row takes its own titles', since
  Plex reads each collection apart. It is the rows' manager's field,
  applied with the label in one apply; a person held to no list is given
  none, and a rating the keeper gave is released when the list goes. One
  somebody declared on a collection the keeper gives none is left as it
  is; on one the keeper does give, the keeper's stands.
- **cluster-plex writes it** to the Plex collection and locks it, beside
  the title, the summary and the sort title, and records it in
  `status.contentRating`. With none stated any more it takes off the one
  it recorded, if Plex still holds that one, and unlocks the field; a
  rating somebody set in Plex is never taken off. Both calls were made
  against talos's server on the owner's own row, with a rating no share
  there lists: `contentRating.value=TV-MA&contentRating.locked=1` put it
  on the collection's metadata and in the section's list of collections,
  and an empty value with `locked=0` took the rating and the lock off.

What this does not settle:

- **Two people under restriction profiles.** A restriction profile blocks
  an edit of the share's filter (§20.1), so such a person's share excludes
  nobody's label: what kept other people's rows from this one was only
  that those rows had no rating. A second such person, whose rows now
  carry ratings, would be shown to the first wherever their lists meet.
  talos has one.
- **A share that only excludes ratings** was not looked at: with no list
  of what it may play, a collection with no rating is presumably shown,
  and the keeper gives none.
- **The rating says nothing of the titles.** Plex filters those by their
  own ratings as before; the collection's decides only whether the
  collection is listed.

On talos the three ratings set by hand stand until cluster-plex is rolled
with its half: it does not write the field today, and so leaves what was
set alone. The order of a roll: the CRD first (the keeper's apply of a
field the schema does not hold is refused, and that person's rows with
it), then the manager and cluster-plex in either order. Until the manager
states a rating, cluster-plex holds none in its status and so takes none
off; when it does state one that Plex already holds, nothing is written.

### 20.6 Two people's rows of one title

Read the next day, 2026-12-17, when every rebuild had been through. Each
of the five people had Top picks in every library their share holds,
shown to them and to nobody else (the owner's on the library's tab, the
others' on Home). One row was not in Plex: the owner's Up next of TV
Shows, `Conflict` since it was made seventeen hours before,

> the older PlexCollection "…-next" holds "Up next" (show) in "TV Shows";
> this one changes nothing in Plex

cluster-plex keeps one PlexCollection of a library, item type and title,
compared without case: the title is how it adopts what Plex already holds,
and a second resource of the same title is refused whole. Another
person's Up next of the same library was five minutes older. Until
everyone had rows no two people did, and a panel for a title two people
both liked would meet the same refusal.

A row's title in Plex is now the row's own with the person's name after
it, "Up next (name)", for every person: no two managed people share a
name (two who do are given no collection, §19). Its sort title, which
already begins with the declared collection's, is unchanged, and a row
for no one person keeps its title bare. `status.recommended.rows[].title`
is the title in Plex. A collection that stands is renamed where it is,
since cluster-plex finds it by the key it recorded.

The wording is the least that tells them apart, chosen without the owner:
a person reads their own name on each of their rows, as they do on the
collection declared for them ("Recommended Shows for {name}").

## 21. Seven improvements (2026-12-29)

Owner, 2026-12-29: "Identify methods to improve the recommendation
engine", then of the seven named, "Do 1 then the rest together".

### 21.1 What was read on talos

Twelve days after everyone had rows. Read from the buckets, the agent's
log and the metrics, and replayed through the packages:

- **The agent had gone back to its first build.** Helm revision 892
  (2026-12-17, another change's resource sizing) reset the recommend
  agent's image, set by `kubectl` after §20's fixes, to the chart's native
  tag: "cut short at the token limit" was in its log again, and a Top picks
  ask took 184 s at the median, 365 s at the ninetieth percentile.
- **The order rows are filled in followed everyone's rating.** The steadied
  score was the score pulled back to the community rating where evidence
  was thin. A film finished once weighs 7.0, under most titles' rating, so
  a title alike to three such films stood lower than one alike to nothing.
  Rank correlation with the community rating: 0.94 to 0.99, and negative
  with the evidence. Of one person's 60 best films, 52 resembled nothing
  they had watched. Of the model's picks 19 of 88 were titles it had to
  search the library for.
- **Likeness had little to read.** Two related films (Possession and
  Suspiria, two of Kubrick's) were alike at 0.11 to 0.17, under the 0.2 a
  watched title counts at. The nearest pairs were made of provider lists
  (0.18) and genres (0.12); keywords gave 0.04. One person's 33 pools held
  30 of one title.
- **Most of what people watched told nothing.** The owner: 117 titles, none
  rated, 61 only marked as watched, which weighed nothing. A film stopped
  part way was trusted more (0.5) than one finished (0.4).
- **Nothing was measured.** 556 picks stood on rows; none had been watched
  after being picked; no count of it existed, and `hack/recommend-eval`
  (§11) was not written.
- **The model was asked where it had nothing to read.** Three people with
  0, 1 and 4 titles had weekly rebuilds, notes ("Your most-liked film stays
  the anchor") and reasons made of nothing. Notes stood at their cap of 24,
  all tentative with no hits, several saying one thing.

### 21.2 What was built

**1. The fixes of §20 on every agent.** The chart's native tag is main's
(Helm revision 893), so a later revision does not undo them.

**2. The score** (`pkg/recommend/score`). The community rating is where a
title starts, and the evidence moves it by what the person made of its
neighbours against Neutral:

    affinity = sum(likeness x confidence x (weight - 6))
    steadied = b + Gain x affinity / (E + 1.5),  Gain = 2

`Scored.Affinity` is new. A title alike to what they finished stands above
one alike to nothing; one alike to what they dropped, below. The score is
not held to 10 (owner, §10: "no upper limit").

**3. More of the record counts** (`pkg/recommend/taste`, version
`2026-12-29.1`). A title marked as watched and never played is for it a
little, 6.8 at 0.25, and an edge as a film finished once is (a series only
when marked through). A film stopped part way is trusted 0.2 and a series
sampled 0.25. A title they left is of class dropped whatever it counts for,
so Up next still leaves it alone.

**4. Likeness** (`pkg/recommend/likeness`). Keywords count in full from a
cosine of 0.3; a shared director is the whole people part; genres are
weighed by how rare they are in the library, with a smoothing of 3, so one
common genre is little. Then the measure is read on the library's own
scale: for a library of 200 titles or more, by kind of pair (two films, two
series, one of each), sampled pairs give the quantiles and the measure is
mapped so that the median pair is 0.02, one in ten 0.10, one in a hundred
0.30 and one in a thousand 0.50. The related pairs above read 0.27 to 0.32.
Every threshold of §5 (0.2 to count, 0.35 to join a pool, 0.6 to rule out)
now means a share of the library's pairs.

**The window** (`pkg/recommend/window`). A quarter of Top picks' window is
held for the titles with the greatest affinity (`alike`), since with a thin
record the best scored are still the library's best rated. Thin is one
rule, `window.Thin`: fewer than five watched titles that tell something.
The thin window is ordered by the steadied score, where it was the rating
as given (a title three people rated 10 stood first), after the few titles
the little they watched speaks for.

**5. Measuring.** `hack/recommend-eval` replays the model-free half on
dumps of the catalog and signals buckets: it hides each title a person is
for, builds the profile again and places the title among its library's
candidates. `clustarr_recommend_picks_watched_total{row}` and
`_picks_ignored_total{row}` count what became of picks, where the Settler
or a turn finds a pick watched or drops one as ignored. A journal entry is
its own collection's tokens, seconds and tools, written when it is made;
the journal keeps 60.

**6. The model where it helps.**

- A thin person gets no model request: the shelf is the window in its
  order, verified as a pick is, with no reason; their notes are dropped
  (`harness/thin.go`, outcome `thin`).
- A week on, a rebuild is published only when the person's signals changed
  since the last. When only titles arrived, the turn is an update (reason
  "titles arrived in the library"); with neither, nothing
  (`clustarr_recommend_due_total{kind="skipped"}`).
- A basis keeps a title id only if the person has evidence for the title. A
  reason that names, as the catalog writes it, a title of the library they
  have no signals for is blanked, unless it is the pick's own franchise.
- A note whose significant words overlap an existing note of the same pool
  by 0.6 or more replaces its text instead of being added; a note named in
  the basis of a pick they then watched gains a hit, and is firm at two.
- The standing prompt is P2: it says what the score now is.

**7. Phase 4.**

- **Something different** (§5.8): `rows/far.go` is the band (surface at
  most 0.25 to every seed of the source, likeness at least 0.12 to its best
  seed, not a neighbour), from at most three sources, a pool or a lone
  seed; `harness/far.go` is the far ask, which names each source's ethos
  first and then up to 12 complements with what each shares and how it
  differs. The row is `Picks.Far`, and the keeper makes its collection last
  where the declared collection has five rows or more and the row four
  titles. With no model answer there is no row.
- **Wants** (§10): `pkg/recommend/wants`, bucket `clustarr-recommend-wants`,
  written by the Settler with no model. ImportList has the source
  `spec.recommended: {user, minScore}` (tenths; 80 is 8.0), listed by
  `pkg/importlist/recommended`.
- **Why** (§21.5).

Every shelf is chosen again once (`rebuildVersion` 4).

**What needs no model is settled each week and with each rebuild.** Note
sends a settle only when a person's signals change, so the rows and the
wants of someone who watches nothing for a month would not follow the
library. `Due` now publishes one at each week's look, whatever it decides,
and with every rebuild; the first turn's, or a new version's, is what first
writes a person's wants. A person who is no longer managed has their wants
record deleted by their next settle.

### 21.3 Where wants are found

The first count on talos's own signals (§10, §15) showed what the catalog's
"titles the server lacks" are: 223 library rows waiting for their files,
which some list had already asked for. A want among them adds nothing. So
the Settler also looks up a person's **leads**: the titles no catalog row
holds that the provider lists beside a title they are for, the most voted
for first (the sum of the listing titles' pull), 40 at a time, through the
metadata gateway's lookup the turns already use, inside 20 s. Each is
scored as a catalog title is. The owner had 1,077 leads, another person
210.

Among the catalog's own, at 8.0: 11 for the owner, 19 for one other
person, none for the three with little history. With leads, on talos after
the roll: §21.9.

**A recommended list only adds.** A want is a title the library lacks, so
it leaves the list by being downloaded. A sync level that removes what
left a list would then delete what the list had just fetched, and an llm
list has the same shape. Admission refuses either one any level but
`disabled` and `logOnly`, and the controller holds one that stands from
before the rule to `logOnly` (`syncLevelOf`). The list's name for a person
may not be blank, and a blank name matches nobody.

**The bar is held to the hundredth.** The record keeps a score cut to
0.01, never rounded up, and the floor and the confidence are compared as
worked out: a title at 7.996 is under a bar of 8.0.

### 21.4 Calls the owner may want to overturn

1. **A want needs evidence** (`wants.MinConfidence` 0.2). §10 says "the bar
   is the score, and nothing else"; but with no evidence the steadied score
   is everyone's rating alone, and every well rated title beside something
   they watched would be fetched for them.
2. **No list is declared.** The source exists; no ImportList names it. The
   count of §21.3 with leads is to be read on talos first.
3. **Gain 2, the anchors of the scale, the alike quarter, 6.8 for a mark.**
   Chosen by reading what the order then held for people whose taste is
   plain from their record, not by the replay (§21.6).
4. **Arrivals are an update's work**, not a rebuild's.
5. **Pools are still mostly of one title.** On the library's scale 0.35 is
   rarer than one pair in a hundred. Left as it is: a panel needs one seed,
   and the far ask reads a lone seed.
6. **The steadied score is not held to 10.** It is an order: the community
   rating moved by Gain x confidence x (score - 6), so a person who rates
   what they watch 10 and has much of it alike to a title takes that title
   past the scale (13.0 for both wants of the kind scenario; 9.7 is the
   highest on talos). A bar is passed all the same, and the owner's has no
   upper limit; held to 10, the titles a person is most surely for would tie
   at the top of their window.

### 21.5 The why page

`/library/collections/{namespace}/{name}/why`, linked from the editor of a
recommended collection and of any of its rows, is what the owner reads to
see why a title is where it is. It is `clustarr.v1.RecommendService.Why`
(`pkg/data/dataserver/recommend.go`) over the recommender's own records,
read and never written: the manager holds the four buckets, the ui asks
over gRPC as for everything else. `pkg/recommend/why` builds it with no
I/O.

For each person the collection is for: each row in Plex's order with its
titles, each with its reason, what it rests on in words (a watched title
with what they made of it, a pool by its name or its members, a note by
its text), when it came on the row and where the turn found it; for
Something different, what it shares and how it differs. Then their notes
with their strength and hits, the last turns of the journal with what each
changed and cost, and the first ten of their wants at 8.0 with the watched
titles nearest each. A person is named as Plex names them; an account id
is never on the page. A collection nobody recommends says so.

Where a pick was found is the journal's word for it (`+id via source`, or
`+id on row via source`), said in words by `why.SourceLabel`. The words
are where the turn first showed the title to the model (the window, the
row's candidates, the far band, a tool it called) or how it came on the
row with none (filled in by score; the library's best for a thin person).
The journal keeps the last 60 turns, so an older pick has no source.

### 21.6 What the replay says, and does not

On talos's dumps (five people, 90 titles hidden, about 1,500 candidates
each): the steadied score places a hidden title at 44.1% (standard error
3.3), the community rating alone at 46.0% (3.3); in the first 20, 5 against
4; in the first 60, 11 each. Chance is 50%. The change is not shown to be
a gain by this, and cannot be with this much history: the replay is a
guard against harm. What is shown is narrower: the order no longer runs
against the evidence, and the head of each window reads as its person's
taste where it read as the library's best rated.

### 21.7 The review

An independent read of the whole change found nine things, each now fixed
with a test that fails without the fix:

1. A downloaded want left its list, and a removing sync level would have
   deleted it (§21.3).
2. A wants record was rewritten only when its person's signals changed and
   never deleted (§21.2, the weekly settle).
3. A note's hits were applied by every ask of a turn, so a note was firm in
   one turn; they are applied by the first store.
4. A watched pick of Something different was counted by every settle; it
   leaves the memory's row when it is counted.
5. A score of 7.995 or a confidence of 0.195 passed its bar by rounding
   (§21.3).
6. A pair that shares only genres and era can read 0.2 or more on the
   library's scale and is still no evidence: `Subset.Related` leaves it
   out, which is meant, and its comment now says so.
7. The week was marked as looked at before an arrivals update was
   published; a refused publish lost the arrivals for a week.
8. The Settler forms the rows beside Something different and was not told
   of it: it now takes off it what another row holds, what they touched
   and what the library no longer has (`rows.TrimFar`, `rows.KeepFar`).
9. Four files lacked the licence header.

**On kind**, 2026-12-29, on images built from the commit:
`TestRecommendedRowsAreChosenForTheirPersonAlone` passes (677 s) with five
plays for the person the model is asked about, one for the member and none
for the two others, who are given the window with no request.

**The wants on kind**, 2026-12-30: the scenario has a wants leg and passes
with it (767 s). The metadata stub lists the Orbit family's last two films
beside its first, which the owner played and the library stops short of
(one film alone has a list, so no two share one and the likeness of the
library's own films is what it was). The settle published with the owner's
rebuild keeps both as wants with no model asked; an ImportList that names
the owner under `spec.recommended`, in the other case and at the floor, has
the import agent read the record and the manager make a Movie for each on
the list's defaults, and for no other film. Against the stub of before it
fails on the owner's wants being empty. Something different has no kind leg
yet: the model stub answers no far ask, and the band needs a third family
of films that shares an ethos with the first and little of its surface.

### 21.8 Not built

- **Embeddings.** Likeness from text embeddings of a title's summary and
  keywords needs an embedding model; llama-swap serves two chat models and
  none. The owner's decision.
- **Series creators.** 6.6% of series have a director and none a
  franchise; TMDB's `created_by` is parsed and not carried into the
  extended document. The metadata gateway's to add.
- **`discover_titles`, `titles_by_person`, `spec.llm` on the harness**
  (§10, §13 phase 4): the leads of §21.3 do the finding with no model.
- **A ratings import.** Nobody but one person rates in Plex; a person who
  rates elsewhere has nothing read from there.

### 21.9 On talos (2026-12-29 and 30)

Rolled 2026-12-29 at Helm revision 894 on `sha-b9732a9`, with the recommend
agent's memory limit raised from 77Mi to 128Mi. The manager made
`clustarr-recommend-wants` and published a rebuild and a settle for each of
seven people at 23:43:55Z.

- **Thin records ask no model.** Five people's shelves, three libraries
  each, were written inside a second with no request (outcome `thin`).
- **A person with a record.** Two people; their three libraries took 26 and
  35 minutes, an ask four to eight minutes. One ask's exploring was ended
  at its token budget and it answered all the same; none was cut short.
- **The round** of seven people was over in 61 minutes and about 0.93
  million tokens. The weekly rebuild of five people on 2026-12-24 took 100
  minutes.
- **Memory.** The agent's working set peaked at about 80Mi and its Go heap
  under 65 MiB; it was not restarted. The limit of before would not have
  held it.
- **Something different** was formed for nobody: no collection on talos has
  the five rows it starts at.
- **Wants**, read 2026-12-30 00:30Z. Two people have any. At 8.0 the owner
  has 24 (18 films no list has asked for, 6 series already library rows
  waiting for files) and one other person 36 (17 films, 19 series already
  waiting). The owner's first settle had 11: 30 of the 40 leads answered
  inside the 20 s, and the next settle found the rest cached. So the count
  moves from one settle to the next while leads are still being learned.
- **The why page** was read in a browser against the live data service for
  the owner's shows and held up, but for one wording.

Two things it showed wrong are fixed in the tree and not rolled:

1. **No series outside the library could be looked up.** A provider's list
   names a show by its TMDB id, a series is keyed by its TheTVDB id, and no
   resolver answered one from the other, so the gateway of §6 refused
   every such series: `similar_titles` and `get_titles` since phase 1, and
   now the leads. Every series wanted on talos was a row already waiting,
   and no new one. The TMDB client's resolver now answers a series'
   TheTVDB and IMDb ids from `/tv/{id}/external_ids`. It is the metadata
   gateway's resolver, so an import list's item that names a show by its
   TMDB id alone may now resolve too: two items on talos fail for want of a
   TheTVDB id at every sync.
2. **"a season in 1 days"** is "a season in a day".

**Their place among a library's hubs (2026-12-30).** The collections of
§5.10 come and go with every turn, so a PlexHubLayout does not name them:
its one entry `recommended: true` stands for all of a library's (each
person's own, then its rows in `status.recommended.rows` order) and gives
them their place, while each keeps the visibility this design gives it.
The hub-layouts design's §6 and cluster-plex's hub-layout design §8 have
it; built, not on talos.
