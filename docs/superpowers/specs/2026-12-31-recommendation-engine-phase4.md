# Recommendation engine, phase 4: what the engine gives beside a person's list

Design note, 2026-12-31. §1 and §2 are built; §3 was measured and is not. It is the note the engine's design
(`2026-12-30-recommendation-engine-design.md`, §10) asks for before phase
4, and it stands on that design's sections 5 to 7: the model's tables,
the join, the list and the read path are not changed here. Owner,
2026-12-31, to how phases 4 and 5 should go: "Note, then build phase 4".

Phases 1 to 3 make one thing from the model, a person's list of what the
library holds. The model knows three more things that nothing reads yet:
what a person would like that the library lacks, what stands beside any
one title, and where the crowd and the catalog's facts disagree. Each is
one part below. Two things asked for in review are placed and not built
(§5).

## 1. Leads: wants found by the crowd

**Today.** A want is a title the server lacks that a person would be glad
of (the 12-16 design §10; `pkg/recommend/wants`). The candidates are the
catalog's titles with no file and up to 40 titles the provider lists
beside a person's seeds (`wants.Leads`), each looked up at the metadata
gateway and scored by the taste's own score; the bar is the owner's (a
steadied score of 8, a list may go down to 7). The provider's lists are
the same for everyone, which is the weakness §1 of the engine's design
names.

**The model already has the answer for films.** The public data says
what people who liked a person's titles also liked, among 80,000 films
the library does not hold. Phase 1 has the parameter (`Leads`, the
best-liked titles the library lacks) and left it at 0, because in one
file with the library's titles the leads cost the library's own list .02
to .03 of recall and doubled the task's memory.

**So the leads get a file of their own.** At a training of a library
whose kind has a dataset:

1. The library's model is trained as today, on the library's titles
   alone. Phase 1's numbers and its refuse rule do not move.
2. A second solve is made over the library's titles and the `L` = 1,000
   best-liked titles the library lacks (by likes in the dataset, ties by
   id; a title the catalog already holds with no file is not a lead, it
   is a row waiting for its file). From it the task keeps, for each lead,
   its strongest neighbours among the library's titles only: the walk's
   and EASE's, as the model's tables are cut (§5.3 of the design). That
   is object `leads.<library>` in the models' store, in the model file's
   format with the same refusals (a third magic, "CRLL"; ids are the
   leads', neighbour indices point into the library model's ids, whose
   build it names and must match when loaded).
3. Memory: the second solve is the 235 MB the first draft measured, under
   the agent's 1 Gi. Time: about twice the first solve's, once a week or
   when the library changes.

The agent holds the leads beside the library's model and swaps both
together; a leads file whose build is not the model's is not used.

**Scoring a lead for a person.** The crowd value of a lead is the sum of
its neighbours' weights over the person's positives, weighted as the list
weights them (§5.1), the two tables fused by rank as §5.3 does. The leads
are ordered by it, a lead no positive speaks for is left out, and the
first `wants.MaxLeads` (40) not already in the catalog are looked up at
the gateway under the budget that stands (`LeadsBudget`). Half of the 40
places stay the provider lists' leads, as today, until the counters say
which half is asked for and played more (call): the provider's lists
reach series, anime and films newer than the dataset, and the crowd's do
not.

**The bar, and the quality gate.** The owner's bar stays the bar: a
steadied score, 0 to 10, at or over the list's `minScore`. For a lead the
crowd found, the score is made the way the taste's is, with the crowd in
the place of likeness:

    steadied = community + Gain * crowd * confidence

`community` is the provider's rating steadied by its votes
(`score.Community`), `Gain` the 2.0 the taste's score uses, `crowd` the
lead's scaled crowd value (the best lead 1, the 200th 0), and
`confidence` evidence / (evidence + 3) with evidence the count of the
person's positives that speak for it (§5.6). A want takes the larger of
this and the taste's own score. Three gates, all before the bar:

- **Quality**: `community` at least 6.0 (call). A title the crowd would
  hand a person is not fetched on likeness alone: what is asked for is
  downloaded, and a poor film costs more than a missing one.
  The film also has a rating of at least 100 votes: a film with none is
  steadied to 6.5, which is no praise.
- **Evidence**: at least two of the person's positives speak for it. One
  shared title is a coincidence.
