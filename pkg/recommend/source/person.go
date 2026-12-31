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

import (
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// History is the count of what a list was made from (section 7's "history").
type History struct {
	Positive int `json:"positive"`
	WithRow  int `json:"withRow"`
	Negative int `json:"negative"`
}

// PersonFrom turns a person's taste into positions: watched is their
// recommend.Taste.Watched, candidates its Candidates for the library's
// section and kind, and likes their declared likes. A title of another kind,
// or one the model does not hold, is not a positive; History counts the
// positives the model holds and every negative of the library's kind.
func (l *Library) PersonFrom(watched []recommend.Weighted, candidates, likes []string) (Person, History) {
	p := Person{Candidates: make([]bool, l.Len())}
	var h History
	for _, w := range watched {
		switch w.Class {
		case recommend.ClassLoved, recommend.ClassLiked, recommend.ClassWatched, recommend.ClassWanted:
			if i, ok := l.Position(w.ID); ok {
				p.Positives = append(p.Positives, i)
			}
		case recommend.ClassDisliked, recommend.ClassDropped:
			if kind, _, ok := recommend.ParseTitleID(w.ID); ok && kind == l.kind {
				h.Negative++
			}
		}
	}
	slices.Sort(p.Positives)
	p.Positives = slices.Compact(p.Positives)
	h.Positive = len(p.Positives)
	for _, i := range p.Positives {
		if l.HasRow(i) {
			h.WithRow++
		}
	}
	for _, id := range candidates {
		if i, ok := l.Position(id); ok {
			p.Candidates[i] = true
		}
	}
	if len(likes) > 0 {
		m := make([]bool, l.Len())
		if l.MatchDeclared(likes, m) {
			p.Declared = m
		}
	}
	return p, h
}
