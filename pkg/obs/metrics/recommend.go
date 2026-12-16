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
	// RecommendBuildsTotal counts the recommend agent's answers to the
	// recommended collections' questions by outcome:
	// ranked (the model chose and explained), fallback (the model could not
	// be asked on the last delivery, so the candidates went out in score
	// order) or failed (a delivery that will be retried, or a write that
	// failed).
	RecommendBuildsTotal = newCounterVec(
		"clustarr_recommend_builds_total",
		"Recommendation builds by the recommend agent, by outcome.",
		"outcome",
	)
	// RecommendLLMSeconds is how long one ranking took the model, by how it
	// ended (ok or error).
	RecommendLLMSeconds = newHistogramVec(
		"clustarr_recommend_llm_seconds",
		"Seconds one model ranking took, by outcome.",
		[]float64{1, 5, 15, 30, 60, 120, 300},
		"outcome",
	)
	// RecommendPassesTotal counts the manager's recommendation passes by
	// outcome (ok or failed), and RecommendTasksTotal the questions the
	// recommended collections' keeper queued.
	RecommendPassesTotal = newCounterVec(
		"clustarr_recommend_passes_total",
		"Recommendation passes the manager ran, by outcome.",
		"outcome",
	)
	RecommendTasksTotal = newCounterVec(
		"clustarr_recommend_tasks_total",
		"Recommended collections' questions the manager queued for the recommend agent.",
	)
)
