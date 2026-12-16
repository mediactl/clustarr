# Recommendations from llama-swap: design

Owner, 2026-12-16: "Can we create an automatic media recommendation engine that
connects to our llama-swap instance?" Owner's choices:
- **Suggest, you approve.** A Recommended page lists picks, each with the model's
  reason; Add and Dismiss; nothing is grabbed without a person.
- **Per Plex user**, from each person's own watch history.
- **Movies, TV, music and books.**

The owner then said "Get going" to the questions, so the calls below marked
*(call)* are the builder's, made from the codebase's precedents.

## 1. Intent

Each person who signs in to clustarr with Plex sees titles they are likely to
want that the library does not have yet, with a sentence on why. An admin adds
one with the existing Add flow; anyone dismisses one, and a dismissed title
never comes back for them.

**Goals**
- Picks grounded in real titles: every pick is a candidate clustarr found in
  provider data. The model chooses and explains; it never names a title.
- Per person: Plex's play history by account, mapped to the plex.tv account the
  ui signs in.
- Cheap to run: one ranking per person per day on the GPU node's llama-swap.

**Non-goals (phase 1)**
- Grabbing anything automatically.
- Plex hubs or collections built from the picks.
- Music and books (phase 2, §8).

**Anti-goals**
- A pick that does not exist, or one already in the library.
- A dismissed title coming back.
- The manager waiting on the model.

## 2. Approaches considered

1. **The model names titles; clustarr looks them up** (free generation, then a
   metadata search). This is the most creative option. A 20B model invents or
   misdates titles, though, and every pick costs a search that may match the
   wrong film. *Rejected:* the owner's grounding rule.
2. **Candidates from provider "similar" data; the model ranks and explains.**
   - Candidates are TMDB's recommendations of what the person watched, less
     what the library holds and what they dismissed.
   - The model sees the person's recent watching and the candidates, and returns
     up to 12 candidate ids with a reason each. A JSON schema constrains it to
     the candidate ids (verified on talos: `response_format` json_schema with an
     id enum is honoured by gpt-oss-20b, about 15 s).
   - **Chosen.**
3. **No model: rank by how many watched titles recommend each candidate.** This
   is cheap and deterministic, but it gives no reasons and has no sense of a
   person's taste across titles. *Kept* as the fallback order when the model
   is unreachable (§4.3), so a page is never empty for that reason.

## 3. Where it runs *(call)*

Each choice follows a precedent: Live TV executor, trailers agent, extended
documents, the PlexUsers reconciler.

| Part | Where | Why |
| --- | --- | --- |
| Read Plex history, build candidates, publish a task | manager, `app/recommend/controller` | The manager already talks to the Plex server on the owner's token (ADR-0027 amendments). Its candidate reads are KV `Get`s of the extended documents the metadata agent wrote. This is light work. |
| Rank with the model, write the picks | new optional agent domain `recommend`, `app/recommend/agent` | The manager's outbound HTTP is limited to plex.tv, the Plex server and cluster-plex. The trailers agent is the precedent for an optional domain that writes its own KV bucket. |
| Store picks | KV `clustarr-recommend`, key = plex.tv account id, written by the agent alone | Derived and rebuilt daily. One writer per key, like `clustarr-trailers`. |
| Store dismissals | KV `clustarr-recommend-dismissed`, key = account id, written by the data service (in the manager) alone | Dismissals are a person's own record, and they must outlive a rebuild. |
| Show, dismiss | data service `RecommendationService` (List, Dismiss); ui page `/recommended` | The ui reads over gRPC only (ADR-0028), and its writes are `ui/actions` calls. |

## 4. How it works

### 4.1 The manager's pass

A pass runs every `--recommend-every` (default 24h; 0 turns it off; the chart
sets it when `agents.recommend.enabled`). It runs on the lease holder.

1. Read Plex's `/accounts` and `/status/sessions/history/all` (newest first,
   at most 2,000 views, the last 365 days).
2. Map each local account to its plex.tv id:
   - Local account 1 is the server owner, so it maps to PlexSharing
     `status.ownerID`.
   - Every other local id is the plex.tv id.
   - Only accounts that are the owner or an Active PlexUser get picks.
