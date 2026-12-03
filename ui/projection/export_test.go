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

package projection

// Rounds is how many rounds p has completed, for the tests of when a round
// runs.
func Rounds(p *Projection) int64 { return p.rounds.Load() }

// Built is the rounds p's grab rows and dashboard were last built for, 0
// for never.
func Built(p *Projection) (rows, dashboard int64) {
	p.dashMu.Lock()
	defer p.dashMu.Unlock()
	p.rowsMu.Lock()
	defer p.rowsMu.Unlock()
	return p.rowsRound, p.dashRound
}
