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

// Package wantedcron holds spec §6.1's wanted rules: what about an item is
// wanted (missing, or below its cutoff), and its per-item search backoff
// (>=6h gap, Attempts backoff 6h*2^n capped 7d).
//
// It once was the twelve-hourly sweep that listed the catalog and woke every
// due item; the ADR-0025 batch (C6) retired the sweep. A search is now due
// by the item key's own pass -- the search planner (app/catalog/searchplan)
// answers its next due, and the remediation loop's due index holds it -- and
// the first-time live donor budget is a token bucket the planner reads
// (searchplan.DonorBudget). The planner reads items through this package's
// Candidate, CandidateOf, Backoff and Eligible.
package wantedcron
