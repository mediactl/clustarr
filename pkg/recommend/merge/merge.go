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

// Package merge joins the sources into a person's list (ADR-0034; the
// recommendation engine design, sections 5.4 to 5.6): it scales them, joins
// them by score, caps a franchise, keeps places for titles newer than the
// dataset, cuts the list, deals one with no crowd model in turns over the
// person's taste groups and says of each title what it kept.
//
// Scores is the join alone, for the evaluation harness; Order is the whole
// list as positions; List is Order with what section 5.6 keeps.
package merge

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/merge/group"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// The defaults of sections 5.4 to 5.6.
const (
	// DefaultCrowdWeight and DefaultContentWeight join a title with a row.
	DefaultCrowdWeight   = 0.9
	DefaultContentWeight = 0.1
	// DefaultPriorWeight and DefaultPriorContentWeight join a title the crowd
	// cannot speak for.
	DefaultPriorWeight        = 0.85
	DefaultPriorContentWeight = 0.15
	// DefaultColdScale is what such a title's score is multiplied by in the
	// list of a person the crowd does serve.
	DefaultColdScale = 0.5
	// DefaultDeclaredBonus is a declared like's.
	DefaultDeclaredBonus = 0.05
	// DefaultScaleDepth is the candidate that scales to 0.
	DefaultScaleDepth = 200
	// No more than DefaultFranchiseMax titles of a franchise in any
	// DefaultFranchiseWindow consecutive places.
	DefaultFranchiseMax    = 2
	DefaultFranchiseWindow = 10
	// DefaultCut is the length of a list.
	DefaultCut = 200
	// Each of the first DefaultReservedWindows runs of DefaultReservedWindow
	// places holds a title newer than the dataset.
	DefaultReservedWindow  = 10
	DefaultReservedWindows = 2
	// A list entry names at most DefaultBecauseMax titles of at least
	// DefaultBecauseFloor of the score's terms.
	DefaultBecauseMax   = 3
	DefaultBecauseFloor = 0.10
	// DefaultConfidenceHalf is the evidence at which confidence is one half.
	DefaultConfidenceHalf = 3
	// A list with no crowd model, of a person with DefaultTurnsMin positives
	// or more, has its first DefaultTurns places dealt in turns over their
	// taste groups (section 5.4 step 6).
	DefaultTurns    = 50
	DefaultTurnsMin = 6
)

// Options are every number of the join. A zero is a zero, not a default:
// start from DefaultOptions.
type Options struct {
	Source             source.Options `json:"source"`
	CrowdWeight        float32        `json:"crowdWeight"`
	ContentWeight      float32        `json:"contentWeight"`
	PriorWeight        float32        `json:"priorWeight"`
	PriorContentWeight float32        `json:"priorContentWeight"`
	ColdScale          float32        `json:"coldScale"`
	// ColdPriorWeight and ColdContentWeight join a title the crowd cannot
	// speak for in the list of a person it does serve; both 0 are PriorWeight
	// and PriorContentWeight.
	ColdPriorWeight   float32 `json:"coldPriorWeight,omitempty"`
	ColdContentWeight float32 `json:"coldContentWeight,omitempty"`
	// PoorBar, PoorSlope and PoorMost mark a poorly rated title down: for each
	// point its community rating is under the bar its score loses the slope's
	// share, and never more than the most. A slope of 0 reads no rating.
	PoorBar         float32 `json:"poorBar,omitempty"`
	PoorSlope       float32 `json:"poorSlope,omitempty"`
	PoorMost        float32 `json:"poorMost,omitempty"`
	DeclaredBonus   float32 `json:"declaredBonus"`
	ScaleDepth      int     `json:"scaleDepth"`
	FranchiseMax    int     `json:"franchiseMax"`    // 0: no cap
	FranchiseWindow int     `json:"franchiseWindow"` // 0: no cap
	Cut             int     `json:"cut"`
	ReservedWindow  int     `json:"reservedWindow"`
	ReservedWindows int     `json:"reservedWindows"` // 0: no places kept
	BecauseMax      int     `json:"becauseMax"`
	BecauseFloor    float32 `json:"becauseFloor"`
	ConfidenceHalf  float64 `json:"confidenceHalf"`
	Turns           int     `json:"turns"` // 0: no turns
	TurnsMin        int     `json:"turnsMin"`
}

