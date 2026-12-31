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

// Package measure is the offline evaluation protocol of ADR-0034 (the
// recommendation engine design, sections 2 and 9): people are split by id,
// each held-out person's likes are cut by time, the model under test is
// asked to rank every item from what came before the cut, and the ranking
// is scored against what they went on to like. Popularity is the baseline
// every report carries.
//
// An item is an index in [0, Config.Items). Ties between scores break by
// the lower index, and Cell.MeanRank reads an index as a popularity rank, so
// a caller numbers its universe from the most liked title down.
package measure

import (
	"cmp"
	"iter"
	"slices"
)

// The defaults of the protocol.
const (
	DefaultLike    = 4.0
	DefaultDislike = 2.0
	DefaultMod     = 20
)

// Row is one rating as a dataset holds it.
type Row struct {
	Person int64
	Title  int32
	Rating float64
	Time   int64
}

// Thresholds say which ratings are likes and which are dislikes. A zero
// field takes its default.
type Thresholds struct {
	// Like is the lowest rating that is a like.
	Like float64
	// Dislike is the highest rating that is a dislike.
	Dislike float64
}

// Event is one like or dislike.
type Event struct {
	// Item is the dataset's title id as Gather returns it, and the item
	// index once Index has run.
	Item   int32
	Rating float64
	Time   int64
}

// Person is one person's likes and dislikes, each in time order.
type Person struct {
	ID       int64
	Likes    []Event
	Disliked []Event
}

// Gather turns rating rows into people, ordered by id. Each person's likes
// and dislikes are ordered by time, then by title id. A rating between the
// two thresholds is dropped. It expects one rating per person and title.
func Gather(rows iter.Seq[Row], t Thresholds) []Person {
	like, dislike := cmp.Or(t.Like, DefaultLike), cmp.Or(t.Dislike, DefaultDislike)
	byID := map[int64]*Person{}
	for r := range rows {
		liked := r.Rating >= like
		if !liked && r.Rating > dislike {
			continue
		}
		p := byID[r.Person]
		if p == nil {
			p = &Person{ID: r.Person}
			byID[r.Person] = p
		}
		e := Event{Item: r.Title, Rating: r.Rating, Time: r.Time}
		if liked {
			p.Likes = append(p.Likes, e)
		} else {
			p.Disliked = append(p.Disliked, e)
		}
	}
	people := make([]Person, 0, len(byID))
	for _, p := range byID {
		slices.SortFunc(p.Likes, byTime)
		slices.SortFunc(p.Disliked, byTime)
		people = append(people, *p)
	}
	slices.SortFunc(people, func(a, b Person) int { return cmp.Compare(a.ID, b.ID) })
	return people
}

func byTime(a, b Event) int {
	return cmp.Or(cmp.Compare(a.Time, b.Time), cmp.Compare(a.Item, b.Item))
}

// Index renumbers people's titles into the universe. A title index refuses
// is left out, and so is a person left with no like. The order of events is
// kept, so likes made at the same time stay ordered by title id, not by
// item index. The input is not changed.
func Index(people []Person, index func(title int32) (int32, bool)) []Person {
	renumber := func(events []Event) []Event {
		var out []Event
		for _, e := range events {
			if i, ok := index(e.Item); ok {
				e.Item = i
				out = append(out, e)
			}
		}
		return out
	}
	var out []Person
	for _, p := range people {
		likes := renumber(p.Likes)
		if len(likes) == 0 {
			continue
		}
		out = append(out, Person{ID: p.ID, Likes: likes, Disliked: renumber(p.Disliked)})
	}
	return out
}

// Sets is the split of a population. Models are trained on Train alone.
type Sets struct {
	Train      []Person
	Validation []Person
	Test       []Person
}

// Split divides people by id: id%mod == 0 is a test person, id%mod == 1 a
// validation person, every other a training person. A mod of zero or less
// is DefaultMod. The order of people is kept.
func Split(people []Person, mod int) Sets {
	if mod <= 0 {
		mod = DefaultMod
	}
	var s Sets
	for _, p := range people {
		switch p.ID % int64(mod) {
		case 0:
			s.Test = append(s.Test, p)
		case 1:
			s.Validation = append(s.Validation, p)
		default:
			s.Train = append(s.Train, p)
		}
	}
	return s
}
