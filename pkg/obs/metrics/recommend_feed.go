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
	// RecommendFeedReadsTotal counts the manager's reads of Plex's
	// activity by outcome: quiet (nothing past the cursor), changed (a
	// person's record was rebuilt), repaired (everyone's was, as every six
	// hours) or failed.
	RecommendFeedReadsTotal = newCounterVec(
		"clustarr_recommend_feed_reads_total",
		"Reads of Plex's activity by the recommender's feed, by outcome.",
		"outcome",
	)
	// RecommendSignalEventsTotal counts what the feed found people did, by
	// what: played, finished, rated, unrated, marked, stopped or cleared;
	// arrived, a new season of a series they had watched through; and
	// wanted, a title newly on their Plex watchlist.
	RecommendSignalEventsTotal = newCounterVec(
		"clustarr_recommend_signal_events_total",
		"Things the recommender's feed found a person did, by what.",
		"what",
	)
)