// DefaultOptions are the design's.
func DefaultOptions() Options {
	return Options{
		Source:      source.DefaultOptions(),
		CrowdWeight: DefaultCrowdWeight, ContentWeight: DefaultContentWeight,
		PriorWeight: DefaultPriorWeight, PriorContentWeight: DefaultPriorContentWeight,
		ColdScale: DefaultColdScale, DeclaredBonus: DefaultDeclaredBonus,
		ScaleDepth: DefaultScaleDepth, FranchiseMax: DefaultFranchiseMax,
		FranchiseWindow: DefaultFranchiseWindow, Cut: DefaultCut,
		ReservedWindow: DefaultReservedWindow, ReservedWindows: DefaultReservedWindows,
		BecauseMax: DefaultBecauseMax, BecauseFloor: DefaultBecauseFloor,
		ConfidenceHalf: DefaultConfidenceHalf,
		Turns:          DefaultTurns, TurnsMin: DefaultTurnsMin,
	}
}

// The join of a title the crowd cannot speak for, in a taste's list: what it
// is comes before how many voted for it.
const (
	TasteColdPriorWeight   = 0.3
	TasteColdContentWeight = 0.7
)

// What a poor community rating costs a title in a taste's list: a fifth of its
// score for each point under 7, and no more than three tenths, so that a weak
// film which fits falls behind a good one that fits about as well and is not
// removed.
const (
	TastePoorBar   = 7.0
	TastePoorSlope = 0.2
	TastePoorMost  = 0.3
)

// TasteOptions are what a person's list is made with: DefaultOptions over
// source.TasteOptions. A model is measured with DefaultOptions, since the
// measure asks which of the public's favourites a person also liked.
func TasteOptions() Options {
	o := DefaultOptions()
	o.Source = source.TasteOptions()
	o.ColdPriorWeight, o.ColdContentWeight = TasteColdPriorWeight, TasteColdContentWeight
	o.PoorBar, o.PoorSlope, o.PoorMost = TastePoorBar, TastePoorSlope, TastePoorMost
	return o
}

