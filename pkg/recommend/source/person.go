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
	"cmp"
	"slices"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// History is the count of what a list was made from (section 7's "history").
type History struct {
	Positive int `json:"positive"`
	WithRow  int `json:"withRow"`
	Negative int `json:"negative"`
}

// The weights of a positive title (the recommendation engine design, section
// 5.1, "Weights (2026-12-31)"; section 9, experiment 3): the product of one for
// its class and one for its place among the person's positives.
const (
	// LovedWeight is a loved title's; any other positive's is 1.
	LovedWeight = 2
	// OldestWeight is the place weight of the positive touched longest ago;
	// the newest's is 1 and those between fall in a line.
	OldestWeight = 0.5
)

// PersonFrom turns a person's taste into positions: watched is their
// recommend.Taste.Watched, candidates its Candidates for the library's
// section and kind, and likes their declared likes. A title of another kind,
// or one the model does not hold, is not a positive; History counts the
// positives the model holds and every negative of the library's kind.
//
// The engine's three sets (the recommendation engine design, section 5.1):
// positive is loved, liked, watched or wanted, and also a title the ledger
// calls seen that they finished or marked as watched and have not rated, so
// that a play counts however far the ledger's confidence in it has faded;
// negative is disliked or dropped; everything else is read. A positive counts
// once in History, whatever its age.
//
// Person.Weights is section 5.1's: LovedWeight for a loved title, times the
// place weight. A title was last touched at the later of its LastAt (the
// latest play or mark) and RatedAt. One with neither, which a title only
// wanted is, and a mark Plex gave no time for, takes the oldest place. Titles
// touched at the same moment take their places in order of TMDB id.
func (l *Library) PersonFrom(watched []recommend.Weighted, candidates, likes []string) (Person, History) {
	p := Person{Candidates: make([]bool, l.Len())}
	var h History
	liked := make([]touched, 0, len(watched))
	for _, w := range watched {
		switch {
		case positive(w):
			if i, ok := l.Position(w.ID); ok {
				liked = append(liked, touched{i, w.Class == recommend.ClassLoved, lastTouch(w)})
			}
		case w.Class == recommend.ClassDisliked || w.Class == recommend.ClassDropped:
			if kind, _, ok := recommend.ParseTitleID(w.ID); ok && kind == l.kind {
				h.Negative++
			}
		}
	}
	p.Positives, p.Weights = weigh(liked)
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

func positive(w recommend.Weighted) bool {
	switch w.Class {
	case recommend.ClassLoved, recommend.ClassLiked, recommend.ClassWatched, recommend.ClassWanted:
		return true
	case recommend.ClassSeen:
		return w.Finished && !w.Rated
	}
	return false
}

// touched is one positive before it is weighed: its position, whether it is
// loved and when it was last touched, zero for never.
type touched struct {
	position int
	loved    bool
	at       time.Time
}

func lastTouch(w recommend.Weighted) time.Time {
	if w.RatedAt.After(w.LastAt) {
		return w.RatedAt
	}
	return w.LastAt
}

// weigh is the positives' positions, ascending and each once, and their
// weights. A position named twice is loved if either says so, and was touched
// at the later time.
func weigh(liked []touched) ([]int, []float32) {
	if len(liked) == 0 {
		return nil, nil
	}
	slices.SortFunc(liked, func(a, b touched) int { return cmp.Compare(a.position, b.position) })
	n := 1
	for _, t := range liked[1:] {
		last := &liked[n-1]
		if t.position != last.position {
			liked[n] = t
			n++
			continue
		}
		last.loved = last.loved || t.loved
		if t.at.After(last.at) {
			last.at = t.at
		}
	}
	liked = liked[:n]
	positions, weights := make([]int, n), make([]float32, n)
	// Oldest first; a zero time sorts before every other.
	order := make([]int, n)
	for k := range order {
		order[k] = k
	}
	slices.SortStableFunc(order, func(a, b int) int { return liked[a].at.Compare(liked[b].at) })
	for place, k := range order {
		w := float32(1)
		switch {
		case n == 1:
		case liked[k].at.IsZero():
			w = OldestWeight
		default:
			w = OldestWeight + (1-OldestWeight)*float32(place)/float32(n-1)
		}
		if liked[k].loved {
			w *= LovedWeight
		}
		positions[k], weights[k] = liked[k].position, w
	}
	return positions, weights
}
