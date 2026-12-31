# Recommendation engine: the vector path

Record, 2026-12-31. Not built. The companion of ADR-0034 and of
`2026-12-30-recommendation-engine-design.md` ("the design" below). Owner,
2026-12-30, on the design leaving dense embeddings and pgvector switched
off: "Capture all of these methods in the ADR docs for later - it's very
possible we will use pgvector and dense embeddings", then two reviews to
evaluate before that call is made: a second model's proposal for making
vectors a net gain, and a third model's analysis of that proposal.

This file holds every method that was put forward, by whom, what it would
take on clustarr, what it measured on the library, and where it stands.
Nothing here is decided against for good: each method keeps what would
turn it on.

Where a number is given it was measured, by the protocol of the design's
§2: MovieLens 32M, a like is a rating of 4 or more, about 10,000 held-out
people folded in by time, every film of the Movies library that has a
crowd row ranked for them (1,149 titles). A cell is nDCG@10 of the next
ten titles they liked, then recall@100 of everything they liked later, at
3, 5 and 10 titles of history and at 80% of a long history. The program
is the throwaway one outside the tree.

**Where it comes out.** For films, where the crowd model is, no method
here moves a list by more than 0.007 and most cost something: the
design's call to build that engine with no vector stands. A dense card
earns a place in two ways the numbers show or cannot deny. As the content
share under a vote count, which is every kind with no dataset, it is 4 to
9% over the catalog's facts on the film stand-in. And it is the only way
to rank by a description. pgvector is a question of who reads the vectors
and how many there are, not of any method's score. §14 has the order to
turn things on in.

**Ruled** (owner, 2026-12-31, on reading this): "Add dense vectors to the
plan". §14's first item is taken: the card, embedded, is the content
encoder of a library whose kind has no dataset (the design's §6.3, its
phase 2b). The rest of §14 is not decided.

## 1. Who proposed what

| Name here | What it is |
| --- | --- |
| Sketch A | The owner's first paste: EASE's strongest weights in a flat binary file, a pure-Go loader. Taken: the design's §6.2 |
| Sketch B | The second: EASE joined to pgvector by relative score fusion, with a branch for a title EASE has no row for |
| Sketch C | The third: a text card for an embedding model |
| Sketch D | The fourth: a pgvector table of half-precision vectors under HNSW indexes |
| Review G | A second model's five points for making pgvector a net gain |
| Review O | A third model's analysis of review G, with a build order and a test plan of its own |

## 2. Every method at a glance

"Beside the crowd" is the method joined to the design's crowd model.
"Alone" is the method with no crowd model, which is every kind but films
today. Popularity alone scores .236 / .208 / .165 / .116 and the crowd
alone .275 / .268 / .235 / .200.

| Method | From | Measured | Standing |
| --- | --- | --- | --- |
| A flat file of each title's strongest positive weights | Sketch A | The crowd unchanged at three and five titles, 1% down at ten, 3% on a long history | Taken (the design's §6.2) |
| Relative score fusion with a branch for a title with no row | Sketch B | The right structure. At the sketch's weights and on EASE alone, 19% under the crowd at three titles | Taken, at the measured weights (the design's §5.4) |
| One taste vector: the average of what a person liked | Sketch B | Alone, a third of popularity at three titles. Beside the crowd, within 0.004 of it | Taken, as the content table's sum (§8) |
| The text card | Sketch C | Beside the crowd, the same as the catalog's facts. Under a vote count with no crowd, 4 to 9% over them | Taken for a library whose kind has no dataset (owner, 2026-12-31; the design's §6.3) |
| A theme vector and a people vector | Sketch C | 6 to 18% under the one card. The people card alone ranks its first ten as well as the whole card; the theme card hardly adds to a vote count | Not taken (§4) |
| A larger embedding model (bge-m3) | Sketches C and D | The same as nomic-embed-text alone; 2% behind it under a vote count; four times the file and the time | Not taken. nomic-embed-text if any (§5) |
| pgvector: `halfvec`, HNSW, iterative scans | Sketch D | Not timed. Nothing measured needs it at 2,255 titles | Recorded whole (§7.2) |
| A damped rating times the similarity | Review G 1, review O 2 | 5% to vectors alone; 0.002 beside a vote count | Not taken: the design's prior does this work |
| A gate on votes and rating | Review G 1 | Nothing more; 39 titles fail it | Not taken, as review O argues |
| Anchors: the best match among the last 3 to 5 liked | Sketch B's tip, review G 2, review O 3 | Worse than the taste vector, by 22% on a long history | Not taken (§8) |
| A bonus for a second matching anchor | Reviews G 2 and O 3 | 0.001 to 0.003 | Not taken |
| Clusters of the history | Sketch B's tip, review G 2 | At or under the taste vector | Not taken |
| Dislikes taken off the query (Rocchio) | Review G 5, review O 6 | 1 to 5% worse at 0.25, up to 16% at 0.5 | Not taken |
| The crowd 75 to 85% on a title it knows | Review G 3 | Flat from 0.8 to 1 | Agrees with the design's 0.9 |
| Vectors alone for new films and for series | Review G 3, review O 4 | For a new film, a fifth of the reach a vote count wins back at three titles and half on a long history. With no crowd, half the vote count's score at three titles | Not taken: the vote count leads and content is its 15% (§10) |
| A union of candidates by weighted rank | Review O 4 | The same at a tenth of the weight; 2% down for 4% more titles reached at a quarter; 8% down at a half | Not taken (§10) |
| Tone descriptors written by the language model, ahead of the card | Review G 4 | 1 to 6% under the plain card alone; level beside a crowd or a vote count | Not taken for ranking (§6) |
| A prose tone vector beside the card's | Review O 5 | Nothing at a quarter of the weight; 5 to 19% down at a half | Not taken (§6) |
| Tone tags under fixed keys, in place of prose | Review O 5 | Beside the card at a quarter of the weight, 1 to 9% over the card alone; as tokens beside the facts, 1 to 6%. Level under a vote count and beside the crowd | Not taken. The form to use if tone is built (§6) |
| From a film to a series | Reviews G 3 and O 4 | Cannot be measured on public data | Recorded (§11). The tree's likeness measure can do it with no vector |
| A rail asked for in words; a search by description | Reviews G 3 and O 4 | Not a ranking gain, and not measurable here | Recorded (§11): the case for dense vectors that the numbers cannot make |

## 3. The vectors that were made

