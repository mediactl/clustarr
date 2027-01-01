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

Owner, later the same day, with four pasted sketches: "We should use the
movielens dataset and should adopt a setup similar to the following" (EASE's
strongest weights in a flat binary file read by a pure-Go loader; EASE
joined to content vectors in pgvector by relative score fusion, with a
branch for a title the model has no row for), then "We should also evaluate
the following when designing the system" (a text card for an embedding
model; a pgvector table of half-precision vectors under HNSW indexes). Each
was measured on the library before anything was taken from it. §2 holds the
numbers, §5 and §6.2 what was taken, and §6.3 and §6.4 what was not and
what would change that.

Owner, on dense embeddings and pgvector being left off: "Capture all of
these methods in the ADR docs for later - it's very possible we will use
pgvector and dense embeddings", with two reviews by other models to weigh
before that call. `2026-12-30-recommendation-engine-vectors.md` ("the
vector record" below) is that capture: every vector method the sketches
and the reviews put forward, each measured on the library, with what
turning it on would take. §6.3, §6.4 and §13's item 10 carry its
conclusions.

Owner, 2026-12-31, asked what to go on with once that record was read:
"Add dense vectors to the plan". The `cards` encoder is on for a library
whose kind has no dataset, its vectors kept in a flat object. A film's
list is as it was, and pgvector is still not used. §6.3 is rewritten for
it; phase 2b of §10 builds it.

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
the household. It does not measure a play-only history scored by a model
trained on likes (§9). The content model, the join of §5.4 and titles with
no row were measured later the same day, below. The agent's CPU limit is
500m; no timing was taken at that limit.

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

**The owner's sketches, measured**, the same day, on the same people and
the same 1,149 titles. Cells as above. This design's first draft is in the
tables too, where it lost.

*The model as a flat file* of each title's strongest positive weights, in
place of the whole matrices:

| Model | 3 titles | 5 titles | 10 titles | 80% of a long history |
| --- | --- | --- | --- | --- |
| EASE, every weight | .251 / .589 | .250 / .635 | .227 / .670 | .206 / .782 |
| EASE, a row's 100 largest positive weights | .251 / .619 | .249 / .662 | .225 / .686 | .199 / .773 |
| The fusion of §5.3 on the whole matrices | .275 / .691 | .268 / .705 | .235 / .701 | .200 / .787 |
| The fusion on the file's rows (walk 200, EASE 100 positive) | .275 / .694 | .268 / .710 | .233 / .707 | .194 / .773 |

*Content vectors.* Two were made for every film. A sparse one from the
catalog's genres, keywords, directors, leading cast and franchise (TF-IDF,
a median of 20 tokens a title, no model). A dense one from the sketch's
text card (title and year, kind and genres, origin, director, cast,
collection, twelve themes, tagline, the overview to 600 characters; 158
tokens a card on average) through nomic-embed-text v1.5 (768 dimensions,
8-bit weights) on llama.cpp's server. A person's content value for a title
is the sum of its cosine to each title they liked, which orders titles as
the cosine to their average vector does.

| Content alone | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| Most popular, for scale | .236 / .640 | .208 / .627 | .165 / .592 | .116 / .587 |
| Sparse tokens | .080 / .242 | .090 / .271 | .084 / .295 | .080 / .358 |
| Sparse tokens, each title's 100 nearest only | .081 / .234 | .089 / .262 | .084 / .291 | .079 / .356 |
| Dense card, as embedded | .088 / .269 | .084 / .290 | .068 / .299 | .057 / .330 |
| Dense card, the mean vector taken out | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| Dense card, the nearest liked title in place of the sum | .081 / .238 | .089 / .254 | .083 / .259 | .079 / .309 |

*Joined to the crowd by relative score fusion*: each side's first 200
scaled to run from 1 to 0, then alpha times the crowd's value plus
(1 - alpha) times the content's.

| Join | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| The crowd alone | .275 / .691 | .268 / .705 | .235 / .701 | .200 / .787 |
| alpha 0.9, tokens | .275 / .690 | .269 / .704 | .238 / .700 | .204 / .787 |
| alpha 0.9, dense | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 |
| alpha 0.8, tokens | .270 / .688 | .266 / .703 | .238 / .699 | .205 / .788 |
| alpha 0.65, tokens | .252 / .681 | .251 / .698 | .225 / .696 | .197 / .781 |
| alpha 0.5, tokens | .224 / .663 | .225 / .684 | .202 / .682 | .175 / .764 |
| The sketch as written: EASE alone, alpha 0.65, tokens | .223 / .501 | .228 / .554 | .213 / .596 | .197 / .717 |
| The same, dense | .216 / .456 | .221 / .501 | .212 / .543 | .196 / .674 |
| The first draft: by rank, content at 0.5 | .230 / .657 | .235 / .676 | .220 / .675 | .190 / .763 |
| **As §5 has it: the file's rows, alpha 0.9, a content table of 100 a title** | .274 / .694 | .268 / .711 | .237 / .707 | .199 / .774 |

*Titles with no row.* The rows of 260 of the 1,149 titles were hidden, as
a film newer than the dataset has none. They stay candidates, and they
stay in what the held-out people went on to like.

| What a title with no row scores | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| Every row present, for scale | .275 / .691 | .268 / .705 | .235 / .701 | .200 / .787 |
| Nothing | .240 / .560 | .238 / .573 | .217 / .570 | .177 / .617 |
| The sketch's branch beside the crowd: 0.75 x content | .234 / .568 | .236 / .584 | .218 / .585 | .181 / .647 |
| The sketch as written: EASE alone, alpha 0.65, 0.75 x content | .184 / .429 | .194 / .474 | .183 / .509 | .165 / .616 |
| The first draft: by rank, content at 1.5 | .113 / .560 | .124 / .580 | .122 / .583 | .109 / .664 |
| 0.35 x the provider's vote count | .239 / .639 | .238 / .655 | .219 / .646 | .180 / .707 |
| 0.5 x the same | .239 / .622 | .238 / .629 | .219 / .615 | .180 / .689 |
| 0.75 x the same | .241 / .539 | .240 / .546 | .220 / .531 | .180 / .609 |
| **0.5 x (0.85 votes + 0.15 content)** | .239 / .643 | .238 / .651 | .219 / .634 | .180 / .708 |
| The same with public likes for votes, which a new film lacks | .239 / .667 | .238 / .678 | .219 / .665 | .180 / .732 |

That table is the throwaway program's, and it flatters a title with no
row in three ways the engine does not: it scored with every EASE weight
where the file keeps a title's 100 largest positive ones, it ranked a
hidden title inside the crowd's fusion and took its value away afterwards
(so the hidden titles still pushed others down the two rankings), and it
gave a rank to candidates whose sum was zero. A title with no row is in no
table of a real model, so the engine does none of the three. The same
rows from the tree's code (`hack/recommend-eval public`, 2026-12-31),
with the sparse tokens as content and, where marked, the tree's own
likeness (`facts`):

| What a title with no row scores | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| Every row present, for scale (the engine, `facts`) | .273 / .693 | .269 / .710 | .237 / .708 | .199 / .775 |
| Nothing | .240 / .561 | .239 / .575 | .216 / .575 | .173 / .614 |
| 0.75 x content | .230 / .566 | .236 / .584 | .217 / .585 | .177 / .638 |
| 0.75 x content, `facts` | .228 / .571 | .234 / .594 | .216 / .598 | .176 / .655 |
| 0.35 x the provider's vote count | .237 / .629 | .238 / .653 | .218 / .639 | .176 / .684 |
| 0.5 x the same | .237 / .631 | .238 / .643 | .218 / .640 | .176 / .694 |
| 0.75 x the same | .238 / .556 | .239 / .566 | .218 / .564 | .176 / .625 |
| **0.5 x (0.85 votes + 0.15 content)** | .237 / .641 | .238 / .659 | .218 / .652 | .176 / .706 |
| **The same, `facts`** | .237 / .643 | .238 / .660 | .219 / .652 | .177 / .706 |
| The same with public likes for votes, which a new film lacks | .238 / .665 | .238 / .682 | .218 / .675 | .176 / .723 |

