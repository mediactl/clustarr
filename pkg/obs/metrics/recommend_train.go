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
	// RecommendTrainsTotal counts a library's trainings by outcome: done,
	// refused (the join did not beat popularity, so the model that stood
	// stays) or failed.
	RecommendTrainsTotal = newCounterVec(
		"clustarr_recommend_trains_total",
		"Trainings of a library's recommendation model, by outcome.",
		"outcome",
	)
	// RecommendTrainSeconds is how long one stage of a training took.
	RecommendTrainSeconds = newHistogramVec(
		"clustarr_recommend_train_seconds",
		"Seconds one stage of a training took, by stage.",
		[]float64{.1, .5, 1, 5, 15, 30, 60, 120, 240, 480, 900},
		"stage",
	)
	// RecommendModelTitles is how many titles the last published model of a
	// kind holds.
	RecommendModelTitles = newGaugeVec(
		"clustarr_recommend_model_titles",
		"Titles in the last published recommendation model, by kind.",
		"kind",
	)
	// RecommendModelQuality is the last training's numbers on held-out public
	// people, published or refused.
	RecommendModelQuality = newGaugeVec(
		"clustarr_recommend_model_quality",
		"The last training's measures on held-out public people.",
		"model", "fold", "measure",
	)
)