| Name | Text embedded | Model | Size | Cost |
| --- | --- | --- | --- | --- |
| Facts | None: TF-IDF over the catalog's keywords, genres, directors, leading cast and franchise, a median of 20 tokens a title | none | sparse | nothing |
| Card | Sketch C's card, 158 tokens on average | nomic-embed-text v1.5, 8-bit | 768 | 433 s for 1,472 cards on six CPU threads |
| Theme | The card's genres, keywords, tagline and overview, 109 tokens | the same | 768 | 276 s on four |
| People | The card's makers, cast, countries and language, 41 tokens | the same | 768 | 110 s on four |
| Card, second model | The same card, 175 tokens on average by its tokenizer | bge-m3, 8-bit | 1,024 | 1,751 s for 1,472 cards on four CPU threads |
| Tone | The descriptor of §6, 107 tokens | nomic-embed-text v1.5, 8-bit | 768 | 47 minutes of the language model, then 246 s on four CPU threads, for 1,155 films |
| Tone and card | The descriptor ahead of the card, 264 tokens | the same | 768 | the same, then 893 s |
| Tone tags | The tags of §6 as five lines, 61 tokens | the same | 768 | 55 minutes of the language model, then minutes on CPU |
| Tone tags and card | The tags ahead of the card, 218 tokens | the same | 768 | the same |

Every dense vector has the collection's mean taken out before any cosine.
Without that the card scored .057 on long histories where with it it
scores .081: each card carries its template's words, so each vector shares
a large common part.

## 4. The card (sketch C)

A compact text in natural language, 120 to 250 tokens, the most telling
fields first, since an embedding model is trained on prose and reads raw
JSON or run-together tokens badly.

    Title: <title> (<year>)
    Type: <Movie | TV Series> (<genres>)
    Origin: <two countries>, <language> | <Studio | Network>: <name>
    <Director | Creators>: <two> | Cast: <five, in billing order>
    Collection: <franchise>                      (films, where there is one)
    Themes: <twelve keywords>
    Tagline: <tagline>
    Overview: <the overview, cut at 600 characters>

