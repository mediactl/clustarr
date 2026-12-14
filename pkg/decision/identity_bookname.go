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
package decision

import (
	"strconv"
	"strings"
	"unicode/utf8"

	common "github.com/mediactl/clustarr/api/common/v1alpha1"
	"github.com/mediactl/clustarr/pkg/release"
)

// The second reading of a book or audiobook release: against the book the
// search asked for (Readarr's Parser.ParseBookTitleWithSearchCriteria, which
// looks for the searched author and title inside a release's name before it
// tries any pattern). release.Parse reads a name by its shape and knows two,
// "Author - Title" and "Title by Author"; an indexer holds many more, and
// what they share is the book's own title, written out, with its author
// somewhere or nowhere, a number before it and tags after it.
//
// A name is the item's book when all of this holds:
//
//   - one of the item's titles is in it, whole and in order (titleKey, so
//     "Full-Cast", "Full Cast" and "Fullcast" are one, as are "Sorcerer's"
//     and "Sorcerers");
//   - before the title stands nothing but the item's author and the book's
//     number ("Book 4", "05", "6"), or, when the author is named, a series
//     and the number ("Author - Mistborn 01 - Title");
//   - after the title stands nothing, or a tag (everything after the first
//     tag is tags and a group, as in a film's name), or "by" and the item's
//     author, or the author, or a narration ("read by ..."), or one of the
//     item's own narrators, or a bracketed group -- which parseBook already
//     takes for the book's other name or its edition. Any other name there
//     is the title going on, another reader's production included;
//   - it names no other author: "by Someone Else" is someone else's book.
//
// A name that gives no author at all is the item's when its title is at
// least minUnauthoredTitleWords long, and a shorter title's when the name
// carries the item's year after it (owner, 2026-12-14: "Title may match
// without author but should include year with fewer than three significant
// words"). A short title is too many books' ("Dune", "It", "Emma"), and
// the year is what tells a film of that name from another, as it tells
// this book; a long one is one book's, and half of what is posted to
// usenet's audiobook group names no author ("Harry.Potter.and.the.
// Deathly.Hallows.[Full-Cast.Edition]"). The year is the item's own
// (Identity.Year, the day this production was published): a name carrying
// another year, or none, does not say which "Dune" it is. Reading the
// ruling's year as the item's is mine; Readarr takes no release that names
// no author at all.

// minUnauthoredTitleWords is how many words (titleStopWords aside) a title
// needs for a name with neither an author nor the item's year to be read
// as the item's.
const minUnauthoredTitleWords = 3

// bookNumberWords are the words that number a book in a name: "Book 4",
// "Bk 3", "Vol 01", "Part 2".
var bookNumberWords = map[string]bool{
	"book": true, "bk": true, "vol": true, "volume": true, "part": true, "pt": true, "no": true,
}

// bookNarrationWords open a narration when "by" follows: "read by".
var bookNarrationWords = map[string]bool{"read": true, "narrated": true, "performed": true}

// keyedWord is one word of a release's name with its comparison key
// (titleKey of the word: "" for a stop word).
type keyedWord struct {
	release.BookWord
	key string
}

// bookNamed reads title as the book t's search is for: nil when t is no
// book or audiobook, or the name is not that book's by the rules above.
// The parse names the item's own title and author, so bookRejection passes
// it; what the name itself says -- the format, the year, the quality -- is
// read from it as release.Parse reads them.
func bookNamed(t Target, title string) *release.ParsedRelease {
	p, _ := bookNamedBy(t, title)
	return p
}

