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

package importliststate

import (
	catalogv1alpha1 "github.com/mediactl/clustarr/api/catalog/v1alpha1"
	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// Library is one of an ImportList's spec.libraries: where an entry the list
// adds belongs. The zero value is none: the list names no libraries, and
// adds every entry with spec.defaults' root folder and profile.
type Library string

// The libraries an entry sorts into.
const (
	LibraryNone   Library = ""
	LibraryMovies Library = "movies"
	LibraryTV     Library = "tv"
	LibraryAnime  Library = "anime"
)

// SortsSeries reports whether spec's series are sorted by their metadata
// before they are added: only when it decides something -- TV or Anime is
// switched off, so whether a series is anime decides whether it is added,
// or Anime names its own root folder, so it decides where. Otherwise an
// anime goes where any series goes (TV's), and is moved, as any anime is,
// by its root folder's anime defaults; no lookup is spent on it.
func SortsSeries(spec catalogv1alpha1.ImportListSpec) bool {
	l := spec.Libraries
	if l == nil {
		return false
	}
	return !LibraryTV.Adds(spec) || !LibraryAnime.Adds(spec) || (l.Anime != nil && l.Anime.RootFolderRef != "")
}

// LibraryOf is the library an entry of kind belongs in under spec: Movies
// for a film, and for a series of a list that sorts them (SortsSeries)
// Anime when anime says it is anime, else TV; a series of a list that does
// not sort is TV's. None is a kind spec names no library for: the entry is
// then added with spec.defaults'. A series of a list that sorts whose
// sorting is unknown (anime nil) has no library yet: known is false, and
// the entry waits for the gateway's answer.
func LibraryOf(spec catalogv1alpha1.ImportListSpec, kind commonv1.MediaKind, anime *bool) (lib Library, known bool) {
	l := spec.Libraries
	if l == nil {
		return LibraryNone, true
	}
	switch kind {
	case commonv1.MediaKindMovie:
		if l.Movies == nil {
			return LibraryNone, true
		}
		return LibraryMovies, true
	case commonv1.MediaKindSeries:
		if !SortsSeries(spec) {
			if l.TV == nil {
				return LibraryNone, true
			}
			return LibraryTV, true
		}
		if anime == nil {
			return LibraryNone, false
		}
		if *anime {
			return LibraryAnime, true
		}
		return LibraryTV, true
	}
	return LibraryNone, true
}

// Of is the ListLibrary lib names in spec, nil for none.
func (lib Library) Of(spec catalogv1alpha1.ImportListSpec) *catalogv1alpha1.ListLibrary {
	l := spec.Libraries
	if l == nil {
		return nil
	}
	switch lib {
	case LibraryMovies:
		return l.Movies
	case LibraryTV:
		return l.TV
	case LibraryAnime:
		return l.Anime
	}
	return nil
}

// Adds reports whether spec adds what belongs in lib: a library absent from
// spec.libraries, or one not switched off. Anime absent from a list that
// names TV adds anime as TV's, and TV absent adds the rest as
// spec.defaults'.
func (lib Library) Adds(spec catalogv1alpha1.ImportListSpec) bool {
	ll := lib.Of(spec)
	return ll == nil || ll.Enabled == nil || *ll.Enabled
}
