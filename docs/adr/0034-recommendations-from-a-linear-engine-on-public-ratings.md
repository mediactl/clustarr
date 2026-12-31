# ADR-0034: A person's recommendations are made by a linear item-to-item engine in Go, trained on public ratings, and the language model only reorders a prepared packet

**Status:** Proposed, 2026-12-30, on the owner's request ("a system that produces highly
accurate and predictive media recommendations without AI - but in a higher quantity -
along with additional metadata that will be useful to the LLM for fine tuning the final
result"; then, approving the research's plan: "Write the design, as well as taking
inspiration from Gorse (for the server piece). Core engine on a linear item-to-item model
looks good - evaluate which is best for the stack - with the training, scoring, all
recommended portions written in go. Train it on public rating data"). Nothing is built.
The owner has not yet read the decisions below; §13 of the design lists the ones that are
theirs. Design record: `docs/superpowers/specs/2026-12-30-recommendation-engine-design.md`.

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

3. **It is trained on public rating data, which each instance fetches for itself.**
   The first dataset is MovieLens 32M, mapped to the catalog by TMDB id. It is off by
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
   well-liked titles the server lacks, each with at least 20 public likes, at most
   5,000. It is retrained when the universe drifts by 2% or 25 titles, when the dataset
   or the parameters change, or weekly. It is stored thin: 200 neighbours a title for
   the walk, the 100 largest weights a title for EASE.

5. **Training, scoring and merging are Go in this tree.** The only new dependency is
   gonum (BSD-3-Clause), for an in-place Cholesky inverse, linked by the agent and the
   `hack` tools alone. No Python, no sidecar, no process started, no new native
   library.

6. **The server piece takes Gorse's shape and none of its parts.** Named candidate
   sources run behind one merge by rank (`crowd.ease`, `crowd.walk`,
   `content.likeness`, `content.similar`, `declared`, `arrivals`, `popular`), each a
   fallback for the one before. Lists are made ahead and served by one read and one
   filter. A list is stale by digest and revision, not by a clock alone. A model is
   swapped only when whole, and every training scores itself on held-out public people
   and is refused if it does not beat popularity.

7. **It runs on the parts clustarr has.** The manager decides what is due and routes
   it. The recommend agent trains, lists and asks. Models are objects in a new object
   store, `clustarr-recommend-models` (ADR-0029). Lists are records in a new KV bucket,
   `clustarr-recommend-lists`. The topology gains one consumer for training. There is
   no new binary, CRD or table, and no invariant changes.

8. **The language model is given one packet and may only nudge it.** The packet
   (`recommend.packet/v1`) is the list's first 25 with their evidence and facts, the
   person's declared profile and their recent titles, and the limits of the task. The
   reply is a nudge for each title (up or down one or two steps, keep, or drop) and a
   reason. The engine applies the nudges, so no reply can move a title more than eight
   places or name one the packet lacks. There are no tools, no thinking and no second
   ask. Measured once: asked to reorder freely within a limit, the model broke the limit
   for half the titles.

9. **A title the public data cannot see is not buried.** A title with no row in the
   model, which is every film newer than the dataset and every series until a dataset
   is chosen, gives the crowd's weight to its content sources.

10. **Quality is measured before anything else is built.** `pkg/recommend/measure`
    holds the protocol above. It runs in every training and in `hack/recommend-eval`,
    always beside popularity, and each later phase is kept only if its numbers beat
    the one before.

11. **What a person may be shown is decided where it is now.** The evidence gate, the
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
  Series, anime, music and books run on the content sources until each has a dataset.
- **The licence is a decision for each operator.** Its grant is worded for research
  use. A household's private use is common practice and is not what the text says; a
  commercial operator may not switch it on without permission.
- **The model can no longer find a title the engine missed.** That is the price of
  the limit, and the reason the list behind the packet is 200 deep and has seven
  sources.
- **The exploring turn is replaced** for Top picks and the panels. Its code is deleted
  only on the owner's word, after phase 3 is proven on kind. The MCP server stays.
- **The weights of the merge, the franchise cap and what an unrated play counts as are
  not measured.** They are the harness's first experiments, and the defaults may move.
- **Nothing about a person leaves the cluster.** Public data comes in; the one request
  out is for a public file.
- **TMDB's API terms forbid using its content "in connection with, including for
  training, a machine learning (ML) or artificial intelligence (AI) based Application".**
  The recommender has shown TMDB's facts to a language model since 2026-12-16 and the
  packet would too. Whether that is inside the terms is the owner's to judge; Wikidata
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
- **EASE alone.** The research's first choice. It is 12% behind the walk at three
  titles, which is where every person new to the server starts.
- **RP3beta alone, or item-kNN alone.** 12% and 17% behind EASE on a long history.
- **One global model of every well-liked title.** Worse on the library's own titles
  than the library's model, and minutes and hundreds of megabytes where that takes
  seconds and tens.
- **SLIM, iALS, BPR or a neural model.** The cited comparisons put none of them clearly
  above tuned EASE and RP3beta on film data, and each costs an iterative trainer to
  write and tune in Go.
- **Embeddings in pgvector.** No source measured it for this; a few thousand titles are
  compared exactly in memory; and an agent writes no table.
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
