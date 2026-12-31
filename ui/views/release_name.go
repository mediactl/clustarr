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

package views

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/mediactl/clustarr/pkg/mediakind"
	"github.com/mediactl/clustarr/pkg/release"
)

// How a row names its release (style guide §7.2, "The releases of an
// interactive search"; the owner, 2026-12-30: "we should parse the title
// and display it as we are the others. We should also parse the
// edition/published ie (Everyman's Library Classics) (2005) - and display
// the year and edition accordingly").

// releaseName is a release's name as a row prints it, in its parts: Name,
// the title; By, the author or artist; Year, the year the name gives;
// Editions, each bracketed group of the name that is no tag (an edition, a
// series, the book's other title); and Notes, what else the reading took
// out of the name and no badge says (a narrator, "Unabridged", a tag such
// as "RETAIL"). A name that was not read is Name alone, as the indexer
// gave it.
type releaseName struct {
	Name     string
	By       string
	Year     string
	Editions []string
	Notes    []string
}

// edition is the Editions on the row's one line, " · " between two.
func (n releaseName) edition() string { return strings.Join(n.Editions, " · ") }

// displayName reduces a release's name to what the row's other lines do
// not already say (the owner, 2026-12-30: "minimal info in the title";
// the designer's rule on what is safe). Each reduction loses nothing a
// person chooses by: the part it takes is printed elsewhere in the row,
// and the name's tooltip and the override's alert keep the name as the
// indexer gave it.
//   - A trailing "[TAG]" equal to the release's format or quality goes:
//     the facts say it.
//   - A trailing "-GROUP" equal to the parsed release group goes: the
//     group is a fact of its own.
//   - A book's or an audiobook's name is read into its parts (bookName).
//   - An album's ("Artist - Album (Year)") is cut at its first " - ": the
//     artist is By, and a closing year is Year. A scene name has no such
//     break and stays whole.
//
// A video release's name is never read here: what is left of it is its
// source and its codec, which its columns do not all say.
func displayName(p SearchPanel, r ReleaseRow) releaseName {
	name := strings.TrimSpace(r.Title)
	if i := strings.LastIndex(name, "["); i > 0 && strings.HasSuffix(name, "]") && r.Quality != "" &&
		strings.EqualFold(name[i+1:len(name)-1], r.Quality) {
		name = strings.TrimSpace(name[:i])
	}
	if g := "-" + r.Group; r.Group != "" && len(name) > len(g) && strings.EqualFold(name[len(name)-len(g):], g) {
		name = name[:len(name)-len(g)]
	}
	switch p.Kind {
	case mediakind.Book, mediakind.Audiobook:
		if n, ok := bookName(p, r, name); ok {
			return n
		}
	case mediakind.Album:
		if by, rest, ok := strings.Cut(name, " - "); ok && strings.TrimSpace(by) != "" && strings.TrimSpace(rest) != "" {
			n := releaseName{Name: strings.TrimSpace(rest), By: strings.TrimSpace(by)}
			if m := closingYearRegex.FindStringSubmatchIndex(n.Name); m != nil && m[0] > 0 {
				n.Name, n.Year = strings.TrimSpace(n.Name[:m[0]]), n.Name[m[2]:m[3]]
			}
			return n
		}
	}
	return releaseName{Name: name}
}

var (
	// closingYearRegex is a year in brackets at a name's end: "(2010)".
	closingYearRegex = regexp.MustCompile(`\s*[(\[]((?:19|20)\d{2})[)\]]$`)
	// editionYearRegex is a bracketed group that opens with its year:
	// "1972, Penguin".
	editionYearRegex = regexp.MustCompile(`^((?:19|20)\d{2})\b[,;:]?\s*(.*)$`)
	// yearRegex is a year as a release's name writes one.
	yearRegex = regexp.MustCompile(`^(?:19|20)\d{2}$`)
)

// bookName reads a book's or an audiobook's release name into its parts,
// false for a name with no title to be read from. The parts are the
// release parser's own (readBook), so a row names a release the way its
// decision read it:
//   - the title is Name and the author By;
//   - the year, from a tag or from a group that opens with one
//     ("(1972, Penguin)"), is Year;
//   - each bracketed group that is no tag is an edition, the release's
//     format aside, which its badge says;
//   - a narrator, an abridgement and the tags the name ends with are
//     Notes (bookNotes).
//
// What is printed nowhere but in the tooltip: an ASIN, and the word for
// the kind itself ("eBook", "Audiobook").
func bookName(p SearchPanel, r ReleaseRow, name string) (releaseName, bool) {
	pr, by, ok := readBook(p, r, name)
	if !ok {
		return releaseName{}, false
	}
	b := pr.Book
	n := releaseName{Name: b.Title, By: by}
	year := b.Year
	for _, e := range bookEditions(pr) {
		if m := editionYearRegex.FindStringSubmatch(e); m != nil && year == 0 {
			year, _ = strconv.Atoi(m[1])
			e = strings.TrimSpace(m[2])
		}
		if e != "" && !strings.EqualFold(e, r.Quality) {
			n.Editions = append(n.Editions, e)
		}
	}
	if year > 0 {
		n.Year = strconv.Itoa(year)
	}
	n.Notes = bookNotes(name, n, r, b)
	return n, true
}

