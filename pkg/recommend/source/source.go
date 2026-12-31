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

// Package source gives each of a person's candidates in one library what each
// of the recommender's sources makes of it (ADR-0034; the recommendation
// engine design, sections 5.2 and 5.3). It scales and joins nothing: that is
// pkg/recommend/merge.
//
// A position is a title's place in the model's ascending TMDB ids, and every
// slice here that is not a list of positions has one entry a position.
package source

import (
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
)

// The names of the sources.
const (
	Crowd    = "crowd"
	Content  = "content"
	Prior    = "prior"
	Declared = "declared"
	Arrivals = "arrivals"
	Popular  = "popular"
)

// Names are the sources, for a configuration digest.
func Names() []string { return []string{Crowd, Content, Prior, Declared, Arrivals, Popular} }

// Library is what a (model, catalog) pair says of the titles whoever asks.
// It does not change once made and is safe for any number of readers.
type Library struct {
	model *linear.Model
	kind  recommend.Kind

	titles    []recommend.Title // zero where the library has none
	has       []bool
	prior     []float32 // log(1+votes), scaled 0 to 1 over the library
	franchise []int32   // -1 for none
	year      []int32
	newer     []bool
	arrival   []float32 // 0 to 1, the newest 1
	rating    []float32 // the community's, 0 to 10
	audience  []audience
	middle    uint32 // MiddleLikes
	lastDay   time.Time
}

// NewLibrary reads the library's titles of kind against the model. A title of
// another kind, or one the model does not hold, is left out; where a TMDB id
// repeats the last one wins. lastDay is the day of the dataset's last rating,
// zero when the library has no dataset.
//
// The prior is scaled over the titles given here, so give the library's own
// titles and not the whole catalog.
func NewLibrary(m *linear.Model, kind recommend.Kind, titles []recommend.Title, lastDay time.Time) *Library {
	n := m.Len()
	l := &Library{
		model: m, kind: kind, lastDay: lastDay,
		titles: make([]recommend.Title, n), has: make([]bool, n),
		prior: make([]float32, n), franchise: make([]int32, n), year: make([]int32, n),
		newer: make([]bool, n), arrival: make([]float32, n), rating: make([]float32, n),
		audience: make([]audience, n), middle: MiddleLikes(m),
	}
	for _, t := range titles {
		if t.Kind != kind || t.TmdbID <= 0 || t.TmdbID > math.MaxInt32 {
			continue
		}
		if i, ok := m.Index(int32(t.TmdbID)); ok {
			l.titles[i], l.has[i] = t, true
		}
	}
	franchises := map[string]int32{}
	var added []int64
	lo, hi := float32(math.Inf(1)), float32(math.Inf(-1))
	for i := range n {
		l.franchise[i] = -1
		if !l.has[i] {
			continue
		}
		t := &l.titles[i]
		v := float32(math.Log(1 + float64(max(t.Votes, 0))))
		l.prior[i], lo, hi = v, min(lo, v), max(hi, v)
		if t.Franchise != "" {
			f, ok := franchises[t.Franchise]
			if !ok {
				f = int32(len(franchises))
				franchises[t.Franchise] = f
			}
			l.franchise[i] = f
		}
		l.year[i] = t.Year
		// The catalog holds a year and no release date, so "after the
		// dataset's last day" is a later year.
		l.newer[i] = !lastDay.IsZero() && int(t.Year) > lastDay.Year()
		l.rating[i] = float32(t.Rating)
		l.audience[i] = audienceOf(t)
		if !t.AddedAt.IsZero() {
			added = append(added, t.AddedAt.UnixNano())
		}
	}
	slices.Sort(added)
	added = slices.Compact(added)
	for i := range n {
		if !l.has[i] {
			continue
		}
		if hi > lo {
			l.prior[i] = (l.prior[i] - lo) / (hi - lo)
		} else {
			// One title, or all voted alike: none is above another.
			l.prior[i] = 0
		}
		if at := l.titles[i].AddedAt; !at.IsZero() {
			r, _ := slices.BinarySearch(added, at.UnixNano())
			l.arrival[i] = float32(r+1) / float32(len(added))
		}
	}
	return l
}

// Model is the library's model.
func (l *Library) Model() *linear.Model { return l.model }

// Kind is what the library holds.
func (l *Library) Kind() recommend.Kind { return l.kind }

// Len is the model's number of titles.
func (l *Library) Len() int { return l.model.Len() }

// LastDay is the dataset's last day, zero with none.
func (l *Library) LastDay() time.Time { return l.lastDay }

// Title is the library's record of the title at position i.
func (l *Library) Title(i int) (recommend.Title, bool) { return l.titles[i], l.has[i] }

// TitleID is the recommender's id of the title at position i.
func (l *Library) TitleID(i int) string {
	return recommend.TitleID(l.kind, int64(l.model.ID(i)))
}

// Position is the position of a title id of the library's kind.
func (l *Library) Position(id string) (int, bool) {
	kind, tmdb, ok := recommend.ParseTitleID(id)
	if !ok || kind != l.kind || tmdb > math.MaxInt32 {
		return 0, false
	}
	return l.model.Index(int32(tmdb))
}

// HasRow says the title at position i has a crowd row.
func (l *Library) HasRow(i int) bool { return l.model.Likes(i) > 0 }

// PriorValue is the prior source's value of the title at position i: the log
// of its vote count, the most voted of the library 1 and the least 0.
func (l *Library) PriorValue(i int) float32 { return l.prior[i] }

// Franchise is a number for the title's franchise, or -1.
func (l *Library) Franchise(i int) int32 { return l.franchise[i] }

// Newer says the title came out after the dataset's last day.
func (l *Library) Newer(i int) bool { return l.newer[i] }

// Year is the title's release year, 0 when unknown.
func (l *Library) Year(i int) int32 { return l.year[i] }

// String names the library in a test's failure.
func (l *Library) String() string {
	return string(l.kind) + " library of " + strconv.Itoa(l.Len()) + " titles"
}
