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

package schema

import "github.com/mediactl/clustarr/pkg/recommend"

// RecommendTask is one recommended collection's question (spec 2026-12-16,
// §14): the manager hands the recommend agent the people's recent watching
// and their candidates from the library; the agent has the model choose
// among them and answers in clustarr-recommend under the collection's UID.
type RecommendTask struct {
	recommend.Task
}

// Schema implements Payload.
func (RecommendTask) Schema() string { return "catalog.RecommendTask.v1" }

// RecommendTurnTask is one person's turn with the model (the recommender
// design, 2026-12-16, §7.3, §8): the manager publishes it once the person
// has gone quiet after a play or a rating, weekly, and when a collection
// that names them changes. The agent reads the person's signals and the
// catalog, runs the turn's asks and answers in clustarr-recommend under
// each collection's UID.
type RecommendTurnTask struct {
	recommend.Turn
}

// Schema implements Payload.
func (RecommendTurnTask) Schema() string { return "catalog.RecommendTurnTask.v1" }

// RecommendSettleTask is one person's pools, Up next and panels formed
// again with no model (the recommender design, 2026-12-16, §5.9, §8),
// published at once on a play or a rating.
type RecommendSettleTask struct {
	recommend.Settle
}

// Schema implements Payload.
func (RecommendSettleTask) Schema() string { return "catalog.RecommendSettleTask.v1" }

// RecommendRatingsTask asks the recommend agent to hold one public ratings
// dataset as an object (ADR-0034, design §6.1): the manager publishes it while
// the object is missing or of another archive.
type RecommendRatingsTask struct {
	Dataset string `json:"dataset"`
}

// Schema implements Payload.
func (RecommendRatingsTask) Schema() string { return "catalog.RecommendRatingsTask.v1" }

// RecommendTrainTask asks the recommend agent to train one library's model
// (ADR-0034, design §6.2): the manager publishes it when the model is due
// (§6.5). The answer is the model object "linear.<library>" and its metadata.
type RecommendTrainTask struct {
	// Library is the Plex library, as recommend.Title.Section names it.
	Library string         `json:"library"`
	Kind    recommend.Kind `json:"kind"`
	// Dataset is the ratings dataset of the library's crowd tables, "" for a
	// model of the content table alone.
	Dataset string `json:"dataset,omitempty"`
	// Encoder makes the content table (§6.3), already resolved.
	Encoder string `json:"encoder"`
}

// Schema implements Payload.
func (RecommendTrainTask) Schema() string { return "catalog.RecommendTrainTask.v1" }

// RecommendSearchRequest asks the recommend agent which of the server's
// titles a description names (the library search design, 2026-12-31).
// Subject: clustarr.rpc.recommend.search. Its text is a person's: it is not
// logged, traced or kept.
type RecommendSearchRequest struct {
	Query string `json:"query"`
	// Kind keeps the titles of one kind; both when empty.
	Kind recommend.Kind `json:"kind,omitempty"`
	// Limit is the most titles answered.
	Limit int `json:"limit"`
}

// Schema implements Payload.
func (RecommendSearchRequest) Schema() string { return "recommend.SearchRequest.v1" }

// RecommendSearchResponse is the titles, the best first, each by its library
// item's kind and name.
type RecommendSearchResponse struct {
	Titles []RecommendSearchTitle `json:"titles,omitempty"`
}

// RecommendSearchTitle names a library item.
type RecommendSearchTitle struct {
	Kind recommend.Kind `json:"kind"`
	Name string         `json:"name"`
}

// Schema implements Payload.
func (RecommendSearchResponse) Schema() string { return "recommend.SearchResponse.v1" }
