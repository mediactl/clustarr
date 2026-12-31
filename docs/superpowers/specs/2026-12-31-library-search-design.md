# Library search: misspelled titles, and films described in words

Design, 2026-12-31. The first two layers (§3, §4) are built and on talos, the
second switched off there and proven on kind; the third is not built. Owner, on whether the recommendation engine
will support "fuzzy natural language searches for library items": it does
not as designed, and the owner said yes to a short design for it. "(call)"
marks a judgement of mine. §8 is what the owner decides.

It adds to the search box the library already has (`GET /library/find`).
It is not part of ADR-0034's engine and changes no recommendation; it
borrows the engine's catalog, agent and embedding model.

## 1. What is typed, and what answers it

| Typed | Answered by | Today |
| --- | --- | --- |
| `intersteler`, `breaking bda`, `startrek` | letters: a tolerant title match | nothing found |
| `man with no short term memory hunts his wife's killer` | words and meaning together | nothing found |
| `tom hanks` | words, over the cast line | nothing found |
| `90s comedy under two hours` | filters read by plain rules | nothing found |
| `space movies without aliens`, `like Heat but newer` | filters written by the language model, when asked | nothing found |

Today's search (`pkg/data/cards/find.go`) takes a provider id, or a run of
letters that is in the title exactly.

## 2. What was measured

On 2026-12-31, on the 2,295 titles then on the server (1,474 films, 394
series, 427 anime), read from the recommend agent's catalog and kept on the
workstation. The embedding model is the one the engine uses,
nomic-embed-text v1.5 at 8 bits.

**Descriptions.** 41 sentences, each with one film or series in mind,
written before any card was read. "Words" is BM25, the usual ranking by
shared words, over the engine's card (title, genres, people, themes,
tagline, overview). "Both" joins the two orders by reciprocal rank.

| Search | Right title first | In the first 5 | In the first 10 |
| --- | --- | --- | --- |
| Words | 59% | 71% | 80% |
| Vectors of the engine's card | 37% | 61% | 71% |
| Both, with that card | 56% | 88% | 95% |
| Vectors of themes, tagline and overview only | 76% | 83% | 95% |
| **Both, with that shorter text** | **71%** | **95%** | **95%** |

- **Neither half is enough.** Vectors alone put "humans live behind walls
  to hide from giants" at Human Planet; words alone lose "man ages
  backwards".
- **The engine's own vectors are the wrong ones for this.** Its card opens
  with the title, and a query then finds titles that sound like it: "guy
  falls in love with his computer's voice" gave The Ice Guy and His Cool
  Female Colleague. Search needs a vector of its own.
- **Vectors do not read facts or refusals.** "tom hanks" gave Cloud Atlas
  and then Tom Jones; "90s movies with robin williams under two hours"
  gave Eyes Wide Shut; "space movies without aliens" gave Close Encounters.
- **Moods are weak.** "something cosy and gentle to watch with my mum" gave
  The Beales of Grey Gardens. The overviews tell plots, not tone.
- **A score cannot say "nothing here".** The best match scored 0.59 to 0.77
  for the 41, and 0.49 to 0.63 for six queries about tax returns, recipes
  and flights.

**Misspellings.** 400 titles with one or two random letter mistakes, the
right one among the first eight:

| Rule | One mistake | Two mistakes |
| --- | --- | --- |
| Each word within an allowance (1 letter from 3 letters long, 2 from 6) | 89% | 70% |
| **That, then shared letter triples of the title without spaces** | **100%** | **96%** |

Today's rule found none of 200 such titles.

**Time.** A query's vector takes 36 ms on four CPU threads of the
workstation, 50 ms at worst. Comparing it with every title takes 2 ms.

**How far to trust it.** One person wrote the queries, and the shorter text
was picked on the same 41 it is scored on, so expect real use to do
somewhat worse. The words-and-vectors gain is large enough to stand; the
difference between one layout and the next is a few queries. The nodes'
CPUs were not timed.

## 3. The first layer: misspelled titles

**Built 2026-12-31** (`pkg/data/cards/close.go`). In `cards.Find`, in
memory, with no model and no new service. When no title holds the text as it
was typed, the titles close to it are answered, nearest first:

1. every word of the query is within its allowance of a word of the title,
   the last word also as the start of one. A number has no allowance;
2. the letter triples of the query and the title, both without spaces and
   a leading article, overlap by 0.3 or more.

The first draft let close titles follow the exact ones while there was room.
It was not built so: "heat" would list every film one letter away. A query of
under three letters gets the present rules alone. It covers every tab, music,
books and comics included, and the member search of a collection's editor.

The dropdown offered Add New only when nothing matched, and a close title
would have taken that away from a title the library lacks. So close titles
stand under a line saying that nothing matches, and above the same links
(`cards.Holds`).

## 4. The second layer: a title described in words

**Where it runs.** In the recommend agent, which already reads the catalog
and has the embedding endpoint. The manager takes no heavy work, and the ui
holds no state.

```
ui  -- FindLibrary -->  data service (manager)
                          titles: cards.Find, at once
    -- DescribeLibrary --> data service -- bus request --> recommend agent
                          ids become library items          words + vectors
```

The ui asks twice so that titles never wait. The data service turns the
agent's ids into items under the same rules as a title search, so a
description finds nothing a title search could not.