// Digest is the configuration digest of section 6.5: the sources, the weights
// of section 5.1 and every number of the join.
func (o Options) Digest() string {
	// A struct of numbers and names marshals in field order and cannot fail.
	b, err := json.Marshal(struct {
		Sources []string   `json:"sources"`
		Options Options    `json:"options"`
		Weights [2]float64 `json:"weights"`
		Groups  int        `json:"groups"`
	}{source.Names(), o, [2]float64{source.LovedWeight, source.OldestWeight}, group.Max})
	if err != nil {
		panic("merge: " + err.Error())
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Merger makes the lists of one library. It does not change and is safe for
// any number of goroutines, each with its own Scratch.
type Merger struct {
	lib  *source.Library
	opts Options
}

// New is a Merger of the library.
func New(lib *source.Library, o Options) *Merger { return &Merger{lib: lib, opts: o} }

// Input is one person's request.
type Input struct {
	source.Person
	// Fallback, when not nil, is the order of a person the join cannot serve
	// (source.Library's DeclaredOrder, ArrivalsOrder, PopularOrder): it is the
	// score, one value a position, and a negative value leaves a title out.
	Fallback []float32
}

// Scratch is one goroutine's working room.
type Scratch struct {
	source            *source.Scratch
	values            source.Values
	crowd, content    []float32 // scaled
	scores            []float32
	keys, scaleKeys   []uint64
	placed            []bool
	order, franchises []int32
	turns             turnScratch
}

// NewScratch is a Scratch for the library.
func (m *Merger) NewScratch() *Scratch {
	n := m.lib.Len()
	return &Scratch{
		source: m.lib.NewScratch(),
		crowd:  make([]float32, n), content: make([]float32, n), scores: make([]float32, n),
		keys: make([]uint64, 0, n), scaleKeys: make([]uint64, 0, n),
		placed: make([]bool, n),
		order:  make([]int32, 0, n), franchises: make([]int32, 0, n),
	}
}

// Scores writes each candidate's joined score into out, which is Len long:
// section 5.4 steps 2 and 3. A title that is no candidate scores 0. A
// Fallback or a Declared that is not nil and not Len long panics. With a
// Scratch of the Merger's it allocates nothing.
func (m *Merger) Scores(in Input, s *Scratch, out []float32) {
	n := m.lib.Len()
	if len(out) != n {
		panic("merge: out is not Len long")
	}
	if in.Fallback != nil && len(in.Fallback) != n {
		panic("merge: Fallback is not Len long")
	}
	o := &m.opts
	v := m.lib.Gather(o.Source, in.Person, s.source)
	s.values = v
	s.scaleKeys = scale(v.Crowd, in.Candidates, o.ScaleDepth, s.scaleKeys, s.crowd)
	s.scaleKeys = scale(v.Content, in.Candidates, o.ScaleDepth, s.scaleKeys, s.content)
	for i := range n {
		out[i] = 0
		if !in.Candidates[i] {
			continue
		}
		if in.Fallback != nil {
			out[i] = in.Fallback[i]
			continue
		}
		var score float32
		switch {
		case v.HasCrowd && m.lib.HasRow(i):
			score = float32(o.CrowdWeight*s.crowd[i]) + float32(o.ContentWeight*s.content[i])
		case v.HasCrowd && (o.ColdPriorWeight > 0 || o.ColdContentWeight > 0):
			score = float32(o.ColdContentWeight*s.content[i]) + float32(o.ColdPriorWeight*m.lib.PriorValue(i))
			score *= o.ColdScale
		default:
			score = float32(o.PriorContentWeight*s.content[i]) + float32(o.PriorWeight*m.lib.PriorValue(i))
			if v.HasCrowd {
				score *= o.ColdScale
			}
		}
		if o.PoorSlope > 0 {
			score *= 1 - min(o.PoorMost, float32(o.PoorSlope*m.lib.RatedUnder(i, o.PoorBar)))
		}
		if in.Declared != nil && in.Declared[i] {
			score += o.DeclaredBonus
		}
		out[i] = score
	}
}

// scale writes each candidate's value scaled over the best depth values above
// 0: the best 1, the last of those 0, and 0 for everything after. With fewer
// than depth values above 0 the least of them is the last. Where the best and
// the last are equal the best depth, by position, are all 1.
func scale(values []float32, mask []bool, depth int, keys []uint64, out []float32) []uint64 {
	clear(out)
	keys = source.Top(values, mask, depth, keys, false)
	if len(keys) == 0 {
		return keys
	}
	// Keys ascend as values descend.
	best, last := slices.Min(keys), slices.Max(keys)
	hi, lo := values[source.Position(best)], values[source.Position(last)]
	for _, k := range keys {
		i := source.Position(k)
		if hi > lo {
			out[i] = (values[i] - lo) / (hi - lo)
		} else {
			out[i] = 1
		}
	}
	return keys
}

// Order appends to dst[:0] the positions of the person's list: the candidates
// by score, ties by TMDB id, under the franchise cap and with the reserved
// places, cut. Where section 5.4 step 6 says, the order is the turns' instead
// and does not follow the scores (turn). With
// room in dst and a Scratch of the Merger's it allocates nothing once the
// Scratch has made a list of the same kind.
func (m *Merger) Order(in Input, s *Scratch, dst []int32) []int32 {
	m.Scores(in, s, s.scores)
	s.keys = s.keys[:0]
	for i, ok := range in.Candidates {
		if ok && s.scores[i] >= 0 {
			s.keys = append(s.keys, source.Key(s.scores[i], i))
		}
	}
	slices.Sort(s.keys)
	if in.Fallback == nil && m.takesTurns(s.values) {
		return m.turn(in, s, dst)
	}
	return m.place(s, dst[:0])
}

// place fills the list a place at a time from the candidates in score order.
// Each place takes the best title left that the franchise cap lets in, so a
// title over the cap moves down to the first place where it fits. When no
// title left fits, the cap yields and the best left is taken. The last place
// of a reserved window that holds no newer title takes the best newer title
// left that fits, when there is one.
func (m *Merger) place(s *Scratch, dst []int32) []int32 {
	o := &m.opts
	clear(s.placed[:len(s.keys)])
	s.franchises = s.franchises[:0]
	first := 0 // the first key not placed
	held := false
	for at := range max(0, min(o.Cut, len(s.keys))) {
		for s.placed[first] {
			first++
		}
		reserve := false
		if o.ReservedWindow > 0 && at < o.ReservedWindow*o.ReservedWindows {
			if at%o.ReservedWindow == 0 {
				held = false
			}
			reserve = !held && at%o.ReservedWindow == o.ReservedWindow-1
		}
		take := -1
		if reserve {
			take = m.next(s, first, true)
		}
		if take < 0 {
			take = m.next(s, first, false)
		}
		if take < 0 {
			take = first
		}
		i := source.Position(s.keys[take])
		s.placed[take] = true
		held = held || m.lib.Newer(i)
		dst = append(dst, int32(i))
		s.franchises = append(s.franchises, m.lib.Franchise(i))
	}
	return dst
}

// next is the first key from first that is not placed, fits the cap and, when
// newer is asked, came out after the dataset; -1 for none.
func (m *Merger) next(s *Scratch, first int, newer bool) int {
	for k := first; k < len(s.keys); k++ {
		if s.placed[k] {
			continue
		}
		i := source.Position(s.keys[k])
		if (!newer || m.lib.Newer(i)) && m.fits(s, m.lib.Franchise(i)) {
			return k
		}
	}
	return -1
}

// fits says one more title of the franchise may take the next place.
func (m *Merger) fits(s *Scratch, franchise int32) bool {
	o := &m.opts
	if franchise < 0 || o.FranchiseMax <= 0 || o.FranchiseWindow <= 0 {
		return true
	}
	held := 0
	for _, f := range s.franchises[max(0, len(s.franchises)-o.FranchiseWindow+1):] {
		if f == franchise {
			held++
		}
	}
	return held < o.FranchiseMax
}
