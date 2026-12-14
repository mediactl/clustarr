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
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/dlclark/regexp2"

	commonv1 "github.com/mediactl/clustarr/api/common/v1alpha1"
)

// audiobookNarratorRegex matches "Title - Author {Narrator} [ASIN xxx] [Format]".
var audiobookNarratorRegex = mustCompile(
	`(?<title>.+?)\s-\s(?<author>.+?)\s\{(?<narrator>[^}]+)\}\s\[ASIN\s(?<asin>[A-Z0-9]{10})\]\s\[(?<fmt>[A-Za-z0-9]+)\]`,
	regexp2.IgnoreCase,
)

// A book release names two things, an author and a title, joined by " - ",
// and every way the indexers write one is that pair with tags around it
// (talos, 2026-12-01, a search for Camus's The Stranger and The Fall):
//
//	Albert.Camus.-.The.Stranger.2012.Retail.EPUB.eBook-BitBook   a scene name
//	Albert.Camus.-.The.Fall.2012.RETAIL.EPUB.eBook-CTO-xpost     and reposted
//	Camus, Albert - The Stranger                                  no tags at all
//	The stranger - Albert Camus                                   title first
//	Albert Camus - The Stranger (The Outsider) (retail) (epub)    tags in groups
//	Andy Weir - Project Hail Mary (2021) [EPUB]                   the one shape read before
//
// Until then only the last was read, and every other was refused as
// unparsable, so no search found either book. Which half is the author
// cannot be told from the title alone: the parse reads the first half as the
// author, and the identity check and the RSS matcher, which know the
// author, also try the pair the other way round (Readarr parses a book
// release against the author it searched for, for the same reason).
//
// The other way a release names the pair is "Title by Author", which
// audiobook reposts use (talos, 2026-12-08, a search for the Full-Cast
// Edition of Harry Potter and the Chamber of Secrets):
//
//	Harry.Potter.and.the.Chamber.of.Secrets.(Full-Cast.Edition).by.J.K..Rowling.2025.Audiobook.[M4b]-xpost
//	Dune by Frank Herbert, read by Scott Brick (Unabridged) [MP3]
//
// It is read only when no " - " joins the pair, at the last " by " that is
// no narration's ("read by", "narrated by", "performed by": the narrator).
var (
	// bookFileExtRegex is a book or audiobook file's extension, which a
	// release named for its file carries.
	bookFileExtRegex = regexp.MustCompile(`(?i)\.(?:epub|mobi|azw3?|pdf|fb2|djvu|lit|pdb|rtf|txt|docx?|m4b|m4a|mp3|flac|ogg|opus|aac)$`)
	// bookSeparatorRegex is the " - " between the two names: a hyphen or a
	// dash with space on both sides.
	bookSeparatorRegex = regexp.MustCompile(`\s+[-–—]\s+`)
	// bookByRegex is the " by " of "Title by Author".
	bookByRegex = regexp.MustCompile(`(?i)\s+by\s+`)
	// bookReadByRegex is a narration after the author: ", read by
	// Narrator".
	bookReadByRegex = regexp.MustCompile(`(?i)[\s,;]+(?:read|narrated|performed)\s+by\s+`)
	// bookGroupRegex is one bracketed group: (...), [...] or {...}.
	bookGroupRegex = regexp.MustCompile(`\(([^()]*)\)|\[([^\[\]]*)\]|\{([^{}]*)\}`)
	// sceneBookGroupRegex is a scene name's "-GROUP" at its end.
	sceneBookGroupRegex = regexp.MustCompile(`-([A-Za-z0-9]+)$`)
	bookYearRegex       = regexp.MustCompile(`^(?:19|20)\d{2}$`)
	bookBitrateRegex    = regexp.MustCompile(`(?i)^\d+\s?k(?:bps|b/s)?$`)
	bookASINRegex       = regexp.MustCompile(`(?i)^ASIN\s+([A-Z0-9]{10})$`)
)

// bookFormats are the format words a book release's tags name; the first
// one named is BookInfo.Format.
var bookFormats = map[string]bool{
	"epub": true, "mobi": true, "azw": true, "azw3": true, "pdf": true, "fb2": true, "djvu": true,
	"lit": true, "pdb": true, "rtf": true, "txt": true, "doc": true, "docx": true,
	"m4b": true, "m4a": true, "mp3": true, "flac": true, "aac": true, "ogg": true, "opus": true,
}

// bookTagWords are the other words that are a tag, never a title, when
// nothing but tags follows them: a release's provenance, its abridgement,
// its language.
var bookTagWords = map[string]bool{
	"retail": true, "ebook": true, "e-book": true, "audiobook": true, "unabridged": true, "abridged": true, "unabr": true,
	"repack": true, "proper": true, "kf8": true, "vbr": true, "cbr": true, "multi": true,
	"english": true, "german": true, "french": true, "spanish": true, "italian": true, "dutch": true,
	"portuguese": true, "russian": true, "polish": true, "swedish": true, "danish": true, "norwegian": true,
	"finnish": true, "japanese": true, "chinese": true,
}

