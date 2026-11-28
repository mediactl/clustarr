/*
Copyright 2026 The Clustarr Authors.

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU General Public License as published by
the Free Software Foundation, either version 3 of the License, or
(at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
GNU General Public License for more details.

You should have received a copy of the GNU General Public License
along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

// Package searchplan is the item key's search planner (ADR-0019 §7.3,
// §5.1, §5.4; §3.5 P1-P7, P11, P12): pure, it decides whether a searchable
// item is due a search, dispatches it under admission and pacing, and keeps
// its bookkeeping -- the per-item half of the wanted sweep the catalog
// agent's WantedScan expansion used to run.
//
// An item is due when it is searchable, monitored (an Episode's Series
// too), has a resolved profile, is wanted (missing or below its cutoff) and
// its backoff has elapsed (6 h · 2^n capped at 7 d and a spread by item,
// wantedcron.Due, the moment the plan returns as its Due meanwhile), or
// at once while a Failed or Blocklisted entry covering it asks a
// redownload (ruling R25). A search is IndexOnly once the item was searched
// before (P12, CLAUDE.md 2026-10-06: a pool of searches is never fired at
// an indexer in one burst); a live one reserves the namespace's pacing
// class first (records.SearchClass, 20/min by default), and every one is
// admitted through the dispatch ledger on catalog-search-normal. An audio
// donor search (P4) is due on its own backoff, and only DonorSearchesPerSweep
// first-time live ones per namespace per wantedcron period (DonorBudget).
//
// The record at the item's key answers the dispatch at its seq: Decide
// incorporates it -- answeredSeq, lastSearchedAt, the attempt counter
// unless no indexer was asked (P6): every one paced, or none to ask, no
// Indexer in the namespace yet or every one disabled, unprobed or in
// backoff (NoIndexer, smoke finding 7) -- and the item key's grab planner
// reads its candidates (grabplan, R7). A dispatch outstanding past Timeout
// closes without counting.
//
// An item added with searchForMissing false -- a Movie's searchForMovie, a
// Series', Comic's, Artist's or Author's flag for a child that was already
// out when the container was added (2026-11-10 design D10, D11; Sonarr's
// "search for missing episodes" unticked) -- is View.NoSearchOnAdd: while it
// has never been searched its automatic search is IndexOnly from the first,
// so no indexer is asked for it on add, and it waits for no automatic pack
// search of its season or volume, which SeasonFacts.FirstSearch does not
// count it toward. The RSS matcher, a BacklogSearch grant, a redownload and
// a person's search still reach the indexers for it, and once it has been
// searched the flag means nothing.
//
// No Indexer becoming Ready wakes an item still due its first live search
// (ruling, smoke finding 7). Its uncounted dispatch holds
// wantedcron.MinimumGap, as a paced one does, so a wake inside it would find
// nothing due; past it, the twelve-hourly sweep wakes every item still at
// zero attempts, which then searches live. A watch fanning an Indexer out
// to its namespace's never-searched items would List the namespace per event
// and enqueue a whole library at once (the map-function gotcha) to save at
// most one sweep period.
//
// DecideSeasons is the planner's second mode (Wave S, series search design
// §4): the Series key serves a person's series or season search -- a
// Search with grabBest on a series -- from status.seasonSearch, one request
// at a time and one season task in flight, each behind the namespace's
// live-search pace and admitted on catalog-search-high (SeasonDurable).
// Nothing here publishes an Episode search for a season: an Episode folds
// its season's answer into its lastSearchedAt and attempts once
// (View.SeasonAnsweredAt), so its next search is IndexOnly, and waits while
// its season is pending (View.SeasonPending).
package searchplan