// bookNamedBy is bookNamed with the length of the title's key it found the
// name by: of two items a name is both's ("Title" and "Title (Full-Cast
// Edition)" for a name that carries the edition), the longer is the one it
// names.
func bookNamedBy(t Target, title string) (*release.ParsedRelease, int) {
	if t.Kind != common.MediaKindBook && t.Kind != common.MediaKindAudiobook {
		return nil, 0
	}
	words := bookNameWords(title)
	var creators []string // every key of every creator
	names := map[string]string{}
	for _, c := range t.Identity.Creators {
		for _, k := range creatorKeys(c) {
			if _, ok := names[k]; !ok {
				creators = append(creators, k)
				names[k] = c
			}
		}
	}
	var narrators []string
	for _, n := range t.Identity.Narrators {
		narrators = append(narrators, nonEmptyKeys(titleKey(n))...)
	}
	var best *release.ParsedRelease
	bestLen := 0
	for _, itemTitle := range t.Identity.Titles {
		key := titleKey(itemTitle)
		if key == "" || len(key) <= bestLen {
			continue
		}
		for start := range words {
			end, ok := runAt(words, start, key)
			if !ok {
				continue
			}
			author, named, ok := bookAround(words[:start], words[end:], creators, narrators)
			if !ok {
				continue
			}
			if !named && end-start < minUnauthoredTitleWords && !namesYear(words[end:], t.Identity.Year) {
				continue
			}
			var tags []string
			for _, w := range words[end:] {
				tags = append(tags, w.Text)
			}
			best, bestLen = release.NamedBook(title, t.Kind, names[author], itemTitle, tags), len(key)
			break
		}
	}
	return best, bestLen
}

// bookNameWords are a release name's words with their keys, stop words
// left out: what a title's key is looked for in.
func bookNameWords(name string) []keyedWord {
	var words []keyedWord
	for _, w := range release.BookWords(name) {
		if k := wordKey(w.Text); k != "" {
			words = append(words, keyedWord{BookWord: w, key: k})
		}
	}
	return words
}

// BookNameTitle reports whether name is the book's or audiobook's that t
// is, by the second reading alone (bookNamed), as the length of the title
// it was found by: 0 when it is not. A caller that has several candidate
// items for one name (the RSS matcher) keeps those with the longest.
func BookNameTitle(t Target, name string) int {
	_, n := bookNamedBy(t, name)
	return n
}

// bookLeadLen is how much of a title's key an item is filed under
// (BookTitleLead): long enough to tell most titles apart, short enough
// that a name gives few of them (BookNameLeads).
const bookLeadLen = 6

// maxBookNameWords bounds the words of a name BookNameLeads reads.
const maxBookNameWords = 40

// BookTitleLead is what a book's or audiobook's title is filed under so a
// release's name can find it without a parse: the first bookLeadLen letters
// of its key, or the whole key of a shorter title. "" for a title with
// nothing comparable in it, and for one made of stop words alone, which no
// name's words spell (wordKey).
func BookTitleLead(title string) string {
	var b strings.Builder
	for _, tok := range titleTokens(title) {
		if titleStopWords[tok] {
			return ""
		}
		b.WriteString(tok)
	}
	return leadOf(b.String())
}

// leadOf is key's first bookLeadLen letters.
func leadOf(key string) string {
	n := 0
	for i := range key {
		if n == bookLeadLen {
			return key[:i]
		}
		n++
	}
	return key
}

// BookNameLeads is every BookTitleLead a title written out in name could
// be filed under: from each word on, the letters of the words that follow
// up to bookLeadLen, and each shorter run of whole words, which is a short
// title's whole key ("Dune", "It"). The words are read as bookNamed reads
// them, so a title bookNamed finds in a name is filed under one of these.
func BookNameLeads(name string) []string {
	words := bookNameWords(name)
	if len(words) > maxBookNameWords {
		words = words[:maxBookNameWords]
	}
	seen := map[string]bool{}
	var out []string
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for start := range words {
		var run strings.Builder
		for _, w := range words[start:] {
			run.WriteString(w.key)
			lead := leadOf(run.String())
			add(lead)
			if len(lead) < run.Len() || utf8.RuneCountInString(lead) == bookLeadLen {
				break
			}
		}
	}
	return out
}

// namesYear reports whether one of the words after a title is year, the
// item's: false for an item whose year is not known.
func namesYear(tail []keyedWord, year int) bool {
	if year <= 0 {
		return false
	}
	y := strconv.Itoa(year)
	for _, w := range tail {
		if w.Text == y {
			return true
		}
	}
	return false
}

