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

// Package serve is the one filter between a person's list and anyone who shows
// it (ADR-0034; the recommendation engine design, section 7). It drops what the
// person has touched since the list was made, what they may no longer be shown
// and what has left the library, and cuts to what was asked for. A list holds
// 200 titles so that a filter never empties a row.
//
// Everything here is pure: the caller reads the list, the person's signals as
// they stand and the catalog.
package serve

import (
	"slices"

	"github.com/mediactl/clustarr/pkg/recommend"
	"github.com/mediactl/clustarr/pkg/recommend/list"
	"github.com/mediactl/clustarr/pkg/recommend/merge"
	"github.com/mediactl/clustarr/pkg/recommend/signals"
	"github.com/mediactl/clustarr/pkg/recommend/topics"
)

// View is the present, which a list is held against.
type View struct {
	// Signals are the person's as they stand now; nil for none.
	Signals *signals.Record
	// Title is the catalog's title by TitleID. A title it does not know has
	// left the library. It must not be nil.
	Title func(id string) (recommend.Title, bool)
	// Passed says a title is on the person's passed-over list; nil for none.
	Passed func(id string) bool
}

// Item is one title of a list with the catalog's record of it.
type Item struct {
	merge.Entry
	Title recommend.Title
}

// Shows says title id of the library may still be shown to the person: the
// library holds it, they have not touched it, they have not been passed over
// it, their share plays it and none of their avoids matches it. It reads ids
// and nothing of the list, so it also filters a collection's picks and rows.
func (v View) Shows(library string, kind recommend.Kind, id string) bool {
	_, ok := v.title(library, kind, id)
	return ok
}

func (v View) title(library string, kind recommend.Kind, id string) (recommend.Title, bool) {
	t, ok := v.Title(id)
	if !ok || !t.OnServer || t.Section != library || t.Kind != kind {
		return recommend.Title{}, false
	}
	if v.Passed != nil && v.Passed(id) {
		return recommend.Title{}, false
	}
	if r := v.Signals; r != nil {
		if e, ok := r.Entry(id); ok && e.Touched() {
			return recommend.Title{}, false
		}
		if !r.Access.Plays(t.Kind, t.Section, t.Certification) {
			return recommend.Title{}, false
		}
		if p := r.Profile; p != nil && len(topics.Matching(p.Avoids, t.Genres, t.Keywords)) > 0 {
			return recommend.Title{}, false
		}
	}
	return t, true
}

// Members are a collection's: the first limit titles still shown, in the
// list's order. A limit of 0 or less is recommend.MaxLimit.
func Members(l list.Record, v View, limit int) []Item {
	if limit <= 0 {
		limit = recommend.MaxLimit
	}
	out := v.items(l, nil)
	return out[:min(limit, len(out))]
}

// Page is a page of the titles still shown, from offset, and how many there
// are in all. A limit of 0 or less is all from offset.
func Page(l list.Record, v View, offset, limit int) (items []Item, total int) {
	all := v.items(l, nil)
	out := all[min(max(offset, 0), len(all)):]
	if limit > 0 {
		out = out[:min(limit, len(out))]
	}
	return out, len(all)
}

// Similar are the titles still shown whose because names id, in the list's
// order, never id itself: what the person would find beside that one of their
// own titles. A limit of 0 or less is all of them. A list names only the
// person's own titles, so any other id, in the list or not, gives none.
func Similar(l list.Record, v View, id string, limit int) []Item {
	out := v.items(l, func(e merge.Entry) bool {
		return e.ID != id && slices.ContainsFunc(e.Because, func(b merge.Because) bool { return b.ID == id })
	})
	if limit > 0 {
		out = out[:min(limit, len(out))]
	}
	return out
}

func (v View) items(l list.Record, keep func(merge.Entry) bool) []Item {
	out := make([]Item, 0, len(l.Entries))
	for _, e := range l.Entries {
		if keep != nil && !keep(e) {
			continue
		}
		if t, ok := v.title(l.Library, l.Kind, e.ID); ok {
			out = append(out, Item{Entry: e, Title: t})
		}
	}
	return out
}