- What stands today: playable under the person's share, not touched, not
  ruled out, none of their avoids.

**A cap, added in review (2026-12-31).** A want that is downloaded leaves the
leads and the next one moves up, so with no limit a library would walk down
its thousand leads while nobody watches anything. The places are taken from
the ranking before the catalog's titles are dropped, a lead whose scaled crowd
value is 0 is no want, and a person gets at most five new crowd wants in any
seven days (call). The lookups stay 40 a person: series keep the places they
have, and films share the rest, half to the crowd. Only a standing want of the
crowd's is outside the five: a film that stood for the lists and comes to stand
for the crowd is a new one. The count outlives the wants, so a person taken out
of the lists and put back within the week gets no second five.

The record (`wants.Record`) keeps its shape; a want gains `source`
(`crowd` or `lists`) so the two can be counted, and its `nearest` are the
`because` titles for a crowd want. `wants.Version` is raised, so every
person's record is written again.

**Measured before it ships** (`hack/recommend-eval public -experiment
leads`): hide a tenth of the library's titles that have a row, as if the
library lacked them; for each held-out person, order the hidden titles as
leads from the rest of their history and take the first 40; report the
share of the person's later likes among the hidden titles that the 40
hold, beside the 40 most-liked hidden titles (popularity). The leads are
used only if they beat popularity on every fold; if they do not, the
file is not written and wants stay as they are.

**Measured, 2026-12-31: used.** All 10,033 held-out people, the mean of three
disjoint tenths of the titles. The share of the later likes the first 40 hold,
the most-liked titles first and the leads second:

| history | the hidden titles alone (115) | among 1,000 real leads |
| --- | --- | --- |
| 3 titles | .941, .946 | .272, .301 |
| 5 titles | .937, .953 | .255, .320 |
| 10 titles | .926, .948 | .220, .317 |
| 80% | .894, .956 | .177, .321 |

The leads are ahead on every fold in both, at 5, 10, 20 and 40 and on
nDCG@10. The evidence gate of two costs at most .002 among the real leads. With
the hidden titles alone and a history of three it is behind (.907 against
.941), the gate leaving fewer than 40 of 115 candidates; the real task has
1,000 and is the one ruled on (call). A single tenth is behind in 3 of 60 cells
among the real leads, all with histories of 3 or 5. The second solve took
4.2 s on 12 cores and 8.7 s on one, 123 MiB over the ratings, and the file is
2.3 MiB; under the agent's own limits (1 GiB
hard, two cores) the whole training of a library of 1,478 films on the real
ratings, both solves and the leads, takes 36 s and never holds more than
190 MB, the test's own store counted; the leads part is 24 s of it.

**Not for series or anime**: no dataset, no leads file, wants as today.

## 2. Beside one title

**Today.** `serve.Similar` answers only for a title the person has
touched: the titles of their list whose largest `because` is that title.
The exploring turn's tools and the "Because you liked" panels read
likeness. The provider's `Similar[]` on a title's page in Plex is the
provider's list.

**From the model.** `serve.Near(model, view, library, id, limit)`: the
titles beside `id` in the library's model. Where the title has a crowd
row, its neighbours in the two tables fused by rank; where it has none,
its neighbours in the content table; in both cases through the view when
a person is named (playable, not watched, not avoided, on the server) and
for nobody in particular when none is. Each neighbour says which of the
two placed it. Nothing is trained or stored for this: it is two rows of
the file the agent already holds.