The join §5.4 takes is still the best of what a new film can have: the
mix reaches furthest in every fold, where the throwaway had 0.35 x votes
ahead of it at ten titles. Which cause moved which cell (one change at a
time, the largest effect of each): the 100 positive weights, recall at 80%
down .013 and at ten titles up .012; hidden titles out of the fusion,
recall up to .025 higher; zero sums not ranked, recall at three titles
from .021 lower to .011 higher; everything else, .002.

*A kind with no crowd model*, with films standing in for it: a prior and
a share of content, both scaled.

| Model | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| Public likes alone (most popular) | .236 / .640 | .208 / .627 | .165 / .592 | .116 / .587 |
| Public likes, 0.15 content (tokens) | .253 / .644 | .229 / .633 | .185 / .602 | .139 / .609 |
| The same, dense | .252 / .650 | .230 / .641 | .188 / .611 | .139 / .618 |
| Public likes, 0.3 content | .219 / .642 | .206 / .635 | .174 / .608 | .138 / .619 |
| The provider's votes alone | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |
| The provider's votes, 0.15 content (tokens) | .194 / .529 | .174 / .516 | .136 / .483 | .109 / .499 |
| The same, dense | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| The provider's votes, 0.3 content | .161 / .528 | .151 / .516 | .121 / .484 | .102 / .509 |
| Content alone | .080 / .242 | .090 / .271 | .084 / .295 | .080 / .358 |

**What the sketches' numbers say.**

1. **The flat file costs almost nothing.** Keeping 100 positive weights a
   title for EASE and 200 for the walk, the fusion is unchanged at three
   and five titles, 1% down at ten and 3% down on a long history.
2. **The crowd needs both readings.** The sketch's hybrid on EASE alone is
   19% under the crowd at three titles, where every new person starts.
3. **On a title the crowd knows, content tells it nothing new.** At alpha
   0.9 the join is within 0.004 of the crowd alone at every length. At the
   sketch's 0.65 it is 8% down at three titles.
4. **A dense card is no better than the catalog's own tokens, except
   under a vote count.** Alone, with the mean vector taken out, the two
   are within 0.01 nDCG and the dense one reaches a tenth further at
   recall@100. Joined to the crowd, or to the dataset's own like count,
   they cannot be told apart. Joined to the provider's vote count, which
   is the prior a kind with no dataset has, the dense card is 4% ahead at
   three titles and 9% on a long history (.201 and .119 against .194 and
   .109). With the mean left in, the dense one is worse on long histories
   (.057 against .080): every card carries its template's words, so every
   vector shares a large common part.
5. **A title with no row is placed by how many people voted on it, not by
   what it is about.** Half the weighted prior wins back most of the reach
   the missing rows lost (recall@100 from .560 to .643, of .691) and costs
   the top ten nothing. The sketch's content branch wins back a tenth of
   that. No treatment restores nDCG@10 (.240 against .275): a title nobody
   has rated is not put in a top ten by its description.
6. **Where there is no crowd model at all, content earns its place.** A
   prior with 15% content beats the prior alone by 5 to 20%, more on long
   histories; 30% loses. That is series, anime, music and books today.
7. **Joining by score with a branch is the right structure**, and joining
   by rank was not: the first draft's two rules cost 16% and 53% at three
   titles.

**What they do not say.** The provider's vote count is a weaker prior than
the dataset's own like count on these people (.184 against .236), who are
the dataset's own population; which one the household is nearer to is not
known. The dense numbers here are one model and one card; the vector
record has a second model, which scored the same, and the card split into
a theme vector and a people vector, which scored under it. The sparse
tokens stand in for the tree's own likeness measure
(`pkg/recommend/likeness`), which reads the same facts and has not itself
been scored.

**What the dense vector cost.** 1,472 cards in 433 s on six CPU threads
(0.29 s a card) with a 140 MB model. The tokens cost nothing.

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
database or index (§6.4 says what would change that); any new binary, CRD
or database.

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
  built from; any of them changing makes it due. §6.5.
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
| Positive | loved, liked, watched, wanted; and a title finished or marked watched with no rating, whatever its weight has faded to | Folded into the crowd model; the count is the person's history length |
| Read | everything else that is seen: a rated title its stars leave neutral, a play that stopped | Never recommended; tells nothing |
| Negative | disliked, dropped | Never recommended; rules out what resembles it, as today (`Taste.RuledOut`) |

A positive title counts once, whatever its weight (call). That is what was
measured. The ledger lets an unrated play fade to `seen` within the hour,
which is right for a panel's seed and would have left a household that
rarely rates with no history at all here, so the engine reads the
ledger's own mark of a finished title (a film played or marked; a series
with four fifths of its held episodes watched) beside the class
(`source.PersonFrom`, 2026-12-31). A rated title goes by its class alone:
the play never overrides the rating. A finished play still seeds no
"Because you liked" panel. Folding negatives in with a negative weight is
an experiment for the harness (§9), not a default.

**Weights (2026-12-31, §9 experiment 3).** A positive title is folded in
with a weight, the product of two numbers: 2 if its class is loved, else
1; and its place among the person's positives ordered by when each was
last touched, 1 for the newest falling in a line to 0.5 for the oldest
(one positive alone is the newest). A title the ledger gives no time for
takes the oldest place. The weight multiplies the title's row in the
walk, in EASE and in the content table alike; the history length, the
evidence and the confidence still count titles, not weights.

### 5.2 Sources

A source gives each of a person's candidates in a library a value, and
what it knows about why. `pkg/recommend/source`:

| Source | A title's value | Reads | Serves |
| --- | --- | --- | --- |
| `crowd` | §5.3's order, from EASE's and RP3beta's sums over the person's positives | the `ease` and `walk` tables of the library's model file (§6.2) | A title with a row, for a person who has a positive with a row |
| `content` | the sum, over the person's positives, of the content table's weight from each to the title | the `content` table of the same file | Every title |
| `prior` | log(1 + the provider's vote count) | the catalog | Every title |
| `declared` | titles matching a declared like, by community rating | the profile | A person under the evidence gate who declared likes; a small bonus for anyone else (§5.4) |
| `arrivals`, `popular` | newest in the library; the prior alone | the catalog | A person with no taste at all |

A source that has nothing for a person answers nothing and the score goes
on without it. The evidence gate of the personal collections design still
decides whether a person is given a collection at all.

The crowd's tables are one model read two ways:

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

**The content table** holds, for each title of the library, its 100
nearest titles by a measure of how alike two titles are (§6.3), and the
measures. A person's content value for a title is their sum over the
person's positives. Where the measure is the cosine between two vectors,
that orders titles as the cosine to the person's average vector does,
which is the taste vector of the owner's sketch, and it needs no vector
when a list is made. Keeping 100 neighbours in place of every title
changes nothing measured (§2).

Two sources of the first draft are gone. `content.similar` (TMDB's lists)
measured a third of popularity, and the content table now serves the
titles it was kept for. `content.likeness`, a rank list of the 12-16
design's steadied score, is replaced by the table, which is built from the
same pairwise measure (§6.3).

### 5.3 The crowd's order

A person with h positives in the model is ranked by both and the ranks are
fused, EASE's share growing with h:

    share = h / (h + kappa)              kappa = 10
    crowd(c) = share / (60 + rank_ease(c)) + (1 - share) / (60 + rank_walk(c))

over each model's first 200. With three titles the walk has 77% of the
say; with forty, EASE has 80%. Measured: §2.

**Taste (owner, 2026-12-31).** Shown EASE's answers, the owner refused them as a
taste filter: "The Godfather means you like Star wars and the matrix? How? They're
nothing alike other than popular - this is okay for 'More like the Godfather' but
not as a taste filter." Four rules, each approved:

1. A suggestion's sum is divided by its public likes to the 0.5 (no less than 500).
2. A positive liked more than the library's middle title weighs (middle / likes)^0.5.
3. A positive speaks for a suggestion in full only when their content likeness is 0.2
   or more, the bar for two titles to count as alike; for one nothing like it a tenth
   of its word is left, and none across a family film and an adults' one
   (certification, failing that the Family genre). `because` names by the same rule.
4. "Because you liked" and every other answer about one title keep the order above.

A fifth, mild, approved the same day: a title's score loses a fifth for each point its
community rating is under 7, three tenths at the most, the points counted as far as
votes / (votes + 300). A title with no rating loses nothing and a good one gains
nothing. It is a mark and no filter: a weak film that fits well stays in the list,
lower. The films to download have their own floor already (`wants.MinCommunity`).

A film with no crowd row, in a list the crowd serves, joins as 0.7 content and 0.3
votes in place of §5.4's 0.15 and 0.85: ordering new films by votes was the same
fault. `source.TasteOptions` and `merge.TasteOptions` hold the numbers; a person's
lists and their wants from the leads use them (a lead is no title of the library, so
rule 3 does not reach it), and a model is still judged with `DefaultOptions`, which
the measure of public favourites needs.

Measured on held-out MovieLens people with ten likes, nDCG@10 by how known the film
is: best known 0.273 to 0.067, middle 0.021 to 0.062, least 0.005 to 0.046; films in
anyone's first ten 330 to 927. It guesses fewer hits, by design. The numbers were set by eye on
made-up viewers, not fitted, the fifth rule's too.

### 5.4 The score

The sources are joined by score, each scaled first, with a branch for a
title the crowd cannot see. This is the relative score fusion of the
owner's sketch with the weights §2 measured in place of its 0.65 and 0.75.
The first draft joined by rank, and that lost.

1. **Candidates.** Only `Taste.Candidates`: on the server, playable by the
   person under their share, not watched, not avoided, not ruled out.
   Nothing new: these are the 12-16 design's.
2. **Scale.** `crowd` and `content` are each scaled over the person's
   candidates: the best is 1, the 200th is 0, and every title after it is
   0. `prior` is scaled over every title of the library, the most voted 1
   and the least 0.
3. **Join.**

       for a person who has a positive with a row:
           a title with a row     score = 0.9 * crowd + 0.1 * content
           a title with no row    score = 0.5 * (0.85 * prior + 0.15 * content)
       for anyone else, and in a library with no model:
           every title            score = 0.85 * prior + 0.15 * content

   A title matching one of the person's declared likes gains 0.05 (call:
   public data has no declared likes, so only §9's live counters can test
   it). Ties break by title id, so the same inputs always give the same
   list.
4. **Caps.** At most two titles of a franchise in any ten (call).
5. **Cut** to 200.
6. **Turns**, only where the third line of the join made the list (no
   crowd model, or a person with no positive that has a row) and the
   person has six positives or more (2026-12-31, §9 experiment 8). The
   positives are split into at most three taste groups by the content
   table's likeness, and each group's content values are scaled over the
   candidates as step 2 scales a source. The candidates are ordered by
   0.85 * prior + 0.15 * the largest of a title's group values, and the
   first 50 are dealt: each title belongs to the group that gives it that
   largest value (a tie to the larger group; a title no group values
   keeps its place), and every other place, in order, goes to the group
   with the smallest (places taken + 0.5) / (titles in the group), which
   gives its first title left. An entry's `score` and `parts` stay step
   3's; `rank` is the place after the turns and need not follow the
   score. The caps and the reserved places (§5.5) are applied again
   after.

The three weights are measured (§2). For a title the crowd knows, any
crowd weight from 0.8 to 1 scores within 0.005; 0.9 keeps the content
value in the score and in the packet at no measured cost. The weight on a
title with no row was tried at 0.35, 0.5 and 0.75 with the prior alone
and at 0.5 with the mix. From the tree's code (§2's second table) the mix
reaches furthest in every fold, 0.35 and 0.5 with the prior alone are
level with each other behind it, and 0.75 falls below doing nothing up to
ten titles and not on a long history. The 0.15 is the best of 0.15, 0.3
and 0.5.

### 5.5 A title the public has never heard of

22% of the Movies library has no row in the model, and every film newer
than the dataset is among them. Two things were measured by hiding rows
(§2):

- **Its place is set by how many people voted on it.** The second line of
  §5.4's join wins back most of the reach the missing rows lost and costs
  the top ten nothing. What the title is about adds almost nothing to
  that.
- **Nothing puts it in a top ten on merit.** nDCG@10 stays at .240,
  against .275 with every row, under every treatment tried.

So the list keeps places for the titles the dataset could not have known
(call): each ten of the first twenty gives its last place to the
best-scored title released after the dataset's last day, when the ten
holds none. Accuracy does not ask for this; §3's failure does. The
counters of §9 say whether those places get played, and the rule goes if
they do not.

Not measured, and kept as an experiment: lending such a title the crowd
rows of its nearest content neighbours that have one. Series, anime, music
and books have no crowd model yet (§11) and run on the third line of the
join.

### 5.6 What is kept about each title

For each of the 200, the engine keeps what it computed, and invents
nothing:

- `rank`, `score`, and `parts`: each source's scaled value and each crowd
  table's rank.
- `because`: the person's titles that carry the score, with their shares.
  A crowd value is a sum over the history, so a title's share is its term
  in the `ease` table over the sum of the terms, or the `walk` table's
  where EASE has none. The three largest of at least 10% are kept. The
  content table gives its own the same way, and the catalog's facts say
  what the two titles share (a director, a keyword, a matched like).
- `evidence`: how many of the person's titles speak for it, and
  `support`: how many public people liked it, 0 for a title with no row.
  `confidence` is evidence / (evidence + 3) (call).

The first draft kept `against`, the history titles whose weight to the
title was negative. The file keeps no negative weight (§6.2), so the crowd
has none to give.

### 5.7 Rows

Rows keep their definitions (12-16 design §5). Top picks is the list's
head. A "Because you liked X" panel holds the titles whose largest
`because` is X, in the list's order, where today it holds what resembles X
by content alone; a pool's panel orders its members by the list. Up next
is unchanged. Something different stays the model's own ask until §10's
phase 4.

## 6. Training

### 6.1 The data

