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

package recommend

// FarKey is the row key of Something different, in the memory's rows and in
// the picks record's Far.
const FarKey = "far"

// FarSource is one thing Something different answers (§5.8): a pool, or a
// lone seed, and the titles that may complement it. The harness forms it with
// no model (pkg/recommend/rows, Far) and shows it to the model, which names
// its ethos and chooses among its candidates.
type FarSource struct {
	// Key names the source within the turn: its pool's id.
	Key string `json:"key"`
	// Pool is the pool the source is; Seeds are its seeds' ids, at least
	// one.
	Pool  string   `json:"pool"`
	Seeds []string `json:"seeds"`
	// Candidates are the titles in the complement band of every seed, best
	// first.
	Candidates []string `json:"candidates"`
}
