# Recommendation engine: lists made with no model, and a packet for the model's last word

Design, 2026-12-30. Not built. Owner, after the research of the same day
("a system that produces highly accurate and predictive media
recommendations without AI - but in a higher quantity - along with
additional metadata that will be useful to the LLM for fine tuning the
final result ... a standard packet of prepared data that is pre-processed
by a recommendation platform that fully leverages our distributed model"):
"Write the design, as well as taking inspiration from Gorse (for the server
piece). Core engine on a linear item-to-item model looks good - evaluate
which is best for the stack - with the training, scoring, all recommended
portions written in go. Train it on public rating data. Approve the initial
plan - now start designing and provide a detailed ADR."

The decision record is ADR-0034. This file is the design it points at. It
changes the recommender (`2026-12-16-recommender-service-design.md`, called
"the 12-16 design" below) and leaves the personal collections design
(`2026-12-30-personal-collections-design.md`) as it stands: who is given a
collection, the evidence gate, smart shared titles and the profile are not
touched.

Where a statement is measured it says so and §2 holds the numbers.
Everything else is my judgement and is marked "(call)" where the owner may
want to overturn it; §13 lists those.

## 1. What is wrong today

- **The model chooses, so the model is the cost.** A person's turn puts a
  window of 120 candidates before the language model, which explores with
  tools and commits a list (12-16 design §7). On talos an ask takes four to
  eight minutes and the owner's three libraries took 26 minutes
  (2026-12-29).
- **More history does not make it better.** The window is cut to fit a
  32,768-token context. A person with 500 plays is shown the same 120
  titles' worth as a person with 50.
- **The model-free half has no collaborative signal.** Likeness is
  genres, keywords and people, plus TMDB's similar lists, of which a median
  3 in 20 entries are in the catalog. Its score barely moved the order away
  from the community rating (2026-12-29), so the model was doing the
  personal part alone.
- **Nothing says how good a list is.** `hack/recommend-eval` replays five
  people's 38 liked titles; its standard error is about five points.

## 2. What was measured (2026-12-30)

A throwaway Go program, outside the tree, on MovieLens 32M (32,000,204
ratings by 200,948 people over 87,585 films, January 1995 to October 2023).
It is the protocol §9 makes permanent.

**Protocol.** A rating of 4 or more is a like. Nine in ten people train the
models. One in twenty is held out and never trained on; each is "folded
in" by time with only their first 3, 5 or 10 liked titles, or their first
80%, exactly as a household member would be. Every title of the library is
ranked for them, their own history removed. Each cell is nDCG@10 of the
next ten titles they went on to like (of the last fifth, for 80%), then
recall@100 of everything they liked later. A second twentieth is a
validation set; its numbers track the test set's within 0.006. The library
models are trained on the library's titles alone.

**The real library.** The Movies library on talos holds 1,472 films. 1,327
are in the dataset (90%), and 1,149 have at least 20 public likes (78%).
143 were released in 2023 or later, most of them after the dataset ends.
About 10,000 held-out people, ranked over those 1,149 titles:

| Model | 3 titles | 5 titles | 10 titles | 80% of a long history | Distinct titles in everyone's top ten |
| --- | --- | --- | --- | --- | --- |
| Most popular | .236 / .640 | .208 / .627 | .165 / .592 | .116 / .587 | 15 |
| Item-kNN, cosine, shrink 100 | .282 / .697 | .270 / .703 | .231 / .685 | .172 / .712 | 536 |
| RP3beta, alpha 0.6, beta 0.4 | **.284 / .705** | .266 / .707 | .218 / .684 | .161 / .709 | 453 |
| RP3beta, alpha 0.6, beta 0.6 | .280 / .702 | **.271** / .715 | .234 / .702 | .182 / .744 | 711 |
| EASE, lambda 1500 | .251 / .589 | .250 / .635 | .227 / .670 | **.206** / .782 | 600 |
| EASE, 100 largest weights a row | .250 / .592 | .250 / .634 | .228 / .668 | .205 / .773 | 598 |
| Both, equal rank fusion | .272 / .659 | .266 / .689 | .230 / .701 | .188 / .777 | 539 |
| **Both, fused by history length (§5.3), kappa 10** | .275 / .691 | .268 / .705 | **.235** / .701 | .200 / **.787** | 670 |
| The same, kappa 20 | .277 / .699 | .269 / **.716** | .236 / **.710** | .197 / .786 | 690 |

