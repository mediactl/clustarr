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

package source

import "github.com/mediactl/clustarr/pkg/recommend/topics"

// MatchDeclared writes into out which of the library's titles match one of
// the person's declared likes, and says whether any does. It is the matching
// the profile uses (topics.Match on a title's genres and keywords). The likes
// are part of a person's profile: nothing here logs or returns them.
func (l *Library) MatchDeclared(likes []string, out []bool) bool {
	l.mustFit(len(out))
	clear(out)
	found := false
	if len(likes) == 0 {
		return false
	}
	for i := range out {
		if !l.has[i] {
			continue
		}
		for _, like := range likes {
			if topics.Match(like, l.titles[i].Genres, l.titles[i].Keywords) {
				out[i], found = true, true
				break
			}
		}
	}
	return found
}

// The orderings below serve a person the other sources cannot. Each writes a
// value of 0 or more for a title it lists and -1 for one it does not.

// DeclaredOrder lists the candidates that match a declared like, by community
// rating: the fallback of a person under the evidence gate. A nil declared
// matches nothing.
func (l *Library) DeclaredOrder(declared, candidates []bool, out []float32) {
	if declared != nil {
		l.mustFit(len(declared))
	}
	l.list(candidates, out, func(i int) float32 {
		if declared == nil || !declared[i] {
			return -1
		}
		return (1 + l.rating[i]) / 11
	})
}

// ArrivalsOrder lists the candidates, the newest in the library first: the
// latest addition of the library is 1, and a title with no date 0.
func (l *Library) ArrivalsOrder(candidates []bool, out []float32) {
	l.list(candidates, out, func(i int) float32 { return l.arrival[i] })
}

// PopularOrder lists the candidates by the prior alone.
func (l *Library) PopularOrder(candidates []bool, out []float32) {
	l.list(candidates, out, l.PriorValue)
}

func (l *Library) list(candidates []bool, out []float32, value func(int) float32) {
	l.mustFit(len(out))
	l.mustFit(len(candidates))
	for i, ok := range candidates {
		out[i] = -1
		if ok {
			out[i] = value(i)
		}
	}
}

func (l *Library) mustFit(n int) {
	if n != l.Len() {
		panic("source: a slice is not Len long")
	}
}
