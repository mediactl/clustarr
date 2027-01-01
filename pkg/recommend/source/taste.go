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
	"math"
	"slices"
	"strings"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// The numbers of a taste (the recommendation engine design, section 5.3,
// "Taste"). What the public liked together says two films are both well
// liked as loudly as it says they are alike: The Godfather's nearest are Star
// Wars and The Matrix. That is right for "more like this" and wrong for what
// a person's list is made from.
const (
	// TasteDiscount is the power of a suggestion's public likes its sum is
	// divided by.
	TasteDiscount = 0.5
	// TasteFamiliar is the power by which a positive the public likes more
	// than most of the library counts for less.
	TasteFamiliar = 0.5
	// TasteAlike is the content likeness at which a positive speaks for a
	// suggestion in full: the design's bar for two titles to count as alike.
	TasteAlike = 0.2
	// TasteUnalike is what is left of a positive's word for a suggestion
	// that is nothing like it.
	TasteUnalike = 0.1

	// discountFloor is the likes under which a title is discounted no less:
	// a sum over a handful of people is noise, and dividing it by little
	// would lift it to the top.
	discountFloor = 500
	// ratedVotes is the votes at which a community rating is half believed.
	ratedVotes = 300
)

// TasteOptions are DefaultOptions for a list of what a person would like.
func TasteOptions() Options {
	o := DefaultOptions()
	o.Discount, o.Familiar = TasteDiscount, TasteFamiliar
	o.Alike, o.Unalike, o.Audience = TasteAlike, TasteUnalike, true
	return o
}

// pairs says the options read a positive and a suggestion together.
func (o Options) pairs() bool { return o.Alike > 0 || o.Audience }

// discount is what a sum for a title of these public likes is multiplied by.
func (o Options) discount(likes uint32) float32 {
	if o.Discount == 0 {
		return 1
	}
	return float32(math.Pow(float64(max(likes, discountFloor)), -o.Discount))
}

// familiar is what a positive of these public likes counts for, middle being
// the likes of the library's middle title: 1 up to the middle and less above.
func (o Options) familiar(likes, middle uint32) float32 {
	if o.Familiar == 0 || likes <= middle || middle == 0 {
		return 1
	}
	return float32(math.Pow(float64(middle)/float64(likes), o.Familiar))
}

// Discounted is discount and familiar for a caller with its own tables
// (pkg/recommend/linear/lead).
func (o Options) Discounted(likes uint32) float32 { return o.discount(likes) }

// Familiarity is familiar for such a caller; see MiddleLikes.
func (o Options) Familiarity(likes, middle uint32) float32 { return o.familiar(likes, middle) }

// MiddleLikes is the public likes of the middle title of those of m that have
// any.
func MiddleLikes(m *linear.Model) uint32 {
	all := make([]uint32, 0, m.Len())
	for i := range m.Len() {
		if n := m.Likes(i); n > 0 {
			all = append(all, n)
		}
	}
	if len(all) == 0 {
		return 0
	}
	slices.Sort(all)
	return all[len(all)/2]
}

// audience is whom a title is for, as far as its record says.
type audience uint8

const (
	audienceUnknown audience = iota
	audienceFamily
	audienceAdult
)

// audienceOf reads a certification, whichever country's, and failing that the
// Family genre. Those between (PG, PG-13, 12) say neither.
func audienceOf(t *recommend.Title) audience {
	switch strings.ToUpper(strings.TrimSpace(t.Certification)) {
	case "R", "NC-17", "TV-MA", "18", "K-18", "Κ-18", "VM18", "III", "X", "R18+", "18+":
		return audienceAdult
	case "G", "U", "TP", "TV-G", "TV-Y", "TV-Y7", "AL", "0":
		return audienceFamily
	}
	if slices.Contains(t.Genres, "Family") {
		return audienceFamily
	}
	return audienceUnknown
}

// Speaks is how much of its word the positive at position i has for the title
// at position j, 0 to 1: none across a family film and an adults' one, all of
// it for a title as alike as Options.Alike, and between Options.Unalike and
// all of it under that. It is 1 in a model with no content table.
func (l *Library) Speaks(o Options, i, j int) float32 {
	if !o.pairs() {
		return 1
	}
	content, ok := l.model.Table(linear.Content)
	if !ok {
		return l.spoken(o, i, j, o.Alike)
	}
	// The table keeps a title's nearest alone, so the pair is read from
	// whichever of the two rows holds it.
	return l.spoken(o, i, j, max(weightIn(content, i, j), weightIn(content, j, i)))
}

func (l *Library) spoken(o Options, i, j int, alike float32) float32 {
	if a, b := l.audience[i], l.audience[j]; o.Audience && a != b && a != audienceUnknown && b != audienceUnknown {
		return 0
	}
	if o.Alike <= 0 || alike >= o.Alike {
		return 1
	}
	return o.Unalike + float32((1-o.Unalike)*(alike/o.Alike))
}

func weightIn(t *linear.Table, i, j int) float32 {
	idx, val := t.Row(i)
	for q, w := range val {
		if w == 0 {
			break
		}
		if idx[q] == uint32(j) {
			return w
		}
	}
	return 0
}

// tasteSums is linear.Model.Score with each term times Speaks. False with no
// such table.
func (l *Library) tasteSums(o Options, table string, positives []int, weights, out []float32) bool {
	t, ok := l.model.Table(table)
	if !ok {
		return false
	}
	for p, i := range positives {
		idx, val := t.Row(i)
		for q, j := range idx {
			if val[q] == 0 {
				break
			}
			out[j] += float32(weights[p]*val[q]) * l.Speaks(o, i, int(j))
		}
	}
	return true
}

// RatedUnder is how many points the community rates the title at position i
// under bar, as far as its votes are to be believed: 0 for one at the bar or
// over it, and for one with no rating, since nobody has called that poor.
func (l *Library) RatedUnder(i int, bar float32) float32 {
	t := &l.titles[i]
	if t.Votes <= 0 || t.Rating <= 0 {
		return 0
	}
	believed := float32(float64(t.Votes) / (float64(t.Votes) + ratedVotes))
	return believed * max(0, bar-float32(t.Rating))
}
