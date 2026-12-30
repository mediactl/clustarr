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

import "time"

// Class is a watched title's class in the ledger (the recommender design,
// 2026-12-16, §4.5), from its lasting pull.
type Class string

const (
	ClassLoved    Class = "loved"
	ClassLiked    Class = "liked"
	ClassWatched  Class = "watched"
	ClassSeen     Class = "seen"
	ClassDropped  Class = "dropped"
	ClassDisliked Class = "disliked"
	// ClassWanted is a title on their watchlist they have not touched: it
	// is weighed as a film finished once at 0.4 and has no role (the
	// personal collections design, 2026-12-30, §4.1).
	ClassWanted Class = "wanted"
)

// Role is what its weight lets a watched title do (§5.1).
type Role string

const (
	// RoleSeed heads a panel and pulls its pool's profile by its weight.
	RoleSeed Role = "seed"
	// RoleEdge is in its pool's profile at 0.2 and marks where it ends.
	RoleEdge Role = "edge"
	// RoleDislike joins no pool and pushes what resembles it down.
	RoleDislike Role = "dislike"
	// RoleNone is seen and nothing more: never recommended again.
	RoleNone Role = ""
)

// Neutral is the weight that is neither for nor against (§4.2).
const Neutral = 6.0

// Weighted is one title a person has touched, with its weight (§4.2 to
// §4.4): what pkg/recommend/taste makes of a signals entry.
type Weighted struct {
	ID string `json:"id"`
	// Weight is on Plex's 0 to 10, where 6 is neither; watches and a trend
	// can carry it past 10.
	Weight float64 `json:"weight"`
	// Confidence is how far the evidence can be trusted before age, 0 to 1,
	// the trend's part included. Lasting and Mood are it after each clock's
	// fade (§4.4).
	Confidence float64 `json:"confidence"`
	Lasting    float64 `json:"lasting"`
	Mood       float64 `json:"mood"`
	// Trend is §4.2's, 0 to 1: how much of the title's pool resembles it.
	Trend float64 `json:"trend,omitempty"`
	Class Class   `json:"class"`
	Role  Role    `json:"role,omitempty"`

	// Rated says the person rated it; Rating is theirs, Plex's 0 to 10.
	Rated   bool      `json:"rated,omitempty"`
	Rating  int32     `json:"rating,omitempty"`
	RatedAt time.Time `json:"ratedAt,omitzero"`
	FirstAt time.Time `json:"firstAt,omitzero"`
	LastAt  time.Time `json:"lastAt,omitzero"`
	Plays   int32     `json:"plays,omitempty"`
	// Finished says they watched it through: a film to its end, a series
	// to 80% of what the library held.
	Finished bool `json:"finished,omitempty"`
	// NewSeasonAt is when a season arrived after the last one they
	// watched, of a series they had watched to its end until then
	// (signals.Entry.NewSeasonAt); zero for none.
	NewSeasonAt time.Time `json:"newSeasonAt,omitzero"`
}

// Pull is how hard the title pulls on the lasting clock, for (above 0) or
// against: (weight - 6) x confidence (§4.2).
func (w Weighted) Pull() float64 { return (w.Weight - Neutral) * w.Lasting }

// MoodPull is Pull on the mood clock.
func (w Weighted) MoodPull() float64 { return (w.Weight - Neutral) * w.Mood }

// Member is one title of a pool.
type Member struct {
	ID   string `json:"id"`
	Role Role   `json:"role"`
	// Share is what the member counts for in the pool's profile (§5.1): a
	// seed's pull over 4, an edge 0.2.
	Share float64 `json:"share"`
	// Likeness is its mean likeness to the pool's other members.
	Likeness float64 `json:"likeness,omitempty"`
}

