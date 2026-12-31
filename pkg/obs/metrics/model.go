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
	// ModelRequestsTotal counts the requests a served model's engine
	// answered, for a completion or, of an embedding model, for vectors, by
	// outcome: ok, refused (the request was not one it could answer), busy
	// (too many were waiting), gone (the caller left) or failed.
	ModelRequestsTotal = newCounterVec(
		"clustarr_model_requests_total",
		"Requests a model's engine answered, by outcome.",
		"outcome",
	)
	// ModelTokensTotal counts the tokens of answered requests by kind:
	// prompt (decoded for the request), cached (of the prompt, already held
	// from an earlier request) and completion (written). An embedding
	// model's are all prompt.
	ModelTokensTotal = newCounterVec(
		"clustarr_model_tokens_total",
		"Tokens of the requests a model's engine answered, by kind.",
		"kind",
	)
	// ModelRequestSeconds is where an answered request's time went, by
	// phase: queued (waiting for a slot), prompt (decoding what of the
	// prompt was not held) and answer (writing it). An embedding model's
	// request has no answer phase: its decoding is prompt.
	ModelRequestSeconds = newHistogramVec(
		"clustarr_model_request_seconds",
		"Seconds of a model's answered request, by phase.",
		[]float64{0.05, 0.25, 1, 2.5, 5, 10, 30, 60, 120, 300, 600},
		"phase",
	)

	// ModelPhase is 1 for the phase a Model is in and 0 for the others. The
	// manager's model controller sets it and the three below.
	ModelPhase = newGaugeVec(
		"clustarr_model_phase",
		"1 for the phase a served model is in, 0 for the others.",
		"model", "phase",
	)
	// ModelHolds is how many callers need a Model now.
	ModelHolds = newGaugeVec(
		"clustarr_model_holds",
		"Callers that need a served model now.",
		"model",
	)
	// ModelWakesTotal counts wakes of a Model that was asleep, by what woke
	// it: hold (a caller needed it), foreseen (one was about to) or mode (it was set to stay awake).
	ModelWakesTotal = newCounterVec(
		"clustarr_model_wakes_total",
		"Times a served model was woken, by what woke it.",
		"model", "reason",
	)
	// ModelWakeSeconds is how long a Model took from Waking to Ready.
	ModelWakeSeconds = newHistogramVec(
		"clustarr_model_wake_seconds",
		"Seconds a served model took to become ready once woken.",
		[]float64{5, 10, 20, 30, 45, 60, 90, 120, 180, 300, 600, 1800},
		"model",
	)
)