3. Resolve each viewed item to TMDB ids. `/library/metadata/<keys>` is batched
   by 50, and an episode resolves to its show. Plex's `Guid` list carries
   `tmdb://`.
4. Index the library: Movies by TMDB id, Series by TMDB and TVDB id, from the
   manager's cache. Then:
   - A watched title in the library contributes its extended document's
     `Similar` list (`extended.Key(kind, uid)`). The document holds up to 20
     entries.
   - A watched title not in the library contributes nothing.
5. Build the candidates (`pkg/recommend.Candidates`, pure):
   - Merge the Similar lists by TMDB id.
   - Drop titles in the library, titles the person dismissed, and titles they
     watched.
   - Score each candidate by how many watched titles name it, weighted by how
     recently each was watched (half-life 60 days).
   - Keep the top 40 per kind.
6. Publish one task per person on
   `clustarr.work.catalog.recommend.build.<account>`, holding:
   - the person's 30 most recent distinct titles, as title, year and kind;
   - the candidates, each with its "because" titles.

   A person with no candidates gets no task.

### 4.2 The agent

The consumer `recommend-build` is on `StreamWorkCatalog` and runs one slot at
a time, so the model handles one person at once.

1. Post one chat completion per kind with candidates to
   `<llm.url>/v1/chat/completions`. The model is `<llm.model>` and the
   response format is a JSON schema whose `id` is an enum of that kind's
   candidate ids. It returns `{picks: [{id, reason}]}`, at most 12.
2. Drop any id that is not a candidate.
3. Write `clustarr-recommend/<account>`: `{account, builtAt, model, picks[]}`,
   each pick holding kind, title, year, TMDB id, reason, because[] and rank.

### 4.3 Failure

- **Model unreachable, timed out (5 min) or returning bad JSON:** the task is
  retried (MaxDeliver 3). The last delivery writes the candidates in their
  score order with no reasons, `model: ""`, so the page still shows something.
- **A Plex or KV failure in the manager:** the pass logs and waits for the
  next one.

### 4.4 The page

`/recommended` is open to anyone signed in (`accessSignedIn`), like
`/account`. It shows the signed-in account's picks only, grouped Movies then
TV, ranked. Each card shows:
- the poster (TMDB, through the existing `/art` lookup when the title has one;
  otherwise a plain tile);
- the title, year and reason;
- "Because you watched X, Y".

The actions are:
- **Add**, for admins only: a link to `/library/{movies|series}/add?q=<title> <year>`.
  The existing dialog chooses the root folder and profile.
- **Dismiss**: an htmx POST to `ui/actions.DismissRecommendation`, then
  `RecommendationService.Dismiss`. The data service appends to the account's
  dismissal list, capped at 2,000 newest. List always filters by it.

The page is linked from the sidebar for admins and from `/account` for
everyone.

## 5. TV candidates

- TheTVDB has no "similar", but TMDB's tv record does. `SeriesExtras` adds
  `recommendations` to its `append_to_response` and maps them to
  `SeriesExtras.Similar` (TMDB ids).
- The enricher copies them to `Series.Similar`, and `writeExtended` passes
  them to the Series' document.
- A series' document fills on its next metadata refresh.

## 6. Settings and chart *(call)*

There is no new settings kind in phase 1. The chart carries:

```yaml
agents:
  recommend:
    enabled: false
    llm:
      url: http://llama-swap.llama-swap.svc.cluster.local:8080
      model: qwen4-35b-a3b
    every: 24h        # the manager's --recommend-every when enabled
```

The agent takes `--llm-url` and `--llm-model`. A settings kind can follow if
people want to tune it from the ui.

## 7. Observability

Metrics:
- `clustarr_recommend_builds_total{outcome}`, where outcome is ranked,
  fallback or failed.
- `clustarr_recommend_llm_seconds`, a histogram.

Spans wrap the pass, the task and the chat completion. Logging subsystems are
`recommend.controller` and `recommend.agent`.

## 8. Phase 2: music and books