// bookPlaceholder stands where an author would in a name handed to the
// parser without one: its shapes need the pair ("Author - Title").
const bookPlaceholder = "x - "

// readBook is the release parser's reading of a book's name, and the
// author the row gives it. A name is read in this order:
//
//  1. By its shape ("Author - Title", "Title by Author"), when the author
//     that gives is the searched item's, or the name is our direct
//     indexer's own composition ("Authors - Title (Year)",
//     app/indexer/clients.libgenRelease), or the item's author is not
//     known. By is the author as the name writes it, and as the item
//     does when the name gives the item's author alone.
//  2. By the item's author: a scene name has no shape
//     ("Dostoyevsky.Fyodor.The.Double.2017.RETAIL.EPUB.eBook"), and a
//     usenet name is as often "Title - Author". The author's words are
//     found in the name, in either order, and taken out; the parser reads
//     the rest as the title and its tags. By is the item's author.
//  3. By its shape after all: it names an author, only not the item's.
//  4. As a title and its tags, with no author at all.
func readBook(p SearchPanel, r ReleaseRow, name string) (pr *release.ParsedRelease, by string, ok bool) {
	parse := func(s string) *release.ParsedRelease {
		pr, err := release.ParseKind(s, p.Kind)
		if err != nil || pr == nil || pr.Book == nil || pr.Book.Title == "" {
			return nil
		}
		return pr
	}
	shaped := parse(name)
	if shaped != nil {
		author := nameWords(shaped.Book.Author)
		start, end, creator, found := creatorRun(author, p.Creators)
		if found && end-start == len(author) {
			// The item's author and no one else: the name as the item
			// writes it ("Dostoyevsky, Fyodor", "J K Rowling").
			return shaped, creator, true
		}
		if found || len(p.Creators) == 0 || r.Protocol == "direct" {
			return shaped, shaped.Book.Author, true
		}
	}
	words := nameWords(sceneGroupCut(name))
	if start, end, creator, found := creatorRun(words, p.Creators); found {
		if pr := parse(bookPlaceholder + titleAndYear(withoutRun(words, start, end))); pr != nil {
			return pr, creator, true
		}
	}
	if shaped != nil {
		return shaped, shaped.Book.Author, true
	}
	if pr := parse(bookPlaceholder + titleAndYear(words)); pr != nil {
		return pr, "", true
	}
	return nil, "", false
}

// sceneGroupCut is a scene name without its group and what a reposter put
// after it ("...AUDiOBOOK-SOCiAL-AsRequested"): the group is a badge, or a
// note when the parser read none (bookNotes).
func sceneGroupCut(name string) string {
	if strings.ContainsAny(name, " \t") {
		return name
	}
	words := release.BookWords(name)
	if n := len(words); n > 0 && words[n-1].Group {
		if i := strings.LastIndex(name, "-"+words[n-1].Text); i > 0 {
			return name[:i]
		}
	}
	return name
}

// titleAndYear is the words of a name with no author in them, as the
// parser is handed them: the title and its tags. A name whose last year
// has nothing but tags after it is cut there, "Title (Year)": the parser
// reads a title up to where only its own tags follow, and a scene name
// carries others between ("2026.WEB.AAC.AUDiOBOOK"), which the row prints
// from the name itself (bookNotes).
func titleAndYear(words []string) string {
	for i := len(words) - 1; i >= 1; i-- {
		w := strings.Trim(words[i], "()[]{},;:")
		if !release.IsBookNameTag(w) {
			break
		}
		if yearRegex.MatchString(w) {
			return strings.Trim(strings.Join(words[:i], " "), " -–—") + " (" + w + ")"
		}
	}
	return strings.Trim(strings.Join(words, " "), " -–—")
}

