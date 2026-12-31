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

package serve

import (
	"math"
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/linear"
	"github.com/mediactl/clustarr/pkg/recommend/source"
)

// Neighbour is one title beside another.
type Neighbour struct {
	ID    string
	Title recommend.Title
	// Source is what placed it: source.Crowd or source.Content.
	Source string
}

// IDs are the neighbours' title ids, in their order.
func IDs(ns []Neighbour) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	return out
}

// Near are the titles beside id in the model of library, nearest first (the
// recommendation engine, phase 4, section 2). A title with a crowd row has its
// neighbours of the walk's table and EASE's, fused by rank as a history of
// that one title is (section 5.3 of the design); one with none, or in a model
// with no crowd table, has its neighbours of the content table. Only those the
// view shows are given, never id itself: with no signals in the view, every
// title the library holds. A limit of 0 or less is all of them. It is nil with
// no model and for a title the model does not hold.
func Near(m *linear.Model, v View, library, id string, limit int) []Neighbour {
	kind, tmdb, ok := recommend.ParseTitleID(id)
	if !ok || m == nil || tmdb > math.MaxInt32 {
		return nil
	}
	at, ok := m.Index(int32(tmdb))
	if !ok {
		return nil
	}
	// each gives visit the table's neighbours of the title that are shown,
	// with their places among those, from 0.
	each := func(table string, visit func(position, rank int, n Neighbour)) bool {
		t, ok := m.Table(table)
		if !ok {
			return false
		}
		indices, weights := t.Row(at)
		rank := 0
		for q, j := range indices {
			if weights[q] == 0 {
				break
			}
			if int(j) == at {
				continue
			}
			other := recommend.TitleID(kind, int64(m.ID(int(j))))
			ti, ok := v.title(library, kind, other)
			if !ok {
				continue
			}
			visit(int(j), rank, Neighbour{ID: other, Title: ti})
			rank++
		}
		return true
	}

	type scored struct {
		position int
		score    float32
		n        Neighbour
	}
	var got []scored
	from := source.Crowd
	crowd := false
	if m.Likes(at) > 0 {
		o := source.DefaultOptions()
		ease := float32(1 / (1 + o.Kappa))
		where := map[int]int{}
		for _, t := range []struct {
			table string
			share float32
		}{{linear.Walk, 1 - ease}, {linear.EASE, ease}} {
			has := each(t.table, func(position, rank int, n Neighbour) {
				i, seen := where[position]
				if !seen {
					i = len(got)
					where[position] = i
					got = append(got, scored{position: position, n: n})
				}
				got[i].score += t.share / float32(o.RankOffset+rank+1)
			})
			crowd = crowd || has
		}
	}
	if !crowd {
		from = source.Content
		each(linear.Content, func(position, rank int, n Neighbour) {
			got = append(got, scored{position: position, score: -float32(rank), n: n})
		})
	}
	// Ties by the lower TMDB id, as everywhere.
	slices.SortFunc(got, func(a, b scored) int {
		switch {
		case a.score > b.score:
			return -1
		case a.score < b.score:
			return 1
		}
		return a.position - b.position
	})
	if limit > 0 {
		got = got[:min(limit, len(got))]
	}
	out := make([]Neighbour, len(got))
	for i, s := range got {
		out[i] = s.n
		out[i].Source = from
	}
	return out
}

// Beside is Near in a model that has a crowd table, and nil in one of content
// alone: a library whose ratings were never fetched, and one of a kind the
// public rated nothing of, is searched and filled by likeness as it is with
// no model (phase 4, section 4). The turn's search and both panel fills ask it.
func Beside(m *linear.Model, v View, library, id string, limit int) []Neighbour {
	if m == nil {
		return nil
	}
	_, ease := m.Table(linear.EASE)
	_, walk := m.Table(linear.Walk)
	if !ease && !walk {
		return nil
	}
	return Near(m, v, library, id, limit)
}
