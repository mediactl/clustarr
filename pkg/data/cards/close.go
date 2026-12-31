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

package cards

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/release"
)

// The find box's second try, for a misspelled title (the library search
// design, 2026-12-31, section 3): asked only when no title holds the query
// as it was typed, so a right spelling is never answered with near ones.

const (
	// closeLetters is the shortest query, in letters, tried again: at two,
	// every short word is close to every other.
	closeLetters = 3
	// closeOverlap is the share of letter triples a title and a query have
	// in common for the title to be close to it.
	closeOverlap = 0.3
)

// Holds reports whether title or the provider id of it holds q as it was
// typed. An item Find answered that does not is a close title: the reader
// may have meant another, one the library lacks.
func Holds(it LibraryItem, q string) bool {
	return newQuery(q).rank(it, release.TitleNorm(it.Title)) >= 0
}

// closeTitles is the items whose title is nearly norm, the nearest first.
// First those where every word of the query is a word of the title but for a
// letter or two, then those that share enough letter triples with it, which
// finds a word split, joined or badly misspelled. titles are the items'
// normalised titles; an unmonitored item is not found.
func closeTitles(items []LibraryItem, titles []string, norm string) []LibraryItem {
	if utf8.RuneCountInString(strings.ReplaceAll(norm, " ", "")) < closeLetters {
		return nil
	}
	if !strings.ContainsFunc(norm, unicode.IsLetter) {
		return nil // 2047 is not 2046 misspelled
	}
	type hit struct {
		at      int
		words   bool
		edits   int
		overlap float64
	}
	var hits []hit
	words, triples := runeWords(norm), lettersOf(norm)
	for i, it := range items {
		if !it.Monitored {
			continue
		}
		edits, ok := wordEdits(words, runeWords(titles[i]))
		overlap := triples.overlap(lettersOf(titles[i]))
		if ok || overlap >= closeOverlap {
			hits = append(hits, hit{at: i, words: ok, edits: edits, overlap: overlap})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		if a.words != b.words {
			if a.words {
				return -1
			}
			return 1
		}
		return cmp.Or(
			cmp.Compare(a.edits, b.edits),
			cmp.Compare(b.overlap, a.overlap),
			cmp.Compare(len(titles[a.at]), len(titles[b.at])),
			cmp.Compare(titles[a.at], titles[b.at]),
		)
	})
	out := make([]LibraryItem, 0, len(hits))
	for _, h := range hits {
		out = append(out, items[h.at])
	}
	return out
}

func runeWords(s string) [][]rune {
	fields := strings.Fields(s)
	out := make([][]rune, len(fields))
	for i, f := range fields {
		out[i] = []rune(f)
	}
	return out
}

// allowance is how many letters of a word may be wrong. A number has none:
// 2046 is not 2049 misspelled.
func allowance(word []rune) int {
	switch {
	case len(word) < 3 || slices.ContainsFunc(word, unicode.IsDigit):
		return 0
	case len(word) < 6:
		return 1
	}
	return 2
}

// wordEdits is the letters to change for every word of the query to be a word
// of the title, the last one, still being typed, also the start of one. It is
// false when a word of the query is no word of the title within its allowance.
func wordEdits(query, title [][]rune) (int, bool) {
	total := 0
	for i, q := range query {
		limit := allowance(q)
		best := limit + 1
		for _, w := range title {
			best = min(best, edits(q, w, limit))
			if i == len(query)-1 && len(w) > len(q) {
				best = min(best, edits(q, w[:len(q)], limit))
			}
		}
		if best > limit {
			return 0, false
		}
		total += best
	}
	return total, true
}

// edits is the letters added, dropped, changed or swapped with the next to
// make a of b, or limit+1 when it is more than limit.
func edits(a, b []rune, limit int) int {
	if len(a)-len(b) > limit || len(b)-len(a) > limit {
		return limit + 1
	}
	before, last, row := make([]int, len(b)+1), make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row[0] = i
		for j := 1; j <= len(b); j++ {
			change := 1
			if a[i-1] == b[j-1] {
				change = 0
			}
			row[j] = min(last[j]+1, row[j-1]+1, last[j-1]+change)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], before[j-2]+1)
			}
		}
		before, last, row = last, row, before
	}
	return min(last[len(b)], limit+1)
}

// letterTriples is a title's runs of three letters, its spaces left out and
// its start marked, so that a first letter counts for more.
type letterTriples map[[3]rune]struct{}

func lettersOf(norm string) letterTriples {
	s := []rune("  " + strings.ReplaceAll(norm, " ", "") + " ")
	out := make(letterTriples, len(s))
	for i := range len(s) - 2 {
		out[[3]rune(s[i:i+3])] = struct{}{}
	}
	return out
}

// overlap is the share of both titles' triples that they have in common.
func (t letterTriples) overlap(o letterTriples) float64 {
	both := 0
	for k := range t {
		if _, ok := o[k]; ok {
			both++
		}
	}
	return float64(both) / float64(len(t)+len(o)-both)
}
