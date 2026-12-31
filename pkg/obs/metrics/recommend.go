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
	// RecommendPassesTotal counts the manager's recommendation passes by
	// outcome (ok or failed): each writes every managed person's history, for
	// the llm import lists, from the signals records.
	RecommendPassesTotal = newCounterVec(
		"clustarr_recommend_passes_total",
		"Recommendation passes the manager ran, by outcome.",
		"outcome",
	)

	// RecommendTurnsTotal counts a person's turns with the model by kind
	// (update, rebuild) and outcome: done, fallback (the model could not
	// answer on the last delivery, so a shelf stands or was topped up in
	// score order), thin (the person has too little history for the model:
	// every shelf is the row's own window, no request made), partial (some shelves were made and some not) or failed.
	RecommendTurnsTotal = newCounterVec(
		"clustarr_recommend_turns_total",
		"Recommend turns the agent ran, by kind and outcome.",
		"kind", "outcome",
	)
	// RecommendAskSeconds is how long one ask of a turn took, by ask (top,
	// near, far).
	RecommendAskSeconds = newHistogramVec(
		"clustarr_recommend_ask_seconds",
		"Seconds one ask of a recommend turn took, by ask.",
		[]float64{5, 15, 30, 60, 120, 240, 480, 900},
		"ask",
	)
	// RecommendToolCallsTotal counts the model's tool calls by tool and
	// outcome (ok, cached, refused when over the ask's budget, error).
	RecommendToolCallsTotal = newCounterVec(
		"clustarr_recommend_tool_calls_total",
		"Tool calls the recommend model made, by tool and outcome.",
		"tool", "outcome",
	)
	// RecommendTokensTotal counts tokens the model was sent (prompt) and
	// wrote (completion).
	RecommendTokensTotal = newCounterVec(
		"clustarr_recommend_tokens_total",
		"Tokens the recommend model read (prompt) and wrote (completion).",
		"direction",
	)
	// RecommendPicksTotal counts verified picks by where the model first saw
	// them (window, or the tool's name).
	RecommendPicksTotal = newCounterVec(
		"clustarr_recommend_picks_total",
		"Picks the recommend turns kept, by where the model first saw them.",
		"source",
	)
	// RecommendPicksWatchedTotal counts the titles that stood on a person's
	// row and were found watched, and removed, by row (top, next, panel,
	// far) and by the source of the list the pick was taken from (join,
	// declared, arrivals, popular, or none for a pick from no list).
	RecommendPicksWatchedTotal = newCounterVec(
		"clustarr_recommend_picks_watched_total",
		"Picks found watched and taken off their row, by row and list source.",
		"row", "source",
	)
	// RecommendPicksIgnoredTotal counts the picks that left a row as ignored
	// (on it for six weeks while the person finished other things), by row
	// and list source.
	RecommendPicksIgnoredTotal = newCounterVec(
		"clustarr_recommend_picks_ignored_total",
		"Picks that left their row as ignored, by row and list source.",
		"row", "source",
	)
	// RecommendListSeconds is how long one person's list of one library took
	// to build and to write.
	RecommendListSeconds = newHistogramVec(
		"clustarr_recommend_list_seconds",
		"Seconds building and writing one person's list of a library took.",
		[]float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10},
	)
	// RecommendPacketMoves is how many places each title of a packet's head
	// stood from where the engine had it, in each answer of the model's
	// (ADR-0034, design section 8).
	RecommendPacketMoves = newHistogramVec(
		"clustarr_recommend_packet_moves",
		"Places a title moved in the model's answer to a packet.",
		[]float64{0, 1, 2, 4, 6, 8},
	)
	// RecommendDueTotal counts the tasks the manager published for people:
	// turn (update or rebuild), settle, packet, and skipped (a weekly rebuild left
	// unmade because nothing changed).
	RecommendDueTotal = newCounterVec(
		"clustarr_recommend_due_total",
		"Recommend tasks the manager published for people, by kind.",
		"kind",
	)
	// RecommendCatalogTitles is how many titles the catalog pass last
	// wrote, by kind.
	RecommendCatalogTitles = newGaugeVec(
		"clustarr_recommend_catalog_titles",
		"Titles in the recommend catalog, by kind.",
		"kind",
	)
)
