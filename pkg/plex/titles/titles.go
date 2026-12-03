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

// Package titles is how the Plex provider compares a title Plex asks
// about with an item's: the keys an item's titles are known by, so a match
// by title is an indexed lookup of the request's key where the items are
// (the stateless ui design, 2026-12-03, phase 4), and the same keys decide
// it in the provider.
package titles

import (
	"regexp"
	"slices"

	"github.com/mediactl/clustarr/pkg/release"
)

// yearSuffix is the " (2013)" TVDB appends to a series name it has to tell
// apart from another ("The Americans (2013)"). Plex's scanner never sends
// it: it reads a folder's "(2013)" into the request's year, leaving the
// title bare, so a catalogue title is compared both with and without it.
var yearSuffix = regexp.MustCompile(`\s*\(\d{4}\)\s*$`)

// disambiguation is MusicBrainz's trailing "(...)" on a name that needs
// telling apart from another.
var disambiguation = regexp.MustCompile(`\s*\([^()]*\)\s*$`)

// VideoNorm is a requested movie's or show's title as its key.
func VideoNorm(title string) string { return release.TitleNorm(title) }

// VideoKeys are the keys a movie or a show is known by: each title
// normalised, with and without a trailing year.
func VideoKeys(titles ...string) []string {
	var out []string
	for _, t := range titles {
		out = appendKey(out, release.TitleNorm(t))
		if bare := yearSuffix.ReplaceAllString(t, ""); bare != t {
			out = appendKey(out, release.TitleNorm(bare))
		}
	}
	return out
}

// NameNorm is a requested artist's, album's, author's or audiobook's name
// as its key: normalised, a trailing parenthesised disambiguation dropped.
func NameNorm(s string) string { return release.TitleNorm(disambiguation.ReplaceAllString(s, "")) }

// NameKeys are the keys a music or audiobook item is known by: each name
// with and without its disambiguation.
func NameKeys(names ...string) []string {
	var out []string
	for _, n := range names {
		if n == "" {
			continue
		}
		out = appendKey(out, NameNorm(n))
		out = appendKey(out, release.TitleNorm(n))
	}
	return out
}

// Matches reports whether key is one of keys: a request's key against an
// item's.
func Matches(key string, keys []string) bool {
	return key != "" && slices.Contains(keys, key)
}

func appendKey(keys []string, k string) []string {
	if k == "" || slices.Contains(keys, k) {
		return keys
	}
	return append(keys, k)
}