**What it says.**

1. **No one linear model is best for this stack.** The random walk
   (RP3beta) leads while a person has fewer than about ten titles: 13%
   over EASE and 20% over popularity at three titles. EASE leads on a long
   history: 13% over the best walk and 78% over popularity. The household
   has people at both ends.
2. **Both come from one pass.** They are two readings of the same
   co-occurrence counts. The walk costs a division; EASE costs one matrix
   inversion (0.25 s for 1,149 titles).
3. **Fusing by history length loses little at either end.** It is within
   4% of the best single model at every length, with the best recall on
   long histories, and it reaches 670 of the 1,149 titles where EASE
   reaches 600.
4. **Train on the library, not on everything.** On a sampled 1,500-title
   library, a 5,000-title model restricted to the library scored .188 at
   three titles and .148 on long histories; the library's own model scored
   .213 and .161. The small model is better and costs seconds.
5. **EASE can be stored thin.** Keeping each row's 100 largest weights
   loses 0.001 nDCG.
6. **The ordering holds elsewhere.** A sampled library of 1,500 (two
   thirds popular titles), one of 3,000, and a run where every rating
   counts as "watched" (the household mostly plays and seldom rates) all
   put the walk ahead on short histories, EASE ahead on long, and the
   fusion (here with beta 0.4) within about 6% of the better one:

   | Run | Model | 3 titles | 80% |
   | --- | --- | --- | --- |
   | Sampled 1,500 | walk b0.4 / EASE / fused / popular | .247 / .213 / .238 / .209 | .128 / .161 / .151 / .094 |
   | Sampled 3,000 | walk b0.4 / EASE / fused / popular | .211 / .178 / .203 / .162 | .110 / .145 / .138 / .073 |
   | Every rating is a watch | walk b0.4 / EASE / fused / popular | .230 / .195 / .219 / .203 | .158 / .187 / .183 / .120 |

**Cost, on 12 cores, pure Go.** Reading the ratings: 2 to 8 s.
Co-occurrence and the walk's neighbours for 14.4 million likes: 4 to 11 s.
EASE's inversion: 0.25 s at 1,149 titles, 0.5 to 1.0 s at 1,500, 3.3 to
4.4 s at 3,000, 16 to 47 s at 5,000. The inverse is made in place, so the
peak is one matrix of 8 n^2 bytes: 11 MB at 1,149 titles, 200 MB at 5,000.
Scoring a person is a sparse sum over their history, microseconds.

