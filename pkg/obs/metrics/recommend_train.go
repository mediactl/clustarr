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
	// RecommendLeads is how many titles the last published leads file holds.
	RecommendLeads = newGaugeVec(
		"clustarr_recommend_leads",
		"Titles in the last published leads file, by kind.",
		"kind",
	)
	// RecommendLeadFailuresTotal counts the trainings whose model was published
	// and whose leads file was not.
	RecommendLeadFailuresTotal = newCounterVec(
		"clustarr_recommend_lead_failures_total",
		"Trainings that published a model and no leads file, by kind.",
		"kind",
	)
	// RecommendWantsTotal counts the titles newly put on a person's wants, by
	// what found them: the crowd or the provider's lists.
	RecommendWantsTotal = newCounterVec(
		"clustarr_recommend_wants_total",
		"Titles newly put on a person's wants, by source.",
		"source",
	)
	// RecommendModelQuality is the last training's numbers on held-out public
	// people, published or refused.
	RecommendModelQuality = newGaugeVec(
		"clustarr_recommend_model_quality",
		"The last training's measures on held-out public people.",
		"model", "fold", "measure",
	)
	// RecommendEmbedsTotal counts the cards encoder's work (ADR-0034): done
	// and failed are cards asked of the embeddings endpoint that got a vector
	// or none, facts is a training whose content table was made by the facts
	// encoder instead.
	RecommendEmbedsTotal = newCounterVec(
		"clustarr_recommend_embeds_total",
		"Cards embedded or not, and trainings that fell back to facts, by outcome.",
		"outcome",
	)
	// RecommendSearchesTotal counts the descriptions the library search was
	// asked, by what answered: both words and vectors, words alone where
	// vectors were wanted and not to be had or not wanted, or failed.
	RecommendSearchesTotal = newCounterVec(
		"clustarr_recommend_searches_total",
		"Library searches by description, by what answered.",
		"by",
	)
	// RecommendEmbedSeconds is how long one request to the embeddings endpoint
	// took.
	RecommendEmbedSeconds = newHistogramVec(
		"clustarr_recommend_embed_seconds",
		"Seconds one request to the embeddings endpoint took.",
		[]float64{.1, .25, .5, 1, 2.5, 5, 10, 20, 40, 80},
	)
)