These need a grounded similar source before the same machinery serves them:
- **Music:** ListenBrainz similar artists (keyless) or Last.fm
  `artist.getSimilar` (key), into `extended.Similar.MBArtistID`. Plexamp plays
  are already in the history.
- **Audiobooks:** Audnexus's similar authors are already fetched and unmapped.
- **Ebooks and comics:** no read history exists. OPDS downloads per account
  would be the signal.

## 9. Left to the builder

- Prompt wording.
- Card layout within the house style (docs/claude/ui.md).
- Test fixtures.

## 10. As built (2026-12-16)

Phase 1 is built: movies and TV, on the manager, one agent, the data
service and the ui. It is not deployed; `agents.recommend.enabled` is false.

- **Model.** The chart's default is `qwen4-35b-a3b`, which the owner added
  to llama-swap on 2026-12-16 for this. Both it and `gpt-oss-20b` honour the
  strict schema. On one task (five watched titles, 14 movie and 8 TV
  candidates), Qwen's reasons named what the person watched and left out
  The Batman and Godzilla x Kong. gpt-oss wrote "Shares X with Arrival"
  twelve times and kept both. Qwen took 25 s warm (98 s with the model
  load), gpt-oss 25 to 44 s. Qwen also said "another Villeneuve film" of
  Oppenheimer, so the system prompt now forbids naming a director, writer,
  actor or studio, or stating any fact the lists do not give. After that
  change its reasons stated no credits.
- **History.** `pkg/plex/sharing`'s `Server.History` reads
  `/status/sessions/history/all` with `viewedAt>=` (the `viewedAt>` key).
  `Server.Items` reads `/library/metadata/<keys>` 50 at a time for each
  item's Guid list. An episode counts as its show (`grandparentKey`).
- **Library lookup.** The pass reads Movies and Series by the data
  service's `lookup.External` index (`tmdb:`, `tvdb:`). For that reason
  `--recommend-every` refuses to start with `--data-bind-address=0`, and the
  chart fails without `manager.plexUsers` and `manager.data`.
- **TV.** `SeriesExtras` asks TMDB's tv record for `recommendations` in
  the same request (`rawtmdb.TVRecommendationsAppend`). The enricher copies
  them to `Series.Similar`, and a series' extended document carries them.
  Series gain them at their next metadata refresh; nothing re-runs them
  at once.
- **Task.** Msg-Id `recommend:<account>:<digest[:16]>`, where the digest is
  `recommend.Digest` of what the model is shown (the person, their recent
  titles, each candidate with its shelf and "because"; not the scores, which
  fade hourly). The agent keeps it on the picks as `inputs`. A pass skips a
  person whose picks the model ranked from the same digest less than
  `recommend.MaxAge` (7 days) ago; a fallback is always ranked again
  (owner, 2026-12-16: "skip unchanged history for person"). Passes run
  every 6 h (owner: "A day is much too long").
- **Store.** `pkg/recommend.Store` reads `clustarr-recommend` and keeps
  dismissals in `clustarr-recommend-dismissed` with a compare-and-swap.
  The data service gets it through an `atomic.Pointer` that the manager
  fills once the bus connects (the service is registered before the bus).
- **Page.** An admin's page is in the app shell, with a Plex sidebar row
  "Recommended" (`lightbulb`) and Add linking to the Add page's search. A
  reader's page stands alone like `/account` (`/settings/account` since
  later that day), which links to it. Dismiss
  is a plain form POST and a redirect. It was checked in a browser against
  the real handler with fake data.
- **Agent identity.** `agent-recommend` runs on image `native` with a
  ServiceAccount bound to no role: it reads no Kubernetes object.
- **Owed:** the kind e2e proof; posters on the cards (the ui has no TMDB
  artwork for a title outside the library); phase 2.

## 11. Collections from the library (2026-12-16)

Owner, 2026-12-16: "We should also allow creating Plex collections based on
the recommendations", then, choosing "In-library, per person": a
"Recommended for <name>" collection per person of the unwatched titles the
library already holds; and "We should allow *both* AI in-library
recommendation collections as well as import lists from library
recommendations. The import list side can optionally be made a collection
as well". This section is the in-library half; the import list is §12.