The owner ruled for MovieLens (2026-12-30: "We should use the movielens
dataset"). The release is 32M, which runs to October 2023; 25M, the one
TensorFlow Datasets carries, ends in November 2019.

`pkg/recommend/ratings` knows a dataset by name: where it is fetched,
its SHA-256, its licence and how its ids map to TMDB's. The first is
`movielens-32m` (`https://files.grouplens.org/datasets/movielens/ml-32m.zip`,
239 MB, SHA-256 `e4a68655d7386b8f95f2f2424b2ff975dfdd15ffd59e0d864a14dca43e99d6ee`
as fetched on 2026-12-30; `links.csv` gives each film's TMDB id).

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
  which puts a local copy of the archive through the same code and, with
  `-put`, into the object store.
- **The switch governs the fetch and nothing else.** A training uses the
  ratings object whenever it is in the store. With the switch off and no
  object a film library is trained on content at once; with it on and no
  object yet, a first model waits up to an hour for the fetch.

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

One model for each library: its content table always, and its crowd tables
where the library's kind has a dataset. Today that is each Movies library.

**The universe** is every title the model will hold: the library's titles
and any title in anyone's signals, capped at 5,000. On talos that is about
1,500 titles for Movies. A title has a crowd row when it has at least 20
public likes (`linear.MinLikes`). The 1,000 best-liked films the server
lacks (the leads of §10's phase 4) are a parameter of the training that is
0 until phase 4 says how it wants them held: measured on the Movies
library on 2026-12-31, holding them costs .02 to .03 of recall@100 at
three, five and ten titles (each title keeps its nearest of the whole
universe, the leads take some of the places and no library list can show
them) and takes the peak from 127 MB to 235 MB.

**The train task**, in the recommend agent:

1. Stream the ratings object; hold out one public person in twenty.
2. First pass: the walk's weighted co-occurrence in a float32 matrix; keep
   each row's 200 largest; free it.
3. Second pass: G in a float64 matrix; add lambda; Cholesky and inverse in
   place (gonum's `lapack64.Potrf` and `Potri`); scale to B; keep each
   row's 100 largest positive weights; free it.
4. The content table (§6.3): under the `cards` encoder, first embed the
   cards whose digest changed and write the vectors' object. Then every
   pair's measure in a float32 matrix; keep each row's 100 largest; free
   it.
5. Score the held-out people as §2 does, on the rows as kept, at 3, 5 and
   10 titles and 80%, for popularity, each table, the crowd and the join.
6. **Refuse a bad model**: if the join's nDCG@10 at five titles is not
   above popularity's, keep the old model, log and count it. The rule
   needs someone to measure on: when the five-title fold held fewer than
   100 people the model is published unjudged, and its metadata says so.
   A library whose kind has no dataset is always unjudged.
7. Write the file below and put it as one object, `linear.<library>`. Its
   metadata holds the version (build time), the dataset, the universe's
   digest, the parameters, the content encoder and step 5's numbers.

Peak memory is one matrix: 39 MB at 2,200 titles, 200 MB at the cap, by
arithmetic. Measured, the whole task peaks at 127 MB for the Movies
library and 418 MB at the cap, so the recommend agent's limit is 1Gi and
two CPUs whenever the recommender is on. On two cores the Movies training
takes 12 s. A library with no dataset runs steps 4 and 7 alone.

**The file** is the flat binary of the owner's sketch, holding three
tables where the sketch holds one. All numbers are little-endian.

    header, 32 bytes
        magic      4 bytes     "CRLM"
        version    uint32      1
        titles     uint32      N
        tables     uint32      T
        built      int64       Unix milliseconds: the model's version
        reserved   8 bytes     zero
    ids            N x int32   each title's TMDB id, ascending
    likes          N x uint32  public likes; 0 says the title has no crowd row
    then T tables, each
        name       16 bytes    "ease", "walk" or "content", zero-padded
        k          uint32      K, the neighbours kept for a title
        reserved   uint32      zero
        indices    N x K x uint32    row i: where title i's neighbours stand in ids
        weights    N x K x float32   descending in a row; a short row ends in zeros

Row i holds what title i gives to others: a person's value for title j is
the sum, over their positives i, of row i's weight at j. A table costs
8 x K x N bytes: 7 MB for the three at 2,200 titles, 16 MB at the cap.
Only positive weights are kept, as the sketch has it (measured, §2: 3% on
long histories). Version 1 names a title by its TMDB id; a kind keyed
otherwise (music, books) is a later version's (§11).

**The loader**, `pkg/recommend/linear`, is the sketch's with the checks a
file from a store needs:

- `Load` reads through a size cap and refuses a file whose magic, version
  or length is wrong, whose ids do not ascend, or that holds an index at
  or past N. Each table is two flat slices, with no pointer for a row: the
  collector has nothing to walk.
- `Score(table, positives, weights, out)` adds each positive's K weights
  into `out`. `weights` is a multiplier for each positive, all 1 today
  (§5.1); the sketch's recency and rating multipliers go here once §9 has
  measured them.
- Score buffers of N floats come from a `sync.Pool` on the model.
- An agent holds one `atomic.Pointer` to a model for each library. When
  the object's record names a new version, the agent loads it, checks it
  and swaps the pointer; a list in flight finishes on the old one. A file
  that fails its checks is never swapped in.

Training stays Go (the owner, the same day: "the training, scoring, all
recommended portions written in go"), so the sketch's Python exporter is
not taken. The format is open: a file written by any trainer loads.

**When.** The due pass asks for a training when a library has no model,
when the dataset, the parameters, the encoder or the code's version
changed, when `cards` was asked, an endpoint is set and the model that
stands was made by `facts`, when a title was added to the library or left
it since the last request, or weekly; never more than once a day for one library. A
training is seconds, and a title added today is in tomorrow's lists at
the latest. (The first draft waited for 2% or 25 titles.)

### 6.3 Content vectors

The content table is made from a measure between two titles. Two encoders
give one; the table, the file and the score do not know which. One table
is made by one encoder.

**Which a library gets** (owner, 2026-12-31: "Add dense vectors to the
plan"). `agents.recommend.content.encoder` is `auto` by default:

| The library | Encoder | Why |
| --- | --- | --- |
| Its kind has a dataset (Movies today) | `facts` | Beside the crowd the two cannot be told apart (§2), and `facts` costs nothing |
| Its kind has none, and an embeddings endpoint is set (Series and Anime on talos) | `cards` | Under a vote count the card measured 4 to 9% over the facts on films (§2; the vector record's §10) |
| Its kind has none, and no endpoint is set | `facts` | The chart sets no endpoint, so a fresh install runs no model |

`facts` or `cards` in place of `auto` forces one for every library.

**`facts`.** The pairwise measure the tree already has:
`pkg/recommend/likeness`, the 12-16 design's likeness of two titles from
their keywords, genres, people, franchise, era and the provider's lists,
read against the library's own pairs. No model, no vector, nothing stored.
§2's "sparse tokens" stand in for it: the same facts, less the lists and
the era, as TF-IDF. Phase 0 scores the measure itself.

**`cards`.** The owner's third sketch, as evaluated:

- **The card** is the sketch's, written from the catalog's record by
  `pkg/recommend/content/card`: title and year; kind and genres; countries
  and language; two directors or creators; five cast; the franchise;
  twelve keywords after the sketch's list of noisy ones; the tagline; the
  overview to 600 characters. Left out, as the sketch says: ratings,
  votes, runtime and ids, which an embedding model reads badly and the
  score has elsewhere. One card, one vector: the sketch's split into a
  theme vector and a people vector measured 6 to 18% under it (the vector
  record's §4), and a descriptor of tone written by the language model
  added nothing under a vote count (its §6).
- **The model** is nomic-embed-text v1.5 at 8 bits: 768 dimensions, 140
  MB, on CPU, 0.29 s a card on six threads. bge-m3 measured the same at
  four times the size and time (the vector record's §5). Every card
  carries the one prefix the model asks of a document (`search_document:
  `), since a title is only ever compared with a title.
- **The endpoint** is a setting, as the language model's is:
  `agents.recommend.content.embed.url` and `.model`, any server that
  answers `POST /v1/embeddings` in the OpenAI shape. Sixteen cards a
  request, through the agent's limiter and a capped body. On talos it is
  to be a `Model` on the model host (ADR-0035), whose engine answers the
  route for a file whose metadata names a pooling (ADR-0036, built
  2026-12-31): `input` a text or a list of up to 2,048, vectors of length
  one, a 400 that names the index of an input past the context, and a
  503 with `Retry-After` while the model loads, which the client waits
  out within the task's heartbeat. Its address is
  `http://model-<name>-0.<release>-models.<namespace>.svc:8080`. Until a
  Model is made the endpoint is whatever serves the model, llama-swap
  included.
- **The vectors** are one object for a library, `vectors.<library>`, in
  the store the model's file is in, flat like it: a header (magic
  "CRLV", version, titles N, dimensions D, the encoder's name), N ids, N
  digests of 32 bytes, then N x D half-precision floats. 3.4 MB at 2,200
  titles of 768. A card's digest is over the encoder's name and the
  card's text. The train task embeds the cards whose digest is not in the
  standing object and writes a new one; a first pass of the 783 series
  on talos is about four minutes, a new title one request.
- **The table.** The collection's mean vector is taken out (measured on
  long histories: .057 with it left in, .081 with it taken out), each
  vector scaled to length one, and each title keeps its 100 nearest by
  cosine. The score then reads the table as it reads any other; no vector
  is opened when a list is made.
- **When the endpoint fails**, or any title is left without a vector, the
  table of that training is made by `facts`, the model's record says so,
  and `clustarr_recommend_embeds_total` (`outcome`) counts it. The next
  due training tries again. Nothing waits on the embedding model.

**What it does not change.** A library with a crowd model, which stays on
`facts`. The join and its weights (§5.4): a library with no dataset is
0.85 of the provider's votes and 0.15 of content, whichever encoder made
the table. The packet, the lists and the read path.

**What it has to stand on.** No public data has series, so the encoder is
on for Series and Anime on the strength of films standing in for them.
The live counters of §9 by leading source are the only check there, and
ten people may not separate two encoders. It also puts TMDB's overviews
through an embedding model, which is the use §13's item 7 asks the owner
about and has no answer yet.

**What the same vectors could do later**, each its own decision (the
vector record's §14): a rail asked for in words, a search by description,
and a person's films speaking for series. The first and the last need the
Movies library's cards embedded as well, which is seven more minutes and
no change to its lists.

### 6.4 pgvector, evaluated

The owner's word of 2026-12-31 is for the vectors of §6.3, in a flat
object; what follows is unchanged by it.

The owner's fourth sketch keeps the vectors in Postgres: a `halfvec`
column, a key of kind and TMDB id, HNSW indexes whole and partial, and
iterative scans for filtered queries. The library store is PostgreSQL 18.6
and pgvector 0.8.7 is in its image, not installed (talos, 2026-12-30).

**What is right in it.** Half-precision vectors: half the bytes, and
pgvector indexes them to 4,000 dimensions. The composite key, which is the
catalog's own. Partial indexes for a column of few values, `SET LOCAL` for
the scan settings, and `REINDEX CONCURRENTLY` after a bulk re-embed are
pgvector's own advice. One note on the recipe: iterative scans have to be
switched on before pgvector 1.0, which enables them by default, and
20,000 is already the default of `hnsw.max_scan_tuples`.

**Why it is not taken now (call).**

1. **Nothing needs a vector when a list is made.** The content table gives
   the order the taste vector's query would (§5.2), from the file the
   agent already holds.
2. **An agent cannot reach Postgres.** Agents couple through NATS alone,
   and the manager is the store's only writer. With the vectors in a
   table, the manager would write every vector and run every person's
   query, and so stand in the path of every list.
3. **Beside the crowd the dense vector measured no better** than the
   facts the catalog holds (§2), so for films the table would store
   something the score does not use, and for the kinds that do use it the
   content table already holds what a query would return.
4. **The size is 2,255 titles on the server**, where the sketch is sized
   for 100,000 to 250,000. pgvector's default is an exact scan with
   perfect recall, and its documentation says a small table may be faster
   without an index. An HNSW index with a filter can return fewer rows
   than asked, which is what the iterative scans are for.
5. **It would be a new requirement** of every install's Postgres and of
   the test suites' embedded one.

The vector record keeps the sketch whole (its §7.2), with the sketch's
reasons, what pgvector's documentation says of each, and what changes on
clustarr.

**What would change that:** a second reader of the vectors that the
manager's data service answers (a search by description in the ui), or a
catalog of titles the server lacks past about 50,000. Then the table is
the sketch's, less the columns the catalog already holds:

```sql
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE title_vectors (
    kind      text         NOT NULL,
    tmdb_id   bigint       NOT NULL,
    encoder   text         NOT NULL,  -- the model and the card's version
    card      bytea        NOT NULL,  -- the card's digest: embed again when it changes
    embedding halfvec(768) NOT NULL,
    PRIMARY KEY (kind, tmdb_id)
);
```

The manager writes it from the train task's answer and is its only reader.
It has no index under about 50,000 rows; past that, one partial HNSW index
for each kind (`halfvec_cosine_ops`, m 16, ef_construction 128), and the
sketch's settings inside the query's transaction. The 50,000 is a
judgement, not a measurement.

### 6.5 Versions and staleness

| Thing | Carries | Is due when |
| --- | --- | --- |
| Model | version, dataset, universe digest, parameter digest, content encoder | §6.2 |
| Vectors | the encoder's name (the model and the card's version), each card's digest | a card's digest is not in the standing object, at the next training |
| List | the model's version, the configuration digest (sources, weights, caps), the revision of the person's signals, the build time | any of the three differs from what stands, the library's titles changed, or it is a week old |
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
  "model": "1798675200000", "encoder": "facts",
  "config": "9f2c...", "signals": 412, "source": "join",
  "history": {"positive": 37, "withRow": 31, "negative": 4},
  "entries": [
    {"id": "m0001", "rank": 1, "score": 0.93, "confidence": 0.7,
     "parts": {"crowd": 0.97, "ease": 2, "walk": 5, "content": 0.58, "prior": 0.71},
     "because": [{"id": "m0002", "share": 0.41}, {"id": "m0003", "share": 0.22}],
     "evidence": 7, "support": 18250}
  ]
}
```

About 55 KB at 200 entries. `source` is what ordered the list: `join`, or
under the evidence gate `declared`, `arrivals` or `popular`, whose entries
carry the prior and no `because`. A library's name goes into the key
through the bus's key token, since a name may hold a space. A
collection's `Picks` record keeps its shape and its readers; a pick gains
`score` and `parts`.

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
  "task": {"choose": 20, "maxMove": 8, "maxDrop": 5, "reasonChars": 140},
  "person": {
    "history": {"positive": 37, "rated": 6, "negative": 4},
    "profile": {"likes": ["heist"], "avoids": ["gore"], "notes": ""},
    "leans": ["conspiracy", "films by d1"],
    "recent": [{"title": "Film A", "year": 1998, "signal": "finished"}]
  },
  "candidates": [
    {"n": 1, "title": "Film X", "year": 2001, "from": "crowd",
     "confidence": "high", "because": ["Film A", "Film B"],
     "genres": ["Thriller"], "labels": ["heist", "double-cross"],
     "by": ["d1"]}
  ]
}
```

The layout is the short one a reviewer proposed and this design took
(2026-12-31; the vector record's section 12.2), in place of the first
draft's, which carried every number and measured 5,369 tokens.

- `n` is the title's place in the list, 1 to 25, and the only name the
  reply may use: a number cannot name a title the packet lacks, and the
  packet carries no id of any provider.
- `from` is `crowd` where the crowd's rows placed the title and `cold`
  where the score is the provider's votes and a little content (§5.4).
  The model is told that the cold ones are where its own reading can add
  most.
- `confidence` is a word, from §5.6's number: `high` at 0.7 and over,
  `some` at 0.4 and over, else `low`. No score, part or vote count is in
  the packet: a model asked to weigh numbers it cannot place does worse
  than one told which titles the engine is sure of.
- `because` is up to three of the person's own titles that carry the
  score (§5.6), by title. `genres` is up to three; `labels` up to five of
  the title's keywords, the rarest in the library first (fewest titles
  carrying it, ties by spelling), after the card's list of noisy ones
  (§6.3); `by` up to two directors or creators.
- `person.profile` is what the person declared, as the prompt carries it
  today. Birth year, sex, region and leaning stay what they were ruled to
  be: context the model reads, which rules nothing out. Only `avoids`
  removes a title, and the engine has already done it. `leans` is up to
  eight of the ledger's strongest, in words; `recent` the last eight
  titles touched, with what happened.
- The packet names nobody: no account, no username. It holds no time, so
  the same list gives the same bytes, and its digest is SHA-256 of them.
- **Budget**: 8,000 bytes of JSON, about 2,000 tokens. A packet over it
  is cut in this order until it fits: `recent` to four, `labels` to
  three, `by` dropped, `because` to two, `leans` to four, then
  candidates from the last, never under fifteen.

**The reply**, under a schema: `{"moves": [{"n": 3, "nudge": "up1",
"reason": "..."}]}`, a `nudge` of `up2`, `up1`, `keep`, `down1`, `down2`
or `drop`, a drop with a `why` of `off_profile`, `too_similar` or
`wrong_mood`, and one line of reason. The model's thinking is turned off
for this ask (measured, §2).

**The engine moves the titles, not the model** (`pkg/recommend/packet`).
A title's new place is its rank less `maxMove`/2 for each step of its
nudge, ties by rank, and the lowest-ranked `maxDrop` of the drops are
honoured. No reply can move a title more than `maxMove` places or name
one the packet lacks: asked to reorder freely within a limit, the model
broke it for half the titles (§2). A reply that fails its schema is no
answer; an `n` the packet lacks, or named twice, is skipped; a candidate
left out counts as `keep`. Reasons the model did not write are written
from `because` by template.

**The answer is kept by title, beside the list** (same bucket): the
packet's digest, when it was asked, and for each title its nudge and
reason. Whenever rows are formed from a list, the standing answer is
applied to the list's head first: a nudge whose title is no longer in the
head is ignored, the rest move from the places the titles have now. So a
play changes the picks at once from the engine alone, the model's last
word still shapes what it spoke about, and a new answer replaces the old
one whole. A pick the answer moved or gave its reason has `source`
`turn` and says how far it moved; `clustarr_recommend_packet_moves`
counts the places each answer moved a title.

**When.** After a list is written, if its packet's digest is not the
standing answer's, and at most once in thirty minutes for a person and
library (call; six hours in the first draft, shortened on 2026-12-31 so
that a play or a rating is answered the same sitting: the vector
record's section 12.1). Only for a list a model made, and only its
collections that the list orders (§10, phase 2): a collection with a
prompt keeps the exploring turn. A list is shown the moment the engine
writes it; the model's order replaces the head when it arrives. The ask
is timed.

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
  and a catalog dump in, §2's tables out, for any source or join. Three
  experiments of the first draft were run by the throwaway program on
  2026-12-30 and set §5.4 and §5.5: the content model beside popularity,
  the join and its weights, and hidden rows. Phase 0 repeats them from the
  tree's code. Run since, or not yet run:
  1. The tree's own likeness measure as the content table, beside the
     sparse tokens that stood in for it. **Run 2026-12-31: it can stand
     in.** In the engine the two are within .001 in every cell
     (.273/.693, .269/.710, .237/.708, .199/.775 with `facts`). Alone,
     `facts` reaches further (recall .270, .297, .318, .389 against .241,
     .271, .294, .358) and orders the first ten a little worse on long
     histories (.082 and .072 against .084 and .080). For a title with no
     row the two are within .002 in the chosen join. With no crowd model,
     public likes with 0.15 `facts` is ahead of tokens (.255, .233, .193,
     .145 against .252, .229, .185, .138), and the provider's votes with
     0.15 `facts` is behind on short histories (.186, .170 against .194,
     .174) and level after.
  2. A history of everything a person rated, scored for what they went on
     to like, by a model trained on likes and by one trained on every
     rating. This decides what a play with no rating should count as.
  3. Graded weights and negative weights (§5.1), and the sketch's recency
     and rating multipliers. **The positive half run 2026-12-31
     (`-experiment weights`, `select`): taken.** A like the person rated
     5 stars (class loved) weighs 2, and a like's weight falls by its
     place in the person's history, 1 for the newest to 0.5 for the
     oldest. Chosen among 23 settings on the 10,032 validation people
     (highest mean nDCG@10 on the engine row, losing no more than .003 at
     three titles) and then read on the test people: .2755, .2756,
     .2478, .2114 against .2730, .2687, .2374, .1991, the gain at 80%
     the same in each half of the people (+.0128, +.0119). Place alone,
     which is all a play with no rating can have, keeps two thirds of
     it (.2741, .2724, .2437, .2073). A half-life in years did no better
     than place. The public's histories are rated in bursts, so place
     there is not the calendar; the household replay is the check.
     Negative weights: not run.
  4. A title with no row borrowing its content neighbours' rows (§5.5).
  5. The `cards` encoder against `facts` on any kind that gains a
     dataset (§6.3). Until one does, films stand in.
  6. The line a public rating must reach to be a like. **Run 2026-12-31
     (`-train-like`): 4.0 stays.** At 3.5 nothing gains. At 4.5 EASE
     alone gains .005 to .008 on short histories, the engine is within
     noise, and 108 of the library's titles lose their row.
  7. What the lists are made of (`-experiment measures`), since nDCG on
     public people rewards the famous. The engine's first tens reach 426
     of the library's titles and its first twenties 540; the 50 titles
     with the most votes take .56 of the first twenty places; two people's
     first twenties share .20. A list with no crowd model, votes with
     0.15 content: 119 and 136 titles, .86 of the places, .36 shared; at
     0.3 content 311 and 371, .63, .19, for .03 of nDCG@10 on short
     histories; at 0.5, 651 and 776, .39, .10, for .06. And raising
     content narrows a list inside: the share of people whose first ten
     touches two or more of their own taste groups falls from .84 to .73
     (ten titles) and .72 to .53 (80%).
  8. The remedy for 7 (`-experiment pooling`): the content value pooled
     over a person's taste groups (at most three, for a history of six
     likes or more) in place of one sum. **Taken for a library with no
     crowd model: content stays 0.15 and the first 50 are dealt in turns**
     (each title belongs to the group that values it most; each place
     goes to the group with the smallest (taken + 0.5) / size, which
     gives its best title left; a title no group values keeps its place).
     Beside the sum at 0.15 on ten titles and on 80%: nDCG@10 .130/.106
     against .132/.106, recall the same, first-ten reach 136/148 against
     109/110, the most-voted 50's share .77/.74 against .82/.79, shared
     .23/.21 against .30/.27, two groups or more .99/.93 against .84/.72.
     The groups and the variety are judged by the likeness that builds
     the content value, and turns raise the count partly by construction;
     what is measured apart from that is that the order costs nothing and
     people's lists are less alike. **From the engine's own code**
     (`-experiment engine`), with the weights of experiment 3 and the
     franchise cap, which is what ships: nDCG@10 .133/.109 against
     .138/.111 for the sum (paired: -.0056 and -.0018), shared .235/.210
     against .310/.272, two groups or more .99/.90 against .87/.75. So
     beside the weights the turns are not free, and they are kept (call):
     4% of nDCG at ten titles for lists a quarter less alike. In a library with a crowd model no
     pooling moved nDCG by more than .0004: none is used there.

The household replay stays what it is: a check that nothing got worse.

**Live**, on the two counters that exist: `clustarr_recommend_picks_watched_total`
and `..._ignored_total` gain a `source` label, the pick's leading source,
so the sources can be compared on what people play. New, all named in
`docs/observability.md` when built: `clustarr_recommend_trains_total`
(`outcome`: `done`, `refused`, `failed`), `clustarr_recommend_train_seconds`
(`stage`), `clustarr_recommend_model_titles` (`kind`),
`clustarr_recommend_model_quality` (`model`, `fold`, `measure`),
`clustarr_recommend_list_seconds`, `clustarr_recommend_packet_moves`,
`clustarr_recommend_embeds_total` (`outcome`: `done`, `failed`,
`facts`) and `clustarr_recommend_embed_seconds`. No label is a title, a
library's name or a person.

## 10. Where it lives, and phases

Packages (call), each one short word under `pkg/recommend/`: `ratings`
(a dataset as likes), `linear` (the file, its loader, scoring and shares)
with `linear/gram`, `linear/ease` and `linear/walk` (the trainers),
`content` (the table from an encoder) with `content/card`, `source`,
`merge` (the scale, the join and the caps), `serve`, `packet`, `measure`.
Only `linear/ease` imports gonum, and only the agent and the `hack` tools
link it. The topology gains one consumer,
`recommend-train` (the ratings and train tasks, one at a time, with
progress heartbeats), two work subjects under
`clustarr.work.catalog.recommend.` (`ratings.>`, `train.>`), one KV bucket
and one object store. No CRD, no table, no binary.

| Phase | Builds | Proven by |
| --- | --- | --- |
| 0 | `measure`, `hack/recommend-eval public` | §2's tables from the tree's code within 0.005; experiment 1 run |
| 1 | `ratings`, `linear`, `content` with the `facts` encoder, the train task, the object store, the metrics | EASE against a hand-solved matrix; a file written and loaded back, and every kind of damaged file refused; on kind, a training from a small fixture dataset and a swap to a second version under load; on talos, the Movies model with its numbers |
| 2 | `source`, `merge`, `serve`, the list task and record, rows from the list | on kind, a person with three likes gets a list the crowd leads, a title with no row stands in the first twenty, and a play changes the list in seconds with the model server stopped |
| 3 | `packet`, the bounded turn | on kind with a stub model, no reply moves a title past the limit and a broken reply leaves the engine's order; the ask timed on real packets on talos |
| 2b | `content/card`, the `cards` encoder, the vectors' object, the endpoint's settings and `auto` (§6.3; owner, 2026-12-31) | the card against a fixture of each kind; the object written and read back, and a damaged one refused; on kind with a stub embeddings server, a library with no dataset is trained by `cards`, a second training embeds only the cards that changed, and with the server stopped the table is made by `facts` and the list is still made; on talos, Series and Anime trained by `cards` with the encoder in their records |
| 4 | leads into wants from a file of their own, the titles beside one title read from the model, Something different from the engine (`2026-12-31-recommendation-engine-phase4.md`) | each measured by the harness before it ships, as its note says |
| 5 | A dataset for another kind; a rail asked for in words, a search by description, films speaking for series | one decision for each (§11; the vector record's §14) |

**Phase 0 as built (2026-12-31).** `hack/recommend-eval public` takes
the compact ratings object, the library's ids and a catalog dump, and
prints §2's rows from the tree's packages with each row's largest
difference from the figure this document gives; `-check` fails on a
difference over 0.005. Of the 30 rows it has a figure for, 23 are within
0.0013: popularity, both walks, the three forms of EASE, the fusions, the
crowd from the file's rows, the tokens alone, the join at every weight,
the engine in file form (written, read back, then scored), and every row
of a kind with no crowd model. The seven that differ are the rows for a
title with no row, by up to .033, for the three causes §2 gives under
that table; the program's own copy of the throwaway's arithmetic gives
those seven within .0009, so the difference is the engine's behaviour and
not an error in either. §2's second table is the engine's, and §5.4's
join stands on it. Three things the run turned up: the library is 1,150
titles and not 1,149 (one title has two ids in the dataset, which the
compact object joins and the throwaway did not); the "0.75 x content" row
was run with the crowd at 0.8 and not 0.9; and the count of distinct
titles is taken on the five-title fold over every title. Not repeated
from the tree: item-kNN, the dense rows, the sketch as written and the
first draft, and the provider's similar lists.

**Phase 1 as built (2026-12-31).** The ratings task and the train task
run in the recommend agent on the consumer `recommend-train` (one task at
a time, a heartbeat every 20 s); the manager's due pass asks for them
every five minutes from its own record of what it last asked; the objects
are `ratings.<dataset>` and `linear.<library>` in
`clustarr-recommend-models`; the agent keeps one holder a library and
swaps it when the store shows a new build. On the Movies library with the
real dataset the task measured popularity .236/.640, .208/.627,
.165/.592, .116/.586; EASE .250/.619, .250/.662, .226/.686, .199/.773;
the walk .279/.702, .271/.715, .234/.703, .181/.743; the crowd .275/.693,
.268/.710, .234/.708, .194/.773; and the join .273/.692, .269/.710,
.237/.708, .199/.775: phase 0's figures within .002, and published.
Metrics: `clustarr_recommend_trains_total`, `_train_seconds`,
`_model_titles`, `_model_quality`. The consumer's pending ceiling was 4
and is 32: a task naked onto its back-off holds its place while it waits,
and on kind four failed trainings stopped every library's (4 held, 28
undelivered).

**Phase 2b as built (2026-12-31).** `content/card`, `content/embed` and
`content/vectors` are §6.3's card, client and object. A training asks for
the cards not in the standing object 160 at a time, sixteen a request,
and writes the object after each 160, so a stopped pod's work is kept. A
503 or 429 is waited out for at most two minutes a request; a 400 that
names an input too long (in `cmd/model`'s words) halves that card's
overview, three times at most; anything else leaves the table to `facts`
until the next day's training. The endpoint's address may hold no user,
and no error prints it. `rarest`, the keyword selection of the vector
record's section 12.1, is an option nothing turns on for the card and is
what the packet's labels use. Off on talos: no endpoint is set, and
Series and Anime are the owner's to start later (§13). Not run: any real
embeddings server, and the kind scenario
(`test/e2e/recommend_cards_test.go`).

**Phase 3 as built (2026-12-31).** `pkg/recommend/packet` is §8's packet,
reply and rules, and `harness/packet.go` the ask. The due pass follows a
settle with one packet's turn, at most one a person in thirty minutes
(`packet.Floor`); the settles of a floor share the turn at its end. The turn
carries its settle's time and is handed back each minute while the list is
older, its last delivery asking about the list that stands. The answer is
kept beside the list, at `<list key>.answer`, and is applied to the raw list
whenever the shelves are formed, so moves never add up. It moves a title at
most 8 places and drops at most 5; within that, the franchise cap and the
places kept for newer titles hold as in the list. Each reason passes the
exploring turn's check, and a refused one shows the engine's. A model that is
down, slow or answers badly changes nothing but the floor. A collection with a
prompt, or in a library with no crowd table, keeps the exploring turn. An
error of `pkg/llm` holds the server's status and never its body. A later
answer replaces the one before whole, so a dropped title can come back. An
answer says until its lists are formed that they are not (`unformed`), so a
delivery that failed between the two is finished by the next and not taken for
done. Not run: any real model on the packet as shipped, and the kind scenario
(`test/e2e/recommend_packet_test.go`).

**Phase 2 as built (2026-12-31).** The settle task builds a person's
list for each library (`list.Build`) and puts it in
`clustarr-recommend-lists` (a record nobody writes again expires after 30
days) before it forms rows; `clustarr_recommend_list_seconds` times it.
Who orders a collection is one predicate, `list.Orders`, read by the
settle and by the turn alike: the list orders a collection that has no
prompt, in a library whose model has a crowd table (`crowd` in the
record). A collection with a prompt, and every collection of a library
with no crowd, is settled as it was before there were lists. As first
built the rule was "made with a model", and every library trains a model
of content alone when no ratings were fetched: a cluster with the ratings
switch off would have traded the language model's picks for the most
voted titles in every collection with no prompt. The rule after that,
"the library has a crowd table", went live on 2026-12-31 and did the same
to two of five people, who had liked nothing the public rated: `crowd` now
says that the crowd speaks for a title of this person's list, and the turn
keeps their collections until it does. Records of the rule before still stood,
so `list.Orders` also reads an entry's own crowd part; and Top picks a list
made that no list orders any longer are not kept, nor shown to the model as
the shelf it has: the person's own turn chooses all of them again, and leaves
them empty where nothing can be given a reason (`rebuildVersion` 6 has that
turn come once). So Series and Anime are
unchanged, `cards` included, until it is ruled that a list with no crowd
is better than the turn it replaces; §13 asks it. Where the list orders, the picks
are its head with their score and parts, a seed's panel is the titles
whose largest because is the seed (a panel is kept at its own threshold,
6 titles new and 4 standing, filled from titles that are no other seed's
first), the turn may attach a reason to a pick and remove a title it
passed over but adds none, and a pick's `source` is the list's (`join`,
`declared`, `arrivals`, `popular`) or `turn`. A settle that forms too
little empties no shelf and no row. The keeper reads through `serve`: a
title watched or avoided since, gone from the library, or not playable by
the share leaves at once, with the model server stopped; a title the
catalog cannot describe stays. The manager asks for a settle on a play
or a rating (as before), when a library's model or catalog stamp changes
(at most once in 30 minutes a person), and when a person's list is
missing or a week old (read hourly). Not run on a cluster: the owner
moved every phase's kind proof to one run at the end of the build
(2026-12-31: "skip the e2e tests for this scenario and finish implementing
all waves ... a complete e2e test at the end and then fix").

Each phase is deployable alone, and work stops at any phase whose numbers
do not beat the one before. Phases 0 and 1 change nothing a person sees.
Phase 2b has no number of its own to beat (§6.3): it is on by the owner's
word and on the film stand-in.

## 11. Other kinds

MovieLens is films. Series, anime, music and books get the engine of §5
on the third line of its join, the provider's votes with 15% content,
until a dataset is chosen for each. On films that line measured 5 to 20%
over the votes alone (§2); it has no number on any other kind. With the
dense card as its content it measured 9 to 31% over the votes alone,
which is 4 to 9% over the facts (the vector record's §10); on that, and
on the owner's word of 2026-12-31, Series and Anime get the `cards`
encoder (§6.3). Music and books stay on `facts` until the file can name
their titles. The file's
first version names a title by TMDB id, which music and books do not
have. Candidates I
know of and have not verified for licence, shape or ids: ListenBrainz's
dumps for music (keyed by MusicBrainz ids, which clustarr already uses),
public MyAnimeList exports for anime, the Goodreads book graph for books.
I know of no public per-person dataset for television keyed to TMDB or
TheTVDB.

## 12. Failure and privacy

- **No model, no dataset, no egress:** the list is made from the prior
  and the content table, as a library with no dataset is.
- **A training fails or is refused:** the old model serves; the counter
  and the log say why.
- **The language model is down:** nothing waits; the engine's order and
  template reasons stand.
- **The embeddings endpoint is down or not set:** the content table is
  made from the catalog's facts (§6.3). A card holds a title's public
  facts and nothing of a person, and the endpoint is in the cluster.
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
5. **The franchise cap, kappa's place between 10 and 20, the 0.05 for a
   declared like and a play counting as a like** are not measured. The
   three weights of §5.4 are.
6. **The list is a NATS record, not a Postgres row.** An agent writes no
   table, and nothing queries across lists yet.
7. **TMDB's terms and the language model.** The clause quoted in §6.1
   reads on any use of TMDB's content "in connection with" an AI
   application, not only on training. The recommender has put TMDB's
   genres, keywords and people before a language model since 2026-12-16,
   and the packet's `facts` would too. The prior of §5.4 is its vote
   count. The `cards` encoder, on for Series and Anime since the owner's
   word of 2026-12-31, puts its overviews through an embedding model:
   the first use here that is not in front of a language model, and the
   one to settle before phase 2b reaches talos. Whether that use is inside the
   terms is the owner's to judge. Wikidata (CC0) carries most of the same
   facts and is the way out if it is not.
8. **The sketches' weights are not taken; their structure is.** The join
   is the sketch's relative score fusion with a branch, at 0.9 where the
   sketch has 0.65, and the branch is the provider's votes with a little
   content where the sketch has content alone. §2 holds the numbers each
   was chosen on.
9. **The crowd is the walk and EASE, not EASE alone** as the sketch has
   it. EASE alone is 9% behind at three titles.
10. **Dense vectors for a library with no dataset; none for films; no
    pgvector** (§6.3, §6.4). Ruled by the owner on 2026-12-31 ("Add dense
    vectors to the plan"), after the sketches and two reviews by other
    models were measured in the vector record. For films none of it
    changes a list: beside the crowd the best is within 0.007 of the
    crowd alone, and anchors, clusters, dislikes taken off the query, a
    gate on rating, a union by rank, a larger embedding model, a theme
    and people split and prose tone descriptors each measured at or under
    the plain card with one taste vector. What the card has is 4 to 9%
    over the catalog's facts under a vote count, which is every kind with
    no dataset, and that is where it is on. Still calls of mine inside
    the ruling: `auto` leaving films on `facts`; the fresh chart setting
    no endpoint; falling back to `facts` when the endpoint fails; and
    pgvector waiting for a reader outside the agent or a catalog past
    about 50,000 titles (the vector record's §14).
11. **Training is Go, not the sketch's Python exporter**, on the owner's
    earlier instruction.
12. **Two places in the first twenty are kept for films newer than the
    dataset** (§5.5). It is a rule against a failure, not for a number.
13. **Whether a list with no crowd model orders a collection** (Series,
    Anime, and Movies until ratings are fetched). It does not today: the
    language model still picks there (§10, phase 2). Such a list is the
    provider's votes with a little content, dealt over a person's tastes;
    it is instant and never repeats an ask, and nothing measured says
    whether people prefer it to the turn's picks.
    **Answered, 2026-12-31**: "Not yet, let's start with movies and move
    on to series and anime later". And to fetching the MovieLens ratings
    on talos, asked with its licence (research, non-commercial): "Yes".

## 14. Not verified

- Any number for the household itself. Ten people cannot separate two
  good models; the public numbers are the evidence.
- The tree's likeness measure as the content table. A TF-IDF of the same
  facts stood in for it.
- The provider's vote count as the household's prior. On the dataset's own
  people it is weaker than the dataset's like count.
- The content share on any kind but films.
- Training time at the agent's CPU limit, and the loader under a swap.
- An exact scan in pgvector at this size. It was reasoned from its
  documentation, not timed.
- Any vector method on series, anime, music or books, across kinds, or
  for a rail or a search asked for in words (the vector record's §15).
  The `cards` encoder is on for Series and Anime without one.
- An embeddings endpoint on talos. The numbers came from a llama.cpp
  server on a workstation's CPU; neither llama-swap nor the model host
  has served the model.
- The bounded ask on real packets. It was timed once, on made-up titles
  (§2).
- Trakt's related lists, Wikipedia's clickstream and the borrowed row of
  §5.5 as sources for titles the model cannot see.
- Whether the model's reorder beats the engine's order. Phase 3 logs how
  far it moves titles and what gets played, and if it does not win, the
  model writes reasons only.
