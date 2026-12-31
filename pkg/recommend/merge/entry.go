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

package merge

import (
	"math"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// Entry is one title of a list, as section 7's record holds it. It holds ids
// and numbers, and nothing of a person's profile. Rank is the title's place;
// Score and Parts are the join's, and in a list dealt in turns (section 5.4
// step 6) Rank need not follow Score.
type Entry struct {
	ID         string    `json:"id"`
	Rank       int       `json:"rank"`
	Score      float64   `json:"score"`
	Confidence float64   `json:"confidence"`
	Parts      Parts     `json:"parts"`
	Because    []Because `json:"because"`
	// Evidence is how many of the person's titles have a term in the sum
	// Because is shared from.
	Evidence int `json:"evidence"`
	// Support is the public likes of the title, 0 with no row.
	Support uint32 `json:"support"`
	// Newer says the title came out after the model's dataset: a reserved
	// place may be its (Options.ReservedWindow).
	Newer bool `json:"newer,omitempty"`
}

// Parts are each source's scaled value and each crowd table's rank, 0 for a
// title not among a table's best.
type Parts struct {
	Crowd   float64 `json:"crowd"`
	Ease    int     `json:"ease"`
	Walk    int     `json:"walk"`
	Content float64 `json:"content"`
	Prior   float64 `json:"prior"`
}

// Because is one of the person's titles that carry a score.
type Because struct {
	ID    string  `json:"id"`
	Share float64 `json:"share"`
}

// The places a float keeps in a record.
const (
	valuePlaces = 1e4
	sharePlaces = 1e3
)

func round(v float64, places float64) float64 { return math.Round(v*places) / places }

// List is Order with what section 5.6 keeps of each title. A title of a
// Fallback list was placed by that order and not by the join, so it says only
// its score, its prior and its public likes: no crowd or content part, no
// because and no evidence.
func (m *Merger) List(in Input, s *Scratch) []Entry {
	o := &m.opts
	s.order = m.Order(in, s, s.order)
	model := m.lib.Model()
	v := s.values
	terms := make([]linear.Share, 0, len(v.Positives))
	spoken := make([]float32, len(v.RowWeights))
	out := make([]Entry, len(s.order))
	for at, p := range s.order {
		i := int(p)
		e := &out[at]
		*e = Entry{
			ID:      m.lib.TitleID(i),
			Rank:    at + 1,
			Score:   round(float64(s.scores[i]), valuePlaces),
			Parts:   Parts{Prior: round(float64(m.lib.PriorValue(i)), valuePlaces)},
			Because: []Because{},
			Support: model.Likes(i),
			Newer:   m.lib.Newer(i),
		}
		if in.Fallback == nil {
			e.Parts.Crowd, e.Parts.Content = round(float64(s.crowd[i]), valuePlaces), round(float64(s.content[i]), valuePlaces)
			e.Parts.Ease, e.Parts.Walk = int(v.EaseRank[i]), int(v.WalkRank[i])
		}
		if in.Fallback != nil {
			continue
		}
		// The crowd carries a title whose scaled value is above 0 and content
		// any other. One content has no term for, and the crowd has a value
		// for (the last of its best scales to 0), keeps the crowd's terms.
		terms = terms[:0]
		if s.crowd[i] > 0 {
			terms = m.crowdShares(i, v, spoken, terms)
		}
		if len(terms) == 0 {
			terms, _ = model.Shares(linear.Content, i, v.Positives, v.Weights, terms)
		}
		if len(terms) == 0 && v.Crowd[i] > 0 {
			terms = m.crowdShares(i, v, spoken, terms)
		}
		e.Evidence = len(terms)
		if e.Evidence > 0 {
			e.Confidence = round(float64(e.Evidence)/(float64(e.Evidence)+o.ConfidenceHalf), sharePlaces)
		}
		for _, t := range terms[:min(len(terms), o.BecauseMax)] {
			if t.Share < o.BecauseFloor {
				break
			}
			e.Because = append(e.Because, Because{ID: m.lib.TitleID(t.Position), Share: round(float64(t.Share), sharePlaces)})
		}
	}
	return out
}

// crowdShares are a title's terms in the EASE table, or in the walk's where
// EASE has none, each positive with the word it has for the title
// (source.Library.Speaks). spoken is room for one weight a positive.
func (m *Merger) crowdShares(i int, v source.Values, spoken []float32, dst []linear.Share) []linear.Share {
	for p, at := range v.WithRow {
		spoken[p] = v.RowWeights[p] * m.lib.Speaks(m.opts.Source, at, i)
	}
	model := m.lib.Model()
	dst, _ = model.Shares(linear.EASE, i, v.WithRow, spoken, dst)
	if len(dst) == 0 {
		dst, _ = model.Shares(linear.Walk, i, v.WithRow, spoken, dst)
	}
	return dst
}
