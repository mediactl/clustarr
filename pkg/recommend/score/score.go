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

// Package score is what a person is expected to make of a title they have
// not watched (the recommender design, 2026-12-16, §5.4): a score from the
// watched titles it resembles, the confidence behind it, the title's
// community rating moved by the two, and the test for a title ruled out.
//
// The steadied score was first the score pulled back to the community
// rating where the evidence was thin: b + (score - b) x confidence. A film
// finished once weighs 7, so a title alike to three of them and rated 8.2 by
// everyone read lower than one alike to nothing and rated the same, and the
// more it resembled what the person watched the lower it fell. On talos,
// 2026-12-29, the order that gave followed the community rating (rank
// correlation 0.94 to 0.99) and ran against the evidence; of one person's 60
// best films 52 resembled nothing they had watched. Now the community
// rating is where a title starts and the evidence moves it by what the
// person made of its neighbours against Neutral: for, up; against, down.
package score

import (
	"math"
	"sort"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// §5.4's numbers.
const (
	// Window is how many of the most alike watched titles are read.
	Window = 20
	// MinLikeness is the least likeness a watched title counts at.
	MinLikeness = 0.2
	// ConfidenceHalf is E at which confidence is a half: E / (E + 1.5).
	ConfidenceHalf = 1.5
	// RuledOutAt is the likeness to a dislike that can rule a title out.
	RuledOutAt = 0.6
	// Gain is how far the evidence moves a title from its community
	// rating: at full confidence, Gain x (score - Neutral). A person's own
	// record counts for more than everyone's rating once there is any of it.
	Gain = 2.0
)

// What a person's declared profile adds to a title's steadied score
// (the personal collections design, 2026-12-30, §4.1, §4.3): a like the title
// matches, and a title of the years the person was eight to twenty-five.
const (
	LikeLift  = 0.6
	YouthLift = 0.2
	YouthFrom = 8
	YouthTo   = 25
)

// The community rating is steadied by its votes with a Bayesian mean:
// (votes x rating + RatingPriorVotes x RatingPriorMean) / (votes +
// RatingPriorVotes). The design names no formula; these are the usual
// shape, with a prior of an average title and the weight of 300 votes.
const (
	RatingPriorMean  = 6.5
	RatingPriorVotes = 300.0
)

// Community is a title's community rating, 0 to 10, steadied by its votes:
// a rating with few votes stays near the average title's. A title with no
// votes is the average.
func Community(rating float64, votes int64) float64 {
	if votes <= 0 || rating <= 0 {
		return RatingPriorMean
	}
	v := float64(votes)
	return (v*rating + RatingPriorVotes*RatingPriorMean) / (v + RatingPriorVotes)
}

// Near is a watched title's reading of a candidate: how alike they are, and
// what the person made of it, with the evidence behind that.
type Near struct {
	Likeness   float64
	Weight     float64
	Confidence float64
}

// Compute is §5.4's score of a candidate from the watched titles near it
// (those under MinLikeness are ignored; only the Window most alike are
// read) and the steadied community rating b.
//
//	score      = sum(likeness x confidence x weight) / sum(likeness x confidence)
//	confidence = E / (E + 1.5), E = sum(likeness x confidence)
//	affinity   = sum(likeness x confidence x (weight - Neutral))
//	steadied   = b + Gain x confidence x (score - Neutral)
//	           = b + Gain x affinity / (E + 1.5)
//
// With nothing near, the score is b, the confidence and the affinity 0 and
// the steadied score b.
func Compute(near []Near, b float64) recommend.Scored {
	use := make([]Near, 0, len(near))
	for _, n := range near {
		if n.Likeness >= MinLikeness && n.Confidence > 0 {
			use = append(use, n)
		}
	}
	sort.SliceStable(use, func(i, j int) bool { return use[i].Likeness > use[j].Likeness })
	if len(use) > Window {
		use = use[:Window]
	}
	var e, num, aff float64
	for _, n := range use {
		w := n.Likeness * n.Confidence
		e += w
		num += w * n.Weight
		aff += w * (n.Weight - recommend.Neutral)
	}
	if e <= 0 {
		return recommend.Scored{Score: b, Steadied: b}
	}
	s := num / e
	c := e / (e + ConfidenceHalf)
	return recommend.Scored{Score: s, Confidence: c, Affinity: aff, Steadied: b + Gain*aff/(e+ConfidenceHalf)}
}

// Lift adds a declared like's and a youth's lift to the steadied score only:
// the score, the confidence and the affinity are what the record says, and a
// like is not a record.
func Lift(s recommend.Scored, liked, youth bool) recommend.Scored {
	if liked {
		s.Steadied += LikeLift
	}
	if youth {
		s.Steadied += YouthLift
	}
	return s
}

// RuledOut says a candidate is more alike to a dislike, at RuledOutAt or
// more, than to any seed. dislikes are the rated dislikes only; seeds every
// seed of the person.
func RuledOut(c string, like func(a, b string) float64, dislikes []string, seeds []string) bool {
	var worst float64
	for _, d := range dislikes {
		if d == c {
			continue
		}
		worst = math.Max(worst, like(c, d))
	}
	if worst < RuledOutAt {
		return false
	}
	for _, s := range seeds {
		if s != c && like(c, s) >= worst {
			return false
		}
	}
	return true
}
