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

// Package solve makes a library's leads file from the second solve (the
// recommendation engine, phase 4, section 1): EASE and the walk over the
// library model's titles and the leads together, keeping for each lead its
// strongest neighbours among the library's titles only. The library's own
// model is not touched. It links gonum, as pkg/recommend/linear/ease does.
package solve

import (
	"fmt"
	"iter"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/linear/ease"
	"github.com/mediactl/clustarr/pkg/recommend/linear/gram"
	"github.com/mediactl/clustarr/pkg/recommend/linear/lead"
	"github.com/mediactl/clustarr/pkg/recommend/linear/walk"
)

// Params are the numbers of the second solve: the model's own.
type Params struct {
	Lambda   float64
	EaseK    int
	Alpha    float64
	Beta     float64
	WalkK    int
	MinLikes uint32
}

// Defaults are the model's.
func Defaults() Params {
	return Params{Lambda: ease.Lambda, EaseK: ease.K, Alpha: walk.Alpha, Beta: walk.Beta, WalkK: walk.K, MinLikes: linear.MinLikes}
}

// Universe numbers the titles of the second solve: the library model's at
// their positions, then the leads by ascending TMDB id.
type Universe struct {
	model *linear.Model
	leads []int32
}

// NewUniverse is the universe of m and the leads, in any order. A lead named
// twice counts once, and one that is a title of m is no lead.
func NewUniverse(m *linear.Model, leads []int32) *Universe {
	own := slices.Clone(leads)
	slices.Sort(own)
	own = slices.Compact(own)
	own = slices.DeleteFunc(own, func(id int32) bool {
		_, ok := m.Index(id)
		return ok
	})
	return &Universe{model: m, leads: own}
}

// Len is the number of titles.
func (u *Universe) Len() int { return u.model.Len() + len(u.leads) }

// Position is a TMDB id's position.
func (u *Universe) Position(tmdb int32) (int32, bool) {
	if i, ok := u.model.Index(tmdb); ok {
		return int32(i), true
	}
	i, ok := slices.BinarySearch(u.leads, tmdb)
	return int32(u.model.Len() + i), ok
}

// People runs one count over the public people: it hands count each one's
// liked positions of the Universe and answers what went wrong in reading them
// or what count answered. Build calls it twice, once for each table, so that
// one matrix is held at a time.
type People = func(count func(iter.Seq[[]int32]) error) error

// Build is the second solve.
func Build(u *Universe, p Params, people People) (*lead.Leads, error) {
	n, own := u.Len(), u.model.Len()
	var likes []uint32
	walkRows := make([][]linear.Neighbor, len(u.leads))
	if err := people(func(seq iter.Seq[[]int32]) error {
		w, err := gram.Walk(n, p.Alpha, seq)
		if err != nil {
			return err
		}
		likes = w.Likes
		columns(walkRows, own, w.Likes, p.MinLikes, p.WalkK, func(i, j int) float32 { return walk.Weight(w, p.Beta, i, j) })
		return nil
	}); err != nil {
		return nil, fmt.Errorf("lead: the walk: %w", err)
	}
	easeRows := make([][]linear.Neighbor, len(u.leads))
	if err := people(func(seq iter.Seq[[]int32]) error {
		m, err := gram.Count(n, seq)
		if err != nil {
			return err
		}
		b, err := ease.Solve(m, p.Lambda)
		if err != nil {
			return err
		}
		columns(easeRows, own, m.Likes, p.MinLikes, p.EaseK, func(i, j int) float32 { return float32(b[i*n+j]) })
		return nil
	}); err != nil {
		return nil, fmt.Errorf("lead: EASE: %w", err)
	}
	return lead.New(u.model, u.leads, linear.Floor(likes[own:], p.MinLikes),
		lead.Table{Name: linear.EASE, K: p.EaseK, Rows: easeRows},
		lead.Table{Name: linear.Walk, K: p.WalkK, Rows: walkRows})
}

// columns fills each lead's row with the k library titles that give it most:
// at(i, j) is what title i gives to title j, and the leads are the titles from
// own on. A title liked by fewer than minLikes people neither gives nor takes.
func columns(rows [][]linear.Neighbor, own int, likes []uint32, minLikes uint32, k int, at func(i, j int) float32) {
	keep := func(i int) bool { return likes[i] > 0 && likes[i] >= minLikes }
	col := make([]float32, own)
	for l := range rows {
		j := own + l
		if !keep(j) {
			continue
		}
		for i := range col {
			col[i] = 0
			if keep(i) {
				col[i] = at(i, j)
			}
		}
		rows[l] = linear.Largest(col, k)
	}
}