| Field | Rule | Why (the sketch's) |
| --- | --- | --- |
| Title and year | Kept | Anchors the era |
| Genres | All | The strongest coarse signal |
| Keywords | The first twelve, less `duringcreditsstinger`, `aftercreditsstinger`, `3d`, `imax` (the sketch), and `based on novel or book`, `woman director` (added here) | Tropes a genre misses; the noise would cluster titles on nothing |
| Director or creator | Two | The style of the maker; for a series, its creators and not an episode's director |
| Cast | Five | Taste for a star, without making the vector an index of shared actors |
| Country and language | Kept | Separates Korean drama, anime, British mystery |
| Tagline and overview | Kept, the overview cut at 600 characters | Tone and premise |
| Rating, votes, popularity, budget, runtime | Left out | An embedding model compares numbers badly. They are columns to filter and rank on |

**The formatter** is pure Go and takes the prefix as an argument, so the
model can change: `FormatForEmbedding(m MediaMetadata, prefix string)
string`, with `"search_document: "` for nomic-embed-text and `""` for
bge-m3. On clustarr it is `pkg/recommend/content/card`, written from the
catalog's `recommend.Title`. The catalog holds no studio or network today,
so the measured cards had none.

**Three amendments from the measurement.** Take the mean vector out (§3).
Give every card the one document prefix its model asks for, since a title
is only compared with a title; nomic's `search_query: ` is for a typed
query (§11). Keep the card's field names few: they are the common part.

**The split into two vectors** (the sketch's optional trick): a theme
vector from genres, keywords, tagline and overview and a people vector
from makers, cast and studio, joined at query time as 0.75 and 0.25.
Measured, the people card being makers, cast, countries and language (41
tokens) and the theme card the rest (109):

| Vectors | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| *One taste vector, alone* | | | | |
| The whole card | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| Theme | .064 / .216 | .066 / .233 | .053 / .241 | .048 / .289 |
| People | .089 / .214 | .093 / .237 | .081 / .266 | .071 / .322 |
| 0.75 theme + 0.25 people | .081 / .246 | .085 / .269 | .073 / .287 | .068 / .349 |
| *0.85 votes + 0.15 taste vector* | | | | |
| The whole card | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| Theme | .181 / .529 | .161 / .516 | .122 / .481 | .097 / .499 |
| People | .196 / .534 | .180 / .522 | .137 / .490 | .106 / .512 |
| 0.75 theme + 0.25 people | .189 / .534 | .169 / .521 | .130 / .487 | .103 / .508 |
| The votes alone, for scale | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |

The split loses 6 to 18% to the whole card. The people card alone ranks
its first ten as well as the whole card at three and five titles, and
reaches less; the theme card alone is a quarter to two fifths under it
and hardly adds to a vote count. Who made a film
and who is in it says more about who will like it than what it is about,
and a model reads the two better together than apart. Beside the crowd
all four are the same (.272 to .274 at three titles). Not taken.

## 5. Embedding models

| Model | Dimensions | Prefix | Licence | Notes |
| --- | --- | --- | --- | --- |
| nomic-embed-text v1.5 | 768, and it may be cut to 512 or 256 | `search_document: ` on a title, `search_query: ` on a query | Apache-2.0 | 140 MB at 8 bits. The one measured throughout |
| bge-m3 | 1,024 | none | MIT | 606 MB at 8 bits. Many languages. Measured on the card, below |
| text-embedding-3-small | 1,536 | none | a hosted service | Named by sketch D. Not considered: it sends the catalog out of the cluster |

**The two measured**, on the same cards:

| Score | Model | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- | --- |
| One taste vector, alone | nomic-embed-text | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| | bge-m3 | .087 / .281 | .093 / .308 | .088 / .330 | .079 / .393 |
| 0.85 votes + 0.15 taste vector | nomic-embed-text | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| | bge-m3 | .197 / .536 | .179 / .523 | .146 / .492 | .116 / .514 |
| 0.9 crowd + taste vector | nomic-embed-text | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 |
| | bge-m3 | .274 / .689 | .268 / .704 | .238 / .700 | .203 / .787 |

The larger model buys nothing on this catalog: a card is 1.19 s on four
CPU threads against 0.29 s on six, the file four times the size, the
vector a third wider, and the score the same or a little under. Its case
is a catalog described in many languages, which this one is not. The
model is not what limits the vector side.

On clustarr the model would be a `Model` on the model host
(`2026-12-30-model-host-design.md`), on CPU, asleep unless cards wait. A
library's first pass is minutes; a new title is one request.

## 6. Tone descriptors (review G, point 4; review O, section 5)

**The claim.** An overview says what happens, not how it feels: two
stories of a detective in a small town can be bleak or playful. So have a
language model write a two-sentence descriptor of tone, pacing,
atmosphere, humour and tropes for each title, and put it ahead of the card
before embedding. Review G says this "typically improves vector
recommendation relevance more than switching embedding models". Review O
calls it promising and unproven, and adds two refinements: structured
descriptors in place of prose (lists under `tone`, `pacing`,
`atmosphere`, `humor`, `narrative_tropes`), and a separate tone vector
beside the plot vector, weighted by the question asked
(S = w_p * S_plot + w_t * S_tone).

**What was run.** The cluster's own model (the 35B one the recommender
uses, thinking off) wrote a descriptor for each ranked film from this
prompt:

    system: You write short descriptors of films for a recommendation index.
    user:   <title> (<year>)
            Genres: <genres>
            Overview: <overview, to 700 characters>

            In two sentences, describe how this film feels to watch: its
            tone, pacing, atmosphere, style of humour, and the narrative
            tropes it uses. Do not retell the plot. Do not name the film,
            its characters or its makers.

A descriptor is two long sentences, 72 words at the median: 165 tokens
in and 98 out, 2.6 s a title with two asks at a time, 47 minutes for the
1,155 ranked films. nomic-embed-text embedded it three ways:

- *Ahead of the card*, as review G has it: `Feel: <descriptor>` and then
  the card, one vector.
- *Alone*: the descriptor, one vector.
- *Beside the card*, as review O has it: the card's vector and the
  descriptor's, their cosines weighted.

| Vectors | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| *One taste vector, alone* | | | | |
| The card | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| The descriptor ahead of the card | .085 / .273 | .092 / .300 | .084 / .324 | .078 / .387 |
| The descriptor alone | .028 / .158 | .032 / .174 | .030 / .190 | .033 / .228 |
| 0.75 card + 0.25 descriptor | .086 / .273 | .093 / .303 | .087 / .332 | .081 / .397 |
| 0.5 card + 0.5 descriptor | .077 / .241 | .082 / .273 | .072 / .301 | .070 / .364 |
| *0.85 votes + 0.15 taste vector* | | | | |
| The card | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| The descriptor ahead of the card | .200 / .537 | .182 / .524 | .146 / .493 | .116 / .513 |
| The descriptor alone | .164 / .527 | .147 / .514 | .114 / .480 | .090 / .494 |
| 0.75 card + 0.25 descriptor | .199 / .536 | .182 / .524 | .150 / .493 | .119 / .516 |
| 0.5 card + 0.5 descriptor | .191 / .533 | .173 / .521 | .141 / .490 | .112 / .510 |
| The votes alone, for scale | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |
| *0.9 crowd + taste vector* | | | | |
| The card | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 |
| The descriptor ahead of the card | .274 / .690 | .269 / .704 | .239 / .700 | .203 / .787 |
| The descriptor alone | .273 / .690 | .267 / .704 | .237 / .701 | .201 / .786 |
| 0.75 card + 0.25 descriptor | .274 / .689 | .268 / .704 | .240 / .700 | .204 / .788 |

**Tags under fixed keys** (review O's refinement). The same model, asked
for one JSON object under the five keys, each a list of one to three tags
of one to three words: 207 tokens in and 102 out, 2.9 s a title, 55
minutes. A title has 14 tags at the median. Across the 1,155 films there
are 4,701 distinct tags and 3,478 of them are used once: fixed keys do
not make a fixed vocabulary. The tags were used two ways: embedded as
five short lines (61 tokens), as the prose was; and as tokens beside the
catalog's facts, which needs no embedding model.

| Content | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| *One taste vector, alone* | | | | |
| The card | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| The tags ahead of the card | .085 / .271 | .094 / .299 | .087 / .322 | .079 / .385 |
| The tags alone | .052 / .192 | .052 / .211 | .049 / .226 | .041 / .263 |
| 0.75 card + 0.25 tags | .094 / .282 | .099 / .313 | .091 / .334 | .082 / .399 |
| 0.5 card + 0.5 tags | .090 / .257 | .093 / .285 | .083 / .304 | .072 / .364 |
| The facts, as tokens | .080 / .242 | .090 / .271 | .084 / .295 | .080 / .358 |
| The facts and the tags, as tokens | .084 / .247 | .094 / .274 | .089 / .296 | .081 / .354 |
| The tags alone, as tokens | .034 / .183 | .036 / .194 | .037 / .205 | .035 / .232 |
| *0.85 votes + 0.15 taste vector* | | | | |
| The card | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| The tags ahead of the card | .201 / .536 | .182 / .524 | .147 / .492 | .116 / .514 |
| The tags alone | .176 / .527 | .154 / .515 | .122 / .485 | .093 / .503 |
| 0.75 card + 0.25 tags | .201 / .536 | .184 / .525 | .150 / .495 | .118 / .518 |
| 0.5 card + 0.5 tags | .199 / .534 | .178 / .523 | .144 / .493 | .112 / .516 |
| The facts, as tokens | .194 / .529 | .174 / .516 | .136 / .483 | .109 / .499 |
| The facts and the tags, as tokens | .194 / .532 | .174 / .520 | .135 / .488 | .108 / .505 |
| The tags alone, as tokens | .169 / .533 | .146 / .521 | .111 / .489 | .086 / .502 |
| The votes alone, for scale | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |
| *0.9 crowd + taste vector* | | | | |
| The card | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 |
| 0.75 card + 0.25 tags | .274 / .689 | .268 / .704 | .240 / .700 | .203 / .788 |
| The facts and the tags, as tokens | .275 / .690 | .269 / .704 | .239 / .700 | .204 / .787 |

**What it says.**

- **Review O is right about the form.** Tags under fixed keys score more
  than prose at every length, nearly twice at three titles (.052 against
  .028). Beside the card at a quarter of the weight they add 9% at three
  titles and 1% on a long history to vectors alone, where prose added
  nothing. As tokens beside the catalog's facts they add 1 to 6%, with
  no embedding model at all.
- **None of it reaches where the engine uses content.** Under a vote
  count every form is level with the plain card or the plain facts, and
  beside the crowd they cannot be told apart.
- **Review G's form does nothing.** Ahead of the card, in one vector,
  prose and tags both leave the score where it was or a little under.
  Its claim that tone is worth more than a better embedding model holds
  only in that neither moved the score (§5).
- **A descriptor is not a taste signal by itself.** Alone under a vote
  count, either kind is worse than the vote count with nothing added.

Two reasons it may be the test and not the idea. The model wrote from the
title, the genres and the overview, which the card already holds, so the
descriptor is a rewording unless the model remembers the film itself. And
the measure is what a person liked next, where who made a film counts for
more than what it is about (§4). A rail asked for in words is a different
question, and the descriptor's words are the kind a person types (§11).

**Standing.** Not taken for ranking. If tone is ever built it is review
O's form: tags under fixed keys, from a list of allowed tags, kept apart
from the card at a quarter of the weight or as tokens beside the facts.
Kept for the rail and the search of §11, which would be judged on the
household's own use.

## 7. Where vectors would live

### 7.1 A flat object, scanned by the agent

One object for a library, `vectors.<library>`, flat like the model's file:
ids, each card's digest, then N x D half-precision floats (3.4 MB at 2,200
titles of 768). The train task embeds the cards whose digest changed and
writes a new object. Every method of §8 to §10 is a few thousand dot
products over it. This is what the design's §6.3 keeps ready, and it is
enough for everything measured here.

### 7.2 pgvector (sketch D)

The library store is PostgreSQL 18.6 with pgvector 0.8.7 in its image, not
installed (talos, 2026-12-30). The sketch, sized for 100,000 to 250,000
titles:

```sql
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE media_items (
    tmdb_id           INTEGER NOT NULL,
    media_type        TEXT NOT NULL CHECK (media_type IN ('movie', 'tv')),
    title             TEXT NOT NULL,
    release_year      SMALLINT,
    original_language TEXT,
    vote_count        INTEGER DEFAULT 0,
    vote_average      REAL DEFAULT 0,
    -- 768 for nomic-embed-text, 1024 for bge-m3
    embedding         halfvec(1024) NOT NULL,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (media_type, tmdb_id)
);

SET maintenance_work_mem = '2GB';
SET max_parallel_maintenance_workers = 4;

-- across kinds: series from a history of films
CREATE INDEX CONCURRENTLY idx_media_embedding_all_hnsw
    ON media_items USING hnsw (embedding halfvec_cosine_ops)
    WITH (m = 16, ef_construction = 128);

-- one kind: the filter is built into the graph
CREATE INDEX CONCURRENTLY idx_media_embedding_movie_hnsw
    ON media_items USING hnsw (embedding halfvec_cosine_ops)
    WITH (m = 16, ef_construction = 128)
    WHERE media_type = 'movie';

CREATE INDEX CONCURRENTLY idx_media_embedding_tv_hnsw
    ON media_items USING hnsw (embedding halfvec_cosine_ops)
    WITH (m = 16, ef_construction = 128)
    WHERE media_type = 'tv';
```

A query, in one transaction, for series from a person's films:

```sql
BEGIN;
SET LOCAL hnsw.iterative_scan = relaxed_order;
SET LOCAL hnsw.ef_search = 100;
SET LOCAL hnsw.max_scan_tuples = 20000;

WITH user_profile AS (
    SELECT avg(embedding)::halfvec(1024) AS taste_vec
    FROM media_items
    WHERE media_type = 'movie' AND tmdb_id = ANY($1::int[])
)
SELECT m.tmdb_id, m.media_type,
       (1 - (m.embedding <=> p.taste_vec))::real AS similarity
FROM media_items m, user_profile p
WHERE m.media_type = 'tv'
  AND m.vote_count >= 50
  AND NOT (m.tmdb_id = ANY($2::int[]))
ORDER BY m.embedding <=> p.taste_vec
LIMIT 200;
COMMIT;
```

**The sketch's reasons, kept.**

- `halfvec` halves the table and the index and is stored directly, in
  place of a `vector` column with an expression index, which doubles the
  heap and makes every query repeat the cast. pgvector indexes `halfvec`
  to 4,000 dimensions and `vector` to 2,000.
- The key is kind and TMDB id, since a film's id and a series' can be the
  same number.
- m 16 is the default; ef_construction 128 is twice the default for a
  better graph on wide vectors. `halfvec_cosine_ops` unless every vector
  is stored at length one, when `halfvec_ip_ops` will do.
- An HNSW scan returns at most `hnsw.ef_search` rows (40 by default)
  whatever the `LIMIT`, and a filter is applied after the scan, so a query
  that drops a person's watched titles can come back short. Iterative
  scans keep scanning until the limit is met; `relaxed_order` lets the
  order be approximate, which is fine when the caller ranks again.
  `max_scan_tuples` stops a filter that matches almost nothing from
  walking the whole graph.
- An HNSW index does not reclaim what a deleted or re-embedded row left:
  `REINDEX INDEX CONCURRENTLY` after a bulk re-embed.

**Checked against pgvector's documentation (2026-12-30).** `halfvec` is in
0.7.0 and later. Iterative scans have to be switched on before 1.0, which
enables them by default; talos has 0.8.7. 20,000 is already the default of
`hnsw.max_scan_tuples`. Without an index pgvector scans exactly, with
perfect recall, and its documentation says a small table may be faster
that way.

**What changes on clustarr.**

- The table is the manager's: an agent couples through NATS alone and no
  agent links the store. The train task answers with the vectors in a
  record and the manager writes the rows. It is not a library kind, so it
  is a plain table beside the kinds' and not part of the contract with
  cluster-plex.
- It holds no title, year, language or votes: the kind's own row and the
  catalog have them. `(kind, tmdb_id, encoder, card digest, embedding)`
  is the whole of it (the design's §6.4).
- Every query is the manager's too, so either it runs each person's
  queries and sends the candidates with the list task, or the data
  service answers a reader directly (§11).
- Under about 50,000 rows it has no index. That number is a judgement.
- The extension becomes a requirement of every install's Postgres and of
  the test suites' embedded one, or the feature is off where it is
  missing.

## 8. A person as vectors

| Method | From | How |
| --- | --- | --- |
| One taste vector | Sketch B | The average of the vectors of what the person watched; the SQL's `avg(embedding)`. A weighted average, built in Go, to count recent titles more |
| Anchors and max-pooling | Sketch B's tip; review G, point 2 | One search for each of the person's last 3 to 5 liked titles; a candidate scores its best similarity to any of them: S(i) = max_j sim(i, a_j) |
| A bonus for a second match | Reviews G and O | S(i) = s_1(i) + lambda * s_2(i), the best and the second-best similarity, lambda small |
| Clusters | Sketch B's tip; review G | k-means over the history, 2 or 3 centres; a candidate scores its best similarity to a centre |
| Dislikes taken off (Rocchio) | Review G, point 5; review O, section 6 | q = normalize(v_anchor - 0.25 * v_disliked_centroid). Review O: explicit dislikes only at first, the weight configurable, and the titles themselves still excluded outright |

Review O's cautions on anchors, kept for a build: choose them from
ratings, favourites and repeats before mere completions; choose them to be
unlike each other, not five of one genre; and remember that the best of
many similarities rises with their number, so cap the anchors or
calibrate.

In SQL an anchor is one query:

```sql
SELECT m.tmdb_id, (1 - (m.embedding <=> a.embedding))::real AS similarity
FROM media_items m, media_items a
WHERE a.media_type = $1 AND a.tmdb_id = $2
  AND m.media_type = $3 AND NOT (m.tmdb_id = ANY($4::int[]))
ORDER BY m.embedding <=> a.embedding
LIMIT 200;
```

**Measured**, the card's vectors, with no crowd and no prior:

| A person as | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| One taste vector | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| Best of the last 3 | .081 / .238 | .077 / .242 | .067 / .230 | .059 / .271 |
| Best of the last 5 | .081 / .238 | .089 / .254 | .072 / .240 | .063 / .281 |
| Best of the last 5, 0.1 of the second | .082 / .242 | .089 / .259 | .074 / .245 | .063 / .287 |
| Best of the last 5, 0.25 of the second | .083 / .248 | .090 / .265 | .075 / .251 | .065 / .295 |
| Best of every title | .081 / .238 | .089 / .254 | .083 / .259 | .079 / .309 |
| 2 clusters | .082 / .249 | .092 / .276 | .087 / .300 | .077 / .366 |
| 3 clusters | .081 / .238 | .091 / .264 | .088 / .288 | .080 / .354 |
| One taste vector, less 0.25 of the dislikes | .085 / .269 | .092 / .296 | .085 / .316 | .077 / .372 |
| One taste vector, less 0.5 of the dislikes | .084 / .262 | .088 / .284 | .078 / .293 | .068 / .331 |
| Best of the last 5, less 0.25 of the dislikes | .081 / .234 | .088 / .250 | .071 / .235 | .061 / .271 |

A dislike is a rating of 2 or less made before the cut, which is review
O's "explicit" kind.

**What it says.** The one taste vector is the best of them at every
length. Anchors lose most on a long history (.063 against .081 for the
last five): the sum over everything a person liked is more evidence than
the best match to a few. More anchors score better, not worse, so the
rise review O warned of is not what limits them here. Clusters come close
and do not pass. Taking dislikes off makes every row worse, more at 0.5:
what people rate low lies among the kinds of film they watch, so the
dislikes' centre points at their taste, not away from it.

**Standing.** Not taken. The design's content value is the sum over a
person's titles, which is the one taste vector. Each of these is a few
lines over the flat vectors if a kind is found where it wins.

## 9. Quality beside similarity (review G, point 1; review O, section 2)

**The claim.** A cosine has no idea whether a title is any good: a poor
film with a summary like a great one's scores as high. Review G gates the
search (`vote_count >= 50 AND vote_average >= 6.0`, relaxed for the last
six months) and scales the similarity by a damped rating:

    vec_score = similarity * (0.7 + 0.3 * B / 10)
    B = v / (v + m) * R + m / (v + m) * C

R the title's rating, v its votes, C the catalog's mean and m the weight
of the prior. Review O keeps the damped rating and drops the gate: it
shuts out the little-known and the deliberately trashy, the six months
are arbitrary, and a rating of 6 still keeps 88% of its similarity, so
the multiplier is gentle and the gate does the work twice. It would work
B out apart for films and for series.

**Measured.** m is the votes a quarter of the library has fewer than
(389) and C the library's mean rating (7.56). 39 of the 1,149 ranked
films fail the gate.

| Vectors alone | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| One taste vector | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| The same, times the damped rating | .090 / .279 | .099 / .311 | .094 / .335 | .086 / .400 |
| The same, with the gate | .091 / .284 | .099 / .314 | .094 / .339 | .086 / .404 |
| The provider's votes alone, for scale | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |
| 0.85 votes + 0.15 taste vector | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| 0.85 votes + 0.15 taste vector times the damped rating | .203 / .537 | .185 / .525 | .151 / .494 | .120 / .517 |

**What it says.** The multiplier is worth 5% to vectors alone and the
gate nothing more, as review O expected. Both are small beside the thing
they are reaching for: a vote count given most of the weight more than
doubles the score at three titles. The library is a curated one, so the trap has little to catch
here.

**Standing.** The design's prior is this idea at its measured weight
(§5.4: 0.85 of the scaled vote count wherever the crowd has no row). The
multiplier is not added to it: 0.002. No gate.

## 10. Joining vectors to the crowd

| Method | From | How |
| --- | --- | --- |
| Relative score fusion with a branch | Sketch B | Each side's candidates scaled to 0..1. A title the crowd knows: alpha * crowd + (1 - alpha) * vector, alpha 0.65. One it does not: beta * vector, beta 0.75. Taken in structure; the design's §5.4 has the weights that measured best |
| Roles, not a blend | Review G, point 3 | Crowd 75 to 85% and vectors as a tie-breaker for titles it knows; vectors alone, capped, for new films and all series; vectors to cross from a film to a series; vectors alone for a rail asked for in words |
| A union of candidates, ranked again | Review O, section 4 | The crowd's first K and the vectors' first K, merged, the watched and the disliked removed, then one ranking over taste, damped rating, variety and recency. To start: weighted reciprocal rank, S(i) = w_E / (k + r_E(i)) + sum over anchors j of w_j / (k + r_Vj(i)), against a crowd-led weighted score |

**Measured beside the crowd**, a title the crowd knows:

| Join | 3 titles | 5 titles | 10 titles | 80% | Titles reached |
| --- | --- | --- | --- | --- | --- |
| The crowd alone | .275 / .691 | .268 / .705 | .235 / .701 | .200 / .787 | 670 |
| Score, 0.9 crowd + one taste vector | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 | 679 |
| Score, 0.9 crowd + best of the last 5 | .274 / .690 | .268 / .704 | .239 / .701 | .205 / .787 | 678 |
| Score, 0.8 crowd + best of the last 5 times the damped rating | .268 / .688 | .264 / .703 | .240 / .700 | .207 / .787 | 685 |
| Score, 0.65 crowd + one taste vector (sketch B's weight) | .246 / .670 | .243 / .689 | .222 / .688 | .190 / .772 | |
| Score, 0.5 crowd + one taste vector | .210 / .634 | .211 / .653 | .195 / .652 | .170 / .734 | |
| Rank union, crowd 1 and the last 5 sharing 0.1 | .275 / .689 | .268 / .704 | .238 / .700 | .202 / .788 | 683 |
| Rank union, the last 5 sharing 0.25 | .269 / .685 | .264 / .703 | .241 / .698 | .202 / .789 | 699 |
| Rank union, the last 5 sharing 0.5 | .253 / .673 | .256 / .696 | .237 / .693 | .200 / .784 | 731 |
| Rank union, the last 5 sharing 1 | .221 / .643 | .232 / .676 | .222 / .676 | .191 / .771 | 785 |
| EASE alone | .251 / .589 | .250 / .635 | .227 / .670 | .206 / .782 | 600 |
| EASE with a rank union, the last 5 sharing 0.25 | .240 / .587 | .245 / .634 | .232 / .669 | .207 / .782 | 642 |

**Measured for a title with no row** (one in five hidden; the design's
§2 has the protocol):

| A title with no row scores | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| Nothing | .240 / .560 | .238 / .573 | .217 / .570 | .177 / .617 |
| Vectors alone, capped at 0.5, times the damped rating | .237 / .569 | .238 / .588 | .218 / .590 | .179 / .653 |
| The same, capped at 0.75 | .239 / .575 | .239 / .593 | .218 / .596 | .179 / .663 |
| The same, uncapped | .237 / .577 | .235 / .597 | .212 / .597 | .173 / .670 |
| Best of the last 5 in place of the taste vector, capped at 0.75 | .240 / .570 | .240 / .585 | .220 / .581 | .181 / .639 |
| The design: 0.5 x (0.85 votes + 0.15 taste vector) | .237 / .644 | .238 / .654 | .218 / .639 | .179 / .712 |
| 0.5 x (0.7 votes + 0.3 taste vector times the damped rating) | .237 / .644 | .238 / .658 | .218 / .648 | .179 / .717 |

**Measured with no crowd at all**, which stands in for series:

| Score | 3 titles | 5 titles | 10 titles | 80% |
| --- | --- | --- | --- | --- |
| The provider's votes alone | .184 / .526 | .161 / .511 | .121 / .475 | .091 / .487 |
| Vectors alone (review G's role for series) | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 |
| 0.85 votes + 0.15 taste vector, the card | .201 / .536 | .183 / .524 | .149 / .493 | .119 / .516 |
| 0.85 votes + 0.15 taste vector, the facts | .194 / .529 | .174 / .516 | .136 / .483 | .109 / .499 |
| 0.85 votes + 0.15 best of the last 5 times the damped rating | .190 / .533 | .172 / .519 | .137 / .484 | .108 / .502 |
| 0.7 votes + 0.3 taste vector | .165 / .539 | .159 / .529 | .138 / .499 | .115 / .533 |

**What it says.**

- **For a title the crowd knows, nothing moves.** Every join that leaves
  the crowd 0.8 or more is within 0.007 of the crowd alone, whichever way
  the person is turned into vectors. Reviews G and the measurement agree
  on the range; review O is right that the percentage is not a finding.
- **A union by rank widens what is shown and pays for it.** Titles
  reached go from 670 to 699 for 2% of the score at three titles, and to
  731 for 8%. Review O's reason for a union is to widen the pool; in a
  library every title is already scored by both sides, so there is no
  pool to widen, only an order to change.
- **Vectors alone do not carry a title the crowd cannot see.** As the
  whole score for such a title they win back 18% of the reach the vote
  count wins back at three titles and half of it on a long history. For
  a kind with no crowd they score half what the vote
  count scores at three titles and about the same on a long history, and
  the two together beat either. Reviews G and O both give vectors this
  job outright; the measurement gives it to a prior, with the vectors as
  its 15%.
- **There the card is ahead of the facts**, by 4% at three titles and 9%
  on a long history. It is the one place a dense vector measured better
  than what the catalog already holds.

**Standing.** The join is the design's §5.4. The union by rank is not
taken. The card's edge with no crowd is the measured case for the `cards`
encoder on kinds that have no dataset, and the owner took it on
2026-12-31.

## 11. What only a vector does

Three things in the reviews are not ranking gains and cannot be scored on
public ratings. They are the real case for dense vectors here.

- **A rail asked for in words** ("slow-burn 90s neo-noir"). The words are
  embedded as a query and the library's titles ranked by cosine to it,
  alone or mixed with the person's score. The crowd cannot do this at
  all, and the facts can only where the words happen to be keywords. On
  clustarr it would be a declared collection carrying a description; the
  recommend agent embeds the description through the model host and
  fills the collection as it fills any other. The embedding model has to
  be awake when a description changes, not when a page is shown.
- **A search by description in the ui.** The same query, typed. The ui
  holds a bus connection for reads and three requests; this would be a
  fourth, answered by the agent, or a read the data service answers from
  the table of §7.2. This is the one reader that would make the table
  worth having at a household's size.
- **From a film to a series.** No public dataset has both, so no crowd
  model can learn it, and review O's point that EASE is not a film-only
  method does not help until one does. A vector for every title of every
  kind lets a person's films speak for series. So does the tree's own
  likeness measure, which already compares a film with a series: a
  content table whose rows are a person's titles of any kind and whose
  neighbours are one library's titles is the same bridge with no model.
  Neither is measured, since nothing public can measure them; the live
  counters of the design's §9 would.

## 12. The reviews, point by point

"Agrees" is the measurement agreeing with the review. Where a review
argues from experience and the library measured otherwise, the library's
number is the one the design follows, and §15 says what the library
cannot show.

**Review G.**

| Point | Claim | Measured | Verdict |
| --- | --- | --- | --- |
| Opening | An even blend of the crowd and the vectors makes the list worse | 0.5 crowd + 0.5 taste vector is 24% under the crowd alone at three titles | Agrees |
| 1 | A gate on votes and rating, and a damped rating times the similarity, keep poor titles with good summaries out | The multiplier is 5% to vectors alone and 0.002 beside a vote count. The gate adds nothing and 39 titles fail it | The idea is right and the design's prior already is it, at more weight. No gate |
| 2 | One averaged taste vector is a blur; search from 3 to 5 anchors, or 2 to 3 cluster centres, and keep each candidate's best match, with a small bonus for a second | The taste vector beats every one of them at every length, by 22% on a long history. The bonus is 0.001 to 0.003 | Does not hold here |
| 3, row 1 | A film the crowd knows: the crowd 75 to 85%, vectors a tie-breaker | Flat from 0.8 to 1; the design has 0.9 | Agrees |
| 3, row 2 | New films and all series: vectors alone, capped | For a new film, a fifth to a half of the reach a vote count wins back. With no crowd, half the vote count's score at three titles | Does not hold: the vote count leads, vectors are its 15% |
| 3, row 3 | From a film to a series: a vector search from one anchor | Cannot be measured | Recorded (§11). The likeness measure is a second way |
| 3, row 4 | A rail asked for in words: vectors alone | Cannot be measured | Recorded (§11). The strongest reason to have dense vectors |
| 4 | Have a language model write two sentences of tone for each title and embed them ahead of the card; worth more than a better embedding model | Ahead of the card: 1 to 6% under the plain card alone, level to 3% under beneath a vote count, the same beside the crowd. Alone: a third of the card. A larger embedding model changed nothing either | Does not hold here for ranking. Not measured for a rail asked for in words, where the descriptor's words are the kind a person types |
| 5 | Take a quarter of the dislikes' centre off the query | 1 to 5% worse alone, nothing beside the crowd; 16% worse at a half | Does not hold here |

**Review O.**

| Section | Claim | Measured | Verdict |
| --- | --- | --- | --- |
| 1 | Review G is right not to blend evenly | As above | Agrees |
| 2 | Drop the gate; keep the damped rating as one soft feature, worked out apart for films and series | The gate adds nothing; the damped rating is small beside a vote count | Agrees. The design's prior is scaled inside one library, so it is already apart by kind |
| 3 | Several interests in place of one vector: "strongly agree". Anchors from ratings, favourites and repeats, unlike each other; best match plus a part of the second | Anchors and clusters score under the one taste vector. Clusters, which are unlike each other by construction, come closest | Does not hold here. Its caution about the best of many rising with their number did not show: more anchors scored better |
| 4 | The roles are right; 75 to 85% is arbitrary and wants calibrating, or ranks in place of scores | The crowd's weight is flat from 0.8 to 1, so the number is not a finding | Agrees |
| 4 | EASE is not a film-only method | True of the method. It needs a few thousand people's ratings of a kind, which exist in public for films alone (the design's §11) | Agrees, and changes nothing until a dataset for series is found |
| 4 | A union of the crowd's candidates and each anchor's, ranked again by weighted reciprocal rank | The same as the crowd at a tenth of the weight; 2% down at a quarter and 8% at a half, for 4% and 9% more titles reached | Does not hold inside a library, where both sides already score every title. It is the right shape where the candidates are a catalog far larger than the library (§14) |
| 5 | Tone descriptors are promising and unproven; tags under fixed keys are steadier than prose; keep a tone vector apart from the plot's and weight the two | Tags beat prose alone (.052 against .028 at three titles) and, beside the card at a quarter of the weight, add 1 to 9% to vectors alone where prose adds nothing. Under a vote count and beside the crowd every form is level with the plain card. Three tags in four were used once | Agrees on the form, and "unproven" was the right word: no gain where the engine uses content |
| 6 | Dislikes off the query is sound, with care: explicit dislikes first, the watched still excluded outright, the weight a setting | The explicit kind is what was run, at 0.25 and 0.5: both worse | The care is right; the method does not pay here |
| 7 | What review G lacks is a measurement: A to F on a split by time | §13 | Done |
| 8 | Build in this order: several interests, the union, tone descriptors, the damped rating, dislikes | The first two and the last measured at or under what the design has | Not the order the numbers give, which is §14's |

**What the two reviews share and the library does not show.** Both treat
the vector side as a second recommender to be tuned until it earns a
place beside the crowd. Measured, it is a small correction wherever a
crowd or a vote count exists, and how the person is turned into vectors
hardly matters. What a dense vector adds is a way to rank by meaning when
there is nothing else to rank by: a kind with no dataset, a description
typed by a person, a title of another kind.

### 12.1 Two more documents (2026-12-31)

The owner sent two more texts on 2026-12-31, while phases 1 and 2 were
being built. Neither names its author. **Spec S** is the sketches and the
two reviews made into one build order: a Python trainer for EASE, a
`media_items` table with `halfvec` vectors and three HNSW indexes, a card
formatter, a loader and a hybrid scorer. **Note L** says where a language
model belongs: before the vectors are made, after the engine's first 25,
and in a search asked for in words.

| Spec S | Verdict | On what |
| --- | --- | --- |
| EASE, the 100 largest positive weights, a flat file, an atomic pointer, pooled buffers | Built | `pkg/recommend/linear`; the file holds three tables where S holds one |
| The trainer in Python | Not taken | The owner, 2026-12-30: "the training, scoring, all recommended portions written in go". The Go trainer takes 12 s on Movies |
| lambda between 200 and 1000 | Not taken | 200, 500 and 1500 were run; 1500 was best (design, section 2) |
| A like at 3.5 stars and over | Not measured | Everything here trained and scored on 4.0. Section 15 |
| Scores scaled over the candidates and a branch for a title the crowd lacks; no fusion by rank across the two | Built | Design section 5.4; the union by rank measured level at a tenth of the weight and 8% worse at half (section 10) |
| 0.75 crowd, 0.25 vectors | Not taken | 0.8 to 1.0 are within 0.005; 0.65 is .252 where 0.9 is .275 at three titles |
| 0.75 x vectors for a title the crowd lacks | Not taken | Recall@100 .566 at three titles; the built mix of votes and content .641 |
| Three to five anchors, the best match kept, a bonus for a second | Not taken | Section 8: one taste vector is ahead by up to 22%; the bonus moves 0.001 to 0.003 |
| Dislikes taken off the query at 0.25 | Not taken | 1 to 5% worse (section 8) |
| A floor on votes and rating, and a rating multiplier | Not taken | Section 9: 5% alone, 0.002 beside the vote count already in the join; the floor moves nothing |
| A tone prefix on the card | Not taken | Section 6: prose adds nothing; tags add 1 to 9% to vectors alone and nothing under a vote count |
| `bge-m3`, 1024 numbers | Not taken | Section 5: level with `nomic-embed-text` at four times the cost |
| The card, less the provider's housekeeping keywords | Planned, phase 2b | Section 4 |
| Keywords chosen by rarity, near-duplicates joined, incidental ones dropped | **New. Taken as an experiment** | The card takes the first twelve today. Phase 2b's card builder gets it as an option and it is the default only if it measures better |
| Titles carrying a label the person blocked are left out | Built | A person's `avoids` (design, section 5.1) |
| pgvector, `halfvec`, a global index and one a kind | Not built, not ruled | Section 7.2. Nothing reads vectors outside the agent yet |

| Note L | Verdict | On what |
| --- | --- | --- |
| The model never searches the catalog; it stands at the two ends | Agreed, and built so | The engine makes the list; the packet is its first 25 |
| Before the vectors: two sentences of tone on each card | Not taken | Section 6, measured on 1,155 films at 2.6 s a title |
| Before the vectors: the model joins a title's synonyms and drops incidental labels | Not measured | The tags the model wrote in section 6 were themselves noisy: 4,701 distinct, 3,478 used once. It is tried by rarity and stemming first (above), which costs nothing a title |
| After the engine: the first 25 reordered into a varied ten, a line of reason each, under a schema, ids checked against what was sent | Built as nudges, phase 3 | Design section 8. Asked to reorder freely within a limit, the model broke the limit for half the titles, so it answers a step up or down for each and the engine moves them. A franchise is already capped at two in ten by the engine |
| The model names a rail | Not planned | Rows keep their definitions and the shared titles the owner chose on 2026-12-30 |
| Asked after a play or a rating, never in the way; the engine's list shown when the model has not answered | Built so, and the limit shortened | Design section 8: the list is shown the moment the engine writes it. The ask was at most once in six hours for a person and library; on this note it is whenever the list's head changed, at most once in thirty minutes |
| The answer kept in PostgreSQL | Not taken | It is the collection's picks, in the bus's store; the agent reaches no database |
| The ask under 2,000 tokens: id, title, year, a line of tone and five labels a title | Partly taken | The packet measured 5,369 tokens with every fact. Phase 3 trims it to a budget and times the ask; it keeps `because`, `parts` and `row`, which are what the engine knows and the note's packet lacks |
| A request in words: the model writes filters and two sentences in the card's form, which are embedded and searched | Recorded for phase 5 | Section 11. It needs a card and a vector for every library, films included, and an embeddings endpoint; a table of 2,500 vectors is scanned whole in under a millisecond, so it does not need pgvector. A collection's prompt does this today through the model's own turn |

### 12.2 Review G's answer to the design (2026-12-31)

The owner gave review G's author this design, its status and what was
measured of its proposal, with six questions. Its answer, in short: the
design fits the system better than its own proposal did (a library of
2,800 titles with lists written ahead, no worker on the database, Go
only), and on films its proposal beats nothing here. What it still holds
to, and what is done with each:

| The answer says | Verdict | On what |
| --- | --- | --- |
| Weight a five-star title over a four, and fade a title by age, before scoring: flat on short histories, +0.006 to +0.015 nDCG@10 on long ones | To be measured | The design's experiment 3 (design, section 9). `linear.Score` already takes a weight for each title |
| Keywords by rarity with synonyms joined: +0.010 to +0.025 on content alone, +0.003 to +0.008 under a vote count | To be measured, phase 2b | Section 12.1 |
| A rating floor and multiplier matter again over a whole provider's catalog | Agreed | Section 9: the library is curated. It belongs to phase 4, where titles the library lacks are scored |
| nDCG on public ratings rewards the popular; 0.85 of a vote count will put the same famous series first for everyone. Measure recall on the less-voted half, how many titles ever reach a top twenty, and nDCG by popularity band | **Taken.** To be measured before a kind with no dataset is switched on | The content weight was chosen on nDCG alone (0.15 of 0.15, 0.3, 0.5). Two things already blunt it: a title the person touched is gone, and Top picks hold only titles with a reason in the person |
| Anchors were measured on the wrong thing: they are for second tastes and for "because you watched" rows, so measure variety in the first ten and whether it covers two of a person's clusters | Partly taken | A seed's panel is already one row a seed, made from `because`. Variety inside a list is section 15's and will be measured |
| Films do not stand for series or anime; calibrate the prior on a MyAnimeList set | Recorded | The stand-in is named as such everywhere. A scraped MyAnimeList set has the terms problem the Letterboxd set was refused for (design, section 6.1); the id maps it names are to be checked for licence. The owner's decision, phase 5 |
| No clean public set for western series; cards, the prior and the bounded turn are the right call | Agreed | |
| pgvector adds nothing at 2,500 vectors; bring it in for a provider's whole catalog or a filtered search over one | Agreed | Section 7.2 and design section 6.4 |
| The packet: numbers 1 to 25 for ids, `crowd` or `cold`, confidence in a word, the two or three `because` titles, genres and the rarest labels; no raw scores | **Taken** for phase 3 | A short number cannot name a title the packet lacks, and costs fewer tokens |
| A play abandoned early is a soft negative | Built, harder | The ledger's `dropped` is a negative: never recommended, and what resembles it is held back |
| The same five titles sit at the top for days: let a title that has sat unplayed fade | Built, as a rule not a fade | A pick ignored past its time is passed over and leaves the lists (the 12-16 design) |
| A list for two people who watch together, from their two lists | **New. For phase 4's note** | A collection naming several people exists and is ordered by the model's turn today |
| Count plays that began from a recommended row | Built | `clustarr_recommend_picks_watched_total` and `_ignored_total`, now by source |

## 13. The comparison review O asked for

Review O's missing piece in review G is the right one: none of this is
known until it is measured, on a split by time, by nDCG and recall, with
coverage, new titles and the crossing of kinds looked at apart. That is
the protocol this file uses, less the crossing of kinds, which no public
data allows, and a measure of variety inside a list, which was not taken.
"Titles reached" is the count of distinct titles in everyone's top ten.

| | Experiment | 3 titles | 5 titles | 10 titles | 80% | Titles reached |
| --- | --- | --- | --- | --- | --- | --- |
| A | EASE only | .251 / .589 | .250 / .635 | .227 / .670 | .206 / .782 | 600 |
| A' | The design's crowd: the walk and EASE | .275 / .691 | .268 / .705 | .235 / .701 | .200 / .787 | 670 |
| B | One taste vector only | .086 / .274 | .094 / .305 | .089 / .330 | .081 / .395 | 1,128 |
| C | EASE + one taste vector | .246 / .553 | .249 / .604 | .227 / .648 | .206 / .769 | 617 |
| C' | The crowd + one taste vector | .274 / .689 | .268 / .704 | .239 / .700 | .203 / .787 | 679 |
| D | EASE + anchors (best of the last 5) | .246 / .560 | .248 / .614 | .227 / .654 | .207 / .773 | 614 |
| D' | The crowd + anchors | .274 / .690 | .268 / .704 | .239 / .701 | .205 / .787 | 678 |
| E | D' with the tone descriptor ahead of the card | .274 / .690 | .268 / .704 | .239 / .701 | .205 / .787 | 683 |
| F | D' with a quarter of the dislikes taken off | .274 / .690 | .268 / .704 | .239 / .701 | .205 / .787 | 679 |

The vector side has a tenth of the weight in C to F, the design's share.
A to A' is the largest step in the table and has no vector in it: the
walk beside EASE is worth 10% at three titles and 12% more titles
reached. B reaches nearly every title and ranks them poorly. C', D', E
and F are one number.

## 14. Turning it on

In the order the measurements give. Each stands alone and is the owner's
to say yes to; the first is needed by all the others.

1. **Dense vectors, kept in the flat object. Taken** (owner, 2026-12-31;
   the design's §6.3 and phase 2b). `pkg/recommend/content/card`;
   an embedding `Model` on the model host (nomic-embed-text, on CPU); the
   `cards` encoder in the train task and the `vectors.<library>` object;
   `agents.recommend.content.encoder: cards`, by library. The content
   table, the file and the score do not change. Called for by a library
   whose kind has no dataset, where the card measured 4 to 9% over the
   facts under a vote count. Before it: the owner's word on TMDB's terms
   (the design's §13, item 7), since it puts TMDB's overviews through an
   embedding model.
2. **A rail asked for in words.** A description on a declared collection;
   the agent embeds it as a query and fills the collection from the flat
   vectors. Called for by wanting the rail: no number can ask for it.
3. **From a film to a series.** The content table built across kinds,
   from the likeness measure or from the cards. Proven by the live
   counters of the design's §9, since nothing public can score it.
4. **pgvector.** The extension declared to the store; the table of §7.2
   in the manager's schema; the train task's answer carrying vectors; the
   manager's queries, or the data service's. Called for by a reader
   outside the agent (a search by description in the ui) or by a catalog
   past about 50,000 titles, and by nothing measured here.
5. **A union of candidates.** Where the candidates are not the library
   but a catalog many times its size, which is the leads of the design's
   phase 4 (titles the server lacks), nothing can score every title, and
   review O's shape is the one to use: the crowd's first K and each
   search's first K, merged and ranked once. That is also where the
   indexes of §7.2 earn their place.

Not on the list, each a few lines over the flat vectors if a kind is
found where it wins: anchors and clusters, a second-match bonus, dislikes
taken off the query, a damped rating beside the prior, a gate, a second
embedding model, a theme and a people vector. Tone descriptors need a
descriptor task in the recommend agent as well (one ask of the language
model for a title, again only when its facts change, 2.6 s a title on the
model talos runs now, the descriptor kept in a record beside the
catalog's), in review O's form (§6); nothing measured calls for them,
and a rail asked for in words might.

## 15. Not measured

- Anything on series, anime, music or books, and anything that crosses
  kinds.
- A rail asked for in words, and a search by description: neither the
  card nor a tone descriptor was tried against a typed query.
- Tone tags from a list of allowed tags: the tags measured were free
  text, and three in four were used once.
- A gate relaxed for new releases: the dataset has no "new".
- Variety inside a list.
- A larger or less curated catalog. The library's mean rating is 7.56 and
  39 of its 1,149 ranked films fail review G's gate; a catalog of
  everything would give the gate and the damped rating more to do.
- pgvector itself: no query was timed. Its place here is reasoned from
  its documentation and from the size of the library.
- The household. Every number is public people.