**What the agent keeps.** One object for each library, `search.<library>`,
in the store its `vectors.<library>` lies in: a vector for each title, of
the text of its themes, tagline and overview (`content/card` gains that
second layout, with its own version). A title is embedded again only when
that text changes. The word index is built in memory from the catalog and
not stored. For 2,295 titles the vectors are about 7 MB.

**The answer.** The two orders joined by reciprocal rank, at most ten.
Since a score cannot say "nothing here", they are shown as a group of their
own, "Matches your description", under the titles and never mixed in.

**When it is asked** (call): at three words or more, or when no title
matched, once typing has paused for 300 ms. Never on each letter.

**When it cannot answer.** With no embedding model reachable the agent
answers with words alone, which is still 71% in the first five. With no
agent, or none within a second, the group is left out and titles stand.

**The embedding model stays awake.** It is 140 MB, on CPU. A wake would
cost more than the search.

**What it does not cover.** Music, books, audiobooks and comics are not in
the recommend catalog. They get the first layer only.

**Privacy.** The query goes from the browser to clustarr's own model and
nowhere else. It is not logged, kept, or used as a signal of taste.

**pgvector is still not wanted.** The vector record (§14) kept it for a
reader outside the agent. Here the agent does the reading, and 2 ms for
the whole library leaves an index nothing to save. Past about 50,000
titles, look again.

**As built, 2026-12-31** (`pkg/recommend/search`, `app/recommend/search`,
`LibraryService.DescribeLibrary`, `GET /library/described`). What differs:

- **The switch is `agents.recommend.content.search`**: `off` (the default),
  `words`, or `vectors`. The first draft had the layer on wherever there was
  an embedding endpoint; the owner was promised a way to turn it off, and
  TMDB's terms make it each operator's own choice.
- **One object a kind, not a library**: `search.movie` and `search.series`. A
  search crosses libraries, and a title in two is embedded once.
- **Asked only when no title holds the text**, whatever its length. At three
  words or more a found title would have been followed by guesses.
- **A search under three words gets no vector.** "tom hanks" and "heist" are
  found by words, and a vector always answers something, so "asdf qwer" would.
- **The agent waits 0.7 s for the query's vector** and answers by words when
  there is none, inside the data service's one second.
- It is registered beside the recommend domain, not inside its `Register`.

Scored on the same 41 sentences through this code and the real catalog: 26
first, 39 in the first five (95%); by words alone 24 and 29 (71%). A search
took 7 ms with the model on a GPU. The first pass over 2,295 titles took 13 s
there; on CPU it is minutes.

## 5. The third layer: filters

**By plain rules, on every query.** A year or decade, a kind ("movies",
"anime"), a genre, a running time ("under two hours") and a person's whole
name are read from the text, shown as chips that can be removed, and
applied before §4 ranks what is left. A genre narrows only where it is
unmistakable (call): "western" is a genre, "western front" is not.

**By the language model, only when asked.** An "Ask" button hands the
sentence to the model the recommender uses, which answers with the same
filters, plus what to leave out and which title to be like. It never names
films, so it cannot invent one. It wakes the model if it is asleep, about
23 s on talos, so the page says so, and typing never triggers it. It takes
the hold every other caller takes (`pkg/inference/ask`).

Neither part is measured.

## 6. What it touches

| Layer | Changes |
| --- | --- |
| 1 | `pkg/data/cards/find.go` |
| 2 | a second layout in `pkg/recommend/content/card`; `app/recommend/search`; one request subject in `pkg/events`; one data service method; the group in `ui/views/library_find.templ` |
| 3 | `pkg/recommend/search/filter`; the chips and the Ask button |

No resource or field is added, and one chart value. The data service makes a
request of an agent over the bus, its first (`docs/claude/invariants.md`).

## 7. Proof

- The 41 sentences stay outside the tree with the catalog they are scored on:
  a fixture would put TMDB's overviews in the repository. The unit tests use
  invented titles and a stand-in for the model (built).
- Every single letter dropped or swapped in a shelf of titles, through
  `cards.Find`; at least 99% listed (built). On the library's own titles the
  Go code listed 399 of 400 with one mistake and 383 of 400 with two, in 13 to
  16 ms a search.
- On kind: a described title is found; with the embedding model stopped it
  is found by words; with the agent stopped the title search still answers.
  Passed 2026-12-31 (`TestTheLibrarySearchFindsAFilmByItsDescription`).
- On talos: the time of a query on the node that serves the model.

## 8. Order, and what the owner decides

Layer 1 stands alone: it is live once the manager and the ui are rolled. Layer 2 follows
the recommendation engine's phase 2b onto talos, since it uses that
embedding model. Layer 3 comes last, its rules before its button.

1. **TMDB's terms. Decided** (owner, 2026-12-31, asked whether they are
   comfortable with film descriptions going through our own embedding model,
   the drawbacks laid out: "Yes"). Layer 2 puts the overviews of films through an
   embedding model as well. The engine does so for series and anime only.
   It is the same open question as the engine design's §13, item 7, over
   more titles. Layers 1 and 3's rules do not touch it.
2. **Whether to build layer 3's Ask button at all**, once the plain rules
   have been used for a while.
