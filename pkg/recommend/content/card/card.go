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

// Package card writes the text a title's vector is made from (ADR-0034; the
// recommendation engine design, section 6.3): a short description in words,
// the most telling fields first, from the catalog's record alone. It holds a
// title's public facts and nothing of a person.
package card

import (
	"cmp"
	"crypto/sha256"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mediactl/clustarr/pkg/recommend"
)

// Version is the layout's: raise it when the same title would be written
// another way. It is part of the encoder's name, so every library of the
// cards encoder is trained again.
const Version = 1

// PlotVersion is Plot's, as Version is Text's.
const PlotVersion = 1

// The layout's limits (section 6.3).
const (
	maxCountries = 2
	maxDirectors = 2
	maxCast      = 5
	maxKeywords  = 12
	maxOverview  = 600
)

// overviewPrefix starts the card's last line. Every field is written on one
// line, so the last occurrence is the overview's own.
const overviewPrefix = "\nOverview: "

// noisy are the keywords that say how a film was made or filed and nothing of
// what it is; a vector would gather titles on them.
var noisy = map[string]bool{
	"duringcreditsstinger": true, "aftercreditsstinger": true, "3d": true, "imax": true,
	"based on novel or book": true, "woman director": true,
}

// Selection chooses a card's keywords out of a title's, which are in the
// record's order.
type Selection func(keywords []string) []string

// First is the measured selection and the default: the first twelve keywords
// in the record's order, the noisy ones left out.
func First(keywords []string) []string {
	out := make([]string, 0, maxKeywords)
	for _, k := range keywords {
		if k = line(k); k == "" || noisy[strings.ToLower(k)] {
			continue
		}
		if out = append(out, k); len(out) == maxKeywords {
			break
		}
	}
	return out
}

// Rarest is an option that nothing turns on yet: it is an experiment of the
// design (section 6.3 and the vector record, section 12.1) that has not been
// measured, and First stays until it measures better. It is the twelve
// keywords fewest titles of library carry, ties by spelling, the noisy ones
// left out and near-duplicates (the same word once case, hyphens, spaces and
// a plural are set aside) written once.
func Rarest(library []recommend.Title) Selection {
	carried := map[string]int{}
	for _, t := range library {
		seen := map[string]bool{}
		for _, k := range t.Keywords {
			if f := fold(k); !seen[f] {
				seen[f] = true
				carried[f]++
			}
		}
	}
	return func(keywords []string) []string {
		all := make([]string, 0, len(keywords))
		for _, k := range keywords {
			if k = line(k); k != "" && !noisy[strings.ToLower(k)] {
				all = append(all, k)
			}
		}
		slices.SortFunc(all, func(a, b string) int {
			return cmp.Or(cmp.Compare(carried[fold(a)], carried[fold(b)]), cmp.Compare(a, b))
		})
		seen := map[string]bool{}
		all = slices.DeleteFunc(all, func(k string) bool {
			f := fold(k)
			had := seen[f]
			seen[f] = true
			return had
		})
		return all[:min(len(all), maxKeywords)]
	}
}

// fold is what two spellings of one keyword share.
func fold(k string) string {
	k = strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(k), "-", "")), "")
	switch {
	case len(k) > 4 && strings.HasSuffix(k, "ies"):
		return k[:len(k)-3] + "y"
	case len(k) > 3 && strings.HasSuffix(k, "s") && !strings.HasSuffix(k, "ss"):
		return k[:len(k)-1]
	}
	return k
}

// Text is t's card, its keywords chosen by keywords (First when nil). A field
// the record lacks is left out. Ratings, votes, runtime and ids are not
// written: an embedding model reads numbers badly, and the score has them
// elsewhere.
func Text(t recommend.Title, keywords Selection) string {
	if keywords == nil {
		keywords = First
	}
	var b strings.Builder
	name := line(t.Title)
	if t.Year > 0 {
		name += " (" + strconv.Itoa(int(t.Year)) + ")"
	}
	b.WriteString("Title: " + name)
	kind, makers := "Movie", "Director"
	if t.Kind == recommend.KindSeries {
		kind, makers = "TV Series", "Creators"
	}
	if genres := list(t.Genres, len(t.Genres)); genres != "" {
		kind += " (" + genres + ")"
	}
	b.WriteString("\nType: " + kind)
	if origin := join(", ", list(t.Countries, maxCountries), line(t.Language)); origin != "" {
		b.WriteString("\nOrigin: " + origin)
	}
	directors, cast := list(t.Directors, maxDirectors), list(t.Cast, maxCast)
	if directors != "" {
		directors = makers + ": " + directors
	}
	if cast != "" {
		cast = "Cast: " + cast
	}
	if people := join(" | ", directors, cast); people != "" {
		b.WriteString("\n" + people)
	}
	if f := line(t.Franchise); f != "" {
		b.WriteString("\nCollection: " + f)
	}
	plot(&b, t, keywords)
	return b.String()
}

// Plot is the lines of t's card that say what happens in it: its themes,
// tagline and overview, "" with none. It is what a typed description is
// compared with (the library search design, 2026-12-31, section 2): beside a
// whole card, a description finds titles that sound like it.
func Plot(t recommend.Title) string {
	var b strings.Builder
	plot(&b, t, First)
	return strings.TrimPrefix(b.String(), "\n")
}

// plot writes a card's last lines, each begun by the line break before it.
func plot(b *strings.Builder, t recommend.Title, keywords Selection) {
	if themes := strings.Join(keywords(t.Keywords), ", "); themes != "" {
		b.WriteString("\nThemes: " + themes)
	}
	if tagline := line(t.Tagline); tagline != "" {
		b.WriteString("\nTagline: " + tagline)
	}
	if overview := cut(line(t.Summary), maxOverview); overview != "" {
		b.WriteString(overviewPrefix + overview)
	}
}

// Halve is text with its overview cut to half, for a model whose context the
// card does not fit; an overview halved to nothing is left out. false says
// text has no overview to cut.
func Halve(text string) (string, bool) {
	before, overview, ok := strings.CutLast(text, overviewPrefix)
	if !ok {
		return text, false
	}
	half := cut(overview, utf8.RuneCountInString(overview)/2)
	if half == "" {
		return before, true
	}
	return before + overviewPrefix + half, true
}

// Digest says whether a card's vector is still its own: over the encoder's
// name, which is the embedding model and the layout's version, and the card's
// text.
func Digest(encoder, text string) [sha256.Size]byte {
	b := make([]byte, 0, len(encoder)+1+len(text))
	b = append(b, encoder...)
	b = append(b, 0)
	return sha256.Sum256(append(b, text...))
}

// line is s on one line, its runs of space written once.
func line(s string) string { return strings.Join(strings.Fields(s), " ") }

// cut is the first n runes of s, with no space left at its end.
func cut(s string, n int) string {
	i := 0
	for at := range s {
		if i == n {
			return strings.TrimRight(s[:at], " ")
		}
		i++
	}
	return s
}

// list is the first n of names that say something.
func list(names []string, n int) string {
	out := make([]string, 0, min(len(names), n))
	for _, name := range names {
		if len(out) == n {
			break
		}
		if name = line(name); name != "" {
			out = append(out, name)
		}
	}
	return strings.Join(out, ", ")
}

// join is the parts that say something, sep between them.
func join(sep string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), sep)
}
