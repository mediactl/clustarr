# ADR-0034: A person's recommendations are made by a linear item-to-item engine in Go, trained on public ratings, and the language model only reorders a prepared packet

**Status:** Accepted, 2026-12-31 (proposed 2026-12-30), on the owner's request ("a system that produces highly
accurate and predictive media recommendations without AI - but in a higher quantity -
along with additional metadata that will be useful to the LLM for fine tuning the final
result"; then, approving the research's plan: "Write the design, as well as taking
inspiration from Gorse (for the server piece). Core engine on a linear item-to-item model
looks good - evaluate which is best for the stack - with the training, scoring, all
recommended portions written in go. Train it on public rating data"). Amended the same
day for four sketches the owner pasted ("We should use the movielens dataset and should
adopt a setup similar to the following"; "We should also evaluate the following when
designing the system"), each measured on the library first. Amended 2026-12-31 for two
reviews by other models of the vector path, on the owner's "Capture all of these methods
in the ADR docs for later - it's very possible we will use pgvector and dense
embeddings": every method is measured and kept in
`docs/superpowers/specs/2026-12-30-recommendation-engine-vectors.md`. Amended the same
day on the owner's ruling once that record was read, "Add dense vectors to the plan":
decision 11 now turns the embedded card on for a library whose kind has no dataset;
films and pgvector are as they were. Phases 0 to 4 are built since 2026-12-31
("Continue and do all phases"); what is deployed is in `docs/claude/status.md`, and
§13 of the design lists the decisions still the owner's. Design record: `docs/superpowers/specs/2026-12-30-recommendation-engine-design.md`.

## Context

The recommender of 2026-12-16 lets a language model choose. A person's turn shows the
model a window of 120 candidates; it explores with tools and commits a list. Three things
follow, and the owner named all three:

- **It is slow.** An ask takes four to eight minutes on the cluster's own model; the
  owner's three libraries took 26 minutes (talos, 2026-12-29).
- **It does not grow with what is known.** The window is cut to a 32,768-token context,
  so a long history buys nothing.
- **Its inputs are weak.** The model-free half is content likeness (genres, keywords,
  people) and TMDB's similar lists. It has no collaborative signal, and its score barely
  moved the order away from the community rating. The household is about ten people:
  their own co-occurrence can never supply one.

Research on 2026-12-30 (36 agents, 15 sources read, 118 of 120 claims standing) found
that on film data simple linear item-to-item models, properly tuned, match or beat neural
ones (Dacrema et al., 2019 and 2021; Steck, 2019), that a model trained on a large public
population can score a new person from a handful of titles with no retraining, and that a
language model is safest as a bounded reranker of a short list. The owner approved that
plan and asked which linear model suits this stack.

That was measured the same day on MovieLens 32M, in Go, with held-out public people
folded in by time from their first 3, 5 or 10 liked titles or 80% of a long history, and
every title of the real Movies library ranked for them (1,472 films; 1,149 with at least
20 public likes). nDCG@10 of what they liked next:

| Model | 3 titles | 5 | 10 | Long history |
| --- | --- | --- | --- | --- |
| Most popular | .236 | .208 | .165 | .116 |
| Item-kNN | .282 | .270 | .231 | .172 |
| RP3beta (beta 0.4 / 0.6) | .284 / .280 | .266 / .271 | .218 / .234 | .161 / .182 |
| EASE | .251 | .250 | .227 | .206 |
| RP3beta and EASE, fused by history length | .275 | .268 | .235 | .200 |

Three more runs (two sampled libraries, and one where every rating counts as a watch)
gave the same ordering. A model trained on the library's own titles beat a model of
5,000 titles restricted to them. EASE's inversion took 0.25 s at this size and 16 to
47 s at 5,000 titles, on 12 cores in pure Go. The design's §2 holds the full tables and
what they do not cover.

The owner's sketches were measured the same way: EASE's strongest weights in a flat
binary file with a loader in Go; EASE joined to content vectors in pgvector by relative
score fusion (0.65 EASE and 0.35 content for a title EASE knows, 0.75 content for one it
does not); a text card for an embedding model; and a pgvector table of half-precision
vectors under HNSW indexes. Content vectors were made two ways for every film: sparse,
from the catalog's keywords, genres, people and franchise, and dense, from the sketch's
card through nomic-embed-text v1.5.

| Model | 3 titles | 5 | 10 | Long history |
| --- | --- | --- | --- | --- |
| The fusion above, on the whole matrices | .275 | .268 | .235 | .200 |
| The same from the flat file's rows | .275 | .268 | .233 | .194 |
| Content alone, sparse / dense | .080 / .086 | .090 / .094 | .084 / .089 | .080 / .081 |
| The sketch as written, sparse / dense | .223 / .216 | .228 / .221 | .213 / .212 | .197 / .196 |
| The fusion with 0.1 content, sparse / dense | .275 / .274 | .269 / .268 | .238 / .239 | .204 / .203 |
| One title in five with no row: scored nothing | .240 | .238 | .217 | .177 |
| The same: the sketch's 0.75 content | .234 | .236 | .218 | .181 |
| The same: half of (0.85 provider's votes + 0.15 content) | .239 | .238 | .219 | .180 |
| No crowd model: provider's votes alone | .184 | .161 | .121 | .091 |
| No crowd model: the votes with 0.15 content | .194 | .174 | .136 | .109 |

For a title with no row, what the treatments change is reach, not the top ten:
recall@100 is .560 scored nothing, .568 with the sketch's branch and .643 with the votes,
against .691 when every title has its row.

## Decisions

1. **The list is made with no language model.** For each library a person sees, an
   engine writes up to 200 ranked titles, each with its score, the sources that put it
   there and the person's own titles that carry it. It is complete and shown before any
   model is asked.

2. **The core is one linear item-to-item model read two ways.** From one pass over
   public likes come RP3beta (alpha 0.6, beta 0.6) and EASE (lambda 1500). A person is
   ranked by both and the ranks are fused, EASE's share being h / (h + 10) for a person
   with h liked titles. Neither model alone is best for this stack: the walk leads
   under about ten titles, EASE over it, and the household has people at both ends.
   EASE alone, as the owner's sketch has it, is 9% behind the two at three titles.

3. **It is trained on public rating data, which each instance fetches for itself.**
   The dataset is MovieLens, on the owner's ruling, in its 32M release (to October
   2023; 25M ends in 2019), mapped to the catalog by TMDB id. It is off by
   default (`agents.recommend.ratings.enabled`). The project ships no ratings and no
   trained weights. The dataset's terms (research use, nothing commercial without
   GroupLens's permission, redistribution only under the same terms, acknowledgement)
   are stated beside the switch, and the project acknowledges Harper and Konstan (2015).
   No open, current, per-person dataset for films or television was found
   (2026-12-30; the design's §6.1 lists what was checked): 32M is the newest full
   MovieLens release, Letterboxd's terms forbid collecting its ratings, and TMDB's forbid
   machine-learning use and its lists measured a third of popularity.

4. **One model for each library, trained on that library's titles.** The universe is
   the library's titles, the titles in people's histories and a bounded set of
   well-liked titles the server lacks, at most 5,000; a title has a row in the crowd's
   tables when at least 20 public people liked it. It is retrained when the universe drifts by 2% or 25 titles, when the dataset
   or the parameters change, or weekly.

   **It is stored as the flat binary file of the owner's sketch.** One little-endian
   file holds the titles' ids and three tables of the same shape: for each title its
   200 strongest walk weights, its 100 strongest positive EASE weights and its 100
   nearest titles by content. A loader in Go checks the file, holds each table as two
   flat slices, scores with pooled buffers and swaps a new version in through an atomic
   pointer. Measured against the whole matrices: no loss at three and five titles, 3%
   on a long history.

5. **Training, scoring and merging are Go in this tree.** The only new dependency is
   gonum (BSD-3-Clause), for an in-place Cholesky inverse, linked by the agent and the
   `hack` tools alone. No Python, no sidecar, no process started, no new native
   library.

6. **The server piece takes Gorse's shape and none of its parts.** Named sources
   (`crowd`, `content`, `prior`, `declared`, `arrivals`, `popular`) run behind one
   join, each a fallback for the one before. The join is the relative score fusion of
   the owner's sketch, with the weights the measurement gave: each source is scaled
   over its first 200, and a title the crowd knows scores 0.9 crowd and 0.1 content.
   The sketch's 0.65 costs 8% at three titles. Lists are made ahead and served by one
   read and one filter. A list is stale by digest and revision, not by a clock alone. A model is
   swapped only when whole, and every training scores itself on held-out public people
   and is refused if it does not beat popularity.

7. **It runs on the parts clustarr has.** The manager decides what is due and routes
   it. The recommend agent trains, lists and asks. Models are objects in a new object
   store, `clustarr-recommend-models` (ADR-0029). Lists are records in a new KV bucket,
   `clustarr-recommend-lists`. The topology gains one consumer for training. There is
   no new binary, CRD, table or Postgres extension, and no invariant changes.

8. **The language model is given one packet and may only nudge it.** The packet
   (`recommend.packet/v1`) is the list's first 25 with their evidence and facts, the
   person's declared profile and their recent titles, and the limits of the task. The
   reply is a nudge for each title (up or down one or two steps, keep, or drop) and a
   reason. The engine applies the nudges, so no reply can move a title more than eight
   places or name one the packet lacks. There are no tools, no thinking and no second
   ask. Measured once: asked to reorder freely within a limit, the model broke the limit
   for half the titles.

9. **A title the public data cannot see is placed by its popularity, and new films
   are kept a place.** A title with no row in the model scores half of 0.85 of the
   provider's vote count and 0.15 of content, both scaled. That won back most of the
   reach the missing rows lost; the sketch's content branch won back a tenth of it.
   Nothing measured puts such a title in a top ten on merit, so each ten of a list's
   first twenty keeps its last place for the best film released after the dataset
   ends. A kind with no dataset (series, anime, music, books) scores 0.85 votes and
   0.15 content throughout, which measured 5 to 20% over the votes alone on films.

10. **Quality is measured before anything else is built.** `pkg/recommend/measure`
    holds the protocol above. It runs in every training and in `hack/recommend-eval`,
    always beside popularity, and each later phase is kept only if its numbers beat
    the one before.

11. **Content is a table in the model's file: made from the catalog's facts where
    there is a crowd model, and from an embedded text card where there is none.** The
    table holds each title's 100 nearest by a measure of two titles; a person's content
    value is its sum over their titles, which orders as the sketch's average taste
    vector does and needs no vector when a list is made. Two encoders give the measure.
    `facts` is the tree's own likeness of two titles and is used by a library whose kind
    has a dataset: beside the crowd the two cannot be told apart, and it costs nothing.
    `cards` (owner, 2026-12-31: "Add dense vectors to the plan") is the sketch's card
    embedded by nomic-embed-text and is used by a library whose kind has none, when an
    embeddings endpoint is set: under a vote count it measured 4 to 9% over the facts on
    films, which stand in for series because no public data has them. The vectors are
    one flat object for a library beside the model's file; the train task embeds the
    cards that changed and falls back to `facts` when the endpoint fails. pgvector is
    not used: nothing reads a vector at list time, an agent cannot reach Postgres, and
    the library is 2,255 titles where the sketch is sized for 100,000 and more. The
    design's §6.4 holds the table as it would be and what would call for it. Every
    other vector method the sketches and two later reviews put forward (anchors and
    clusters in place of one taste vector, a damped rating, a gate, dislikes taken off
    the query, a union by rank, a larger embedding model, a theme and a people vector,
    tone descriptors written by the language model) is measured and kept in the vector
    record with what turning it on takes; beside the crowd none is more than 0.007 from
    the crowd alone. A rail or a search asked for in words, and a person's films
    speaking for series, are uses of the same vectors that are not decided here.
12. **What a person may be shown is decided where it is now.** The evidence gate, the
    share's libraries and ratings, `avoids` and the ruled-out titles filter the engine's
    list exactly as they filter the window today. A person's birth year, sex, region
    and leaning stay context the model reads; they rule nothing out.

## Consequences

- **A list follows a play in seconds**, since scoring is a sparse sum. The model's turn
  becomes one short ask, and only when the top 25 changed: 30 s for a made-up packet of
  5,369 tokens on the model talos runs now, with its thinking off (one run).
- **More history makes the list better and costs nothing more.** The packet stays the
  same size. More people are more independent tasks. More titles are the real limit:
  the matrix is 8 n^2 bytes while it is inverted, 200 MB at the 5,000 cap.
- **The agent needs more room when the dataset is on:** 1Gi and two CPUs in place of
  256Mi and 500m, scratch space for a 239 MB archive, and a way out to the dataset's
  host. Training time at the agent's CPU limit is not measured.
- **Films only, and only up to October 2023.** 22% of the Movies library has no row,
  and the share grows with every new release until a fresher dataset replaces this one.
  Those titles are ordered by popularity with a little content, and so are series,
  anime, music and books until each has a dataset.
- **Content tells the crowd almost nothing about a title it already knows** (within
  0.004 at a tenth of the score). Its measured worth is where there is no crowd model,
  and there a dense card is 4 to 9% ahead of the facts.
- **A library with no dataset needs an embedding model served**, 140 MB on CPU and
  minutes for a first pass. The chart sets no endpoint, so a fresh install runs none
  and its content is the facts. The model host's `Model` (ADR-0035) has no embedding
  role as built, so this asks one of it. And the encoder is on for series with no
  number from series: films stood in.
- **No negative weight is kept**, so the engine can say which of a person's titles
  speak for a pick and no longer which speak against it.
- **The licence is a decision for each operator.** Its grant is worded for research
  use. A household's private use is common practice and is not what the text says; a
  commercial operator may not switch it on without permission.
- **The model can no longer find a title the engine missed.** That is the price of
  the limit, and the reason the list behind the packet is 200 deep, keeps places for
  new films and tells the model which titles the crowd does not know.
- **The exploring turn is replaced** for Top picks and the panels. Its code is deleted
  only on the owner's word, after phase 3 is proven on kind. The MCP server stays.
- **The join's three weights are measured on public people.** The franchise cap, the
  bonus for a declared like, what an unrated play counts as, and the provider's vote
  count as the household's prior are not.
- **Nothing about a person leaves the cluster.** Public data comes in; the one request
  out is for a public file.
- **TMDB's API terms forbid using its content "in connection with, including for
  training, a machine learning (ML) or artificial intelligence (AI) based Application".**
  The recommender has shown TMDB's facts to a language model since 2026-12-16 and the
  packet would too; the prior is TMDB's vote count, and the card encoder, now in the
  plan, puts its overviews through an embedding model. Whether that is inside the terms is the owner's to judge; Wikidata
  (CC0) is the other source of those facts.

## Alternatives considered

- **Deploy Gorse.** It would be a master, workers and servers of its own with a
  database and a cache beside clustarr's, holding a second copy of people's
  histories. Its collaborative model is a factorisation trained on the instance's own
  feedback, which is ten people here; it has no path for a public model folded in for
  local people. Its tracker shows stalls and unbounded caches at sizes it was built
  for. Its shape is what is worth having.
- **Metarank.** A JVM reranker with Redis that learns from the instance's own click
  stream. There is no stream of that size to learn from.
- **LightFM, implicit or another Python library.** A second runtime and a sidecar for
  work that is a matrix inverse; LightFM has had no release since 2023.
- **EASE alone.** The research's first choice and the owner's sketch. It is 12% behind
  the walk at three titles, which is where every person new to the server starts.
- **The hybrid with the sketch's weights** (EASE alone; 0.65 and 0.35; 0.75 content
  for a title with no row). 19% under the fusion at three titles, and with a fifth of
  the rows hidden 23% under what was chosen. Its structure is what was taken.
- **Join the sources by rank**, as this record first had it. Content at half weight
  cost 16% at three titles, and the rule for a title with no row halved the score.
- **RP3beta alone, or item-kNN alone.** 12% and 17% behind EASE on a long history.
- **One global model of every well-liked title.** Worse on the library's own titles
  than the library's model, and minutes and hundreds of megabytes where that takes
  seconds and tens.
- **SLIM, iALS, BPR or a neural model.** The cited comparisons put none of them clearly
  above tuned EASE and RP3beta on film data, and each costs an iterative trainer to
  write and tune in Go.
- **Embeddings in pgvector**, the owner's fourth sketch. The vectors are taken, for a
  library with no dataset; the table is not. At list time the content table answers what the vector
  query would; an agent cannot reach Postgres, so the manager would stand in the path
  of every list; and at 2,255 titles pgvector's own default, an exact scan, needs no
  index. pgvector 0.8.7 is in the store's image, and the design keeps the table ready
  for a second reader of the vectors or a catalog past about 50,000 titles.
- **The two reviews' ways of making vectors pay.** Anchors with max-pooling and
  clusters scored under one taste vector, by 22% on a long history; a damped rating is
  5% to vectors alone and 0.002 beside a vote count, and a gate nothing more; dislikes
  taken off the query made every row worse; a union by weighted rank is level at a
  tenth of the weight and 8% down at a half; vectors alone for a title with no row win
  back a fifth to a half of the reach a vote count does; a larger embedding model, a theme and people
  split and prose tone descriptors each scored at or under the plain card, and tone
  tags kept beside it add 1 to 9% to vectors alone and nothing under a vote count or
  beside the crowd. All are kept, with their numbers, in the vector record.
- **Keep the model as chooser with a larger window.** It is the thing that is slow and
  does not grow.
- **Train on the household's own plays.** Ten people cannot fill a co-occurrence matrix.
- **Lists as Postgres rows.** Only the manager writes the library store, and nothing
  queries across lists.
- **Train on Letterboxd, TMDB, Trakt or review sites to reach past 2023.** Letterboxd
  has the data and its terms forbid collecting it. TMDB, TheTVDB, IMDb and the review
  sites publish no per-person data, or forbid this use. TMDB's and Trakt's item lists
  are not training data; TMDB's measured a third of popularity on the library, and
  Trakt's and Wikipedia's clickstream are candidates only for titles the model cannot
  see, each to be measured first.