- **Candidates.** A similar title the library holds is no longer dropped:
  it is a candidate marked `inLibrary`. Every watched item the library
  holds is a source, even with no extended document or no similar titles,
  so what a person watched is never recommended to them from the library.
  Candidates are capped at 40 per *shelf*: a kind, in the library or not.
- **Ranking.** The agent ranks four shelves (movies, TV, then each kind's
  library titles), each its own request. The library shelves' system prompt
  says every candidate is in the person's library and unwatched by them.
  Picks carry `inLibrary` and the person's `username`.
- **Collections.** With `--recommend-collections`, the lease holder watches
  `clustarr-recommend`. For each person's picks it finds every library pick
  by its TMDB id (`lookup.External`), reads its Plex id from
  `status.metadata.externalIDs.plex`, and asks Plex which section holds it
  (`/library/all?guid=plex://<type>/<id>`, `Server.Section`). It applies one
  normal PlexCollection per section and item type under field manager
  `catalog-recommend`. The collection is titled "Recommended for <username>"
  and labelled `clustarr.io/origin: recommend` and
  `recommend.clustarr.io/account: <id>`. Its object name hashes the section
  title. A collection the picks no longer fill is deleted. Dismissed titles
  leave the collection at once. A Plex error fails that person before any
  deletion, so an outage never empties a collection. cluster-plex resolves
  the members through the provider's `/library/members` route (cluster-plex
  b9c79fa, clustarr 9fabe9ee0).
- **Visibility.** `--recommend-collections-promote` is a comma list of
  `libraryRecommended`, `home` and `friendsHome`. The chart default is
  `agents.recommend.collections: {enabled: false, promote:
  [libraryRecommended]}`. Every user of a section sees every person's
  collection in it; the title says whose it is.
- **Page.** `/recommended` shows the library picks under "In your library",
  with Dismiss and no Add. This was checked in a browser.

## 12. A recommendations import list, and any list's collection (2026-12-16)

This is the second half of the owner's ruling quoted in §11: "import lists
from library recommendations. The import list side can optionally be made a
collection as well".

- **`ImportList.spec.recommendations`** is a new list source.
  - It takes `users` (plex.tv usernames, matched without regard to case;
    empty means everyone) and `top` (1 to 12, default 3).
  - The import agent reads `clustarr-recommend` through
    `recommend.Store`, so a person's dismissals are left out. It then
    yields each person's best `top` picks of the kind that are not in the
    library, with their TMDB (and TVDB) ids (`pkg/importlist/picks`).
  - A title two people share is yielded once.
  - The source yields movies and series only. Its minimum refresh is 6 h.
  - Creating the list is the owner's approval. Nothing else adds a
    recommendation.
- **`ImportList.spec.collection`** (`title`, `summary`, `visibility`)
  works on any list that yields movies or series (a CEL rule).
  - The manager's `importlist-collection` controller
    (`app/import/controller/importlist/collection`) reads what each sync
    remembered (`importliststate.LoadItems`). It gets every remembered
    object that is in the library and places each in its Plex section.
  - It applies one normal PlexCollection per section and item type, under
    field manager `import-collection`. Each collection is titled with the
    list's name unless `title` is set.
  - Each collection is labelled `clustarr.io/origin: importlist` and
    `importlist.clustarr.io/uid`, and is owned by the list, so it goes
    with the list.
  - A status write (every sync) wakes the controller, and it also runs
    every 6 h. Removing the field deletes the collections.
  - Without `--plex-server-url` it keeps no collection and logs a warning.
- **Shared code.** `pkg/plex/collection` holds the shared parts:
  - `Placer` (section by `plex://` guid, found sections remembered for 6 h)
  - `Group` (members by shelf)
  - `Name`
  - `Set.Keep` (apply the declared collections, delete the rest of a
    labelled set)

  The recommendations keeper (§11) uses it too.
- **ui.** The ImportList form offers "Recommendations for Plex users" and
  a "Plex collection" group. In the form, the collection's title is its
  switch: the visibility checkboxes always decode to an object, so an
  untitled collection is dropped.
- **Rollout.** The ImportList CRD changed and must be applied before a
  manager that writes these fields.