**What it does not say.** It is films only. It measures public people, not
the household. It does not measure the content model, the merge of §5.4,
or a play-only history scored by a model trained on likes (§9 lists these
as the harness's first experiments). The agent's CPU limit is 500m; no
timing was taken at that limit.

**Two more measurements, the same day**, after the owner asked whether
TMDB's or another service's data could stand in for the missing years.

- **TMDB's similar lists are no substitute.** The catalog holds 20 for
  each title: 22,944 entries for the 1,149 titles, 2,347 of them naming
  another library title. Scored as above, the lists alone reach nDCG@10
  .089, .084, .078 and .071 at 3, 5 and 10 titles and 80%: about a third
  of popularity's. Merged with the crowd at equal weight they pull it from
  .275 to .202 at three titles and from .200 to .158 on a long history.
- **The model's ask, timed.** One packet of 25 made-up candidates in §8's
  shape, put to the model talos runs now (llama.cpp, a 35B model on one T4
  and host memory): 5,369 tokens read in 13.4 s and 649 written in 16.7 s,
  30 s in all, with the model's thinking off. With thinking on it wrote
  4,000 tokens of reasoning in 102 s and no answer. The reply kept its
  schema and ignored the limit it was asked to keep: ten of twenty titles
  stood more than eight places from their rank. It is one run on made-up
  titles, and §8 was changed for it.

## 3. Intent

- A person's list is made by an engine with no language model in it:
  complete, ordered, with a computed reason for every title, in under a
  second from a change in what they watched.
- The list is deep: up to 200 ranked titles for each library a person
  sees, against a window of 120 today. Rows are cut from it.
- The language model has the last word and only that: it is shown a fixed
  packet of the top 25 with their evidence, reorders within a limit and
  writes the reason a person reads. If it is slow, wrong or down, the
  engine's order stands.
- Every part is Go in this tree, runs in the recommend agent, and keeps
  its state in the stores clustarr already has.
- Quality is a number, measured the same way before and after every
  change.

Not goals: a recommender for other software to call; learning from the
household's own co-occurrence (ten people add nothing to 180,000); a vector
index; any new binary, CRD or database.

Would make it a failure even if it runs: a list that waits on the model; a
title the model invented; a person's history leaving the cluster; a new
film buried because the public data has never heard of it (§5.5).

## 4. Shape: Gorse's roles on clustarr's parts

Gorse (Apache-2.0, Go) splits a recommender into a master, workers and
servers over a data store and a cache store. Its shape fits; its parts do
not (ADR-0034, alternatives). The roles map like this:

| Gorse | Does | Here |
| --- | --- | --- |
| Master | Holds the configuration, decides what is stale, trains shared models, publishes model versions | The manager's `app/recommend/controller`: the feed, the catalog and the due pass. It decides and routes and does no heavy work |
| Worker | Makes each person's list offline and caches it | `cmd/agent --domain recommend`: the train, list and turn tasks. Work is shared by the JetStream queue, not by hashing people onto workers |
| Server | Answers a read from the cache, drops what was read since | No new binary. A list is a record; every reader passes it through one filter (`pkg/recommend/serve`, §7) |
| Data store | Items, people, feedback | `clustarr-recommend-catalog` and `clustarr-recommend-signals`, as today |
| Cache store | Lists, digests, update times | `clustarr-recommend-lists` (new), `clustarr-recommend` (the collections' picks, as today) |
| Model files | Trained models, versioned | `clustarr-recommend-models`, an object store (ADR-0029) |

Taken from Gorse:

- **Named sources behind one merge.** Its "recommenders" are a list of
  named candidate makers run in order and merged. §5.2.
- **Lists made ahead, served by read and filter.** §7.
- **Staleness by digest and time.** A list names the model version, the
  configuration digest and the revision of the person's signals it was
  built from; any of them changing makes it due. §6.3.
- **A model is swapped only when whole.** A training writes a new blob and
  then moves the record; a reader never sees half a model. The object
  store already works this way.
- **Three kinds of feedback.** Positive, read and negative, which the
  taste ledger's classes already are (§5.1).
- **A fallback chain.** A person the main source cannot serve is served by
  the next. §5.2.
- **Offline numbers with every model.** Each training scores itself on
  held-out people and publishes the result. §6.2.
- **Shrinkage.** Gorse damps a similarity built on few co-occurrences;
  EASE's lambda and the walk's beta do the same work here.

Not taken, at a household's size: a vector index, a score cache in Redis,
consistent hashing and a configuration plane over RPC, hyperparameter
search, a factorisation model trained on the instance's own feedback, and
a learned ranker. Gorse's own issue tracker shows where those cost it:
worker caches that grow without bound, cache keys that never expire, an
API that stalls while training.

## 5. The engine

### 5.1 What a person's history is to it

The taste ledger (12-16 design §4) stays the one reading of a person's
signals. The engine takes three sets from it:

| Set | Classes | Use |
| --- | --- | --- |
| Positive | loved, liked, watched, wanted | Folded into the crowd model; the count is the person's history length |
| Read | seen | Never recommended; tells nothing |
| Negative | disliked, dropped | Never recommended; rules out what resembles it, as today (`Taste.RuledOut`) |

A positive title counts once, whatever its weight (call). That is what was
measured. Graded weights and folding negatives in with a negative weight
are experiments for the harness (§9), not defaults.

### 5.2 Sources

A source takes a person and a library and answers up to 200 titles in its
own order, each with what it knows about why. `pkg/recommend/source`:

| Source | Order | Reads | Serves |
| --- | --- | --- | --- |
| `crowd.ease` | EASE's score over the person's positives | the library's model | Films with a row in the model |
| `crowd.walk` | RP3beta's score over the same | the library's model | The same |
| `content.likeness` | the steadied score of the 12-16 design §5.4 | the catalog, the taste | Every title |
| `content.similar` | TMDB's similar lists of the person's seeds, by seed weight | the catalog | Only a title with no row in the model, and a kind with no model (measured, §2: merged with the crowd it costs a quarter of the score) |
| `declared` | titles matching a declared like, by community rating | the profile | Every title; the only source for a person under the evidence gate who declared likes |
| `arrivals` | newest in the library | the catalog | Every title |
| `popular` | public likes where the dataset knows the title, else rating by votes | the model, the catalog | The last fallback |

A source that has nothing for a person answers nothing and the merge goes
on without it: a person with no row in any model is served by the content
sources, and a person with no taste at all by `declared`, `arrivals` and
`popular`. The evidence gate of the personal collections design still
decides whether they are given a collection at all.

The crowd sources are one model read two ways:

- **EASE** (Steck, 2019). With X the public people-by-titles matrix of
  likes, G = X'X and P = (G + lambda I)^-1, the weights are
  B[i][j] = -P[i][j] / P[j][j], with a zero diagonal. A person's score for
  title j is the sum of B[i][j] over their positives i. lambda 1500
  (measured; flat from 500 to 5,000).
- **RP3beta** (Paudel et al., 2016). A three-step random walk from a
  title to the people who liked it and on to what else they liked, damped
  by popularity: W[i][j] = (sum over people u who liked both of
  (1/d_u)^alpha) / (n_i^alpha * n_j^beta), d_u the count of a person's
  likes and n the count of a title's. alpha 0.6, beta 0.6 (measured: beta
  0.4 is 1% better at three titles and 12% worse on long histories).

### 5.3 The crowd's order

A person with h positives in the model is ranked by both and the ranks are
fused, EASE's share growing with h:

    share = h / (h + kappa)              kappa = 10
    crowd(c) = share / (60 + rank_ease(c)) + (1 - share) / (60 + rank_walk(c))

over each model's first 200. With three titles the walk has 77% of the
say; with forty, EASE has 80%. Measured: §2.

### 5.4 The merge

Every source's list is merged by rank, never by raw score, since the
sources' scores are not on one scale:

    merged(c) = sum over sources s of weight_s / (60 + rank_s(c))

Starting weights (call; only the crowd's is measured): crowd 1.0, split as
§5.3; `content.likeness` 0.5; `content.similar` 0.3 for a title with no
row in the model and nothing for one that has a row (measured, §2);
`declared` 0.3; `arrivals` 0.1; `popular` 0.1. `content.likeness` is owed
the same test before it is merged at any weight (§9, experiment 1). Ties
break by title id, so the same inputs always give the same list.

Then, in order:

1. **Filters.** Only `Taste.Candidates`: on the server, playable by the
   person under their share, not watched, not avoided, not ruled out.
   Nothing new: these are the 12-16 design's.
2. **Caps.** At most two titles of a franchise in any ten (call).
3. **Cut** to 200.

### 5.5 A title the public has never heard of

22% of the Movies library has no row in the model, and every film newer
than the dataset is among them. Under the weights above the best such
title could rise no higher than about sixtieth. So a title with no row
gives the crowd's weight to its content sources: for it,
`content.likeness` weighs 1.5 (call, to be measured by hiding rows in the
harness). A second way, to be measured beside it: lend such a title the
row of the titles nearest it by content that have one. Series, anime,
music and books have no crowd model yet (§11) and run the same merge on
the content sources alone.

### 5.6 What is kept about each title

For each of the 200, the engine keeps what it computed, and invents
nothing:

- `rank`, `score` (the merged value), and each source's rank.
- `because`: the person's titles that carry the score, with their shares.
  EASE's score is a sum over the history, so a title's share is its term
  over the sum of the positive terms; the three largest of at least 10%
  are kept. The content source adds its own (`pkg/recommend/why`: a shared
  director, a matched like).
- `against`: history titles whose term is negative, largest first, at
  most two.
- `evidence`: how many of the person's titles speak for it, and
  `support`: how many public people liked it. `confidence` is
  evidence / (evidence + 3) (call).

### 5.7 Rows

Rows keep their definitions (12-16 design §5). Top picks is the list's
head. A "Because you liked X" panel holds the titles whose largest
`because` is X, in the list's order, where today it holds what resembles X
by content alone; a pool's panel orders its members by the list. Up next
is unchanged. Something different stays the model's own ask until §10's
phase 4.

## 6. Training

### 6.1 The data

`pkg/recommend/ratings` knows a dataset by name: where it is fetched,
its SHA-256, its licence and how its ids map to TMDB's. The first is
`movielens-32m` (`https://files.grouplens.org/datasets/movielens/ml-32m.zip`,
239 MB; `links.csv` gives each film's TMDB id).

- **The instance fetches it itself**, on the operator's switch
  (`agents.recommend.ratings.enabled`, default off). The project ships no
  ratings and no trained weights.
- **The licence** (the dataset's README): use for research, no commercial
  or revenue-bearing use without GroupLens's permission, redistribution
  only under the same terms, acknowledgement required, no claim of
  endorsement. The chart's values say so beside the switch, and
  `docs/` acknowledges Harper and Konstan (2015). A household's own use is
  not "research" on a strict reading; §13 puts that to the owner.
- **The ratings task** fetches the archive to scratch space (an emptyDir
  the chart adds to the agent) through a size cap, checks the SHA-256, and
  writes one compact object: for each person, their titles as TMDB ids
  with the rating and the day, in time order. About 100 MB (estimate). It
  runs when the object is missing or the dataset's version changed.
- **A cluster with no way out** is served by `hack/recommend-ratings`,
  which puts a local copy of the archive through the same code.

**Fresher data was looked for (2026-12-30)** and no open, current,
per-person dataset for films or television was found:

| Source | What it has | Used? |
| --- | --- | --- |
| MovieLens 32M | Ratings to October 2023; the newest full release (25M ends in November 2019) | The base |
| MovieLens Beliefs 2024, release 2 | 6.2 million ratings to May 2024, about 768,000 of them after the 32M set ends; 359 titles from 2024; no id links, so titles are matched by name and year | A later, optional extension under the same licence. It adds seven months |
| Letterboxd | A scraped set of 145 million ratings to August 2026 exists | No. Its terms forbid scraping, and its API is not granted for recommendation projects |
| TMDB | No per-person data; item lists | No. Its API terms forbid use "in connection with, including for training, a machine learning (ML) or artificial intelligence (AI) based Application", and its lists measured a third of popularity (§2) |
| TheTVDB, IMDb, Rotten Tomatoes, Metacritic | Aggregate scores, or terms that forbid collection | No |
| Trakt | Related titles for films and series, live | A candidate source for titles with no row, fetched for the library's own titles. Its policy allows recommendations inside an app and forbids harvesting. Not measured |
| Wikipedia clickstream | Which article readers went to next; monthly, CC0, films and series, mapped through Wikidata | A candidate for the same. It records curiosity, not liking. Not measured |
| ListenBrainz, Open Library | Per-person listens (CC0) and reading logs, current | The datasets for music and books (§11) |

So the base stays, and the years after it are served from the other side:
§5.5's rule, and whichever candidate above passes the test TMDB's lists
failed, scored on the library's titles against what public people went on
to like. None is adopted on trust.

### 6.2 A library's model

One model for each library whose kind has a dataset: today, each Movies
library.

**The universe** is every title the model will hold: the library's films,
any film in anyone's signals, and the 1,000 best-liked films the server
lacks (the leads of §10's phase 4), each with at least 20 public likes,
capped at 5,000 by likes. On talos that is about 2,200 titles.

**The train task**, in the recommend agent:

1. Stream the ratings object; hold out one public person in twenty.
2. First pass: the walk's weighted co-occurrence in a float32 matrix; keep
   each row's 200 largest; free it.
3. Second pass: G in a float64 matrix; add lambda; Cholesky and inverse in
   place (gonum's `lapack64.Potrf` and `Potri`); scale to B; keep each
   row's 100 largest by magnitude; free it.
4. Score the held-out people as §2 does, at 3, 5 and 10 titles and 80%,
   for popularity, each model and the fusion.
5. **Refuse a bad model**: if the fusion's nDCG@10 at five titles is not
   above popularity's, keep the old model, log and count it.
6. Put the model as one object, `linear.<library>`: both sparse matrices,
   the titles' public like counts, and in its metadata the version (build
   time), the dataset, the universe's digest, the parameters and step 4's
   numbers.

Peak memory is one matrix: 39 MB at 2,200 titles, 200 MB at the cap. The
model object is a few megabytes; an agent holds it in memory by version.

**When.** The due pass asks for a training when a library has no model,
when the dataset, the parameters or the code's version changed, when the
universe differs from the model's by 2% or 25 titles, or weekly; never
more than once a day for one library.

### 6.3 Versions and staleness

| Thing | Carries | Is due when |
| --- | --- | --- |
| Model | version, dataset, universe digest, parameter digest | §6.2 |
| List | the model versions, the configuration digest (sources, weights, caps), the revision of the person's signals, the build time | any of the three differs from what stands, the library's titles changed, or it is a week old |
| Packet | the digest of its 25 ids in order and its limits | never by itself: a turn is due when the digest differs from the one the last turn answered |

## 7. Lists and the read path

**The list task** is the settle task of the 12-16 design, grown: for each
library a person sees it runs §5, writes the list, forms the rows from it
and writes the collection's picks. It asks no model. It runs on the
existing `recommend-settle` consumer, apart from turns, so a list never
waits behind an ask.

**The record.** `clustarr-recommend-lists`, key `<account>.<library>`:

```json
{
  "account": 0, "library": "Movies", "kind": "movie",
  "builtAt": "2026-12-30T00:00:00Z",
  "models": {"linear": "1798675200000", "content": "3"},
  "config": "9f2c...", "signals": 412,
  "history": {"positive": 37, "inModel": 31, "negative": 4},
  "entries": [
    {"id": "m0001", "rank": 1, "score": 0.0241, "confidence": 0.7,
     "sources": {"crowd.ease": 2, "crowd.walk": 5, "content.likeness": 11},
     "because": [{"id": "m0002", "share": 0.41}, {"id": "m0003", "share": 0.22}],
     "against": [], "evidence": 7, "support": 18250}
  ]
}
```

About 50 KB at 200 entries. A collection's `Picks` record keeps its shape
and its readers; a pick gains `score` and `sources`.

**Reading.** `pkg/recommend/serve` is the one filter between a list and
anyone who shows it: it drops what the person has touched since the list's
signals revision and what has left the library, and cuts to what was asked
for. The keeper uses it when it applies a collection, so a watched title
leaves at the keeper's next pass without waiting on the agent; the ui's
page and the MCP server's resources use it too. With 200 entries behind a
row of 20, a filter never empties a row.

## 8. The packet and the model's turn

One packet for each person and library, made from the list's head. It is
the only thing the model is given: no tools, no window, no second ask.

```json
{
  "packet": "recommend.packet/v1",
  "library": "Movies", "kind": "movie",
  "models": {"linear": "1798675200000", "content": "3"},
  "task": {"choose": 20, "maxMove": 8, "maxDrop": 5, "reasonChars": 140},
  "person": {
    "evidence": {"positive": 37, "rated": 6, "negative": 4},
    "profile": {"likes": ["heist"], "avoids": ["gore"], "notes": ""},
    "leans": [["keyword:conspiracy", 0.82], ["director:d1", 0.61]],
    "recent": [{"id": "m0002", "title": "Film A", "year": 1998, "signal": "finished", "rating": 9}]
  },
  "candidates": [
    {"id": "m0001", "title": "Film X", "year": 2001, "rank": 1,
     "score": 0.0241, "confidence": 0.7, "evidence": 7,
     "sources": {"crowd.ease": 2, "crowd.walk": 5, "content.likeness": 11},
     "because": [{"id": "m0002", "title": "Film A", "share": 0.41},
                 {"kind": "director", "name": "d1"}],
     "against": [{"kind": "runtime", "minutes": 189}],
     "facts": {"genres": ["Thriller"], "keywords": ["heist", "double-cross"],
               "directors": ["d1"], "cast": ["a1", "a2", "a3"], "runtime": 189,
               "certification": "R", "rating": 7.9, "votes": 4200,
               "franchise": "", "addedDays": 12}}
  ]
}
```

- `person.profile` is what the person declared, as the prompt carries it
  today. Birth year, sex, region and leaning stay what they were ruled to
  be: context the model reads, which rules nothing out. Only `avoids`
  removes a title, and the engine has already done it.
- The packet names nobody: no account, no username.
- 25 candidates: 5,369 tokens for a made-up packet (measured, §2).

**The reply**, under a schema: for each candidate, a `nudge` (`up2`,
`up1`, `keep`, `down1`, `down2` or `drop`, a drop with one of
`off_profile`, `too_similar`, `wrong_mood`) and one line of reason. The
model's thinking is turned off for this ask (measured, §2).

**The engine moves the titles, not the model** (`pkg/recommend/packet`).
A title's new place is its rank less `maxMove`/2 for each step of its
nudge, ties by rank, and the lowest-ranked `maxDrop` of the drops are
honoured. No reply can move a title more than `maxMove` places or name
one the packet lacks: asked to reorder freely within a limit, the model
broke it for half the titles (§2). A reply that fails its schema, or
leaves out a candidate, counts as `keep` for what is missing; reasons the
model did not write are written from `because` by template. The answer
goes into the collection's picks as today, with how far each title moved.

**When.** After a list is written, if its packet's digest is new, and at
most once in six hours for a person and library (call). A list is shown
the moment the engine writes it; the model's order replaces the head when
it arrives.

The exploring turn (the window and the tools of the 12-16 design §6 and
§7) is what this replaces for Top picks and the panels. The MCP server
stays as it is; this design removes none of it.

## 9. Measuring

**The harness comes first** and is the gate for every later phase.
`pkg/recommend/measure` is §2's protocol as a package: the split, the
fold-in, nDCG@10, recall@100, spread, and popularity as the baseline that
is always in the table. Two callers:

- **The train task** (§6.2, step 4), on every model.
- **`hack/recommend-eval public`**, for a person at a desk: a ratings file
  and a catalog dump in, §2's table out, for any source or merge. Its
  first experiments, none of them run yet:
  1. The content model on the same people and titles. It has never had a
     number beside popularity.
  2. The merge of §5.4 against the crowd alone, and its weights.
  3. Hiding a fifth of the rows, to set §5.5's weight.
  4. A history of everything a person rated, scored for what they went on
     to like, by a model trained on likes and by one trained on every
     rating. This decides what a play with no rating should count as.
  5. Graded weights and negative weights (§5.1).

The household replay stays what it is: a check that nothing got worse.

**Live**, on the two counters that exist: `clustarr_recommend_picks_watched_total`
and `..._ignored_total` gain a `source` label, the pick's leading source,
so the sources can be compared on what people play. New, all named in
`docs/observability.md` when built: `clustarr_recommend_trains_total`
(`outcome`: `done`, `refused`, `failed`), `clustarr_recommend_train_seconds`
(`stage`), `clustarr_recommend_model_titles` (`kind`),
`clustarr_recommend_model_quality` (`model`, `fold`, `measure`),
`clustarr_recommend_list_seconds`, `clustarr_recommend_packet_moves`. No
label is a title, a library's name or a person.

## 10. Where it lives, and phases

Packages (call), each one short word under `pkg/recommend/`: `ratings`
(a dataset as likes), `linear` (the sparse model, its scoring and shares)
with `linear/gram`, `linear/ease` and `linear/walk`, `source`, `merge`,
`serve`, `packet`, `measure`. Only `linear/ease` imports gonum, and only
the agent and the `hack` tools link it. The topology gains one consumer,
`recommend-train` (the ratings and train tasks, one at a time, with
progress heartbeats), two work subjects under
`clustarr.work.catalog.recommend.` (`ratings.>`, `train.>`), one KV bucket
and one object store. No CRD, no table, no binary.

| Phase | Builds | Proven by |
| --- | --- | --- |
| 0 | `measure`, `hack/recommend-eval public` | §2's table from the tree's code within 0.005; experiment 1 run |
| 1 | `ratings`, `linear`, the train task, the object store, the metrics | EASE against a hand-solved matrix; on kind, a training from a small fixture dataset; on talos, the Movies model with its numbers |
| 2 | `source`, `merge`, `serve`, the list task and record, rows from the list | on kind, a person with three likes gets a list the crowd leads, and a play changes it in seconds with the model server stopped |
| 3 | `packet`, the bounded turn | on kind with a stub model, no reply moves a title past the limit and a broken reply leaves the engine's order; the ask timed on real packets on talos |
| 4 | leads into wants, a "similar to this title" request answered by the agent, Something different from the engine | its own design note first |
| 5 | A dataset for another kind | one decision for each (§11) |

Each phase is deployable alone, and work stops at any phase whose numbers
do not beat the one before. Phases 0 and 1 change nothing a person sees.

## 11. Other kinds

MovieLens is films. Series, anime, music and books get the engine of §5
without the crowd sources until a dataset is chosen for each. Candidates I
know of and have not verified for licence, shape or ids: ListenBrainz's
dumps for music (keyed by MusicBrainz ids, which clustarr already uses),
public MyAnimeList exports for anime, the Goodreads book graph for books.
I know of no public per-person dataset for television keyed to TMDB or
TheTVDB.

## 12. Failure and privacy

- **No model, no dataset, no egress:** the list is made from the content
  sources, as a library with no dataset is.
- **A training fails or is refused:** the old model serves; the counter
  and the log say why.
- **The language model is down:** nothing waits; the engine's order and
  template reasons stand.
- **Nothing about a person leaves the cluster.** The dataset comes in;
  the only request out is the fetch of a public file, which carries
  nothing of the instance.
- **A person's profile fields** are never logged, never a span attribute
  and never a metric label, as now. The list and the packet hold ids and
  shares; they are records with the same care as the signals they come
  from.

## 13. Calls the owner may want to overturn

1. **The dataset's switch is off in the chart and on for talos.** The
   licence is worded for research and forbids commercial use; an operator
   has to choose it.
2. **gonum is a new dependency** (BSD-3-Clause), for the Cholesky alone.
   The alternative is about 150 lines of our own.
3. **The recommend agent's memory limit rises** from 256Mi to 1Gi in the
   chart when the switch is on, and its CPU limit from 500m to 2.
4. **The exploring turn is retired** for Top picks and the panels once
   phase 3 is proven. I will ask before its code is deleted.
5. **The starting weights of §5.4, the cap of §5.4, kappa's place between
   10 and 20, and a play counting as a like** are set by phase 0's
   experiments, not by this document.
6. **The list is a NATS record, not a Postgres row.** An agent writes no
   table, and nothing queries across lists yet.
7. **TMDB's terms and the language model.** The clause quoted in §6.1
   reads on any use of TMDB's content "in connection with" an AI
   application, not only on training. The recommender has put TMDB's
   genres, keywords and people before a language model since 2026-12-16,
   and the packet's `facts` would too. Whether that use is inside the
   terms is the owner's to judge. Wikidata (CC0) carries most of the same
   facts and is the way out if it is not.

## 14. Not verified

- Any number for the household itself. Ten people cannot separate two
  good models; the public numbers are the evidence.
- The content model, the merge and §5.5's rule (§9, experiments 1 to 3).
- Training time at the agent's CPU limit.
- The bounded ask on real packets. It was timed once, on made-up titles
  (§2).
- Trakt's related lists, Wikipedia's clickstream and the borrowed row of
  §5.5 as sources for titles the model cannot see.
- Whether the model's reorder beats the engine's order. Phase 3 logs how
  far it moves titles and what gets played, and if it does not win, the
  model writes reasons only.