// wordKey is one word's part of a titleKey: "" for a stop word, which
// titleKey drops from any title that has another word (a title made of
// stop words alone keeps them, and is no name this reading finds).
func wordKey(word string) string {
	k := titleKey(word)
	if titleStopWords[k] {
		return ""
	}
	return k
}

// runAt reports the end of the run of words starting at start whose keys
// join to key.
func runAt(words []keyedWord, start int, key string) (end int, ok bool) {
	rest := key
	for i := start; i < len(words); i++ {
		if !strings.HasPrefix(rest, words[i].key) {
			return 0, false
		}
		if rest = rest[len(words[i].key):]; rest == "" {
			return i + 1, true
		}
	}
	return 0, false
}

// findRun is the first run of words whose keys join to one of keys.
func findRun(words []keyedWord, keys []string) (start, end int, key string, ok bool) {
	for i := range words {
		for _, k := range keys {
			if e, ok := runAt(words, i, k); ok {
				return i, e, k, true
			}
		}
	}
	return 0, 0, "", false
}

// bookAround judges what stands around a title: head before it, tail after
// it. author is the creator key the name gives, whole or cut short at the
// name's end ("... by J.K"), named whether it gives one, and ok whether the
// name can be the item's.
func bookAround(head, tail []keyedWord, creators, narrators []string) (author string, named, ok bool) {
	// Before the title: the author, and the book's number.
	rest := head
	if s, e, k, found := findRun(head, creators); found {
		author, named = k, true
		rest = append(append([]keyedWord{}, head[:s]...), head[e:]...)
	}
	// After the title, bracketed groups aside: they are the book's other
	// name, its edition or its tags, and an author in one is the author.
	var plain []keyedWord
	for _, w := range tail {
		if !w.Bracketed {
			plain = append(plain, w)
		}
	}
	if !named {
		if _, _, k, found := findRun(tail, creators); found {
			author, named = k, true
		}
	}
	if n := len(plain); n > 0 && plain[n-1].Group {
		plain = plain[:n-1]
	}
	if e, ok := runStart(plain, creators); ok {
		plain = plain[e:] // "Title - Author"
	}
	if e, ok := runStart(plain, narrators); ok {
		plain = plain[e:] // "Title - Narrator": the item's own reader
	}
	switch {
	case len(plain) == 0, plain[0].Tag:
	case plain[0].key == "by":
		by := plain[1:]
		if _, ok := runStart(by, creators); !ok {
			k, ok := cutShort(by, creators)
			if !ok {
				return "", false, false // another author's
			}
			author, named = k, true
		}
	case len(plain) > 1 && bookNarrationWords[plain[0].key] && plain[1].key == "by":
	default:
		return "", false, false // the title goes on: another book
	}
	if !headIsNumber(rest, named) {
		return "", false, false
	}
	return author, named, true
}

// headIsNumber reports whether the words before a title, the author aside,
// are the book's number alone: digits and bookNumberWords. With the author
// named they may also be a series and its number, any words ending on
// digits ("Mistborn 01"); without one, other words could be another
// author's name.
func headIsNumber(words []keyedWord, named bool) bool {
	if len(words) == 0 {
		return true
	}
	if named && isDigits(words[len(words)-1].key) {
		return true
	}
	for _, w := range words {
		if !isDigits(w.key) && !bookNumberWords[w.key] {
			return false
		}
	}
	return true
}

// runStart reports where the run of one of keys that opens words ends.
func runStart(words []keyedWord, keys []string) (end int, ok bool) {
	for _, k := range keys {
		if e, ok := runAt(words, 0, k); ok {
			return e, true
		}
	}
	return 0, false
}

// cutShort reports the one of keys that words, the last of a name, are the
// start of and no more: a name cut off inside its author ("... by J.K" for
// J.K. Rowling). Two letters at least, and no tag among them.
func cutShort(words []keyedWord, keys []string) (key string, ok bool) {
	var b strings.Builder
	for _, w := range words {
		if w.Tag {
			return "", false
		}
		b.WriteString(w.key)
	}
	got := b.String()
	if len(got) < 2 {
		return "", false
	}
	for _, k := range keys {
		if len(got) < len(k) && strings.HasPrefix(k, got) {
			return k, true
		}
	}
	return "", false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