**Who reads it in phase 4**: the exploring turn's tool that shows the
model the titles near one (the 12-16 design §7; prompted collections
still use it), in a library that has a model, in place of likeness alone;
and a seed's panel when the list has fewer than its threshold of titles
for the seed (the fill phase 2 takes from "no other seed's first"
becomes the seed's own neighbours first).

**As built (2026-12-31).** `serve.Beside` is `Near` in a model that has a
crowd table and nothing in any other, so Series and Anime are searched and
their panels filled by likeness, as before. The tool is `search_library`, whose
`like` puts the model's neighbours first and `unlike` last; `similar_titles`
asks the provider and is unchanged. A seed's panel takes at most twelve
neighbours, which the person's list need not hold, less what the model's
standing answer dropped. The two crowd tables are weighted as a history of one
title is (EASE one eleventh).

**Who does not, yet.** A request on the bus for the ui or the Plex
provider is not built: the ui makes three requests and no more (an
invariant with a guard), its pages are another session's work this week,
and what Plex shows as "Related" on a title's page is the owner's to
change. It is one handler over `serve.Near` when asked for (§5).

## 3. Something different

**Today** (`rows/far.go`, the 12-16 design §5.8): for each pool or lone
seed, a band of titles that share a little with it and are unlike it on
the surface, formed with no model; then the model names the pool's ethos
and chooses.

**From the engine**, where the person's list was made with a crowd
model and orders the collection: the row is the titles the crowd puts
forward and the facts would not. A candidate is an entry of the person's
list (the 200) whose crowd value is at least 0.3 scaled and whose surface
likeness to every one of the person's seeds is at most `FarMaxSurface`
(the 0.25 that stands); ordered by crowd value, two of a franchise at
most, none that stands on another row, `FarSize` (12) titles. Its reason
is written by template from `because` ("liked by people who liked A and
B; unlike what you usually watch"); no model is asked. Fewer than six
such titles, a library with no crowd model, or a collection with a
prompt: today's band and today's ask, unchanged.

**Measured** with the measures the harness gained on 2026-12-31
(`-experiment measures`): the row's nDCG@10 against the list's head and
against the most-voted titles the person has not seen, and its distance
inside the first ten. It ships if it is further apart than the head and
ahead of the most-voted on nDCG@10; the numbers go in the design's §9.

**Measured, 2026-12-31: not built.** 2,500 held-out people, nDCG@10, and the
distance inside the first ten:

| history | the row | the list's head | most-voted, unseen | distance: row, head |
| --- | --- | --- | --- | --- |
| 3 titles | .042 | .205 | .197 | .926, .849 |
| 5 titles | .054 | .213 | .176 | .921, .850 |
| 10 titles | .066 | .204 | .147 | .916, .855 |
| 80% | .049 | .160 | .089 | .919, .871 |

It is further apart than the head and far behind the most-voted at every
length and in both halves of the people, so today's band and today's ask
stay, and no threshold was tuned to pass. The rule may be hard on a row that
is unlike by design: against the most-voted titles that stand on no other row
it is ahead from five titles up (.054 against .049, .066 against .050) and
behind at three. Likeness here is genres and era alone, the public data
holding no more. `hack/recommend-eval public -experiment different`.

## 4. What phase 4 changes for a person

- Wants for films are found from what the household's own histories
  resemble in public taste, not only from lists that are the same for
  everyone. More is asked for, so the quality gate and the evidence gate
  come with it, and the counters split by `source`.
- Something different is unchanged: §3's row did not pass its measure.
- Nothing a person sees moves in Series or Anime.

## 5. Placed, not built

| Asked for | Where it goes | Why not now |
| --- | --- | --- |
| A list for several people watching together | Phase 5, one decision | The arithmetic is small (over the people's lists: half the mean of a title's scaled scores and half its least, a title any of them watched or avoids left out). What is missing is the surface: which people, on which collection, is a field of the collection kind, and that is the owner's to add |
| "Related" on a title's page, in the ui or in Plex | Phase 5, one decision | §2: one handler over `serve.Near`, and a fourth request for the ui or a change to what the gateway hands Plex |
| A dataset for another kind; a rail asked for in words; a search by description; films speaking for series | Phase 5 as the design has it | Unchanged |

## 6. Build order and proof

Two builds, each after the phase whose files it shares: §1 after phase
2b and the list refinements (the train task and the measuring tool); §2
and §3 after phase 3 (the harness and the rows). Unit and package tests
with each; the cluster run is the one at the end of the whole build
(owner, 2026-12-31). Metrics: `clustarr_recommend_leads` (a gauge of the
last leads file's titles, by `kind`) and the `source` label on whatever
counts wants today; no label is a title, a library or a person.

## 7. Calls the owner may want to overturn

1. Half the lead places to the crowd and half to the provider's lists.
2. The quality gate at 6.0 and the evidence gate at two titles.
3. 1,000 leads a library, and at most five new crowd wants a person a week.
4. Something different left as it is, on the measure of §3.
5. No "Related" strip and no watch-together list in this phase.
