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
package release

import (
	"regexp"
	"strings"
	"unicode"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// A book release is read two ways. parseBook reads the name alone, by its
// shape ("Author - Title", "Title by Author"). The second reading is
// Readarr's Parser.ParseBookTitleWithSearchCriteria: a search knows the
// book it asked for, so it looks for that book's title and author inside
// the name, whatever joins them. pkg/decision does the looking (it owns
// what makes two titles the same); this file gives it the name's words
// (BookWords) and builds the parse of a name it recognised (NamedBook).
//
// The second reading exists because indexers hold names no shape reads
// (talos, 2026-12-14, the Full-Cast Editions of Harry Potter on nzbgeek):
//
//	Book.4-Harry.Potter.and.the.Goblet.of.Fire.[Full-Cast.Edition].[2026]
//	J.K.Rowling.Harry.Potter.and.the.Prisoner.of.Azkaban.Full.Cast.Edition.2026.WEB.AAC.AUDiOBOOK-SOCiAL-AsRequested
//	J.K. Rowling-05-Harry Potter and the Order of the Phoenix [Full-Cast Edition] [Unabridged Audiobook] [2026]
//	6 Harry Potter and the Half-Blood Prince [Full-Cast Edition] by J.K
//	Harry.Potter.and.the.Deathly.Hallows.[Full-Cast.Edition]
//
// Every one was refused as unparsable or as another author's, so none of
// the five wanted books could be taken.

// BookWord is one word of a book release's name.
type BookWord struct {
	// Text is the word as written, apostrophes dropped ("Philosophers").
	Text string
	// Bracketed says the word stands inside (...), [...] or {...}.
	Bracketed bool
	// Tag says the word is a tag when it follows a title: a format, a
	// year, a codec, a provenance word (IsBookNameTag).
	Tag bool
	// Group says the word is a scene name's group: the last word of a
	// name written without spaces, after its last "-".
	Group bool
}

// bookNameTagRegex is the words that are tags after a book's title, beyond
// isBookTag's: an audiobook release's source and codec ("WEB", "EAC3",
// "Atmos", "6ch"), its disc count ("17CD"), a LAME preset ("V0"), "Audible"
// and an ASIN. They are read only by the reading that already knows where
// the title ends: parseBook's own tags (bookTagWords) cut a title where
// nothing but tags follows, and "Charlotte's Web" must keep its "Web".
var bookNameTagRegex = regexp.MustCompile(
	`(?i)^(?:web|webrip|web-?dl|e?ac3|ec3?|ddp?\d*|atmos|audible|cd|\d+ch|\d+cds?|v\d|asin|b0[0-9a-z]{8}|\d{2,3}k|\d+kbps|stereo|mono|abr)$`)

// IsBookNameTag reports whether word is a tag when it follows a book's
// title in a release name.
func IsBookNameTag(word string) bool {
	return isBookTag(word) || bookNameTagRegex.MatchString(word)
}

// BookWords splits a book release's name into its words: letters and digits
// joined, an apostrophe dropped ("Philosopher's" is "Philosophers"), and
// everything else -- a dot, a hyphen, an underscore, a bracket, a comma --
// a break. A reposter's suffix ("-xpost", "-AsRequested") is left off.
func BookWords(title string) []BookWord {
	t := replaceAll(reposterSuffixRegex, strings.TrimSpace(title))
	groupAt := -1
	if !strings.ContainsAny(t, " \t") {
		if m := sceneBookGroupRegex.FindStringSubmatchIndex(t); m != nil {
			groupAt = m[2]
		}
	}
	var (
		words []BookWord
		word  strings.Builder
		start int
		depth int
		atDep int
	)
	flush := func() {
		if word.Len() == 0 {
			return
		}
		text := word.String()
		words = append(words, BookWord{
			Text: text, Bracketed: atDep > 0, Tag: IsBookNameTag(text), Group: groupAt >= 0 && start >= groupAt,
		})
		word.Reset()
	}
	for i, r := range t {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if word.Len() == 0 {
				start, atDep = i, depth
			}
			word.WriteRune(r)
		case r == '\'' || r == '’' || r == '‘' || r == '`':
		default:
			flush()
			switch r {
			case '(', '[', '{':
				depth++
			case ')', ']', '}':
				if depth > 0 {
					depth--
				}
			}
		}
	}
	flush()
	return words
}

// NamedBook is the parse of a release whose name was recognised as book,
// one of the titles of the item a search asked for, by author, the item's
// author as the name gives it ("" when the name gives none: BookInfo's
// NoAuthor). tags are the words after the title, read for the year, the
// format and the abridgement; the quality is read from the whole name as
// parseBook reads it, an unnamed format being kind's unknown one.
func NamedBook(title string, kind commonv1.MediaKind, author, book string, tags []string) *ParsedRelease {
	info := &BookInfo{Author: author, Title: book, NoAuthor: author == ""}
	readBookTags(tags, info)
	q, _ := bookQuality(title)
	if q.Name == "" {
		q = unknownBookQuality(kind, info.Format)
	}
	return &ParsedRelease{
		Title:           book,
		Titles:          []string{book},
		Year:            info.Year,
		Quality:         q,
		Revision:        revisionOrDefault(title),
		Book:            info,
		ReleaseType:     commonv1.ReleaseTypeBook,
		LanguageUnknown: true,
	}
}
