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

package xmltv

import "slices"

// tidy leaves each moment of one channel's listings to one programme: the
// listings in start order, without a programme that ends no later than it
// starts, with the first listed of two that start together, and each
// programme ending where the next begins when its source runs it past
// that. A source's listings are not that clean (talos, 2026-12-16: a
// free channel's guide listed an episode twice at one start, once with no
// length; a network's ran one two-hour block an hour into the next; a
// sports feed's replay ended a minute after the next game began), and a
// guide grid draws every one of them: two rows at one time, or a
// programme under the next.
//
// ps is the caller's own slice; the programmes' Inner is not touched.
func tidy(ps []Programme) []Programme {
	ps = slices.DeleteFunc(ps, func(p Programme) bool { return !p.Stop.After(p.Start) })
	slices.SortStableFunc(ps, func(a, b Programme) int { return a.Start.Compare(b.Start) })
	out := ps[:0]
	for _, p := range ps {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if p.Start.Equal(last.Start) {
				continue
			}
			if last.Stop.After(p.Start) {
				last.Stop = p.Start
			}
		}
		out = append(out, p)
	}
	return out
}
