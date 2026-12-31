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

// Package linear is a library's recommendation model in memory and on disk
// (ADR-0034; docs/superpowers/specs/2026-12-30-recommendation-engine-design.md
// §6.2): the titles, how many public people liked each, and named tables of
// item-to-item weights. It loads and checks the flat file, scores a history
// against a table and splits a score into the shares of the history.
//
// The trainers are its children: gram counts, walk and ease make the rows.
//
// A position is a title's place in the model's ascending TMDB ids. Row i of
// a table holds what title i gives to others: a person's value for title j
// is the sum, over their positives i, of row i's weight at j.
package linear
