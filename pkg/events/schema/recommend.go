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
