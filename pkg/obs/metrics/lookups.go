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

package metrics

var (
	// MetadataLookupsTotal counts the gateway's answers by how each ended:
	// a provider answered, the gateway's cache answered (cached), nobody
	// answered -- its limiter refused the call or a provider throttled it
	// (unanswered, Busy to the caller) -- or it failed. An unanswered
	// lookup changes nothing its caller stores and is not counted toward
	// an item's failures, so a provider that throttles for days is seen
	// here and nowhere else (ClustarrMetadataLookupsUnanswered).
	MetadataLookupsTotal = newCounterVec(
		"clustarr_metadata_lookups_total",
		"Metadata gateway requests, by verb, kind and outcome.",
		"verb", "kind", "outcome",
	)
	// MetadataArtistBatchesTotal counts the gateway's artist batches -- one
	// browse of every release an artist is credited on, filling the track
	// listing of each of its Albums -- by outcome: complete (the listings
	// were cached), partial (the browse was cut short at its page bound;
	// nothing cached, the Albums ask one group at a time) or failed (the
	// artist is batched again after a while).
	MetadataArtistBatchesTotal = newCounterVec(
		"clustarr_metadata_artist_batches_total",
		"Artist release batches the metadata gateway ran, by outcome.",
		"outcome",
	)
	// ListingRefreshKeptTotal counts the passes that kept an item's synced
	// listing over a lookup that did not succeed (rollup.KeptOverFailure),
	// by the item's kind and the failure's class: nothing is written for
	// one, so this is where it shows.
	ListingRefreshKeptTotal = newCounterVec(
		"clustarr_listing_refresh_kept_total",
		"Passes that kept a synced listing over a failed or unanswered lookup, by kind and reason.",
		"kind", "reason",
	)
)