// bookEditions are the bracketed groups of a book's name that are no tag,
// as the parser kept them: it lists each among the book's titles, alone
// and after the title ("Title (Group)"), beside the parts of a title
// joined by " - ".
func bookEditions(pr *release.ParsedRelease) []string {
	title := pr.Book.Title
	var out []string
	for _, t := range pr.Titles {
		if strings.HasPrefix(t, title+" (") || strings.Contains(strings.ToLower(title), strings.ToLower(t)) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// bookKindWords are the words a book release says its kind in, which a
// search for that kind does not print again.
var bookKindWords = map[string]bool{"ebook": true, "audiobook": true}

// bookAbridgement are the words for an unabridged reading.
var bookAbridgement = map[string]bool{"unabridged": true, "unabr": true}

// bookNotes are what the reading of a book's name took out of it that the
// row says nowhere else: its narrator, "Unabridged", and the tags the name
// ends with -- its provenance ("RETAIL"), its language, a bitrate, and a
// scene group the parser read none from -- as written. The year, the
// format, an ASIN, the kind's own word and any word of the row's name,
// by-line or editions are left out.
func bookNotes(name string, n releaseName, r ReleaseRow, b *release.BookInfo) []string {
	said := map[string]bool{"asin": true}
	for _, s := range append([]string{n.Name, n.By, n.Year, r.Quality, b.Format, b.Narrator, b.ASIN}, n.Editions...) {
		for _, w := range release.BookWords(s) {
			said[foldWord(w.Text)] = true
		}
	}
	words := release.BookWords(name)
	tail := len(words)
	for tail > 0 && (words[tail-1].Tag || words[tail-1].Group) {
		tail--
	}
	unabridged := b.Unabridged
	var tags []string
	for _, w := range words[tail:] {
		key := foldWord(w.Text)
		switch {
		case bookAbridgement[key]:
			unabridged = true
		case said[key] || bookKindWords[key] || (w.Group && r.Group != ""):
		default:
			said[key] = true
			tags = append(tags, w.Text)
		}
	}
	var out []string
	if b.Narrator != "" {
		out = append(out, "Read by "+b.Narrator)
	}
	if unabridged {
		out = append(out, "Unabridged")
	}
	return append(out, tags...)
}

// nameWords are a release name's words as written: a scene name's, which
// has no spaces, are cut at its dots and underscores, a dot between two
// digits aside ("v2.0").
func nameWords(name string) []string {
	if strings.ContainsAny(name, " \t") {
		return strings.Fields(name)
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case r == '_':
			rs[i] = ' '
		case r == '.' && decimalAt(rs, i):
		case r == '.':
			rs[i] = ' '
		}
	}
	return strings.Fields(string(rs))
}

// decimalAt reports whether the dot at i stands inside a number such as
// "5.1" or "2.0": a digit or two on each side. Two years with a dot
// between them ("1984.2013") are two words.
func decimalAt(rs []rune, i int) bool {
	left, right := 0, 0
	for j := i - 1; j >= 0 && unicode.IsDigit(rs[j]); j-- {
		left++
	}
	for j := i + 1; j < len(rs) && unicode.IsDigit(rs[j]); j++ {
		right++
	}
	return left >= 1 && left <= 2 && right >= 1 && right <= 2
}

// foldWord is a word's key for comparing two names: its letters and
// digits, lower-cased, accents folded.
func foldWord(word string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(release.Normalize(word)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// creatorKeys are the folded words of an author's name, initials apart
// ("J.K. Rowling" is j, k, rowling).
func creatorKeys(creator string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(creator, func(r rune) bool { return unicode.IsSpace(r) || r == '.' || r == ',' }) {
		if key := foldWord(w); key != "" {
			out = append(out, key)
		}
	}
	return out
}

// sortedKey joins keys in a fixed order, so two names of the same words
// in another order ("Dostoyevsky Fyodor") compare equal.
func sortedKey(keys []string) string {
	sorted := slices.Clone(keys)
	slices.Sort(sorted)
	return strings.Join(sorted, "\x00")
}

// creatorRun finds one of creators among a name's words: the first run of
// words that is the whole of a creator's name, in its order, in another
// ("Last First") or run together ("JK Rowling"). It looks no further than
// the name's first bracket, where the tags begin. A part of a name is
// never a match: "King" alone is as likely a title's word.
func creatorRun(words, creators []string) (start, end int, creator string, ok bool) {
	keys := make([]string, 0, len(words))
	for _, w := range words {
		if strings.ContainsAny(w, "([{") {
			break
		}
		keys = append(keys, foldWord(w))
	}
	for _, c := range creators {
		want := creatorKeys(c)
		if len(want) == 0 {
			continue
		}
		inOrder, anyOrder := strings.Join(want, ""), sortedKey(want)
		for start := range keys {
			for end := min(len(keys), start+len(want)+1); end > start; end-- {
				run := keys[start:end]
				if slices.Contains(run, "") {
					continue
				}
				if strings.Join(run, "") == inOrder || sortedKey(run) == anyOrder {
					return start, end, c, true
				}
			}
		}
	}
	return 0, 0, "", false
}

// withoutRun is words without the run and without the one word that
// joined it to the title: the "by" or the dash before it, else the dash
// after it.
func withoutRun(words []string, start, end int) []string {
	joins := func(w string) bool { return w == "-" || w == "–" || w == "—" }
	switch {
	case start > 0 && (joins(words[start-1]) || strings.EqualFold(words[start-1], "by")):
		start--
	case end < len(words) && joins(words[end]):
		end++
	}
	return slices.Concat(words[:start], words[end:])
}