// isBookTag reports whether one word is a tag: a format, a tag word, a year
// or a bitrate.
func isBookTag(word string) bool {
	w := strings.ToLower(strings.Trim(word, ",;:"))
	return bookFormats[w] || bookTagWords[w] || bookYearRegex.MatchString(w) || bookBitrateRegex.MatchString(w)
}

// allBookTags reports whether every word is a tag (and there is one).
func allBookTags(words []string) bool {
	for _, w := range words {
		if !isBookTag(w) {
			return false
		}
	}
	return len(words) > 0
}

// readBookTags takes the year, the format and the abridgement from tag
// words, keeping what an earlier tag already set.
func readBookTags(words []string, info *BookInfo) {
	for _, w := range words {
		lw := strings.ToLower(strings.Trim(w, ",;:"))
		switch {
		case bookYearRegex.MatchString(lw):
			if info.Year == 0 {
				info.Year, _ = strconv.Atoi(lw)
			}
		case bookFormats[lw]:
			if info.Format == "" {
				info.Format = canonicalBookFormat(lw)
			}
		case lw == "unabridged", lw == "unabr":
			info.Unabridged = true
		}
	}
}

// canonicalBookFormat upper-cases a format token. classify.go's
// ebookFormatRegex documents the recognized ebook set for ClassifyKind's
// purposes; here, an unrecognized token still passes through upper-cased
// rather than being dropped, since a title with a format that set doesn't
// yet list is more useful with *something* in ParsedRelease.Book.Format
// than with nothing.
func canonicalBookFormat(raw string) string {
	return strings.ToUpper(raw)
}

// parseBook parses a book or audiobook release title. It takes no MediaKind:
// Options.Kind's job — pinning the kind and skipping ClassifyKind — is
// already done by the time Parse's dispatch (parse.go) routes here, and
// common.ReleaseType has no separate audiobook value to select between
// (both shapes report commonv1.ReleaseTypeBook). Which of BookInfo's two
// shapes applies is determined entirely by which the title's own text
// matches (the "{Narrator} [ASIN ...]" shape vs. the "Author - Title"
// shape, bookShape) — matching parseMusic and parseComic, neither of which
// takes a kind parameter either. The one kind-dependent fact, which unknown
// quality an unrecognised format gets, is Parse's.
func parseBook(title string) (*ParsedRelease, error) {
	if m, err := audiobookNarratorRegex.FindStringMatch(title); err != nil {
		return nil, fmt.Errorf("release: book: narrator match: %w", err)
	} else if m != nil {
		fmtToken := strings.Fields(groupString(m, "fmt"))
		format := ""
		if len(fmtToken) > 0 {
			format = canonicalBookFormat(fmtToken[0])
		}
		info := &BookInfo{
			Author:   strings.TrimSpace(groupString(m, "author")),
			Title:    strings.TrimSpace(groupString(m, "title")),
			Format:   format,
			Narrator: strings.TrimSpace(groupString(m, "narrator")),
			ASIN:     groupString(m, "asin"),
		}
		q, _ := bookQuality(title)
		return &ParsedRelease{
			Title:       info.Title,
			Quality:     q,
			Revision:    revisionOrDefault(title),
			Book:        info,
			ReleaseType: commonv1.ReleaseTypeBook,
		}, nil
	}

	info, titles, group, err := bookShape(title)
	if err != nil {
		return nil, err
	}
	q, _ := bookQuality(title)
	return &ParsedRelease{
		Title:       info.Title,
		Titles:      titles,
		Year:        info.Year,
		Quality:     q,
		Revision:    revisionOrDefault(title),
		Group:       group,
		Book:        info,
		ReleaseType: commonv1.ReleaseTypeBook,
	}, nil
}

// readBookGroups reads the bracketed groups of s: a narrator in braces, an
// ASIN, tags (the year, the format, the abridgement). It returns every other
// group's text: the book's other names.
func readBookGroups(s string, info *BookInfo) (others []string) {
	for _, m := range bookGroupRegex.FindAllStringSubmatch(s, -1) {
		inner := strings.TrimSpace(m[1] + m[2])
		if brace := strings.TrimSpace(m[3]); brace != "" {
			if info.Narrator == "" && !strings.ContainsAny(brace, "0123456789") {
				info.Narrator = brace
			}
			continue
		}
		switch words := strings.Fields(inner); {
		case len(words) == 0:
		case bookASINRegex.MatchString(inner):
			info.ASIN = strings.ToUpper(bookASINRegex.FindStringSubmatch(inner)[1])
		case allBookTags(words):
			readBookTags(words, info)
		default:
			others = append(others, strings.Join(words, " "))
		}
	}
	return others
}

