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

package profile

// Reasoned says a title has a reason in the person: their record moves its
// score up. WP4 of the personal collections plan completes it with the
// person's declared likes (topics.Match on the title's genres and keywords).
func (p *Profile) Reasoned(id string) bool { return p.Score(id).Affinity > 0 }