// Pool is watched titles that resemble each other, grouped (§5.3): one
// person's, of one kind, in one Plex library.
type Pool struct {
	// ID is "p1", "p2", ...: stable across the weekly repair.
	ID      string   `json:"id"`
	Section string   `json:"section"`
	Kind    Kind     `json:"kind"`
	Members []Member `json:"members"`
	// Weight and MoodWeight are §5.3's sum on each clock.
	Weight     float64 `json:"weight"`
	MoodWeight float64 `json:"moodWeight"`
	// Floor is the fit a neighbour must reach (§5.4): the mean fit of the
	// pool's edge titles, at least 0.30.
	Floor float64 `json:"floor"`
	// Trend says the pool's mood weight grew by a third in 30 days.
	Trend bool `json:"trend,omitempty"`
	// Name is the model's, for a pool's own panel; Ethos and EthosKeywords
	// are the model's reading of what the pool is about (§5.8). All three
	// are kept in the person's memory.
	Name          string   `json:"name,omitempty"`
	Ethos         string   `json:"ethos,omitempty"`
	EthosKeywords []string `json:"ethosKeywords,omitempty"`
}

// Seeds are the pool's seeds, in its members' order.
func (p Pool) Seeds() []string {
	var out []string
	for _, m := range p.Members {
		if m.Role == RoleSeed {
			out = append(out, m.ID)
		}
	}
	return out
}

// Scored is what a person is expected to make of a title they have not
// watched (§5.4).
type Scored struct {
	// Score is on the 0 to 10 of a weight: what the person made of the
	// watched titles it resembles. Confidence is the evidence behind it, 0
	// to 1. Affinity is that evidence with its direction, for (above 0) or
	// against: the sum of likeness x confidence x (weight - Neutral).
	// Steadied is what rows order by: the title's community rating moved
	// by the evidence, up where the person is for what it resembles and
	// down where they are against it.
	Score      float64 `json:"score"`
	Confidence float64 `json:"confidence"`
	Affinity   float64 `json:"affinity,omitempty"`
	Steadied   float64 `json:"steadied"`
}

// Band is what a title is to a pool (§5.8).
type Band string

const (
	BandNeighbour  Band = "neighbour"
	BandComplement Band = "complement"
	BandFar        Band = "far"
	BandRuledOut   Band = "ruled out"
)

// Taste is one person's taste worked out with no model: their weighted
// titles, their pools and the measures over them. pkg/recommend/profile
// builds it from the person's signals and the catalog; the rows, the MCP
// server's resources and the harness read it. An id is a TitleID.
type Taste interface {
	// Account is the person's plex.tv account id.
	Account() int64
	// Now is when the taste was worked out; every age is measured from it.
	Now() time.Time
	// Title is a title by id: the catalog's, or a provider's document read
	// for a title the server lacks.
	Title(id string) (Title, bool)
	// Candidates are the titles of kind in the Plex library section that
	// may be recommended to the person: on the server, playable by them,
	// not watched, marked or disliked by them, and not ruled out (§5.10's
	// filters, less the passed-over list, which is a row's own).
	Candidates(section string, kind Kind) []string
	// Watched is every title the person has touched, heaviest lasting pull
	// first.
	Watched() []Weighted
	// Weight is one watched title's; false for one they have not touched.
	Weight(id string) (Weighted, bool)
	// Pools are the person's pools of kind in section, heaviest first.
	Pools(section string, kind Kind) []Pool
	// Likeness and Surface are §5.2's measures between two titles, 0 to 1.
	Likeness(a, b string) float64
	Surface(a, b string) float64
	// Fit is §5.4's fit of a title to a pool.
	Fit(id string, p Pool) float64
	// Score is §5.4's score of a title.
	Score(id string) Scored
	// RuledOut says a title is more alike to a dislike than to any seed.
	RuledOut(id string) bool
	// Reasoned says a title has a reason in the person (§4.1): their record
	// moves its score up (Scored.Affinity > 0), or it matches one of their
	// declared likes (topics.Match on its genres and keywords).
	Reasoned(id string) bool
}
