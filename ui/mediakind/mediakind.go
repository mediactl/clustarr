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

// Package mediakind names the kinds of item of the library as the ui
// speaks of them: the word a route carries ("movie", "series", ...), which
// is also how the data service's MediaKind reads in lower case.
//
// The owner's ruling (2026-12-02) is that the ui holds none of the custom
// resources' types: Kind is the ui's own word, and a request to the
// manager's bus takes it through schema.KindOf.
package mediakind

// Kind is a kind of item.
type Kind string

// The kinds of item.
const (
	Movie     Kind = "movie"
	Series    Kind = "series"
	Episode   Kind = "episode"
	Artist    Kind = "artist"
	Album     Kind = "album"
	Author    Kind = "author"
	Book      Kind = "book"
	Audiobook Kind = "audiobook"
	Comic     Kind = "comic"
	Issue     Kind = "issue"
)

// Deletable reports whether the library delete acts on an item of kind k
// (the Delete button): the parents and an album, and a book (a standalone
// one only, which the page decides). An episode and an issue go with
// their series and comic.
func Deletable(k Kind) bool {
	switch k {
	case Movie, Series, Artist, Author, Audiobook, Comic, Album, Book:
		return true
	}
	return false
}

// Excludable reports whether a kind has an import exclusion: a removal of
// one of it may keep import lists from adding it again. Every child kind
// has none, and neither has an album, whose artist's fan-out reads no
// exclusion (the manager's ExclusionKindFor, which a test holds this to).
func Excludable(k Kind) bool {
	switch k {
	case Movie, Series, Artist, Author, Book, Audiobook, Comic:
		return true
	}
	return false
}