// untaggedWords is s up to where nothing but tags follows, which it reads
// into info: "The Stranger 2012 Retail EPUB eBook" is "The Stranger". Its
// first word is never a tag ("1984" stays a title).
func untaggedWords(s string, info *BookInfo) string {
	words := strings.Fields(s)
	cut := len(words)
	for i := 1; i < len(words); i++ {
		if allBookTags(words[i:]) {
			cut = i
			break
		}
	}
	readBookTags(words[cut:], info)
	return strings.Join(words[:cut], " ")
}

// bookShape reads "Author - Title" or "Title by Author" and its tags from a
// release title (the shapes above): with " - ", the first half as the
// author and the second up to its tags as the title; with " by ", the half
// before it as the title and the half after it up to its tags as the
// author; and the year, the format, the abridgement, a narrator and an ASIN
// from the tags. titles is the title and each other name the release gives
// it: a bracketed group that is no tag ("(The Outsider)"), the title with
// that group ("The Stranger (The Outsider)"), and each part of a title that
// is itself joined by " - " ("Mistborn 01 - The Final Empire"). group is a
// scene name's group.
func bookShape(title string) (info *BookInfo, titles []string, group string, err error) {
	t := strings.TrimSpace(title)
	var extFormat string
	if loc := bookFileExtRegex.FindStringIndex(t); loc != nil {
		extFormat, t = canonicalBookFormat(t[loc[0]+1:]), strings.TrimSpace(t[:loc[0]])
	}
	t = replaceAll(reposterSuffixRegex, t)
	if !strings.Contains(t, " ") {
		// A scene name: dots or underscores for spaces, the group last.
		if m := sceneBookGroupRegex.FindStringSubmatchIndex(t); m != nil {
			group, t = t[m[2]:m[3]], t[:m[0]]
		}
		t = strings.NewReplacer(".", " ", "_", " ").Replace(t)
	}

	info = &BookInfo{}
	var titlePart, authorPart, narration string
	if sep := bookSeparatorRegex.FindStringIndex(t); sep != nil {
		authorPart, titlePart = t[:sep[0]], t[sep[1]:]
	} else {
		if loc := bookReadByRegex.FindStringIndex(t); loc != nil {
			t, narration = t[:loc[0]], t[loc[1]:]
		}
		bys := bookByRegex.FindAllStringIndex(t, -1)
		if len(bys) == 0 {
			return nil, nil, "", fmt.Errorf("release: %q does not match any book title pattern", title)
		}
		by := bys[len(bys)-1]
		titlePart, authorPart = t[:by[0]], t[by[1]:]
		// What follows the author is tags: the year, the format, the
		// abridgement, an ASIN, a narrator in braces.
		readBookGroups(authorPart, info)
		authorPart = untaggedWords(bookGroupRegex.ReplaceAllString(authorPart, " "), info)
	}
	info.Author = strings.Join(strings.Fields(bookGroupRegex.ReplaceAllString(authorPart, " ")), " ")
	if narration != "" {
		readBookGroups(narration, info)
		if n := untaggedWords(bookGroupRegex.ReplaceAllString(narration, " "), info); n != "" && info.Narrator == "" {
			info.Narrator = n
		}
	}

	head := titlePart
	if i := strings.IndexAny(titlePart, "([{"); i >= 0 {
		head = titlePart[:i]
	}
	alts := readBookGroups(titlePart, info)

	// The title ends where nothing but tags follows: "The Stranger 2012
	// Retail EPUB eBook" is "The Stranger", while "1984" stays a title and
	// "The Retail Revolution" keeps its "Retail".
	info.Title = strings.Trim(untaggedWords(head, info), " -–—")
	if info.Format == "" {
		info.Format = extFormat
	}
	if info.Author == "" || info.Title == "" {
		return nil, nil, "", fmt.Errorf("release: %q does not match any book title pattern", title)
	}

	titles = []string{info.Title}
	// A bracketed name is the book's other title ("The Stranger (The
	// Outsider)") or part of its title ("Harry Potter and the Chamber of
	// Secrets (Full-Cast Edition)", an audiobook's own title): both readings.
	withGroups := make([]string, 0, len(alts))
	for _, a := range alts {
		withGroups = append(withGroups, info.Title+" ("+a+")")
	}
	if parts := bookSeparatorRegex.Split(info.Title, -1); len(parts) > 1 {
		alts = append(parts, alts...)
	}
	alts = append(alts, withGroups...)
	for _, a := range alts {
		if a = strings.TrimSpace(a); a != "" && !slicesContainsFold(titles, a) {
			titles = append(titles, a)
		}
	}
	return info, titles, group, nil
}
